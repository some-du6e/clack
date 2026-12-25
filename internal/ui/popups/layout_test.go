package popups

import (
	"fmt"
	"image"
	"runtime"
	"strings"
	"testing"
	"time"
	"weak"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/carettest"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func TestLayout(t *testing.T) {
	t.Run("canvasBubblePlace", testCanvasBubblePlace)
	t.Run("paragraphIsWholeLineBoxes", testParagraphIsWholeLineBoxes)
	t.Run("textareaLinePitch", testTextareaLinePitch)
	t.Run("forgetDismissedReleasesClosedOverlays", testForgetDismissedReleasesClosedOverlays)
	t.Run("timeLinkTipForAStillPointer", testTimeLinkTipForAStillPointer)
	t.Run("tipDelayIsBaseTooltips", testTipDelayIsBaseTooltips)
	t.Run("hideTooltipsUntilLeave", testHideTooltipsUntilLeave)
}

// The canvas card's bubble (Quip's BubbleImpl with arrows up and down):
// under its mention or over it only where it fits all in the window,
// else shifted into the window (shiftIntoViewportIfNoDirectionFits).
// A card following its mention meets anchors outside the window.
func testCanvasBubblePlace(t *testing.T) {
	win, sz := image.Pt(1000, 800), image.Pt(322, 80)
	for _, c := range []struct {
		name   string
		anchor image.Rectangle
		want   image.Point
	}{
		{"under", image.Rect(100, 200, 160, 222), image.Pt(100, 222)},
		{"over, at the window's foot", image.Rect(100, 760, 160, 782), image.Pt(100, 680)},
		{"above the window's top", image.Rect(100, -60, 160, -38), image.Pt(100, 0)},
		{"below the window's foot", image.Rect(100, 900, 160, 922), image.Pt(100, 720)},
		{"right edge", image.Rect(900, 200, 960, 222), image.Pt(678, 222)},
	} {
		if got := canvasBubblePlace(c.anchor, sz, win); got != c.want {
			t.Errorf("%s: %v for a mention at %v, want %v", c.name, got, c.anchor, c.want)
		}
	}
}

// The caret in popups' shared input (field: c-input_text, the emoji
// picker's search, section and theme modals, profile fields) against its
// placeholder and text, by Blink's rules (theme/carettest). Pixels: CI
// runs this with CLACK_PIXEL_TESTS=1 on llvmpipe, WARP and Metal
// (flake-check only=caret-align).

func TestCaretAlignPopupsField(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, sc := range []float32{1, 1.5, 2} {
			mode := "light"
			if dark {
				mode = "dark"
			}
			t.Run(fmt.Sprintf("%s-%gx", mode, sc), func(t *testing.T) {
				th := theme.New(dark)
				sh := theme.NewShaper()
				th.SetShapers(sh, sh)
				dpx := func(v float32) int { return int(v*sc + .5) }
				for _, c := range []struct {
					name, ph, icon string
					h, size        float32
				}{
					{"search field (36/15, icon)", "Search all emoji", "search", 36, 15},
					{"profile field (44/18)", "Full name", "", 44, 18},
				} {
					ed := &widget.Editor{SingleLine: true}
					w, h := dpx(400), dpx(c.h)+2*20
					var r input.Router
					var ops op.Ops
					frame := func() {
						ops.Reset()
						gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: sc, PxPerSp: sc},
							Constraints: layout.Exact(image.Pt(w, h)), Now: time.Now()}
						if !gtx.Focused(ed) {
							gtx.Execute(key.FocusCmd{Tag: ed})
						}
						cl := colorsOf(th)
						theme.Fill(gtx, image.Rectangle{Max: image.Pt(w, h)}, cl.Bg)
						st := op.Offset(image.Pt(20, 20)).Push(gtx.Ops)
						gtx.Constraints = layout.Constraints{Max: image.Pt(w-40, h-40)}
						field(gtx, th, ed, c.ph, c.icon, c.h, c.size)
						st.Pop()
						r.Frame(&ops)
					}
					shot := func() *image.RGBA {
						frame()
						frame()
						frame()
						return pixeltest.Render(t, w, h, &ops)
					}
					// the text starts 12px in (40 past the icon): look from
					// 4px before it (the border and the icon left out)
					left := 20 + dpx(8)
					if c.icon != "" {
						left = 20 + dpx(36)
					}
					in := dpx(3)
					box := image.Rect(left, 20+in, 20+w-40-in, 20+dpx(c.h)-in)
					carettest.Check(t, carettest.Field{Name: c.name, Ed: ed, Shot: shot, Box: box,
						Size: unit.Sp(c.size), Scale: sc, Placeholder: c.ph, Th: th})
				}
			})
		}
	}
}

