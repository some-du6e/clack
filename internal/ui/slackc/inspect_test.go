package slackc

import (
	"image"
	"image/color"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
	"github.com/some-du6e/clack/internal/ui/theme"
)

func TestInspectAndLayers(t *testing.T) {
	t.Run("InspectHitsComponents", testInspectHitsComponents)
	t.Run("InspectHeldHits", testInspectHeldHits)
	t.Run("InspectNotesExperiments", testInspectNotesExperiments)
	t.Run("InspectTreeBoxes", testInspectTreeBoxes)
	t.Run("InspectMarks", testInspectMarks)
}

// A popup that lays its content out before it draws its card (ProfileCard,
// every popups.Popover) records the card first, as an inspect mark, and
// closes it at the card's box (EndCardAt): the content is inside the card
// (its chain reaches the card's element), its components are what the
// picker finds over them, the card's element wherever nothing inside it
// is, and the layer takes the card as its box. The element the card enters
// for its styles (recorded after the content) has no area.
func TestInspectCardMarkHoldsContent(t *testing.T) {
	cardClass := Class("p-test_card", "role", "dialog")
	card := image.Rect(100, 80, 300, 240)
	var r input.Router
	var f InspectFrame
	frame := func() {
		gtx := testGtx(400, 300)
		gtx.Source = r.Source()
		InspectBegin(&f, r.Source())
		lm := InspectOverlay("profile card (test)")
		cm := cardClass.Inspect(0)
		m := op.Record(gtx.Ops)
		func() {
			defer op.Offset(image.Pt(20, 30)).Push(gtx.Ops).Pop()
			InspectAs("Inner").End(gtx, image.Pt(80, 40))
		}()
		call := m.Stop()
		st := cardClass.Enter(gtx, 0, 0)
		func() {
			defer op.Offset(card.Min).Push(gtx.Ops).Pop()
			call.Add(gtx.Ops)
		}()
		st.Leave()
		cm.EndCardAt(gtx, card)
		lm.EndCard(gtx)
		InspectEnd()
		r.Frame(gtx.Ops)
	}
	frame()
	if got := pickedAt(&r, &f, f32.Pt(150, 130)); got != "Inner" {
		t.Errorf("over the card's content: picked %q, want its component Inner", got)
	}
	inner, layer := -1, -1
	for i := range f.Nodes {
		switch n := &f.Nodes[i]; {
		case n.Kind == InspectComponent && n.Name == "Inner":
			inner = i
		case n.Kind == InspectLayer:
			layer = i
		}
	}
	inCard := false
	for _, j := range f.Chain(inner) {
		if n := &f.Nodes[j]; n.Kind == InspectElement && n.Sized() && n.Tag() == "div" {
			inCard = true
		}
	}
	if !inCard {
		t.Error("the content's component isn't inside the card's element")
	}
	if layer < 0 || f.Nodes[layer].Size != card.Size() {
		t.Errorf("the layer's box: node %d, want the card's %v", layer, card.Size())
	}
	frame()
	if got := pickedAt(&r, &f, f32.Pt(280, 220)); got != "div.p-test_card" {
		t.Errorf("over the card's padding: picked %q, want the card's div.p-test_card", got)
	}
}

// pickedAt moves the pointer to p over the areas f put down in the frame
// just routed and names what the picker would take there: of the nodes
// hit, the one recorded last (an element by its selector).
func pickedAt(r *input.Router, f *InspectFrame, p f32.Point) string {
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
	hits := f.ReadHits(r.Source(), func(time.Duration) (f32.Point, bool) { return p, true })
	best := -1
	for _, h := range hits {
		best = max(best, h.Node)
	}
	if best < 0 {
		return ""
	}
	n := &f.Nodes[best]
	if n.Kind == InspectElement {
		return n.Tag() + "." + strings.Join(n.Classes(), ".")
	}
	return n.Name
}

// A popup that lays out what its card holds before it enters the card's
// element (ProfileCard, every popups.Popover), then boxes the card
// (InspectCard): the card's element, recorded after the content, gets no
// area of its own, so the content's components are what the picker finds
// over them (it keeps the node recorded last), and the layer, given the
// card as its box, everywhere else on the card (review of a8fa243c: the
// card's element came out on top everywhere).
func TestInspectCardAfterContent(t *testing.T) {
	cardClass := Class("p-test_card", "role", "dialog")
	card := image.Rect(100, 80, 300, 240)
	var r input.Router
	var f InspectFrame
	frame := func() {
		gtx := testGtx(400, 300)
		gtx.Source = r.Source()
		InspectBegin(&f, r.Source())
		lm := InspectOverlay("popover (test)")
		m := op.Record(gtx.Ops)
		func() {
			defer op.Offset(image.Pt(20, 30)).Push(gtx.Ops).Pop()
			InspectAs("Inner").End(gtx, image.Pt(80, 40))
		}()
		call := m.Stop()
		st := cardClass.Enter(gtx, 0, 0)
		func() {
			defer op.Offset(card.Min).Push(gtx.Ops).Pop()
			call.Add(gtx.Ops)
		}()
		InspectCard(gtx, card)
		st.Leave()
		lm.EndCard(gtx)
		InspectEnd()
		r.Frame(gtx.Ops)
	}
	frame()
	if got := pickedAt(&r, &f, f32.Pt(150, 130)); got != "Inner" {
		t.Errorf("over the card's content: picked %q, want its component Inner", got)
	}
	frame()
	if got := pickedAt(&r, &f, f32.Pt(280, 220)); got != "popover (test)" {
		t.Errorf("over the card's padding: picked %q, want the popup's layer (the card its box)", got)
	}
}

// A plugin's overlay root (api.modal, api.menu, a <dialog> shown modal:
// LayoutOverlays) is a popup layer of the inspect tool's record, as the
// shell's overlays are: what its tree draws reports the layer as its
// region (review of a8fa243c: picks in a Taut or Slick modal reported the
// window column under it).
func TestInspectPluginOverlayLayer(t *testing.T) {
	withStyles(t, func(n *Node, s *css.Style) {
		if n.ID == "card" {
			s.Position = css.PosFixed
			s.Left, s.Top = px(120), px(90)
			s.Width, s.Height = px(160), px(100)
			s.PointerEvents = true
		}
	})
	windowSize = image.Pt(400, 300)
	const root = 1<<52 | 77
	deliverOverlay(root, mustTree(t, `[{"t":"div","k":1,"p":{"id":"card","className":"c-sk-modal"}}]`))
	defer deliverOverlay(root, nil)
	var r input.Router
	var f InspectFrame
	var ops op.Ops
	func() {
		LockFrame()
		defer UnlockFrame()
		gtx := layout.Context{Ops: &ops, Now: time.Unix(5000, 0), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(400, 300)), Source: r.Source()}
		Frame(gtx)
		InspectBegin(&f, r.Source())
		LayoutOverlays(gtx)
		InspectEnd()
	}()
	r.Frame(&ops)
	tree := -1
	for i := range f.Nodes {
		if f.Nodes[i].Kind == InspectTree {
			tree = i
		}
	}
	if tree < 0 {
		t.Fatalf("no plugin tree recorded (%d nodes)", len(f.Nodes))
	}
	layer := ""
	for _, j := range f.Chain(tree) {
		if n := &f.Nodes[j]; n.Kind == InspectLayer {
			layer = n.Name
			break
		}
	}
	if !strings.HasPrefix(layer, "plugin") {
		t.Errorf("the plugin overlay's tree is in layer %q, want a plugin layer of its own", layer)
	}
}

