package slackc

import (
	"encoding/json"
	"fmt"
	"image"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
)

func TestInputAndFocus(t *testing.T) {
	t.Run("NativeKeepsFocusAcrossTrees", testNativeKeepsFocusAcrossTrees)
}

// detailEvent is a dispatched click's or dblclick's element and detail.
type detailEvent struct {
	typ    string
	k      int64
	detail int
}

func (e detailEvent) String() string { return fmt.Sprintf("%s@%d/%d", e.typ, e.k, e.detail) }

// clickDetailEnv is two buttons side by side (Alpha k3, Beta k4, 60 px
// each) through a real router, recording their clicks and dblclicks.
type clickDetailEnv struct {
	t     *testing.T
	v     *View
	r     input.Router
	nodes []*Node
	evs   []detailEvent
}

func newClickDetailEnv(t *testing.T) *clickDetailEnv {
	t.Helper()
	e := &clickDetailEnv{t: t}
	testDispatch = func(k int64, ev []byte) {
		var d struct {
			Type   string `json:"type"`
			Detail int    `json:"detail"`
		}
		_ = json.Unmarshal(ev, &d)
		if d.Type == "click" || d.Type == "dblclick" {
			e.evs = append(e.evs, detailEvent{d.Type, k, d.Detail})
		}
	}
	t.Cleanup(func() { testDispatch = nil })
	btn := func(k, on int, label string) string {
		return fmt.Sprintf(`{"t":"button","k":%d,"p":{"style":{"width":"60px","height":"30px","margin":0,"padding":0,"border":"none"}},"on":{"click":%d,"dblclick":%d},"c":[%q]}`, k, on, on+1, label)
	}
	e.nodes = mustTree(t, `{"t":"div","k":1,"p":{"style":{"display":"flex"}},"c":[`+btn(3, 5, "Alpha")+`,`+btn(4, 7, "Beta")+`]}`)
	e.v = NewView(84)
	for range 3 {
		e.frame()
	}
	return e
}

func (e *clickDetailEnv) frame() {
	gtx := testGtx(400, 300)
	gtx.Source = e.r.Source()
	e.v.Layout(gtx, e.nodes, "PluginPanel", nil, nil)
	e.r.Frame(gtx.Ops)
}

// at is a point in button k, frac of its width from its left.
func (e *clickDetailEnv) at(k int64, frac float32) f32.Point {
	b := e.v.byK[k]
	if b == nil || b.w <= 0 || b.h <= 0 {
		e.t.Fatalf("button %d wasn't laid out: %+v", k, b)
	}
	return f32.Pt(b.ax+b.w*frac, b.ay+b.h/2)
}

func (e *clickDetailEnv) click(p f32.Point, at time.Duration) {
	e.r.Queue(
		pointer.Event{Kind: pointer.Move, Position: p, Source: pointer.Mouse, Time: at},
		pointer.Event{Kind: pointer.Press, Position: p, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Time: at + 10*time.Millisecond},
		pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Mouse, Time: at + 40*time.Millisecond})
	for range 3 {
		e.frame()
	}
}

// A plugin element's click carries the window's count as its detail, and
// the second click of a run fires dblclick, as Blink's click and dblclick
// take the platform event's click_count whatever element each lands on:
// Alpha clicked at its right edge, then Beta a pixel away, is a double
// click on Beta (detail 2 and a dblclick), not Beta's first click.
func TestPluginClickDetailIsWindowCount(t *testing.T) {
	e := newClickDetailEnv(t)
	a, b := e.at(3, 1), e.at(4, 0)
	if d := b.X - a.X; d < 0 || d > 2 {
		t.Fatalf("the buttons' edges are %.1f px apart, want them touching", d)
	}
	e.click(a.Sub(f32.Pt(.5, 0)), time.Second)
	e.click(b.Add(f32.Pt(.5, 0)), time.Second+100*time.Millisecond)
	want := []detailEvent{{"click", 3, 1}, {"click", 4, 2}, {"dblclick", 4, 2}}
	if !slices.Equal(e.evs, want) {
		t.Errorf("Alpha's right edge, then Beta's left: %v, want %v", e.evs, want)
	}
	// a double click on Beta alone
	e.evs = nil
	p := e.at(4, .5)
	e.click(p, 3*time.Second)
	e.click(p, 3*time.Second+150*time.Millisecond)
	want = []detailEvent{{"click", 4, 1}, {"click", 4, 2}, {"dblclick", 4, 2}}
	if !slices.Equal(e.evs, want) {
		t.Errorf("a double click on Beta: %v, want %v", e.evs, want)
	}
}

