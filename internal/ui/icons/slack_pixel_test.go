package icons

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// TestIconsMatchSlack draws Clack's icons through Gio's GPU renderer and
// compares them with Slack's own SVG glyphs rasterized the way Chrome does
// (exact area coverage, blended in sRGB), at the composer's 18dp in Slack's
// dark (#b9babd on #222529) and light (#454447 on #f8f8f8) toolbar inks,
// at 1x and 2x. Ink is Σ(pixel-bg)/(ink-bg) on the green channel, so a
// stroke that is too heavy or too thin, or a glyph drawn smaller, shows up
// whatever its shape; shape is the L1 distance between the two normalized
// ink maps.
//
// Every icon in slackRef is held to its Slack glyph, every icon in fontRef
// to its glyph of Slack's icon font and every icon in inlineRef to the
// shapes it names: ink within inkTol (6% at 2x, 10% at 1x) and shape
// within shapeTol in both inks at both scales. Every icon name the code
// uses (TestIconRefsExist's scan, the -filled variants the rail and tabs
// draw when selected, Block Kit's icon_button names) must be in one of
// those or in clackOwn.
//
// Slack's glyphs aren't in the repo: CI downloads the icon set the public
// web client ships (the Iconify JSON slack-datamine-plus extracts, see the
// icon-shots workflow) and points CLACK_SLACK_ICONS at it, and dumps the
// glyphs of the CDN's icon font the same way (CLACK_SLACK_ICON_FONT,
// keyed by hex codepoint; .github/scripts/slack_icon_font.py). ICON_SHOTS_DIR
// gets a contact sheet per ink and scale (each cell: Slack left, Clack
// right, the name and Clack's ink ratio below, red when out of tolerance)
// and icons-vs-slack.tsv with every measurement.
func TestIconsMatchSlack(t *testing.T) {
	path := os.Getenv("CLACK_SLACK_ICONS")
	if path == "" {
		t.Skip("CLACK_SLACK_ICONS (Slack's icons.json) not set; the icon-shots workflow sets it")
	}
	set := readIconSet(t, path)
	fontPath := os.Getenv("CLACK_SLACK_ICON_FONT")
	if fontPath == "" {
		t.Fatal("CLACK_SLACK_ICON_FONT (Slack's icon font glyphs, slack_icon_font.py's JSON) not set; the icon-shots workflow sets it")
	}
	font := readIconSet(t, fontPath)
	var cases []iconCase
	for n, sn := range slackRef {
		body, ok := set[sn]
		if !ok {
			t.Errorf("%s: Slack's set has no %q", n, sn)
			continue
		}
		cases = append(cases, iconCase{n, sn, body})
	}
	for n, cp := range fontRef {
		body, ok := font[fmt.Sprintf("%04x", cp)]
		if !ok {
			t.Errorf("%s: Slack's icon font has no U+%04X", n, cp)
			continue
		}
		cases = append(cases, iconCase{n, fmt.Sprintf("U+%04X", cp), body})
	}
	for n, r := range inlineRef {
		cases = append(cases, iconCase{n, r.src, r.body})
	}
	sort.Slice(cases, func(i, j int) bool { return cases[i].name < cases[j].name })
	inks := []struct {
		name   string
		fg, bg color.NRGBA
	}{
		{"dark", nrgb(0xb9babd), nrgb(0x222529)},
		{"light", nrgb(0x454447), nrgb(0xf8f8f8)},
	}
	const size = 18
	shots := os.Getenv("ICON_SHOTS_DIR")
	tsv := []string{"icon\tslack\tink\tscale\tratio\tshape"}
	worst := map[string]float64{}
	for _, ink := range inks {
		for _, scale := range []int{1, 2} {
			px := size * scale
			var cells []sheetCell
			var lines []string
			for _, c := range cases {
				n, sn := c.name, c.ref
				if !Has(n) {
					t.Errorf("%q is held to %s but isn't registered", n, sn)
					continue
				}
				ref := slackRaster(t, c.body, px, ink.fg, ink.bg)
				got := clackRaster(t, n, px, scale, ink.fg, ink.bg)
				ratio := inkOf(got, ink.fg, ink.bg) / inkOf(ref, ink.fg, ink.bg)
				shape := shapeDiff(ref, got, ink.fg, ink.bg)
				tol := inkTol[scale-1]
				if scale == 1 && phase1x[n] > tol {
					tol = phase1x[n]
				}
				if scale == 2 && phase2x[n] > tol {
					tol = phase2x[n]
				}
				bad := math.Abs(ratio-1) > tol || shape > shapeTol
				if bad {
					t.Errorf("%s %dx %s: ink %.3f of Slack's %s, shape %.2f (want ink within %.0f%%, shape ≤ %.2f)", ink.name, scale, n, ratio, sn, shape, tol*100, shapeTol)
				}
				worst[n] = max(worst[n], math.Abs(ratio-1))
				lines = append(lines, fmt.Sprintf("%-20s %-28s ink %.3f shape %.2f", n, sn, ratio, shape))
				tsv = append(tsv, fmt.Sprintf("%s\t%s\t%s\t%d\t%.3f\t%.3f", n, sn, ink.name, scale, ratio, shape))
				cells = append(cells, sheetCell{n, ref, got, ratio, bad})
			}
			t.Logf("%s %dx (Clack/Slack):\n%s", ink.name, scale, strings.Join(lines, "\n"))
			if shots != "" {
				writeSheet(t, filepath.Join(shots, fmt.Sprintf("icons-vs-slack-%s-%dx.png", ink.name, scale)), cells, px, ink.fg, ink.bg)
			}
		}
	}
	if shots != "" {
		if err := os.WriteFile(filepath.Join(shots, "icons-vs-slack.tsv"), []byte(strings.Join(tsv, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Every SvgIcon keeps Slack's parts and holes: drawn at 4x (72px) in
	// each ink, Slack's glyph and Clack's have as many 8-connected parts
	// of ink and 4-connected holes in them, a pixel ink when at least half
	// inked. Ink and shape can't see a dropped piece or a hole opened to
	// the outside (the apple without its leaf passed both, and an Android
	// eye leaking out of the head), or a stroke's loop wound against its
	// lines (pdf-file's: see TestStrokeLoopsWound). A part a pixel from
	// another can touch it at one threshold and not at the next, so
	// Clack's counts may match at 0.35, 0.5 or 0.65. The font's and the
	// inline glyphs keep the ink and shape checks only.
	for _, c := range cases {
		if _, ok := slackRef[c.name]; !ok || !Has(c.name) { // unregistered: reported above
			continue
		}
		for _, ink := range inks {
			want := inkTopo(slackRaster(t, c.body, 4*size, ink.fg, ink.bg), ink.fg, ink.bg, 0.5)
			got := clackRaster(t, c.name, 4*size, 4, ink.fg, ink.bg)
			var seen []glyphTopo
			for _, th := range []float64{0.35, 0.5, 0.65} {
				if tp := inkTopo(got, ink.fg, ink.bg, th); tp != want {
					seen = append(seen, tp)
					continue
				}
				seen = nil
				break
			}
			if seen != nil {
				t.Errorf("%s 4x %s: Slack's %s has %d parts and %d holes, Clack's %+v (ink at least 0.35, 0.5, 0.65)", ink.name, c.name, c.ref, want.parts, want.holes, seen)
			}
		}
	}
	var far []string
	for _, c := range cases {
		if worst[c.name] > 0.05 {
			far = append(far, fmt.Sprintf("%s %.1f%%", c.name, worst[c.name]*100))
		}
	}
	t.Logf("%d icons against Slack's; ink off by more than 5%% anywhere: %s", len(cases), strings.Join(far, ", "))
}

// iconCase is one icon TestIconsMatchSlack holds: its Clack name, what it
// is held to (a Slack icon name, a codepoint, a source) and that
// reference's Iconify body.
type iconCase struct{ name, ref, body string }

// readIconSet reads an Iconify JSON's bodies by name.
func readIconSet(t *testing.T, path string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var set struct {
		Icons map[string]struct{ Body string } `json:"icons"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatal(err)
	}
	out := make(map[string]string, len(set.Icons))
	for n, b := range set.Icons {
		out[n] = b.Body
	}
	return out
}

// The tolerances TestIconsMatchSlack holds every slackRef icon to. Ink
// is held to 6% at 2x, where it measures the drawing. At 1x (18px) the
// pixel phase of each line and Gio's linear-light blending against
// Chrome's sRGB move ink by up to ~9% whatever the shape: quote (drawn on
// Slack's centrelines since the emoji-tabs work) reads 0.938 in dark at
// 1x and 0.996 at 2x, bookmark 0.908 and 0.984, plus-filled 1.097 in
// light at 1x and 1.007 at 2x, all within 1% of Slack's geometry when both
// are rasterized Chrome's way. So 1x gets 10%.
var inkTol = [2]float64{0.10, 0.06} // 1x, 2x

// phase1x widens the 1x ink tolerance for an icon whose edges sit almost
// on the 18px pixel grid, where Gio's StrokeGamma (the +0.23 px a light
// stroke is widened by, averaged over edge positions) lands whole in the
// next row: form-checkbox-dash's 2-unit bar has its edges 0.1 px off the
// grid and reads 1.095 in light at 1x (icon-shots run 43570785892), at the
// edge of the 10%, while 2x is within 1% and its geometry is the font's to
// 0.998 IoU.
var phase1x = map[string]float64{"form-checkbox-dash": 0.12}

// phase2x is phase1x at 2x: file-binary's and file-text's 1.111-unit
// strokes are exactly 2 px wide at 36px with both edges on the pixel
// grid, so Slack's glyph has no partial pixels there, while StrokeGamma
// (-0.27 px light-on-dark, +0.25 px dark-on-light, the average over edge
// positions) thins or widens the stroke by real pixels: CI read 0.924
// and 0.926 dark, 1.040 and 1.057 light at 2x (icon-shots run
// 44600148351), against 1.070 and 1.071 dark at 1x, for geometry within
// 0.99 IoU of Slack's outlines. An emulation of this test puts a wider or
// narrower stroke out at 1x first.
var phase2x = map[string]float64{"file-binary": 0.08, "file-text": 0.08}

const shapeTol = 0.35

// TestIconCoverage checks that every icon the code draws is held to a
// Slack glyph (slackRef) or is one of Clack's own (clackOwn), and that the
// two tables name registered icons. It needs no GPU or download.
func TestIconCoverage(t *testing.T) {
	tables := map[string]func(string) bool{
		"slackRef":  func(n string) bool { _, ok := slackRef[n]; return ok },
		"fontRef":   func(n string) bool { _, ok := fontRef[n]; return ok },
		"inlineRef": func(n string) bool { _, ok := inlineRef[n]; return ok },
		"clackOwn":  func(n string) bool { _, ok := clackOwn[n]; return ok },
	}
	listed := func(n string) []string {
		var in []string
		for tn, has := range tables {
			if has(n) {
				in = append(in, tn)
			}
		}
		sort.Strings(in)
		return in
	}
	var all []string
	for n := range slackRef {
		all = append(all, n)
	}
	for n := range fontRef {
		all = append(all, n)
	}
	for n := range inlineRef {
		all = append(all, n)
	}
	for n := range clackOwn {
		all = append(all, n)
	}
	for _, n := range all {
		if !Has(n) {
			t.Errorf("%q (in %v): not registered", n, listed(n))
		}
		if in := listed(n); len(in) > 1 {
			t.Errorf("%q is in %v", n, in)
		}
	}
	for _, n := range drawnIcons(t) {
		if len(listed(n)) == 0 {
			t.Errorf("icon %q is drawn but is held to nothing (slackRef, fontRef, inlineRef) and has no reason in clackOwn", n)
		}
	}
}

// drawnIcons is every registered icon the code can draw: the literal names
// TestIconRefsExist finds (resolved through Slack's names), their -filled
// variants (the rail and the channel tabs draw name+"-filled" when
// selected); the scan includes the Slack names Block Kit's icon_button
// maps to.
func drawnIcons(t *testing.T) []string {
	refs, _ := iconRefs(t)
	seen := map[string]bool{}
	add := func(name string) {
		if n, ok := slackLookup(name); ok {
			seen[n] = true
			if Has(n + "-filled") {
				seen[n+"-filled"] = true
			}
		}
	}
	for _, r := range refs {
		add(r.name)
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func nrgb(v uint32) color.NRGBA {
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}
}

// clackRaster draws the named icon at px through Gio's GPU renderer.
func clackRaster(t *testing.T, name string, px, scale int, fg, bg color.NRGBA) *image.RGBA {
	t.Helper()
	if !Has(name) {
		t.Fatalf("no Clack icon %q", name)
	}
	var ops op.Ops
	paint.FillShape(&ops, bg, clip.Rect{Max: image.Pt(px, px)}.Op())
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: float32(scale), PxPerSp: float32(scale)}, Constraints: layout.Exact(image.Pt(px, px))}
	Get(name)(gtx, unit.Dp(px/scale), fg)
	return pixeltest.Render(t, px, px, &ops)
}

var (
	svgPathRe  = regexp.MustCompile(`<path[^>]*>`)
	svgGEvenRe = regexp.MustCompile(`<g[^>]*fill-rule="evenodd"`)
	svgAttrRe  = regexp.MustCompile(`([a-z-]+)="([^"]*)"`)
)

// slackRaster fills the <path>s of an Iconify body (viewBox 0 0 20 20) at
// px with exact area coverage and blends them in sRGB, as Chrome does.
func slackRaster(t *testing.T, body string, px int, fg, bg color.NRGBA) *image.RGBA {
	t.Helper()
	cov := make([]float64, px*px)
	for _, tag := range svgPathRe.FindAllString(body, -1) {
		attrs := map[string]string{}
		for _, m := range svgAttrRe.FindAllStringSubmatch(tag, -1) {
			attrs[m[1]] = m[2]
		}
		if attrs["d"] == "" {
			continue
		}
		if attrs["stroke"] != "" && attrs["stroke"] != "none" { // a stroked path (round caps and joins)
			sw, _ := strconv.ParseFloat(attrs["stroke-width"], 64)
			if sw == 0 {
				sw = 1
			}
			addStroke(cov, px, parsePath(attrs["d"]), float64(px)/view, sw*float64(px)/view)
			continue
		}
		evenOdd := attrs["fill-rule"] == "evenodd" || attrs["fill-rule"] == "" && svgGEvenRe.MatchString(body)
		addCoverage(cov, px, flatten(parsePath(attrs["d"]), float64(px)/view), evenOdd)
	}
	img := image.NewRGBA(image.Rect(0, 0, px, px))
	for i, a := range cov {
		a = min(max(a, 0), 1)
		mix := func(f, b uint8) uint8 { return uint8(math.Round(a*float64(f) + (1-a)*float64(b))) }
		img.Pix[4*i], img.Pix[4*i+1], img.Pix[4*i+2], img.Pix[4*i+3] = mix(fg.R, bg.R), mix(fg.G, bg.G), mix(fg.B, bg.B), 0xff
	}
	return img
}

type edge struct{ x0, y0, x1, y1 float64 }

// flatten turns parsed segments into line edges (closing every contour).
func flatten(segs []seg, k float64) []edge {
	var out []edge
	var cur, start f32.Point
	open := false
	line := func(a, b f32.Point) {
		out = append(out, edge{float64(a.X) * k, float64(a.Y) * k, float64(b.X) * k, float64(b.Y) * k})
	}
	closeC := func() {
		if open && cur != start {
			line(cur, start)
		}
		cur, open = start, false
	}
	for _, s := range segs {
		switch s.op {
		case 'M':
			closeC()
			cur, start, open = s.p[0], s.p[0], true
		case 'L':
			line(cur, s.p[0])
			cur = s.p[0]
		case 'C':
			const n = 16
			p0, p1, p2, p3 := cur, s.p[0], s.p[1], s.p[2]
			prev := p0
			for i := 1; i <= n; i++ {
				u := float32(i) / n
				v := 1 - u
				q := p0.Mul(v * v * v).Add(p1.Mul(3 * v * v * u)).Add(p2.Mul(3 * v * u * u)).Add(p3.Mul(u * u * u))
				line(prev, q)
				prev = q
			}
			cur = p3
		case 'Z':
			closeC()
		}
	}
	closeC()
	return out
}

// addStroke accumulates the coverage of a stroked path of width w (px)
// with round caps and joins: 8x8 samples per pixel within w/2 of the
// flattened, unclosed polylines.
func addStroke(cov []float64, px int, segs []seg, k, w float64) {
	type pt struct{ x, y float64 }
	var lines [][]pt
	var cur, start f32.Point
	add := func(p f32.Point) {
		if n := len(lines); n > 0 {
			lines[n-1] = append(lines[n-1], pt{float64(p.X) * k, float64(p.Y) * k})
		}
	}
	for _, sg := range segs {
		switch sg.op {
		case 'M':
			cur, start = sg.p[0], sg.p[0]
			lines = append(lines, nil)
			add(cur)
		case 'L':
			cur = sg.p[0]
			add(cur)
		case 'C':
			const n = 16
			p0, p1, p2, p3 := cur, sg.p[0], sg.p[1], sg.p[2]
			for i := 1; i <= n; i++ {
				u := float32(i) / n
				v := 1 - u
				add(p0.Mul(v * v * v).Add(p1.Mul(3 * v * v * u)).Add(p2.Mul(3 * v * u * u)).Add(p3.Mul(u * u * u)))
			}
			cur = p3
		case 'Z':
			cur = start
			add(cur)
		}
	}
	r2 := w * w / 4
	near := func(x, y float64) bool {
		for _, l := range lines {
			for i := range l {
				a := l[i]
				if (x-a.x)*(x-a.x)+(y-a.y)*(y-a.y) <= r2 {
					return true
				}
				if i == 0 {
					continue
				}
				b := l[i-1]
				dx, dy := a.x-b.x, a.y-b.y
				if L := dx*dx + dy*dy; L > 0 {
					t := ((x-b.x)*dx + (y-b.y)*dy) / L
					if t > 0 && t < 1 {
						qx, qy := b.x+t*dx-x, b.y+t*dy-y
						if qx*qx+qy*qy <= r2 {
							return true
						}
					}
				}
			}
		}
		return false
	}
	const n = 8
	for py := 0; py < px; py++ {
		for pxx := 0; pxx < px; pxx++ {
			hit := 0
			for sy := 0; sy < n; sy++ {
				for sx := 0; sx < n; sx++ {
					if near(float64(pxx)+(float64(sx)+0.5)/n, float64(py)+(float64(sy)+0.5)/n) {
						hit++
					}
				}
			}
			cov[py*px+pxx] += float64(hit) / (n * n)
		}
	}
}

// addCoverage accumulates the area coverage of a filled contour set:
// 64 sub-scanlines per pixel row, exact horizontal span overlap.
func addCoverage(cov []float64, px int, edges []edge, evenOdd bool) {
	const sub = 64
	type xing struct {
		x float64
		w int
	}
	var xs []xing
	for row := 0; row < px*sub; row++ {
		y := (float64(row) + 0.5) / sub
		xs = xs[:0]
		for _, e := range edges {
			if (e.y0 <= y) == (e.y1 <= y) {
				continue
			}
			w := 1
			if e.y1 < e.y0 {
				w = -1
			}
			xs = append(xs, xing{e.x0 + (y-e.y0)*(e.x1-e.x0)/(e.y1-e.y0), w})
		}
		sort.Slice(xs, func(i, j int) bool { return xs[i].x < xs[j].x })
		wind := 0
		for i := 0; i+1 < len(xs); i++ {
			wind += xs[i].w
			in := wind != 0
			if evenOdd {
				in = wind%2 != 0
			}
			if !in {
				continue
			}
			a, b := max(xs[i].x, 0), min(xs[i+1].x, float64(px))
			for x := int(a); x < px && float64(x) < b; x++ {
				lo, hi := max(a, float64(x)), min(b, float64(x+1))
				if hi > lo {
					cov[(row/sub)*px+x] += (hi - lo) / sub
				}
			}
		}
	}
}

// inkOf is Σ(pixel-bg)/(fg-bg) on the green channel, in pixels.
func inkOf(img *image.RGBA, fg, bg color.NRGBA) float64 {
	d := float64(fg.G) - float64(bg.G)
	var s float64
	for i := 1; i < len(img.Pix); i += 4 {
		s += (float64(img.Pix[i]) - float64(bg.G)) / d
	}
	return s
}

// glyphTopo is a drawn glyph's topology: its parts and the holes in them.
type glyphTopo struct{ parts, holes int }

// inkTopo counts img's 8-connected parts of pixels inked at least th and
// its 4-connected regions of the rest that the border doesn't reach (its
// holes).
func inkTopo(img *image.RGBA, fg, bg color.NRGBA, th float64) glyphTopo {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	d := float64(fg.G) - float64(bg.G)
	on := make([]bool, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			g := float64(img.Pix[img.PixOffset(b.Min.X+x, b.Min.Y+y)+1])
			on[y*w+x] = (g-float64(bg.G))/d >= th
		}
	}
	seen := make([]bool, w*h)
	// fill marks start's region (ink: 8 neighbours, the rest: 4) and
	// reports whether it reaches the border
	fill := func(start int) (border bool) {
		val, eight := on[start], on[start]
		stack := []int{start}
		seen[start] = true
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			x, y := i%w, i/w
			if x == 0 || y == 0 || x == w-1 || y == h-1 {
				border = true
			}
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					if (dx == 0 && dy == 0) || (!eight && dx != 0 && dy != 0) {
						continue
					}
					nx, ny := x+dx, y+dy
					if nx < 0 || ny < 0 || nx >= w || ny >= h {
						continue
					}
					if j := ny*w + nx; !seen[j] && on[j] == val {
						seen[j] = true
						stack = append(stack, j)
					}
				}
			}
		}
		return border
	}
	var tp glyphTopo
	for i := range on {
		if seen[i] {
			continue
		}
		ink := on[i]
		if border := fill(i); ink {
			tp.parts++
		} else if !border {
			tp.holes++
		}
	}
	return tp
}

