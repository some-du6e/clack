package slackc

import (
	"encoding/json"
	"image"
	"image/color"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
)

func TestHostLayout(t *testing.T) {
	t.Run("NonModalAndClosedDialog", testNonModalAndClosedDialog)
	t.Run("DocumentBodyThemeClassReachesNativeWidgets", testDocumentBodyThemeClassReachesNativeWidgets)
	t.Run("GridCentresInFixedHeight", testGridCentresInFixedHeight)
	t.Run("SlackHelperAndFormClasses", testSlackHelperAndFormClasses)
	t.Run("FlexGrow", testFlexGrow)
	t.Run("FlexShrinkAndMin", testFlexShrinkAndMin)
	t.Run("FlexWrapGapJustify", testFlexWrapGapJustify)
	t.Run("FlexAlignAndColumn", testFlexAlignAndColumn)
	t.Run("AbsolutePositioning", testAbsolutePositioning)
	t.Run("MarginsCollapseAndAuto", testMarginsCollapseAndAuto)
	t.Run("InlineWrap", testInlineWrap)
	t.Run("EllipsisAndClamp", testEllipsisAndClamp)
	t.Run("NativeAndHost", testNativeAndHost)
	t.Run("EventTargeting", testEventTargeting)
	t.Run("ControlledInput", testControlledInput)
	t.Run("SlackRoute", testSlackRoute)
	t.Run("SteadyFrameAllocs", testSteadyFrameAllocs)
	t.Run("OverlayFixedModal", testOverlayFixedModal)
	t.Run("ZIndexHitOrder", testZIndexHitOrder)
	t.Run("HostChildren", testHostChildren)
	t.Run("InlineBaselines", testInlineBaselines)
	t.Run("HostKeysReachDOM", testHostKeysReachDOM)
	t.Run("NestedNativeSeesInput", testNestedNativeSeesInput)
	t.Run("NestedNativeSeesNativeAncestors", testNestedNativeSeesNativeAncestors)
	t.Run("SlackBaseLineBoxes", testSlackBaseLineBoxes)
	t.Run("OverlayBodyLetsClicksThrough", testOverlayBodyLetsClicksThrough)
}

// dialogEnv draws a native button filling a w×h window with the
// document.body overlay over it, as the ui root does.
type dialogEnv struct {
	t      *testing.T
	r      input.Router
	btn    widget.Clickable
	clicks int
	w, h   int
}

func newDialogEnv(t *testing.T, body string) *dialogEnv {
	t.Helper()
	e := &dialogEnv{t: t, w: 1000, h: 800}
	windowSize = image.Pt(e.w, e.h)
	deliverOverlay(OverlayBody, mustTree(t, body))
	t.Cleanup(func() { deliverOverlay(OverlayBody, nil) })
	e.frame()
	return e
}

func (e *dialogEnv) frame() {
	gtx := testGtx(e.w, e.h)
	gtx.Source = e.r.Source()
	for e.btn.Clicked(gtx) {
		e.clicks++
	}
	e.btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{Size: gtx.Constraints.Max} })
	LayoutOverlays(gtx)
	e.r.Frame(gtx.Ops)
}

// click reports how many clicks at p reached the native button.
func (e *dialogEnv) click(p f32.Point) int {
	before := e.clicks
	e.r.Queue(
		pointer.Event{Kind: pointer.Move, Position: p, Source: pointer.Mouse, Time: 10 * time.Millisecond},
		pointer.Event{Kind: pointer.Press, Position: p, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Time: 20 * time.Millisecond},
		pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Mouse, Time: 30 * time.Millisecond},
	)
	e.frame()
	e.frame()
	return e.clicks - before
}

func (e *dialogEnv) box(k int64) *box {
	e.t.Helper()
	overlays.Lock()
	v := overlays.views[OverlayBody]
	overlays.Unlock()
	if v == nil {
		e.t.Fatal("no body overlay view")
	}
	return v.byK[k]
}

func within1(a, b float32) bool { return math.Abs(float64(a-b)) <= 1 }

// HaikuWarning's dialog: document.createElement('dialog') in
// document.body, its own width/padding/border and a ::backdrop colour,
// then showModal(). Like a browser, Clack centres it in the window over a
// backdrop that keeps clicks from the page under it.
func TestModalDialogCentredOverBackdrop(t *testing.T) {
	SetStyle("test:dialog", `.slick-haiku-dialog { width: 520px; max-width: calc(100vw - 32px); box-sizing: border-box;
		padding: 24px; border: 1px solid #666; border-radius: 12px; background: #fff; color: #1d1c1d; }
		.slick-haiku-dialog::backdrop { background: #0008; }
		dialog:modal { outline: 2px solid red; }`)
	defer RemoveStyle("test:dialog")
	e := newDialogEnv(t, `[{"t":"div","k":1,"c":["text before the dialog"]},
		{"t":"dialog","k":2,"p":{"className":"slick-haiku-dialog","open":""},"modal":true,"c":[
			{"t":"h2","k":3,"c":["Found a haiku in your message!"]},
			{"t":"button","k":4,"p":{"type":"button"},"c":["Keep editing"]}]}]`)
	d := e.box(2)
	if d == nil {
		t.Fatal("the dialog wasn't laid out")
	}
	if !d.topLayer || d.st.Position != css.PosFixed {
		t.Errorf("modal dialog: top layer %v, position %v; want the top layer, fixed", d.topLayer, d.st.Position)
	}
	if !within1(d.w, 520) {
		t.Errorf("width %v, want 520", d.w)
	}
	if !within1(d.x, float32(e.w)/2-d.w/2) || !within1(d.y, float32(e.h)/2-d.h/2) {
		t.Errorf("dialog at (%v, %v) %vx%v; want centred in the %dx%d window", d.x, d.y, d.w, d.h, e.w, e.h)
	}
	if d.h <= 48 || d.h > float32(e.h) {
		t.Errorf("height %v: not sized to its content", d.h)
	}
	if d.st.Outline.Width == 0 {
		t.Error("dialog:modal didn't match")
	}
	if d.backdrop == nil {
		t.Fatal("no ::backdrop")
	}
	if c := d.backdrop.st.Background.Color; c != (color.NRGBA{A: 0x88}) {
		t.Errorf("::backdrop background %v, want the plugin's #0008", c)
	}
	// the page under the backdrop is inert; the dialog's own button works
	if n := e.click(f32.Pt(20, 20)); n != 0 {
		t.Errorf("a click on the backdrop reached the page under it (%d clicks)", n)
	}
	if n := e.click(f32.Pt(float32(e.w)-5, float32(e.h)-5)); n != 0 {
		t.Errorf("a click in the backdrop's corner reached the page under it (%d clicks)", n)
	}
}

// Without author CSS a modal dialog gets the UA style: content-sized,
// 1em padding, a medium border, centred both ways, a 10% black backdrop.
func TestModalDialogUADefaults(t *testing.T) {
	e := newDialogEnv(t, `[{"t":"dialog","k":2,"p":{"open":""},"modal":true,"c":[{"t":"p","k":3,"c":["hello"]}]}]`)
	d := e.box(2)
	if d == nil {
		t.Fatal("the dialog wasn't laid out")
	}
	if d.w >= float32(e.w)/2 {
		t.Errorf("width %v: a modal dialog is sized to its content (fit-content)", d.w)
	}
	if d.bd[0] != 3 || d.pad[0] != d.st.FontSize {
		t.Errorf("border %v padding %v; want 3px (medium) and 1em", d.bd, d.pad)
	}
	if !within1(d.x, float32(e.w)/2-d.w/2) || !within1(d.y, float32(e.h)/2-d.h/2) {
		t.Errorf("dialog at (%v, %v) %vx%v; want centred in the window", d.x, d.y, d.w, d.h)
	}
	if d.backdrop == nil || d.backdrop.st.Background.Color != (color.NRGBA{A: 0x1a}) {
		t.Errorf("::backdrop %+v, want the UA's rgba(0,0,0,.1)", d.backdrop)
	}
	if n := e.click(f32.Pt(20, 20)); n != 0 {
		t.Errorf("a click on the backdrop reached the page under it (%d clicks)", n)
	}
}

// show() (no "modal"): absolutely positioned at its place in the body,
// centred across it, no backdrop, the page stays clickable. A closed
// dialog isn't rendered.
func testNonModalAndClosedDialog(t *testing.T) {
	e := newDialogEnv(t, `[{"t":"div","k":1,"p":{"style":{"height":"100px"}}},
		{"t":"dialog","k":2,"p":{"open":"","style":{"width":"200px"}},"c":["non-modal"]},
		{"t":"dialog","k":5,"c":["closed"]}]`)
	d := e.box(2)
	if d == nil {
		t.Fatal("the dialog wasn't laid out")
	}
	if d.topLayer || d.backdrop != nil || d.st.Position != css.PosAbsolute {
		t.Errorf("non-modal dialog: top layer %v, backdrop %v, position %v; want absolute in place", d.topLayer, d.backdrop != nil, d.st.Position)
	}
	if !within1(d.x, float32(e.w)/2-d.w/2) || !within1(d.y, 100) {
		t.Errorf("non-modal dialog at (%v, %v) %vx%v; want centred across the body at y=100", d.x, d.y, d.w, d.h)
	}
	if closed := e.box(5); closed != nil && closed.st.Display != css.DisplayNone {
		t.Errorf("a closed dialog is displayed (%v)", closed.st.Display)
	}
	if n := e.click(f32.Pt(20, 600)); n != 1 {
		t.Errorf("a click beside a non-modal dialog: %d clicks, want 1", n)
	}
}

