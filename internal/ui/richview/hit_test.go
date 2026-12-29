package richview

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"net/url"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/hovercard"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func TestHitTargets(t *testing.T) {
	t.Run("OwnedEllipsesStayWithTheirCard", testOwnedEllipsesStayWithTheirCard)
	t.Run("HitAtSlackImageTargets", testHitAtSlackImageTargets)
	t.Run("ExternalSourceURL", testExternalSourceURL)
	t.Run("HTTPImageBlockLoads", testHTTPImageBlockLoads)
}

// bodyEnv lays a message body out at off in a window with a window-wide
// handler under it (the ui root's tracker), runs the hover card
// controller after it each frame, and can leave the body out of a frame
// (another Activity tab, a recycled row).
type bodyEnv struct {
	t    *testing.T
	r    input.Router
	ops  op.Ops
	st   *Style
	v    *View
	c    *hovercard.Controller
	ptr  image.Point
	off  image.Point
	show bool
	now  time.Time
	bg   int
}

func newBodyEnv(t *testing.T) *bodyEnv {
	words := strings.Repeat("synthetic words wrap onto the next line ", 4)
	d := doc(para(rt.Span{Kind: rt.Channel, Text: "#general", ID: "C0GENERAL1"}, txt(" has the plan, "+words)))
	e := &bodyEnv{t: t, st: newTestStyle(), v: New(d, Options{}), c: &hovercard.Controller{}, off: image.Pt(100, 200), show: true,
		now: time.Date(2026, 11, 20, 3, 0, 0, 0, time.UTC)}
	e.c.Pointer = func() image.Point { return e.ptr }
	hovercard.SetDefault(e.c)
	t.Cleanup(func() { hovercard.SetDefault(nil) })
	e.frame()
	return e
}

func (e *bodyEnv) frame() {
	e.ops.Reset()
	gtx := layout.Context{Ops: &e.ops, Now: e.now, Source: e.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(1000, 800))}
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: &e.bg, Kinds: pointer.Move | pointer.Enter | pointer.Leave}); !ok {
			break
		}
	}
	bg := clip.Rect{Max: image.Pt(1000, 800)}.Push(gtx.Ops)
	event.Op(gtx.Ops, &e.bg)
	bg.Pop()
	if e.show {
		st := op.Offset(e.off).Push(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(400, 800)}
		e.v.Layout(g, e.st, &recHandler{})
		st.Pop()
	}
	e.c.Frame(e.now, false, false)
	e.r.Frame(&e.ops)
}

func (e *bodyEnv) wait(d time.Duration) {
	e.now = e.now.Add(d)
	e.frame()
}

func (e *bodyEnv) move(p image.Point) {
	e.ptr = p
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(p.X), float32(p.Y))})
	e.wait(10 * time.Millisecond)
}

// mention is the #channel's window box.
func (e *bodyEnv) mention() image.Rectangle {
	return e.v.targetBounds(findFrag(e.t, &e.v.d, "#general").target).Add(e.off)
}

// Karim's #welcome-to-hack-club card (2026-11-20): a body hovered on its
// #channel, left out of a frame while the pointer went elsewhere, then
// drawn again. Gio gave its new handler only a Cancel, which ends a press
// and not the hover, so the body went on reporting the channel with an
// anchor of its old local pointer moved by the pointer's travel, and a
// card opened with nothing under it. Slack's spans unmount with the row
// and mount unhovered.
func TestBodyMissedFrameForgetsHover(t *testing.T) {
	e := newBodyEnv(t)
	m := e.mention()
	e.move(m.Min.Add(m.Size().Div(2)))
	if p, ok := e.c.Pending(); !ok || p.ChannelID != "C0GENERAL1" {
		t.Fatalf("on the #channel: pending %v %+v", ok, p)
	}
	e.show = false // another tab
	e.wait(10 * time.Millisecond)
	e.move(image.Pt(30, 120)) // the pointer goes to the filter chips
	e.show = true             // back
	e.wait(10 * time.Millisecond)
	e.wait(hovercard.ShowDelay + 10*time.Millisecond)
	if req, _, open := e.c.Open(); open {
		t.Fatalf("a card opened with the pointer at %v, the body at %v: anchor %v (the mention is at %v)", e.ptr, e.off, req.Anchor, e.mention())
	}
	if p, ok := e.c.Pending(); ok {
		t.Fatalf("a card is pending with the pointer at %v: anchor %v", e.ptr, p.Anchor)
	}
	if e.v.Pointer() {
		t.Error("the body still thinks the pointer is on it")
	}
}

