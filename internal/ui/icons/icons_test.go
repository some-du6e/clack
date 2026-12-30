package icons

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io/fs"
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
)

func TestIcons(t *testing.T) {
	t.Run("ParseRelativeAndArc", testParseRelativeAndArc)
	t.Run("StrokeLoopsWound", testStrokeLoopsWound)
}

// The Activity page's glyphs (activity.go) are Slack's own paths.
func init() {
	slackRef["section"] = "section"
	slackRef["mark-as-important-filled"] = "mark-as-important-filled"
}

// artRef names Slack's file for each illustration (art.go) and the size
// Slack draws it at.
var artRef = []struct {
	name, file string
	px         int
}{
	{"slack-logo-mark", "slack_logo_mark-8890ba0.svg", 20},
	{"focus-telescope", "focus-d8ca34d.svg", 64},
	// the file-type svgicons (file_icons.go), at a pillow's 36px
	{"fileicon-archive", "archive-4f1161f.svg", 36},
	{"fileicon-binary", "binary-4f9150d.svg", 36},
	{"fileicon-code", "code-0bc11dc.svg", 36},
	{"fileicon-css", "css-783bfd2.svg", 36},
	{"fileicon-email", "email-5606c9a.svg", 36},
	{"fileicon-file-audio", "file-audio-d14bae1.svg", 36},
	{"fileicon-file-excel", "file-excel-6b1196f.svg", 36},
	{"fileicon-file-google-document", "file-google-document-dcaf469.svg", 36},
	{"fileicon-file-google-presentation", "file-google-presentation-2af45fd.svg", 36},
	{"fileicon-file-google-spreadsheet", "file-google-spreadsheet-55f60ac.svg", 36},
	{"fileicon-file-illustrator", "file-illustrator-6b9428f.svg", 36},
	{"fileicon-file-image", "file-image-ba11488.svg", 36},
	{"fileicon-file-indesign", "file-indesign-efa9016.svg", 36},
	{"fileicon-file-lucidchart", "file-lucidchart-cda1932.svg", 36},
	{"fileicon-file-lucidpress", "file-lucidpress-e83f9f9.svg", 36},
	{"fileicon-file-lucidspark", "file-lucidspark-1a50065.svg", 36},
	{"fileicon-file-pdf", "file-pdf-0922d15.svg", 36},
	{"fileicon-file-photoshop", "file-photoshop-1ef50cb.svg", 36},
	{"fileicon-file-powerpoint", "file-powerpoint-ee70589.svg", 36},
	{"fileicon-file-sketch", "file-sketch-6d4d19b.svg", 36},
	{"fileicon-file-snippet", "file-snippet-0a4c72a.svg", 36},
	{"fileicon-file-text-post", "file-text-post-caa3b6f.svg", 36},
	{"fileicon-file-text-quip", "file-text-quip-fdaf2cb.svg", 36},
	{"fileicon-file-video", "file-video-3dda18b.svg", 36},
	{"fileicon-file-word", "file-word-68a194e.svg", 36},
	{"fileicon-file-zoho-show", "file-zoho-show-e5b4196.svg", 36},
	{"fileicon-generic", "generic-b556cfe.svg", 36},
	{"fileicon-html", "html-dcbdfbf.svg", 36},
	{"fileicon-php", "php-f34c36d.svg", 36},
}

// The tolerances TestArtMatchesSlack holds each colour's shapes to: the
// coverage IoU and the covered area against Slack's file.
const (
	artIoU = 0.95
	artInk = 0.03
)

