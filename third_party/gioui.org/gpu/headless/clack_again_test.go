// SPDX-License-Identifier: Unlicense OR MIT

package headless

import (
	"image"
	"image/color"
	"testing"

	"gioui.org/f32"
	"gioui.org/gpu"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
)

// againScene is partialScene with a second animated emoji where the first
// one isn't: inside two opacity layers, under a clip that cuts another.
func againScene(w, h int) func(o *op.Ops, v partialVars, second int) {
	scene := partialScene(w, h)
	var frames []paint.ImageOp
	for f := range 3 {
		m := image.NewRGBA(image.Rect(0, 0, 40, 40))
		for i := range 40 * 40 {
			m.SetRGBA(i%40, i/40, color.RGBA{R: uint8(i % 40 * 6), G: uint8(90 * f), B: uint8(i / 40 * 6), A: 0xff})
		}
		frames = append(frames, paint.NewImageOp(m))
	}
	cur := new(int)
	live := partialLive{ops: frames, cur: cur}
	return func(o *op.Ops, v partialVars, second int) {
		*cur = second
		scene(o, f32.Affine2D{}, v)
		defer op.Offset(image.Pt(300, 380)).Push(o).Pop()
		l1 := paint.PushOpacity(o, 0.8)
		paint.FillShape(o, color.NRGBA{R: 0x20, G: 0x80, B: 0x40, A: 0xff}, clip.UniformRRect(image.Rect(-6, -6, 60, 50), 7).Op(o))
		l2 := paint.PushOpacity(o, 0.6)
		c1 := clip.UniformRRect(image.Rect(0, 0, 40, 40), 9).Push(o)
		c2 := clip.Ellipse(image.Rect(-8, 2, 38, 46)).Push(o)
		paint.NewLiveImageOp(live).Add(o)
		paint.PaintOp{}.Add(o)
		c2.Pop()
		c1.Pop()
		l2.Pop()
		l1.Pop()
	}
}

