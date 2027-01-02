// SPDX-License-Identifier: Unlicense OR MIT

package input

import (
	"time"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/op"
)

// Clack patch 72 (CLACK_PATCHES.md §72): a part of a frame drawn again from
// its last ops. Patch 35 does it for a whole frame. A mouse crossing one
// list changes that list alone, and the program can show every other part
// as it was if the router carries on for that part's handlers as though they
// had been laid out: with the filters they asked for, the moves they keep,
// the areas they follow and the later frame they wait for.

// Part is what a part of a frame asked of the router while it was laid out.
type Part struct {
	filters []taggedFilter
	keys    keyFilter
	keeps   []partKeep
	follow  []partFollow
	wake    bool
	wakeAt  time.Time
	// acted: it was handed an event, or ran a command that changes the
	// input state: what it drew may be behind what it knows
	acted bool
	outer *Part
}

// partFollow is an area the part was placed by, and where it was told it is.
type partFollow struct {
	tag event.Tag
	followedArea
}

type partKeep struct {
	tag event.Tag
	k   MoveKeeper
}

// BeginPart records into p what is asked of s until EndPart. Parts nest.
func (s Source) BeginPart(p *Part) {
	clear(p.filters)
	clear(p.keeps)
	clear(p.follow)
	*p = Part{filters: p.filters[:0], keys: p.keys[:0], keeps: p.keeps[:0], follow: p.follow[:0]}
	if !s.Enabled() {
		p.acted = true // nothing it asks is heard: never drawn again
		return
	}
	p.outer, s.r.part = s.r.part, p
}

// EndPart ends the part BeginPart began.
func (s Source) EndPart(p *Part) {
	if !s.Enabled() || s.r.part != p {
		return
	}
	s.r.part, p.outer = p.outer, nil
	if o := s.r.part; o != nil {
		o.add(p)
	}
}

func (p *Part) add(in *Part) {
	p.filters = append(p.filters, in.filters...)
	p.keys = append(p.keys, in.keys...)
	p.keeps = append(p.keeps, in.keeps...)
	p.follow = append(p.follow, in.follow...)
	if in.wake {
		p.asked(in.wakeAt)
	}
	p.acted = p.acted || in.acted
}

func (p *Part) asked(at time.Time) {
	if !p.wake || at.Before(p.wakeAt) {
		p.wake, p.wakeAt = true, at
	}
}

// partActed notes that the part being laid out was handed an event, or
// changed the input state.
func (q *Router) partActed() {
	if q.part != nil {
		q.part.acted = true
	}
}

// OnlyHover reports whether all that waits to be read is the mouse moving or
// scrolling with no button down: moves, the areas entered and left by them,
// and scrolls. Each goes to handlers of its own, and PartAgain refuses a part
// one waits in.
func (s Source) OnlyHover() bool {
	if !s.Enabled() || s.hoverOnly || s.r.deferring || len(s.r.commands) > 0 || len(s.r.keyLog.presses) > 0 {
		return false
	}
	for i := range s.r.changes {
		for _, ev := range s.r.changes[i].events {
			e, ok := ev.event.(pointer.Event)
			if !ok || e.Source != pointer.Mouse || e.Buttons != 0 || e.Kind&^(pointer.Move|pointer.Enter|pointer.Leave|pointer.Scroll) != 0 {
				return false
			}
		}
	}
	return true
}

// wakeUp is the earliest frame the InvalidateCmds of a layout asked for.
type wakeUp struct {
	asked bool
	at    time.Time
}

func (w *wakeUp) ask(at time.Time) {
	if !w.asked || at.Before(w.at) {
		w.asked, w.at = true, at
	}
}

// WakeDue reports whether the last frame's layout, or an area it followed,
// asked for a frame by now: something may be moving.
func (s Source) WakeDue(now time.Time) bool {
	return s.r == nil || s.r.woke.asked && !s.r.woke.at.After(now)
}

// PartAgain says the part p recorded shows its last ops again in the frame
// in progress, at now, in place of being laid out: its handlers are asked
// for as they were. It reports false, and does nothing, when the part has to
// be laid out: an event waits for one of its handlers, it was handed one in
// the layout p recorded, or the time it waited for has come. The program
// answers for everything else the part draws from.
func (s Source) PartAgain(p *Part, now time.Time) bool {
	if !s.Enabled() || p.acted || p.wake && !p.wakeAt.After(now) {
		return false
	}
	q := s.r
	for i := range q.changes {
		c := &q.changes[i]
		for _, ev := range c.events {
			if ke, ok := ev.event.(key.Event); ok {
				if p.keys.Matches(c.state.keyState.focus, ke, false) {
					return false
				}
				continue
			}
			for j := range p.filters {
				if p.filters[j].tag == ev.tag {
					return false
				}
			}
		}
	}
	for i := range p.follow {
		f := &p.follow[i]
		if full, _, ok := q.AreaBounds(f.tag); ok != f.ok || ok && full != f.full {
			return false // it was placed by where that area no longer is
		}
	}
	for i := range p.filters {
		f := &p.filters[i]
		h := q.stateFor(f.tag)
		h.filter.Merge(f.filter)
		h.nextFilter.Merge(f.filter)
		// it has heard all there was for it: what a command sends it now
		// waits for the next frame
		h.processedFilter.Merge(f.filter)
	}
	q.key.filter = append(q.key.filter, p.keys...)
	q.key.nextFilter = append(q.key.nextFilter, p.keys...)
	for _, k := range p.keeps {
		q.stateFor(k.tag).nextKeep = k.k
	}
	part := q.part
	q.part = nil // o.add below has them
	for _, f := range p.follow {
		q.FollowAreaBy(f.tag, f.by)
	}
	q.part = part
	if p.wake {
		q.executeCommand(op.InvalidateCmd{At: p.wakeAt})
	}
	if o := q.part; o != nil {
		o.add(p)
	}
	return true
}
