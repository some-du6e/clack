package slackc

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"reflect"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
)

func TestViewLifecycle(t *testing.T) {
	t.Run("DeliverSameTreeIsNothing", testDeliverSameTreeIsNothing)
	t.Run("NativeStylesLetViewsGo", testNativeStylesLetViewsGo)
	t.Run("NativeStylesHostedBounded", testNativeStylesHostedBounded)
	t.Run("ReplacedSubScopeReleasesBoxes", testReplacedSubScopeReleasesBoxes)
	t.Run("UnpatchedNoAlloc", testUnpatchedNoAlloc)
	t.Run("PropsRoundTrip", testPropsRoundTrip)
	t.Run("ParseTree", testParseTree)
	t.Run("SlotEncoding", testSlotEncoding)
	t.Run("NestedRootsKnowTheirParent", testNestedRootsKnowTheirParent)
	t.Run("EmptyRowRetriesOnce", testEmptyRowRetriesOnce)
	t.Run("OpeningWaitsForWhatChanges", testOpeningWaitsForWhatChanges)
	t.Run("PassThrough", testPassThrough)
	t.Run("TreeShapeHasNoContent", testTreeShapeHasNoContent)
	t.Run("UnchangedRowNotRenderedAgain", testUnchangedRowNotRenderedAgain)
	t.Run("PropsHashIsHashProps", testPropsHashIsHashProps)
	t.Run("RefreshSlotsSkipsTheMessage", testRefreshSlotsSkipsTheMessage)
}

// JS committing a root again with the same output (React re-rendering it
// for nothing: a portal under it mounted or unmounted, a context update)
// is not a new tree: no rebuilt boxes (hover states and scroll offsets
// would start over), no frame. A message list with plugins did this all
// the time once rows were idle (Karim, alpha.24: "stuff is still spazzing
// out").
func testDeliverSameTreeIsNothing(t *testing.T) {
	var frames atomic.Int64
	prev := CurrentEnv()
	e := prev
	e.Invalidate = func() { frames.Add(1) }
	Init(e)
	t.Cleanup(func() { Init(prev) })
	const root = 1 << 40
	in := &inst{root: root, name: "MessageWrapper", view: NewView(root), slots: map[string]int64{}}
	rootsMu.Lock()
	roots[root] = in
	rootsMu.Unlock()
	t.Cleanup(func() { rootsMu.Lock(); delete(roots, root); rootsMu.Unlock() })

	tree := []byte(`[{"t":"div","k":1,"p":{"className":"x-wrap"},"c":[{"t":"@","n":"MessageWrapper","k":2}]}]`)
	if err := Deliver(root, tree); err != nil {
		t.Fatal(err)
	}
	first := in.tree.Load()
	if first == nil || frames.Load() != 1 {
		t.Fatalf("first delivery: tree %v, %d frames asked", first, frames.Load())
	}
	for i := 0; i < 5; i++ {
		_ = Deliver(root, append([]byte(nil), tree...))
	}
	if in.tree.Load() != first || frames.Load() != 1 {
		t.Errorf("the same tree again: replaced %v, %d frames asked (want the first kept, 1 frame)", in.tree.Load() != first, frames.Load())
	}
	changed := []byte(`[{"t":"div","k":1,"p":{"className":"x-wrap x-new"},"c":[{"t":"@","n":"MessageWrapper","k":2}]}]`)
	_ = Deliver(root, changed)
	if in.tree.Load() == first || frames.Load() != 2 {
		t.Errorf("a changed tree: replaced %v, %d frames asked", in.tree.Load() != first, frames.Load())
	}
}

// Two panes drawing the same patched component under the same "$key" with
// props of their own (a reply also sent to the channel: the channel's list
// and the thread pane both draw its MessageWrapper, viewContext and $pane
// differing) each get a root, as Slack's two React subtrees each have a
// component. Sharing one, the panes sent JS their props in turn and it
// rendered again every frame. The same pane drawn by two windows gets a
// root per window too.

// paneCards draws Card key k in pane (outside any when ""), with props
// that differ by pane.
func paneCards(gtx layout.Context, pane, k string) {
	defer EndPane(Pane(pane))
	Render(gtx, "Card", Props{"$key": k, "card": k, "viewContext": "in " + pane}, func(gtx layout.Context, p Props) layout.Dimensions {
		return layout.Dimensions{Size: image.Pt(100, 40)}
	})
}

func TestPanesHaveRootsOfTheirOwn(t *testing.T) {
	b, at := sweepEnv(t)
	frame := func() {
		LockFrame()
		defer UnlockFrame()
		gtx := cardCtx(at)
		Frame(gtx)
		paneCards(gtx, "C1", "1700000000.000200")
		paneCards(gtx, "C1/1700000000.000100", "1700000000.000200")
		at = at.Add(20 * time.Millisecond)
	}
	for i := 0; i < 3; i++ {
		frame()
	}
	roots := map[uint64]bool{}
	for _, r := range b.renders {
		roots[r.root] = true
	}
	if len(roots) != 2 || len(b.renders) != 2 {
		t.Fatalf("two panes drawing Card under one $key: %d renders into roots %v; want one render each into a root per pane", len(b.renders), roots)
	}
	for r := range roots {
		if err := Deliver(r, []byte(cardTree)); err != nil {
			t.Fatal(err)
		}
	}
	n := len(b.renders)
	for i := 0; i < 30; i++ {
		frame()
	}
	if k := len(b.renders) - n; k != 0 {
		t.Errorf("nothing changed and the two panes sent JS %d renders over 30 frames; want 0", k)
	}
	if len(b.unmounted) != 0 {
		t.Errorf("roots unmounted while both panes draw them: %v", b.unmounted)
	}

	// the pane in the main window and in another: a root each
	var w SubWindow
	n = len(b.renders)
	for i := 0; i < 3; i++ {
		LockFrame()
		gtx := cardCtx(at)
		restore := w.Frame(gtx, "p-huddle_window", color.NRGBA{A: 0xff})
		paneCards(gtx, "C1", "1700000000.000200")
		restore()
		UnlockFrame()
		frame()
	}
	fresh := map[uint64]bool{}
	for _, r := range b.renders[n:] {
		if roots[r.root] {
			t.Errorf("the other window drew the pane into the main window's root %d", r.root)
		}
		fresh[r.root] = true
	}
	if len(fresh) != 1 {
		t.Errorf("the pane drawn in a second window rendered into roots %v; want one of its own", fresh)
	}
	w.Close()
	closing.Wait()
	for r := range fresh {
		if !b.gone(r) {
			t.Errorf("the second window closed and its root %d is still mounted (unmounted %v)", r, b.unmounted)
		}
	}
	for r := range roots {
		if b.gone(r) {
			t.Errorf("the second window closing unmounted the main window's root %d", r)
		}
	}

	// outside a pane, the drawing window doesn't key (HuddleMiniPanel is
	// one root the dock and the presenter panel draw:
	// TestRootSharedByTwoWindowsOutlivesOneClosing)
	if curPane != "" {
		t.Errorf("a pane outlived its EndPane: %q", curPane)
	}
}

