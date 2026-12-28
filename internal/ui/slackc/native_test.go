package slackc

import (
	"image"
	"image/color"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"gioui.org/layout"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
	"github.com/some-du6e/clack/internal/ui/theme"
)

func TestNativeParts(t *testing.T) {
	t.Run("PreTreeNativeDrawsUnpatched", testPreTreeNativeDrawsUnpatched)
	t.Run("UnpatchedRemountKeyed", testUnpatchedRemountKeyed)
	t.Run("InlineNativeStaysInline", testInlineNativeStaysInline)
	t.Run("EmptyNativeTakesNoSpace", testEmptyNativeTakesNoSpace)
	t.Run("EmptyNativeIsNoFlexItem", testEmptyNativeIsNoFlexItem)
	t.Run("SrOnlyTakesNoSpace", testSrOnlyTakesNoSpace)
	t.Run("DescendantSelectorsReachNativeParts", testDescendantSelectorsReachNativeParts)
	t.Run("MessageLoggerHostWrapper", testMessageLoggerHostWrapper)
	t.Run("TextInkMatchesLabels", testTextInkMatchesLabels)
	t.Run("NativeTransitionsFollowCSS", testNativeTransitionsFollowCSS)
	t.Run("TransitionProgress", testTransitionProgress)
	t.Run("UserCSSStylesNativeWidgets", testUserCSSStylesNativeWidgets)
	t.Run("ViewContentsTabBar", testViewContentsTabBar)
	t.Run("ContentsAtRootIsTransparent", testContentsAtRootIsTransparent)
	t.Run("ChatTabsTopBar", testChatTabsTopBar)
	t.Run("FillingNativeLaidOutOnce", testFillingNativeLaidOutOnce)
}

// recBridge records renders and unmounts by root.
type recBridge struct {
	renders   []recRender
	unmounted []uint64
}

type recRender struct {
	root uint64
	name string
}

func (b *recBridge) Render(root uint64, name string, props []byte) {
	b.renders = append(b.renders, recRender{root, name})
}
func (b *recBridge) RenderFn(root uint64, fn int64, args []byte)          {}
func (b *recBridge) Unmount(root uint64)                                  { b.unmounted = append(b.unmounted, root) }
func (b *recBridge) Dispatch(target int64, event []byte)                  {}
func (b *recBridge) Call(fn int64, args []byte, done func([]byte, error)) {}
func (b *recBridge) SetRects(rects map[int64][4]float32)                  {}
func (b *recBridge) SetViewport(w, h, dpr float32, dark bool)             {}

func (b *recBridge) last(name string) uint64 {
	for i := len(b.renders) - 1; i >= 0; i-- {
		if b.renders[i].name == name {
			return b.renders[i].root
		}
	}
	return 0
}

// boxNative records the props it was drawn with.
type boxNative struct {
	calls int
	props []Props
}

func (n *boxNative) props0() Props {
	return Props{"$key": "k1", "children": []any{Child("Part", Props{"x": 1}, nativeFn)}}
}
func (n *boxNative) draw(gtx layout.Context, p Props) layout.Dimensions {
	n.calls++
	n.props = append(n.props, p)
	return layout.Dimensions{Size: image.Pt(100, 40)}
}

func guardEnv(t *testing.T, names ...string) *recBridge {
	t.Helper()
	b := &recBridge{}
	SetBridge(b)
	SetPatched(names)
	t.Cleanup(func() { Reset(); SetBridge(nil) })
	return b
}

func guardCtx() layout.Context {
	gtx := ctx()
	gtx.Constraints.Max = image.Pt(400, 400)
	return gtx
}

// Until a plugin's first tree arrives a Component native draws as it does
// unpatched, with nil props: given the props built for JS it took them for
// <Original>'s, and the composer drew nothing until JS answered. A Render
// native keeps getting its own props, as unpatched.
func testPreTreeNativeDrawsUnpatched(t *testing.T) {
	guardEnv(t, "Box", "Row", "Lazy")
	gtx := guardCtx()
	n := &boxNative{}
	if d := Component(gtx, "Box", n, (*boxNative).props0, func(n *boxNative, gtx layout.Context, p Props) layout.Dimensions { return n.draw(gtx, p) }); d.Size.Y != 40 {
		t.Fatalf("pre-tree Component drew %v", d.Size)
	}
	if n.calls != 1 || n.props[0] != nil {
		t.Errorf("pre-tree Component native: %d calls, props %v; want nil props (as unpatched)", n.calls, n.props)
	}
	var got Props
	Render(gtx, "Row", Props{"$key": "r1", "a": 1}, func(gtx layout.Context, p Props) layout.Dimensions { got = p; return layout.Dimensions{} })
	if got.IntOr("a", 0) != 1 {
		t.Errorf("pre-tree Render native got %v; want its own props", got)
	}
	got = Props{"stale": true}
	RenderLazy(gtx, "Lazy", func() Props { return Props{"$key": "l1", "b": 2} }, func(gtx layout.Context, p Props) layout.Dimensions { got = p; return layout.Dimensions{} })
	if got != nil {
		t.Errorf("pre-tree RenderLazy native got %v; want nil", got)
	}
	// with a bridge but no tree, or no bridge at all: the same
	SetBridge(nil)
	n.props = nil
	Component(gtx, "Box", n, (*boxNative).props0, func(n *boxNative, gtx layout.Context, p Props) layout.Dimensions { return n.draw(gtx, p) })
	if len(n.props) != 1 || n.props[0] != nil {
		t.Errorf("no bridge: Component native props %v; want nil", n.props)
	}
}

