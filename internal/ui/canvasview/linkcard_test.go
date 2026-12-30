package canvasview

import (
	"encoding/json"
	"fmt"
	"html"
	"image"
	"image/color"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/io/pointer"
	"gioui.org/layout"
	"github.com/some-du6e/clack/internal/canvas"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/theme"
)

func TestCanvasLinkCards(t *testing.T) {
	t.Run("CardURLSafe", testCardURLSafe)
	t.Run("CardPermalinks", testCardPermalinks)
	t.Run("CardPublicLinkShape", testCardPublicLinkShape)
}

// lightboxHost records the media viewer's opens.
type lightboxHost struct {
	testHost
	opened []string
}

func (h *lightboxHost) OpenLightbox(img richtext.Image, _ core.Message) {
	h.opened = append(h.opened, img.URL)
}

// A file embedded in a canvas keeps its click (the review of 93ab723be:
// its card had no filetype, mode or URLs, so a PDF, zip or .docx asked
// for a download with no URL and nothing happened): an image opens the
// media viewer on the original, any other file previewFile's file
// details, which Clack has as the file's page; never a download.
func TestCanvasFileClick(t *testing.T) {
	h := &lightboxHost{testHost: testHost{th: theme.New(false)}}
	var urls []string
	v := New(h, "F0CANVAS01", Full, Actions{OpenURL: func(u string) { urls = append(urls, u) }})
	d := &core.CanvasDoc{Files: map[string]core.CanvasFile{
		"F0PDF": {ID: "F0PDF", Name: "q3.pdf", Title: "q3.pdf", Mime: "application/pdf", Filetype: "pdf", Mode: "hosted", PrettyType: "PDF",
			URL: "https://files.slack.com/files-pri/T1-F0PDF/q3.pdf", Download: "https://files.slack.com/files-pri/T1-F0PDF/download/q3.pdf", Permalink: "https://x.slack.com/files/U1/F0PDF/q3.pdf"},
		"F0ZIP": {ID: "F0ZIP", Name: "a.zip", Title: "a.zip", Mime: "application/zip", Filetype: "zip", Mode: "hosted", PrettyType: "Zip",
			URL: "https://files.slack.com/files-pri/T1-F0ZIP/a.zip", Download: "https://files.slack.com/files-pri/T1-F0ZIP/download/a.zip", Permalink: "https://x.slack.com/files/U1/F0ZIP/a.zip"},
		"F0IMG": {ID: "F0IMG", Name: "p.png", Title: "p.png", Mime: "image/png", Filetype: "png", Mode: "hosted", PrettyType: "PNG", IsImage: true,
			URL: "https://files.slack.com/files-pri/T1-F0IMG/p.png", Thumb: "https://files.slack.com/files-tmb/T1-F0IMG/p_720.png", ThumbW: 720, ThumbH: 480,
			Permalink: "https://x.slack.com/files/U1/F0IMG/p.png"},
	}}
	file := func(id string) *richtext.File {
		rd, ok := v.richDoc(d, &canvas.Block{Kind: canvas.File, FileID: id})
		if !ok || len(rd.Blocks) != 1 || rd.Blocks[0].File == nil {
			t.Fatalf("%s: no file block (%v, %+v)", id, ok, rd.Blocks)
		}
		return rd.Blocks[0].File
	}
	r := &handler{v: v}
	for _, id := range []string{"F0PDF", "F0ZIP"} {
		n := len(urls)
		f := file(id)
		if f.Type == "" || f.Mode == "" || f.Download == "" {
			t.Errorf("%s: the card has type %q mode %q download %q (the canvas file's)", id, f.Type, f.Mode, f.Download)
		}
		r.OpenFile(f)
		if len(urls) != n+1 || urls[n] != d.Files[id].Permalink {
			t.Errorf("%s: the click opened %v, want its page %s", id, urls[n:], d.Files[id].Permalink)
		}
	}
	r.OpenFile(file("F0IMG"))
	if len(h.opened) != 1 || h.opened[0] != d.Files["F0IMG"].URL {
		t.Errorf("the image opened the viewer on %v, want its original %s", h.opened, d.Files["F0IMG"].URL)
	}
}

// setUnfurl makes link's cards name the container ts in the fake's card
// channel, answered with m (nil: without it).
func setUnfurl(fs *fakeslack.Server, link, ts string, m *slack.Message) {
	fs.SetLinkUnfurl(link, fakeslack.CardChannel, ts, m)
}

// unfurledAs gives container m its document_unfurl.is_unfurled.
func unfurledAs(m *slack.Message, on bool) *slack.Message {
	m.DocumentUnfurl = &slack.DocumentUnfurl{IsUnfurled: on}
	return m
}

// The link card tests read the view only through these (a red tree swaps
// this file for the old code's equivalents: the Embed block's own text).

// drawnText is what block b draws as text: a link card's text, else its
// richview's.
func drawnText(b *blk) string {
	if b.card != nil {
		return cardTextOf(b.card)
	}
	if b.rv == nil {
		return ""
	}
	return b.rv.TextRange(0, b.rv.PlainLen())
}

// embedBlk is the view's first Embed block (nil: none).
func embedBlk(v *View) *blk {
	if bs := cardBlocks(v.blocks); len(bs) > 0 {
		return bs[0]
	}
	return nil
}

