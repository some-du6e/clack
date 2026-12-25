package richview

import (
	"encoding/json"
	"image"
	"image/color"
	"reflect"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func TestCodeSpans(t *testing.T) {
	t.Run("AttachmentLineHeights", testAttachmentLineHeights)
	t.Run("InlineCodeJoins", testInlineCodeJoins)
	t.Run("AnimatedEmojiDrawnLive", testAnimatedEmojiDrawnLive)
}

// .c-message_attachment__body and __pretext are 15px/1.5, the footer
// 12px/1.25.
func testAttachmentLineHeights(t *testing.T) {
	d := attDoc("x", slack.Attachment{ID: 1, Pretext: "Before", Title: "Heading", Text: "alpha\nbravo", Footer: "Footnote"})
	v := New(d, Options{})
	v.relayout(newTestStyle(), 600, 2, 2)
	for word, want := range map[string]int{"Before": 45, "Heading": 45, "alpha": 45, "bravo": 45, "Footnote": 30} {
		f := findFrag(t, &v.d, word)
		if got := f.bot - f.top; got != want {
			t.Errorf("%q line is %dpx at 2x, want %d", word, got, want)
		}
	}
}

// testInlineCodeJoins: code elements side by side are one chip, as
// Slack's decorateInlineCode makes them (the first's right cap and the
// next's left cap go: .c-mrkdwn__code--no_right_cap / --no_left_cap), a
// code-styled mention included, whose pill sits inside the chip. Karim's
// GitHub help message (2026-12-18): "`@GitHub` `[your prompt]`" as one
// code run broke into a pill and a separate chip.
func testInlineCodeJoins(t *testing.T) {
	st := NewStyle(themeShaper(), noImages{}, DarkPalette())
	d := doc(para(txt("try "),
		rt.Span{Kind: rt.User, ID: pwApp, Text: "@GitHub", Style: rt.Code},
		rt.Span{Kind: rt.Text, Text: " [your prompt]", Style: rt.Code},
		txt(" now")))
	v := layoutAt(st, d, Options{}, 600)
	var chips []box
	for _, b := range v.d.boxes {
		if b.kind == bBorder && b.inline {
			chips = append(chips, b)
		}
	}
	if len(chips) != 2 {
		t.Fatalf("%d code chip pieces, want 2 (around the mention, then the text's): %+v", len(chips), chips)
	}
	a, b := chips[0], chips[1]
	if a.r.Dx() <= 0 || b.r.Dx() <= 0 {
		t.Fatalf("an empty chip: %v, %v", a.r, b.r)
	}
	if d := b.r.Min.X - a.r.Max.X; d < -1 || d > 1 {
		t.Errorf("the chips don't touch: %v then %v", a.r, b.r)
	}
	if a.cut&cutEnd == 0 || b.cut&cutStart == 0 {
		t.Errorf("the joined sides keep their caps: first cut %b, second cut %b", a.cut, b.cut)
	}
	if a.cut&cutStart != 0 || b.cut&cutEnd != 0 {
		t.Errorf("the run's outer ends lost their caps: first cut %b, second cut %b", a.cut, b.cut)
	}
	pill := pwFrag(&v.d, "@GitHub")
	if pill == nil {
		t.Fatal("no @GitHub frag")
	}
	if pill.x < float32(a.r.Min.X) || pill.x+pill.w > float32(a.r.Max.X)+0.5 {
		t.Errorf("the mention (%v..%v) isn't inside its chip %v", pill.x, pill.x+pill.w, a.r)
	}
}

// A synthetic app message with the element sequence of the reported
// blank code chip: emoji, text, code "@Abcd" (a text element, not a
// mention), text, bold, text, bold, text, italic.
const codeAfterEmoji = `{"ts":"1.0","bot_id":"B1","text":"x","blocks":[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[
{"type":"emoji","name":"robot_face"},
{"type":"text","text":" Ask "},
{"type":"text","text":"@Abcd","style":{"code":true}},
{"type":"text","text":" about "},
{"type":"text","text":"this","style":{"bold":true}},
{"type":"text","text":" or "},
{"type":"text","text":"that","style":{"bold":true}},
{"type":"text","text":", "},
{"type":"text","text":"soon","style":{"italic":true}}]}]}]}`

type codeRes struct{}

func (codeRes) UserName(string) string      { return "" }
func (codeRes) ChannelName(string) string   { return "" }
func (codeRes) UsergroupName(string) string { return "" }
func (codeRes) SelfID() string              { return "U0" }
func (codeRes) Emoji(name string) (string, string, bool) {
	return "https://e.test/" + name + ".png", "", true
}

var themeShaper = sync.OnceValue(theme.NewShaper) // Lato + system fonts, as in the app

func codeDoc(t *testing.T) rt.Doc {
	t.Helper()
	var m slack.Message
	if err := json.Unmarshal([]byte(codeAfterEmoji), &m); err != nil {
		t.Fatal(err)
	}
	d := rt.FromMessage(codeRes{}, &m)
	var code []rt.Span
	for _, b := range d.Blocks {
		for _, s := range b.Spans {
			if s.Style&rt.Code != 0 {
				code = append(code, s)
			}
		}
	}
	if len(code) != 1 || code[0].Kind != rt.Text || code[0].Text != "@Abcd" {
		t.Fatalf("code spans %+v, want one plain Text \"@Abcd\" (no mention)", code)
	}
	return d
}

func hasSegments(p clip.PathSpec) bool { return reflect.ValueOf(p).FieldByName("hasSegments").Bool() }

// TestCodeSpanAfterEmoji: the code chip's glyphs are real outlines in the
// code font and colour, inside the CodeBg box, drawn after it; and (with a
// GPU) its pixels show CodeText over CodeBg. Light and dark.
func TestCodeSpanAfterEmoji(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		pal := LightPalette()
		if dark {
			name, pal = "dark", DarkPalette()
		}
		t.Run(name, func(t *testing.T) {
			st := NewStyle(themeShaper(), noImages{}, pal)
			const w, h = 420, 40
			v := layoutAt(st, codeDoc(t), Options{}, w)
			f := findFrag(t, &v.d, "@Abcd")
			if f.col != pal.CodeText || f.size != 12 {
				t.Fatalf("code frag colour %v size %d, want %v 12", f.col, f.size, pal.CodeText)
			}
			if f.target >= 0 || f.comp != 0 {
				t.Fatalf("code frag is clickable/a component (target %d comp %d): a mention?", f.target, f.comp)
			}
			if !hasSegments(st.Shaper.Shape(f.sh.glyphs)) {
				t.Fatal("code glyphs have no outline (drawn as nothing)")
			}
			if p, ok := st.emboldenedOf(f.sh, 0.3); ok && !hasSegments(p) {
				t.Fatal("emboldened code glyphs have no outline")
			}
			bs := boxesOf(&v.d, bBorder)
			if len(bs) != 1 || !boxContainsFrag(bs[0], f) || bs[0].fill != pal.CodeBg || bs[0].stroke != pal.CodeBorder {
				t.Fatalf("code boxes %+v around %v", bs, f)
			}
			box := bs[0]
			for _, b := range v.d.boxes {
				if b.layer != 0 && b.r.Overlaps(box.r) {
					t.Fatalf("a box drawn above the text covers the code chip: %+v", b)
				}
			}

			var ops op.Ops
			paint.FillShape(&ops, pal.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
			gtx := testGtx(&ops, w)
			v.Layout(gtx, st, &recHandler{})
			img := pixeltest.Render(t, w, h, &ops)
			in := box.r.Inset(2)
			if n := pixeltest.Ink(img, in, pal.CodeText, pal.CodeBg); n < 12 {
				t.Errorf("%d CodeText pixels in the code chip %v, want ≥12 (blank chip)", n, in)
			}
			if n := pixeltest.Count(img, in, pal.CodeBg, 3); n < in.Dx()*in.Dy()/3 {
				t.Errorf("only %d CodeBg pixels in the chip %v", n, in)
			}
		})
	}
}

// TestEmojiTooltip: resting on an emoji shows its :name: (with the skin
// tone) in Slack's dark tooltip after EmojiTipDelay, above the emoji.
func TestEmojiTooltip(t *testing.T) {
	em := func(id string) rt.Span { return rt.Span{Kind: rt.Emoji, ID: id, URL: "https://e.test/" + id + ".png"} }
	d := doc(para(txt("one")), para(txt("two")), para(txt("three")), para(txt("wave "), em("wave::skin-tone-3"), txt(" and "), em("robot_face")))
	st := NewStyle(themeShaper(), noImages{}, LightPalette())
	v := New(d, Options{})
	var r input.Router
	var ops op.Ops
	const w, h = 400, 200
	t0 := time.Unix(1000, 0)
	frame := func(now time.Time) {
		ops.Reset()
		paint.FillShape(&ops, st.Palette.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(w, h))}
		v.Layout(gtx, st, &recHandler{})
		r.Frame(&ops)
	}
	frame(t0)
	var ems []*frag
	for i := range v.d.frags {
		if f := &v.d.frags[i]; f.kind == fImage {
			ems = append(ems, f)
		}
	}
	if len(ems) != 2 {
		t.Fatalf("%d emoji frags", len(ems))
	}
	for i, want := range []string{":wave::skin-tone-3:", ":robot_face:"} {
		f := ems[i]
		c := f32.Pt(f.x+float32(f.size)/2, float32(f.y+f.size/2))
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: c})
		frame(t0)
		if got, ok := v.HoveredEmoji(); !ok || got != want {
			t.Fatalf("hovered %q %v, want %q", got, ok, want)
		}
	}
	f := ems[1]
	above := image.Rect(int(f.x)-10, f.y-30, int(f.x)+f.size+10, f.y-8)
	frame(t0.Add(100 * time.Millisecond))
	early := pixeltest.Render(t, w, h, &ops)
	frame(t0.Add(EmojiTipDelay + 10*time.Millisecond))
	late := pixeltest.Render(t, w, h, &ops)
	if n := pixeltest.Count(early, above, st.Palette.TooltipBg, 8); n > 0 {
		t.Errorf("tooltip before the delay (%d px)", n)
	}
	if n := pixeltest.Count(late, above, st.Palette.TooltipBg, 8); n < 100 {
		t.Errorf("no tooltip above the emoji after the delay (%d px)", n)
	}
	if n := pixeltest.Ink(late, above, st.Palette.TooltipText, st.Palette.TooltipBg); n < 10 {
		t.Errorf("tooltip has no text (%d px)", n)
	}

	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(2, 2)})
	frame(t0.Add(time.Second))
	if _, ok := v.HoveredEmoji(); ok {
		t.Fatal("still hovering an emoji over plain text")
	}
}