// Unpatched draws every boundary by its native, whatever the plugin's tree
// holds; KeyedTrees says what that was; RemountKeyed drops the instance so
// the next draw mounts a fresh root.
func testUnpatchedRemountKeyed(t *testing.T) {
	b := guardEnv(t, "Box")
	gtx := guardCtx()
	n := &boxNative{}
	draw := func() layout.Dimensions {
		return Component(gtx, "Box", n, (*boxNative).props0, func(n *boxNative, gtx layout.Context, p Props) layout.Dimensions { return n.draw(gtx, p) })
	}
	draw()
	root := b.last("Box")
	if root == 0 {
		t.Fatal("no render reached the bridge")
	}
	if s := KeyedTrees("k1"); s != "Box: no tree yet" {
		t.Errorf("KeyedTrees before a tree = %q", s)
	}
	// a tree that dropped the original: the native isn't called
	if err := Deliver(root, []byte(`[{"t":"div","k":1,"c":[{"t":"#","v":"plugin"}]}]`)); err != nil {
		t.Fatal(err)
	}
	n.calls = 0
	draw()
	if n.calls != 0 {
		t.Fatalf("a tree without <Original> called the native %d times", n.calls)
	}
	if s := KeyedTrees("k1"); s != "Box: 2 nodes without its <Original>" {
		t.Errorf("KeyedTrees = %q", s)
	}
	// Unpatched: the native draws, with nil props
	n.props = nil
	if d := Unpatched(draw); d.Size.Y != 40 || n.calls != 1 || n.props[0] != nil {
		t.Errorf("Unpatched: drew %v, native called %d times with %v", d.Size, n.calls, n.props)
	}
	if unpatched != 0 {
		t.Errorf("unpatched left at %d", unpatched)
	}
	// an empty tree
	if err := Deliver(root, []byte(`[]`)); err != nil {
		t.Fatal(err)
	}
	draw()
	if s := KeyedTrees("k1"); s != "Box: an empty tree" {
		t.Errorf("KeyedTrees = %q", s)
	}
	if got := RemountKeyed("k1"); got != 1 {
		t.Fatalf("RemountKeyed = %d", got)
	}
	if len(b.unmounted) != 1 || b.unmounted[0] != root {
		t.Errorf("unmounted %v, want [%d]", b.unmounted, root)
	}
	if s := KeyedTrees("k1"); s != "" {
		t.Errorf("KeyedTrees after the remount = %q", s)
	}
	n.calls = 0
	draw()
	if fresh := b.last("Box"); fresh == root || fresh == 0 {
		t.Errorf("the next draw rendered root %d (was %d): no fresh root", fresh, root)
	}
	if n.calls != 1 {
		t.Errorf("the fresh root's native drew %d times before its tree", n.calls)
	}
	if RemountKeyed("") != 0 || RemountKeyed("nobody") != 0 || !strings.Contains(KeyedTrees("k1"), "no tree yet") {
		t.Error("RemountKeyed of no key dropped something, or the fresh root is missing")
	}
}

// A plugin's own reaction pill (a button.c-reaction it renders itself in
// a reaction bar, beside Slack's) is drawn with Slack's whole .c-reaction
// rule (client-boot-styles cf726c4f2eaecc74), as in Slack's DOM: a 24px
// round box with 8px padding, Slack's fill and text colour and 4px
// margins, its items centred 4px apart; your pill (--reacted) Slack's
// tint, bold text and its 1px ring. The base sheet's .c-reaction is the
// reduced part the native pill's children lay out under (the native draws
// its box); alone it gave a plugin's pill a flex row and 12px text and no
// box. No plugin CSS is installed: a Slack class on a plugin's element
// looks like Slack's by itself.
func TestPluginOwnReactionLikeSlack(t *testing.T) {
	v, _ := layoutJS(t, `{"t":"div","k":1,"p":{"className":"c-message_kit__reaction_bar c-reaction_bar"},"c":[`+
		`{"t":"button","k":2,"p":{"id":"own","className":"c-button-unstyled c-reaction"},"c":[{"t":"span","k":3,"p":{"id":"a"},"c":["7"]},{"t":"span","k":4,"p":{"id":"b"},"c":["x"]}]},`+
		`{"t":"button","k":5,"p":{"id":"mine","className":"c-button-unstyled c-reaction c-reaction--reacted"},"c":["8"]}]}`, 600, 200)
	hex := func(s string) color.NRGBA {
		c, ok := css.ParseColor(s)
		if !ok {
			t.Fatalf("colour %q", s)
		}
		return c
	}
	own := byID(v, "own")
	if own == nil {
		t.Fatal("no box for the plugin's pill")
	}
	st := &own.st
	if st.Display != css.DisplayInlineFlex {
		t.Errorf("display %v, want inline-flex", st.Display)
	}
	if !near(own.h, 24) {
		t.Errorf("height %.1f, want Slack's 24px", own.h)
	}
	if st.Padding[1] != css.Px(8) || st.Padding[3] != css.Px(8) {
		t.Errorf("padding-inline %v / %v, want 8px", st.Padding[3], st.Padding[1])
	}
	if st.Margin[1] != css.Px(4) || st.Margin[2] != css.Px(4) {
		t.Errorf("margin-right %v, margin-bottom %v, want 4px", st.Margin[1], st.Margin[2])
	}
	if st.Radius[0].Px < 12 {
		t.Errorf("border-radius %v, want Slack's 9999px (round ends)", st.Radius[0])
	}
	if want := hex("#1d1c1d0f"); st.Background.Color != want {
		t.Errorf("background %v, want var(--dt_color-surf-pry) %v", st.Background.Color, want)
	}
	if want := hex("#1d1c1d"); st.Color != want {
		t.Errorf("colour %v, want var(--dt_color-content-pry) %v", st.Color, want)
	}
	if st.FontSize != 12 {
		t.Errorf("font-size %v, want 12px", st.FontSize)
	}
	// its items: centred in the 24px box, 4px apart after the 8px padding
	a, b := byID(v, "a"), byID(v, "b")
	if a == nil || b == nil {
		t.Fatal("no boxes for the pill's items")
	}
	absX := func(b *box) float32 {
		x := b.x + b.relX
		for p := b.lp; p != nil; p = p.lp {
			x += p.x + p.relX
		}
		return x
	}
	ax, bx := absX(a)-absX(own), absX(b)-absX(own)
	if !near(ax, 8) || !near(bx, ax+a.w+4) {
		t.Errorf("items at x %.1f and %.1f in the pill (first %.1f wide), want 8 and 4px after it", ax, bx, a.w)
	}
	if ay := absY(a) - absY(own); !near(ay, (24-a.h)/2) {
		t.Errorf("item at y %.1f in the pill (%.1f tall), want centred in its 24px", ay, a.h)
	}

	mine := byID(v, "mine")
	if mine == nil {
		t.Fatal("no box for the plugin's reacted pill")
	}
	ms := &mine.st
	if want := hex("#e3f8ff"); ms.Background.Color != want {
		t.Errorf("reacted background %v, want var(--dt_color-base-hgl-1) %v", ms.Background.Color, want)
	}
	if want := hex("#1264a3"); ms.Color != want {
		t.Errorf("reacted colour %v, want var(--dt_color-content-hgl-1) %v", ms.Color, want)
	}
	if ms.FontWeight != 700 {
		t.Errorf("reacted font-weight %d, want 700", ms.FontWeight)
	}
	if want := hex("#1264a3"); len(ms.BoxShadow) != 1 || ms.BoxShadow[0].Spread != 1 || ms.BoxShadow[0].Color != want {
		t.Errorf("reacted box-shadow %+v, want 0 0 0 1px var(--dt_color-base-inv-hgl-1) %v", ms.BoxShadow, want)
	}
}

