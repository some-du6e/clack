package ui

import (
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/op"
	"gioui.org/op/clip"
)

func TestChromeUpdate(t *testing.T) {
	t.Run("ParseUpdateNotes", testParseUpdateNotes)
	t.Run("TopNavUpdatePopoverHoverScroll", testTopNavUpdatePopoverHoverScroll)
	t.Run("TopNavUpdateIconSize", testTopNavUpdateIconSize)
}

func testTopNavUpdateIconSize(t *testing.T) {
	col := color.NRGBA{R: 0x3b, G: 0x9e, B: 0xe8, A: 0xff}
	for _, c := range []struct {
		name  string
		phase updatePhase
		frac  float32
	}{
		{"available", updAvailable, 0},
		{"downloading-indeterminate", updDownloading, -1},
		{"downloading-half", updDownloading, 0.5},
		{"downloading-full", updDownloading, 1},
		{"ready", updReady, 1},
		{"failed", updFailed, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			var ops op.Ops
			gtx := ttContext(&ops, image.Pt(40, 40))
			gtx.Now = time.Unix(1700000000, 0)
			d := layoutTopNavUpdateIcon(gtx, col, c.phase, c.frac)
			if d.Size != image.Pt(20, 20) {
				t.Fatalf("size = %v, want 20x20", d.Size)
			}
		})
	}
}

func testParseUpdateNotes(t *testing.T) {
	raw := "## Bug Fixes\n\n### Messages & Clipboard\n- **Copy message skips embeds:** Copies only message text.\n- Plain bullet without bold\n"
	got := parseUpdateNotes(raw)
	if len(got) != 4 {
		t.Fatalf("len(got) = %d, want 4: %+v", len(got), got)
	}
	if got[0].kind != updNoteH1 || got[0].text != "Bug Fixes" {
		t.Errorf("got[0] = %+v", got[0])
	}
	if got[1].kind != updNoteH2 || got[1].text != "Messages & Clipboard" {
		t.Errorf("got[1] = %+v", got[1])
	}
	if got[2].kind != updNoteBullet || got[2].lead != "Copy message skips embeds" || got[2].text != "Copies only message text." {
		t.Errorf("got[2] = %+v", got[2])
	}
	if got[3].kind != updNoteBullet || got[3].lead != "" || got[3].text != "Plain bullet without bold" {
		t.Errorf("got[3] = %+v", got[3])
	}
}

// The popover stays open from the button across the gap onto the card, its
// notes scroll under the wheel without scrolling what's behind, and it
// closes once the pointer has left.
func testTopNavUpdatePopoverHoverScroll(t *testing.T) {
	a := updateApp(t, &fakeUpdater{release: make(chan error, 1)})
	a.update.info = UpdateInfo{Tag: "v0.2.0", Notes: "## Changes\n" + strings.Repeat("- **A change:** what it does.\n", 40)}
	a.update.phase = updAvailable

	var r input.Router
	var ops op.Ops
	var behind int
	scrolled := float32(0)
	now := time.Now()
	frame := func() {
		ops.Reset()
		gtx := ttContext(&ops, image.Pt(800, 700))
		gtx.Source, gtx.Now = r.Source(), now
		for {
			e, ok := gtx.Event(pointer.Filter{Target: &behind, Kinds: pointer.Scroll, ScrollY: pointer.ScrollRange{Min: -10000, Max: 10000}})
			if !ok {
				break
			}
			if pe, ok := e.(pointer.Event); ok && pe.Kind == pointer.Scroll {
				scrolled += pe.Scroll.Y
			}
		}
		area := clip.Rect{Max: image.Pt(800, 700)}.Push(gtx.Ops)
		event.Op(gtx.Ops, &behind)
		area.Pop()
		a.layoutTopNavUpdate(gtx, 400, 750, 40)
		r.Frame(&ops)
		now = now.Add(16 * time.Millisecond)
	}
	// wait draws past the close grace.
	wait := func() {
		for range 20 {
			frame()
		}
	}
	move := func(x, y float32) {
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(x, y)})
		wait()
	}
	frame()
	frame()

	// the button is 26px at (724, 7); the card starts at y 44
	for _, p := range []struct {
		where string
		x, y  float32
	}{{"button", 737, 20}, {"gap", 737, 38}, {"card header", 737, 60}, {"notes", 500, 200}} {
		move(p.x, p.y)
		if !a.update.pop.open {
			t.Fatalf("popover closed with the pointer on the %s", p.where)
		}
	}
	pos := &a.update.pop.list.Position
	if pos.First != 0 || pos.Offset != 0 {
		t.Fatalf("notes start at %d+%d, want the top", pos.First, pos.Offset)
	}
	r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(500, 200), Scroll: f32.Pt(0, 120)})
	wait()
	if pos.First == 0 && pos.Offset == 0 {
		t.Error("the wheel did not scroll the notes")
	}
	if scrolled != 0 {
		t.Errorf("%v of the wheel reached what's behind the card", scrolled)
	}
	move(100, 500)
	if a.update.pop.open {
		t.Error("popover still open after the pointer left")
	}
}
