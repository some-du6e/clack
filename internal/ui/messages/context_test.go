package messages

import (
	"encoding/json"
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/ctxclick"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

const (
	tsCtxLink = "1700000010.000100"
	tsCtxFile = "1700000011.000100"
)

// ctxHost records the overlays the list shows.
type ctxHost struct {
	coreHost
	overlays []popups.Overlay
	navs     []string
}

func (h *ctxHost) Navigate(r string) { h.navs = append(h.navs, r) }

func (h *ctxHost) ShowOverlay(o popups.Overlay) { h.overlays = append(h.overlays, o) }

// menus are the menus shown (other overlays, like popups' async pump,
// are skipped).
func (h *ctxHost) menus() []*popups.Menu {
	var out []*popups.Menu
	for _, o := range h.overlays {
		if m, ok := o.(*popups.Menu); ok {
			out = append(out, m)
		}
	}
	return out
}

func labels(m *popups.Menu) []string {
	var out []string
	for _, it := range m.Items() {
		if it.Separator {
			out = append(out, "-")
			continue
		}
		out = append(out, it.Label)
	}
	return out
}

// ctxEnv is a channel view over a real input.Router with a link, a
// mention, a channel link and a file in synthetic messages.
type ctxEnv struct {
	t     *testing.T
	h     *ctxHost
	v     *ChannelView
	r     input.Router
	ops   op.Ops
	now   time.Time
	clock time.Duration
}

func newCtxEnv(t *testing.T) *ctxEnv {
	t.Helper()
	return newCtxEnvIn(t, tGen, []slack.Message{
		{Type: "message", TS: tsCtxLink, User: "UALICE", Text: "see <https://example.com/doc|the doc> and ask <@UBOB> in <#" + tGen + "> today please"},
		{Type: "message", TS: tsCtxFile, User: "UBOB", Files: []slack.File{{
			ID: "F0CTX1", Name: "report.pdf", Title: "report.pdf", Mimetype: "application/pdf", Filetype: "pdf", PrettyType: "PDF", Size: 2048,
			URLPrivate:         "https://files.slack.com/files-pri/T0266FRGM-F0CTX1/report.pdf",
			URLPrivateDownload: "https://files.slack.com/files-pri/T0266FRGM-F0CTX1/download/report.pdf",
			Permalink:          "https://hackclub.slack.com/files/UBOB/F0CTX1/report.pdf",
		}}},
	})
}

// newCtxEnvIn shows msgs in channel ch (created unless it is #general).
func newCtxEnvIn(t *testing.T, ch string, msgs []slack.Message) *ctxEnv {
	t.Helper()
	return newCtxEnvSetup(t, ch, msgs, nil)
}

// newCtxEnvSetup is newCtxEnvIn with setup run on the app first.
func newCtxEnvSetup(t *testing.T, ch string, msgs []slack.Message, setup func(app *core.App)) *ctxEnv {
	t.Helper()
	app, _ := newTestApp(t)
	if setup != nil {
		setup(app)
	}
	if ch != tGen {
		app.S.PutConv(slack.Conversation{ID: ch, Name: "ctx", IsChannel: true, IsMember: true, NumMembers: 3})
	}
	app.S.SetLatest(ch, msgs, false)
	e := &ctxEnv{t: t, h: &ctxHost{coreHost: coreHost{app: app, th: theme.New(false)}}, now: time.Now()}
	e.v = NewChannelView(e.h, ch)
	e.v.Preview = true
	until(t, 5*time.Second, "the rows laid out", e.frame, func() bool {
		for _, m := range msgs {
			if e.row(m.TS) == nil {
				return false
			}
		}
		return true
	})
	for k := 0; k < 3; k++ {
		e.frame()
	}
	prev := openURL
	t.Cleanup(func() { openURL = prev })
	return e
}

func (e *ctxEnv) frame() {
	e.ops.Reset()
	e.now = e.now.Add(20 * time.Millisecond)
	gtx := layout.Context{Ops: &e.ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(900, 700)), Now: e.now, Source: e.r.Source()}
	e.v.Layout(gtx)
	e.r.Frame(&e.ops)
}

// row is ts's laid-out, visible row.
func (e *ctxEnv) row(ts string) *row {
	s := e.v.s
	for i := s.visible[0]; i < s.visible[1] && i < len(s.items); i++ {
		if s.items[i].key == ts && s.heights[i] > 0 {
			return s.rows[ts]
		}
	}
	return nil
}