// Enter on a button just after a mouse click on it is a keyboard click:
// detail 0 and no dblclick, as Blink's activation behaviour dispatches a
// simulated click (UI Events: a click from the keyboard has detail 0).
// It used to count on from the mouse click, as the zero time of its event
// fell inside the double-click time: detail 2 and a dblclick.
func TestPluginKeyboardClickDetailZero(t *testing.T) {
	e := newClickDetailEnv(t)
	e.click(e.at(3, .5), time.Second)
	e.evs = nil
	e.r.Queue(key.Event{Name: key.NameReturn, State: key.Press}, key.Event{Name: key.NameReturn, State: key.Release})
	for range 3 {
		e.frame()
	}
	if want := []detailEvent{{"click", 3, 0}}; !slices.Equal(e.evs, want) {
		t.Errorf("Enter on Alpha after a click on it: %v, want %v", e.evs, want)
	}
}

// A focused widget inside a native slot keeps key focus when its patched
// tree is re-delivered (React re-renders the root: BetterTypingIndicator's
// TypingNames re-renders on store changes, and live the composer under its
// MessagePaneInput patch lost focus within seconds).
func testNativeKeepsFocusAcrossTrees(t *testing.T) {
	for _, nested := range []bool{false, true} {
		t.Run(map[bool]string{false: "slot", true: "nested slot"}[nested], func(t *testing.T) {
			tag := new(int)
			asked := false
			editor := func(gtx layout.Context, _ Props) layout.Dimensions {
				event.Op(gtx.Ops, tag)
				for {
					if _, ok := gtx.Event(key.FocusFilter{Target: tag}); !ok {
						break
					}
				}
				if !asked && gtx.Source.Enabled() {
					asked = true
					gtx.Execute(key.FocusCmd{Tag: tag})
				}
				return layout.Dimensions{Size: image.Pt(100, 20)}
			}
			slots := map[string]int64{}
			defer releaseSlots(slots)
			// each slot under its own prop path: fnSlot keeps one id per
			// path, so a shared path would hand the second native the
			// first one's id
			slotID := func(name string, p Props, n Native) string {
				js := encodeProps(Props{name: Child(name, p, n)}, slots)
				var enc map[string]struct {
					ID int64 `json:"$slot"`
				}
				if err := json.Unmarshal(js, &enc); err != nil {
					t.Fatal(err)
				}
				return strconv.FormatInt(enc[name].ID, 10)
			}
			texty := slotID("Texty", nil, editor)
			inner := `{"t":"@","n":"Texty","k":3,"p":{"$slot":` + texty + `}}`
			if nested {
				// a slot whose native lays out its children (WysiwygContainer around the editor)
				outer := slotID("Wysiwyg", nil, func(gtx layout.Context, p Props) layout.Dimensions {
					if e, ok := PropChildren(p); ok {
						return LayoutElement(gtx, e)
					}
					return layout.Dimensions{}
				})
				inner = `{"t":"@","n":"Wysiwyg","k":2,"p":{"$slot":` + outer + `},"c":[` + inner + `]}`
			}
			tree := func(text string) []*Node {
				return mustTree(t, `{"t":"div","k":1,"c":[`+inner+`,{"t":"span","k":9,"c":["`+text+`"]}]}`)
			}
			v := NewView(77)
			var r input.Router
			frame := func(nodes []*Node) {
				gtx := testGtx(400, 300)
				gtx.Source = r.Source()
				v.Layout(gtx, nodes, "MessagePaneInput", nil, nil)
				r.Frame(gtx.Ops)
			}
			n1 := tree("a")
			for i := 0; i < 3; i++ {
				frame(n1)
			}
			if !r.Source().Focused(tag) {
				t.Fatal("the widget didn't take focus")
			}
			for i, s := range []string{"b", "c", "d"} {
				frame(tree(s)) // a re-render: same host instances, new tree
				frame(tree(s))
				if !r.Source().Focused(tag) {
					t.Fatalf("focus lost after re-render %d", i+1)
				}
			}
		})
	}
}