// shapeDiff is Σ|a-b| / Σa over the two images' per-pixel ink.
func shapeDiff(ref, got *image.RGBA, fg, bg color.NRGBA) float64 {
	d := float64(fg.G) - float64(bg.G)
	var diff, tot float64
	for i := 1; i < len(ref.Pix); i += 4 {
		a := (float64(ref.Pix[i]) - float64(bg.G)) / d
		b := (float64(got.Pix[i]) - float64(bg.G)) / d
		diff += math.Abs(a - b)
		tot += a
	}
	return diff / tot
}

type sheetCell struct {
	name     string
	ref, got *image.RGBA
	ratio    float64
	bad      bool
}

// writeSheet saves a contact sheet: per icon, Slack's glyph and Clack's
// side by side with the name and ink ratio below (red when out of
// tolerance).
func writeSheet(t *testing.T, path string, cells []sheetCell, px int, fg, bg color.NRGBA) {
	t.Helper()
	const cols, gap, cw = 10, 8, 140
	face := basicfont.Face7x13
	ch := px + gap + 16
	rows := (len(cells) + cols - 1) / cols
	img := image.NewRGBA(image.Rect(0, 0, gap+cols*cw, gap+rows*ch))
	draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	for i, c := range cells {
		o := image.Pt(gap+(i%cols)*cw, gap+(i/cols)*ch)
		draw.Draw(img, image.Rectangle{Min: o, Max: o.Add(image.Pt(px, px))}, c.ref, image.Point{}, draw.Src)
		o2 := o.Add(image.Pt(px+4, 0))
		draw.Draw(img, image.Rectangle{Min: o2, Max: o2.Add(image.Pt(px, px))}, c.got, image.Point{}, draw.Src)
		lc := image.NewUniform(fg)
		if c.bad {
			lc = image.NewUniform(color.NRGBA{R: 0xe0, G: 0x1e, B: 0x5a, A: 0xff})
		}
		label := c.name
		if len(label) > 14 {
			label = label[:14]
		}
		d := font.Drawer{Dst: img, Src: lc, Face: face, Dot: fixed.P(o.X, o.Y+px+13)}
		d.DrawString(fmt.Sprintf("%s %.2f", label, c.ratio))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// slackRef names, for each Clack icon held to a Slack glyph, the glyph in
// Slack's SvgIcon set it is drawn after (TestIconsMatchSlack compares
// them). The redrawn ones say so in redrawn.go; the formatting bar and
// section-menu glyphs are in icons.go and slack.go.
var slackRef = map[string]string{
	// a rich_text check list's checkboxes (checklist.go)
	"checkbox-filled": "checkbox-filled",
	"verified-filled": "verified-filled",
	"square":          "square",
	// the search switcher's toolbar (search.go)
	"quick-switch":        "quick-switch",
	"emoji-celebration":   "emoji-celebration", // More > Celebration (gap-w6)
	"posts":               "posts",
	"app-directory":       "app-directory",
	"surface":             "surface",
	"move-to-main-window": "move-to-main-window", // the mini player's Jump to message (pip.go)
	"cloud-offline":       "cloud-offline",
	"spreadsheet":         "spreadsheet",
	"kanban":              "kanban",
	"activity":            "notifications",
	"activity-filled":     "notifications-filled",
	"add-channel-canvas":  "add-channel-canvas",
	"add-reaction":        "add-reaction",
	"agents":              "ai-agents",
	"agents-filled":       "ai-agents-filled",
	"apps":                "apps",
	"archive":             "archive",
	"unarchive":           "unarchive",
	"archive-filled":      "archive-filled",
	"arrow-down":          "arrow-down",
	"arrow-up":            "arrow-up",
	"at":                  "mentions",
	"attach":              "attachment",
	"back":                "arrow-left",
	// Simplified layout mode (bbm.go)
	"sign-out":        "sign-out",
	"caret-left-full": "caret-left-full",
	// HiddenMessageBody's links (hidden_msg.go)
	"caret-right-full": "caret-right-full",
	"caret-down-full":  "caret-down-full",
	// HiddenUserAvatar's icon (profile.go)
	"user-hide":   "user-hide",
	"bell":        "notifications",
	"bell-filled": "notifications-filled",
	"bell-off":    "notifications-off",

	"notifications-all-new-posts": "notifications-all-new-posts",
	"blocks":                      "blocks",
	"bold":                        "bold",
	"book":                        "book",
	"bookmark":                    "bookmark",
	"bookmark-filled":             "bookmark-filled",
	"bot":                         "bot",
	"branch":                      "branch",
	"bug":                         "bug",
	"calendar":                    "calendar",
	"calendar-filled":             "calendar-filled",
	"call":                        "call",
	"callout":                     "callout",
	"canvas":                      "canvas",
	"caret-down-filled":           "caret-down-filled",
	"caret-right-filled":          "caret-right-filled",
	"checkbox":                    "checkbox",
	"column-two":                  "column-two",
	"heading-1":                   "heading-1",
	"heading-2":                   "heading-2",
	"heading-3":                   "heading-3",
	"canvas-filled":               "canvas-filled",
	"captions":                    "closed-caption",
	"caret-down":                  "caret-down-filled",
	"caret-left":                  "caret-left",
	"caret-right":                 "caret-right-filled",
	"caret-up":                    "caret-up-filled",
	"caret-up-down":               "caret-up-down",
	"channel":                     "channel",
	"clear":                       "clear",   // the History dialog's Clear history (history.go)
	"command":                     "command", // the Keyboard Shortcuts pane's ⌘ chip (shortcuts.go)
	"channel-add":                 "channel-add",
	"channel-plus":                "channel-add",
	"channel-search":              "channel-search",
	"channels-section":            "channel-section",
	"check":                       "check",
	"check-circle":                "check-circle",
	"check-circle-filled":         "check-circle-filled",
	"disable":                     "disable",
	"check-filled":                "check-filled",
	"chevron-down":                "caret-down",
	"chevron-left":                "caret-left",
	"chevron-right":               "caret-right",
	"chevron-up":                  "caret-up",
	"clock":                       "clock",
	"clock-filled":                "clock-filled",
	"close":                       "close",
	"close-circle-filled":         "close-circle-filled",
	"cloud":                       "sf-cloud",
	"code":                        "code",
	"code-block":                  "code-block",
	"collapse":                    "reduce-diagonal",
	"arrow-collapse":              "arrow-collapse", // FileActions' Collapse (richview/file_actions.go)
	"comment":                     "comment",
	"add-comment":                 "add-comment",
	"comment-filled":              "comment-filled",
	"comment-lines":               "threads",
	"compose":                     "compose",
	"contact":                     "user-directory",
	"contact-book":                "user-directory",
	"copy":                        "copy",
	"copy-filled":                 "copy-filled",
	"directories":                 "user-directory",
	"divider":                     "divider",
	"dms":                         "direct-messages",
	"dms-filled":                  "direct-messages-filled",
	"download":                    "download",
	"drafts":                      "paper-plane",
	"edit":                        "edit",
	"edit-filled":                 "edit-filled",
	"email":                       "email",
	"workspace":                   "workspace",
	"email-filled":                "email-filled",
	"emoji":                       "emoji",
	"reaction":                    "reaction",
	"emoji-filled":                "emoji-filled",
	"emoji-objects":               "emoji-objects",
	"emoji-objects-filled":        "emoji-objects-filled",
	"enter":                       "enter",
	"eraser":                      "eraser",
	"expand":                      "expand-diagonal",
	"explore":                     "explore",
	"explore-filled":              "explore-filled",
	"external":                    "new-window",
	"eye":                         "eye-open",
	"eye-closed":                  "eye-closed",
	"file":                        "file",
	"file-filled":                 "file-filled",
	"file-upload":                 "file-upload",
	"files":                       "files",
	"files-filled":                "files-filled",
	"filter":                      "refine",
	"filter-sliders":              "filters",
	"flag":                        "flag",
	"flag-filled":                 "flag-filled",
	"folder":                      "folder",
	"folder-filled":               "folder-filled",
	"format":                      "formatting",
	"forward":                     "arrow-right",
	"forward-msg":                 "share-message",
	"fullscreen":                  "arrow-expand-full",
	"glasses":                     "glasses",
	"glasses-filled":              "glasses-filled",
	"globe":                       "globe",
	"hash":                        "channel",
	"hash-filled":                 "channel-filled",
	"headphones":                  "headphones",
	"headphones-filled":           "headphones-filled",
	"heart":                       "heart",
	"heart-filled":                "heart-filled",
	"help":                        "help",
	"help-filled":                 "help-filled",
	"hierarchy":                   "hierarchy",
	"history":                     "history",
	"home":                        "home",
	"home-filled":                 "home-filled",
	"huddle":                      "headphones",
	"image":                       "image",
	"image-filled":                "image-filled",
	"info":                        "info",
	"info-filled":                 "info-filled",
	"italic":                      "italic",
	"kebab":                       "ellipsis-vertical-filled",
	"key":                         "key",
	"key-filled":                  "key-filled",
	"keyboard":                    "keyboard",
	"keyboard-filled":             "keyboard-filled",
	"laptop":                      "laptop",
	"text-snippet":                "text-snippet",
	"gif":                         "gif",
	"later":                       "bookmark",
	"later-filled":                "bookmark-filled",
	"life-ring":                   "life-ring",
	"lightning":                   "bolt",
	"link":                        "link",
	"list-add":                    "send-to-list",
	"list-bullet":                 "bulleted-list",
	"list-ordered":                "numbered-list",
	"list-tab":                    "lists",
	"list-tab-filled":             "lists-filled",
	"list-view":                   "list-view",
	"lists":                       "lists",
	"list-item":                   "list-item",
	"table":                       "table",
	"menu":                        "menu",
	"lock":                        "lock",
	"lock-filled":                 "lock-filled",
	"magic-wand":                  "magic-wand",
	"mail":                        "email",
	"email-up":                    "email-up",
	"map":                         "map",
	"mark-as-read":                "mark-as-read",
	"mark-unread":                 "mark-as-unread",
	"megaphone":                   "megaphone",
	"megaphone-filled":            "megaphone-filled",
	"mention":                     "mentions",
	"message":                     "message",
	"message-filled":              "message-filled",
	"messages-filled":             "message-filled",
	"mic":                         "microphone",
	"mic-filled":                  "microphone-filled",
	"mic-off":                     "microphone-off",
	"move-to-split-view":          "move-to-split-view",
	"reference":                   "reference",
	"minus":                       "minus",
	"mobile":                      "mobile",
	"mobile-filled":               "mobile-filled",
	"moon":                        "moon",
	"moon-filled":                 "moon-filled",
	"ai-sparkle-alt-filled":       "ai-sparkle-alt-filled",
	"more":                        "ellipsis-horizontal-filled",
	"mute":                        "sound-off",
	"new-window":                  "new-window",
	"paintbrush":                  "paintbrush",
	"panel-right":                 "sidebar",
	"paragraph":                   "paragraph",
	"paper-plane-alt":             "send",
	"pause":                       "pause-filled",
	"people":                      "user-groups",
	"phone":                       "call",
	"pin":                         "pin",
	"pin-filled":                  "pin-filled",
	"play":                        "play-filled",
	"plug":                        "plug",
	"plus":                        "plus",
	"plus-filled":                 "plus-filled",
	"pr-closed":                   "pr-closed",
	"pr-open":                     "pr-open",
	"quote":                       "quote",
	"refine":                      "refine",
	"rotate":                      "rotate", // the comment thread's Re-open thread (ArchiveCommentButton)
	"refresh":                     "refresh",
	"remind":                      "remind",
	"reorder":                     "reorder",
	"ring":                        "status-member",
	"rocket":                      "rocket",
	"save":                        "save",
	"saved":                       "bookmark",
	"schedule-send":               "schedule-send",
	"saved-filled":                "bookmark-filled",
	"schedule":                    "clock",
	"screen":                      "screen",
	"screen-off":                  "screen-off",
	"screen-share":                "screen-share",
	"search":                      "search",
	"zoom-in":                     "zoom-in", // FileActions' Expand (richview/animated.go)
	"search-filled":               "search-filled",
	"send":                        "send-filled",
	"settings":                    "settings",
	"settings-filled":             "settings-filled",
	"share":                       "share",
	"share-message":               "share-message",
	"shortcut":                    "bolt",
	"sidebar":                     "sidebar-left",
	"slack-logo":                  "slack-logo",
	"slash":                       "slash-box",
	"sort":                        "sort",
	"sparkle":                     "ai-sparkle",
	"sparkles":                    "sparkles",
	"star":                        "star",
	"subtask":                     "subtask",
	"subtask-progress":            "subtask-progress",
	"subtask-complete":            "subtask-complete",
	"star-filled":                 "star-filled",
	"status-member":               "status-member",
	"status-member-dnd":           "status-member-dnd",
	"status-member-dnd-filled":    "status-member-dnd-filled",
	"status-guest-dnd":            "status-guest-dnd",
	"status-guest-dnd-filled":     "status-guest-dnd-filled",
	"stop-filled":                 "stop-filled",
	"strike":                      "strikethrough",
	"sun":                         "sun",
	"sun-filled":                  "sun-filled",
	"tag":                         "tag",
	"tag-filled":                  "tag-filled",
	"terminal":                    "terminal",
	"text-format":                 "formatting",
	"threads":                     "threads",
	"threads-filled":              "threads-filled",
	"thumbs-down":                 "thumbs-down",
	"thumbs-down-filled":          "thumbs-down-filled",
	"thumbs-up":                   "thumbs-up",
	"thumbs-up-filled":            "thumbs-up-filled",
	"todo-add":                    "check-add",
	"todos":                       "check-circle",
	"todos-filled":                "check-circle-filled",
	"trash":                       "trash",
	"trash-filled":                "trash-filled",
	"underline":                   "underline",
	"undo":                        "undo",
	"upload":                      "file-upload",
	"user":                        "user",
	"user-add":                    "user-add",
	"user-filled":                 "user-filled",
	"user-groups":                 "user-groups",
	"user-plus":                   "user-add",
	"video":                       "video",
	"video-filled":                "video-filled",
	"sound-filled":                "sound-filled",
	"sound-medium-filled":         "sound-medium-filled",
	"sound-down-filled":           "sound-down-filled",
	"video-off":                   "video-off",
	"vip":                         "vip",
	"volume":                      "sound",
	"sound-up":                    "sound-up",
	"sound-medium":                "sound-medium",
	"sound-down":                  "sound-down",
	"warning":                     "warning",
	"warning-filled":              "warning-filled",
	"workflow":                    "ai-workflow",
	"workflow-filled":             "ai-workflow-filled", // the open Tasks tab (app DMs)
	"play-line":                   "play",               // a task row's Run task now
	"pause-line":                  "pause",              // a task row's Pause task
	"x-circle":                    "close-circle",

	// the Directories tabs (directory.go)
	"user-groups-filled":    "user-groups-filled",
	"channel-search-filled": "channel-search-filled",
	"buildings":             "buildings",
	"buildings-filled":      "buildings-filled",
	"email-invite":          "email-invite",

	// the emoji picker's category tabs (client-boot VEl9's tS), the huddle
	// invite window's Be there soon (KgK6) and Slackbot's presence (TpPD
	// getPresenceIconName)
	"emoji-nature":           "emoji-nature",
	"emoji-food":             "emoji-food",
	"emoji-travel":           "emoji-travel",
	"emoji-activities":       "emoji-activities",
	"emoji-symbols":          "emoji-symbols",
	"emoji-flag":             "emoji-flag",
	"hourglass":              "hourglass",
	"status-slackbot-filled": "status-slackbot-filled",
	"cloud-offline-filled":   "cloud-offline-filled", // the composer hint bar's offline notice
	// the file types' icons (file_types.go: D0WB FileEntityIcon and the file surfaces)
	"brand-adobe-ai-filled":        "brand-adobe-ai-filled",
	"brand-adobe-fl-filled":        "brand-adobe-fl-filled",
	"brand-adobe-id-filled":        "brand-adobe-id-filled",
	"brand-adobe-ps-filled":        "brand-adobe-ps-filled",
	"brand-adobe-swf-filled":       "brand-adobe-swf-filled",
	"brand-android-filled":         "brand-android-filled",
	"brand-apple-filled":           "brand-apple-filled",
	"brand-dropbox-paper-filled":   "brand-dropbox-paper-filled",
	"brand-lucid-chart-filled":     "brand-lucid-chart-filled",
	"brand-lucid-press-filled":     "brand-lucid-press-filled",
	"brand-lucid-spark-filled":     "brand-lucid-spark-filled",
	"brand-markdown-filled":        "brand-markdown-filled",
	"brand-microsoft-excel-filled": "brand-microsoft-excel-filled",
	"brand-microsoft-ppt-filled":   "brand-microsoft-ppt-filled",
	"brand-microsoft-word-filled":  "brand-microsoft-word-filled",
	"brand-zoho-filled":            "brand-zoho-filled",
	"database":                     "database",
	"disc-image":                   "disc-image",
	"gauge-filled":                 "gauge-filled",
	"media-archive":                "media-archive",
	"pdf-file-filled":              "pdf-file-filled",
	"presentation":                 "presentation",
	"quip":                         "quip",
	"text":                         "text",
	"three-d-graphic":              "three-d-graphic",
	"zip":                          "zip",
	// getFileTypeSvgIconName's outline glyphs (search's type filter, rich_text file slugs)
	"binary":     "binary",
	"document":   "document",
	"gauge":      "gauge",
	"pdf-file":   "pdf-file",
	"transcript": "transcript",
}

// fontRef names, for each glyph of Slack's icon font the set draws (the
// y8g2 Icon's c-icon--* classes, where Slack draws one instead of an
// SvgIcon; iconfont.go), its codepoint in slack-icons-v2-05e8fec.
// TestIconsMatchSlack holds each to the font's outline, which the
// icon-shots workflow dumps from the CDN's font.
var fontRef = map[string]rune{
	"pause-bold":              0xEA32, // the video pill's (fIJO)
	"stop-screen-sharing":     0xE096,
	"hash-small":              0xE125,
	"bullet-list":             0xE157,
	"plus-small":              0xE281,
	"times-small":             0xE294,
	"check-large-bold":        0xE319,
	"times-circle-medium":     0xE229,
	"disable-font":            0xE149,
	"chevron-medium-down":     0xE256,
	"chevron-medium-right":    0xE254,
	"star-font":               0xE500,
	"real-checkbox-empty":     0xE322,
	"real-checkbox-checked":   0xE323,
	"circle-checkbox-checked": 0xE326, // the Add emoji dialog's installed pack (8DMj)
	"form-checkbox-dash":      0xE706,
	"exclamation-circle-font": 0xE210, // the files UnverifiedDisclosure's pillow (ljcx)
	"pencil-glyph":            0xE024,
	"scheduled-send-glyph":    0xE07A,
	"arrow-up-medium":         0xE292,
	"arrow-down-medium":       0xE293,
	"enter-font":              0xE302,
	"broadcast":               0xE106,
	"lock-o":                  0xE029,
	"vertical-ellipsis":       0xE148,
	"phone-flat":              0xE122,
	"call-missed-font":        0xE168,
	"call-declined-font":      0xE167,
}

// inlineRef holds the icons drawn after a glyph Slack paints itself
// rather than from its icon set: inline SVGs in the web client's modules
// and Chrome's native form controls. Each is the reference's shapes as
// <path>s in the 20-unit view (rects with their rx as arcs, circles as
// two arcs); TestIconsMatchSlack holds the icon to it like the others.
var inlineRef = map[string]struct{ src, body string }{
	// boot-shared TgjK useDetermineTroubleshootingIcon: four rects 2.5
	// wide (rx .5), and the no-connection × (stroke 1.5, round caps)
	"huddle-connection":   {"TgjK", `<path fill="currentColor" d="M2.5 14 H4 A0.5 0.5 0 0 1 4.5 14.5 V16.5 A0.5 0.5 0 0 1 4 17 H2.5 A0.5 0.5 0 0 1 2 16.5 V14.5 A0.5 0.5 0 0 1 2.5 14Z M7 11 H8.5 A0.5 0.5 0 0 1 9 11.5 V16.5 A0.5 0.5 0 0 1 8.5 17 H7 A0.5 0.5 0 0 1 6.5 16.5 V11.5 A0.5 0.5 0 0 1 7 11Z M11.5 7 H13 A0.5 0.5 0 0 1 13.5 7.5 V16.5 A0.5 0.5 0 0 1 13 17 H11.5 A0.5 0.5 0 0 1 11 16.5 V7.5 A0.5 0.5 0 0 1 11.5 7Z M16 3 H17.5 A0.5 0.5 0 0 1 18 3.5 V16.5 A0.5 0.5 0 0 1 17.5 17 H16 A0.5 0.5 0 0 1 15.5 16.5 V3.5 A0.5 0.5 0 0 1 16 3Z"/>`},
	"huddle-connection-x": {"TgjK", `<path d="M3 4L8 9" stroke="currentColor" stroke-width="1.5"/><path d="M8 4L3 9" stroke="currentColor" stroke-width="1.5"/>`},
	// Chromium's NativeThemeBase::PaintCheckbox on a 20-unit box: the
	// tick (4,10) (8,14) (16,4) stroked 3.2 wide, butt caps and a miter
	// join, as its outline
	"chrome-check": {"PaintCheckbox", `<path fill="currentColor" d="M8.133 16.395 L17.249 5 L14.751 3 L7.867 11.605 L5.131 8.869 L2.869 11.131 Z"/>`},
	// boot-shared Y5Hl EmojiIcon's active ink: the ring and the face
	"emoji-tab-active": {"EmojiIcon", `<path fill="currentColor" d="M10 1C14.97 1 19 5.03 19 10C19 14.97 14.97 19 10 19C5.03 19 1 14.97 1 10C1 5.03 5.03 1 10 1ZM10 2.5C5.86 2.5 2.5 5.86 2.5 10C2.5 14.14 5.86 17.5 10 17.5C14.14 17.5 17.5 14.14 17.5 10C17.5 5.86 14.14 2.5 10 2.5Z"/><path fill="currentColor" d="M8.12202 8.31307C7.33104 8.06157 6.89556 7.22006 7.14705 6.42908C7.39855 5.6381 8.24007 5.20261 9.03105 5.45411C9.82203 5.70561 10.2575 6.54713 10.006 7.33811C9.75452 8.12909 8.913 8.56457 8.12202 8.31307ZM12.887 9.82812C12.096 9.57662 11.6605 8.73511 11.912 7.94413C12.1635 7.15315 13.005 6.71766 13.796 6.96916C14.587 7.22066 15.0225 8.06218 14.771 8.85316C14.5195 9.64414 13.6779 10.0796 12.887 9.82812ZM8.68643 14.7885C5.60828 13.8098 5.39459 10.9506 5.72487 9.91188C5.84607 9.53068 6.24755 9.29107 6.66687 9.42439L13.4331 11.5758C13.8524 11.7091 14.0418 12.1366 13.9206 12.5178C13.6024 13.5184 11.8027 15.7794 8.68643 14.7885Z"/>`},
	// boot-shared qS+L GifIcon, inactive: the tile with its corner
	// folded down, the eyes, the smile and the flap
	"gif-tab": {"GifIcon", `<path d="M4.5 1.6272H12.4244C13.3242 1.6272 14.1765 2.03108 14.7462 2.72748L17.6125 6.23062C18.051 6.76661 18.2906 7.43781 18.2906 8.13033V15.4178C18.2906 17.0746 16.9474 18.4178 15.2906 18.4178H4.5C2.84315 18.4178 1.5 17.0746 1.5 15.4178V4.6272C1.5 2.97034 2.84315 1.6272 4.5 1.6272Z" stroke="currentColor" stroke-width="1.5"/><path fill="currentColor" d="M5.94449 8.54097 A1.48152 1.48152 0 1 1 8.90753 8.54097 A1.48152 1.48152 0 1 1 5.94449 8.54097Z M10.883 8.54097 A1.48152 1.48152 0 1 1 13.846 8.54097 A1.48152 1.48152 0 1 1 10.883 8.54097Z"/><path d="M6.83563 12.4917C7.32298 13.9732 8.62256 14.714 9.92214 14.714C11.2217 14.714 12.5213 13.9732 13.0086 12.4917" stroke="currentColor" stroke-width="1.5"/><path fill="currentColor" fill-rule="evenodd" d="M14.0106 8.91138C12.8969 8.91138 11.9941 8.00855 11.9941 6.89486L11.9941 3.60259C11.9941 1.6647 14.4611 0.842363 15.6238 2.39268L18.093 5.68495C19.0901 7.01431 18.1415 8.91138 16.4798 8.91138L14.0106 8.91138ZM13.7226 6.89486C13.7226 7.05396 13.8515 7.18293 14.0106 7.18293L16.4798 7.18293C16.7172 7.18293 16.8527 6.91192 16.7103 6.72202L14.2411 3.42975C14.075 3.20827 13.7226 3.32575 13.7226 3.60259L13.7226 6.89486Z"/>`},
	// GifIcon, active: the ink over the #9ed6fa tile (the tile's stroke,
	// the eye, the smile and the 1-wide wink)
	"gif-tab-active": {"GifIcon", `<path d="M4.5 1.5H15.5C17.1569 1.5 18.5 2.84315 18.5 4.5V7V15.5C18.5 17.1569 17.1569 18.5 15.5 18.5H4.5C2.84315 18.5 1.5 17.1569 1.5 15.5V4.5C1.5 2.84315 2.84315 1.5 4.5 1.5Z" stroke="currentColor" stroke-width="1.5"/><path fill="currentColor" d="M11 8.5 A1.5 1.5 0 1 1 14 8.5 A1.5 1.5 0 1 1 11 8.5Z"/><path d="M6.90216 12.5C7.39558 14 8.71137 14.75 10.0272 14.75C11.3429 14.75 12.6587 14 13.1522 12.5" stroke="currentColor" stroke-width="1.5"/><path d="M7.03613 7.53516L9.03613 8.67801L7.03613 9.53516" stroke="currentColor" stroke-width="1"/>`},
	// Slack's file svgicons (c-icon--file-<type>-svgicon, the a-cdn's
	// file-type svgs outside the SvgIcon set): the white glyph of the
	// 3600-unit tile, scaled to the 20-unit box (×1/180) as the card draws
	// it over the tile's colour
	"file-email":  {"email-5606c9a.svg", `<path fill="currentColor" d="M 6.52778 13.88889 C 6.25 13.88889 5.99444 13.82039 5.76111 13.68333 C 5.52778 13.54628 5.34259 13.36111 5.20556 13.12778 C 5.06852 12.89444 5 12.63889 5 12.36111 V 7.63889 C 5 7.36111 5.06852 7.10556 5.20556 6.87222 C 5.34259 6.63889 5.52778 6.45372 5.76111 6.31667 C 5.99444 6.17961 6.25 6.11111 6.52778 6.11111 H 13.47222 C 13.75 6.11111 14.00556 6.17961 14.23889 6.31667 C 14.47222 6.45372 14.65739 6.63889 14.79444 6.87222 C 14.9315 7.10556 15 7.36111 15 7.63889 V 12.36111 C 15 12.63889 14.9315 12.89444 14.79444 13.12778 C 14.65739 13.36111 14.47222 13.54628 14.23889 13.68333 C 14.00556 13.82039 13.75 13.88889 13.47222 13.88889 H 6.52778 Z M 13.47222 13.05556 C 13.66483 13.05556 13.82778 12.98889 13.96111 12.85556 C 14.09817 12.7185 14.16667 12.55372 14.16667 12.36111 V 7.63889 C 14.16667 7.44628 14.09817 7.28333 13.96111 7.15 C 13.82778 7.01294 13.66483 6.94444 13.47222 6.94444 H 6.52778 C 6.33517 6.94444 6.17039 7.01294 6.03333 7.15 C 5.9 7.28333 5.83333 7.44628 5.83333 7.63889 V 12.36111 C 5.83333 12.55372 5.9 12.7185 6.03333 12.85556 C 6.17039 12.98889 6.33517 13.05556 6.52778 13.05556 H 13.47222 Z M 10 11.11111 C 9.87406 11.11111 9.75739 11.06483 9.65 10.97222 L 7.10556 8.8 C 6.99817 8.71111 6.94444 8.60183 6.94444 8.47222 C 6.94444 8.37222 6.97406 8.28517 7.03333 8.21111 C 7.07039 8.16294 7.1185 8.12594 7.17778 8.1 C 7.23706 8.07039 7.29817 8.05556 7.36111 8.05556 C 7.46483 8.05556 7.55183 8.08517 7.62222 8.14444 L 9.9 10.11111 C 9.92961 10.13706 9.96294 10.15 10 10.15 C 10.03706 10.15 10.07039 10.13706 10.1 10.11111 L 12.37778 8.14444 C 12.44817 8.08517 12.53517 8.05556 12.63889 8.05556 C 12.70183 8.05556 12.76294 8.07039 12.82222 8.1 C 12.8815 8.12594 12.92961 8.16294 12.96667 8.21111 C 13.02594 8.28517 13.05556 8.37222 13.05556 8.47222 C 13.05556 8.60183 13.00183 8.71111 12.89444 8.8 L 10.35 10.97222 C 10.24261 11.06483 10.12594 11.11111 10 11.11111 Z"/>`},
	"file-binary": {"binary-4f9150d.svg", `<path fill="currentColor" d="M 8.31111 7.22222 H 7.24444 C 6.58889 7.22222 6.11111 7.7 6.11111 8.35556 V 11.64444 C 6.11111 12.3 6.58889 12.77778 7.24444 12.77778 H 8.31111 C 8.96667 12.77778 9.44444 12.3 9.44444 11.64444 V 8.35556 C 9.44444 7.7 8.96667 7.22222 8.31111 7.22222 Z M 13.32222 11.66667 H 12.77778 V 11.65556 V 7.78889 C 12.77778 7.78889 12.77778 7.78889 12.77778 7.77778 C 12.77778 7.62222 12.72222 7.47778 12.62222 7.37778 C 12.52222 7.27778 12.37778 7.22222 12.22222 7.22222 H 12.21111 H 11.12222 C 10.78889 7.22222 10.55556 7.45556 10.55556 7.77778 C 10.55556 8.1 10.78889 8.33333 11.12222 8.33333 H 11.66667 V 11.65556 V 11.66667 H 11.12222 C 10.78889 11.66667 10.55556 11.9 10.55556 12.22222 C 10.55556 12.54444 10.78889 12.77778 11.12222 12.77778 H 13.32222 C 13.65556 12.77778 13.88889 12.54444 13.88889 12.22222 C 13.88889 11.9 13.65556 11.66667 13.32222 11.66667 Z M 8.33333 11.44444 C 8.33333 11.56667 8.23333 11.66667 8.11111 11.66667 H 7.44444 C 7.32222 11.66667 7.22222 11.56667 7.22222 11.44444 V 8.55556 C 7.22222 8.43333 7.32222 8.33333 7.44444 8.33333 H 8.11111 C 8.23333 8.33333 8.33333 8.43333 8.33333 8.55556 V 11.44444 Z"/>`},
	"file-text":   {"file-snippet-0a4c72a.svg", `<path fill="currentColor" d="M 12.77778 7.77778 C 12.77778 7.62222 12.72222 7.47778 12.62222 7.37778 C 12.52222 7.27778 12.37778 7.22222 12.22222 7.22222 H 12.21111 H 7.78889 C 7.78889 7.22222 7.78889 7.22222 7.77778 7.22222 C 7.62222 7.22222 7.47778 7.27778 7.37778 7.37778 C 7.27778 7.47778 7.22222 7.62222 7.22222 7.77778 V 7.78889 V 8.87778 C 7.22222 9.21111 7.45556 9.44444 7.77778 9.44444 C 8.1 9.44444 8.33333 9.21111 8.33333 8.87778 V 8.33333 H 9.44444 V 11.66667 H 8.9 C 8.56667 11.66667 8.33333 11.9 8.33333 12.22222 C 8.33333 12.54444 8.56667 12.77778 8.9 12.77778 H 11.1 C 11.43333 12.77778 11.66667 12.54444 11.66667 12.22222 C 11.66667 11.9 11.43333 11.66667 11.1 11.66667 H 10.55556 V 8.33333 H 11.66667 V 8.88889 C 11.66667 9.22222 11.9 9.45556 12.22222 9.45556 C 12.54444 9.45556 12.77778 9.22222 12.77778 8.88889 V 7.78889 C 12.77778 7.78889 12.77778 7.78889 12.77778 7.77778 Z"/>`},
}

// clackOwn are the icons Clack draws that Slack's set has no glyph for,
// and why (re-checked against the 727 glyphs of build 2c0d02ca130f's
// icons.json on 2026-11-14: none has one).
var clackOwn = map[string]string{
	"bookmark-add":    "a bookmark with a plus (save for later); Slack's set has bookmark but no bookmark-add",
	"clack-logo":      "Clack's own brand mark, monochrome (Preferences > Clack's tab); not a Slack glyph",
	"close-small":     "a smaller close for 16px chips; Slack's set has close, close-circle and close-filled, none small",
	"dot":             "SlackFallback, drawn for Slack names the set lacks",
	"hackclub":        "the Hack Club plugin category's mark",
	"hand":            "a raised hand (huddles); Slack's set has none (call-handset is a phone)",
	"headphones-off":  "Slack's headphones with a slash (huddle deafen); Slack's set has headphones and headphones-filled only",
	"missing":         "the crossed box drawn for unknown names",
	"needs-attention": "a ring with an exclamation mark (code channels' suspended / PR blocked status); Slack's set has none",
	"notes":           "huddle notes; Slack's set has none",
	"plus-circle":     "a circled plus (plugins' add-circle, plus-circle-filled); Slack's set has plus and plus-filled only",
	"reply":           "a reply arrow (plugins' arrow-reply); Slack's set has email-reply only",
	"slick-mark":      "Slick's mark (a plugin system's, not Slack's)",
	"sticker":         "a peeling sticker (huddle reactions); Slack's set has none",
	"unreads":         "Slack's set has mark-as-unread, no unreads glyph",
}