// TestArtMatchesSlack draws each illustration one colour at a time, black
// on white, through Gio's GPU renderer and compares its coverage with that
// colour's shapes in Slack's SVG file rasterized with exact area coverage
// (Chrome's), at the size Slack draws it and twice that: per colour the
// coverage IoU (Σmin/Σmax) at least artIoU, the covered area within
// artInk. CI downloads the files from the CDN into CLACK_SLACK_ART (the
// icon-shots workflow); ICON_SHOTS_DIR gets art-vs-slack-<name>-<px>.png,
// Slack's file composited the way Chrome does on the left and Clack's on
// the right, on white and on Slack's dark #1a1d21.
func TestArtMatchesSlack(t *testing.T) {
	dir := os.Getenv("CLACK_SLACK_ART")
	if dir == "" {
		t.Skip("CLACK_SLACK_ART (Slack's illustration SVGs) not set; the icon-shots workflow sets it")
	}
	shots := os.Getenv("ICON_SHOTS_DIR")
	for _, a := range artRef {
		raw, err := os.ReadFile(filepath.Join(dir, a.file))
		if err != nil {
			t.Fatal(err)
		}
		layers, view := svgLayers(t, string(raw))
		def := artRegistry[a.name]
		if def == nil {
			t.Errorf("%s: not registered", a.name)
			continue
		}
		if def.view != view {
			t.Errorf("%s: view %g, Slack's file %g", a.name, def.view, view)
		}
		fills := map[uint32]bool{}
		for _, p := range def.parts {
			fills[p.fill&0xffffff] = true
		}
		for _, l := range layers {
			if !fills[l.fill] {
				t.Errorf("%s: Slack's file fills #%06x, Clack's art doesn't", a.name, l.fill)
			}
			delete(fills, l.fill)
		}
		for f := range fills {
			t.Errorf("%s: Clack's art fills #%06x, Slack's file doesn't", a.name, f)
		}
		for _, px := range []int{a.px, 2 * a.px} {
			for _, l := range layers {
				ref := make([]float64, px*px)
				for _, sh := range l.shapes {
					addCoverage(ref, px, sh.edges(float64(px)/float64(view)), sh.evenOdd)
				}
				got := artCoverage(t, def, px, l.fill)
				var lo, hi, sa, sb float64
				for i := range ref {
					a, b := min(max(ref[i], 0), 1), got[i]
					lo += min(a, b)
					hi += max(a, b)
					sa += a
					sb += b
				}
				iou, ratio := lo/hi, sb/sa
				t.Logf("%s %dpx #%06x: IoU %.3f, area %.3f of Slack's", a.name, px, l.fill, iou, ratio)
				if iou < artIoU || math.Abs(ratio-1) > artInk {
					t.Errorf("%s %dpx #%06x: IoU %.3f, area %.3f of Slack's (want IoU ≥ %.2f, area within %.0f%%)", a.name, px, l.fill, iou, ratio, artIoU, artInk*100)
				}
			}
			if shots != "" {
				writeArtSheet(t, filepath.Join(shots, fmt.Sprintf("art-vs-slack-%s-%d.png", a.name, px)), def, layers, view, px)
			}
		}
	}
}

// TestArtParts checks the illustrations without Slack's files: every part
// parses into a closed shape inside its view, and the logo keeps its four
// colours, two shapes each.
func TestArtParts(t *testing.T) {
	for _, a := range artRef {
		if !HasArt(a.name) {
			t.Errorf("artRef names %q, which isn't registered", a.name)
		}
	}
	for name, d := range artRegistry {
		for i, p := range d.parts {
			segs := parsePath(p.d)
			if len(segs) == 0 || segs[0].op != 'M' || segs[len(segs)-1].op != 'Z' {
				t.Errorf("%s part %d: bad path %q", name, i, p.d)
			}
			for _, s := range segs {
				for _, pt := range s.p {
					if pt.X < -1 || pt.X > d.view+1 || pt.Y < -1 || pt.Y > d.view+1 {
						t.Errorf("%s part %d: point %v outside its %g view", name, i, pt, d.view)
					}
				}
			}
		}
	}
	cols := map[uint32]int{}
	for _, p := range artRegistry["slack-logo-mark"].parts {
		cols[p.fill]++
	}
	if len(cols) != 4 || cols[0xe3066a] != 2 || cols[0x00b3ff] != 2 || cols[0x41b658] != 2 || cols[0xfcc003] != 2 {
		t.Errorf("logo colours %v", cols)
	}
}

