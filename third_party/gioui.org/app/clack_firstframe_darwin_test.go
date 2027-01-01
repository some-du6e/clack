// SPDX-License-Identifier: Unlicense OR MIT

//go:build darwin && !ios

package app

import (
	"slices"
	"testing"
	"time"

	"gioui.org/app/cocoatest"
)

// Clack patch (CLACK_PATCHES.md §71): a window at rest draws the frame a
// mouse move asks for at once; two Invalidates close together still make one
// frame, and one asked for frames all the time draws one a refresh.
func TestInputFrameAtOnceMac(t *testing.T) {
	if !macWindowTestsEnabled() {
		t.Skip("CLACK_MACOS_WINDOW_TESTS not set")
	}
	h := newMacTestWindowWith(t, func() bool { return false })
	defer h.destroy(t)
	h.makeKey(t)
	n := 0
	move := func() {
		n++
		x := 150 + float64(n%40)
		cocoatest.OnMain(func() { cocoatest.PostMoved(h.view, x, macBandH+60) })
	}
	move() // onto the content: its Enter
	if !h.settle(300*time.Millisecond, 5*time.Second) {
		t.Fatal("the window kept drawing with nothing asking")
	}
	var took []time.Duration
	for i := range 41 {
		// at every phase of the refresh
		time.Sleep(60*time.Millisecond + time.Duration(i)*1300*time.Microsecond)
		f0, start := h.frames.Load(), time.Now()
		move()
		for h.frames.Load() == f0 {
			if time.Since(start) > 2*time.Second {
				t.Fatal("a mouse move drew no frame in 2 s")
			}
			time.Sleep(50 * time.Microsecond)
		}
		took = append(took, time.Since(start))
	}
	slices.Sort(took)
	t.Logf("a move's frame came in %v (median), %v at most", took[len(took)/2], took[len(took)-1])
	if m := took[len(took)/2]; m > 8*time.Millisecond {
		t.Errorf("a window at rest took %v (median) to draw a move's frame; through the display link's tick it takes 15 ms", m)
	}

	// a move while an Invalidate's frame waits for the display link
	took = took[:0]
	for i := range 21 {
		time.Sleep(60*time.Millisecond + time.Duration(i)*1300*time.Microsecond)
		f0 := h.frames.Load()
		h.w.Invalidate()
		time.Sleep(time.Millisecond)
		start := time.Now()
		move()
		for h.frames.Load() == f0 {
			if time.Since(start) > 2*time.Second {
				t.Fatal("an Invalidate and a mouse move drew no frame in 2 s")
			}
			time.Sleep(50 * time.Microsecond)
		}
		took = append(took, time.Since(start))
	}
	slices.Sort(took)
	t.Logf("a move's frame after an Invalidate came in %v (median), %v at most", took[len(took)/2], took[len(took)-1])
	if m := took[len(took)/2]; m > 8*time.Millisecond {
		t.Errorf("a move took %v (median) to draw with an Invalidate's frame waiting for the display link: it waited with it", m)
	}

	// work the program does on a wake-up, asking for the frame that shows it
	h.settle(300*time.Millisecond, 3*time.Second)
	f0 := h.frames.Load()
	const pairs = 20
	for range pairs {
		h.w.Invalidate()
		time.Sleep(2 * time.Millisecond)
		h.w.Invalidate()
		time.Sleep(60 * time.Millisecond)
	}
	got := h.frames.Load() - f0
	t.Logf("%d pairs of Invalidates 2 ms apart: %d frames", pairs, got)
	if got < pairs || got > pairs*3/2 {
		t.Errorf("%d pairs of Invalidates 2 ms apart drew %d frames, want about one a pair", pairs, got)
	}

	// asked all the time, by input and by its own frames
	perSecond := func(what string, ask func()) float64 {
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
		return n
	}
	moves := perSecond("a move every ms", move)
	h.animate.Store(true)
	h.w.Invalidate()
	perSecond("animating", func() {})
	both := perSecond("animating, a move every ms", move)
	h.animate.Store(false)
	// input may not draw faster than the display refreshes (its own period:
	// a stalled runner animates slower than that)
	var period time.Duration
	cocoatest.OnMain(func() { period = h.w.driver.(*window).displayLink.Period() })
	most := 1.1 / period.Seconds()
	for what, n := range map[string]float64{"a move every ms": moves, "animating, a move every ms": both} {
		if n > most {
			t.Errorf("%s: %.0f frames a second on a display that refreshes every %v", what, n, period)
		}
	}
}
