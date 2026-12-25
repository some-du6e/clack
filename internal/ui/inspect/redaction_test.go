package inspect

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/ui/slackc"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
)

func TestInspectReportAndRedaction(t *testing.T) {
	t.Run("Wrap", testWrap)
	t.Run("ComposeSmallElement", testComposeSmallElement)
	t.Run("ComposeBlursTheMargin", testComposeBlursTheMargin)
	t.Run("CropFor", testCropFor)
	t.Run("RedactOverlapAndEdges", testRedactOverlapAndEdges)
	t.Run("Ellipsize", testEllipsize)
	t.Run("TagsStablePerReport", testTagsStablePerReport)
	t.Run("SaltPerReport", testSaltPerReport)
	t.Run("RouteRedacted", testRouteRedacted)
	t.Run("RouteKeepsWords", testRouteKeepsWords)
	t.Run("PropIDsKeepNoContent", testPropIDsKeepNoContent)
	t.Run("AttrRedacted", testAttrRedacted)
	t.Run("ReportText", testReportText)
}

// The fast blurs (blur.go) against the blur the tool used before them,
// kept here as blurRef: every pixel the same, bit for bit, whatever the
// size, the radius and the element kept sharp (a margin's blur, which
// computes only the margin), on both sides of the parallel threshold.

// blurRef box-blurs img inside r three times, rad px each way, rows then
// columns (edges clamped: nothing outside r comes in).
func blurRef(img *image.RGBA, r image.Rectangle, rad int) {
	r = r.Intersect(img.Bounds())
	w, h := r.Dx(), r.Dy()
	if w == 0 || h == 0 || rad <= 0 {
		return
	}
	n := max(w, h)
	line := make([]uint8, 4*n)
	tmp := make([]uint8, 4*n)
	d := 2*rad + 1
	// pass blurs line's first l pixels once
	pass := func(l int) {
		for c := 0; c < 4; c++ {
			at := func(i int) int { return int(line[4*min(max(i, 0), l-1)+c]) }
			sum := 0
			for i := -rad; i <= rad; i++ {
				sum += at(i)
			}
			for i := 0; i < l; i++ {
				tmp[4*i+c] = uint8((sum + d/2) / d)
				sum += at(i+rad+1) - at(i-rad)
			}
		}
		copy(line[:4*l], tmp[:4*l])
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		o := img.PixOffset(r.Min.X, y)
		copy(line, img.Pix[o:o+4*w])
		for range 3 {
			pass(w)
		}
		copy(img.Pix[o:o+4*w], line[:4*w])
	}
	for x := r.Min.X; x < r.Max.X; x++ {
		for y := range h {
			o := img.PixOffset(x, r.Min.Y+y)
			copy(line[4*y:4*y+4], img.Pix[o:o+4])
		}
		for range 3 {
			pass(h)
		}
		for y := range h {
			o := img.PixOffset(x, r.Min.Y+y)
			copy(img.Pix[o:o+4], line[4*y:4*y+4])
		}
	}
}

// noiseImage is w x h px of noise (alpha too).
func noiseImage(w, h int, rng *rand.Rand) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = uint8(rng.IntN(256))
	}
	return img
}

func cloneRGBA(img *image.RGBA) *image.RGBA {
	c := image.NewRGBA(img.Bounds())
	copy(c.Pix, img.Pix)
	return c
}

// paintShotRef is paintShot as it was: the whole shot blurred, the
// element drawn sharp again over it.
func paintShotRef(dst *image.RGBA, at image.Point, shot *image.RGBA, elem image.Rectangle, scale float32) {
	sb := shot.Bounds()
	r := image.Rectangle{Min: at, Max: at.Add(sb.Size())}
	draw.Draw(dst, r, shot, sb.Min, draw.Src)
	if sb.In(elem) {
		return
	}
	blurRef(dst, r, max(int(math.Round(float64(MarginBlur*scale))), 1))
	if c := elem.Intersect(sb); !c.Empty() {
		draw.Draw(dst, c.Sub(sb.Min).Add(at), shot, c.Min, draw.Src)
	}
}

