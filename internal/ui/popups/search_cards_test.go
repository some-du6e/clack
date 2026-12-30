package popups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// A search card draws its result's attachments without
// MessageKitAttachments' 20 (SearchResult's renderAttachments, boot-shared
// IT2K, draws each one itself): the card's views carry NoAttachmentLimit
// (review of expand-more: B3 gave search cards the message's limit).
func testSearchCardsDrawEveryAttachment(t *testing.T) {
	e := srNewEnv(t, false)
	const word, ts = "zqattlimit", "1762516300.000100"
	ch := e.fs.ChannelIDs()[0]
	var atts []any
	for i := 1; i <= 22; i++ {
		atts = append(atts, map[string]any{"id": i, "text": fmt.Sprintf("%s att-%02d", word, i)})
	}
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "search.modules.messages" || !strings.Contains(f.Get("query"), word) {
			return nil, false
		}
		m := map[string]any{"ts": ts, "user": fakeslack.SelfID, "iid": "I" + ts, "text": word + " the weekly digest",
			"blocks": []any{sbRichText(sbSection(word + " the weekly digest"))}, "attachments": atts}
		return map[string]any{"ok": true, "items": []any{map[string]any{"channel": map[string]any{"id": ch, "name": "general", "is_channel": true},
			"messages": []any{m}}}, "pagination": map[string]any{"total_count": 1, "page": 1, "page_count": 1}}, true
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
	v, d := srView(t, e, word, false)
	d.until(t, "the card", func() bool { return len(v.cards) == 1 })
	scBuild(v, 0)
	if !scHasRich(v.cards[0]) || !scNoAttachmentLimit(v.cards[0]) {
		t.Errorf("the card's views: rich %v, no attachment limit %v", scHasRich(v.cards[0]), scNoAttachmentLimit(v.cards[0]))
	}
}

// sbMessage is sm as a search answer's message (its document as the
// channel builds it).
func sbMessage(e *srEnv, sm slack.Message) core.Message {
	sm.Type = "message"
	if sm.TS == "" {
		sm.TS = "1762448500.000100"
	}
	return core.Message{Channel: e.fs.ChannelIDs()[0], TS: sm.TS, User: sm.User, Text: sm.Text, Doc: richtext.FromMessage(e.h.a.S, &sm)}
}

// sbText joins segs' text and lists their mention slugs.
func sbText(segs []srSeg) (string, []string) {
	var b strings.Builder
	var mentions []string
	for _, sg := range segs {
		b.WriteString(sg.Text)
		if scSegMention(sg) {
			mentions = append(mentions, sg.Text)
		}
	}
	return b.String(), mentions
}

func sbBlocks(bs ...any) json.RawMessage {
	raw, _ := json.Marshal(bs)
	return raw
}

func sbRichText(els ...any) map[string]any {
	return map[string]any{"type": "rich_text", "elements": els}
}

func sbSection(text string) map[string]any {
	return map[string]any{"type": "rich_text_section", "elements": []any{map[string]any{"type": "text", "text": text}}}
}

// What a message's text line (the quick message rows, Search in channel,
// the original-density card) and the dialogs' message preview (Forward,
// Share file, Delete, Unsend, Remove from channel: Slack's
// ShareDialogPreview draws the message as its unfurl, its files and
// attachments under the text) say for messages whose text isn't in plain
// rich text blocks: a caption-less upload, an attachment-only bot post, a
// Block Kit section with fields and a quote, a block Clack can't draw.
// Each says what the old plain text path said (richtext.PlainText: a
// file's title, an attachment's pretext, title and text), with mentions as
// mention slugs and never a raw <@U…> or <https://…|…> token.
func testSearchBodyTextFallbacks(t *testing.T) {
	e := srNewEnv(t, false)
	self := fakeslack.SelfID
	file := slack.File{ID: "F0SB000001", Name: "q3.pdf", Title: "Q3 report", Mimetype: "application/pdf", Filetype: "pdf",
		Permalink: "https://fake.slack.com/files/" + self + "/F0SB000001/q3.pdf"}
	section := map[string]any{"type": "section",
		"text": map[string]any{"type": "mrkdwn", "text": "> quoted line\nplain line"},
		"fields": []any{map[string]any{"type": "mrkdwn", "text": "*Owner:* <@" + self + ">"},
			map[string]any{"type": "plain_text", "text": "Status: done"}}}
	cases := []struct {
		name                   string
		sm                     slack.Message
		row, dialog            []string // what each must say
		rowNot, dialogNot      []string // what each mustn't
		rowMention, dlgMention bool     // a mention slug
	}{
		{name: "a caption-less upload", sm: slack.Message{User: self, Files: []slack.File{file}},
			row: []string{"Q3 report"}, dialog: []string{"Q3 report"}},
		{name: "an attachment-only bot post", sm: slack.Message{BotID: "B0SB000001", Username: "deploybot",
			Attachments: []slack.Attachment{{ID: 1, Pretext: "Deploy finished", Title: "build 42", Text: "ready for <@" + self + ">", Fallback: "build 42"}}},
			row: []string{"Deploy finished", "build 42", "ready for"}, dialog: []string{"Deploy finished", "build 42", "ready for"},
			rowMention: true, dlgMention: true},
		{name: "a section's quote and fields", sm: slack.Message{User: self, Text: "fallback text <@" + self + ">", Blocks: sbBlocks(section)},
			row: []string{"> quoted line", "plain line", "Owner:", "Status: done"}, dialog: []string{"> quoted line", "plain line", "Owner:", "Status: done"},
			rowNot: []string{"fallback text"}, dialogNot: []string{"fallback text"}, rowMention: true, dlgMention: true},
		{name: "a block Clack can't draw", sm: slack.Message{User: self, Text: "see <@" + self + "> and <https://example.com/page|the page>",
			Blocks: sbBlocks(map[string]any{"type": "mystery_widget_sb"})},
			row: []string{"see ", "the page"}, rowNot: []string{"fully displayed"}, rowMention: true},
		{name: "text and a file", sm: slack.Message{User: self, Text: "see the numbers", Files: []slack.File{file}},
			row: []string{"see the numbers"}, rowNot: []string{"Q3 report"}, dialog: []string{"see the numbers", "Q3 report"}},
	}
	for _, c := range cases {
		m := sbMessage(e, c.sm)
		row, rowM := sbText(scRowSegs(e.h, &m))
		dlg, dlgM := sbText(scPreviewSegs(e.h, &m))
		for _, s := range []string{row, dlg} {
			if strings.Contains(s, "<@") || strings.Contains(s, "<http") || strings.Contains(s, "<#") {
				t.Errorf("%s: a raw token in %q", c.name, s)
			}
		}
		for _, w := range c.row {
			if !strings.Contains(row, w) {
				t.Errorf("%s: the row says %q, without %q", c.name, row, w)
			}
		}
		for _, w := range c.rowNot {
			if strings.Contains(row, w) {
				t.Errorf("%s: the row says %q, with %q", c.name, row, w)
			}
		}
		for _, w := range c.dialog {
			if !strings.Contains(dlg, w) {
				t.Errorf("%s: the dialog preview says %q, without %q", c.name, dlg, w)
			}
		}
		for _, w := range c.dialogNot {
			if strings.Contains(dlg, w) {
				t.Errorf("%s: the dialog preview says %q, with %q", c.name, dlg, w)
			}
		}
		if c.rowMention && (len(rowM) == 0 || !strings.HasPrefix(rowM[0], "@")) {
			t.Errorf("%s: the row's mentions %q in %q", c.name, rowM, row)
		}
		if c.dlgMention && (len(dlgM) == 0 || !strings.HasPrefix(dlgM[0], "@")) {
			t.Errorf("%s: the dialog preview's mentions %q in %q", c.name, dlgM, dlg)
		}
	}
}

