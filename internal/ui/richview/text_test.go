package richview

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"gioui.org/font"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func TestTextShaping(t *testing.T) {
	t.Run("CSSRadii", testCSSRadii)
	t.Run("IsCJKEveryRune", testIsCJKEveryRune)
	t.Run("GiantViewLaysOutAsExpanded", testGiantViewLaysOutAsExpanded)
	t.Run("GiantViewRecordsNearTheScreen", testGiantViewRecordsNearTheScreen)
	t.Run("ListHugeOffsetDraws", testListHugeOffsetDraws)
	t.Run("WordCacheByteBudget", testWordCacheByteBudget)
}

// Radii that don't fit a side scale down together the way CSS does
// (Backgrounds 3, corner curve overlap); radii that fit are left alone.
func testCSSRadii(t *testing.T) {
	for _, c := range []struct {
		r      image.Rectangle
		in     [4]float32
		want   [4]float32
		scaled bool
	}{
		// .c-message_attachment__border: 4px wide, border-radius 8px → 2px ends
		{image.Rect(0, 0, 4, 40), [4]float32{8, 8, 8, 8}, [4]float32{2, 2, 2, 2}, true},
		// at 1.25x: 5px wide, radius 10 → 2.5
		{image.Rect(0, 0, 5, 50), [4]float32{10, 10, 10, 10}, [4]float32{2.5, 2.5, 2.5, 2.5}, true},
		// shorter than wide too: the smaller factor wins (3/16)
		{image.Rect(0, 0, 4, 3), [4]float32{8, 8, 8, 8}, [4]float32{1.5, 1.5, 1.5, 1.5}, true},
		// per-corner: only the left corners, the top side limits (4/8)
		{image.Rect(0, 0, 4, 40), [4]float32{8, 0, 0, 8}, [4]float32{4, 0, 0, 4}, true},
		// a card, a pill: unchanged
		{image.Rect(0, 0, 300, 80), [4]float32{8, 8, 8, 8}, [4]float32{8, 8, 8, 8}, false},
		{image.Rect(0, 0, 60, 20), [4]float32{10, 10, 10, 10}, [4]float32{10, 10, 10, 10}, false},
		{image.Rect(0, 0, 4, 40), [4]float32{}, [4]float32{}, false},
	} {
		got, scaled := cssRadii(c.r, c.in)
		if got != c.want || scaled != c.scaled {
			t.Errorf("cssRadii(%v, %v) = %v, %v; want %v, %v", c.r, c.in, got, scaled, c.want, c.scaled)
		}
	}
}