// TestPluginLinksFollowSlackLinks: an href a plugin's tree draws is
// Slack's Link (the ui root's FollowLink through Env): a Slack link opens
// in the client (a message, a conversation, a channel's tab), a slack:
// link goes to the app, and only a link FollowLink leaves reaches the
// browser (Env.OpenURL). Synthetic links.
func TestPluginLinksFollowSlackLinks(t *testing.T) {
	prev := env()
	t.Cleanup(func() { Init(prev) })
	var follows, opened, navs []string
	Init(Env{
		FollowLink: func(href string) bool {
			follows = append(follows, href)
			return strings.HasPrefix(href, "slack:") || strings.Contains(href, ".slack.com/archives/")
		},
		OpenURL:  func(u string) { opened = append(opened, u) },
		Navigate: func(r string) { navs = append(navs, r) },
	})
	tab := "https://fakeclub.slack.com/archives/C0THPUBLIC1/tabs/Ct0SYNTH01"
	perma := "https://fakeclub.slack.com/archives/C0THPUBLIC1/p1762516000000100"
	deep := "slack://channel?team=T0FAKE0001&id=C0THPUBLIC1"
	other := "https://example.com/synthetic"
	for _, u := range []string{tab, perma, deep, other} {
		followLink(u)
	}
	if want := []string{tab, perma, deep, other}; !slices.Equal(follows, want) {
		t.Errorf("Link clicks %q\nwant %q", follows, want)
	}
	if !slices.Equal(opened, []string{other}) || len(navs) > 0 {
		t.Errorf("opened in the browser %q, navigated %q; want only the link outside Slack in the browser", opened, navs)
	}
}

// A native that lays out its children (a plugin's panel around an input)
// paints them in its measure pass too, with gtx.Disabled(): Gio reports
// nothing focused there and drops FocusCmds. That pass must neither take
// an <input autoFocus>'s focus request (the input never got the caret)
// nor report a focused input's blur (it sent JS blur and focus again on
// every relayout).
func TestMeasurePassLeavesFocusAlone(t *testing.T) {
	for _, auto := range []bool{true, false} {
		t.Run(map[bool]string{true: "autoFocus", false: "focused"}[auto], func(t *testing.T) {
			var evs []string
			testDispatch = func(_ int64, ev []byte) {
				var e struct {
					Type string `json:"type"`
				}
				_ = json.Unmarshal(ev, &e)
				evs = append(evs, e.Type)
			}
			t.Cleanup(func() { testDispatch = nil })
			slots := map[string]int64{}
			t.Cleanup(func() { releaseSlots(slots) })
			js := encodeProps(Props{"Panel": Child("Panel", nil, func(gtx layout.Context, p Props) layout.Dimensions {
				if e, ok := PropChildren(p); ok {
					return LayoutElement(gtx, e)
				}
				return layout.Dimensions{}
			})}, slots)
			var enc map[string]struct {
				ID int64 `json:"$slot"`
			}
			if err := json.Unmarshal(js, &enc); err != nil {
				t.Fatal(err)
			}
			in := `{"t":"input","k":3}`
			if auto {
				in = `{"t":"input","k":3,"p":{"autoFocus":true}}`
			}
			tree := func(text string) []*Node {
				return mustTree(t, `{"t":"div","k":1,"c":[{"t":"@","n":"Panel","k":2,"p":{"$slot":`+
					strconv.FormatInt(enc["Panel"].ID, 10)+`},"c":[`+in+`]},{"t":"span","k":9,"c":["`+text+`"]}]}`)
			}
			v := NewView(79)
			var r input.Router
			frame := func(nodes []*Node) {
				gtx := testGtx(400, 300)
				gtx.Source = r.Source()
				v.Layout(gtx, nodes, "PluginPanel", nil, nil)
				r.Frame(gtx.Ops)
			}
			n := tree("a")
			for i := 0; i < 3; i++ {
				frame(n)
			}
			ns := v.ns[3]
			if ns == nil || ns.ed == nil {
				t.Fatal("the input has no editor")
			}
			if !auto {
				r.Source().Execute(key.FocusCmd{Tag: ns.ed})
				frame(n)
				frame(n)
			}
			if !r.Source().Focused(ns.ed) {
				t.Fatalf("the input doesn't have the focus (events %v)", evs)
			}
			evs = evs[:0]
			for i, s := range []string{"b", "c", "d"} {
				frame(tree(s)) // a re-render: the panel measured again
				frame(tree(s))
				if !r.Source().Focused(ns.ed) {
					t.Fatalf("focus lost after re-render %d", i+1)
				}
			}
			for _, e := range evs {
				if e == "blur" || e == "focusout" || e == "focus" || e == "focusin" {
					t.Errorf("relayouts of a focused input dispatched %v; want no focus events", evs)
					break
				}
			}
		})
	}
}

