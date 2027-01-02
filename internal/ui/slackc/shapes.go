package slackc

import (
	"image"
	"image/color"
	"math"
	"sync"

	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
)

// Rounded boxes, kept between frames.
//
// Gio's GPU knows a path by the op that recorded it, and builds and uploads
// the vertices of one it hasn't seen. Recorded into the frame's own ops, a
// plugin box's outline was a new path in every frame: a message with 60
// reactions under WhoReacted, four round avatars in each pill, built some 370
// paths a frame while it scrolled by, where the rows around it built 60. Each
// distinct shape is recorded once here, at the origin, and drawn at its place.

// shape is a rounded rect, or the ring between two (ring; inner may be empty).
type shape struct {
	outer, inner rectF
	orad, irad   [4]float32
	ring         bool
}

type shapeEntry struct {
	spec clip.PathSpec
	ops  *op.Ops // owns the recording
}

// maxShapes bounds the kept shapes; past it they start over.
const maxShapes = 4096

var shapes struct {
	mu sync.Mutex
	m  map[shape]shapeEntry
}

// at is s with its whole-pixel place taken out, and that place. A fraction
// of a pixel stays in the shape: it is drawn differently.
func (s shape) at() (shape, image.Point) {
	x, y := math.Floor(float64(s.outer.x0)), math.Floor(float64(s.outer.y0))
	if math.IsNaN(x+y) || math.Abs(x) > 1e6 || math.Abs(y) > 1e6 {
		return s, image.Point{}
	}
	dx, dy := float32(x), float32(y)
	s.outer = rectF{s.outer.x0 - dx, s.outer.y0 - dy, s.outer.x1 - dx, s.outer.y1 - dy}
	if s.ring {
		s.inner = rectF{s.inner.x0 - dx, s.inner.y0 - dy, s.inner.x1 - dx, s.inner.y1 - dy}
	}
	return s, image.Pt(int(x), int(y))
}

// path is s's outline, the same PathSpec every time.
func (s shape) path() clip.PathSpec {
	shapes.mu.Lock()
	defer shapes.mu.Unlock()
	if e, ok := shapes.m[s]; ok {
		return e.spec
	}
	if shapes.m == nil || len(shapes.m) >= maxShapes {
		shapes.m = make(map[shape]shapeEntry, 256)
	}
	ops := new(op.Ops)
	var spec clip.PathSpec
	if s.ring {
		spec = ringPath(ops, s.outer, s.orad, s.inner, s.irad)
	} else {
		spec = rrectPath(ops, s.outer, s.orad, false)
	}
	shapes.m[s] = shapeEntry{spec: spec, ops: ops}
	return spec
}

func rounded(r rectF, rad [4]float32) shape { return shape{outer: r, orad: rad} }

func ringOf(outer rectF, orad [4]float32, inner rectF, irad [4]float32) shape {
	return shape{outer: outer, orad: orad, inner: inner, irad: irad, ring: true}
}

// fill paints s in c.
func (s shape) fill(ops *op.Ops, c color.NRGBA) {
	s, pt := s.at()
	t := op.Offset(pt).Push(ops)
	paint.FillShape(ops, c, clip.Outline{Path: s.path()}.Op())
	t.Pop()
}

// clip clips what follows to s until the stack is popped. The transform is
// left as it was.
func (s shape) clip(ops *op.Ops) clip.Stack {
	s, pt := s.at()
	t := op.Offset(pt).Push(ops)
	cs := clip.Outline{Path: s.path()}.Op().Push(ops)
	t.Pop()
	return cs
}
