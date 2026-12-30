package popups

import (
	"image"
	"image/color"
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
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/ui/theme"
)

// A timed revert ("Copied!" for 2 s, the toolbar's "Query copied!" for
// 3 s) asks for its frame in every frame it's pending, not only in the
// click's: a frame in between that asks for an earlier wakeup of its own
// (a tooltip's delay) replaces the window's timer, and without asking
// again the label stayed up until something else drew.

// wakesDuring runs frame and returns the wakeups its op.InvalidateCmds
// asked for.
func wakesDuring(frame func()) []time.Time {
	var at []time.Time
	input.ExecuteHook = func(c input.Command) {
		if inv, ok := c.(op.InvalidateCmd); ok {
			at = append(at, inv.At)
		}
	}
	defer func() { input.ExecuteHook = nil }()
	frame()
	return at
}

func asked(at []time.Time, w time.Time) bool {
	for _, a := range at {
		if a.Equal(w) {
			return true
		}
	}
	return false
}

func TestPersisted(t *testing.T) {
	t.Run("uRLCardCopiedAsksAgain", testURLCardCopiedAsksAgain)
	t.Run("scrimKeepsLaterPresses", testScrimKeepsLaterPresses)
	t.Run("tickersKeepLaterPresses", testTickersKeepLaterPresses)
}

// The URL hover card's Copy link: "Copied!" for 2 s, its end asked for by
// a frame in between too.
func testURLCardCopiedAsksAgain(t *testing.T) {
	h := &tzHost{th: theme.New(false)}
	p := NewURLHoverCard(h, image.Rect(100, 100, 220, 120), "https://example.test/synthetic")
	var r input.Router
	now := time.Unix(1_800_000_000, 0)
	frame := func() {
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Now: now, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1000, 700))}
		p.Layout(gtx)
		r.Frame(&ops)
	}
	frame()
	p.copy.Click()
	frame()
	if got := p.CopyTip(now); got != "Copied!" {
		t.Fatalf("after the click the tip is %q", got)
	}
	now = now.Add(100 * time.Millisecond)
	if at := wakesDuring(frame); !asked(at, p.copiedUntil) {
		t.Errorf("a frame while Copied! shows asked for %v, not its end at %v", at, p.copiedUntil)
	}
}

// A press-only scrim (a backdrop that takes the press dismissing it; its
// release goes to no handler) with something laid out before it that
// executes a command in the middle of layout: a focused editor whose text
// changed (SelectionCmd, SnippetCmd: Gio patch 66) or a ticker
// (op.InvalidateCmd: patch 61, the 11-17 lost click). The router replayed
// the queued press without the release, the pointer stayed down on the
// gone scrim, and the next press, on the button under where it was, went
// nowhere.

func testScrimKeepsLaterPresses(t *testing.T) {
	th := theme.New(false)
	cases := []struct {
		name string
		// before is laid out first, in frame n
		before func(gtx layout.Context, ed *widget.Editor, n int)
		// cmd is a command before executes in the frame with the press
		cmd func(c input.Command) bool
	}{
		{"editor", func(gtx layout.Context, ed *widget.Editor, n int) {
			if n == 0 {
				gtx.Execute(key.FocusCmd{Tag: ed})
			}
			if n == 1 {
				// typed: the caret moves, so its selection and snippet
				// change in this frame's layout (SetText puts the caret
				// back at 0, and nothing changes)
				ed.Insert("synthetic draft")
			}
			g := gtx
			g.Constraints = layout.Exact(image.Pt(160, 24))
			th.Editor(g, ed, 14, color.NRGBA{R: 0x1d, G: 0x1c, B: 0x1d, A: 0xff}, color.NRGBA{R: 0xb3, G: 0xd7, B: 0xff, A: 0xff})
		}, func(c input.Command) bool {
			switch c.(type) {
			case key.SelectionCmd, key.SnippetCmd:
				return true
			}
			return false
		}},
		{"ticker", func(gtx layout.Context, ed *widget.Editor, n int) {
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(500 * time.Millisecond)})
		}, func(c input.Command) bool { _, ok := c.(op.InvalidateCmd); return ok }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := new(input.Router)
			ed := new(widget.Editor)
			var scrim int
			var btn widget.Clickable
			shown, clicks := true, 0
			now := time.Unix(1_800_000_000, 0)
			n := 0
			frame := func() {
				var ops op.Ops
				gtx := layout.Context{Ops: &ops, Now: now, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
					Constraints: layout.Exact(image.Pt(600, 400))}
				c.before(gtx, ed, n)
				for btn.Clicked(gtx) {
					clicks++
				}
				st := op.Offset(image.Pt(300, 100)).Push(&ops)
				g := gtx
				g.Constraints = layout.Exact(image.Pt(100, 40))
				btn.Layout(g, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{Size: gtx.Constraints.Min} })
				st.Pop()
				if shown {
					for {
						ev, ok := gtx.Event(pointer.Filter{Target: &scrim, Kinds: pointer.Press})
						if !ok {
							break
						}
						if pe, ok := ev.(pointer.Event); ok && pe.Kind == pointer.Press {
							shown = false
						}
					}
				}
				if shown {
					st := clip.Rect(image.Rect(0, 0, 600, 400)).Push(&ops)
					event.Op(&ops, &scrim)
					st.Pop()
				}
				r.Frame(&ops)
				n++
				now = now.Add(16 * time.Millisecond)
			}
			click := func(at time.Duration) {
				p := f32.Pt(350, 120)
				r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p, Time: at},
					pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p, Time: at + 80*time.Millisecond})
			}
			frame() // the scrim up, the editor focused
			click(time.Second)
			ran := false
			input.ExecuteHook = func(cmd input.Command) { ran = ran || c.cmd(cmd) }
			frame() // the scrim takes the press and goes
			input.ExecuteHook = nil
			if !ran {
				t.Fatalf("the %s executed no command in the frame with the press: nothing tested", c.name)
			}
			if shown {
				t.Fatal("the scrim never read its press")
			}
			frame()
			click(3 * time.Second)
			frame()
			if clicks != 1 {
				t.Errorf("%s: %d clicks on the button once the scrim was gone, want 1", c.name, clicks)
			}
		})
	}
}

