package theme

import (
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"math"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	gtfont "github.com/go-text/typesetting/font"
	gtot "github.com/go-text/typesetting/font/opentype"
	"github.com/some-du6e/clack/assets/fonts"
	"github.com/some-du6e/clack/internal/ui/shortcut"
	"golang.org/x/image/math/fixed"
)

func TestThemeText(t *testing.T) {
	t.Run("NotdefTakesTheTextWeight", testNotdefTakesTheTextWeight)
	t.Run("MongolianVariationSelectorsHidden", testMongolianVariationSelectorsHidden)
	t.Run("EmboldenGrowsEitherWinding", testEmboldenGrowsEitherWinding)
	t.Run("EmboldenShrinksHoles", testEmboldenShrinksHoles)
	t.Run("EmboldenedShapeRegistered", testEmboldenedShapeRegistered)
	t.Run("EmboldenCacheByteBudget", testEmboldenCacheByteBudget)
	t.Run("MacModifiersShapeFromKeysFace", testMacModifiersShapeFromKeysFace)
	t.Run("KeysFaceCoverage", testKeysFaceCoverage)
	t.Run("KeysFaceKeepsLatoLineHeight", testKeysFaceKeepsLatoLineHeight)
	t.Run("MacShortcutHintsHaveNoTofu", testMacShortcutHintsHaveNoTofu)
	t.Run("StripBitmapTables", testStripBitmapTables)
}

// shapedGlyph is one glyph out of the shaper: its face (an index into
// FacesFor's collection), glyph id and advance in px.
type shapedGlyph struct{ face, gid, adv int }

// shapeLato shapes s on one line in Lato at weight w, px pixels per em.
func shapeLato(sh *text.Shaper, w font.Weight, px int, s string) []shapedGlyph {
	sh.LayoutString(text.Parameters{Font: Font(w), PxPerEm: fixed.Int26_6(px << 6), MaxWidth: 10000, MaxLines: 1}, s)
	var out []shapedGlyph
	for g, ok := sh.NextGlyph(); ok; g, ok = sh.NextGlyph() {
		_, face, gid := splitGlyphID(g.ID)
		out = append(out, shapedGlyph{face: face, gid: int(gid), adv: g.Advance.Round()})
	}
	return out
}

func runAdvance(gs []shapedGlyph) (w int) {
	for _, g := range gs {
		w += g.adv
	}
	return w
}

// A channel named only with a Hangul filler (letters, so channel names may
// use them) keeps its glyph: HarfBuzz leaves U+115F, U+1160, U+3164 and
// U+FFA0 out of its default ignorables ("the way Uniscribe has
// implemented them is with regular spacing glyphs") and shapes them as
// ordinary spacing glyphs, so Slack draws a font's blank glyph or, with no
// font that has one, tofu: Chrome with Slack's own Lato draws its "?" box
// for U+115F (dogfood, α.104; commit 02c7f4ca). The default ignorables it
// does hide draw nothing, and CleanText drops zero-width spaces.
func TestCleanTextKeepsHangulFillers(t *testing.T) {
	sh := text.NewShaper(text.NoSystemFonts(), text.WithCollection(FacesFor(false)))
	for _, r := range []rune{0x115F, 0x1160, 0x3164, 0xFFA0} {
		s := string(r)
		if CleanText(s) != s {
			t.Errorf("CleanText dropped U+%04X", r)
		}
		// No embedded face maps it: without system fonts it shapes as
		// Lato's .notdef box (1063/2000 em), Chrome's tofu, not as nothing.
		if gs := shapeLato(sh, Regular, 30, CleanText(s)); len(gs) != 1 || gs[0].gid != 0 || gs[0].adv != 16 {
			t.Errorf("U+%04X shaped as %+v; want one .notdef (glyph 0), 16px wide", r, gs)
		}
	}
	if got := CleanText("a\u200Bb\uFEFF"); got != "ab" {
		t.Errorf("CleanText(a ZWSP b BOM) = %q, want %q", got, "ab")
	}
	// richview's words reach the shaper without CleanText: these draw
	// nothing there either, as in Chrome (0px)
	for _, r := range []rune{0x200B, 0x2060, 0xFEFF} {
		if gs := shapeLato(sh, Regular, 30, string(r)); runAdvance(gs) != 0 {
			t.Errorf("U+%04X shaped as %+v; want no advance", r, gs)
		}
	}
}

// On macOS, U+115F (Hangul Choseong Filler) must fall back to a Hangul UI
// font whose glyph is blank (matching macOS Chromium/Slack), not a symbol or
// LastResort font that paints a visible "[HCF]" box.
func TestDarwinHangulFillerBlank(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS system font fallback check")
	}
	sh := text.NewShaper(text.WithCollection(FacesFor(false)))
	var glyphs []text.Glyph
	sh.LayoutString(text.Parameters{
		Font:     Font(Regular),
		PxPerEm:  fixed.I(30),
		MaxWidth: 1000,
	}, "\u115F")
	for {
		g, ok := sh.NextGlyph()
		if !ok {
			break
		}
		glyphs = append(glyphs, g)
	}
	if len(glyphs) != 1 {
		t.Fatalf("U+115F shaped as %d glyphs (%+v), want 1", len(glyphs), glyphs)
	}
	if glyphs[0].ID == 0 {
		t.Fatalf("U+115F fell back to .notdef (glyph 0) on macOS")
	}
	var ops op.Ops
	if path := sh.Shape(glyphs); path != (clip.PathSpec{}) {
		// Check whether the path draws any non-empty ink by checking PathBytes
		if n := PathBytes(path, len(glyphs)); n > 0 {
			t.Errorf("U+115F on macOS drew %d path bytes (gid=%d); want a blank glyph like Slack/Chrome", n, glyphs[0].ID)
		}
	}
	_ = ops
}

// A .notdef in a bold or black row is that face's box, as Blink draws it:
// FontFallbackIterator's last stage (kFirstCandidateForNotdefGlyph) gives
// the first candidate, the family's face at the asked weight. fontscan's
// last resort was the collection's first face, Lato Regular, whatever the
// weight (typesetting patch 4).
func testNotdefTakesTheTextWeight(t *testing.T) {
	faces := FacesFor(false)
	sh := text.NewShaper(text.NoSystemFonts(), text.WithCollection(faces))
	for _, tc := range []struct {
		name string
		w    font.Weight
		adv  int // the face's .notdef at 60px (0: not checked)
	}{
		{"regular", Regular, 32}, // 1063/2000 em
		{"bold", Bold, 33},       // 1094/2000 em
		{"black", Black, 0},
	} {
		gs := shapeLato(sh, tc.w, 60, "\u115F")
		if len(gs) != 1 || gs[0].gid != 0 {
			t.Errorf("%s: U+115F shaped as %+v, want one .notdef", tc.name, gs)
			continue
		}
		if f := faces[gs[0].face].Font; f.Weight != tc.w || f.Style != font.Regular || f.Typeface != Family {
			t.Errorf("%s: the .notdef is %s %v %v's, want the %s face's", tc.name, f.Typeface, f.Weight, f.Style, tc.name)
		}
		if tc.adv > 0 && gs[0].adv != tc.adv {
			t.Errorf("%s: the .notdef is %dpx wide, want %d", tc.name, gs[0].adv, tc.adv)
		}
	}
}