// The dialogs' preview keeps the message's lines as the plain text path
// writes them: list items with their bullets, quotes with "> ", and no
// blank line for a block that says nothing (a divider).
func testSearchPreviewKeepsListsAndQuotes(t *testing.T) {
	e := srNewEnv(t, false)
	list := map[string]any{"type": "rich_text_list", "style": "bullet", "elements": []any{sbSection("one"), sbSection("two")}}
	quote := map[string]any{"type": "rich_text_quote", "elements": []any{map[string]any{"type": "text", "text": "quoted"}}}
	m := sbMessage(e, slack.Message{User: fakeslack.SelfID, Text: "intro one two quoted",
		Blocks: sbBlocks(sbRichText(sbSection("intro")), map[string]any{"type": "divider"}, sbRichText(list, quote))})
	if got, _ := sbText(scPreviewSegs(e.h, &m)); got != "intro\n• one\n• two\n> quoted" {
		t.Errorf("the preview says %q, want %q", got, "intro\n• one\n• two\n> quoted")
	}
}

// Attachments without ids are keyed by their index among the message's
// attachments as the answer lists them (core.searchMatches): an agent
// channel unfurl, which isn't an attachment block, still counts, so the
// card shows the attachment the server marked, not the one after it.
func testSearchCardAttachmentKeysByIndex(t *testing.T) {
	e := srNewEnv(t, false)
	m := sbMessage(e, slack.Message{User: fakeslack.SelfID, Text: "the cards", Attachments: []slack.Attachment{
		{AgentChannelUnfurl: &slack.AgentChannelUnfurl{ChannelID: "C0SBAGENT1", ChannelName: "agent-place"}, Fallback: "agent-place"},
		{Title: "Alpha card", Text: "the zephyr inside", Fallback: "Alpha card"},
		{Title: "Beta card", Text: "nothing here", Fallback: "Beta card"}}})
	sm := &core.SearchMatches{Attachments: map[string]bool{core.AttachmentKey("", 1): true}} // the second one in the answer
	_, extra, _ := srRichDocs(m.Doc, sm, true)
	if got := richtext.PlainText(richtext.Doc{Blocks: extra}); !strings.Contains(got, "Alpha card") || strings.Contains(got, "Beta card") {
		t.Errorf("the card shows %q, want the Alpha card only", got)
	}
}

// The card highlights the query's words as the results page did before
// it drew rich text (srHighlight, Slack's "annoying" for "ann"): a word
// a term starts, a wildcard term's stem.
func testSearchCardHighlightsPrefixes(t *testing.T) {
	e := srNewEnv(t, false)
	const word, ts = "zqprefixhl", "1762516200.000100"
	ch := e.fs.ChannelIDs()[0]
	text := word + " the announcement about deployment day"
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "search.modules.messages" || !strings.Contains(f.Get("query"), word) {
			return nil, false
		}
		m := map[string]any{"ts": ts, "user": fakeslack.SelfID, "iid": "I" + ts, "text": text,
			"blocks": []any{sbRichText(sbSection(text))}}
		return map[string]any{"ok": true, "items": []any{map[string]any{"channel": map[string]any{"id": ch, "name": "general", "is_channel": true},
			"messages": []any{m}}}, "pagination": map[string]any{"total_count": 1, "page": 1, "page_count": 1}}, true
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
	v, d := srView(t, e, word+" ann deplo*", false)
	d.until(t, "the card", func() bool { return len(v.cards) == 1 })
	scBuild(v, 0)
	doc := scBodyDoc(v.cards[0])
	for _, w := range []string{word, "announcement", "deployment"} {
		if !scHasStyle(doc, w, richtext.Highlight) {
			t.Errorf("%q isn't highlighted in %q", w, scText(v.cards[0]))
		}
	}
	for _, w := range []string{"about", "day"} {
		if scHasStyle(doc, w, richtext.Highlight) {
			t.Errorf("%q is highlighted in %q", w, scText(v.cards[0]))
		}
	}
}

// The title shows the typed query, less the modifiers the page dropped
// since: a pill's menu clearing a typed one ("Anywhere"), "Search without
// filters". A filter a pill adds stays out of it (Slack keeps those in the
// query filter).
func testSearchTitleFollowsDroppedModifiers(t *testing.T) {
	e := srNewEnv(t, false)
	ch := e.fs.ChannelIDs()[0]
	chName := e.h.a.ConvRef(ch).Name
	w := fakeslack.SearchWord
	v, d := srView(t, e, w+" in:<#"+ch+"> has:link", false)
	step := func(what, want string, q srQuery) {
		t.Helper()
		if what != "" {
			v.setQuery(q)
			d.until(t, what, func() bool { return v.started && !v.loading })
		}
		if x := d.scan(); !srHas(x, want) {
			t.Errorf("%s: the title isn't %q: %q", firstNonEmptyStr(what, "typed"), want, x)
		}
	}
	step("", w+" in:#"+chName+" has:link", srQuery{})
	step("Anywhere", w+" has:link", v.q.Set("in", ""))
	step("a pill's filter", w+" has:link", v.q.Toggle("is", "thread"))
	step("Search without filters", w, srWithoutFilters(v.q))
}