func TestBlurMatchesOld(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range 400 {
		w, h := 1+rng.IntN(80), 1+rng.IntN(80)
		if i%8 == 0 { // past the parallel threshold (64K px)
			w, h = 260+rng.IntN(300), 260+rng.IntN(200)
		}
		rad := 1 + rng.IntN(24)
		img := noiseImage(w+8, h+8, rng)
		r := image.Rect(rng.IntN(5), rng.IntN(5), w+rng.IntN(5), h+rng.IntN(5)).Intersect(img.Bounds())
		want := cloneRGBA(img)
		blurRef(want, r, rad)
		got := cloneRGBA(img)
		blur(got, r, rad)
		if d := diffPx(got, want, img.Bounds(), image.Rectangle{}); d > 0 {
			t.Fatalf("case %d: %v in %v at rad %d: %d px differ from the old blur", i, r, img.Bounds(), rad, d)
		}
		// a margin's blur: keep somewhere inside r, at its edges, past
		// them, or all of it
		var keep image.Rectangle
		switch i % 5 {
		case 0:
			keep = image.Rect(r.Min.X+rng.IntN(max(r.Dx(), 1)), r.Min.Y+rng.IntN(max(r.Dy(), 1)), r.Max.X-rng.IntN(max(r.Dx()/2, 1)), r.Max.Y-rng.IntN(max(r.Dy()/2, 1)))
		case 1:
			keep = image.Rect(r.Min.X, r.Min.Y+rng.IntN(max(r.Dy(), 1)), r.Max.X, r.Max.Y)
		case 2:
			keep = image.Rect(r.Min.X-3, r.Min.Y-3, r.Min.X+rng.IntN(max(r.Dx(), 1)), r.Max.Y+3)
		case 3:
			keep = r
		case 4:
			k := min(r.Dx(), r.Dy()) / 3
			keep = r.Inset(k)
		}
		got = cloneRGBA(img)
		blurOutside(got, r, rad, keep)
		if d := diffPx(got, want, img.Bounds(), keep.Intersect(r)); d > 0 {
			t.Fatalf("case %d: %v in %v at rad %d keeping %v: %d px outside it differ from the old blur", i, r, img.Bounds(), rad, keep, d)
		}
	}
}

// diffPx counts the px of b where x and y differ, those in skip left out.
func diffPx(x, y *image.RGBA, b, skip image.Rectangle) int {
	n := 0
	for py := b.Min.Y; py < b.Max.Y; py++ {
		for px := b.Min.X; px < b.Max.X; px++ {
			if image.Pt(px, py).In(skip) {
				continue
			}
			if x.RGBAAt(px, py) != y.RGBAAt(px, py) {
				n++
			}
		}
	}
	return n
}

// TestPaintShotMatchesOld: the review's and the copy's shot, its margin
// blurred and the element sharp, is the one the old whole-shot blur made,
// for shots as big as Karim's window gives, at every density.
func TestPaintShotMatchesOld(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for i, c := range []struct {
		w, h  int
		elem  image.Rectangle
		scale float32
	}{
		{364, 288, image.Rect(96, 96, 268, 192), 4},
		{3200, 1984, image.Rect(44, 0, 3200, 1984), 1.84},
		{1460, 352, image.Rect(53, 53, 1407, 299), 2.2},
		{700, 500, image.Rect(-20, 40, 650, 520), 3},
		{300, 200, image.Rect(400, 400, 500, 500), 4},
		{300, 200, image.Rect(0, 0, 300, 200), 4},
	} {
		shot := noiseImage(c.w, c.h, rng)
		at := image.Pt(rng.IntN(40), 0)
		want := image.NewRGBA(image.Rect(0, 0, c.w+80, c.h+10))
		got := image.NewRGBA(want.Bounds())
		paintShotRef(want, at, shot, c.elem, c.scale)
		paintShot(got, at, shot, c.elem, c.scale)
		if d := diffPx(got, want, want.Bounds(), image.Rectangle{}); d > 0 {
			t.Errorf("case %d (%dx%d, elem %v, %gx): %d px differ from the old whole-shot blur", i, c.w, c.h, c.elem, c.scale, d)
		}
	}
}

// TestBlurOutsideAllocs: blurring a big shot's margin again allocates
// little: each goroutine's lines are the ones its phase reads, and come
// back from a pool (review of a8fa243c: 34 lines of the longest side per
// goroutine and phase, ~7 MB of garbage per blur on the UI goroutine).
func TestBlurOutsideAllocs(t *testing.T) {
	prev := runtime.GOMAXPROCS(4)
	defer runtime.GOMAXPROCS(prev)
	img := noiseImage(3200, 2000, rand.New(rand.NewPCG(5, 6)))
	keep := image.Rect(60, 60, 3140, 1940)
	blurOutside(img, img.Bounds(), 8, keep) // the pool filled
	least := uint64(1 << 62)
	for range 3 {
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		blurOutside(img, img.Bounds(), 8, keep)
		runtime.ReadMemStats(&b)
		least = min(least, b.TotalAlloc-a.TotalAlloc)
	}
	if least > 512<<10 {
		t.Errorf("blurring a 3200x2000 shot's margin again allocated %d KB, want under 512 KB", least>>10)
	}
}