// embedText is the first Embed block's text ("" with none).
func embedText(v *View) string {
	if b := embedBlk(v); b != nil {
		return drawnText(b)
	}
	return ""
}

func cardTextOf(c *linkCard) string {
	var out []string
	for _, rv := range append([]*richview.View{c.title, c.content, c.body, c.alert}, c.pub.views()...) {
		if rv != nil {
			out = append(out, rv.TextRange(0, rv.PlainLen()))
		}
	}
	return strings.Join(out, "\n")
}

// cardState is the first card's kind ("empty", "loading", "fallback";
// "" with no card), its drawn size, and whether its attachment (fallback)
// is drawn without its colour bar and width cap.
func cardState(v *View) (kind string, size image.Point, borderless bool) {
	b := embedBlk(v)
	if b == nil {
		return "", image.Point{}, false
	}
	c := b.card
	kind = map[cardKind]string{cardEmpty: "empty", cardLoading: "loading", cardFallback: "fallback", cardPublic: "public",
		cardPublicLoading: "public-loading", cardWorkObject: "work-object"}[c.kind]
	if c.kind == cardFallback && c.body != nil {
		att := c.body.Doc().Blocks[0].Att
		borderless = att != nil && att.HideBorder && att.NoMaxWidth
	}
	return kind, c.size, borderless
}

// urlSafeOf is isUrlSafeFromXSS (false: the "Double-check this link" banner).
func urlSafeOf(s string) bool { return urlSafe(s) }

// permalinkOf is parsePermalink's type and ts.
func permalinkOf(s string) (typ, ts string, ok bool) {
	p, ok := parsePermalink(s)
	return p.typ, p.ts, ok
}

// publicShape is shouldRenderPublicLinkCard.
func publicShape(a *slack.Attachment) bool { return publicLinkCard(a) }

// titleHot: the first card's title last drew in its hover colour.
func titleHot(v *View) bool {
	b := embedBlk(v)
	return b != nil && b.card.titleHot
}

// titleLinkColours are the empty card's title link colours at rest and
// while hovered.
func titleLinkColours(v *View) (rest, hot color.NRGBA) {
	return v.styles.cardTitle.Palette.Link, v.styles.cardTitleHot.Palette.Link
}

// setCardTimeout makes Card's wait d for a test; the func puts it back.
func setCardTimeout(d time.Duration) func() {
	old := cardTimeout
	cardTimeout = d
	return func() { cardTimeout = old }
}

// bodyWidth is the first card's work object card's width as drawn.
func bodyWidth(v *View) int {
	if b := embedBlk(v); b != nil {
		return b.card.bodyW
	}
	return 0
}

// publicText is the first card's public link text view (nil: none).
func publicText(v *View) *richview.View {
	if b := embedBlk(v); b != nil && b.card.pub != nil {
		return b.card.pub.text
	}
	return nil
}

