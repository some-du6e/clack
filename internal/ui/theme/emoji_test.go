package theme

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"runtime"
	"strings"
	"sync"
	"testing"
	"unsafe"

	"gioui.org/f32"
	gioot "gioui.org/font/opentype"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	gtfont "github.com/go-text/typesetting/font"
	gtot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/font/opentype/tables"
	"github.com/go-text/typesetting/fontscan"
	"github.com/some-du6e/clack/assets/fonts"
	"golang.org/x/image/math/fixed"
)

func TestThemeEmojiAndCaches(t *testing.T) {
	t.Run("LazyGlyphsMatchEager", testLazyGlyphsMatchEager)
	t.Run("FontTablesNotCopied", testFontTablesNotCopied)
	t.Run("SystemFallbackFaceMapped", testSystemFallbackFaceMapped)
	t.Run("LabelCacheByteBudget", testLabelCacheByteBudget)
	t.Run("PathPenDedupesByContent", testPathPenDedupesByContent)
	t.Run("CachedRRect", testCachedRRect)
}

// editorEmoji covers each kind of emoji grapheme: a plain one, VS16, a
// skin tone, a ZWJ family, a ZWJ profession with a tone, a flag, a
// subdivision flag (tags) and an emoji Lato draws itself (©).
var editorEmoji = []string{"😀", "❤️", "👍🏽", "👨‍👩‍👧‍👦", "🧑🏽‍💻", "🇺🇸", "🏴󠁧󠁢󠁳󠁣󠁴󠁿"}

func editorEmojiText() string {
	s := "a"
	for _, e := range editorEmoji {
		s += " " + e
	}
	return s + " ©️ b"
}

// Every emoji grapheme shapes as exactly one blank slot glyph (one
// cluster, all its runes, 1.27em wide) with EditorFont: no tofu, no
// system font, nothing Gio's editor could put a caret inside.
func TestEditorFontShapesEmojiAsSlots(t *testing.T) {
	sh := NewShaperFor(false)
	const px = 30
	stop := StartTofuScan()
	sh.LayoutString(text.Parameters{Font: EditorFont(Font(Regular)), PxPerEm: fixed.I(px), MaxWidth: 1 << 20}, editorEmojiText())
	type cluster struct {
		runes int
		adv   fixed.Int26_6
	}
	var slots []cluster
	inSlot := false
	var adv fixed.Int26_6
	for g, ok := sh.NextGlyph(); ok; g, ok = sh.NextGlyph() {
		ScanGlyph(sh, g)
		if IsEmojiSlot(sh, g) {
			inSlot = true
		}
		adv += g.Advance
		if g.Flags&text.FlagClusterBreak != 0 {
			if inSlot {
				slots = append(slots, cluster{int(g.Runes), adv})
			}
			inSlot, adv = false, 0
		}
	}
	st := stop()
	if st.Notdef > 0 || st.Fallback > 0 {
		t.Fatalf("%d .notdef, %d system-font glyphs: %+v", st.Notdef, st.Fallback, st)
	}
	if len(slots) != len(editorEmoji) {
		t.Fatalf("%d slot clusters, want %d (one per emoji)", len(slots), len(editorEmoji))
	}
	for i, c := range slots {
		if want := len([]rune(editorEmoji[i])); c.runes != want {
			t.Errorf("%q: slot cluster covers %d runes, want %d", editorEmoji[i], c.runes, want)
		}
		if c.adv.Round() != 38 { // 1.27 * 30
			t.Errorf("%q: cluster %dpx wide, want 38", editorEmoji[i], c.adv.Round())
		}
	}
	// Plain labels keep their own path: the slot face is only named by
	// editor fonts, and Lato text is unchanged by it.
	if EditorFont(Font(Bold)).Weight != Bold || string(EditorFont(EditorFont(Font(Regular))).Typeface) != string(Typeface)+", "+EmojiSlotTypeface {
		t.Errorf("EditorFont: %+v", EditorFont(EditorFont(Font(Regular))))
	}
}