var testRowClass = Class("c-message_kit__background c-message_kit__message")

// A row-level native a plugin wraps in a div (MessageLogger's
// <div className=…><Original/></div> around MessageWrapper), or returns
// bare (BetterBlock), is as tall as the native: its root is a <div>, as in
// Slack's DOM, so it lays out as a block and no line box (no strut descent
// under the row) is added. Nothing tells slackc that but the native itself.
func TestWrappedBlockNativeAddsNoLine(t *testing.T) {
	SetStyle("test:wrap", `.slick-ml-deleted { color: red }`) // CSS active, as with any plugin sheet
	defer RemoveStyle("test:wrap")
	native := func(gtx layout.Context, _ Props) layout.Dimensions {
		st := testRowClass.Enter(gtx, 0, 0)
		defer st.Leave()
		return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, 104)}
	}
	for i, tc := range []struct{ name, comp, tree string }{
		{"div", "TestRowA", `{"t":"div","k":1,"c":[{"t":"@","n":"TestRowA","k":2}]}`},
		{"div.class", "TestRowB", `{"t":"div","k":1,"p":{"className":"slick-ml-deleted"},"c":[{"t":"@","n":"TestRowB","k":2}]}`},
		{"bare", "TestRowC", `{"t":"@","n":"TestRowC","k":2}`},
		// two plugins patching the same row: one wraps the other's wrapper
		{"div>div", "TestRowD", `{"t":"div","k":1,"c":[{"t":"div","k":3,"c":[{"t":"@","n":"TestRowD","k":2}]}]}`},
	} {
		v := NewView(uint64(900 + i))
		var d layout.Dimensions
		for f := 0; f < 3; f++ {
			d = v.Layout(testGtx(600, 400), mustTree(t, tc.tree), tc.comp, nil, native)
		}
		if d.Size.Y != 104 {
			t.Errorf("%s: the view is %d tall around a 104px row", tc.name, d.Size.Y)
		}
	}
}

// An inline native (a span: the sender, a timestamp) stays inline.
func testInlineNativeStaysInline(t *testing.T) {
	SetStyle("test:wrap", `.slick-ml-deleted { color: red }`)
	defer RemoveStyle("test:wrap")
	span := Class("c-message__sender").Tag("span")
	native := func(gtx layout.Context, _ Props) layout.Dimensions {
		st := span.Enter(gtx, 0, 0)
		defer st.Leave()
		return layout.Dimensions{Size: image.Pt(40, 10), Baseline: 2}
	}
	v := NewView(960)
	tree := `{"t":"div","k":1,"c":[{"t":"@","n":"TestSender","k":2},{"t":"@","n":"TestSender","k":3}]}`
	var d layout.Dimensions
	for f := 0; f < 3; f++ {
		d = v.Layout(testGtx(600, 400), mustTree(t, tree), "TestSender", nil, native)
	}
	if b := v.byK[3]; b == nil || b.rect.y0 != v.byK[2].rect.y0 || b.rect.x0 < 40 {
		t.Errorf("two inline natives aren't side by side on one line (view %v)", d.Size)
	}
}

// A native that draws nothing (BaseVisuallyHiddenMessageText, Slack's
// offscreen span) under a bare <Original/> (BetterBlock) takes no space.
func testEmptyNativeTakesNoSpace(t *testing.T) {
	SetStyle("test:wrap", `.slick-ml-deleted { color: red }`)
	defer RemoveStyle("test:wrap")
	empty := func(gtx layout.Context, _ Props) layout.Dimensions { return layout.Dimensions{} }
	v := NewView(950)
	var d layout.Dimensions
	for i := 0; i < 3; i++ {
		d = v.Layout(testGtx(600, 400), mustTree(t, `{"t":"@","n":"TestHiddenText","k":2}`), "TestHiddenText", nil, empty)
	}
	if d.Size.Y != 0 {
		t.Errorf("the view is %d tall around an empty native", d.Size.Y)
	}
}

// A native that draws nothing in a flex row stands for a Slack component
// that rendered null (ThreadSearchButton beside ThreadJump's button with
// find_in_thread off): it's no item, so it adds no gap of its own.
func testEmptyNativeIsNoFlexItem(t *testing.T) {
	SetStyle("test:wrap", `.row { display: flex; gap: 8px } .btn { display: block; width: 36px; height: 36px }`)
	defer RemoveStyle("test:wrap")
	empty := func(gtx layout.Context, _ Props) layout.Dimensions { return layout.Dimensions{} }
	v := NewView(961)
	tree := `{"t":"div","k":1,"p":{"className":"row"},"c":[{"t":"div","k":2,"p":{"className":"btn"}},{"t":"@","n":"TestNull","k":3},{"t":"div","k":4,"p":{"className":"btn"}}]}`
	for i := 0; i < 3; i++ {
		v.Layout(testGtx(600, 400), mustTree(t, tree), "TestNull", nil, empty)
	}
	a, b := v.byK[2], v.byK[4]
	if a == nil || b == nil {
		t.Fatal("the row's items have no boxes")
	}
	if got := b.rect.x0 - a.rect.x1; got != 8 {
		t.Errorf("the buttons either side of an empty native are %vpx apart, want the row's one 8px gap", got)
	}
}

// Slack's .sr-only and .offscreen utility classes are visually hidden:
// a screen-reader label inside a flex tile (BetterGifs' gif.name beside
// <picture><img/></picture>, or "GIF provider" beside its <select>) must
// take no space and must not squish its siblings.
func testSrOnlyTakesNoSpace(t *testing.T) {
	SetStyle("test:sr", `.tile { display: flex; width: 120px; height: 80px } .pic { display: block; width: 100%; height: 100% }`)
	defer RemoveStyle("test:sr")
	v := NewView(962)
	tree := `{"t":"button","k":1,"p":{"className":"c-button-unstyled tile"},"c":[` +
		`{"t":"div","k":2,"p":{"className":"pic"}},` +
		`{"t":"span","k":3,"p":{"className":"sr-only"},"c":["Santa Claus Dancing Christmas Celebration GIF"]},` +
		`{"t":"span","k":4,"p":{"className":"offscreen"},"c":["hidden label"]}]}`
	for i := 0; i < 3; i++ {
		v.Layout(testGtx(600, 400), mustTree(t, tree), "TestSrOnly", nil, func(gtx layout.Context, _ Props) layout.Dimensions { return layout.Dimensions{} })
	}
	if b := v.byK[2]; b == nil || b.rect.x1-b.rect.x0 < 119 {
		t.Errorf("pic box squished by .sr-only sibling: %+v", b)
	}
	for _, k := range []int64{3, 4} {
		if b := v.byK[k]; b != nil && (b.rect.x1-b.rect.x0 > 0 || b.rect.y1-b.rect.y0 > 0) {
			t.Errorf("visually hidden node %d laid out with non-zero rect %+v", k, b.rect)
		}
	}
}

