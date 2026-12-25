package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gesture"
	"gioui.org/gpu"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache/webptest"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Karim's "stray line" (2026-11-22, #clack 1795380747.235139, Windows
// α.146): on the intro replay's "You're all set" a thin vertical line in
// the ring's colour hung down from the check badge's ring, from its 3
// o'clock point, where ringAt starts and closes its path. These render the
// badge through its pop, ringAt at several radii, widths, scales and
// sub-pixel centres, and the spinner through its whole turn, and fail on
// any drawn pixel off the ring's band, on a stroke outline with a NaN
// point (Gio patch 62: the stroker runs on the CPU, so this holds on every
// backend, whatever its GPU does with NaN), and on a ring not drawn at its
// seam (3 o'clock) or across from it.

// What counts as drawn off a ring: a channel above seamInk, more than
// seamSlack px outside its band (antialiasing and Direct3D's soft edge
// stay within 3). Gio's path coverage is half float on every backend, and
// its stencil sums leave a column of under 1% (up to 23/255 on black)
// under any shape, filled or stroked (a known Gio issue: patch 63 moved
// GL to 32-bit float and was dropped for its frame cost), so the tests
// catch a line from 32/255; should a renderer fall back to 32-bit
// coverage (no column at all), from 16/255.
const seamSlack = 3.0

var coverageOnce sync.Once

// seamInk is the bar for the coverage the renderer used; call it after a
// Render.
func seamInk(t *testing.T) uint8 {
	t.Helper()
	bits := gpu.ClackCoverageBits()
	coverageOnce.Do(func() {
		t.Logf("path coverage: %d-bit float, off-band ink from %d/255", bits, map[bool]int{true: 16, false: 32}[bits == 32])
	})
	if bits == 32 {
		return 16
	}
	return 32
}

// renderRing renders ops, failing what if a stroke outline built for it
// has a NaN point.
func renderRing(t *testing.T, what string, w, h int, ops *op.Ops) *image.RGBA {
	t.Helper()
	before := gpu.ClackStrokeNaNs()
	img := pixeltest.Render(t, w, h, ops)
	if n := gpu.ClackStrokeNaNs() - before; n > 0 {
		t.Errorf("%s: %d stroke outlines with NaN points", what, n)
	}
	return img
}

// linear is an sRGB channel in linear light.
func linear(v uint8) float64 {
	c := float64(v) / 255
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

// bandInk is the ink (in linear light, px²: the brightest channel's) on a
// ring's band, centre c, radius R, half width hw, in the five rows through
// c at 3 o'clock (side 1, the seam) or 9 (side -1).
func bandInk(img *image.RGBA, c f32.Point, R, hw float64, side int) float64 {
	x0 := float64(c.X) + float64(side)*R
	y0 := int(math.Floor(float64(c.Y))) - 2
	var ink float64
	for y := y0; y < y0+5; y++ {
		for x := int(math.Floor(x0 - hw - 1.5)); x < int(math.Ceil(x0+hw+1.5)); x++ {
			p := img.RGBAAt(x, y)
			ink += max(linear(p.R), linear(p.G), linear(p.B))
		}
	}
	return ink
}

// reportDrawn fails what unless the band holds at least 60% of the ink a
// band 2·hw wide of colour alpha a across five rows does, at the seam and
// across from it.
func reportDrawn(t *testing.T, what string, img *image.RGBA, c f32.Point, R, hw, a float64) {
	t.Helper()
	want := 0.6 * 2 * hw * 5 * a
	for _, side := range []int{1, -1} {
		if ink := bandInk(img, c, R, hw, side); ink < want {
			t.Errorf("%s: %.2f px² of ink on the band at %d o'clock, want at least %.2f: the ring isn't drawn there", what, ink, map[int]int{1: 3, -1: 9}[side], want)
		}
	}
}

// seamFrame is an intro frame at now on a w×h window, one device px per
// layout unit.
func seamFrame(ops *op.Ops, w, h int, now time.Time) *introFrame {
	gtx := layout.Context{Ops: ops, Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, h))}
	paint.FillShape(ops, color.NRGBA{A: 0xff}, clip.Rect{Max: image.Pt(w, h)}.Op())
	return &introFrame{gtx: gtx, in: &intro{}, mc: &motionClock{now: now}, now: now, reduced: false, u: 1, sz: image.Pt(w, h)}
}

// offBand lists the drawn pixels (a channel above min) farther than
// slack outside the band [inner, outer] around c, and whether any is.
func offBand(img *image.RGBA, c f32.Point, inner, outer, slack float64, min uint8) []string {
	var out []string
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			p := img.RGBAAt(x, y)
			if p.R <= min && p.G <= min && p.B <= min {
				continue
			}
			d := math.Hypot(float64(x)+0.5-float64(c.X), float64(y)+0.5-float64(c.Y))
			if d < inner-slack || d > outer+slack {
				out = append(out, fmt.Sprintf("(%d,%d) %v at %.1f", x, y, p, d))
			}
		}
	}
	return out
}