// find is the first point (view coordinates) of ts's body where ok holds
// for the richview hit there.
func (e *ctxEnv) find(ts string, what string, ok func(richview.Hit) bool) f32.Point {
	e.t.Helper()
	s := e.v.s
	r := e.row(ts)
	if r == nil {
		e.t.Fatalf("row %s isn't on screen", ts)
	}
	top := s.pos[s.sel.keyIdx[ts]]
	for y := 1; y < r.bodyRect.Dy(); y += 2 {
		for x := 1; x < r.bodyRect.Dx(); x += 2 {
			p := f32.Pt(float32(x)+.5, float32(y)+.5)
			if ok(r.rv.HitAt(p)) {
				return p.Add(f32.Pt(float32(r.bodyRect.Min.X), float32(top+r.bodyRect.Min.Y)))
			}
		}
	}
	e.t.Fatalf("no %s in row %s", what, ts)
	return f32.Point{}
}

// press presses b (with mods) at p and releases it.
func (e *ctxEnv) press(p f32.Point, b pointer.Buttons, mods key.Modifiers) {
	e.clock += time.Second
	e.r.Queue(
		pointer.Event{Kind: pointer.Move, Position: p, Source: pointer.Mouse, Time: e.clock},
		pointer.Event{Kind: pointer.Press, Position: p, Source: pointer.Mouse, Buttons: b, Modifiers: mods, Time: e.clock + 10*time.Millisecond},
		pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Mouse, Modifiers: mods, Time: e.clock + 60*time.Millisecond},
	)
	for k := 0; k < 3; k++ {
		e.frame()
	}
}

func (e *ctxEnv) rightClick(p f32.Point) { e.press(p, pointer.ButtonSecondary, 0) }

// menu is the only menu shown since n menus, or fails.
func (e *ctxEnv) menu(n int, what string) *popups.Menu {
	e.t.Helper()
	ms := e.h.menus()
	if len(ms) != n+1 {
		e.t.Fatalf("%s: %d menus opened, want 1", what, len(ms)-n)
	}
	return ms[n]
}

func hasLabel(m *popups.Menu, l string) bool {
	for _, s := range labels(m) {
		if s == l {
			return true
		}
	}
	return false
}

var (
	onText = func(h richview.Hit) bool { return h.Kind == richview.HitNone && h.Text && h.EmojiURL == "" }
	onLink = func(h richview.Hit) bool { return h.Kind == richview.HitLink }
	onUser = func(h richview.Hit) bool { return h.Kind == richview.HitUser && h.ID == "UBOB" }
	onChan = func(h richview.Hit) bool { return h.Kind == richview.HitChannel }
	onFile = func(h richview.Hit) bool { return h.Kind == richview.HitFile }
)

// A secondary press anywhere on a message opens Slack's message actions
// context menu: the hover toolbar's group, then More actions.
func TestContextMenuOnMessageBody(t *testing.T) {
	e := newCtxEnv(t)
	e.rightClick(e.find(tsCtxLink, "plain text", onText))
	m := e.menu(0, "right-click on the body text")
	got := labels(m)
	// the share row is the toolbar's (6bWJ): "Share message…" without
	// private_message_forwarding
	want := []string{"Add reaction…", "Reply in thread", "Share message…", "Add to-do", "-"}
	if len(got) < len(want) || strings.Join(got[:len(want)], "|") != strings.Join(want, "|") {
		t.Fatalf("menu starts %q, want %q", got, want)
	}
	for _, l := range []string{"Mark unread", "Copy link", "Copy message"} {
		if !hasLabel(m, l) {
			t.Errorf("no %q in %q", l, got)
		}
	}
	if e.v.s.sel.active {
		t.Error("the right-click started a selection")
	}
}

// What a right-click opens depends on what is under the pointer.
func TestContextMenuTargets(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"link", testContextMenuOnLink},
		{"mentions", testContextMenuOnMentions},
		{"file", testContextMenuOnFile},
		{"selection", testContextMenuOnSelection},
		{"sender name", testContextMenuOnSenderName},
		{"mac ctrl+click", testContextMenuMacCtrlClick},
		{"custom response sender", testContextMenuCustomResponseSender},
	} {
		t.Run(c.name, c.run)
	}
}