// A canvas result's title as Slack's canvas titles draw it (srCanvasTitle,
// srTitleSpans: renderQuipTitle over title_blocks): an emoji the emoji
// map learned after the results came in is drawn as its image, never its
// ":name:". A hidden emoji (Unicode 17 with emoji_v17 off) stays its
// characters even when a custom emoji has its name. Fake Slack only.

// srTitleWidget draws a result title's spans as the Files tab does.
type srTitleWidget struct {
	h  *tzHost
	sp []richtext.Span
}

func (w srTitleWidget) Layout(gtx layout.Context) layout.Dimensions {
	return srTitleSpans(gtx, w.h, w.h.th, w.sp, 15, 22, font.Bold, rgb(0x1d1c1d), 700)
}

func testSearchCanvasTitleEmojiLate(t *testing.T) {
	e := srNewEnv(t, false)
	var mu sync.Mutex
	var asked []string
	e.h.im = imgcache.New(func(_ context.Context, u string) ([]byte, error) {
		mu.Lock()
		asked = append(asked, u)
		mu.Unlock()
		return nil, errors.New("no network in tests")
	}, "", nil)
	wasAsked := func(u string) bool { mu.Lock(); defer mu.Unlock(); return slices.Contains(asked, u) }

	const name, hidden = "late-search-fixture", "late-hidden-fixture"
	blocks, _ := json.Marshal([]any{map[string]any{"type": "rich_text", "elements": []any{map[string]any{"type": "rich_text_section",
		"elements": []any{map[string]any{"type": "text", "text": "Search plan "}, map[string]any{"type": "emoji", "name": name}}}}}})
	f := core.File{ID: "F0SRCHEMJ1", IsCanvas: true, Title: "Search plan :" + name + ":", TitleBlocks: blocks}
	sp := srCanvasTitle(e.h, f)
	if !slices.ContainsFunc(sp, func(s richtext.Span) bool { return s.Kind == richtext.Emoji && s.ID == name && s.URL == "" }) {
		t.Fatalf("precondition: the title's spans %+v lack the unknown %s emoji", sp, name)
	}
	// a hidden emoji: its characters, no image by design (richEmoji)
	char := string(rune(0x1FAE8))
	sp = append(sp, richtext.Span{Kind: richtext.Text, Text: " "}, richtext.Span{Kind: richtext.Emoji, ID: hidden, Text: char})

	d := &srDrv{size: image.Pt(800, 40), w: srTitleWidget{h: e.h, sp: sp}}
	if x := strings.Join(d.scan(), "\x00"); !strings.Contains(x, ":"+name+":") {
		t.Fatalf("precondition: before the map has it the emoji reads as its name, drew %q", x)
	}
	url := e.fs.URL + "img/64x64/" + fakeslack.TeamID + "/" + name + "/00000000000000f2.png"
	hiddenURL := e.fs.URL + "img/64x64/" + fakeslack.TeamID + "/" + hidden + "/00000000000000f3.png"
	e.h.a.S.CustomEmoji.Put(name, url)
	e.h.a.S.CustomEmoji.Put(hidden, hiddenURL)
	d.until(t, "the title's emoji asked for as an image", func() bool { return wasAsked(url) })
	x := strings.Join(d.scan(), "\x00")
	if strings.Contains(x, ":"+name+":") {
		t.Errorf("the emoji still reads as its name: %q", x)
	}
	if !strings.Contains(x, "Search plan") || !strings.Contains(x, char) {
		t.Errorf("the title's text or the hidden emoji's characters aren't drawn: %q", x)
	}
	if wasAsked(hiddenURL) {
		t.Errorf("the hidden emoji was drawn as the custom emoji of its name")
	}
}