func reportOff(t *testing.T, what string, off []string) {
	t.Helper()
	if len(off) > 0 {
		t.Errorf("%s: %d pixels off the ring, first %v", what, len(off), off[:min(4, len(off))])
	}
}

func TestRingSeamCases(t *testing.T) {
	t.Run("RingAt", testRingSeamRingAt)
	t.Run("DoneBadge", testRingSeamDoneBadge)
	t.Run("SpinnerSweep", testRingSeamSpinnerSweep)
	t.Run("CloseByFloatError", testRingSeamCloseByFloatError)
	t.Run("Border", testRingSeamBorder)
}

// ringAt at several radii, widths and pop scales, on sub-pixel centres.
func testRingSeamRingAt(t *testing.T) {
	const w, h = 320, 320
	for _, r := range []float32{6, 12, 20, 44, 52, 88, 104} {
		for _, sw := range []float32{1.6, 2, 2.4, 3} {
			for _, s := range []float32{0.6, 1, 1.18, 1.3} {
				for _, c := range []f32.Point{{X: 160, Y: 160}, {X: 160.37, Y: 159.71}, {X: 159.5, Y: 160.5}} {
					if (r+sw)*s > 150 {
						continue
					}
					var ops op.Ops
					f := seamFrame(&ops, w, h, time.Unix(1_800_000_000, 0))
					st := op.Affine(f32.Affine2D{}.Scale(c, f32.Pt(s, s))).Push(&ops)
					ringAt(f, c, r, color.NRGBA{R: 0xff, A: 0xff}, sw)
					st.Pop()
					what := fmt.Sprintf("ringAt r %g w %g scale %g c %v", r, sw, s, c)
					img := renderRing(t, what, w, h, &ops)
					hw := float64(sw*s) / 2
					R := float64(r * s)
					reportOff(t, what, offBand(img, c, R-hw, R+hw, seamSlack, seamInk(t)))
					reportDrawn(t, what, img, c, R, hw, 1)
				}
			}
		}
	}
}

// The "You're all set" badge through its pop, before its ripple: nothing
// drawn past its ring.
func testRingSeamDoneBadge(t *testing.T) {
	const w, h = 400, 320
	start := time.Unix(1_800_000_000, 0)
	c := f32.Pt(200.5, 147.3) // the beat's sz.Y*0.40 - 20 lands off the pixel grid
	d := float32(88)
	for ms := 120; ms <= 740; ms += 20 {
		now := start.Add(time.Duration(ms) * time.Millisecond)
		var ops op.Ops
		f := seamFrame(&ops, w, h, now)
		e := f.pop(start.Add(msec(80)), 0.6, springBouncy) // the badge's scale, as drawDoneBadge pops it
		f.mc = &motionClock{now: now}
		drawDoneBadge(f, c, d, start, fx{a: 1, s: 1})
		what := fmt.Sprintf("badge at %dms (scale %.3f)", ms, e.s)
		img := renderRing(t, what, w, h, &ops)
		outer := float64(d/2+1.2) * float64(e.s)
		reportOff(t, what, offBand(img, c, 0, outer, seamSlack, seamInk(t)))
		// its ring: radius d/2, 2.4 wide, at 0.9 under the pop's opacity
		reportDrawn(t, what, img, c, float64(d/2*e.s), float64(1.2*e.s), 0.9*float64(min(e.a, 1)))
	}
}

// The spinner (popups.InfiniteSpinner: its track's two half turns and
// its arcs) through a whole 1.2 s turn, every arc sweep: nothing off its
// ring.
func testRingSeamSpinnerSweep(t *testing.T) {
	const w, h = 160, 160
	const d = 96
	o := image.Pt(32, 32)
	start := time.Unix(1_800_000_000, 0)
	for k := 0; k < 120; k++ {
		now := start.Add(time.Duration(k) * 10 * time.Millisecond)
		for _, noMargin := range []bool{false, true} {
			var ops op.Ops
			gtx := layout.Context{Ops: &ops, Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, h))}
			paint.FillShape(&ops, color.NRGBA{A: 0xff}, clip.Rect{Max: image.Pt(w, h)}.Op())
			st := op.Offset(o).Push(&ops)
			popups.InfiniteSpinner(gtx, d, noMargin, color.NRGBA{G: 0xff, A: 0xff}, color.NRGBA{R: 0xff, A: 0xff})
			st.Pop()
			what := fmt.Sprintf("spinner at %dms (noMargin %v)", k*10, noMargin)
			img := renderRing(t, what, w, h, &ops)
			box := float64(100)
			if noMargin {
				box = 78
			}
			rr, hw := float64(d)*35/box, float64(d)*8/box/2
			c := f32.Pt(float32(o.X)+d/2, float32(o.Y)+d/2)
			reportOff(t, what, offBand(img, c, rr-hw, rr+hw, seamSlack, seamInk(t)))
			reportDrawn(t, what, img, c, rr, hw, 0.25) // the track, at .25 (the arcs over it are brighter)
		}
	}
}