// The body moving under a resting pointer (a scroll, a list laying out
// again, a pane narrowing it): the probe's Leave tells it where the
// pointer is now. Off the #channel, its pending card is dropped and its
// open card closes 250ms later (Chromium's hover update: mouseleave);
// still on it, the card opens over where it is now and doesn't follow
// it after.
func TestBodyMovedUnderRestingPointer(t *testing.T) {
	e := newBodyEnv(t)
	m := e.mention()
	at := m.Min.Add(m.Size().Div(2))
	e.move(at)
	e.wait(100 * time.Millisecond)
	// a line up: the pointer is on the body's second line, plain words
	e.off.Y -= m.Dy() + 4
	e.wait(10 * time.Millisecond)
	e.wait(10 * time.Millisecond)
	if !e.v.Pointer() {
		t.Fatal("the body is still under the pointer but doesn't know it")
	}
	e.wait(hovercard.ShowDelay)
	if req, _, open := e.c.Open(); open {
		t.Fatalf("the #channel moved off the pointer and its card opened anyway, at %v (the mention is at %v)", req.Anchor, e.mention())
	}

	// back under the pointer, 3px off: the card opens over it as it is
	e.off.Y += m.Dy() + 4 - 3
	e.wait(10 * time.Millisecond)
	e.wait(10 * time.Millisecond)
	e.wait(hovercard.ShowDelay + 10*time.Millisecond)
	req, _, open := e.c.Open()
	if !open {
		t.Fatal("no card with the pointer resting on the #channel")
	}
	if want := e.mention(); req.Anchor != want {
		t.Errorf("the card opened anchored at %v, the mention is at %v", req.Anchor, want)
	}
	// open, the body moves off the pointer: the 250ms close
	e.off.Y -= 2 * m.Dy()
	e.wait(10 * time.Millisecond)
	e.wait(10 * time.Millisecond)
	e.wait(hovercard.HideDelay + 10*time.Millisecond)
	if _, _, open := e.c.Open(); open {
		t.Error("the card stayed open after its #channel moved out from under the pointer")
	}
}

// A body that unmounts takes its open card with it at once.
func TestBodyUnmountClosesCard(t *testing.T) {
	e := newBodyEnv(t)
	m := e.mention()
	e.move(m.Min.Add(m.Size().Div(2)))
	e.wait(hovercard.ShowDelay + 10*time.Millisecond)
	e.wait(10 * time.Millisecond)
	if _, _, open := e.c.Open(); !open {
		t.Fatal("no card")
	}
	e.show = false
	e.wait(10 * time.Millisecond)
	if _, _, open := e.c.Open(); open {
		t.Error("the card outlived its body's unmount")
	}
}

// queue sends a Move to p without a frame (several land between frames).
func (e *bodyEnv) queue(p image.Point) {
	e.ptr = p
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(p.X), float32(p.Y))})
}

// words is a point on the body's plain words, a line under the #channel.
func (e *bodyEnv) words() image.Point {
	m := e.mention()
	return image.Pt(m.Max.X+40, m.Max.Y+m.Dy()/2+4)
}

// The probe's Leave is older than the body's own events in a frame: the
// layout moved the body (the probe's Leave, at the pointer's place then)
// and the pointer then moved onto the #channel. The Move wins: the card
// pending is the channel's, over where it is. (23c6d543 read the probe
// after the Move: the body went back to the words.)
func TestBodyMoveAfterLayoutMoveWins(t *testing.T) {
	e := newBodyEnv(t)
	e.move(e.words())
	if !e.v.Pointer() {
		t.Fatal("the body isn't hovered")
	}
	if _, ok := e.c.Pending(); ok {
		t.Fatal("the words reported a card")
	}
	e.off.Y += 5 // a layout move under the resting pointer
	e.wait(10 * time.Millisecond)
	m := e.mention()
	e.queue(m.Min.Add(m.Size().Div(2))) // then onto the #channel
	e.wait(10 * time.Millisecond)
	p, ok := e.c.Pending()
	if !ok || p.ChannelID != "C0GENERAL1" {
		t.Fatalf("the pointer moved onto the #channel after the layout moved: pending %v %+v", ok, p)
	}
	if p.Anchor != m {
		t.Errorf("anchor %v, the mention is at %v", p.Anchor, m)
	}
}