// A plugin tree's title tooltip (drawTip) is a tooltip layer of the
// record in both themes (review of a8fa243c: only dark mode's outline
// went through theme.TooltipShape, so in a light theme, Karim's, the
// tooltip had no area and the picker went through it).
func TestInspectTreeTooltipEitherTheme(t *testing.T) {
	withStyles(t, func(n *Node, s *css.Style) {
		s.PointerEvents = true
		if n.ID == "btn" {
			s.Display = css.DisplayBlock
			s.Width, s.Height = px(80), px(30)
		}
	})
	windowSize = image.Pt(400, 300)
	prev := env()
	t.Cleanup(func() { Init(prev) })
	for _, dark := range []bool{false, true} {
		Init(Env{Theme: theme.New(dark)})
		v := NewView(91)
		tree := mustTree(t, `{"t":"button","k":1,"p":{"id":"btn","title":"Mute notifications"}}`)
		var r input.Router
		var f InspectFrame
		now := time.Unix(2000, 0)
		frame := func(record bool) {
			gtx := testGtx(400, 300)
			gtx.Now, gtx.Source = now, r.Source()
			if record {
				InspectBegin(&f, r.Source())
			}
			func() {
				defer op.Offset(image.Pt(100, 150)).Push(gtx.Ops).Pop()
				v.Layout(gtx, tree, "Orig", nil, nil)
			}()
			if record {
				InspectEnd()
			}
			r.Frame(gtx.Ops)
		}
		frame(false)
		b := v.main.hitTest(f32.Pt(10, 10))
		if b == nil {
			t.Fatal("no box under the button")
		}
		// resting on the button past the tooltip's 500 ms
		v.tip = tipState{b: b, text: "Mute notifications", since: now}
		now = now.Add(600 * time.Millisecond)
		frame(true)
		found := false
		for i := range f.Nodes {
			if n := &f.Nodes[i]; n.Kind == InspectLayer && n.Name == "tooltip" && n.Sized() {
				found = true
			}
		}
		if !found {
			t.Errorf("dark %v: the tree's title tooltip isn't a tooltip layer of the record", dark)
		}
		v.Close()
	}
}

var (
	inspMsgClass   = Class("c-message_kit__background c-message_kit__message", "data-qa", "message_container")
	inspReactClass = Class("c-button-unstyled c-reaction", "data-qa", "reactji").Tag("button").Mods("c-reaction--reacted")
	inspItemClass  = Class("c-virtual_list__item", "role", "listitem")
)

// inspectScene lays out a message (20,30 300×60) with a reaction pill
// inside (40,70 50×20), the pill's element entered reacted, and a plain
// Gio handler (not pass-through) drawn after it over the message's right
// part (x ≥ 220), as a toolbar would be.
func inspectScene(gtx layout.Context, blocker *int) {
	func() {
		defer op.Offset(image.Pt(20, 30)).Push(gtx.Ops).Pop()
		item := inspItemClass.EnterAttr(gtx, 0, 0, "data-item-key", "1700000000.000100")
		defer item.Leave()
		Render(gtx, "Message", Props{"channelId": "C0TESTCH01", "$key": "1700000000.000100"}, func(gtx layout.Context, _ Props) layout.Dimensions {
			el := inspMsgClass.Enter(gtx, 0, 0)
			defer el.Leave()
			func() {
				defer op.Offset(image.Pt(20, 40)).Push(gtx.Ops).Pop()
				Render(gtx, "Reaction", nil, func(gtx layout.Context, _ Props) layout.Dimensions {
					st := inspReactClass.Enter(gtx, 0, 1)
					defer st.Leave()
					return layout.Dimensions{Size: image.Pt(50, 20)}
				})
			}()
			return layout.Dimensions{Size: image.Pt(300, 60)}
		})
	}()
	ar := clip.Rect(image.Rect(220, 30, 320, 90)).Push(gtx.Ops)
	event.Op(gtx.Ops, blocker)
	ar.Pop()
}

func names(f *InspectFrame, hits []InspectHit) []string {
	var out []string
	for _, h := range hits {
		out = append(out, f.Nodes[h.Node].Name)
	}
	return out
}

// While a frame is recorded, every component boundary gets a
// pass-through area, and Gio's hit test says which are under the pointer
// and where they are; what a later handler covers isn't.
func testInspectHitsComponents(t *testing.T) {
	var r input.Router
	var f InspectFrame
	var blocker int
	ptr := f32.Point{}
	winAt := func(time.Duration) (f32.Point, bool) { return ptr, true }
	frame := func() {
		gtx := testGtx(400, 300)
		gtx.Source = r.Source()
		InspectBegin(&f, r.Source())
		gtx.Event(pointer.Filter{Target: &blocker, Kinds: pointer.Move | pointer.Press})
		inspectScene(gtx, &blocker)
		InspectEnd()
		r.Frame(gtx.Ops)
	}
	move := func(x, y float32) []InspectHit {
		ptr = f32.Pt(x, y)
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: ptr})
		return f.ReadHits(r.Source(), winAt)
	}
	frame()
	if Inspecting() || CurrentInspectFrame() != nil {
		t.Fatal("still recording after InspectEnd")
	}

	hits := move(50, 75) // on the pill
	if got := names(&f, hits); !slices.Equal(got, []string{"Message", "Reaction"}) {
		t.Fatalf("on the pill: hits %v, want Message and Reaction", got)
	}
	for _, h := range hits {
		want := map[string]image.Point{"Message": {20, 30}, "Reaction": {40, 70}}[f.Nodes[h.Node].Name]
		if h.Origin != want {
			t.Errorf("%s's origin %v, want %v", f.Nodes[h.Node].Name, h.Origin, want)
		}
	}
	pill := hits[1].Node
	n := &f.Nodes[pill]
	if n.Size != image.Pt(50, 20) {
		t.Errorf("the pill's size %v, want 50×20", n.Size)
	}
	// its element: the class entered inside it, reacted
	var el *InspectNode
	for i := range f.Nodes {
		if f.Nodes[i].Parent == pill && f.Nodes[i].Kind == InspectElement {
			el = &f.Nodes[i]
		}
	}
	if el == nil {
		t.Fatal("no element recorded inside the pill")
	}
	if el.Tag() != "button" || !slices.Equal(el.Classes(), []string{"c-button-unstyled", "c-reaction", "c-reaction--reacted"}) {
		t.Errorf("the pill's element %s %v", el.Tag(), el.Classes())
	}
	if a := el.Attrs(); !slices.Equal(a, []string{"data-qa", "reactji"}) {
		t.Errorf("the pill's attributes %v", a)
	}
	// the chain from the pill out: elements and components as they nested
	var chain []string
	for _, i := range f.Chain(pill) {
		x := &f.Nodes[i]
		if x.Kind == InspectComponent {
			chain = append(chain, x.Name)
		} else {
			chain = append(chain, x.Classes()[0])
		}
	}
	if want := []string{"Reaction", "c-message_kit__background", "Message", "c-virtual_list__item"}; !slices.Equal(chain, want) {
		t.Errorf("the pill's chain %v, want %v", chain, want)
	}
	item := &f.Nodes[f.Chain(pill)[3]]
	if k, v := item.RuntimeAttr(); k != "data-item-key" || v != "1700000000.000100" {
		t.Errorf("the list item's run-time attribute %q=%q", k, v)
	}
	if p := f.Nodes[f.Chain(pill)[2]].Props(); p["channelId"] != "C0TESTCH01" {
		t.Errorf("the message's props %v", p)
	}

	if got := names(&f, move(100, 40)); !slices.Equal(got, []string{"Message"}) {
		t.Errorf("on the message beside the pill: hits %v, want Message", got)
	}
	if got := names(&f, move(250, 60)); len(got) != 0 {
		t.Errorf("on the handler drawn over the message: hits %v, want none", got)
	}
	if got := names(&f, move(10, 10)); len(got) != 0 {
		t.Errorf("outside everything: hits %v, want none", got)
	}

	// a new frame: new areas, and the Enter Gio sends areas that appear
	// under a still pointer
	ptr = f32.Pt(50, 75)
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: ptr})
	frame()
	if got := names(&f, f.ReadHits(r.Source(), winAt)); !slices.Equal(got, []string{"Message", "Reaction"}) {
		t.Errorf("after a new frame under a still pointer: hits %v, want Message and Reaction", got)
	}
}

