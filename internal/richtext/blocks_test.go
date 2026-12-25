package richtext

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestBlocks(t *testing.T) {
	t.Run("RichTextInline", testRichTextInline)
	t.Run("RichTextStoredHighlightIgnored", testRichTextStoredHighlightIgnored)
	t.Run("RichTextStructure", testRichTextStructure)
	t.Run("BlockKit", testBlockKit)
	t.Run("BlocksFallBackToText", testBlocksFallBackToText)
	t.Run("CallBlockPlainText", testCallBlockPlainText)
	t.Run("TableBlock", testTableBlock)
	t.Run("PDFThumb", testPDFThumb)
	t.Run("CarouselDecode", testCarouselDecode)
	t.Run("CarouselPlainText", testCarouselPlainText)
	t.Run("CarouselDocKeepsNoResolver", testCarouselDocKeepsNoResolver)
}

func blocksMsg(t *testing.T, blocks string) *Doc {
	t.Helper()
	d := FromMessage(R, msg(t, `{"ts":"1.0","text":"fallback text","blocks":`+blocks+`}`))
	checkInvariants(t, blocks, d.Blocks)
	return &d
}

func testRichTextInline(t *testing.T) {
	d := blocksMsg(t, `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[
		{"type":"text","text":"hi "},
		{"type":"text","text":"bold","style":{"bold":true}},
		{"type":"text","text":" all","style":{"bold":true,"italic":true,"strike":true,"underline":true,"client_highlight":true}},
		{"type":"link","url":"https://x.test","text":"code link","style":{"code":true}},
		{"type":"link","url":"https://x.test/bare"},
		{"type":"link","url":"https://y.test","text":"plain","style":{"unlink":true}},
		{"type":"link","url":"javascript:alert(1)","text":"evil"},
		{"type":"user","user_id":"USELF"},
		{"type":"user","user_id":"U1","style":{"bold":true}},
		{"type":"channel","channel_id":"C1"},
		{"type":"channel","channel_id":"C404"},
		{"type":"usergroup","usergroup_id":"S1"},
		{"type":"broadcast","range":"channel"},
		{"type":"emoji","name":"wave","skin_tone":3},
		{"type":"emoji","name":"smile","skin_tone":5},
		{"type":"emoji","name":"grinning","unicode":"1f600"},
		{"type":"emoji","name":"mystery"},
		{"type":"date","timestamp":1700000000,"format":"{date_num}","fallback":"x"},
		{"type":"date","timestamp":1700000000,"format":"{date_num}","url":"https://d.test","fallback":"x"},
		{"type":"color","value":"#FF0000"},
		{"type":"color","value":"red"},
		{"type":"text","text":"a\n\nb"}
	]}]}]`)
	date := FormatDate(time.Unix(1700000000, 0), "{date_num}")
	want := []Block{para(
		tx("hi "), st("bold", Bold), st(" all", Bold|Italic|Strike|Underline|Highlight),
		with(lk("code link", "https://x.test"), Code), lk("https://x.test/bare", "https://x.test/bare"),
		tx("plain"), tx("evil"),
		user("USELF", "@me"), with(user("U1", "@alice"), Bold),
		chn("C1", "#general"), chn("C404", "#C404"), grp("S1", "@design"), bcast("channel"),
		em("wave::skin-tone-3"), em("smile"),
		Span{Kind: Emoji, Text: "😀", ID: "grinning"}, tx(":mystery:"),
		Span{Kind: Date, Text: date, ID: "1700000000"}, Span{Kind: Date, Text: date, ID: "1700000000", URL: "https://d.test"},
		Span{Kind: ColorSwatch, Text: "#FF0000"}, tx("red"),
		tx("a"), brk(BrPara), brk(BrNone), tx("b"),
	)}
	eq(t, "rich inline", d.Blocks, want)
	if d.Jumbo {
		t.Error("jumbo on mixed content")
	}
}