// cardRig opens the card canvas in a pointer rig (a real input router) and
// frames until cond holds or d passes.
func cardRig(t *testing.T, h *testHost, act Actions, d time.Duration, cond func(v *View) bool) (*pointerRig, *View) {
	t.Helper()
	act.FullView, act.SideView, act.Close = func() {}, func() {}, func() {}
	v := New(h, cardCanvasID, Full, act)
	r := &pointerRig{t: t, v: v, sz: image.Pt(1100, 900)}
	for end := time.Now().Add(d); time.Now().Before(end); {
		r.frame()
		if embedBlk(v) != nil && cond(v) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return r, v
}

// wakes reports whether the view asked for another frame after a settled
// one (an invalidation, or input events waiting).
func wakes(r *pointerRig) bool {
	r.router.WakeupTime() // the latch, from before
	r.frame()
	_, w := r.router.WakeupTime()
	return w
}

// TestRenderLinkCardPublicThumbRests: a public link card with a thumbnail
// under a resting pointer asks for no more frames (its text view used to
// be made anew every frame: a new pointer tag, an Enter, a frame), and a
// link in its text opens (the text is the attachment's Mrkdwn).
func TestRenderLinkCardPublicThumbRests(t *testing.T) {
	m := webUnfurl(cardTS)
	a := &m.Attachments[0]
	a.Text = "Read <https://example.com/docs|the docs> first"
	a.ThumbURL, a.ThumbWidth, a.ThumbHeight = "https://example.com/thumb.png", 400, 300
	h, _, _ := cardEnv(t, false, m, cardTS, nil)
	var opened []string
	r, v := cardRig(t, h, Actions{OpenURL: func(u string) { opened = append(opened, u) }}, 10*time.Second, func(v *View) bool {
		k, _, _ := cardState(v)
		return k == "public" && publicText(v) != nil
	})
	if k, _, _ := cardState(v); k != "public" || publicText(v) == nil {
		t.Fatalf("the card is %q, want public with text", k)
	}
	tv := publicText(v)
	var at image.Point
	full, _, ok := r.router.AreaBounds(tv)
	if ok {
		for _, lr := range tv.LinkRects() {
			if lr.Kind == richview.HitLink {
				at = full.Min.Add(lr.R.Min.Add(lr.R.Max).Div(2))
			}
		}
	}
	if at == (image.Point{}) {
		t.Error("the public card's text has no link")
		if ok {
			at = full.Min.Add(image.Pt(5, 5))
		}
	}
	r.queue(mouse(pointer.Move, float32(at.X), float32(at.Y)))
	for i := 0; i < 5; i++ {
		r.frame()
	}
	if wakes(r) {
		t.Error("with the pointer resting on the card's text the view keeps asking for frames")
	}
	r.click(float32(at.X), float32(at.Y))
	if len(opened) != 1 || opened[0] != "https://example.com/docs" {
		t.Errorf("the text's link opened %q, want [https://example.com/docs]", opened)
	}
}

// TestRenderLinkCardSkeletonStops: a card left loading (an attachment
// that never unfurls) shimmers for Card's wait, then holds still instead
// of asking for a frame every frame.
func TestRenderLinkCardSkeletonStops(t *testing.T) {
	defer setCardTimeout(300 * time.Millisecond)()
	h, _, _ := cardEnv(t, false, appUnfurl(cardTS, false), cardTS, nil)
	r, v := cardRig(t, h, Actions{}, 10*time.Second, func(v *View) bool {
		k, _, _ := cardState(v)
		return k == "loading"
	})
	if k, _, _ := cardState(v); k != "loading" {
		t.Fatalf("the card is %q, want loading", k)
	}
	time.Sleep(500 * time.Millisecond)
	r.frame()
	if wakes(r) {
		t.Error("the skeleton keeps shimmering past Card's wait (a frame every frame)")
	}
}

// TestRenderLinkCardWorkObjectFill: a work object's card in a canvas has
// no width cap and no border of its own (ExternalWorkObjectEntity with
// source CANVAS): it is the column's width, not 480.
func TestRenderLinkCardWorkObjectFill(t *testing.T) {
	const raw = `{"type":"message","ts":"1762500000.000100","document_unfurl":{"is_unfurled":true},"attachments":[
		{"id":1,"from_url":"https://tracker.example.com/T-1","original_url":"https://tracker.example.com/T-1","is_app_unfurl":true,
		 "work_object_entity":{"work_object_type":"external","entity_id":"W:A1:T-1","app_id":"A1","display_type":"Task",
		  "layouts":{"expanded":{"title":{"text":"Fix it"}}}}}]}`
	var m slack.Message
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	_, _, open := cardEnvURL(t, false, "https://tracker.example.com/T-1", &m, cardTS, nil)
	v, s := open(Full, image.Pt(1100, 900))
	softWait(s, v, 8*time.Second, func() bool { return bodyWidth(v) > 0 })
	_, size, _ := cardState(v)
	if w := bodyWidth(v); w != size.X || w <= 480 {
		t.Errorf("the work object card is %d wide in a %d card, want the card's width", w, size.X)
	}
	if !strings.Contains(embedText(v), "Fix it") {
		t.Errorf("the card %q has no title", embedText(v))
	}
}

// testCardURLSafe: isUrlSafeFromXSS (I5QS) decides EmptyUnfurl's "Double-
// check this link". A plain web link is safe and so is text that isn't a
// URL; a script, a ; anywhere, a ' outside the query (an http(s) query's
// is escaped), credentials, another scheme or a decoded <script aren't.
func testCardURLSafe(t *testing.T) {
	for s, want := range map[string]bool{
		"https://example.com/repo":           true,
		"":                                   true,
		"not a url at all":                   true,
		"https://example.com/?q=it's":        true,
		"data:text/plain;base64,aGVsbG8=":    true,
		"https://example.com/%E0%A4%A":       true, // decodeURIComponent throws: the patterns alone
		"javascript:alert(1)":                false,
		"https://example.com/a;b":            false,
		"https://example.com/it's":           false,
		"https://example.com/#it's":          false,
		"https://user:pw@example.com/":       false,
		"mailto:someone@example.com":         false,
		"https://example.com/%3Cscript%3E":   false,
		"data:text/html;base64,PHNjcmlwdD4=": false, // <script>
	} {
		if got := urlSafeOf(s); got != want {
			t.Errorf("urlSafe(%q) = %v, want %v", s, got, want)
		}
	}
}

// testCardPermalinks: parsePermalink (ui7s) as a card routes by it: a
// workspace host's archives (with a ts: a message; without: a channel),
// files, team, docs (not on app.slack.com), lists; anything else isn't one.
func testCardPermalinks(t *testing.T) {
	type want struct {
		typ, ts string
		ok      bool
	}
	for u, w := range map[string]want{
		"https://fake.slack.com/archives/C0FAKE00000/p1762500000000100":  {"message", "1762500000.000100", true},
		"https://fake.slack.com/archives/C0FAKE00000":                    {"message", "", true},
		"https://fake.slack.com/files/U0/F0CANVFILE1/report.pdf":         {"file", "", true},
		"https://fake.slack.com/team/U0FAKE00001":                        {"member", "", true},
		"https://fake.slack.com/docs/T0FAKE0001/F0CANVAS002":             {"quip", "", true},
		"https://fake.enterprise.slack.com/lists/T0FAKE0001/F0LIST00001": {"list", "", true},
		"https://app.slack.com/docs/T0FAKE0001/F0CANVAS002":              {"", "", false},
		"https://app.slack.com/client/T0FAKE0001/C0FAKE00000":            {"", "", false},
		"https://a.b.slack.com/archives/C0FAKE00000":                     {"", "", false},
		"https://example.com/archives/C0FAKE00000":                       {"", "", false},
	} {
		typ, ts, ok := permalinkOf(u)
		if ok != w.ok || ok && (typ != w.typ || ts != w.ts) {
			t.Errorf("%s: %q %q %v, want %q %q %v", u, typ, ts, ok, w.typ, w.ts, w.ok)
		}
	}
}

// testCardPublicLinkShape: shouldRenderPublicLinkCard: a web link's own
// preview (a title or text, not an app's, no video or audio, no blocks
// that aren't a fallback, not Slack's own callbacks); a tweet always.
func testCardPublicLinkShape(t *testing.T) {
	web := slack.Attachment{Title: "Example repo", TitleLink: cardURL, Text: "A repository", ServiceName: "example.com", OriginalURL: cardURL}
	app := web
	app.IsAppUnfurl = true
	bare := slack.Attachment{OriginalURL: cardURL}
	tweet := slack.Attachment{ServiceName: "twitter", AuthorName: "someone"}
	blocks := web
	blocks.Blocks = json.RawMessage(`[{"type":"section"}]`)
	video := web
	video.VideoHTML = "<iframe></iframe>"
	var slackbot slack.Attachment // callback_id through JSON, as Slack sends it
	if err := json.Unmarshal([]byte(`{"title":"Example repo","text":"A repository","callback_id":"slackbotresponse_button"}`), &slackbot); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		a    slack.Attachment
		want bool
	}{"web": {web, true}, "app": {app, false}, "no title or text": {bare, false}, "tweet": {tweet, true},
		"blocks": {blocks, false}, "video": {video, false}, "slackbot": {slackbot, false}} {
		if got := publicShape(&c.a); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// softWait frames for up to d while cond is false: what's drawn then is
// what the checks after it read (on code without the card, they fail
// there, not in a timeout).
func softWait(s *shooter, v *View, d time.Duration, cond func() bool) {
	for end := time.Now().Add(d); !cond() && time.Now().Before(end); {
		s.frame(func(gtx layout.Context) { v.Layout(gtx) })
		time.Sleep(10 * time.Millisecond)
	}
}

// webUnfurl is a container holding a web link's own preview (no app): what
// Slack draws as EmbeddedPublicLinkUnfurl.
func webUnfurl(ts string) *slack.Message {
	return unfurledAs(&slack.Message{Type: "message", TS: ts, Attachments: []slack.Attachment{{ID: 1,
		Title: "Example repo", TitleLink: cardURL, Text: "A synthetic repository description", ServiceName: "example.com",
		ServiceURL: "https://example.com", FromURL: cardURL, OriginalURL: cardURL, Fallback: "Example repo"}}}, true)
}

// TestRenderLinkCardPublic: a web link's own preview draws Slack's public
// link card: the title, the text, and "example.com | Added on Nov 7th,
// 2025" (when the link was added to the canvas: the container's ts).
func TestRenderLinkCardPublic(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, m := range []struct {
			mode Mode
			sz   image.Point
		}{{Full, image.Pt(1100, 900)}, {Tab, image.Pt(900, 700)}} {
			_, _, open := cardEnv(t, dark, webUnfurl(cardTS), cardTS, nil)
			v, s := open(m.mode, m.sz)
			softWait(s, v, 8*time.Second, func() bool { k, _, _ := cardState(v); return k == "public" })
			if k, _, _ := cardState(v); k != "public" {
				t.Errorf("mode %d dark %v: the card is %q, want public", m.mode, dark, k)
			}
			txt := embedText(v)
			for _, want := range []string{"Example repo", "A synthetic repository description", "example.com | Added on Nov 7th, 2025"} {
				if !strings.Contains(txt, want) {
					t.Errorf("mode %d dark %v: the card %q has no %q", m.mode, dark, txt, want)
				}
			}
			noLabel(t, v)
		}
	}
}

// TestRenderLinkCardRoutes: useEmbeddedUnfurlType's routing. A channel's
// archives link has no card in Card (EmptyUnfurl); app.slack.com/docs
// isn't a permalink, so its web preview draws; a work object with layouts
// draws its card, one without draws EmptyUnfurl.
func TestRenderLinkCardRoutes(t *testing.T) {
	const wo = `{"type":"message","ts":"1762500000.000100","document_unfurl":{"is_unfurled":true},"attachments":[
		{"id":1,"from_url":"https://tracker.example.com/T-1","original_url":"https://tracker.example.com/T-1","is_app_unfurl":true,
		 "title":"must not draw","service_name":"must not draw",
		 "work_object_entity":{"work_object_type":"external","entity_id":"W:A1:T-1","app_id":"A1","display_type":"Task",
		  "layouts":{"expanded":{"title":{"text":"Fix it"}}}}}]}`
	woMsg := func(raw string) *slack.Message {
		var m slack.Message
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		return &m
	}
	noLayouts := strings.Replace(wo, `"layouts":{"expanded":{"title":{"text":"Fix it"}}}`, `"title":"no layouts"`, 1)
	for _, c := range []struct {
		name, link string
		m          *slack.Message
		kind, has  string
	}{
		{"channel", "https://fake.slack.com/archives/C0FAKE00000", webUnfurl(cardTS), "empty", "Unable to create preview."},
		{"app docs", "https://app.slack.com/docs/T0FAKE0001/F0CANVAS002", webUnfurl(cardTS), "public", "Example repo"},
		{"work object", "https://tracker.example.com/T-1", woMsg(wo), "work-object", "Fix it"},
		{"work object without layouts", "https://tracker.example.com/T-1", woMsg(noLayouts), "empty", "Unable to create preview."},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.m.Attachments[0].OriginalURL == cardURL {
				c.m.Attachments[0].OriginalURL = c.link
			}
			_, _, open := cardEnvURL(t, false, c.link, c.m, cardTS, nil)
			v, s := open(Full, image.Pt(1100, 900))
			softWait(s, v, 8*time.Second, func() bool {
				k, _, _ := cardState(v)
				return k == c.kind && strings.Contains(embedText(v), c.has)
			})
			if k, _, _ := cardState(v); k != c.kind || !strings.Contains(embedText(v), c.has) {
				t.Errorf("kind %q text %q, want %q with %q", k, embedText(v), c.kind, c.has)
			}
			noLabel(t, v)
		})
	}
}

