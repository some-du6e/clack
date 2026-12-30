package richview

import (
	"image"
	"image/color"
	"reflect"
	"sort"
	"strings"
	"testing"

	"gioui.org/op"
	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
)

func TestCSSAndComponents(t *testing.T) {
	t.Run("ComponentsKeepLayout", testComponentsKeepLayout)
	t.Run("ShareChannelOverride", testShareChannelOverride)
	t.Run("AlertMaxContentPills", testAlertMaxContentPills)
	t.Run("CSSMessageLoggerRedReachesEveryPart", testCSSMessageLoggerRedReachesEveryPart)
	t.Run("CSSInheritedColorStopsAtNativeColors", testCSSInheritedColorStopsAtNativeColors)
	t.Run("CSSOpacityDecorationAndFonts", testCSSOpacityDecorationAndFonts)
	t.Run("CSSAnimatedEmojiAndCodeRuns", testCSSAnimatedEmojiAndCodeRuns)
	t.Run("MessageClassesLikeSlack", testMessageClassesLikeSlack)
	t.Run("MessageSelectorsLikeSlack", testMessageSelectorsLikeSlack)
}

func compDoc() rt.Doc {
	return doc(
		para(txt("hi "), rt.Span{Kind: rt.User, ID: "U1", Text: "@alice"}, txt(" see "), rt.Span{Kind: rt.Channel, ID: "C1", Text: "#general"}, txt(" ok")),
		rt.Block{Kind: rt.AttachmentBlock, Att: &rt.Attachment{AuthorName: "bob", Title: []rt.Span{txt("A shared message")}, IsShare: true, ShareChannel: "random", ShareChannelID: "C2"}},
	)
}

// patchAll makes every pill and card a component (as a plugin patching
// them, or installed CSS, does).
func patchAll(t *testing.T) {
	slackc.SetPatched([]string{"MemberLink", "BaseMrkdwnChannel", "MessageAttachment"})
	t.Cleanup(func() { slackc.SetPatched(nil) })
	if compMode() != modePills|modeAtts {
		t.Fatalf("mode %b with patches", compMode())
	}
}

// Patched, pills and cards become components drawn per frame; the layout
// itself must not move.
func testComponentsKeepLayout(t *testing.T) {
	st := newTestStyle()
	plain := layoutAt(st, compDoc(), Options{}, 400)
	patchAll(t)
	v := layoutAt(st, compDoc(), Options{TS: "1.2", Channel: "C9"}, 400)
	if v.d.size != plain.d.size || len(v.d.frags) != len(plain.d.frags) {
		t.Fatalf("size %v / %d frags, want %v / %d", v.d.size, len(v.d.frags), plain.d.size, len(plain.d.frags))
	}
	for i := range v.d.frags {
		a, b := v.d.frags[i], plain.d.frags[i]
		if a.x != b.x || a.y != b.y || a.p0 != b.p0 || a.p1 != b.p1 {
			t.Fatalf("frag %d moved: %+v vs %+v", i, a, b)
		}
	}
	if len(v.d.comps) != 3 || v.d.comps[0].kind != compUser || v.d.comps[1].kind != compChannel || v.d.comps[2].kind != compAtt {
		t.Fatalf("components %+v", v.d.comps)
	}
	for i, c := range v.d.comps {
		if c.r.Empty() {
			t.Errorf("component %d has no box", i)
		}
	}
	if string(v.d.plain) != string(plain.d.plain) {
		t.Errorf("plain text %q, want %q", v.d.plain, plain.d.plain)
	}
	// Drawing goes through the natives (no plugin runtime: they get our
	// own props) and settles: no extra space is fed back.
	ops := new(op.Ops)
	for i := 0; i < 3; i++ {
		ops.Reset()
		v.Layout(testGtx(ops, 400), st, nil)
	}
	for i := range v.cs {
		if v.cs[i].extra != 0 {
			t.Errorf("component %d: extra %d", i, v.cs[i].extra)
		}
	}
	if v.dirty {
		t.Error("layout keeps invalidating")
	}
	ref := compRef{v: v, i: 2, st: st}
	if p := ref.shareProps(); p.StrOr("channelName", "") != "random" || p.StrOr("channelId", "") != "C2" || p.StrOr("messageTs", "") != "1.2" {
		t.Errorf("share props %v", p)
	}
	if p := (&compRef{v: v, i: 1}).channelProps(); p.StrOr("channelName", "") != "general" || p.StrOr("id", "") != "C1" {
		t.Errorf("channel props %v", p)
	}
}

