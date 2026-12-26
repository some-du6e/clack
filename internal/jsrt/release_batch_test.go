package jsrt

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestReact(t *testing.T) {
	t.Run("ReactHooksAndEvents", testReactHooksAndEvents)
	t.Run("ReactControlledInputAndForm", testReactControlledInputAndForm)
	t.Run("NativeComponentsPortalsSuspense", testNativeComponentsPortalsSuspense)
	t.Run("RefsRectsAndDOMListeners", testRefsRectsAndDOMListeners)
	t.Run("SamplePlugin", testSamplePlugin)
	t.Run("DocumentProps", testDocumentProps)
	t.Run("PortalRootSeesParentContext", testPortalRootSeesParentContext)
	t.Run("ReconcilerRecoversAfterInterrupt", testReconcilerRecoversAfterInterrupt)
	t.Run("RecoversAfterMicrotaskInterrupt", testRecoversAfterMicrotaskInterrupt)
	t.Run("RecoversAfterSchedulerInterrupt", testRecoversAfterSchedulerInterrupt)
	t.Run("InterruptOutsideReact", testInterruptOutsideReact)
	t.Run("EnqueueWithRoomAllocatesNothing", testEnqueueWithRoomAllocatesNothing)
}

// node mirrors the host tree for assertions.
type node struct {
	T  string          `json:"t"`
	K  int             `json:"k"`
	N  string          `json:"n"`
	V  string          `json:"v"`
	P  map[string]any  `json:"p"`
	On map[string]int  `json:"on"`
	C  []node          `json:"c"`
	F  bool            `json:"focus"`
	Rw json.RawMessage `json:"-"`
}

func (n node) text() string {
	if n.T == "#" {
		return n.V
	}
	var b strings.Builder
	for _, c := range n.C {
		b.WriteString(c.text())
	}
	return b.String()
}

func find(ns []node, pred func(node) bool) *node {
	for i := range ns {
		if pred(ns[i]) {
			return &ns[i]
		}
		if f := find(ns[i].C, pred); f != nil {
			return f
		}
	}
	return nil
}

// treeRecv collects commits of one root.
type treeRecv struct{ ch chan []node }

func newRecv() *treeRecv { return &treeRecv{ch: make(chan []node, 64)} }

func (tr *treeRecv) cb(t testing.TB) func([]byte) {
	return func(b []byte) {
		var ns []node
		if err := json.Unmarshal(b, &ns); err != nil {
			t.Errorf("bad tree %s: %v", b, err)
			return
		}
		tr.ch <- ns
	}
}

func (tr *treeRecv) next(t testing.TB) []node {
	t.Helper()
	select {
	case ns := <-tr.ch:
		return ns
	case <-time.After(5 * time.Second):
		t.Fatal("no commit")
		return nil
	}
}

// waitFor reads commits until pred holds.
func (tr *treeRecv) waitFor(t testing.TB, what string, pred func([]node) bool) []node {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ns := <-tr.ch:
			if pred(ns) {
				return ns
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
			return nil
		}
	}
}

