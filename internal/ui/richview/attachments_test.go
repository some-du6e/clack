package richview

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	"github.com/some-du6e/clack/internal/richtext"
	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
	"github.com/some-du6e/clack/internal/workobject"
)

func TestSharedContentCards(t *testing.T) {
	t.Run("CollapseSurvivesUpdates", testCollapseSurvivesUpdates)
	t.Run("HuddleMessageJoin", testHuddleMessageJoin)
	t.Run("LegacyAttachmentMediaAfterFooter", testLegacyAttachmentMediaAfterFooter)
	t.Run("ShortcutCardDetails", testShortcutCardDetails)
	t.Run("ShortcutCardLayout", testShortcutCardLayout)
	t.Run("TruncateBlocksLines", testTruncateBlocksLines)
	t.Run("TruncateBlocksChars", testTruncateBlocksChars)
	t.Run("WithExpander", testWithExpander)
}

// testCollapseSurvivesUpdates: what the viewer toggled outlives the
// message changing. A reaction, a reply or chat.update hands the row's
// View a rebuilt Doc (View.Set); Slack keeps ContainerBlock's state
// (useState, which its useEffect resets only when is_collapsible or
// default_collapsed change) and the call's expandable (redux, by call
// id).
func testCollapseSurvivesUpdates(t *testing.T) {
	st := newTestStyle()
	start := strconv.FormatInt(time.Now().Unix()-600, 10)
	blocks := func(collapsible bool) string {
		return `[{"type":"container","block_id":"c1","title":{"type":"plain_text","text":"Alpha"},"is_collapsible":` +
			strconv.FormatBool(collapsible) + `,"child_blocks":[{"type":"section","text":{"type":"mrkdwn","text":"Bravo"}}]},
			{"type":"call","call_id":"R1","call":{"v1":{"id":"R1","name":"Standup","date_start":` + start + `,
			"join_url":"https://call.test/j","active_participants":[{"slack_id":"U1"}],"all_participants":[]}}}]`
	}
	v := layoutAt(st, kitDoc(t, blocks(true)), Options{}, 800)
	if !hasFrag(&v.d, "Bravo") || !hasFrag(&v.d, "Join") {
		t.Fatalf("starts open: %q", fragStrings(&v.d))
	}
	// collapse the container and the call card
	h := &recHandler{}
	n := 0
	for i, tg := range v.d.targets {
		if tg.kind == tCollapse {
			v.activate(int16(i), image.Point{}, h)
			n++
		}
	}
	v.relayout(st, 800, 1, 1)
	if n != 2 || hasFrag(&v.d, "Bravo") || hasFrag(&v.d, "Join") {
		t.Fatalf("%d toggles, then %q; want both collapsed", n, fragStrings(&v.d))
	}
	// the message changes: the same blocks in a rebuilt Doc
	v.Set(kitDoc(t, blocks(true)), Options{})
	v.relayout(st, 800, 1, 1)
	if hasFrag(&v.d, "Bravo") || hasFrag(&v.d, "Join") {
		t.Errorf("after a rebuild: %q, want both still collapsed", fragStrings(&v.d))
	}
	// is_collapsible goes off and on again: the container's state resets
	v.Set(kitDoc(t, blocks(false)), Options{})
	v.relayout(st, 800, 1, 1)
	v.Set(kitDoc(t, blocks(true)), Options{})
	v.relayout(st, 800, 1, 1)
	if !hasFrag(&v.d, "Bravo") {
		t.Errorf("after is_collapsible changed: %q, want the container back at its default (open)", fragStrings(&v.d))
	}
}

// joinRec records Join Huddle clicks.
type joinRec struct {
	recHandler
	joined []string
}

func (h *joinRec) JoinHuddle(ch string) { h.joined = append(h.joined, ch) }

func huddleDoc(joinable bool) rt.Doc {
	room := &rt.HuddleRoom{ID: "R1", Channel: "C1", Live: joinable, Joinable: joinable, Active: []string{"U1", "U2"},
		Faces: []string{"https://a.test/u1.png", "https://a.test/u2.png"}}
	return rt.Doc{Blocks: []rt.Block{{Kind: rt.AttachmentBlock, Att: &rt.Attachment{ServiceName: "Huddle", Huddle: room,
		Text: []rt.Block{{Kind: rt.Paragraph, Spans: []rt.Span{{Kind: rt.Text, Text: "alice and bob are already there."}}}}}}}}
}

// A huddle message is HuddleMsgText: the sentence in the automated
// (Text2) color, and under it, while live and you're not in it, the Join
// Huddle button with the faces; a click is HuddleJoiner.JoinHuddle with
// the conversation.
func testHuddleMessageJoin(t *testing.T) {
	h := &joinRec{}
	hs := optHarness(huddleDoc(true), Options{}, h)
	if !textHas(hs.v, "alice and bob are already there.") {
		t.Fatalf("no sentence: %q", string(hs.v.d.plain))
	}
	f := findFrag(t, &hs.v.d, "alice")
	if f.col != hs.st.Palette.Text2 {
		t.Errorf("sentence color %v, want the automated Text2 %v", f.col, hs.st.Palette.Text2)
	}
	join := findFrag(t, &hs.v.d, "Join")
	var btn image.Rectangle
	for _, b := range hs.v.d.boxes {
		if b.kind == bBorder && b.stroke == hs.st.Palette.HuddleJoinBorder {
			btn = b.r
		}
	}
	if btn.Empty() || btn.Dy() != 36 || btn.Min.Y <= f.y {
		t.Fatalf("Join Huddle button %v (sentence at y %d)", btn, f.y)
	}
	faces := 0
	for _, im := range hs.v.d.imgs {
		if im.r.In(btn) {
			faces++
		}
	}
	if faces != 2 {
		t.Errorf("%d faces in the button, want 2", faces)
	}
	p := center(join)
	hs.send(press(p, time.Second), release(p, time.Second+20*time.Millisecond))
	if len(h.joined) != 1 || h.joined[0] != "C1" {
		t.Fatalf("Join Huddle joined %v", h.joined)
	}
	// a huddle that ended (or one you're in): the sentence only
	ended := optHarness(huddleDoc(false), Options{}, &joinRec{})
	for _, b := range ended.v.d.boxes {
		if b.kind == bBorder && b.stroke == ended.st.Palette.HuddleJoinBorder {
			t.Fatal("a Join Huddle button on a huddle you can't join")
		}
	}
}