// U+180F MONGOLIAN FREE VARIATION SELECTOR FOUR (Unicode 14) is a default
// ignorable like FVS1-3 and the vowel separator: HarfBuzz hides
// 0x180B..0x180F (is_default_ignorable), and Chrome draws nothing for it.
// go-text's list stopped at U+180E, so FVS4 shaped as a mark with Lato's
// .notdef glyph, a box drawn over the text (typesetting patch 5). Between
// two letters each selector must shape as FVS1 does: hidden, no .notdef
// and no advance.
func testMongolianVariationSelectorsHidden(t *testing.T) {
	sh := text.NewShaper(text.NoSystemFonts(), text.WithCollection(FacesFor(false)))
	want := shapeLato(sh, Regular, 30, "a"+string(rune(0x180B))+"b")
	if slices.ContainsFunc(want, func(g shapedGlyph) bool { return g.gid == 0 }) {
		t.Fatalf("FVS1 between two letters shaped as %+v, with a .notdef", want)
	}
	for r := rune(0x180C); r <= 0x180F; r++ {
		gs := shapeLato(sh, Regular, 30, "a"+string(r)+"b")
		notdef := slices.ContainsFunc(gs, func(g shapedGlyph) bool { return g.gid == 0 })
		if notdef || !slices.Equal(gs, want) {
			t.Errorf("U+%04X between two letters shaped as %+v; want FVS1's %+v (hidden: no .notdef, no advance)", r, gs, want)
		}
	}
}

func square(x0, y0, x1, y1 float32, cw bool) ([]f32.Point, []gtot.SegmentOp) {
	pts := []f32.Point{{X: x0, Y: y0}, {X: x1, Y: y0}, {X: x1, Y: y1}, {X: x0, Y: y1}, {X: x0, Y: y0}}
	if cw {
		pts = []f32.Point{{X: x0, Y: y0}, {X: x0, Y: y1}, {X: x1, Y: y1}, {X: x1, Y: y0}, {X: x0, Y: y0}}
	}
	return pts, []gtot.SegmentOp{gtot.SegmentOpMoveTo, gtot.SegmentOpLineTo, gtot.SegmentOpLineTo, gtot.SegmentOpLineTo, gtot.SegmentOpLineTo}
}

func bbox(pts, shift []f32.Point) (lo, hi f32.Point) {
	lo, hi = f32.Pt(1e9, 1e9), f32.Pt(-1e9, -1e9)
	for i, p := range pts {
		p = p.Add(shift[i])
		lo.X, lo.Y = min(lo.X, p.X), min(lo.Y, p.Y)
		hi.X, hi.Y = max(hi.X, p.X), max(hi.Y, p.Y)
	}
	return
}

func near(a, b float32) bool { return math.Abs(float64(a-b)) < 1e-4 }

func testEmboldenGrowsEitherWinding(t *testing.T) {
	for _, cw := range []bool{false, true} {
		pts, ops := square(0, 0, 10, 10, cw)
		sh := emboldenPoints(pts, ops, 0.25, nil)
		lo, hi := bbox(pts, sh)
		if !near(lo.X, -0.25) || !near(lo.Y, -0.25) || !near(hi.X, 10.25) || !near(hi.Y, 10.25) {
			t.Errorf("cw=%v: grown box %v..%v, want -0.25..10.25", cw, lo, hi)
		}
		if sh[len(sh)-1] != sh[0] {
			t.Errorf("cw=%v: closing point shift %v differs from the first %v", cw, sh[len(sh)-1], sh[0])
		}
	}
}

func testEmboldenShrinksHoles(t *testing.T) {
	// outer contour one way, hole the other (as in an "o")
	op, oo := square(0, 0, 10, 10, false)
	ip, io := square(3, 3, 7, 7, true)
	pts := append(op, ip...)
	ops := append(oo, io...)
	sh := emboldenPoints(pts, ops, 0.5, nil)
	lo, hi := bbox(pts[5:], sh[5:])
	if !near(lo.X, 3.5) || !near(hi.X, 6.5) || !near(lo.Y, 3.5) || !near(hi.Y, 6.5) {
		t.Errorf("hole %v..%v, want 3.5..6.5", lo, hi)
	}
	lo, hi = bbox(pts[:5], sh[:5])
	if !near(lo.X, -0.5) || !near(hi.X, 10.5) {
		t.Errorf("outer %v..%v, want -0.5..10.5", lo, hi)
	}
}

func testEmboldenedShapeRegistered(t *testing.T) {
	sh := NewShaperFor(false)
	sh.LayoutString(text.Parameters{Font: Font(Regular), PxPerEm: fixed.I(15), MaxWidth: 1 << 20}, "Hello world")
	var gs []text.Glyph
	for g, ok := sh.NextGlyph(); ok; g, ok = sh.NextGlyph() {
		gs = append(gs, g)
	}
	if len(gs) == 0 {
		t.Fatal("no glyphs")
	}
	p1, ok := EmboldenedShape(sh, gs, 0.45)
	if !ok {
		t.Fatal("EmboldenedShape on a theme shaper: not ok")
	}
	p2, _ := EmboldenedShape(sh, gs, 0.45)
	if p1 != p2 {
		t.Error("second call did not hit the run cache")
	}
	other := text.NewShaper(text.NoSystemFonts(), text.WithCollection(gofont.Collection()))
	if _, ok := EmboldenedShape(other, gs, 0.45); ok {
		t.Error("unregistered shaper should fall back")
	}
}

func BenchmarkEmboldenedShapeMiss(b *testing.B) {
	sh := NewShaperFor(false)
	sh.LayoutString(text.Parameters{Font: Font(Regular), PxPerEm: fixed.I(15), MaxWidth: 1 << 20}, "The quick brown fox jumps over the lazy dog")
	var gs []text.Glyph
	for g, ok := sh.NextGlyph(); ok; g, ok = sh.NextGlyph() {
		gs = append(gs, g)
	}
	v, _ := shaperFaces.Load(sh)
	e := v.(*emboldener)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		e.build(gs, 0.45)
	}
}

