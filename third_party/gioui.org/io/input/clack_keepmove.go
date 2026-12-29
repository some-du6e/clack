// SPDX-License-Identifier: Unlicense OR MIT

package input

import (
	"slices"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
)

// Clack patch 70 (CLACK_PATCHES.md §70): a mouse move that changes nothing
// draws no frame. Gio wakes the window for every event a handler takes, and
// a window has handlers that take every move (which row is the pointer on,
// where is it in the window), so a pointer crossing a paragraph laid the
// whole window out and drew it at every pixel. A handler can say beforehand
// which moves change nothing for it (Source.KeepMoves). When every handler a
// move goes to says so, the move waits: no frame is asked for, a newer one
// takes its place, and the next frame, whatever asks for it, delivers it.

// MoveKeeper says whether an event the router is about to deliver changes
// nothing its handler draws, or keeps for anything but a later frame. The
// position is the handler's own (local). The window calls it between frames,
// on the goroutine that queues its events, while the program waits for the
// next one: it must not block.
type MoveKeeper interface {
	KeepMove(e pointer.Event) bool
}

// KeepMoves has k answer for tag's moves until the next frame. Call it in
// every frame, as Event is.
func (s Source) KeepMoves(tag event.Tag, k MoveKeeper) {
	if !s.Enabled() {
		return
	}
	s.r.stateFor(tag).nextKeep = k
	if p := s.r.part; p != nil { // Clack patch 72
		p.keeps = append(p.keeps, partKeep{tag, k})
	}
}

// keepsMove reports whether pointer event e, which made evts and left the
// cursor at after, can wait for the next frame: a mouse's move with no
// button down that every one of its handlers keeps.
func (q *Router) keepsMove(e pointer.Event, evts []taggedEvent, before, after pointer.Cursor) bool {
	if e.Kind != pointer.Move || e.Source != pointer.Mouse || e.Buttons != 0 || len(evts) == 0 ||
		before != after || q.deferring || q.keyLog.replay {
		return false
	}
	for _, ev := range evts {
		pe, ok := ev.event.(pointer.Event)
		if !ok {
			return false
		}
		h, ok := q.handlers[ev.tag]
		if !ok || h.keep == nil || !h.keep.KeepMove(pe) {
			return false
		}
	}
	return true
}

// keepMove queues the kept move e in place of the one waiting last, if any:
// e says all that one did. What else that one made (a Leave its handler
// kept) stays, ahead of e's events, unless its handler hears of e too.
func (q *Router) keepMove(e pointer.Event, state inputState, evts []taggedEvent) {
	n := len(q.changes)
	if n == 0 || !q.changes[n-1].kept {
		q.changeState(e, state, evts)
		q.changes[len(q.changes)-1].kept = true
		return
	}
	last := &q.changes[n-1]
	old := last.events[:0]
	for _, ev := range last.events {
		pe, ok := ev.event.(pointer.Event)
		again := slices.ContainsFunc(evts, func(n taggedEvent) bool { return n.tag == ev.tag })
		if !ok || pe.Kind != pointer.Move && !again {
			old = append(old, ev)
		}
	}
	last.events = append(old, evts...)
	last.state, last.event = state, e
	if n > 1 {
		last.replay = slices.DeleteFunc(last.replay, func(it replayItem) bool {
			pe, ok := it.event.(pointer.Event)
			return ok && pe.Kind == pointer.Move
		})
		last.replay = append(last.replay, q.replayItemFor(e))
	}
}

// onlyKept reports whether all that is pending is kept moves.
func (q *Router) onlyKept() bool {
	for i := range q.changes {
		if c := &q.changes[i]; !c.kept && (i > 0 || len(c.events) > 0) {
			return false
		}
	}
	return true
}