func lineBoxGtx(scale float32) layout.Context {
	return layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
		Constraints: layout.Constraints{Max: image.Pt(2000, 2000)}}
}

// A paragraph is n CSS line boxes tall, so what follows it sits where
// Slack puts it; a one-line label keeps its own box. Synthetic text.
func testParagraphIsWholeLineBoxes(t *testing.T) {
	th := theme.New(false)
	for _, scale := range []float32{1, 2} {
		s := int(scale)
		for _, c := range []struct{ size, lh float32 }{{13, 18}, {15, 22}, {22, 30}} {
			for n, txt := range []string{"one", "one\ntwo", "one\ntwo\nthree"} {
				got := para(lineBoxGtx(scale), th, c.size, c.lh, theme.Regular, th.C.Fg, txt, 0).Size.Y
				if want := (n + 1) * int(c.lh) * s; got != want {
					t.Errorf("%gpx/%gpx at %gx, %d lines: %dpx, want %d", c.size, c.lh, scale, n+1, got, want)
				}
			}
		}
		if got := para(lineBoxGtx(scale), th, 15, 22, theme.Regular, th.C.Fg, "one", 1).Size.Y; got >= 22*s {
			t.Errorf("a one-line label at %gx is %dpx, want its own box, under %d", scale, got, 22*s)
		}
		gtx := lineBoxGtx(scale)
		gtx.Constraints.Min.Y = 100 * s
		if got := TextBox(gtx, th, theme.TextStyle{Size: 15, LineHeight: 22, Color: th.C.Fg}, "one").Size.Y; got != 100*s {
			t.Errorf("a paragraph under a minimum height at %gx: %dpx, want %d", scale, got, 100*s)
		}
	}
}

// .c-input_textarea's line-height is 22px at 15px; an input's editor is
// left alone.
func testTextareaLinePitch(t *testing.T) {
	th := theme.New(false)
	lay := func(ed *widget.Editor, maxY int) int {
		gtx := lineBoxGtx(1)
		gtx.Constraints.Max.Y = maxY
		return Textarea(gtx, ed, func(gtx layout.Context) layout.Dimensions {
			return th.Editor(gtx, ed, 15, th.C.Fg, th.C.Selection)
		}).Size.Y
	}
	var ed widget.Editor
	ed.SetText("one\ntwo\nthree")
	if got := lay(&ed, 2000); got != 66 {
		t.Errorf("three textarea lines: %dpx, want 66", got)
	}
	ed.SetText("1\n2\n3\n4\n5\n6\n7\n8")
	if got := lay(&ed, 92); got != 88 {
		t.Errorf("an overflowing textarea 92px at most: %dpx, want its 4 whole lines, 88", got)
	}
	in := widget.Editor{SingleLine: true}
	in.SetText("one")
	if got := lay(&in, 2000); got >= 22 || in.LineHeight != 0 {
		t.Errorf("a single-line input: %dpx, line height %v: want it untouched", got, in.LineHeight)
	}
}

// keepInBounds around a 28px button: "right-bottom" with offsetX 4 opens
// beside it; at the window's right edge it shifts left to 16px inside
// (no flip); near the bottom, tryOppositePosition takes "right-top".
func TestSlackPlace(t *testing.T) {
	win := image.Pt(1440, 900)
	sz := image.Pt(240, 300)
	btn := image.Rect(600, 200, 628, 228)
	if p := slackPlace(btn, sz, win, "right-bottom", 4, 0, 16, 10, true); p != image.Pt(632, 200) {
		t.Errorf("beside: %v", p)
	}
	edge := image.Rect(1390, 200, 1418, 228)
	if p := slackPlace(edge, sz, win, "right-bottom", 4, 0, 16, 10, true); p != image.Pt(1440-16-240, 200) {
		t.Errorf("right edge: %v", p)
	}
	low := image.Rect(600, 700, 628, 728)
	if p := slackPlace(low, sz, win, "right-bottom", 4, 0, 16, 10, true); p != image.Pt(632, 728-300) {
		t.Errorf("near the bottom: %v", p)
	}
	if p := slackPlace(low, sz, win, "right-bottom", 4, 0, 16, 10, false); p != image.Pt(632, 900-10-300) {
		t.Errorf("near the bottom, no opposite: %v", p)
	}
	if p := slackPlace(btn, image.Pt(232, 42), win, "top-right", 0, 0, 16, 10, false); p != image.Pt(628-232, 200-42) {
		t.Errorf("top-right: %v", p)
	}
}