// TestRenderLinkCardBanner: a card whose URL isUrlSafeFromXSS refuses
// draws EmptyUnfurl's "Double-check this link" instead of its line.
func TestRenderLinkCardBanner(t *testing.T) {
	const link = "https://example.com/a;b"
	_, _, open := cardEnvURL(t, false, link, nil, cardTS, nil)
	v, s := open(Full, image.Pt(1100, 900))
	softWait(s, v, 8*time.Second, func() bool { return strings.Contains(embedText(v), "Double-check this link") })
	txt := embedText(v)
	if !strings.Contains(txt, link) || !strings.Contains(txt, "Double-check this link") || strings.Contains(txt, "Unable to create preview.") {
		t.Errorf("text %q, want the URL and the banner, no line", txt)
	}
	noLabel(t, v)
}

// TestRenderLinkCardTitleHover: EmptyUnfurl's title link is the text's
// colour at rest (primary foreground) and the base a:hover's while the
// pointer is on it (content-hgl-1: #1264a3, dark #2ba5ce).
func TestRenderLinkCardTitleHover(t *testing.T) {
	for _, dark := range []bool{false, true} {
		h, _, _ := cardEnv(t, dark, nil, cardTS, nil)
		v := New(h, cardCanvasID, Full, Actions{FullView: func() {}, SideView: func() {}, Close: func() {}})
		r := &pointerRig{t: t, v: v, sz: image.Pt(1100, 900)}
		deadline := time.Now().Add(20 * time.Second)
		for {
			r.frame()
			if b := embedBlk(v); b != nil && b.card.title != nil && strings.Contains(embedText(v), "Unable") || labelled(v) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no empty card")
			}
			time.Sleep(10 * time.Millisecond)
		}
		rest, hot := titleLinkColours(v)
		wantRest, wantHot := color.NRGBA{29, 28, 29, 255}, color.NRGBA{0x12, 0x64, 0xa3, 255}
		if dark {
			wantRest, wantHot = color.NRGBA{209, 210, 211, 255}, color.NRGBA{0x2b, 0xa5, 0xce, 255}
		}
		if rest != wantRest || hot != wantHot {
			t.Errorf("dark %v: title link %v at rest, %v hovered; want %v, %v", dark, rest, hot, wantRest, wantHot)
		}
		b := embedBlk(v)
		if b == nil || b.card.title == nil {
			t.Fatal("no title to hover")
		}
		full, _, ok := r.router.AreaBounds(b.card.title)
		if !ok {
			t.Fatal("the title has no input area")
		}
		var at image.Point
		for _, lr := range b.card.title.LinkRects() {
			if lr.Kind == richview.HitLink {
				at = full.Min.Add(lr.R.Min.Add(lr.R.Max).Div(2))
			}
		}
		if titleHot(v) {
			t.Error("the title is hot before the pointer reached it")
		}
		r.queue(mouse(pointer.Move, float32(at.X), float32(at.Y)))
		r.frame()
		if !titleHot(v) {
			t.Errorf("dark %v: the hovered title isn't drawn in its hover colour", dark)
		}
		r.queue(mouse(pointer.Move, 5, 5))
		r.frame()
		if titleHot(v) {
			t.Errorf("dark %v: the title stays hot after the pointer left", dark)
		}
	}
}