// TestArtRefsExist checks every literal illustration name the code draws
// (icons.Art's second argument) is registered.
func TestArtRefsExist(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	n := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if b := d.Name(); path != root && (b == "testdata" || b == "node_modules" || strings.HasPrefix(b, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(nd ast.Node) bool {
			c, ok := nd.(*ast.CallExpr)
			if !ok || len(c.Args) < 2 {
				return true
			}
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Art" {
				return true
			}
			if x, ok := sel.X.(*ast.Ident); !ok || x.Name != "icons" {
				return true
			}
			if lit, ok := c.Args[1].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				v, _ := strconv.Unquote(lit.Value)
				n++
				if !HasArt(v) {
					t.Errorf("%s: no illustration %q", fset.Position(lit.Pos()), v)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Error("found no icons.Art literal: the scan missed the tree")
	}
}

type svgShape struct {
	d       string  // path data
	ang     float64 // rotate() degrees about (cx, cy)
	cx, cy  float64
	evenOdd bool
}

// edges flattens the shape scaled by k, its rotation applied.
func (s svgShape) edges(k float64) []edge {
	es := flatten(parsePath(s.d), k)
	if s.ang == 0 {
		return es
	}
	sin, cos := math.Sincos(s.ang * math.Pi / 180)
	cx, cy := s.cx*k, s.cy*k
	rot := func(x, y float64) (float64, float64) {
		x, y = x-cx, y-cy
		return cx + x*cos - y*sin, cy + x*sin + y*cos
	}
	for i := range es {
		es[i].x0, es[i].y0 = rot(es[i].x0, es[i].y0)
		es[i].x1, es[i].y1 = rot(es[i].x1, es[i].y1)
	}
	return es
}

type svgLayer struct {
	fill   uint32
	shapes []svgShape
}

var (
	svgShapeRe = regexp.MustCompile(`<(path|rect|circle|polygon)\b[^>]*>`)
	svgViewRe  = regexp.MustCompile(`viewBox="0 0 ([0-9.]+) [0-9.]+"`)
	svgSizeRe  = regexp.MustCompile(`<svg\b[^>]*\bwidth="([0-9.]+)"`)
	svgGFillRe = regexp.MustCompile(`(?s)<g\b[^>]*\bfill="([^"]+)"[^>]*>(.*?)</g>`)
	svgShortRe = regexp.MustCompile(`fill="#([0-9a-fA-F])([0-9a-fA-F])([0-9a-fA-F])"`)
	svgRotRe   = regexp.MustCompile(`rotate\(([-0-9.]+)[ ,]+([-0-9.]+)[ ,]+([-0-9.]+)\)`)
)

// svgLayers reads an illustration's <path>, <rect> (rx, rotate()) and
// <circle> elements by fill colour, in order of first use, and its view.
func svgLayers(t *testing.T, svg string) ([]svgLayer, float32) {
	t.Helper()
	// the file-type icons' forms: named and #rgb fills, a <g>'s fill on
	// its shapes, no viewBox (its width then)
	svg = strings.NewReplacer(`fill="white"`, `fill="#ffffff"`, `fill="black"`, `fill="#000000"`).Replace(svg)
	svg = svgShortRe.ReplaceAllString(svg, `fill="#$1$1$2$2$3$3"`)
	svg = svgGFillRe.ReplaceAllStringFunc(svg, func(g string) string {
		m := svgGFillRe.FindStringSubmatch(g)
		return regexp.MustCompile(`<(path|rect|circle|polygon)\b`).ReplaceAllString(m[2], `<$1 fill="`+m[1]+`"`)
	})
	m := svgViewRe.FindStringSubmatch(svg)
	if m == nil {
		m = svgSizeRe.FindStringSubmatch(svg)
	}
	if m == nil {
		t.Fatal("no viewBox")
	}
	view, _ := strconv.ParseFloat(m[1], 32)
	gEven := svgGEvenRe.MatchString(svg)
	var out []svgLayer
	idx := map[uint32]int{}
	num := func(a map[string]string, k string) float64 {
		v, _ := strconv.ParseFloat(strings.TrimSuffix(a[k], "px"), 64)
		return v
	}
	for _, tag := range svgShapeRe.FindAllStringSubmatch(svg, -1) {
		a := map[string]string{}
		for _, m := range svgAttrRe.FindAllStringSubmatch(tag[0], -1) {
			a[m[1]] = m[2]
		}
		fill, ok := strings.CutPrefix(a["fill"], "#")
		if !ok {
			continue
		}
		col, err := strconv.ParseUint(fill, 16, 32)
		if err != nil {
			t.Fatalf("fill %q", a["fill"])
		}
		sh := svgShape{evenOdd: a["fill-rule"] == "evenodd" || a["fill-rule"] == "" && gEven}
		switch tag[1] {
		case "path":
			sh.d = a["d"]
		case "polygon":
			ps := strings.FieldsFunc(a["points"], func(r rune) bool { return r == ' ' || r == ',' })
			var b strings.Builder
			for i := 0; i+1 < len(ps); i += 2 {
				if i == 0 {
					b.WriteString("M")
				} else {
					b.WriteString(" L")
				}
				b.WriteString(ps[i] + " " + ps[i+1])
			}
			sh.d = b.String() + " Z"
		case "circle":
			cx, cy, r := num(a, "cx"), num(a, "cy"), num(a, "r")
			sh.d = fmt.Sprintf("M%g %g A%g %g 0 1 1 %g %g A%g %g 0 1 1 %g %gZ", cx-r, cy, r, r, cx+r, cy, r, r, cx-r, cy)
		case "rect":
			x, y, w, h, r := num(a, "x"), num(a, "y"), num(a, "width"), num(a, "height"), num(a, "rx")
			if r == 0 {
				sh.d = fmt.Sprintf("M%g %g H%g V%g H%g Z", x, y, x+w, y+h, x)
			} else {
				sh.d = rrect(float32(x), float32(y), float32(w), float32(h), float32(r))
			}
			if m := svgRotRe.FindStringSubmatch(a["transform"]); m != nil {
				sh.ang, _ = strconv.ParseFloat(m[1], 64)
				sh.cx, _ = strconv.ParseFloat(m[2], 64)
				sh.cy, _ = strconv.ParseFloat(m[3], 64)
			}
		}
		c := uint32(col)
		i, ok := idx[c]
		if !ok {
			i = len(out)
			idx[c] = i
			out = append(out, svgLayer{fill: c})
		}
		out[i].shapes = append(out[i].shapes, sh)
	}
	return out, float32(view)
}

// artCoverage draws def's parts filled with fill in black on white
// through Gio and reads their coverage back (Gio blends in linear light:
// a pixel's linear value is 1-coverage).
func artCoverage(t *testing.T, def *artDef, px int, fill uint32) []float64 {
	t.Helper()
	var ops op.Ops
	white := color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	paint.FillShape(&ops, white, clip.Rect{Max: image.Pt(px, px)}.Op())
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(px, px))}
	def.draw(gtx, px, func(f uint32) (color.NRGBA, bool) {
		return color.NRGBA{A: 0xff}, f == fill
	})
	img := pixeltest.Render(t, px, px, &ops)
	out := make([]float64, px*px)
	for i := range out {
		v := float64(img.Pix[4*i+1]) / 255
		lin := v / 12.92
		if v > 0.04045 {
			lin = math.Pow((v+0.055)/1.055, 2.4)
		}
		out[i] = 1 - lin
	}
	return out
}

