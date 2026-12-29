// SPDX-License-Identifier: Unlicense OR MIT

//go:build darwin && !ios

package app

import (
	"slices"
	"testing"
	"time"
)

// Clack patch (CLACK_PATCHES.md §71): a window at rest draws the frame it is
// asked for at once, and one asked for frames all the time still draws one a
// refresh.
func TestFirstFrameAtOnceMac(t *testing.T) {
	if !macWindowTestsEnabled() {
		t.Skip("CLACK_MACOS_WINDOW_TESTS not set")
	}
	h := newMacTestWindowWith(t, func() bool { return false })
	defer h.destroy(t)
	h.makeKey(t)
	if !h.settle(300*time.Millisecond, 5*time.Second) {
		t.Fatal("the window kept drawing with nothing asking")
	}
	var took []time.Duration
	for i := range 41 {
		// at every phase of the refresh
		time.Sleep(60*time.Millisecond + time.Duration(i)*1300*time.Microsecond)
		f0, start := h.frames.Load(), time.Now()
		h.w.Invalidate()
		for h.frames.Load() == f0 {
			if time.Since(start) > 2*time.Second {
				t.Fatal("an Invalidate drew no frame in 2 s")
			}
			time.Sleep(50 * time.Microsecond)
		}
		took = append(took, time.Since(start))
	}
	slices.Sort(took)
	t.Logf("an Invalidate's frame came in %v (median), %v at most", took[len(took)/2], took[len(took)-1])
	if m := took[len(took)/2]; m > 6*time.Millisecond {
		t.Errorf("a window at rest took %v (median) to draw a frame; through the display link's tick it takes 15 ms", m)
	}
	// one frame for one Invalidate
	h.settle(300*time.Millisecond, 3*time.Second)
	f0 := h.frames.Load()
	h.w.Invalidate()
	time.Sleep(700 * time.Millisecond)
	if n := h.frames.Load() - f0; n != 1 {
		t.Errorf("one Invalidate drew %d frames", n)
	}

	// asked all the time, by its frames and from outside
	perSecond := func(what string, ask func()) {
		f0, start := h.frames.Load(), time.Now()
		for time.Since(start) < 1500*time.Millisecond {
			ask()
			time.Sleep(time.Millisecond)
		}
		n := float64(h.frames.Load()-f0) / time.Since(start).Seconds()
		t.Logf("%s: %.0f frames a second", what, n)
		if n > 135 { // no runner's display refreshes faster than 120 Hz
			t.Errorf("%s: %.0f frames a second, more than the display shows", what, n)
		}
	}
	perSecond("an Invalidate every ms", h.w.Invalidate)
	h.animate.Store(true)
	h.w.Invalidate()
	perSecond("animating", func() {})
	h.animate.Store(false)
}
