// SPDX-License-Identifier: Unlicense OR MIT

package app

import "time"

// Clack patch (CLACK_PATCHES.md §74): a wake-up with no frame.

// Wake has the client handed an event, as Invalidate does, and asks for no
// frame: a program with work for its event goroutine that may change nothing
// on screen does it there, and calls Invalidate if something did. Safe for
// concurrent use.
func (w *Window) Wake() {
	w.invMu.Lock()
	if w.mayInvalidate {
		w.mayInvalidate = false
		d := w.driver
		w.invMu.Unlock()
		d.Invalidate()
		return
	}
	if w.driver != nil {
		w.invalidateMissed = true // a wake-up of its own (patch 26)
	}
	w.invMu.Unlock()
}

// askOwedFrame asks for the frame of the Invalidates made so far, if there
// were any. The driver wakes the window once for an Invalidate and a Wake
// close together, so its wake-up doesn't say which it was for.
func (w *Window) askOwedFrame() {
	w.invMu.Lock()
	owed := w.frameOwed && w.driver != nil
	w.frameOwed = false
	w.invMu.Unlock()
	if owed {
		w.setNextFrame(time.Time{})
		w.updateAnimation()
	}
}

// frameCovers notes a FrameEvent going to the client: it covers the
// Invalidates that found the driver's wake-up still being delivered, as it
// does their own wake-up (patch 26).
func (w *Window) frameCovers() {
	w.invMu.Lock()
	if w.invalidateMissed {
		w.frameOwed = false
	}
	w.invMu.Unlock()
}