// The option the search tests (overlimit_search_test.go) set: one place
// for the red tree to stand in for.

// noAttachmentLimit is o with every attachment drawn (a search result's).
func noAttachmentLimit(o Options) Options {
	o.NoAttachmentLimit = true
	return o
}

// A search result draws every attachment (SearchResult's
// renderAttachments, boot-shared IT2K, never MessageKitAttachments): with
// NoAttachmentLimit the 22 attachments that collapse past 20 in a message
// all draw, and no "+ 2 more attachments" button follows them.
func TestAttachmentsNoLimitInSearch(t *testing.T) {
	st := newTestStyle()
	m := slack.Message{TS: "1700000000.000100"}
	for i := 1; i <= 22; i++ {
		m.Attachments = append(m.Attachments, slack.Attachment{ID: i, Text: fmt.Sprintf("att-%02d", i)})
	}
	d := rt.FromMessage(codeRes{}, &m)
	v := layoutAt(st, d, noAttachmentLimit(Options{Channel: "C1", TS: m.TS}), 700)
	plain := string(v.d.plain)
	if !strings.Contains(plain, "att-22") || strings.Contains(plain, "more attachments") || strings.Contains(plain, "Show fewer") {
		t.Errorf("a search result's attachments: plain %q", plain)
	}
	if w := layoutAt(st, d, Options{Channel: "C1", TS: m.TS}, 700); !strings.Contains(string(w.d.plain), "+ 2 more attachments") {
		t.Errorf("a message keeps the limit: plain %q", string(w.d.plain))
	}
}

// Karim (2026-11-18, C06089401GT 1795044006.277809): a code host's "Pull
// request opened" message (no blocks, one legacy attachment, edited, with
// a reply) was drawn wrong. Slack's MessageAttachmentGeneric
// (client-boot-render 1NOh, build 031dbe6a7400):
//
//   - the title is AttachmentTitle (boot-shared yvlf): Mrkdwn with
//     noSpecials, so a title that is one <url|label> token draws its label
//     as a link (Clack drew the token, "<https://…|#42 …>"); the title is
//     bold in the text's colour (.c-message_attachment__title), only a
//     title_link or its own links in the link colour;
//   - its rows are the author, the title, the text, the fields, the
//     footer, the media, then the actions (Ea, c-message_attachment__row
//     --actions, 6px under the row before): the legacy button goes under
//     the footer, not above it.
func TestLegacyAttachmentPR(t *testing.T) {
	st := newTestStyle()
	acts, _ := json.Marshal([]map[string]any{{"id": "1", "name": "comment", "text": "Comment", "type": "button", "value": `{"pr":42}`, "style": ""}})
	d := attDoc("", slack.Attachment{ID: 1, Color: "6f42c1", Fallback: "[example/dns] Pull request opened",
		Pretext: "Pull request opened by <https://code.example.com/someone|someone>",
		Title:   "<https://code.example.com/example/dns/pull/42|#42 Update record for demo.example.com>",
		Text:    "*DNS Editor submission*\n\nOpened by someone.\n\n*Edit*\n\nReplacing `CNAME a.example.com.` under `demo.example.com`.",
		Fields:  []slack.AttachmentField{{Title: "Reviewers", Value: "<https://code.example.com/t/infra|@example/infra>", Short: true}},
		Footer:  "<https://code.example.com/example/dns|example/dns>", FooterIcon: "https://code.example.com/icon.png",
		TS: json.RawMessage(`1762700000`), MrkdwnIn: []string{"text"}, Actions: acts},
		slack.Attachment{ID: 2, Color: "6f42c1", Fallback: "plain", Title: "Plain title", Text: "body"})
	v := layoutAt(st, d, Options{}, 700)
	dd := &v.d
	words := fragStrings(dd)
	drawn := strings.Join(words, " ")
	for _, w := range words {
		if strings.Contains(w, "<") || strings.Contains(w, "code.example.com/example/dns/pull") {
			t.Errorf("the title's token is drawn: %q (frags %q)", w, drawn)
		}
	}
	if !strings.Contains(drawn, "#42 Update record for demo.example.com") {
		t.Errorf("no title label; frags %q", drawn)
	}
	p := &st.Palette
	var label, plain, footer, comment *frag
	for _, f := range textFrags(dd) {
		switch {
		case f.sh.str == "Update" && label == nil:
			label = f
		case f.sh.str == "Plain":
			plain = f
		case f.sh.str == "example/dns":
			footer = f
		case f.sh.str == "Comment":
			comment = f
		}
	}
	if label == nil || label.col != p.Link {
		t.Errorf("the title's link label %+v, want the link colour", label)
	}
	if plain == nil || plain.col != p.Text {
		t.Errorf("a title with no link %+v, want the text colour %v, not the link's", plain, p.Text)
	}
	if footer == nil || comment == nil {
		t.Fatalf("footer %v, button %v; frags %q", footer != nil, comment != nil, drawn)
	}
	if comment.top < footer.bot {
		t.Errorf("the legacy button (line %d-%d) is above the footer (%d-%d): Slack's actions row comes after it", comment.top, comment.bot, footer.top, footer.bot)
	}
	var btn *box
	for i := range dd.boxes {
		if b := &dd.boxes[i]; b.target >= 0 && int(b.target) < len(dd.targets) && dd.targets[b.target].kind == tButton {
			btn = b
		}
	}
	if btn == nil {
		t.Fatal("no button box")
	}
	if gap := btn.r.Min.Y - footer.bot; gap < 4 || gap > 12 {
		t.Errorf("the button is %dpx under the footer's line, want the actions row's 6px and the button's 2px margin", gap)
	}
}