// A stored "highlight" style draws as nothing: Slack's
// WithFormattingStyles reads only clientHighlight, else client_highlight.
func testRichTextStoredHighlightIgnored(t *testing.T) {
	d := blocksMsg(t, `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[
		{"type":"text","text":"sam"},
		{"type":"text","text":"ple","style":{"highlight":true}},
		{"type":"text","text":" one","style":{"bold":true,"highlight":true}},
		{"type":"text","text":" two","style":{"clientHighlight":true}},
		{"type":"text","text":" three","style":{"client_highlight":true}},
		{"type":"text","text":" four","style":{"clientHighlight":false,"client_highlight":true}}
	]}]}]`)
	hl := map[string]bool{}
	for _, sp := range d.Blocks[0].Spans {
		if sp.Style&Highlight != 0 {
			hl[sp.Text] = true
		}
	}
	if len(hl) != 2 || !hl[" two"] || !hl[" three"] {
		t.Errorf("highlighted %v, want only two and three", hl)
	}
}

func testRichTextStructure(t *testing.T) {
	d := blocksMsg(t, `[{"type":"rich_text","elements":[
		{"type":"rich_text_section","elements":[{"type":"text","text":"intro"}]},
		{"type":"rich_text_list","style":"bullet","indent":0,"elements":[
			{"type":"rich_text_section","elements":[{"type":"text","text":"one"}]},
			{"type":"rich_text_section","elements":[{"type":"text","text":"two","style":{"bold":true}}]}]},
		{"type":"rich_text_list","style":"bullet","indent":1,"border":1,"elements":[
			{"type":"rich_text_section","elements":[{"type":"text","text":"nested"}]}]},
		{"type":"rich_text_list","style":"ordered","indent":0,"offset":2,"elements":[
			{"type":"rich_text_section","elements":[{"type":"text","text":"third"}]}]},
		{"type":"rich_text_preformatted","border":0,"elements":[{"type":"text","text":"x := 1\ny := 2","style":{"bold":true}},{"type":"link","url":"https://x.test"}]},
		{"type":"rich_text_quote","elements":[{"type":"text","text":"wise "},{"type":"text","text":"words","style":{"italic":true}}]},
		{"type":"rich_text_section","elements":[]}
	]}]`)
	want := []Block{
		para(tx("intro")),
		{Kind: List, Items: [][]Span{{tx("one")}, {st("two", Bold)}}},
		{Kind: List, Indent: 1, Border: true, Items: [][]Span{{tx("nested")}}},
		{Kind: List, Ordered: true, Offset: 2, Items: [][]Span{{tx("third")}}},
		pre(tx("x := 1"), br(), tx("y := 2"), lk("https://x.test", "https://x.test")),
		quote(tx("wise "), st("words", Italic)),
	}
	eq(t, "rich structure", d.Blocks, want)
	eq(t, "plain", PlainText(*d), "intro\n• one\n• two\n    • nested\n3. third\nx := 1\ny := 2https://x.test\n> wise words")
}

func TestRichJumbo(t *testing.T) {
	cases := []struct {
		blocks string
		want   bool
	}{
		{`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"emoji","name":"smile"},{"type":"text","text":" "},{"type":"emoji","name":"wave"}]}]}]`, true},
		{`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"emoji","name":"smile"},{"type":"text","text":"hi"}]}]}]`, false},
		{`[{"type":"rich_text","elements":[{"type":"rich_text_quote","elements":[{"type":"emoji","name":"smile"}]}]}]`, false},
		{`[{"type":"divider"}]`, false},
	}
	// white space beside the emoji, as Slack's TrimSpace sees it, written
	// every way JSON can: textBlank reads some from the JSON, decodes the rest
	for _, sp := range []string{` `, `\n \t\r`, `\u00a0`, ` \u2003 `, "\u00a0", ` \n`, ``} {
		cases = append(cases, struct {
			blocks string
			want   bool
		}{`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"emoji","name":"smile"},{"type":"text","text":"` + sp + `"}]}]}]`, true})
	}
	for _, ink := range []string{`x`, ` \n.`, `\u0041`, `\"`, `\\`, ` \u00e9`, "é", `\u00a0b`, ` \/`} {
		cases = append(cases, struct {
			blocks string
			want   bool
		}{`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"emoji","name":"smile"},{"type":"text","text":"` + ink + `"}]}]}]`, false})
	}
	for _, c := range cases {
		if d := blocksMsg(t, c.blocks); d.Jumbo != c.want {
			t.Errorf("jumbo(%s) = %v, want %v", c.blocks, d.Jumbo, c.want)
		}
	}
}

