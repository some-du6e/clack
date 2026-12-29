// SPDX-License-Identifier: Unlicense OR MIT

package input

import (
	"fmt"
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

// keepsMove reports whether pointer event e, which made evts, can wait for
// the next frame: a mouse's move with no button down that every one of its
// handlers keeps. The cursor it leaves needs no frame (Cursor).
// ProbeRefused hears why a move asked for a frame (probe).
var ProbeRefused func(why string)

func (q *Router) probeRefused(e pointer.Event, evts []taggedEvent) {
	if ProbeRefused == nil || e.Kind != pointer.Move || len(evts) == 0 {
		return
	}
	for _, ev := range evts {
		if pe, ok := ev.event.(pointer.Event); ok {
			if h, ok := q.handlers[ev.tag]; !ok || h.keep == nil {
				ProbeRefused(fmt.Sprintf("%T %v (never says)", ev.tag, pe.Kind))
			} else if !h.keep.KeepMove(pe) {
				ProbeRefused(fmt.Sprintf("%T %v", h.keep, pe.Kind))
			}
		}
	}
}

func (q *Router) keepsMove(e pointer.Event, evts []taggedEvent) bool {
	if e.Kind != pointer.Move || e.Source != pointer.Mouse || e.Buttons != 0 || len(evts) == 0 ||
		q.deferring || q.keyLog.replay {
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
// e says all that one did. What else that one made (an Enter or a Leave its
// handler kept) stays, ahead of e's events, unless e takes it back: its
// handler hears an Enter or a Leave of e, or was entered and isn't any more
// (one that asks for no Leave).
func (q *Router) keepMove(e pointer.Event, state inputState, evts []taggedEvent) {
	n := len(q.changes)
	if n == 0 || !q.changes[n-1].kept {
		q.changeState(e, state, evts)
		q.changes[len(q.changes)-1].kept = true
		return
	}
	last := &q.changes[n-1]
	last.events = append(stillTrue(last.events, state.pointerState, evts), evts...)
	last.state, last.event = state, e
	if n > 1 {
		last.replay = slices.DeleteFunc(last.replay, func(it replayItem) bool {
			pe, ok := it.event.(pointer.Event)
			return ok && pe.Kind == pointer.Move
		})
		last.replay = append(last.replay, q.replayItemFor(e))
	}
}

// stillTrue is what is left of old, the events of a kept move, once a newer
// move made evts and left the pointers at state.
func stillTrue(old []taggedEvent, state pointerState, evts []taggedEvent) []taggedEvent {
	return slices.DeleteFunc(old, func(ev taggedEvent) bool {
		pe, ok := ev.event.(pointer.Event)
		if !ok {
			return false
		}
		return pe.Kind == pointer.Move || pe.Kind == pointer.Enter && !state.entered(ev.tag) ||
			slices.ContainsFunc(evts, func(n taggedEvent) bool {
				ne, ok := n.event.(pointer.Event)
				return ok && n.tag == ev.tag && ne.Kind != pointer.Move
			})
	})
}

// overtakeKept takes out of the kept move waiting last what move e, which
// asks for a frame, says anew. That frame hears both: a handler the pointer
// has left since would take the old position for the new one's (what learns
// where it is in the window pairs its own with the window's).
func (q *Router) overtakeKept(e pointer.Event, state inputState, evts []taggedEvent) {
	n := len(q.changes)
	if e.Kind != pointer.Move || len(evts) == 0 || n == 0 || !q.changes[n-1].kept {
		return
	}
	last := &q.changes[n-1]
	last.events = stillTrue(last.events, state.pointerState, evts)
}

// entered reports whether a pointer is in tag's area.
func (s pointerState) entered(tag event.Tag) bool {
	for i := range s.pointers {
		if slices.Contains(s.pointers[i].entered, tag) {
			return true
		}
	}
	return false
}

// keptCursor is the cursor where the pointer is by the moves that wait for
// a frame nobody asked for: the window shows it at once.
func (q *Router) keptCursor() pointer.Cursor {
	c := q.state().cursor
	for i := 1; i < len(q.changes) && q.changes[i].kept; i++ {
		c = q.changes[i].state.cursor
	}
	return c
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