// The coloured bar beside an attachment (a Dokploy/Uptime-Kuma style bot
// post: green bar, a "Time" field) and a quote's bar are 4px boxes with
// border-radius 8px, which Slack draws as a 4px stadium (2px round ends,
// flush with the block's top and bottom). clip.RRect with radius 8 on a
// 4px box crossed itself: horns past both ends of the bar.
func TestSideBarEnds(t *testing.T) {
	green := color.NRGBA{R: 0x2e, G: 0xb8, B: 0x86, A: 0xff}
	st := newTestStyle()
	// a quote bar dark enough to tell a rounded end pixel from a solid one
	// (#ddd on white is only 34 levels apart)
	st.Palette.QuoteBar = color.NRGBA{R: 0x12, G: 0x64, B: 0xa3, A: 0xff}
	quote := doc(rt.Block{Kind: rt.Quote, Children: []rt.Block{para(txt("quoted line one")), para(txt("quoted line two"))}})
	for _, c := range []struct {
		name string
		d    rt.Doc
		col  color.NRGBA
	}{
		{"attachment fields", attDoc("", slack.Attachment{ID: 1, Color: "#2eb886", Fields: []slack.AttachmentField{{Title: "Time", Value: "Sat, 15 Nov 2026 10:00:00"}}}), green},
		{"attachment text", attDoc("", slack.Attachment{ID: 1, Color: "#2eb886", Title: "Server restarted", Text: "all good"}), green},
		{"quote", quote, st.Palette.QuoteBar},
	} {
		t.Run(c.name, func(t *testing.T) {
			const w, pad = 400, 20
			v := layoutAt(st, c.d, Options{}, w-2*pad)
			var br image.Rectangle
			for _, b := range v.d.boxes {
				if b.kind == bFill && b.fill == c.col && b.r.Dx() == 4 {
					br = b.r
					break
				}
			}
			if br.Dy() < 16 {
				t.Fatalf("no 4px bar in %+v", v.d.boxes)
			}
			h := v.d.size.Y + 2*pad
			var ops op.Ops
			paint.FillShape(&ops, st.Palette.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
			tr := op.Offset(image.Pt(pad, pad)).Push(&ops)
			v.Layout(testGtx(&ops, w-2*pad), st, &recHandler{})
			tr.Pop()
			img := pixeltest.Render(t, w, h, &ops)
			br = br.Add(image.Pt(pad, pad))

			// nothing of the bar's colour beside it or past its ends
			for _, out := range []image.Rectangle{
				image.Rect(br.Min.X-8, br.Min.Y-8, br.Min.X, br.Max.Y+8),
				image.Rect(br.Max.X, br.Min.Y-8, br.Max.X+8, br.Max.Y+8),
				image.Rect(br.Min.X, br.Min.Y-8, br.Max.X, br.Min.Y),
				image.Rect(br.Min.X, br.Max.Y, br.Max.X, br.Max.Y+8),
			} {
				if n := pixeltest.Ink(img, out, c.col, st.Palette.Panel); n > 0 {
					t.Errorf("%d px of bar colour in %v outside the bar %v", n, out, br)
				}
			}
			// solid between the 2px ends
			body := image.Rect(br.Min.X, br.Min.Y+2, br.Max.X, br.Max.Y-2)
			if n := pixeltest.Count(img, body, c.col, 4); n != body.Dx()*body.Dy() {
				t.Errorf("bar body %v: %d of %d px solid", body, n, body.Dx()*body.Dy())
			}
			// round 2px ends: the first and last rows are partly covered
			// (no pixel solid, some ink), flush with the bar's box
			for _, row := range []image.Rectangle{
				image.Rect(br.Min.X, br.Min.Y, br.Max.X, br.Min.Y+1),
				image.Rect(br.Min.X, br.Max.Y-1, br.Max.X, br.Max.Y),
			} {
				if n := pixeltest.Count(img, row, c.col, 4); n > 0 {
					t.Errorf("end row %v: %d solid px, want a rounded end", row, n)
				}
				if n := pixeltest.Ink(img, row, c.col, st.Palette.Panel); n == 0 {
					t.Errorf("end row %v: no ink, the bar is short of its box", row)
				}
			}
		})
	}
}

// testIsCJKEveryRune: isCJK's fast rejection below U+1100 changes nothing:
// for every rune it's the four scripts' tables.
func testIsCJKEveryRune(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		want := unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
			unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
		if got := isCJK(r); got != want {
			t.Fatalf("isCJK(%U) = %v, the tables say %v", r, got, want)
		}
	}
}

// giantLines is n lines the giant-wall fixture's shape (one word each),
// every 97th a sentence long enough to wrap at 400px, every 13th two
// words, so lazy lines, shifted words and wrapped lines all occur.
func giantLines(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte('\n')
		}
		switch {
		case i%97 == 50:
			b.WriteString(strings.Repeat(fmt.Sprintf("sentence%d words ", i), 8))
		case i%13 == 5:
			fmt.Fprintf(&b, "two%d wordsMMW", i)
		default:
			fmt.Fprintf(&b, "w%dqx-%d", i, i%11)
		}
	}
	return b.String()
}

func giantDocs(text string) (raw, expanded rt.Doc) {
	sp := rt.Span{Kind: rt.Text, Text: text, Br: rt.BrRawFirst}
	raw = doc(para(sp))
	expanded = doc(para(rt.Expand([]rt.Span{sp})...))
	return
}