func testBlockKit(t *testing.T) {
	d := blocksMsg(t, `[
		{"type":"header","text":{"type":"plain_text","text":"Weekly :smile: &amp; more","emoji":true}},
		{"type":"divider"},
		{"type":"section","block_id":"b1","text":{"type":"mrkdwn","text":"*Hi* <@U1>"},
		 "fields":[{"type":"mrkdwn","text":"*Owner*\nalice"},{"type":"plain_text","text":"Plain"}],
		 "accessory":{"type":"image","image_url":"https://files.slack.com/files-pri/T1-F1/a.png","alt_text":"pic"}},
		{"type":"section","block_id":"b2","text":{"type":"mrkdwn","text":"&gt; quoted\nnot"},
		 "accessory":{"type":"button","text":{"type":"plain_text","text":"Go"},"url":"https://go.test","style":"primary","action_id":"a1","value":"v1"}},
		{"type":"section","text":{"type":"plain_text","text":"menu"},"accessory":{"type":"overflow","action_id":"o1"}},
		{"type":"context","elements":[{"type":"image","image_url":"https://img.test/i.png","alt_text":"icon"},{"type":"mrkdwn","text":"by *bot*"},{"type":"plain_text","text":"ok"}]},
		{"type":"image","image_url":"https://img.test/big.png","alt_text":"big","title":{"type":"plain_text","text":"Big pic"},"image_width":640,"image_height":480},
		{"type":"image","image_url":"javascript:x","alt_text":"bad"},
		{"type":"image","slack_file":{"url":"https://files.slack.com/files-pri/T1-F2/b.png","id":"F2"},"alt_text":"sf"},
		{"type":"actions","block_id":"b3","elements":[
			{"type":"button","text":{"type":"plain_text","text":"Delete"},"style":"danger","action_id":"del","value":"x"},
			{"type":"static_select","placeholder":{"type":"plain_text","text":"Pick one"},"action_id":"sel"},
			{"type":"users_select","initial_option":{"text":{"type":"plain_text","text":"Chosen"}}},
			{"type":"datepicker","action_id":"dp"},
			{"type":"mystery_widget"}]},
		{"type":"input","label":{"type":"plain_text","text":"Name"},"element":{"type":"plain_text_input","placeholder":{"type":"plain_text","text":"Type here"}}},
		{"type":"video","title":{"type":"plain_text","text":"Demo"},"title_url":"https://v.test/w","video_url":"https://v.test/embed","thumbnail_url":"https://v.test/t.jpg","alt_text":"demo","author_name":"Someone","provider_name":"VidSite","provider_icon_url":"https://v.test/i.png","description":{"type":"plain_text","text":"A demo"}},
		{"type":"unknown_future_block","text":{"type":"mrkdwn","text":"future _text_"}},
		{"type":"unknown_with_fallback","fallback":{"type":"section","text":{"type":"mrkdwn","text":"degraded"}}},
		{"type":"markdown","text":"**md bold** and [a link](https://md.test)"}
	]`)
	want := []Block{
		{Kind: Header, Kit: true, Spans: []Span{tx("Weekly "), em("smile"), tx(" & more")}},
		{Kind: Divider, Kit: true},
		{Kind: Section, Kit: true, BlockID: "b1", Spans: []Span{st("Hi", Bold), tx(" "), user("U1", "@alice")},
			Fields:     [][]Span{{st("Owner", Bold), br(), tx("alice")}, {tx("Plain")}},
			FieldShort: []bool{true, true},
			Image:      &Image{URL: "https://files.slack.com/files-pri/T1-F1/a.png", Alt: "pic", Proxy: true}},
		{Kind: Section, Kit: true, BlockID: "b2", Children: []Block{quote(tx("quoted")), para(tx("not"))},
			Buttons: []Button{{Kind: "button", Text: "Go", URL: "https://go.test", Style: "primary", ActionID: "a1", Value: "v1", BlockID: "b2"}}},
		{Kind: Section, Kit: true, Spans: []Span{tx("menu")}, Buttons: []Button{{Kind: "overflow", Text: "⋮", ActionID: "o1"}}},
		{Kind: Context, Kit: true, Spans: []Span{{Kind: InlineImage, Text: "icon", URL: "https://img.test/i.png"}, tx(" "), tx("by "), st("bot", Bold), tx(" "), tx("ok")},
			Children: []Block{{Kind: ImageBlock, Image: &Image{URL: "https://img.test/i.png", Alt: "icon"}}, para(tx("by "), st("bot", Bold)), para(tx("ok"))}},
		{Kind: ImageBlock, Kit: true, Image: &Image{URL: "https://img.test/big.png", Alt: "big", Title: "Big pic", W: 640, H: 480}},
		{Kind: Unsupported, Kit: true, Spans: []Span{tx("This content could not be displayed.")}},
		{Kind: ImageBlock, Kit: true, Image: &Image{URL: "https://files.slack.com/files-pri/T1-F2/b.png", Alt: "sf", Proxy: true}},
		{Kind: Actions, Kit: true, Buttons: []Button{
			{Kind: "button", Text: "Delete", Style: "danger", ActionID: "del", Value: "x", BlockID: "b3"},
			{Kind: "select", Text: "Pick one", ActionID: "sel", BlockID: "b3"},
			{Kind: "select", Text: "Chosen", BlockID: "b3"},
			{Kind: "datepicker", Text: "Select a date", ActionID: "dp", BlockID: "b3"},
		}},
		{Kind: Section, Kit: true, Spans: []Span{st("Name", Bold)}, Buttons: []Button{{Kind: "input", Text: "Type here"}}},
		{Kind: AttachmentBlock, Att: &Attachment{ServiceName: "VidSite", ServiceIcon: "https://v.test/i.png", AuthorName: "Someone",
			Title: []Span{tx("Demo")}, TitleLink: "https://v.test/w", VideoURL: "https://v.test/embed", IsUnfurl: true,
			Image: &Image{URL: "https://v.test/t.jpg", Alt: "demo"}, Text: []Block{para(tx("A demo"))}, VideoBlock: true}},
		// SUIRendererItem: a type Slack doesn't know is UnsupportedBlockFallback,
		// or its own fallback payload when it carries one
		{Kind: UnknownBlock, Spans: []Span{tx("This message can’t be fully displayed.")}},
		{Kind: Section, Kit: true, Spans: []Span{tx("degraded")}},
		para(st("md bold", Bold), tx(" and "), lk("a link", "https://md.test")),
	}
	if len(d.Blocks) != len(want) {
		t.Fatalf("got %d blocks, want %d:\n%s", len(d.Blocks), len(want), dump(d.Blocks))
	}
	for i := range want {
		eq(t, "block "+want[i].kindName(), d.Blocks[i], want[i])
	}
}