// floatShortRing is theme.RingPath's circle with its last arc ending one
// float step from its start in y, on the side whose closing midpoint
// rounds onto the start, and closed: Close adds a line one step long whose
// control point is its end. That's Karim's seam, what MoveTo + ArcTo(2π) +
// Close drew for some centres and radii (ArcTo's pen missing its start),
// built here the same on every architecture; ok is false where c.Y's
// float is odd (both midpoints round onto the pen).
func floatShortRing(ops *op.Ops, c f32.Point, r float32) (spec clip.PathSpec, ok bool) {
	const q = 0.5522847498307936
	k := r * q
	start := f32.Pt(c.X+r, c.Y)
	var pen f32.Point
	for _, dir := range []int{1, -1} {
		p := f32.Pt(start.X, math.Nextafter32(start.Y, float32(math.Inf(dir))))
		if p.Add(start).Mul(.5) == start {
			pen, ok = p, true
			break
		}
	}
	if !ok {
		return clip.PathSpec{}, false
	}
	var p clip.Path
	p.Begin(ops)
	p.MoveTo(start)
	p.CubeTo(f32.Pt(c.X+r, c.Y+k), f32.Pt(c.X+k, c.Y+r), f32.Pt(c.X, c.Y+r))
	p.CubeTo(f32.Pt(c.X-k, c.Y+r), f32.Pt(c.X-r, c.Y+k), f32.Pt(c.X-r, c.Y))
	p.CubeTo(f32.Pt(c.X-r, c.Y-k), f32.Pt(c.X-k, c.Y-r), f32.Pt(c.X, c.Y-r))
	p.CubeTo(f32.Pt(c.X+k, c.Y-r), f32.Pt(c.X+r, c.Y-k), pen)
	p.Close()
	return p.End(), true
}

// A ring whose path closes by a float step (Gio patch 62, on whatever GPU
// runs it): no NaN in its outline, nothing off its band, drawn at its seam.
// The intro's rings no longer close this way (theme.RingPath), but any
// path built from rounded arcs can.
func testRingSeamCloseByFloatError(t *testing.T) {
	const w, h = 320, 320
	n := 0
	for _, c := range []f32.Point{{X: 160, Y: 160}, {X: 159.5, Y: 160.5}, {X: 160.37, Y: 159.71}, {X: 100.25, Y: 120}} {
		for _, r := range []float32{6, 12, 44, 88} {
			for _, sw := range []float32{1.6, 2.4, 3} {
				var ops op.Ops
				f := seamFrame(&ops, w, h, time.Unix(1_800_000_000, 0))
				spec, ok := floatShortRing(&ops, c, r)
				if !ok {
					continue
				}
				n++
				paint.FillShape(f.gtx.Ops, color.NRGBA{R: 0xff, A: 0xff}, clip.Stroke{Path: spec, Width: sw}.Op())
				what := fmt.Sprintf("float-short ring r %g w %g c %v", r, sw, c)
				img := renderRing(t, what, w, h, &ops)
				hw := float64(sw) / 2
				reportOff(t, what, offBand(img, c, float64(r)-hw, float64(r)+hw, seamSlack, seamInk(t)))
				reportDrawn(t, what, img, c, float64(r), hw, 1)
			}
		}
	}
	if n == 0 {
		t.Fatal("no centre whose float is even: nothing tested")
	}
}

func TestConnBannerTextCentredCases(t *testing.T) {
	t.Run("ConnBannerTextCentred", testConnBannerTextCentred)
	t.Run("CSSHighlight", testCSSHighlight)
	t.Run("CSSIndent", testCSSIndent)
	t.Run("CustomCSSFiles", testCustomCSSFiles)
	t.Run("CSSEditorDialog", testCSSEditorDialog)
}

// The banner's text sits in the middle of its pill, level with the button's:
// it drew against the top edge.
func testConnBannerTextCentred(t *testing.T) {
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

// The rail's labels wrap as Slack's 52px tab content does (white-space
// normal, text-align center): at spaces and between CJK characters, the
// Agents & tools label balanced, a word wider than the tab on a line of
// its own (Clack has no hyphenation dictionaries). The tab grows 12px a
// line.
func TestRailLabelLines(t *testing.T) {
	a := &App{th: theme.New(false)}
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	check := func(id, label string, want ...string) {
		t.Helper()
		got := a.railLabelLines(gtx, railTab{id: id, label: label})
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s %q: lines %q, want %q", id, label, got, want)
		}
	}
	check(core.TabDMs, "DMs", "DMs")
	check(core.TabDMs, "Mensajes directos", "Mensajes", "directos") // es-ES
	check(core.TabLater, "Más tarde", "Más tarde")
	check(core.TabPlatform, "Agents & tools", "Agents", "& tools") // text-wrap balance
	check(core.TabPlatform, "Agentes y herramientas", "Agentes y", "herramientas")
	check(core.TabPlatform, "Herramientas", "Herramientas")
	if railTabH(1) != 68 || railTabH(2) != 80 {
		t.Errorf("tab heights %d, %d; want Slack's 68 and 80", railTabH(1), railTabH(2))
	}
	if a.th.Measure(gtx, 11, theme.Bold, "アア") != 2*gtx.Sp(11) {
		t.Log("no full-width CJK face here (the i18n workflow installs fonts-noto-cjk): ja-JP cases skipped")
		return
	}
	check(core.TabActivity, "アクティビティ", "アクティ", "ビティ") // ja-JP: no line starts with ィ
	check(core.TabHome, "ホーム", "ホーム")
}