// On a link: the desktop shell's link menu (Copy Link, Open Link); Open
// Link opens it like a click. A plain click on the link still opens it
// and shows no menu.
func testContextMenuOnLink(t *testing.T) {
	e := newCtxEnv(t)
	var opened []string
	openURL = func(u string) { opened = append(opened, u) }
	p := e.find(tsCtxLink, "a link", onLink)
	e.rightClick(p)
	m := e.menu(0, "right-click on a link")
	if got := labels(m); strings.Join(got, "|") != "Copy Link|Open Link" {
		t.Fatalf("link menu %q", got)
	}
	if len(opened) != 0 {
		t.Fatalf("the right-click opened %q", opened)
	}
	m.Items()[1].Do()
	if len(opened) != 1 || opened[0] != "https://example.com/doc" {
		t.Fatalf("Open Link opened %q", opened)
	}
	e.press(p, pointer.ButtonPrimary, 0)
	if len(opened) != 2 {
		t.Errorf("a click on the link opened %q (want it opened again)", opened)
	}
	if n := len(e.h.menus()); n != 1 {
		t.Errorf("the click opened a menu (%d menus)", n)
	}
}

// A user mention opens the member menu, a channel link the channel menu.
func testContextMenuOnMentions(t *testing.T) {
	e := newCtxEnv(t)
	e.rightClick(e.find(tsCtxLink, "a user mention", onUser))
	if m := e.menu(0, "right-click on @bob"); !hasLabel(m, "Copy member ID") {
		t.Errorf("mention menu %q, want the member menu", labels(m))
	}
	e.rightClick(e.find(tsCtxLink, "a channel link", onChan))
	if m := e.menu(1, "right-click on #general"); !hasLabel(m, "Copy") || hasLabel(m, "Add reaction…") {
		t.Errorf("channel link menu %q, want the channel menu", labels(m))
	}
}

// A file card opens Slack's file menu.
func testContextMenuOnFile(t *testing.T) {
	e := newCtxEnv(t)
	e.rightClick(e.find(tsCtxFile, "the file card", onFile))
	m := e.menu(0, "right-click on a file")
	if got := strings.Join(labels(m), "|"); got != "Share file…|Copy link|Download|Save for later" {
		t.Errorf("file menu %q", got)
	}
}

// With text selected, a right-click on the message opens the text
// selection menu and keeps the selection.
func testContextMenuOnSelection(t *testing.T) {
	e := newCtxEnv(t)
	a := e.find(tsCtxLink, "plain text", onText)
	b := a.Add(f32.Pt(60, 0))
	e.clock += time.Second
	e.r.Queue(
		pointer.Event{Kind: pointer.Move, Position: a, Source: pointer.Mouse, Time: e.clock},
		pointer.Event{Kind: pointer.Press, Position: a, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Time: e.clock + 10*time.Millisecond},
		pointer.Event{Kind: pointer.Move, Position: a.Add(f32.Pt(20, 0)), Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Time: e.clock + 30*time.Millisecond},
		pointer.Event{Kind: pointer.Move, Position: b, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Time: e.clock + 50*time.Millisecond},
		pointer.Event{Kind: pointer.Release, Position: b, Source: pointer.Mouse, Time: e.clock + 70*time.Millisecond},
	)
	for k := 0; k < 3; k++ {
		e.frame()
	}
	sel := e.v.s.selectedText(e.h)
	if sel == "" {
		t.Fatal("the drag selected nothing")
	}
	e.rightClick(b)
	m := e.menu(0, "right-click on the selection")
	if got := strings.Join(labels(m), "|"); got != "Copy text|Search in Slack" {
		t.Errorf("selection menu %q", got)
	}
	if got := e.v.s.selectedText(e.h); got != sel {
		t.Errorf("the right-click changed the selection from %q to %q", sel, got)
	}
}

// Right-clicking the sender's name opens only the member menu.
func testContextMenuOnSenderName(t *testing.T) {
	e := newCtxEnv(t)
	s := e.v.s
	i := s.sel.keyIdx[tsCtxLink]
	for _, dy := range []int{8, 12, 16, 20} {
		n := len(e.h.menus())
		e.rightClick(f32.Pt(70, float32(s.pos[i]+dy)))
		ms := e.h.menus()[n:]
		if len(ms) > 1 {
			t.Fatalf("one right-click opened %d menus: %q and %q", len(ms), labels(ms[0]), labels(ms[1]))
		}
		if len(ms) == 1 && hasLabel(ms[0], "Copy member ID") {
			return
		}
	}
	t.Fatal("no menu from a right-click on the sender's name")
}