func (b Block) kindName() string {
	return [...]string{"Paragraph", "Preformatted", "Quote", "List", "Header", "Divider", "Context", "Section", "ImageBlock", "Actions", "AttachmentBlock", "FileBlock", "Tombstone", "Table", "Agent", "Unsupported", "UnknownBlock", "FileStatus", "CallBlock", "AlertBlock", "CalloutBlock", "LoadingBlock", "RichHeader", "RichDivider", "ContainerBlock", "ShortcutBlock", "CardBlock", "DataVizBlock", "DataTableBlock"}[b.Kind]
}

func testBlocksFallBackToText(t *testing.T) {
	for _, blocks := range []string{`[]`, `null`, `"not an array"`} {
		d := blocksMsg(t, blocks)
		eq(t, "fallback "+blocks, d.Blocks, []Block{para(tx("fallback text"))})
	}
	// a block type Slack doesn't know draws its card, not the message text
	d := blocksMsg(t, `[{"type":"mystery"}]`)
	eq(t, "unknown block", d.Blocks, []Block{{Kind: UnknownBlock, Spans: []Span{tx("This message can’t be fully displayed.")}}})
}

// TestTextOverBlocksLikeSlack: shouldRenderBlocksInsteadOfText (iub5)
// leaves some messages to another renderer and draws their text: there the
// text stands in for blocks that draw nothing (ui's empty rich_text case),
// for automated subtypes (h3YX), channel tab and folder messages, huddle
// notes, list record roots, calendar events, a meeting's artifacts DM and
// a canvas share that carries files. A plain message and a canvas share
// without files draw their blocks, even when those draw nothing; and
// blocks that draw stay, as MessageAutomatedSubtype's GenericSystemMessage
// shows agent_view_added's.
func TestTextOverBlocksLikeSlack(t *testing.T) {
	const empty = `[{"type":"rich_text","elements":[]}]`
	const section = `[{"type":"section","text":{"type":"mrkdwn","text":"the blocks"}}]`
	for _, c := range []struct {
		name, extra, blocks string
		text                bool // the message text draws, not the blocks
	}{
		{"a plain message", ``, empty, false},
		{"a plain message's section", ``, section, false},
		{"an automated subtype", `"subtype":"bot_add",`, empty, true},
		{"a pinned item", `"subtype":"pinned_item",`, empty, true},
		{"a channel tab message", `"subtype":"channel_tab_added",`, empty, true},
		{"huddle notes", `"subtype":"huddle_notes_started",`, empty, true},
		{"a list record's root", `"subtype":"list_record_comment","slack_list":{"list_id":"F0LIST","list_record_id":"Rec1"},`, empty, true},
		{"a calendar event", `"attachments":[{"id":1,"calendar_event":{"title":"Sync"}}],`, empty, true},
		{"a meeting's artifacts DM", `"metadata":{"event_type":"slack_system.meeting.artifacts_ready","event_payload":{}},`, empty, true},
		{"a canvas share with files", `"subtype":"canvas_sharing_message","files":[{"id":"F0CANVAS","title":"Plan"}],`, empty, true},
		{"a canvas share without files", `"subtype":"canvas_sharing_message",`, empty, false},
		{"agent_view_added's blocks", `"subtype":"agent_view_added",`, section, false},
	} {
		d := FromMessage(R, msg(t, `{"ts":"1.0",`+c.extra+`"text":"fallback text","blocks":`+c.blocks+`}`))
		got := len(d.Blocks) > 0 && d.Blocks[0].Kind == Paragraph && PlainText(Doc{Blocks: d.Blocks[:1]}) == "fallback text"
		if got != c.text {
			t.Errorf("%s: draws the text %v, Slack %v (%s)", c.name, got, c.text, dump(d.Blocks))
		}
		if !c.text && strings.Contains(PlainText(d), "fallback text") {
			t.Errorf("%s: the text drew beside its blocks (%s)", c.name, dump(d.Blocks))
		}
	}
}

