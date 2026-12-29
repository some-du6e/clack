package imgcache

import (
	"fmt"
	"image"
	"math/rand"
	"testing"

	xdraw "golang.org/x/image/draw"

	"github.com/some-du6e/clack/internal/imgcache/internal/budget"
)

// scaleSizes are canvases and the sizes they are drawn at: a GIF at Slack's
// inline size, one a little smaller than its canvas, an emoji and an avatar,
// one drawn larger, and the edges (a pixel wide, a pixel drawn).
var scaleSizes = [][2]image.Point{
	{{480, 270}, {360, 202}}, {{250, 141}, {249, 140}}, {{498, 281}, {360, 203}},
	{{128, 128}, {72, 72}}, {{64, 64}, {44, 44}}, {{37, 53}, {36, 36}},
	{{22, 22}, {48, 48}}, {{1, 90}, {1, 60}}, {{90, 1}, {60, 1}}, {{3, 3}, {1, 1}}, {{2, 2}, {5, 7}},
}

// scaleSource is a w×h canvas as GIF frames leave them: hard edges, flat
// areas and noise, some of it transparent (premultiplied).
func scaleSource(sz image.Point, opaque bool) *image.RGBA {
	m := image.NewRGBA(image.Rectangle{Max: sz})
	rnd := rand.New(rand.NewSource(int64(sz.X*1000 + sz.Y)))
	for y := range sz.Y {
		for x := range sz.X {
			a := 255
			if !opaque && (x/5+y/3)%3 == 0 {
				a = rnd.Intn(256)
			}
			for c := range 3 {
				v := (x*7 + y*3*c) % 256
				switch (x/8 + y/8) % 3 {
				case 0:
					v = 255
				case 1:
					v = rnd.Intn(256)
				}
				m.Pix[m.PixOffset(x, y)+c] = byte(v * a / 255)
			}
			m.Pix[m.PixOffset(x, y)+3] = byte(a)
		}
	}
	return m
}

// bilinear draws what x/image's ApproxBiLinear did, to within the rounding,
// keeps opaque opaque and premultiplied premultiplied, reads and writes only
// its rectangles, and allocates nothing.
func TestBilinear(t *testing.T) {
	for _, sz := range scaleSizes {
		for _, opaque := range []bool{true, false} {
			t.Run(fmt.Sprintf("%v to %v, opaque %v", sz[0], sz[1], opaque), func(t *testing.T) {
				src := scaleSource(sz[0], opaque)
				want, got := image.NewRGBA(image.Rectangle{Max: sz[1]}), image.NewRGBA(image.Rectangle{Max: sz[1]})
				xdraw.ApproxBiLinear.Scale(want, want.Rect, src, src.Rect, xdraw.Src, nil)
				sc, bud := new(frameScaler), budget.NewLocal(1<<20)
				if err := sc.bilinear(got, src, bud); err != nil {
					t.Fatal(err)
				}
				worst, sum := 0, 0
				for i := range got.Pix {
					d := int(got.Pix[i]) - int(want.Pix[i])
					sum += d
					worst = max(worst, d, -d)
				}
				if worst > 2 {
					t.Errorf("up to %d levels from ApproxBiLinear, want 2 at most", worst)
				}
				if mean := float64(sum) / float64(len(got.Pix)); mean < -0.6 || mean > 0.6 {
					t.Errorf("%.2f levels lighter than ApproxBiLinear on average", mean)
				}
				for i := 0; i < len(got.Pix); i += 4 {
					p := got.Pix[i : i+4]
					if opaque && p[3] != 255 {
						t.Fatalf("pixel %d of an opaque picture has alpha %d", i/4, p[3])
					}
					if max(p[0], p[1], p[2]) > p[3] {
						t.Fatalf("pixel %d is %v: a channel past its alpha", i/4, p)
					}
				}

				// the same inside larger images, whose other pixels stay
				big := image.NewRGBA(image.Rect(-3, -2, sz[0].X+4, sz[0].Y+5))
				xdraw.Draw(big, src.Rect, src, image.Point{}, xdraw.Src)
				out := image.NewRGBA(image.Rect(-2, -3, sz[1].X+3, sz[1].Y+2))
				for i := range out.Pix {
					out.Pix[i] = 0x5a
				}
				if err := sc.bilinear(out.SubImage(got.Rect).(*image.RGBA), big.SubImage(src.Rect).(*image.RGBA), bud); err != nil {
					t.Fatal(err)
				}
				for y := out.Rect.Min.Y; y < out.Rect.Max.Y; y++ {
					for x := out.Rect.Min.X; x < out.Rect.Max.X; x++ {
						p := out.Pix[out.PixOffset(x, y):][:4]
						w := []byte{0x5a, 0x5a, 0x5a, 0x5a}
						if (image.Point{X: x, Y: y}).In(got.Rect) {
							w = got.Pix[got.PixOffset(x, y):][:4]
						}
						if string(p) != string(w) {
							t.Fatalf("(%d,%d) inside a larger image is %v, want %v", x, y, p, w)
						}
					}
				}
				if n := testing.AllocsPerRun(3, func() { _ = sc.bilinear(got, src, bud) }); n != 0 && sz[0].X > 1 {
					t.Errorf("%.0f allocations a frame", n)
				}
			})
		}
	}
}

func BenchmarkBilinear(b *testing.B) {
	src := scaleSource(image.Pt(480, 270), true)
	dst := image.NewRGBA(image.Rect(0, 0, 360, 202))
	b.Run("bilinear", func(b *testing.B) {
		sc, bud := new(frameScaler), budget.NewLocal(1<<20)
		for range b.N {
			if err := sc.bilinear(dst, src, bud); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("ApproxBiLinear", func(b *testing.B) {
		for range b.N {
			xdraw.ApproxBiLinear.Scale(dst, dst.Rect, src, src.Rect, xdraw.Src, nil)
		}
	})
}