// Two Moves between frames, the second off the #channel: the probe hears
// only the first (it is off the probe from then on), the body both. The
// body is on the words, and no card opens. (23c6d543 let the probe's
// Leave, at the first Move, win: the body stayed on the #channel and its
// card opened with the pointer on the words, anchored off by the second
// Move.)
func TestBodyTwoMovesBetweenFrames(t *testing.T) {
	e := newBodyEnv(t)
	m := e.mention()
	at := m.Min.Add(m.Size().Div(2))
	e.move(at)
	if p, ok := e.c.Pending(); !ok || p.ChannelID != "C0GENERAL1" {
		t.Fatalf("on the #channel: pending %v %+v", ok, p)
	}
	e.queue(at.Add(image.Pt(3, 0))) // still on it
	e.queue(e.words())              // off it
	e.wait(10 * time.Millisecond)
	e.wait(10 * time.Millisecond)
	if !e.v.Pointer() {
		t.Fatal("the body isn't hovered")
	}
	if p, ok := e.c.Pending(); ok {
		t.Fatalf("the pointer is on the words and the #channel's card is pending, anchored at %v", p.Anchor)
	}
	e.wait(hovercard.ShowDelay + 10*time.Millisecond)
	if req, _, open := e.c.Open(); open {
		t.Fatalf("a card opened with the pointer on the words: anchor %v (the mention is at %v)", req.Anchor, m)
	}
	// and the other way: two Moves ending on the #channel
	e.queue(e.words().Add(image.Pt(5, 0)))
	e.queue(at)
	e.wait(10 * time.Millisecond)
	if p, ok := e.c.Pending(); !ok || p.Anchor != m {
		t.Fatalf("two Moves ending on the #channel: pending %v, anchor %v, the mention is at %v", ok, p.Anchor, m)
	}
}

// A body keeps each trigger's Popover side while it is drawn (Slack's
// Popover state, under stickyPosition), and drops it when it misses a
// frame (its spans unmounted).
func TestBodyKeepsPopoverSide(t *testing.T) {
	e := newBodyEnv(t)
	m := e.mention()
	at := m.Min.Add(m.Size().Div(2))
	e.move(at)
	e.wait(hovercard.ShowDelay + 10*time.Millisecond)
	if _, _, open := e.c.Open(); !open {
		t.Fatal("no card")
	}
	e.c.SetPlaced(true) // the root placed it on the opposite side
	e.wait(10 * time.Millisecond)
	e.move(e.words())
	e.wait(hovercard.HideDelay + 10*time.Millisecond)
	e.move(at)
	if p, ok := e.c.Pending(); !ok || !p.Opposite {
		t.Fatalf("back on the #channel: pending %v, opposite %v; want the side its card was left on", ok, p.Opposite)
	}
	e.move(e.words())
	e.show = false
	e.wait(10 * time.Millisecond)
	e.show = true
	e.wait(10 * time.Millisecond)
	e.move(at)
	if p, ok := e.c.Pending(); !ok || p.Opposite {
		t.Fatalf("after a missed frame: pending %v, opposite %v; want a new Popover's side", ok, p.Opposite)
	}
}

