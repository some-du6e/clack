// SPDX-License-Identifier: Unlicense OR MIT

package input

import (
	"image"
	"slices"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/op"
	"gioui.org/op/clip"
)

type keepFunc func(e pointer.Event) bool

func (f keepFunc) KeepMove(e pointer.Event) bool { return f(e) }

// Clack patch 70: a mouse move every handler under it keeps asks for no
// frame and reaches them with the next one, the newest standing for those
// before it; any other event, or one handler that doesn't keep it, asks for
// a frame as ever.
func TestClackKeepMoves(t *testing.T) {
	var r Router
	all, left := new(int), new(int) // the window, and its left half over it
	keepAll, keepLeft := true, true
	const kinds = pointer.Move | pointer.Enter | pointer.Leave | pointer.Press | pointer.Release | pointer.Drag | pointer.Cancel
	read := func(tag event.Tag) (evs []pointer.Event) {
		for {
			e, ok := r.Source().Event(pointer.Filter{Target: tag, Kinds: kinds})
			if !ok {
				return evs
			}
			evs = append(evs, e.(pointer.Event))
		}
	}
	frame := func() (a, l []pointer.Event) {
		r.Source().KeepMoves(all, keepFunc(func(e pointer.Event) bool { return keepAll && e.Kind == pointer.Move }))
		r.Source().KeepMoves(left, keepFunc(func(e pointer.Event) bool { return keepLeft && e.Kind == pointer.Move }))
		a, l = read(all), read(left)
		var ops op.Ops
		c := clip.Rect(image.Rect(0, 0, 100, 100)).Push(&ops)
		event.Op(&ops, all)
		c.Pop()
		p := pointer.PassOp{}.Push(&ops)
		c = clip.Rect(image.Rect(0, 0, 50, 100)).Push(&ops)
		event.Op(&ops, left)
		c.Pop()
		p.Pop()
		r.Frame(&ops)
		return a, l
	}
	move := func(x float32) bool {
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(x, 10)})
		_, asked := r.WakeupTime()
		return asked
	}
	settle := func() {
		for i := 0; i < 3; i++ {
			frame()
		}
		r.WakeupTime()
	}
	settle()
	if !move(10) {
		t.Fatal("entering asked for no frame")
	}
	settle()

	// moves inside: none asks, and the next frame has the newest, once
	for _, x := range []float32{11, 12, 13} {
		if move(x) {
			t.Errorf("a kept move to %v asked for a frame", x)
		}
	}
	a, l := frame()
	if len(a) != 1 || len(l) != 1 || a[0].Kind != pointer.Move || a[0].Position.X != 13 || l[0].Position.X != 13 {
		t.Errorf("the next frame read %v and %v, want the move to 13 once each", a, l)
	}
	if a, l = frame(); len(a)+len(l) != 0 {
		t.Errorf("the frame after read %v and %v again", a, l)
	}

	// one handler that doesn't keep it: a frame, with the move for both
	keepLeft = false
	if !move(14) {
		t.Error("a move one handler doesn't keep asked for no frame")
	}
	if a, l = frame(); len(a) != 1 || len(l) != 1 {
		t.Errorf("that frame read %v and %v", a, l)
	}
	keepLeft = true
	settle()

	// leaving an area: its Leave asks, and a kept move before it isn't lost
	move(15)
	if !move(60) {
		t.Error("leaving an area asked for no frame")
	}
	a, l = frame()
	if n := len(a); n == 0 || a[n-1].Position.X != 60 {
		t.Errorf("the window read %v, want the move to 60 last", a)
	}
	if n := len(l); n == 0 || l[n-1].Kind != pointer.Leave {
		t.Errorf("the left half read %v, want a Leave last", l)
	}
	settle()

	// a press after a kept move: asked for, in order
	move(61)
	r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(61, 10)})
	if _, asked := r.WakeupTime(); !asked {
		t.Error("a press after a kept move asked for no frame")
	}
	if a, _ = frame(); len(a) != 2 || a[0].Kind != pointer.Move || a[1].Kind != pointer.Press {
		t.Errorf("read %v, want the move, then the press", a)
	}
	// with the button down it is a drag, never kept
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(62, 10)})
	if _, asked := r.WakeupTime(); !asked {
		t.Error("a drag asked for no frame")
	}
	frame()
	r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(62, 10)})
	settle()

	// a replayed frame reads nothing: the move waits for the next
	move(63)
	r.Source().Replay()
	var ops op.Ops
	c := clip.Rect(image.Rect(0, 0, 100, 100)).Push(&ops)
	event.Op(&ops, all)
	c.Pop()
	r.Frame(&ops)
	if _, asked := r.WakeupTime(); asked {
		t.Error("a move that waits through a replayed frame asked for one")
	}
	if a, _ = frame(); len(a) == 0 || a[len(a)-1].Position.X != 63 {
		t.Errorf("after a replayed frame read %v, want the move to 63", a)
	}

	// Enters and Leaves can be kept as well: the next frame has the newest
	// move and the Enter still true, not one taken back since
	settle()
	keepMore := true
	crossing := func() (l []pointer.Event) {
		r.Source().KeepMoves(all, keepFunc(func(e pointer.Event) bool { return true }))
		r.Source().KeepMoves(left, keepFunc(func(e pointer.Event) bool { return keepMore || e.Kind == pointer.Move }))
		read(all)
		l = read(left)
		var ops op.Ops
		c := clip.Rect(image.Rect(0, 0, 100, 100)).Push(&ops)
		event.Op(&ops, all)
		c.Pop()
		p := pointer.PassOp{}.Push(&ops)
		c = clip.Rect(image.Rect(0, 0, 50, 100)).Push(&ops)
		pointer.CursorPointer.Add(&ops)
		event.Op(&ops, left)
		c.Pop()
		p.Pop()
		r.Frame(&ops)
		return l
	}
	kindsOf := func(evs []pointer.Event) (ks []pointer.Kind) {
		for _, e := range evs {
			ks = append(ks, e.Kind)
		}
		return ks
	}
	cross := func(xs ...float32) []pointer.Kind {
		t.Helper()
		for _, x := range xs {
			if move(x) {
				t.Errorf("a kept move to %v asked for a frame", x)
			}
			want := pointer.CursorDefault
			if x < 50 {
				want = pointer.CursorPointer
			}
			if got := r.Cursor(); got != want {
				t.Errorf("at %v before any frame the cursor is %v, want %v", x, got, want)
			}
		}
		return kindsOf(crossing())
	}
	move(70)
	for i := 0; i < 3; i++ {
		crossing()
	}
	r.WakeupTime()
	if got, want := cross(40, 41), []pointer.Kind{pointer.Enter, pointer.Move}; !slices.Equal(got, want) {
		t.Errorf("in: read %v, want %v", got, want)
	}
	if got, want := cross(60, 61), []pointer.Kind{pointer.Leave}; !slices.Equal(got, want) {
		t.Errorf("out: read %v, want %v", got, want)
	}
	if got := cross(40, 60); slices.Contains(got, pointer.Enter) || slices.Contains(got, pointer.Move) {
		t.Errorf("in and out again: read %v, want nothing that says it is in", got)
	}
	cross(40)
	if got := cross(60, 42); slices.Contains(got, pointer.Leave) || got[len(got)-1] != pointer.Move {
		t.Errorf("out and in again: read %v, want nothing that says it left, the move last", got)
	}
	keepMore = false
	crossing()
	r.WakeupTime()
	if !move(60) {
		t.Error("a Leave its handler doesn't keep asked for no frame")
	}
	if got, want := kindsOf(crossing()), []pointer.Kind{pointer.Leave}; !slices.Equal(got, want) {
		t.Errorf("left: read %v, want %v", got, want)
	}
	// a kept move, then one that asks and is elsewhere: the area the pointer
	// has left hears no older position
	keepMore = true
	crossing()
	r.WakeupTime()
	move(40)
	keepMore = false
	crossing()
	r.WakeupTime()
	if move(43) {
		t.Error("a move inside asked for a frame")
	}
	if !move(61) {
		t.Error("a Leave after a kept move asked for no frame")
	}
	if got, want := kindsOf(crossing()), []pointer.Kind{pointer.Leave}; !slices.Equal(got, want) {
		t.Errorf("a move waiting inside, then one outside: read %v, want %v", got, want)
	}

	// a handler that says nothing in a frame gets a frame for every move
	settle()
	read(all)
	read(left)
	ops.Reset()
	c = clip.Rect(image.Rect(0, 0, 100, 100)).Push(&ops)
	event.Op(&ops, all)
	c.Pop()
	r.Frame(&ops)
	r.WakeupTime()
	if !move(64) {
		t.Error("a handler that stopped answering for its moves got no frame")
	}
}