// Clack patch 77: a frame told that its ops are the last one's draws the
// live images that moved on from what that frame worked out, and is the
// whole frame's pixels; so is what comes after it, new ops included; and
// a frame it can't be drawn from what is left reads the ops.
func TestClackSameOps(t *testing.T) {
	const w, h = 800, 600
	defer gpu.ClackPartialTextures(false)
	defer gpu.ClackFrameTexture(false)
	defer gpu.ClackPartialWhole(false)
	for _, mode := range []struct {
		name string
		set  func()
	}{
		{"a texture", func() { gpu.ClackFrameTexture(false); gpu.ClackPartialTextures(true) }},
		{"the frame texture", func() { gpu.ClackPartialTextures(false); gpu.ClackFrameTexture(true) }},
	} {
		t.Run(mode.name, func(t *testing.T) {
			win := clackWindow(t, w, h)
			defer win.Release()
			scene := againScene(w, h)
			var o op.Ops
			at := func(v partialVars, second int, record bool) {
				if record {
					o.Reset()
					scene(&o, v, second)
				} else {
					scene(new(op.Ops), v, second) // only the live images' frames
				}
			}
			frame := func(same bool) (*image.RGBA, gpu.FrameStats) {
				t.Helper()
				if same {
					contextDo(win.ctx, func() error {
						win.gpu.(gpu.ClackAgain).ClackSameOps()
						return nil
					})
				}
				if err := win.Frame(&o); err != nil {
					t.Fatal(err)
				}
				img := image.NewRGBA(image.Rectangle{Max: win.size})
				if err := win.Screenshot(img); err != nil {
					t.Fatal(err)
				}
				return img, win.ClackFrameStats()
			}
			steps := []struct {
				name   string
				v      partialVars
				second int
				record bool // new ops
				again  int  // 1: drawn from the last frame's, 2: not, 0: either
				px     int64
			}{
				{"the first frame", partialVars{caret: true}, 0, true, 2, -1},
				{"new ops", partialVars{caret: true}, 0, true, 2, -1},
				{"new ops once more", partialVars{caret: true}, 0, true, 2, -1},
				{"nothing moved", partialVars{caret: true}, 0, false, 1, 0},
				{"the first emoji", partialVars{caret: true, emoji: 1}, 0, false, 0, 22 * 22},
				{"the first emoji on", partialVars{caret: true, emoji: 2}, 0, false, 0, 22 * 22},
				{"the one in the layers", partialVars{caret: true, emoji: 2}, 1, false, 0, -1},
				{"it again", partialVars{caret: true, emoji: 2}, 2, false, 0, -1},
				{"both, back to the start", partialVars{caret: true}, 0, false, 0, -1},
				{"nothing moved since", partialVars{caret: true}, 0, false, 1, 0},
				{"new ops, the emoji as they were read", partialVars{caret: true}, 0, true, 2, -1},
				{"the first emoji after new ops", partialVars{caret: true, emoji: 1}, 0, false, 0, 22 * 22},
				{"the caret hides, the emoji back", partialVars{}, 0, true, 2, -1},
				{"both after it", partialVars{emoji: 2}, 2, false, 0, -1},
				{"a spinner, both on", partialVars{spinner: 1, emoji: 1}, 1, true, 2, -1},
				{"both under the spinner's ops", partialVars{spinner: 1, emoji: 2}, 2, false, 0, -1},
			}
			var refs []*image.RGBA
			mode.set()
			for _, whole := range []bool{true, false} {
				gpu.ClackPartialReset()
				agains := 0
				for i, s := range steps {
					at(s.v, s.second, s.record)
					// the whole frame's atlas places are the partial
					// ones' only if they pack the same ops as often
					gpu.ClackPartialWhole(whole)
					img, st := frame(!whole && !s.record)
					gpu.ClackPartialWhole(false)
					if whole {
						refs = append(refs, img)
						continue
					}
					if st.Again {
						agains++
						if st.PathsTessellated != 0 || st.PathsBuilt != 0 || st.PackWork != 0 {
							t.Errorf("%s: %d paths tessellated, %d built, packer work %d in a frame of the same ops", s.name, st.PathsTessellated, st.PathsBuilt, st.PackWork)
						}
					}
					if s.again == 1 && !st.Again || s.again == 2 && st.Again {
						t.Errorf("%s: drawn from the last frame's %v (whole: %q)", s.name, st.Again, st.Whole)
					}
					if s.px >= 0 && st.Partial && st.DamagePx != s.px {
						t.Errorf("%s: %d px damaged, want %d", s.name, st.DamagePx, s.px)
					}
					if n, m := diffCount(refs[i], img); n > 0 {
						t.Errorf("%s (again %v, partial %v): %d px differ from the whole frame by up to %d levels:%s", s.name, st.Again, st.Partial, n, m, worstPixels(refs[i], img, img.Bounds(), 6))
					}
				}
				if !whole && agains < 7 {
					t.Errorf("%d frames drawn from the last one's; want most of the ten", agains)
				}
			}
		})
	}
}

// Clack patch 77: frames of the same ops alone never let go of a texture.
// After so many new ones the ops are read again, which does.
func TestClackSameOpsTextures(t *testing.T) {
	const w, h = 320, 240
	win := clackWindow(t, w, h)
	defer win.Release()
	defer gpu.ClackPartialTextures(false)
	gpu.ClackPartialTextures(true)
	gpu.ClackPartialReset()
	img := paint.NewImageOp(image.NewRGBA(image.Rect(0, 0, 16, 16)))
	var o op.Ops
	c := clip.Rect(image.Rect(10, 10, 26, 26)).Push(&o)
	live := &freshLive{op: img}
	paint.NewLiveImageOp(live).Add(&o)
	paint.PaintOp{}.Add(&o)
	c.Pop()
	read, worst := 0, int64(0)
	for f := range 400 {
		m := image.NewRGBA(image.Rect(0, 0, 16, 16))
		m.Pix[0], m.Pix[3] = uint8(f), 0xff
		live.op = paint.NewImageOp(m)
		contextDo(win.ctx, func() error {
			win.gpu.(gpu.ClackAgain).ClackSameOps()
			return nil
		})
		if err := win.Frame(&o); err != nil {
			t.Fatal(err)
		}
		st := win.ClackFrameStats()
		if !st.Again {
			read++
		}
		worst = max(worst, st.DeviceTextureBytes)
	}
	if read < 4 || read > 20 {
		t.Errorf("the ops read in %d of 400 frames, each with a new image; want one in about 64", read)
	}
	t.Logf("read in %d of 400 frames, at most %d kB of textures", read, worst>>10)
}

type freshLive struct{ op paint.ImageOp }

func (l *freshLive) Image() paint.ImageOp { return l.op }