// widget.Editor through Theme.Editor: arrows step over a whole emoji,
// Backspace deletes a whole emoji, selection covers it, and an image is
// drawn at every emoji Lato doesn't draw itself.
func TestThemeEditorEmoji(t *testing.T) {
	th := New(false)
	imgs := &recImages{}
	th.Images = imgs
	var ed widget.Editor
	ed.SingleLine = true
	ed.SetText(editorEmojiText())
	layout := func() {
		gtx := testGtx(4000)
		th.Editor(gtx, &ed, 15, th.C.Fg, th.C.Selection)
	}
	stop := StartTofuScan()
	layout()
	st := stop()
	if st.Glyphs == 0 || st.Notdef > 0 || st.Fallback > 0 {
		t.Fatalf("editor tofu scan: %+v", st)
	}
	for _, stem := range []string{"1f600", "2764-fe0f", "1f44d-1f3fd", "1f468-200d-1f469-200d-1f467-200d-1f466", "1f9d1-1f3fd-200d-1f4bb", "1f1fa-1f1f8"} {
		if imgs.asked(stem) == 0 {
			t.Errorf("image %s never drawn (asked %v)", stem, imgs.urls)
		}
	}
	if imgs.asked("a9-fe0f") != 0 {
		t.Errorf("© drew an image over Lato's glyph")
	}

	// caret: one arrow press crosses the whole family
	famStart := len([]rune("a 😀 ❤️ 👍🏽 "))
	famLen := len([]rune("👨‍👩‍👧‍👦"))
	ed.SetCaret(famStart, famStart)
	ed.MoveCaret(1, 1)
	if s, e := ed.Selection(); s != famStart+famLen || e != famStart+famLen {
		t.Errorf("caret after → = %d,%d, want %d", s, e, famStart+famLen)
	}
	// selection over the emoji: one region the width of the slot
	regs := ed.Regions(famStart, famStart+famLen, nil)
	if len(regs) != 1 || regs[0].Bounds.Dx() < 30 || regs[0].Bounds.Dx() > 48 {
		t.Errorf("family regions %+v, want one ~38px box", regs)
	}
	// Backspace removes the whole grapheme
	ed.SetCaret(famStart+famLen, famStart+famLen)
	ed.Delete(-1)
	want := "a 😀 ❤️ 👍🏽  🧑🏽‍💻 🇺🇸 🏴󠁧󠁢󠁳󠁣󠁴󠁿 ©️ b"
	if got := ed.Text(); got != want {
		t.Errorf("after Backspace: %q, want %q", got, want)
	}
	layout() // still lays out without the family
}

// Regions over an emoji whose cluster has several glyphs (a slot and a
// zero-width tone modifier) cover exactly the slot, and the text after it
// starts where the slot ends: the image lands on its blank glyph, not on
// the next word (Gio patch 2 in third_party/gioui.org/CLACK_PATCHES.md).
func TestThemeEditorEmojiRegions(t *testing.T) {
	th := New(false)
	th.Images = &recImages{}
	txt := "a 👋🏾 b 😀 c 🧑🏽‍💻 d"
	var ed widget.Editor
	ed.SingleLine = true
	ed.SetText(txt)
	th.Editor(testGtx(4000), &ed, 15, th.C.Fg, th.C.Selection) // 30px text
	rs := []rune(txt)
	for _, er := range EmojiRuns(rs) {
		r := ed.Regions(er.Start, er.End, nil)
		next := ed.Regions(er.End, er.End+1, nil)
		if len(r) != 1 || len(next) != 1 {
			t.Fatalf("%s: regions %+v, next %+v", er.Stem, r, next)
		}
		if w := r[0].Bounds.Dx(); w < 37 || w > 39 {
			t.Errorf("%s: region %v is %dpx wide, want the 38px slot", er.Stem, r[0].Bounds, w)
		}
		if r[0].Bounds.Max.X != next[0].Bounds.Min.X {
			t.Errorf("%s: region ends at %d, the space after it starts at %d", er.Stem, r[0].Bounds.Max.X, next[0].Bounds.Min.X)
		}
	}
}