// A held frame (Hold: the inspect tool's freeze draws a frame's ops
// again instead of recording a new one) keeps each area as its own events
// left it. Under a still pointer the areas stay hit with no new Enter,
// a move over the frame moves the hits, the handler drawn over the message still covers it, and
// the pointer leaving the window leaves them all. Recording the frame
// afresh ends the hold.
func testInspectHeldHits(t *testing.T) {
	var r input.Router
	var f InspectFrame
	var blocker int
	ptr := f32.Point{}
	winAt := func(time.Duration) (f32.Point, bool) { return ptr, true }
	gtx := testGtx(400, 300)
	gtx.Source = r.Source()
	InspectBegin(&f, r.Source())
	gtx.Event(pointer.Filter{Target: &blocker, Kinds: pointer.Move | pointer.Press})
	inspectScene(gtx, &blocker)
	InspectEnd()
	r.Frame(gtx.Ops)
	frozen := gtx.Ops
	var show op.Ops
	again := func() { // the frozen frame's ops drawn once more
		show.Reset()
		frozen.Whole().Add(&show)
		r.Frame(&show)
	}
	move := func(x, y float32) {
		ptr = f32.Pt(x, y)
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: ptr})
	}
	pill := []string{"Message", "Reaction"}
	move(50, 75)
	hits := f.ReadHits(r.Source(), winAt)
	if got := names(&f, hits); !slices.Equal(got, pill) {
		t.Fatalf("on the pill: hits %v, want %v", got, pill)
	}
	f.Hold(hits)
	if !f.Held() {
		t.Fatal("Hold didn't hold")
	}
	for i := range 3 {
		again()
		hits = f.ReadHits(r.Source(), winAt)
		if got := names(&f, hits); !slices.Equal(got, pill) {
			t.Fatalf("held frame %d, the pointer still: hits %v, want %v", i, got, pill)
		}
	}
	if hits[1].Origin != image.Pt(40, 70) {
		t.Errorf("the held pill's origin %v, want 40,70", hits[1].Origin)
	}
	move(100, 40)
	if got := names(&f, f.ReadHits(r.Source(), winAt)); !slices.Equal(got, []string{"Message"}) {
		t.Errorf("held, on the message beside the pill: hits %v, want Message", got)
	}
	again()
	if got := names(&f, f.ReadHits(r.Source(), winAt)); !slices.Equal(got, []string{"Message"}) {
		t.Errorf("held, still beside the pill a frame later: hits %v, want Message", got)
	}
	move(250, 60)
	if got := names(&f, f.ReadHits(r.Source(), winAt)); len(got) != 0 {
		t.Errorf("held, on the handler drawn over the message: hits %v, want none", got)
	}
	again()
	move(50, 75)
	if got := names(&f, f.ReadHits(r.Source(), winAt)); !slices.Equal(got, pill) {
		t.Errorf("held, back on the pill a frame later: hits %v, want %v", got, pill)
	}
	r.Queue(pointer.Event{Kind: pointer.Leave, Source: pointer.Mouse, Position: f32.Pt(500, 75)})
	if got := names(&f, f.ReadHits(r.Source(), winAt)); len(got) != 0 {
		t.Errorf("held, the pointer out of the window: hits %v, want none", got)
	}
	InspectBegin(&f, r.Source())
	InspectEnd()
	if f.Held() {
		t.Error("recording afresh left the frame held")
	}
}

// Experiment reads go to the node drawing.
func testInspectNotesExperiments(t *testing.T) {
	var r input.Router
	var f InspectFrame
	gtx := testGtx(100, 100)
	gtx.Source = r.Source()
	InspectBegin(&f, r.Source())
	Render(gtx, "Outer", nil, func(gtx layout.Context, _ Props) layout.Dimensions {
		f.NoteExperiment("outer_exp", "on")
		Render(gtx, "Inner", nil, func(gtx layout.Context, _ Props) layout.Dimensions {
			f.NoteExperiment("inner_exp", "")
			f.NoteExperiment("inner_exp", "")
			f.NoteExperiment("b_exp", "on")
			return layout.Dimensions{Size: image.Pt(10, 10)}
		})
		return layout.Dimensions{Size: image.Pt(50, 50)}
	})
	InspectEnd()
	got := map[string][]string{}
	for _, n := range f.Nodes {
		got[n.Name] = n.Exps
	}
	if !slices.Equal(got["Outer"], []string{"outer_exp=on"}) || !slices.Equal(got["Inner"], []string{"b_exp=on", "inner_exp=(none)"}) {
		t.Errorf("experiments by node: %v", got)
	}
}