// The emboldened-run cache is bounded by its outlines' bytes as well as by
// count (maxRunBytes: message words filled 1,500 runs with 117 MB): a
// stream of distinct runs keeps it under the budget, and its byte count
// is the sum of what it holds.
func testEmboldenCacheByteBudget(t *testing.T) {
	sh := NewShaperFor(false)
	v, _ := shaperFaces.Load(sh)
	e := v.(*emboldener)
	line := func(i int) []text.Glyph {
		sh.LayoutString(text.Parameters{Font: Font(Regular), PxPerEm: fixed.I(15), MaxWidth: 1 << 20},
			fmt.Sprintf("The quick brown fox %d jumps over the lazy dog %d times", i, i*7))
		var gs []text.Glyph
		for g, ok := sh.NextGlyph(); ok; g, ok = sh.NextGlyph() {
			gs = append(gs, g)
		}
		return gs
	}
	most := 0
	for i := 0; i < 3000; i++ {
		if _, ok := EmboldenedShape(sh, line(i), 0.45); !ok {
			t.Fatal("EmboldenedShape on a theme shaper: not ok")
		}
		e.mu.Lock()
		most = max(most, e.bytes)
		e.mu.Unlock()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	sum := 0
	for el := e.lru.Front(); el != nil; el = el.Next() {
		sum += el.Value.(*runEntry).bytes
	}
	if sum != e.bytes {
		t.Errorf("the cache counts %d bytes, its runs hold %d", e.bytes, sum)
	}
	if most > maxRunBytes+(1<<20) {
		t.Errorf("the cache held %d bytes, budget %d", most, maxRunBytes)
	}
	if e.lru.Len() > maxRuns || e.lru.Len() < 10 {
		t.Errorf("%d runs cached", e.lru.Len())
	}
}

// keysRunes are the code points the face maps (keysface_gen.py's KEYS):
// the Mac key symbols Lato lacks.
const keysRunes = "⌃⌥⇧⌘⎋⌫⌦⏎↩⇥⇤⇪⌅⇞⇟"

// keysGlyph is one shaped glyph: its face in the collection and its gid.
type keysGlyph struct {
	r    rune
	face int
	gid  gtfont.GID
	adv  fixed.Int26_6
	asc  fixed.Int26_6
	desc fixed.Int26_6
}

// shapeKeys lays s out on one line and pairs each glyph with its rune
// (every string here shapes one glyph per rune).
func shapeKeys(t *testing.T, sh *text.Shaper, f font.Font, s string) []keysGlyph {
	t.Helper()
	sh.LayoutString(text.Parameters{Font: f, PxPerEm: fixed.I(30), MaxWidth: 1 << 20, MaxLines: 1}, s)
	rs := []rune(s)
	var out []keysGlyph
	for g, ok := sh.NextGlyph(); ok; g, ok = sh.NextGlyph() {
		if g.Flags&text.FlagParagraphBreak != 0 && g.Runes == 0 {
			continue
		}
		_, fi, gid := splitGlyphID(g.ID)
		kg := keysGlyph{face: fi, gid: gid, adv: g.Advance, asc: g.Ascent, desc: g.Descent}
		if i := len(out); i < len(rs) {
			kg.r = rs[i]
		}
		out = append(out, kg)
	}
	if len(out) != len(rs) {
		t.Fatalf("%q shaped as %d glyphs, want %d", s, len(out), len(rs))
	}
	return out
}

// keysFaceIndexes are the collection indexes of KeysFamily's faces in a
// shaper NewShaperFor / NewShaperWith built.
func keysFaceIndexes(t *testing.T, sh *text.Shaper) map[int]bool {
	t.Helper()
	v, ok := shaperFaces.Load(sh)
	if !ok {
		t.Fatal("shaper has no registered faces")
	}
	want := map[*gtfont.Font]bool{
		parseFace(keysRegularTTF).Face().Font: true,
		parseFace(keysBoldTTF).Face().Font:    true,
	}
	idx := map[int]bool{}
	for i, f := range v.(*emboldener).faces {
		if f != nil && want[f.Font] {
			idx[i] = true
		}
	}
	if len(idx) != 2 {
		t.Fatalf("collection has %d Clack Keys faces, want 2", len(idx))
	}
	return idx
}

// "⌃⌥⇧⌘D" (the inspect tool's hint on macOS) draws real glyphs: ⌃ ⌥ ⇧ ⌘
// from the bundled Clack Keys face, D from Lato. Lato has none of the
// four, and Gio's system fallback found ⇧ and ⌘ but not ⌃ or ⌥ on macOS,
// so the α.85 toast read "Inspect tool on: □□⇧⌘D to inspect".
func testMacModifiersShapeFromKeysFace(t *testing.T) {
	sh := NewShaperFor(false)
	keys := keysFaceIndexes(t, sh)
	for _, w := range []font.Weight{Light, Regular, Bold, Black} {
		for _, f := range []font.Font{Font(w), ItalicFont(w)} {
			gs := shapeKeys(t, sh, f, "⌃⌥⇧⌘D")
			for _, g := range gs {
				if g.gid == 0 {
					t.Errorf("%v %v: %q is .notdef (tofu)", w, f.Style, g.r)
				}
				if g.adv <= 0 {
					t.Errorf("%v %v: %q has no advance", w, f.Style, g.r)
				}
			}
			for _, g := range gs[:4] {
				if !keys[g.face] {
					t.Errorf("%v %v: %q shaped from face %d, want Clack Keys %v", w, f.Style, g.r, g.face, keys)
				}
			}
			if d := gs[4]; keys[d.face] || d.face >= 8 {
				t.Errorf("%v %v: D shaped from face %d, want Lato (0-7)", w, f.Style, d.face)
			}
		}
	}
}

// The face covers every symbol it is built for, each with an outline, and
// shapes them without any system font (so the hint can't depend on what a
// machine has installed).
func testKeysFaceCoverage(t *testing.T) {
	for name, b := range map[string][]byte{"regular": keysRegularTTF, "bold": keysBoldTTF} {
		face := parseFace(b).Face()
		for _, r := range keysRunes {
			gid, ok := face.NominalGlyph(r)
			if !ok || gid == 0 {
				t.Errorf("%s: no glyph for %q (U+%04X)", name, r, r)
				continue
			}
			if out, ok := face.GlyphDataOutline(gid); !ok || len(out.Segments) == 0 {
				t.Errorf("%s: %q has no outline", name, r)
			}
		}
	}
	// Nothing Lato draws itself: the face only fills its gaps.
	lato := parseFace(fonts.Regular).Face()
	for _, r := range keysRunes {
		if _, ok := lato.NominalGlyph(r); ok {
			t.Errorf("Lato has %q: drop it from the keys face", r)
		}
	}
	sh := text.NewShaper(text.NoSystemFonts(), text.WithCollection(FacesFor(false)))
	sh.LayoutString(text.Parameters{Font: Font(Regular), PxPerEm: fixed.I(30), MaxWidth: 1 << 20}, keysRunes)
	n := 0
	for g, ok := sh.NextGlyph(); ok; g, ok = sh.NextGlyph() {
		if g.Flags&text.FlagParagraphBreak != 0 && g.Runes == 0 {
			continue
		}
		n++
		if _, _, gid := splitGlyphID(g.ID); gid == 0 {
			t.Errorf("glyph %d of %q is .notdef without system fonts", n, keysRunes)
		}
	}
	if want := len([]rune(keysRunes)); n != want {
		t.Errorf("%d glyphs, want %d", n, want)
	}
}

// A hint never changes a line's height: the keys face's vertical metrics
// are within Lato's, and Gio takes a line's from its tallest run.
func testKeysFaceKeepsLatoLineHeight(t *testing.T) {
	sh := NewShaperFor(false)
	for _, w := range []font.Weight{Regular, Bold} {
		plain := shapeKeys(t, sh, Font(w), "Inspect D")
		hint := shapeKeys(t, sh, Font(w), "Inspect ⌃⌥⇧⌘D")
		if plain[0].asc != hint[0].asc || plain[0].desc != hint[0].desc {
			t.Errorf("weight %v: line ascent/descent %v/%v with the hint, %v/%v without", w, hint[0].asc, hint[0].desc, plain[0].asc, plain[0].desc)
		}
	}
}

// Every Mac shortcut hint Clack formats (menu rows, tooltips, toasts, the
// composer's + menu, click hints) shapes with no tofu and no system font,
// in Lato and in a UI font that lacks the symbols too.
func testMacShortcutHintsHaveNoTofu(t *testing.T) {
	var hints []string
	for _, c := range []string{
		"Mod+Alt+Ctrl+Shift+D", "Mod+Shift+K", "Ctrl+Alt+Up", "Alt+Shift+Down",
		"Mod+Enter", "Mod+Shift+Enter", "Ctrl+Tab", "Mod+,", "Mod++", "Shift+Esc",
		"Alt+Left", "Ctrl+Right", "Mod+[",
	} {
		hints = append(hints, shortcut.FormatFor("darwin", c), shortcut.FormatAsWrittenFor("darwin", c))
		hints = append(hints, strings.Join(shortcut.ChipsFor("darwin", c), " "))
	}
	hints = append(hints, shortcut.ClickHintFor("darwin", "Mod+Alt"), "Inspect tool on: ⌃⌥⇧⌘D to inspect", keysRunes)
	sh := NewShaperFor(false)
	for _, h := range hints {
		for _, w := range []font.Weight{Regular, Bold} {
			stop := StartTofuScan()
			sh.LayoutString(text.Parameters{Font: Font(w), PxPerEm: fixed.I(15), MaxWidth: 1 << 20, MaxLines: 1}, h)
			for g, ok := sh.NextGlyph(); ok; g, ok = sh.NextGlyph() {
				ScanGlyph(sh, g)
			}
			if st := stop(); st.Notdef > 0 || st.Fallback > 0 {
				t.Errorf("%q (weight %v): %d .notdef, %d system-font glyphs", h, w, st.Notdef, st.Fallback)
			}
		}
	}
}

// Slack's line-height is the baseline pitch: .c-message_kit__text's 22px at
// 15px (1.46668), 18px at 13px. A wrapped label's extra lines must each add
// exactly that, not Gio's 1.2 times it.
func TestWrappedLineHeightIsCSSPitch(t *testing.T) {
	th := New(false)
	for _, c := range []struct {
		scale    float32
		size, lh int
	}{{1, 15, 22}, {1, 13, 18}, {2, 15, 22}, {2, 13, 18}, {1, 15, 0}, {2, 13, 0}} {
		height := func(txt string) int {
			gtx := testGtx(int(c.scale * 2000))
			gtx.Metric.PxPerDp, gtx.Metric.PxPerSp = c.scale, c.scale
			return th.Para(gtx, unit.Sp(c.size), unit.Sp(c.lh), Regular, th.C.Fg, txt).Size.Y
		}
		one := height("word")
		three := height(strings.TrimSuffix(strings.Repeat("word\n", 3), "\n"))
		pitch := c.lh
		if pitch == 0 {
			pitch = int(SlackLineHeight(unit.Sp(c.size)))
		}
		if got, want := three-one, 2*pitch*int(c.scale); got != want {
			t.Errorf("%dpx/%dpx at %gx: two more lines add %dpx, want %d", c.size, c.lh, c.scale, got, want)
		}
	}
}

// sfntDir builds a bare table directory (no table data) with the given
// tags, at offset 0 of the returned bytes.
func sfntDir(version string, tags ...string) []byte {
	b := make([]byte, 12+16*len(tags))
	copy(b, version)
	binary.BigEndian.PutUint16(b[4:], uint16(len(tags)))
	for i, t := range tags {
		copy(b[12+16*i:], t)
		binary.BigEndian.PutUint32(b[12+16*i+8:], uint32(0x1000+i)) // offset
		binary.BigEndian.PutUint32(b[12+16*i+12:], 4)               // length
	}
	return b
}

func dirTags(b []byte, at int) []string {
	n := int(binary.BigEndian.Uint16(b[at+4:]))
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, string(b[at+12+16*i:at+16+16*i]))
	}
	return out
}