// Slack keeps sk-client-theme--dark or --light on <body> (jsrt's document
// switches it with the color scheme); a theme rule keyed on it must reach
// native widgets through the document at the bottom of the element stack.
func testDocumentBodyThemeClassReachesNativeWidgets(t *testing.T) {
	SetStyle("test:theme", ".sk-client-theme--dark .x-doc-themed{color:#ff0000}")
	defer RemoveStyle("test:theme")
	defer func() {
		doc.Lock()
		doc.html, doc.body = nil, nil
		doc.ver++
		doc.Unlock()
		stack = stack[:0]
	}()
	def := Class("x-doc-themed")
	fallback := color.NRGBA{R: 1, G: 2, B: 3, A: 255}
	colorWith := func(bodyClass string) color.NRGBA {
		t.Helper()
		if err := SetDocumentProps([]byte(`{"lang":"en-US"}`), []byte(`{"className":"`+bodyClass+`"}`)); err != nil {
			t.Fatal(err)
		}
		pushDocument()
		s := def.Enter(ctx(), 0, 0)
		defer s.Leave()
		return s.Color(fallback)
	}
	if c := colorWith("sk-client-theme--dark"); c != (color.NRGBA{R: 255, A: 255}) {
		t.Errorf("dark: color %v, want the theme's #ff0000", c)
	}
	if c := colorWith("sk-client-theme--light"); c != fallback {
		t.Errorf("light: color %v, want the widget's own", c)
	}
}

// OnlineCount's count beside the channel header's avatar stack. In Slack's
// DOM AutoClog's div.p-autoclog__hook (display:contents in Slack's sheet)
// holds the stack's button and the count's span: Slack's Tooltip clones
// its child and adds no element of its own. The plugin's
// .p-autoclog__hook:has(> .slick-online-count) makes the hook a flex row,
// centred, with 6px between the stack and the count. In Clack the hook is
// a FlexItems native and the patched tree's top nodes are its children:
// its :has() sees the span through the Tooltip (RegisterHostNoElement), so
// the stack and the count lay out as its flex items. The Tooltip's box is
// as big as the span and no rule reaches it (a className on Slack's
// Tooltip styles its tip, not its trigger), and a child combinator from
// the hook reaches the span. Without the count the hook stays
// display:contents: the stack lays out alone, as before. The stack's own
// rules see the hook with the tree too (:has() from the native's
// cascade), a hover on the count reaches the hook's :has() (and a hover
// its rules don't see keeps its style and key), and a tree of text alone
// leaves the hook not :empty, as its text would in Slack's DOM.
func TestFlexItemsHasSeesTree(t *testing.T) {
	defer func() { stack = stack[:0] }()
	windowSize = image.Pt(1000, 800)
	RegisterHost(func(gtx layout.Context, h *Host) layout.Dimensions { return h.Children(gtx) }, "TestNoElementTip")
	RegisterHostNoElement("TestNoElementTip")
	SetStyle("test:online-count", `
      .p-autoclog__hook:has(> .slick-online-count) { display: flex; align-items: center; gap: 6px; }
      .slick-online-count { display: inline-flex; align-items: center; gap: 5px; padding-right: 4px; font-size: 13px; font-weight: 700; white-space: nowrap; }
      .slick-online-count::before { content: ''; width: 8px; height: 8px; border-radius: 50%; background: rgb(10, 200, 10); }
      .p-autoclog__hook > .slick-online-count { color: rgb(1, 2, 3); }
      .test-tip-class { padding: 20px; }
      .p-autoclog__hook:has(> .slick-online-count) .test-stack-inner { --hook-has-count: y; }
      .p-autoclog__hook:has(> .slick-online-count:hover) { --count-hovered: y; }
      .p-autoclog__hook:empty { --hook-empty: y; }`)
	defer RemoveStyle("test:online-count")
	hook := Class("p-autoclog__hook").FlexItems()
	// the stack's own element, a button as Slack's avatar stack's is: the
	// first element a native enters is its root, and an inline one keeps
	// the "@" inline-level (a div's would make it a block, as wide as the
	// header when it lays out alone)
	inner := Class("test-stack-inner").Tag("button")
	var innerVar string // the stack's own element's --hook-has-count
	stackNative := func(gtx layout.Context, p Props) layout.Dimensions {
		s := inner.Enter(gtx, 0, 0)
		defer s.Leave()
		innerVar = ""
		if st := s.Style(); st != nil {
			innerVar = st.Vars["--hook-has-count"]
		}
		return layout.Dimensions{Size: image.Pt(60, 28)}
	}
	layNodes := func(v *View, nodes []*Node) layout.Dimensions {
		g := testGtx(400, 28)
		h := hook.Enter(g, 0, 0)
		defer h.Leave()
		return v.Layout(g, nodes, "Stack", nil, stackNative)
	}
	lay := func(tree string) (*View, layout.Dimensions) {
		t.Helper()
		v := NewView(9001)
		return v, layNodes(v, mustTree(t, tree))
	}

	v, d := lay(`[{"t":"@","n":"Stack","k":1},` +
		`{"t":"@","n":"TestNoElementTip","k":2,"p":{"id":"tip","className":"test-tip-class","tip":"4 online, 2 away"},"c":[` +
		`{"t":"span","k":3,"p":{"id":"count","className":"slick-online-count"},"c":[{"t":"#","v":"4"}]}]}]`)
	tip, count := byID(v, "tip"), byID(v, "count")
	if tip == nil || count == nil {
		t.Fatal("no Tooltip or count box")
	}
	if got := count.Parent(); got != v.topEl {
		t.Errorf("the count's parent as selectors see it is %v, not the hook", got)
	}
	if c := count.st.Color; c != (color.NRGBA{R: 1, G: 2, B: 3, A: 0xff}) {
		t.Errorf(".p-autoclog__hook > .slick-online-count didn't reach the span through the Tooltip: color %v", c)
	}
	if v.topStyle == nil || !isFlex(v.topStyle.Display) {
		t.Fatalf("the hook isn't a flex row with the count in it (display %v)", v.topStyle)
	}
	stackBox := v.top[0]
	checkBox(t, v, "tip", 60+6, -1, -1, -1)
	if !near(tip.x, stackBox.x+stackBox.w+6) {
		t.Errorf("the count starts at x=%.1f, want 6px after the stack's right edge %.1f", tip.x, stackBox.x+stackBox.w)
	}
	if want := (28 - tip.h) / 2; !near(tip.y, want) {
		t.Errorf("the count is at y=%.1f, not centred beside the 28px stack (want %.1f)", tip.y, want)
	}
	if tip.pad != [4]float32{} || !near(tip.w, count.w) || !near(tip.h, count.h) {
		t.Errorf("the Tooltip's box is %.1fx%.1f (padding %v), not as big as the count's %.1fx%.1f", tip.w, tip.h, tip.pad, count.w, count.h)
	}
	if b := count.before; b == nil || !near(b.w, 8) || !near(b.h, 8) {
		t.Errorf("the count's ::before dot: %+v, want an 8x8 box", b)
	}
	if want := 60 + 6 + int(tip.w+0.999); d.Size.X < want-1 || d.Size.X > want+1 {
		t.Errorf("the row is %dpx wide, want the stack, the gap and the count (%d)", d.Size.X, want)
	}
	if innerVar != "y" {
		t.Error(".p-autoclog__hook:has(> .slick-online-count) .test-stack-inner didn't reach the stack's own element")
	}

	// hovering the stack: nothing the hook's rules see; hovering the count:
	// its :has(> .slick-online-count:hover)
	key := v.topKey
	if v.topStyle.Vars["--count-hovered"] != "" {
		t.Error("the hook matched the count's :hover before a hover")
	}
	v.setState(stackBox, css.StateHover, true)
	layNodes(v, v.nodes)
	if v.topKey != key || v.topStyle.Vars["--count-hovered"] != "" {
		t.Errorf("hovering the stack: the hook's key moved %v, --count-hovered %q; want neither", v.topKey != key, v.topStyle.Vars["--count-hovered"])
	}
	v.setState(count, css.StateHover, true)
	layNodes(v, v.nodes)
	if v.topStyle.Vars["--count-hovered"] != "y" {
		t.Error("hovering the count: the hook's :has(> .slick-online-count:hover) didn't follow")
	}

	// no count: the hook is display:contents and the stack lays out alone
	v2, d2 := lay(`[{"t":"@","n":"Stack","k":1}]`)
	if v2.topStyle != nil && isFlex(v2.topStyle.Display) {
		t.Errorf("the hook became a flex row without the count (display %v)", v2.topStyle.Display)
	}
	if d2.Size.X != 60 || d2.Size.Y != 28 {
		t.Errorf("the stack alone lays out %v, want 60x28", d2.Size)
	}
	if innerVar != "" {
		t.Error("the stack without the count matched .p-autoclog__hook:has(> .slick-online-count): another tree's hook")
	}

	// text alone in the hook: not :empty
	v3, _ := lay(`[{"t":"#","v":"3 online"}]`)
	if v3.topStyle == nil || v3.topStyle.Vars["--hook-empty"] != "" {
		t.Errorf("the hook holding text matched :empty (%v)", v3.topStyle)
	}
}