// A canvas link card in Quip's real export shape: no id, no anchor, only
// the placeholder Quip's server writes ahead of the URL.
const (
	cardCanvasID = "F0CANVCARD1"
	cardURL      = "https://example.com/repo"
	cardHTML     = `<div class="quip-canvas-content"><p id="temp:C:LC1p1" class="line">Before the card</p>` +
		`<p class='embedded-link'>Link URL: ` + cardURL + `</p></div>`
	cardTS = "1762500000.000100"
)

// cardEnv serves the card canvas, its container ch/ts answered with m (nil:
// messages.list answers without it), and opens it in mode at sz.
func cardEnv(t *testing.T, dark bool, m *slack.Message, ts string, prep func(fs *fakeslack.Server)) (*testHost, *fakeslack.Server, func(Mode, image.Point) (*View, *shooter)) {
	t.Helper()
	return cardEnvURL(t, dark, cardURL, m, ts, prep)
}

// cardEnvURL is cardEnv for a card of link.
func cardEnvURL(t *testing.T, dark bool, link string, m *slack.Message, ts string, prep func(fs *fakeslack.Server)) (*testHost, *fakeslack.Server, func(Mode, image.Point) (*View, *shooter)) {
	t.Helper()
	h, fs := newEnv(t, dark)
	doc := strings.Replace(cardHTML, "Link URL: "+cardURL, "Link URL: "+html.EscapeString(link), 1)
	d, err := canvas.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	fs.AddCanvas(fakeslack.FakeCanvas{ID: cardCanvasID, Title: "Cards", HTML: doc, Doc: d})
	setUnfurl(fs, link, ts, m)
	if prep != nil {
		prep(fs)
	}
	open := func(mode Mode, sz image.Point) (*View, *shooter) {
		v := New(h, cardCanvasID, mode, Actions{FullView: func() {}, SideView: func() {}, Close: func() {}})
		s := newShooter(t, sz)
		settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil && embedBlk(v) != nil })
		return v, s
	}
	return h, fs, open
}