func testStripBitmapTables(t *testing.T) {
	in := sfntDir("true", "bdat", "bloc", "cmap", "glyf", "head", "EBDT", "EBLC", "sbix")
	out := StripBitmapTables(in)
	want := []string{"xdat", "xloc", "cmap", "glyf", "head", "xBDT", "xBLC", "xbix"}
	if got := dirTags(out, 0); !reflect.DeepEqual(got, want) {
		t.Fatalf("tags %q, want %q", got, want)
	}
	if got := dirTags(in, 0); got[0] != "bdat" {
		t.Fatalf("input modified: %q", got)
	}
	// offsets and lengths are untouched
	for i := 0; i < 8; i++ {
		if binary.BigEndian.Uint32(out[12+16*i+8:]) != uint32(0x1000+i) {
			t.Fatalf("record %d offset changed", i)
		}
	}

	// a collection: every face's directory
	a := sfntDir("\x00\x01\x00\x00", "glyf", "EBLC")
	c := sfntDir("\x00\x01\x00\x00", "CBDT", "CBLC", "loca")
	hdr := make([]byte, 20)
	copy(hdr, "ttcf")
	binary.BigEndian.PutUint32(hdr[8:], 2)
	binary.BigEndian.PutUint32(hdr[12:], 20)
	binary.BigEndian.PutUint32(hdr[16:], uint32(20+len(a)))
	ttc := append(append(hdr, a...), c...)
	out = StripBitmapTables(ttc)
	if got := dirTags(out, 20); !reflect.DeepEqual(got, []string{"glyf", "xBLC"}) {
		t.Fatalf("ttc face 0 %q", got)
	}
	if got := dirTags(out, 20+len(a)); !reflect.DeepEqual(got, []string{"xBDT", "xBLC", "loca"}) {
		t.Fatalf("ttc face 1 %q", got)
	}

	if got := StripBitmapTables([]byte("not a font")); string(got) != "not a font" {
		t.Fatalf("non-font changed: %q", got)
	}
}

// pathHasSegments reads clip.PathSpec's unexported hasSegments: Gio
// skips glyphs it has no outline for, so an all-bitmap run is an empty path.
func pathHasSegments(p clip.PathSpec) bool {
	return reflect.ValueOf(p).FieldByName("hasSegments").Bool()
}