// macOS: Ctrl+click is a right-click. It opens the menus and doesn't
// select text or open the link.
func testContextMenuMacCtrlClick(t *testing.T) {
	prev := ctxclick.Mac
	ctxclick.Mac = true
	t.Cleanup(func() { ctxclick.Mac = prev })
	e := newCtxEnv(t)
	var opened []string
	openURL = func(u string) { opened = append(opened, u) }

	e.press(e.find(tsCtxLink, "plain text", onText), pointer.ButtonPrimary, key.ModCtrl)
	if m := e.menu(0, "Ctrl+click on the body"); !hasLabel(m, "Add reaction…") {
		t.Errorf("Ctrl+click menu %q, want the message menu", labels(m))
	}
	if e.v.s.sel.active {
		t.Error("Ctrl+click selected text")
	}
	e.press(e.find(tsCtxLink, "a link", onLink), pointer.ButtonPrimary, key.ModCtrl)
	if m := e.menu(1, "Ctrl+click on a link"); !hasLabel(m, "Copy Link") {
		t.Errorf("Ctrl+click on a link: %q", labels(m))
	}
	if len(opened) != 0 {
		t.Errorf("Ctrl+click opened the link %q", opened)
	}
	e.press(e.find(tsCtxFile, "the file card", onFile), pointer.ButtonPrimary, key.ModCtrl)
	if m := e.menu(2, "Ctrl+click on a file"); !hasLabel(m, "Download") {
		t.Errorf("Ctrl+click on a file: %q", labels(m))
	}
}

// A Slackbot custom response's sender (the team's icon and name) has no
// right-click menu, as in Slack; its body still opens the message menu.
func testContextMenuCustomResponseSender(t *testing.T) {
	const ch, ts = "C0CTXCR", "1700000900.000100"
	e := newCtxEnvIn(t, ch, []slack.Message{
		{Type: "message", TS: ts, User: tBot, Subtype: core.SubtypeSlackbotResponse, Text: "a synthetic automated answer"},
	})
	r := e.row(ts)
	if !r.custom {
		t.Fatal("the row isn't drawn as a custom response")
	}
	s := e.v.s
	top := s.pos[s.sel.keyIdx[ts]]
	for _, p := range []f32.Point{
		f32.Pt(float32(r.bodyRect.Min.X+4), float32(top+r.bodyRect.Min.Y-10)), // the team name, above the body
		f32.Pt(float32(r.bodyRect.Min.X-30), float32(top+r.bodyRect.Min.Y)),   // the team icon in the gutter
	} {
		e.rightClick(p)
		if ms := e.h.menus(); len(ms) != 0 {
			t.Errorf("right-click on the custom sender at %v opened %q", p, labels(ms[0]))
		}
	}
	e.rightClick(e.find(ts, "body text", onText))
	if m := e.menu(0, "right-click on the custom response's body"); !hasLabel(m, "Add reaction…") {
		t.Errorf("body menu %q, want the message menu", labels(m))
	}
}

// Right-clicks on the images in a message, as Slack answers them (web
// client a09b625d90aa: should_show_message_contextmenu Ay9+ leaves <img>
// and links to the desktop shell; its menus are main.bundle.cjs
// buildMenuForLink / buildMenuForImage, the same on macOS, Windows and
// Linux in 4.53.276):
//
//   - an image block's or a classic attachment's image is AttachmentImage,
//     the CSS background of an <a href>: Copy Link, Open Link, for the
//     link (the image block's image_url, the attachment's
//     getExternalSourceUrl);
//   - a section's accessory image (BaseImageElement, a background div):
//     the message actions menu;
//   - a reaction's emoji (an <img>): Copy Image, Copy Image URL; its
//     count (text): no menu; the rest of the pill: the message's menu;
//   - a bare image link's preview is a v3 image card, whose own context
//     menu (renderV3Attachment's tv) takes the whole card: Copy link.

const (
	tsImgBlock = "1700000020.000100"
	tsImgAtt   = "1700000021.000100"
	tsImgAcc   = "1700000022.000100"
	tsImgReact = "1700000023.000100"
	tsImgCard  = "1700000024.000100"

	imgURL       = "https://example.com/img/400x200/chart.png"
	imgEmojiLink = "https://emoji.slack-edge.com/T0266FRGM/party/0a1b2c3d4e5f6a7b.png"
)