// A clamp's "…" that a component card owns is the card's: the card draws
// it (paintAbove with its tag), so it goes when a plugin hides the card and
// isn't painted a second time over everything by paintEllipses, which
// draws only the static ones. Round 3 painted every "…" there: twice on
// every clamped card under any plugin CSS, and left on top of the next
// block when the card was hidden.
func testOwnedEllipsesStayWithTheirCard(t *testing.T) {
	// a link preview (MessageAttachmentGeneric v3) clamps its title and
	// text to two lines with a "…"
	long := strings.Repeat("a long link preview title that has to be clamped ", 12)
	d := embedDoc(t, "text only")
	att := attBlock(t, d).Att
	att.Title = []rt.Span{txt(long)}
	att.Text = []rt.Block{para(txt(long))}
	st := newTestStyle()

	plain := layoutAt(st, d, Options{}, 320)
	static := 0
	for i := range plain.d.frags {
		if staticEllipsis(&plain.d.frags[i]) {
			static++
		}
	}
	if static == 0 {
		t.Fatal("the unpatched link preview clamps nothing: no \"…\" to check")
	}

	patchAll(t)
	v := layoutAt(st, d, Options{}, 320)
	owned := 0
	for i := range v.d.frags {
		f := &v.d.frags[i]
		if !f.ell {
			continue
		}
		if f.comp == 0 && f.hov == 0 {
			t.Errorf("frag %d: the patched card's \"…\" has no owner", i)
			continue
		}
		if staticEllipsis(f) {
			t.Errorf("frag %d: a component's \"…\" counts as static, so paintEllipses paints it again", i)
		}
		owned++
	}
	if owned == 0 {
		t.Fatal("the patched card has no \"…\"")
	}

	// a hover layer's "…" is its layer's too
	if staticEllipsis(&frag{ell: true, hov: 1}) {
		t.Error("a hover layer's \"…\" counts as static: drawn while its card isn't hovered")
	}
	if !staticEllipsis(&frag{ell: true}) || staticEllipsis(&frag{}) {
		t.Error("staticEllipsis is wrong for a plain \"…\" or a plain frag")
	}
}

// The image hit tests reach the new API only through these.

// hitLink is the link a hit image is the background of.
func hitLink(h Hit) string { return h.Link }

// extSourceURL is AttachmentMedia's externalSourceUrl.
func extSourceURL(a *rt.Attachment) string { return externalSourceURL(a) }

// extAtt is an attachment with these links.
func extAtt(title, orig, app, from string) rt.Attachment {
	return rt.Attachment{TitleLink: title, OriginalURL: orig, AppUnfurlURL: app, FromURL: from}
}

// What a right-click on each kind of image in a message is over, as
// Slack's web client draws them (build a09b625d90aa) and its desktop
// shell builds the menu (main.bundle.cjs buildMenuForElement, 4.53.276):
//
//   - an image block (Image, 8plt) and a classic attachment's image_url
//     (AttachmentMedia → AttachmentImage, UvHM renderLink) are the CSS
//     background of an <a href>: the shell's link menu for the href,
//     the image block's image_url, the attachment's getExternalSourceUrl
//     (title_link, original_url, app_unfurl_url, a from_url off Slack's
//     hosts) or its image_url;
//   - Block Kit's image element (BaseImageElement: a section's accessory,
//     a context block's image) is a background div, no <img> and no
//     link: the message list's own menu;
//   - an emoji is an <img>: the shell's image menu.

func hitMid(v *View, r image.Rectangle) Hit {
	return v.HitAt(f32.Pt(float32(r.Min.X+r.Dx()/2)+.5, float32(r.Min.Y+r.Dy()/2)+.5))
}

func blocksDoc(js string) rt.Doc {
	m := slack.Message{Type: "message", TS: "1762700000.000200", User: "U0", Blocks: json.RawMessage(js)}
	return rt.FromMessage(codeRes{}, &m)
}