// quietlyUpper patches every message's text, as a messages plugin's view
// of it (Message Logger, Show Real User).
const quietlyUpper = `(() => {
const TautPlugin = globalThis.TautPlugin
class QuietlyUpper extends TautPlugin {
  static id = 'QuietlyUpper'
  static pluginName = 'Quietly upper (test)'
  static description = 'test: patches the text of every message'
  static authors = ['test']
  static defaultConfig = { enabled: true }
  start() { this.api.messages.patchMessageText((t) => t.replace(/quietly/g, 'QUIETLY')) }
  stop() {}
}
return QuietlyUpper
})()`

// A message arrives while the window shows an animated emoji and nothing
// else lays it out (in the background: no caret). Its row draws the
// message as core has it and asks taut for the plugin's view; the view
// comes a moment later with one Invalidate, whose layout falls inside the
// row's 250 ms viewRefresh. The row re-reads at once because taut's views
// changed (ViewEpoch), and the patched text shows within a few animation
// ticks. It stopped at the throttle, and every frame after was a quiet
// one (an animation tick lays nothing out), until a scrollbar's wake-up
// 1.25 s later or a mouse move. Synthetic data only.
func TestPatchedViewShowsUnderQuietFrames(t *testing.T) {
	fs, err := fakeslack.Start(benchSize)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	name, u := fs.FixtureEmoji()
	path := strings.TrimPrefix(u, fs.URL+"img/")
	data := webptest.Explodes()
	fs.SetImages(func(p string) ([]byte, string, bool) {
		if p == path {
			return data, "image/png", true // a WebP behind a .png URL, as Slack serves :explodes:
		}
		return nil, "", false
	})
	e := benchStart(t, fs)
	e.waitReady()
	e.until("Taut", 60*time.Second, func() bool { return e.a.Taut() != nil })
	tt := e.a.Taut()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	id, err := tt.Import(ctx, []byte(quietlyUpper), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.SetEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	e.until("the messages slice patched", 20*time.Second, func() bool { return tt.SlicePatched("messages") })
	wake := make(chan struct{}, 1)
	onAnimRepaint(e.perfEnv, func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	ch := fakeslack.BenchChannelID
	e.openChannel(ch)
	e.settle(500 * time.Millisecond)
	self := e.a.Core().Self().ID
	post := func(text string) string {
		ts, ev := fs.PostQuiet(ch, self, text)
		b, _ := json.Marshal(ev)
		chJSON, _ := json.Marshal(ch)
		e.a.data.core.Inject(slack.Event{Type: "message", Channel: chJSON, Raw: b})
		return ts
	}
	post("boom :" + name + ": boom")
	e.toBottom()
	e.until("the emoji playing", 20*time.Second, func() bool { return e.a.images.Stats().Players > 0 })
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(-100, -100)}) // off the window
	// in the background: no caret blinks, only the emoji's ticks
	e.blur()
	e.settle(800 * time.Millisecond)
	e.frame()
	askedAt, asked := e.r.WakeupTime()
	rowText := func(ts string) string {
		if c := e.a.convos[ch+"/"]; c != nil {
			if l, ok := c.list.(channelList); ok {
				return l.RowText(ts)
			}
		}
		return ""
	}

	ts := post("this one arrives quietly")
	t0 := time.Now()
	var shown time.Duration
	quiet := 0
	for dl := t0.Add(2 * time.Second); time.Now().Before(dl) && shown == 0; {
		var due <-chan time.Time
		if asked {
			due = time.After(max(time.Until(askedAt), 0))
		}
		select {
		case <-wake:
		case <-due:
		case <-time.After(time.Until(dl)):
			continue
		}
		if e.quietFrame(asked, askedAt) {
			quiet++
		}
		askedAt, asked = e.r.WakeupTime()
		if strings.Contains(rowText(ts), "QUIETLY") {
			shown = time.Since(t0)
		}
	}
	t.Logf("the patched text showed after %v (%d quiet frames before)", shown, quiet)
	if shown == 0 || shown > 600*time.Millisecond {
		t.Errorf("with only the emoji's ticks after it, the new message's row drew %q; want the plugin's text within ~300 ms (showed after %v)", rowText(ts), shown)
	}
}