// imgMenuMsgs are the messages, one per test: the harness is 700px
// tall, and the list keeps to its newest message.
var imgMenuMsgs = map[string]slack.Message{
	tsImgBlock: {Type: "message", TS: tsImgBlock, User: "UALICE", Text: "chart",
		Blocks: json.RawMessage(`[{"type":"image","block_id":"i1","image_url":"` + imgURL + `","alt_text":"chart"}]`)},
	tsImgAtt: {Type: "message", TS: tsImgAtt, BotID: "B0EMOJI", Username: "emojibot", Text: "<" + imgEmojiLink + ">", Attachments: []slack.Attachment{{
		ID: 1, Fallback: "128x128px image", Title: "party.png", FromURL: imgEmojiLink, ImageURL: imgEmojiLink, ImageWidth: 128, ImageHeight: 128}}},
	tsImgAcc: {Type: "message", TS: tsImgAcc, User: "UALICE", Text: "build passed",
		Blocks: json.RawMessage(`[{"type":"section","block_id":"s1","text":{"type":"mrkdwn","text":"build passed"},` +
			`"accessory":{"type":"image","image_url":"` + imgURL + `","alt_text":"badge"}}]`)},
	tsImgReact: {Type: "message", TS: tsImgReact, User: "UBOB", Text: "new emoji",
		Reactions: []slack.Reaction{{Name: "party", Count: 2, Users: []string{"UALICE", "UBOB"}}}},
	tsImgCard: {Type: "message", TS: tsImgCard, BotID: "B0EMOJI", Username: "emojibot", Text: "<" + imgEmojiLink + ">", Attachments: []slack.Attachment{{
		ID: 1, Fallback: "128x128px image", FromURL: imgEmojiLink, OriginalURL: imgEmojiLink, ImageURL: imgEmojiLink, ImageWidth: 128, ImageHeight: 128}}},
}

// imgMenuEnv shows message ts alone, with :party: a custom emoji.
func imgMenuEnv(t *testing.T, ts string) *ctxEnv {
	t.Helper()
	return newCtxEnvSetup(t, tGen, []slack.Message{imgMenuMsgs[ts]}, func(app *core.App) {
		app.S.SetEmojiList(map[string]string{"party": imgEmojiLink})
	})
}

// imageAt is the middle of message ts's only viewer image, in view
// coordinates.
func (e *ctxEnv) imageAt(ts string) f32.Point {
	e.t.Helper()
	r := e.row(ts)
	if r == nil {
		e.t.Fatalf("row %s isn't on screen", ts)
	}
	rs := r.rv.ImageRects()
	if len(rs) != 1 {
		e.t.Fatalf("row %s has %d images, want 1", ts, len(rs))
	}
	top := e.v.s.pos[e.v.s.sel.keyIdx[ts]]
	c := rs[0].R.Min.Add(rs[0].R.Size().Div(2))
	return f32.Pt(float32(r.bodyRect.Min.X+c.X)+.5, float32(top+r.bodyRect.Min.Y+c.Y)+.5)
}

// clipOf runs a DoCtx row and returns what it put on the clipboard.
func clipOf(t *testing.T, it popups.MenuItem) string {
	t.Helper()
	if it.DoCtx == nil {
		t.Fatalf("%q copies nothing", it.Label)
	}
	var r input.Router
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(100, 100))}
	it.DoCtx(gtx)
	r.Frame(&ops)
	_, b, _ := r.WriteClipboard()
	return string(b)
}

// linkMenuDoes checks a link menu for link: its rows, what Copy Link
// copies and what Open Link opens.
func linkMenuDoes(t *testing.T, m *popups.Menu, link, what string, opened *[]string) {
	t.Helper()
	if got := strings.Join(labels(m), "|"); got != "Copy Link|Open Link" {
		t.Fatalf("%s: menu %q, want the link menu Copy Link|Open Link", what, got)
	}
	if got := clipOf(t, m.Items()[0]); got != link {
		t.Errorf("%s: Copy Link copied %q, want %q", what, got, link)
	}
	n := len(*opened)
	m.Items()[1].Do()
	if len(*opened) != n+1 || (*opened)[n] != link {
		t.Errorf("%s: Open Link opened %q, want %q", what, *opened, link)
	}
}