type (
	layoutCtx = layout.Context
	dims      = layout.Dimensions
)

// Natives and the parts they draw themselves (Styled.Child) match
// descendant selectors through the whole element stack, a host node
// included, with Slack's own rules (the base sheet) competing by
// specificity and stopping inheritance.
func testDescendantSelectorsReachNativeParts(t *testing.T) {
	defer func() { stack = stack[:0] }()
	var (
		row     = Class("c-message_kit__background c-message_kit__message")
		body    = Class("c-message_kit__blocks")
		block   = Class("p-rich_text_block")
		section = Class("p-rich_text_section")
		link    = Class("c-link").Tag("a")
		bold    = Class("").Tag("b")
		code    = Class("c-mrkdwn__code").Tag("code")
		button  = Class("c-button-unstyled c-reaction").Tag("button")
		ts      = Class("c-link c-timestamp").Tag("a")
	)
	red := color.NRGBA{R: 0xe0, G: 0x1e, B: 0x5a, A: 0xff}
	green := color.NRGBA{G: 0xff, A: 0xff}
	def := color.NRGBA{R: 1, G: 2, B: 3, A: 255}

	// parts under a row inside a plugin's host <div class="x-wrap">
	type parts struct{ section, link, linkBold, code, bold, button, ts Styled }
	under := func(wrapClass string, f func(p parts)) {
		t.Helper()
		g := ctx()
		hostEl := &fakeHost{classes: []string{wrapClass}}
		c := Styles.Cascade(hostEl, css.PseudoNone, nil, cssEnv())
		hs := css.Compute(&c, nil, cssEnv())
		// host keys are per node and style generation (box.go)
		hostKey++
		pushHost(hostEl, &hs, propsOf(&c), hostKey)
		r := row.Enter(g, 0, 0)
		b := body.Enter(g, 0, 0)
		sc := CurrentScope()
		blk := sc.Child(block, 0)
		sec := blk.Child(section, 0)
		lk := sec.Child(link, 0)
		f(parts{section: sec, link: lk, linkBold: lk.Child(bold, 0), code: sec.Child(code, 0), bold: sec.Child(bold, 0),
			button: b.Child(button, 0), ts: r.Child(ts, 0)})
		b.Leave()
		r.Leave()
		popHost()
	}

	// MessageLogger's red: every part, own color or not
	SetStyle("test:parts", `.slick-ml-deleted, .slick-ml-deleted * { color: #e01e5a !important; }`)
	under("slick-ml-deleted", func(p parts) {
		for name, s := range map[string]Styled{"section": p.section, "link": p.link, "link b": p.linkBold, "code": p.code, "b": p.bold, "button": p.button, "timestamp": p.ts} {
			if c := s.Color(def); c != red {
				t.Errorf(".slick-ml-deleted *: %s is %v, want red", name, c)
			}
		}
	})
	under("other", func(p parts) {
		if p.section.Color(def) != def || p.link.Color(def) != def {
			t.Error("rules for .slick-ml-deleted reached parts of another wrapper")
		}
	})

	// inheritance: the section and its b inherit, the link, its b and the
	// timestamp keep Slack's own color
	SetStyle("test:parts", `.x-tint { color: #00ff00 }`)
	under("x-tint", func(p parts) {
		if c := p.section.Color(def); c != green {
			t.Errorf("section: %v, want inherited green", c)
		}
		if c := p.bold.Color(def); c != green {
			t.Errorf("b: %v, want inherited green", c)
		}
		for name, s := range map[string]Styled{"link": p.link, "link b": p.linkBold, "code": p.code, "timestamp": p.ts, "reaction": p.button} {
			if s.Has("color") {
				t.Errorf("%s took the inherited color (Slack's own rule should keep it native)", name)
			}
		}
	})

	// specificity against Slack's rules
	SetStyle("test:parts", `* { color: #00ff00 } .x-spec .p-rich_text_section .c-link { color: #0000ff } .c-mrkdwn__code { color: #ff00ff }`)
	under("x-spec", func(p parts) {
		if c := p.link.Color(def); c != (color.NRGBA{B: 0xff, A: 0xff}) {
			t.Errorf("a more specific rule than Slack's .c-link: %v", c)
		}
		if c := p.code.Color(def); c != (color.NRGBA{R: 0xff, B: 0xff, A: 0xff}) {
			t.Errorf("an equally specific later rule than Slack's: %v", c)
		}
		if c := p.ts.Color(def); c != def {
			t.Errorf("* beat Slack's .c-timestamp: %v", c)
		}
		if c := p.section.Color(def); c != green {
			t.Errorf("* on the section: %v", c)
		}
	})

	// opacity isn't inherited; text-decoration propagates to inline text
	// but not into an atomic button
	SetStyle("test:parts", `.x-fx { opacity: 0.5; text-decoration: line-through }`)
	under("x-fx", func(p parts) {
		if o := p.section.Opacity(); o != 1 {
			t.Errorf("opacity inherited by a part: %v", o)
		}
		if l, _ := p.linkBold.Deco(); l&css.DecoLineThrough == 0 {
			t.Error("the wrapper's line-through didn't propagate to a word in a link")
		}
		if l, _ := p.button.Deco(); l != 0 {
			t.Error("a decoration propagated into a button")
		}
	})

	// with only Slack's own rules (no plugin CSS) natives skip CSS entirely
	RemoveStyle("test:parts")
	if !Styles.Empty() {
		t.Fatal("the base sheet made the engine non-empty")
	}
	if CurrentScope().Active() {
		t.Fatal("an active scope without CSS")
	}
	if s := (Styled{}).Child(link, 0); s.Style() != nil {
		t.Fatal("the zero Styled has a styled child")
	}
}

var hostKey uint64 = 1 << 40