// writeArtSheet saves Slack's file composited in sRGB (Chrome's) beside
// Clack's art through Gio, on white and on #1a1d21.
func writeArtSheet(t *testing.T, path string, def *artDef, layers []svgLayer, view float32, px int) {
	t.Helper()
	const gap = 8
	bgs := []color.NRGBA{{R: 0xff, G: 0xff, B: 0xff, A: 0xff}, {R: 0x1a, G: 0x1d, B: 0x21, A: 0xff}}
	sheet := image.NewRGBA(image.Rect(0, 0, gap+2*(px+gap), gap+len(bgs)*(px+gap)))
	draw.Draw(sheet, sheet.Bounds(), image.NewUniform(color.NRGBA{R: 0x80, G: 0x80, B: 0x80, A: 0xff}), image.Point{}, draw.Src)
	for row, bg := range bgs {
		ref := image.NewRGBA(image.Rect(0, 0, px, px))
		draw.Draw(ref, ref.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
		for _, l := range layers {
			cov := make([]float64, px*px)
			for _, sh := range l.shapes {
				addCoverage(cov, px, sh.edges(float64(px)/float64(view)), sh.evenOdd)
			}
			c := hexRGB(l.fill)
			for i, a := range cov {
				a = min(max(a, 0), 1)
				mix := func(f, b uint8) uint8 { return uint8(math.Round(a*float64(f) + (1-a)*float64(b))) }
				p := ref.Pix[4*i : 4*i+3]
				p[0], p[1], p[2] = mix(c.R, p[0]), mix(c.G, p[1]), mix(c.B, p[2])
			}
		}
		var ops op.Ops
		paint.FillShape(&ops, bg, clip.Rect{Max: image.Pt(px, px)}.Op())
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(px, px))}
		def.draw(gtx, px, nil)
		got := pixeltest.Render(t, px, px, &ops)
		y := gap + row*(px+gap)
		draw.Draw(sheet, image.Rect(gap, y, gap+px, y+px), ref, image.Point{}, draw.Src)
		draw.Draw(sheet, image.Rect(2*gap+px, y, 2*gap+2*px, y+px), got, image.Point{}, draw.Src)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, sheet); err != nil {
		t.Fatal(err)
	}
}