// Clicks on a result card's text, through a real router: SearchResult's
// onClick on the card (boot-shared vVRo, CDN build 35b42de8b870) opens the
// message for a click anywhere on it, its text included, unless the click
// is on a mention, a button or a link (those act as themselves), a drag
// past 4 px (a text selection: onMouseMove's dragStart) or a Shift+click.
// The body is a rich text view drawn over the card's click target, so the
// view takes those presses; and the pointer over the text keeps the card
// hovered (its background and the hover bar). A synthetic search answer.
func testSearchCardTextClickOpensMessage(t *testing.T) {
	e := srNewEnv(t, false)
	const word, ch, ts, other = "zqcardtextclick", "C0FAKE00002", "1762516100.000100", "C0FAKE00003"
	text := "a synthetic " + word + " body that goes on, see <#" + other + "|other-place> please"
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "search.modules.messages" || !strings.Contains(f.Get("query"), word) {
			return nil, false
		}
		m := map[string]any{"ts": ts, "user": e.fs.UserIDs()[1], "iid": "I" + ts, "text": text,
			"permalink": "https://fake.slack.com/archives/" + ch + "/p" + strings.ReplaceAll(ts, ".", ""),
			"extracts":  []map[string]any{{"text": text, "truncated_head": false, "truncated_tail": false}}}
		return map[string]any{"ok": true, "query": f.Get("query"), "module": "messages", "filters": map[string]any{},
			"items": []any{map[string]any{"iid": "I" + ts, "team": fakeslack.TeamID,
				"channel":  map[string]any{"id": ch, "name": "synthetic-search", "is_channel": true, "teams": []string{fakeslack.TeamID}},
				"messages": []any{m}}},
			"pagination":         map[string]any{"total_count": 1, "page": 1, "per_page": 20, "page_count": 1, "first": 1, "last": 1},
			"filter_suggestions": map[string]any{"in": []any{}, "from": []any{}}}, true
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
	h := &openerHost{tzHost: e.h}
	if !srExplore(h) {
		t.Fatal("no density card")
	}
	v := NewSearchView(h, word)
	v.SetOrigin(image.Pt(0, 0))
	d := &srDrv{size: image.Pt(1280, 800), w: v}
	d.until(t, "the results", func() bool { return v.started && !v.loading && len(v.cards) == 1 })
	d.frame()
	d.frame()
	body := v.cards[0].rich.body
	if body == nil {
		t.Fatal("the card has no rich body")
	}
	full, _, ok := d.r.Source().AreaBounds(body)
	if !ok || full.Empty() {
		t.Fatalf("the body has no input area (%v, %v)", full, ok)
	}
	// a point on the body's plain text and one on the channel link (the
	// view's own coordinates), in the window
	var onText, onLink f32.Point
	for y := 1; y < full.Dy() && (onText == (f32.Point{}) || onLink == (f32.Point{})); y += 2 {
		for x := 1; x < full.Dx(); x++ {
			p := f32.Pt(float32(x)+.5, float32(y)+.5)
			switch hit := body.HitAt(p); {
			case hit.Kind == richview.HitNone && hit.Text && onText == (f32.Point{}) && x > 20:
				onText = p
			case hit.Kind == richview.HitChannel && onLink == (f32.Point{}):
				onLink = p
			}
		}
	}
	if onText == (f32.Point{}) || onLink == (f32.Point{}) {
		t.Fatalf("no plain text (%v) or channel link (%v) point in the body", onText, onLink)
	}
	win := func(p f32.Point) f32.Point { return p.Add(layout.FPt(full.Min)) }
	clock := 10 * time.Second
	gesture := func(at f32.Point, mods key.Modifiers, drag f32.Point) {
		clock += 2 * time.Second
		evs := []event.Event{
			pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: at, Time: clock},
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at, Modifiers: mods, Time: clock + 10*time.Millisecond}}
		end := at
		if drag != (f32.Point{}) {
			end = at.Add(drag)
			evs = append(evs, pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at.Add(drag.Mul(.5)), Time: clock + 30*time.Millisecond},
				pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: end, Time: clock + 50*time.Millisecond})
		}
		evs = append(evs, pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: end, Modifiers: mods, Time: clock + 70*time.Millisecond})
		d.r.Queue(evs...)
		for range 3 {
			d.frame()
		}
	}
	opens := func() []string {
		h.mu.Lock()
		defer h.mu.Unlock()
		return slices.Clone(h.opens)
	}
	navs := func() []string {
		e.h.mu.Lock()
		defer e.h.mu.Unlock()
		return slices.Clone(e.h.navs)
	}

	// the pointer resting on the text: the card stays hovered
	d.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: win(onText), Time: clock})
	d.frame()
	d.frame()
	if !scCardHovered(v, 0) {
		t.Error("the pointer over the card's text dropped its hover (background and hover bar)")
	}
	// a click on the text opens the message
	gesture(win(onText), 0, f32.Point{})
	if got := opens(); len(got) != 1 || !strings.HasPrefix(got[0], ch+" "+ts+" ") {
		t.Fatalf("a click on the card's text opened %q, want the message %s %s", got, ch, ts)
	}
	// the channel link is a link: its channel opens, the message doesn't
	gesture(win(onLink), 0, f32.Point{})
	if got := opens(); len(got) != 1 {
		t.Errorf("a click on the channel link also opened the message: %q", got)
	}
	if got := navs(); !slices.Contains(got, "c/"+other) {
		t.Errorf("a click on the channel link navigated %q, want c/%s", got, other)
	}
	// a drag across the text selects it and opens nothing
	gesture(win(onText), 0, f32.Pt(60, 0))
	if got := opens(); len(got) != 1 {
		t.Errorf("a drag across the text opened the message: %q", got)
	}
	if !body.HasSelection() {
		t.Error("a drag across the card's text selected nothing")
	}
	// a Shift+click opens nothing
	gesture(win(onText), key.ModShift, f32.Point{})
	if got := opens(); len(got) != 1 {
		t.Errorf("a Shift+click on the text opened the message: %q", got)
	}
}

// The density card (search_card.go): for everyone, against a dogfood
// user's "original" density, over fakeslack with a hooked
// search.modules.messages answer.

const (
	scThreadTS = "1762444000.000100"
	scMyReply  = "1762444900.000100"
)

// scHook answers the results page's search with seven crafted results
// (in this order): a long rich text body, five blocks with the match in
// the fourth, reactions, a thread the viewer replied in, attachments
// with a file (no match in either), a mention with an X unfurl without a
// match (Karim's 2026-11-22 report), and an attachment holding the match
// (the answer's highlight markers). conversations.replies of the thread
// has the viewer's reply.
func scHook(e *srEnv) *atomic.Int32 {
	var replies atomic.Int32
	ch := e.fs.ChannelIDs()[0]
	rt := func(s string) map[string]any {
		return map[string]any{"type": "rich_text", "elements": []any{map[string]any{"type": "rich_text_section",
			"elements": []any{map[string]any{"type": "text", "text": s}}}}}
	}
	var rows []string
	for i := 1; i <= 40; i++ {
		rows = append(rows, fmt.Sprintf("row%02d", i))
	}
	long := strings.Join(rows, "\n")
	msgs := []map[string]any{
		{"ts": "1762440000.000100", "user": fakeslack.SelfID, "text": long, "blocks": []any{rt(long)}},
		{"ts": "1762441000.000100", "user": fakeslack.SelfID, "text": "blockA blockB blockC zephyr blockE",
			"blocks": []any{rt("blockA"), rt("blockB"), rt("blockC"), rt("zephyr blockD"), rt("blockE")}},
		{"ts": "1762442000.000100", "user": fakeslack.SelfID, "text": "reacted zephyr", "reactions": []any{
			map[string]any{"name": "thumbsup::skin-tone-2", "count": 2, "users": []any{fakeslack.SelfID, "U0000000002"}},
			map[string]any{"name": "tada", "count": 3, "users": []any{"U0000000002"}},
			map[string]any{"name": "thumbsup", "count": 1, "users": []any{"U0000000003"}}}},
		{"ts": scThreadTS, "thread_ts": scThreadTS, "user": "U0000000002", "text": "a thread about zephyr",
			"reply_count": 2, "latest_reply": scMyReply, "requestor_replied": true},
		{"ts": "1762445000.000100", "user": fakeslack.SelfID, "text": "links for zephyr", "attachments": []any{
			map[string]any{"id": 1, "title": "Design doc", "title_link": "https://example.com/doc", "service_name": "Example"},
			map[string]any{"id": 2, "title": "Hidden one", "hidden": true}},
			"files": []any{map[string]any{"id": "F0SC000001", "name": "notes.txt", "title": "notes.txt", "mimetype": "text/plain",
				"filetype": "text", "permalink": "https://fake.slack.com/files/" + fakeslack.SelfID + "/F0SC000001/notes.txt"}}},
		{"ts": "1762446000.000100", "user": fakeslack.SelfID, "text": "zephyr from <@U0000000002>", "blocks": []any{
			map[string]any{"type": "rich_text", "elements": []any{map[string]any{"type": "rich_text_section", "elements": []any{
				map[string]any{"type": "text", "text": "zephyr from "}, map[string]any{"type": "user", "user_id": "U0000000002"}}}}}},
			"attachments": []any{map[string]any{"id": 1, "from_url": "https://x.com/pontusab/status/1", "original_url": "https://x.com/pontusab/status/1",
				"service_name": "X (formerly Twitter)", "author_name": "Pontus Abrahamsson (@pontusab) on X",
				"text": "Updated: prompt to get your CI under 1 minute. ⚡", "fallback": "X (formerly Twitter): Pontus Abrahamsson"}}},
		{"ts": "1762447000.000100", "user": fakeslack.SelfID, "text": "see the brief", "attachments": []any{
			map[string]any{"id": 1, "title": "Brief", "text": "the \ue000zephyr\ue001 rollout", "fallback": "Brief"}}},
	}
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		switch method {
		case "search.modules.messages":
			var items []any
			for _, m := range msgs {
				items = append(items, map[string]any{"channel": map[string]any{"id": ch, "name": "general", "is_channel": true},
					"messages": []any{m}})
			}
			return map[string]any{"ok": true, "items": items,
				"pagination": map[string]any{"total_count": len(msgs), "page": 1, "page_count": 1}}, true
		case "conversations.replies":
			if f.Get("ts") != scThreadTS {
				return nil, false
			}
			if f.Get("reason") == "search-engagement-badge-reply-preview" {
				replies.Add(1)
			}
			return map[string]any{"ok": true, "has_more": false, "messages": []any{
				map[string]any{"type": "message", "ts": scThreadTS, "user": "U0000000002", "text": "a thread about zephyr"},
				map[string]any{"type": "message", "ts": "1762444500.000100", "user": "U0000000002", "text": "first", "thread_ts": scThreadTS},
				map[string]any{"type": "message", "ts": scMyReply, "user": fakeslack.SelfID, "text": "my answer, which runs on well past the sixty characters the preview keeps", "thread_ts": scThreadTS}}}, true
		}
		return nil, false
	})
	return &replies
}