func shapeRun(sh *text.Shaper, tf font.Typeface, s string) []text.Glyph {
	sh.LayoutString(text.Parameters{Font: font.Font{Typeface: tf}, PxPerEm: fixed.I(12), MaxWidth: 1 << 20}, s)
	var gs []text.Glyph
	for {
		g, ok := sh.NextGlyph()
		if !ok {
			break
		}
		gs = append(gs, g)
	}
	return gs
}

// TestCodeRunsHaveOutlines shapes inline code the way richview and the
// composer do and checks Gio gets an outline to fill. On macOS this is the
// regression test for the blank code boxes: the system Monaco's glyphs
// are bitmap strikes to go-text, MonoTypeface's are outlines.
func TestCodeRunsHaveOutlines(t *testing.T) {
	sh := NewShaper()
	for _, tf := range []font.Typeface{
		MonoTypeface + ", Monaco, Menlo, Consolas, Courier New, monospace",
		"Roboto Mono, " + MonoTypeface + ", Monaco, Menlo, Consolas, \"Courier New\", monospace",
		MonoTypeface + ", monospace",
	} {
		for _, s := range []string{"@Abcd", "sho"} {
			gs := shapeRun(sh, tf, s)
			if len(gs) == 0 {
				t.Fatalf("%q in %q: no glyphs", s, tf)
			}
			if !pathHasSegments(sh.Shape(gs)) {
				t.Errorf("%q in %q: empty outline (glyphs drawn as nothing)", s, tf)
			}
		}
	}
	if runtime.GOOS != "darwin" {
		return
	}
	if len(MonoFaces()) == 0 {
		t.Fatal("no Monaco found for MonoTypeface on macOS")
	}
	// the code run uses the stripped Monaco (the collection face after
	// Lato's eight and the key symbols)
	mono := 8 + len(keysFaces())
	gs := shapeRun(sh, MonoTypeface+", Monaco, monospace", "@Abcd")
	for _, g := range gs {
		if _, fi, _ := splitGlyphID(g.ID); fi != mono {
			t.Errorf("glyph from face %d, want MonoTypeface (%d)", fi, mono)
		}
	}
	// what it replaces, for the log
	raw := pathHasSegments(sh.Shape(shapeRun(sh, "Monaco", "@Abcd")))
	t.Logf("system Monaco outline through Gio: %v (false = the blank-box bug)", raw)
}

// TestStrokeGamma: the edge model's widths for the inks the icons use
// (values from a coverage-exact rasterizer blending in linear light vs
// sRGB, see StrokeGamma), and no allocation on the draw path.
func TestStrokeGamma(t *testing.T) {
	for _, c := range []struct {
		ink  uint32
		want float32
	}{
		{ink: 0xb9babd, want: -0.27},  // dark composer icons
		{ink: 0xd1d2d3, want: -0.30},  // dark primary
		{ink: 0xffffff, want: -0.33},  // white on the dark rail
		{ink: 0x454447, want: +0.24},  // light composer icons
		{ink: 0x1d1c1d, want: +0.32},  // light primary
		{ink: 0x868686, want: +0.135}, // light subtle (below the 0.6 split: white bg)
	} {
		col := color.NRGBA{R: uint8(c.ink >> 16), G: uint8(c.ink >> 8), B: uint8(c.ink), A: 0xff}
		if got := StrokeGamma(col); math.Abs(float64(got-c.want)) > 0.03 {
			t.Errorf("StrokeGamma(#%06x) = %.3f, want %.3f", c.ink, got, c.want)
		}
	}
	if g := StrokeGamma(color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x80}); g >= 0 || g < -0.4 {
		t.Errorf("half-alpha white = %.3f, want a smaller negative", g)
	}
	if g := StrokeGamma(color.NRGBA{}); g != 0 {
		t.Errorf("transparent = %v", g)
	}
	col := color.NRGBA{R: 0xb9, G: 0xba, B: 0xbd, A: 0xff}
	if n := testing.AllocsPerRun(100, func() { _ = StrokeGamma(col) }); n != 0 {
		t.Errorf("StrokeGamma allocates: %v", n)
	}
}

func TestStrokeGammaOn(t *testing.T) {
	white := color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	dark := color.NRGBA{R: 0x1a, G: 0x1d, B: 0x21, A: 0xff}
	peach := color.NRGBA{R: 0xf5, G: 0xc0, B: 0xcb, A: 0xff}
	ink := color.NRGBA{R: 0x1d, G: 0x1c, B: 0x1d, A: 0xff}

	if got := StrokeGammaOn(white, dark); math.Abs(float64(got-(-0.32))) > 0.04 {
		t.Errorf("white on dark = %.3f, want ~-0.32", got)
	}
	if got := StrokeGammaOn(white, peach); math.Abs(float64(got-(-0.04))) > 0.04 {
		t.Errorf("white on light peach = %.3f, want ~-0.04", got)
	}
	if got := StrokeGammaOn(ink, white); math.Abs(float64(got-0.32)) > 0.04 {
		t.Errorf("dark ink on white = %.3f, want ~+0.32", got)
	}
	if got := StrokeGammaOn(white, color.NRGBA{}); got != StrokeGamma(white) {
		t.Errorf("transparent bg fallback = %.3f, want %.3f", got, StrokeGamma(white))
	}
	if n := testing.AllocsPerRun(100, func() { _ = StrokeGammaOn(white, peach) }); n != 0 {
		t.Errorf("StrokeGammaOn allocates: %v", n)
	}
}

func BenchmarkDrawTextCached(b *testing.B) {
	sh := text.NewShaper(text.NoSystemFonts(), text.WithCollection(gofont.Collection()))
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(400, 100)},
	}
	opts := LabelOpts{
		Font:     font.Font{},
		Size:     15,
		MaxLines: 1,
		Color:    color.NRGBA{R: 0x1d, G: 0x1c, B: 0x1d, A: 0xff},
	}
	const sample = "#general — Welcome to the Hack Club Slack workspace!"
	// Warm the cache once.
	DrawText(gtx, sh, opts, sample)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ops.Reset()
		DrawText(gtx, sh, opts, sample)
	}
}

func BenchmarkDrawTextUncached(b *testing.B) {
	sh := text.NewShaper(text.NoSystemFonts(), text.WithCollection(gofont.Collection()))
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(400, 100)},
	}
	opts := LabelOpts{
		Font:     font.Font{},
		Size:     15,
		MaxLines: 1,
		Color:    color.NRGBA{R: 0x1d, G: 0x1c, B: 0x1d, A: 0xff},
	}
	const sample = "#general — Welcome to the Hack Club Slack workspace!"
	lc := labelCacheFor(sh)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lc.mu.Lock()
		clear(lc.m)
		lc.bytes = 0
		lc.mu.Unlock()
		ops.Reset()
		DrawText(gtx, sh, opts, sample)
	}
}