// Text in a fixed-height grid box with place-items: center sits in the
// middle of the box, as in a browser: the box's one row takes its height.
func testGridCentresInFixedHeight(t *testing.T) {
	for _, c := range []struct{ name, style string }{
		{"place-items", `"display":"grid","placeItems":"center","height":"64px"`},
		{"align-content", `"display":"grid","alignContent":"center","textAlign":"center","height":"64px"`},
		{"min-height", `"display":"grid","placeItems":"center","minHeight":"64px"`},
		{"flex", `"display":"flex","alignItems":"center","justifyContent":"center","height":"64px"`},
	} {
		v, _ := layoutJS(t, `{"t":"div","k":1,"c":[{"t":"span","k":2,"p":{"id":"ph","style":{`+c.style+
			`,"width":"64px","fontSize":"28px","border":"1px solid"}},"c":["+"]}]}`, 600, 400)
		b := byID(v, "ph")
		k := b.lk[0]
		if !near(b.h, 66) {
			t.Errorf("%s: box height %.2f, want 66", c.name, b.h)
		}
		if k.h >= 64 && c.name != "flex" {
			t.Errorf("%s: text box %.2f tall, not its line", c.name, k.h)
		}
		if y := k.y + k.h/2; !near(y, b.h/2) {
			t.Errorf("%s: text centred at y %.2f, want %.2f", c.name, y, b.h/2)
		}
		if c.name != "align-content" {
			if x := k.x + k.w/2; !near(x, b.w/2) {
				t.Errorf("%s: text centred at x %.2f, want %.2f", c.name, x, b.w/2)
			}
		}
	}
}

// Slack's utility and form classes on a plugin's own elements take Slack's
// values: without them a plugin's spacing collapses to nothing.
func testSlackHelperAndFormClasses(t *testing.T) {
	SetStyle("test:helpers", `.row { display: flex; align-items: flex-start } .b { display: block; width: 10px; height: 10px }`)
	t.Cleanup(func() { RemoveStyle("test:helpers") })
	v := NewView(963)
	tree := `[{"t":"div","k":1,"p":{"className":"row"},"c":[
		{"t":"div","k":2,"p":{"className":"b","id":"a"}},
		{"t":"div","k":3,"p":{"className":"b margin_left_25 margin_top_100","id":"m"}},
		{"t":"div","k":4,"p":{"className":"padding_left_50 padding_right_25","id":"p"},"c":[
			{"t":"div","k":5,"p":{"className":"b","id":"in"}}]}]},
		{"t":"fieldset","k":6,"p":{"className":"c-fieldset","id":"f"},"c":[
			{"t":"div","k":7,"p":{"className":"b","id":"fc"}}]},
		{"t":"div","k":8,"p":{"className":"b","id":"after"}}]`
	v.Layout(testGtx(600, 400), mustTree(t, tree), "TestHelpers", nil, func(gtx layout.Context, _ Props) layout.Dimensions { return layout.Dimensions{} })
	checkBox(t, v, "a", 0, 0, 10, 10)
	checkBox(t, v, "m", 14, 16, 10, 10)
	checkBox(t, v, "p", 24, 0, 22, 10)
	checkBox(t, v, "in", 32, 0, 10, 10)
	// .c-fieldset: no UA border, padding or side margin; 20px below
	checkBox(t, v, "fc", 0, 26, 10, 10)
	checkBox(t, v, "after", 0, 56, 10, 10)
}

// withStyles installs computed styles per node (the CSS engine may be a
// stub): UA display plus whatever f sets, keyed by node id.
func withStyles(t testing.TB, f func(n *Node, s *css.Style)) {
	styleHook = func(n *Node, parent *css.Style) (css.Style, bool) {
		s := inheritOnly(parent, color.NRGBA{A: 0xff})
		if n.T == "@" {
			s.Display = css.DisplayInlineBlock
		} else {
			s.Display = uaDisplay(n.T, replFor(n))
		}
		f(n, &s)
		return s, true
	}
	t.Cleanup(func() { styleHook = nil })
}

func testGtx(w, h int) layout.Context {
	return layout.Context{
		Ops:         new(op.Ops),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(w, h)},
		Now:         time.Unix(1000, 0),
	}
}