// appUnfurl is a container holding a synthetic GitHub-like app unfurl, as
// Slack's GitHub app posts them (title, two short fields, a colour,
// bot_id and is_app_unfurl).
func appUnfurl(ts string, unfurled bool) *slack.Message {
	return unfurledAs(&slack.Message{Type: "message", TS: ts, BotID: "B0FAKEGH001",
		Attachments: []slack.Attachment{{ID: 1, Color: "24292f", Title: "octo/repo", TitleLink: cardURL, FromURL: cardURL, OriginalURL: cardURL,
			Text: "A synthetic repository", Fallback: "octo/repo", BotID: "B0FAKEGH001", IsAppUnfurl: true,
			Fields: []slack.AttachmentField{{Title: "Language", Value: "Go", Short: true}, {Title: "Stars", Value: "7", Short: true}}}}}, unfurled)
}

// waitCard frames until the card is kind (and its text has want, when
// set), or draws Quip's placeholder (the bug: the checks after it fail).
func waitCard(t *testing.T, s *shooter, v *View, kind, want string) {
	t.Helper()
	settle(t, s, v, "a "+kind+" card", func() bool {
		k, _, _ := cardState(v)
		return k == kind && (want == "" || strings.Contains(embedText(v), want)) || labelled(v)
	})
}

// labelled: the card draws the export's placeholder.
func labelled(v *View) bool { return strings.Contains(embedText(v), "Link URL") }

func noLabel(t *testing.T, v *View) {
	t.Helper()
	if txt := embedText(v); strings.Contains(txt, "Link URL") {
		t.Errorf("the card draws Quip's placeholder: %q", txt)
	}
}

