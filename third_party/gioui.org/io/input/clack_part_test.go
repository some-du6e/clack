// SPDX-License-Identifier: Unlicense OR MIT

package input

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/op"
	"gioui.org/op/clip"
)

// partPane is a pane of a window: a tag over r, laid out into ops of its own,
// or shown again from them (Clack patch 72).
type partPane struct {
	tag  *int
	r    image.Rectangle
	ops  op.Ops
	part Part
	laid int
	got  []pointer.Kind
	at   time.Time // the later frame its layout asks for
}

func (p *partPane) draw(r *Router, frame *op.Ops, now time.Time) (again bool) {
	s := r.Source()
	if p.laid > 0 && s.OnlyHover() && s.PartAgain(&p.part, now) {
		p.ops.Whole().Add(frame)
		return true
	}
	p.laid++
	p.ops.Reset()
	s.BeginPart(&p.part)
	for {
		e, ok := s.Event(key.FocusFilter{Target: p.tag}, key.Filter{Focus: p.tag, Name: "A"},
			pointer.Filter{Target: p.tag, Kinds: pointer.Move | pointer.Enter | pointer.Leave | pointer.Press})
		if !ok {
			break
		}
		if pe, ok := e.(pointer.Event); ok {
			p.got = append(p.got, pe.Kind)
		}
	}
	if !p.at.IsZero() {
		s.Execute(op.InvalidateCmd{At: p.at})
	}
	cl := clip.Rect(p.r).Push(&p.ops)
	event.Op(&p.ops, p.tag)
	cl.Pop()
	s.EndPart(&p.part)
	p.ops.Whole().Add(frame)
	return false
}

// A pane the pointer isn't in shows its last ops again while the mouse
// crosses another, and everything about it carries on: its focus, the next
// press, key and move over it, and the later frame it waits for.
func TestClackPartAgain(t *testing.T) {
	var r Router
	var ops op.Ops
	now := time.Unix(1000, 0)
	a := &partPane{tag: new(int), r: image.Rect(0, 0, 50, 50)}
	b := &partPane{tag: new(int), r: image.Rect(50, 0, 100, 50)}
	frame := func() (aAgain, bAgain bool) {
		ops.Reset()
		aAgain = a.draw(&r, &ops, now)
		bAgain = b.draw(&r, &ops, now)
		r.Frame(&ops)
		now = now.Add(16 * time.Millisecond)
		return aAgain, bAgain
	}
	move := func(x float32) {
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(x, 10)})
	}
	frame()
	frame()
	r.Source().Execute(key.FocusCmd{Tag: a.tag})
	frame()
	move(60)
	frame()
	frame() // both settled: nothing was handed out in this layout
	a.got, b.got = nil, nil

	laid := a.laid
	for x := float32(61); x < 70; x++ { // the mouse crossing b
		move(x)
		aAgain, bAgain := frame()
		if !aAgain || bAgain {
			t.Fatalf("a move over b: a shown again %v, b %v; want a only", aAgain, bAgain)
		}
	}
	if a.laid != laid || len(b.got) != 9 {
		t.Errorf("a was laid out %d times more, b heard %d of 9 moves", a.laid-laid, len(b.got))
	}
	if !r.Source().Focused(a.tag) {
		t.Error("a lost the focus while it was shown again")
	}

	// the pointer enters a: it is laid out and hears it
	move(20)
	if aAgain, _ := frame(); aAgain || len(a.got) == 0 || a.got[0] != pointer.Enter {
		t.Errorf("the pointer entered a: shown again %v, heard %v", aAgain, a.got)
	}
	// it heard an event in that layout, so it is laid out once more
	if aAgain, _ := frame(); aAgain {
		t.Error("a was shown again as laid out while it still read an event")
	}
	if aAgain, _ := frame(); !aAgain {
		t.Error("a settled and was laid out again")
	}

	// a scroll over b, which takes it, leaves a as it was; one a takes
	// doesn't
	scroll := func(x float32, tag *int) (again bool) {
		rng := pointer.ScrollRange{Min: -100, Max: 100}
		f := pointer.Filter{Target: tag, Kinds: pointer.Scroll, ScrollY: rng}
		r.Source().Event(f) // tag's handler, in the next frame's filters
		frame()
		r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(x, 10), Scroll: f32.Pt(0, 5)})
		if !r.Source().OnlyHover() {
			t.Error("a scroll waits and OnlyHover says it's more than the mouse")
		}
		again = r.Source().OnlyHover() && r.Source().PartAgain(&a.part, now)
		for {
			if _, ok := r.Source().Event(f); !ok {
				break
			}
		}
		frame()
		frame()
		return again
	}
	if !scroll(60, b.tag) {
		t.Error("a was laid out for a scroll over b")
	}

	// a key for a's focus and a press on it aren't the mouse passing
	r.Queue(key.Event{Name: "A", State: key.Press})
	if r.Source().OnlyHover() {
		t.Error("a key press waits and OnlyHover says it's the mouse passing")
	}
	if aAgain, _ := frame(); aAgain {
		t.Error("a was shown again with a key waiting for it")
	}
	frame()
	a.got = nil
	r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(20, 10)})
	if aAgain, _ := frame(); aAgain || len(a.got) == 0 {
		t.Errorf("a press on a after it was shown again: shown again %v, heard %v", aAgain, a.got)
	}
	r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(20, 10)})
	frame()
	frame()

	// the later frame a waits for is still asked for, and laid out
	a.at = now.Add(time.Second)
	a.part.acted = true // laid out once more, to ask
	frame()
	r.WakeupTime()
	laid = a.laid
	move(60)
	frame()
	if a.laid != laid {
		// entering b from a hands a its Leave: settle again
		frame()
		laid = a.laid
	}
	move(61)
	if aAgain, _ := frame(); !aAgain {
		t.Fatal("a waits for a later frame and was laid out before it")
	}
	if at, ok := r.WakeupTime(); !ok || !at.Equal(a.at) {
		t.Errorf("after a frame that showed a again the window wakes at %v (%v), want the time a asked for", at, ok)
	}
	now = a.at
	move(62)
	if aAgain, _ := frame(); aAgain {
		t.Error("a was shown again at the time it waited for")
	}
}