func mustTree(t testing.TB, js string) []*Node {
	t.Helper()
	nodes, err := ParseTree([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	return nodes
}

func layoutJS(t testing.TB, js string, w, h int) (*View, layout.Dimensions) {
	t.Helper()
	windowSize = image.Pt(1000, 800)
	v := NewView(1)
	gtx := testGtx(w, h)
	d := v.Layout(gtx, mustTree(t, js), "Orig", nil, nil)
	return v, d
}

func byID(v *View, id string) *box {
	var find func(list []*box) *box
	find = func(list []*box) *box {
		for _, b := range list {
			if b.n != nil && b.n.ID == id {
				return b
			}
			if r := find(b.kids); r != nil {
				return r
			}
		}
		return nil
	}
	return find(v.top)
}

func near(a, b float32) bool { return math.Abs(float64(a-b)) < 0.6 }

func checkBox(t *testing.T, v *View, id string, x, y, w, h float32) {
	t.Helper()
	b := byID(v, id)
	if b == nil {
		t.Fatalf("no box %q", id)
	}
	// absolute position: sum layout-parent offsets
	ax, ay := b.x+b.relX, b.y+b.relY
	for p := b.lp; p != nil; p = p.lp {
		ax += p.x + p.relX
		ay += p.y + p.relY
	}
	if x >= 0 && !near(ax, x) || y >= 0 && !near(ay, y) || w >= 0 && !near(b.w, w) || h >= 0 && !near(b.h, h) {
		t.Errorf("%s: got (%.1f,%.1f %.1fx%.1f), want (%v,%v %vx%v)", id, ax, ay, b.w, b.h, x, y, w, h)
	}
}

func px(v float32) css.Length { return css.Px(v) }

func testFlexGrow(t *testing.T) {
	withStyles(t, func(n *Node, s *css.Style) {
		switch n.ID {
		case "row":
			s.Display = css.DisplayFlex
			s.Width = px(300)
		case "a":
			s.Width, s.Height = px(50), px(10)
		case "b":
			s.FlexGrow = 1
			s.Height = px(10)
		case "c":
			s.FlexGrow = 2
			s.FlexBasis = px(0)
			s.Height = px(10)
		}
	})
	v, _ := layoutJS(t, `{"t":"div","k":1,"p":{"id":"row"},"c":[{"t":"div","k":2,"p":{"id":"a"}},{"t":"div","k":3,"p":{"id":"b"}},{"t":"div","k":4,"p":{"id":"c"}}]}`, 1000, 1000)
	checkBox(t, v, "a", 0, 0, 50, 10)
	checkBox(t, v, "b", 50, 0, 250.0/3, 10)
	checkBox(t, v, "c", 50+250.0/3, 0, 500.0/3, 10)
}

func testFlexShrinkAndMin(t *testing.T) {
	withStyles(t, func(n *Node, s *css.Style) {
		switch n.ID {
		case "row":
			s.Display = css.DisplayFlex
			s.Width = px(200)
		case "a", "b":
			s.Width, s.Height = px(150), px(10)
		case "c":
			s.Width, s.Height = px(150), px(10)
			s.MinWidth = px(120)
		}
	})
	v, _ := layoutJS(t, `{"t":"div","k":1,"p":{"id":"row"},"c":[{"t":"div","k":2,"p":{"id":"a"}},{"t":"div","k":3,"p":{"id":"b"}}]}`, 1000, 1000)
	checkBox(t, v, "a", 0, 0, 100, 10)
	checkBox(t, v, "b", 100, 0, 100, 10)
	// min-width clamps one item; the other absorbs the rest
	v, _ = layoutJS(t, `{"t":"div","k":1,"p":{"id":"row"},"c":[{"t":"div","k":2,"p":{"id":"a"}},{"t":"div","k":3,"p":{"id":"c"}}]}`, 1000, 1000)
	checkBox(t, v, "c", 80, 0, 120, 10)
	checkBox(t, v, "a", 0, 0, 80, 10)
}

func testFlexWrapGapJustify(t *testing.T) {
	withStyles(t, func(n *Node, s *css.Style) {
		switch {
		case n.ID == "row":
			s.Display = css.DisplayFlex
			s.FlexWrap = css.Wrap
			s.Width = px(200)
			s.ColGap, s.RowGap = px(10), px(5)
			s.JustifyContent = css.AlignCenter
		case strings.HasPrefix(n.ID, "i"):
			s.Width, s.Height = px(80), px(20)
		}
	})
	v, d := layoutJS(t, `{"t":"div","k":1,"p":{"id":"row"},"c":[{"t":"div","k":2,"p":{"id":"i1"}},{"t":"div","k":3,"p":{"id":"i2"}},{"t":"div","k":4,"p":{"id":"i3"}}]}`, 1000, 1000)
	// line 1: 80+10+80 = 170, centered in 200 → starts at 15
	checkBox(t, v, "i1", 15, 0, 80, 20)
	checkBox(t, v, "i2", 105, 0, 80, 20)
	checkBox(t, v, "i3", 60, 25, 80, 20)
	if d.Size.Y != 45 {
		t.Errorf("height %d, want 45", d.Size.Y)
	}
}

func testFlexAlignAndColumn(t *testing.T) {
	withStyles(t, func(n *Node, s *css.Style) {
		switch n.ID {
		case "row":
			s.Display = css.DisplayFlex
			s.Width, s.Height = px(100), px(60)
			s.AlignItems = css.AlignCenter
		case "a":
			s.Width, s.Height = px(20), px(20)
		case "col":
			s.Display = css.DisplayFlex
			s.FlexDirection = css.Column
			s.Width, s.Height = px(50), px(100)
		case "x":
			s.FlexGrow = 1
		case "y":
			s.Height = px(30)
		case "z":
			s.Width = px(10)
			s.Height = px(10)
			s.AlignSelf = css.AlignEnd
		}
	})
	v, _ := layoutJS(t, `{"t":"div","k":1,"p":{"id":"row"},"c":[{"t":"div","k":2,"p":{"id":"a"}}]}`, 1000, 1000)
	checkBox(t, v, "a", 0, 20, 20, 20)
	v, _ = layoutJS(t, `{"t":"div","k":1,"p":{"id":"col"},"c":[{"t":"div","k":2,"p":{"id":"x"}},{"t":"div","k":3,"p":{"id":"y"}},{"t":"div","k":4,"p":{"id":"z"}}]}`, 1000, 1000)
	checkBox(t, v, "x", 0, 0, 50, 60) // stretched across, grows into the free 60
	checkBox(t, v, "y", 0, 60, 50, 30)
	checkBox(t, v, "z", 40, 90, 10, 10)
}

func testAbsolutePositioning(t *testing.T) {
	withStyles(t, func(n *Node, s *css.Style) {
		switch n.ID {
		case "box":
			s.Position = css.PosRelative
			s.Width, s.Height = px(200), px(100)
			s.Padding = [4]css.Length{px(5), px(5), px(5), px(5)}
		case "br":
			s.Position = css.PosAbsolute
			s.Right, s.Bottom = px(10), px(10)
			s.Width, s.Height = px(20), px(20)
		case "fill":
			s.Position = css.PosAbsolute
			s.Left, s.Right, s.Top, s.Bottom = px(0), px(0), px(0), px(0)
		case "rel":
			s.Position = css.PosRelative
			s.Left, s.Top = px(3), px(4)
			s.Height = px(10)
		}
	})
	v, _ := layoutJS(t, `{"t":"div","k":1,"p":{"id":"box"},"c":[{"t":"div","k":5,"p":{"id":"rel"}},{"t":"div","k":2,"p":{"id":"br"}},{"t":"div","k":3,"p":{"id":"fill"}}]}`, 1000, 1000)
	// box is 210x110 (content-box sizing + padding)
	checkBox(t, v, "br", 180, 80, 20, 20)
	checkBox(t, v, "fill", 0, 0, 210, 110)
	checkBox(t, v, "rel", 8, 9, 200, 10)
	if b := byID(v, "br"); !b.layered {
		t.Error("absolute box not layered")
	}
}

func testMarginsCollapseAndAuto(t *testing.T) {
	withStyles(t, func(n *Node, s *css.Style) {
		switch n.ID {
		case "a":
			s.Height = px(10)
			s.Margin[2] = px(20)
		case "b":
			s.Height = px(10)
			s.Margin[0] = px(30)
		case "c":
			s.Width, s.Height = px(100), px(10)
			s.Margin[1], s.Margin[3] = css.Auto, css.Auto
		case "outer":
			s.Width = px(300)
		}
	})
	v, d := layoutJS(t, `{"t":"div","k":1,"p":{"id":"outer"},"c":[{"t":"div","k":2,"p":{"id":"a"}},{"t":"div","k":3,"p":{"id":"b"}},{"t":"div","k":4,"p":{"id":"c"}}]}`, 1000, 1000)
	checkBox(t, v, "a", 0, 0, 300, 10)
	checkBox(t, v, "b", 0, 40, 300, 10) // max(20, 30), not 50
	checkBox(t, v, "c", 100, 50, 100, 10)
	if d.Size.Y != 60 {
		t.Errorf("height %d, want 60", d.Size.Y)
	}
}

func testInlineWrap(t *testing.T) {
	withStyles(t, func(n *Node, s *css.Style) {
		if n.ID == "p" {
			s.Width = px(70)
		}
	})
	v, _ := layoutJS(t, `{"t":"div","k":1,"p":{"id":"p"},"c":[{"t":"#","v":"alpha beta gamma delta epsilon"}]}`, 1000, 1000)
	b := byID(v, "p")
	if len(b.runs) != 1 {
		t.Fatalf("%d runs", len(b.runs))
	}
	f := &b.runs[0].f
	if len(f.lines) < 3 {
		t.Errorf("%d lines, want ≥3", len(f.lines))
	}
	for _, ln := range f.lines {
		if ln.w > 70.5 {
			t.Errorf("line width %.1f > 70", ln.w)
		}
	}
	lh := float32(15 * 1.46668)
	if !near(b.h, lh*float32(len(f.lines))) {
		t.Errorf("height %.1f, want %d lines of %.1f", b.h, len(f.lines), lh)
	}
	// mixed runs across inline elements stay on shared lines
	v, _ = layoutJS(t, `{"t":"div","k":1,"p":{"id":"p"},"c":[{"t":"#","v":"ab "},{"t":"b","k":2,"c":["cd"]},{"t":"#","v":" ef"}]}`, 1000, 1000)
	if n := len(byID(v, "p").runs[0].f.lines); n != 1 {
		t.Errorf("mixed inline: %d lines, want 1", n)
	}
}

func testEllipsisAndClamp(t *testing.T) {
	withStyles(t, func(n *Node, s *css.Style) {
		switch n.ID {
		case "e":
			s.Width = px(60)
			s.WhiteSpace = css.WSNoWrap
			s.OverflowX, s.OverflowY = css.OverflowHidden, css.OverflowHidden
			s.TextOverflowEllipsis = true
		case "c":
			s.Width = px(60)
			s.LineClamp = 2
			s.OverflowX, s.OverflowY = css.OverflowHidden, css.OverflowHidden
		}
	})
	text := "a long sender name that overflows"
	v, _ := layoutJS(t, `{"t":"div","k":1,"p":{"id":"e"},"c":["`+text+`"]}`, 1000, 1000)
	f := &byID(v, "e").runs[0].f
	if len(f.lines) != 1 {
		t.Fatalf("%d lines", len(f.lines))
	}
	ell := false
	for _, fr := range f.frags {
		if fr.ell {
			ell = true
			if fr.x+fr.w > 60.5 {
				t.Errorf("ellipsis ends at %.1f > 60", fr.x+fr.w)
			}
		}
		if !fr.hidden && !fr.ell && fr.x+fr.w > 60.5 && f.items[fr.it].kind == iWord {
			t.Errorf("visible word ends at %.1f", fr.x+fr.w)
		}
	}
	if !ell {
		t.Error("no ellipsis")
	}
	v, _ = layoutJS(t, `{"t":"div","k":1,"p":{"id":"c"},"c":["`+text+` and keeps going for a while"]}`, 1000, 1000)
	b := byID(v, "c")
	if n := len(b.runs[0].f.lines); n != 2 {
		t.Errorf("clamped to %d lines", n)
	}
	if !near(b.h, 2*15*1.46668) {
		t.Errorf("clamped height %.1f", b.h)
	}
}

func testNativeAndHost(t *testing.T) {
	RegisterHost(func(gtx layout.Context, h *Host) layout.Dimensions {
		return layout.Dimensions{Size: image.Pt(30, 12)}
	}, "TestBadge")
	withStyles(t, func(n *Node, s *css.Style) {
		if n.ID == "row" {
			s.Display = css.DisplayInlineFlex // inline-level root: shrink-to-fit
			s.ColGap = px(4)
		}
	})
	windowSize = image.Pt(1000, 800)
	v := NewView(1)
	calls := 0
	native := func(gtx layout.Context, p Props) layout.Dimensions {
		calls++
		if p.StrOr("name", "") != "Ann" {
			t.Errorf("props %v", p)
		}
		return layout.Dimensions{Size: image.Pt(50, 20), Baseline: 5}
	}
	nodes := mustTree(t, `{"t":"div","k":1,"p":{"id":"row"},"c":[{"t":"@","n":"MessageSender","k":2,"p":{"name":"Ann"}},{"t":"@","n":"TestBadge","k":3}]}`)
	gtx := testGtx(500, 500)
	d := v.Layout(gtx, nodes, "MessageSender", Props{"name": "Ann"}, native)
	// The row sits on a line with the font's strut, so its height is
	// max(native's 15px above the baseline, ascent) + max(5px below,
	// descent): derived from the shaper, since system font metrics differ
	// between runners (Ubuntu 22.04 measures 21, 24.04 20), ±1px rounding.
	row := byID(v, "row")
	asc, desc, _, _ := v.metrics(&row.st)
	wantH := float32(math.Max(15, float64(asc)) + math.Max(5, float64(desc)))
	if d.Size.X != 84 || math.Abs(float64(float32(d.Size.Y)-wantH)) > 1 {
		t.Errorf("dims %v, want 84x%.1f (±1)", d.Size, wantH)
	}
	if v.fr.native != nil || v.fr.orig != nil {
		t.Error("frame retained native/orig")
	}
	// steady state: the native is drawn once per frame
	calls = 0
	gtx.Ops.Reset()
	v.Layout(gtx, nodes, "MessageSender", Props{"name": "Ann"}, native)
	if calls != 1 {
		t.Errorf("steady frame: native called %d times, want 1", calls)
	}
}

func testEventTargeting(t *testing.T) {
	withStyles(t, func(n *Node, s *css.Style) {
		switch n.ID {
		case "outer":
			s.Width, s.Height = px(200), px(100)
		case "btn":
			s.Display = css.DisplayBlock
			s.Width, s.Height = px(50), px(30)
			s.Margin[0], s.Margin[3] = px(10), px(20)
		}
	})
	type ev struct {
		k   int64
		typ string
		raw map[string]any
	}
	var got []ev
	testDispatch = func(k int64, b []byte) {
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Errorf("bad event json %s: %v", b, err)
		}
		got = append(got, ev{k, m["type"].(string), m})
	}
	defer func() { testDispatch = nil }()
	windowSize = image.Pt(1000, 800)
	nodes := mustTree(t, `{"t":"div","k":1,"p":{"id":"outer"},"on":{"click":7},"c":[{"t":"button","k":2,"p":{"id":"btn"},"c":["Go"]}]}`)
	v := NewView(1)
	var r input.Router
	frame := func() {
		gtx := testGtx(400, 400)
		gtx.Source = r.Source()
		v.Layout(gtx, nodes, "", nil, nil)
		r.Frame(gtx.Ops)
	}
	frame()
	frame()
	p := f32.Pt(30, 20) // inside the button (20..70, 10..40)
	r.Queue(
		pointer.Event{Kind: pointer.Move, Position: p, Source: pointer.Mouse, Time: 10 * time.Millisecond},
		pointer.Event{Kind: pointer.Press, Position: p, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Time: 20 * time.Millisecond},
		pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Mouse, Time: 30 * time.Millisecond},
	)
	frame()
	frame() // the press focused the button; Gio delivers the rest a frame later
	var types []string
	clickK := int64(-1)
	for _, e := range got {
		types = append(types, e.typ)
		if e.typ == "click" {
			clickK = e.k
			rects, _ := e.raw["rects"].(map[string]any)
			if _, ok := rects["2"]; !ok {
				t.Errorf("click rects lack the target: %v", rects)
			}
			if _, ok := rects["1"]; !ok {
				t.Errorf("click rects lack the ancestor: %v", rects)
			}
		}
	}
	if clickK != 2 {
		t.Fatalf("click target %d, want 2; events %v", clickK, types)
	}
	want := []string{"mouseover", "mouseenter", "mousedown", "mouseup", "click"}
	for _, w := range want {
		found := false
		for _, ty := range types {
			if ty == w {
				found = true
			}
		}
		if !found {
			t.Errorf("missing %s in %v", w, types)
		}
	}
	// hover state reached the box
	if b := byID(v, "btn"); b.state&css.StateHover == 0 {
		t.Error("button not :hover")
	}
	// leaving the button sends mouseleave to it
	got = nil
	q := f32.Pt(150, 80)
	r.Queue(pointer.Event{Kind: pointer.Move, Position: q, Source: pointer.Mouse, Time: 40 * time.Millisecond})
	frame()
	left := false
	for _, e := range got {
		if e.typ == "mouseleave" && e.k == 2 {
			left = true
		}
		if e.typ == "mouseleave" && e.k == 1 {
			t.Error("mouseleave on the still-hovered parent")
		}
	}
	if !left {
		t.Errorf("no mouseleave on the button: %v", got)
	}
}

