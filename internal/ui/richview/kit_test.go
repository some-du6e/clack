package richview

import (
	"context"
	"encoding/json"
	"image"
	"strconv"
	"strings"
	"testing"
	"time"

	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/op"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
)

func TestKitLayout(t *testing.T) {
	t.Run("KitBlockMargins", testKitBlockMargins)
	t.Run("KitHeaderFirst", testKitHeaderFirst)
	t.Run("KitFieldsGrid", testKitFieldsGrid)
	t.Run("KitSectionAccessory", testKitSectionAccessory)
	t.Run("KitContextFlex", testKitContextFlex)
	t.Run("KitImageBlock", testKitImageBlock)
	t.Run("KitTable", testKitTable)
	t.Run("KitUnsupported", testKitUnsupported)
	t.Run("BorderedQuoteAndPre", testBorderedQuoteAndPre)
	t.Run("KitSectionShowMore", testKitSectionShowMore)
	t.Run("KitHeaderLevels", testKitHeaderLevels)
	t.Run("BuilderPreviewDraws", testBuilderPreviewDraws)
	t.Run("EventLayout", testEventLayout)
	t.Run("EventRoles", testEventRoles)
	t.Run("EventClicks", testEventClicks)
	t.Run("EventNoEnd", testEventNoEnd)
	t.Run("EventOverlayCap", testEventOverlayCap)
	t.Run("ShouldExcludeYear", testShouldExcludeYear)
	t.Run("EventRefresh", testEventRefresh)
	t.Run("EventCursors", testEventCursors)
	t.Run("TimelineHeader", testTimelineHeader)
	t.Run("TimelineOpen", testTimelineOpen)
	t.Run("TimelineHidden", testTimelineHidden)
}

// Block Kit layout geometry against Slack's renderer (client CSS and
// components, 2026-11; see blocks.go margins, section, kitFields,
// contextRow, kitImage, table). Synthetic blocks only.

// kitDoc builds the document of a message carrying blocks (JSON).
func kitDoc(t *testing.T, blocks string) rt.Doc {
	t.Helper()
	m := slack.Message{TS: "1.0", BotID: "B1", Text: "fallback", Blocks: json.RawMessage(blocks)}
	if !json.Valid(m.Blocks) {
		t.Fatalf("bad fixture JSON: %s", blocks)
	}
	return rt.FromMessage(codeRes{}, &m)
}

func imgsWithURL(d *display, url string) []imgPrim {
	var out []imgPrim
	for _, im := range d.imgs {
		if im.url == url {
			out = append(out, im)
		}
	}
	return out
}

func testKitBlockMargins(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[
		{"type":"section","text":{"type":"mrkdwn","text":"Alpha"}},
		{"type":"section","text":{"type":"mrkdwn","text":"Bravo"}},
		{"type":"divider"},
		{"type":"context","elements":[{"type":"mrkdwn","text":"Charlie"}]},
		{"type":"header","text":{"type":"plain_text","text":"Delta"}},
		{"type":"image","image_url":"https://img.test/e.png","alt_text":"e","image_width":300,"image_height":200}
	]`)
	v := layoutAt(st, d, Options{}, 800)
	lh := 22
	a, b := findFrag(t, &v.d, "Alpha"), findFrag(t, &v.d, "Bravo")
	if a.top != 0 {
		t.Errorf("first section top %d, want 0 (.p-block_kit_renderer__block_wrapper--first)", a.top)
	}
	// section 4px bottom + section 8px top
	if want := lh + 12; b.top != want {
		t.Errorf("second section top %d, want %d", b.top, want)
	}
	div := boxesOf(&v.d, bFill)
	var dv *box
	for i := range div {
		if div[i].fill == st.Palette.Divider && div[i].r.Dy() == 1 {
			dv = &div[i]
		}
	}
	divY := b.top + lh + 4 + 8
	if dv == nil || dv.r.Min.Y != divY || dv.r.Dx() != 800 {
		t.Fatalf("divider %+v, want a 1px rule at y=%d", dv, divY)
	}
	c := findFrag(t, &v.d, "Charlie")
	if want := divY + 1 + 8 + 4; c.top != want {
		t.Errorf("context top %d, want %d", c.top, want)
	}
	h := findFrag(t, &v.d, "Delta")
	if want := c.top + lh + 4 + 15; h.top != want {
		t.Errorf("header top %d, want %d (context 4px + header 1em)", h.top, want)
	}
	im := imgsWithURL(&v.d, "https://img.test/e.png")
	if len(im) != 1 {
		t.Fatalf("image block imgs %d", len(im))
	}
	// header 4px + image 8px, then the 22px title row and 5px
	if want := image.Rect(0, h.top+lh+4+8+lh+5, 300, h.top+lh+4+8+lh+5+200); im[0].r != want {
		t.Errorf("image %v, want %v", im[0].r, want)
	}
	if want := im[0].r.Max.Y + 8; v.d.size.Y != want {
		t.Errorf("doc height %d, want %d (the last block's 8px bottom margin)", v.d.size.Y, want)
	}
}

func testKitHeaderFirst(t *testing.T) {
	st := newTestStyle()
	v := layoutAt(st, kitDoc(t, `[{"type":"header","text":{"type":"plain_text","text":"Title"}}]`), Options{}, 400)
	f := findFrag(t, &v.d, "Title")
	if f.top != 4 || v.d.size.Y != 4+22+4 {
		t.Errorf("first header top %d height %d, want 4 and 30", f.top, v.d.size.Y)
	}
	if f.weight != font.Black {
		t.Errorf("header weight %d, want black (900)", f.weight)
	}
}

func testKitFieldsGrid(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[{"type":"section","text":{"type":"mrkdwn","text":"Summary"},"fields":[
		{"type":"mrkdwn","text":"one"},{"type":"mrkdwn","text":"two"},{"type":"plain_text","text":"three"},{"type":"mrkdwn","text":"four"},{"type":"mrkdwn","text":"five"}]}]`)
	v := layoutAt(st, d, Options{}, 1000) // fields are at most 600 wide
	f1, f2, f3, f4, f5 := findFrag(t, &v.d, "one"), findFrag(t, &v.d, "two"), findFrag(t, &v.d, "three"), findFrag(t, &v.d, "four"), findFrag(t, &v.d, "five")
	// calc(50% - 16px) columns, the second 16px from the first
	if f1.x != 0 || f3.x != 0 || f5.x != 0 || f2.x != 300 || f4.x != 300 {
		t.Errorf("columns x: %.0f %.0f / %.0f %.0f / %.0f, want 0 300", f1.x, f2.x, f3.x, f4.x, f5.x)
	}
	if f1.top != 22+12 || f2.top != f1.top || f3.top != f1.top+22 || f5.top != f3.top+22 {
		t.Errorf("rows: %d %d %d %d, want 34 34 56 78 (12px under the text, no row gap)", f1.top, f2.top, f3.top, f5.top)
	}
	// fields only: no top margin
	v = layoutAt(st, kitDoc(t, `[{"type":"section","fields":[{"type":"mrkdwn","text":"solo"}]}]`), Options{}, 500)
	if f := findFrag(t, &v.d, "solo"); f.top != 0 {
		t.Errorf("fields-only top %d, want 0", f.top)
	}
	// a narrow pane: columns are half the pane less 16
	v = layoutAt(st, d, Options{}, 400)
	if f := findFrag(t, &v.d, "two"); f.x != 200 {
		t.Errorf("narrow second column x %.0f, want 200", f.x)
	}
}

