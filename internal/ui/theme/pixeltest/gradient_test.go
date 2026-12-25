package pixeltest

import (
	"image"
	"image/color"
	"math"
	"testing"

	"gioui.org/f32"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
)

// A linear gradient scales, moves and turns with what it's painted on
// (Gio patch 69): Gio moved its stops by the transform's whole-pixel
// offset only, so under a 2x scale it had ended halfway.
func TestGradientFollowsTransform(t *testing.T) {
	black, white := color.NRGBA{A: 0xff}, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	linear := func(p f32.Point, img *image.RGBA) float64 {
		s := float64(img.RGBAAt(int(p.X), int(p.Y)).G) / 255
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	id := f32.AffineId()
	for name, tr := range map[string]f32.Affine2D{
		"none":       id,
		"offset":     id.Offset(f32.Pt(20, 10)),
		"fractional": id.Offset(f32.Pt(20.5, 10.25)),
		"scale":      id.Scale(f32.Point{}, f32.Pt(2, 2)),
		"shrink":     id.Scale(f32.Point{}, f32.Pt(0.5, 0.5)).Offset(f32.Pt(30, 30)),
		"uneven":     id.Scale(f32.Point{}, f32.Pt(1.5, 2.5)).Offset(f32.Pt(7, 3)),
		"turned":     id.Rotate(f32.Pt(32, 32), math.Pi/2).Offset(f32.Pt(20, 20)),
	} {
		t.Run(name, func(t *testing.T) {
			var ops op.Ops
			paint.Fill(&ops, color.NRGBA{B: 0xff, A: 0xff})
			st := op.Affine(tr).Push(&ops)
			cl := clip.Rect(image.Rect(0, 0, 64, 64)).Push(&ops)
			paint.LinearGradientOp{Stop1: f32.Pt(0, 16), Color1: black, Stop2: f32.Pt(0, 48), Color2: white}.Add(&ops)
			paint.PaintOp{}.Add(&ops)
			cl.Pop()
			st.Pop()
			img := Render(t, 180, 180, &ops)
			for _, c := range []struct{ y, want float32 }{{8, 0}, {24, 0.25}, {32, 0.5}, {40, 0.75}, {56, 1}} {
				// within the pixel or so a point rounds by, at half size
				if got := linear(tr.Transform(f32.Pt(32, c.y)), img); math.Abs(got-float64(c.want)) > 0.07 {
					t.Errorf("at y %v: %.3f of the way, want %.2f", c.y, got, c.want)
				}
			}
		})
	}
}