// RemountKeyedIn drops one pane's roots for a key and leaves another
// pane's with the same key: a composer whose box vanished remounts its own
// plugin roots, not the other composer's of the same thread (the thread
// pane's and a Threads view card's), which may be holding a send.
func TestRemountKeyedInPane(t *testing.T) {
	b, at := sweepEnv(t)
	const key = "C1/1700000000.000100"
	frame := func() {
		LockFrame()
		defer UnlockFrame()
		gtx := cardCtx(at)
		Frame(gtx)
		paneCards(gtx, "C1/1700000000.000100", key)
		paneCards(gtx, "threads:C1/1700000000.000100", key)
		at = at.Add(20 * time.Millisecond)
	}
	frame()
	byPane := map[string]uint64{}
	for k, in := range insts {
		if k.key == key {
			byPane[k.pane] = in.root
		}
	}
	if len(byPane) != 2 {
		t.Fatalf("roots by pane %v; want one in each", byPane)
	}
	if n := RemountKeyedIn(key, "threads:C1/1700000000.000100"); n != 1 {
		t.Errorf("RemountKeyedIn dropped %d instances; want the one in its pane", n)
	}
	if !b.gone(byPane["threads:C1/1700000000.000100"]) || b.gone(byPane["C1/1700000000.000100"]) {
		t.Errorf("unmounted %v: want the card's root only (card %d, pane %d)", b.unmounted, byPane["threads:C1/1700000000.000100"], byPane["C1/1700000000.000100"])
	}
}

// The JS runtime lost its roots: RemountAll drops them all, an empty tree
// still on its way for one is ignored, the native draws until JS answers,
// and the fresh root's tree installs as any other.
func TestRemountAll(t *testing.T) {
	b, at := sweepEnv(t)
	natives := 0
	frame := func() {
		LockFrame()
		defer UnlockFrame()
		gtx := cardCtx(at)
		Frame(gtx)
		for _, k := range []string{"c1", "c2"} {
			Render(gtx, "Card", Props{"$key": k, "card": k}, func(gtx layout.Context, p Props) layout.Dimensions {
				natives++
				return layout.Dimensions{Size: image.Pt(100, 40)}
			})
		}
		at = at.Add(20 * time.Millisecond)
	}
	deliver := func(root uint64, tree string) {
		if err := Deliver(root, []byte(tree)); err != nil {
			t.Fatal(err)
		}
	}
	frame()
	old := map[string]uint64{"c1": b.root["c1"], "c2": b.root["c2"]}
	deliver(old["c1"], "[]")
	deliver(old["c2"], "[]")
	natives = 0
	frame()
	if natives != 0 {
		t.Fatalf("%d natives drew under empty trees; want none", natives)
	}

	LockFrame()
	n := RemountAll()
	UnlockFrame()
	if n != 2 || !b.gone(old["c1"]) || !b.gone(old["c2"]) {
		t.Fatalf("RemountAll dropped %d, unmounted %v; want both of %v", n, b.unmounted, old)
	}
	deliver(old["c1"], "[]")
	frame()
	deliver(old["c2"], "[]")
	frame()
	if natives != 4 {
		t.Errorf("%d natives drew over 2 frames before JS answered; want 4", natives)
	}
	renders := len(b.renders)
	for _, k := range []string{"c1", "c2"} {
		if b.root[k] == old[k] {
			t.Errorf("%s kept its root %d", k, old[k])
		}
		deliver(b.root[k], cardTree)
	}
	natives = 0
	frame()
	if natives < 2 || len(b.renders) != renders {
		t.Errorf("with the fresh roots' trees: %d natives, %d more renders; want 2 or more (a measure pass) and 0", natives, len(b.renders)-renders)
	}
}

// A component kept for a plugin draws its native inside the reserved
// insets, at full size, until released; then it fills the space again.
func TestReservedSlot(t *testing.T) {
	t.Cleanup(func() { UnreserveAll() })
	var got layout.Constraints
	native := func(_ struct{}, gtx layout.Context, _ Props) layout.Dimensions {
		got = gtx.Constraints
		return layout.Dimensions{Size: gtx.Constraints.Max}
	}
	frame := func() layout.Dimensions {
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2}, Constraints: layout.Exact(image.Pt(800, 600))}
		return Component(gtx, "RenderedViewContents", struct{}{}, nil, native)
	}
	SetReserved(map[string]Insets{"RenderedViewContents": {T: 40}, "Zero": {}})
	if d := frame(); d.Size != image.Pt(800, 600) {
		t.Fatalf("reserved component reports %v, want its full 800x600", d.Size)
	}
	if got.Max != image.Pt(800, 600-80) {
		t.Fatalf("native drew in %v, want 800x520 (40 dp at 2 px/dp kept free)", got.Max)
	}
	UnreserveAll()
	frame()
	if got.Max != image.Pt(800, 600) {
		t.Fatalf("after release the native drew in %v, want 800x600", got.Max)
	}
	if reserved.Load() != nil {
		t.Fatal("a zero inset was kept")
	}
}

// hostedUnder counts cached native elements whose ancestry reaches v.
func hostedUnder(v *View) int {
	nsMu.Lock()
	defer nsMu.Unlock()
	n := 0
	for _, m := range []map[nsKey]*nativeStyle{nsCache, nsPrev} {
		for _, ns := range m {
			if ns.el.view == v {
				n++
			}
		}
	}
	return n
}

// A cached native element under a view's box holds that box, and through
// it the tree and the View: a restyle (every new tree) and a Close drop it.
func testNativeStylesLetViewsGo(t *testing.T) {
	defer func() { stack = stack[:0] }()
	SetStyle("test:retention", `.c-outer .c-inner { color: red }`)
	defer RemoveStyle("test:retention")
	g := ctx()
	outer, inner := Class("c-outer"), Class("c-inner")
	v := NewView(9100)
	draw := func(key uint64) {
		b := &box{v: v, kind: kElem, n: &Node{T: "div"}}
		st := css.Initial(cssEnv().Fg)
		pushHost(b, &st, 0, key)
		o := outer.Enter(g, 0, 0)
		i := inner.Enter(g, 0, 0) // nested: reaches the box through outer
		i.Leave()
		o.Leave()
		popHost()
	}
	draw(9100)
	if n := hostedUnder(v); n != 2 {
		t.Fatalf("%d cached elements under the view, want 2", n)
	}
	v.restyle()
	if n := hostedUnder(v); n != 0 {
		t.Errorf("after a restyle: %d cached elements still hold the old tree", n)
	}
	draw(9101)
	v.Close()
	if n := hostedUnder(v); n != 0 {
		t.Errorf("after Close: %d cached elements still hold the view", n)
	}
}

