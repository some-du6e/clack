package ui

import (
	"image"
	"image/color"
	"testing"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/slick"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// A plugin page's select and text field are bordered in otl-pry at rest,
// visible on the dark page too (a translucent near-black was not).
func TestSlickFieldBordersAtRest(t *testing.T) {
	const w, h, m = 200, 36, 8
	a, _ := ttApp(t, t.TempDir())
	p := newSlickPage(a)
	for _, dark := range []bool{false, true} {
		want := color.NRGBA{R: 0x7c, G: 0x7a, B: 0x7f, A: 0xff}
		if dark {
			want = color.NRGBA{R: 0x79, G: 0x7c, B: 0x81, A: 0xff}
		}
		a.th.SetDark(dark) // a.setDark only posts the change for the next frame
		for name, draw := range map[string]layout.Widget{
			"select": func(gtx layout.Context) layout.Dimensions {
				return p.sselect(gtx, "sel.test", 2*w, 2*h, "a", []slick.SelectOption{{Value: "a", Label: "Alpha"}}, false, func(string) {})
			},
			"input": func(gtx layout.Context) layout.Dimensions {
				return p.sinput(gtx, new(widget.Editor), 2*w, 2*h, gtx.Dp(12), "", false)
			},
		} {
			var ops op.Ops
			paint.Fill(&ops, a.th.C.Bg)
			gtx := layout.Context{Ops: &ops, Source: new(input.Router).Source(),
				Metric:      unit.Metric{PxPerDp: 2, PxPerSp: 2},
				Constraints: layout.Exact(image.Pt(2*w, 2*h))}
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
