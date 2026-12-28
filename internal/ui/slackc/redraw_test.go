package slackc

import (
	"image"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/op"
)

// Which frames a plugin's tree asks for. Every one lays the whole window
// out, so a tree asks only where the next frame would look different.

// redrawEnv draws one tree at an offset, as a list draws a patched row.
type redrawEnv struct {
	t     *testing.T
	v     *View
	nodes []*Node
	r     input.Router
	now   time.Time
	at    image.Point
}

func newRedrawEnv(t *testing.T, tree string) *redrawEnv {
	t.Helper()
	e := &redrawEnv{t: t, v: NewView(9100), nodes: mustTree(t, tree), now: time.Unix(5000, 0)}
	t.Cleanup(e.v.Close)
	return e
}

// frame draws the window once, 16 ms on, and says whether that asked for
// another frame, and when (zero: at once).
func (e *redrawEnv) frame() (at time.Time, asked bool) {
	LockFrame()
	defer UnlockFrame()
	e.now = e.now.Add(16 * time.Millisecond)
	gtx := testGtx(400, 400)
	gtx.Now, gtx.Source = e.now, e.r.Source()
	Frame(gtx)
	off := op.Offset(e.at).Push(gtx.Ops)
	e.v.Layout(gtx, e.nodes, "", nil, nil)
	off.Pop()
	e.r.Frame(gtx.Ops)
	return e.r.WakeupTime()
}

// settle draws until no frame is asked for at once.
func (e *redrawEnv) settle() {
	e.t.Helper()
	for i := 0; i < 10; i++ {
		if at, asked := e.frame(); !asked || at.After(e.now) {
			return
		}
	}
	e.t.Fatal("the tree asks for a frame after every frame")
}

// rectsBridge keeps the last rect JS was told for each node.
type rectsBridge struct {
	recBridge
	rects map[int64][4]float32
}

func (b *rectsBridge) SetRects(m map[int64][4]float32) {
	for k, r := range m {
		b.rects[k] = r
	}
}

// A list that scrolls moves a patched row in every frame. Those frames ask
// for no other of their own, and once the row stops JS is told where it is.
func TestScrolledTreeAsksForNoFrameOfItsOwn(t *testing.T) {
	b := &rectsBridge{rects: map[int64][4]float32{}}
	SetBridge(b)
	t.Cleanup(func() { SetBridge(nil) })
	e := newRedrawEnv(t, `[{"t":"div","k":1,"p":{"style":{"height":"100px"}}}]`)
	e.settle()
	for i := 1; i <= 8; i++ {
		e.at.Y = i * 10
		at, asked := e.frame()
		if asked && !at.After(e.now) {
			t.Fatalf("scrolled frame %d asked for another at once", i)
		}
		if !asked {
			t.Fatalf("scrolled frame %d asked for no frame to tell JS where the row went", i)
		}
	}
	// at rest: the frame it asked for sees where it is, the next one tells JS
	for i := 0; i < 3; i++ {
		e.frame()
	}
	if at, asked := e.frame(); asked {
		t.Errorf("at rest it still asks for a frame at %v", at)
	}
	if r := b.rects[1]; r[1] != 80 {
		t.Errorf("JS has the row at y %v, want 80", r[1])
	}
}