// fakeHost is a host-tree element (a plugin's wrapper div).
type fakeHost struct{ classes []string }

func (h *fakeHost) Tag() string { return "div" }
func (h *fakeHost) ID() string  { return "" }
func (h *fakeHost) HasClass(c string) bool {
	for _, x := range h.classes {
		if x == c {
			return true
		}
	}
	return false
}
func (h *fakeHost) Classes() []string               { return h.classes }
func (h *fakeHost) Attr(name string) (string, bool) { return "", false }
func (h *fakeHost) Parent() css.Element             { return nil }
func (h *fakeHost) Prev() css.Element               { return nil }
func (h *fakeHost) Index() (int, int)               { return 0, 0 }
func (h *fakeHost) TypeIndex() (int, int)           { return 0, 0 }
func (h *fakeHost) State() css.State                { return 0 }

// MessageLogger's stylesheet as the plugin installs it (Slick
// src/plugins/MessageLogger/index.ts css()): the deleted styles and the
// edit-history classes.
const mlCSSRed = `.slick-ml-deleted, .slick-ml-deleted * { color: #e01e5a !important; }`
const mlCSSOpacity = `.slick-ml-deleted { opacity: 0.5 !important; }`
const mlCSSEdits = `
      .slick-ml-edited-original { display: block; padding: 4px 20px 0 0; opacity: .62; white-space: pre-wrap; word-break: break-word; }
      .slick-ml-edited-original-line { display: block; }
      .slick-ml-edited-original s { text-decoration: line-through; }
      .slick-ml-edit-removed { color: #f27b9f; background: rgba(224, 30, 90, .25); text-decoration: line-through; }
      .slick-ml-edit-added { color: #75d9a5; background: rgba(46, 160, 100, .25); }
      .slick-ml-edited-marker { margin-left: 4px; font-size: .85em; opacity: .72; }`

// The row MessageLogger wraps (<div className="slick-ml-deleted"><Original/>)
// is a native under a host node: its parts see the div, red reaches them,
// and the div's opacity covers them. The edit history is the plugin's own
// markup and takes its classes' styles.
func testMessageLoggerHostWrapper(t *testing.T) {
	defer func() { stack = stack[:0] }()
	row := Class("c-message_kit__background c-message_kit__message")
	sender := Class("c-link--button c-message__sender_button").Tag("button")
	section := Class("p-rich_text_section")
	link := Class("c-link").Tag("a")
	var got map[string]color.NRGBA
	var opac float32
	native := func(gtx layoutCtx, _ Props) dims {
		r := row.Enter(gtx, 0, 0)
		defer r.Leave()
		sb := sender.Enter(gtx, 0, 0)
		got["sender"] = sb.Color(color.NRGBA{})
		sb.Leave()
		sc := CurrentScope()
		sec := sc.Child(section, 0)
		got["text"] = sec.Color(color.NRGBA{})
		got["link"] = sec.Child(link, 0).Color(color.NRGBA{})
		opac = EffectiveOpacity()
		return dims{}
	}
	tree := `{"t":"div","k":1,"p":{"id":"wrap","className":"slick-ml-deleted"},"c":[{"t":"@","n":"MessageWrapper","k":2}]}`
	red := color.NRGBA{R: 0xe0, G: 0x1e, B: 0x5a, A: 0xff}

	SetStyle("test:ml", mlCSSRed+mlCSSEdits)
	defer RemoveStyle("test:ml")
	windowSize = image.Pt(1000, 800)
	v := NewView(1)
	for i := 0; i < 2; i++ {
		got = map[string]color.NRGBA{}
		v.Layout(testGtx(600, 400), mustTree(t, tree), "MessageWrapper", nil, native)
	}
	for _, k := range []string{"sender", "text", "link"} {
		if got[k] != red {
			t.Errorf("red style: the row's %s is %v, want #e01e5a", k, got[k])
		}
	}
	if len(stack) != 0 {
		t.Fatalf("%d elements left on the stack", len(stack))
	}

	SetStyle("test:ml", mlCSSOpacity+mlCSSEdits)
	v = NewView(2)
	for i := 0; i < 2; i++ {
		got = map[string]color.NRGBA{}
		v.Layout(testGtx(600, 400), mustTree(t, tree), "MessageWrapper", nil, native)
	}
	if b := byID(v, "wrap"); b == nil || b.st.Opacity != 0.5 {
		t.Fatalf("opacity style: the wrapper's opacity isn't 0.5")
	}
	if opac != 0.5 {
		t.Errorf("opacity style: the row is drawn at opacity %v, want 0.5", opac)
	}
	if got["text"] != (color.NRGBA{}) {
		t.Errorf("opacity style colored the text: %v", got["text"])
	}

	// the edit history: <div .slick-ml-edited-original><span …-line><span …-edit-removed/><span …-edit-added/></span></div>
	v = NewView(3)
	v.Layout(testGtx(600, 400), mustTree(t, `{"t":"div","k":1,"c":[
		{"t":"div","k":2,"p":{"id":"orig","className":"slick-ml-edited-original"},"c":[
			{"t":"span","k":3,"p":{"id":"line","className":"slick-ml-edited-original-line"},"c":[
				{"t":"span","k":4,"p":{"id":"rm","className":"slick-ml-edit-removed"},"c":["first"]},
				{"t":"span","k":5,"p":{"id":"add","className":"slick-ml-edit-added"},"c":["second"]}]}]},
		{"t":"span","k":6,"p":{"id":"mk","className":"slick-ml-edited-marker"},"c":["(edited)"]}]}`), "X", nil, nil)
	check := func(id string, f func(st *css.Style) bool, what string) {
		t.Helper()
		b := byID(v, id)
		if b == nil {
			t.Fatalf("no box %q", id)
		}
		if !f(&b.st) {
			t.Errorf("%s: %s (got color %v bg %v deco %b opacity %v size %v display %v)", id, what, b.st.Color, b.st.Background.Color, b.st.TextDecoration, b.st.Opacity, b.st.FontSize, b.st.Display)
		}
	}
	check("rm", func(s *css.Style) bool {
		return s.Color == (color.NRGBA{R: 0xf2, G: 0x7b, B: 0x9f, A: 0xff}) && s.Background.Color.R == 224 && s.Background.Color.A == 64 && s.TextDecoration&css.DecoLineThrough != 0
	}, "want #f27b9f on rgba(224,30,90,.25), struck through")
	check("add", func(s *css.Style) bool {
		return s.Color == (color.NRGBA{R: 0x75, G: 0xd9, B: 0xa5, A: 0xff}) && s.Background.Color.G == 160 && s.TextDecoration == 0
	}, "want #75d9a5 on rgba(46,160,100,.25)")
	check("orig", func(s *css.Style) bool { return s.Display == css.DisplayBlock && near(s.Opacity, 0.62) }, "want a block at opacity .62")
	check("line", func(s *css.Style) bool { return s.Display == css.DisplayBlock }, "want a block")
	check("mk", func(s *css.Style) bool { return near(s.Opacity, 0.72) && near(s.FontSize, 15*0.85) }, "want .85em at opacity .72")
}