func testHitAtSlackImageTargets(t *testing.T) {
	img := clickImg(400, 200, "hit")
	emojiLink := "https://emoji.slack-edge.com/T0266FRGM/party/0a1b2c3d4e5f6a7b.png"
	links := []struct {
		name string
		doc  rt.Doc
		link string
	}{
		{"image block", blocksDoc(`[{"type":"image","block_id":"i1","image_url":"` + img + `","alt_text":"chart"}]`), img},
		{"a bot's image link", attDoc("<"+emojiLink+">", slack.Attachment{ID: 1, Fallback: "128x128px image", Title: "party.png",
			FromURL: emojiLink, ImageURL: img, ImageWidth: 128, ImageHeight: 128}), emojiLink},
		{"title link", attDoc("", slack.Attachment{ID: 1, Title: "Chart", TitleLink: "https://example.com/chart",
			ImageURL: img, ImageWidth: 400, ImageHeight: 200}), "https://example.com/chart"},
		{"from a workspace link", attDoc("", slack.Attachment{ID: 1, Title: "Chart", FromURL: "https://hackclub.slack.com/archives/C0GENERAL/p1700000000000100",
			ImageURL: img, ImageWidth: 400, ImageHeight: 200}), img},
	}
	for _, c := range links {
		hs, _ := clickHarness(c.doc)
		rs := hs.v.ImageRects()
		if len(rs) != 1 {
			t.Errorf("%s: %d images", c.name, len(rs))
			continue
		}
		h := hitMid(hs.v, rs[0].R)
		if h.Kind != HitImage || hitLink(h) != c.link {
			t.Errorf("%s: kind %d link %q, want an image in the link %q", c.name, h.Kind, hitLink(h), c.link)
		}
	}

	// a section's accessory image: BaseImageElement, the message's menu
	acc := blocksDoc(`[{"type":"section","block_id":"s1","text":{"type":"mrkdwn","text":"build passed"},` +
		`"accessory":{"type":"image","image_url":"` + img + `","alt_text":"badge"}}]`)
	hs, _ := clickHarness(acc)
	rs := hs.v.ImageRects()
	if len(rs) != 1 {
		t.Fatalf("accessory: %d images", len(rs))
	}
	if h := hitMid(hs.v, rs[0].R); h.Kind != HitNone || h.EmojiURL != "" || hitLink(h) != "" {
		t.Errorf("accessory image: kind %d emoji %q link %q, want nothing (the message's menu)", h.Kind, h.EmojiURL, hitLink(h))
	}

	// a context block's image: the same element, inline (drawn with no
	// target of its own)
	ctx := blocksDoc(`[{"type":"context","block_id":"c1","elements":[{"type":"image","image_url":"` + img + `","alt_text":"logo"},` +
		`{"type":"mrkdwn","text":"from CI"}]}]`)
	hs, _ = clickHarness(ctx)
	found := false
	for i := range hs.v.d.imgs {
		im := &hs.v.d.imgs[i]
		if im.url == "" || strings.HasPrefix(im.url, iconURL) {
			continue
		}
		found = true
		if h := hitMid(hs.v, im.r); h.EmojiURL != "" || h.Kind != HitNone || hitLink(h) != "" {
			t.Errorf("context image: kind %d emoji %q link %q, want nothing (the message's menu)", h.Kind, h.EmojiURL, hitLink(h))
		}
	}
	if !found {
		t.Fatal("the context block drew no image")
	}
}

// getExternalSourceUrl (Dv89 uN): title_link, then original_url, then
// app_unfurl_url, then a from_url not on a Slack workspace host, with a
// query that only escapes its ampersands unescaped (lodash unescape).
func testExternalSourceURL(t *testing.T) {
	for _, c := range []struct {
		title, orig, app, from string
		want                   string
	}{
		{"https://t.example/", "https://o.example/", "", "https://f.example/", "https://t.example/"},
		{"", "https://o.example/", "https://a.example/", "https://f.example/", "https://o.example/"},
		{"", "", "https://a.example/", "https://f.example/", "https://a.example/"},
		{"", "", "", "https://emoji.slack-edge.com/T0/x/1.png", "https://emoji.slack-edge.com/T0/x/1.png"},
		{"", "", "", "https://hackclub.slack.com/archives/C1/p1700000000000100", ""},
		{"", "", "", "https://hackclub.enterprise.slack.com/archives/C1", ""},
		{"", "", "", "https://app.slack.com/client/T0/C1", ""},
		{"", "", "", "https://files.slack.com/files-pri/T0-F1/a.png", ""},
		{"", "", "", "https://a.b.example.slack.com/x", "https://a.b.example.slack.com/x"},
		{"https://e.example/p?a=1&amp;b=2", "", "", "", "https://e.example/p?a=1&b=2"},
		{"https://e.example/p?a=1&amp;b=2&c=3", "", "", "", "https://e.example/p?a=1&amp;b=2&c=3"},
		{"", "", "", "", ""},
	} {
		a := extAtt(c.title, c.orig, c.app, c.from)
		if got := extSourceURL(&a); got != c.want {
			t.Errorf("title_link %q original_url %q app_unfurl_url %q from_url %q: %q, want %q", c.title, c.orig, c.app, c.from, got, c.want)
		}
	}
}

