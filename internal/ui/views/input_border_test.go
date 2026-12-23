package views

import (
	"image"
	"image/color"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Channel Details' "Find people" box and the select beside it are bordered
// in otl-pry (#797c81 dark, #7c7a7f light), not the tertiary text color
// (#9a9b9e in dark), which glared.
func TestInputBordersUseOutlineColor(t *testing.T) {
	const w, h, m = 200, 36, 8
	for _, dark := range []bool{false, true} {
		want := color.NRGBA{R: 0x7c, G: 0x7a, B: 0x7f, A: 0xff}
		if dark {
			want = color.NRGBA{R: 0x79, G: 0x7c, B: 0x81, A: 0xff}
		}
		th := theme.New(dark)
		b := &base{th: th, p: palOf(th)}
		sel := &dirDropdown{labels: []string{"Everyone"}, b: b, width: w}
		for name, draw := range map[string]func(C) D{
			"search": func(gtx C) D {
				return dirSearchField(b, gtx, newSearch("Find people"), cdFindStyle(b.p), nil)
			},
			"select": func(gtx C) D { return sel.layoutSelectNative(gtx, nil) },
		} {
			var ops op.Ops
			paint.Fill(&ops, b.p.Surface)
			gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2},
				Constraints: layout.Exact(image.Pt(2*w, 2*h)), Now: time.Now()}
			st := op.Offset(image.Pt(m, m)).Push(&ops)
			draw(gtx)
			st.Pop()
			img := pixeltest.Render(t, 2*w+2*m, 2*h+2*m, &ops)
			// the 2px stroke at the middle of the top and left edges
			for _, r := range []image.Rectangle{
				image.Rect(m+w, m, m+w+1, m+2),
				image.Rect(m, m+h, m+2, m+h+1),
			} {
				if n := pixeltest.Count(img, r, want, 2); n != 2 {
					t.Errorf("dark=%v %s: border at %v is %v, want %v", dark, name, r.Min, img.RGBAAt(r.Min.X, r.Min.Y), want)
				}
			}
		}
	}
}