// A frame's mousemove reaches JS ahead of the press or release that follows
// it in the frame, coalesced to the newest position before each, as a
// browser sends its pending coalesced moves before the next mousedown or
// mouseup. Sent at the frame's end, the move came after the press and the
// release: a drag's mousedown handler saw the pointer where the previous
// frame's move had left it.
func TestFrameMoveBeforePress(t *testing.T) {
	withStyles(t, func(n *Node, s *css.Style) {
		if n.ID == "pad" {
			s.Display = css.DisplayBlock
			s.Width, s.Height = px(200), px(100)
		}
	})
	var got []string
	testDispatch = func(k int64, b []byte) {
		var m struct {
			Type    string  `json:"type"`
			ClientX float64 `json:"clientX"`
		}
		if err := json.Unmarshal(b, &m); err != nil {
			t.Errorf("bad event json %s: %v", b, err)
		}
		switch m.Type {
		case "mousemove", "mousedown", "mouseup":
			got = append(got, fmt.Sprintf("%s@%.0f", m.Type, m.ClientX))
		}
	}
	defer func() { testDispatch = nil }()
	windowSize = image.Pt(1000, 800)
	nodes := mustTree(t, `{"t":"div","k":1,"p":{"id":"pad"},"on":{"mousemove":3,"mousedown":4,"mouseup":5}}`)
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
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	r.Queue(
		pointer.Event{Kind: pointer.Move, Position: f32.Pt(10, 20), Source: pointer.Mouse, Time: ms(10)},
		pointer.Event{Kind: pointer.Move, Position: f32.Pt(20, 20), Source: pointer.Mouse, Time: ms(12)},
		pointer.Event{Kind: pointer.Press, Position: f32.Pt(20, 20), Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Time: ms(14)},
		// moves with the button held: the router delivers them as drags
		pointer.Event{Kind: pointer.Move, Position: f32.Pt(30, 20), Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Time: ms(16)},
		pointer.Event{Kind: pointer.Move, Position: f32.Pt(40, 20), Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Time: ms(18)},
		pointer.Event{Kind: pointer.Release, Position: f32.Pt(40, 20), Source: pointer.Mouse, Time: ms(20)},
		pointer.Event{Kind: pointer.Move, Position: f32.Pt(50, 20), Source: pointer.Mouse, Time: ms(22)},
	)
	frame()
	frame() // what Gio held back after a focus change
	if got, want := strings.Join(got, ", "), "mousemove@20, mousedown@20, mousemove@40, mouseup@40, mousemove@50"; got != want {
		t.Errorf("dispatched %s,\nwant %s", got, want)
	}
}

// A plugin tree's button is :hover when the window freezes (Clack's
// inspect tool: the window draws the last frame's ops again and lays
// nothing out). The pointer leaves the tree while frozen, and the freeze
// ends (Gio patch 49, Source.ResetPointers): the button loses :hover and
// JS gets its mouseleave, for Windows' mouse (PointerID 1) as for macOS'
// and X11's (0). A scope's Cancel clears only the press and the active
// element; the reset's Leave is what clears the hover.
func TestResetPointersLeavesTree(t *testing.T) {
	for _, id := range []pointer.ID{1, 0} {
		t.Run(fmt.Sprintf("mouse %d", id), func(t *testing.T) {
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
			var left []int64
			testDispatch = func(k int64, b []byte) {
				var m map[string]any
				if err := json.Unmarshal(b, &m); err != nil {
					t.Errorf("bad event json %s: %v", b, err)
				}
				if m["type"] == "mouseleave" {
					left = append(left, k)
				}
			}
			defer func() { testDispatch = nil }()
			windowSize = image.Pt(1000, 800)
			nodes := mustTree(t, `{"t":"div","k":1,"p":{"id":"outer"},"c":[{"t":"button","k":2,"p":{"id":"btn"},"c":["Go"]}]}`)
			v := NewView(1)
			var r input.Router
			var ops, show op.Ops
			laidOut := func() {
				ops.Reset()
				gtx := testGtx(400, 400)
				gtx.Ops = &ops
				gtx.Source = r.Source()
				v.Layout(gtx, nodes, "", nil, nil)
				r.Frame(&ops)
			}
			frozen := func() { // the last laid-out frame's ops again
				show.Reset()
				ops.Whole().Add(&show)
				r.Frame(&show)
			}
			clock := time.Duration(0)
			move := func(p f32.Point) {
				clock += 10 * time.Millisecond
				r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, PointerID: id, Position: p, Time: clock})
			}
			laidOut()
			laidOut()
			move(f32.Pt(30, 20)) // on the button (20..70, 10..40)
			laidOut()
			if byID(v, "btn").state&css.StateHover == 0 {
				t.Fatal("the button isn't :hover under the pointer")
			}
			frozen()
			move(f32.Pt(300, 300)) // off the tree (200x100)
			frozen()
			frozen()
			left = nil
			r.Source().ResetPointers()
			laidOut()
			if byID(v, "btn").state&css.StateHover != 0 {
				t.Error("after the freeze the button is still :hover, the pointer gone from it")
			}
			if !slices.Contains(left, 2) {
				t.Errorf("after the freeze no mouseleave on the button (mouseleaves %v)", left)
			}
		})
	}
}
