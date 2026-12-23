package slackc

import (
	"encoding/json"
	"image"
	"image/color"
	"math"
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

	"github.com/some-du6e/clack/internal/ui/slackc/css"
)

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

func TestFlexGrow(t *testing.T) {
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

func TestFlexShrinkAndMin(t *testing.T) {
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

func TestFlexWrapGapJustify(t *testing.T) {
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

func TestFlexAlignAndColumn(t *testing.T) {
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

func TestAbsolutePositioning(t *testing.T) {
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

func TestMarginsCollapseAndAuto(t *testing.T) {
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

func TestInlineWrap(t *testing.T) {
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

func TestEllipsisAndClamp(t *testing.T) {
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

func TestNativeAndHost(t *testing.T) {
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

func TestEventTargeting(t *testing.T) {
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

func TestControlledInput(t *testing.T) {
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

func TestSlackRoute(t *testing.T) {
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

func TestSteadyFrameAllocs(t *testing.T) {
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

func TestOverlayFixedModal(t *testing.T) {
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

func TestZIndexHitOrder(t *testing.T) {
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

func TestHostChildren(t *testing.T) {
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

// TestInlineBaselines is OfficeHours' status editor: a button holding a
// MrkdwnElement-like native (Gio Baseline), then a 38px text input. As in
// Chrome, the native's text, the button and the input's text share the
// line's baseline, and the input (centred text) doesn't push the line
// taller than itself.
func TestInlineBaselines(t *testing.T) {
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

// TestHostKeysReachDOM: a host component's keys (kit's FormTextInput)
// reach JS as DOM events at its own node, so the plugin's wrapper
// elements see them bubble, and Enter submits the enclosing form.
func TestHostKeysReachDOM(t *testing.T) {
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

// TestNestedNativeSeesInput: a native drawn inside another native's
// children (a sidebar row's <Original> laying out its slots) is first
// drawn during the parent's measure pass, without input; the real pass
// must draw it again with input, or its clicks are lost.
func TestNestedNativeSeesInput(t *testing.T) {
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

// TestNestedNativeSeesNativeAncestors: a native laid out from a patched
// component's children, after the Original entered its own elements,
// matches selectors through those elements, and so do plugin nodes next
// to it. SlimMessageBox patches TextyButtons and hides the emoji button
// with `.c-texty_buttons [data-qa="emoji_toolbar_button"]`; the button
// is drawn by TextyButtonOverflow inside .c-texty_buttons, and saw the
// patched component's host chain instead.
func TestNestedNativeSeesNativeAncestors(t *testing.T) {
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
