package slackc

import (
	"image"
	"image/color"
	"os"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func shapesWindow(t *testing.T, w, h int) *headless.Window {
	t.Helper()
	win, err := pixeltest.NewWindow(w, h)
	if err != nil {
		if os.Getenv("CLACK_PIXEL_TESTS") != "" {
			t.Fatal(err)
		}
		t.Skipf("no headless GPU (%v); CI runs this with CLACK_PIXEL_TESTS=1", err)
	}
	t.Cleanup(win.Release)
	return win
}

// A plugin's round boxes scrolling by: the GPU has each shape from the first
// frame and builds no path for them again.
func TestRoundedBoxesBuiltOnce(t *testing.T) {
	SetStyle("test:shapes", `.row{height:30px}
		.face{display:inline-block;width:16px;height:16px;border-radius:50%;border:1px solid #fff;background-color:#36c;overflow:hidden}
		.chip{display:inline-block;width:40px;height:20px;border-radius:6px;outline:1px solid #090;box-shadow:inset 0 0 0 1px #c00;background-color:#eee}`)
	defer RemoveStyle("test:shapes")
	win := shapesWindow(t, 400, 400)
	e := newRedrawEnv(t, `[`+strings.TrimSuffix(strings.Repeat(`{"t":"div","p":{"className":"row"},"c":[{"t":"span","p":{"className":"face"}},{"t":"span","p":{"className":"face"}},{"t":"span","p":{"className":"chip"}}]},`, 8), ",")+`]`)
	for i := range 12 {
		e.at = image.Pt(7, 90-6*i)
		LockFrame()
		gtx := testGtx(400, 400)
		gtx.Now, gtx.Source = e.now, e.r.Source()
		Frame(gtx)
		off := op.Offset(e.at).Push(gtx.Ops)
		e.v.Layout(gtx, e.nodes, "", nil, nil)
		off.Pop()
		UnlockFrame()
		e.r.Frame(gtx.Ops)
		if err := win.Frame(gtx.Ops); err != nil {
			t.Fatal(err)
		}
		st := win.ClackFrameStats()
		if i == 0 {
			if st.PathsBuilt == 0 {
				t.Fatal("the first frame built no path: the boxes aren't round")
			}
			continue
		}
		if st.PathsBuilt != 0 {
			t.Errorf("frame %d, the same boxes 6 px on: %d paths built again", i, st.PathsBuilt)
		}
	}
}

// A kept shape draws the pixels of one recorded where it is, at any fraction
// of a pixel, and leaves the transform as it was. Path coverage is summed in
// half floats, which round differently at another offset (CLACK_PATCHES.md
// §63): a few edge pixels may be up to 4 levels of 255 apart.
func TestKeptShapePixels(t *testing.T) {
	win := shapesWindow(t, 200, 120)
	red, blue := color.NRGBA{R: 0xd0, A: 0xff}, color.NRGBA{B: 0xc0, A: 0x90}
	shot := func(draw func(ops *op.Ops)) []byte {
		ops := new(op.Ops)
		paint.Fill(ops, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff})
		draw(ops)
		if err := win.Frame(ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, 200, 120))
		if err := win.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		return img.Pix
	}
	for _, at := range []f32.Point{{X: 10, Y: 20}, {X: 10.5, Y: 20.25}, {X: -6.25, Y: -3.5}, {X: 130, Y: 90}} {
		r := rectF{at.X, at.Y, at.X + 64, at.Y + 32}
		in := rectF{r.x0 + 2, r.y0 + 2, r.x1 - 2, r.y1 - 2}
		rad, irad := [4]float32{16, 4, 9.5, 0}, [4]float32{14, 2, 7.5, 0}
		want := shot(func(ops *op.Ops) {
			paint.FillShape(ops, red, clip.Outline{Path: rrectPath(ops, r, rad, false)}.Op())
			paint.FillShape(ops, blue, clip.Outline{Path: ringPath(ops, r, rad, in, irad)}.Op())
			cs := clip.Outline{Path: rrectPath(ops, in, irad, false)}.Op().Push(ops)
			paint.FillShape(ops, blue, clip.Rect(image.Rect(0, 0, 40, 40)).Op())
			cs.Pop()
		})
		for range 2 { // recorded, then kept
			got := shot(func(ops *op.Ops) {
				rounded(r, rad).fill(ops, red)
				ringOf(r, rad, in, irad).fill(ops, blue)
				cs := rounded(in, irad).clip(ops)
				paint.FillShape(ops, blue, clip.Rect(image.Rect(0, 0, 40, 40)).Op())
				cs.Pop()
			})
			worst := 0
			for i := range want {
				worst = max(worst, int(want[i])-int(got[i]), int(got[i])-int(want[i]))
			}
			if worst > 4 {
				t.Errorf("at %v the kept shapes draw other pixels, by up to %d levels", at, worst)
			}
		}
	}
}