// A border is as thick round its corners as along its sides, under a clip
// at its box (every Clickable's). It was a stroke centred on the edge,
// whose outer half that clip cut off the sides only.
func testRingSeamBorder(t *testing.T) {
	const W, H = 120, 80
	r := image.Rect(10, 10, 110, 70)
	white := color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	light := slickColors{otlHgl: white, otlPry: white, otlTer: white}
	for _, c := range []struct {
		name   string
		rad, w int
		draw   func(ops *op.Ops)
	}{
		{name: "1px", rad: 12, w: 1},
		{name: "4px", rad: 16, w: 4},
		{name: "square", rad: 0, w: 2},
		{name: "selected theme card", rad: 12, w: 2, draw: func(ops *op.Ops) {
			themeCardBorder(ttContext(ops, image.Pt(W, H)), r, 12, true, false, light)
		}},
	} {
		var ops op.Ops
		paint.FillShape(&ops, color.NRGBA{A: 0xff}, clip.Rect{Max: image.Pt(W, H)}.Op())
		st := clip.Rect(r).Push(&ops)
		if c.draw != nil {
			c.draw(&ops)
		} else {
			theme.Border(ttContext(&ops, image.Pt(W, H)), r, c.rad, c.w, white)
		}
		st.Pop()
		img := pixeltest.Render(t, W, H, &ops)
		ink := 0.0
		bad := 0
		for y := range H {
			for x := range W {
				got := linear(img.RGBAAt(x, y).R)
				ink += got
				// the pixel centre's depth inside the rounded outline
				qx := math.Abs(float64(x)+.5-60) - (50 - float64(c.rad))
				qy := math.Abs(float64(y)+.5-40) - (30 - float64(c.rad))
				depth := float64(c.rad) - math.Hypot(max(qx, 0), max(qy, 0)) - min(max(qx, qy), 0)
				outside := depth < -1 || depth > float64(c.w)+1
				solid := depth > .75 && depth < float64(c.w)-.75
				if (outside && got > .05) || (solid && got < .9) {
					bad++
				}
			}
		}
		area := func(w, h, rad float64) float64 { return w*h - (4-math.Pi)*rad*rad }
		w := float64(c.w)
		want := area(100, 60, float64(c.rad)) - area(100-2*w, 60-2*w, max(0, float64(c.rad)-w))
		if bad > 0 || math.Abs(ink-want) > .04*want {
			t.Errorf("%s: %d pixels off a %dpx ring, ink %.0f want %.0f", c.name, bad, c.w, ink, want)
		}
		for _, side := range [][2]image.Point{
			{{X: 60, Y: 10}, {Y: 1}}, {{X: 60, Y: 69}, {Y: -1}}, {{X: 10, Y: 40}, {X: 1}}, {{X: 109, Y: 40}, {X: -1}},
		} {
			n := 0
			for p := side[0]; img.RGBAAt(p.X, p.Y).R > 0x80; p = p.Add(side[1]) {
				n++
			}
			if n != c.w {
				t.Errorf("%s: side at %v is %dpx, want %d", c.name, side[0], n, c.w)
			}
		}
	}
}

func testCSSHighlight(t *testing.T) {
	src := `/* note */
@media (min-width: 10px) {
  a:hover, .c-x #abc { color: #fff; background: rgb(1, 2, 3) !important; content: "x;{"; margin: 2px }
}`
	d := parseCSSDoc(src)
	r := []rune(src)
	got := map[string]cssKind{}
	for _, line := range d.spans {
		for _, s := range line {
			got[string(r[s.start:s.end])] = s.kind
		}
	}
	for tok, want := range map[string]cssKind{
		"note": cssComment, "@media": cssAtRule, "a:hover,": cssSelector, "#abc": cssSelector,
		"color": cssProperty, "#fff": cssColor, "rgb(1,": cssColor, "!important": cssImportant,
		`"x;{"`: cssString, "2px": cssValue, "{": cssText,
	} {
		if k, ok := got[tok]; !ok || k != want {
			t.Errorf("%q: kind %d (found %v), want %d", tok, k, ok, want)
		}
	}
	for src, want := range map[string]string{
		"":                           "0 rules",
		"a { b: c }":                 "1 rule",
		"@media x {\n a{}\n b{}\n}":  "2 rules",
		"a {\n  b: c;\n":             "Line 1: unclosed {",
		"a { }\n}":                   "Line 2: unmatched }",
		"a { b: \"c }":               "Line 1: unclosed string",
		"a { }\n/* x":                "Line 2: unclosed comment",
		"a {\n  color red;\n}":       "Line 2: expected : after the property name",
		"a { content: 'x\n' ; }":     "Line 1: unclosed string",
		".a::after { content: '}' }": "1 rule",
	} {
		if s := parseCSSDoc(src).status(); s != want {
			t.Errorf("%q: %q, want %q", src, s, want)
		}
	}
}