// testGiantViewLaysOutAsExpanded: a raw span lays out as the spans it
// stands for: the same lines at the same heights, the same text, the
// same words, and once shaped (materialize) each in the same place; lazy
// words are only the lines that can't wrap.
func testGiantViewLaysOutAsExpanded(t *testing.T) {
	st := newTestStyle()
	rawDoc, expDoc := giantDocs(giantLines(3000))
	giantViewAsExpanded(t, st, "paragraph", rawDoc, expDoc, true)
	// a quote's and a code block's, a bold one's: 256 lines and more as
	// one raw span each (Slack's rich_text_quote, rich_text_preformatted),
	// the code block's with indented and blank lines and lines of spaces
	var code strings.Builder
	for i := 0; i < 1200; i++ {
		switch i % 7 {
		case 3:
			code.WriteString("    \n")
		case 5:
			code.WriteString("\n")
		default:
			fmt.Fprintf(&code, "%sline%d(x, y)\n", strings.Repeat("  ", i%4), i)
		}
	}
	for _, c := range []struct {
		name string
		kind rt.BlockKind
		sp   rt.Span
	}{
		{"quote", rt.Quote, rt.Span{Kind: rt.Text, Text: giantLines(1200), Br: rt.BrRawLead}},
		{"bold", rt.Paragraph, rt.Span{Kind: rt.Text, Text: giantLines(1200), Br: rt.BrRawFirst, Style: rt.Bold}},
		{"code block", rt.Preformatted, rt.Span{Kind: rt.Text, Text: code.String(), Br: rt.BrRawPre}},
	} {
		raw := doc(rt.Block{Kind: c.kind, Spans: []rt.Span{c.sp}})
		exp := doc(rt.Block{Kind: c.kind, Spans: rt.Expand([]rt.Span{c.sp})})
		giantViewAsExpanded(t, st, c.name, raw, exp, false)
	}
}

// giantViewAsExpanded checks that rawDoc lays out as expDoc, the spans
// its raw spans stand for (lazy: it must have lazy words).
func giantViewAsExpanded(t *testing.T, st *Style, name string, rawDoc, expDoc rt.Doc, lazy bool) {
	t.Helper()
	for _, w := range []int{400, 900} {
		a := layoutAt(st, rawDoc, Options{}, w)
		b := layoutAt(st, expDoc, Options{}, w)
		if lazy && a.d.lazyN == 0 {
			t.Fatalf("%s %dpx: no lazy words", name, w)
		}
		if b.d.lazyN != 0 {
			t.Fatalf("%s %dpx: lazy words without a raw span", name, w)
		}
		if a.d.size.Y != b.d.size.Y || len(a.d.lines) != len(b.d.lines) || string(a.d.plain) != string(b.d.plain) || len(a.d.frags) != len(b.d.frags) {
			t.Fatalf("%s %dpx: %d px, %d lines, %d frags; expanded %d px, %d lines, %d frags", name, w, a.d.size.Y, len(a.d.lines), len(a.d.frags), b.d.size.Y, len(b.d.lines), len(b.d.frags))
		}
		for i := range a.d.lines {
			if la, lb := a.d.lines[i], b.d.lines[i]; la != lb {
				t.Fatalf("%s %dpx: line %d %+v, expanded %+v", name, w, i, la, lb)
			}
		}
		a.setClip()
		a.materialize(st)
		for i := range a.d.frags {
			fa, fb := &a.d.frags[i], &b.d.frags[i]
			if fa.sh == nil || fa.sh.str != fb.sh.str || fa.p0 != fb.p0 || fa.p1 != fb.p1 || fa.y != fb.y || fa.top != fb.top || fa.bot != fb.bot ||
				math.Abs(float64(fa.x-fb.x)) > 0.05 || math.Abs(float64(fa.w-fb.w)) > 0.001 {
				t.Fatalf("%s %dpx: frag %d (%q) at %.3f w %.3f y %d, expanded (%q) at %.3f w %.3f y %d", name, w, i, string(a.d.plain[fa.p0:fa.p1]), fa.x, fa.w, fa.y, fb.sh.str, fb.x, fb.w, fb.y)
			}
		}
	}
}