// An @mention is Slack's MemberLink, a ProfileHoverTrigger: resting on it
// reports the member at the mention's bounds; plain text reports nothing;
// a click closes the card.
func TestMentionHoverCard(t *testing.T) {
	c := &hovercard.Controller{}
	ptr := image.Point{}
	c.Pointer = func() image.Point { return ptr }
	hovercard.SetDefault(c)
	defer hovercard.SetDefault(nil)
	t0 := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)

	hs := newHarness(doc(para(txt("ping "), rt.Span{Kind: rt.User, Text: "@robin", ID: "U0FAKEPROF"}, txt(" please"))), &recHandler{})
	at := func(p f32.Point) {
		ptr = image.Pt(int(p.X+.5), int(p.Y+.5)) // the view sits at the window origin
		hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
	}
	f := findFrag(t, &hs.v.d, "@robin")
	at(center(findFrag(t, &hs.v.d, "please")))
	c.Frame(t0, false, false)
	if _, ok := c.Pending(); ok {
		t.Fatal("plain text reported a trigger")
	}
	at(center(f))
	hs.frame()
	c.Frame(t0, false, false)
	req, ok := c.Pending()
	if !ok || req.UserID != "U0FAKEPROF" {
		t.Fatalf("hovering the mention: pending=%v %+v", ok, req)
	}
	// the element's bounding rect: its words and its pill's box (its
	// padding), all its line boxes when it wraps
	want := fragRect(f)
	for _, b := range hs.v.d.boxes {
		if b.inline && b.target == f.target {
			want = want.Union(b.r)
		}
	}
	if req.Anchor != want || want == fragRect(f) {
		t.Errorf("anchor %v, want the mention's bounds %v (its words %v and its pill)", req.Anchor, want, fragRect(f))
	}
	hs.frame()
	c.Frame(t0.Add(hovercard.ShowDelay), false, false)
	if _, _, open := c.Open(); !open {
		t.Fatal("no card after 350ms on the mention")
	}
	p := center(f)
	hs.send(press(p, time.Second), release(p, time.Second+20*time.Millisecond))
	c.Frame(t0.Add(time.Second), false, false)
	if _, _, open := c.Open(); open {
		t.Fatal("clicking the mention left the hover card open")
	}
}

// A canvas's channel mention (Options.Canvas) reports the canvas's own
// card (Request.Canvas, HovercardImpl's 250ms open), not the message
// ChannelHoverCard; a channel-tab slug whose tab has a peek (TabSlugPeek)
// reports the tab's peek (Request.Tab), one without (TabSlugCard) the
// channel card.
func TestCanvasChannelAndTabSlugCards(t *testing.T) {
	c := &hovercard.Controller{}
	ptr := image.Point{}
	c.Pointer = func() image.Point { return ptr }
	hovercard.SetDefault(c)
	defer hovercard.SetDefault(nil)
	t0 := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	hover := func(hs *harness, word string) hovercard.Request {
		t.Helper()
		p := center(findFrag(t, &hs.v.d, word))
		ptr = image.Pt(int(p.X+.5), int(p.Y+.5))
		hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
		c.Frame(t0, false, false)
		req, ok := c.Pending()
		if !ok {
			t.Fatalf("hovering %q reported nothing", word)
		}
		return req
	}

	d := doc(para(txt("see "), rt.Span{Kind: rt.Channel, Text: "#general", ID: "C0GENERAL1"}, txt(" today")))
	hs := newHarness(d, &recHandler{})
	hs.v = New(d, Options{Canvas: true})
	hs.frame()
	req := hover(hs, "#general")
	if !req.Canvas || req.ChannelID != "C0GENERAL1" || req.Buttons || req.Delay != hovercard.CanvasShowDelay {
		t.Fatalf("canvas channel mention: %+v", req)
	}
	hs.frame()
	c.Frame(t0.Add(hovercard.CanvasShowDelay), false, false)
	if r, _, open := c.Open(); !open || !r.Canvas {
		t.Fatalf("no canvas card after 250ms: %+v %v", r, open)
	}
	c.Close()

	// the same mention in a message: the ChannelHoverCard
	hs = newHarness(d, &recHandler{})
	req = hover(hs, "#general")
	if req.Canvas || !req.Buttons || req.Delay != 0 {
		t.Fatalf("message channel mention: %+v", req)
	}
	c.Close()

	// channel-tab slugs
	defer func(p, cd func(ch, tab string) bool) { TabSlugPeek, TabSlugCard = p, cd }(TabSlugPeek, TabSlugCard)
	TabSlugPeek = func(ch, tab string) bool { return tab == "code" }
	TabSlugCard = func(ch, tab string) bool { return tab != "code" }
	slug := func(tab, text string) rt.Span {
		return rt.Span{Kind: rt.Channel, Text: text, ID: "C0CODE00001", URL: "https://fake.slack.com/archives/C0CODE00001/tabs/" + tab}
	}
	hs = newHarness(doc(para(slug("code", "Code"), txt(" and "), slug("Ct0GONE", "Gone"))), &recHandler{})
	req = hover(hs, "Code")
	if req.Tab != "code" || req.ChannelID != "C0CODE00001" || req.Buttons {
		t.Fatalf("the Code tab's slug: %+v, want its peek", req)
	}
	c.Close()
	req = hover(hs, "Gone")
	if req.Tab != "" || req.ChannelID != "C0CODE00001" || !req.Buttons {
		t.Fatalf("an unresolved tab's slug: %+v, want the channel card", req)
	}
}