// The canvas header's Add cover glyph (canvas.go) and the message canvas
// card's tile glyph (canvas_filled.go) are drawn after Slack's.
func init() {
	slackRef["image-input"] = "image-input"
	slackRef["canvas-content-filled"] = "canvas-content-filled"
}

// D0WB's map: a file type's SvgIcon and palette, "generic" (file, ocean)
// for a type it doesn't know (V7l1), and every icon it names is drawn as
// Slack's: registered under its own name, or an alias to the glyph
// slackRef holds to it (bulleted-list's list-bullet), never another
// glyph by alias or a stripped suffix (document drew file's page).
func TestFileEntityIcon(t *testing.T) {
	for ft, want := range map[string][2]string{
		"ai": {"brand-adobe-ai-filled", "tangerine"}, "psd": {"brand-adobe-ps-filled", "ocean"},
		"docx": {"brand-microsoft-word-filled", "ocean"}, "key": {"presentation", "ocean"},
		"pdf": {"pdf-file-filled", "flamingo"}, "mp4": {"video-filled", "mojito"}, "zip": {"zip", "ocean"},
		"generic": {"file", "ocean"}, "no-such-type": {"file", "ocean"},
	} {
		if ic, p := FileEntityIcon(ft); ic != want[0] || p != want[1] {
			t.Errorf("%s: %s on %s, want %s on %s", ft, ic, p, want[0], want[1])
		}
	}
	for ft, e := range fileEntityIcons {
		n := e[0]
		if Has(n) {
			continue
		}
		if m, ok := slackIconNames[n]; ok && slackRef[m] == n {
			continue // the alias's glyph is held to Slack's n
		}
		t.Errorf("%s's icon %q isn't the set's own (%q draws instead)", ft, n, Slack(n))
	}
	if FileEntityShade("aubergine") != "60" || FileEntityShade("gray") != "60" || FileEntityShade("ocean") != "50" {
		t.Error("ljGw's shades: aubergine and gray 60, the rest 50")
	}
}