func testSearchDensityCard(t *testing.T) {
	e := srNewEnv(t, false)
	scHook(e)
	if !e.h.a.SearchCardExplore() {
		t.Fatal("no density card")
	}
	v, d := srView(t, e, fakeslack.SearchWord, false)
	if len(v.cards) != 7 {
		t.Fatalf("%d cards", len(v.cards))
	}
	d.until(t, "the viewer's reply", func() bool { return v.cards[3].reply.preview != "" })
	x := d.scan()

	// the long body: the rich text clamped to 132px (six 22px lines),
	// faded, "... Show more" under it
	if c := v.cards[0]; !c.dense.on || c.dense.heur || !scClipped(c) || scBodyH(c) > 6*22*2 {
		t.Errorf("long body: on %v heur %v clipped %v height %d", c.dense.on, c.dense.heur, scClipped(c), scBodyH(c))
	}
	if p := scText(v.cards[0]); !strings.Contains(p, "row01") {
		t.Errorf("long body text %q", p)
	}
	if !srHas(x, "... Show more") || srHas(x, "Show less") || srHasPrefix(x, "… Show more") {
		t.Errorf("expand button: %q", x)
	}
	// compactCardBlocks: the three blocks from the match, clipped by the
	// heuristic
	if c := v.cards[1]; !c.dense.heur || !scClipped(c) {
		t.Error("five blocks: not clipped")
	}
	if p := scText(v.cards[1]); strings.Contains(p, "blockA") || strings.Contains(p, "blockC") || !strings.Contains(p, "blockD") || !strings.Contains(p, "blockE") {
		t.Errorf("compacted body %q", p)
	}
	// the match is highlighted as a keyword (c-mrkdwn__highlight)
	if !scHasStyle(scBodyDoc(v.cards[1]), fakeslack.SearchWord, richtext.Highlight) {
		t.Errorf("%q isn't highlighted in %q", fakeslack.SearchWord, scText(v.cards[1]))
	}
	for i := 4; i < len(v.cards); i++ { // below the fold: never laid out
		scBuild(v, i)
	}
	// attachments and files without a match stay out (the pill counts them)
	if c := v.cards[4]; scHasExtra(c) || strings.Contains(scText(c), "Design doc") || strings.Contains(scText(c), "notes.txt") {
		t.Errorf("unmatched attachments drawn: %q", scText(c))
	}
	// the mention is a mention (drawn as in the channel, not "@name"
	// text), and the X unfurl without a match isn't flattened under it
	if c := v.cards[5]; scHasExtra(c) || strings.Contains(scText(c), "Pontus") || strings.Contains(scText(c), "Updated:") {
		t.Errorf("the unfurl was drawn: %q", scText(c))
	}
	if !scHasUser(scBodyDoc(v.cards[5]), "U0000000002") {
		t.Errorf("no user mention in %q", scText(v.cards[5]))
	}
	// an attachment holding the match draws as an attachment
	if c := v.cards[6]; !scHasExtra(c) || !strings.Contains(scText(c), "Brief") {
		t.Errorf("the matched attachment isn't drawn: %q", scText(c))
	}
	if !scAttMatched(&v.msgs[6], "1") {
		t.Error("attachment 1 of the seventh result holds the match")
	}

	// the pills
	kinds := func(i int) []int {
		var out []int
		for _, p := range srPills(v.cards[i], &v.msgs[i]) {
			out = append(out, p.kind)
		}
		return out
	}
	if !slices.Equal(kinds(2), []int{srPillReactions}) || !slices.Equal(kinds(3), []int{srPillReplies}) ||
		!slices.Equal(kinds(4), []int{srPillAttachments}) || len(kinds(0)) != 0 {
		t.Errorf("pills: %v %v %v %v", kinds(0), kinds(2), kinds(3), kinds(4))
	}
	if p := srPills(v.cards[2], &v.msgs[2]); p[0].count != 6 || p[0].icon != "reaction" {
		t.Errorf("reactions pill %+v, want 6 and reaction", p[0])
	}
	if p := srPills(v.cards[3], &v.msgs[3]); p[0].count != 2 || p[0].icon != "comment" {
		t.Errorf("replies pill %+v, want 2 and comment", p[0])
	}
	if v.cards[4].attN != 2 {
		t.Errorf("attachments %d, want 2 (one shown attachment and the file)", v.cards[4].attN)
	}
	// SearchReactionsTooltip's groups: skin tones fold into thumbsup
	gs := srCondense(v.msgs[2].Reactions)
	if len(gs) != 2 || gs[0] != (srReactionGroup{"thumbsup", 3}) || gs[1] != (srReactionGroup{"tada", 3}) {
		t.Errorf("reaction groups %v", gs)
	}
	if mine := srCondense(srOwnReactions(v.msgs[2].Reactions)); len(mine) != 1 || mine[0].name != "thumbsup" {
		t.Errorf("the viewer's reactions %v", mine)
	}
	// the replies tooltip's quote
	if got, want := v.cards[3].reply.preview, "my answer, which runs on well past the sixty characters the…"; got != want {
		t.Errorf("reply preview %q, want %q", got, want)
	}
	if !v.msgs[3].RequestorReplied {
		t.Error("requestor_replied not read")
	}

	// the Attachments card
	v.cards[4].atts.Click()
	d.frame()
	var pop *Popover
	e.h.mu.Lock()
	for _, o := range e.h.shown {
		if p, ok := o.(*Popover); ok {
			pop = p
		}
	}
	e.h.mu.Unlock()
	if pop == nil {
		t.Fatal("no Attachments card")
	}
	px := (&srDrv{size: image.Pt(1280, 800), w: pop}).scan()
	for _, want := range []string{"Attachments", "Design doc", "notes.txt"} {
		if !srHas(px, want) {
			t.Errorf("Attachments card lacks %q: %q", want, px)
		}
	}
	if srHas(px, "Hidden one") {
		t.Error("a hidden attachment is listed")
	}

	// expanded: the whole body, no Show less, taller
	v.cards[1].more.Click()
	d.frame()
	x = d.scan()
	if p := scText(v.cards[1]); !strings.Contains(p, "blockA") || scClipped(v.cards[1]) || srHas(x, "Show less") {
		t.Errorf("five blocks expanded: %q clipped %v Show less %v", p, scClipped(v.cards[1]), srHas(x, "Show less"))
	}
	h0 := v.cards[0].h
	v.cards[0].more.Click()
	d.frame()
	x = d.scan()
	if scClipped(v.cards[0]) || srHas(x, "Show less") {
		t.Errorf("long body expanded: clipped %v Show less %v", scClipped(v.cards[0]), srHas(x, "Show less"))
	}
	if v.cards[0].h <= h0 {
		t.Errorf("expanded card %d px, collapsed %d", v.cards[0].h, h0)
	}
}