// A plugin's host tree is one node whose boxes the scope's own hit test
// finds: the innermost element under the point, then its ancestors, with
// classes, data-qa and computed colours.
func testInspectTreeBoxes(t *testing.T) {
	barBg := color.NRGBA{R: 0x12, G: 0x34, B: 0x56, A: 0xff}
	chipFg := color.NRGBA{R: 0xff, A: 0xff}
	withStyles(t, func(n *Node, s *css.Style) {
		s.PointerEvents = true
		switch n.ID {
		case "bar":
			s.Width, s.Height = px(200), px(30)
			s.Padding[0] = px(10)
			s.Background.Color = barBg
		case "chip":
			s.Display = css.DisplayBlock
			s.Width, s.Height = px(60), px(20)
			s.Color = chipFg
		}
	})
	windowSize = image.Pt(400, 300)
	var r input.Router
	var f InspectFrame
	v := NewView(7)
	tree := mustTree(t, `{"t":"div","k":1,"p":{"id":"bar","className":"p-bar p-bar--wide"},"c":[{"t":"button","k":2,"p":{"id":"chip","className":"c-chip","data-qa":"chip_button","aria-label":"Alice's chip"}}]}`)
	frame := func() {
		gtx := testGtx(400, 300)
		gtx.Source = r.Source()
		InspectBegin(&f, r.Source())
		func() {
			defer op.Offset(image.Pt(30, 50)).Push(gtx.Ops).Pop()
			v.Layout(gtx, tree, "Orig", nil, nil)
		}()
		InspectEnd()
		r.Frame(gtx.Ops)
	}
	frame()
	ptr := f32.Pt(40, 65) // on the chip: the tree's 10,15
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: ptr})
	hits := f.ReadHits(r.Source(), func(time.Duration) (f32.Point, bool) { return ptr, true })
	tree0 := -1
	for _, h := range hits {
		if f.Nodes[h.Node].Kind == InspectTree {
			tree0 = h.Node
			if h.Origin != image.Pt(30, 50) {
				t.Errorf("the tree's origin %v, want 30,50", h.Origin)
			}
			bs := f.Boxes(h.Node, h.Local)
			if len(bs) != 2 {
				t.Fatalf("boxes under the chip: %+v, want the chip and the bar", bs)
			}
			chip, bar := bs[0], bs[1]
			if chip.Tag != "button" || !slices.Equal(chip.Classes, []string{"c-chip"}) || !slices.Equal(chip.Attrs, []string{"data-qa", "chip_button"}) {
				t.Errorf("the chip's box %+v (no aria-label: plugins fill it with words)", chip)
			}
			if chip.Rect != image.Rect(0, 10, 60, 30) || chip.Color != chipFg {
				t.Errorf("the chip's rect %v colour %v", chip.Rect, chip.Color)
			}
			if !slices.Equal(bar.Classes, []string{"p-bar", "p-bar--wide"}) || bar.Background != barBg {
				t.Errorf("the bar's box %+v", bar)
			}
		}
	}
	if tree0 < 0 {
		t.Fatalf("no tree node under the chip: hits %+v", hits)
	}
}

var (
	inspBarClass  = Class("p-view_header")
	inspTabClass  = Class("c-tabs__tab", "role", "tab").Tag("button").Mods("c-tabs__tab--active")
	inspNameClass = Class("c-tabs__tab_content").Tag("span")
	inspRailClass = Class("p-tab_rail")
)

// The chrome's elements marked for the tool alone (ClassDef.Inspect)
// get areas the picker hits, nest as they were drawn (a component's
// render inside them is inside them), and touch nothing styles see: no
// element goes on the element stack. An entered element given a box
// (InspectArea) is hit too. Outside a session nothing is recorded.
func testInspectMarks(t *testing.T) {
	var r input.Router
	var f InspectFrame
	ptr := f32.Point{}
	winAt := func(time.Duration) (f32.Point, bool) { return ptr, true }
	depth := -1
	scene := func(gtx layout.Context) {
		// a rail at 0,0 70×300: marked, closed at its rect
		rail := inspRailClass.Inspect(0)
		rail.EndAt(gtx, image.Rect(0, 0, 70, 300))
		// a header at 100,0 400×50, entered and given its box at the end;
		// a tab inside it at 120,10 80×30 (active) with its title at
		// +30,5 40×20, then a component beside it
		defer op.Offset(image.Pt(100, 0)).Push(gtx.Ops).Pop()
		bar := inspBarClass.Enter(gtx, 0, 0)
		func() {
			defer op.Offset(image.Pt(20, 10)).Push(gtx.Ops).Pop()
			defer inspTabClass.Inspect(1).End(gtx, image.Pt(80, 30))
			func() {
				defer op.Offset(image.Pt(30, 5)).Push(gtx.Ops).Pop()
				mk := inspNameClass.Inspect(0)
				depth = len(stack)
				mk.End(gtx, image.Pt(40, 20))
			}()
		}()
		func() {
			defer op.Offset(image.Pt(200, 10)).Push(gtx.Ops).Pop()
			Render(gtx, "AvatarStack", nil, func(gtx layout.Context, _ Props) layout.Dimensions {
				return layout.Dimensions{Size: image.Pt(60, 30)}
			})
		}()
		InspectArea(gtx, image.Rectangle{Max: image.Pt(400, 50)})
		bar.Leave()
	}
	frame := func() {
		gtx := testGtx(600, 400)
		gtx.Source = r.Source()
		InspectBegin(&f, r.Source())
		before := len(stack)
		scene(gtx)
		if depth != before {
			t.Errorf("Inspect changed the element stack: %d entries inside, %d before", depth, before)
		}
		InspectEnd()
		r.Frame(gtx.Ops)
	}
	label := func(i int) string {
		n := &f.Nodes[i]
		if n.Kind == InspectComponent {
			return n.Name
		}
		return strings.Join(n.Classes(), ".")
	}
	move := func(x, y float32) (out []string, hits []InspectHit) {
		ptr = f32.Pt(x, y)
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: ptr})
		hits = f.ReadHits(r.Source(), winAt)
		for _, h := range hits {
			out = append(out, label(h.Node))
		}
		return out, hits
	}
	frame()

	got, hits := move(160, 25) // the tab's title
	if want := []string{"p-view_header", "c-tabs__tab.c-tabs__tab--active", "c-tabs__tab_content"}; !slices.Equal(got, want) {
		t.Fatalf("on the tab's title: hits %v, want %v", got, want)
	}
	for _, h := range hits {
		n := &f.Nodes[h.Node]
		want := map[string]image.Rectangle{
			"p-view_header":                   image.Rect(100, 0, 500, 50),
			"c-tabs__tab.c-tabs__tab--active": image.Rect(120, 10, 200, 40),
			"c-tabs__tab_content":             image.Rect(150, 15, 190, 35),
		}[label(h.Node)]
		if got := (image.Rectangle{Min: h.Origin, Max: h.Origin.Add(n.Size)}); got != want || !n.Sized() {
			t.Errorf("%s: at %v (sized %v), want %v", label(h.Node), got, n.Sized(), want)
		}
	}
	title := hits[2].Node
	var chain []string
	for _, i := range f.Chain(title) {
		chain = append(chain, label(i))
	}
	if want := []string{"c-tabs__tab_content", "c-tabs__tab.c-tabs__tab--active", "p-view_header"}; !slices.Equal(chain, want) {
		t.Errorf("the title's chain %v, want %v", chain, want)
	}
	if n := &f.Nodes[title]; n.Tag() != "span" || n.Kind != InspectElement {
		t.Errorf("the title: %v %q", n.Kind, n.Tag())
	}
	if got, _ := move(320, 20); !slices.Equal(got, []string{"p-view_header", "AvatarStack"}) {
		t.Errorf("on the component beside the tab: hits %v", got)
	}
	if p := f.Nodes[f.Chain(hits[0].Node)[0]].Parent; p != -1 {
		t.Errorf("the header's parent %d, want none", p)
	}
	if got, _ := move(30, 200); !slices.Equal(got, []string{"p-tab_rail"}) {
		t.Errorf("on the rail: hits %v", got)
	}
	if got, _ := move(550, 200); len(got) != 0 {
		t.Errorf("outside everything: hits %v", got)
	}

	// no session: no record, nothing on the stack, no op
	if m := inspTabClass.Inspect(0); m != (InspectMark{}) {
		t.Errorf("a mark outside a session: %+v", m)
	}
	nodes := len(f.Nodes)
	gtx := testGtx(100, 100)
	inspTabClass.Inspect(0).End(gtx, image.Pt(10, 10))
	InspectArea(gtx, image.Rect(0, 0, 10, 10))
	if len(f.Nodes) != nodes || Inspecting() {
		t.Error("marks outside a session recorded something")
	}
}