// The Files tab's glyphs (files.go) are drawn after Slack's own.
func init() {
	slackRef["canvas-browser"] = "canvas-browser"
	slackRef["canvas-browser-filled"] = "canvas-browser-filled"
	slackRef["canvas-content"] = "canvas-content"
	slackRef["close-filled"] = "close-filled"
}

// The Huddles page's glyph (huddles_page.go) is Slack's own.
func init() {
	slackRef["ai-summary"] = "ai-summary"
}

func TestAllIconsParse(t *testing.T) {
	for _, n := range Names() {
		d := registry[n]
		for i, p := range d.parts {
			segs := parsePath(p.d)
			if len(segs) == 0 || segs[0].op != 'M' {
				t.Errorf("%s part %d: bad path %q -> %v", n, i, p.d, segs)
			}
			for _, s := range segs {
				for _, pt := range s.p {
					if pt.X < -1 || pt.X > 21 || pt.Y < -1 || pt.Y > 21 || pt.X != pt.X {
						t.Errorf("%s part %d: point out of viewbox %v", n, i, pt)
					}
				}
			}
		}
	}
}

func testParseRelativeAndArc(t *testing.T) {
	segs := parsePath("M2 2 h4 v4 l-4 0 z M10 10 a2 2 0 1 1 4 0")
	if len(segs) < 6 {
		t.Fatalf("segs = %v", segs)
	}
	last := segs[len(segs)-1]
	if last.op != 'C' || last.p[2].X != 14 || last.p[2].Y != 10 {
		t.Fatalf("arc end = %v", last)
	}
}

func TestSlackNames(t *testing.T) {
	for slack, clack := range slackIconNames {
		if !Has(clack) {
			t.Errorf("slackIconNames[%q] = %q: not registered", slack, clack)
		}
	}
	// Every SvgIcon name taut's plugins pass (docs/PLUGINS-components.md §1.12).
	for _, n := range []string{
		"arrow-left", "bug", "caret-up-down", "check-filled", "eye-closed", "eye-open", "file-upload",
		"glasses", "glasses-filled", "magic-wand", "megaphone", "megaphone-filled", "notifications",
		"notifications-off", "paintbrush", "plug", "reorder", "sparkles", "trash-filled", "undo",
		"calendar", "caret-down", "caret-right", "close", "code", "copy", "edit", "emoji", "info",
		"lock", "minus", "plus", "settings", "warning",
	} {
		if !HasSlack(n) {
			t.Errorf("Slack icon %q has no counterpart", n)
		}
	}
	if got := Slack("paintbrush-filled"); got != "paintbrush" {
		t.Errorf("suffix fallback: %q", got)
	}
	if got := Slack("no-such-icon"); got != SlackFallback {
		t.Errorf("fallback: %q", got)
	}
	Get("no-such-clack-icon")
	if m := strings.Join(Missing(), " "); !strings.Contains(m, "no-such-icon") || !strings.Contains(m, "no-such-clack-icon") {
		t.Errorf("Missing() = %q: placeholder draws aren't recorded", m)
	}
	if n := testing.AllocsPerRun(100, func() { _ = Slack("notifications-off"); _ = Slack("trash-small") }); n != 0 {
		t.Errorf("Slack allocates: %v", n)
	}
}

// TestIconRefsExist reads every non-test Go file under internal/ and checks
// that each icon name written as a literal resolves (Has, or a Slack name
// HasSlack maps), so a crossed "missing" box can't ship: icons.Get /
// GetSlack arguments, Icon / icon / menuIcon / IconName fields, `icon = "…"`
// assignments, string returns from funcs named *icon*, toolbar / icon
// list literals, icons.Has / icons.Slack arguments and the values of
// *IconNames tables (Block Kit's icon_button names).
func TestIconRefsExist(t *testing.T) {
	refs, n := iconRefs(t)
	if n < 100 || len(refs) < 200 {
		t.Fatalf("scanned %d files, %d icon refs: the walk missed the tree", n, len(refs))
	}
	found := map[string]bool{}
	for _, r := range refs {
		found[r.name] = true
	}
	// the scanner must see the call-site shapes it claims to (menu items,
	// the composer's table, the thread toolbar list)
	for _, want := range []string{"mark-as-read", "share-message", "user-add", "bold", "code-block", "list-ordered", "rocket", "enter", "keyboard"} {
		if !found[want] {
			t.Errorf("scanner didn't find the %q reference", want)
		}
	}
	seen := map[string]bool{}
	for _, r := range refs {
		// an illustration's name (a file's svgicon, FileIconArt's) draws
		// through Art, which TestArtRefsExist checks
		if Has(r.name) || HasSlack(r.name) || HasArt(r.name) || seen[r.name] {
			continue
		}
		seen[r.name] = true
		t.Errorf("%s: icon %q isn't in the set (it would draw the crossed box)", r.at, r.name)
	}
	t.Logf("%d files, %d icon name literals", n, len(refs))
}