// TestTextInk: which model each platform draws with, Skia's contrast for
// Slack's text colours (SkMaskGamma with Chromium's Windows settings), the
// two-paint split for translucent text, and that the legacy model is
// untouched by it.
func TestTextInk(t *testing.T) {
	for _, c := range []struct {
		goos, env string
		want      TextModel
	}{
		{"windows", "", TextModelSkiaWin},
		{"linux", "", TextModelLegacy},
		{"darwin", "", TextModelLegacy},
		{"linux", "skia", TextModelSkiaWin},
		{"windows", "legacy", TextModelLegacy},
		{"windows", " Legacy ", TextModelLegacy},
		{"windows", "nonsense", TextModelSkiaWin},
	} {
		if got := defaultTextModel(c.goos, c.env); got != c.want {
			t.Errorf("defaultTextModel(%q, %q) = %v, want %v", c.goos, c.env, got, c.want)
		}
	}

	defer SetTextModel(CurrentTextModel())
	SetTextModel(TextModelSkiaWin)
	prev := primaryTheme.Load()
	defer SetPrimary(prev)
	// Skia's own table (its guessed background, 1-src)
	for _, c := range []struct {
		ink  uint32
		want float32 // contrast·toLuma(1-src), src the 3-bit canonical luminance
	}{
		{ink: 0x000000, want: 1},       // src 0
		{ink: 0x1d1c1d, want: 1},       // light body: every channel < 32, src 0
		{ink: 0x616061, want: 0.2874},  // light timestamps: src 109/255
		{ink: 0xb9babd, want: 0.0666},  // dark body: src 182/255
		{ink: 0xd1d2d3, want: 0.01764}, // dark primary: src 219/255
		{ink: 0xffffff, want: 0},       // src 255
	} {
		col := color.NRGBA{R: uint8(c.ink >> 16), G: uint8(c.ink >> 8), B: uint8(c.ink), A: 0xff}
		if got := skiaContrast(col, skiaWinContrast); math.Abs(float64(got-c.want)) > 0.001 {
			t.Errorf("skiaContrast(#%06x) = %.4f, want %.4f", c.ink, got, c.want)
		}
		col.A = 0x80 // alpha plays no part in the table
		if got := skiaContrast(col, skiaWinContrast); math.Abs(float64(got-c.want)) > 0.001 {
			t.Errorf("skiaContrast(#%06x at half alpha) = %.4f, want %.4f", c.ink, got, c.want)
		}
	}
	// what gets painted: Skia's k in dark mode; in light mode dark ink's k
	// is fitted to Chrome's blit of that table over white
	paints := func(ink uint32) [2]uint8 {
		a1, a2 := textAlphas(color.NRGBA{R: uint8(ink >> 16), G: uint8(ink >> 8), B: uint8(ink), A: 0xff})
		return [2]uint8{a1, a2}
	}
	near := func(a, b [2]uint8) bool { // ±1 for the fitted alphas' rounding
		return a[0] == b[0] && int(a[1])-int(b[1]) <= 1 && int(b[1])-int(a[1]) <= 1
	}
	SetPrimary(Bare(true))
	for ink, want := range map[uint32][2]uint8{
		0x1d1c1d: {255, 255},
		0x616061: {255, 73}, // Skia's 0.2874
		0xb9babd: {255, 17},
		0xd1d2d3: {255, 0}, // k under 2%: one paint
	} {
		if got := paints(ink); !near(got, want) {
			t.Errorf("dark mode: #%06x paints %v, want %v", ink, got, want)
		}
	}
	SetPrimary(Bare(false))
	for ink, want := range map[uint32][2]uint8{
		0x000000: {255, 255},
		0x1d1c1d: {255, 255},
		0x616061: {255, 172}, // fitted over white: 0.676 (Skia's own 0.287 drew it at 87% of Chrome's ink)
		0x868686: {255, 186}, // 0.728 (Skia's own 0.153)
		0x454447: {255, 168},
		0xd1d2d3: {255, 0}, // light ink keeps Skia's k
	} {
		if got := paints(ink); !near(got, want) {
			t.Errorf("light mode: #%06x paints %v, want %v", ink, got, want)
		}
	}
	if k := TextContrast(rgb(0x616061)); math.Abs(float64(k)-0.6756) > 0.002 {
		t.Errorf("light mode TextContrast(#616061) = %.4f, want 0.6756", k)
	}
	// translucent ink: full coverage stays at α, the slope never passes
	// Skia's α(1+k), and the pair moves continuously with α (fades)
	for _, k := range []float64{0.05, 0.3, 0.7, 1} {
		prev := [2]float64{-1, -1}
		for i := 0; i <= 100; i++ {
			alpha := float64(i) / 100
			a1, a2 := contrastPaints(alpha, k)
			if a1 < 0 || a1 > 1 || a2 < 0 || a2 > 1 {
				t.Fatalf("contrastPaints(%.2f, %.2f) = (%.4f, %.4f): out of range", alpha, k, a1, a2)
			}
			if full := 1 - (1-a1)*(1-a2); math.Abs(full-alpha) > 1e-9 {
				t.Errorf("contrastPaints(%.2f, %.2f): full coverage %.6f, want %.2f", alpha, k, full, alpha)
			}
			if a1+a2 > alpha*(1+k)+1e-9 {
				t.Errorf("contrastPaints(%.2f, %.2f): slope %.4f over %.4f", alpha, k, a1+a2, alpha*(1+k))
			}
			if prev[0] >= 0 && (math.Abs(a1-prev[0]) > 0.15 || math.Abs(a2-prev[1]) > 0.15) {
				t.Errorf("contrastPaints jumps at α %.2f, k %.2f: (%.3f, %.3f) after (%.3f, %.3f)", alpha, k, a1, a2, prev[0], prev[1])
			}
			prev = [2]float64{a1, a2}
		}
		if a1, a2 := contrastPaints(1, k); a1 != 1 || math.Abs(a2-k) > 1e-12 {
			t.Errorf("contrastPaints(1, %.2f) = (%.3f, %.3f), want (1, k)", k, a1, a2)
		}
	}
	// no fade, no embolden under Skia's model
	light := color.NRGBA{R: 0xab, G: 0xab, B: 0xad, A: 0xff}
	if got := lightTextColor(light, 1, Regular, false); got != light {
		t.Errorf("Skia model fades #ababad to %v", got)
	}
	if e := EmboldenFor(rgb(0x1d1c1d)); e != 0 {
		t.Errorf("Skia model emboldens #1d1c1d by %.2f", e)
	}
	if e := GlyphEmbolden(0.33); e != 0 {
		t.Errorf("GlyphEmbolden(0.33) = %.2f under Skia's model", e)
	}

	// the legacy model: one paint at the colour's own alpha, the fade and
	// embolden as before
	SetTextModel(TextModelLegacy)
	for _, c := range []color.NRGBA{rgb(0x1d1c1d), rgb(0x616061), {R: 0x1d, G: 0x1c, B: 0x1d, A: 0x80}} {
		if a1, a2 := textAlphas(c); a1 != c.A || a2 != 0 {
			t.Errorf("legacy paints %v as (%d, %d), want (%d, 0)", c, a1, a2, c.A)
		}
		if k := TextContrast(c); k != 0 {
			t.Errorf("legacy TextContrast(%v) = %.3f", c, k)
		}
	}
	if !noEmbolden {
		if e := EmboldenFor(rgb(0x1d1c1d)); e != Embolden {
			t.Errorf("legacy EmboldenFor(#1d1c1d) = %.2f, want %.2f", e, Embolden)
		}
	}
	if LightTextFade > 0 {
		if got := lightTextColor(light, 1, Regular, false); got.A == 0xff {
			t.Errorf("legacy model doesn't fade #ababad any more")
		}
	}
	if e := GlyphEmbolden(0.33); e != 0.33 {
		t.Errorf("legacy GlyphEmbolden(0.33) = %.2f", e)
	}
}