// A view that never restyles doesn't grow its list without bound.
func testNativeStylesHostedBounded(t *testing.T) {
	v := NewView(9102)
	defer v.dropHosted()
	nsMu.Lock()
	for i := 0; i < 3*maxNativeStyles; i++ {
		v.host(nsKey{parent: uint64(i)})
	}
	n := len(v.hosted)
	nsMu.Unlock()
	if n > maxNativeStyles {
		t.Errorf("%d keys listed, want at most %d", n, maxNativeStyles)
	}
}

// A new tree keeps a replaced sub scope's address (its pointer tag), not
// the boxes it laid out.
func testReplacedSubScopeReleasesBoxes(t *testing.T) {
	v := NewView(9103)
	host := &box{v: v, kind: kElem, n: &Node{T: "div", K: 7}}
	sc := v.sub(subKey{b: host, kind: 1}, host, nil)
	sc.boxes = []*box{{v: v}}
	sc.root.lk = sc.boxes
	v.setTree(nil)
	if sc.boxes != nil || sc.root.lk != nil || sc.host != nil {
		t.Error("the replaced tree's scope still holds its boxes")
	}
	if got := v.sub(subKey{b: host, kind: 1}, host, nil); got != sc {
		t.Error("the new tree's scope isn't at the old one's address")
	}
}

type row struct{ n int }

func (r *row) props() Props { return Props{"n": r.n} }
func (r *row) native(gtx layout.Context, p Props) layout.Dimensions {
	r.n++
	return layout.Dimensions{}
}

func nativeFn(gtx layout.Context, p Props) layout.Dimensions { return layout.Dimensions{} }

func ctx() layout.Context { return layout.Context{Ops: new(op.Ops)} }

// The unpatched paths must not allocate: owners call them for every
// widget, every frame.
func testUnpatchedNoAlloc(t *testing.T) {
	gtx := ctx()
	r := &row{}
	if n := testing.AllocsPerRun(1000, func() { Render(gtx, "MessageSender", nil, nativeFn) }); n != 0 {
		t.Errorf("Render: %v allocs", n)
	}
	if n := testing.AllocsPerRun(1000, func() { Component(gtx, "MessageSender", r, (*row).props, (*row).native) }); n != 0 {
		t.Errorf("Component: %v allocs", n)
	}
	x := 3
	if n := testing.AllocsPerRun(1000, func() {
		RenderLazy(gtx, "MessageSender", func() Props { return Props{"x": x} }, nativeFn)
	}); n != 0 {
		t.Errorf("RenderLazy: %v allocs", n)
	}
	// Some other component patched: still free for this one.
	SetPatched([]string{"Reaction"})
	defer SetPatched(nil)
	if n := testing.AllocsPerRun(1000, func() { Component(gtx, "MessageSender", r, (*row).props, (*row).native) }); n != 0 {
		t.Errorf("Component, other name patched: %v allocs", n)
	}
	if Patched("MessageSender") || !Patched("Reaction") {
		t.Error("Patched")
	}
}

func testPropsRoundTrip(t *testing.T) {
	called := false
	p := Props{"channelId": "C1", "memberCount": 3, "onClick": func() { called = true }, "nested": Props{"a": []any{1.0, "b"}}, "$key": "k"}
	slots := map[string]int64{}
	js := encodeProps(p, slots)
	got, err := DecodeProps(js)
	if err != nil {
		t.Fatal(err)
	}
	if got.StrOr("channelId", "") != "C1" || got.IntOr("memberCount", 0) != 3 || got.Has("$key") {
		t.Fatalf("decoded %s → %#v", js, got)
	}
	got.Invoke("onClick")
	if !called {
		t.Fatal("go func did not survive the round trip")
	}
	if hashProps(p) != hashProps(Props{"$key": "other", "channelId": "C1", "memberCount": 3, "onClick": func() {}, "nested": Props{"a": []any{1.0, "b"}}}) {
		t.Fatal("hash should ignore $key and closure identity")
	}
	releaseSlots(slots)
}