// TestRenderLinkCard: Slack draws a canvas link card from Quip's model (a
// type-56 section naming its unfurl container), never the export's "Link
// URL: <url>". Each of Card's kinds: the fallback around the container's
// app unfurl, EmptyUnfurl without one, the skeleton while it unfurls,
// EmptyUnfurl for an old container that never did, EmptyUnfurl while
// messages.list is out, and EmptyUnfurl when the model doesn't load.
func TestRenderLinkCard(t *testing.T) {
	empty := cardURL + "\nUnable to create preview."
	t.Run("fallback", func(t *testing.T) {
		for _, dark := range []bool{false, true} {
			for _, m := range []struct {
				mode Mode
				name string
				sz   image.Point
			}{{Full, "full", image.Pt(1100, 900)}, {Tab, "tab", image.Pt(900, 700)}} {
				_, _, open := cardEnv(t, dark, appUnfurl(cardTS, true), cardTS, nil)
				v, s := open(m.mode, m.sz)
				waitCard(t, s, v, "fallback", "octo/repo")
				txt := embedText(v)
				if !strings.Contains(txt, "Language") {
					t.Errorf("%s: the fallback card %q has no fields", m.name, txt)
				}
				noLabel(t, v)
				_, size, borderless := cardState(v)
				if !borderless {
					t.Errorf("%s: the attachment keeps its colour bar or its width cap", m.name)
				}
				if m.mode == Full && size.X != 800 { // the column, not 716
					t.Errorf("full: the card is %d wide, want the column's 800", size.X)
				}
				s.shot(fmt.Sprintf("canvas-link-card-%s-%v", m.name, dark), s.frame(func(gtx layout.Context) { v.Layout(gtx) }))
			}
		}
	})
	t.Run("empty", func(t *testing.T) {
		_, _, open := cardEnv(t, false, nil, cardTS, nil)
		v, s := open(Full, image.Pt(1100, 900))
		waitCard(t, s, v, "empty", "Unable")
		// after messages.list answered without the container
		for i := 0; i < 30; i++ {
			s.frame(func(gtx layout.Context) { v.Layout(gtx) })
			time.Sleep(10 * time.Millisecond)
		}
		if txt := embedText(v); txt != empty {
			t.Errorf("text %q, want %q", txt, empty)
		}
		s.shot("canvas-link-card-empty", s.frame(func(gtx layout.Context) { v.Layout(gtx) }))
	})
	t.Run("unfurling", func(t *testing.T) {
		ts := fmt.Sprintf("%d.000100", time.Now().Add(-5*time.Second).Unix())
		m := unfurledAs(&slack.Message{Type: "message", TS: ts}, false)
		_, _, open := cardEnv(t, false, m, ts, nil)
		v, s := open(Full, image.Pt(1100, 900))
		waitCard(t, s, v, "loading", "")
		if txt := embedText(v); txt != "" {
			t.Errorf("the skeleton draws text %q", txt)
		}
		s.shot("canvas-link-card-unfurling", s.frame(func(gtx layout.Context) { v.Layout(gtx) }))
	})
	t.Run("unfurling-old", func(t *testing.T) {
		ts := fmt.Sprintf("%d.000100", time.Now().Add(-20*time.Minute).Unix())
		m := unfurledAs(&slack.Message{Type: "message", TS: ts}, false)
		_, fs, open := cardEnv(t, false, m, ts, nil)
		n := fs.CallCount("messages.list")
		v, s := open(Full, image.Pt(1100, 900))
		settle(t, s, v, "the container's answer", func() bool {
			return fs.CallCount("messages.list") > n || embedText(v) == empty || labelled(v)
		})
		for i := 0; i < 30; i++ {
			s.frame(func(gtx layout.Context) { v.Layout(gtx) })
			time.Sleep(10 * time.Millisecond)
			if k, _, _ := cardState(v); k == "loading" {
				t.Fatal("an old container that never unfurled draws the skeleton")
			}
		}
		if txt := embedText(v); txt != empty {
			t.Errorf("text %q, want %q", txt, empty)
		}
	})
	t.Run("in-flight", func(t *testing.T) {
		hold := 3 * time.Second
		_, fs, open := cardEnv(t, false, appUnfurl(cardTS, true), cardTS, func(fs *fakeslack.Server) {
			fs.SetFault("messages.list", fakeslack.Fault{Delay: hold}) // every call: whichever round takes the container
		})
		n := fs.CallCount("messages.list")
		v, s := open(Full, image.Pt(1100, 900))
		settle(t, s, v, "messages.list going out", func() bool { return fs.CallCount("messages.list") > n || labelled(v) })
		sent := time.Now()
		for time.Since(sent) < hold/2 {
			s.frame(func(gtx layout.Context) { v.Layout(gtx) })
			time.Sleep(20 * time.Millisecond)
		}
		if k, _, _ := cardState(v); k != "empty" {
			t.Errorf("while messages.list is out the card is %q, want empty (no container in the store)", k)
		}
		noLabel(t, v)
		fs.SetFault("messages.list", fakeslack.Fault{})
		waitCard(t, s, v, "fallback", "octo/repo")
		noLabel(t, v)
	})
	t.Run("model-refused", func(t *testing.T) {
		_, _, open := cardEnv(t, false, appUnfurl(cardTS, true), cardTS, func(fs *fakeslack.Server) {
			fs.SetFault("canvas/load-data", fakeslack.Fault{Status: http.StatusBadGateway})
		})
		v, s := open(Full, image.Pt(1100, 900))
		settle(t, s, v, "the model's failure", func() bool {
			return v.h.Core().CanvasModelError(cardCanvasID) != nil || labelled(v)
		})
		for i := 0; i < 20; i++ {
			s.frame(func(gtx layout.Context) { v.Layout(gtx) })
			time.Sleep(10 * time.Millisecond)
		}
		if txt := embedText(v); txt != empty {
			t.Errorf("text %q, want %q", txt, empty)
		}
	})
}

// Two cards of one URL, each with its own unfurl container (an export's
// cards have no id): after the export is reloaded twice each still has a
// block of its own and draws its own container, and messages.list isn't
// asked again and again (the two used to share one block and refetch
// both containers every 200 ms).
func TestRenderLinkCardSameURL(t *testing.T) {
	const id = "F0CANVCARD2"
	html := `<div class="quip-canvas-content"><p class='embedded-link'>Link URL: ` + cardURL + `</p>` +
		`<p id="temp:C:LC2p1" class="line">Between the cards</p><p class='embedded-link'>Link URL: ` + cardURL + `</p></div>`
	h, fs := newEnv(t, false)
	d, err := canvas.Parse(html)
	if err != nil {
		t.Fatal(err)
	}
	fs.AddCanvas(fakeslack.FakeCanvas{ID: id, Title: "Two cards", HTML: html, Doc: d})
	one, two := appUnfurl("1762500000.000201", true), appUnfurl("1762500000.000202", true)
	one.Attachments[0].Title, two.Attachments[0].Title = "octo/one", "octo/two"
	fs.SetLinkUnfurlAt(cardURL, 0, fakeslack.CardChannel, "1762500000.000201", one)
	fs.SetLinkUnfurlAt(cardURL, 1, fakeslack.CardChannel, "1762500000.000202", two)
	v := New(h, id, Full, Actions{FullView: func() {}, SideView: func() {}, Close: func() {}})
	s := newShooter(t, image.Pt(1100, 900))
	own := func() bool {
		bs := cardBlocks(v.blocks)
		return len(bs) == 2 && strings.Contains(cardTextOf(bs[0].card), "octo/one") && strings.Contains(cardTextOf(bs[1].card), "octo/two")
	}
	settle(t, s, v, "each card's container", func() bool { return v.Doc() != nil && own() })
	for i := 0; i < 2; i++ {
		prev := v.Doc()
		v.Reload()
		settle(t, s, v, "the export reloaded", func() bool { d := v.Doc(); return d != prev && v.shown == d })
	}
	bs := cardBlocks(v.blocks)
	if len(bs) != 2 || bs[0] == bs[1] || bs[0].card == bs[1].card {
		t.Fatalf("after two reloads the cards share a block (%d card blocks)", len(bs))
	}
	n := fs.CallCount("messages.list")
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); {
		s.frame(func(gtx layout.Context) { v.Layout(gtx) })
		time.Sleep(20 * time.Millisecond)
	}
	if got := fs.CallCount("messages.list") - n; got > 1 {
		t.Errorf("%d messages.list calls in 2 s with nothing changing, want at most 1", got)
	}
	if !own() {
		t.Errorf("the cards draw %q and %q, want octo/one and octo/two", cardTextOf(bs[0].card), cardTextOf(bs[1].card))
	}
}