// testCallBlockPlainText: a call block's plain text (copy, a thread row's
// text) is its card's header, its title and status lines, as ui read the
// call attachment's title before the card.
func testCallBlockPlainText(t *testing.T) {
	d := blocksMsg(t, `[{"type":"call","call_id":"R1","call":{"v1":{"id":"R1","name":"Synthetic sync","date_start":1700000000,"date_end":1700003600}}}]`)
	if len(d.Blocks) != 1 || d.Blocks[0].Kind != CallBlock || d.Blocks[0].Call == nil || d.Blocks[0].Call.Title == "" {
		t.Fatalf("blocks %s", dump(d.Blocks))
	}
	c := d.Blocks[0].Call
	got := PlainText(*d)
	if !strings.HasPrefix(got, c.Title) || (c.Status != "" && !strings.Contains(got, c.Status)) {
		t.Errorf("plain text %q, want the card's %q and %q", got, c.Title, c.Status)
	}
}

// Synthetic fixtures only.

func testTableBlock(t *testing.T) {
	d := FromMessage(R, msg(t, `{"ts":"1.0","text":"fallback","blocks":[{"type":"table",
		"column_settings":[{"is_wrapped":true},{"align":"right"}],
		"rows":[
			[{"type":"raw_text","text":"Name"},{"type":"raw_text","text":"Score"}],
			[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"ann","style":{"bold":true}},{"type":"text","text":" "},{"type":"user","user_id":"U1"}]}]},
			 {"type":"raw_text","text":"42"}],
			[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"line1"}]},{"type":"rich_text_list","style":"bullet","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"item"}]}]}]},
			 {"type":"raw_text","text":""}]
		]}]}`))
	if len(d.Blocks) != 1 || d.Blocks[0].Kind != Table {
		t.Fatalf("blocks: %+v", d.Blocks)
	}
	tb := d.Blocks[0]
	if len(tb.Rows) != 3 || len(tb.Rows[0]) != 2 || SpansText(tb.Rows[0][1]) != "Score" {
		t.Fatalf("rows: %+v", tb.Rows)
	}
	if len(tb.ColAlign) != 2 || tb.ColAlign[1] != "right" || !tb.ColWrap[0] {
		t.Errorf("columns: %v %v", tb.ColAlign, tb.ColWrap)
	}
	cell := tb.Rows[1][0]
	if cell[0].Style&Bold == 0 || cell[0].Text != "ann" {
		t.Errorf("styled cell: %+v", cell)
	}
	hasUser := false
	for _, s := range cell {
		hasUser = hasUser || s.Kind == User && s.ID == "U1"
	}
	if !hasUser {
		t.Errorf("user mention lost in cell: %+v", cell)
	}
	if got := SpansText(tb.Rows[2][0]); got != "line1\n• item" {
		t.Errorf("multi-block cell = %q", got)
	}
	if tb.Rows[2][1] != nil {
		t.Errorf("empty cell = %+v", tb.Rows[2][1])
	}
	if got := PlainText(d); got != "Name\tScore\nann @alice\t42\nline1 • item" { // trailing empty cells are trimmed
		t.Errorf("plain = %q", got)
	}
}

