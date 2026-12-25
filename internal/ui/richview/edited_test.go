package richview

import (
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// EditedLabel's tooltip with an editedByUserId (Y5SQ): the message_kit
// string "{dateTime} by {name}".
func TestEditedByTip(t *testing.T) {
	if got := editedByTip("Today at 9:12 AM", "ben"); got != "Today at 9:12 AM by ben" {
		t.Errorf("%q", got)
	}
}

// Slack's insertMessageLabelIntoBlocks (boot-shared bhnT, the message
// blocks' renderer x48o): with Block Kit blocks the "(edited)" label goes
// inside the last block only when that one is rich_text; otherwise it is a
// rich_text block of its own after the blocks, no leading space. Karim's
// vote message (2026-11-10: a section, then two actions blocks) had it
// after "Downvotes: 11" instead of under the buttons. Text without Block
// Kit blocks keeps it after its last text block.
func TestEditedPlacementWithBlockKit(t *testing.T) {
	st := newTestStyle()
	vote := doc(
		rt.Block{Kind: rt.Section, Kit: true, Spans: []rt.Span{txt("Upvotes: 0")}},
		rt.Block{Kind: rt.Actions, Kit: true, Buttons: []rt.Button{{Text: "Upvote"}}},
		rt.Block{Kind: rt.Actions, Kit: true, Buttons: []rt.Button{{Text: "Downvote"}}},
	)
	v := layoutAt(st, vote, Options{Edited: true}, 400)
	ed := findFrag(t, &v.d, "(edited)")
	btnBottom := 0
	for _, b := range v.d.boxes {
		if b.kind == bBorder {
			btnBottom = max(btnBottom, b.r.Max.Y)
		}
	}
	if btnBottom == 0 {
		t.Fatal("no buttons drawn")
	}
	if ed.top < btnBottom {
		t.Errorf("(edited) at y %d..%d, want a line under the buttons (they end at %d)", ed.top, ed.bot, btnBottom)
	}
	if sec := findFrag(t, &v.d, "Upvotes:"); ed.line == sec.line {
		t.Errorf("(edited) is on the section's line")
	}

	// the last block is a section (not rich_text): a line of its own
	v = layoutAt(st, doc(rt.Block{Kind: rt.Section, Kit: true, Spans: []rt.Span{txt("Deployed")}}), Options{Edited: true}, 400)
	if ed, sec := findFrag(t, &v.d, "(edited)"), findFrag(t, &v.d, "Deployed"); ed.line == sec.line {
		t.Errorf("after a section, (edited) shares its line")
	}

	// rich_text last, after Block Kit blocks: inline at its end
	v = layoutAt(st, doc(rt.Block{Kind: rt.Section, Kit: true, Spans: []rt.Span{txt("Header")}}, para(txt("closing"))), Options{Edited: true}, 400)
	if ed, last := findFrag(t, &v.d, "(edited)"), findFrag(t, &v.d, "closing"); ed.line != last.line {
		t.Errorf("rich_text last: (edited) on line %d, want the rich_text's line %d", ed.line, last.line)
	}

	// no Block Kit: after the last text, above an actions run (as before)
	v = layoutAt(st, doc(para(txt("plain")), rt.Block{Kind: rt.Actions, Buttons: []rt.Button{{Text: "Go"}}}), Options{Edited: true}, 400)
	if ed, last := findFrag(t, &v.d, "(edited)"), findFrag(t, &v.d, "plain"); ed.line != last.line {
		t.Errorf("mrkdwn text: (edited) on line %d, want the text's line %d", ed.line, last.line)
	}
}

// EditedLabel's tooltip (boot-shared Y5SQ): "{date} at {time}" with
// toCalendarDateOrNameDay's Today / Yesterday / Tomorrow, else "Nov 7th"
// (", 2025" unless shouldExcludeYear).
func TestEditedTipLikeSlack(t *testing.T) {
	loc := time.FixedZone("test", 0)
	ts := func(x time.Time) string { return strconv.FormatInt(x.Unix(), 10) + ".000100" }
	now := time.Date(2026, 11, 10, 15, 0, 0, 0, loc)
	for _, c := range []struct {
		at   time.Time
		now  time.Time
		want string
	}{
		{time.Date(2026, 11, 10, 11, 1, 0, 0, loc), now, "Today at 11:01 AM"},
		{time.Date(2026, 11, 9, 16, 26, 0, 0, loc), now, "Yesterday at 4:26 PM"},
		{time.Date(2026, 11, 11, 9, 5, 0, 0, loc), now, "Tomorrow at 9:05 AM"},
		{time.Date(2026, 11, 7, 14, 46, 0, 0, loc), now, "Nov 7th at 2:46 PM"},
		{time.Date(2026, 3, 1, 0, 5, 0, 0, loc), now, "Mar 1st at 12:05 AM"},
		{time.Date(2025, 12, 20, 18, 0, 0, 0, loc), now, "Dec 20th, 2025 at 6:00 PM"},
		// last year within 31 days keeps no year
		{time.Date(2025, 12, 20, 18, 0, 0, 0, loc), time.Date(2026, 1, 10, 9, 0, 0, 0, loc), "Dec 20th at 6:00 PM"},
	} {
		if got := editedTip(ts(c.at), c.now); got != c.want {
			t.Errorf("%v: %q, want %q", c.at, got, c.want)
		}
	}
	if got := editedTip("", now); got != "" {
		t.Errorf("no ts: %q", got)
	}
}

// The "(edited)" word carries the tooltip: emojiAt finds it under the
// pointer (and only with an edit time), HoveredEmoji doesn't report it as
// an emoji.
func TestEditedLabelTooltipTarget(t *testing.T) {
	st := newTestStyle()
	v := layoutAt(st, doc(para(txt("hello"))), Options{Edited: true, EditedTS: "1794150000.000100"}, 400)
	ed := findFrag(t, &v.d, "(edited)")
	if ed.tip == 0 || int(ed.tip) > len(v.d.tips) || v.d.tips[ed.tip-1] != editedTipKey {
		t.Fatalf("(edited) frag tip %d, tips %q", ed.tip, v.d.tips)
	}
	p := f32.Pt(ed.x+ed.w/2, float32(ed.top+ed.bot)/2)
	i := v.emojiAt(p)
	if i < 0 || &v.d.frags[i] != ed {
		t.Fatalf("emojiAt(%v) = %d, want the (edited) frag", p, i)
	}
	v.tipFrag = i
	if name, ok := v.HoveredEmoji(); ok {
		t.Errorf("HoveredEmoji reports %q over (edited)", name)
	}
	if name, ok := v.hoveredTip(); !ok || name != editedTipKey {
		t.Errorf("hoveredTip %q %v", name, ok)
	}
	hello := findFrag(t, &v.d, "hello")
	if i := v.emojiAt(f32.Pt(hello.x+1, float32(hello.top+hello.bot)/2)); i >= 0 {
		t.Errorf("the text itself has a tooltip (frag %d)", i)
	}

	v = layoutAt(st, doc(para(txt("hello"))), Options{Edited: true}, 400)
	if ed := findFrag(t, &v.d, "(edited)"); ed.tip != 0 {
		t.Errorf("(edited) without an edit time has tooltip %d", ed.tip)
	}
}

// Compact's inline sender (View.SetLead): the first paragraph's first
// line starts at the lead and wraps back to the left edge
// (.p-rich_text_block--inline .p-rich_text_section { display: inline });
// a doc that opens with a block element (here a list) ignores it, and a
// first word too wide for what's left still keeps a full first line.
func TestLeadFirstLine(t *testing.T) {
	st := newTestStyle()
	v := New(doc(para(txt("alpha beta gamma delta epsilon zeta eta theta"))), Options{})
	v.SetLead(120)
	v.relayout(st, 300, 1, 1)
	a := findFrag(t, &v.d, "alpha")
	if a.x != 120 || a.line != 0 {
		t.Errorf("first word at x %v line %d, want 120 on line 0", a.x, a.line)
	}
	if len(v.d.lines) < 2 {
		t.Fatalf("%d lines, want a wrap", len(v.d.lines))
	}
	ln := v.d.lines[1]
	if f := &v.d.frags[ln.f0]; f.x != 0 {
		t.Errorf("second line starts at %v, want 0", f.x)
	}

	l := New(doc(rt.Block{Kind: rt.List, Items: [][]rt.Span{{txt("item")}}}), Options{})
	l.SetLead(120)
	l.relayout(st, 300, 1, 1)
	if f := findFrag(t, &l.d, "item"); f.x >= 120 {
		t.Errorf("a list took the lead: item at %v", f.x)
	}

	w := New(doc(para(txt("averyveryverylongwordthatwillnotfit"))), Options{})
	w.SetLead(290)
	w.relayout(st, 300, 1, 1)
	if len(w.d.lines) < 2 || w.d.lines[0].bot-w.d.lines[0].top != w.d.lines[1].bot-w.d.lines[1].top {
		t.Errorf("the sender's line isn't a full line: %+v", w.d.lines)
	}
	if f := findFrag(t, &w.d, "averyveryverylongwordthatwillnotfit"); f.line != 1 || f.x != 0 {
		t.Errorf("the long word at line %d x %v, want the next line at 0", f.line, f.x)
	}
}

// All messages here are synthetic.

// newlineDoc is a message whose rich_text block has these elements.
func newlineDoc(els string) rt.Doc {
	blocks := json.RawMessage(`[{"type":"rich_text","elements":[` + els + `]}]`)
	m := slack.Message{Type: "message", TS: "1762700000.000400", User: "U0", Text: "x", Blocks: blocks}
	return rt.FromMessage(codeRes{}, &m)
}

func nlSection(els ...string) string {
	return `{"type":"rich_text_section","elements":[` + strings.Join(els, ",") + `]}`
}

func nlText(s string) string {
	b, _ := json.Marshal(s)
	return `{"type":"text","text":` + string(b) + `}`
}

// Slack's message body draws a rich_text newline as BaseText does (kWQh
// insertTextBreakPlaceholders): a single "\n" is a <br>, the next line
// 22px down (.p-rich_text_block 15px/1.46668); each newline after the
// first of a run is a .c-mrkdwn__br, an 8px block (22px straight inside a
// bordered quote). Newlines split across two text elements are two <br>s,
// a full empty line; a later section's leading "\n" is doubled into a
// block; the first section's leading newlines are trimmed.
func TestNewlineGapsLikeSlack(t *testing.T) {
	st := newTestStyle()
	const w = 560
	// top of the line holding word
	top := func(t *testing.T, v *View, word string) int {
		t.Helper()
		return findFrag(t, &v.d, word).top
	}
	for _, c := range []struct {
		name string
		els  string
		gap  int // Bravo's line top - Alpha's
	}{
		{"single newline: <br>", nlSection(nlText("Alpha\nBravo")), 22},
		{"double newline: one c-mrkdwn__br", nlSection(nlText("Alpha\n\nBravo")), 22 + 8},
		{"triple newline: two c-mrkdwn__br", nlSection(nlText("Alpha\n\n\nBravo")), 22 + 16},
		{"blank line of spaces: still a run", nlSection(nlText("Alpha\n   \nBravo")), 22 + 8},
		{"newlines in two elements: two <br>", nlSection(`{"type":"text","text":"Alpha\n","style":{"bold":true}}`, nlText("\nBravo")), 22 + 22},
		{"run inside a later element", nlSection(`{"type":"text","text":"Alpha","style":{"bold":true}}`, nlText("\n\nBravo")), 22 + 8},
		{"next section's leading newline: doubled", nlSection(nlText("Alpha")) + `,` + nlSection(nlText("\nBravo")), 22 + 8},
		{"next section's two leading newlines", nlSection(nlText("Alpha")) + `,` + nlSection(nlText("\n\nBravo")), 22 + 16},
		{"quote", `{"type":"rich_text_quote","elements":[` + nlText("Alpha\n\nBravo") + `]}`, 22 + 8},
		{"bordered quote: a 22px c-mrkdwn__br", `{"type":"rich_text_quote","border":1,"elements":[` + nlText("Alpha\n\nBravo") + `]}`, 22 + 22},
		{"list item", `{"type":"rich_text_list","style":"bullet","elements":[` + nlSection(nlText("Alpha\n\nBravo")) + `]}`, 22 + 8},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := layoutAt(st, newlineDoc(c.els), Options{}, w)
			if g := top(t, v, "Bravo") - top(t, v, "Alpha"); g != c.gap {
				t.Errorf("Bravo's line is %dpx under Alpha's, want %d", g, c.gap)
			}
		})
	}

	// heights: the first section's leading newlines draw nothing, a
	// trailing run keeps its block, a trailing <br> adds no line
	one := layoutAt(st, newlineDoc(nlSection(nlText("Alpha"))), Options{}, w).d.size.Y
	for _, c := range []struct {
		name  string
		els   string
		extra int
	}{
		{"leading newlines trimmed", nlSection(nlText("\n\n \nAlpha")), 0},
		{"trailing <br>", nlSection(nlText("Alpha\n")), 0},
		{"trailing run", nlSection(nlText("Alpha\n\n")), 8},
		{"trailing <br> <br>", nlSection(nlText("Alpha\n"), nlText("\n")), 22},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := layoutAt(st, newlineDoc(c.els), Options{}, w)
			if h := v.d.size.Y - one; h != c.extra {
				t.Errorf("%dpx taller than one line, want %d", h, c.extra)
			}
			if c.extra == 0 {
				if y := top(t, v, "Alpha"); y != findFrag(t, &layoutAt(st, newlineDoc(nlSection(nlText("Alpha"))), Options{}, w).d, "Alpha").top {
					t.Errorf("Alpha's line at %d, not where a one-line message has it", y)
				}
			}
		})
	}

	// the plain text (copy) keeps every newline
	v := layoutAt(st, newlineDoc(nlSection(nlText("Alpha\n\nBravo\nCharlie"))), Options{}, w)
	if got := string(v.d.plain); !strings.Contains(got, "Alpha\n\nBravo\nCharlie") {
		t.Errorf("plain text %q", got)
	}
	// and mrkdwn (no blocks) keeps its 8px empty line
	m := slack.Message{Type: "message", TS: "1762700000.000500", User: "U0", Text: "Alpha\n\nBravo"}
	mv := layoutAt(st, rt.FromMessage(codeRes{}, &m), Options{}, w)
	if g := top(t, mv, "Bravo") - top(t, mv, "Alpha"); g != 30 {
		t.Errorf("mrkdwn: Bravo's line is %dpx under Alpha's, want 30", g)
	}
}