func renderJS(t testing.TB, r *Runtime, root *Root, src string) {
	t.Helper()
	err := r.Do(func(js *Ctx) error {
		el, err := js.Eval("render.js", src)
		if err != nil {
			return err
		}
		return root.Render(js, el)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func testReactHooksAndEvents(t *testing.T) {
	r := newTest(t)
	rec := newRecv()
	root := r.NewRoot(rec.cb(t))
	renderJS(t, r, root, `
const { useState, useEffect, useRef, createContext, useContext, useMemo, useReducer, useLayoutEffect, useId } = React;
const Theme = createContext('light');
function Counter({ start }) {
  const [n, setN] = useState(start);
  const [log, add] = useReducer((s, x) => s.concat(x), []);
  const ref = useRef(null);
  const theme = useContext(Theme);
  const id = useId();
  useLayoutEffect(() => { add('layout'); }, []);
  useEffect(() => { add('effect:' + n); }, [n]);
  const doubled = useMemo(() => n * 2, [n]);
  return React.createElement('div', { className: 'counter ' + theme, style: { padding: 4, flexGrow: 1 }, 'data-id': id },
    React.createElement('button', { ref, onClick: (e) => { e.stopPropagation(); setN(n + 1); }, 'aria-label': 'inc' }, 'n=', n),
    React.createElement('span', null, 'x2=' + doubled),
    React.createElement('i', null, log.join(',')));
}
React.createElement(Theme.Provider, { value: 'dark' }, React.createElement(Counter, { start: 1 }))`)
	ns := rec.next(t)
	div := find(ns, func(n node) bool { return n.T == "div" })
	if div == nil || div.P["className"] != "counter dark" {
		t.Fatalf("tree: %+v", ns)
	}
	if st, _ := div.P["style"].(map[string]any); st["padding"] != float64(4) || st["flexGrow"] != float64(1) {
		t.Fatalf("style kept raw: %v", div.P["style"])
	}
	btn := find(ns, func(n node) bool { return n.T == "button" })
	if btn == nil || btn.On["click"] != btn.K || btn.text() != "n=1" || btn.P["aria-label"] != "inc" {
		t.Fatalf("button: %+v", btn)
	}
	// effects run → state update → the log shows up (possibly already in the first commit)
	effectsDone := func(ns []node) bool {
		i := find(ns, func(n node) bool { return n.T == "i" })
		return i != nil && i.text() == "layout,effect:1"
	}
	if !effectsDone(ns) {
		ns = rec.waitFor(t, "effects", effectsDone)
	}
	// click the button (bubbles; stopPropagation reported)
	res, err := r.DispatchEventSync(context.Background(), btn.K, []byte(`{"type":"click","clientX":5,"clientY":5,"button":0}`))
	if err != nil || !res.PropagationStopped {
		t.Fatalf("dispatch: %+v %v", res, err)
	}
	ns = rec.waitFor(t, "n=2", func(ns []node) bool {
		b := find(ns, func(n node) bool { return n.T == "button" })
		return b != nil && b.text() == "n=2"
	})
	b2 := find(ns, func(n node) bool { return n.T == "button" })
	if b2.K != btn.K {
		t.Fatalf("k not stable: %d vs %d", b2.K, btn.K)
	}
	root.Unmount()
}

func testReactControlledInputAndForm(t *testing.T) {
	r := newTest(t)
	rec := newRecv()
	root := r.NewRoot(rec.cb(t))
	renderJS(t, r, root, `
function F() {
  const [v, setV] = React.useState('');
  const [sent, setSent] = React.useState([]);
  return React.createElement('form', { onSubmit: (e) => { e.preventDefault(); setSent(sent.concat(v)); setV(''); } },
    React.createElement('input', { value: v, placeholder: 'Type', onChange: (e) => setV(e.target.value.toUpperCase()) }),
    React.createElement('button', { type: 'submit' }, 'Send'),
    React.createElement('ul', null, sent.map((s, i) => React.createElement('li', { key: i }, s))));
}
React.createElement(F)`)
	ns := rec.next(t)
	in := find(ns, func(n node) bool { return n.T == "input" })
	if in == nil || in.P["value"] != "" || in.P["placeholder"] != "Type" || in.On["change"] == 0 {
		t.Fatalf("input: %+v", in)
	}
	r.DispatchEvent(in.K, []byte(`{"type":"input","target":{"value":"hi"}}`))
	rec.waitFor(t, "HI", func(ns []node) bool {
		i := find(ns, func(n node) bool { return n.T == "input" })
		return i != nil && i.P["value"] == "HI"
	})
	btn := find(ns, func(n node) bool { return n.T == "button" })
	r.DispatchEvent(btn.K, []byte(`{"type":"click","button":0}`))
	rec.waitFor(t, "submitted", func(ns []node) bool {
		li := find(ns, func(n node) bool { return n.T == "li" })
		i := find(ns, func(n node) bool { return n.T == "input" })
		return li != nil && li.text() == "HI" && i.P["value"] == ""
	})
}

func testNativeComponentsPortalsSuspense(t *testing.T) {
	r := newTest(t)
	bodyCh := make(chan []node, 16)
	r.OnDocument(func(body []byte, css []string) {
		var ns []node
		_ = json.Unmarshal(body, &ns)
		bodyCh <- ns
	})
	rec := newRecv()
	root := r.NewRoot(rec.cb(t))
	renderJS(t, r, root, `
globalThis.clicked = 0;
const Avatar = __clack.native('BaseAvatarStack');
let resolve;
const Lazy = React.lazy(() => new Promise((r) => { resolve = r; setTimeout(() => r({ default: () => React.createElement('b', null, 'loaded') }), 20); }));
function App() {
  return React.createElement(React.Fragment, null,
    React.createElement(Avatar, { channelId: 'C1', memberCount: 3, goFn: Object.assign(() => {}, { $gofn: 7 }), slot: { $slot: 'x' }, onClick: () => { clicked++; return 'ret'; }, tooltip: React.createElement('em', null, 'tip') },
      React.createElement('span', null, 'kid')),
    React.createElement(__clack.native('MenuItem'), { $slot: 5, label: 'Set nickname', click: () => { clicked += 10; } }),
    ReactDOM.createPortal(React.createElement('div', { className: 'overlay' }, 'over'), document.body),
    React.createElement(React.Suspense, { fallback: React.createElement('i', null, 'loading') }, React.createElement(Lazy)));
}
React.createElement(App)`)
	ns := rec.next(t)
	av := find(ns, func(n node) bool { return n.T == "@" })
	if av == nil || av.N != "BaseAvatarStack" || av.P["channelId"] != "C1" || av.P["memberCount"] != float64(3) {
		t.Fatalf("native: %+v", ns)
	}
	fn, _ := av.P["onClick"].(map[string]any)
	if fn == nil || fn["$fn"] == nil {
		t.Fatalf("$fn: %v", av.P)
	}
	tip, _ := av.P["tooltip"].(map[string]any)
	if tip == nil || !strings.Contains(string(mustJSON(tip)), `"t":"em"`) {
		t.Fatalf("$el: %v", av.P["tooltip"])
	}
	if len(av.C) != 1 || av.C[0].text() != "kid" {
		t.Fatalf("native children: %+v", av.C)
	}
	if find(ns, func(n node) bool { return n.T == "i" && n.text() == "loading" }) == nil {
		t.Fatalf("suspense fallback missing: %+v", ns)
	}
	if g, _ := av.P["goFn"].(map[string]any); g["$gofn"] != float64(7) {
		t.Fatalf("$gofn passthrough: %v", av.P["goFn"])
	}
	if sl, _ := av.P["slot"].(map[string]any); sl["$slot"] != "x" {
		t.Fatalf("$slot passthrough: %v", av.P["slot"])
	}
	// a slot component's own props keep their functions (plugin menu rows)
	mi := find(ns, func(n node) bool { return n.T == "@" && n.N == "MenuItem" })
	if mi == nil || mi.P["$slot"] != float64(5) || mi.P["label"] != "Set nickname" {
		t.Fatalf("slot component: %+v", mi)
	}
	if c, _ := mi.P["click"].(map[string]any); c == nil || c["$fn"] == nil {
		t.Fatalf("slot component lost its click fn: %v", mi.P)
	}
	r.CallFn(int(fn["$fn"].(float64)), []byte(`[]`))
	if got := evalString(t, r, `clicked`); got != "1" {
		t.Fatalf("CallFn: clicked=%s", got)
	}
	if got := evalString(t, r, `__clack.fnById(`+itoa(int(fn["$fn"].(float64)))+`)()`); got != "ret" {
		t.Fatalf("fnById: %s", got)
	}
	rec.waitFor(t, "lazy loaded", func(ns []node) bool {
		return find(ns, func(n node) bool { return n.T == "b" && n.text() == "loaded" }) != nil
	})
	// the subscriber first gets the current state, then the portal's commit
	deadline := time.After(5 * time.Second)
	for found := false; !found; {
		select {
		case body := <-bodyCh:
			found = find(body, func(n node) bool { return n.T == "div" && n.P["className"] == "overlay" }) != nil
		case <-deadline:
			t.Fatal("no document update for the portal")
		}
	}
}

func testRefsRectsAndDOMListeners(t *testing.T) {
	r := newTest(t)
	rec := newRecv()
	root := r.NewRoot(rec.cb(t))
	renderJS(t, r, root, `
globalThis.seen = [];
function M() {
  const ref = React.useRef(null);
  const [w, setW] = React.useState(0);
  React.useEffect(() => {
    const el = ref.current;
    const ro = new ResizeObserver(() => setW(el.getBoundingClientRect().width));
    ro.observe(el);
    el.addEventListener('keydown', (e) => { seen.push('dom:' + e.key); if (e.key === 'Enter') e.preventDefault(); });
    window.addEventListener('keydown', (e) => seen.push('win-capture:' + e.key), true);
    return () => ro.disconnect();
  }, []);
  return React.createElement('div', { ref, onKeyDown: (e) => seen.push('react:' + e.key), tabIndex: 0 }, 'w=' + w);
}
React.createElement(M)`)
	ns := rec.next(t)
	div := find(ns, func(n node) bool { return n.T == "div" })
	if div.P["tabIndex"] != float64(0) || div.On["keydown"] == 0 {
		t.Fatalf("div: %+v", div)
	}
	r.SetRects(map[int]Rect{div.K: {X: 10, Y: 20, W: 300, H: 40}})
	rec.waitFor(t, "w=300", func(ns []node) bool {
		d := find(ns, func(n node) bool { return n.T == "div" })
		return d != nil && d.text() == "w=300"
	})
	res, err := r.DispatchEventSync(context.Background(), div.K, []byte(`{"type":"keydown","key":"Enter","code":"Enter"}`))
	if err != nil || !res.DefaultPrevented {
		t.Fatalf("keydown: %+v %v", res, err)
	}
	if got := evalString(t, r, `seen.join(' ')`); got != "win-capture:Enter dom:Enter react:Enter" {
		t.Fatalf("order: %s", got)
	}
	if !r.WantsEvent("keydown") || r.WantsEvent("mousemove") {
		t.Fatalf("WantsEvent: keydown=%v mousemove=%v", r.WantsEvent("keydown"), r.WantsEvent("mousemove"))
	}
	// a document-level mousemove (target 0) reaches document listeners
	evalString(t, r, `document.addEventListener('mousemove', (e) => seen.push('move:' + e.clientX)); 0`)
	if !r.WantsEvent("mousemove") {
		t.Fatal("WantsEvent(mousemove) after addEventListener")
	}
	if _, err := r.DispatchEventSync(context.Background(), 0, []byte(`{"type":"mousemove","clientX":42,"clientY":1}`)); err != nil {
		t.Fatal(err)
	}
	if got := evalString(t, r, `seen.at(-1)`); got != "move:42" {
		t.Fatalf("document mousemove: %s", got)
	}
}

// testSamplePlugin renders a Taut-style plugin component that wraps the
// original Slack component, the way patchComponent works.
func testSamplePlugin(t *testing.T) {
	r := newTest(t)
	rec := newRecv()
	root := r.NewRoot(rec.cb(t))
	err := r.Do(func(js *Ctx) error {
		_, err := js.Eval("taut-shim.js", `
globalThis.TautPlugin = class TautPlugin { constructor(api) { this.api = api } };
globalThis.patches = new Map();
globalThis.makeAPI = () => ({ patchComponent(name, fn) { patches.set(name, fn(__clack.native(name))); return () => patches.delete(name); } });`)
		if err != nil {
			return err
		}
		cls, err := js.Eval("Pronouns.js", `(() => {
var TautPlugin = globalThis.TautPlugin;
class Pronouns extends TautPlugin {
  #cache = new Map();
  start() {
    this.api.patchComponent('MessageSender', (Original) => (props) => {
      const [p, setP] = React.useState(this.#cache.get(props.userId) ?? null);
      React.useEffect(() => { let off = false; (async () => { const r = await fetch('http://test/json?q=' + props.userId); const j = await r.json(); if (!off) { this.#cache.set(props.userId, j.q); setP(j.q); } })(); return () => { off = true } }, [props.userId]);
      return React.createElement(React.Fragment, null, React.createElement(Original, props), p && React.createElement('span', { className: 'pronouns' }, ' (', p, ')'));
    });
  }
}
return Pronouns;
})()`)
		if err != nil {
			return err
		}
		api, err := js.Eval("api.js", `makeAPI()`)
		if err != nil {
			return err
		}
		inst, err := cls.New(api)
		if err != nil {
			return err
		}
		if _, err := inst.Method("start"); err != nil {
			return err
		}
		el, err := js.Eval("el.js", `React.createElement(patches.get('MessageSender'), { userId: 'U123', name: 'karim' })`)
		if err != nil {
			return err
		}
		return root.Render(js, el)
	})
	if err != nil {
		t.Fatal(err)
	}
	ns := rec.next(t)
	if o := find(ns, func(n node) bool { return n.T == "@" && n.N == "MessageSender" }); o == nil || o.P["userId"] != "U123" {
		t.Fatalf("original: %+v", ns)
	}
	rec.waitFor(t, "pronouns via fetch", func(ns []node) bool {
		s := find(ns, func(n node) bool { return n.T == "span" && n.P["className"] == "pronouns" })
		return s != nil && s.text() == " (U123)"
	})
}

func testDocumentProps(t *testing.T) {
	r := newTest(t)
	ch := make(chan [2]string, 8)
	r.OnDocumentProps(func(html, body []byte) { ch <- [2]string{string(html), string(body)} })
	evalString(t, r, `document.documentElement.classList.add('streamer'); document.documentElement.style.setProperty('--sidebar-width', '260px'); document.body.dataset.theme = 'dark'; 0`)
	deadline := time.After(5 * time.Second)
	for {
		select {
		case x := <-ch:
			if strings.Contains(x[0], `"className":"streamer"`) && strings.Contains(x[0], `"--sidebar-width":"260px"`) && strings.Contains(x[1], `"data-theme":"dark"`) {
				return
			}
		case <-deadline:
			t.Fatal("no document props")
		}
	}
}

func TestFileInputPicker(t *testing.T) {
	r := newTest(t, func(o *Options) {
		o.PickFiles = func(accept string, multiple bool) ([]PickedFile, error) {
			return []PickedFile{{Name: "name.webm", Type: "audio/webm", Data: []byte{1, 2, 3}}}, nil
		}
	})
	evalString(t, r, `globalThis.picked = new Promise((resolve) => {
  const input = document.createElement('input');
  Object.assign(input, { type: 'file', accept: 'audio/*' });
  input.style.display = 'none';
  input.addEventListener('change', async () => { const f = input.files[0]; resolve(f.name + ':' + f.type + ':' + (await f.arrayBuffer()).byteLength + ':' + (f instanceof File)); input.remove(); });
  document.body.appendChild(input);
  input.click();
}); 0`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	evalString(t, r, `globalThis.getPicked = () => picked; 0`)
	got, err := r.Call(ctx, "getPicked")
	if err != nil || string(got) != `"name.webm:audio/webm:3:true"` {
		t.Fatalf("picked: %s %v", got, err)
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// ---- benchmarks & timings ----

func TestStartupTiming(t *testing.T) {
	for i := 0; i < 3; i++ {
		t0 := time.Now()
		r, err := New(Options{Log: func(string, string) {}})
		if err != nil {
			t.Fatal(err)
		}
		st := r.Stats()
		var ph []string
		for _, p := range st.Phases {
			ph = append(ph, p.Name+"="+p.Time.Round(10*time.Microsecond).String())
		}
		t.Logf("New #%d: %v (boot %v, heap %d KiB) %s", i, time.Since(t0), st.Boot, st.Memory>>10, strings.Join(ph, " "))
		r.Close()
	}
}

func BenchmarkNew(b *testing.B) {
	for i := 0; i < b.N; i++ {
		r, err := New(Options{Log: func(string, string) {}})
		if err != nil {
			b.Fatal(err)
		}
		r.Close()
	}
}

func BenchmarkDoRoundTrip(b *testing.B) {
	r := newTest(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = r.Do(func(js *Ctx) error { return nil })
	}
}

func BenchmarkCallJS(b *testing.B) {
	r := newTest(b)
	_ = r.Do(func(js *Ctx) error {
		_, err := js.Eval("f.js", `globalThis.add = (a, b) => a + b`)
		return err
	})
	_ = r.Do(func(js *Ctx) error {
		fn := js.Global().Get("add")
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := fn.Call(i, 1); err != nil {
				b.Fatal(err)
			}
		}
		return nil
	})
}

func BenchmarkHostCall(b *testing.B) {
	r := newTest(b)
	r.Expose("nop", func(js *Ctx, this Value, args []Value) (any, error) { return nil, nil })
	_ = r.Do(func(js *Ctx) error {
		_, err := js.Eval("f.js", `globalThis.loop = (n) => { const f = __clack.nop; for (let i = 0; i < n; i++) f(i) }`)
		return err
	})
	_ = r.Do(func(js *Ctx) error {
		fn := js.Global().Get("loop")
		b.ResetTimer()
		_, err := fn.Call(b.N)
		return err
	})
}

func BenchmarkCallJSON(b *testing.B) {
	r := newTest(b)
	_ = r.Do(func(js *Ctx) error {
		_, err := js.Eval("f.js", `globalThis.api = { get: (o) => ({ id: o.id, name: 'x' + o.id }) }`)
		return err
	})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := r.Call(context.Background(), "api.get", map[string]any{"id": i}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkReactRender100 renders a fresh 100-element list and serializes it.
func BenchmarkReactRender100(b *testing.B) {
	r := newTest(b)
	done := make(chan struct{}, 1)
	root := r.NewRoot(func([]byte) {
		select {
		case done <- struct{}{}:
		default:
		}
	})
	_ = r.Do(func(js *Ctx) error {
		_, err := js.Eval("list.js", `globalThis.List = ({ n, seed }) => React.createElement('ul', { className: 'list' },
  Array.from({ length: n }, (_, i) => React.createElement('li', { key: i, className: 'item', style: { padding: 2 }, onClick: () => {} }, 'row ' + (i + seed))));`)
		return err
	})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = r.Do(func(js *Ctx) error {
			el, err := js.Eval("el.js", `React.createElement(List, { n: 100, seed: `+itoa(i)+` })`)
			if err != nil {
				return err
			}
			return root.Render(js, el)
		})
		<-done
	}
}

// BenchmarkReactUpdate measures a state update of one row in a 100-row list
// (event → re-render → commit delivered).
func BenchmarkReactUpdate(b *testing.B) {
	r := newTest(b)
	ch := make(chan []byte, 1)
	root := r.NewRoot(func(t []byte) { ch <- t })
	_ = r.Do(func(js *Ctx) error {
		el, err := js.Eval("list.js", `function L() {
  const [sel, setSel] = React.useState(-1);
  globalThis.setSel = setSel;
  return React.createElement('ul', null, Array.from({ length: 100 }, (_, i) => React.createElement('li', { key: i, className: i === sel ? 'sel' : '' }, 'row ' + i)));
}
React.createElement(L)`)
		if err != nil {
			return err
		}
		return root.Render(js, el)
	})
	<-ch
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.Post(func(js *Ctx) { _, _ = js.Global().Get("setSel").Call(i % 100) })
		<-ch
	}
}

func itoa(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}

// testPortalRootSeesParentContext: a root rendered as a portal at a native
// component inside another root's tree (a patched MessageText under a
// patched message row) sees the providers around that native, keeps its
// own state across updates, delivers to its own root, and goes away on
// Unmount.
func testPortalRootSeesParentContext(t *testing.T) {
	r := newTest(t)
	parentRec, childRec := newRecv(), newRecv()
	parent := r.NewRoot(parentRec.cb(t))
	child := r.NewRoot(childRec.cb(t))
	renderJS(t, r, parent, `
globalThis.Ctx = React.createContext('none');
const Row = __clack.native('MessageWrapper');
React.createElement(Ctx.Provider, { value: 'from-row-patch' }, React.createElement('div', null, React.createElement(Row, { ts: '1.1' })))`)
	ns := parentRec.next(t)
	row := find(ns, func(n node) bool { return n.T == "@" && n.N == "MessageWrapper" })
	if row == nil || row.K == 0 {
		t.Fatalf("no native row: %+v", ns)
	}
	portal := func(label string) {
		t.Helper()
		err := r.Do(func(js *Ctx) error {
			// one component type across updates, as taut's componentElement
			// gives per Slack name, so its state survives
			el, err := js.Eval("child.js", `
globalThis.PortalText = globalThis.PortalText || function PortalText(props) {
  const v = React.useContext(Ctx);
  const [n] = React.useState(() => (globalThis.mounts = (globalThis.mounts || 0) + 1));
  return React.createElement('span', { className: 'text' }, v + ':' + props.label + ':' + n);
};
React.createElement(globalThis.PortalText, { label: '`+label+`' })`)
			if err != nil {
				return err
			}
			return child.RenderPortal(js, int64(row.K), el)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	portal("a")
	childRec.waitFor(t, "the portal sees the row's provider", func(ns []node) bool {
		s := find(ns, func(n node) bool { return n.T == "span" })
		return s != nil && s.text() == "from-row-patch:a:1"
	})
	portal("b") // an update keeps the instance (state survives)
	childRec.waitFor(t, "the updated portal", func(ns []node) bool {
		s := find(ns, func(n node) bool { return n.T == "span" })
		return s != nil && s.text() == "from-row-patch:b:1"
	})
	for drained := false; !drained; {
		select {
		case pt := <-parentRec.ch:
			if find(pt, func(n node) bool { return n.T == "span" }) != nil {
				t.Errorf("the portal leaked into the parent's tree: %+v", pt)
			}
		default:
			drained = true
		}
	}
	child.Unmount()
	if got := evalString(t, r, `__clack.portalCount()`); got != "0" {
		t.Errorf("portals after Unmount: %s", got)
	}
}

func testReconcilerRecoversAfterInterrupt(t *testing.T) {
	r, err := New(Options{Timeout: 80 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	// Define a component that hangs until QuickJS interrupts it mid-render,
	// and a healthy component to render afterward.
	err = r.Do(func(js *Ctx) error {
		_, err := js.Eval("test.js", `
			globalThis.HangComp = function HangComp() {
				while (true) {}
			};
			globalThis.GoodComp = function GoodComp(props) {
				const [n] = React.useState(props.n);
				return React.createElement('div', null, 'ok:' + n);
			};
		`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	hangRec := newRecv()
	hangRoot := r.NewRoot(hangRec.cb(t))
	err = r.Do(func(js *Ctx) error {
		el, err := js.Eval("hang.js", `React.createElement(globalThis.HangComp)`)
		if err != nil {
			return err
		}
		return hangRoot.Render(js, el)
	})
	if err == nil {
		t.Fatal("expected interrupt error from hanging render, got nil")
	}

	// Subsequent renders on a new root and on the interrupted root must both
	// commit non-empty trees instead of getting stuck returning [].
	goodRec := newRecv()
	goodRoot := r.NewRoot(goodRec.cb(t))
	err = r.Do(func(js *Ctx) error {
		el, err := js.Eval("good1.js", `React.createElement(globalThis.GoodComp, { n: 1 })`)
		if err != nil {
			return err
		}
		return goodRoot.Render(js, el)
	})
	if err != nil {
		t.Fatalf("new root render after interrupt failed: %v", err)
	}
	goodRec.waitFor(t, "new root renders after interrupt", func(ns []node) bool {
		d := find(ns, func(n node) bool { return n.T == "div" })
		return d != nil && d.text() == "ok:1"
	})

	err = r.Do(func(js *Ctx) error {
		el, err := js.Eval("good2.js", `React.createElement(globalThis.GoodComp, { n: 2 })`)
		if err != nil {
			return err
		}
		return hangRoot.Render(js, el)
	})
	if err != nil {
		t.Fatalf("existing root render after interrupt failed: %v", err)
	}
	hangRec.waitFor(t, "existing root renders after interrupt", func(ns []node) bool {
		d := find(ns, func(n node) bool { return n.T == "div" })
		return d != nil && d.text() == "ok:2"
	})
}

// recoverRT is a runtime whose log lines and recoveries are recorded, with
// the components the recovery tests render.
type recoverRT struct {
	*Runtime
	mu    sync.Mutex
	logs  []string
	waits []time.Duration
}

func newRecoverRT(t *testing.T) *recoverRT {
	t.Helper()
	x := &recoverRT{}
	x.Runtime = newTest(t, func(o *Options) {
		o.Timeout = 400 * time.Millisecond
		o.Log = func(level, msg string) {
			x.mu.Lock()
			x.logs = append(x.logs, msg)
			x.mu.Unlock()
			t.Logf("js %s: %s", level, msg)
		}
		o.OnReconcilerRecover = func(wait time.Duration) {
			x.mu.Lock()
			x.waits = append(x.waits, wait)
			x.mu.Unlock()
		}
	})
	evalString(t, x.Runtime, `(() => {
		const h = React.createElement;
		globalThis.Ctx = React.createContext('default');
		globalThis.store = { v: 0, subs: new Set(), set(v) { this.v = v; for (const f of [...this.subs]) f(); } };
		const sub = (f) => { store.subs.add(f); return () => store.subs.delete(f); };
		const Hang = (p) => { while (p.on) {} return null; };
		// hangs once the store or its state says so, under a provider
		globalThis.Risky = () => {
			const v = React.useSyncExternalStore(sub, () => store.v);
			const [s, set] = React.useState(0);
			globalThis.setRisky = set;
			return h(Ctx.Provider, { value: 'pushed' }, h('b', null, 'risky'), h(Hang, { on: v === 'hang' || s === 'hang' }));
		};
		globalThis.Good = (p) => {
			const [n, set] = React.useState(p.n);
			globalThis.setGood = set;
			return h('div', null, React.useContext(Ctx) + ':' + n);
		};
		return 'ok';
	})()`)
	return x
}

func (x *recoverRT) recoveries() []time.Duration {
	x.mu.Lock()
	defer x.mu.Unlock()
	return append([]time.Duration(nil), x.waits...)
}

func (x *recoverRT) logged(s string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return strings.Contains(strings.Join(x.logs, "\n"), s)
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// interruptedAndBack hangs React by running src and checks that it comes
// back: a root JS made, one Go renders anew, and the scheduler, whose
// concurrent renders stopped for good before.
func interruptedAndBack(t *testing.T, x *recoverRT, src, where string) {
	t.Helper()
	r := x.Runtime
	text := func(want string) func([]node) bool {
		return func(ns []node) bool {
			d := find(ns, func(n node) bool { return n.T == "div" })
			return d != nil && d.text() == want
		}
	}
	jsRec, riskyRec, goodRec := newRecv(), newRecv(), newRecv()
	deliver := jsRec.cb(t)
	r.OnCommit(func(_ uint64, tree []byte) { deliver(tree) })
	evalString(t, r, `globalThis.live = 0; globalThis.Own = () => {
		React.useEffect(() => { live++; return () => { live--; }; }, []);
		return React.createElement('div', null, 'own');
	}; __clack.render(__clack.createRoot(), React.createElement(Own)); 'ok'`)
	jsRec.waitFor(t, "the root JS made", text("own"))
	waitUntil(t, "its effect", func() bool { return evalString(t, r, `String(live)`) == "1" })
	risky := r.NewRoot(riskyRec.cb(t))
	renderJS(t, r, risky, `React.createElement(Risky)`)
	riskyRec.waitFor(t, "the first render", func(ns []node) bool { return len(ns) == 1 })

	evalString(t, r, src+`; 'ok'`)
	waitUntil(t, "the recovery", func() bool { return len(x.recoveries()) > 0 })
	if !x.logged(where) {
		t.Errorf("the interrupt wasn't %q: the test hung React somewhere else", where)
	}
	jsRec.waitFor(t, "the root JS made, again", text("own"))
	waitUntil(t, "the discarded tree's effect cleanup", func() bool { return evalString(t, r, `String(live)`) == "1" })

	evalString(t, r, `store.v = 0; 'ok'`)
	good := r.NewRoot(goodRec.cb(t))
	renderJS(t, r, good, `React.createElement(Good, { n: 1 })`)
	goodRec.waitFor(t, "a new root, with no provider's value left over", text("default:1"))
	evalString(t, r, `setGood(2); 'ok'`) // not from an event: through the scheduler
	goodRec.waitFor(t, "a concurrent render", text("default:2"))
	evalString(t, r, `globalThis.ran = 0; __clack_scheduler.unstable_scheduleCallback(3, () => { ran = 1; }); 'ok'`)
	waitUntil(t, "a plugin's scheduler callback", func() bool { return evalString(t, r, `String(ran)`) == "1" })
	for len(riskyRec.ch) > 0 {
		if ns := <-riskyRec.ch; len(ns) == 0 {
			t.Error("the discarded root sent Go an empty tree")
		}
	}
	renderJS(t, r, risky, `React.createElement(Risky)`)
	riskyRec.waitFor(t, "the interrupted root, rendered again", func(ns []node) bool { return len(ns) == 1 })
	if got := evalString(t, r, `String(live)`); got != "1" {
		t.Errorf("%s of the JS root's effects are live; want 1, the discarded tree's cleaned up", got)
	}
	if w := x.recoveries(); len(w) != 1 || w[0] != 0 {
		t.Errorf("recoveries %v; want one, to mount again at once", w)
	}

	// it hangs again right away: what comes back waits
	evalString(t, r, src+`; 'ok'`)
	waitUntil(t, "the second recovery", func() bool { return len(x.recoveries()) > 1 })
	if w := x.recoveries()[1]; w < 5*time.Second {
		t.Errorf("mounting again after a second hang waits %v; want about 10 s", w)
	}
}

// A store subscription's render runs in React's own microtask. Interrupted
// there, no recovery ran and every root answered [] for good.
func testRecoversAfterMicrotaskInterrupt(t *testing.T) {
	interruptedAndBack(t, newRecoverRT(t), `queueMicrotask(() => store.set('hang'))`, "uncaught (in job)")
}

// A state update outside an event renders in the scheduler's setImmediate.
// Interrupted there, the scheduler itself never ran a task again.
func testRecoversAfterSchedulerInterrupt(t *testing.T) {
	interruptedAndBack(t, newRecoverRT(t), `setRisky('hang')`, "uncaught in setImmediate")
}

// An interrupt outside React leaves React alone, and what waited behind the
// interrupted code still runs: microtasks (the checkpoint after it used to
// run past the deadline, which cut the first one off), immediates, frames.
func testInterruptOutsideReact(t *testing.T) {
	x := newRecoverRT(t)
	err := x.Do(func(js *Ctx) error {
		_, err := js.Eval("hang.js", `globalThis.did = [];
			Promise.resolve().then(() => { did.push('micro'); });
			setImmediate(() => { for (;;) {} });
			setImmediate(() => { did.push('immediate'); });
			requestAnimationFrame(() => { for (;;) {} });
			requestAnimationFrame(() => { did.push('frame'); });
			for (;;) {}`)
		return err
	})
	if err == nil {
		t.Fatal("the loop wasn't interrupted")
	}
	waitUntil(t, "the work behind the interrupted code", func() bool {
		return evalString(t, x.Runtime, `did.slice().sort().join()`) == "frame,immediate,micro"
	})
	if w := x.recoveries(); len(w) != 0 {
		t.Errorf("React was replaced %d times though it wasn't running", len(w))
	}
}

// React commits a root whenever an update ran in it, also when the update
// changed nothing on screen (a plugin's usePatchVersion after
// api.redux.refresh, a store subscription whose value didn't change, a
// portal mounted under one of its natives). Each such commit used to send
// the root's same tree to Go again: 650 to 4,000 in a perf pass. So did an
// event Go dispatched to a node (every pointer event over a plugin's node
// as rows scroll under the pointer), a handler replaced by a new closure
// and a listener added again. A commit of JS's own updates now sends one
// only when what the tree holds changed; what Go renders always answers.

// quiet fails if rec gets commits within d (it takes them all, so the
// next check starts clean).
func quiet(t *testing.T, rec *treeRecv, d time.Duration, what string) {
	t.Helper()
	n := 0
	var first []node
	for end := time.After(d); ; {
		select {
		case ns := <-rec.ch:
			if n == 0 {
				first = ns
			}
			n++
			continue
		case <-end:
		}
		break
	}
	if n > 0 {
		t.Errorf("%s: %d commits of the same tree reached Go, the first: %+v", what, n, first)
	}
}

func TestSameOutputSendsNoTree(t *testing.T) {
	r := newTest(t)
	rec := newRecv()
	root := r.NewRoot(rec.cb(t))
	renderJS(t, r, root, `
globalThis.Row = __clack.native('MessageWrapper');
globalThis.keep = () => {};
globalThis.Same = function Same() {
  const [n, setN] = React.useState(0);
  const [, poke] = React.useReducer((x) => x + 1, 0);
  const ref = React.useRef(null);
  globalThis.poke = poke;
  globalThis.setLabel = setN;
  React.useLayoutEffect(() => {
    const el = ref.current;
    el.addEventListener('mouseover', keep);
    return () => el.removeEventListener('mouseover', keep);
  }, []);
  // an effect that listens afresh after every render (its type stays handled)
  React.useLayoutEffect(() => {
    const el = ref.current, f = () => {};
    el.addEventListener('mouseover', f);
    return () => el.removeEventListener('mouseover', f);
  });
  // new handler closures every render; the native gets the same props but for a label change
  return React.createElement('div', { className: 'row', ref, onClick: () => {}, onMouseEnter: () => {} },
    React.createElement(Row, { ts: '1.1', label: 'n' + n }));
};
React.createElement(Same)`)
	ns := rec.next(t)
	row := find(ns, func(n node) bool { return n.T == "@" && n.N == "MessageWrapper" })
	div := find(ns, func(n node) bool { return n.T == "div" && n.P["className"] == "row" })
	if row == nil || row.K == 0 || div == nil {
		t.Fatalf("no native row: %+v", ns)
	}
	if div.On["click"] == 0 || div.On["mouseenter"] == 0 || div.On["mouseover"] == 0 {
		t.Fatalf("the row's handled events: %v", div.On)
	}

	// a state update that renders the same (new closures, listeners
	// swapped): nothing goes to Go
	for i := 0; i < 3; i++ {
		r.Post(func(js *Ctx) { _, _ = js.Global().Get("poke").Call() })
	}
	quiet(t, rec, 300*time.Millisecond, "re-rendered with the same output")

	// pointer events that change nothing on their target (rows passing
	// under a still pointer as a list scrolls), with the target state
	// slackc sends with every event
	for _, typ := range []string{"mouseenter", "mouseover", "mouseleave"} {
		r.DispatchEvent(div.K, []byte(`{"type":"`+typ+`","clientX":4,"clientY":4,"buttons":0,"target":{},"rects":{}}`))
	}
	quiet(t, rec, 300*time.Millisecond, "pointer events over the row")

	// one that changes the native's props: its tree goes
	r.Post(func(js *Ctx) { _, _ = js.Global().Get("setLabel").Call(1) })
	rec.waitFor(t, "the native's new props", func(ns []node) bool {
		n := find(ns, func(n node) bool { return n.T == "@" && n.N == "MessageWrapper" })
		return n != nil && n.P["label"] == "n1"
	})

	// a portal mounted under the native: the portal's own tree goes, the
	// parent's (whose host nodes didn't change) doesn't
	childRec := newRecv()
	child := r.NewRoot(childRec.cb(t))
	err := r.Do(func(js *Ctx) error {
		el, err := js.Eval("child.js", `React.createElement('span', { className: 'text' }, 'inside')`)
		if err != nil {
			return err
		}
		return child.RenderPortal(js, int64(row.K), el)
	})
	if err != nil {
		t.Fatal(err)
	}
	childRec.waitFor(t, "the portal's tree", func(ns []node) bool {
		s := find(ns, func(n node) bool { return n.T == "span" })
		return s != nil && s.text() == "inside"
	})
	quiet(t, rec, 300*time.Millisecond, "a portal mounted under the native")

	// what Go renders answers, the same tree too (Go drops one it has)
	renderJS(t, r, root, `React.createElement(Same)`)
	rec.waitFor(t, "Go's render answered", func(ns []node) bool { return find(ns, func(n node) bool { return n.T == "@" }) != nil })
}

// A portal Go renders under a native that isn't drawing (hidden under a
// Suspense boundary that suspended again, which runs its layout effects'
// cleanups) waits for it, and answers once the native shows again, an
// empty portal too: a portal's tree went only when React changed a host
// node in it, so an empty one never answered and Go drew its native for
// good ("no tree yet").
func TestPortalUnderHiddenNativeAnswers(t *testing.T) {
	r := newTest(t)
	rec := newRecv()
	root := r.NewRoot(rec.cb(t))
	renderJS(t, r, root, `
globalThis.Row = __clack.native('MessageWrapper');
let pending = null;
function Gate() {
  if (pending) throw pending;
  return null;
}
globalThis.Hide = function Hide() {
  const [g, setG] = React.useState(0);
  globalThis.suspend = () => {
    pending = new Promise((res) => { globalThis.resume = () => { pending = null; res(); }; });
    setG((x) => x + 1);
  };
  return React.createElement(React.Suspense, { fallback: React.createElement('i', null, 'loading') },
    React.createElement(Row, { ts: '1.1' }), React.createElement(Gate, { g }));
};
React.createElement(Hide)`)
	ns := rec.next(t)
	row := find(ns, func(n node) bool { return n.T == "@" && n.N == "MessageWrapper" })
	if row == nil || row.K == 0 {
		t.Fatalf("no native row: %+v", ns)
	}
	r.Post(func(js *Ctx) { _, _ = js.Global().Get("suspend").Call() })
	rec.waitFor(t, "the fallback over the hidden row", func(ns []node) bool {
		return find(ns, func(n node) bool { return n.T == "i" && n.text() == "loading" }) != nil
	})

	// Go renders an empty portal under the hidden row
	childRec := newRecv()
	child := r.NewRoot(childRec.cb(t))
	err := r.Do(func(js *Ctx) error {
		el, err := js.Eval("child.js", `React.createElement(function Empty() { return null; })`)
		if err != nil {
			return err
		}
		return child.RenderPortal(js, int64(row.K), el)
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Post(func(js *Ctx) { _, _ = js.Global().Get("resume").Call() })
	rec.waitFor(t, "the row shown again", func(ns []node) bool {
		return find(ns, func(n node) bool { return n.T == "i" }) == nil && find(ns, func(n node) bool { return n.T == "@" }) != nil
	})
	childRec.waitFor(t, "the empty portal's answer", func(ns []node) bool { return len(ns) == 0 })
}

// leaked makes n Values on the JS thread and returns their handles with
// the collector's cleanups stopped: the test frees them the way a cleanup
// does (releaseLater), without depending on when the collector gets there.
func leaked(t *testing.T, r *Runtime, n int) []uint32 {
	t.Helper()
	hs := make([]uint32, 0, n)
	if err := r.Do(func(js *Ctx) error {
		for i := 0; i < n; i++ {
			v, err := js.ParseJSON([]byte(`{"x":1}`))
			if err != nil {
				return err
			}
			v.ref.cleanup.Stop()
			hs = append(hs, v.ref.h)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return hs
}

// blockJS keeps the JS thread in a task until the returned func is
// called, so what gets queued meanwhile stays queued.
func blockJS(t *testing.T, r *Runtime) func() {
	t.Helper()
	release := make(chan struct{})
	started := make(chan struct{})
	r.Post(func(*Ctx) { close(started); <-release })
	<-started
	return func() { close(release) }
}

// freedWatch counts, from when it's made, how many of a test's handles the
// runtime frees, how many of those more than once, and how many batches
// freed any of them. r.released can't say: the runtime's own garbage
// (Values its start-up wrapped, collected whenever a cycle runs) frees
// other handles meanwhile, and joins the same batches (20018 of 20000
// once on CI).
type freedWatch struct {
	mu      sync.Mutex
	times   map[uint32]int
	freed   int
	twice   int
	batches int
}

func watchFreed(r *Runtime, hs []uint32) *freedWatch {
	w := &freedWatch{times: make(map[uint32]int, len(hs))}
	for _, h := range hs {
		w.times[h] = 0
	}
	f := func(b []uint32) {
		w.mu.Lock()
		defer w.mu.Unlock()
		mine := false
		for _, h := range b {
			n, ok := w.times[h]
			if !ok {
				continue
			}
			mine = true
			w.times[h] = n + 1
			switch n {
			case 0:
				w.freed++
			case 1:
				w.twice++
			}
		}
		if mine {
			w.batches++
		}
	}
	r.relSeen.Store(&f)
	return w
}

// counts is the test's handles freed so far, those freed more than once,
// and the batches that freed any of them.
func (w *freedWatch) counts() (freed, twice, batches int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.freed, w.twice, w.batches
}

// A collection's burst of Value cleanups is one task, not one per handle
// (perf-plugin-ui-thread: thousands of release tasks after each cycle
// held the queue's lock while the UI goroutine's posts waited, ~220 ms
// frames), and every handle in it is freed.
func TestReleaseBurstIsOneTask(t *testing.T) {
	r := newTest(t)
	const n = 20000
	hs := leaked(t, r, n)
	w := watchFreed(r, hs)
	unblock := blockJS(t, r)
	for _, h := range hs {
		r.releaseLater(h)
	}
	unblock()
	if err := r.Do(func(*Ctx) error { return nil }); err != nil { // after everything queued
		t.Fatal(err)
	}
	freed, twice, batches := w.counts()
	if freed != n || twice != 0 {
		t.Errorf("%d of %d handles freed (%d of them twice)", freed, n, twice)
	}
	// one task; two when a cleanup of the runtime's own garbage started a
	// batch while the burst's first was being queued (a batch takes
	// handles only once its task is queued last: releaseLater)
	if batches < 1 || batches > 2 {
		t.Errorf("%d cleanups were freed by %d tasks, want 1", n, batches)
	}
}

// Posts during a burst don't wait on it, and split it: a handle never
// joins a batch queued before a task posted since (that task might use
// the handle), so a release can't run ahead of a task queued before its
// cleanup.
func TestPostDuringReleaseBurst(t *testing.T) {
	r := newTest(t)
	hs := leaked(t, r, 20002)
	w := watchFreed(r, hs)
	unblock := blockJS(t, r)

	// order: the first handle's batch, then a task, then the second handle
	r.releaseLater(hs[0])
	var atTask atomic.Int64
	r.Post(func(*Ctx) { freed, _, _ := w.counts(); atTask.Store(int64(freed)) })
	r.releaseLater(hs[1])

	// the rest while another goroutine (the UI, say) keeps posting
	stop := make(chan struct{})
	done := make(chan int)
	var worst atomic.Int64
	go func() {
		k := 0
		for {
			select {
			case <-stop:
				done <- k
				return
			default:
			}
			t0 := time.Now()
			r.Post(func(*Ctx) {})
			if d := int64(time.Since(t0)); d > worst.Load() {
				worst.Store(d)
			}
			k++
			time.Sleep(100 * time.Microsecond)
		}
	}()
	for _, h := range hs[2:] {
		r.releaseLater(h)
	}
	close(stop)
	posts := <-done
	if d := time.Duration(worst.Load()); d > 50*time.Millisecond {
		t.Errorf("a Post waited %v during the burst", d)
	}
	unblock()
	if err := r.Do(func(*Ctx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := atTask.Load(); got != 1 {
		t.Errorf("when the task posted between them ran, %d handles were freed, want 1 (the second joined a batch queued before the task)", got)
	}
	freed, twice, batches := w.counts()
	if freed != len(hs) || twice != 0 {
		t.Errorf("%d of %d handles freed (%d of them twice)", freed, len(hs), twice)
	}
	// a batch per split: at most one more than the tasks posted during the
	// burst (the one between the first two handles too), plus one for a
	// garbage cleanup racing a batch being queued (TestReleaseBurstIsOneTask)
	if batches > posts+3 {
		t.Errorf("%d cleanups were freed by %d tasks beside %d posts: at most one more than the posts that split them", len(hs), batches, posts)
	}
}

// enqueue allocates nothing while the queue has room, so nothing it does
// under the lock can make it help the collector.
func testEnqueueWithRoomAllocatesNothing(t *testing.T) {
	if raceOn {
		t.Skip("the race detector's instrumentation allocates")
	}
	r := newTest(t)
	unblock := blockJS(t, r)
	defer unblock()
	f := func() {}
	for i := 0; i < 1100; i++ { // grow it once (outside the lock)
		r.enqueue(task{kind: "test", f: f})
	}
	if a := testing.AllocsPerRun(200, func() { r.enqueue(task{kind: "test", f: f}) }); a != 0 {
		t.Errorf("enqueue with room: %.1f allocations", a)
	}
}

// seenEvents records, in JS, every event the host dispatches ("k:type",
// with "@clientX" and "/deltaY" when the event has them), and returns
// what JS saw so far.
func seenEvents(t *testing.T, r *Runtime) func() []string {
	t.Helper()
	if _, err := r.Eval("seen.js", `globalThis.__seen = []
		const dispatch = __clack.dispatch
		__clack.dispatch = (k, e) => {
			let s = k + ':' + e.type
			if (e.clientX !== undefined) s += '@' + e.clientX
			if (e.deltaY !== undefined) s += '/' + e.deltaY
			__seen.push(s)
			return dispatch(k, e)
		}
		globalThis.seen = () => __seen`); err != nil {
		t.Fatal(err)
	}
	return func() []string {
		t.Helper()
		_ = r.Do(func(*Ctx) error { return nil }) // the in-order tasks queued before it ran
		raw, err := r.Call(context.Background(), "seen")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		_ = json.Unmarshal(raw, &got)
		return got
	}
}

// holdJS keeps the JS thread busy until the returned func is called.
func holdJS(r *Runtime) func() {
	hold, running := make(chan struct{}), make(chan struct{})
	r.Post(func(*Ctx) {
		close(running)
		<-hold
	})
	<-running
	return func() { close(hold) }
}

func dispatchJSON(r *Runtime, target int, fields map[string]any) {
	ev, _ := json.Marshal(fields)
	r.DispatchEvent(target, ev)
}

// The boundary events queued behind a busy JS thread reach JS each in
// its place: a later one never stands in for an earlier one of the same
// box. Merged, leave, enter, leave came out as leave, enter: the box
// hovered with the pointer outside it (a Tooltip or a hover toolbar left
// open, as slackc's setHover sends nothing more), and enter, leave, enter
// un-hovered a hovered box.
func TestBoundaryEventsKeepTheirOrder(t *testing.T) {
	for _, seq := range [][]string{
		{"mouseleave", "mouseenter", "mouseleave"},
		{"mouseenter", "mouseleave", "mouseenter"},
		{"pointerleave", "pointerenter", "pointerleave"},
		{"mouseout", "mouseover", "mouseout"},
	} {
		t.Run(strings.Join(seq, ","), func(t *testing.T) {
			r := newTest(t)
			seen := seenEvents(t, r)
			release := holdJS(r)
			var want []string
			for _, typ := range seq {
				dispatchJSON(r, 7, map[string]any{"type": typ, "clientX": 5, "clientY": 5})
				want = append(want, "7:"+typ+"@5")
			}
			release()
			if got := seen(); strings.Join(got, " ") != strings.Join(want, " ") {
				t.Errorf("JS saw %v, want %v", got, want)
			}
		})
	}
}

// Moves to two boxes, alternating behind a busy JS thread, reach JS in
// the order they came; consecutive moves to one box still go as one, the
// newest. Coalesced across the other box's, A at 1, B at 2, A at 3 came
// out as A at 3, then B at 2, and a drag or a slider ended at 2.
func TestMovesAcrossTargetsKeepTheirOrder(t *testing.T) {
	r := newTest(t)
	seen := seenEvents(t, r)
	release := holdJS(r)
	for i, target := range []int{1, 2, 1, 2} {
		dispatchJSON(r, target, map[string]any{"type": "mousemove", "clientX": i + 1, "clientY": 5})
	}
	for x := 10; x <= 12; x++ {
		dispatchJSON(r, 1, map[string]any{"type": "mousemove", "clientX": x, "clientY": 5})
	}
	release()
	want := []string{"1:mousemove@1", "2:mousemove@2", "1:mousemove@3", "2:mousemove@4", "1:mousemove@12"}
	if got := seen(); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("JS saw %v, want %v", got, want)
	}
}

// Wheel events queued behind a busy JS thread scroll as far as the user
// did: their deltas add up to the same total. Coalesced, n of them came out
// as one carrying the last delta (Chromium sums them).
func TestWheelDeltasAddUp(t *testing.T) {
	r := newTest(t)
	seen := seenEvents(t, r)
	release := holdJS(r)
	const n, each = 10, 3
	for i := 0; i < n; i++ {
		dispatchJSON(r, 4, map[string]any{"type": "wheel", "clientX": 5, "clientY": 5, "deltaX": 0, "deltaY": each})
	}
	release()
	got := seen()
	sum := 0
	for _, s := range got {
		var d int
		if _, err := fmt.Sscanf(s[strings.LastIndex(s, "/")+1:], "%d", &d); err == nil {
			sum += d
		}
	}
	if sum != n*each {
		t.Errorf("JS saw %v: wheel deltas summing to %d, want %d", got, sum, n*each)
	}
}

// A user-blocking task (UserBlocking) runs right after the task running
// when it came, ahead of every task queued before it, as a browser runs
// input ahead of its queued work; everything else keeps its order. An
// own message's send check used to wait behind seconds of queued plugin
// renders (msg-latency).
func TestUserBlockingRunsFirst(t *testing.T) {
	r := newTest(t)
	var mu sync.Mutex
	var order []string
	note := func(s string) {
		mu.Lock()
		order = append(order, s)
		mu.Unlock()
	}
	// hold runs a task that waits for release: the task running when the
	// others come (it is running when hold returns)
	var holds []chan struct{}
	t.Cleanup(func() { // a failed check must not leave the JS thread held
		for _, c := range holds {
			select {
			case <-c:
			default:
				close(c)
			}
		}
	})
	hold := func() chan struct{} {
		c, running := make(chan struct{}), make(chan struct{})
		holds = append(holds, c)
		r.Post(func(*Ctx) {
			close(running)
			<-c
		})
		<-running
		return c
	}
	const slow, n = 20 * time.Millisecond, 10
	queue := func() {
		for i := 0; i < n; i++ {
			i := i
			r.Post(func(*Ctx) {
				note(fmt.Sprint("queued ", i))
				time.Sleep(slow)
			})
		}
	}
	waitUrgent := func() {
		for dl := time.Now().Add(5 * time.Second); r.urgentN.Load() == 0; time.Sleep(time.Millisecond) {
			if time.Now().After(dl) {
				t.Fatal("the user-blocking task never queued")
			}
		}
	}

	// the order: the user's task first, then the queue as it was, then
	// what came after
	release := hold()
	queue()
	userDone := make(chan error, 1)
	go func() {
		userDone <- r.do(task{kind: "Do", urgent: true}, func(*Ctx) error { note("user"); return nil })
	}()
	waitUrgent()
	r.Post(func(*Ctx) { note("after") })
	close(release)
	if err := <-userDone; err != nil {
		t.Fatal(err)
	}
	if err := r.Do(func(*Ctx) error { return nil }); err != nil { // behind them all
		t.Fatal(err)
	}
	mu.Lock()
	got := strings.Join(order, ", ")
	mu.Unlock()
	want := "user, queued 0, queued 1, queued 2, queued 3, queued 4, queued 5, queued 6, queued 7, queued 8, queued 9, after"
	if got != want {
		t.Errorf("tasks ran %s, want %s", got, want)
	}

	// Call with a UserBlocking context: answered after the running task,
	// not after the n queued (n×slow); without it, after them all
	for _, user := range []bool{true, false} {
		release := hold()
		queue()
		ctx := context.Background()
		if user {
			ctx = UserBlocking(ctx)
		}
		answered := make(chan struct{})
		go func() {
			defer close(answered)
			if _, err := r.Call(ctx, "Math.max", 1, 2); err != nil {
				t.Error(err)
			}
		}()
		if user {
			waitUrgent()
		} else {
			time.Sleep(20 * time.Millisecond) // queued behind the others
		}
		t0 := time.Now()
		close(release)
		<-answered
		since := time.Since(t0)
		switch {
		case user && since > n*slow/2:
			t.Errorf("a user-blocking Call answered %v after the JS thread was free: it waited for the %d queued tasks (%v each)", since, n, slow)
		case !user && since < n*slow:
			t.Errorf("an ordinary Call answered %v after the JS thread was free, before the %d queued tasks (%v each) could have run", since, n, slow)
		}
		t.Logf("user-blocking %v: answered %v after the thread was free", user, since.Round(time.Millisecond))
		_ = r.Do(func(*Ctx) error { return nil }) // drain
	}
}

// laneRecorder notes what ran, in order, and holds the JS thread on
// request.
type laneRecorder struct {
	t     *testing.T
	r     *Runtime
	mu    sync.Mutex
	order []string
	holds []chan struct{}
}

func newLaneRecorder(t *testing.T) *laneRecorder {
	l := &laneRecorder{t: t, r: newTest(t)}
	t.Cleanup(func() { // a failed check must not leave the JS thread held
		for _, c := range l.holds {
			select {
			case <-c:
			default:
				close(c)
			}
		}
	})
	return l
}

func (l *laneRecorder) note(s string) {
	l.mu.Lock()
	l.order = append(l.order, s)
	l.mu.Unlock()
}

func (l *laneRecorder) got() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.order, ", ")
}

// post queues a task that notes s (Post, PostInOrder or
// PostUserBlocking).
func (l *laneRecorder) post(post func(func(*Ctx)), s string) {
	post(func(*Ctx) { l.note(s) })
}

// hold queues a task that notes s, then waits for the returned channel to
// close; with wait it returns once that task runs.
func (l *laneRecorder) hold(s string, wait bool) chan struct{} {
	c, running := make(chan struct{}), make(chan struct{})
	l.holds = append(l.holds, c)
	l.r.Post(func(*Ctx) {
		l.note(s)
		close(running)
		<-c
	})
	if wait {
		<-running
	}
	return c
}

// drain waits until every task queued so far ran.
func (l *laneRecorder) drain() {
	if err := l.r.Do(func(*Ctx) error { return nil }); err != nil {
		l.t.Fatal(err)
	}
}

// A user-blocking task that comes while the loop runs a batch it swapped
// out goes before the rest of that batch: the real backlog case, renders
// queued as one batch of seconds. Two keep their order.
func TestUserBlockingPreemptsBatch(t *testing.T) {
	l := newLaneRecorder(t)
	g := l.hold("G", true)
	// queued while G runs: H, then the batch behind it
	h := l.hold("H", false)
	for i := 0; i < 5; i++ {
		l.post(l.r.Post, fmt.Sprint("q", i))
	}
	close(g)
	for dl := time.Now().Add(5 * time.Second); !strings.HasSuffix(l.got(), "H"); time.Sleep(time.Millisecond) {
		if time.Now().After(dl) {
			t.Fatal("H never ran")
		}
	}
	// H runs from the batch the loop swapped out; q0… wait in it
	l.post(l.r.PostUserBlocking, "U1")
	l.post(l.r.PostUserBlocking, "U2")
	close(h)
	l.drain()
	if got, want := l.got(), "G, H, U1, U2, q0, q1, q2, q3, q4"; got != want {
		t.Errorf("tasks ran %s, want %s", got, want)
	}
}

// The store's updates and the socket's events (PostInOrder) stay in order
// with the user's work queued after them, as a browser's input handlers
// read the store as every earlier event left it; the rendering queued
// among them still waits for the user's task. A send must not overtake
// the click before it (OwlMode's mode toggle) or the message it replies to.
func TestUserBlockingAfterInOrderTasks(t *testing.T) {
	l := newLaneRecorder(t)
	g := l.hold("G", true)
	l.post(l.r.Post, "render0")
	l.post(l.r.PostInOrder, "store0")
	h := l.hold("H", false) // the loop swaps G's queue in: store1 below waits in the queue, the rest in the batch
	l.post(l.r.Post, "render1")
	l.post(l.r.PostInOrder, "store1")
	close(g)
	for dl := time.Now().Add(5 * time.Second); !strings.HasSuffix(l.got(), "H"); time.Sleep(time.Millisecond) {
		if time.Now().After(dl) {
			t.Fatal("H never ran")
		}
	}
	l.post(l.r.PostInOrder, "store2")
	l.post(l.r.PostUserBlocking, "click")
	l.post(l.r.PostInOrder, "store3") // after the click: stays behind it
	l.post(l.r.PostUserBlocking, "send")
	l.post(l.r.Post, "render2")
	close(h)
	l.drain()
	// the in-order tasks run ahead of the renders queued before them
	// (store0, store1); store2 goes ahead of the click, store3 between the
	// click and the send, and the renders after all of it
	if got, want := l.got(), "G, store0, store1, render0, H, store2, click, store3, send, render1, render2"; got != want {
		t.Errorf("tasks ran %s,\nwant %s", got, want)
	}
}

// What a user-blocking task starts continues on its lane: a promise a Go
// function settles, and a timer it sets, run ahead of the queue; a timer
// due behind a user-blocking task waits for it.
func TestUserBlockingContinuations(t *testing.T) {
	l := newLaneRecorder(t)
	r := l.r
	r.ExposeAsync("answerLater", func(ctx context.Context, _ []json.RawMessage) (any, error) {
		time.Sleep(30 * time.Millisecond)
		return 1, nil
	})
	if _, err := r.Eval("lane.js", `globalThis.lane = {
		async awaitGo() { await __clack.answerLater(); return 'go'; },
		timer() { return new Promise((res) => setTimeout(() => res('timer'), 5)); },
	}`); err != nil {
		t.Fatal(err)
	}
	const slow, n = 20 * time.Millisecond, 10
	for _, path := range []string{"lane.awaitGo", "lane.timer"} {
		g := l.hold("G", true)
		for i := 0; i < n; i++ {
			r.Post(func(*Ctx) { time.Sleep(slow) })
		}
		answered := make(chan time.Duration, 1)
		go func() {
			t0 := time.Now()
			if _, err := r.Call(UserBlocking(context.Background()), path); err != nil {
				t.Error(err)
			}
			answered <- time.Since(t0)
		}()
		for dl := time.Now().Add(5 * time.Second); r.urgentN.Load() == 0; time.Sleep(time.Millisecond) {
			if time.Now().After(dl) {
				t.Fatal("the user-blocking call never queued")
			}
		}
		close(g)
		if d := <-answered; d > n*slow/2+100*time.Millisecond {
			t.Errorf("%s answered %v after it was called: its continuation waited for the %d queued tasks (%v each)", path, d, n, slow)
		} else {
			t.Logf("%s answered in %v", path, d.Round(time.Millisecond))
		}
		l.drain()
	}

	// a due timer's turn comes after a user-blocking task that came while
	// the timers before it ran
	r.Expose("userNow", func(js *Ctx, _ Value, _ []Value) (any, error) {
		go r.PostUserBlocking(func(*Ctx) { l.note("user") })
		for dl := time.Now().Add(5 * time.Second); r.urgentN.Load() == 0 && time.Now().Before(dl); {
			time.Sleep(time.Millisecond)
		}
		return nil, nil
	})
	r.Expose("noteTimer", func(js *Ctx, _ Value, args []Value) (any, error) {
		l.note(args[0].String())
		return nil, nil
	})
	l.mu.Lock()
	l.order = nil
	l.mu.Unlock()
	if _, err := r.Eval("timers.js", `setTimeout(() => { __clack.noteTimer('t1'); __clack.userNow(); }, 0);
		setTimeout(() => __clack.noteTimer('t2'), 0);`); err != nil {
		t.Fatal(err)
	}
	for dl := time.Now().Add(5 * time.Second); !strings.Contains(l.got(), "t2"); time.Sleep(time.Millisecond) {
		if time.Now().After(dl) {
			t.Fatalf("the timers never ran: %s", l.got())
		}
	}
	l.drain()
	if got, want := l.got(), "t1, user, t2"; got != want {
		t.Errorf("ran %s, want %s: the second timer went ahead of the user's task", got, want)
	}
}

// What a user-blocking task starts keeps the user's lane only while the
// chain lasts (userChain from the user's action), counted when it settles
// or fires: a Go answer, a timer due past it, or one the busy loop fires
// past it, waits its turn like any queued work. They kept the lane however
// late they came, background work included.
func TestUserBlockingChainEnds(t *testing.T) {
	old := userChain
	userChain = 100 * time.Millisecond
	t.Cleanup(func() { userChain = old })
	l := newLaneRecorder(t)
	r := l.r
	called, settle := make(chan struct{}), make(chan struct{})
	r.ExposeAsync("answerWhenTold", func(ctx context.Context, _ []json.RawMessage) (any, error) {
		close(called)
		<-settle
		return 1, nil
	})
	r.Expose("noteJS", func(js *Ctx, _ Value, args []Value) (any, error) {
		l.note(args[0].String())
		return nil, nil
	})
	if _, err := r.Eval("chain.js", `globalThis.chain = {
		async awaitGo() { await __clack.answerWhenTold(); __clack.noteJS('settled'); },
		timers() {
			setTimeout(() => __clack.noteJS('timer 60'), 60);
			setTimeout(() => __clack.noteJS('timer 150'), 150);
		},
	}`); err != nil {
		t.Fatal(err)
	}
	queued := func(n int) {
		t.Helper()
		for dl := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			r.mu.Lock()
			got := len(r.queue) + len(r.urgent)
			r.mu.Unlock()
			if got >= n {
				return
			}
			if time.Now().After(dl) {
				t.Fatalf("%d tasks queued, want %d", got, n)
			}
		}
	}

	t.Run("a Go answer", func(t *testing.T) {
		done := make(chan error, 1)
		go func() {
			_, err := r.Call(UserBlocking(context.Background()), "chain.awaitGo")
			done <- err
		}()
		<-called
		time.Sleep(userChain + 20*time.Millisecond) // the chain ends
		g := l.hold("G", true)
		l.post(r.Post, "render")
		close(settle) // the answer comes while G runs
		queued(2)
		close(g)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		l.drain()
		if got, want := l.got(), "G, render, settled"; got != want {
			t.Errorf("ran %s, want %s: an answer past the chain kept the user's lane", got, want)
		}
	})

	t.Run("timers", func(t *testing.T) {
		l.mu.Lock()
		l.order = nil
		l.mu.Unlock()
		t0 := time.Now()
		// timer 60 is set within the chain, timer 150 comes due past it
		if _, err := r.Call(UserBlocking(context.Background()), "chain.timers"); err != nil {
			t.Fatal(err)
		}
		h := l.hold("H", true)
		g := l.hold("G", false) // G and render go in one batch, after H
		l.post(r.Post, "render")
		close(h)
		time.Sleep(time.Until(t0.Add(200 * time.Millisecond))) // G holds the loop past both timers and the chain
		close(g)
		for dl := time.Now().Add(5 * time.Second); !strings.Contains(l.got(), "timer 150"); time.Sleep(time.Millisecond) {
			if time.Now().After(dl) {
				t.Fatalf("ran %s", l.got())
			}
		}
		l.drain()
		if got, want := l.got(), "H, G, render, timer 60, timer 150"; got != want {
			t.Errorf("ran %s, want %s: a timer fired past the chain kept the user's lane", got, want)
		}
	})
}

// A user-blocking timer runs after the in-order tasks queued before it
// came due, as every piece of the user's work runs after the input before
// it (PostInOrder), and ahead of the queued renders. It used to skip them.
func TestUserTimerAfterInOrderTasks(t *testing.T) {
	l := newLaneRecorder(t)
	r := l.r
	r.Expose("noteJS", func(js *Ctx, _ Value, args []Value) (any, error) {
		l.note(args[0].String())
		return nil, nil
	})
	if _, err := r.Eval("timer.js", `globalThis.lane = { timer() { setTimeout(() => __clack.noteJS('timer'), 30); } }`); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	if _, err := r.Call(UserBlocking(context.Background()), "lane.timer"); err != nil {
		t.Fatal(err)
	}
	h := l.hold("H", true)
	l.post(r.Post, "render")
	l.post(r.PostInOrder, "store")
	time.Sleep(time.Until(t0.Add(60 * time.Millisecond))) // the timer comes due while H runs
	close(h)
	for dl := time.Now().Add(5 * time.Second); !strings.Contains(l.got(), "render"); time.Sleep(time.Millisecond) {
		if time.Now().After(dl) {
			t.Fatalf("ran %s", l.got())
		}
	}
	l.drain()
	if got, want := l.got(), "H, store, timer, render"; got != want {
		t.Errorf("ran %s, want %s", got, want)
	}
}

// A call marked InOrder (the native UI's dispatch: a reaction, a draft
// sync) runs before the user's later input, as a browser runs the user's
// actions in order; a plain one waits behind it.
func TestInOrderCallBeforeLaterInput(t *testing.T) {
	l := newLaneRecorder(t)
	r := l.r
	r.Expose("noteJS", func(js *Ctx, _ Value, args []Value) (any, error) {
		l.note(args[0].String())
		return nil, nil
	})
	if _, err := r.Eval("note.js", `globalThis.lane = { note(s) { __clack.noteJS(s) } }`); err != nil {
		t.Fatal(err)
	}
	g := l.hold("G", true)
	var wg sync.WaitGroup
	wg.Add(2)
	r.CallThen(context.Background(), "lane.note", func(json.RawMessage, error) { wg.Done() }, "plain")
	r.CallThen(InOrder(context.Background()), "lane.note", func(json.RawMessage, error) { wg.Done() }, "reaction")
	l.post(r.Post, "render")
	l.post(r.PostUserBlocking, "click")
	close(g)
	wg.Wait()
	l.drain()
	if got, want := l.got(), "G, reaction, click, plain, render"; got != want {
		t.Errorf("ran %s, want %s", got, want)
	}
}

// A send's chain (UserChain) goes through Go between its JS steps: its
// patches await the native, which queues the next hop (the sendMessage
// thunk) a moment later, and its check answers Go, which dispatches the
// thunk. While it is in Go the loop starts no queued render for
// userChainHold from its last hop, and the next hop runs first, as Slack
// runs a send in one task; the hop goes on with the chain the native's ctx
// carries, so a store update queued after the send began (the drafts'
// clear at Enter) waits behind it, not ahead. Other user-blocking work
// holds nothing: a render queued behind a click's await of Go starts at
// once, and the click's next hop runs after what was queued before it.
func TestSendChainHoldsTheQueue(t *testing.T) {
	l := newLaneRecorder(t)
	r := l.r
	rendered := make(chan struct{}) // the click case: its hop comes once the render started
	r.ExposeAsync("native", func(ctx context.Context, args []json.RawMessage) (any, error) {
		var key string
		_ = json.Unmarshal(args[0], &key)
		if key == "click" {
			<-rendered
		} else {
			time.Sleep(2 * time.Millisecond) // the native's own work
		}
		l.post(r.PostInOrder, key+" store") // a store update meanwhile
		done := make(chan struct{})
		r.CallThen(UserBlocking(ctx), "chain.next", func(json.RawMessage, error) { close(done) }, key)
		<-done
		time.Sleep(50 * time.Millisecond) // chat.postMessage
		return nil, nil
	})
	r.Expose("noteJS", func(js *Ctx, _ Value, args []Value) (any, error) {
		l.note(args[0].String())
		return nil, nil
	})
	if _, err := r.Eval("chain.js", `globalThis.chain = {
		async send(key) { __clack.noteJS(key); await __clack.native(key); },
		next(key) { __clack.noteJS(key + ' next') },
	}`); err != nil {
		t.Fatal(err)
	}
	// the check answers Go, which dispatches the thunk 2 ms later
	t.Run("check, then the thunk", func(t *testing.T) {
		l.mu.Lock()
		l.order = nil
		l.mu.Unlock()
		ctx := UserChain(context.Background())
		g := l.hold("G", true)
		l.post(r.Post, "render")
		done := make(chan error, 1)
		r.CallThen(ctx, "__clack.noteJS", func(_ json.RawMessage, err error) {
			if err != nil {
				done <- err
				return
			}
			time.Sleep(2 * time.Millisecond)
			r.CallThen(ctx, "__clack.noteJS", func(_ json.RawMessage, err error) { done <- err }, "thunk")
		}, "check")
		close(g)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		l.drain()
		if got, want := l.got(), "G, check, thunk, render"; got != want {
			t.Errorf("ran %s, want %s", got, want)
		}
	})
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want string
	}{
		// the send's hop goes ahead of the store update that came during it,
		// as Slack's send is one task; a click's continuation runs after
		// what came before it
		{"send", UserChain(context.Background()), "G, send, send next, send store, render"},
		{"click", UserBlocking(context.Background()), "G, click, render, click store, click next"},
	} {
		l.mu.Lock()
		l.order = nil
		l.mu.Unlock()
		g := l.hold("G", true)
		click := tc.name == "click"
		l.r.Post(func(*Ctx) {
			l.note("render")
			if click {
				close(rendered)
			}
		})
		done := make(chan error, 1)
		r.CallThen(tc.ctx, "chain.send", func(_ json.RawMessage, err error) { done <- err }, tc.name)
		close(g)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		l.drain()
		if got := l.got(); got != tc.want {
			t.Errorf("%s: ran %s, want %s", tc.name, got, tc.want)
		}
	}
}

// A Call with a LeaveRunning ctx ends at the ctx's deadline even while its
// function runs, which runs on to its end, its answer dropped; without
// LeaveRunning a running Call is waited for (doCtx: what it changed, its
// caller may read next).
func TestLeaveRunningEndsARunningCall(t *testing.T) {
	r := newTest(t)
	evalString(t, r, `globalThis.spin = (ms) => { const end = Date.now() + ms; while (Date.now() < end) {} globalThis.spun = (globalThis.spun || 0) + 1; return 'done' }; 'ok'`)
	ctx, cancel := context.WithTimeout(LeaveRunning(context.Background()), 300*time.Millisecond)
	start := time.Now()
	out, err := r.Call(ctx, "spin", 2000)
	took := time.Since(start)
	cancel()
	if err == nil || took > 1500*time.Millisecond {
		t.Errorf("LeaveRunning: %s, %v after %v; want ctx's error at its deadline", out, err, took)
	}
	if got := evalString(t, r, `String(globalThis.spun)`); got != "1" { // after the call: it holds the JS thread
		t.Errorf("the call left running ran %s times, want once, to its end", got)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if out, err := r.Call(ctx, "spin", 600); err != nil || string(out) != `"done"` {
		t.Errorf("a running call without LeaveRunning: %s, %v; want its answer", out, err)
	}
}

// TestRenderProfile logs where the time of a 100-row React update goes
// (JS-side phases), to guide optimization. Not a pass/fail test.
func TestRenderProfile(t *testing.T) {
	r := newTest(t)
	root := r.NewRoot(func([]byte) {})
	err := r.Do(func(js *Ctx) error {
		el, err := js.Eval("p.js", `function L({ sel }) {
  return React.createElement('ul', null, Array.from({ length: 100 }, (_, i) => React.createElement('li', { key: i, className: i === sel ? 'sel' : '' }, 'row ' + i)));
}
globalThis.prof = () => {
  const R = __jr.reconciler, N = 50, out = {};
  const t = (name, f) => { const t0 = performance.now(); for (let i = 0; i < N; i++) f(i); out[name] = ((performance.now() - t0) / N).toFixed(3) + 'ms'; };
  t('empty loop x1e4', () => { let s = 0; for (let i = 0; i < 1e4; i++) s += i; });
  t('createElement x100', (i) => L({ sel: i }));
  const c = __jr.newContainer(9999);
  const fr = R.createContainer(c, 1, null, false, null, '', () => {}, () => {}, () => {}, null);
  R.updateContainerSync(React.createElement(L, { sel: -1 }), fr, null, null); R.flushSyncWork();
  t('update (render+commit) 1 of 100', (i) => { R.updateContainerSync(React.createElement(L, { sel: i % 100 }), fr, null, null); R.flushSyncWork(); });
  const M = React.memo(({ i, s }) => React.createElement('li', { className: s ? 'sel' : '' }, 'row ' + i));
  const L2 = ({ sel }) => React.createElement('ul', null, Array.from({ length: 100 }, (_, i) => React.createElement(M, { key: i, i, s: i === sel })));
  R.updateContainerSync(React.createElement(L2, { sel: -1 }), fr, null, null); R.flushSyncWork();
  t('update memo rows 1 of 100', (i) => { R.updateContainerSync(React.createElement(L2, { sel: i % 100 }), fr, null, null); R.flushSyncWork(); });
  t('serialize 100', () => JSON.stringify(__jr.serializeNode(c)));
  t('serialize objects only', () => __jr.serializeNode(c));
  const s = JSON.stringify(__jr.serializeNode(c));
  t('host commit call (string ' + s.length + 'B)', () => __jr.host.commit(424242, s));
  t('mount 100 fresh', (i) => { const c2 = __jr.newContainer(10000 + i); const f2 = R.createContainer(c2, 1, null, false, null, '', () => {}, () => {}, () => {}, null); R.updateContainerSync(React.createElement(L, { sel: -1 }), f2, null, null); R.flushSyncWork(); __jr.dropContainer(10000 + i); });
  t('100 DOM createElement+append', () => { const u = document.createElement('ul'); for (let i = 0; i < 100; i++) { const li = document.createElement('li'); li.className = 'x'; li.appendChild(document.createTextNode('row')); u.appendChild(li); } });
  return JSON.stringify(out, null, 1);
};
React.createElement(L, { sel: -1 })`)
		if err != nil {
			return err
		}
		return root.Render(js, el)
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Do(func(js *Ctx) error {
		v, err := js.Global().Get("prof").Call()
		if err != nil {
			return err
		}
		t.Logf("profile: %s", v.String())
		return nil
	})
}