// A bot's attachment with an image, a footer and a button: Slack's
// MessageAttachmentGeneric v1 (client-boot-render 1NOh) draws its rows as
// author, title, text, fields, footer (YNNH), media (jtXh), then the
// actions (Ea), so an alert's chart sits under "Monitoring | Nov 9th"
// and above its button. Clack drew the image above the footer.
func testLegacyAttachmentMediaAfterFooter(t *testing.T) {
	st := newTestStyle()
	acts, _ := json.Marshal([]map[string]any{{"id": "1", "name": "ack", "text": "Acknowledge", "type": "button", "value": "a1"}})
	d := attDoc("", slack.Attachment{ID: 1, Color: "danger", Fallback: "CPU high on web-3", Title: "CPU above 90% on web-3",
		Text: "for ten minutes", ImageURL: "https://img.test/chart.png", ImageWidth: 600, ImageHeight: 300,
		Footer: "Monitoring", TS: json.RawMessage(`1762700000`), Actions: acts})
	v := layoutAt(st, d, Options{}, 700)
	dd := &v.d
	var footer, btn *frag
	for _, f := range textFrags(dd) {
		switch f.sh.str {
		case "Monitoring":
			footer = f
		case "Acknowledge":
			btn = f
		}
	}
	var img *imgPrim
	for i := range dd.imgs {
		if dd.imgs[i].url == "https://img.test/chart.png" {
			img = &dd.imgs[i]
		}
	}
	if footer == nil || btn == nil || img == nil {
		t.Fatalf("footer %v, button %v, image %v; frags %q", footer != nil, btn != nil, img != nil, fragStrings(dd))
	}
	if img.r.Min.Y < footer.bot {
		t.Errorf("the image (%v) is above the footer's line (%d-%d): Slack draws the media after the footer", img.r, footer.top, footer.bot)
	}
	if btn.top < img.r.Max.Y {
		t.Errorf("the button (line %d-%d) is above the image's bottom (%d): Slack's actions come after the media", btn.top, btn.bot, img.r.Max.Y)
	}
	if img.r.Dx() != 360 || img.r.Dy() != 180 {
		t.Errorf("image %v, want AttachmentMedia's 360x180 for a 600x300 image", img.r)
	}
}

// wfRec records share_shortcut card actions.
type wfRec struct {
	recHandler
	acts  []string
	rects []image.Rectangle
}

func (h *wfRec) WorkflowCard(act string, c *rt.ShortcutCard, r image.Rectangle) {
	h.acts = append(h.acts, act+" "+c.TriggerID+" "+c.URL)
	h.rects = append(h.rects, r)
}

// workflowActRect clicks the card's target for act at anchor and returns
// the rectangle the handler got (the menu's anchor for "more").
func workflowActRect(v *View, act string, anchor image.Point) (image.Rectangle, bool) {
	for i, tg := range v.d.targets {
		if tg.kind == tWorkflowCard && tg.id == act {
			h := &wfRec{}
			v.activate(int16(i), anchor, h)
			if len(h.rects) != 1 {
				return image.Rectangle{}, true
			}
			return h.rects[0], true
		}
	}
	return image.Rectangle{}, false
}

// workflowAct clicks the card's target for act ("open", "start",
// "more") and returns what the handler heard; ok is false without such a
// target. Tests reach the card's API only through this file, so the
// red-evidence commit can stub it.
func workflowAct(v *View, act string) (string, bool) {
	for i, tg := range v.d.targets {
		if tg.kind == tWorkflowCard && tg.id == act {
			h := &wfRec{}
			v.activate(int16(i), image.Point{}, h)
			if len(h.acts) != 1 {
				return "", true
			}
			return h.acts[0], true
		}
	}
	return "", false
}

// The workflow card's details against Slack's styles (client-boot-styles
// and Slack Kit's Panda recipes, build 031dbe6a7400; boot-shared KrN7,
// VLgN, b2Ud, OClq, JYoX, uJed):
//
//   - the byline is WorkflowTriggerTypeLabel's span
//     (.p-workflow_trigger_type_label: content-sec, over StackedLabels'
//     tertiary); the deleted card's caption stays tertiary;
//   - the loading card's skeletons are LoadingBox (surface.secondary),
//     the 86px content one clipped by the card's overflow: hidden;
//   - the "Uses AI" badge sits 20px after the wider label (the header's
//     12px column gap, .badge's 8px margin), in every state;
//   - the description is a text node without pre-wrap: newlines collapse;
//   - the ⋮ turns content-pry while it is hovered (ActionButton's _hover),
//     and its menu opens from the button;
//   - withHover in every state: the deleted card's otl-sec border while
//     hovered (it has no click).
//
// Synthetic blocks.