// The pasted image: the shot (the element and its margin), the element
// outlined (a halo, the outline's colour, a faint wash inside), and under
// a band of the same colour the report's panel with its text.
func TestComposeOutlineAndPanel(t *testing.T) {
	shot := image.NewRGBA(image.Rect(0, 0, 640, 240))
	draw.Draw(shot, shot.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	rect := image.Rect(100, 50, 200, 100)
	img, err := Compose(shot, rect, 1, testReport().Lines())
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 640 || b.Dy() <= 240+100 {
		t.Fatalf("composed size %v: want 640 wide (the shot, wider than the panel's minimum), the shot plus a panel", b)
	}
	at := func(x, y int) color.RGBA { return img.RGBAAt(x, y) }
	oc := color.RGBA{R: outlineCol.R, G: outlineCol.G, B: outlineCol.B, A: 0xff}
	for _, p := range []image.Point{{98, 70}, {99, 70}, {150, 48}, {201, 70}, {150, 101}} {
		if c := at(p.X, p.Y); c != oc {
			t.Errorf("outline pixel %v is %v, want %v", p, c, oc)
		}
	}
	if c := at(150, 75); c == oc || c.G > 245 || c.R != 0xff {
		t.Errorf("inside the element %v: want the outline's faint wash", c)
	}
	if c := at(20, 20); c != (color.RGBA{0xff, 0xff, 0xff, 0xff}) {
		t.Errorf("away from the element the shot changed: %v", c)
	}
	if c := at(10, 241); c != oc {
		t.Errorf("the band under the shot is %v, want the outline's colour", c)
	}
	pb := color.RGBA{R: panelBg.R, G: panelBg.G, B: panelBg.B, A: 0xff}
	if c := at(2, img.Bounds().Max.Y-2); c != pb {
		t.Errorf("the panel's background %v, want %v", c, pb)
	}
	ink := 0
	for y := 244; y < img.Bounds().Max.Y; y++ {
		for x := 0; x < 640; x++ {
			if c := at(x, y); int(c.R)+int(c.G)+int(c.B) > 500 {
				ink++
			}
		}
	}
	if ink < 500 {
		t.Errorf("the panel has %d light pixels: no text drawn", ink)
	}
	if dir := os.Getenv("INSPECT_SHOTS_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "compose-synthetic.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
}

// Long values wrap inside the panel's value column, a word wider than the
// column breaks inside it.
func testWrap(t *testing.T) {
	if err := loadFonts(); err != nil {
		t.Fatal(err)
	}
	lines := []Line{{"classes", "div.c-message_kit__reaction_bar < div.c-message_kit__message < div.c-virtual_list__item < div.c-message_list.c-virtual_list < div.p-message_pane"},
		{"element", "button.averyveryveryveryveryveryveryveryveryverylongclassnamewithoutanyspacesatallthatkeepsgoing"}}
	shot := image.NewRGBA(image.Rect(0, 0, 360, 40))
	img, err := Compose(shot, image.Rect(0, 0, 10, 10), 1, lines)
	if err != nil {
		t.Fatal(err)
	}
	// two keys, each value on two lines or more: taller than four rows
	if h := img.Bounds().Dy() - 40; h < 2*16+4*17 {
		t.Errorf("panel %dpx tall: the long values didn't wrap", h)
	}
}

// A small element's image is as wide as the panel's minimum, no wider:
// the shot at its own size, centred, panel colour beside it, and the
// panel under it.
func testComposeSmallElement(t *testing.T) {
	shot := image.NewRGBA(image.Rect(0, 0, 100, 70))
	draw.Draw(shot, shot.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	img, err := Compose(shot, image.Rect(24, 24, 76, 46), 1, testReport().Lines())
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	if b.Dx() != PanelMinWidth || b.Dy() <= 70 {
		t.Fatalf("composed size %v: want the panel's minimum width %d, the shot plus a panel", b, PanelMinWidth)
	}
	white, first := 0, -1
	for x := 0; x < b.Dx(); x++ {
		if img.RGBAAt(x, 5) == (color.RGBA{0xff, 0xff, 0xff, 0xff}) {
			white++
			if first < 0 {
				first = x
			}
		}
	}
	if white != 100 || first != (PanelMinWidth-100)/2 {
		t.Errorf("the shot's row: %d px from x %d, want its 100 px centred at %d", white, first, (PanelMinWidth-100)/2)
	}
	pb := color.RGBA{R: panelBg.R, G: panelBg.G, B: panelBg.B, A: 0xff}
	if c := img.RGBAAt(5, 5); c != pb {
		t.Errorf("beside the shot %v, want the panel's colour", c)
	}
}

// The margin around the element is blurred past reading (what the shot
// caught of the neighbours: 1 px stripes, sharper than any text), the
// element stays sharp.
func testComposeBlursTheMargin(t *testing.T) {
	shot := image.NewRGBA(image.Rect(0, 0, 640, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 640; x++ {
			c := color.RGBA{A: 0xff}
			if x%2 == 0 {
				c = color.RGBA{0xff, 0xff, 0xff, 0xff}
			}
			shot.SetRGBA(x, y, c)
		}
	}
	elem := image.Rect(200, 40, 280, 80)
	img, err := Compose(shot, elem, 1, testReport().Lines())
	if err != nil {
		t.Fatal(err)
	}
	luma := func(x, y int) int { c := img.RGBAAt(x, y); return (int(c.R) + int(c.G) + int(c.B)) / 3 }
	abs := func(v int) int { return max(v, -v) }
	sharp := 0
	for y := 0; y < 120; y++ {
		for x := 0; x+1 < 640; x++ {
			p := image.Pt(x, y)
			if p.In(elem.Inset(-12)) {
				continue // the element, its outline, and the blur's edge next to it
			}
			if abs(luma(x, y)-luma(x+1, y)) > 12 {
				sharp++
			}
		}
	}
	if sharp > 0 {
		t.Errorf("%d margin px still differ from their neighbour by more than 12: the margin isn't blurred", sharp)
	}
	if d := abs(luma(240, 60) - luma(241, 60)); d < 150 {
		t.Errorf("inside the element neighbours differ by %d: the element was blurred too", d)
	}
}

// The crop: the element and CropMargin dp around it, inside the window,
// at ShotDensity px per dp (never below the window's own), so a reaction
// pill's image is a sliver of the window's width.
func testCropFor(t *testing.T) {
	win := image.Pt(2880, 1800) // 1440x900 dp at 2x
	pill := image.Rect(1000, 800, 1100, 848)
	crop, k := cropFor(pill, win, 2)
	if want := pill.Inset(-2 * CropMargin); crop != want || k != 2 {
		t.Fatalf("pill crop %v at %g, want %v at 2", crop, k, want)
	}
	if crop.Dx()*10 > win.X {
		t.Errorf("the pill's crop is %d px of the window's %d: more than the element", crop.Dx(), win.X)
	}
	if got, want := inShot(pill, crop, k), image.Rect(96, 96, 296, 192); got != want {
		t.Errorf("the pill in its shot %v, want %v", got, want)
	}
	if got := ShotSize(crop, k); got != image.Pt(392, 288) {
		t.Errorf("the pill's shot is %v, want 392x288", got)
	}
	// at 1x the crop is drawn 4 times as dense
	if _, k := cropFor(image.Rect(500, 400, 550, 424), image.Pt(1440, 900), 1); k != 4 {
		t.Errorf("1x density %g, want 4", k)
	}
	// at the window's edge: clamped
	if crop, _ := cropFor(image.Rect(0, 10, 40, 40), win, 2); crop != image.Rect(0, 0, 88, 88) {
		t.Errorf("corner crop %v, want 0,0-88,88", crop)
	}
	// the whole window: no denser than fits MaxShotSide, never below 1
	if crop, k := cropFor(image.Rectangle{Max: win}, win, 2); crop != (image.Rectangle{Max: win}) || k != max(MaxShotSide/float32(2880), 1) {
		t.Errorf("window crop %v at %g", crop, k)
	}
	if _, k := cropFor(image.Rectangle{Max: image.Pt(5120, 2880)}, image.Pt(5120, 2880), 2); k != 1 {
		t.Errorf("a 5K window's density %g, want 1", k)
	}
	if crop, _ := cropFor(image.Rect(3000, 0, 3100, 40), win, 2); !crop.Empty() {
		t.Errorf("an element outside the window cropped to %v", crop)
	}
}

// A rect the user blurred in the review is baked into the copy and
// keeps nothing of what was under it: two shots that differ only inside
// the rect (one has "text" there, one doesn't) compose to the very same
// image, the blurred margin next to it included, while away from it the
// element and its margin are as without the rect.
func TestComposeRedactKeepsNothingInside(t *testing.T) {
	elem := image.Rect(60, 40, 520, 200)
	mark := image.Rect(60, 70, 300, 130) // inside the element, at its edge: someone's name
	a := noiseShot(image.Pt(600, 240), 1)
	b := image.NewRGBA(a.Bounds())
	draw.Draw(b, b.Bounds(), a, image.Point{}, draw.Src)
	draw.Draw(b, mark, image.NewUniform(color.RGBA{0x20, 0x40, 0x60, 0xff}), image.Point{}, draw.Src)
	lines := testReport().Lines()
	ia, err := Compose(a, elem, 1, lines, mark)
	if err != nil {
		t.Fatal(err)
	}
	ib, err := Compose(b, elem, 1, lines, mark)
	if err != nil {
		t.Fatal(err)
	}
	if ia.Bounds() != ib.Bounds() {
		t.Fatalf("sizes %v and %v", ia.Bounds(), ib.Bounds())
	}
	at := image.Pt((ia.Bounds().Dx()-600)/2, 0)
	for y := 0; y < 240; y++ {
		for x := 0; x < 600; x++ {
			if p, q := ia.RGBAAt(x+at.X, y+at.Y), ib.RGBAAt(x+at.X, y+at.Y); p != q {
				t.Fatalf("at %d,%d the image shows %v over one shot and %v over the other: what was under the rect comes through", x, y, p, q)
			}
		}
	}
	plain, err := Compose(a, elem, 1, lines)
	if err != nil {
		t.Fatal(err)
	}
	changed := 0
	for y := 0; y < 240; y++ {
		for x := 0; x < 600; x++ {
			p := image.Pt(x, y)
			if p.In(mark.Inset(-20)) {
				continue // the rect, and the margin's blur next to it
			}
			if ia.RGBAAt(x+at.X, y+at.Y) != plain.RGBAAt(x+at.X, y+at.Y) {
				changed++
			}
		}
	}
	if changed > 0 {
		t.Errorf("%d px outside the blurred rect changed", changed)
	}
	// and it is blurred: no sharp edges left in it (the noise had them
	// everywhere)
	sharp := 0
	for y := mark.Min.Y + 2; y < mark.Max.Y-2; y++ {
		for x := mark.Min.X + 2; x < mark.Max.X-3; x++ {
			p, q := ia.RGBAAt(x+at.X, y+at.Y), ia.RGBAAt(x+1+at.X, y+at.Y)
			if absI(int(p.R)-int(q.R)) > 8 {
				sharp++
			}
		}
	}
	if sharp > 0 {
		t.Errorf("%d px in the blurred rect still differ from their neighbour by more than 8", sharp)
	}
}

// Rects over rects: each is filled from what's outside all of them, so
// nothing under one leaks into another; rects past the shot are clipped;
// a rect over all of it is one flat colour.
func testRedactOverlapAndEdges(t *testing.T) {
	a := noiseShot(image.Pt(200, 120), 2)
	b := noiseShot(image.Pt(200, 120), 3)
	draw.Draw(b, image.Rect(0, 0, 200, 120), a, image.Point{}, draw.Src)
	draw.Draw(b, image.Rect(40, 30, 130, 90), noiseShot(image.Pt(90, 60), 9), image.Point{}, draw.Src)
	marks := []image.Rectangle{image.Rect(40, 30, 100, 90), image.Rect(80, 20, 130, 100)}
	Redact(a, a.Bounds(), marks, 1)
	Redact(b, b.Bounds(), marks, 1)
	for y := 0; y < 120; y++ {
		for x := 0; x < 200; x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				t.Fatalf("at %d,%d the overlapping rects show what was under them", x, y)
			}
		}
	}
	c := noiseShot(image.Pt(50, 50), 4)
	Redact(c, c.Bounds(), []image.Rectangle{image.Rect(-10, -10, 80, 80)}, 1)
	if p, q := c.RGBAAt(0, 0), c.RGBAAt(49, 49); p != q || p != (color.RGBA{0x80, 0x80, 0x80, 0xff}) {
		t.Errorf("a rect over the whole shot: %v and %v, want flat grey", p, q)
	}
}

// A dragged region's shot is all element: drawn as it was, no blur and
// no outline.
func TestComposeRegionAsIs(t *testing.T) {
	shot := noiseShot(image.Pt(700, 160), 5)
	img, err := Compose(shot, shot.Bounds(), 1, testReport().Lines())
	if err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 160; y++ {
		for x := 0; x < 700; x++ {
			if img.RGBAAt(x, y) != shot.RGBAAt(x, y) {
				t.Fatalf("at %d,%d the region's image differs from its shot", x, y)
			}
		}
	}
}

// The panel's QR code holds the whole report: the payload is QRMagic and
// the report's text zlib-compressed, the code is drawn (dark modules on
// a white square right of the rows), and the rows beside it are one line
// each, so the panel is shorter than the wrapped rows were.
func TestComposeQRHoldsTheReport(t *testing.T) {
	r := testReport()
	r.Exps = nil
	for i := 0; i < 18; i++ {
		r.Exps = append(r.Exps, fmt.Sprintf("some_long_experiment_name_%02d=on (around it)", i))
		r.Patches = append(r.Patches, fmt.Sprintf("SomePatchedComponent%02d", i))
	}
	lines := r.Lines()
	p := QRPayload(lines)
	if !bytes.HasPrefix(p, []byte(QRMagic)) {
		t.Fatalf("payload starts %q", p[:min(8, len(p))])
	}
	zr, err := zlib.NewReader(bytes.NewReader(p[len(QRMagic):]))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != r.Text() {
		t.Errorf("the code holds:\n%s\nwant the report's text:\n%s", got, r.Text())
	}
	code := reportQR(lines)
	if code == nil {
		t.Fatal("no code for the report")
	}
	shot := image.NewRGBA(image.Rect(0, 0, 640, 120))
	draw.Draw(shot, shot.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	img, err := Compose(shot, image.Rect(100, 30, 200, 80), 1, lines)
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	mod := qrModule(1)
	side := (code.Size + 2*qrQuiet) * mod
	at := image.Pt(b.Dx()-side-8, 120+3+8)
	if c := img.RGBAAt(at.X+1, at.Y+1); c != (color.RGBA{0xff, 0xff, 0xff, 0xff}) {
		t.Errorf("the code's quiet zone at %v is %v, want white", at, c)
	}
	// the finder pattern's top-left module is dark
	if c := img.RGBAAt(at.X+qrQuiet*mod+1, at.Y+qrQuiet*mod+1); c != (color.RGBA{0, 0, 0, 0xff}) {
		t.Errorf("the code's first module is %v, want black", c)
	}
	if max(len(lines)*18, side) > b.Dy()-120 {
		t.Errorf("the panel is %d px, shorter than its %d rows or its %d px code", b.Dy()-120, len(lines), side)
	}
	wrapped := 0
	if err := loadFonts(); err != nil {
		t.Fatal(err)
	}
	reg, _ := opentype.NewFace(fonts.reg, &opentype.FaceOptions{Size: 12, DPI: 72})
	for _, l := range lines {
		wrapped += len(wrap(reg, l.Value, 640-140))
	}
	if h := b.Dy() - 120; h >= 32+wrapped*18 {
		t.Errorf("the panel is %d px, no shorter than the %d wrapped lines were", h, wrapped)
	}
	if dir := os.Getenv("INSPECT_SHOTS_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "compose-qr.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		png.Encode(f, img)
	}
}

func testEllipsize(t *testing.T) {
	if err := loadFonts(); err != nil {
		t.Fatal(err)
	}
	reg, _ := opentype.NewFace(fonts.reg, &opentype.FaceOptions{Size: 12, DPI: 72})
	long := strings.Repeat("ActivityItem · ", 30)
	got := ellipsize(reg, long, 200)
	if !strings.HasSuffix(got, "…") || font.MeasureString(reg, got).Ceil() > 200 {
		t.Errorf("ellipsize to 200 px: %q (%d px)", got, font.MeasureString(reg, got).Ceil())
	}
	if got := ellipsize(reg, "short", 200); got != "short" {
		t.Errorf("a short value changed: %q", got)
	}
}

var tagRE = regexp.MustCompile(`^[a-z]+:[0-9a-f]{6}$`)

// Within one report an id always has the same tag, its kind from the id
// itself; different ids have different tags.
func testTagsStablePerReport(t *testing.T) {
	r := NewRedactor()
	a, b := r.ID("C0B4DEFKFCJ"), r.ID("C0B4DEFKFCJ")
	if a != b {
		t.Errorf("one channel, two tags: %s %s", a, b)
	}
	if !tagRE.MatchString(a) || !strings.HasPrefix(a, "ch:") {
		t.Errorf("channel tag %q, want ch:<6 hex>", a)
	}
	for id, kind := range map[string]string{
		"U082DRXPMF1": "user", "W0123456789": "user", "D0123ABCDEF": "dm", "B01ABCDEFGH": "bot",
		"T0FAKE12345": "team", "F0123456789": "file", "1794632524.647929": "ts", "general": "id",
	} {
		if got := r.ID(id); !strings.HasPrefix(got, kind+":") || !tagRE.MatchString(got) {
			t.Errorf("ID(%q) = %q, want a %s: tag", id, got, kind)
		}
	}
	if r.ID("C0B4DEFKFCJ") == r.ID("C0B4DEFKFCK") {
		t.Error("two channels share a tag")
	}
	if r.ID("") != "" {
		t.Error("an empty id has a tag")
	}
	// an id gets one tag wherever it appears: as channelId, in a message,
	// in the route
	p := slackc.Props{"channelId": "C0B4DEFKFCJ", "msg": slackc.Props{"channel": "C0B4DEFKFCJ"}}
	ids := strings.Join(r.PropIDs(p), " ")
	if strings.Count(ids, a) != 2 || !strings.Contains(r.Route("c/C0B4DEFKFCJ"), a) {
		t.Errorf("the channel's tag %s isn't the same in props %q and the route %q", a, ids, r.Route("c/C0B4DEFKFCJ"))
	}
}

// Another report, another salt: the same id has an unrelated tag, so tags
// can't be matched up across reports or reversed.
func testSaltPerReport(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 8; i++ {
		seen[NewRedactor().ID("U082DRXPMF1")] = true
	}
	if len(seen) < 7 {
		t.Errorf("8 reports gave the same user %d distinct tags, want 8 (barring a 24-bit collision)", len(seen))
	}
}

// A route keeps its page and loses every id and search query.
func testRouteRedacted(t *testing.T) {
	r := NewRedactor()
	for _, c := range []struct{ in, prefix string }{
		{"c/C0B4DEFKFCJ", "c/ch:"},
		{"c/C0B4DEFKFCJ/1794632524.647929", "c/ch:"},
		{"search/karim's secret plans", "search/q:"},
		{"search?q=secret", "search?q:"},
		{"dms", "dms"},
		{"bbm/U082DRXPMF1", "bbm/user:"},
	} {
		got := r.Route(c.in)
		if !strings.HasPrefix(got, c.prefix) {
			t.Errorf("Route(%q) = %q, want it to start %q", c.in, got, c.prefix)
		}
		for _, leak := range []string{"C0B4DEFKFCJ", "1794632524", "secret", "U082DRXPMF1"} {
			if strings.Contains(got, leak) {
				t.Errorf("Route(%q) = %q keeps %q", c.in, got, leak)
			}
		}
	}
}

// Clack's route words stay where they are, between the tags.
func testRouteKeepsWords(t *testing.T) {
	r := NewRedactor()
	got := r.Route("c/C0B4DEFKFCJ/t/1794632524.647929")
	if want := "c/" + r.ID("C0B4DEFKFCJ") + "/t/" + r.ID("1794632524.647929"); got != want {
		t.Errorf("thread route: %q, want %q", got, want)
	}
	if got := r.Route("directories/people"); got != "directories/people" {
		t.Errorf("directories tab: %q", got)
	}
	if got := r.Route("Karim's page"); strings.Contains(got, "Karim") {
		t.Errorf("an unknown page kept: %q", got)
	}
}

// Props give ids as tags and Slack's enumerations as they are; text,
// names and anything else in them never come out.
func testPropIDsKeepNoContent(t *testing.T) {
	r := NewRedactor()
	p := slackc.Props{
		"$key":      "1794632524.647929",
		"channelId": "C0B4DEFKFCJ",
		"userId":    "U082DRXPMF1",
		"className": "c-message_kit__avatar",
		"msg": slackc.Props{
			"type": "message", "subtype": "bot_message", "ts": "1794632524.647929", "user": "U082DRXPMF1", "channel": "C0B4DEFKFCJ",
			"text": "the launch is moved to friday", "username": "Karim the Great", "client_msg_id": "abc-123",
			"blocks": []any{map[string]any{"type": "rich_text"}},
		},
		"user":       map[string]any{"real_name": "Karim", "id": "U082DRXPMF1"},
		"showCard":   true,
		"topic":      "secret topic",
		"emailField": "karim@example.com",
	}
	got := r.PropIDs(p)
	joined := strings.Join(got, " ")
	for _, leak := range []string{"launch", "friday", "Karim", "Great", "abc-123", "secret", "example.com", "C0B4DEFKFCJ", "U082DRXPMF1", "1794632524"} {
		if strings.Contains(joined, leak) {
			t.Errorf("PropIDs kept %q: %v", leak, got)
		}
	}
	want := map[string]bool{
		"$key=" + r.ID("1794632524.647929"): true, "channelId=" + r.ID("C0B4DEFKFCJ"): true, "userId=" + r.ID("U082DRXPMF1"): true,
		"msg.type=message": true, "msg.subtype=bot_message": true, "msg.ts=" + r.ID("1794632524.647929"): true,
		"msg.user=" + r.ID("U082DRXPMF1"): true, "msg.channel=" + r.ID("C0B4DEFKFCJ"): true, "showCard=true": true,
	}
	for _, s := range got {
		if !want[s] {
			t.Errorf("unexpected %q", s)
		}
		delete(want, s)
	}
	for s := range want {
		t.Errorf("missing %q in %v", s, got)
	}
	if ch := PropChannels(p); len(ch) != 2 || ch[0] != "C0B4DEFKFCJ" {
		t.Errorf("PropChannels = %v, want the channel twice (props and message)", ch)
	}
}

// A run-time attribute keeps an enumeration (data-qa) and tags the rest.
func testAttrRedacted(t *testing.T) {
	r := NewRedactor()
	if got := r.Attr("data-qa", "add_reaction"); got != "add_reaction" {
		t.Errorf("data-qa enumeration redacted: %q", got)
	}
	if got := r.Attr("data-qa-channel-sidebar-channel-id", "C0B4DEFKFCJ"); got != r.ID("C0B4DEFKFCJ") {
		t.Errorf("a channel id attribute: %q", got)
	}
	if got := r.Attr("data-item-key", "general"); got == "general" {
		t.Errorf("an item key kept as is: %q", got)
	}
	if got := r.Attr("data-qa", "Karim's thing"); got == "Karim's thing" {
		t.Errorf("free text in data-qa kept: %q", got)
	}
}

func testReport() *Report {
	return &Report{
		When: time.Date(2026, 11, 14, 5, 12, 33, 0, time.UTC), Version: "v0.31.2", OS: "darwin/arm64",
		Window: image.Pt(1440, 900), Scale: 2, Theme: "aubergine", Font: "lato",
		Page: "c/ch:3fa2b1 (private)", Region: "primary",
		Component: "UnstyledButton", Within: []string{"Reaction", "ReactionBar", "Message"},
		Element: "button.c-button-unstyled.c-reaction.c-reaction--reacted[data-qa=reactji]",
		Classes: []string{"div.c-message_kit__reaction_bar", "div.c-message_kit__message"},
		Rect:    image.Rect(412, 318, 464, 342), Pointer: image.Pt(430, 330),
		IDs: []string{"$key=ts:9c01de", "channelId=ch:3fa2b1"}, Kinds: []string{"ch:3fa2b1 private"},
		Colors: []string{"bg #ffffff", "ink #1d1c1d"}, Exps: []string{"reactions_v2=on"},
	}
}

// The report's text, row by row: what a maintainer reads in #clack.
func testReportText(t *testing.T) {
	want := `Clack inspect report
clack        v0.31.2 · darwin/arm64 · 2026-11-14 05:12:33 UTC
component    UnstyledButton
element      button.c-button-unstyled.c-reaction.c-reaction--reacted[data-qa=reactji]
within       Reaction < ReactionBar < Message
classes      div.c-message_kit__reaction_bar < div.c-message_kit__message
rect         x 412 y 318 w 52 h 24 dp
pointer      430,330 dp
region       primary
page         c/ch:3fa2b1 (private)
ids          $key=ts:9c01de · channelId=ch:3fa2b1
kinds        ch:3fa2b1 private
colors       bg #ffffff · ink #1d1c1d
window       light · aubergine · lato · 1440x900 dp at 2x
experiments  reactions_v2=on
tags         one-way: sha256 with a salt made for this report and thrown away
`
	if got := testReport().Text(); got != want {
		t.Errorf("report text:\n%s\nwant:\n%s", got, want)
	}
	r := testReport()
	r.Component, r.Within, r.Element, r.Classes = "", nil, "", nil
	r.Dark, r.Zoom, r.Version = true, -1, ""
	got := r.Text()
	for _, s := range []string{"component    (no Slack component here)", "window       dark · aubergine · lato · 1440x900 dp at 2x · zoom -1", "clack        dev ·"} {
		if !strings.Contains(got, s) {
			t.Errorf("report without a component, dark, zoomed out, dev build: no %q in\n%s", s, got)
		}
	}
	if strings.Contains(got, "within") || strings.Contains(got, "element ") {
		t.Errorf("empty rows shown:\n%s", got)
	}
}