type animImages struct{ *fakeImages }

func (animImages) Animated(url string, px int) bool { return url == "https://e.test/party.gif" }

// Animated emoji are drawn every frame (asking the cache for the current
// frame), not frozen in the recorded ops; still emoji stay recorded.
func testAnimatedEmojiDrawnLive(t *testing.T) {
	imgs := animImages{newFakeImages()}
	imgs.ready = true
	st := NewStyle(sharedShaper(), imgs, LightPalette())
	d := doc(para(txt("party "), rt.Span{Kind: rt.Emoji, ID: "party", URL: "https://e.test/party.gif"},
		rt.Span{Kind: rt.Emoji, ID: "smile", URL: "https://e.test/smile.png"}))
	v := New(d, Options{})
	var ops op.Ops
	frame := func() {
		ops.Reset()
		v.Layout(testGtx(&ops, 400), st, &recHandler{})
	}
	frame()
	if len(v.live) != 1 || v.d.frags[v.live[0]].url != "https://e.test/party.gif" {
		t.Fatalf("live frags %v", v.live)
	}
	n := imgs.gets
	frame()
	frame()
	if got := imgs.gets - n; got != 2 {
		t.Fatalf("%d image lookups over 2 frames, want 2 (the animated emoji only)", got)
	}
}

// TestSelectionOverCode: selected text in a code block and in an inline
// code chip shows the selection highlight, under the glyphs. Chromium
// paints ::selection with the text, after the backgrounds below it, so
// in Slack the highlight is visible over the code block and the chip;
// here their fills are opaque (Palette.flat), and painted over the
// selection they hid it (Karim, α.85). Light and dark.
func TestSelectionOverCode(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name, pal := "light", LightPalette()
		if dark {
			name, pal = "dark", DarkPalette()
		}
		t.Run(name, func(t *testing.T) {
			st := NewStyle(themeShaper(), noImages{}, pal)
			p := &st.Palette
			d := doc(
				para(txt("before the code")),
				rt.Block{Kind: rt.Preformatted, Spans: []rt.Span{txt("selectedcodeline")}},
				para(txt("a "), rt.Span{Kind: rt.Text, Text: "chipword", Style: rt.Code}, txt(" b")),
			)
			const w = 420
			v := layoutAt(st, d, Options{}, w)
			pre := findFrag(t, &v.d, "selectedcodeline")
			chip := findFrag(t, &v.d, "chipword")
			h := v.d.size.Y + 4

			render := func(selected bool) *image.RGBA {
				var ops op.Ops
				paint.FillShape(&ops, p.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
				v.selA, v.selB = 0, 0
				if selected {
					v.selA, v.selB = 0, 1<<20 // all of it
				}
				v.Layout(testGtx(&ops, w), st, &recHandler{})
				return pixeltest.Render(t, w, h, &ops)
			}
			inner := func(f *frag) image.Rectangle {
				r := fragRect(f)
				return image.Rect(r.Min.X+1, r.Min.Y+1, r.Max.X-1, r.Max.Y-1)
			}
			plain, sel := render(false), render(true)
			for _, c := range []struct {
				what string
				f    *frag
				bg   color.NRGBA
			}{{"code block", pre, p.PreBg}, {"inline code", chip, p.CodeBg}} {
				r := inner(c.f)
				area := r.Dx() * r.Dy()
				bg := c.bg
				// unselected, the frag's box is mostly its background
				if n := pixeltest.Count(plain, r, bg, 3); n < area/3 {
					t.Fatalf("%s: only %d of %d pixels are its background %v unselected (wrong box?)", c.what, n, area, bg)
				}
				// selected, its background shows nowhere under the text: the
				// highlight covers it
				if n := pixeltest.Count(sel, r, bg, 3); n > area/10 {
					t.Errorf("%s: %d of %d pixels still the bare background %v with the text selected: the box hides the selection", c.what, n, area, bg)
				}
				// and the glyphs are drawn over the highlight: as many of
				// their pixels keep the text colour as unselected
				before, after := pixeltest.Count(plain, r, c.f.col, 60), pixeltest.Count(sel, r, c.f.col, 60)
				if before < 2 {
					t.Fatalf("%s: %d text-coloured pixels unselected (no glyphs?)", c.what, before)
				}
				if after < before/2 {
					t.Errorf("%s: %d text-coloured pixels selected, %d unselected: the highlight covers the glyphs", c.what, after, before)
				}
			}
		})
	}
}