func testShortcutCardDetails(t *testing.T) {
	st := newTestStyle()
	tok := func(name string) color.NRGBA { return (&lay{st: st}).tok(name) }

	// an event trigger with AI steps: the byline, the badge, the description
	d := kitDoc(t, `[{"type":"share_shortcut","function_trigger_id":"Ft0SHORT04","title":"Thanks","description":"one\ntwo",
		"trigger_type":"event","trigger_subtype":"reaction_added","contains_ai_steps":true,"workflow_id":"Wf4"}]`)
	v := layoutAt(st, d, Options{}, 800)
	by := findFrag(t, &v.d, "reaction")
	if by.col != tok("content-sec") {
		t.Errorf("byline color %v, want content-sec %v", by.col, tok("content-sec"))
	}
	end := 0 // the labels' right edge: the byline's, the wider one here
	for _, f := range textFrags(&v.d) {
		if f.top == by.top {
			end = max(end, int(f.x+f.w+0.999))
		}
	}
	if sp := imgsWithURL(&v.d, iconURL+"sparkle"); len(sp) != 1 || sp[0].r.Min.X < end+19 || sp[0].r.Min.X > end+21 {
		t.Errorf("Uses AI badge %+v, want one 20px after the labels' end %d", sp, end)
	}
	one, two := findFrag(t, &v.d, "one"), findFrag(t, &v.d, "two")
	if one.top != two.top {
		t.Errorf("the description's newline broke the line (one at %d, two at %d)", one.top, two.top)
	}

	// the ⋮: its glyph again, content-pry, in a layer shown while it is
	// hovered; its menu's anchor is the button
	var more int16 = -1
	for i, tg := range v.d.targets {
		if tg.kind == tWorkflowCard && tg.id == "more" {
			more = int16(i)
		}
	}
	if more < 0 {
		t.Fatal("no more target")
	}
	var btn image.Rectangle
	for _, h := range v.d.hits {
		if h.t == more {
			btn = h.r
		}
	}
	pry := false
	for _, im := range imgsWithURL(&v.d, iconURL+"ellipsis-vertical-filled") {
		if im.tint == tok("content-pry") && im.hov > 0 && v.d.hovers[im.hov-1].shown(more) && !v.d.hovers[im.hov-1].shown(more-1) {
			pry = true
		}
	}
	if !pry {
		t.Error("no content-pry ⋮ shown while the ⋮ (only) is hovered")
	}
	if r, ok := workflowActRect(v, "more", image.Pt(5, 5)); !ok || r != btn {
		t.Errorf("More actions anchored at %v, want the ⋮ button %v", r, btn)
	}

	// loading: surface.secondary skeletons, the content one rounded where
	// the card's bottom corners clip it; the badge in this state too
	m := slack.Message{TS: "1.0", Text: "x", Blocks: json.RawMessage(`[{"type":"share_shortcut","function_trigger_id":"Ft0SHORT05","title":"Soon",
		"trigger_type":"shortcut","url":"https://slack.com/shortcuts/Ft0SHORT05/x","bot_user_id":"U0BOT00009","contains_ai_steps":true}]`)}
	v = layoutAt(st, rt.FromMessage(fetchingRes{}, &m), Options{}, 800)
	skel, content := 0, false
	for _, b := range v.d.boxes {
		if b.kind != bFill {
			continue
		}
		if b.fill == tok("base-ter") {
			t.Errorf("a base-ter skeleton %v (LoadingBox is surface.secondary)", b.r)
		}
		if b.fill == tok("surf-sec") && b.r.Dy() != 36 {
			skel++
			if b.r.Dy() == 86 {
				content = b.perCorner && b.corners[0] == 0 && b.corners[1] == 0 && b.corners[2] == 11 && b.corners[3] == 11
			}
		}
	}
	if skel != 4 || !content {
		t.Errorf("%d surface.secondary skeletons (want 3 labels and the content), content clipped to the corners %v", skel, content)
	}
	if sp := imgsWithURL(&v.d, iconURL+"sparkle"); len(sp) != 1 {
		t.Errorf("the loading card's Uses AI badge: %+v", sp)
	}

	// deleted: the caption stays tertiary
	m = slack.Message{TS: "1.0", Text: "x", Blocks: json.RawMessage(`[{"type":"share_shortcut","function_trigger_id":"Ft0SHORT06","title":"Gone",
		"trigger_type":"shortcut","url":"https://slack.com/shortcuts/Ft0SHORT06/x","bot_user_id":"U0BOTDELE1"}]`)}
	v = layoutAt(st, rt.FromMessage(deletedBotRes{}, &m), Options{}, 800)
	if f := findFrag(t, &v.d, "exists."); f.col != tok("content-ter") {
		t.Errorf("deleted caption color %v, want content-ter %v", f.col, tok("content-ter"))
	}
	// withHover in every state: the deleted card's otl-sec border while
	// hovered, and no click
	hovered := false
	for i, tg := range v.d.targets {
		if tg.kind != tWorkflowCard {
			continue
		}
		if !tg.menuOnly {
			t.Errorf("the deleted card has a clickable %q target", tg.id)
			continue
		}
		for _, b := range v.d.boxes {
			if b.kind == bBorder && b.stroke == tok("otl-sec") && b.hov > 0 && v.d.hovers[b.hov-1].shown(int16(i)) {
				hovered = true
			}
		}
	}
	if !hovered {
		t.Error("no otl-sec border shown while the deleted card is hovered")
	}
}

