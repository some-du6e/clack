// SPDX-License-Identifier: Unlicense OR MIT

package app

import "testing"

// Clack patch (CLACK_PATCHES.md §74): Wake hands the client a wake-up and
// asks for no frame; an Invalidate made at any moment around it still gets
// its frame.
func TestWakeAsksForNoFrame(t *testing.T) {
	d := &wakeupTestDriver{}
	w := &Window{driver: d}
	cb := &callbacks{w: w}
	rest := func() { // the client has had everything, and the frame was drawn
		t.Helper()
		for i := 0; ; i++ {
			if _, ok := w.nextEvent(); !ok {
				break
			} else if i > 4 {
				t.Fatal("events without end")
			}
		}
		w.hasNextFrame = false
		w.updateAnimation()
		if d.animating {
			t.Fatal("still animating after its frame")
		}
	}
	wakeup := func(what string) {
		t.Helper()
		if e, ok := w.nextEvent(); !isWakeup(e, ok) {
			t.Errorf("%s: %T, %v, want a wake-up", what, e, ok)
		}
	}
	rest()

	w.Wake()
	cb.Invalidate() // the driver delivers it
	wakeup("a Wake")
	if e, ok := w.nextEvent(); ok {
		t.Errorf("a Wake gave another event: %T", e)
	}
	if d.animating || w.hasNextFrame {
		t.Error("a Wake asked for a frame")
	}
	rest()

	for _, c := range []struct {
		name string
		do   func()
	}{
		{"an Invalidate alone", func() { w.Invalidate(); cb.Invalidate() }},
		{"an Invalidate before the Wake is delivered", func() { w.Wake(); w.Invalidate(); cb.Invalidate() }},
		{"a Wake before the Invalidate is delivered", func() { w.Invalidate(); w.Wake(); cb.Invalidate() }},
		{"a Wake after another event, the Invalidate still on its way", func() { w.Invalidate(); w.nextEvent(); w.Wake(); cb.Invalidate() }},
		{"an Invalidate as the client handles the Wake", func() { w.Wake(); cb.Invalidate(); wakeup("the Wake"); w.Invalidate() }},
		{"an Invalidate, then a Wake, as it does", func() { w.Wake(); cb.Invalidate(); wakeup("the Wake"); w.Invalidate(); w.Wake() }},
	} {
		c.do()
		wakeup(c.name)
		w.nextEvent()
		if !d.animating {
			t.Errorf("%s: no frame", c.name)
		}
		rest()
	}

	// a Wake while the client handles an Invalidate's wake-up isn't lost
	w.Invalidate()
	cb.Invalidate()
	wakeup("the Invalidate")
	w.Wake()
	wakeup("a Wake meanwhile")
	rest()
}