// A dogfood user who picked the "original" density (FvhF Ui; Slack dropped
// srp_card_explore, the 2026-11-21 drift, and its groups no longer turn
// the card off): Slack's earlier card, Clack's one-line body and reply
// chip, no pills and no reply fetch.
func testSearchDensityCardOff(t *testing.T) {
	for _, g := range []string{"control", ""} {
		t.Run(fmt.Sprintf("srp_card_explore %q", g), func(t *testing.T) {
			e := srNewEnv(t, false)
			replies := scHook(e)
			e.h.a.SetExperimentGroup("srp_card_explore", g)
			if !e.h.a.SearchCardExplore() {
				t.Fatal("the dropped srp_card_explore still turns the density card off")
			}
			e.h.a.SetExperimentGroup(core.ExpPersistentTSDogfood, "on")
			if err := e.h.a.SetPref(context.Background(), "search_results_card_density", "original"); err != nil {
				t.Fatal(err)
			}
			if e.h.a.SearchCardExplore() {
				t.Fatal("the density card for a dogfood user who picked original")
			}
			v, d := srView(t, e, fakeslack.SearchWord, false)
			for range 5 {
				d.frame()
				time.Sleep(20 * time.Millisecond)
			}
			x := d.scan()
			// the old body: one line of the rows joined by " … ", cut
			if c := v.cards[0]; c.lines != 1 || !c.over || scHasRich(c) {
				t.Errorf("off: %d lines, over %v, rich body %v", c.lines, c.over, scHasRich(c))
			}
			if srHas(x, "... Show more") || !srHasPrefix(x, "… Show more") || srHas(x, "row40") {
				t.Errorf("off: ASCII Show more %v, one-line Show more %v, row40 %v", srHas(x, "... Show more"), srHasPrefix(x, "… Show more"), srHas(x, "row40"))
			}
			for i := range v.cards {
				if !v.cards[i].attR.Empty() || v.cards[i].reply.asked {
					t.Errorf("card %d drew the density card's pills (attachments %v, reply asked %v)", i, v.cards[i].attR, v.cards[i].reply.asked)
				}
			}
			if n := replies.Load(); n != 0 {
				t.Errorf("%d reply preview fetches", n)
			}
		})
	}
}

// scHasStyle reports a span of doc whose text holds word with style st.
func scHasStyle(doc richtext.Doc, word string, st richtext.Style) bool {
	for _, b := range doc.Blocks {
		for _, sp := range b.Spans {
			if sp.Style&st != 0 && strings.Contains(strings.ToLower(sp.Text), strings.ToLower(word)) {
				return true
			}
		}
	}
	return false
}

// scHasUser reports a user mention span of id in doc.
func scHasUser(doc richtext.Doc, id string) bool {
	for _, b := range doc.Blocks {
		for _, sp := range b.Spans {
			if sp.Kind == richtext.User && sp.ID == id {
				return true
			}
		}
	}
	return false
}