// Right-clicks on each kind of image a message draws.
func TestContextMenuOnImages(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"image block", testContextMenuOnImageBlock},
		{"attachment image", testContextMenuOnAttachmentImage},
		{"accessory image", testContextMenuOnAccessoryImage},
		{"reaction", testContextMenuOnReaction},
		{"image card", testContextMenuOnImageCard},
	} {
		t.Run(c.name, c.run)
	}
}

// An image block's image is its link's background: the link menu for
// image_url.
func testContextMenuOnImageBlock(t *testing.T) {
	e := imgMenuEnv(t, tsImgBlock)
	var opened []string
	openURL = func(u string) { opened = append(opened, u) }
	e.rightClick(e.imageAt(tsImgBlock))
	linkMenuDoes(t, e.menu(0, "right-click on an image block"), imgURL, "image block", &opened)
}

// A classic attachment's image (a bot posting an image link, the
// preview titled): the link menu for getExternalSourceUrl, here the
// from_url off Slack's hosts.
func testContextMenuOnAttachmentImage(t *testing.T) {
	e := imgMenuEnv(t, tsImgAtt)
	var opened []string
	openURL = func(u string) { opened = append(opened, u) }
	e.rightClick(e.imageAt(tsImgAtt))
	linkMenuDoes(t, e.menu(0, "right-click on an attachment image"), imgEmojiLink, "attachment image", &opened)
}

// A section's accessory image is BaseImageElement's background div: the
// message list opens the message's own menu.
func testContextMenuOnAccessoryImage(t *testing.T) {
	e := imgMenuEnv(t, tsImgAcc)
	e.rightClick(e.imageAt(tsImgAcc))
	m := e.menu(0, "right-click on an accessory image")
	if !hasLabel(m, "Add reaction…") || !hasLabel(m, "Copy link") || hasLabel(m, "Copy Image") {
		t.Errorf("accessory image menu %q, want the message actions menu", labels(m))
	}
}

// reactionPoint is a point of message ts's first reaction pill, dx px
// from its left edge, on its middle line (view coordinates).
func (e *ctxEnv) reactionPoint(ts string, dx int) f32.Point {
	e.t.Helper()
	r := e.row(ts)
	if r == nil || len(r.reactRects) == 0 {
		e.t.Fatalf("row %s has no reaction pill on screen", ts)
	}
	pill := r.reactRects[0]
	top := e.v.s.pos[e.v.s.sel.keyIdx[ts]]
	return f32.Pt(float32(pill.Min.X+dx)+.5, float32(top+pill.Min.Y+pill.Dy()/2)+.5)
}

// A reaction pill: its emoji is an <img> (Copy Image, Copy Image URL for
// the emoji's image), its count text has no menu, its padding is the
// message's.
func testContextMenuOnReaction(t *testing.T) {
	e := imgMenuEnv(t, tsImgReact)
	es := int(mt.reactEmoji) // PxPerDp 1
	e.rightClick(e.reactionPoint(tsImgReact, 8+es/2))
	m := e.menu(0, "right-click on a reaction's emoji")
	if got := strings.Join(labels(m), "|"); got != "Copy Image|Copy Image URL" {
		t.Fatalf("reaction emoji menu %q, want the image menu", got)
	}
	if got := clipOf(t, m.Items()[1]); got != imgEmojiLink {
		t.Errorf("Copy Image URL copied %q, want the emoji's %q", got, imgEmojiLink)
	}
	e.rightClick(e.reactionPoint(tsImgReact, 8+es+4+2))
	if n := len(e.h.menus()); n != 1 {
		t.Errorf("a right-click on the reaction's count opened a menu (%d menus)", n)
	}
	e.rightClick(e.reactionPoint(tsImgReact, 2))
	if m := e.menu(1, "right-click on a reaction's padding"); !hasLabel(m, "Add reaction…") {
		t.Errorf("reaction padding menu %q, want the message actions menu", labels(m))
	}
}

// The preview of a bare image link is a v3 image card: its own menu
// takes the whole card, image included (Copy link; Remove preview only
// for the sender), as in Slack.
func testContextMenuOnImageCard(t *testing.T) {
	e := imgMenuEnv(t, tsImgCard)
	e.rightClick(e.imageAt(tsImgCard))
	m := e.menu(0, "right-click on an image card")
	if got := strings.Join(labels(m), "|"); got != "Copy link" {
		t.Fatalf("image card menu %q, want Copy link", got)
	}
	if got := clipOf(t, m.Items()[0]); got != imgEmojiLink {
		t.Errorf("Copy link copied %q, want %q", got, imgEmojiLink)
	}
}

