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

// Clack patch 75: Metal starts a frame while the GPU still draws the ones
// before it. Every frame here uploads a picture and a path that all the later
// frames draw again, with nothing read back in between: an upload overwritten
// before the GPU took it stays wrong to the end. The last frame has the pixels
// it has when each frame waits for the one before.
func TestClackFramesInFlight(t *testing.T) {
	const cell, cols, frames = 48, 6, 30
	const w, h = cell * cols, cell * frames / cols
	pics := make([]paint.ImageOp, frames)
	for i := range pics {
		m := image.NewRGBA(image.Rect(0, 0, cell, cell))
		for p := 0; p < len(m.Pix); p += 4 {
			m.Pix[p], m.Pix[p+1], m.Pix[p+2], m.Pix[p+3] = uint8(i*8), uint8(p/36), uint8(250-i*7), 0xff
		}
		pics[i] = paint.NewImageOp(m)
	}
	draw := func(o *op.Ops, i int) {
		defer op.Offset(image.Pt(i%cols*cell, i/cols*cell)).Push(o).Pop()
		pic := clip.Rect{Max: image.Pt(cell, cell)}.Push(o)
		pics[i].Add(o)
		paint.PaintOp{}.Add(o)
		pic.Pop()
		// a comb over the 4 KB that go with the commands
		var p clip.Path
		p.Begin(o)
		p.MoveTo(f32.Pt(2, 46))
		for k := range 60 {
			x := 2 + float32(k)*.7
			p.LineTo(f32.Pt(x+.2, float32(4+(k*(i+3))%17)))
			p.LineTo(f32.Pt(x+.5, 40))
		}
		p.LineTo(f32.Pt(46, 46))
		p.Close()
		paint.FillShape(o, color.NRGBA{R: 0xff, G: uint8(i * 8), B: 0x20, A: 0xff}, clip.Outline{Path: p.End()}.Op())
	}
	run := func(inFlight int) (pix []byte, waits int64) {
		defer gpu.ClackFramesInFlight(gpu.ClackFramesInFlight(inFlight))
		win := clackWindow(t, w, h)
		defer win.Release()
		for f := range frames {
			var o op.Ops
			for i := range f + 1 {
				draw(&o, i)
			}
			if err := win.Frame(&o); err != nil {
				t.Fatal(err)
			}
			waits += win.ClackFrameStats().GPUWaits
		}
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		if err := win.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		return img.Pix, waits
	}
	want, each := run(0)
	for n := range 3 {
		got, waits := run(2)
		t.Logf("%d frames: %d stood still for the one before, %d with two in flight", frames, each, waits)
		if !bytes.Equal(want, got) {
			t.Errorf("run %d: the last frame differs with two frames in flight", n)
		}
	}
}
