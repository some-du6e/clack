package theme_test

import (
	"image"
	"image/color"
	"math"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// BorderRRect under a clip at its own bounds (a Clickable's area) is as
// wide along the sides as round a corner. A stroke centred on the edge
// lost half its width along the sides only.
func TestBorderRRectEven(t *testing.T) {
	const w, h, rad = 80, 60, 12
	ops := new(op.Ops)
	gtx := layout.Context{Ops: ops}
	paint.Fill(ops, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff})
	r := image.Rect(0, 0, w, h)
	area := clip.Rect(r).Push(ops)
	theme.BorderRRect(gtx, clip.RRect{Rect: r, NW: rad, NE: rad}, 2, color.NRGBA{A: 0xff})
	area.Pop()
	img := pixeltest.Render(t, w, h, ops)
	want := func(what string, x, y int, ink bool) {
		if c := img.RGBAAt(x, y); (c.R < 0x40) != ink || (!ink && c.R < 0xc0) {
			t.Errorf("%s (%d,%d): %v, want ink %v", what, x, y, c, ink)
		}
	}
	for d := 0; d < 3; d++ {
		want("top", w/2, d, d < 2)
		want("bottom", w/2, h-1-d, d < 2)
		want("left", d, h/2, d < 2)
		want("right", w-1-d, h/2, d < 2)
		want("square corner", d, h-1-d, d < 2)
	}
	diag := func(dist float64) int { return int(rad - dist*math.Sqrt2/2) }
	want("round corner", diag(rad-1), diag(rad-1), true)
	want("inside the round corner", diag(rad-4), diag(rad-4), false)
	want("outside the round corner", 0, 0, false)
}