// The light-text fade is continuous on a dark background, the chrome scope
// or a dark primary theme: it stopped at once below y=.6, from alpha .55
// to 1, so a muted DM row drew its #958a9d timestamp (y=.56, unfaded)
// brighter than its bold #9a9b9e name (y=.61, faded), the reverse of
// Slack's #9a9b9e over #958a9d. Greys on white stay unfaded.
func TestLightTextFadeContinuous(t *testing.T) {
	if LightTextFade <= 0 {
		t.Skip("CLACK_LABEL_TEXT_FADE turns the fade off")
	}
	defer SetTextModel(CurrentTextModel())
	SetTextModel(TextModelLegacy)
	prev := primaryTheme.Load()
	defer SetPrimary(prev)
	SetPrimary(New(true))
	alpha := func(c color.NRGBA, bold, chrome bool) float64 {
		w := Regular
		if bold {
			w = Bold
		}
		return float64(lightTextColor(c, 1, w, chrome).A) / 255
	}
	for _, chrome := range []bool{false, true} {
		for _, bold := range []bool{false, true} {
			for v := uint32(0x60); v < 0xf0; v++ {
				a0, a1 := alpha(rgb(v*0x010101), bold, chrome), alpha(rgb((v+1)*0x010101), bold, chrome)
				if math.Abs(a1-a0) > 0.02 {
					t.Errorf("chrome=%v bold=%v: the fade jumps from alpha %.3f at #%06x to %.3f at #%06x", chrome, bold, a0, v*0x010101, a1, (v+1)*0x010101)
				}
			}
		}
	}
	// the muted DM row on the dark card, as Gio blends it (linear light)
	card := rgb(0x212428)
	drawn := func(c color.NRGBA, bold bool) float64 {
		a := alpha(c, bold, false)
		lum := func(c color.NRGBA) float64 {
			return 0.2126*srgbLin(c.R) + 0.7152*srgbLin(c.G) + 0.0722*srgbLin(c.B)
		}
		return a*lum(c) + (1-a)*lum(card)
	}
	if name, ts := drawn(rgb(0x9a9b9e), true), drawn(rgb(0x958a9d), false); name <= ts {
		t.Errorf("a muted DM's name (#9a9b9e bold) draws at luminance %.3f, its timestamp (#958a9d) at %.3f: Slack's name is the brighter", name, ts)
	}
	SetPrimary(New(false))
	for _, v := range []uint32{0x868686, 0x9a9b9e - 0x060606, 0x737373} {
		if a := alpha(rgb(v), false, false); a != 1 {
			t.Errorf("light mode fades #%06x on white to alpha %.3f", v, a)
		}
	}
	// an account theme's light sidebar (Karim's #FED4BE as the picker
	// stores it: #1c0901 ink): its muted rows (#1c0901 at .5 over the
	// near-white sidebar, y≈.52) are dark ink on light, so unfaded
	ia := mustTheme(t, slackInkCases[0].ia)
	lsb := New(false)
	lsb.Restyle = func(th *Theme, p *Palette) { ApplyIATheme(p, ia, th.Dark, true) }
	lsb.Refresh()
	SetPrimary(lsb)
	muted := Over(color.NRGBA{R: 0x1c, G: 0x09, B: 0x01, A: 0x80}, rgb(0xfdf7fa))
	if a := alpha(muted, false, true); a != 1 {
		t.Errorf("a light sidebar's muted row (%v) fades to alpha %.3f", muted, a)
	}
	SetPrimary(New(false)) // the default theme: its inverted sidebar is dark
	if a := alpha(muted, false, true); a == 1 {
		t.Errorf("the dark sidebar's grey %v (y≈.52) is unfaded", muted)
	}
}

// Slack's --custom-font-tracking-* per type size (boot-shared oWug, the
// CSS rules that pair each variable with its size), in CSS px.
func TestTrackingForSize(t *testing.T) {
	ui := Font(Regular)
	for _, c := range []struct {
		size float32
		pt   float32
	}{
		{12, 0.17}, {13, 0.12}, {15, 0.06}, {18, -0.15}, {22, -0.43}, {28, -0.36},
		// off the scale: inherited from body
		{14, 0.06}, {16, 0.06}, {11, 0.06}, {20, 0.06},
		// a rounded pixel size at a fractional scale still finds its step
		{19.0 / 1.25, 0.06}, {16.0 / 1.25, 0.12}, {28.0 / 1.25, -0.43},
	} {
		if got, want := TrackingFor(ui, c.size), c.pt*4/3; math.Abs(float64(got-want)) > 1e-6 {
			t.Errorf("TrackingFor(UI, %v) = %v px, want %v (%vpt)", c.size, got, want, c.pt)
		}
	}
	// code inherits its paragraph's (body's); emoji are images
	if got := TrackingFor(font.Font{Typeface: MonoTypeface}, 12); math.Abs(float64(got-0.08)) > 1e-6 {
		t.Errorf("mono 12px = %v, want body's 0.08px", got)
	}
	if got := TrackingFor(font.Font{Typeface: EmojiSlotTypeface}, 15); got != 0 {
		t.Errorf("emoji slot = %v, want 0", got)
	}
}

// trackRun lays txt out on one line and returns its glyphs.
func trackRun(sh *text.Shaper, p text.Parameters, txt string) []text.Glyph {
	if p.MaxWidth == 0 {
		p.MaxWidth = 1 << 20
	}
	sh.LayoutString(p, txt)
	var gs []text.Glyph
	for g, ok := sh.NextGlyph(); ok; g, ok = sh.NextGlyph() {
		gs = append(gs, g)
	}
	return gs
}

func runWidth(gs []text.Glyph) fixed.Int26_6 {
	var w fixed.Int26_6
	for _, g := range gs {
		w += g.Advance
	}
	return w
}