// rpCtxHost is rpHost recording the overlays the list shows.
type rpCtxHost struct {
	rpHost
	overlays []popups.Overlay
}

func (h *rpCtxHost) ShowOverlay(o popups.Overlay) { h.overlays = append(h.overlays, o) }

func (h *rpCtxHost) menus() []*popups.Menu {
	var out []*popups.Menu
	for _, o := range h.overlays {
		if m, ok := o.(*popups.Menu); ok {
			out = append(out, m)
		}
	}
	return out
}

// Under a plugin that patches ReactionBar (WhoReacted, OwlMode: the pill's
// children come back through the plugin's tree), a right-click on a
// reaction's emoji is still the desktop shell's image menu for the emoji,
// and one on its count still opens nothing, as on the native pill.
func TestContextMenuOnPatchedReaction(t *testing.T) {
	tt, u, rh := rpEnv(t, false)
	h := &rpCtxHost{rpHost: rh}
	v := NewChannelView(h, rpChan)
	v.Preview = true
	var r input.Router
	ops := new(op.Ops)
	now := time.Now()
	var clock time.Duration
	frame := func() {
		ops.Reset()
		now = now.Add(20 * time.Millisecond)
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(rpW, rpH)),
			Now: now, Source: r.Source()}
		slackc.Frame(gtx)
		v.Layout(gtx)
		r.Frame(ops)
	}
	rightClick := func(p f32.Point) {
		clock += time.Second
		r.Queue(
			pointer.Event{Kind: pointer.Move, Position: p, Source: pointer.Mouse, Time: clock},
			pointer.Event{Kind: pointer.Press, Position: p, Source: pointer.Mouse, Buttons: pointer.ButtonSecondary, Time: clock + 10*time.Millisecond},
			pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Mouse, Time: clock + 60*time.Millisecond},
		)
		for k := 0; k < 3; k++ {
			frame()
		}
	}
	// where the native pill draws the first custom emoji and its count:
	// the patched pill draws them there too (TestPatchedReactionPillLikeNative)
	until(t, 10*time.Second, "the native pills", frame, func() bool {
		row := v.s.rows[rpCustom]
		return row != nil && len(row.reactRects) >= 3 && len(row.pills) >= 3 && len(row.pills[0].emojiAt) > 0 && !row.pills[0].countAt.Empty()
	})
	row := v.s.rows[rpCustom]
	pill, pl := row.reactRects[0], row.pills[0]
	mid := func(r image.Rectangle) image.Point { return r.Min.Add(r.Size().Div(2)) }
	emojiPt, countPt := pill.Min.Add(mid(pl.emojiAt[0].r)), pill.Min.Add(mid(pl.countAt))
	wantURL := pl.emojiAt[0].url

	install(t, tt, rpPass)
	until(t, 10*time.Second, "the ReactionBar patch", frame, func() bool { return slackc.Patched("ReactionBar") })
	until(t, 15*time.Second, "the bar's tree", frame, func() bool {
		return u.anyTree(`"reactionKey":"message-` + rpCustom + `-` + rpChan + `"`)
	})
	for k := 0; k < 10; k++ {
		frame()
	}
	at := func(p image.Point) f32.Point {
		top := v.s.pos[v.s.sel.keyIdx[rpCustom]]
		return f32.Pt(float32(p.X)+.5, float32(top+p.Y)+.5)
	}
	rightClick(at(emojiPt))
	ms := h.menus()
	if len(ms) != 1 {
		t.Fatalf("a right-click on the patched pill's emoji opened %d menus, want 1", len(ms))
	}
	var got []string
	for _, it := range ms[0].Items() {
		got = append(got, it.Label)
	}
	if strings.Join(got, "|") != "Copy Image|Copy Image URL" {
		t.Fatalf("patched pill emoji menu %q, want the image menu", got)
	}
	if c := clipOf(t, ms[0].Items()[1]); c != wantURL {
		t.Errorf("Copy Image URL copied %q, want the emoji's %q", c, wantURL)
	}
	rightClick(at(countPt))
	if n := len(h.menus()); n != 1 {
		t.Errorf("a right-click on the patched pill's count opened a menu (%d menus)", n)
	}
}