func testPDFThumb(t *testing.T) {
	d := FromMessage(R, msg(t, `{"ts":"1.0","files":[{"id":"F1","name":"doc.pdf","mimetype":"application/pdf","filetype":"pdf",
		"url_private":"https://files.slack.com/files-pri/T1-F1/doc.pdf",
		"thumb_pdf":"https://files.slack.com/files-tmb/T1-F1/doc_thumb_pdf.png","thumb_pdf_w":909,"thumb_pdf_h":1286}]}`))
	var f *File
	for _, b := range d.Blocks {
		if b.File != nil {
			f = b.File
		}
	}
	if f == nil || f.Thumb == nil || f.Thumb.URL != "https://files.slack.com/files-tmb/T1-F1/doc_thumb_pdf.png" || f.Thumb.W != 909 || f.Thumb.H != 1286 || f.IsImage {
		t.Errorf("pdf thumb: %+v", f)
	}
}

// Synthetic fixtures only.

// A carousel's elements are its cards, built as blocks of their own
// (Kit); label and is_label_visible take either spelling; elements that
// aren't a list are the block's error line, and no elements an empty
// carousel.
func testCarouselDecode(t *testing.T) {
	card := func(id string) string {
		return `{"type":"card","block_id":"` + id + `","title":{"type":"plain_text","text":"Card ` + id + `"}}`
	}
	for _, extra := range []string{`"label":"Picks","is_label_visible":true`, `"label":"Picks","isLabelVisible":true`} {
		d := blocksMsg(t, `[{"type":"carousel","block_id":"cr",`+extra+`,"elements":[`+card("a")+`,`+card("b")+`]}]`)
		if len(d.Blocks) != 1 || d.Blocks[0].Kind != CarouselBlock || d.Blocks[0].Carousel == nil {
			t.Fatalf("%s: %s", extra, dump(d.Blocks))
		}
		b := d.Blocks[0]
		if b.BlockID != "cr" || b.Carousel.Label != "Picks" || !b.Carousel.LabelVisible {
			t.Errorf("%s: carousel %+v", extra, b.Carousel)
		}
		if len(b.Children) != 2 || b.Children[0].Kind != CardBlock || !b.Children[0].Kit || b.Children[1].BlockID != "b" {
			t.Errorf("%s: cards %s", extra, dump(b.Children))
		}
	}
	if d := blocksMsg(t, `[{"type":"carousel","label":"Picks","elements":[`+card("a")+`]}]`); d.Blocks[0].Carousel.LabelVisible {
		t.Errorf("a label without is_label_visible shows")
	}
	if d := blocksMsg(t, `[{"type":"carousel","is_label_visible":true,"elements":[`+card("a")+`]}]`); d.Blocks[0].Carousel.LabelVisible {
		t.Errorf("is_label_visible without a label shows one")
	}
	if d := blocksMsg(t, `[{"type":"carousel","elements":"x"}]`); len(d.Blocks) != 1 || d.Blocks[0].Kind != Unsupported {
		t.Errorf("elements a string: %s, want the error line", dump(d.Blocks))
	}
	if d := blocksMsg(t, `[{"type":"carousel"}]`); len(d.Blocks) != 1 || d.Blocks[0].Kind != CarouselBlock || len(d.Blocks[0].Children) != 0 {
		t.Errorf("no elements: %s, want an empty carousel", dump(d.Blocks))
	}
}