// testLayer is an overlay layer that counts the Escapes it gets and draws
// a focusable home and field inside its area.
type testLayer struct {
	esc         int
	area        int
	home, field int
	noField     bool // the field isn't drawn
	js          bool
	plugin      bool // a plugin's (kit's Popover): Escape is routed to it
	async       bool // its Escape closes it later (JS)
}

func (l *testLayer) LayerEscape() { l.esc++ }

// focusable draws tag as a focusable handler over r.
func focusable(gtx layout.Context, tag event.Tag, r image.Rectangle) {
	for {
		if _, ok := gtx.Event(key.FocusFilter{Target: tag}); !ok {
			break
		}
	}
	defer clip.Rect(r).Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, tag)
}

func (l *testLayer) draw(gtx layout.Context) {
	DrawLayer(gtx, l, LayerSpec{Area: &l.area, Home: &l.home, JS: l.js, Plugin: l.plugin, Async: l.async}, func(gtx layout.Context) {
		focusable(gtx, &l.home, image.Rect(0, 0, 50, 20))
		if !l.noField {
			focusable(gtx, &l.field, image.Rect(0, 30, 50, 50))
		}
	})
}

// layerWin is a window that draws layers the way the ui root does: Frame,
// the shell's Escape binding (shell, when set), then the page and the
// layers in the order they opened, RouteEscape, and after it the
// window's key listeners (post), under the frame lock.
type layerWin struct {
	r      input.Router
	ops    op.Ops
	now    time.Time
	shell  func(gtx layout.Context)
	page   func(gtx layout.Context)
	post   func(gtx layout.Context)
	layers []*testLayer
}

func newLayerWin(t *testing.T) *layerWin {
	t.Helper()
	w := &layerWin{now: time.Unix(5000, 0)}
	t.Cleanup(func() { FocusFallback, ShellEscape = nil, nil; SetBridge(nil) })
	w.frames(3) // the window's first frames: layers other tests left close
	return w
}

func (w *layerWin) frame() {
	LockFrame()
	defer UnlockFrame()
	w.ops.Reset()
	w.now = w.now.Add(20 * time.Millisecond)
	gtx := layout.Context{Ops: &w.ops, Now: w.now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(400, 300)), Source: w.r.Source()}
	Frame(gtx)
	if w.shell != nil {
		w.shell(gtx)
	}
	if w.page != nil {
		w.page(gtx)
	}
	for _, l := range w.layers {
		l.draw(gtx)
	}
	RouteEscape(gtx)
	if w.post != nil {
		w.post(gtx)
	}
	w.r.Frame(&w.ops)
}

func (w *layerWin) frames(n int) {
	for i := 0; i < n; i++ {
		w.frame()
	}
}

// escape presses and releases Escape (with mods), then lays out frames.
func (w *layerWin) escape(mods key.Modifiers) {
	w.r.Queue(key.Event{Name: key.NameEscape, Modifiers: mods, State: key.Press}, key.Event{Name: key.NameEscape, Modifiers: mods, State: key.Release})
	w.frames(2)
}

func (w *layerWin) focus(tag event.Tag) {
	w.r.Source().Execute(key.FocusCmd{Tag: tag})
	w.frames(1)
}

func (w *layerWin) focused(tag event.Tag) bool { return w.r.Source().Focused(tag) }

// shellBinding is the ui root's "Close / mark as read": read first in the
// frame unless the focus is in a plugin's layer, given to a plugin's layer
// it goes on to (EscapeToLayer), else counted as the shell's own.
func (w *layerWin) shellBinding(own *int) {
	w.shell = func(gtx layout.Context) {
		if EscapeToFocus(gtx) {
			return
		}
		for {
			e, ok := gtx.Event(key.Filter{Name: key.NameEscape})
			if !ok {
				break
			}
			if ke, ok := e.(key.Event); ok && ke.State == key.Press && !EscapeToLayer(gtx, ke, false) {
				*own++
			}
		}
	}
}

// dispatchRec is a bridge that records what Go dispatches to JS and
// answers DispatchResult with stop, or holds the answers (hold) until
// answer.
type dispatchRec struct {
	recBridge
	mu      sync.Mutex
	events  []string // "<target>:<event JSON>"
	stop    bool
	hold    bool
	pending []func(bool)
}

func (b *dispatchRec) Dispatch(target int64, ev []byte) {
	b.mu.Lock()
	b.events = append(b.events, keyString(target)+":"+string(ev))
	b.mu.Unlock()
}

func (b *dispatchRec) DispatchResult(target int64, ev []byte, done func(bool)) {
	b.Dispatch(target, ev)
	b.mu.Lock()
	if b.hold {
		b.pending = append(b.pending, done)
		b.mu.Unlock()
		return
	}
	stop := b.stop
	b.mu.Unlock()
	done(stop)
}

// answer answers the held dispatches (JS got round to them).
func (b *dispatchRec) answer(stopped bool) {
	b.mu.Lock()
	p := b.pending
	b.pending = nil
	b.mu.Unlock()
	for _, done := range p {
		done(stopped)
	}
}

// keydowns lists the targets of the Escape keydowns dispatched so far.
func (b *dispatchRec) keydowns() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, e := range b.events {
		if strings.Contains(e, `"type":"keydown"`) && strings.Contains(e, `"key":"Escape"`) {
			out = append(out, e[:strings.IndexByte(e, ':')])
		}
	}
	return out
}

