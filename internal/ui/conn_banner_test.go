package ui

import (
	"image"
	"image/color"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// The banner's text sits in the middle of its pill, level with the button's:
// it drew against the top edge.
func TestConnBannerTextCentred(t *testing.T) {
	a := &App{th: theme.New(true)}
	for _, scale := range []float32{1, 1.5, 2} {
		sz := image.Pt(int(600*scale), int(80*scale))
		ops := new(op.Ops)
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}, Constraints: layout.Exact(sz)}
		bg := color.NRGBA{R: 0x9a, G: 0x55, A: 0xff}
		// capitals and no descenders, so the ink's middle is the text's
		a.drawConnBanner(gtx, image.Rectangle{Max: sz}, "HHHHHHHHHHHHHHHHHHHH", "HHH", bg, bg)
		img := pixeltest.Render(t, sz.X, sz.Y, ops)
		fill := color.RGBA{R: 0x9a, G: 0x55, A: 0xff}
		var pill image.Rectangle
		for y := range sz.Y {
			for x := range sz.X {
				if colorDist(img.RGBAAt(x, y), fill) < 4 {
					pill = pill.Union(image.Rect(x, y, x+1, y+1))
				}
			}
		}
		if pill.Empty() {
			t.Fatalf("%gx: no pill drawn", scale)
		}
		pad := int(14 * scale)
		top, bottom, ok := inkRowsIn(img, pill.Min.X+pad, pill.Min.X+pill.Dx()/2, pill, fill, 90)
		if !ok {
			t.Fatalf("%gx: no text drawn", scale)
		}
		above, below := top-pill.Min.Y, pill.Max.Y-1-bottom
		if d := above - below; d < -int(2*scale) || d > int(2*scale) {
			t.Errorf("%gx: %dpx above the text, %dpx below it", scale, above, below)
		}
	}
}
