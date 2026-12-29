package ui

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/jsrt"
)

// probeJSBench runs in the app's own JS engine, once the channel visits are
// over (a throwaway probe): how fast the engine is at plain work, and what one
// root costs with nothing in it, a bare native, and a patched component.
// jsbench/inapp.mjs runs the same source under Node.
const probeJSBench = `(() => {
  const now = () => performance.now(), out = [];
  const med = (a) => { a.sort((x, y) => x - y); return a[a.length >> 1]; };
  const time = (k, n, f) => { const v = []; for (let g = 0; g < 9; g++) { const t = now(); f(g); v.push((now() - t) / n * 1000); } out.push(k + ' ' + med(v).toFixed(1) + ' us'); };
  time('200k steps of arithmetic', 1, () => { let s = 0; for (let i = 0; i < 200000; i++) s = (s * 31 + i) | 0; return s; });
  time('2k small objects', 1, () => { const a = []; for (let i = 0; i < 2000; i++) a.push({ i, b: [i], c: { d: i } }); return a.length; });
  time('500 closures and Map sets', 1, () => { const m = new Map(); for (let i = 0; i < 500; i++) m.set(i, () => i); return m.size; });
  const C = __clack, N = 12; let id = 9e14;
  const msg = (i) => ({ type: 'message', ts: '17000' + (10000 + i) + '.000100', channel: 'C0SYN0001', text: 'synthetic message number ' + i, user: 'U0SYN0001', client_msg_id: 'c' + i,
    blocks: [{ type: 'rich_text', block_id: 'b' + i, elements: [{ type: 'rich_text_section', elements: [{ type: 'text', text: 'synthetic message number ' + i }] }] }] });
  let mi = 0;
  const roots = (k, el) => {
    const mount = [], again = [], gone = [];
    for (let g = 0; g < 9; g++) {
      const ids = Array.from({ length: N }, () => ++id);
      let t = now(); C.renderMany(ids.map((q) => [q, 0, el(msg(mi++))])); mount.push((now() - t) / N * 1000);
      t = now(); C.renderMany(ids.map((q) => [q, 0, el(msg(mi++))])); again.push((now() - t) / N * 1000);
      t = now(); for (const q of ids) C.unmount(q); gone.push((now() - t) / N * 1000);
    }
    out.push(k + ': mount ' + med(mount).toFixed(0) + ' us, again ' + med(again).toFixed(0) + ', unmount ' + med(gone).toFixed(0));
  };
  roots('nothing', () => null);
  roots('a div', () => React.createElement('div', null));
  roots('a bare native', (m) => React.createElement(C.native('ProbeNative'), { msg: m }));
  const T = __taut;
  for (const [n, p] of [['ProbeUnpatched', {}], ['Blocks', { containerContext: 'message_pane' }], ['MessageText', {}], ['MessageBackground', { className: 'c-message_kit__background', hover: false }], ['MessageKitGutter', {}], ['BaseBroadcastPreamble', { shouldRender: true }]])
    roots(n, (m) => T.componentElement(n, { msg: m, ...p }));
  return out.join('\n');
})()`

func runProbeJSBench(t *testing.T, a *App) {
	rt, err := a.data.taut.JS()
	if err != nil {
		t.Logf("APPN no JS: %v", err)
		return
	}
	time.Sleep(time.Second)
	_ = rt.Do(func(js *jsrt.Ctx) error {
		v, err := js.Eval("probe-bench.js", probeJSBench)
		if err != nil {
			t.Logf("APPN %v", err)
			return nil
		}
		t.Logf("APPN in the app's engine:\n%s", v.String())
		return nil
	})
}

// probeReplay mounts a visit's own components again, each a root at the top
// level, with the app quiet: in the batches they came in, then one by one.
const probeReplay = `((visits) => {
  const now = () => performance.now(), T = __taut, C = __clack; let id = 8e14;
  const batch = [], single = [], n = [], bytes = [], by = {};
  for (const v of visits) {
    let ids = [], t0 = 0, k = 0, b = 0;
    for (const s of v) {
      const l = JSON.parse(s); k += l.length; b += s.length;
      for (const m of l) { m[0] = ++id; m[1] = 0; ids.push(id); }
      const t = now(); C.renderMany(T.mountElements(l)); t0 += now() - t;
    }
    for (const q of ids) C.unmount(q);
    if (!k) continue;
    batch.push(t0); n.push(k); bytes.push(b);
    ids = []; t0 = 0;
    for (const s of v) for (const m of JSON.parse(s)) {
      m[0] = ++id; m[1] = 0; ids.push(id);
      const t = now(); C.renderMany(T.mountElements([m])); const d = now() - t; t0 += d;
      const e = by[m[3]] || (by[m[3]] = [0, 0, 0]); e[0]++; e[1] += d; e[2] += JSON.stringify(m).length;
    }
    for (const q of ids) C.unmount(q);
    single.push(t0);
  }
  const mean = (a) => (a.reduce((x, y) => x + y, 0) / a.length).toFixed(1);
  const out = [visits.length + ' visits, a visit: ' + mean(n) + ' mounts, ' + mean(bytes) + ' bytes of props; in batches ' + mean(batch) + ' ms, one by one ' + mean(single) + ' ms'];
  for (const [k, e] of Object.entries(by).sort((a, b) => b[1][1] - a[1][1])) out.push('  ' + k + ': ' + e[0] + ' mounts, ' + (e[1] / e[0] * 1000).toFixed(0) + ' us and ' + (e[2] / e[0]).toFixed(0) + ' bytes each');
  return out.join('\n');
})`

func runProbeReplay(t *testing.T, a *App, visits [][]string) {
	rt, err := a.data.taut.JS()
	if err != nil {
		return
	}
	arg, _ := json.Marshal(visits)
	for range 2 {
		_ = rt.Do(func(js *jsrt.Ctx) error {
			f, err := js.Eval("probe-replay.js", probeReplay)
			if err == nil {
				var l, v jsrt.Value
				if l, err = js.ParseJSON(arg); err == nil {
					if v, err = f.Call(l); err == nil {
						t.Logf("APPN replayed:\n%s", v.String())
					}
				}
			}
			if err != nil {
				t.Logf("APPN replay: %v", err)
			}
			return nil
		})
	}
}