func testParseTree(t *testing.T) {
	nodes, err := ParseTree([]byte(`[{"t":"div","k":1,"p":{"className":"a b","style":{"marginLeft":4},"data-qa":"x"},"on":{"click":1},"c":["hi",{"t":"#","v":"there"},[{"t":"span","k":2}],{"t":"@","n":"Original","k":3,"p":{"fn":{"$fn":9},"tip":{"$el":[{"t":"#","v":"tip"}]}}}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	d := nodes[0]
	if d.T != "div" || len(d.Class) != 2 || d.On["click"] != 1 || len(d.C) != 4 {
		t.Fatalf("%+v", d)
	}
	if v, _ := d.AttrString("data-qa"); v != "x" {
		t.Fatal("attr")
	}
	at := d.C[3]
	if _, ok := at.P["fn"].(JSFunc); !ok {
		t.Fatalf("fn: %#v", at.P["fn"])
	}
	if e, ok := at.P.Elem("tip"); !ok || len(e.Nodes) != 1 || e.Nodes[0].V != "tip" {
		t.Fatalf("tip: %#v", at.P["tip"])
	}
	if d.C[2].parent != d || d.C[2].index != 0 || d.C[3].index != 1 || d.C[3].nsib != 2 {
		t.Fatal("sibling index")
	}
}

func BenchmarkRenderUnpatched(b *testing.B) {
	gtx := ctx()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Render(gtx, "MessageSender", nil, nativeFn)
	}
}

func BenchmarkComponentUnpatched(b *testing.B) {
	gtx := ctx()
	r := &row{}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Component(gtx, "MessageSender", r, (*row).props, (*row).native)
	}
}

func BenchmarkComponentOtherPatched(b *testing.B) {
	gtx := ctx()
	r := &row{}
	SetPatched([]string{"Reaction"})
	defer SetPatched(nil)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Component(gtx, "MessageSender", r, (*row).props, (*row).native)
	}
}

// BenchmarkNativeDirect is the baseline: calling the widget directly.
func BenchmarkNativeDirect(b *testing.B) {
	gtx := ctx()
	r := &row{}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		r.native(gtx, nil)
	}
}

func BenchmarkStyledUnstyled(b *testing.B) {
	gtx := ctx()
	d := Class("c-message_kit__message")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		s := d.Enter(gtx, 0, 0)
		s.Wrap(gtx, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{} })
		s.Leave()
	}
}

func testSlotEncoding(t *testing.T) {
	slots := map[string]int64{}
	drew := ""
	p := Props{"children": []any{Child("MessageSender", Props{"isInteractive": true}, func(gtx layout.Context, p Props) layout.Dimensions {
		drew = p.StrOr("x", "native")
		return layout.Dimensions{}
	}), "text"}}
	js := encodeProps(p, slots)
	var enc struct {
		Children []json.RawMessage `json:"children"`
	}
	if err := json.Unmarshal(js, &enc); err != nil || len(enc.Children) != 2 {
		t.Fatalf("%s: %v", js, err)
	}
	var sl struct {
		ID int64  `json:"$slot"`
		N  string `json:"n"`
	}
	json.Unmarshal(enc.Children[0], &sl)
	if sl.N != "MessageSender" || sl.ID == 0 {
		t.Fatalf("slot encoding %s", js)
	}
	nodes, err := ParseTree([]byte(`{"t":"@","n":"MessageSender","k":5,"p":{"$slot":` + strconv.FormatInt(sl.ID, 10) + `,"x":"plugin"}}`))
	if err != nil {
		t.Fatal(err, string(js))
	}
	s, ok := SlotOf(nodes[0])
	if !ok || s.Name != "MessageSender" {
		t.Fatalf("slot lookup failed for %s", js)
	}
	s.Native(ctx(), nodes[0].P)
	if drew != "plugin" {
		t.Fatalf("drew %q", drew)
	}
	releaseSlots(slots)
}

type nestBridge struct {
	rendered []string
	nested   []struct {
		root, parent uint64
		parentK      int64
		name         string
	}
}

func (b *nestBridge) Render(root uint64, name string, props []byte) {
	b.rendered = append(b.rendered, name)
}
func (b *nestBridge) RenderFn(root uint64, fn int64, args []byte)          {}
func (b *nestBridge) Unmount(root uint64)                                  {}
func (b *nestBridge) Dispatch(target int64, event []byte)                  {}
func (b *nestBridge) Call(fn int64, args []byte, done func([]byte, error)) {}
func (b *nestBridge) SetRects(rects map[int64][4]float32)                  {}
func (b *nestBridge) SetViewport(w, h, dpr float32, dark bool)             {}
func (b *nestBridge) RenderIn(root, parent uint64, parentK int64, name string, props []byte) {
	b.nested = append(b.nested, struct {
		root, parent uint64
		parentK      int64
		name         string
	}{root, parent, parentK, name})
}

// testNestedRootsKnowTheirParent: a patched component drawn by the native
// behind another patched component's <Original> is rendered inside that
// parent (RenderIn with the parent root and the "@" node), so React
// context from the parent's patch reaches it; top-level ones use Render.
func testNestedRootsKnowTheirParent(t *testing.T) {
	nb := &nestBridge{}
	SetBridge(nb)
	SetPatched([]string{"MessageWrapper", "MessageText"})
	t.Cleanup(func() { Reset(); SetBridge(nil) })

	inner := func(gtx layout.Context, p Props) layout.Dimensions { return layout.Dimensions{} }
	row := func(gtx layout.Context, p Props) layout.Dimensions {
		return Render(gtx, "MessageText", Props{"$key": "1.1", "msg": Props{"ts": "1.1"}}, inner)
	}
	gtx := ctx()
	gtx.Constraints.Max = image.Pt(400, 400)
	Render(gtx, "MessageWrapper", Props{"$key": "1.1"}, row)
	Render(gtx, "MessageWrapper", Props{"$key": "1.1"}, row)
	// Until the parent's tree arrives its native draws directly, and the
	// child, whose place is under a node of that tree, isn't mounted: at
	// the top level it would be thrown away once the parent answers.
	if !reflect.DeepEqual(nb.rendered, []string{"MessageWrapper"}) || len(nb.nested) != 0 || len(insts) != 1 {
		t.Fatalf("while the parent has no tree: top-level %v, nested %+v, %d instances; want only MessageWrapper", nb.rendered, nb.nested, len(insts))
	}
	if awaitingParent != 0 {
		t.Fatalf("awaitingParent is %d after the frame", awaitingParent)
	}
	var parent uint64
	for r, in := range roots {
		if in.name == "MessageWrapper" {
			parent = r
		}
	}
	if err := Deliver(parent, []byte(`{"t":"div","k":1,"c":[{"t":"@","n":"MessageWrapper","k":7,"p":{"$key":"1.1"}}]}`)); err != nil {
		t.Fatal(err)
	}
	Render(gtx, "MessageWrapper", Props{"$key": "1.1"}, row)
	if len(nb.nested) != 1 || nb.nested[0].name != "MessageText" || nb.nested[0].parent != parent || nb.nested[0].parentK != 7 {
		t.Fatalf("nested renders %+v (parent root %d)", nb.nested, parent)
	}
	if len(nb.rendered) != 1 {
		t.Errorf("top-level renders %v; want the parent's one", nb.rendered)
	}
	if curRender != nil {
		t.Error("render context leaked past the parent's layout")
	}
}

func testEmptyRowRetriesOnce(t *testing.T) {
	for _, name := range []string{"Message", "ConnectedChannel", "ActivityItem", "Reaction"} {
		t.Run(name, func(t *testing.T) {
			b := &nestBridge{}
			SetBridge(b)
			SetPatched([]string{name})
			t.Cleanup(func() { Reset(); SetBridge(nil); delete(blankRows, name) })
			g := ctx()
			g.Constraints.Max = image.Pt(400, 400)
			draw := func() { Render(g, name, Props{"$key": "row"}, nativeFn) }
			draw()
			for _, in := range insts {
				if err := Deliver(in.root, []byte("[]")); err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < 5; i++ {
				draw()
			}
			want := 2
			if name == "Reaction" {
				want = 1
			}
			if len(b.rendered) != want {
				t.Fatalf("rendered %v, want %d calls", b.rendered, want)
			}
		})
	}
}

// A plugin's patched roots stay mounted while their window still draws
// them. slackc used to sweep every root not drawn for 5 s against
// whichever frame ran, before that frame drew anything: a window that sat
// without a frame (unfocused, no caret blinking) came back to every root
// unmounted and mounted again (plugin state lost, the native drawn until
// JS answered: Show Real User's names flashed back to the relay bot), and
// the huddle window's frames swept the main window's roots while it sat
// still. Each window's own frames age the roots it drew now (frame.go).

// keyBridge records the root each Card (by its card prop: JS never gets
// "$key") last rendered into, and the roots unmounted.
type keyBridge struct {
	recBridge
	root map[string]uint64
}

func (b *keyBridge) Render(root uint64, name string, props []byte) {
	b.recBridge.Render(root, name, props)
	var p struct {
		Card string `json:"card"`
	}
	_ = json.Unmarshal(props, &p)
	b.root[p.Card] = root
}

func (b *keyBridge) gone(root uint64) bool {
	for _, r := range b.unmounted {
		if r == root {
			return true
		}
	}
	return false
}

// sweepEnv patches Card with a keyBridge. The clock starts an hour from
// now, past every frame other tests drew, and the main window's clock
// starts over (as in a fresh process), so no earlier frame's time holds a
// sweep back: a window sweeps at most every 2 s.
func sweepEnv(t *testing.T) (*keyBridge, time.Time) {
	t.Helper()
	Reset()
	fresh := func() { mainClock.now, mainClock.swept = time.Time{}, time.Time{} }
	fresh()
	b := &keyBridge{root: map[string]uint64{}}
	SetBridge(b)
	SetPatched([]string{"Card"})
	t.Cleanup(func() { Reset(); SetBridge(nil); SetPatched(nil); fresh() })
	return b, time.Now().Add(time.Hour)
}

// cardTree is a plugin's tree for a Card: a div around its <Original>.
const cardTree = `[{"t":"div","k":1,"c":[{"t":"@","n":"Card","k":2}]}]`

func cardCtx(at time.Time) layout.Context {
	return layout.Context{Ops: new(op.Ops), Now: at, Constraints: layout.Exact(image.Pt(400, 300))}
}

// cards draws the patched Card of each key, as their owners do every frame.
func cards(gtx layout.Context, keys []string) {
	for _, k := range keys {
		Render(gtx, "Card", Props{"$key": k, "card": k}, func(gtx layout.Context, p Props) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(100, 40)}
		})
	}
}

// mainFrame is one frame of the main window at at (the ui root's Frame,
// then its layout, under the frame lock), drawing the Cards keys.
func mainFrame(at time.Time, keys ...string) {
	LockFrame()
	defer UnlockFrame()
	gtx := cardCtx(at)
	Frame(gtx)
	cards(gtx, keys)
}

// subWinFrame is one frame of the secondary window w (the huddle window's
// loop) at at, drawing the Cards keys.
func subWinFrame(w *SubWindow, at time.Time, keys ...string) {
	LockFrame()
	defer UnlockFrame()
	gtx := cardCtx(at)
	restore := w.Frame(gtx, "p-multi_view_window p-huddle_window", color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff})
	cards(gtx, keys)
	restore()
}

// draws is how many windows' draws the Card key keeps (frame lock).
func draws(key string) int {
	LockFrame()
	defer UnlockFrame()
	for k, in := range insts {
		if k.key == key {
			return len(in.draws)
		}
	}
	return -1
}

// The main window draws two patched Cards, then sits 10 s without a frame
// (unfocused: no caret blinking, nothing animating). Its first frames back
// draw the roots it had: none unmounted or rendered again, and their trees
// still there.
func TestIdleWindowKeepsPatchedRoots(t *testing.T) {
	b, at := sweepEnv(t)
	for i := 0; i < 10; i++ {
		mainFrame(at, "c1", "c2")
		at = at.Add(20 * time.Millisecond)
	}
	r1, r2 := b.root["c1"], b.root["c2"]
	if r1 == 0 || r2 == 0 {
		t.Fatalf("no render reached the bridge: %v", b.root)
	}
	for _, r := range []uint64{r1, r2} {
		if err := Deliver(r, []byte(cardTree)); err != nil {
			t.Fatal(err)
		}
	}
	mainFrame(at, "c1", "c2")
	renders := len(b.renders)
	at = at.Add(10 * time.Second) // no frame
	for i := 0; i < 5; i++ {
		mainFrame(at, "c1", "c2")
		at = at.Add(20 * time.Millisecond)
	}
	if len(b.unmounted) != 0 {
		t.Errorf("after 10 s without a frame, the next frames unmounted roots %v (c1 %d, c2 %d); the window still draws them", b.unmounted, r1, r2)
	}
	if b.root["c1"] != r1 || b.root["c2"] != r2 || len(b.renders) != renders {
		t.Errorf("after 10 s without a frame the Cards rendered again (%d renders, roots %v; were c1 %d, c2 %d): mounted afresh", len(b.renders)-renders, b.root, r1, r2)
	}
	for _, k := range []string{"c1", "c2"} {
		if s := KeyedTrees(k); s != "Card: 2 nodes" {
			t.Errorf("%s after the idle window's next frames: %s; want its plugin tree (2 nodes)", k, s)
		}
	}
}

// A root its window stopped drawing (scrolled away, closed) still goes
// once the window has drawn frames without it for 5 s; one scrolled back
// within seconds keeps its root.
func TestUndrawnPatchedRootsUnmount(t *testing.T) {
	b, at := sweepEnv(t)
	frames := func(n int, keys ...string) {
		for i := 0; i < n; i++ {
			mainFrame(at, keys...)
			at = at.Add(20 * time.Millisecond)
		}
	}
	frames(5, "kept", "away")
	kept, away := b.root["kept"], b.root["away"]
	frames(150, "kept") // 3 s scrolled away
	frames(5, "kept", "away")
	if b.root["away"] != away || b.gone(away) {
		t.Fatalf("a Card scrolled away for 3 s came back in root %d (was %d, unmounted %v); want the same root", b.root["away"], away, b.unmounted)
	}
	frames(400, "kept") // 8 s
	if !b.gone(away) {
		t.Errorf("a Card the window hasn't drawn for 8 s of frames is still mounted (unmounted %v, want %d)", b.unmounted, away)
	}
	if b.gone(kept) {
		t.Errorf("the Card drawn every frame was unmounted (%v)", b.unmounted)
	}
}

// During a huddle the call window draws frames while the main window sits
// still: the main window's roots stay, and its next frame finds them as
// it left them. Each window's frames sweep its own undrawn roots, never
// the other window's.
func TestOtherWindowsFramesKeepPatchedRoots(t *testing.T) {
	b, at := sweepEnv(t)
	var huddle SubWindow
	for i := 0; i < 5; i++ {
		mainFrame(at, "main")
		subWinFrame(&huddle, at, "call", "caption")
		at = at.Add(20 * time.Millisecond)
	}
	main, call, caption := b.root["main"], b.root["call"], b.root["caption"]
	if main == 0 || call == 0 || caption == 0 {
		t.Fatalf("no render reached the bridge: %v", b.root)
	}
	// 10 s of call window frames, the caption gone; the main window draws none
	for i := 0; i < 100; i++ {
		subWinFrame(&huddle, at, "call")
		at = at.Add(100 * time.Millisecond)
	}
	if b.gone(main) {
		t.Errorf("the call window's frames unmounted the still main window's root (unmounted %v)", b.unmounted)
	}
	if b.gone(call) {
		t.Errorf("the call window unmounted the root it draws every frame (unmounted %v)", b.unmounted)
	}
	if !b.gone(caption) {
		t.Errorf("the call window's caption, undrawn for 10 s of its frames, is still mounted (unmounted %v)", b.unmounted)
	}
	renders := len(b.renders)
	mainFrame(at, "main")
	if b.root["main"] != main || len(b.renders) != renders {
		t.Errorf("the main window's next frame mounted its Card afresh (root %d, was %d)", b.root["main"], main)
	}
	// and the other way round: 10 s of main window frames, the call window still
	for i := 0; i < 100; i++ {
		mainFrame(at, "main")
		at = at.Add(100 * time.Millisecond)
	}
	if b.gone(call) || b.gone(main) {
		t.Errorf("the main window's frames unmounted a root (unmounted %v; call %d, main %d)", b.unmounted, call, main)
	}
	subWinFrame(&huddle, at, "call")
	if b.root["call"] != call {
		t.Errorf("the call window's next frame mounted its Card afresh (root %d, was %d)", b.root["call"], call)
	}
}

// A closed window's roots go with it, at once: not at another window's
// next sweep, which a hidden or minimized main window never runs (it
// draws no frames), while the closed window's plugin roots ran on in JS.
// The roots of windows still open stay.
func TestClosedSubWindowRootsUnmount(t *testing.T) {
	b, at := sweepEnv(t)
	var huddle, panel SubWindow
	mainFrame(at, "main")
	subWinFrame(&huddle, at, "call")
	subWinFrame(&panel, at, "presenter")
	call, presenter, main := b.root["call"], b.root["presenter"], b.root["main"]
	huddle.Close()
	huddle.Close() // once is enough
	closing.Wait() // and no window draws a frame meanwhile
	if !b.gone(call) {
		t.Errorf("the closed call window's root is still mounted with no frame since (unmounted %v, want %d)", b.unmounted, call)
	}
	if b.gone(presenter) || b.gone(main) {
		t.Errorf("closing the call window unmounted another window's root (unmounted %v; presenter %d, main %d)", b.unmounted, presenter, main)
	}
	if n := len(b.unmounted); n != 1 {
		t.Errorf("closing the call window unmounted %d roots (%v), want 1", n, b.unmounted)
	}
}

// HuddleMiniPanel is one root that two windows draw: the main window's
// dock and the presenter panel (same key). While the main window draws
// rarely (unfocused) the panel draws it every 500 ms, then closes (Stop
// sharing). The main window's next frame sweeps first, and the root is
// still the dock's: it isn't unmounted and mounted again. Once neither
// window draws it, it goes.
func TestRootSharedByTwoWindowsOutlivesOneClosing(t *testing.T) {
	b, at := sweepEnv(t)
	var panel SubWindow
	for i := 0; i < 2; i++ {
		mainFrame(at, "mini")
		subWinFrame(&panel, at, "mini")
		at = at.Add(20 * time.Millisecond)
	}
	mini := b.root["mini"]
	if mini == 0 {
		t.Fatalf("no render reached the bridge: %v", b.root)
	}
	for i := 0; i < 20; i++ {
		if i == 5 {
			mainFrame(at, "mini") // the main window's one frame meanwhile
		}
		subWinFrame(&panel, at, "mini")
		at = at.Add(500 * time.Millisecond)
	}
	panel.Close()
	closing.Wait()
	if b.gone(mini) {
		t.Fatalf("the presenter panel closed and the main window's dock root went with it (unmounted %v)", b.unmounted)
	}
	renders := len(b.renders)
	for i := 0; i < 3; i++ {
		mainFrame(at, "mini")
		at = at.Add(20 * time.Millisecond)
	}
	if b.gone(mini) || b.root["mini"] != mini || len(b.renders) != renders {
		t.Errorf("the presenter panel closed and the main window's dock root was unmounted and mounted again (unmounted %v, root %d, was %d)", b.unmounted, b.root["mini"], mini)
	}
	// screen share after screen share: each panel's draw goes when it closes
	for share := 0; share < 3; share++ {
		var p SubWindow
		subWinFrame(&p, at, "mini")
		mainFrame(at, "mini")
		at = at.Add(20 * time.Millisecond)
		if n := draws("mini"); n != 2 {
			t.Fatalf("share %d: the root keeps %d windows' draws while the dock and the panel draw it, want 2", share, n)
		}
		p.Close()
		closing.Wait()
		if n := draws("mini"); n != 1 {
			t.Errorf("share %d: the root keeps %d windows' draws after the panel closed, want 1 (the dock's): closed windows pile up", share, n)
		}
	}
	for i := 0; i < 80; i++ {
		mainFrame(at)
		at = at.Add(100 * time.Millisecond)
	}
	if !b.gone(mini) {
		t.Errorf("neither window draws the root and it's still mounted (unmounted %v, want %d)", b.unmounted, mini)
	}
}

// The tree log carries the shape only: no text, no prop values.
func testTreeShapeHasNoContent(t *testing.T) {
	nodes, err := ParseTree([]byte(`[{"t":"span","k":1,"p":{"className":"taut-reactors","title":"secret title"},"c":[{"t":"#","v":"secret text"},{"t":"@","n":"Emoji","k":2,"p":{"emoji":"eyes","size":16}}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	got := TreeShape(nodes)
	if got != "span.taut-reactors{title}>(# @Emoji{emoji,size})" {
		t.Errorf("TreeShape = %q", got)
	}
}

// What a patched row costs on a frame where nothing changed (Karim's
// freeze reports of 2026-11-15: the UI goroutine inside renderPatched for
// every row scrolling by): JS isn't asked again, the message's hash isn't
// recomputed, and the Go func slots are refreshed without walking the
// message.

// bigMsg is a message's props the way messages builds them: blocks,
// reactions, files.
func bigMsg(ts string) Props {
	var blocks []any
	for i := 0; i < 20; i++ {
		blocks = append(blocks, Props{"type": "rich_text", "block_id": fmt.Sprint(i), "elements": []any{
			Props{"type": "rich_text_section", "elements": []any{Props{"type": "text", "text": "some words in a section"}}},
		}})
	}
	var rx []any
	for i := 0; i < 8; i++ {
		rx = append(rx, Props{"name": fmt.Sprint("e", i), "count": 3, "users": []any{"U1", "U2", "U3"}})
	}
	return Props{"type": "message", "ts": ts, "user": "U1", "text": "hello", "blocks": blocks, "reactions": rx,
		"files": []any{Props{"id": "F1", "name": "a.png"}}}
}

func testUnchangedRowNotRenderedAgain(t *testing.T) {
	nb := &nestBridge{}
	SetBridge(nb)
	SetPatched([]string{"MessageWrapper"})
	t.Cleanup(func() { Reset(); SetBridge(nil) })
	gtx := ctx()
	gtx.Constraints.Max = image.Pt(400, 400)
	msg := bigMsg("1.1")
	clicks := 0
	frame := func(m Props) {
		// new props every frame, as a row's props func builds them, around
		// the row's cached message props and a fresh closure
		p := Props{"$key": "1.1", "msg": m, "viewContext": "message_pane", "onClick": func() { clicks++ },
			"children": []any{Child("MessageText", Props{"$key": "1.1", "msg": m}, nativeFn)}}
		Render(gtx, "MessageWrapper", p, nativeFn)
	}
	for i := 0; i < 100; i++ {
		frame(msg)
	}
	if len(nb.rendered) != 1 {
		t.Fatalf("%d renders over 100 unchanged frames, want 1", len(nb.rendered))
	}
	// the row's message changed: its props are a new map
	frame(bigMsg("1.1"))
	if len(nb.rendered) != 1 {
		t.Fatalf("a new map with the same message rendered again (%d)", len(nb.rendered))
	}
	changed := bigMsg("1.1")
	changed["text"] = "edited"
	frame(changed)
	if len(nb.rendered) != 2 {
		t.Fatalf("an edited message didn't render again (%d renders)", len(nb.rendered))
	}
	// the slot ids JS holds call this frame's closure
	var in *inst
	for _, x := range insts {
		if x.name == "MessageWrapper" {
			in = x
		}
	}
	id, ok := in.slots[".onClick"]
	if !ok {
		t.Fatalf("no slot for onClick: %v", in.slots)
	}
	frame(changed)
	callGo(goFn(id), nil)
	if clicks != 1 {
		t.Fatalf("the slot called a stale closure (%d clicks)", clicks)
	}
	if _, ok := goFn(in.slots[".children.0"]).(Slot); !ok {
		t.Fatalf("the children slot isn't this frame's Slot: %T", goFn(in.slots[".children.0"]))
	}
}

// propsHash is hashProps; it only skips hashing a "msg" map it has seen.
func testPropsHashIsHashProps(t *testing.T) {
	in := &inst{}
	m := bigMsg("1.1")
	cases := []Props{
		{"$key": "a", "msg": m, "x": 1},
		{"msg": m, "x": 2, "nested": Props{"msg": "not a map"}},
		{"msg": "a string msg"},
		{"msg": nil, "y": []any{1.0}},
		{"msg": m},
		{},
	}
	for i, p := range cases {
		if got, want := in.propsHash(p), hashProps(p); got != want {
			t.Errorf("case %d: propsHash %x, hashProps %x", i, got, want)
		}
	}
	m2 := bigMsg("1.1")
	m2["text"] = "other"
	if in.propsHash(Props{"msg": m}) == in.propsHash(Props{"msg": m2}) {
		t.Error("two messages hash the same")
	}
	if in.propsHash(Props{"msg": m}) != hashProps(Props{"msg": m}) {
		t.Error("going back to the first map")
	}
}

// refreshSlots reaches every slot the full walk did, and skips the rest
// of the props without allocating.
func testRefreshSlotsSkipsTheMessage(t *testing.T) {
	type fns struct{ a, b, c func() }
	mk := func(f fns, m Props) Props {
		return Props{"msg": m, "onA": f.a, "list": []any{"x", Props{"onB": f.b}},
			"slot": Child("Inner", Props{"onC": f.c, "msg": m}, nativeFn)}
	}
	var hit []string
	f1 := fns{func() { hit = append(hit, "a1") }, func() { hit = append(hit, "b1") }, func() { hit = append(hit, "c1") }}
	m := bigMsg("1.1")
	in := &inst{slots: map[string]int64{}}
	encodeProps(mk(f1, m), in.slots)
	t.Cleanup(func() { releaseSlots(in.slots) })
	want := []string{".onA", ".list.1.onB", ".slot", ".slot.p.onC"}
	for _, p := range want {
		if _, ok := in.slots[p]; !ok {
			t.Fatalf("no slot %s in %v", p, in.slots)
		}
	}
	f2 := fns{func() { hit = append(hit, "a2") }, func() { hit = append(hit, "b2") }, func() { hit = append(hit, "c2") }}
	p2 := mk(f2, m)
	in.refreshSlots(p2)
	for _, path := range []string{".onA", ".list.1.onB", ".slot.p.onC"} {
		callGo(goFn(in.slots[path]), nil)
	}
	if !reflect.DeepEqual(hit, []string{"a2", "b2", "c2"}) {
		t.Fatalf("slots called %v, want this frame's closures", hit)
	}
	if s, ok := goFn(in.slots[".slot"]).(Slot); !ok || s.Name != "Inner" {
		t.Fatalf("the Slot slot holds %T", goFn(in.slots[".slot"]))
	}
	if n := testing.AllocsPerRun(200, func() { in.refreshSlots(p2) }); n != 0 {
		t.Errorf("refreshSlots: %v allocations (it walked the message)", n)
	}
}

// passBridge is JS with patches that change nothing, but for what draw says.
type passBridge struct {
	nestBridge
	asked []string
	k     int64
	draw  func(name string, props []byte, k int64) string
	queue []func()
}

func (b *passBridge) Render(root uint64, name string, props []byte) {
	b.asked = append(b.asked, name)
	b.queue = append(b.queue, func() {
		b.k++
		tree := fmt.Sprintf(`[{"t":"@","n":%q,"k":%d,"p":%s}]`, name, b.k, props)
		if b.draw != nil {
			if t := b.draw(name, props, b.k); t != "" {
				tree = t
			}
		}
		if err := Deliver(root, []byte(tree)); err != nil {
			panic(err)
		}
	})
}

func (b *passBridge) RenderIn(root, _ uint64, _ int64, name string, props []byte) {
	b.Render(root, name, props)
}

// answer delivers every tree asked for so far.
func (b *passBridge) answer() {
	q := b.queue
	b.queue = nil
	for _, f := range q {
		f()
	}
}

// A list that opens waits for a row's own component and for the parts whose
// patches draw something else, not for the ones that came back unchanged
// every time. Those are asked of JS once it shows. In a row a plugin marked,
// everything is waited for; so is a part again once its patch changes
// something.
func testOpeningWaitsForWhatChanges(t *testing.T) {
	t.Run("a list on its own", func(t *testing.T) { checkOpeningWaits(t, false) })
	// Chat Tabs wraps the view every list is in: its tree always changes
	// something, and that marks no row
	t.Run("in a view a plugin wraps", func(t *testing.T) { checkOpeningWaits(t, true) })
}

func checkOpeningWaits(t *testing.T, wrapped bool) {
	b := &passBridge{}
	changed := map[string]string{"ClientPrimaryView": "with-tabs"} // component → what its patch puts round the native
	names := []string{"MessageWrapper", "MessageBackground", "MessageSender", "MessageText", "ClientPrimaryView"}
	b.draw = func(name string, props []byte, k int64) string {
		if changed[name] == "" {
			return ""
		}
		return fmt.Sprintf(`[{"t":"div","k":%d,"p":{"className":%q},"c":[{"t":"@","n":%q,"k":%d,"p":%s}]}]`, k+1000000, changed[name], name, k, props)
	}
	SetBridge(b)
	SetPatched(names)
	t.Cleanup(func() { Reset(); SetBridge(nil); opening, openIn = false, 0 })
	gtx := ctx()
	gtx.Constraints.Max = image.Pt(400, 400)
	view := func(list func()) { list() }
	if wrapped {
		view = func(list func()) {
			Render(gtx, "ClientPrimaryView", Props{"$key": "view"}, func(gtx layout.Context, _ Props) layout.Dimensions {
				list()
				return layout.Dimensions{Size: image.Pt(9, 9)}
			})
		}
		view(func() {})
		b.answer()
	}
	row := func(key string) func() {
		p := func() Props { return Props{"$key": key, "msg": Props{"ts": key}} }
		leaf := func(gtx layout.Context, _ Props) layout.Dimensions { return layout.Dimensions{Size: image.Pt(9, 9)} }
		return func() {
			Render(gtx, "MessageWrapper", p(), func(gtx layout.Context, _ Props) layout.Dimensions {
				return Render(gtx, "MessageBackground", p(), func(gtx layout.Context, _ Props) layout.Dimensions {
					Render(gtx, "MessageSender", p(), leaf)
					return Render(gtx, "MessageText", p(), leaf)
				})
			})
		}
	}
	// open lays the row out as an opening list does, JS answering between
	// the frames, and reports what was asked before it showed and after
	open := func(key string) (before, after []string) {
		t.Helper()
		b.asked = nil
		draw := row(key)
		for range 8 {
			n := awaiting
			var later bool
			view(func() {
				BeginOpening()
				draw()
				later = EndOpening()
			})
			if awaiting == n {
				before, b.asked = b.asked, nil
				for range 4 {
					b.answer()
					view(draw)
				}
				if later != (len(b.asked) > 0) {
					t.Errorf("row %s: EndOpening said %v, then %v were asked for", key, later, b.asked)
				}
				return before, b.asked
			}
			b.answer()
		}
		t.Fatalf("row %s never showed", key)
		return nil, nil
	}
	all := []string{"MessageWrapper", "MessageBackground", "MessageSender", "MessageText"}
	changed["MessageSender"] = "with-pronouns"
	for i := range passStreak {
		if got, _ := open(fmt.Sprint("learn", i)); !reflect.DeepEqual(got, all) {
			t.Fatalf("row %d waited for %v, want all of %v", i, got, all)
		}
	}
	needed := []string{"MessageWrapper", "MessageBackground", "MessageSender"}
	if before, after := open("1"); !reflect.DeepEqual(before, needed) || !reflect.DeepEqual(after, []string{"MessageText"}) {
		t.Errorf("waited for %v and asked for %v later, want %v, then the text", before, after, needed)
	}
	// a part nothing in it is waited for: the row's own component alone
	changed["MessageSender"] = ""
	for i := range passStreak {
		open(fmt.Sprint("plain", i))
	}
	if before, after := open("2"); !reflect.DeepEqual(before, all[:1]) || len(after) != 3 {
		t.Errorf("waited for %v and asked for %v later, want the wrapper, then the rest", before, after)
	}
	// a row a plugin marked
	changed["MessageWrapper"] = "deleted"
	if before, _ := open("3"); len(before) != 4 {
		t.Errorf("in a marked row waited for %v, want all of %v", before, all)
	}
	changed["MessageWrapper"] = ""
	if before, _ := open("4"); !reflect.DeepEqual(before, all[:1]) {
		t.Errorf("after a marked row waited for %v, want the wrapper alone", before)
	}
	// the text's patch changes one: waited for again
	changed["MessageText"] = "censored"
	open("5")
	if before, _ := open("6"); len(before) != 3 || before[2] != "MessageText" {
		t.Errorf("after its patch changed one waited for %v, want the text too", before)
	}
	// new patches start over
	SetPatched(names)
	changed["MessageText"] = ""
	if before, _ := open("7"); len(before) != 4 {
		t.Errorf("after the patches changed waited for %v, want all of %v", before, all)
	}
}

func testPassThrough(t *testing.T) {
	slots := map[string]int64{}
	defer func() { releaseSlots(slots) }()
	click := func() {}
	given := encodeProps(Props{"msg": Props{"ts": "1.1", "n": 2, "blocks": []any{Props{"type": "rich_text"}}, "none": nil}, "onClick": click, "className": "c-x",
		"light":    Slot{Name: "MessageAvatar", Props: Props{"size": 36}},
		"children": []any{Slot{Name: "MessageSender", Props: Props{"id": "U0SYN0001"}}, Slot{Name: "Timestamp", Props: Props{"ts": "1.1"}}}}, slots)
	id := func(path string) int64 {
		for p, n := range slots {
			if p == path {
				return n
			}
		}
		t.Fatalf("no slot at %s in %v", path, slots)
		return 0
	}
	tree := func(msg, click, class, light, kids string) string {
		return fmt.Sprintf(`[{"t":"@","n":"X","k":1,"p":{"msg":%s,"onClick":%s,"className":%q,"light":{"$el":[%s]}},"c":[%s]}]`, msg, click, class, light, kids)
	}
	msg := `{"ts":"1.1","n":2,"blocks":[{"type":"rich_text"}],"none":null}`
	fn := fmt.Sprintf(`{"$gofn":%d}`, id(".onClick"))
	light := fmt.Sprintf(`{"t":"@","n":"MessageAvatar","k":2,"p":{"size":36,"$slot":%d}}`, id(".light"))
	sender := fmt.Sprintf(`{"t":"@","n":"MessageSender","k":3,"p":{"id":"U0SYN0001","$slot":%d}}`, id(".children.0"))
	when := fmt.Sprintf(`{"t":"@","n":"Timestamp","k":4,"p":{"ts":"1.1","$slot":%d}}`, id(".children.1"))
	for _, c := range []struct {
		name, tree string
		want       bool
	}{
		{"as given", tree(msg, fn, "c-x", light, sender+","+when), true},
		{"another text", tree(`{"ts":"1.2","n":2,"blocks":[{"type":"rich_text"}],"none":null}`, fn, "c-x", light, sender+","+when), false},
		{"a block more", tree(`{"ts":"1.1","n":2,"blocks":[{"type":"rich_text"},{"type":"divider"}],"none":null}`, fn, "c-x", light, sender+","+when), false},
		{"a key more", tree(`{"ts":"1.1","n":2,"blocks":[{"type":"rich_text"}],"none":null,"x":1}`, fn, "c-x", light, sender+","+when), false},
		{"another handler", tree(msg, `{"$fn":7}`, "c-x", light, sender+","+when), false},
		{"another class", tree(msg, fn, "c-x mine", light, sender+","+when), false},
		{"a part changed", tree(msg, fn, "c-x", light, `{"t":"@","n":"MessageSender","k":3,"p":{"id":"U0SYN0002","$slot":1}},`+when), false},
		{"a part gone", tree(msg, fn, "c-x", light, when), false},
		{"the parts the other way", tree(msg, fn, "c-x", light, when+","+sender), false},
		{"something after them", tree(msg, fn, "c-x", light, sender+","+when+`,{"t":"span","k":5,"c":[{"t":"#","v":"they/them"}]}`), false},
		{"another slot", tree(msg, fn, "c-x", when, sender+","+when), false},
		{"a wrapper", `[{"t":"div","k":9,"c":` + tree(msg, fn, "c-x", light, sender+","+when) + `}]`, false},
		{"a sibling", `[` + light + `,` + light + `]`, false},
		{"nothing", `[]`, false},
	} {
		nodes, err := ParseTree([]byte(c.tree))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := passThrough(given, "X", nodes); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