// Gio patch 12: Blink's letter-spacing. Every cluster gets the spacing
// after it, a zero-width space doesn't, ligatures are off, and the
// tracking function sees the size in sp through PxPerSp or the shaper's
// scale.
func TestLetterSpacingShaper(t *testing.T) {
	sh := newShaper(FacesFor(false))
	ui := Font(Regular)
	base := text.Parameters{Font: ui, PxPerEm: fixed.I(30)}
	plain := runWidth(trackRun(sh, base, "Hello"))

	const ls = fixed.Int26_6(10)
	p := base
	p.LetterSpacing = ls
	if got, want := runWidth(trackRun(sh, p, "Hello")), plain+5*ls; got != want {
		t.Fatalf("Hello with letter-spacing %v: width %v, want %v (5 clusters)", ls, got, want)
	}

	// ZWSP is one of Blink's TreatAsZeroWidthSpace runes
	zw := runWidth(trackRun(sh, base, "a​b"))
	if got, want := runWidth(trackRun(sh, p, "a​b")), zw+2*ls; got != want {
		t.Fatalf("a ZWSP b: width %v, want %v (no spacing after the ZWSP)", got, want)
	}

	// Lato's liga makes "fi" one glyph; Blink turns it off with spacing
	if n := len(trackRun(sh, base, "fi")); n != 1 {
		t.Logf("fi without spacing shapes as %d glyphs (no ligature in this Lato?)", n)
	}
	if gs := trackRun(sh, p, "fi"); len(gs) != 2 {
		t.Fatalf("fi with letter-spacing: %d glyphs, want 2 (liga off)", len(gs))
	}

	// the tracking function: 15sp at 2x is body's 0.06pt = 0.08px, 0.16
	// device px, 10/64 rounded
	sh.SetTracking(TrackingFor)
	q := text.Parameters{Font: ui, PxPerEm: fixed.I(30), PxPerSp: 2}
	if got, want := runWidth(trackRun(sh, q, "Hello")), plain+5*fixed.Int26_6(10); got != want {
		t.Fatalf("tracked 15sp at 2x: width %v, want %v", got, want)
	}
	// without PxPerSp the shaper's scale says the same
	q.PxPerSp = 0
	sh.SetTrackingScale(2)
	if got, want := runWidth(trackRun(sh, q, "Hello")), plain+5*fixed.Int26_6(10); got != want {
		t.Fatalf("tracked 15sp at the shaper's 2x: width %v, want %v", got, want)
	}
	// 28sp at 1x is headline's -0.36pt = -0.48px, -31/64
	h := text.Parameters{Font: ui, PxPerEm: fixed.I(28), PxPerSp: 1}
	hp := runWidth(trackRun(newShaper(FacesFor(false)), h, "Hello"))
	if got, want := runWidth(trackRun(sh, h, "Hello")), hp-5*31; got != want {
		t.Fatalf("tracked 28sp: width %v, want %v", got, want)
	}
	// an explicit LetterSpacing wins over the function
	h.LetterSpacing = 3
	if got, want := runWidth(trackRun(sh, h, "Hello")), hp+5*3; got != want {
		t.Fatalf("explicit spacing: width %v, want %v", got, want)
	}
}

// The painters and Gio's widgets pass the context's PxPerSp, so labels,
// the theme's text and editors space the same way; Lato draws as before.
func TestTrackedLabelsAndEditors(t *testing.T) {
	gtxAt := func(sc float32) layout.Context {
		return layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: sc, PxPerSp: sc},
			Constraints: layout.Constraints{Max: image.Pt(4000, 400)}}
	}
	themed := func(sh *text.Shaper) *Theme {
		th := Bare(false)
		th.SetShapers(sh, sh)
		return th
	}
	lato := themed(newShaper(FacesFor(false)))
	trk := newShaper(FacesFor(false))
	trk.SetTracking(TrackingFor)
	tracked := themed(trk)
	for _, sc := range []float32{1, 2} {
		gtx := gtxAt(sc)
		a := lato.Label(gtx, 15, Regular, lato.C.Fg, "Hello world")
		b := tracked.Label(gtxAt(sc), 15, Regular, lato.C.Fg, "Hello world")
		// 11 clusters (the trailing one is the last letter) at 0.08px·sc
		ls := float32(math.Round(float64(0.08*sc*64))) / 64
		if d := float32(b.Size.X - a.Size.X); math.Abs(float64(d-11*ls)) > 1.01 {
			t.Errorf("scale %v: tracked label %dpx, Lato's %dpx; want +%.2f", sc, b.Size.X, a.Size.X, 11*ls)
		}
		// headline size draws narrower
		a = lato.Label(gtxAt(sc), 28, Black, lato.C.Fg, "Hello world")
		b = tracked.Label(gtxAt(sc), 28, Black, lato.C.Fg, "Hello world")
		if b.Size.X >= a.Size.X {
			t.Errorf("scale %v: tracked 28sp label %dpx, not narrower than %dpx", sc, b.Size.X, a.Size.X)
		}
	}
	// widget.Label and widget.Editor set PxPerSp from the context
	var lw [2]int
	for i, sh := range []*text.Shaper{newShaper(FacesFor(false)), trk} {
		gtx := gtxAt(2)
		d := widget.Label{MaxLines: 1}.Layout(gtx, sh, Font(Regular), 15, "Hello world", op.CallOp{})
		lw[i] = d.Size.X
	}
	if lw[1] <= lw[0] {
		t.Errorf("widget.Label: tracked %dpx, Lato %dpx", lw[1], lw[0])
	}
	var ew [2]int
	for i, sh := range []*text.Shaper{newShaper(FacesFor(false)), trk} {
		var ed widget.Editor
		ed.SingleLine = true
		ed.SetText("Hello world")
		gtx := gtxAt(2)
		gtx.Constraints.Min = image.Point{}
		ed.Layout(gtx, sh, Font(Regular), 15, op.CallOp{}, op.CallOp{})
		ed.SetCaret(11, 11)
		pos := ed.CaretCoords()
		ew[i] = int(pos.X)
	}
	if ew[1] <= ew[0] {
		t.Errorf("widget.Editor caret at the end: tracked %dpx, Lato %dpx", ew[1], ew[0])
	}
}

// The tracked fonts get the shaper's function, the rest don't.
func TestSetTrackingFollowsUIFont(t *testing.T) {
	plain := newShaper(FacesFor(false))
	p := text.Parameters{Font: Font(Regular), PxPerEm: fixed.I(15), PxPerSp: 1}
	w0 := runWidth(trackRun(plain, p, "Hello"))
	for _, c := range []struct {
		u    *UIFont
		want bool
	}{{nil, false}, {&UIFont{}, false}, {&UIFont{Tracking: true}, true}} {
		sh := newShaper(FacesFor(false))
		setTracking(sh, c.u)
		w := runWidth(trackRun(sh, p, "Hello"))
		if got := w != w0; got != c.want {
			t.Errorf("UIFont %+v: spaced %v, want %v", c.u, got, c.want)
		}
	}
	defer SetDefaultUIFont(nil)
	SetDefaultUIFont(&UIFont{Tracking: true})
	if v := TrackingVars(); v["--custom-font-tracking-body"] != "0.06pt" || len(v) != 7 {
		t.Fatalf("TrackingVars %v", v)
	}
	SetDefaultUIFont(&UIFont{})
	if TrackingVars() != nil {
		t.Fatal("TrackingVars for an untracked font")
	}
}