// With plugins' layers open an Escape no widget took goes as the DOM
// bubbles a keydown: to the innermost layer holding the focus, though
// another is on top; with the focus in none of them, to the topmost; a
// plugin overlay root's to JS, at the document (its default action
// cancels the topmost modal dialog), never to a Go layer under it. Shift
// doesn't matter (react-modal's keyCode 27).
func TestEscapeGoesToTheLayerHoldingTheFocus(t *testing.T) {
	w := newLayerWin(t)
	b := &dispatchRec{}
	SetBridge(b)
	var outside int
	w.page = func(gtx layout.Context) { focusable(gtx, &outside, image.Rect(300, 250, 350, 280)) }
	lo, hi := &testLayer{plugin: true}, &testLayer{plugin: true}
	w.layers = []*testLayer{lo, hi}
	w.frames(2)
	got := func(what string, wantLo, wantHi int) {
		t.Helper()
		if lo.esc != wantLo || hi.esc != wantHi {
			t.Errorf("%s: Escapes lower layer %d, upper %d; want %d, %d", what, lo.esc, hi.esc, wantLo, wantHi)
		}
	}
	w.focus(&lo.field)
	w.escape(0)
	got("the focus in the lower layer", 1, 0)
	w.focus(&hi.field)
	w.escape(key.ModShift)
	got("the focus in the upper layer, Shift held", 1, 1)
	w.focus(&outside)
	w.escape(0)
	got("the focus in no layer", 1, 2)

	js := &testLayer{js: true}
	w.layers = append(w.layers, js)
	w.frames(2)
	w.focus(&outside)
	w.escape(0)
	got("a plugin overlay root on top", 1, 2)
	if js.esc != 0 {
		t.Errorf("the plugin overlay root's LayerEscape ran %d times; its Escape is JS's", js.esc)
	}
	if k := b.keydowns(); len(k) != 1 || k[0] != "0" {
		t.Errorf("Escape keydowns dispatched at %v; want one, at the document (0)", k)
	}
}

// The shell's own layers keep the shell's Escape, as before there was a
// stack: with no plugin's layer involved, RouteEscape takes no Escape
// (the window's key listeners still hear it) and gives none to them;
// their own readers and the shell's binding close them.
func TestNativeLayersKeepTheirEscape(t *testing.T) {
	w := newLayerWin(t)
	heard := 0
	w.post = func(gtx layout.Context) {
		for {
			e, ok := gtx.Event(key.Filter{Name: key.NameEscape})
			if !ok {
				break
			}
			if ke, ok := e.(key.Event); ok && ke.State == key.Press {
				heard++
			}
		}
	}
	lo, hi := &testLayer{}, &testLayer{}
	w.layers = []*testLayer{lo, hi}
	w.frames(2)
	w.focus(&lo.field)
	w.escape(0)
	if lo.esc != 0 || hi.esc != 0 {
		t.Errorf("the stack gave a native layer an Escape (lower %d, upper %d); the shell's are their own", lo.esc, hi.esc)
	}
	if heard != 1 {
		t.Errorf("the window's key listeners heard %d Escapes after RouteEscape; want 1 (it took none)", heard)
	}
}

// The shell's binding, read first in the frame, keeps the shell's Escape
// with only its own layers open; a plugin's layer opened from inside one
// of them (the focus was in it) is on top and gets the Escape first, as
// does a plugin's layer over them; with the focus in a plugin's layer the
// binding stands down and the layer gets what its element didn't take.
func TestPluginLayerOverNativeGetsEscapeFirst(t *testing.T) {
	w := newLayerWin(t)
	own := 0
	w.shellBinding(&own)
	native := &testLayer{}
	w.layers = []*testLayer{native}
	w.frames(2)
	w.focus(&native.field)
	w.escape(0)
	if own != 1 || native.esc != 0 {
		t.Fatalf("only a native layer open: the shell's binding had %d Escapes, the stack gave the layer %d; want 1, 0", own, native.esc)
	}
	child := &testLayer{plugin: true, noField: true}
	w.layers = []*testLayer{native, child} // opened with the focus in the native layer: its child
	w.frames(2)
	if !w.focused(&native.field) {
		t.Fatal("the child took the focus: this case is about one that doesn't")
	}
	w.escape(0)
	if child.esc != 1 || native.esc != 0 || own != 1 {
		t.Errorf("the focus in a native layer under a plugin's it opened: Escapes plugin layer %d, native %d, shell %d; want 1, 0, 1",
			child.esc, native.esc, own)
	}
	w.focus(&child.home)
	w.escape(0)
	if child.esc != 2 || own != 1 {
		t.Errorf("the focus in the plugin's layer: Escapes plugin layer %d, shell %d; want 2, 1 (the binding stood down)", child.esc, own)
	}
}

// A layer gives the focus back in the frame it stops drawing
// (react-modal's shouldReturnFocusAfterClose): to what had it when the
// layer opened, any widget; with that gone, to the layer it opened from;
// with none left, to the window's own (FocusFallback). A focus put
// somewhere else since stays. A layer whose focused field went takes the
// focus back.
func TestLayerGivesFocusBack(t *testing.T) {
	w := newLayerWin(t)
	var opener, other int
	drawOpener := true
	w.page = func(gtx layout.Context) {
		if drawOpener {
			focusable(gtx, &opener, image.Rect(0, 250, 50, 280))
		}
		focusable(gtx, &other, image.Rect(100, 250, 150, 280))
	}
	fallback := 0
	FocusFallback = func(layout.Context) { fallback++ }
	w.frames(1)

	// back to the opener, in the frame the layer stopped drawing
	w.focus(&opener)
	a := &testLayer{}
	w.layers = []*testLayer{a}
	w.frames(1)
	w.focus(&a.field)
	w.layers = nil
	w.frames(1)
	if !w.focused(&opener) {
		t.Errorf("the layer closed and the focus went to %v; want the widget that had it when it opened, in that frame", w.r.Source().FocusTag())
	}

	// the opener (the lower layer's field) gone: the layer it opened from
	under := &testLayer{}
	w.layers = []*testLayer{under}
	w.frames(1)
	w.focus(&under.field)
	over := &testLayer{}
	w.layers = []*testLayer{under, over}
	w.frames(1)
	w.focus(&over.field)
	under.noField = true
	w.layers = []*testLayer{under}
	w.frames(1)
	if !w.focused(&under.home) {
		t.Errorf("the upper layer closed, its opener gone: the focus is on %v; want the lower layer's home", w.r.Source().FocusTag())
	}
	under.noField = false

	// no layer left and the opener gone: the window's own
	w.layers = nil
	w.frames(2)
	w.focus(&opener)
	last := &testLayer{}
	w.layers = []*testLayer{last}
	w.frames(1)
	w.focus(&last.field)
	drawOpener = false
	w.layers = nil
	n := fallback
	w.frames(2)
	if fallback != n+1 {
		t.Errorf("the last layer closed with its opener gone: FocusFallback ran %d times, want once", fallback-n)
	}
	if !w.r.Source().Focused(nil) {
		t.Errorf("the closed layer's field still has the focus (%v): nothing took it, so nothing should have it", w.r.Source().FocusTag())
	}
	drawOpener = true

	// a focus put elsewhere since stays
	w.frames(1)
	w.focus(&opener)
	x := &testLayer{}
	w.layers = []*testLayer{x}
	w.frames(1)
	w.focus(&other)
	w.layers = nil
	w.frames(2)
	if !w.focused(&other) {
		t.Errorf("a layer closed while another widget had the focus: it went to %v; want it left there", w.r.Source().FocusTag())
	}

	// the focused field went: the layer takes the focus back
	y := &testLayer{}
	w.layers = []*testLayer{y}
	w.frames(1)
	w.focus(&y.field)
	y.noField = true
	w.frames(2)
	if !w.focused(&y.home) {
		t.Errorf("the layer's focused field went: the focus is on %v; want the layer's home", w.r.Source().FocusTag())
	}
	// but a layer that never had the focus (a peek) gives none
	w.layers = nil
	w.frames(2)
	w.focus(nil)
	peek := &testLayer{noField: true}
	w.layers = []*testLayer{peek}
	w.frames(2)
	w.layers = nil
	n = fallback
	w.frames(2)
	if fallback != n || !w.r.Source().Focused(nil) {
		t.Errorf("a layer that never had the focus closed: FocusFallback ran %d times, the focus is on %v; want neither", fallback-n, w.r.Source().FocusTag())
	}
}

