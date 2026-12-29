// SPDX-License-Identifier: Unlicense OR MIT

package headless

import (
	"bytes"
	"image"
	"image/color"
	"testing"

	"gioui.org/f32"
	"gioui.org/gpu"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
)

// Clack patch 73: Metal makes a new path's buffer and a new picture's
// texture of ones released lately. A list scrolled past the window, whose
// rows (a long path and a picture each) come and go, draws the same pixels
// with and without it, and allocates next to nothing once it is under way.
func TestClackPoolReuse(t *testing.T) {
	const w, h, rowH, frames = 200, 160, 40, 24
	pics := make([]paint.ImageOp, frames+h/rowH)
	for i := range pics {
		m := image.NewRGBA(image.Rect(0, 0, 32, 32))
		for p := 0; p < len(m.Pix); p += 4 {
			m.Pix[p], m.Pix[p+1], m.Pix[p+2], m.Pix[p+3] = uint8(i*9), uint8(p/16), uint8(200-i*7), 0xff
		}
		pics[i] = paint.NewImageOp(m)
	}
	row := func(o *op.Ops, i int) {
		pics[i].Add(o)
		pic := clip.Rect{Max: image.Pt(32, 32)}.Push(o)
		paint.PaintOp{}.Add(o)
		pic.Pop()
		// a comb, over the 4 KB Metal takes with the commands, another in
		// every row
		var p clip.Path
		p.Begin(o)
		p.MoveTo(f32.Pt(40, 36))
		for k := range 60 {
			x := float32(40 + 2*k)
			p.LineTo(f32.Pt(x+.5, float32(2+(k*(i+3))%17)))
			p.LineTo(f32.Pt(x+1.5, 30))
		}
		p.LineTo(f32.Pt(160, 36))
		p.Close()
		paint.FillShape(o, color.NRGBA{R: uint8(i * 8), G: 0x40, B: 0x90, A: 0xff}, clip.Outline{Path: p.End()}.Op())
	}
	run := func(pool bool) (shots [][]byte, sts []gpu.FrameStats) {
		gpu.ClackPoolResources(pool)
		defer gpu.ClackPoolResources(true)
		win := clackWindow(t, w, h)
		defer win.Release()
		for f := range frames {
			var o op.Ops
			for y := 0; y < h/rowH; y++ {
				st := op.Offset(image.Pt(0, y*rowH)).Push(&o)
				row(&o, f+y)
				st.Pop()
			}
			if err := win.Frame(&o); err != nil {
				t.Fatal(err)
			}
			sts = append(sts, win.ClackFrameStats())
			img := image.NewRGBA(image.Rect(0, 0, w, h))
			if err := win.Screenshot(img); err != nil {
				t.Fatal(err)
			}
			shots = append(shots, img.Pix)
		}
		return shots, sts
	}
	want, _ := run(false)
	got, sts := run(true)
	for f := range got {
		if !bytes.Equal(want[f], got[f]) {
			t.Errorf("frame %d differs with released resources used again", f)
		}
	}
	var made, reused int64
	for _, st := range sts[4:] {
		made, reused = made+st.ResourcesMade, reused+st.ResourcesReused
	}
	t.Logf("%d frames under way: %d buffers and textures made, %d used again", frames-4, made, reused)
	if made+reused == 0 {
		return // this backend keeps none
	}
	if n := int64(frames - 4); reused < n || made > n/4 {
		t.Errorf("%d buffers and textures made and %d used again in %d frames, each with a new path and a new picture; want them made of the ones released", made, reused, n)
	}
}
