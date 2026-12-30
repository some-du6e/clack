// SPDX-License-Identifier: Unlicense OR MIT

package gesture

import (
	"image"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/op"
	"gioui.org/op/clip"
)

// Clack patch 76: a program that asks Hovered before the gesture heard the
// frame's events drew the hover as it was. It gets one more frame, in which
// it reads right; one that asks after them gets none.
func TestClackHoverReadEarly(t *testing.T) {
	for _, early := range []bool{true, false} {
		var r input.Router
		var ops op.Ops
		var c Click
		drawn := false
		frame := func() (again bool) {
			ops.Reset()
			if early {
				drawn = c.Hovered()
			}
			for {
				if _, ok := c.Update(r.Source()); !ok {
					break
				}
			}
			if !early {
				drawn = c.Hovered()
			}
			cl := clip.Rect(image.Rect(0, 0, 50, 50)).Push(&ops)
			c.Add(&ops)
			cl.Pop()
			r.Frame(&ops)
			_, again = r.WakeupTime()
			return again
		}
		move := func(x float32) {
			r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(x, 10)})
			r.WakeupTime() // the frame the move itself asks for
		}
		frame()
		frame()
		for _, to := range []struct {
			x  float32
			in bool
		}{{20, true}, {80, false}} {
			move(to.x)
			if again := frame(); again != early {
				t.Errorf("read before the events %v, pointer to %v: another frame asked for %v", early, to.x, again)
			}
			if early {
				if drawn == to.in {
					t.Errorf("pointer to %v: Hovered was right before the events: the test checks nothing", to.x)
				}
				if frame() {
					t.Errorf("pointer to %v: the frame after asks for one more", to.x)
				}
			}
			if drawn != to.in {
				t.Errorf("read before the events %v, pointer to %v: drawn hovered %v", early, to.x, drawn)
			}
		}
	}
}