// recImages is an EmojiImages that serves a 1x1 image for every URL and
// records what was asked for.
type recImages struct {
	mu   sync.Mutex
	urls []string
}

func (r *recImages) Get(url string, _ int) (paint.ImageOp, bool) {
	r.mu.Lock()
	r.urls = append(r.urls, url)
	r.mu.Unlock()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.White)
	return paint.NewImageOp(img), true
}

func (r *recImages) asked(stem string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, u := range r.urls {
		if strings.HasSuffix(u, "/"+stem+".png") {
			n++
		}
	}
	return n
}

func testGtx(w int) layout.Context {
	return layout.Context{
		Ops:         new(op.Ops),
		Metric:      unit.Metric{PxPerDp: 2, PxPerSp: 2},
		Constraints: layout.Constraints{Max: image.Pt(w, 1<<20)},
	}
}

// scream is Karim's title shape: text, three U+1F631, more text that
// wraps at the profile pane's width.
const scream = "under EN DEE AY 😱😱😱 — msgs expire in 72hrs unless they end with //"

// TestEmojiTofuScan renders a 😱 through every theme text path (single
// line, wrapping, DrawText, ellipsized multi-line) and fails when any glyph
// is .notdef (tofu) or comes from a system font instead of Slack's image.
func TestEmojiTofuScan(t *testing.T) {
	th := New(false)
	imgs := &recImages{}
	th.Images = imgs
	paths := []struct {
		name string
		draw func(gtx layout.Context)
	}{
		{"Label", func(gtx layout.Context) { th.Label(gtx, 15, Regular, th.C.Fg, "hi 😱") }},
		{"Para", func(gtx layout.Context) { th.Para(gtx, 18, 27, Regular, th.C.Fg, scream) }},
		{"Layout MaxLines 2", func(gtx layout.Context) {
			th.Layout(gtx, TextStyle{Size: 15, LineHeight: 22, MaxLines: 2, Color: th.C.Fg}, strings.Repeat(scream+" ", 4))
		}},
		{"DrawText", func(gtx layout.Context) {
			DrawText(gtx, th.Shaper, LabelOpts{Font: Font(Regular), Size: 15, LineHeight: 22, Color: th.C.Fg}, scream)
		}},
		{"Measure", func(gtx layout.Context) { th.Measure(gtx, 15, Bold, "😱 karim") }},
	}
	// the scan sees the bug: without Slack's images the emoji reach the
	// shaper and come out as .notdef (no emoji font, as on Karim's Mac) or
	// a system font's glyph
	th.Images = nil
	stop := StartTofuScan()
	th.Para(testGtx(2*370), 18, 27, Regular, th.C.Fg, scream)
	// (or, where no system font has it, as blank slots: the slot face
	// maps emoji for editors, emojislot_gen.py)
	if st := stop(); st.Notdef+st.Fallback+st.Slots < 3 {
		t.Fatalf("without images: %+v, want the three 😱 as tofu, fallback or blank slot glyphs", st)
	} else {
		t.Logf("without images (the old path): %d .notdef, %d system-font glyphs, %d blank slots", st.Notdef, st.Fallback, st.Slots)
	}
	th.Images = imgs
	for _, p := range paths {
		before := imgs.asked("1f631")
		stop := StartTofuScan()
		p.draw(testGtx(2 * 370))
		st := stop()
		if st.Glyphs == 0 {
			t.Errorf("%s: no glyphs scanned", p.name)
		}
		if st.Notdef > 0 || st.Fallback > 0 {
			t.Errorf("%s: %d .notdef and %d system-font glyphs (emoji not drawn as Slack's image)", p.name, st.Notdef, st.Fallback)
		}
		if p.name != "Measure" && imgs.asked("1f631") == before {
			t.Errorf("%s: the 1f631 image was never requested", p.name)
		}
	}
}