// testGiantViewRecordsNearTheScreen: a View taller than three screens,
// told where it is on screen, records and shapes only the lines within a
// screen of the visible part, records again as that part moves (from its
// top or its bottom edge), and gives the words it left back.
func testGiantViewRecordsNearTheScreen(t *testing.T) {
	st := newTestStyle()
	rawDoc, _ := giantDocs(giantLines(5000))
	v := New(rawDoc, Options{})
	var ops op.Ops
	const screen = 900
	shaped := func() (n, outside int) {
		for i := range v.d.frags {
			if f := &v.d.frags[i]; f.sh != nil && f.lazy != 0 {
				n++
				if f.bot <= v.clipA || f.top >= v.clipB {
					outside++
				}
			}
		}
		return
	}
	for _, c := range []struct {
		name string
		win  Window
		a, b int // the part on screen, in the View
	}{
		{"top", Window{Edge: 0, Height: screen}, 0, screen},
		{"middle", Window{Edge: -40000, Height: screen}, 40000, 40000 + screen},
		{"bottom", Window{Edge: screen, Bottom: true, Height: screen}, -1, -1},
	} {
		ops.Reset()
		v.SetWindow(c.win)
		v.Layout(testGtx(&ops, 600), st, nil)
		if c.a < 0 {
			c.a, c.b = v.d.size.Y-screen, v.d.size.Y
		}
		if !v.clipOn || v.clipA > c.a || v.clipB < c.b || v.clipB-v.clipA > 3*screen+1 {
			t.Fatalf("%s: recorded [%d, %d) of %d px (clip %v), on screen [%d, %d)", c.name, v.clipA, v.clipB, v.d.size.Y, v.clipOn, c.a, c.b)
		}
		n, outside := shaped()
		if lines := 3 * screen / 22; n == 0 || n > 2*lines || outside > 0 {
			t.Errorf("%s: %d lazy words shaped, %d of them away from the screen; about %d lines are near it", c.name, n, outside, lines)
		}
	}
	// a move within the recorded range records nothing again
	v.SetWindow(Window{Edge: -40000, Height: screen})
	ops.Reset()
	v.Layout(testGtx(&ops, 600), st, nil)
	a := v.clipA
	v.SetWindow(Window{Edge: -40000 - screen/2, Height: screen})
	ops.Reset()
	v.Layout(testGtx(&ops, 600), st, nil)
	if v.clipA != a {
		t.Errorf("half a screen moved the recording: [%d…) after [%d…)", v.clipA, a)
	}
	// no window: all of it, as before
	v.SetWindow(Window{})
	ops.Reset()
	v.Layout(testGtx(&ops, 600), st, nil)
	if n, _ := shaped(); v.clipOn || n != v.d.lazyN {
		t.Errorf("without a window: clip %v, %d of %d lazy words shaped", v.clipOn, n, v.d.lazyN)
	}
}

// listBlocks is one ordered rich_text_list at indent and offset (JSON
// numbers as a sender wrote them), its items "x" and "y".
func listBlocks(indent, offset string) string {
	item := func(s string) string {
		return `{"type":"rich_text_section","elements":[{"type":"text","text":"` + s + `"}]}`
	}
	return `[{"type":"rich_text","elements":[{"type":"rich_text_list","style":"ordered","indent":` + indent +
		`,"offset":` + offset + `,"elements":[` + item("x") + `,` + item("y") + `]}]}]`
}