// A carousel's plain text is its label when it shows (Slack's
// convertStringTitledBlockToPlainText); its cards give none outside a
// message summary (convertCardBlockToPlainText), so a carousel of cards
// reads as the message's own text (convertMessageToPlainText's
// getMessageText fallback).
func testCarouselPlainText(t *testing.T) {
	cards := `"elements":[{"type":"card","title":{"type":"plain_text","text":"Pick 0"}}]`
	for _, c := range []struct {
		js, want string
	}{
		{`{"ts":"1.0","text":"Weekly picks","blocks":[{"type":"carousel",` + cards + `}]}`, "Weekly picks"},
		{`{"ts":"1.0","text":"Weekly picks","blocks":[{"type":"carousel","label":"Picks","is_label_visible":true,` + cards + `}]}`, "Picks"},
		{`{"ts":"1.0","text":"Weekly picks","blocks":[{"type":"carousel","label":"Picks",` + cards + `}]}`, "Weekly picks"},
	} {
		d := FromMessage(fakeRes{}, msg(t, c.js))
		if got := PlainText(d); got != c.want {
			t.Errorf("%s: plain text %q, want %q", c.js, got, c.want)
		}
	}
}

// recordingRes is fakeRes that keeps what it was asked, as core's
// refNames records the members, files and bots a conversion read.
type recordingRes struct {
	fakeRes
	asked []string
}

func (r *recordingRes) UserName(id string) string {
	r.asked = append(r.asked, id)
	return r.fakeRes.UserName(id)
}

// A message's Doc keeps nothing of the resolver it was converted through:
// converted again, through another one that has read other things since,
// it is DeepEqual to the first, as messages' takeConverted compares them
// (a Doc that held its resolver differed every time, and kept what that
// resolver held). The carousel's fallback, the message's text, is
// converted at once, its mention named then.
func testCarouselDocKeepsNoResolver(t *testing.T) {
	m := msg(t, `{"ts":"1.0","text":"Picks for <@U1>","blocks":[{"type":"carousel","elements":[{"type":"card","title":{"type":"plain_text","text":"Pick 0"}}]}]}`)
	r1, r2 := &recordingRes{asked: []string{"UEARLIER"}}, &recordingRes{}
	d1, d2 := FromMessage(r1, m), FromMessage(r2, m)
	if !reflect.DeepEqual(d1, d2) {
		t.Errorf("two conversions of one message differ:\n%+v\n%+v", d1, d2)
	}
	if got := PlainText(d2); got != "Picks for @alice" {
		t.Errorf("plain text %q, want the message's text", got)
	}
	// a message whose blocks give text keeps no fallback
	d := FromMessage(fakeRes{}, msg(t, `{"ts":"1.0","text":"Picks","blocks":[{"type":"section","text":{"type":"mrkdwn","text":"Weekly"}}]}`))
	if d.Fallback != nil {
		t.Errorf("a section's message kept a fallback %+v", d.Fallback)
	}
}

