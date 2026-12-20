package slackc

import (
	"encoding/json"
	"image"
	"strconv"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
)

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
func TestUnpatchedNoAlloc(t *testing.T) {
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

func TestPropsRoundTrip(t *testing.T) {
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

func TestParseTree(t *testing.T) {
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

func TestSlotEncoding(t *testing.T) {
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

// TestNestedRootsKnowTheirParent: a patched component drawn by the native
// behind another patched component's <Original> is rendered inside that
// parent (RenderIn with the parent root and the "@" node), so React
// context from the parent's patch reaches it; top-level ones use Render.
func TestNestedRootsKnowTheirParent(t *testing.T) {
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
	// Before the parent's tree arrives its native draws directly, so the
	// child renders top-level for that frame.
	if len(nb.rendered) == 0 || nb.rendered[0] != "MessageWrapper" || len(nb.nested) != 0 {
		t.Fatalf("first frame: top-level %v, nested %+v", nb.rendered, nb.nested)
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
	if curRender != nil {
		t.Error("render context leaked past the parent's layout")
	}
}

func TestEmptyRowRetriesOnce(t *testing.T) {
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