// sessionFetch is the image fetcher cmd/clack gives a signed-in session's
// image cache (imgcache.SessionFetch).
func sessionFetch(c *slack.Client, authed imgcache.Fetcher) imgcache.Fetcher {
	return imgcache.SessionFetch(c.CredentialsOK, authed)
}

// imgBare reports whether nothing draws under im while it loads or once
// it failed.
func imgBare(im imgPrim) bool { return im.bare }

// Karim's weather icon (#clack, α.112): a message unfurl whose image block
// is a 64×64 icon on a plain-http third-party host drew an empty box (its
// title and collapse caret were fine). Slack's client loads a block's
// image through AttachmentImage (boot-shared UvHM), whose source is
// getImgProxyUrl(url, {height, sizeForRetina, rotate}) (client-boot
// d0up): the URL itself only when it's https on one of Slack's hosts,
// anything else (plain http included) the team's image proxy
// (getTeamImgProxyUrlRoot, rUVB: image_proxy_url, else slack-imgs.com)
// as ?c=1&o1=ro&url=<the URL> (no wi/he: AttachmentImage passes the
// height alone and the size options need both). Clack's fetcher refused
// any URL that wasn't https before it got to the proxy. The box is the
// API's image_width × image_height (Image, 8plt), and the image is the
// box's CSS background (.c-message_attachment__image, an inset 1px
// otl-ter ring, radius 8), so the box stays empty while the image loads
// or if it fails. Fixtures are synthetic.

// testHTTPImageBlockLoads: the gallery's coverage/http image (a message
// unfurl, its image block a 64×64 icon on http://icons.example.net) draws
// a 64×64 box whose image loads with the session's fetcher
// (imgcache.SessionFetch, as cmd/clack builds it) through Slack's image
// proxy, https://slack-imgs.com/?c=1&o1=ro&url=…, without the session's
// cookie, and never from the icon's own host (which answers 404).
func testHTTPImageBlockLoads(t *testing.T) {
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
	ts := fs.GalleryTS("coverage/http image")
	if ts == "" {
		t.Fatal("no gallery message coverage/http image")
	}
	pg, err := c.History(ctx, fakeslack.GalleryChannelID, slack.HistoryOpts{Oldest: ts, Inclusive: true, Limit: 1})
	if err != nil || len(pg.Messages) != 1 || pg.Messages[0].TS != ts {
		t.Fatalf("conversations.history from %s: %v (%+v)", ts, err, pg)
	}
	m := pg.Messages[0]
	d := rt.FromMessage(codeRes{}, &m)
	imgs := imgcache.New(sessionFetch(c, func(_ context.Context, raw string) ([]byte, error) {
		t.Errorf("the session's credentials asked for %s", raw)
		return nil, errors.New("not the session's")
	}), "", nil)
	st := newTestStyle()
	st.Images = imgs
	v := New(d, Options{})
	draw := func() {
		var ops op.Ops
		v.Layout(testGtx(&ops, 600), st, &recHandler{})
	}
	draw()
	ims := imgsWithURL(&v.d, fakeslack.GalleryHTTPImage)
	if len(ims) != 1 {
		t.Fatalf("%d images drawn from %s, want the image block's one (images %+v)", len(ims), fakeslack.GalleryHTTPImage, v.d.imgs)
	}
	im := ims[0]
	if got := im.r.Size(); got != image.Pt(64, 64) {
		t.Errorf("image block box %v, want its image_width × image_height, 64×64", got)
	}
	for end := time.Now().Add(20 * time.Second); imgs.Pending() > 0 && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	if _, ok := imgs.Get(im.url, im.px); !ok {
		t.Fatalf("%s didn't load (failed: %v; loads %+v)", im.url, imgs.Failed(im.url, im.px), fs.PhotoLoads())
	}
	draw()
	want := "https://slack-imgs.com/?c=1&o1=ro&url=" + url.QueryEscape(fakeslack.GalleryHTTPImage)
	proxied := 0
	for _, l := range fs.PhotoLoads() {
		switch l.Host {
		case "icons.example.net":
			t.Errorf("loaded from the icon's own host: %+v", l)
		case "slack-imgs.com":
			proxied++
			if l.URL != want || l.Cookie {
				t.Errorf("proxy load %+v, want %s without the session's cookie", l, want)
			}
		}
	}
	if proxied != 1 {
		t.Errorf("%d loads through the image proxy, want 1 (loads %+v)", proxied, fs.PhotoLoads())
	}
}