func testCSSIndent(t *testing.T) {
	apply := func(src string, lo, hi int, back bool) (string, int, int) {
		r := []rune(src)
		from, to, repl, a, b := cssTab(r, lo, hi, back)
		return string(r[:from]) + repl + string(r[to:]), a, b
	}
	for _, c := range []struct {
		src    string
		lo, hi int
		back   bool
		want   string
		a, b   int
	}{
		{"ab", 1, 1, false, "a  b", 3, 3},
		{"a\nb\nc", 0, 3, false, "  a\n  b\nc", 0, 7},
		{"  a\n  b", 0, 7, true, "a\nb", 0, 3},
		{"x\n    a", 7, 7, true, "x\n  a", 5, 5},
		{"a", 0, 0, true, "a", 0, 0},
	} {
		if got, a, b := apply(c.src, c.lo, c.hi, c.back); got != c.want || a != c.a || b != c.b {
			t.Errorf("Tab %q [%d,%d] back %v: %q [%d,%d], want %q [%d,%d]", c.src, c.lo, c.hi, c.back, got, a, b, c.want, c.a, c.b)
		}
	}
	for _, c := range []struct{ typed, indent, closing string }{
		{"a {\n", "  ", ""},
		{"a {\n}", "  ", "\n"},
		{"  b: c;\n", "  ", ""},
		{"  @x {\n}", "    ", "\n  "},
	} {
		at := strings.LastIndex(c.typed, "\n") + 1
		indent, closing := cssNewlineIndent([]rune(c.typed), at)
		if indent != c.indent || closing != c.closing {
			t.Errorf("Enter after %q: %q %q, want %q %q", c.typed[:at-1], indent, closing, c.indent, c.closing)
		}
	}
}