type iconRef struct{ name, at string }

// iconRefs is every literal icon name in the non-test Go files under
// internal/ (see TestIconRefsExist) and the number of files read.
func iconRefs(t *testing.T) ([]iconRef, int) {
	t.Helper()
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	iconish := regexp.MustCompile(`(?i)^(menu)?icon(name)?$|^(sel|on|off|dis|alt|active)?icon$`)
	listish := regexp.MustCompile(`(?i)(toolbar|tools|icons)$`)
	nameRe := regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	var refs []iconRef
	add := func(e ast.Expr) {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return
		}
		v, err := strconv.Unquote(lit.Value)
		if err != nil || !nameRe.MatchString(v) {
			return
		}
		refs = append(refs, iconRef{v, fset.Position(lit.Pos()).String()})
	}
	identName := func(e ast.Expr) string {
		switch x := e.(type) {
		case *ast.Ident:
			return x.Name
		case *ast.SelectorExpr:
			return x.Sel.Name
		}
		return ""
	}
	n := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if b := d.Name(); path != root && (b == "testdata" || b == "node_modules" || strings.HasPrefix(b, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		n++
		// UI code (internal/ui/...) names icons; elsewhere only icons.Get
		// calls count (core has JSON "icon" fields of its own).
		usesIcons := strings.HasPrefix(filepath.ToSlash(path), filepath.ToSlash(filepath.Join(root, "ui"))+"/")
		inIcons := f.Name.Name == "icons"
		ast.Inspect(f, func(nd ast.Node) bool {
			switch x := nd.(type) {
			case *ast.CallExpr:
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok && identName(sel.X) == "icons" && len(x.Args) > 0 {
					switch sel.Sel.Name {
					case "Get", "GetSlack", "Has", "Slack":
						add(x.Args[0])
					}
				}
				if id, ok := x.Fun.(*ast.Ident); ok && inIcons && (id.Name == "Get" || id.Name == "lazy") && len(x.Args) > 0 {
					add(x.Args[0])
				}
			case *ast.KeyValueExpr:
				if (usesIcons || inIcons) && iconish.MatchString(identName(x.Key)) {
					add(x.Value)
				}
			case *ast.AssignStmt:
				if usesIcons && len(x.Lhs) == len(x.Rhs) {
					for i, l := range x.Lhs {
						if iconish.MatchString(identName(l)) {
							add(x.Rhs[i])
						}
					}
				}
			case *ast.ValueSpec:
				// name → icon tables (Block Kit's blockKitIconNames, the
				// Slack alias table): the values are icon names
				for i, nm := range x.Names {
					if i < len(x.Values) && usesIcons && strings.HasSuffix(nm.Name, "IconNames") {
						if cl, ok := x.Values[i].(*ast.CompositeLit); ok {
							for _, el := range cl.Elts {
								if kv, ok := el.(*ast.KeyValueExpr); ok {
									add(kv.Value)
								}
							}
						}
					}
				}
				for i, nm := range x.Names {
					if i < len(x.Values) && usesIcons && listish.MatchString(nm.Name) {
						if cl, ok := x.Values[i].(*ast.CompositeLit); ok {
							for _, el := range cl.Elts {
								add(el)
							}
						}
					}
				}
			case *ast.FuncDecl:
				if usesIcons && strings.Contains(strings.ToLower(x.Name.Name), "icon") && x.Body != nil {
					ast.Inspect(x.Body, func(m ast.Node) bool {
						if r, ok := m.(*ast.ReturnStmt); ok {
							for _, e := range r.Results {
								add(e)
							}
						}
						return true
					})
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return refs, n
}

// testStrokeLoopsWound holds every stroked part to one winding. Gio's
// stroker (third_party/gioui.org/internal/stroke, StrokeQuads.stroke) winds
// an open subpath's band the same way whichever way the line runs, but a
// closed subpath's band (its two offset contours) by the contour's own
// direction, and one clip.Stroke op fills its bands by the sum of their
// windings: where a loop wound against the lines meets one, the two cancel
// and leave a hole. pdf-file's right loop, drawn counter-clockwise on
// screen, opened pinholes where it met its lines (icon-shots run
// 45441921230: 6 to 9 holes at 4x where Slack's glyph has 4). circle()
// runs clockwise on screen, the lines' way; hole() is for fills.
func testStrokeLoopsWound(t *testing.T) {
	// The check itself: a line beside hole() (counter-clockwise) is
	// flagged, a line beside circle() isn't.
	if loopsAgainstLines(parsePath("M2 10 L18 10 "+hole(10, 10, 4))) != 1 || loopsAgainstLines(parsePath("M2 10 L18 10 "+circle(10, 10, 4))) != 0 {
		t.Fatal("loopsAgainstLines: want hole() beside a line flagged and circle() not")
	}
	names := make([]string, 0, len(registry))
	for n := range registry {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		for i, p := range registry[n].parts {
			if p.stroke == 0 || p.fill { // fl parts stroke each subpath on its own
				continue
			}
			if k := loopsAgainstLines(parsePath(p.d)); k > 0 {
				t.Errorf("%s part %d: %d closed subpath(s) wound counter-clockwise on screen beside lines wound clockwise: Gio cancels the bands where they meet (reverse the loop)", n, i, k)
			}
		}
	}
}

// loopsAgainstLines counts the closed subpaths of one stroke wound
// counter-clockwise on screen (Gio's ccw() false: a negative shoelace area
// in y-down coordinates) when the stroke also has a band wound the other
// way: an open subpath, or a closed one wound clockwise. A subpath is
// closed when it ends in Z or where it began (Gio's beg == end).
func loopsAgainstLines(segs []seg) int {
	var neg, pos int
	var pts []f32.Point
	closed := false
	flush := func() {
		if len(pts) > 1 && pts[len(pts)-1] == pts[0] {
			closed = true
		}
		switch {
		case len(pts) < 2:
		case !closed:
			pos++
		case shoelace(pts) < 0:
			neg++
		default:
			pos++
		}
		pts, closed = pts[:0], false
	}
	for _, sg := range segs {
		switch sg.op {
		case 'M':
			flush()
			pts = append(pts, sg.p[0])
		case 'L':
			pts = append(pts, sg.p[0])
		case 'C':
			p0 := pts[len(pts)-1]
			for k := 1; k <= 8; k++ {
				u := float32(k) / 8
				v := 1 - u
				pts = append(pts, p0.Mul(v*v*v).Add(sg.p[0].Mul(3*v*v*u)).Add(sg.p[1].Mul(3*v*u*u)).Add(sg.p[2].Mul(u*u*u)))
			}
		case 'Z':
			closed = true
		}
	}
	flush()
	if pos == 0 {
		return 0 // all one winding: the bands add, nothing cancels
	}
	return neg
}

// shoelace is the signed area of the closed polygon pts, positive when it
// runs clockwise on screen (y down).
func shoelace(pts []f32.Point) float32 {
	var a float32
	for i := range pts {
		p, q := pts[i], pts[(i+1)%len(pts)]
		a += p.X*q.Y - q.X*p.Y
	}
	return a / 2
}