// The title shows the query as Slack's toDisplayString does (Karim's
// 2026-11-22 report: "Results for: <@U0CFFEW8VMK>"): a member as @ and
// their mention name, a channel as #name, modifiers with their values'
// names, the rest as typed.
func testSearchTitleDisplaysQuery(t *testing.T) {
	e := srNewEnv(t, false)
	ch := e.fs.ChannelIDs()[0]
	u, ok := lookupUser(e.h, fakeslack.SelfID)
	if !ok {
		t.Fatal("the viewer isn't known")
	}
	name := u.DisplayName
	if name == "" || e.h.a.RealNamesInMentions() {
		name = u.RealName
	}
	if name == "" {
		name = userName(u)
	}
	chName := e.h.a.ConvRef(ch).Name
	q := "<@" + fakeslack.SelfID + "> zephyr from:<@" + fakeslack.SelfID + "> in:<#" + ch + "> has:link \"ask <@" + fakeslack.SelfID + ">\" <@U0NOBODY00>"
	want := "@" + name + " zephyr from:@" + name + " in:#" + chName + " has:link \"ask @" + name + "\" @U0NOBODY00"
	if got := scTitle(e.h, q); got != want {
		t.Errorf("display %q\nwant    %q", got, want)
	}
	v := NewSearchView(e.h, "<@"+fakeslack.SelfID+">")
	d := &srDrv{size: image.Pt(1280, 900), w: v}
	d.until(t, "the title", func() bool { return srHas(d.scan(), "@"+name) })
	if x := d.scan(); srHas(x, "<@"+fakeslack.SelfID+">") {
		t.Errorf("the raw token in the title: %q", x)
	}
}

// A quick message row's text (SuggestionQuickMessage: the extract of the
// message's text through Mrkdwn): the text with its mentions as slugs,
// never its attachments (an X unfurl's author and post) flattened into
// it. (The dialogs' preview draws them after the text, as Slack's
// ShareDialogPreview does: testSearchBodyTextFallbacks.)
func testSearchRowTextLikeSlack(t *testing.T) {
	e := srNewEnv(t, false)
	app := e.h.a
	raw, _ := json.Marshal([]any{map[string]any{"type": "rich_text", "elements": []any{map[string]any{"type": "rich_text_section",
		"elements": []any{map[string]any{"type": "text", "text": "ship it "}, map[string]any{"type": "user", "user_id": fakeslack.SelfID}}}}}})
	sm := slack.Message{Type: "message", TS: "1762448000.000100", User: fakeslack.SelfID, Text: "ship it <@" + fakeslack.SelfID + ">", Blocks: raw,
		Attachments: []slack.Attachment{{ID: 1, FromURL: "https://x.com/pontusab/status/1", ServiceName: "X (formerly Twitter)",
			AuthorName: "Pontus Abrahamsson (@pontusab) on X", Text: "Updated: prompt to get your CI under 1 minute."}}}
	m := core.Message{Channel: e.fs.ChannelIDs()[0], TS: sm.TS, User: sm.User, Text: sm.Text, Doc: richtext.FromMessage(app.S, &sm)}
	segs := scRowSegs(e.h, &m)
	var all strings.Builder
	mention := ""
	for _, sg := range segs {
		all.WriteString(sg.Text)
		if scSegMention(sg) {
			mention = sg.Text
		}
	}
	if s := all.String(); strings.Contains(s, "Pontus") || strings.Contains(s, "Updated:") || !strings.Contains(s, "ship it") {
		t.Errorf("row text %q", s)
	}
	if !strings.HasPrefix(mention, "@") || strings.Contains(all.String(), "<@") {
		t.Errorf("mention slug %q in %q", mention, all.String())
	}
}

// A clipped card's body fades out over its last 40% (the clipped class's
// mask-image: linear-gradient(#000 60%, #0000)): what starts under the
// 60% line is dimmed, not gone. A report showed a line and a quote there
// covered whole: an empty gap above "... Show more". The bug report draws
// the frame again at 2x, and Gio's gradients didn't scale (Gio patch 69).
func testSearchClippedBodyFades(t *testing.T) {
	const word, ts = "zqfade", "1762516400.000100"
	e := srNewEnv(t, true)
	ch := e.fs.ChannelIDs()[0]
	text := func(s string) map[string]any { return map[string]any{"type": "text", "text": s} }
	el := func(kind, s string) map[string]any {
		return map[string]any{"type": kind, "elements": []any{text(s)}}
	}
	filler := strings.Repeat("filler words to make this long. ", 30)
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "search.modules.messages" || !strings.Contains(f.Get("query"), word) {
			return nil, false
		}
		m := map[string]any{"ts": ts, "user": fakeslack.SelfID, "iid": "I" + ts, "text": word,
			"blocks": []any{map[string]any{"type": "rich_text", "elements": []any{
				el("rich_text_section", "one\n\ntwo\ntwo\n\nMMMMMMMMMMMMMMMMMMMMMM\n"),
				el("rich_text_quote", filler),
				el("rich_text_section", "\n"+filler)}}}}
		return map[string]any{"ok": true, "items": []any{map[string]any{"channel": map[string]any{"id": ch, "name": "general", "is_channel": true},
			"messages": []any{m}}}, "pagination": map[string]any{"total_count": 1, "page": 1, "page_count": 1}}, true
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
	v, d := srView(t, e, word, true)
	d.until(t, "the card", func() bool { return len(v.cards) == 1 })
	for _, tc := range []struct {
		name    string
		lay, up int // laid out at lay px per dp, drawn up times that
	}{{"1x", 1, 1}, {"2x", 2, 1}, {"report", 1, 2}} {
		px := tc.lay * tc.up
		size := image.Pt(900*px, 420*px)
		var ops op.Ops
		bg := rgb(0x222529)
		for range 3 {
			ops.Reset()
			gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: float32(tc.lay), PxPerSp: float32(tc.lay)},
				Constraints: layout.Exact(size.Div(tc.up)), Now: time.Now()}
			slackc.Frame(gtx)
			paint.Fill(&ops, bg)
			tr := op.Affine(f32.AffineId().Scale(f32.Point{}, f32.Pt(float32(tc.up), float32(tc.up)))).Push(&ops)
			v.cardNative(gtx, e.h.th, ColorsFor(e.h.th), 0, size.X/tc.up, "Sender", "", nil)
			tr.Pop()
		}
		c := v.cards[0]
		if !scClipped(c) {
			t.Fatal("the body isn't clipped")
		}
		img := pixeltest.Render(t, size.X, size.Y, &ops)
		if dir := os.Getenv("SEARCH_SHOTS_DIR"); dir != "" {
			if f, err := os.Create(filepath.Join(dir, "search-card-fade-"+tc.name+".png")); err == nil {
				png.Encode(f, img)
				f.Close()
			}
		}
		// the brightest pixel of each row of the body
		top, h := 35*px, scBodyH(c)*tc.up
		peak := make([]int, h)
		for y := range h {
			for x := 61 * px; x < 500*px; x++ {
				peak[y] = max(peak[y], int(img.RGBAAt(x, top+y).G))
			}
		}
		most := func(a, b int) (m int) {
			for _, p := range peak[a*h/100 : b*h/100] {
				m = max(m, p)
			}
			return m
		}
		full, start, end := most(0, 55), most(65, 80), most(96, 100)
		t.Logf("%s: h %d, peaks: above the fade %d, 65-80%% %d, the last 4%% %d", tc.name, h, full, start, end)
		if start < int(bg.G)+30 || start >= full {
			t.Errorf("%s: the fade's first half peaks at %d (background %d, text %d), want dimmed text", tc.name, start, bg.G, full)
		}
		if end >= start {
			t.Errorf("%s: the fade's end peaks at %d, its start at %d", tc.name, end, start)
		}
	}
}