func testControlledInput(t *testing.T) {
	windowSize = image.Pt(1000, 800)
	v := NewView(1)
	tree := func(val string) []*Node {
		return mustTree(t, `{"t":"input","k":5,"p":{"value":"`+val+`"}}`)
	}
	gtx := testGtx(300, 100)
	v.Layout(gtx, tree("a"), "", nil, nil)
	b := v.byK[5]
	ed := v.editor(b)
	if ed.Text() != "a" {
		t.Fatalf("initial %q", ed.Text())
	}
	ns := v.state(b)
	// the user typed "b" then "c"; JS is behind
	ed.SetText("abc")
	ns.lastText = "abc"
	ns.sent = []string{"ab", "abc"}
	// echo of the first keystroke: keep the user's text
	v.Layout(gtx, tree("ab"), "", nil, nil)
	if ed.Text() != "abc" {
		t.Errorf("stale echo overwrote: %q", ed.Text())
	}
	// echo of the latest: in sync
	v.Layout(gtx, tree("abc"), "", nil, nil)
	if ed.Text() != "abc" || len(ns.sent) != 0 {
		t.Errorf("sync: %q sent=%v", ed.Text(), ns.sent)
	}
	// JS sets its own value (e.g. clears after submit): adopt it
	nodes := tree("x")
	v.Layout(gtx, nodes, "", nil, nil)
	if ed.Text() != "x" {
		t.Errorf("controlled value not adopted: %q", ed.Text())
	}
	// same tree again: the user's edits stand
	ed.SetText("xy")
	v.Layout(gtx, nodes, "", nil, nil)
	v.Layout(gtx, nodes, "", nil, nil)
	if ed.Text() != "xy" {
		t.Errorf("unchanged tree reverted edits: %q", ed.Text())
	}
}

func testSlackRoute(t *testing.T) {
	cases := map[string]string{
		"https://hackclub.slack.com/archives/C0B4DEFKFCJ":                   "c/C0B4DEFKFCJ",
		"https://hackclub.slack.com/archives/C0B4DEFKFCJ/p1730000000123456": "c/C0B4DEFKFCJ/m/1730000000.123456",
		// a reply's link: its thread, never the reply as a thread's root
		"https://hackclub.slack.com/archives/C0B4DEFKFCJ/p1730000000123456?thread_ts=1730000000.000100&cid=C0B4DEFKFCJ": "c/C0B4DEFKFCJ/t/1730000000.000100",
		"https://hackclub.slack.com/archives/C0B4DEFKFCJ/p1730000000123456?thread_ts=1/x":                               "c/C0B4DEFKFCJ/m/1730000000.123456",
		"slack://channel?team=T1&id=C9":   "c/C9",
		"https://example.com/archives/C1": "",
	}
	for in, want := range cases {
		if got := slackRoute(in); got != want {
			t.Errorf("%s → %q, want %q", in, got, want)
		}
	}
}

// senderTree is a ~15-node patched sender: name, badge, svg icon, the
// original component and a timestamp.
const senderTree = `{"t":"span","k":1,"p":{"id":"root"},"c":[
 {"t":"span","k":2,"p":{"id":"name"},"c":["Karim Example"]},
 {"t":"span","k":3,"p":{"id":"badge"},"c":[
   {"t":"svg","k":4,"p":{"viewBox":"0 0 24 24","width":12,"height":12},"c":[{"t":"path","k":5,"p":{"d":"M12 2C6.48 2 2 6.48 2 12s4.48 10 10 10 10-4.48 10-10S17.52 2 12 2zm-2 15l-5-5 1.41-1.41L10 14.17l7.59-7.59L19 8l-9 9z"}}]},
   {"t":"span","k":6,"c":["he/him"]}]},
 {"t":"@","n":"MessageSender","k":7,"p":{"userId":"U1"}},
 {"t":"span","k":8,"p":{"id":"ts"},"c":[{"t":"a","k":9,"p":{"href":"https://x.slack.com/archives/C1/p1"},"c":["12:30 PM"]}]},
 {"t":"span","k":10,"p":{"id":"pill"},"c":["APP"]}
]}`

func senderStyles(t testing.TB) {
	withStyles(t, func(n *Node, s *css.Style) {
		switch n.ID {
		case "root":
			s.Display = css.DisplayInlineFlex
			s.AlignItems = css.AlignBaseline
			s.ColGap = px(4)
		case "name":
			s.FontWeight = 900
		case "badge":
			s.Display = css.DisplayInlineFlex
			s.AlignItems = css.AlignCenter
			s.Background.Color = color.NRGBA{R: 0xe8, G: 0xf5, B: 0xfa, A: 0xff}
			s.Radius = [4]css.Length{px(4), px(4), px(4), px(4)}
			s.Padding = [4]css.Length{px(0), px(4), px(0), px(4)}
			s.FontSize = 12
		case "ts":
			s.FontSize = 12
			s.Color = color.NRGBA{R: 0x61, G: 0x60, B: 0x61, A: 0xff}
		case "pill":
			s.FontSize = 10
			s.FontWeight = 700
			s.Background.Color = color.NRGBA{A: 0x14}
			s.Padding = [4]css.Length{px(1), px(3), px(1), px(3)}
		}
	})
}

func senderNative(gtx layout.Context, p Props) layout.Dimensions {
	return layout.Dimensions{Size: image.Pt(60, 22), Baseline: 6}
}

func testSteadyFrameAllocs(t *testing.T) {
	senderStyles(t)
	windowSize = image.Pt(1000, 800)
	v := NewView(1)
	nodes := mustTree(t, senderTree)
	gtx := testGtx(600, 200)
	for i := 0; i < 3; i++ {
		gtx.Ops.Reset()
		v.Layout(gtx, nodes, "MessageSender", nil, senderNative)
	}
	n := testing.AllocsPerRun(200, func() {
		gtx.Ops.Reset()
		v.Layout(gtx, nodes, "MessageSender", nil, senderNative)
	})
	t.Logf("steady frame: %.1f allocs", n)
	if n > 0 {
		t.Errorf("steady frame allocates %.1f times", n)
	}
}

func BenchmarkSenderSteady(b *testing.B) {
	senderStyles(b)
	windowSize = image.Pt(1000, 800)
	v := NewView(1)
	nodes := mustTree(b, senderTree)
	gtx := testGtx(600, 200)
	v.Layout(gtx, nodes, "MessageSender", nil, senderNative)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		gtx.Ops.Reset()
		v.Layout(gtx, nodes, "MessageSender", nil, senderNative)
	}
}