// listMarkers lays doc out at 600px and returns its list markers, the
// "N." texts drawn before the items (nil if the layout outlasts d).
func listMarkers(t *testing.T, blocks string, d time.Duration) []string {
	t.Helper()
	doc := kitDoc(t, blocks)
	done := make(chan []string, 1)
	go func() {
		v := layoutAt(newTestStyle(), doc, Options{}, 600)
		var out []string
		for i := range v.d.frags {
			if f := &v.d.frags[i]; f.kind == fText && f.sh != nil && f.p0 < 0 && strings.HasSuffix(f.sh.str, ".") {
				out = append(out, f.sh.str)
			}
		}
		done <- out
	}()
	select {
	case m := <-done:
		return m
	case <-time.After(d):
		t.Errorf("laying out the list took more than %v", d)
		return nil
	}
}

// testListHugeOffsetDraws (the review of bkc-128): an ordered list at
// indent 2 draws lower-roman markers, and toRoman wrote one "m" per
// thousand, so a sender's offset of 1e9 drew a megabyte-long marker and
// one of 4.6e18 looped until the conversation hung. The browser keeps the
// counter in 32 bits (Slack's counter-reset "list-2 {offset}") and
// lower-roman falls back to decimal above 3999.
func testListHugeOffsetDraws(t *testing.T) {
	for _, c := range []struct {
		offset string
		want   []string
	}{
		{"3997", []string{"mmmcmxcviii.", "mmmcmxcix."}},
		{"3998", []string{"mmmcmxcix.", "4000."}},
		{"999999999", []string{"1000000000.", "1000000001."}},
		{"4611686018427387904", []string{"2147483647.", "2147483647."}},
	} {
		got := listMarkers(t, listBlocks("2", c.offset), 5*time.Second)
		if len(got) != len(c.want) || (len(got) == 2 && (got[0] != c.want[0] || got[1] != c.want[1])) {
			short := make([]string, len(got))
			for i, s := range got {
				short[i] = s[:min(len(s), 24)]
			}
			t.Errorf("offset %s: markers %q (%d), want %q", c.offset, short, len(got), c.want)
		}
		if t.Failed() {
			return // the next offset is bigger: the old toRoman never finishes it
		}
	}
}

// The shaped-word cache is bounded by the bytes its words' glyphs and
// outlines hold, not only by their count (shape.go: at the Hack Club
// account's scale 16,000 words held 120 MB): drawing a stream of distinct
// words keeps the two generations under twice maxCachedWordBytes, and a
// word drawn again after a rotation is the same word, outline and all.
func testWordCacheByteBudget(t *testing.T) {
	st := newTestStyle()
	k := faceKey{f: font.Font{Typeface: st.Face}, size: fixedPx(15)}
	first := st.word(k, "firstword")
	p0, _ := st.pathOf(first, true)
	retained := func() (n int) {
		for _, w := range st.words {
			n += w.bytes
		}
		for wk, w := range st.prev {
			if _, dup := st.words[wk]; !dup {
				n += w.bytes
			}
		}
		return n
	}
	most := 0
	for i := 0; i < 40000; i++ {
		w := st.word(k, "wordnumber"+strconv.Itoa(i)+"withsomelength")
		st.pathOf(w, true)
		if i%997 == 0 {
			most = max(most, retained())
		}
	}
	most = max(most, retained())
	if most > 2*maxCachedWordBytes+(1<<20) {
		t.Fatalf("the word cache held %d bytes, budget 2 × %d", most, maxCachedWordBytes)
	}
	if most < maxCachedWordBytes/2 {
		t.Fatalf("the word cache held only %d bytes: the byte budget isn't what rotates it", most)
	}
	again := st.word(k, "firstword")
	if again.str != "firstword" || again.adv != first.adv || len(again.glyphs) != len(first.glyphs) {
		t.Fatalf("firstword reshaped wrong: %q adv %v (was %v)", again.str, again.adv, first.adv)
	}
	if p, _ := st.pathOf(again, true); theme.PathBytes(p, len(again.glyphs)) == 0 || theme.PathBytes(p0, len(first.glyphs)) == 0 {
		t.Fatal("firstword has no outline")
	}
}