func scClipped(c *srCard) bool        { return c.laid.bodyClip }
func scBodyH(c *srCard) int           { return c.laid.bodyH }
func scText(c *srCard) string         { return c.richPlain() }
func scHasExtra(c *srCard) bool       { return c.rich.extra != nil }
func scHasRich(c *srCard) bool        { return c.rich.body != nil }
func scSegMention(sg srSeg) bool      { return sg.Mention != srMentionNone }
func scTitle(h Host, q string) string { return srTitleQuery(h, q) }

func scBodyDoc(c *srCard) richtext.Doc {
	if c.rich.body == nil {
		return richtext.Doc{}
	}
	return c.rich.body.Doc()
}

func scAttMatched(m *core.Message, key string) bool {
	return m.SearchMatches != nil && m.SearchMatches.Attachments[key]
}

// scBuild builds card i's views, as its first frame would (a card below
// the fold is never laid out by the list).
func scBuild(v *SearchView, i int) { v.srRichOf(i) }

// scRowSegs are a quick message row's segments.
func scRowSegs(h Host, m *core.Message) []srSeg { return srRunSegs(srBodyRuns(h, m), nil, true) }

// scCardHovered is card i's hover (its background and hover bar) as
// cardNative worked it out last frame.
func scCardHovered(v *SearchView, i int) bool { return v.cards[i].hov }

// scPreviewSegs are the dialogs' message preview's segments
// (actMsgPreview).
func scPreviewSegs(h Host, m *core.Message) []srSeg { return actPreviewSegs(h, m) }

// scNoAttachmentLimit: card c's views draw every attachment (no
// MessageKitAttachments limit).
func scNoAttachmentLimit(c *srCard) bool {
	return c.rich.body != nil && c.rich.body.Options().NoAttachmentLimit
}

// A result's time is SearchMessage's renderTimestamp: the message's
// permalink as a link (the hand cursor, underlined under the pointer)
// whose click is the card's (onTimestampClick only prevents the
// navigation: the result opens), and whose right-click is the link's
// menu. A synthetic search answer, through a real router.
func testSearchCardTimeIsALink(t *testing.T) {
	e := srNewEnv(t, false)
	const word, ch, ts = "zqcardtimelink", "C0FAKE00002", "1762516200.000100"
	text := "a synthetic " + word + " body"
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "search.modules.messages" || !strings.Contains(f.Get("query"), word) {
			return nil, false
		}
		m := map[string]any{"ts": ts, "user": e.fs.UserIDs()[1], "iid": "I" + ts, "text": text,
			"permalink": "https://fake.slack.com/archives/" + ch + "/p" + strings.ReplaceAll(ts, ".", ""),
			"extracts":  []map[string]any{{"text": text, "truncated_head": false, "truncated_tail": false}}}
		return map[string]any{"ok": true, "query": f.Get("query"), "module": "messages", "filters": map[string]any{},
			"items": []any{map[string]any{"iid": "I" + ts, "team": fakeslack.TeamID,
				"channel":  map[string]any{"id": ch, "name": "synthetic-search", "is_channel": true, "teams": []string{fakeslack.TeamID}},
				"messages": []any{m}}},
			"pagination":         map[string]any{"total_count": 1, "page": 1, "per_page": 20, "page_count": 1, "first": 1, "last": 1},
			"filter_suggestions": map[string]any{"in": []any{}, "from": []any{}}}, true
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
	h := &openerHost{tzHost: e.h}
	v := NewSearchView(h, word)
	v.SetOrigin(image.Pt(0, 0))
	d := &srDrv{size: image.Pt(1280, 800), w: v}
	d.until(t, "the results", func() bool { return v.started && !v.loading && len(v.cards) == 1 })
	d.frame()
	d.frame()
	tl := &v.cards[0].time
	full, _, ok := d.r.Source().AreaBounds(tl.Tag())
	if !ok || full.Empty() {
		t.Fatalf("the result's time has no input area (%v, %v)", full, ok)
	}
	c := full.Min.Add(full.Size().Div(2))
	p := f32.Pt(float32(c.X), float32(c.Y))
	clock := 10 * time.Second
	press := func(b pointer.Buttons) {
		clock += 2 * time.Second
		d.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: clock},
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: b, Position: p, Time: clock + 10*time.Millisecond},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p, Time: clock + 20*time.Millisecond})
		for range 3 {
			d.frame()
		}
	}
	d.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: clock})
	d.frame()
	d.frame()
	if !tl.Hovered() {
		t.Error("the pointer on the result's time doesn't hover its link")
	}
	if !v.cards[0].hov {
		t.Error("the pointer on the result's time unhovered the card (its background and hover bar)")
	}
	press(pointer.ButtonPrimary)
	h.mu.Lock()
	opens := append([]string(nil), h.opens...)
	h.mu.Unlock()
	if len(opens) != 1 || !strings.HasPrefix(opens[0], ch+" "+ts+" ") {
		t.Errorf("a click on the result's time opened %q, want the message %s %s (the card's click)", opens, ch, ts)
	}
	e.h.mu.Lock()
	n := len(e.h.shown)
	e.h.mu.Unlock()
	press(pointer.ButtonSecondary)
	e.h.mu.Lock()
	defer e.h.mu.Unlock()
	if len(e.h.shown) <= n {
		t.Fatal("a right-click on the result's time showed no menu")
	}
	m, ok := e.h.shown[len(e.h.shown)-1].(*Menu)
	if !ok || len(m.Items()) < 2 || m.Items()[0].Label != "Copy Link" || m.Items()[1].Label != "Open Link" {
		t.Errorf("the time's right-click showed %T, want the link menu (Copy Link, Open Link)", e.h.shown[len(e.h.shown)-1])
	}
}
