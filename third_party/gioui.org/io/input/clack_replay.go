// SPDX-License-Identifier: Unlicense OR MIT

package input

// Clack patch 35 (CLACK_PATCHES.md §35): a frame that is the last frame's
// ops again.

// Replay says the frame in progress shows the last frame's ops again
// without laying anything out (Clack's quiet frames): no handler asks for
// events in it, so its Frame keeps the filters every handler asked for in
// the last frame (the pointer kinds it takes, whether it takes the focus,
// its key filters) instead of the empty ones nobody filled in, and the key
// log (KeyPresses) carries on as that frame left it. Without it the
// focused editor lost the focus at each such frame (keyQueue.Frame drops a
// focus whose tag asked for no focus events) and got it back at the next
// laid-out one, an event right after one had no filter to be routed by,
// and the key log stopped logging until a frame read it again (the
// inspect tool's Konami code lost every press that followed one). Call it
// before the frame's ops go to the window.
func (s Source) Replay() {
	if s.r != nil {
		s.r.replay = true
	}
}

// Replaying reports whether the frame in progress is one of those.
func (q *Router) Replaying() bool { return q.replay }

// idleReplay reports whether a replayed frame leaves the router as it is
// (Clack patch 77): its ops are the last frame's, and nothing came since that
// they would be read for.
func (q *Router) idleReplay() bool {
	return len(q.changes) <= 1 && q.onlyKept() && len(q.commands) == 0 && !q.deferring && len(q.transfers) == 0
}
