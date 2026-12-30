//go:build !stockgio

package richview

import (
	"image"
	"testing"
	"time"

	"gioui.org/io/pointer"
)

// The pointer coming to a message's plain words, crossing them and leaving
// asks for no frame (its row has a hover of its own: External); a link's
// hover does. Another owner's view (a search result's card, which shows
// Pointer) gets its frame for coming and going.
func TestBodyCrossedAsksForNoFrame(t *testing.T) {
	for _, external := range []bool{true, false} {
		e := newBodyEnv(t)
		e.v.External = external
		bg := keepAll{}
		asks := func(what string, p image.Point, want bool) {
			t.Helper()
			e.wait(10 * time.Millisecond)
			e.wait(10 * time.Millisecond)
			e.r.WakeupTime()
			e.r.Source().KeepMoves(&e.bg, bg)
			e.frame() // the window under it keeps every move
			e.r.WakeupTime()
			e.queue(p)
			if _, asked := e.r.WakeupTime(); asked != want {
				t.Errorf("External %v, %s: asked for a frame %v, want %v", external, what, asked, want)
			}
		}
		w, m := e.words(), e.mention()
		asks("the window", image.Pt(20, 20), false)
		asks("onto the words", w, !external)
		asks("along them", w.Add(image.Pt(30, 0)), false)
		asks("onto the #channel", m.Min.Add(m.Size().Div(2)), true)
		asks("back to the words", w, true)
		asks("off the body", image.Pt(20, 20), !external)
		e.wait(10 * time.Millisecond)
		if e.v.Pointer() {
			t.Error("the pointer left and the body still has it")
		}
	}
}

type keepAll struct{}

func (keepAll) KeepMove(pointer.Event) bool { return true }