func testCustomCSSFiles(t *testing.T) {
	file := func(id, css string) *cssFile { return &cssFile{id: id, css: css} }
	ids := func(fs []cssFile) string {
		var s []string
		for _, f := range fs {
			s = append(s, f.id)
		}
		if len(fs) > 0 {
			s = append(s, "shows "+fs[preferredCSSFile(fs)].id)
		}
		return strings.Join(s, ", ")
	}
	for _, c := range []struct {
		slick, taut *cssFile
		want        string
	}{
		{file("slick", ""), file("taut", " \n"), "slick, shows slick"},
		{file("slick", ""), file("taut", "a{}"), "slick, taut, shows taut"},
		{file("slick", "a{}"), file("taut", "b{}"), "slick, taut, shows slick"},
		{nil, file("taut", ""), "taut, shows taut"},
		{nil, nil, ""},
	} {
		if got := ids(customCSSFiles(c.slick, c.taut)); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}

// The dialog in the whole window: Tab and Enter edit the CSS (a dialog
// otherwise takes Tab to move the focus), and each user.css is saved to
// its own file.
func testCSSEditorDialog(t *testing.T) {
	var d *cssDialog
	cssDialogTap = func(v *cssDialog) { d = v }
	t.Cleanup(func() { cssDialogTap = nil })
	e := newSVIn(t, "")
	if err := e.a.Taut().SetUserCSS(".old { }"); err != nil {
		t.Fatal(err)
	}
	e.a.openCSSEditor()
	if d == nil || len(d.files) != 2 || d.files[d.cur].id != "taut" {
		t.Fatalf("want both files, Taut's shown: %+v", d)
	}
	frames := func() {
		for range 4 {
			e.frame()
		}
	}
	d.cur, d.focus = 0, true
	frames()
	ed := &d.eds[0].ed
	if len(d.eds[0].region(0, 0)) == 0 {
		t.Fatal("an empty editor has no line to put its number and caret on")
	}
	press := func(name key.Name, mods key.Modifiers) {
		e.rt.Queue(key.Event{Name: name, Modifiers: mods, State: key.Press})
		frames()
	}
	ed.Insert("a {")
	press(key.NameReturn, 0)
	ed.Insert("b: c;")
	press(key.NameReturn, 0)
	press(key.NameTab, 0)
	if got, want := ed.Text(), "a {\n  b: c;\n    "; got != want {
		t.Fatalf("after Enter and Tab: %q, want %q", got, want)
	}
	press(key.NameTab, key.ModShift)
	ed.Insert("}")
	const want = "a {\n  b: c;\n  }"
	if got := ed.Text(); got != want {
		t.Fatalf("after Shift+Tab: %q, want %q", got, want)
	}
	e.until(10*time.Second, "autosave", func() bool { return e.s.UserCSS() == want && d.state() == "Saved" })
	if b, err := os.ReadFile(filepath.Join(e.s.Dir(), "user.css")); err != nil || string(b) != want {
		t.Fatalf("Slick's user.css: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(e.a.Taut().Dir(), "user.css")); err != nil || string(b) != ".old { }" {
		t.Fatalf("Taut's user.css changed: %q %v", b, err)
	}

	// Plugins > Appearance's link lands on Themes with the same editor open
	e.a.dismissTop()
	frames()
	d = nil
	pm := &prefsModal{a: e.a, clicks: map[string]*widget.Clickable{}}
	pm.pluginsPage().openScreen("appearance")
	pm.taut.openCustomCSS()
	if pm.section != themesTabID || d == nil || d.files[0].css != want {
		t.Fatalf("Appearance's link: section %q, dialog %+v", pm.section, d)
	}
}

// Middle-click autoscroll (Gio patch 15) in Clack's own frame: App.frame
// runs the window's Autoscroller around the layout, so a middle press over
// a channel's messages or the sidebar scrolls it while the button is held,
// a click leaves it on until the next key or click, and it stops cleanly.
// The router tests of the gesture itself are in internal/ui/autoscroll.
func TestAutoscrollInClack(t *testing.T) {
	gesture.SetAutoscroll(true) // Windows' default, on any test runner
	t.Cleanup(func() { gesture.SetAutoscroll(runtime.GOOS == "windows") })
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.size = image.Pt(1200, 520) // short enough that the sidebar overflows too
	e.waitReady()
	ch := fs.ChannelIDs()[2]
	e.openChannel(ch)
	e.until("history", 20*time.Second, func() bool { return e.loadedMessages(ch) > 30 })
	e.settle(500 * time.Millisecond)
	// mid-channel, so there is room both ways (it may open at the top of
	// what's loaded): the bottom, then 1200px up
	for i := 0; i < 40; i++ {
		e.scroll(e.listPoint(), 400)
		e.frame()
	}
	for i := 0; i < 4; i++ {
		e.scroll(e.listPoint(), -300)
		e.frame()
	}
	e.settle(300 * time.Millisecond)

	rows := func() map[string]int {
		c := e.a.convos[ch+"/"]
		if c == nil {
			return nil
		}
		l, ok := c.list.(channelList)
		if !ok {
			return nil
		}
		m := map[string]int{}
		for _, r := range l.VisibleRows() {
			m[r.Key] = r.Y
		}
		return m
	}
	pt := func(p image.Point) f32.Point { return f32.Pt(float32(p.X), float32(p.Y)) }
	ev := func(k pointer.Kind, p image.Point, b pointer.Buttons) {
		e.r.Queue(pointer.Event{Kind: k, Source: pointer.Mouse, Position: pt(p), Buttons: b, Time: time.Since(e.start)})
	}
	// run draws frames for d and returns how far the messages moved,
	// summed frame by frame (in a short window a fast scroll leaves no
	// row on screen in both ends' snapshots)
	run := func(d time.Duration) (moved int) {
		prev := rows()
		for dl := time.Now().Add(d); time.Now().Before(dl); {
			e.frame()
			cur := rows()
			moved += movedBetween(prev, cur)
			prev = cur
			time.Sleep(time.Second / 60)
		}
		return moved
	}
	as := &e.a.autoscroll
	// start presses the middle button at the first of pts where it starts
	// autoscroll (a link under the pointer rightly doesn't), and leaves it
	// held there.
	start := func(what string, pts ...image.Point) image.Point {
		t.Helper()
		for _, p := range pts {
			ev(pointer.Move, p, 0)
			ev(pointer.Press, p, pointer.ButtonTertiary)
			e.frame()
			if as.Active() {
				return p
			}
			ev(pointer.Release, p, 0)
			e.frame()
		}
		t.Fatalf("a middle press over %s (at %v) started no autoscroll", what, pts)
		return image.Point{}
	}
	lp := e.listPoint()
	candidates := []image.Point{lp, lp.Add(image.Pt(0, 37)), lp.Add(image.Pt(0, -41)), image.Pt(e.size.X-60, lp.Y)}

	// held: 120 dp above the origin scrolls toward older messages
	p := start("the messages", candidates...)
	ev(pointer.Move, p.Sub(image.Pt(0, 120)), pointer.ButtonTertiary)
	e.frame()
	if c := e.r.Cursor(); c != pointer.CursorNorthPanning {
		t.Errorf("cursor while scrolling up: %v, want NorthPanning", c)
	}
	moved := run(400 * time.Millisecond)
	t.Logf("held 120dp above for 400ms: the messages moved %dpx (Chromium's speed there: %.0f px/s)", moved, gesture.AutoscrollSpeed(120))
	if moved > -100 {
		t.Errorf("the messages moved %dpx in 400ms, want well over 100px toward older ones", moved)
	}
	ev(pointer.Release, p.Sub(image.Pt(0, 120)), 0)
	e.frame()
	if as.Active() {
		t.Fatalf("still running after releasing the held button")
	}
	if m := run(150 * time.Millisecond); m != 0 {
		t.Errorf("the messages kept moving (%dpx) after the release", m)
	}

	// clicked: on until Escape, which goes no further
	route := e.a.router.Current()
	p = start("the messages", candidates...)
	ev(pointer.Release, p, 0)
	e.frame()
	if !as.Toggled() {
		t.Fatalf("a middle click left it toggled %v, active %v; want toggled", as.Toggled(), as.Active())
	}
	ev(pointer.Move, p.Add(image.Pt(0, 80)), 0)
	if m := run(300 * time.Millisecond); m <= 0 {
		t.Errorf("toggled, 80dp below: the messages moved %dpx, want toward newer ones", m)
	}
	e.r.Queue(key.Event{Name: key.NameEscape, State: key.Press}, key.Event{Name: key.NameEscape, State: key.Release})
	e.frame()
	if as.Active() {
		t.Fatalf("Escape didn't stop it")
	}
	if e.a.router.Current() != route || len(e.a.overlays) != 0 {
		t.Errorf("the Escape that stopped it did something else (route %v, %d overlays)", e.a.router.Current(), len(e.a.overlays))
	}
	ev(pointer.Move, p, 0) // back over the origin

	// the sidebar
	sbX := e.a.px(int(theme.RailW)) + e.a.px(60)
	y0 := e.a.sidebar.list.Position
	sb := start("the sidebar", image.Pt(sbX, e.size.Y/2), image.Pt(sbX, e.size.Y/2+30))
	ev(pointer.Move, sb.Add(image.Pt(0, 100)), pointer.ButtonTertiary)
	run(300 * time.Millisecond)
	ev(pointer.Release, sb.Add(image.Pt(0, 100)), 0)
	e.frame()
	y1 := e.a.sidebar.list.Position
	if y1.First < y0.First || (y1.First == y0.First && y1.Offset <= y0.Offset) {
		t.Errorf("the sidebar didn't scroll down: %+v → %+v", y0, y1)
	}
	if as.Active() {
		t.Errorf("still running after the release")
	}
}

// Karim, 2026-11-22 (α.143): one sender drawn with two pictures. Slack's
// members go stale and are fetched again (core/member_fresh.go): after a
// restart nothing is fresh, so the first view to draw a member the
// offline store held asks users/info for them with that copy's updated
// stamp, and a picture they changed while Clack was closed replaces the
// old one in every row. Clack drew the offline store's copy for good.
// Synthetic: the in-repo fake's members.

const restartPic = "https://avatars.invalid/changed-while-closed-72.png"

func TestAvatarAfterRestartLikeSlack(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	home := freezeHome(t)
	ch := fs.ChannelIDs()[0]

	// session 1: a member with a full profile posted before it started
	// (a quiet post after the boot shows only on the 20 s poll); their
	// row draws them
	poster := fakeslack.ProfileID
	ts, _ := fs.PostQuiet(ch, poster, "a synthetic message before the restart")
	e := startEnv(t, fs, home)
	e.waitReady()
	e.openChannel(ch)
	e.toLatest()
	rowAvatar := func(e *perfEnv) string {
		if cv := e.channelView(ch); cv != nil {
			for _, s := range cv.Senders() {
				if s.TS == ts {
					return s.Avatar
				}
			}
		}
		return ""
	}
	e.until("the poster's row", 20*time.Second, func() bool { return rowAvatar(e) != "" })
	before := rowAvatar(e)
	<-e.a.data.stop()
	e.shutdown()

	// while Clack is closed they change their picture
	if _, ok := fs.EditMember(poster, func(u *slack.User) {
		u.Profile.Image24, u.Profile.Image32, u.Profile.Image48, u.Profile.Image72 = restartPic, restartPic, restartPic, restartPic
		u.Profile.Image192, u.Profile.Image512 = restartPic, restartPic
		u.Profile.AvatarHash = "a1a1a1a1a1a1"
	}); !ok {
		t.Fatal("the fake has no such member")
	}
	var mu sync.Mutex
	var stamps []int64
	fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
		if method == "edge/users/info" {
			var up map[string]int64
			_ = json.Unmarshal(body["updated_ids"], &up)
			if st, ok := up[poster]; ok {
				mu.Lock()
				stamps = append(stamps, st)
				mu.Unlock()
			}
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetEdgeHook(nil) })

	// session 2: the offline store's copy, then the member as they are
	e2 := startEnv(t, fs, home)
	e2.waitReady()
	if u, ok := e2.a.Core().S.RawUser(poster); !ok || u.Updated != fakeslack.FakeUpdated {
		t.Fatalf("the restart doesn't start from the offline store's copy of %s (%v, %+v): the case tests nothing", poster, ok, u)
	}
	e2.openChannel(ch)
	e2.toLatest()
	e2.until("the poster's new picture", 20*time.Second, func() bool {
		av := rowAvatar(e2)
		return av != "" && av != before && strings.Contains(av, "changed-while-closed")
	})
	mu.Lock()
	defer mu.Unlock()
	conditional := false
	for _, st := range stamps {
		conditional = conditional || st == fakeslack.FakeUpdated
	}
	if !conditional {
		t.Errorf("users/info asked for %s with stamps %v; Slack's refetch sends the held copy's updated (%d)", poster, stamps, fakeslack.FakeUpdated)
	}
}