// A layer opened from inside one that then closes (a modal from a menu
// item: the menu goes as the modal opens) gives the focus back where the
// menu would have, to what had it before the menu opened, not to the
// menu's dead field.
func TestLayerOpenedFromAClosedOneGivesItsFocusBack(t *testing.T) {
	w := newLayerWin(t)
	var opener int
	w.page = func(gtx layout.Context) { focusable(gtx, &opener, image.Rect(0, 250, 50, 280)) }
	FocusFallback = func(layout.Context) { t.Error("FocusFallback ran: the opener was there to take the focus") }
	w.frames(1)
	w.focus(&opener)
	menu := &testLayer{}
	w.layers = []*testLayer{menu}
	w.frames(1)
	w.focus(&menu.field)
	modal := &testLayer{}
	w.layers = []*testLayer{menu, modal} // the item's click opens the modal...
	w.frames(1)
	w.layers = []*testLayer{modal} // ...and the menu goes
	w.focus(&modal.field)
	w.frames(2)
	w.layers = nil
	w.frames(1)
	if !w.focused(&opener) {
		t.Errorf("the modal opened from the menu closed: the focus is on %v; want what had it before the menu", w.r.Source().FocusTag())
	}
}

// A field a hold keeps focusable after its layer went (composer.KeepFocus
// draws a focused editor that wasn't drawn this frame at the window's
// root, after the frame's layout) doesn't keep the focus: the layer gives
// it back in the frame it stopped drawing (Gio runs that FocusCmd as the
// frame ends, the opener having read its focus events already: the hold
// has that frame, and no other). Also after a frame in which the layer
// missed the field and the hold bridged it (the field's area is the
// root's then).
func TestClosedLayerFieldKeepsNoFocus(t *testing.T) {
	for _, glitch := range []bool{false, true} {
		w := newLayerWin(t)
		var opener int
		w.page = func(gtx layout.Context) { focusable(gtx, &opener, image.Rect(0, 250, 50, 280)) }
		l := &testLayer{plugin: true}
		held := 0
		w.post = func(gtx layout.Context) { // KeepFocus
			if !gtx.Focused(&l.field) || slices.Contains(w.layers, l) && !l.noField {
				return
			}
			held++
			for {
				if _, ok := gtx.Event(key.FocusFilter{Target: &l.field}); !ok {
					break
				}
			}
			defer clip.Rect{}.Push(gtx.Ops).Pop()
			event.Op(gtx.Ops, &l.field)
		}
		w.frames(1)
		w.focus(&opener)
		w.layers = []*testLayer{l}
		w.frames(1)
		w.focus(&l.field)
		if glitch {
			l.noField = true
			w.frames(1)
			if held != 1 || !w.focused(&l.field) {
				t.Fatalf("the hold didn't bridge the frame that missed the field (held %d, focus on %v)", held, w.r.Source().FocusTag())
			}
		}
		w.layers = nil
		w.frames(1)
		if !w.focused(&opener) {
			t.Errorf("glitch %v: the layer closed with its field focused: the focus is on %v; want the opener, as that frame ended",
				glitch, w.r.Source().FocusTag())
		}
		held = 0
		w.frames(3)
		if !w.focused(&opener) || held != 0 {
			t.Errorf("glitch %v: frames after the layer closed the focus is on %v and the hold kept the field %d frames; want the opener, none",
				glitch, w.r.Source().FocusTag(), held)
		}
	}
}

// A plugin <input> in a layer gets Escape first: its keydown goes to JS,
// whose listeners can stop it; one they don't stop goes on to the layer.
func TestPluginInputEscapeBubbles(t *testing.T) {
	w := newLayerWin(t)
	b := &dispatchRec{}
	SetBridge(b)
	v := NewView(906)
	t.Cleanup(v.Close)
	nodes := mustTree(t, `[{"t":"input","k":7,"p":{"autoFocus":true}}]`)
	l := &testLayer{noField: true}
	w.page = func(gtx layout.Context) {
		DrawLayer(gtx, l, LayerSpec{Area: &l.area, Plugin: true}, func(gtx layout.Context) {
			gtx.Constraints = layout.Constraints{Max: image.Pt(300, 100)}
			v.Layout(gtx, nodes, "PluginPanel", nil, nil)
		})
	}
	w.frames(3)
	if w.r.Source().Focused(nil) {
		t.Fatal("the autoFocus input didn't take the focus")
	}
	b.stop = true
	w.escape(0)
	if l.esc != 0 {
		t.Errorf("a listener stopped the input's Escape and the layer still got it (%d)", l.esc)
	}
	if k := b.keydowns(); len(k) != 1 || k[0] != "7" {
		t.Errorf("Escape keydowns dispatched at %v; want one, at the input (7)", k)
	}
	b.stop = false
	w.escape(0)
	if l.esc != 1 {
		t.Errorf("no listener stopped the input's Escape: the layer got %d, want 1", l.esc)
	}
}

// pluginInputIn lays out a plugin <input> (k 7, autoFocus) as the content
// of layer l, a plugin's async one (a kit Popover), over a native layer
// it was opened from.
func pluginInputIn(t *testing.T, w *layerWin, l, under *testLayer) {
	t.Helper()
	v := NewView(907)
	t.Cleanup(v.Close)
	nodes := mustTree(t, `[{"t":"input","k":7,"p":{"autoFocus":true}}]`)
	w.layers = []*testLayer{under}
	w.frames(1)
	w.focus(&under.field)
	w.page = func(gtx layout.Context) {
		DrawLayer(gtx, l, LayerSpec{Area: &l.area, Plugin: true, Async: true}, func(gtx layout.Context) {
			gtx.Constraints = layout.Constraints{Max: image.Pt(300, 100)}
			v.Layout(gtx, nodes, "PluginPanel", nil, nil)
		})
	}
	w.frames(3)
	if w.focused(&under.field) || w.r.Source().Focused(nil) {
		t.Fatal("the autoFocus input didn't take the focus")
	}
}

