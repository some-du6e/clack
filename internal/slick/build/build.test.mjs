// build.mjs over synthetic plugins, with the esbuild and build scripts of a
// Slick checkout (SLICK_SRC, deps installed):
//   SLICK_SRC=/tmp/slick node --test internal/slick/build/build.test.mjs
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

const slick = process.env.SLICK_SRC;
const script = fileURLToPath(new URL('./build.mjs', import.meta.url));

const renderer = (id) => `import { SlickPlugin } from '$slick';
import pic from './pic.webp';
export default class ${id} extends SlickPlugin { static id = '${id}'; static pluginName = '${id}'; pic = pic; }
`;
const main = `import { createRequire } from 'node:module';
import { powerMonitor } from 'electron';
import pic from './pic.webp';
export default { id: 'WithMain', capabilities: [], pic, dir: import.meta.dirname, native: () => createRequire(import.meta.url)('./Probe.node'), powerMonitor };
`;

test('.webp assets, import.meta and node:module build in both halves', { skip: !slick && 'SLICK_SRC not set' }, () => {
  const tmp = mkdtempSync(path.join(os.tmpdir(), 'clack-slick-build-'));
  try {
    const webp = Buffer.from([0x52, 0x49, 0x46, 0x46, 0x00, 0xfe, 0xff]);
    for (const id of ['WithMain', 'NoMain']) {
      mkdirSync(path.join(tmp, id));
      writeFileSync(path.join(tmp, id, 'index.ts'), renderer(id));
      writeFileSync(path.join(tmp, id, 'pic.webp'), webp);
    }
    writeFileSync(path.join(tmp, 'WithMain', 'main.ts'), main);
    const out = path.join(tmp, 'out');
    execFileSync(process.execPath, [script, slick, out, path.join(tmp, 'WithMain'), path.join(tmp, 'NoMain')], { stdio: 'pipe' });

    const manifest = JSON.parse(readFileSync(path.join(out, 'manifest.json'), 'utf8'));
    assert.deepEqual(manifest.WithMain.errors, []);
    assert.deepEqual(manifest.NoMain.errors, []);
    assert.equal(manifest.WithMain.main, true);

    const url = `data:image/webp;base64,${webp.toString('base64')}`;
    const load = (file, queue, req) => {
      const g = {};
      new Function('globalThis', readFileSync(path.join(out, file), 'utf8'))(g);
      return g[queue][0](req);
    };
    class SlickPlugin {}
    for (const id of ['WithMain', 'NoMain']) {
      const Plugin = load(`${id}.js`, '__slickPlugins', () => ({ __esModule: true, SlickPlugin }));
      assert.equal(new Plugin().pic, url, id);
    }
    let from;
    const mods = {
      'node:process': process,
      'node:buffer': { Buffer },
      'node:module': { createRequire: (u) => ((from = u), () => 'native') },
      electron: { powerMonitor: 'pm' },
    };
    const half = load('WithMain.main.js', '__slickMainPlugins', (name) => mods[name]);
    assert.equal(half.pic, url);
    assert.equal(half.dir, '/slick');
    assert.equal(half.powerMonitor, 'pm');
    assert.equal(half.native(), 'native');
    assert.equal(from, 'file:///slick/main.js');
  } finally {
    rmSync(tmp, { recursive: true, force: true });
  }
});