// TestImageBlockEmptyUntilLoaded: while an image block's image loads, and
// if it fails, its box is Slack's empty c-message_attachment__image (the
// image is a CSS background; only the 1px ring shows), not the
// placeholder tile Clack draws under other images.
func TestImageBlockEmptyUntilLoaded(t *testing.T) {
	const u = "http://icons.example.net/img/120x80/pending.png"
	d := kitDoc(t, `[{"type":"image","image_url":"`+u+`","alt_text":"pending","image_width":120,"image_height":80,"image_bytes":2048}]`)
	pal := LightPalette()
	st := NewStyle(themeShaper(), noImages{}, pal)
	const w, h = 400, 200
	v := layoutAt(st, d, Options{}, w)
	ims := imgsWithURL(&v.d, u)
	if len(ims) != 1 || !imgBare(ims[0]) {
		t.Fatalf("image block images %+v: want one bare box (nothing under it)", ims)
	}
	r := ims[0].r
	if r.Size() != image.Pt(120, 80) {
		t.Errorf("box %v, want 120×80", r)
	}
	var ops op.Ops
	paint.FillShape(&ops, pal.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
	v.Layout(testGtx(&ops, w), st, &recHandler{})
	img := pixeltest.Render(t, w, h, &ops)
	in := r.Inset(4)
	if n := pixeltest.Count(img, in, pal.Placeholder, 3); n > 0 {
		t.Errorf("%d placeholder pixels inside the pending image block's box", n)
	}
	if n, all := pixeltest.Count(img, in, pal.Panel, 3), in.Dx()*in.Dy(); n < all*95/100 {
		t.Errorf("%d of %d px inside the pending box are the background", n, all)
	}
}

// The pointer coming to a message's plain words, crossing them and leaving
// asks for no frame (its row has a hover of its own: External); a link's
// hover does. Another owner's view (a search result's card, which shows
// Pointer) gets its frame for coming and going.
func TestBodyCrossedAsksForNoFrame(t *testing.T) {
	for _, external := range []bool{true, false} {
		e := newBodyEnv(t)
		e.v.External = external
		bg := keepAll{}
		asks := func(what string, p image.Point, want bool) {
			t.Helper()
			e.wait(10 * time.Millisecond)
			e.wait(10 * time.Millisecond)
			e.r.WakeupTime()
			e.r.Source().KeepMoves(&e.bg, bg)
			e.frame() // the window under it keeps every move
			e.r.WakeupTime()
			e.queue(p)
			if _, asked := e.r.WakeupTime(); asked != want {
				t.Errorf("External %v, %s: asked for a frame %v, want %v", external, what, asked, want)
			}
		}
		w, m := e.words(), e.mention()
		asks("the window", image.Pt(20, 20), false)
		asks("onto the words", w, !external)
		asks("along them", w.Add(image.Pt(30, 0)), false)
		asks("onto the #channel", m.Min.Add(m.Size().Div(2)), true)
		asks("back to the words", w, true)
		asks("off the body", image.Pt(20, 20), !external)
		e.wait(10 * time.Millisecond)
		if e.v.Pointer() {
			t.Error("the pointer left and the body still has it")
		}
	}
}

type keepAll struct{}

func (keepAll) KeepMove(pointer.Event) bool { return true }
