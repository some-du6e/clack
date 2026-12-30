#!/usr/bin/env node
// Runs wasmshake on cmd/clack-web's main.wasm, reporting bloat and building
// either a static shake or a profile-guided multi-chunk lazy split (when
// --trace and --split-dir are given).
//
//   node site/tools/demo-shake.mjs --bin <wasmshake> --in <raw.wasm> --out <out.wasm> \
//     [--trace <trace.json>] [--mode static|split] [--split-dir <dir>] [--clusters 16]
//
// Node built-ins only.

import { execFileSync } from 'node:child_process';
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { parseArgs } from 'node:util';
import { brotliCompressSync, gzipSync, constants as zc } from 'node:zlib';

const { values: opt } = parseArgs({
  options: {
    bin: { type: 'string', default: 'wasmshake' },
    in: { type: 'string' },
    out: { type: 'string' },
    trace: { type: 'string' },
    mode: { type: 'string', default: 'split' },
    'split-dir': { type: 'string' },
    clusters: { type: 'string', default: '16' },
  },
});
if (!opt.in || !opt.out) {
  console.error('usage: demo-shake.mjs --in <raw.wasm> --out <out.wasm> [--bin wasmshake] [--trace trace.json] [--mode static|split] [--split-dir dir] [--clusters 16]');
  process.exit(2);
}

const bin = opt.bin;
const inPath = resolve(opt.in);
const outPath = resolve(opt.out);

const sizeOf = (p) => {
  const b = readFileSync(p);
  return {
    raw: b.length,
    gzip: gzipSync(b, { level: 6 }).length,
    brotli: brotliCompressSync(b, {
      params: { [zc.BROTLI_PARAM_QUALITY]: 6, [zc.BROTLI_PARAM_LGWIN]: 24, [zc.BROTLI_PARAM_SIZE_HINT]: b.length },
    }).length,
  };
};
const mb = (n) => `${(n / 1048576).toFixed(2)} MB`;
const pct = (a, b) => `${(((b - a) / a) * 100).toFixed(1)}%`;

// Parse wasm "name" custom section (defined function index -> name) so we can
// always retain Go's runtime/stdlib timing-dependent paths in PGO traces.
function funcNames(buf) {
  let p = 8;
  const u = () => {
    let r = 0, sh = 0, b;
    do { b = buf[p++]; r += (b & 0x7f) * 2 ** sh; sh += 7; } while (b & 0x80);
    return r;
  };
  let nImports = 0;
  const names = new Map();
  while (p < buf.length) {
    const id = buf[p++], len = u(), end = p + len;
    if (id === 2) {
      for (let n = u(); n > 0; n--) {
        for (let k = 0; k < 2; k++) { const l = u(); p += l; }
        const kind = buf[p++];
        if (kind === 0) { u(); nImports++; }
        else if (kind === 1) { p++; const f = u(); u(); if (f & 1) u(); }
        else if (kind === 2) { const f = u(); u(); if (f & 1) u(); }
        else if (kind === 3) { p += 2; }
        else { p++; u(); }
      }
    } else if (id === 0) {
      const nl = u();
      const nm = buf.toString('utf8', p, p + nl);
      p += nl;
      if (nm === 'name') {
        while (p < end) {
          const sid = buf[p++], slen = u(), send = p + slen;
          if (sid === 1) {
            for (let n = u(); n > 0; n--) {
              const idx = u(), l = u();
              names.set(idx - nImports, buf.toString('utf8', p, p + l));
              p += l;
            }
          }
          p = send;
        }
      }
    }
    p = end;
  }
  return names;
}