// The message body a sender gets from Shift+Enter once, twice and three
// times, then a new section, drawn in light and dark: each line's ink
// starts exactly as far under the one before as Slack's spacing puts it
// (22px for a <br>, 30 for a blank line, 38 for two), with nothing drawn
// in the 8px blocks.
func TestNewlineGapShots(t *testing.T) {
	dir := os.Getenv("MESSAGES_AUDIT_SHOTS_DIR")
	els := nlSection(nlText("Line one\nLine two\n\nLine three\n\n\nLine four")) + `,` +
		`{"type":"rich_text_quote","elements":[` + nlText("Line five\n\nLine six") + `]},` +
		nlSection(nlText("\nLine seven"))
	words := []string{"one", "two", "three", "four", "five", "six", "seven"}
	// line top steps from the line before: <br>, one block, two blocks,
	// the quote's 4px margin, a block in the quote, the quote's 4px margin
	// and the next section's doubled leading newline (one block)
	want := []int{22, 30, 38, 26, 30, 34}
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		pal := LightPalette()
		if dark {
			pal = DarkPalette()
		}
		st := NewStyle(themeShaper(), noImages{}, pal)
		const w, pad = 480, 16
		v := layoutAt(st, newlineDoc(els), Options{}, w-2*pad)
		var tops []int
		for i, wd := range words {
			f := findFrag(t, &v.d, wd)
			tops = append(tops, f.top)
			if i > 0 {
				if g := f.top - tops[i-1]; g != want[i-1] {
					t.Errorf("%s: %q's line is %dpx under the one before, want %d", mode, wd, g, want[i-1])
				}
			}
		}
		h := v.d.size.Y + 2*pad
		var ops op.Ops
		paint.FillShape(&ops, pal.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
		tr := op.Offset(image.Pt(pad, pad)).Push(&ops)
		v.Layout(testGtx(&ops, w-2*pad), st, &recHandler{})
		tr.Pop()
		img := pixeltest.Render(t, w, h, &ops)
		if dir != "" {
			if f, err := os.Create(filepath.Join(dir, "newline-gaps-"+mode+".png")); err == nil {
				_ = png.Encode(f, img)
				f.Close()
			}
		}
		// the first row with ink of the "Line" that starts wd's line (the
		// same word in the same face on every line, clear of the quote bar)
		inkTop := func(wd string) int {
			f := findFrag(t, &v.d, wd)
			var ln *frag
			for _, g := range textFrags(&v.d) {
				if g.sh.str == "Line" && g.line == f.line {
					ln = g
				}
			}
			if ln == nil {
				t.Fatalf("%s: no \"Line\" on %q's line", mode, wd)
			}
			x0, x1 := int(ln.x)+pad, int(ln.x+ln.w+0.999)+pad
			for y := f.top + pad; y < f.bot+pad; y++ {
				if pixeltest.Ink(img, image.Rect(x0, y, x1, y+1), pal.Text, pal.Panel) > 0 {
					return y
				}
			}
			t.Fatalf("%s: no ink in %q's line box", mode, wd)
			return 0
		}
		prev := inkTop(words[0])
		for i, wd := range words[1:] {
			y := inkTop(wd)
			if g := y - prev; g != want[i] {
				t.Errorf("%s: %q's ink starts %dpx under the line before's, want %d", mode, wd, g, want[i])
			}
			prev = y
		}
		// nothing drawn in the blocks between lines two and three
		two, three := findFrag(t, &v.d, "two"), findFrag(t, &v.d, "three")
		blk := image.Rect(pad, two.bot+pad, w-pad, three.top+pad)
		if blk.Dy() != 8 {
			t.Errorf("%s: the block between lines two and three is %dpx, want 8", mode, blk.Dy())
		}
		if n := pixeltest.Ink(img, blk, pal.Text, pal.Panel); n > 0 {
			t.Errorf("%s: %d px of text ink in the 8px block %v", mode, n, blk)
		}
	}
}

// Round 3's image fields and helpers, reached only through this file so a
// red-evidence commit can stub them.

// imgNoUp is im's no-upscale factor (0: may grow).
func imgNoUp(im imgPrim) float32 { return im.noUp }

// imgOnFail is what im draws once its own image failed ("" none).
func imgOnFail(im imgPrim) string { return im.onFail }

// noUpRectOf is noUpRect.
func noUpRectOf(r image.Rectangle, sz image.Point, f float32) (image.Rectangle, bool) {
	return noUpRect(r, sz, f)
}