// A host tree's words ink like the labels around them. UserPronouns'
// 12px rgba(var(--sk_foreground_max_solid)) is #ababad in dark mode, the
// colour of the native timestamp it follows; theme.Text fades that light
// glyph for Gio's linear-light coverage, and slackc painted it at full
// alpha, so the pronouns read heavier than the time beside them.
func testTextInkMatchesLabels(t *testing.T) {
	prev := theme.CurrentTextModel()
	t.Cleanup(func() { theme.SetTextModel(prev) })
	theme.SetTextModel(theme.TextModelLegacy)

	darkTS := color.NRGBA{R: 171, G: 171, B: 173, A: 0xff} // --sk_foreground_max_solid, dark
	lightTS := color.NRGBA{R: 97, G: 96, B: 97, A: 0xff}   // light
	for _, dp := range []float32{1, 2} {
		got := TextInk(darkTS, 400, dp, false)
		want := theme.LabelInk(darkTS, dp, theme.Regular, false)
		if got != want {
			t.Errorf("dark #ababad at %vx: ink %v, the timestamp's label ink %v", dp, got, want)
		}
		if got.A == 0xff {
			t.Errorf("dark #ababad at %vx: drawn at full alpha, want the light-text fade", dp)
		}
		if got := TextInk(lightTS, 400, dp, false); got != lightTS {
			t.Errorf("light #616061 at %vx: ink %v, want it as is (dark ink isn't faded)", dp, got)
		}
		// bold faded 3/4 as much, Black not at all, as labels are
		if got, want := TextInk(darkTS, 700, dp, false), theme.LabelInk(darkTS, dp, theme.Bold, false); got != want {
			t.Errorf("bold at %vx: ink %v, want %v", dp, got, want)
		}
		if got := TextInk(darkTS, 900, dp, false); got != darkTS {
			t.Errorf("black at %vx: ink %v, want it as is", dp, got)
		}
		// the aubergine chrome's lighter fade
		if got, want := TextInk(darkTS, 400, dp, true), theme.LabelInk(darkTS, dp, theme.Regular, true); got != want {
			t.Errorf("chrome at %vx: ink %v, want %v", dp, got, want)
		}
	}

	// Windows inks like Skia: no fade for labels, none here
	theme.SetTextModel(theme.TextModelSkiaWin)
	if got := TextInk(darkTS, 400, 1, false); got != darkTS {
		t.Errorf("Skia model: ink %v, want %v unfaded", got, darkTS)
	}
}

// Natives that draw one of Slack's CSS transitions (NativeTransitionsCSS)
// keep Slack's timing with no CSS and under a sheet that doesn't touch it,
// follow a rule over it, and Slick Snappy's override (every transition
// Slack's stylesheet declares at .01ms, no delay) makes them instant.
func testNativeTransitionsFollowCSS(t *testing.T) {
	defer func() { stack = stack[:0] }()
	var (
		sepRow  = Class("p-thread_separator_row_generic").Mods("p-thread_separator_row_generic--ghost")
		sepIn   = Class("p-threads_flexpane__separator")
		sepLine = Class("p-threads_flexpane__separator_line p-threads_flexpane__separator_line__read").Tag("hr")
		banner  = Class("channelJoinBannerOuterWrapper__TpBQA").Mods("animateSlideDown__Bj5IF")
		block   = Class("block__G68co")
		other   = Class("c-button")
	)
	type got struct{ dur, delay time.Duration }
	query := func() (ghost, notGhost, bannerT, bannerO, blockH, unrelated got) {
		t.Helper()
		sc := CurrentScope()
		q := func(s Styled, prop string, def, defDelay time.Duration) got {
			d, dl := s.Transition(prop, def, defDelay)
			return got{d, dl}
		}
		ghost = q(sc.Child(sepRow, 1).Child(sepIn, 0).Child(sepLine, 0), "opacity", time.Second, time.Minute)
		notGhost = q(sc.Child(sepRow, 0).Child(sepIn, 0).Child(sepLine, 0), "opacity", time.Second, time.Minute)
		bannerT = q(sc.Child(banner, 1), "transform", time.Second, 0)
		bannerO = q(sc.Child(banner, 1), "opacity", time.Second, 0)
		blockH = q(sc.Child(block, 0), "height", time.Second, 0)
		unrelated = q(sc.Child(other, 0), "opacity", 7*time.Millisecond, 0)
		return
	}
	approx := func(g got, dur, delay time.Duration) bool {
		near := func(a, b time.Duration) bool { return a-b < time.Microsecond && b-a < time.Microsecond }
		return near(g.dur, dur) && near(g.delay, delay)
	}

	// no CSS: every native keeps its own (default) timing, at no cost
	if g, _, _, _, _, u := query(); g != (got{time.Second, time.Minute}) || u != (got{7 * time.Millisecond, 0}) {
		t.Fatalf("no CSS: ghost %v, unrelated %v: want the natives' defaults", g, u)
	}

	// a sheet that doesn't touch transitions: Slack's own rules (base sheet)
	SetStyle("x-theme", ".c-message_kit__message { color: red }")
	defer RemoveStyle("x-theme")
	g, ng, bt, bo, bh, u := query()
	if !approx(g, 100*time.Millisecond, 3*time.Second) {
		t.Errorf("theme: ghost line %v, want Slack's opacity .1s 3s", g)
	}
	if ng != (got{time.Second, time.Minute}) {
		t.Errorf("theme: a separator that isn't the ghost got %v, want its default (no Slack rule reaches it)", ng)
	}
	if !approx(bt, 300*time.Millisecond, 0) || !approx(bo, 300*time.Millisecond, 0) {
		t.Errorf("theme: join banner transform %v opacity %v, want Slack's .3s", bt, bo)
	}
	if !approx(bh, 250*time.Millisecond, 0) {
		t.Errorf("theme: agent block %v, want Slack's height .25s", bh)
	}
	if u != (got{7 * time.Millisecond, 0}) {
		t.Errorf("theme: unrelated native %v, want its default", u)
	}

	// Snappy's override, as its transitions scan emits it for Slack's
	// stylesheet (the page's copy of NativeTransitionsCSS)
	SetStyle("plugin:Snappy:transitions:0", `.p-thread_separator_row_generic.p-thread_separator_row_generic--ghost .p-threads_flexpane__separator_line__read,
.c-message_list__unread_divider--ghost .c-message_list__unread_divider__separator,
.channelJoinBannerOuterWrapper__TpBQA,
.block__G68co { transition-duration: .01ms !important; transition-delay: 0s !important; }`)
	g, _, bt, bo, bh, _ = query()
	for name, x := range map[string]got{"ghost": g, "banner transform": bt, "banner opacity": bo, "block": bh} {
		if !approx(x, 10*time.Microsecond, 0) {
			t.Errorf("Snappy: %s %v, want .01ms with no delay", name, x)
		}
	}
	RemoveStyle("plugin:Snappy:transitions:0")

	// transition: none from user.css: the native changes at once
	SetStyle("slick:user", ".block__G68co { transition: none }")
	defer RemoveStyle("slick:user")
	if _, _, _, _, bh, _ = query(); bh != (got{}) {
		t.Errorf("transition: none: agent block %v, want 0, 0", bh)
	}
}