// visible_to_user_ids: only Slack's Actions block reads it (boot-shared
// /jJF maybeRenderActionsElement): a button or checkboxes whose list
// leaves out the viewer isn't drawn, but it keeps its place (the count
// behind "+ N more" and the first five). A section's accessory and an
// input's element draw for everyone (Section bzDH, InputBlock h/Gw); an
// icon_button hides itself anywhere (X2Vm). The fake viewer is USELF.
func TestVisibleToUserIDs(t *testing.T) {
	btn := func(id, vis string) string {
		v := ""
		if vis != "" {
			v = `,"visible_to_user_ids":` + vis
		}
		return `{"type":"button","action_id":"` + id + `","text":{"type":"plain_text","text":"` + id + `"}` + v + `}`
	}
	cb := func(id string) string {
		return `{"type":"checkboxes","action_id":"` + id + `","options":[{"text":{"type":"plain_text","text":"x"},"value":"x"}],"visible_to_user_ids":["U2"]}`
	}
	icon := func(id string) string {
		return `{"type":"icon_button","action_id":"` + id + `","icon":"trash","text":{"type":"plain_text","text":"Delete"},"visible_to_user_ids":["U2"]}`
	}
	d := blocksMsg(t, `[{"type":"actions","block_id":"a","elements":[`+btn("all", "")+`,`+btn("empty", `[]`)+`,`+btn("mine", `["U1","USELF"]`)+`,`+
		btn("theirs", `["U1"]`)+`,`+cb("cb")+`,`+icon("icon")+`]},
		{"type":"section","block_id":"s","text":{"type":"mrkdwn","text":"an accessory for U2"},"accessory":`+btn("acc", `["U2"]`)+`},
		{"type":"input","block_id":"i","label":{"type":"plain_text","text":"Pick"},"element":`+cb("in")+`},
		{"type":"section","block_id":"s2","text":{"type":"mrkdwn","text":"an icon button for U2"},"accessory":`+icon("icon2")+`},
		{"type":"actions","block_id":"h","elements":[`+btn("only", `["U2"]`)+`]}]`)
	var got []string
	for _, b := range d.Blocks {
		for _, bt := range b.Buttons {
			s := bt.ActionID
			if invisible(bt) {
				s += " (hidden)"
			}
			got = append(got, s)
		}
	}
	eq(t, "elements", got, []string{"all", "empty", "mine", "theirs (hidden)", "cb (hidden)", "icon (hidden)", "acc", "in", "only (hidden)"})
	// the hidden-only actions block stays (Slack keeps its empty wrapper),
	// and the section whose icon_button hid itself keeps its text
	var kinds []string
	for _, b := range d.Blocks {
		kinds = append(kinds, b.kindName()+" "+PlainText(Doc{Blocks: []Block{b}}))
	}
	eq(t, "blocks", kinds, []string{"Actions ", "Section an accessory for U2", "Section Pick", "Section an icon button for U2", "Actions "})
}

// invisible is Button.Invisible (red branches stub it: false).
func invisible(b Button) bool { return b.Invisible }

// TestTextIsAsDecoded: textIs(s) is textString() == s, for text elements
// written every way JSON can (escapes, \u escapes, surrogate pairs and
// lone ones, raw UTF-8, invalid bytes) and strings near them.
func TestTextIsAsDecoded(t *testing.T) {
	raws := []string{
		`""`, `"a"`, `"synthetic\nline"`, `"tab\tq\"b\\s\/e"`, `"\b\f\r"`,
		`"\u0041\u00e9\u4e2d"`, `"\u00E9"`, `"é中"`, `"\ud83d\ude00"`, `"😀"`,
		`"\ud83d"`, `"\ude00x"`, `"\u0000"`, `"x\"`, `"\u12"`, `"\uzzzz"`,
		"\"\xff\"", "\"\xed\xa0\x80\"", `"\ufffd"`, "\"\xef\xbf\xbd\"", `{"type":"mrkdwn","text":"a"}`, `a`,
	}
	for _, s := range []string{"<&>", "synthetic\x00", "line\u2028end", "bad \xff byte", strings.Repeat("synthetic words\n", 300)} {
		b, _ := json.Marshal(s)
		raws = append(raws, string(b))
	}
	for _, raw := range raws {
		el := bk{Text: json.RawMessage(raw)}
		if !json.Valid([]byte(raw)) {
			_ = el.textIs("") // the blocks' decode lets none through: no panic is all
			continue
		}
		dec := el.textString()
		cands := []string{dec, dec + "x", "", "a", "é", "😀", "\ufffd", "\ufffd\ufffd", "\x00", "x" + dec}
		if len(dec) > 0 {
			cands = append(cands, dec[:len(dec)-1], dec[1:])
		}
		for _, s := range cands {
			if got, want := el.textIs(s), dec == s && strings.HasPrefix(raw, `"`); got != want {
				// textIs may say no where decoding would say yes only for
				// what it leaves to textString: lone surrogates, bad bytes
				if !got && want && (strings.Contains(raw, `\ud`) || strings.ContainsAny(raw, "\xff\xed")) {
					continue
				}
				t.Errorf("textIs(%q) for %q = %v, decoded %q", s, raw, got, dec)
			}
		}
	}
}