// deletedBotRes is codeRes whose members are all deleted.
type deletedBotRes struct{ codeRes }

func (deletedBotRes) MemberDeleted(string) (bool, bool) { return true, true }

// testShortcutCardLayout: a share_shortcut card lays out as Slack's
// WorkflowEntity (boot-shared KrN7 on VLgN): 420 wide, radius 12; the
// 12px-padded header with the 36px icon and the title 12px right of it,
// centred on the row; the description 16px in under it; the primary
// Start Workflow button under 64px
// of padding, 16px from the card's outer bottom-left corner. The card
// opens the details, the button trips the link, the hover bar's ⋮ opens
// More actions.
func testShortcutCardLayout(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[{"type":"share_shortcut","function_trigger_id":"Ft0SHORT01","title":"Alpha","description":"Bravo",
		"trigger_type":"shortcut","url":"https://slack.com/shortcuts/Ft0SHORT01/x","workflow_id":"Wf1","share_url":"https://slack.com/shortcuts/Ft0SHORT01/s","bot_user_id":"U1"}]`)
	v := layoutAt(st, d, Options{}, 800)
	var card *box
	for i := range v.d.boxes {
		if b := &v.d.boxes[i]; b.kind == bBorder && b.radius == 12 && b.r.Dx() == 420 && b.fill == st.Palette.Panel {
			card = b
			break
		}
	}
	if card == nil {
		t.Fatalf("no 420px workflow card; boxes %+v", v.d.boxes)
	}
	a, b := findFrag(t, &v.d, "Alpha"), findFrag(t, &v.d, "Bravo")
	// header: 1 + 12 padding; the 36px row; the title's 22.5px line
	// (Panda's body text style, 15px/1.5) centred on it
	if int(a.x) != 1+12+36+12 || a.top != card.r.Min.Y+13+6 {
		t.Errorf("title at (%.0f, %d), want (61, %d)", a.x, a.top, card.r.Min.Y+19)
	}
	if want := card.r.Min.Y + 13 + 36 + 12; int(b.x) != 17 || b.top != want {
		t.Errorf("description at (%.0f, %d), want (17, %d)", b.x, b.top, want)
	}
	if want := b.top + 23 + 64 + 1; card.r.Max.Y != want {
		t.Errorf("card bottom %d, want %d (the description's 22.5px line, 64px for the button, the border)", card.r.Max.Y, want)
	}
	var btn *box
	for i := range v.d.boxes {
		if bx := &v.d.boxes[i]; bx.kind == bFill && bx.fill == st.Palette.Primary && bx.r.Dy() == 36 {
			btn = bx
		}
	}
	// .workflowButtonContainer (padding 16, absolute at bottom 0 left 0)
	// is in the borderless .group: 16px from the card's outer edge
	if btn == nil || btn.r.Min.X != 16 || btn.r.Max.Y != card.r.Max.Y-16 || !hasFrag(&v.d, "Start") {
		t.Fatalf("Start Workflow button %+v, want 36px at x 16, 16px over the card's bottom %d", btn, card.r.Max.Y)
	}
	for _, c := range []struct{ act, want string }{
		{"open", "open Ft0SHORT01 https://slack.com/shortcuts/Ft0SHORT01/x"},
		{"start", "start Ft0SHORT01 https://slack.com/shortcuts/Ft0SHORT01/x"},
		{"more", "more Ft0SHORT01 https://slack.com/shortcuts/Ft0SHORT01/x"},
	} {
		got, ok := workflowAct(v, c.act)
		if !ok || got != c.want {
			t.Errorf("%s: got %q (target %v), want %q", c.act, got, ok, c.want)
		}
	}

	// a bot still being fetched: the loading card, which still opens the
	// details and has its actions bar (KrN7: interactive but when deleted)
	m := slack.Message{TS: "1.0", Text: "x", Blocks: json.RawMessage(`[{"type":"share_shortcut","function_trigger_id":"Ft0SHORT02","title":"Soon",
		"trigger_type":"shortcut","url":"https://slack.com/shortcuts/Ft0SHORT02/x","bot_user_id":"U0BOT00009"}]`)}
	v = layoutAt(st, rt.FromMessage(fetchingRes{}, &m), Options{}, 800)
	if hasFrag(&v.d, "Soon") {
		t.Error("the loading card drew its title (want the skeletons)")
	}
	for _, act := range []string{"open", "more"} {
		if _, ok := workflowAct(v, act); !ok {
			t.Errorf("the loading card has no %q target", act)
		}
	}
	// no bot at all: a non-existent member, the enabled card
	d = kitDoc(t, `[{"type":"share_shortcut","function_trigger_id":"Ft0SHORT03","title":"Here","trigger_type":"shortcut","url":"https://slack.com/shortcuts/Ft0SHORT03/x"}]`)
	v = layoutAt(st, d, Options{}, 800)
	if !hasFrag(&v.d, "Here") || !hasFrag(&v.d, "Start") {
		t.Errorf("a card with no bot: %q, want the enabled card with Start Workflow", fragStrings(&v.d))
	}
}

// fetchingRes is codeRes whose members are all still being fetched.
type fetchingRes struct{ codeRes }

func (fetchingRes) MemberDeleted(string) (bool, bool) { return false, false }

func tpara(s string) richtext.Block {
	return richtext.Block{Kind: richtext.Paragraph, Spans: []richtext.Span{{Kind: richtext.Text, Text: s}}}
}

func testTruncateBlocksLines(t *testing.T) {
	// 7 lines as separate blocks: keeps 5 (cut at the 5th line break)
	var bs []richtext.Block
	for i := 0; i < 7; i++ {
		bs = append(bs, tpara("line"))
	}
	out, cut := truncateBlocks(bs, attMaxChars, attMaxNewlines)
	if !cut || len(out) != 5 {
		t.Fatalf("lines: cut=%v kept=%d", cut, len(out))
	}
	// a list's items count as lines too
	list := richtext.Block{Kind: richtext.List, Items: [][]richtext.Span{{{Kind: richtext.Text, Text: "a"}}, {{Kind: richtext.Text, Text: "b"}}}}
	out, cut = truncateBlocks([]richtext.Block{tpara("1"), tpara("2"), tpara("3"), list, tpara("6")}, attMaxChars, attMaxNewlines)
	if !cut || len(out) != 4 || len(out[3].Items) != 2 {
		t.Fatalf("list: cut=%v %+v", cut, out)
	}
	// short text is left alone
	if _, cut := truncateBlocks([]richtext.Block{tpara("a"), tpara("b")}, attMaxChars, attMaxNewlines); cut {
		t.Error("short cut")
	}
}

func testTruncateBlocksChars(t *testing.T) {
	long := strings.Repeat("x", 400)
	out, cut := truncateBlocks([]richtext.Block{tpara(long)}, attMaxChars, attMaxNewlines)
	if !cut || len(out) != 1 || out[0].Spans[0].Text != strings.Repeat("x", 300)+"…" {
		t.Fatalf("chars: cut=%v %q", cut, out[0].Spans[0].Text)
	}
	// shared messages allow 700
	if _, cut := truncateBlocks([]richtext.Block{tpara(long)}, shareMaxChars, shareMaxNewlines); cut {
		t.Error("share limit")
	}
}

func testWithExpander(t *testing.T) {
	bs := withExpander([]richtext.Block{tpara("text")}, true)
	sp := bs[0].Spans
	if len(bs) != 1 || len(sp) != 3 || sp[2].Text != "Show more" || sp[2].URL != expandURL {
		t.Fatalf("more: %+v", bs)
	}
	bs = withExpander([]richtext.Block{tpara("text")}, false)
	if len(bs) != 2 || bs[1].Spans[0].Text != "Show less" {
		t.Fatalf("less: %+v", bs)
	}
}

// woEntity is a made-up tracker task (or doc) the way an attachment's
// work_object_entity carries it.
func woEntity(id, title string, fields, updated bool) map[string]any {
	lay := map[string]any{"title": map[string]any{"text": title}, "subtitle": map[string]any{"text": "TASK-1 · Clack"},
		"header_title": map[string]any{"text": "Tracker"},
		"product_icon": map[string]any{"type": "image", "image_url": "http://img.test/product.png"}}
	if updated {
		lay["updated_at"] = 1762699700
	}
	if fields {
		lay["fields"] = map[string]any{"elements": []any{
			map[string]any{"field_type": "tag", "label": "Status", "tag": []any{map[string]any{"text": "In progress", "color": "lagoon"}}},
			map[string]any{"field_type": "text", "label": "Project", "text": "Clack desktop"},
		}}
		lay["actions"] = map[string]any{"primary_actions": []any{map[string]any{"type": "button", "action_id": "go", "block_id": "b",
			"text": map[string]any{"text": "Start work"}}}}
	}
	return map[string]any{"work_object_type": "external", "entity_id": id, "app_id": "A0TEST", "app_name": "Example Tracker",
		"product_name": "Tracker", "display_type": "Task", "external_url": "https://tracker.example.com/" + id,
		"comments": map[string]any{"count": 1}, "layouts": map[string]any{"expanded": lay, "compact": lay}}
}

func woDocOf(t testing.TB, ents ...map[string]any) rt.Doc {
	t.Helper()
	m := slack.Message{Type: "message", TS: "1762700000.000300", User: "U0", Text: "look"}
	for i, e := range ents {
		raw, _ := json.Marshal(e)
		m.Attachments = append(m.Attachments, slack.Attachment{ID: i + 1, FromURL: "https://tracker.example.com/x", WorkObjectEntity: raw})
	}
	return rt.FromMessage(codeRes{}, &m)
}

// woCards are the laid-out cards' frames (radius 12, an otl-ter border,
// no hover layer).
func woCards(v *View) []image.Rectangle {
	var out []image.Rectangle
	for _, b := range v.d.boxes {
		if b.kind == bBorder && b.radius == 12 && b.hov == 0 && b.fill.A > 0 {
			out = append(out, b.r)
		}
	}
	return out
}

// woTexts are the laid-out frags' texts, the hover layers' (hov) or
// the static ones'.
func woTexts(v *View, hov bool) string {
	var b strings.Builder
	for _, f := range v.d.frags {
		if f.kind == fText && f.sh != nil && (f.hov != 0) == hov {
			b.WriteString(f.sh.str)
			b.WriteByte(' ')
		}
	}
	return b.String()
}

func woStyle(f WorkObjectFlags) *Style {
	st := newTestStyle()
	st.SetWorkObjects(f)
	return st
}

// A lone card: the meta line (the header title), then the expanded card
// at most 480 wide with its header, fields and the footer's "Updated …"
// line (work_objects_refresh_timestamp) and primary action.
func TestWorkObjectCard(t *testing.T) {
	st := woStyle(WorkObjectFlags{Rearrange: true, RefreshTimestamp: true, CommentSync: true, Locale: "en-US"})
	v := layoutAt(st, woDocOf(t, woEntity("W:A0TEST:T1", "Draw work objects", true, true)), Options{Channel: "C1", TS: "1762700000.000300"}, 900)
	cards := woCards(v)
	if len(cards) != 1 {
		t.Fatalf("%d cards", len(cards))
	}
	if w := cards[0].Dx(); w != 480 {
		t.Errorf("card width %d, want 480 (customMaxWidth)", w)
	}
	static := woTexts(v, false)
	flat := strings.ReplaceAll(static, " ", "") // words shape apart ("TASK-" "1")
	for _, want := range []string{"Tracker", "Draw work objects", "TASK-1 · Clack", "Status", "In progress", "Project", "Clack desktop", "Updated", "Start work"} {
		if !strings.Contains(flat, strings.ReplaceAll(want, " ", "")) {
			t.Errorf("card text %q lacks %q", static, want)
		}
	}
	hover := woTexts(v, true)
	for _, want := range []string{"Preview in Slack", "Open", "Refresh"} {
		if !strings.Contains(hover, want) {
			t.Errorf("hover layers %q lack %q", hover, want)
		}
	}
	if strings.Contains(static, "Preview in Slack") || strings.Contains(static, "Refresh") {
		t.Error("hover-only text drawn at rest")
	}
	// without the refresh timestamp the header carries the time and the
	// footer only the actions
	st2 := woStyle(WorkObjectFlags{Rearrange: true, Locale: "en-US"})
	v2 := layoutAt(st2, woDocOf(t, woEntity("W:A0TEST:T1", "Draw work objects", true, true)), Options{Channel: "C1", TS: "1762700000.000300"}, 900)
	if s := woTexts(v2, false); strings.Contains(s, "Updated") {
		t.Errorf("footer time without work_objects_refresh_timestamp: %q", s)
	}
}

// Rearranged (work_objects_rearrangement), two cards share a row as
// compact cards (FileGallery --v3: two columns, 8px apart, cells at most
// 354); otherwise they stack under "2 attachments", 8px apart.
func TestWorkObjectRearrangement(t *testing.T) {
	d := func() rt.Doc {
		return woDocOf(t, woEntity("W:A0TEST:D1", "Roadmap", true, false), woEntity("W:A0TEST:D2", "Notes", true, false))
	}
	on := layoutAt(woStyle(WorkObjectFlags{Rearrange: true, Locale: "en-US"}), d(), Options{}, 900)
	c := woCards(on)
	if len(c) != 2 || c[0].Min.Y != c[1].Min.Y || c[0].Dx() != 354 || c[1].Min.X != c[0].Max.X+8 {
		t.Fatalf("rearranged cards %v, want two 354px cells side by side", c)
	}
	if s := woTexts(on, false); strings.Contains(s, "Status") || !strings.Contains(s, "2 attachments") {
		t.Errorf("rearranged: compact cards under \"2 attachments\", got %q", s)
	}
	off := layoutAt(woStyle(WorkObjectFlags{Locale: "en-US"}), d(), Options{}, 900)
	c = woCards(off)
	if len(c) != 2 || c[1].Min.Y != c[0].Max.Y+8 || c[0].Min.X != c[1].Min.X {
		t.Fatalf("stacked cards %v", c)
	}
	if s := woTexts(off, false); !strings.Contains(s, "2 attachments") || !strings.Contains(s, "Status") {
		t.Errorf("not rearranged: expanded cards under \"2 attachments\", got %q", s)
	}
}

type woRec struct {
	recHandler
	evs []WorkObjectEvent
}

func (r *woRec) WorkObject(ev WorkObjectEvent) { r.evs = append(r.evs, ev) }

// The card's click and the actions bar's Open reach the handler as
// work object events; the bar draws only while the card is hovered.
func TestWorkObjectClicks(t *testing.T) {
	h := &woRec{}
	hs := &harness{st: woStyle(WorkObjectFlags{Rearrange: true, RefreshTimestamp: true, Locale: "en-US"}),
		v: New(woDocOf(t, woEntity("W:A0TEST:T1", "Draw work objects", true, true)), Options{Channel: "C1", TS: "1762700000.000300"}), h: h, w: 900}
	hs.frame()
	cards := woCards(hs.v)
	if len(cards) != 1 {
		t.Fatalf("%d cards", len(cards))
	}
	r := cards[0]
	// the card body
	p := f32.Pt(float32(r.Min.X+40), float32(r.Max.Y-60))
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p}, press(p, 0), release(p, 20))
	if len(h.evs) != 1 || h.evs[0].Action != WOClick || h.evs[0].Att == nil || h.evs[0].Channel != "C1" {
		t.Fatalf("card click: %+v", h.evs)
	}
	// the bar's first button (Open) sits 8px in from the top right
	var open image.Rectangle
	for _, hit := range hs.v.d.hits {
		if tg := hs.v.d.targets[hit.t]; tg.kind == tWorkObject && tg.id == "open" {
			open = hit.r
		}
	}
	if open.Empty() || open.Min.Y < r.Min.Y+8 {
		t.Fatalf("no Open button in the bar (%v, card %v)", open, r)
	}
	q := f32.Pt(float32(open.Min.X+open.Max.X)/2, float32(open.Min.Y+open.Max.Y)/2)
	// a second later: two clicks within 400ms are a double click (tapCount)
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: q}, press(q, time.Second), release(q, time.Second+20*time.Millisecond))
	if len(h.evs) != 2 || h.evs[1].Action != WOOpen {
		t.Fatalf("Open: %+v", h.evs)
	}
	shown := 0
	for i := range hs.v.d.hovers {
		if hs.v.d.hovers[i].shown(hs.v.hover) && hs.v.d.hovers[i].bar {
			shown++
		}
	}
	if shown != 1 {
		t.Errorf("the bar isn't shown with its own button hovered (%d)", shown)
	}
}

// The flexpane's Details (WorkObjectDetails): the full layout's fields,
// label and value in a row from 496px, and "Updated …".
func TestWorkObjectDetails(t *testing.T) {
	e := woEntity("W:A0TEST:T1", "Draw work objects", true, true)
	full := e["layouts"].(map[string]any)["expanded"]
	e["layouts"].(map[string]any)["full"] = full
	e["ts"] = "1762699700"
	raw, _ := json.Marshal(e)
	ent := workobject.Parse(raw)
	wo := rt.WorkObjectFromEntity(codeRes{}, ent, "")
	d := rt.Doc{Blocks: []rt.Block{{Kind: rt.AttachmentBlock, Att: &rt.Attachment{WorkObject: wo}}}}
	v := layoutAt(woStyle(WorkObjectFlags{Locale: "en-US"}), d, Options{WorkObjectDetails: true}, 600)
	s := woTexts(v, false)
	for _, want := range []string{"Status", "In progress", "Project", "Clack desktop", "Updated"} {
		if !strings.Contains(s, want) {
			t.Errorf("details %q lack %q", s, want)
		}
	}
	if len(woCards(v)) != 0 {
		t.Error("the Details tab drew a card")
	}
}

// TestWorkObjectShots saves the cards, light and dark (the
// messages-audit-shots workflow sets MESSAGES_AUDIT_SHOTS_DIR): a lone
// task at rest and hovered (the actions bar, "Preview in Slack", the
// footer's Refresh), two docs rearranged side by side, the same two
// stacked under their meta line without work_objects_rearrangement, and
// the flexpane's Details body.
func TestWorkObjectShots(t *testing.T) {
	dir := os.Getenv("MESSAGES_AUDIT_SHOTS_DIR")
	if dir == "" {
		t.Skip("MESSAGES_AUDIT_SHOTS_DIR not set (the messages-audit-shots workflow)")
	}
	task := func() rt.Doc {
		return woDocOf(t, woEntity("W:A0TEST:T1", "Draw work object cards like Slack", true, true))
	}
	pair := func() rt.Doc {
		return woDocOf(t, woEntity("W:A0TEST:D1", "Clack roadmap", true, false), woEntity("W:A0TEST:D2", "Meeting notes", true, false))
	}
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		pal := LightPalette()
		if dark {
			pal = DarkPalette()
		}
		for _, c := range []struct {
			name  string
			doc   func() rt.Doc
			flags WorkObjectFlags
			hover bool
			opts  Options
		}{
			{"card", task, WorkObjectFlags{Rearrange: true, RefreshTimestamp: true, CommentSync: true}, false, Options{}},
			{"card-hover", task, WorkObjectFlags{Rearrange: true, RefreshTimestamp: true, CommentSync: true}, true, Options{}},
			{"card-no-refresh-timestamp", task, WorkObjectFlags{Rearrange: true}, false, Options{}},
			{"rearranged", pair, WorkObjectFlags{Rearrange: true, RefreshTimestamp: true}, false, Options{}},
			{"stacked", pair, WorkObjectFlags{RefreshTimestamp: true}, false, Options{}},
		} {
			c.flags.Locale = "en-US"
			st := NewStyle(themeShaper(), &gradImages{cache: map[string]paint.ImageOp{}}, pal)
			st.SetWorkObjects(c.flags)
			c.opts.Channel, c.opts.TS = "C1", "1762700000.000300"
			v := New(c.doc(), c.opts)
			var r input.Router
			var ops op.Ops
			const w, h, pad = 820, 560, 20
			frame := func() {
				ops.Reset()
				paint.FillShape(&ops, pal.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
				tr := op.Offset(image.Pt(pad, pad)).Push(&ops)
				gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
					Constraints: layout.Exact(image.Pt(w-2*pad, h-2*pad))}
				v.Layout(gtx, st, &recHandler{})
				tr.Pop()
				r.Frame(&ops)
			}
			frame()
			if c.hover {
				cards := woCards(v)
				if len(cards) == 0 {
					t.Fatal("no card")
				}
				cr := cards[0]
				r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(pad+cr.Min.X+60), float32(pad+cr.Max.Y-50))})
				frame()
				frame()
			}
			frame()
			img := pixeltest.Render(t, w, h, &ops)
			fh, err := os.Create(filepath.Join(dir, "work-object-"+c.name+"-"+mode+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(fh, img); err != nil {
				t.Fatal(err)
			}
			fh.Close()
		}
	}
}