const work = mkdtempSync(join(tmpdir(), 'clack-wasmshake-'));
try {
  console.log('=== wasmshake bloat (top 15) ===');
  try {
    console.log(execFileSync(bin, ['bloat', inPath, '--top=15'], { encoding: 'utf8' }));
  } catch (e) {
    console.log(`bloat skipped: ${e.message}`);
  }

  const orig = sizeOf(inPath);
  const rows = [['original (with names)', orig, '—']];

  // Note: omit --trim-data-zeros on Go binaries; splitting Go's data segment at
  // every 16-byte zero run creates ~976k segments, exceeding V8's 100k limit.
  const staticPath = join(work, 'static.wasm');
  execFileSync(bin, ['shake', inPath, '-o', staticPath, '--icf=safe', '--opt', '--strip-custom', '--quiet'], { stdio: 'inherit' });
  const statSz = sizeOf(staticPath);
  rows.push(['static shake (--icf=safe --opt --strip-custom)', statSz, pct(orig.brotli, statSz.brotli)]);

  let chosen = staticPath;
  if (opt.trace) {
    const rawTrace = JSON.parse(readFileSync(resolve(opt.trace), 'utf8'));
    const names = funcNames(readFileSync(inPath));
    // Go runtime + stdlib timing-dependent paths (same guard as wasmshake's tsgo pipeline).
    const RUNTIME = /^(runtime|sync|internal_|syscall|time\.|time_|os\.|os_|type_\.|memcmp|memchr|memeq|cmpbody|callRet|gcWriteBarrier|wasm|_rt0)/;
    const kept = [...names.entries()].filter(([i]) => i >= 0).filter(([, n]) => RUNTIME.test(n)).map(([i]) => i);
    const merged = [...new Set([...(rawTrace.executed_funcs || []), ...kept])].sort((a, b) => a - b);
    const mergedTracePath = join(work, 'trace.merged.json');
    writeFileSync(mergedTracePath, JSON.stringify({ ...rawTrace, executed_funcs: merged }) + '\n');
    console.log(`PGO trace: ${(rawTrace.executed_funcs || []).length} / ${rawTrace.definedFuncs} executed, ${merged.length} kept (with ${kept.length} Go runtime funcs)`);

    if (opt.mode === 'split') {
      const splitDir = opt['split-dir'] ? resolve(opt['split-dir']) : join(work, 'split');
      const V8_SYNC_LIMIT = 8 * 1024 * 1024;
      let clusters = Number(opt.clusters) || 32;
      let manifest, primaryPath, maxChunk = Infinity, totalColdRaw = 0;
      for (let attempt = 0; attempt < 3; attempt++) {
        rmSync(splitDir, { recursive: true, force: true });
        mkdirSync(splitDir, { recursive: true });
        execFileSync(bin, [
          'split', inPath,
          `--profile=${mergedTracePath}`,
          `--clusters=${clusters}`,
          `--split-dir=${splitDir}`,
          '--icf=safe', '--opt', '--strip-custom', '--quiet',
        ], { stdio: 'inherit' });
        manifest = JSON.parse(readFileSync(join(splitDir, 'manifest.json'), 'utf8'));
        const primaryFile = manifest.primary || 'primary.wasm';
        primaryPath = join(splitDir, primaryFile);
        maxChunk = 0;
        totalColdRaw = 0;
        for (const ch of manifest.chunks || []) {
          const sz = statSync(join(splitDir, ch.file)).size;
          totalColdRaw += sz;
          if (sz > maxChunk) maxChunk = sz;
        }
        console.log(`Multi-split (clusters=${clusters}): ${(manifest.chunks || []).length} chunks, total cold ${mb(totalColdRaw)}, max chunk ${mb(maxChunk)} (V8 sync limit 8.00 MB)`);
        if (maxChunk < V8_SYNC_LIMIT - 256 * 1024) break;
        clusters = Math.round(clusters * 1.6);
      }
      if (maxChunk >= V8_SYNC_LIMIT) {
        throw new Error(`largest cold chunk (${mb(maxChunk)}) exceeds V8 8 MiB sync compilation limit`);
      }
      const pSz = sizeOf(primaryPath);
      rows.push([`PGO multi-split primary (${(manifest.chunks || []).length} lazy chunks)`, pSz, pct(orig.brotli, pSz.brotli)]);
      chosen = primaryPath;
    }
  }

  copyFileSync(chosen, outPath);
  const md = [
    '### wasmshake size report',
    '',
    '| variant | raw | gzip -6 | brotli -6 | brotli Δ |',
    '|---|---:|---:|---:|---:|',
    ...rows.map(([label, sz, delta]) => `| ${label} | ${mb(sz.raw)} | ${mb(sz.gzip)} | ${mb(sz.brotli)} | ${delta} |`),
    '',
  ].join('\n');
  console.log(md);
  if (process.env.GITHUB_STEP_SUMMARY) {
    writeFileSync(process.env.GITHUB_STEP_SUMMARY, md + '\n', { flag: 'a' });
  }
} finally {
  rmSync(work, { recursive: true, force: true });
}