// Wrapping text with emoji lays out like the same text with the slot
// rune: Gio wraps it, and every visible emoji gets one image at its glyph.
func TestEmojiSlotsWrap(t *testing.T) {
	th := New(false)
	imgs := &recImages{}
	th.Images = imgs
	gtx := testGtx(2 * 370)
	d := th.Para(gtx, 18, 27, Regular, th.C.Fg, scream)
	// a wrapped line adds one 27px line-height to the one-line height
	one := th.Para(testGtx(2*370), 18, 27, Regular, th.C.Fg, "title").Size.Y
	if d.Size.Y < one+gtx.Sp(27) {
		t.Fatalf("title didn't wrap: %v, one line is %d px", d.Size, one)
	}
	if got := imgs.asked("1f631"); got != 3 {
		t.Fatalf("1f631 drawn %d times, want 3", got)
	}
	// the placeholder never makes a Lato line taller
	plain := th.Para(testGtx(2*370), 18, 27, Regular, th.C.Fg, strings.ReplaceAll(scream, "😱😱😱", "WWW"))
	if d.Size.Y != plain.Size.Y {
		t.Errorf("height %d with emoji, %d without", d.Size.Y, plain.Size.Y)
	}

	// truncated text: only the emoji that fit are drawn
	imgs2 := &recImages{}
	th.Images = imgs2
	th.Layout(testGtx(2*120), TextStyle{Size: 15, LineHeight: 22, MaxLines: 1 + 1, Color: th.C.Fg}, "a 😱 "+strings.Repeat("word ", 40)+"😱😱")
	if got := imgs2.asked("1f631"); got != 1 {
		t.Errorf("truncated: 1f631 drawn %d times, want 1", got)
	}
}

// The slot face is in every theme shaper's collection, maps its rune (and, for editors, emoji Lato lacks)
// and is never the default face.
func TestEmojiSlotFace(t *testing.T) {
	sh := NewShaperFor(false)
	if slotIndex(sh) < 0 {
		t.Fatal("NewShaperFor has no slot face")
	}
	if slotIndex(text.NewShaper(text.NoSystemFonts())) != -1 {
		t.Fatal("a foreign shaper reported a slot face")
	}
	slot := slotIndex(sh)
	// go-text keeps the space after the placeholder in its run: the slot
	// face must give it Lato's width, not zero
	sh.LayoutString(text.Parameters{Font: Font(Regular), PxPerEm: 30 << 6, MaxWidth: 1000}, "a"+string(emojiSlotRune)+" b")
	type gl struct{ face, gid, adv int }
	var gs []gl
	for g, ok := sh.NextGlyph(); ok; g, ok = sh.NextGlyph() {
		_, fi, gid := splitGlyphID(g.ID)
		gs = append(gs, gl{fi, int(gid), g.Advance.Round()})
	}
	if len(gs) != 4 || gs[0].face != 0 || gs[3].face != 0 {
		t.Fatalf("glyphs %+v", gs)
	}
	if gs[1] != (gl{slot, emojiSlotGID, 38}) { // 1.27 * 30
		t.Errorf("placeholder %+v, want the slot glyph 38px wide", gs[1])
	}
	if gs[2].adv != 8 || gs[2].gid == 0 { // Lato Regular's space: 0.256 * 30
		t.Errorf("space after the placeholder %+v, want 8px", gs[2])
	}
}