func testKitSectionAccessory(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[{"type":"section","text":{"type":"mrkdwn","text":"Wide pane text"},
		"accessory":{"type":"image","image_url":"https://img.test/acc.png","alt_text":"acc"}}]`)
	v := layoutAt(st, d, Options{}, 1200)
	im := imgsWithURL(&v.d, "https://img.test/acc.png")
	// .c-message__message_blocks .p-section_block--has_accessory: max 600
	if len(im) != 1 || im[0].r != image.Rect(600-88, 0, 600, 88) {
		t.Fatalf("accessory %+v, want 88x88 at the 600px block's right edge", im)
	}
	if v.d.size.Y != 88+4+4 {
		t.Errorf("height %d, want 96 (accessory 4px margin + section 4px)", v.d.size.Y)
	}
	// button fallback (no Elements host): 8px from the text
	d = kitDoc(t, `[{"type":"section","text":{"type":"mrkdwn","text":"word word word word word word word word word word word word word word"},
		"accessory":{"type":"button","text":{"type":"plain_text","text":"Go"},"action_id":"go"}}]`)
	v = layoutAt(st, d, Options{}, 300)
	var btn *box
	for _, bb := range buttonBoxes(&v.d) {
		bb := bb
		btn = &bb
	}
	if btn == nil || btn.r.Max.X != 300 {
		t.Fatalf("button %+v", btn)
	}
	for _, f := range textFrags(&v.d) {
		if f.sh.str != "Go" && f.x+f.w > float32(btn.r.Min.X-8)+0.5 {
			t.Errorf("text %q ends at %.1f, past the accessory's 8px margin (%d)", f.sh.str, f.x+f.w, btn.r.Min.X-8)
		}
	}
}

func testKitContextFlex(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[{"type":"context","elements":[
		{"type":"image","image_url":"https://img.test/av.png","alt_text":"av"},
		{"type":"mrkdwn","text":"by *bot*"},
		{"type":"plain_text","text":"later"}]}]`)
	v := layoutAt(st, d, Options{}, 600)
	im := imgsWithURL(&v.d, "https://img.test/av.png")
	if len(im) != 1 || im[0].r != image.Rect(0, 4, 20, 24) {
		t.Fatalf("context image %+v, want 20x20 at (0,4)", im)
	}
	by, bot, later := findFrag(t, &v.d, "by"), findFrag(t, &v.d, "bot"), findFrag(t, &v.d, "later")
	if by.x != 24 { // 20 + the image's 4px spacer
		t.Errorf("text after image x %.1f, want 24", by.x)
	}
	if by.size != 13 || by.col != st.Palette.Text2 {
		t.Errorf("context text %dpx %v", by.size, by.col)
	}
	if want := bot.x + bot.w + 16; later.x < want-0.5 || later.x > want+1.5 {
		t.Errorf("second text x %.1f, want ~%.1f (16px spacer)", later.x, want)
	}
	if by.top != 4 || by.bot-by.top != 22 {
		t.Errorf("context text line %d..%d, want a 22px line box at 4", by.top, by.bot)
	}
	if v.d.size.Y != 4+25+4 {
		t.Errorf("context height %d, want 33 (image row 25 + 4px margins)", v.d.size.Y)
	}
	// too narrow for the second text: it wraps to its own flex line
	w := int(bot.x+bot.w) + 16 + 10
	v = layoutAt(st, d, Options{}, w)
	later = findFrag(t, &v.d, "later")
	if later.x != 0 || later.top != 4+25 {
		t.Errorf("wrapped element at (%.1f,%d), want (0,29)", later.x, later.top)
	}
	if string(v.d.plain) != "by bot later" {
		t.Errorf("plain %q", v.d.plain)
	}
}

