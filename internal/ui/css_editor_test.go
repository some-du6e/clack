package ui

import (
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// A border is as thick round its corners as along its sides, under a clip
// at its box (every Clickable's). It was a stroke centred on the edge,
// whose outer half that clip cut off the sides only.
func TestRingSeamBorder(t *testing.T) {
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

func TestCSSHighlight(t *testing.T) {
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

func TestCSSIndent(t *testing.T) {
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

func TestCustomCSSFiles(t *testing.T) {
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
func TestCSSEditorDialog(t *testing.T) {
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