// Two Escapes pressed before JS answered are both the plugin's layer's,
// as react-modal stops every Escape that reaches it: the first calls its
// onClose, the second nothing (onClose once per round trip), and neither
// reaches the layer it was opened from.
func TestTwoEscapesBeforeJSAnswers(t *testing.T) {
	w := newLayerWin(t)
	b := &dispatchRec{hold: true}
	SetBridge(b)
	under := &testLayer{}
	pop := &testLayer{noField: true}
	pluginInputIn(t, w, pop, under)
	w.escape(0)
	w.escape(0)
	if k := b.keydowns(); len(k) != 2 {
		t.Fatalf("Escape keydowns dispatched at %v; want two at the input", k)
	}
	b.answer(false)
	w.frames(2)
	if pop.esc != 1 || under.esc != 0 {
		t.Errorf("two Escapes JS let go: the plugin's layer got %d, the one under it %d; want 1 and 0", pop.esc, under.esc)
	}
}

// A plugin's Popover that stays open after its onClose (a plugin keeping
// it, or none to call) takes every Escape aimed at it, with the focus in
// it or not: nothing goes past it to the shell's binding (a second press
// marked the channel read, or closed the thread, under the open popover)
// or to the layer under it. Within the time JS has to close it a second
// one calls nothing; after it, onClose again.
func TestStillOpenPopoverTakesEveryEscape(t *testing.T) {
	w := newLayerWin(t)
	own, shell := 0, 0
	w.shellBinding(&own)
	ShellEscape = func(layout.Context, key.Event) { shell++ }
	var outside int
	w.page = func(gtx layout.Context) { focusable(gtx, &outside, image.Rect(300, 250, 350, 280)) }
	pop := &testLayer{plugin: true, async: true}
	w.layers = []*testLayer{pop}
	w.frames(2)
	got := func(what string, wantPop int) {
		t.Helper()
		if pop.esc != wantPop || own != 0 || shell != 0 {
			t.Errorf("%s: the popover got %d Escapes, the shell's binding %d (ShellEscape %d); want %d, 0, 0", what, pop.esc, own, shell, wantPop)
		}
	}
	w.focus(&pop.field)
	w.escape(0)
	got("the first Escape in it", 1)
	w.escape(0)
	got("a second one while it's still open", 1)
	w.focus(&outside)
	w.escape(0)
	got("one with the focus outside it", 1)
	w.now = w.now.Add(time.Second) // past the time JS has to close it
	w.frames(1)
	w.escape(0)
	got("one after JS had the time to close it", 2)
}

// An answer that comes after the layer it was aimed at closed some other
// way (a click) closes nothing: not a layer opened since, nor the one
// under it.
func TestLateEscapeAnswerClosesNothingNew(t *testing.T) {
	w := newLayerWin(t)
	b := &dispatchRec{hold: true}
	SetBridge(b)
	under := &testLayer{}
	pop := &testLayer{noField: true}
	pluginInputIn(t, w, pop, under)
	w.escape(0)
	w.page = nil // a click closed the popover...
	later := &testLayer{plugin: true}
	w.layers = []*testLayer{under, later} // ...and opened another layer
	w.frames(2)
	b.answer(false)
	w.frames(2)
	if pop.esc != 0 || under.esc != 0 || later.esc != 0 {
		t.Errorf("a late Escape answer: Escapes closed popover %d, layer under %d, layer opened since %d; want none", pop.esc, under.esc, later.esc)
	}
}

// With no answer from JS (a stuck task, a runtime gone), the Escape goes
// on as unstopped after escAnswerWait; the answer that comes after counts
// for nothing.
func TestEscapeWithoutAnswerGoesOn(t *testing.T) {
	w := newLayerWin(t)
	b := &dispatchRec{hold: true}
	SetBridge(b)
	under := &testLayer{}
	pop := &testLayer{noField: true}
	pluginInputIn(t, w, pop, under)
	w.escape(0)
	if pop.esc != 0 {
		t.Fatal("the Escape went on before JS answered or the wait ran out")
	}
	time.Sleep(escAnswerWait + 100*time.Millisecond)
	w.frames(2)
	if pop.esc != 1 {
		t.Errorf("no answer from JS: the plugin's layer got %d Escapes; want 1 after %v", pop.esc, escAnswerWait)
	}
	b.answer(true)
	w.frames(2)
	if pop.esc != 1 || under.esc != 0 {
		t.Errorf("the late answer changed it: Escapes plugin layer %d, under %d; want 1, 0", pop.esc, under.esc)
	}
}

// An Escape in the frame after the plugin's layer that had the focus
// stopped drawing (JS closed it) isn't lost: the shell's binding stood
// down for the layer, and it gets the Escape (ShellEscape).
func TestEscapeAfterTheLastLayerWent(t *testing.T) {
	w := newLayerWin(t)
	own := 0
	w.shellBinding(&own)
	shell := 0
	ShellEscape = func(layout.Context, key.Event) { shell++ }
	l := &testLayer{plugin: true}
	w.layers = []*testLayer{l}
	w.frames(1)
	w.focus(&l.field)
	w.layers = nil // gone in the frame the Escape comes in
	w.r.Queue(key.Event{Name: key.NameEscape, State: key.Press}, key.Event{Name: key.NameEscape, State: key.Release})
	w.frames(2)
	if shell+own != 1 || l.esc != 0 {
		t.Errorf("an Escape as the last layer went: the shell's binding got %d (%d stood down), the closed layer %d; want the shell's 1", shell+own, shell, l.esc)
	}
}

// The stack answers for its own window: another router (a test laying a
// widget out on its own, or a second window) sees no routing and keeps
// the overlays' own Escape.
func TestStackOnlyInItsWindow(t *testing.T) {
	w := newLayerWin(t)
	l := &testLayer{plugin: true}
	w.layers = []*testLayer{l}
	w.frames(2)
	w.focus(&l.field)
	var other input.Router
	o := layout.Context{Source: other.Source()}
	in := layout.Context{Source: w.r.Source()}
	if !EscapeRouted(in) || !EscapeToFocus(in) {
		t.Errorf("in its window: EscapeRouted %v, EscapeToFocus %v; want true, true", EscapeRouted(in), EscapeToFocus(in))
	}
	if EscapeRouted(o) || EscapeToFocus(o) {
		t.Errorf("for another router: EscapeRouted %v, EscapeToFocus %v; want false, false", EscapeRouted(o), EscapeToFocus(o))
	}
	w.layers = nil
	w.frames(2)
	if EscapeToFocus(in) {
		t.Error("EscapeToFocus true after the plugin's layer closed")
	}
}