// go-text parses a font's glyphs as they're used (third_party/typesetting
// patch 1): every glyph of the embedded Lato has the extents and outline
// an eager parse of its glyf table gives.
func testLazyGlyphsMatchEager(t *testing.T) {
	for name, b := range map[string][]byte{"Regular": fonts.Regular, "BoldItalic": fonts.BoldItalic} {
		ld, err := gtot.NewLoader(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		head, _, err := gtfont.LoadHeadTable(ld, nil)
		if err != nil {
			t.Fatal(err)
		}
		rawMaxp, _ := ld.RawTable(gtot.MustNewTag("maxp"))
		maxp, _, err := tables.ParseMaxp(rawMaxp)
		if err != nil {
			t.Fatal(err)
		}
		rawLoca, _ := ld.RawTable(gtot.MustNewTag("loca"))
		loca, err := tables.ParseLoca(rawLoca, int(maxp.NumGlyphs), head.IndexToLocFormat == 1)
		if err != nil {
			t.Fatal(err)
		}
		rawGlyf, _ := ld.RawTable(gtot.MustNewTag("glyf"))
		eager, err := tables.ParseGlyf(rawGlyf, loca)
		if err != nil {
			t.Fatal(err)
		}
		f, err := gioot.Parse(b)
		if err != nil {
			t.Fatal(err)
		}
		face := f.Face()
		for gid := range eager {
			g := eager[gid]
			ext, ok := face.GlyphExtents(gtfont.GID(gid))
			if !ok {
				t.Fatalf("%s glyph %d: no extents", name, gid)
			}
			if want := float32(max(g.YMin, g.YMax)); ext.YBearing != want || ext.Width != float32(max(g.XMin, g.XMax)-min(g.XMin, g.XMax)) {
				t.Fatalf("%s glyph %d: extents %+v, eager header %d..%d × %d..%d", name, gid, ext, g.XMin, g.XMax, g.YMin, g.YMax)
			}
			out, _ := face.GlyphDataOutline(gtfont.GID(gid))
			sg, simple := g.Data.(tables.SimpleGlyph)
			if simple && len(sg.EndPtsOfContours) > 0 && len(out.Segments) == 0 {
				t.Fatalf("%s glyph %d: %d contours eagerly, no outline lazily", name, gid, len(sg.EndPtsOfContours))
			}
		}
	}
}

// An embedded font's tables are read in place (third_party/typesetting
// patch 2, Gio patch 17): what the loader hands out are slices of the
// embedded bytes, and a buffer passed for reuse is never written.
func testFontTablesNotCopied(t *testing.T) {
	b := fonts.Regular
	lo, hi := uintptr(unsafe.Pointer(unsafe.SliceData(b))), uintptr(unsafe.Pointer(unsafe.SliceData(b)))+uintptr(len(b))
	inside := func(s []byte) bool {
		p := uintptr(unsafe.Pointer(unsafe.SliceData(s)))
		return len(s) > 0 && p >= lo && p+uintptr(len(s)) <= hi
	}
	ld, err := gtot.NewLoader(gtot.NewBytesResource(b))
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"glyf", "GPOS", "cmap", "hmtx"} {
		raw, err := ld.RawTable(gtot.MustNewTag(tag))
		if err != nil {
			t.Fatalf("%s: %v", tag, err)
		}
		if !inside(raw) {
			t.Errorf("table %s was copied", tag)
		}
		if cap(raw) != len(raw) {
			t.Errorf("table %s can grow into the font's other bytes (cap %d, len %d)", tag, cap(raw), len(raw))
		}
	}
	dst := bytes.Repeat([]byte{0xAA}, 1<<20)
	raw, err := ld.RawTableTo(gtot.MustNewTag("glyf"), dst)
	if err != nil {
		t.Fatal(err)
	}
	if !inside(raw) || !bytes.Equal(dst, bytes.Repeat([]byte{0xAA}, 1<<20)) {
		t.Error("RawTableTo copied the table into dst")
	}
}