type stackProbe struct {
	base
	name string
}

// A closed overlay leaves the stacking order once ForgetDismissed runs,
// while what the open ones read (isTop, the pump's walk) stays the same:
// the stack held the last frame's overlays until another was laid out, so
// a closed emoji picker kept its index while no popup was open.
func testForgetDismissedReleasesClosedOverlays(t *testing.T) {
	defer func(f time.Time, c, p []any) { stackFrame, stackCur, stackPrev = f, c, p }(stackFrame, stackCur, stackPrev)
	stackFrame, stackCur, stackPrev = time.Time{}, nil, nil
	frame := func(n int64, os ...*stackProbe) {
		gtx := layout.Context{Now: time.Unix(n, 0)}
		for _, o := range os {
			stacked(gtx, o)
		}
	}
	under := &stackProbe{name: "under"}
	over := &stackProbe{name: "over"}
	frame(1, under, over)
	frame(2, under, over)
	if !isTop(over) || isTop(under) {
		t.Fatalf("isTop(over)=%v isTop(under)=%v, want true, false", isTop(over), isTop(under))
	}
	w := weak.Make(over)
	over.Dismiss()
	frame(3, under) // the closed one is no longer laid out
	over = nil
	runtime.GC()
	if w.Value() == nil {
		t.Fatal("the stack let go of the closed overlay before ForgetDismissed: the test no longer shows the leak")
	}
	topBefore := isTop(under)
	ForgetDismissed()
	if got := isTop(under); got != topBefore {
		t.Errorf("isTop(under) %v after ForgetDismissed, %v before", got, topBefore)
	}
	runtime.GC()
	if w.Value() != nil {
		t.Error("a closed overlay is still reachable from the stack after ForgetDismissed")
	}
	// the pump's walk: the topmost open overlay is the one under
	var found *stackProbe
	for i := len(stackPrev) - 1; i >= 0; i-- {
		if o, ok := stackPrev[i].(*stackProbe); ok && !o.Dismissed() {
			found = o
			break
		}
	}
	if found != under {
		t.Errorf("topmost open overlay %v, want under", found)
	}
	ForgetDismissed() // open overlays stay
	frame(4, under)
	if !isTop(under) {
		t.Error("the open overlay isn't on top the frame after the closed one went")
	}
}

// timeLinkLayoutT lays tl out with tip's text (layout_test.go).
func timeLinkLayoutT(tl *TimeLink, gtx layout.Context, th *theme.Theme, size image.Point, baseline int, tip func() string) {
	tl.Layout(gtx, th, size, baseline, th.C.Fg, tip)
}

// A time's tooltip shows for a pointer that came in and stopped: the
// frame the Enter arrives in starts the 300 ms delay and asks for the
// frame that shows it; nothing else moves, so no other frame comes.
func testTimeLinkTipForAStillPointer(t *testing.T) {
	th := theme.New(false)
	var tl TimeLink
	var r input.Router
	var ops op.Ops
	now := time.Unix(1000, 0)
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(300, 200))}
		st := op.Offset(image.Pt(20, 60)).Push(gtx.Ops)
		timeLinkLayoutT(&tl, gtx, th, image.Pt(60, 16), 12, func() string { return "Today at 3:04:05 PM" })
		st.Pop()
		r.Frame(&ops)
	}
	frame()
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(40, 68)})
	frame() // the Enter's frame; then nothing moves
	w, ok := r.WakeupTime()
	if !ok || w.After(now.Add(TimeLinkTipDelay+50*time.Millisecond)) {
		t.Fatalf("the frame the pointer came in asked for no frame by the tooltip's delay (wakeup %v %v, now %v)", w, ok, now)
	}
	now = w
	frame()
	if !tl.TipShowing(now) {
		t.Error("with the pointer resting on the time, its tooltip didn't show")
	}
}

func hideTipsT() { HideTooltips() }