// A press on a widget laid out after something that ticks reaches it
// whole: a tooltip in its hover delay, a loading spinner, a peek card
// animating in, a focused editor's caret. Each executes an
// op.InvalidateCmd in the middle of layout, which (Clack patch 61) asks
// for its frame and no longer replays the queued input; the wakeup still
// comes when the ticker needs it.

func testTickersKeepLaterPresses(t *testing.T) {
	th := theme.New(false)
	t0 := time.Unix(1_800_000_000, 0)
	type ticker struct {
		name string
		tick func(gtx layout.Context, first bool)
		// wake checks the router's wakeup after the frame with the press
		wake func(now time.Time, w time.Time) bool
	}
	var tip TipState
	var spin widget.Clickable
	ed := new(widget.Editor)
	pop := NewPopover(&tzHost{th: th}, func(gtx layout.Context) layout.Dimensions {
		return layout.Dimensions{Size: image.Pt(100, 40)}
	}, PopoverOpts{Peek: true, AnimateIn: true, Anchor: image.Rect(20, 300, 60, 320)})
	tickers := []ticker{
		{"tooltip", func(gtx layout.Context, first bool) {
			Tooltip(gtx, th, &tip, true, image.Pt(40, 20), Below, "Synthetic tip", "")
		}, func(now, w time.Time) bool { return w.Equal(t0.Add(tip.delay())) }},
		{"spinner", func(gtx layout.Context, first bool) {
			LoadingButton(gtx, th, &spin, BtnMedium, 80)
		}, func(now, w time.Time) bool { return w.Equal(now.Add(16 * time.Millisecond)) }},
		{"animate-in", func(gtx layout.Context, first bool) {
			pop.Layout(gtx)
		}, func(now, w time.Time) bool { return w.IsZero() }}, // a frame per vsync until it's in
		{"caret", func(gtx layout.Context, first bool) {
			if first {
				gtx.Execute(key.FocusCmd{Tag: ed})
			}
			g := gtx
			g.Constraints = layout.Exact(image.Pt(160, 24))
			th.Editor(g, ed, 14, color.NRGBA{R: 0x1d, G: 0x1c, B: 0x1d, A: 0xff}, color.NRGBA{R: 0xb3, G: 0xd7, B: 0xff, A: 0xff})
		}, func(now, w time.Time) bool {
			return w.After(now) && !w.After(now.Add(widget.CaretBlinkInterval()))
		}},
	}
	for _, k := range tickers {
		t.Run(k.name, func(t *testing.T) {
			r := new(input.Router)
			var btn widget.Clickable
			clicks := 0
			now := t0
			frame := func(first bool) {
				var ops op.Ops
				gtx := layout.Context{Ops: &ops, Now: now, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
					Constraints: layout.Exact(image.Pt(600, 400))}
				k.tick(gtx, first) // laid out first, ticking
				for btn.Clicked(gtx) {
					clicks++
				}
				st := op.Offset(image.Pt(300, 100)).Push(&ops)
				g := gtx
				g.Constraints = layout.Exact(image.Pt(100, 40))
				btn.Layout(g, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{Size: gtx.Constraints.Min} })
				st.Pop()
				r.Frame(&ops)
			}
			frame(true)
			r.WakeupTime() // the first frame's
			p := f32.Pt(350, 120)
			r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p, Time: 1},
				pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p, Time: 2})
			now = now.Add(16 * time.Millisecond)
			frame(false)
			if clicks != 1 {
				t.Errorf("%d clicks on the button laid out after the %s, want 1", clicks, k.name)
			}
			if h := btn.History(); len(h) != 1 {
				t.Errorf("the button's history has %d presses, want 1", len(h))
			}
			if w, ok := r.WakeupTime(); !ok || !k.wake(now, w) {
				t.Errorf("the %s's wakeup %v (%v) at frame %v: not its cadence", k.name, w, ok, now)
			}
		})
	}
}