func BenchmarkSenderRelayout(b *testing.B) {
	senderStyles(b)
	windowSize = image.Pt(1000, 800)
	v := NewView(1)
	nodes := mustTree(b, senderTree)
	gtx := testGtx(600, 200)
	v.Layout(gtx, nodes, "MessageSender", nil, senderNative)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		gtx.Ops.Reset()
		v.dirtyGen++
		v.Layout(gtx, nodes, "MessageSender", nil, senderNative)
	}
}

func BenchmarkSenderNewTree(b *testing.B) {
	senderStyles(b)
	windowSize = image.Pt(1000, 800)
	v := NewView(1)
	trees := [2][]*Node{mustTree(b, senderTree), mustTree(b, senderTree)}
	gtx := testGtx(600, 200)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		gtx.Ops.Reset()
		v.Layout(gtx, trees[i&1], "MessageSender", nil, senderNative)
	}
}

func BenchmarkParseSenderTree(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := ParseTree([]byte(senderTree)); err != nil {
			b.Fatal(err)
		}
	}
}

func testOverlayFixedModal(t *testing.T) {
	withStyles(t, func(n *Node, s *css.Style) {
		switch n.ID {
		case "backdrop":
			s.Position = css.PosFixed
			s.Left, s.Right, s.Top, s.Bottom = px(0), px(0), px(0), px(0)
			s.Background.Color = color.NRGBA{A: 0x80}
		case "modal":
			s.Position = css.PosFixed
			s.Left, s.Right, s.Top, s.Bottom = px(0), px(0), px(0), px(0)
			s.Width, s.Height = px(200), px(100)
			s.Margin = [4]css.Length{css.Auto, css.Auto, css.Auto, css.Auto}
		}
	})
	windowSize = image.Pt(800, 600)
	v := NewView(1 << 63)
	v.overlay = true
	gtx := testGtx(800, 600)
	gtx.Constraints = layout.Exact(image.Pt(800, 600))
	v.Layout(gtx, mustTree(t, `[{"t":"div","k":1,"p":{"id":"backdrop"}},{"t":"div","k":2,"p":{"id":"modal"}}]`), "", nil, nil)
	checkBox(t, v, "backdrop", 0, 0, 800, 600)
	checkBox(t, v, "modal", 300, 250, 200, 100)
	// the modal is on top
	if b := v.main.hitTest(f32.Pt(400, 300)); b == nil || b.n.ID != "modal" {
		t.Errorf("hit %v, want modal", b)
	}
	if b := v.main.hitTest(f32.Pt(10, 10)); b == nil || b.n.ID != "backdrop" {
		t.Errorf("hit %v, want backdrop", b)
	}
}

func testZIndexHitOrder(t *testing.T) {
	withStyles(t, func(n *Node, s *css.Style) {
		switch n.ID {
		case "wrap":
			s.Position = css.PosRelative
			s.Width, s.Height = px(100), px(100)
		case "low", "high":
			s.Position = css.PosAbsolute
			s.Left, s.Top = px(0), px(0)
			s.Width, s.Height = px(50), px(50)
			s.ZAuto = false
			s.ZIndex = 1
			if n.ID == "high" {
				s.ZIndex = 5
			}
		}
	})
	// "high" comes first in the tree but has the larger z-index
	v, _ := layoutJS(t, `{"t":"div","k":1,"p":{"id":"wrap"},"c":[{"t":"div","k":2,"p":{"id":"high"}},{"t":"div","k":3,"p":{"id":"low"}}]}`, 300, 300)
	if b := v.main.hitTest(f32.Pt(10, 10)); b == nil || b.n.ID != "high" {
		t.Errorf("hit %v, want high", b)
	}
}

func testHostChildren(t *testing.T) {
	RegisterHost(func(gtx layout.Context, h *Host) layout.Dimensions {
		// a host that pads its children by 5px on each side
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints.Max.X -= 10
		d := h.Children(g)
		c := m.Stop()
		st := op.Offset(image.Pt(5, 5)).Push(gtx.Ops)
		c.Add(gtx.Ops)
		st.Pop()
		return layout.Dimensions{Size: image.Pt(d.Size.X+10, d.Size.Y+10)}
	}, "TestPadded")
	withStyles(t, func(n *Node, s *css.Style) {
		if n.ID == "kid" {
			s.Display = css.DisplayInlineBlock
			s.Width, s.Height = px(40), px(20)
		}
	})
	_, d := layoutJS(t, `{"t":"@","n":"TestPadded","k":1,"c":[{"t":"span","k":2,"p":{"id":"kid"}}]}`, 300, 300)
	if d.Size.X != 50 || d.Size.Y < 30 {
		t.Errorf("host with children: %v, want 50x≥30", d.Size)
	}
}

func absY(b *box) float32 {
	y := b.y + b.relY
	for p := b.lp; p != nil; p = p.lp {
		y += p.y + p.relY
	}
	return y
}

// testInlineBaselines is OfficeHours' status editor: a button holding a
// MrkdwnElement-like native (Gio Baseline), then a 38px text input. As in
// Chrome, the native's text, the button and the input's text share the
// line's baseline, and the input (centred text) doesn't push the line
// taller than itself.
func testInlineBaselines(t *testing.T) {
	RegisterHost(func(gtx layout.Context, h *Host) layout.Dimensions {
		return layout.Dimensions{Size: image.Pt(40, 22), Baseline: 5} // baseline 17px from the top
	}, "TestMrkdwn")
	withStyles(t, func(n *Node, s *css.Style) {
		switch n.ID {
		case "line":
			s.Display = css.DisplayBlock
			s.Width = px(400)
		case "in":
			s.Height = px(38)
			s.Width = px(200)
		}
	})
	v, _ := layoutJS(t, `{"t":"div","k":1,"p":{"id":"line"},"c":[`+
		`{"t":"button","k":2,"p":{"id":"btn"},"c":[{"t":"@","n":"TestMrkdwn","k":3,"p":{"id":"emoji"}}]},`+
		`{"t":"input","k":4,"p":{"id":"in","value":"Out of office"}}]}`, 1000, 1000)
	btn, in, line := byID(v, "btn"), byID(v, "in"), byID(v, "line")
	host := byID(v, "emoji")
	if btn == nil || in == nil || line == nil || host == nil {
		t.Fatal("missing boxes")
	}
	if in.base < 0 || btn.lastBase < 0 {
		t.Fatalf("no baselines: input %.1f, button %.1f", in.base, btn.lastBase)
	}
	hostBase := absY(host) + 17
	inBase := absY(in) + in.base
	btnBase := absY(btn) + btn.lastBase
	if !near(hostBase, inBase) || !near(btnBase, inBase) {
		t.Errorf("baselines differ: native %.1f, button %.1f, input %.1f", hostBase, btnBase, inBase)
	}
	// the input's text is centred in its 38px content box
	lh := v.lineHeight(&in.st)
	a, _, _, _ := v.metrics(&in.st)
	if want := in.bd[0] + in.pad[0] + (38-lh)/2 + a; !near(in.base, want) {
		t.Errorf("input baseline %.1f, want %.1f (centred text)", in.base, want)
	}
	if line.h > 38+1 {
		t.Errorf("line box %.1f tall; an input sitting on its bottom edge would add the descent below 38", line.h)
	}
}

// testHostKeysReachDOM: a host component's keys (kit's FormTextInput)
// reach JS as DOM events at its own node, so the plugin's wrapper
// elements see them bubble, and Enter submits the enclosing form.
func testHostKeysReachDOM(t *testing.T) {
	type sent struct {
		k  int64
		ev string
	}
	var got []sent
	testDispatch = func(k int64, ev []byte) { got = append(got, sent{k, string(ev)}) }
	t.Cleanup(func() { testDispatch = nil })
	fired := false
	RegisterHost(func(gtx layout.Context, h *Host) layout.Dimensions {
		if !fired {
			fired = true
			h.DispatchKey(key.Event{Name: key.NameReturn, State: key.Press})
			if !h.SubmitForm() {
				t.Error("no form found")
			}
		}
		return layout.Dimensions{Size: image.Pt(100, 20)}
	}, "TestField")
	withStyles(t, func(n *Node, s *css.Style) {})
	layoutJS(t, `{"t":"form","k":1,"on":{"submit":1},"c":[{"t":"div","k":2,"on":{"keydown":2},"c":[{"t":"@","n":"TestField","k":3}]}]}`, 400, 400)
	var key3, submit1 bool
	for _, s := range got {
		if s.k == 3 && strings.Contains(s.ev, `"type":"keydown"`) && strings.Contains(s.ev, `"key":"Enter"`) {
			key3 = true
		}
		if s.k == 1 && strings.Contains(s.ev, `"type":"submit"`) {
			submit1 = true
		}
	}
	if !key3 || !submit1 {
		t.Errorf("keydown at the field %v, submit at the form %v; dispatched %v", key3, submit1, got)
	}
}