// On a canvas the viewer can edit, a click on a link in a card opens the
// link and says nothing about editing (a card's links aren't its block's
// richview: textArea asks the card's views).
func TestRenderLinkCardLinkOpens(t *testing.T) {
	h, _, _ := cardEnv(t, false, nil, cardTS, nil)
	var opened []string
	v := New(h, cardCanvasID, Full, Actions{FullView: func() {}, SideView: func() {}, Close: func() {}, OpenURL: func(u string) { opened = append(opened, u) }})
	r := &pointerRig{t: t, v: v, sz: image.Pt(1100, 900)}
	deadline := time.Now().Add(20 * time.Second)
	for {
		r.frame()
		if b := embedBlk(v); b != nil && b.card.title != nil && v.edit.canEdit(v) {
			if k, _, _ := cardState(v); k == "empty" {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("no empty card with its URL on an editable canvas")
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.frame()
	c := embedBlk(v).card
	full, _, ok := r.router.AreaBounds(c.title)
	if !ok {
		t.Fatal("the card's title has no input area")
	}
	var at image.Point
	for _, lr := range c.title.LinkRects() {
		if lr.Kind == richview.HitLink {
			at = full.Min.Add(lr.R.Min.Add(lr.R.Max).Div(2))
		}
	}
	if at == (image.Point{}) {
		t.Fatal("the card's title has no link")
	}
	r.queue(mouse(pointer.Move, float32(at.X), float32(at.Y)))
	r.click(float32(at.X), float32(at.Y))
	if len(opened) != 1 || opened[0] != cardURL {
		t.Errorf("opened %q, want [%q]", opened, cardURL)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range h.toasts {
		if strings.HasPrefix(m, cantEdit) {
			t.Errorf("a click on the card's link toasts %q", m)
		}
	}
}

// followHost records the canvas's link clicks that reach Slack's Link
// (the ui root's FollowLink), which takes the Slack links.
type followHost struct {
	Host
	follows, navs []string
}

func (h *followHost) FollowLink(u string, openRoot bool) bool {
	h.follows = append(h.follows, fmt.Sprintf("%s openRoot=%v", u, openRoot))
	return strings.Contains(u, ".slack.com/archives/")
}
func (h *followHost) Navigate(r string) { h.navs = append(h.navs, r) }

// TestCanvasLinksFollowSlackLinks: a link in a canvas is Slack's Link: a
// permalink (to a message, a conversation or one of its tabs) goes to the
// ui root's FollowLink, which opens it in the client, without
// openThreadForRootMessage (a canvas draws no BaseMrkdwnLink); a link to
// another canvas opens it; only a link FollowLink leaves goes to the
// browser. Synthetic links.
func TestCanvasLinksFollowSlackLinks(t *testing.T) {
	h := &followHost{}
	var canvases, opened []string
	v := &View{h: h, id: "F0SYNTHCNV1", act: Actions{
		Canvas:  func(id string) { canvases = append(canvases, id) },
		OpenURL: func(u string) { opened = append(opened, u) },
	}}
	r := &handler{v: v}
	perma := "https://fakeclub.slack.com/archives/C0THPUBLIC1/p1762516000000100"
	tab := "https://fakeclub.slack.com/archives/C0THPUBLIC1/tabs/Ct0SYNTH01"
	other := "https://example.com/synthetic"
	for _, u := range []string{perma, tab, "https://fakeclub.slack.com/docs/T0FAKE0001/F0SYNTHCNV2", other} {
		r.OpenURL(u)
	}
	if want := []string{perma + " openRoot=false", tab + " openRoot=false", other + " openRoot=false"}; !slices.Equal(h.follows, want) {
		t.Errorf("Link clicks %q\nwant %q", h.follows, want)
	}
	if !slices.Equal(canvases, []string{"F0SYNTHCNV2"}) {
		t.Errorf("canvases opened %q, want the linked one", canvases)
	}
	if !slices.Equal(opened, []string{other}) || len(h.navs) > 0 {
		t.Errorf("opened in the browser %q, navigated %q; want only the link outside Slack in the browser", opened, h.navs)
	}
}