func testTransitionProgress(t *testing.T) {
	t0 := time.Unix(1000, 0)
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	cases := []struct {
		now        time.Duration
		dur, delay time.Duration
		p          float32
		done       bool
	}{
		{0, 100 * time.Millisecond, 3 * time.Second, 0, false},
		{3*time.Second + 50*time.Millisecond, 100 * time.Millisecond, 3 * time.Second, .5, false},
		{4 * time.Second, 100 * time.Millisecond, 3 * time.Second, 1, true},
		{0, 10 * time.Microsecond, 0, 0, false}, // Snappy: over on the next frame
		{time.Millisecond, 10 * time.Microsecond, 0, 1, true},
		{0, 0, 0, 1, true},
		{0, 200 * time.Millisecond, -100 * time.Millisecond, .5, false}, // a negative delay starts partway
	}
	for _, c := range cases {
		p, done := TransitionProgress(t0, at(c.now), c.dur, c.delay)
		if done != c.done || p-c.p > 1e-3 || c.p-p > 1e-3 {
			t.Errorf("now %v dur %v delay %v: %v %v, want %v %v", c.now, c.dur, c.delay, p, done, c.p, c.done)
		}
	}
}

// Slick's custom CSS (stylesheet "slick:user", installed after
// "slick:theme") styles native widgets like it styles Slack's page: an
// equally specific !important user rule beats the theme's, display:none
// hides a native element, and removing the custom CSS gives the theme back.
func testUserCSSStylesNativeWidgets(t *testing.T) {
	defer func() { stack = stack[:0] }()
	SetStyle("slick:theme", ".x-ucss-sender{color:#00ff00 !important}")
	defer RemoveStyle("slick:theme")
	SetStyle("slick:user", ".x-ucss-sender{color:#ff0000 !important}\n.x-ucss-gone{display:none}")
	defer RemoveStyle("slick:user")

	fallback := color.NRGBA{R: 1, G: 2, B: 3, A: 255}
	colorOf := func() color.NRGBA {
		t.Helper()
		s := Class("x-ucss-sender").Enter(ctx(), 0, 0)
		defer s.Leave()
		return s.Color(fallback)
	}
	if c := colorOf(); c != (color.NRGBA{R: 255, A: 255}) {
		t.Errorf("with user.css: color %v, want user.css's #ff0000 over the theme's", c)
	}
	s := Class("x-ucss-gone").Enter(ctx(), 0, 0)
	hidden := s.Hidden()
	s.Leave()
	if !hidden {
		t.Error("user.css display:none didn't hide the native element")
	}
	RemoveStyle("slick:user")
	if c := colorOf(); c != (color.NRGBA{G: 255, A: 255}) {
		t.Errorf("user.css removed: color %v, want the theme's #00ff00", c)
	}
}

// viewContentsCSS is the layered sheet taut's RenderedViewContents shape
// installs (Slack's own layout for .p-view_contents), read from the JS so
// the two can't drift.
func viewContentsCSS(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("../../taut/js/04_react.js")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`const VIEW_CONTENTS_CSS =\s*'([^']+)'`).FindSubmatch(src)
	if m == nil {
		t.Fatal("no VIEW_CONTENTS_CSS in 04_react.js")
	}
	return string(m[1])
}

// testViewContentsTabBar: the primary view element as taut draws
// RenderedViewContents (a host div around Clack's body slot) with a bar a
// plugin put first inside it, styled the way Slick's ChatTabs does: the
// view pads its top by the bar's height only while it :has(> the bar),
// the bar is absolutely positioned over that padding, and the body slot
// gets exactly the height left (a native fills what it is given).
func testViewContentsTabBar(t *testing.T) {
	SetStyle("test:view-contents", viewContentsCSS(t))
	SetStyle("test:tabs", `
		.tabs-layout { display:contents; }
		.tabs-layout .p-view_contents--primary:has(> .tabs) { padding-top:var(--tabs-h, 0px); }
		.tabs { position:absolute; top:0; left:0; right:0; z-index:1; height:40px; }`)
	t.Cleanup(func() { RemoveStyle("test:view-contents"); RemoveStyle("test:tabs") })
	windowSize = image.Pt(1000, 800)

	run := func(withBar bool) (*View, layout.Constraints) {
		t.Helper()
		bar := ""
		if withBar {
			bar = `{"t":"div","k":3,"p":{"className":"tabs","id":"bar"},"c":[{"t":"#","v":"tabs"}]},`
		}
		js := `[{"t":"div","k":1,"p":{"className":"tabs-layout","style":{"--tabs-h":"40px"}},"c":[
			{"t":"div","k":2,"p":{"className":"p-view_contents p-view_contents--primary p-workspace__primary_view","id":"pv"},"c":[` + bar + `
				{"t":"@","n":"Body","k":4,"p":{"id":"body","style":{"flex":"1 1 0","minHeight":0,"minWidth":0}}}]}]}]`
		var got layout.Constraints
		native := func(gtx layout.Context, p Props) layout.Dimensions {
			got = gtx.Constraints
			return layout.Dimensions{Size: gtx.Constraints.Max}
		}
		v := NewView(1)
		gtx := testGtx(600, 400)
		gtx.Constraints.Min = gtx.Constraints.Max
		d := v.Layout(gtx, mustTree(t, js), "Body", nil, native)
		if d.Size != image.Pt(600, 400) {
			t.Errorf("view dims %v, want the panel's 600x400", d.Size)
		}
		return v, got
	}

	v, cs := run(true)
	checkBox(t, v, "pv", 0, 0, 600, 400)
	checkBox(t, v, "bar", 0, 0, 600, 40)
	checkBox(t, v, "body", 0, 40, 600, 360)
	if cs.Min != image.Pt(600, 360) || cs.Max != image.Pt(600, 360) {
		t.Errorf("body native constraints %v, want exactly 600x360 (the panel less the bar)", cs)
	}

	// no bar: no padding, the body has the whole view
	v, cs = run(false)
	checkBox(t, v, "body", 0, 0, 600, 400)
	if cs.Max != image.Pt(600, 400) {
		t.Errorf("body native constraints without the bar %v", cs)
	}
}