// A system font the shaper falls back to is memory-mapped and parsed in
// place (third_party/typesetting patch 3): one resolved through fontscan
// draws, and its tables are the mapped file's, not the Go heap's.
func testSystemFallbackFaceMapped(t *testing.T) {
	fm := fontscan.NewFontMap(nil)
	if err := fm.UseSystemFonts(t.TempDir()); err != nil {
		t.Skipf("no system fonts: %v", err)
	}
	fm.SetQuery(fontscan.Query{Families: []string{"sans-serif"}})
	face := fm.ResolveFace('A')
	if face == nil {
		t.Skip("no system font has an A")
	}
	gid, ok := face.NominalGlyph('A')
	if !ok {
		t.Fatal("the resolved face has no glyph for A")
	}
	if out, ok := face.GlyphDataOutline(gid); ok && len(out.Segments) == 0 {
		t.Fatal("the mapped face's A has no outline")
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	if loc := fm.FontLocation(face.Font); loc.File == "" {
		t.Skip("no file behind the face")
	}
	t.Logf("resolved %v; heap %d MB", fm.FontLocation(face.Font), m.HeapAlloc>>20)
}

// The label cache is bounded by the bytes its entries hold as well as by
// count: a stream of distinct labels keeps each generation in budget.
func testLabelCacheByteBudget(t *testing.T) {
	sh := NewShaperFor(false)
	defer ForgetShaper(sh)
	lc := labelCacheFor(sh)
	gtx := layout.Context{
		Ops:         new(op.Ops),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(2000, 200)},
	}
	rotated := false
	for i := 0; i < 3000; i++ {
		gtx.Ops.Reset()
		drawText(gtx, sh, LabelOpts{Font: Font(Regular), Size: 15, MaxLines: 1},
			fmt.Sprintf("The quick brown fox %d jumps over the lazy dog %d times", i, i*7), 0)
		lc.mu.Lock()
		rotated = rotated || lc.prev != nil
		over := lc.bytes > maxLabelCacheBytes && len(lc.m) > 1
		lc.mu.Unlock()
		if over {
			t.Fatalf("label %d: a generation holds %d bytes, budget %d", i, lc.bytes, maxLabelCacheBytes)
		}
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	sum := 0
	for _, e := range lc.m {
		sum += e.bytes
	}
	if sum != lc.bytes {
		t.Errorf("the cache counts %d bytes, its labels hold %d", lc.bytes, sum)
	}
	if !rotated {
		t.Errorf("3000 labels (%d bytes in the current generation) never rotated the cache", lc.bytes)
	}
}

func penTri(ops *op.Ops, x float32) (q PathPen) {
	q.Begin(ops)
	q.MoveTo(f32.Pt(0, 0))
	q.LineTo(f32.Pt(x, 0))
	q.LineTo(f32.Pt(x, x))
	q.Close()
	return q
}

func testPathPenDedupesByContent(t *testing.T) {
	var frame op.Ops
	a, b, c := penTri(&frame, 10), penTri(&frame, 10), penTri(&frame, 11)
	sa, sb, sc := a.End(), b.End(), c.End()
	if sa != sb {
		t.Error("same shape built twice should give the same PathSpec")
	}
	if sa == sc {
		t.Error("different shapes share a PathSpec")
	}
	if RRectPath(20, 10, 4) != RRectPath(20, 10, 4) || RRectPath(20, 10, 4) == RRectPath(21, 10, 4) {
		t.Error("RRectPath cache keyed wrong")
	}
}

func BenchmarkPathPenHit(b *testing.B) {
	var frame op.Ops
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		q := penTri(&frame, 10)
		q.End()
	}
}

func testCachedRRect(t *testing.T) {
	a := clip.RRect{Rect: image.Rect(0, 0, 80, 36), NW: 8, SW: 8}
	b := a
	b.NE = 8
	if CachedRRect(a) != CachedRRect(a) || CachedRRect(a) == CachedRRect(b) {
		t.Error("CachedRRect keyed wrong")
	}
}