func testKitImageBlock(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[{"type":"image","image_url":"https://img.test/wide.png","alt_text":"wide","title":{"type":"plain_text","text":"Wide one"},
		"image_width":1200,"image_height":600,"image_bytes":24576},
		{"type":"image","image_url":"https://img.test/tall.png","alt_text":"tall","image_width":300,"image_height":900}]`)
	v := layoutAt(st, d, Options{}, 1000)
	wide, tall := imgsWithURL(&v.d, "https://img.test/wide.png"), imgsWithURL(&v.d, "https://img.test/tall.png")
	if len(wide) != 1 || wide[0].r.Size() != image.Pt(600, 300) || wide[0].r.Min.Y != 22+5 {
		t.Fatalf("wide %+v, want 600x300 under the 22px title row and 5px", wide)
	}
	if len(tall) != 1 || tall[0].r.Size() != image.Pt(133, 400) { // floor(300*4/9)
		t.Errorf("tall %+v, want 133x400", tall)
	}
	if wide[0].radii != [4]int{8, 8, 8, 8} {
		t.Errorf("radius %v, want 8", wide[0].radii)
	}
	ti := findFrag(t, &v.d, "Wide")
	if ti.col != st.Palette.Text2 || ti.size != 15 {
		t.Errorf("title %dpx %v", ti.size, ti.col)
	}
	if !hasFrag(&v.d, "(24") {
		t.Errorf("no (24 KB) size after the title: %q", fragStrings(&v.d))
	}
	// a narrow pane scales the image down
	v2 := layoutAt(st, d, Options{}, 300)
	if r := imgsWithURL(&v2.d, "https://img.test/wide.png")[0].r; r.Size() != image.Pt(300, 150) {
		t.Errorf("narrow wide image %v, want 300x150", r.Size())
	}
	// the toggle hides the image
	var tg int16 = -1
	for i, x := range v.d.targets {
		if x.kind == tCollapse && x.img == d.Blocks[0].Image {
			tg = int16(i)
		}
	}
	if tg < 0 || len(boxesOf(&v.d, bCaret)) != 2 {
		t.Fatalf("toggle target %d, carets %d", tg, len(boxesOf(&v.d, bCaret)))
	}
	h0 := v.d.size.Y
	v.activate(tg, image.Point{}, nil)
	v.relayout(st, 1000, 1, 1)
	if len(imgsWithURL(&v.d, "https://img.test/wide.png")) != 0 || len(boxesOf(&v.d, bCaretRight)) != 1 {
		t.Errorf("collapsed image still drawn")
	}
	if v.d.size.Y != h0-305 {
		t.Errorf("collapsed height %d, want %d", v.d.size.Y, h0-305)
	}
}

func testKitTable(t *testing.T) {
	st := newTestStyle()
	rows := `[[{"type":"raw_text","text":"Head"},{"type":"raw_text","text":"Col"}]`
	for i := 0; i < 11; i++ {
		rows += `,[{"type":"raw_text","text":"r` + string(rune('a'+i)) + `"},{"type":"raw_text","text":"v"}]`
	}
	rows += "]"
	v := layoutAt(st, kitDoc(t, `[{"type":"table","rows":`+rows+`}]`), Options{}, 600)
	head, ra, rb := findFrag(t, &v.d, "Head"), findFrag(t, &v.d, "ra"), findFrag(t, &v.d, "rb")
	if ra.top-head.top != 28 || rb.top-ra.top != 28 {
		t.Errorf("row pitch %d %d, want 28", ra.top-head.top, rb.top-ra.top)
	}
	if head.top != 4+1+2 {
		t.Errorf("first cell text top %d, want 7 (4px table margin, border, 2px padding)", head.top)
	}
	if head.weight != font.Bold {
		t.Errorf("header row weight %d", head.weight)
	}
	// 12 rows: the first 10 show, under a fade
	if hasFrag(&v.d, "rj") || !hasFrag(&v.d, "ri") {
		t.Errorf("preview rows: %q", fragStrings(&v.d))
	}
	fades := 0
	for _, b := range v.d.boxes {
		if b.layer == 1 && b.fill.R == st.Palette.Panel.R && b.fill.A < 255 {
			fades++
		}
	}
	if fades == 0 {
		t.Error("no fade over the previewed table")
	}
	var frame *box
	for i := range v.d.boxes {
		if v.d.boxes[i].kind == bBorder {
			frame = &v.d.boxes[i]
			break
		}
	}
	if frame == nil || frame.radius != 4 || frame.r.Min.Y != 4 || frame.r.Dy() != 1+10*28 {
		t.Errorf("frame %+v, want radius 4, 10 rows of 28 + 1px", frame)
	}
}

func testKitUnsupported(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[{"type":"section","text":{"type":"mrkdwn","text":"before"}},{"type":"section","fields":"oops"},{"type":"image","alt_text":"no url"}]`)
	if len(d.Blocks) != 3 || d.Blocks[1].Kind != rt.Unsupported || d.Blocks[2].Kind != rt.Unsupported {
		t.Fatalf("blocks %+v", d.Blocks)
	}
	v := layoutAt(st, d, Options{}, 500)
	f := findFrag(t, &v.d, "This")
	if f.size != 13 || f.col == st.Palette.Text {
		t.Errorf("error text %dpx %v", f.size, f.col)
	}
	if b := findFrag(t, &v.d, "before"); f.top != b.top+22+4 {
		t.Errorf("error top %d, want %d", f.top, b.top+26)
	}
}