// testContentsAtRootIsTransparent: a display:contents element at a
// tree's top (ChatTabs' layout div around ClientPrimaryView) leaves its
// children laid out against the scope: a 100% height resolves against the
// scope's height instead of the wrapper's auto height.
func testContentsAtRootIsTransparent(t *testing.T) {
	SetStyle("test:contents-root", `.full{height:100%;display:flex;flex-direction:column} .wrap{display:contents}`)
	t.Cleanup(func() { RemoveStyle("test:contents-root") })
	windowSize = image.Pt(1000, 800)
	for _, js := range []string{
		`[{"t":"div","k":2,"p":{"className":"full","id":"v"}}]`,
		`[{"t":"div","k":1,"p":{"className":"wrap"},"c":[{"t":"div","k":2,"p":{"className":"full","id":"v"}}]}]`,
		`[{"t":"div","k":1,"p":{"className":"wrap"},"c":[{"t":"div","k":3,"p":{"className":"wrap"},"c":[{"t":"div","k":2,"p":{"className":"full","id":"v"}}]}]}]`,
	} {
		v := NewView(1)
		gtx := testGtx(600, 400)
		gtx.Constraints.Min = gtx.Constraints.Max
		v.Layout(gtx, mustTree(t, js), "X", nil, nil)
		checkBox(t, v, "v", 0, 0, 600, 400)
	}
}

// testChatTabsTopBar: ChatTabs' full-width bar, which the plugin positions
// absolutely over padding it puts on an element Clack doesn't have, takes
// its own row across the workspace-wide tree, above what <Original> gets,
// instead of covering it.
func testChatTabsTopBar(t *testing.T) {
	SetStyle("test:tabs-top", `
		.slick-chat-tabs-layout { display:contents !important; }
		.slick-chat-tabs { position:absolute !important; top:0 !important; left:0 !important; right:0 !important; height:40px; }`)
	SetStyle("test:tabs-top-clack", ChatTabsTopBarCSS)
	t.Cleanup(func() { RemoveStyle("test:tabs-top"); RemoveStyle("test:tabs-top-clack") })
	windowSize = image.Pt(1000, 800)

	js := `[{"t":"div","k":1,"p":{"className":"slick-chat-tabs-layout","data-position":"top"},"c":[
		{"t":"div","k":3,"p":{"className":"slick-chat-tabs","id":"bar"},"c":[{"t":"#","v":"tabs"}]},
		{"t":"@","n":"Body","k":4,"p":{"id":"body"}}]}]`
	var got layout.Constraints
	v := NewView(1)
	gtx := testGtx(600, 400)
	gtx.Constraints.Min = gtx.Constraints.Max
	v.Layout(gtx, mustTree(t, js), "Body", nil, func(gtx layout.Context, _ Props) layout.Dimensions {
		got = gtx.Constraints
		return layout.Dimensions{Size: gtx.Constraints.Max}
	})
	checkBox(t, v, "bar", 0, 0, 600, 40)
	checkBox(t, v, "body", 0, 40, 600, 360)
	if got.Max != image.Pt(600, 360) {
		t.Errorf("primary view constraints %v, want 600x360 (the panel less the bar)", got)
	}
}

// A native that fills its box is laid out once a frame, also in the frames
// that lay its plugin's tree out again (a new size, a restyle: a hover under
// plugin CSS). It was measured first, so a channel under ChatTabs was laid
// out twice in each. One marked so that doesn't fill still gets its size.
func testFillingNativeLaidOutOnce(t *testing.T) {
	js := `[{"t":"div","k":1,"p":{"style":{"display":"flex","flexDirection":"column","height":"100%"}},"c":[
		{"t":"div","k":3,"p":{"id":"bar","style":{"height":"40px"}}},
		{"t":"@","n":"FillBody","k":4,"p":{"id":"body","style":{"flex":"1 1 0","minHeight":0}}}]}]`
	calls, short := 0, 0
	native := func(gtx layout.Context, _ Props) layout.Dimensions {
		calls++
		return layout.Dimensions{Size: gtx.Constraints.Max.Sub(image.Pt(0, short))}
	}
	run := func(marked bool) (first, still, restyled int) {
		if marked {
			MarkFills("FillBody")
			defer delete(fillNatives, "FillBody")
		}
		v, tree := NewView(1), mustTree(t, js)
		frame := func() int {
			calls = 0
			gtx := testGtx(600, 400)
			gtx.Constraints.Min = gtx.Constraints.Max
			v.Layout(gtx, tree, "FillBody", nil, native)
			return calls
		}
		first, still = frame(), frame()
		v.needStyle = true
		restyled = frame()
		if short == 0 {
			checkBox(t, v, "body", 0, 40, 600, 360)
		} else if b := byID(v, "body"); b.natReal.h != float32(360-short) || b.natReal != b.natLaid {
			t.Errorf("marked %v: a native %dpx short: drawn %v, laid out as %v", marked, short, b.natReal, b.natLaid)
		}
		return
	}
	if a, b, c := run(false); a != 2 || b != 1 || c != 2 {
		t.Errorf("control: an unmarked native laid out %d, %d and %d times (first, still, restyled), want 2, 1 and 2", a, b, c)
	}
	if a, b, c := run(true); a != 1 || b != 1 || c != 1 {
		t.Errorf("a filling native laid out %d, %d and %d times (first, still, restyled), want once each", a, b, c)
	}
	short = 25
	run(false)
	run(true)
}
