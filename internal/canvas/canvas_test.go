package canvas

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/some-du6e/clack/internal/richtext"
)

func TestCanvasBehavior(t *testing.T) {
	t.Run("ParseKitchenSink", testParseKitchenSink)
	t.Run("ParseRefusesHuge", testParseRefusesHuge)
	t.Run("MarkdownBlocks", testMarkdownBlocks)
	t.Run("MarkdownRoundTrip", testMarkdownRoundTrip)
	t.Run("Editable", testEditable)
	t.Run("ParseDefaultContent", testParseDefaultContent)
	t.Run("ParseEmbeddedLinkLabel", testParseEmbeddedLinkLabel)
	t.Run("ParseExportMentionIDs", testParseExportMentionIDs)
	t.Run("HTMLWritesMentionIDs", testHTMLWritesMentionIDs)
}

func kitchen(t *testing.T) Doc {
	t.Helper()
	b, err := os.ReadFile("testdata/kitchen.html")
	if err != nil {
		t.Fatal(err)
	}
	d, err := Parse(string(b))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func kinds(bs []Block) []Kind {
	var out []Kind
	for _, b := range bs {
		out = append(out, b.Kind)
	}
	return out
}

func testParseKitchenSink(t *testing.T) {
	d := kitchen(t)
	want := []Kind{Heading1, Paragraph, Paragraph, Paragraph, Heading2,
		Bullet, Bullet, Bullet, Bullet,
		Numbered, Numbered, Numbered, Numbered,
		Heading3, Check, Check, Check,
		Quote, Code, Divider, Table, Columns, Embed, File, Callout, Paragraph, Paragraph}
	if got := kinds(d.Blocks); !reflect.DeepEqual(got, want) {
		t.Fatalf("kinds\n got %v\nwant %v", got, want)
	}
	b := d.Blocks
	if b[0].ID != "temp:C:KS1h1" || b[0].Spans[len(b[0].Spans)-1].Kind != richtext.Emoji || b[0].Spans[len(b[0].Spans)-1].ID != "rocket" {
		t.Errorf("h1 = %+v", b[0])
	}
	// inline styles and mentions
	p := b[1].Spans
	find := func(sp []richtext.Span, text string) *richtext.Span {
		for i := range sp {
			if sp[i].Text == text {
				return &sp[i]
			}
		}
		t.Fatalf("no span %q in %+v", text, sp)
		return nil
	}
	if s := find(p, "bold"); s.Style != richtext.Bold {
		t.Errorf("bold style %v", s.Style)
	}
	if s := find(p, "italic"); s.Style != richtext.Italic {
		t.Errorf("italic %v", s.Style)
	}
	if s := find(p, "struck"); s.Style != richtext.Strike {
		t.Errorf("strike %v", s.Style)
	}
	if s := find(p, "underlined"); s.Style != richtext.Underline {
		t.Errorf("underline %v", s.Style)
	}
	if s := find(p, "inline code"); s.Style != richtext.Code {
		t.Errorf("code %v", s.Style)
	}
	if s := find(p, "@ada.lovelace"); s.Kind != richtext.User {
		t.Errorf("user mention %+v", s)
	}
	if s := find(p, "#general"); s.Kind != richtext.Channel {
		t.Errorf("channel mention %+v", s)
	}
	if s := find(p, "@here"); s.Kind != richtext.Broadcast || s.ID != "here" {
		t.Errorf("broadcast %+v", s)
	}
	q := b[2].Spans
	if s := find(q, "link with "); s.Kind != richtext.Link || s.URL != "https://example.com/docs" {
		t.Errorf("link %+v", s)
	}
	if s := find(q, "bold"); s.Kind != richtext.Link || s.Style != richtext.Bold {
		t.Errorf("bold inside link %+v", s)
	}
	if s := find(q, "August 11th"); s.Kind != richtext.Date {
		t.Errorf("date %+v", s)
	}
	if len(b[3].Spans) != 0 {
		t.Errorf("empty paragraph has spans %+v", b[3].Spans)
	}
	// list levels, numbering, checks
	lv := []int{b[5].Level, b[6].Level, b[7].Level, b[8].Level}
	if !reflect.DeepEqual(lv, []int{0, 1, 2, 0}) {
		t.Errorf("bullet levels %v", lv)
	}
	if b[5].ID != "temp:C:KS1b1" || b[5].Text() != "First bullet" {
		t.Errorf("bullet %+v", b[5])
	}
	nums := [][2]int{{b[9].Level, b[9].Number}, {b[10].Level, b[10].Number}, {b[11].Level, b[11].Number}, {b[12].Level, b[12].Number}}
	if !reflect.DeepEqual(nums, [][2]int{{0, 1}, {0, 2}, {1, 1}, {0, 3}}) {
		t.Errorf("numbering %v", nums)
	}
	if !b[14].Checked || b[15].Checked || b[16].Level != 1 {
		t.Errorf("checks %+v %+v %+v", b[14], b[15], b[16])
	}
	if len(b[17].Children) != 1 || b[17].Children[0].Text() != "Quoted wisdom" {
		t.Errorf("quote %+v", b[17])
	}
	if b[18].Code != "func main() {\n    fmt.Println(\"hi <3\")\n}" {
		t.Errorf("code %q", b[18].Code)
	}
	tb := b[20]
	if !tb.Header || len(tb.Rows) != 3 || len(tb.Rows[0]) != 2 || tb.Rows[1][1].Blocks[0].Spans[0].Style != richtext.Bold {
		t.Errorf("table %+v", tb)
	}
	if k := tb.Rows[2][1].Blocks; len(k) != 1 || k[0].Kind != Check {
		t.Errorf("checklist in a cell %+v", k)
	}
	cols := b[21].Columns
	if len(cols) != 2 || cols[0][0].Kind != Image || cols[0][0].FileID != "F0CANVIMG01" || cols[0][0].Image.W != 640 || cols[1][0].Text() != "Beside the picture" {
		t.Errorf("columns %+v", b[21])
	}
	if b[22].URL != "https://example.com/article" {
		t.Errorf("embed %+v", b[22])
	}
	if b[23].FileID != "F0CANVFILE1" || b[23].Title != "report.pdf" {
		t.Errorf("file %+v", b[23])
	}
	if b[24].Emoji != "bulb" || b[24].Children[0].Text() != "Callout text" {
		t.Errorf("callout %+v", b[24])
	}
	last := b[25].Spans
	if s := find(last, "highlighted"); s.Style != richtext.Highlight {
		t.Errorf("highlight %+v", s)
	}
	for _, s := range last {
		if s.Kind == richtext.Link {
			t.Errorf("javascript: link kept: %+v", s)
		}
	}
	if ids := d.FileIDs(); !reflect.DeepEqual(ids, []string{"F0CANVIMG01", "F0CANVFILE1"}) {
		t.Errorf("FileIDs %v", ids)
	}
	if d.Find("temp:C:KS1c2") == nil || d.Find("temp:C:KS1t6") == nil {
		t.Error("Find misses list item / table cell item")
	}
}

func testParseRefusesHuge(t *testing.T) {
	if _, err := Parse(strings.Repeat("a", MaxHTML+1)); err != ErrTooLarge {
		t.Fatal(err)
	}
	// deep nesting doesn't recurse without bound
	deep := strings.Repeat("<div>", 5000) + "x" + strings.Repeat("</div>", 5000)
	_, _ = Parse(deep) // an error is fine; no stack overflow
}

func testMarkdownBlocks(t *testing.T) {
	d := kitchen(t)
	b := d.Blocks
	cases := map[int]string{
		0:  "# Launch plan :rocket:",
		1:  "Hello **bold**, _italic_, ~~struck~~, underlined and `inline code`. Ask @ada.lovelace in #general, @here.",
		6:  "  - Nested **bullet**",
		10: "2. Two",
		14: "- [x] Book the venue",
		15: "- [ ] Order [stickers](https://example.com/stickers)",
		17: "> Quoted _wisdom_",
		19: "---",
	}
	for i, want := range cases {
		if got := Markdown(b[i]); got != want {
			t.Errorf("block %d: got %q want %q", i, got, want)
		}
	}
	if got := Markdown(b[18]); got != "```\nfunc main() {\n    fmt.Println(\"hi <3\")\n}\n```" {
		t.Errorf("code %q", got)
	}
	if got := Markdown(b[20]); got != "| Name | Role |\n| --- | --- |\n| Ada | **Lead** |\n| Grace | Review |" {
		t.Errorf("table %q", got)
	}
	// mentions with ids use canvas mention syntax
	sp := []richtext.Span{{Kind: richtext.User, ID: "U123", Text: "@x"}, {Kind: richtext.Text, Text: " and "}, {Kind: richtext.Channel, ID: "C9", Text: "#c"}}
	if got := Inline(sp); got != "![](@U123) and ![](#C9)" {
		t.Errorf("mentions %q", got)
	}
	if got := Inline([]richtext.Span{{Kind: richtext.Text, Text: "# not a *heading*"}}); got != `\# not a \*heading\*` {
		t.Errorf("escape %q", got)
	}
}

type fakeNames map[string]string

func (f fakeNames) UserName(id string) string    { return f[id] }
func (f fakeNames) ChannelName(id string) string { return f[id] }

func testMarkdownRoundTrip(t *testing.T) {
	src := "# Title\n\nSome **bold** and _it_ with ![](@U0ADA00001) and ![](#C0GEN00001) :tada:\n\n- a\n  - b\n- [x] done\n- [ ] todo\n\n1. one\n2. two\n\n> quoted\n\n```\ncode  here\n```\n\n---\n\n| h1 | h2 |\n| --- | --- |\n| c1 | c2 |"
	bs := ParseMarkdown(src, fakeNames{"U0ADA00001": "ada", "C0GEN00001": "general"})
	want := []Kind{Heading1, Paragraph, Bullet, Bullet, Check, Check, Numbered, Numbered, Quote, Code, Divider, Table}
	if got := kinds(bs); !reflect.DeepEqual(got, want) {
		t.Fatalf("kinds %v", got)
	}
	if bs[1].Spans[5].Kind != richtext.User || bs[1].Spans[5].Text != "@ada" || bs[1].Spans[5].ID != "U0ADA00001" {
		t.Errorf("user %+v", bs[1].Spans)
	}
	if bs[3].Level != 1 || !bs[4].Checked || bs[7].Number != 2 {
		t.Errorf("list attrs %+v %+v %+v", bs[3], bs[4], bs[7])
	}
	// markdown -> HTML (Quip shape) -> Parse keeps every block
	h := HTML(Doc{Blocks: bs}, nil)
	d, err := Parse(h)
	if err != nil {
		t.Fatal(err)
	}
	if got := kinds(d.Blocks); !reflect.DeepEqual(got, want) {
		t.Fatalf("after HTML: %v\n%s", got, h)
	}
	for i := range bs {
		if a, b := Markdown(bs[i]), Markdown(d.Blocks[i]); a != b && bs[i].Kind != Paragraph {
			t.Errorf("block %d: %q vs %q", i, a, b)
		}
	}
	// the export names a mention by its id, as Quip's does (the reader
	// names it from its store), so the paragraph comes back with the same
	// mentions by id, and the same markdown
	if a, b := Markdown(bs[1]), Markdown(d.Blocks[1]); a != b {
		t.Errorf("paragraph %q vs %q", a, b)
	}
	if s := d.Blocks[1].Spans[5]; s.Kind != richtext.User || s.ID != "U0ADA00001" || s.Text != "@U0ADA00001" {
		t.Errorf("user after HTML %+v", s)
	}
	// and back to markdown, stable
	md := DocMarkdown(d)
	if md2 := DocMarkdown(Doc{Blocks: ParseMarkdown(md, nil)}); md2 != md {
		t.Errorf("unstable markdown:\n%s\n---\n%s", md, md2)
	}
}

// Only blocks that survive canvases.edit markdown unchanged are editable.
func testEditable(t *testing.T) {
	d := kitchen(t)
	want := map[string]bool{
		"temp:C:KS1h1": true,  // heading with an emoji
		"temp:C:KS1p1": false, // underline, a name-only mention, @here
		"temp:C:KS1p2": false, // a date
		"temp:C:KS1p3": true,  // an empty line
		"temp:C:KS1b2": true,  // nested bullet with bold
		"temp:C:KS1c1": true,  // ticked item
		"temp:C:KS1c2": true,  // item with a link
		"temp:C:KS1p6": false, // highlight
		"temp:C:KS1p7": false, // unresolvable mention, underline, highlight
	}
	for id, w := range want {
		b := d.Find(id)
		if b == nil {
			t.Fatalf("no %s", id)
		}
		if ok, why := Editable(*b); ok != w {
			t.Errorf("%s: Editable = %v (%s), want %v", id, ok, why, w)
		}
	}
	for _, k := range []Kind{Table, Image, Columns, Callout, Embed, File, Quote, Divider} {
		if ok, _ := Editable(Block{Kind: k}); ok {
			t.Errorf("kind %d editable", k)
		}
	}
	// a resolved mention is fine; the same without its id isn't
	b := Block{Kind: Paragraph, Spans: []richtext.Span{{Kind: richtext.Text, Text: "hi "}, {Kind: richtext.User, ID: "U0ABC", Text: "@ada"}}}
	if ok, why := Editable(b); !ok {
		t.Errorf("resolved mention: %s", why)
	}
	b.Spans[1].ID = ""
	if ok, _ := Editable(b); ok {
		t.Error("unresolved mention editable")
	}
	// a code block holding a fence can't be written back
	if ok, _ := Editable(Block{Kind: Code, Code: "a\n```\nb"}); ok {
		t.Error("fenced code editable")
	}
	if ok, _ := Editable(Block{Kind: Code, Code: "  indented\nx"}); !ok {
		t.Error("plain code not editable")
	}
}

// Quip's default content (a new canvas's "Time to document your genius!")
// is marked so the view can draw it the way Slack does (transparent);
// a customized default section is ordinary text.
func testParseDefaultContent(t *testing.T) {
	d, err := Parse(`<div class="quip-canvas-content"><h1 id="temp:C:A">Notes</h1>` +
		`<p id="temp:C:B" class="default-content line">Time to document your genius!</p>` +
		`<p id="temp:C:C" class="default-content customized-default-content line">Agenda</p>` +
		`<p id="temp:C:D" class="line">typed</p></div>`)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Blocks) != 4 {
		t.Fatalf("%d blocks", len(d.Blocks))
	}
	for i, want := range []bool{false, true, false, false} {
		if d.Blocks[i].Default != want {
			t.Errorf("block %d Default %v", i, d.Blocks[i].Default)
		}
	}
	back, err := Parse(HTML(d, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !back.Blocks[1].Default || back.Blocks[3].Default {
		t.Errorf("HTML round trip lost the default-content mark")
	}
}

// testParseEmbeddedLinkLabel: Quip's export of a link card is its
// placeholder alone, "Link URL: <url>", with no id and no anchor (the
// card is drawn from Quip's model). The card's URL is the text after the
// label, and the label is never its title; an anchor's href still goes
// first, and a bare URL is the URL.
func testParseEmbeddedLinkLabel(t *testing.T) {
	for _, c := range []struct{ name, html, url string }{
		{"label", `<p class='embedded-link'>Link URL: https://example.com/repo</p>`, "https://example.com/repo"},
		{"anchor", `<p class='embedded-link'>Link URL: <a href="https://example.com/a">https://example.com/b</a></p>`, "https://example.com/a"},
		{"bare", `<p class='embedded-link'>https://example.com/bare</p>`, "https://example.com/bare"},
	} {
		d, err := Parse(`<div class="quip-canvas-content">` + c.html + `</div>`)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(d.Blocks) != 1 || d.Blocks[0].Kind != Embed {
			t.Fatalf("%s: blocks %+v, want one Embed", c.name, d.Blocks)
		}
		b := d.Blocks[0]
		if b.URL != c.url || b.Title != "" || b.ID != "" {
			t.Errorf("%s: URL %q title %q id %q, want URL %q and no title or id", c.name, b.URL, b.Title, b.ID, c.url)
		}
	}
	// what Clack writes is Quip's shape, and reads back the same
	d := Doc{Blocks: []Block{{Kind: Embed, URL: "https://example.com/repo"}}}
	if got, want := HTML(d, func() string { return "temp:C:LC1x1" }), `<p class='embedded-link'>Link URL: https://example.com/repo</p>`; !strings.Contains(got, want) {
		t.Errorf("HTML %s, want it to hold %s", got, want)
	}
}

// Quip's export writes a mention as the id its control holds, never the
// name (#ship's "Guidelines" canvas: <h1><control><a>#C0M8PUPU6</a>
// </control> Guidelines</h1>; Karim, α.106). The parser keeps the id, so
// the reader can name the mention from its own store. The markup here is
// that shape with made-up ids.
func testParseExportMentionIDs(t *testing.T) {
	src := `<div class="quip-canvas-content">` +
		`<h1 id="temp:C:MID00001"><control id="temp:C:MIDc0001" data-remapped="true"><a>#C0FAKE00001</a></control> Guidelines</h1>` +
		`<p id="temp:C:MID00002" class="line">Ask <control id="temp:C:MIDc0002" data-remapped="true"><a>@U0FAKE00001</a></control>, ` +
		`<control id="temp:C:MIDc0003" data-remapped="true"><a>@W0FAKE00002</a></control> or ` +
		`<control id="temp:C:MIDc0004" data-remapped="true"><a>@S0FAKE00003</a></control> in ` +
		`<control id="temp:C:MIDc0005" data-remapped="true"><a>#G0FAKE00004</a></control>, ` +
		`<control id="temp:C:MIDc0006" data-remapped="true"><a>@here</a></control>.</p>` +
		// an older export's names stay names (ResolveCanvasMention), and
		// text that only looks like an id inside a sentence is text
		`<p id="temp:C:MID00003" class="line"><control id="temp:C:MIDc0007" data-remapped="true"><a>#general</a></control> ` +
		`<control id="temp:C:MIDc0008" data-remapped="true"><a>@C0FAKE00001</a></control> #C0FAKE00009</p>` +
		`</div>`
	d, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Blocks) != 3 {
		t.Fatalf("blocks %+v", d.Blocks)
	}
	type want struct {
		kind richtext.SpanKind
		id   string
	}
	mentions := func(b Block) []want {
		var out []want
		for _, s := range b.Spans {
			switch s.Kind {
			case richtext.User, richtext.Channel, richtext.Usergroup, richtext.Broadcast:
				out = append(out, want{s.Kind, s.ID})
			}
		}
		return out
	}
	check := func(i int, w ...want) {
		t.Helper()
		got := mentions(d.Blocks[i])
		if len(got) != len(w) {
			t.Fatalf("block %d mentions %+v, want %+v", i, got, w)
		}
		for j := range w {
			if got[j] != w[j] {
				t.Errorf("block %d mention %d: %+v, want %+v", i, j, got[j], w[j])
			}
		}
	}
	check(0, want{richtext.Channel, "C0FAKE00001"})
	check(1, want{richtext.User, "U0FAKE00001"}, want{richtext.User, "W0FAKE00002"}, want{richtext.Usergroup, "S0FAKE00003"},
		want{richtext.Channel, "G0FAKE00004"}, want{richtext.Broadcast, "here"})
	check(2, want{richtext.Channel, ""}, want{richtext.User, ""})
	if !strings.Contains(d.Blocks[2].Text(), "#C0FAKE00009") {
		t.Errorf("plain text after the mentions: %q", d.Blocks[2].Text())
	}
	// a heading whose mentions carry ids is editable (canvases.edit's
	// ![](#C…) form), and its markdown names the ids
	if ok, why := Editable(d.Blocks[0]); !ok {
		t.Errorf("heading with a channel id not editable: %s", why)
	}
	if md := Markdown(d.Blocks[0]); md != "# ![](#C0FAKE00001) Guidelines" {
		t.Errorf("markdown %q", md)
	}
}

// The fake's export (HTML) writes mentions the way Quip's does: the id,
// not the name, and reads back to the same ids.
func testHTMLWritesMentionIDs(t *testing.T) {
	d := Doc{Blocks: []Block{{ID: "temp:C:MIDw0001", Kind: Heading1, Spans: []richtext.Span{
		{Kind: richtext.Channel, ID: "C0FAKE00001", Text: "#lounge"},
		{Kind: richtext.Text, Text: " and "},
		{Kind: richtext.User, ID: "U0FAKE00001", Text: "@ada"},
		{Kind: richtext.Text, Text: " "},
		{Kind: richtext.Usergroup, ID: "S0FAKE00003", Text: "@design"},
		{Kind: richtext.Text, Text: " "},
		{Kind: richtext.Broadcast, ID: "here", Text: "@here", Self: true},
	}}}}
	src := HTML(d, nil)
	for _, w := range []string{"<a>#C0FAKE00001</a>", "<a>@U0FAKE00001</a>", "<a>@S0FAKE00003</a>", "<a>@here</a>"} {
		if !strings.Contains(src, w) {
			t.Errorf("export lacks %s: %s", w, src)
		}
	}
	for _, name := range []string{"#lounge", "@ada", "@design"} {
		if strings.Contains(src, name) {
			t.Errorf("export names %s: %s", name, src)
		}
	}
	back, err := Parse(src)
	if err != nil || len(back.Blocks) != 1 {
		t.Fatalf("parse back: %v %+v", err, back.Blocks)
	}
	var ids []string
	for _, s := range back.Blocks[0].Spans {
		if s.ID != "" {
			ids = append(ids, s.ID)
		}
	}
	if got := strings.Join(ids, " "); got != "C0FAKE00001 U0FAKE00001 S0FAKE00003 here" {
		t.Errorf("ids read back: %q", got)
	}
}