func testBorderedQuoteAndPre(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[{"type":"rich_text","elements":[
		{"type":"rich_text_quote","border":1,"elements":[{"type":"text","text":"quoted"}]},
		{"type":"rich_text_preformatted","border":1,"elements":[{"type":"text","text":"code"}]},
		{"type":"rich_text_list","style":"bullet","border":1,"elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"item"}]}]}]}]`)
	v := layoutAt(st, d, Options{}, 500)
	if q := findFrag(t, &v.d, "quoted"); q.x != 31 {
		t.Errorf("bordered quote text x %.0f, want 31", q.x)
	}
	var pre *box
	for i := range v.d.boxes {
		if v.d.boxes[i].kind == bBorder && v.d.boxes[i].fill == st.Palette.PreBg {
			pre = &v.d.boxes[i]
		}
	}
	if pre == nil || pre.r.Min.X != 13 {
		t.Errorf("bordered pre box %+v, want x 13", pre)
	}
	if c := findFrag(t, &v.d, "code"); c.x != 26 {
		t.Errorf("bordered pre text x %.0f, want 26", c.x)
	}
	if it := findFrag(t, &v.d, "item"); it.x != 28+11 {
		t.Errorf("bordered list text x %.0f, want 39", it.x)
	}
}

// testKitSectionShowMore: in a thread (Options.Truncate) Slack's
// WithTextTruncation cuts section text at 300 characters or 5 line breaks,
// ends it with "…" and an inline " Show more"; expanded (kept for the
// session per message and block_id) it reads "Show less" on its own line.
// Channel messages and "expand": true sections never truncate.
func testKitSectionShowMore(t *testing.T) {
	st := newTestStyle()
	long := strings.Repeat("word ", 80) // 400 characters
	blocks := `[{"type":"section","block_id":"long","text":{"type":"mrkdwn","text":"` + long + `"},
		"fields":[{"type":"mrkdwn","text":"` + long + `"}]}]`
	d := kitDoc(t, blocks)
	o := Options{Truncate: true, Channel: "C1", TS: "9.0"}
	v := layoutAt(st, d, o, 600)
	plain := string(v.d.plain)
	if strings.Count(plain, "Show more") != 2 || !strings.Contains(plain, "…") {
		t.Fatalf("truncated plain %q", plain)
	}
	if n := strings.Count(plain[:strings.Index(plain, "…")], "word"); n != 60 {
		t.Errorf("text cut after %d words, want 60 (300 characters)", n)
	}
	var tg int16 = -1
	for i, x := range v.d.targets {
		if x.kind == tExpandable {
			tg = int16(i)
		}
	}
	if tg < 0 {
		t.Fatal("no Show more target")
	}
	h0 := v.d.size.Y
	key := v.d.targets[tg].id
	if key != "block_text_9.0_long" || !v.d.targets[tg].on { // getExpandableKey("blockText", ts, {blockId})
		t.Errorf("expand key %q, on %v", key, v.d.targets[tg].on)
	}
	v.activate(tg, image.Point{}, nil)
	t.Cleanup(func() { forgetExpandable(key) })
	// a new View (the row re-created) keeps the expansion
	v = layoutAt(st, d, o, 600)
	plain = string(v.d.plain)
	if strings.Contains(plain, "Show more") || strings.Count(plain, "Show less") != 2 || v.d.size.Y <= h0 {
		t.Errorf("expanded plain %q height %d (was %d)", plain, v.d.size.Y, h0)
	}
	if less := findFrag(t, &v.d, "Show"); less.x != 0 {
		t.Errorf("Show less x %.0f, want its own line", less.x)
	}
	// 5 line breaks
	v = layoutAt(st, kitDoc(t, `[{"type":"section","block_id":"lines","text":{"type":"mrkdwn","text":"a\nb\nc\nd\ne\nf\ng"}}]`), o, 600)
	if p := string(v.d.plain); strings.Contains(p, "f") || !strings.Contains(p, "e Show more") {
		t.Errorf("newline cut %q", p)
	}
	// a channel, and expand: true
	for _, c := range []struct {
		blocks string
		o      Options
	}{{blocks, Options{Channel: "C1", TS: "9.0"}},
		{`[{"type":"section","expand":true,"block_id":"x","text":{"type":"mrkdwn","text":"` + long + `"}}]`, o}} {
		v = layoutAt(st, kitDoc(t, c.blocks), c.o, 600)
		if p := string(v.d.plain); strings.Contains(p, "Show") || strings.Contains(p, "…") {
			t.Errorf("truncated where Slack doesn't: %q", p)
		}
	}
}

// Header levels (Slack's /WQN Header: p-header_block--level_N) and the
// flat scale (p-header_block--flat_scale): level 1 22px/30 black, 2
// 18px/24 black, 3 15px/22 black; flat 1 18px/24, 2 15px/22 black, 3
// 15px/22 bold. The 1em top margin is the block's 15px either way.
func testKitHeaderLevels(t *testing.T) {
	st := newTestStyle()
	doc := kitDoc(t, `[{"type":"header","text":{"type":"plain_text","text":"One"},"level":1},
		{"type":"header","text":{"type":"plain_text","text":"Two"},"level":2},
		{"type":"header","text":{"type":"plain_text","text":"Three"},"level":3},
		{"type":"header","text":{"type":"plain_text","text":"None"}}]`)
	type want struct {
		size, lineH int
		w           font.Weight
	}
	for _, tc := range []struct {
		flat bool
		w    map[string]want
	}{
		{false, map[string]want{"One": {22, 30, font.Black}, "Two": {18, 24, font.Black}, "Three": {15, 22, font.Black}, "None": {15, 22, font.Black}}},
		{true, map[string]want{"One": {18, 24, font.Black}, "Two": {15, 22, font.Black}, "Three": {15, 22, font.Bold}, "None": {15, 22, font.Black}}},
	} {
		gen := st.gen
		st.SetFlatHeadings(tc.flat)
		if tc.flat && st.gen == gen {
			t.Fatal("SetFlatHeadings didn't start a new style generation (views wouldn't re-lay out)")
		}
		v := layoutAt(st, doc, Options{}, 600)
		for word, w := range tc.w {
			f := findFrag(t, &v.d, word)
			if f.size != w.size || f.bot-f.top != w.lineH || f.weight != w.w {
				t.Errorf("flat %v, %s: %dpx, line %d, weight %d; want %dpx, line %d, weight %d", tc.flat, word, f.size, f.bot-f.top, f.weight, w.size, w.lineH, w.w)
			}
		}
		// first header 4px from the top, each later one 4px + 15px under the last
		one, two := findFrag(t, &v.d, "One"), findFrag(t, &v.d, "Two")
		if one.top != 4 || two.top != one.bot+4+15 {
			t.Errorf("flat %v: header tops %d and %d (first bottom %d), want 4 and 19 under", tc.flat, one.top, two.top, one.bot)
		}
	}
}

// Block Kit Builder's template posted as a person (Karim, #clack,
// 2026-11-21: "doesn't work"). The message itself was never the fault:
// Clack draws a person's Block Kit blocks as it draws an app's (richtext
// marks every layout block Kit whoever sent it), and the photos, on a
// third-party https host, load the way Slack's client loads them,
// through its image proxy (getImgProxyUrl, client-boot d0up). What broke
// was the buttons (blockkit's TestBuilderPreviewButtons). This pins the
// first two: every block draws as Block Kit, and every photo loads.
// Synthetic fixtures (the template is Slack's public example).

// testBuilderPreviewDraws: the gallery's builder/preview (the viewer's own
// message: user, text, ts, type and blocks only) is the template's seven
// blocks, all Block Kit: the intro, a divider, three restaurants with
// their photo on the right, a divider and the three buttons. Its photos
// load with no session credentials through slack-imgs.com (the photos'
// own host answers 404), each an 88×88 cover box at the right of the
// 600px a section with an accessory takes, radius 8.
func testBuilderPreviewDraws(t *testing.T) {
	sz := fakeslack.Small
	sz.Gallery = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	c := slack.New(fs.Creds())
	t.Cleanup(fs.RouteSlackHosts(c))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ts := fs.GalleryTS(fakeslack.GalleryBuilderPreview)
	if ts == "" {
		t.Fatalf("no gallery message %s", fakeslack.GalleryBuilderPreview)
	}
	pg, err := c.History(ctx, fakeslack.GalleryChannelID, slack.HistoryOpts{Oldest: ts, Inclusive: true, Limit: 1})
	if err != nil || len(pg.Messages) != 1 || pg.Messages[0].TS != ts {
		t.Fatalf("conversations.history from %s: %v (%+v)", ts, err, pg)
	}
	m := pg.Messages[0]
	if m.User != fakeslack.SelfID || m.BotID != "" || m.BotProfile != nil || m.Subtype != "" || m.ClientMsgID != "" ||
		len(m.Attachments) != 0 || len(m.Files) != 0 {
		t.Fatalf("builder/preview isn't a person's plain message: user %q bot %q profile %+v subtype %q client_msg_id %q",
			m.User, m.BotID, m.BotProfile, m.Subtype, m.ClientMsgID)
	}

	d := rt.FromMessage(codeRes{}, &m)
	want := []rt.BlockKind{rt.Section, rt.Divider, rt.Section, rt.Section, rt.Section, rt.Divider, rt.Actions}
	if len(d.Blocks) != len(want) {
		t.Fatalf("%d blocks, want the template's %d: %+v", len(d.Blocks), len(want), d.Blocks)
	}
	photos := fakeslack.GalleryBuilderPhotos
	names := []string{"Farmhouse Thai Cuisine", "Kin Khao", "Ler Ros"}
	for i, b := range d.Blocks {
		if b.Kind != want[i] || !b.Kit {
			t.Errorf("block %d: kind %v kit %v, want %v as Block Kit", i, b.Kind, b.Kit, want[i])
		}
		if i >= 2 && i <= 4 {
			text := rt.PlainText(rt.Doc{Blocks: []rt.Block{b}})
			if !strings.HasPrefix(text, names[i-2]+"\n") || !strings.Contains(text, "reviews") {
				t.Errorf("section %d text %q, want %s's", i, text, names[i-2])
			}
			if b.Image == nil || b.Image.URL != photos[i-2] || b.Image.Alt != "alt text for image" {
				t.Errorf("section %d accessory %+v, want %s", i, b.Image, photos[i-2])
			}
		}
	}
	if s := rt.PlainText(rt.Doc{Blocks: d.Blocks[4:5]}); !strings.Contains(s, "chili & rice powder") {
		t.Errorf("Ler Ros: %q, want &amp; read as &", s)
	}
	if bs := d.Blocks[6].Buttons; len(bs) != 3 || bs[0].Text != "Farmhouse" || bs[0].URL != "" ||
		bs[1].Text != "Kin Khao" || bs[1].URL != "https://google.com" || bs[2].Text != "Ler Ros" || bs[2].URL != "https://google.com" {
		t.Errorf("buttons %+v", bs)
	}

	// cmd/clack's fetcher: the session's credentials only for Slack's
	// hosts, imgcache.PublicFetch (Slack's image proxy) for the rest
	imgs := imgcache.New(func(ctx context.Context, raw string) ([]byte, error) {
		if c.CredentialsOK(raw) {
			t.Errorf("the session's credentials asked for %s", raw)
		}
		return imgcache.PublicFetch(ctx, raw)
	}, "", nil)
	st := newTestStyle()
	st.Images = imgs
	v := New(d, Options{})
	draw := func() {
		var ops op.Ops
		v.Layout(testGtx(&ops, 800), st, &recHandler{})
	}
	draw()
	for i, u := range photos {
		ims := imgsWithURL(&v.d, u)
		if len(ims) != 1 {
			t.Fatalf("photo %d drawn %d times (images %+v)", i, len(ims), v.d.imgs)
		}
		im := ims[0]
		if im.r.Size() != image.Pt(88, 88) || im.r.Max.X != 600 || im.fit || im.radii != [4]int{8, 8, 8, 8} {
			t.Errorf("photo %d: %v fit %v radii %v, want 88×88 cover at x 512-600, radius 8", i, im.r, im.fit, im.radii)
		}
	}
	dl := time.Now().Add(20 * time.Second)
	for {
		loaded := 0
		for _, u := range photos {
			if ims := imgsWithURL(&v.d, u); len(ims) == 1 {
				if _, ok := imgs.Get(u, ims[0].px); ok {
					loaded++
				}
			}
		}
		if loaded == len(photos) {
			break
		}
		if time.Now().After(dl) {
			t.Fatalf("%d of %d photos loaded through the image proxy", loaded, len(photos))
		}
		time.Sleep(20 * time.Millisecond)
		draw()
	}
}

// Synthetic fixtures only.

// evHandler records event card actions.
type evHandler struct {
	recHandler
	acts []string
}

func (h *evHandler) EventAction(act string, ev *rt.Event, ch, ts string, _ image.Rectangle, _ bool) {
	h.acts = append(h.acts, act+":"+ev.ID)
}

// evClock pins the card's clock at 2026-11-23 15:00 local.
func evClock(t *testing.T) time.Time {
	now := time.Date(2026, 11, 23, 15, 0, 0, 0, time.Local)
	prev := eventNow
	eventNow = func() time.Time { return now }
	t.Cleanup(func() { eventNow = prev })
	return now
}

func eventDoc(ev rt.Event) rt.Doc {
	return doc(rt.Block{Kind: rt.EventBlock, Kit: true, BlockID: "ev", Event: &ev})
}

// standup is an event from start to end minutes from now, the viewer an
// attendee who accepted.
func standup(now time.Time, start, end time.Duration) rt.Event {
	return rt.Event{ID: "E1", Title: "Standup", Start: now.Add(start).Unix(), End: now.Add(end).Unix(), AttendeeCount: 5,
		Accepted: []rt.EventGuest{{UserID: "USELF"}, {UserID: "U1"}}, Maybe: 1, No: 1, NoReply: 1, RSVP: "accepted", Attendee: true,
		AppType: "gcal", MeetingProvider: "zoom", MeetingURL: "https://zoom.test/j", WebLink: "https://cal.test/e", CopiesOK: true}
}

// oneEvent is the view's one event card.
func oneEvent(t *testing.T, v *View) EventRect {
	t.Helper()
	rs := v.EventRects()
	if len(rs) != 1 {
		t.Fatalf("%d event cards, want 1", len(rs))
	}
	return rs[0]
}

func evWords(v *View) string {
	var b strings.Builder
	for _, f := range textFrags(&v.d) {
		b.WriteString(f.sh.str + " ")
	}
	return b.String()
}

// Event's card: 440px at most; the header's title over the date line
// with NOW while it's on; the guests line; Join Zoom Meeting for a guest
// while it's on; Going? with the guest's answer picked.
func testEventLayout(t *testing.T) {
	now := evClock(t)
	st := newTestStyle()
	v := layoutAt(st, eventDoc(standup(now, -10*time.Minute, 50*time.Minute)), Options{}, 600)
	rs := v.EventRects()
	if len(rs) != 1 || rs[0].Card.Dx() != 440 {
		t.Fatalf("cards %+v: want one 440px card", rs)
	}
	w := evWords(v)
	for _, s := range []string{"Standup", "NOW", "Mon", "at", "5", "guests:", "2", "yes,", "maybe,", "no,", "hasn’t", "Join", "Zoom", "Going?", "Yes", "No", "Maybe"} {
		if !strings.Contains(" "+w, " "+s+" ") {
			t.Errorf("no %q in %q", s, w)
		}
	}
	if _, ok := rs[0].Buttons["copy"]; ok {
		t.Errorf("a guest's card has Copy to Your Calendar")
	}
	yes, no := rs[0].Buttons["rsvp:accepted"], rs[0].Buttons["rsvp:declined"]
	maybe := rs[0].Buttons["rsvp:tentative"]
	if yes.Empty() || no.Empty() || maybe.Empty() || !(yes.Max.X <= no.Min.X && no.Max.X <= maybe.Min.X) || maybe.Max.X != rs[0].Card.Max.X-16 {
		t.Errorf("Yes %v No %v Maybe %v: want them in order, Maybe 16px in from the card's right %d", yes, no, maybe, rs[0].Card.Max.X)
	}
	picked := false
	for _, b := range v.d.boxes {
		if b.r == yes && b.fill == evPicked {
			picked = true
		}
	}
	if !picked {
		t.Errorf("the guest's answer (Yes) isn't picked")
	}
	// ahead: no NOW, "Standup Meeting" not Join
	v = layoutAt(st, eventDoc(standup(now, 24*time.Hour, 25*time.Hour)), Options{}, 600)
	if w := evWords(v); strings.Contains(w, "NOW") || strings.Contains(w, "Join") || !strings.Contains(w, "Zoom Meeting") {
		t.Errorf("ahead: %q, want no NOW and Zoom Meeting", w)
	}
}

// A guest's card past its end: ENDED, the meeting link and no Going?; a
// cancelled one "Event cancelled"; the organizer's: no Going? and no
// Copy; anyone else's Copy to Your Calendar, or the sentence once copied;
// no meeting link: "No meeting link available".
func testEventRoles(t *testing.T) {
	now := evClock(t)
	st := newTestStyle()
	past := standup(now, -2*time.Hour, -time.Hour)
	if v := layoutAt(st, eventDoc(past), Options{}, 600); !strings.Contains(evWords(v), "ENDED") || strings.Contains(evWords(v), "Going?") {
		t.Errorf("ended: %q", evWords(v))
	}
	cancelled := standup(now, time.Hour, 2*time.Hour)
	cancelled.Cancelled = true
	if v := layoutAt(st, eventDoc(cancelled), Options{}, 600); !strings.Contains(evWords(v), "Event cancelled") && !strings.Contains(evWords(v), "cancelled") ||
		strings.Contains(evWords(v), "Going?") {
		t.Errorf("cancelled: %q", evWords(v))
	}
	org := standup(now, time.Hour, 2*time.Hour)
	org.Attendee, org.RSVP, org.Organizer, org.MeetingURL = false, "", true, ""
	v := layoutAt(st, eventDoc(org), Options{}, 600)
	if w := evWords(v); strings.Contains(w, "Going?") || !strings.Contains(w, "No meeting link available") {
		t.Errorf("organizer: %q", w)
	}
	if b := oneEvent(t, v).Buttons; len(b) != 0 {
		t.Errorf("organizer's buttons %v, want none", b)
	}
	other := standup(now, time.Hour, 2*time.Hour)
	other.Attendee, other.RSVP = false, ""
	v = layoutAt(st, eventDoc(other), Options{}, 600)
	if w := evWords(v); strings.Contains(w, "Going?") || strings.Contains(w, "Zoom") || !strings.Contains(w, "Copy") {
		t.Errorf("not a guest: %q, want Copy to Your Calendar and no join row", w)
	}
	if _, ok := oneEvent(t, v).Buttons["copy"]; !ok {
		t.Errorf("no Copy button")
	}
	other.Copied = true
	v = layoutAt(st, eventDoc(other), Options{}, 600)
	if _, ok := oneEvent(t, v).Buttons["copy"]; ok || !strings.Contains(evWords(v), "primary") {
		t.Errorf("copied: %q, want the sentence and no button", evWords(v))
	}
}

// Yes, No, Maybe and Copy reach the handler with their action; the hover
// bar's Share event and More actions too.
func testEventClicks(t *testing.T) {
	now := evClock(t)
	h := &evHandler{}
	hs := newHarness(eventDoc(standup(now, time.Hour, 2*time.Hour)), h)
	hs.w = 600
	hs.frame()
	r := oneEvent(t, hs.v)
	hs.clickRect(r.Buttons["rsvp:declined"], 0)
	hs.clickRect(r.Buttons["rsvp:tentative"], time.Second)
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: center(findFrag(t, &hs.v.d, "Standup"))})
	r = oneEvent(t, hs.v)
	hs.clickRect(r.Actions["share"], 2*time.Second)
	hs.clickRect(r.Actions["more"], 3*time.Second)
	if got := strings.Join(h.acts, ","); got != "rsvp:declined:E1,rsvp:tentative:E1,share:E1,more:E1" {
		t.Errorf("actions %q", got)
	}
	other := standup(now, time.Hour, 2*time.Hour)
	other.Attendee, other.RSVP = false, ""
	h = &evHandler{}
	hs = newHarness(eventDoc(other), h)
	hs.w = 600
	hs.frame()
	hs.clickRect(oneEvent(t, hs.v).Buttons["copy"], 0)
	if got := strings.Join(h.acts, ","); got != "copy:E1" {
		t.Errorf("actions %q, want [copy:E1]", got)
	}
}

// Where the Copy row would draw from a copies with no includes, Slack's
// card throws: the block's error line instead of the card.
func TestEventCopyErrorLine(t *testing.T) {
	now := evClock(t)
	other := standup(now, time.Hour, 2*time.Hour)
	other.Attendee, other.RSVP, other.CopiesOK = false, "", false
	v := layoutAt(newTestStyle(), eventDoc(other), Options{}, 600)
	if len(v.EventRects()) != 0 || !strings.Contains(evWords(v), "could not be displayed") {
		t.Errorf("%q, want the error line and no card", evWords(v))
	}
	// a guest's card reads no copies: it draws
	if v := layoutAt(newTestStyle(), eventDoc(func() rt.Event { e := standup(now, time.Hour, 2*time.Hour); e.CopiesOK = false; return e }()), Options{}, 600); len(v.EventRects()) != 1 {
		t.Errorf("a guest's card without copies: no card")
	}
}

// An invalid end is moment's invalid date: "Invalid date" for the end
// time, and never past (Going? stays).
func testEventNoEnd(t *testing.T) {
	now := evClock(t)
	ev := standup(now, -2*time.Hour, -time.Hour)
	ev.NoEnd = true
	v := layoutAt(newTestStyle(), eventDoc(ev), Options{}, 600)
	if w := evWords(v); !strings.Contains(w, "Invalid date") || !strings.Contains(w, "Going?") || strings.Contains(w, "ENDED") {
		t.Errorf("%q, want Invalid date, Going? and no ENDED", w)
	}
}

// The eighth face's overlay: "+N", "9+" past nine (BaseAvatar's
// renderAdditionalOverlay).
func testEventOverlayCap(t *testing.T) {
	now := evClock(t)
	for _, c := range []struct {
		n    int
		want string
	}{{12, "+4"}, {17, "+9"}, {18, "9+"}, {30, "9+"}} {
		ev := standup(now, time.Hour, 2*time.Hour)
		ev.Accepted = nil
		for i := range c.n {
			ev.Accepted = append(ev.Accepted, rt.EventGuest{UserID: "U" + strconv.Itoa(i)})
		}
		v := layoutAt(newTestStyle(), eventDoc(ev), Options{}, 600)
		if !hasWord(v, c.want) {
			t.Errorf("%d accepted: no %q in %q", c.n, c.want, evWords(v))
		}
	}
}

// shouldExcludeYear (Nmg4): no year this year, or last year within the 31
// days before now; a later year keeps it.
func testShouldExcludeYear(t *testing.T) {
	now := time.Date(2027, 1, 5, 12, 0, 0, 0, time.Local)
	for _, c := range []struct {
		t    time.Time
		want bool
	}{
		{time.Date(2027, 3, 1, 9, 0, 0, 0, time.Local), true},
		{time.Date(2026, 12, 28, 9, 0, 0, 0, time.Local), true},
		{time.Date(2026, 11, 1, 9, 0, 0, 0, time.Local), false},
		{time.Date(2028, 1, 2, 9, 0, 0, 0, time.Local), false},
	} {
		if got := shouldExcludeYear(c.t, now); got != c.want {
			t.Errorf("%v: %v, want %v", c.t, got, c.want)
		}
	}
}

// The card lays out again when its state changes (it starts: NOW), with
// one frame asked for then, not a frame loop.
func testEventRefresh(t *testing.T) {
	now := evClock(t)
	ev := standup(now, time.Minute, time.Hour)
	hs := newHarness(eventDoc(ev), &evHandler{})
	hs.w = 600
	hs.frame()
	if hasWord(hs.v, "NOW") {
		t.Fatalf("NOW before it starts")
	}
	if at := hs.v.d.refreshAt; !at.Equal(time.Unix(ev.Start, 0)) {
		t.Errorf("refresh at %v, want the start %v", at, time.Unix(ev.Start, 0))
	}
	later := now.Add(2 * time.Minute)
	eventNow = func() time.Time { return later }
	hs.frame()
	hs.frame()
	if !hasWord(hs.v, "NOW") {
		t.Errorf("no NOW once it started: %q", evWords(hs.v))
	}
}

// Over an event card the pointer is Slack's: the hand on Yes, the text
// cursor on the title, the default arrow off them.
func testEventCursors(t *testing.T) {
	now := evClock(t)
	hs := newHarness(eventDoc(standup(now, time.Hour, 2*time.Hour)), &evHandler{})
	hs.w = 600
	hs.frame()
	r := oneEvent(t, hs.v)
	wantCursor(t, hs, "Yes", rectMid(r.Buttons["rsvp:accepted"]), pointer.CursorPointer)
	wantCursor(t, hs, "the title", fragMid(findFrag(t, &hs.v.d, "Standup")), pointer.CursorText)
	// the guests' row right of its two faces (the hover bar sits higher)
	wantCursor(t, hs, "the guests' row's empty right", image.Pt(r.Card.Max.X-20, r.Card.Min.Y+70), pointer.CursorDefault)
}

// Synthetic fixtures only.

func tlRich(s string) string {
	return `{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"` + s + `"}]}]}`
}

// usedTools is a finished timeline of three points, the first two with
// steps, the first section with sources.
var usedTools = `[{"type":"timeline","block_id":"tl1","points":[
	{"id":"p1","status":"complete","text":"Searched","icon":"search","steps":[{"id":"s1","sections":[
		{"rich_text_title":` + tlRich("Looked around") + `,"sources":[{"type":"web","url":"https://a.test/x"}]},
		{"rich_text_title":` + tlRich("Read a doc") + `}]}]},
	{"id":"p2","status":"complete","text":"Checked","icon":"calendar"},
	{"id":"p3","status":"complete","text":"Summed up","icon":"search"}]}]`

type tlHandler struct {
	recHandler
	secs []*rt.TimelineSection
}

func (h *tlHandler) TimelineSources(sec *rt.TimelineSection, _ image.Rectangle) {
	h.secs = append(h.secs, sec)
}

// TimelineCondensed's header: "Used N tools" for a finished timeline of
// several points, the only point's title for one, the summary when there
// is one; the running one's last point's title while it's closed; the
// last three distinct icons before the text; the caret when it opens.
func testTimelineHeader(t *testing.T) {
	st := newTestStyle()
	for _, c := range []struct {
		name, blocks, text string
		icons              int
		caret              bool
	}{
		{"used", usedTools, "Used 3 tools", 2, true},
		{"one point", `[{"type":"timeline","points":[{"id":"a","status":"complete","text":"Looked it up","icon":"clock"}]}]`, "Looked it up", 1, false},
		{"summary", `[{"type":"timeline","summary":` + tlRich("Planned it") + `,"points":[{"id":"a","status":"complete","text":"x"},{"id":"b","status":"error","text":"y","icon":"error"}]}]`, "Planned it", 1, true},
		{"running", `[{"type":"timeline","points":[{"id":"a","status":"complete","text":"Read"},{"id":"b","status":"in_progress","text":"Drafting"}]}]`, "Drafting", 0, true},
	} {
		v := layoutAt(st, kitDoc(t, c.blocks), Options{}, 600)
		got := strings.Join(fragStrings(&v.d), " ")
		if got != c.text {
			t.Errorf("%s: header %q, want %q", c.name, got, c.text)
		}
		icons, carets := 0, 0
		for i := range v.d.imgs {
			switch u := v.d.imgs[i].url; {
			case u == iconURL+"chevron-right" || u == iconURL+"chevron-down":
				carets++
			case strings.HasPrefix(u, iconURL):
				icons++
			}
		}
		if icons != c.icons || (carets == 1) != c.caret {
			t.Errorf("%s: %d icons, %d carets, want %d icons, caret %v", c.name, icons, carets, c.icons, c.caret)
		}
	}
	// the message's first block: no margin above
	v := layoutAt(st, kitDoc(t, usedTools), Options{}, 600)
	if f := findFrag(t, &v.d, "Used"); f.top > 2 {
		t.Errorf("first block's header at y %d, want 0", f.top)
	}
}

// A click on the header opens the point list: each point (more than one)
// and its sections, a dot on a point's first and last section, the line
// down the column; "(Sources)" opens the section's sources.
func testTimelineOpen(t *testing.T) {
	h := &tlHandler{}
	d := kitDoc(t, usedTools)
	hs := newHarness(d, h)
	hs.w = 600
	hs.frame()
	tl := d.Blocks[0].Timeline
	if tl == nil {
		t.Fatalf("no timeline: %+v", d.Blocks)
	}
	hs.clickRect(image.Rect(10, 4, 60, 14), 0)
	if !hs.v.TimelineOpen(tl) {
		t.Fatal("the header's click didn't open it")
	}
	got := strings.Join(fragStrings(&hs.v.d), " ")
	for _, s := range []string{"Used 3 tools", "Searched", "Looked around", "(Sources)", "Read a doc", "Checked", "Summed up"} {
		if !strings.Contains(got, s) {
			t.Errorf("open: %q lacks %q", got, s)
		}
	}
	dots := 0
	for i := range hs.v.d.boxes {
		if b := &hs.v.d.boxes[i]; b.r.Dx() == 5 && b.r.Dy() == 5 && b.radius == 2 {
			dots++
		}
	}
	if dots != 2 {
		t.Errorf("%d dots, want 2 (the first point's first and last sections)", dots)
	}
	src := findFrag(t, &hs.v.d, "(Sources)")
	hs.clickRect(image.Rect(int(src.x)+2, src.top+2, int(src.x)+6, src.top+6), time.Second)
	if len(h.secs) != 1 || h.secs[0].Sources != 1 || len(h.secs[0].SourceList) != 1 {
		t.Errorf("(Sources): %+v", h.secs)
	}
	// and closed again
	hs.clickRect(image.Rect(10, 4, 60, 14), 2*time.Second)
	if hs.v.TimelineOpen(tl) {
		t.Errorf("a second click left it open")
	}
}

// A task attribution timeline draws nothing; the blocks around it do.
func testTimelineHidden(t *testing.T) {
	v := layoutAt(newTestStyle(), kitDoc(t, `[{"type":"section","text":{"type":"mrkdwn","text":"before"}},{"type":"timeline","block_id":"task_attribution_1","points":[{"id":"a","status":"complete","text":"Hidden"}]}]`), Options{}, 600)
	if got := strings.Join(fragStrings(&v.d), " "); got != "before" {
		t.Errorf("frags %q", got)
	}
}