func notifyButtonTipT(h Host, ch string, dm, muted bool) []TipLine {
	return NotifyButtonTip(h, ch, dm, muted)
}

// tipFrame lays a tooltip out at now, hovered or not.
func tipFrame(th *theme.Theme, st *TipState, hovered bool, now time.Time) {
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(400, 300)), Now: now}
	Tooltip(gtx, th, st, hovered, image.Pt(40, 20), Above, "Tip", "")
}

// A tooltip with no delay of its own waits BaseTooltip's 150 ms (client-
// boot HzHE: delay 150), not longer.
func testTipDelayIsBaseTooltips(t *testing.T) {
	th := theme.New(false)
	st := &TipState{}
	t0 := time.Unix(1000, 0)
	tipFrame(th, st, true, t0)
	if st.Showing(t0.Add(100 * time.Millisecond)) {
		t.Error("the tooltip shows 100 ms into the hover; BaseTooltip waits 150 ms")
	}
	tipFrame(th, st, true, t0.Add(160*time.Millisecond))
	if !st.Showing(t0.Add(160 * time.Millisecond)) {
		t.Error("no tooltip 160 ms into the hover; BaseTooltip's delay is 150 ms")
	}
}

// Slack's TooltipManager: hideVisibleTooltip (a modal or menu opening,
// Escape) hides the tooltip up, which comes back only after the pointer
// left and came back, and waits its delay again.
func testHideTooltipsUntilLeave(t *testing.T) {
	th := theme.New(false)
	st := &TipState{Delay: 100 * time.Millisecond} // its own delay: the control holds on any default
	t0 := time.Unix(1000, 0)
	tipFrame(th, st, true, t0)
	tipFrame(th, st, true, t0.Add(200*time.Millisecond))
	if !st.Showing(t0.Add(200 * time.Millisecond)) {
		t.Fatal("control: the tooltip isn't up 200 ms into the hover")
	}
	hideTipsT()
	for _, d := range []time.Duration{210, 400, 900} {
		tipFrame(th, st, true, t0.Add(d*time.Millisecond))
		if st.Showing(t0.Add(d * time.Millisecond)) {
			t.Fatalf("hidden at 200 ms, the tooltip is up again at %d ms with the pointer still on it", d)
		}
	}
	tipFrame(th, st, false, t0.Add(1000*time.Millisecond))
	tipFrame(th, st, true, t0.Add(1100*time.Millisecond))
	if st.Showing(t0.Add(1150 * time.Millisecond)) {
		t.Error("back on the target, the tooltip showed before its delay")
	}
	tipFrame(th, st, true, t0.Add(1300*time.Millisecond))
	if !st.Showing(t0.Add(1300 * time.Millisecond)) {
		t.Error("back on the target, the tooltip didn't show after its delay")
	}
}

// The channel header's notifications button (NotificationsButtonMenu,
// source channelHeader): "Edit notifications" over "Current: …" in a
// channel, Mute / Unmute conversation in a DM.
func TestNotifyButtonTip(t *testing.T) {
	h := mkHost(t)
	text := func(ls []TipLine) string {
		var b []string
		for _, l := range ls {
			if l.Subtitle {
				b = append(b, "("+l.Text+")")
			} else {
				b = append(b, l.Text)
			}
		}
		return strings.Join(b, " ")
	}
	cases := []struct {
		dm, muted bool
		want      string
	}{
		{false, false, "Edit notifications (Current: "},
		{false, true, "Edit notifications (Current: Muted)"},
		{true, false, "Mute conversation"},
		{true, true, "Unmute conversation"},
	}
	// a channel's setting is the workspace's (no override); a mobile
	// setting that differs adds its own subtitle after it
	for _, c := range cases {
		got := text(notifyButtonTipT(h, "C0NOTIFY01", c.dm, c.muted))
		if c.dm && got != c.want || !c.dm && !strings.HasPrefix(got, c.want) {
			t.Errorf("dm %v muted %v: %q, want %q", c.dm, c.muted, got, c.want)
		}
	}
	if got := text(notifyButtonTipT(h, "C0NOTIFY01", false, false)); !strings.Contains(got, "(Current: All new posts)") &&
		!strings.Contains(got, "(Current: Just mentions)") && !strings.Contains(got, "(Current: Nothing)") {
		t.Errorf("a channel's tip %q names no setting", got)
	}
}