// testNestedNativeSeesInput: a native drawn inside another native's
// children (a sidebar row's <Original> laying out its slots) is first
// drawn during the parent's measure pass, without input; the real pass
// must draw it again with input, or its clicks are lost.
func testNestedNativeSeesInput(t *testing.T) {
	live := 0
	RegisterHost(func(gtx layout.Context, h *Host) layout.Dimensions {
		if gtx.Source.Enabled() {
			live++
		}
		return layout.Dimensions{Size: image.Pt(20, 10)}
	}, "TestLeaf")
	withStyles(t, func(n *Node, s *css.Style) {})
	windowSize = image.Pt(1000, 800)
	v := NewView(1)
	row := func(gtx layout.Context, p Props) layout.Dimensions {
		if e, ok := PropChildren(p); ok {
			return LayoutElement(gtx, e)
		}
		return layout.Dimensions{}
	}
	nodes := mustTree(t, `{"t":"div","k":1,"c":[{"t":"@","n":"Row","k":2,"c":[{"t":"@","n":"TestLeaf","k":3}]}]}`)
	var r input.Router
	for i := 0; i < 3; i++ {
		gtx := testGtx(400, 400)
		gtx.Source = r.Source()
		live = 0
		v.Layout(gtx, nodes, "Row", nil, row)
		if live == 0 {
			t.Fatalf("frame %d: the nested native never ran with input", i)
		}
	}
}

// testNestedNativeSeesNativeAncestors: a native laid out from a patched
// component's children, after the Original entered its own elements,
// matches selectors through those elements, and so do plugin nodes next
// to it. SlimMessageBox patches TextyButtons and hides the emoji button
// with `.c-texty_buttons [data-qa="emoji_toolbar_button"]`; the button
// is drawn by TextyButtonOverflow inside .c-texty_buttons, and saw the
// patched component's host chain instead.
func testNestedNativeSeesNativeAncestors(t *testing.T) {
	outer := Class("c-test_outer")
	leaf := Class("c-test_leaf", "data-qa", "test_leaf_button").Tag("button")
	ran, hidden := 0, 0
	RegisterHost(func(gtx layout.Context, h *Host) layout.Dimensions {
		s := leaf.Enter(gtx, 0, 0)
		defer s.Leave()
		ran++
		if s.Hidden() {
			hidden++
			return layout.Dimensions{}
		}
		return layout.Dimensions{Size: image.Pt(20, 10)}
	}, "TestNestedLeaf")
	SetStyle("test:nested", `.c-test_outer [data-qa="test_leaf_button"]{position:absolute !important;visibility:hidden !important}`+
		`.c-test_outer > .x-plugin{display:none}`)
	t.Cleanup(func() { RemoveStyle("test:nested") })
	windowSize = image.Pt(1000, 800)
	v := NewView(1)
	row := func(gtx layout.Context, p Props) layout.Dimensions {
		s := outer.Enter(gtx, 0, 0)
		defer s.Leave()
		if e, ok := PropChildren(p); ok {
			return LayoutElement(gtx, e)
		}
		return layout.Dimensions{}
	}
	nodes := mustTree(t, `{"t":"@","n":"Row","k":1,"c":[{"t":"@","n":"TestNestedLeaf","k":2},{"t":"span","k":3,"p":{"className":"x-plugin"},"c":["hi"]}]}`)
	for i := 0; i < 2; i++ {
		ran, hidden = 0, 0
		v.Layout(testGtx(400, 400), nodes, "Row", nil, row)
		if ran == 0 || hidden != ran {
			t.Fatalf("frame %d: the leaf drew %d times, hidden %d: .c-test_outer is not its ancestor", i, ran, hidden)
		}
		if len(stack) != 0 {
			t.Fatalf("frame %d: %d elements left on the stack", i, len(stack))
		}
	}
	var plugin *box
	for _, x := range v.extra {
		for _, b := range x.boxes {
			if b.n == nodes[0].C[1] {
				plugin = b
			}
		}
	}
	if plugin == nil {
		t.Fatal("the plugin span was never laid out")
	}
	if plugin.st.Display != css.DisplayNone {
		t.Errorf("the plugin span under the Original's .c-test_outer: display %v, want none", plugin.st.Display)
	}
}

// A plugin's elements take Slack's body line height and base margins, not
// the browser's (sk.base in slack-kit styles).
func testSlackBaseLineBoxes(t *testing.T) {
	v, _ := layoutJS(t, `{"t":"div","k":1,"c":[`+
		`{"t":"p","k":2,"p":{"id":"p"},"c":["alpha"]},`+
		`{"t":"h2","k":3,"p":{"id":"h"},"c":["beta"]},`+
		`{"t":"ul","k":4,"p":{"id":"u"},"c":[{"t":"li","k":5,"p":{"id":"l"},"c":["gamma"]}]},`+
		`{"t":"button","k":6,"p":{"id":"b"},"c":["delta"]}]}`, 1000, 1000)
	for _, c := range []struct {
		id                  string
		line, top, bot, inl float32
	}{
		{"p", 15 * 1.46668, 0, 16, 0},
		{"h", 22 * 1.36365, 0, 0, 0},
		{"u", 15 * 1.46668, 0, 16, 20},
		{"l", 15 * 1.46668, 0, 4, 0},
	} {
		b := byID(v, c.id)
		m := b.st.Margin
		if lh := v.lineHeight(&b.st); !near(lh, c.line) {
			t.Errorf("%s: line %.2f, want %.2f", c.id, lh, c.line)
		}
		if m[0].Px != c.top || m[2].Px != c.bot || m[3].Px != c.inl {
			t.Errorf("%s: margins top %v bottom %v left %v, want %v %v %v", c.id, m[0].Px, m[2].Px, m[3].Px, c.top, c.bot, c.inl)
		}
	}
	if b := byID(v, "b"); !near(v.lineHeight(&b.st), 15*1.2) {
		t.Errorf("button line %.2f, want normal", v.lineHeight(&b.st))
	}
}

// A native's declared kids (ClassDef.Kids) answer :has(): Taut's and
// Slick's StreamerMode blur a private channel's name in an
// InlineChannelEntity through
// .c-inline_channel_entity:has([data-inline-channel-type-icon^="lock"])
// :not([data-qa="activity-item-container"] *) .c-channel_entity__name,
// which looks for the lock icon Slack's InlineChannelIcon puts before the
// name. Natives without declared kids keep answering :has() with false
// and :empty with no.
func TestNativeKidsHas(t *testing.T) {
	defer func() { stack = stack[:0] }()
	var (
		lock    = Class("c-inline_channel_icon c-inline_channel_icon--space", "data-inline-channel-type-icon", "lock").Tag("span")
		hash    = Class("c-inline_channel_icon c-inline_channel_icon--space", "data-inline-channel-type-icon", "channel").Tag("span")
		avLock  = Class("c-base_inline_entity__avatar").Tag("span").Kids(lock)
		avHash  = Class("c-base_inline_entity__avatar").Tag("span").Kids(hash)
		nameDef = Class("c-channel_entity__name").Tag("span")
		private = Class("c-base_inline_entity c-inline_channel_entity").Tag("span").Kids(avLock)
		public  = Class("c-base_inline_entity c-inline_channel_entity").Tag("span").Kids(avHash)
		actRow  = Class("p-activity_ia4_page__item", "data-qa", "activity-item-container")
		plain   = Class("c-message_kit__blocks")
	)
	SetStyle("test:kids", `html.taut-streamer-mode .c-inline_channel_entity:has([data-inline-channel-type-icon^="lock"]):not([data-qa="activity-item-container"] *) .c-channel_entity__name { filter: blur(4px) }
html.taut-streamer-mode .c-inline_channel_entity:hover .c-channel_entity__name { filter: none }
html.taut-streamer-mode .taut-streamer-mode__revealed .c-inline_channel_entity:has([data-inline-channel-type-icon^="lock"]):not([data-qa="activity-item-container"] *) .c-channel_entity__name { filter: none }
.c-message_kit__blocks:empty { color: red }
.c-message_kit__blocks:has(*) { color: blue }`)
	defer RemoveStyle("test:kids")
	g := ctx()
	htmlEl := Class("").Tag("html").Mods("taut-streamer-mode")
	blur := func(entity *ClassDef, st css.State, under *ClassDef) float32 {
		t.Helper()
		h := htmlEl.Enter(g, 0, 1)
		defer h.Leave()
		if under != nil {
			u := under.Enter(g, 0, 0)
			defer u.Leave()
		}
		e := entity.Enter(g, st, 0)
		defer e.Leave()
		s := e.Child(nameDef, 0).Style()
		if s == nil {
			t.Fatal("no style with CSS installed")
		}
		return s.Filter.Blur
	}
	if b := blur(private, 0, nil); b != 4 {
		t.Errorf("private channel name: blur %v, want 4 (the lock icon is a declared kid)", b)
	}
	if b := blur(public, 0, nil); b != 0 {
		t.Errorf("public channel name blurred (%v)", b)
	}
	// the plugin's :hover reveal (0,4,1) loses to its blur rule (0,5,1:
	// :has() and :not() each weigh their argument's class), so a hovered
	// private name stays blurred, as in a browser
	if b := blur(private, css.StateHover, nil); b != 4 {
		t.Errorf("hovered private name: blur %v, want 4 (the more specific blur rule wins)", b)
	}
	// its reveal rule for a hovered thread row (.taut-streamer-mode__revealed,
	// 0,6,1) does win
	revealed := Class("c-virtual_list__item taut-streamer-mode__revealed")
	if b := blur(private, 0, revealed); b != 0 {
		t.Errorf("private name in a revealed thread row: blur %v, want 0", b)
	}
	if b := blur(private, 0, actRow); b != 0 {
		t.Errorf("inside an activity row: blur %v, want the :not() exclusion", b)
	}
	// a native without declared kids: :has() false, :empty not matched
	p := plain.Enter(g, 0, 0)
	if c := p.Style().Color; c == (color.NRGBA{R: 0xff, A: 0xff}) || c == (color.NRGBA{B: 0xff, A: 0xff}) {
		t.Errorf("a native without declared kids matched :empty or :has(): %v", c)
	}
	p.Leave()
}