// A plugin's channelName for a shared message shows in "Posted in".
func testShareChannelOverride(t *testing.T) {
	st := newTestStyle()
	patchAll(t)
	v := layoutAt(st, compDoc(), Options{}, 400)
	before := string(v.d.plain)
	ref := compRef{v: v, i: 2, st: st}
	ops := new(op.Ops)
	ref.layoutShareNative(testGtx(ops, 400), slackc.Props{"channelName": "C2-stub", "isPrivate": true})
	if !v.dirty {
		t.Fatal("override did not ask for a relayout")
	}
	v.relayout(st, 400, 1, 1)
	if after := string(v.d.plain); after == before || !contains(after, "C2-stub") {
		t.Errorf("plain %q (before %q)", after, before)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// testAlertMaxContentPills: an alert's max-content measure (maxContentW,
// a scratch layout) numbers its mention pills after the message's own,
// so in pill mode each reads its own component state: a plugin widening
// the mention before the alert leaves the alert's width alone. (The
// widening is a pad after the pill, so text follows the alert's mention:
// the measure reads where the text ends.)
func testAlertMaxContentPills(t *testing.T) {
	patchAll(t)
	st := newTestStyle()
	d := kitDoc(t, `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"before "},{"type":"user","user_id":"U1"}]}]},
		{"type":"alert","level":"info","text":{"type":"mrkdwn","text":"hi <@U2> there"}}]`)
	v := layoutAt(st, d, Options{TS: "1.2", Channel: "C9"}, 800)
	alertW := func() int {
		hi := findFrag(t, &v.d, "hi")
		w := 0
		for _, b := range v.d.boxes {
			if b.r.Min.X <= int(hi.x) && b.r.Max.X > int(hi.x) && b.r.Min.Y <= hi.top && b.r.Max.Y >= hi.bot && (w == 0 || b.r.Dx() < w) {
				w = b.r.Dx()
			}
		}
		return w
	}
	before := alertW()
	if before == 0 || len(v.cs) < 2 {
		t.Fatalf("no alert box (%d) or %d component states, want the two mentions'", before, len(v.cs))
	}
	v.cs[0].extra = 200 // the mention before the alert: a plugin's wider pill
	v.relayout(st, 800, 1, 1)
	if got := alertW(); got != before {
		t.Errorf("alert %dpx wide after the other mention grew, want %d (its own mention's state)", got, before)
	}
}

// All documents here are synthetic (docs/NATIVE.md, scraping policy).

// cssDoc has every kind of rich-text part a message body draws.
func cssDoc() rt.Doc {
	return doc(
		para(txt("plainword "), rt.Span{Kind: rt.Text, Text: "boldword", Style: rt.Bold}, txt(" "),
			rt.Span{Kind: rt.Text, Text: "italicword", Style: rt.Italic}, txt(" "),
			rt.Span{Kind: rt.Text, Text: "strikeword", Style: rt.Strike}, txt(" "),
			rt.Span{Kind: rt.Link, Text: "linkword", URL: "https://example.invalid/x"}, txt(" "),
			rt.Span{Kind: rt.Text, Text: "codeword", Style: rt.Code}, txt(" "),
			rt.Span{Kind: rt.User, Text: "@mentionword", ID: "U0FAKE1"}, txt(" "),
			rt.Span{Kind: rt.Usergroup, Text: "@groupword", ID: "S0FAKE1"}, txt(" "),
			rt.Span{Kind: rt.Broadcast, Text: "@here", ID: "here", Self: true}),
		rt.Block{Kind: rt.List, Items: [][]rt.Span{{txt("listword")}, {txt("listtwo")}}, Ordered: true},
		rt.Block{Kind: rt.Quote, Spans: []rt.Span{txt("quoteword")}},
		rt.Block{Kind: rt.Preformatted, Spans: []rt.Span{txt("preword")}},
	)
}

var rowDef = slackc.Class("c-message_kit__background c-message_kit__message")

// cssRuns lays doc out under a fake message row carrying class rowClass
// (the way MessageLogger's wrapper div is the row's ancestor) and returns
// what each word is painted in.
func cssRuns(t *testing.T, rowClass string, o Options) (map[string]Run, *View) {
	t.Helper()
	st := newTestStyle()
	v := New(cssDoc(), o)
	ops := new(op.Ops)
	frame := func() {
		ops.Reset()
		gtx := testGtx(ops, 900)
		row := rowDef.EnterClass(gtx, 0, 0, rowClass)
		v.Layout(gtx, st, nil)
		row.Leave()
	}
	frame()
	frame()
	runs := map[string]Run{}
	v.Runs(func(r Run) { runs[r.Text] = r })
	return runs, v
}

// mlDeletedRule is Slick MessageLogger's red deleted style, verbatim.
const mlDeletedRule = `.slick-ml-deleted, .slick-ml-deleted * { color: #e01e5a !important; }`

var (
	mlRed  = color.NRGBA{R: 0xe0, G: 0x1e, B: 0x5a, A: 0xff}
	words  = []string{"plainword", "boldword", "italicword", "strikeword", "linkword", "codeword", "@mentionword", "@groupword", "@here", "listword", "listtwo", "quoteword", "preword", "(edited)", "1.", "2."}
	native = []string{"linkword", "codeword", "@mentionword", "@groupword", "@here", "(edited)"}
)

func testCSSMessageLoggerRedReachesEveryPart(t *testing.T) {
	// Slick MessageLogger's deleted style, verbatim (src/plugins/MessageLogger/index.ts)
	slackc.SetStyle("test:ml", mlDeletedRule)
	defer slackc.RemoveStyle("test:ml")
	runs, _ := cssRuns(t, "slick-ml-deleted", Options{Edited: true})
	for _, w := range words {
		r, ok := runs[w]
		if !ok {
			t.Errorf("%q not laid out; runs %v", w, runs)
			continue
		}
		if r.Color != mlRed {
			t.Errorf("%q painted %v, want MessageLogger's #e01e5a", w, r.Color)
		}
	}
	// the same body on a row that isn't deleted keeps Slack's colors
	plain, _ := cssRuns(t, "", Options{Edited: true})
	for _, w := range words {
		if plain[w].Color == mlRed {
			t.Errorf("%q red on a row without .slick-ml-deleted", w)
		}
	}
}

// An inherited color (a rule on the row only, no "*") reaches the text
// that inherits in Slack (plain, bold, italic, lists, quotes), but not
// the parts with a color of their own in Slack's stylesheet (links,
// mentions, inline code, the edited label).
func testCSSInheritedColorStopsAtNativeColors(t *testing.T) {
	slackc.SetStyle("test:inh", `.x-row-tint { color: #00ff00 }`)
	defer slackc.RemoveStyle("test:inh")
	base, _ := cssRuns(t, "", Options{Edited: true})
	runs, _ := cssRuns(t, "x-row-tint", Options{Edited: true})
	green := color.NRGBA{G: 0xff, A: 0xff}
	isNative := map[string]bool{}
	for _, w := range native {
		isNative[w] = true
	}
	for _, w := range words {
		got := runs[w].Color
		switch {
		case isNative[w] && got != base[w].Color:
			t.Errorf("%q: inherited color reached a part with its own color: %v, want %v", w, got, base[w].Color)
		case !isNative[w] && got != green:
			t.Errorf("%q: %v, want the row's inherited #00ff00", w, got)
		}
	}
	// a direct rule specific enough beats Slack's own .c-link color
	slackc.SetStyle("test:inh", `.x-row-tint .c-link { color: #0000ff } .c-mrkdwn__code { color: #ff00ff } * { color: #00ffff }`)
	runs, _ = cssRuns(t, "x-row-tint", Options{})
	if c := runs["linkword"].Color; c != (color.NRGBA{B: 0xff, A: 0xff}) {
		t.Errorf("link: %v, want the more specific rule's blue", c)
	}
	if c := runs["codeword"].Color; c != (color.NRGBA{R: 0xff, B: 0xff, A: 0xff}) {
		t.Errorf("code: %v, want the same-specificity later rule's magenta", c)
	}
	// a user group is a.c-link in Slack (UserGroup's Link), so the
	// specific .c-link rule reaches it, but * (0,0,0) mustn't beat Slack's
	// own .c-mrkdwn__user_group--link
	if c := runs["@groupword"].Color; c != (color.NRGBA{B: 0xff, A: 0xff}) {
		t.Errorf("usergroup: %v, want the .c-link rule's blue (never *'s cyan)", c)
	}
	if c := runs["plainword"].Color; c != (color.NRGBA{G: 0xff, B: 0xff, A: 0xff}) {
		t.Errorf("plain: %v, want * (it matches the section directly)", c)
	}
}

func testCSSOpacityDecorationAndFonts(t *testing.T) {
	slackc.SetStyle("test:fx", `
		.x-row-fx * { opacity: 0.5 }
		.x-row-fx { text-decoration: line-through }
		.x-row-fx .p-rich_text_section { font-style: italic; font-weight: 700 }
		.x-row-fx b { font-weight: 400 }
		.x-row-fx .c-mrkdwn__code { background-color: #ffff00 }
		.x-row-fx i { background-color: rgb(0, 0, 255) }`)
	defer slackc.RemoveStyle("test:fx")
	runs, v := cssRuns(t, "x-row-fx", Options{})
	for _, w := range []string{"plainword", "listword", "quoteword", "linkword"} {
		if runs[w].Deco&css.DecoLineThrough == 0 {
			t.Errorf("%q: the row's line-through didn't propagate to it", w)
		}
	}
	if r := runs["plainword"]; !r.Bold {
		t.Errorf("plainword: section's font-weight 700 not applied")
	}
	if r := runs["boldword"]; r.Bold {
		t.Errorf("boldword: b's font-weight 400 not applied")
	}
	// opacity: the list item (ol > li) is two elements below the row, each 0.5
	if a := runs["listword"].Color.A; a < 50 || a > 80 {
		t.Errorf("listword alpha %d, want ~64 (0.5 per element)", a)
	}
	var code, ital bool
	for i := range v.d.boxes {
		b := &v.d.boxes[i]
		if b.part != 0 && v.boxFill(b).R == 0xff && v.boxFill(b).G == 0xff && v.boxFill(b).B == 0 {
			code = true
		}
	}
	v.partBackgrounds(func(_ image.Rectangle, c color.NRGBA) {
		if c.B == 0xff && c.R == 0 {
			ital = true
		}
	}, 0)
	if !code {
		t.Error("inline code's CSS background didn't replace its box fill")
	}
	if !ital {
		t.Error("the italic run's CSS background wasn't painted")
	}
}

// The paths richview draws outside the static recording take CSS too: an
// animated emoji (drawn every frame) gets its part's opacity, and inline
// code in its own font gets MessageLogger's red.
func testCSSAnimatedEmojiAndCodeRuns(t *testing.T) {
	slackc.SetStyle("test:live", mlDeletedRule+` .slick-ml-deleted .c-emoji { opacity: 0.5 }`)
	defer slackc.RemoveStyle("test:live")
	imgs := animImages{newFakeImages()}
	imgs.ready = true
	st := NewStyle(sharedShaper(), imgs, LightPalette())
	d := doc(para(txt("party "), rt.Span{Kind: rt.Emoji, ID: "party", URL: "https://e.test/party.gif"},
		txt(" "), rt.Span{Kind: rt.Text, Text: "codeword", Style: rt.Code}))
	v := New(d, Options{})
	ops := new(op.Ops)
	for i := 0; i < 2; i++ {
		ops.Reset()
		gtx := testGtx(ops, 400)
		row := rowDef.EnterClass(gtx, 0, 0, "slick-ml-deleted")
		v.Layout(gtx, st, &recHandler{})
		row.Leave()
	}
	if len(v.live) != 1 {
		t.Fatalf("live frags %v", v.live)
	}
	if ps := v.css.get(v.d.frags[v.live[0]].part); ps == nil || ps.alpha != 0.5 {
		t.Errorf("the animated emoji's part: %+v, want opacity 0.5", ps)
	}
	found := false
	v.Runs(func(r Run) {
		if r.Text == "codeword" {
			found = true
			if r.Color != mlRed {
				t.Errorf("inline code in its mono face: %v, want #e01e5a", r.Color)
			}
		}
	})
	if !found {
		t.Fatal("no code run")
	}
}

// The emoji tooltip is Slack's .c-tooltip__tip, a portal under <body>:
// a row's ".slick-ml-deleted *" doesn't reach it, a tooltip rule does.
func TestCSSEmojiTooltip(t *testing.T) {
	p := LightPalette()
	tip := func(rowClass string) (color.NRGBA, color.NRGBA, float32) {
		gtx := testGtx(new(op.Ops), 400)
		row := rowDef.EnterClass(gtx, 0, 0, rowClass)
		defer row.Leave()
		return tooltipStyle(&p)
	}
	slackc.SetStyle("test:tip", mlDeletedRule)
	if bg, fg, _ := tip("slick-ml-deleted"); bg != p.TooltipBg || fg != p.TooltipText {
		t.Errorf("a row's rule reached the tooltip: bg %v fg %v", bg, fg)
	}
	slackc.SetStyle("test:tip", `.c-tooltip__tip { background-color: #00ff00 !important; color: #0000ff; opacity: 0.8 }`)
	defer slackc.RemoveStyle("test:tip")
	bg, fg, o := tip("")
	if bg != (color.NRGBA{G: 0xff, A: 0xff}) || fg != (color.NRGBA{B: 0xff, A: 0xff}) || o != 0.8 {
		t.Errorf("tooltip rule: bg %v fg %v opacity %v", bg, fg, o)
	}
}

// slackMessageMarkup is the element Slack's message renderers draw for
// each part of a message body, read from the public CDN (build
// 32bb3cc8205b, no cookie), and from the live DOM capture where the code
// branches on an experiment (docs/PLUGINS-props-live.md). Static
// attributes only: data-member-id, data-stringify-text and the like carry
// the element's own values.
var slackMessageMarkup = []struct {
	part    string
	def     *slackc.ClassDef
	tag     string
	classes string
	attrs   []string
}{
	// 2xBI RichTextSection
	{"section", richSectionClass, "div", "p-rich_text_section", nil},
	{"block", richBlockClass, "div", "p-rich_text_block", nil},
	// 2xBI RichTextList: classnames("p-rich_text_list", {…}, "p-rich_text_list--nested")
	{"bullet list", listBulletClass, "ul", "p-rich_text_list p-rich_text_list__bullet p-rich_text_list--nested", []string{"data-stringify-type", "unordered-list", "data-list-tree", "true"}},
	{"ordered list", listOrderedClass, "ol", "p-rich_text_list p-rich_text_list__ordered p-rich_text_list--nested", []string{"data-stringify-type", "ordered-list", "data-list-tree", "true"}},
	// 8jHQ: blockquote type cite
	{"quote", quoteClass, "blockquote", "c-mrkdwn__quote", []string{"type", "cite", "data-stringify-type", "quote"}},
	// 2xBI RichTextPreformatted
	{"code block", preClass, "pre", "c-mrkdwn__pre", []string{"data-copy-code-block", "true", "data-stringify-type", "pre"}},
	// UqHX WithFormattingStyles
	{"bold", boldClass, "b", "", []string{"data-stringify-type", "bold"}},
	{"italic", italicClass, "i", "", []string{"data-stringify-type", "italic"}},
	{"strike", strikeClass, "s", "", []string{"data-stringify-type", "strike"}},
	{"underline", underlineClass, "u", "", []string{"data-stringify-type", "underline"}},
	{"inline code", codeClass, "code", "c-mrkdwn__code", []string{"data-stringify-type", "code"}},
	{"highlight word", highlightClass, "span", "c-mrkdwn__highlight", nil},
	{"find in thread", findHighlightClass, "span", "c-mrkdwn__highlight--find-in-thread", nil},
	// kQRT DraggableMrkdwnLink around XOOl's a.c-link
	{"link wrapper", draggableLinkClass, "span", "c-mrkdwn__draggable-link", nil},
	{"link", linkClass, "a", "c-link", []string{"data-stringify-link", "true", "target", "_blank", "rel", "noopener noreferrer"}},
	// ld4x MemberSlug: c-member_slug, c-member_slug--{clientTheme}, --link, --mention
	{"user", memberClass, "a", "c-link c-member_slug c-member_slug--light c-member_slug--link", []string{"data-stringify-type", "mention"}},
	{"user (you)", memberSelfClass, "a", "c-link c-member_slug c-member_slug--light c-member_slug--link c-member_slug--mention", []string{"data-stringify-type", "mention"}},
	{"user, dark", memberDarkClass, "a", "c-link c-member_slug c-member_slug--dark c-member_slug--link", []string{"data-stringify-type", "mention"}},
	{"user (you), dark", memberDSelfClass, "a", "c-link c-member_slug c-member_slug--dark c-member_slug--link c-member_slug--mention", []string{"data-stringify-type", "mention"}},
	// lH2I BaseMrkdwnChannel (+ InlineChannelEntity's c-inline_channel_entity, which plugins select)
	{"channel", channelClass, "a", "c-link c-mrkdwn__channel c-member_slug internal_channel_link c-member_slug--link c-inline_channel_entity", []string{"data-qa", "channel_link", "data-stringify-type", "channel"}},
	{"channel, not visible", channelOffClass, "span", "c-mrkdwn__channel c-member_slug", nil},
	// fg3x UserGroup
	{"user group", usergroupClass, "a", "c-link c-mrkdwn__user_group c-mrkdwn__user_group--link", []string{"data-stringify-type", "mention"}},
	{"user group (yours)", usergroupSelfClass, "a", "c-link c-mrkdwn__user_group c-mrkdwn__user_group--link c-mrkdwn__user_group--mention", []string{"data-stringify-type", "mention"}},
	// Potv MrkdwnBroadcastCommand
	{"broadcast", broadcastClass, "span", "c-mrkdwn__broadcast c-mrkdwn__broadcast--link c-mrkdwn__broadcast--mention", nil},
	// cnmt DateCommand
	{"date", dateClass, "span", "c-mrkdwn__date", []string{"data-qa", "mrkdwn_date"}},
	{"date with a url", dateLinkClass, "a", "c-link", []string{"data-qa", "mrkdwn_date"}},
	// vbPY Emoji (inline)
	{"emoji", emojiClass, "span", "c-emoji c-emoji__medium c-emoji--inline", []string{"data-qa", "emoji"}},
	// 2xBI EditedLabel / Op5x
	{"edited", editedClass, "span", "c-message__edited_label", nil},
}

func classSet(s string) []string {
	f := strings.Fields(s)
	sort.Strings(f)
	return f
}

// Every element of a message body Clack tags for plugin CSS has Slack's
// tag, classes and static attributes.
func testMessageClassesLikeSlack(t *testing.T) {
	for _, m := range slackMessageMarkup {
		if got := m.def.TagName(); got != m.tag {
			t.Errorf("%s: <%s>, Slack's is <%s>", m.part, got, m.tag)
		}
		if got, want := classSet(m.def.ClassAttr()), classSet(m.classes); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: classes %q, Slack's %q", m.part, m.def.ClassAttr(), m.classes)
		}
		if got := m.def.Attrs(); !reflect.DeepEqual(got, m.attrs) && !(len(got) == 0 && len(m.attrs) == 0) {
			t.Errorf("%s: attributes %q, Slack's %q", m.part, got, m.attrs)
		}
	}
	// the names Clack used before that Slack never had
	for _, m := range slackMessageMarkup {
		for _, c := range strings.Fields(m.def.ClassAttr()) {
			if c == "c-mrkdwn__subteam" || c == "c-mrkdwn__subteam--link" || c == "c-search__highlight" {
				t.Errorf("%s: %s isn't Slack's (no build has it)", m.part, c)
			}
		}
	}
}

// Selectors written against Slack's DOM reach the parts: the formatting
// chain (code > highlight > b > u > i > s > the element, WithFormattingStyles
// UqHX), the link wrapper, and the mention, channel, group and date
// elements by their classes and attributes.
func testMessageSelectorsLikeSlack(t *testing.T) {
	slackc.SetStyle("test:slackdom", `
		.x-row-dom b > i > s > .c-mrkdwn__draggable-link > a.c-link[data-stringify-link] { color: #0000ff !important }
		.x-row-dom code.c-mrkdwn__code > b > u { color: #ff0000 !important }
		.x-row-dom span.c-mrkdwn__highlight > b { color: #ff8800 !important }
		.x-row-dom a.c-link.c-mrkdwn__user_group.c-mrkdwn__user_group--mention[data-stringify-type="mention"] { color: #00ff00 !important }
		.x-row-dom a.c-mrkdwn__channel.c-member_slug.internal_channel_link[data-stringify-type="channel"] { color: #ff00ff !important }
		.x-row-dom span.c-mrkdwn__date[data-qa="mrkdwn_date"] { color: #00ffff !important }
		.x-row-dom .c-mrkdwn__broadcast.c-mrkdwn__broadcast--mention { color: #888800 !important }`)
	defer slackc.RemoveStyle("test:slackdom")
	d := doc(para(
		rt.Span{Kind: rt.Link, Text: "chainword", URL: "https://example.invalid/x", Style: rt.Bold | rt.Italic | rt.Strike}, txt(" "),
		rt.Span{Kind: rt.Text, Text: "codebold", Style: rt.Code | rt.Bold | rt.Underline}, txt(" "),
		rt.Span{Kind: rt.Text, Text: "hlbold", Style: rt.Highlight | rt.Bold}, txt(" "),
		rt.Span{Kind: rt.Usergroup, Text: "@mygroup", ID: "S0FAKE1", Self: true}, txt(" "),
		rt.Span{Kind: rt.Channel, Text: "#chanword", ID: "C0FAKE1"}, txt(" "),
		rt.Span{Kind: rt.Date, Text: "dateword"}, txt(" "),
		rt.Span{Kind: rt.Broadcast, Text: "@here", ID: "here", Self: true}))
	st := newTestStyle()
	v := New(d, Options{})
	ops := new(op.Ops)
	frame := func() {
		ops.Reset()
		gtx := testGtx(ops, 900)
		row := rowDef.EnterClass(gtx, 0, 0, "x-row-dom")
		v.Layout(gtx, st, nil)
		row.Leave()
	}
	frame()
	frame()
	runs := map[string]Run{}
	v.Runs(func(r Run) { runs[r.Text] = r })
	rgb := func(c uint32) color.NRGBA {
		return color.NRGBA{R: uint8(c >> 16), G: uint8(c >> 8), B: uint8(c), A: 0xff}
	}
	for w, want := range map[string]color.NRGBA{
		"chainword": rgb(0x0000ff), "codebold": rgb(0xff0000), "hlbold": rgb(0xff8800),
		"@mygroup": rgb(0x00ff00), "#chanword": rgb(0xff00ff), "dateword": rgb(0x00ffff), "@here": rgb(0x888800),
	} {
		r, ok := runs[w]
		if !ok {
			t.Errorf("%q: not drawn (runs %v)", w, keys(runs))
			continue
		}
		if r.Color != want {
			t.Errorf("%q: %v, want %v (the selector written for Slack's DOM didn't match)", w, r.Color, want)
		}
	}
}

func keys(m map[string]Run) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// Two Styles (the light and dark shapers' each) never share a generation:
// a View laid out with one and then drawn with the other re-lays out, so
// dark mode doesn't keep light-mode text colours.
func TestStyleGenerationsAreDistinct(t *testing.T) {
	light := NewStyle(sharedShaper(), noImages{}, LightPalette())
	dark := NewStyle(sharedShaper(), noImages{}, LightPalette())
	dark.SetPalette(DarkPalette())
	light.SetPalette(LightPalette())
	if light.gen == dark.gen {
		t.Fatalf("light and dark styles share generation %d", light.gen)
	}
	v := layoutAt(light, doc(para(txt("synthetic body"))), Options{}, 400)
	if v.laidGen != light.gen {
		t.Fatalf("laidGen %d, want %d", v.laidGen, light.gen)
	}
	if dark.gen == v.laidGen {
		t.Error("a View laid out in light mode would not re-lay out in dark mode")
	}
}
