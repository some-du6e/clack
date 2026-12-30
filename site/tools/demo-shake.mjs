#!/usr/bin/env node
// Runs wasmshake on cmd/clack-web's main.wasm, reporting bloat and comparing
// original vs static shake vs profile-guided split/trap (when --trace is given).
//
//   node site/tools/demo-shake.mjs --bin <wasmshake> --in <raw.wasm> --out <out.wasm> [--trace <trace.json>] [--mode static|split|trap]
//
// Node built-ins only.

import { execFileSync } from 'node:child_process';
import { copyFileSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { parseArgs } from 'node:util';
import { brotliCompressSync, gzipSync, constants as zc } from 'node:zlib';

const { values: opt } = parseArgs({
  options: {
    bin: { type: 'string', default: 'wasmshake' },
    in: { type: 'string' },
    out: { type: 'string' },
    secondary: { type: 'string' },
    trace: { type: 'string' },
    mode: { type: 'string', default: 'static' },
  },
});
if (!opt.in || !opt.out) {
  console.error('usage: demo-shake.mjs --in <raw.wasm> --out <out.wasm> [--bin wasmshake] [--trace trace.json] [--mode static|split|trap] [--secondary cold.wasm]');
  process.exit(2);
}

const bin = opt.bin;
const inPath = resolve(opt.in);
const outPath = resolve(opt.out);

const sizeOf = (p) => {
  const b = readFileSync(p);
  return {
    raw: b.length,
    gzip: gzipSync(b, { level: 9 }).length,
    brotli: brotliCompressSync(b, {
      params: { [zc.BROTLI_PARAM_QUALITY]: 11, [zc.BROTLI_PARAM_LGWIN]: 24, [zc.BROTLI_PARAM_SIZE_HINT]: b.length },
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
  console.log('=== wasmshake bloat (top 25) ===');
  try {
    console.log(execFileSync(bin, ['bloat', inPath, '--top=25'], { encoding: 'utf8' }));
  } catch (e) {
    console.log(`bloat skipped: ${e.message}`);
  }

  const orig = sizeOf(inPath);
  const rows = [['original (with names)', orig, '—']];

  const staticPath = join(work, 'static.wasm');
  execFileSync(bin, ['shake', inPath, '-o', staticPath, '--icf=safe', '--trim-data-zeros', '--opt', '--strip-custom', '--quiet'], { stdio: 'inherit' });
  const statSz = sizeOf(staticPath);
  rows.push(['static shake (--icf=safe --trim-data-zeros --opt --strip-custom)', statSz, pct(orig.brotli, statSz.brotli)]);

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

    const splitPrim = join(work, 'split.primary.wasm');
    const splitSec = join(work, 'split.secondary.wasm');
    try {
      execFileSync(bin, [
        'shake', inPath, '-o', splitPrim,
        `--profile=${mergedTracePath}`, '--on-cold=split', `--split-out=${splitSec}`,
        '--icf=safe', '--trim-data-zeros', '--opt', '--strip-custom', '--quiet',
      ], { stdio: 'inherit' });
      const pSz = sizeOf(splitPrim);
      const sSz = sizeOf(splitSec);
      rows.push(['PGO split primary (initial download)', pSz, pct(orig.brotli, pSz.brotli)]);
      rows.push(['PGO split secondary (lazy cold chunk)', sSz, pct(orig.brotli, sSz.brotli)]);
      try {
        const v = execFileSync(bin, ['verify-shake', inPath, splitPrim, `--secondary=${splitSec}`], { encoding: 'utf8' });
        console.log('verify-shake (split):', v.trim());
      } catch (e) {
        console.log('verify-shake (split) warning:', e.stdout?.toString() || e.message);
      }
      if (opt.mode === 'split') {
        chosen = splitPrim;
        if (opt.secondary) copyFileSync(splitSec, resolve(opt.secondary));
      }
    } catch (e) {
      console.error('PGO split failed:', e.message);
    }

    const trapPath = join(work, 'pgo.trap.wasm');
    try {
      execFileSync(bin, [
        'shake', inPath, '-o', trapPath,
        `--profile=${mergedTracePath}`, '--on-cold=trap', '--prune-indirect-by-sig',
        '--icf=safe', '--trim-data-zeros', '--opt', '--strip-custom', '--quiet',
      ], { stdio: 'inherit' });
      const tSz = sizeOf(trapPath);
      rows.push(['PGO trap (cold funcs stripped)', tSz, pct(orig.brotli, tSz.brotli)]);
      if (opt.mode === 'trap') chosen = trapPath;
    } catch (e) {
      console.error('PGO trap failed:', e.message);
    }
  }

  copyFileSync(chosen, outPath);
  const md = [
    '### wasmshake size report',
    '',
    '| variant | raw | gzip -9 | brotli 11 | brotli Δ |',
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