// A plugin element in document.body (oneko's cat: position fixed,
// pointer-events none) must not swallow clicks meant for the native UI
// under it; a body child that takes pointer events blocks only its own box.
func testOverlayBodyLetsClicksThrough(t *testing.T) {
	withStyles(t, func(n *Node, s *css.Style) {
		switch n.ID {
		case "neko":
			s.Position = css.PosFixed
			s.Left, s.Top = px(100), px(100)
			s.Width, s.Height = px(32), px(32)
			s.PointerEvents = false
		case "card":
			s.Position = css.PosFixed
			s.Left, s.Top = px(300), px(300)
			s.Width, s.Height = px(50), px(50)
		}
	})
	windowSize = image.Pt(400, 400)
	deliverOverlay(OverlayBody, mustTree(t, `[{"t":"div","k":1,"p":{"id":"neko"}},{"t":"div","k":2,"p":{"id":"card"}}]`))
	defer deliverOverlay(OverlayBody, nil)

	var r input.Router
	var btn widget.Clickable
	clicks := 0
	frame := func() {
		gtx := testGtx(400, 400)
		gtx.Source = r.Source()
		for btn.Clicked(gtx) {
			clicks++
		}
		btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{Size: gtx.Constraints.Max} })
		LayoutOverlays(gtx)
		r.Frame(gtx.Ops)
	}
	click := func(p f32.Point) int {
		before := clicks
		frame()
		r.Queue(
			pointer.Event{Kind: pointer.Move, Position: p, Source: pointer.Mouse, Time: 10 * time.Millisecond},
			pointer.Event{Kind: pointer.Press, Position: p, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Time: 20 * time.Millisecond},
			pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Mouse, Time: 30 * time.Millisecond},
		)
		frame()
		frame()
		return clicks - before
	}
	if n := click(f32.Pt(20, 20)); n != 1 {
		t.Errorf("click on the native UI beside the body's elements: %d clicks, want 1", n)
	}
	if n := click(f32.Pt(110, 110)); n != 1 {
		t.Errorf("click through the pointer-events:none element: %d clicks, want 1", n)
	}
	if n := click(f32.Pt(320, 320)); n != 0 {
		t.Errorf("click on a body element that takes pointer events reached the native under it (%d clicks)", n)
	}
}

// Slack's BaseTooltip (client-boot F2XN) renders the child it clones, with
// data-sk="tooltip_parent", and then span[hidden][data-sk=tooltip]. In a
// row of three items whose middle one a Tooltip holds, the row's children
// in Slack's DOM are the first item, the middle one, the hidden span and
// the last item, and selectors match them there: the middle item is the
// row's 2nd child (not the Tooltip's only one) and 3rd from last, the
// last item its 4th child and 4th span, no item its 3rd; "+" from the
// middle item reaches the hidden span, not the last item, and "~" goes on
// past it (ChannelListTyping's `.slick-channel-typing +
// .p-channel_sidebar__channel_suffix` doesn't reach past its Tooltip in
// Slack); the row :has() the span. The same tree laid out apart, as a
// host lays out an Element prop, numbers its roots among themselves.
func TestTooltipChildAsSlacksDOM(t *testing.T) {
	windowSize = image.Pt(1000, 800)
	RegisterHost(func(gtx layout.Context, h *Host) layout.Dimensions { return h.Children(gtx) }, "TestNoElementTip")
	RegisterHostNoElement("TestNoElementTip")
	var inProp *View
	RegisterHost(func(gtx layout.Context, h *Host) layout.Dimensions {
		inProp = h.view
		return h.Element(gtx, "content")
	}, "TestTipDomHost")
	SetStyle("test:tip-dom", `
      .item:first-child { --first: y; }
      .item:last-child { --last: y; }
      .item:only-child { --only: y; }
      .item:nth-child(2) { --nth2: y; }
      .item:nth-child(3) { --nth3: y; }
      .item:nth-child(4) { --nth4: y; }
      .item:nth-of-type(4) { --type4: y; }
      .item:nth-last-child(3) { --last3: y; }
      #b + .item, #pb + .item { --after-b: y; }
      [data-sk=tooltip] + .item { --after-tip: y; }
      #b ~ .item, #pb ~ .item { --sib-b: y; }
      [data-sk=tooltip_parent] { --clone: y; }
      .row:has(> span[hidden][data-sk=tooltip]) { --has-tip: y; }`)
	defer RemoveStyle("test:tip-dom")
	items := func(p string) string {
		return `{"t":"span","k":2,"p":{"id":"` + p + `a","className":"item"},"c":[{"t":"#","v":"a"}]},` +
			`{"t":"@","n":"TestNoElementTip","k":3,"p":{"tip":"hi"},"c":[` +
			`{"t":"span","k":4,"p":{"id":"` + p + `b","className":"item"},"c":[{"t":"#","v":"b"}]}]},` +
			`{"t":"span","k":5,"p":{"id":"` + p + `c","className":"item"},"c":[{"t":"#","v":"c"}]}`
	}
	all := []string{"--first", "--last", "--only", "--nth2", "--nth3", "--nth4", "--type4", "--last3", "--after-b", "--after-tip", "--sib-b", "--clone"}
	want := map[string][]string{
		"a": {"--first"},
		"b": {"--nth2", "--last3", "--clone"},
		"c": {"--last", "--nth4", "--type4", "--after-tip", "--sib-b"},
	}
	check := func(what string, find func(id string) *box) {
		t.Helper()
		for _, id := range []string{"a", "b", "c"} {
			b := find(id)
			if b == nil {
				t.Fatalf("%s: no box for item %s", what, id)
			}
			for _, k := range all {
				if got, exp := b.st.Vars[k] == "y", slices.Contains(want[id], k); got != exp {
					t.Errorf("%s: item %s %s matched %v, want %v (Slack's DOM: a, b, the hidden span, c)", what, id, k, got, exp)
				}
			}
		}
	}

	v := NewView(9002)
	v.Layout(testGtx(400, 100), mustTree(t, `[{"t":"div","k":1,"p":{"id":"row","className":"row"},"c":[`+items("")+`]}]`), "", nil, nil)
	check("in a row", func(id string) *box { return byID(v, id) })
	if row := byID(v, "row"); row == nil || row.st.Vars["--has-tip"] != "y" {
		t.Error(".row:has(> span[hidden][data-sk=tooltip]) didn't match the row")
	}

	// the items as a host's Element prop: the roots of a tree laid out
	// apart, each other's siblings
	v2 := NewView(9003)
	v2.Layout(testGtx(400, 100), mustTree(t, `[{"t":"@","n":"TestTipDomHost","k":1,"p":{"content":{"$el":[`+items("p")+`]}}}]`), "", nil, nil)
	if inProp != v2 || len(v2.extra) == 0 {
		t.Fatalf("the host laid out no Element prop (%d extra trees)", len(v2.extra))
	}
	check("as a host's Element prop", func(id string) *box {
		for _, x := range v2.extra {
			var find func([]*box) *box
			find = func(bs []*box) *box {
				for _, b := range bs {
					if b.n != nil && b.n.ID == "p"+id {
						return b
					}
					if r := find(b.kids); r != nil {
						return r
					}
				}
				return nil
			}
			if b := find(x.boxes); b != nil {
				return b
			}
		}
		return nil
	})
}

// TestNestedNativeSeesScopeMaxHeight guards against sub-scopes inheriting the
// outer View's maxH: when a patched composer lays out its editor child via
// LayoutElement with a tighter Max.Y than the outer View, the editor native
// must receive the sub-scope's Max.Y so it scrolls and clips instead of
// painting past the composer footer.
func TestNestedNativeSeesScopeMaxHeight(t *testing.T) {
	var seen []int
	RegisterHost(func(gtx layout.Context, h *Host) layout.Dimensions {
		seen = append(seen, gtx.Constraints.Max.Y)
		wantH := min(350, gtx.Constraints.Max.Y)
		return layout.Dimensions{Size: image.Pt(200, wantH)}
	}, "TestTallEditor")
	withStyles(t, func(n *Node, s *css.Style) {})
	windowSize = image.Pt(1000, 800)
	v := NewView(1)
	var childDims layout.Dimensions
	box := func(gtx layout.Context, p Props) layout.Dimensions {
		if e, ok := PropChildren(p); ok {
			cg := gtx
			cg.Constraints = layout.Constraints{Max: image.Pt(300, 200)}
			childDims = LayoutElement(cg, e)
		}
		return layout.Dimensions{Size: image.Pt(300, childDims.Size.Y+80)}
	}
	nodes := mustTree(t, `{"t":"div","k":1,"c":[{"t":"@","n":"Box","k":2,"c":[{"t":"@","n":"TestTallEditor","k":3}]}]}`)
	v.Layout(testGtx(400, 600), nodes, "Box", nil, box)
	if len(seen) == 0 {
		t.Fatal("nested native never ran")
	}
	for i, got := range seen {
		if got != 200 {
			t.Errorf("call %d: nested native saw Max.Y=%d, want 200 (sub-scope constraint, not outer View maxH=600)", i, got)
		}
	}
	if childDims.Size.Y != 200 {
		t.Errorf("childDims.Size.Y = %d, want 200", childDims.Size.Y)
	}
}
