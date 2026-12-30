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
	"sync"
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
	"github.com/some-du6e/clack/internal/expandable"
	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
	xdraw "golang.org/x/image/draw"
)

func TestImageExpander(t *testing.T) {
	t.Run("ImageFileAskedNearItsGroup", testImageFileAskedNearItsGroup)
	t.Run("ImageBlockCaretInStore", testImageBlockCaretInStore)
	t.Run("ImageBlockTooLarge", testImageBlockTooLarge)
	t.Run("ImageActionsGroup", testImageActionsGroup)
	t.Run("ImageActionsDownload", testImageActionsDownload)
	t.Run("ImageActionsNoMenuHost", testImageActionsNoMenuHost)
	t.Run("ImageActionsGroupHolds", testImageActionsGroupHolds)
	t.Run("UnverifiedDisclosure", testUnverifiedDisclosure)
	t.Run("AttachmentMediaInStore", testAttachmentMediaInStore)
	t.Run("UnthumbedImageIsFileCard", testUnthumbedImageIsFileCard)
}

// The rest of expand-more's review: the image group's file lookup, the
// video block's letterbox, caret and spacing, and MessageKitAttachments'
// elements.

// countExp is fakeExp counting ImageFile's asks by url.
type countExp struct {
	fakeExp
	n map[string]int
}

func (x *countExp) ImageFile(u string) (*rt.File, bool) {
	x.mu.Lock()
	if x.n == nil {
		x.n = map[string]int{}
	}
	x.n[u]++
	x.mu.Unlock()
	return x.fakeExp.ImageFile(u)
}

func (x *countExp) asked(u string) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.n[u]
}

func (x *countExp) hold(u string, f *rt.File) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.files[u] = f
}

// The group's file lookup (Expander.ImageFile, a scan of what the store
// holds) runs for the group the pointer is at, not for every group in the
// View, and again once the pointer comes back: a file the store got
// meanwhile gains Download (Slack's useSelector reads the store on each
// render).
func testImageFileAskedNearItsGroup(t *testing.T) {
	x := &countExp{fakeExp: fakeExp{files: map[string]*rt.File{}}}
	useExpander(t, x)
	const a, b = "https://img.test/a.png", "https://img.test/b.png"
	two := `[{"type":"image","block_id":"a","image_url":"` + a + `","alt_text":"a","image_width":400,"image_height":200},` +
		`{"type":"section","block_id":"s","text":{"type":"mrkdwn","text":"between"}},` +
		`{"type":"image","block_id":"b","image_url":"` + b + `","alt_text":"b","image_width":400,"image_height":200}]`
	hs := &harness{st: newTestStyle(), v: New(kitDoc(t, two), Options{Channel: "C1", TS: "1.0"}), h: &dlHandler{}, w: 700}
	hs.frame()
	ia := imgsWithURL(&hs.v.d, a)[0]
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: rectCenter(ia.r)})
	if x.asked(a) != 1 || x.asked(b) != 0 {
		t.Fatalf("asked a %d times, b %d: want the hovered group's once, the other's never", x.asked(a), x.asked(b))
	}
	if acts := hs.v.expandActs(hs.st, 0); len(acts) == 0 || acts[0] == imgActDownload {
		t.Fatalf("the group %v: Download for a file the store doesn't hold", acts)
	}
	// away from the View, the store gets the file, back to the image
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(5000, 5000)})
	x.hold(a, &rt.File{ID: "F0LATER001", Name: "a.png", Download: "https://files.slack.com/files-pri/T1-F0LATER001/download/a.png"})
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: rectCenter(ia.r)})
	if acts := hs.v.expandActs(hs.st, 0); len(acts) == 0 || acts[0] != imgActDownload {
		t.Errorf("the group %v once the store holds the file: no Download (asked %d times)", acts, x.asked(a))
	}
	if x.asked(b) != 0 {
		t.Errorf("b's group asked %d times", x.asked(b))
	}
}

// VideoBlock's thumbnail sits on the player's black (.p-video_block__thumb
// {background-color:#000}): no placeholder fill under it, while it loads
// or round a letterboxed frame. Its title leaves the caret's 24dp free, so
// the trigger never lands past the View's edge; and in a message a video
// block keeps no attachment margins (its wrapper is a bare flex box, its
// spacing VideoBlock's own 8px padding).
func TestVideoBlockLetterboxCaretAndSpacing(t *testing.T) {
	st := newTestStyle()
	long := strings.Repeat("Demo reel ", 30)
	blk := strings.Replace(videoBlk, `"text":"Demo"`, `"text":"`+long+`"`, 1)
	o := Options{Channel: "C1", TS: "1700000000.000100"}
	v := layoutAt(st, kitDoc(t, blk), o, 500)
	thumbs := imgsWithURL(&v.d, "https://v.test/t.jpg")
	if len(thumbs) != 1 || !thumbs[0].bare || !thumbs[0].fit {
		t.Fatalf("the thumbnail %+v: want bare (the black behind it) and fit", thumbs)
	}
	for _, f := range v.d.frags {
		if f.kind == fText && strings.Contains(string(v.d.plain[f.p0:f.p1]), "reel") && int(f.x+f.w) > 500-24 {
			t.Errorf("a title frag ends at %.0f, past the caret's 24dp (the View is 500 wide)", f.x+f.w)
		}
	}
	if top, first, bottom := (&lay{st: st, scale: 1}).margins(&rt.Block{Kind: rt.AttachmentBlock, Att: &rt.Attachment{VideoBlock: true}}); top != 0 || first != 0 || bottom != 0 {
		t.Errorf("a video block's margins in a message %d %d %d, want none", top, first, bottom)
	}
}

// MessageKitAttachments' elements: the work objects are one element (and
// one drawn drops the limit to 10), an attachment's blocks drop it even
// when they're an empty list, and each agent channel's card is an element
// of its own.
func TestAttachmentsOverLimitElements(t *testing.T) {
	st := newTestStyle()
	lay := func(m slack.Message) string {
		v := layoutAt(st, rt.FromMessage(codeRes{}, &m), Options{Channel: "C1", TS: m.TS}, 700)
		return string(v.d.plain)
	}
	atts := func(n int) []slack.Attachment {
		var out []slack.Attachment
		for i := 1; i <= n; i++ {
			out = append(out, slack.Attachment{ID: i, Text: fmt.Sprintf("att-%02d", i)})
		}
		return out
	}
	wo := func(id int) slack.Attachment {
		raw, _ := json.Marshal(woEntity(fmt.Sprintf("T-%d", id), fmt.Sprintf("Task %d", id), false, false))
		return slack.Attachment{ID: id, FromURL: "https://tracker.example.com/x", WorkObjectEntity: raw}
	}
	// 22 work objects: one element, all drawn
	m := slack.Message{Type: "message", TS: "1762700000.000400", User: "U0", Text: "tasks"}
	for i := 1; i <= 22; i++ {
		m.Attachments = append(m.Attachments, wo(i))
	}
	if p := lay(m); strings.Contains(p, "more attachment") {
		t.Errorf("22 work objects (one element): %q", p)
	}
	// 12 attachments and a work object: the limit is 10, 3 elements past it
	m = slack.Message{Type: "message", TS: "1762700000.000500", User: "U0", Text: "mixed", Attachments: append(atts(12), wo(13))}
	if p := lay(m); !strings.Contains(p, "att-10") || strings.Contains(p, "att-11") || !strings.Contains(p, "+ 3 more attachments") {
		t.Errorf("12 attachments and a work object: %q", p)
	}
	// an attachment whose blocks are an empty list: the limit is 10
	m = slack.Message{Type: "message", TS: "1762700000.000600", User: "U0", Text: "blocks", Attachments: atts(12)}
	m.Attachments[0].Blocks = json.RawMessage(`[]`)
	if p := lay(m); !strings.Contains(p, "+ 2 more attachments") {
		t.Errorf("an attachment with empty blocks among 12: %q", p)
	}
	// 20 attachments and an agent channel's card: 21 elements
	m = slack.Message{Type: "message", TS: "1762700000.000700", User: "U0", Text: "agents", Attachments: atts(20)}
	m.Attachments = append(m.Attachments, slack.Attachment{ID: 21, Fallback: "agent channel",
		AgentChannelUnfurl: &slack.AgentChannelUnfurl{ChannelID: "C0AGENT001", ChannelName: "agent-room"}})
	if p := lay(m); !strings.Contains(p, "+ 1 more attachment") {
		t.Errorf("20 attachments and an agent channel's card: %q", p)
	}
}

// The collapsible media read and write Slack's expandables store
// (expander.go) under Slack's keys: an image block's caret, its too-large
// warning, a link preview's media, the hover group's "Hide image", the
// unverified sender's disclosure.

// fakeExp is an Expander with an unverified sender rule of its own.
type fakeExp struct {
	localExp
	mu         sync.Mutex
	unverified map[string]bool // sender/channel pairs the rule hides
	allowed    []string
	files      map[string]*rt.File // the Slack files images' urls are (ImageFile)
}

func (x *fakeExp) ImageFile(u string) (*rt.File, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	f, ok := x.files[u]
	return f, ok
}

func (x *fakeExp) hides(sender, ch string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.unverified[sender+"/"+ch]
}

func (x *fakeExp) AttachmentExpanded(key string, bytes int64, sender, ch string) bool {
	if on, ok := x.Expanded(key); ok {
		return on
	}
	return x.localExp.AttachmentExpanded(key, bytes, sender, ch) && !x.hides(sender, ch)
}

func (x *fakeExp) UnverifiedDisclosure(key string, bytes int64, sender, ch string) bool {
	if _, ok := x.Expanded(key); ok || x.ImageTooLarge(key, bytes) {
		return false
	}
	return x.hides(sender, ch)
}

func (x *fakeExp) CollapseFromUnverifiedUser(sender, ch string) bool { return x.hides(sender, ch) }
func (x *fakeExp) PrefMemberName(id string) string                   { return "Ext Person" }
func (x *fakeExp) AllowPreviewsFrom(m string) {
	x.mu.Lock()
	x.allowed = append(x.allowed, m)
	x.mu.Unlock()
}

func useExpander(t *testing.T, e Expander) {
	t.Helper()
	SetExpander(e)
	t.Cleanup(func() { SetExpander(nil) })
}

// fragWith is the first text frag starting with s (a link's last word
// may carry the punctuation after it).
func fragWith(t *testing.T, d *display, s string) *frag {
	t.Helper()
	for _, f := range textFrags(d) {
		if strings.HasPrefix(f.sh.str, s) {
			return f
		}
	}
	t.Fatalf("no text frag starting %q; have %q", s, fragStrings(d))
	return nil
}

// expTarget is the tExpandable target for key, or -1.
func expTarget(v *View, key string) int16 {
	for i, tg := range v.d.targets {
		if tg.kind == tExpandable && tg.id == key {
			return int16(i)
		}
	}
	return -1
}

const imgBlock = `[{"type":"image","block_id":"pic","image_url":"https://img.test/a.png","alt_text":"a",` +
	`"title":{"type":"plain_text","text":"Shot"},"image_width":400,"image_height":200,"image_bytes":12345}]`

// testImageBlockCaretInStore: an image block in a message shows its size
// (convertFilesize: "12 kB") and the caret; the caret collapses it under
// getExpandableKey("blockImage", ts, {blockId}), which every View of the
// message reads (a re-created row stays collapsed), and expands it again.
func testImageBlockCaretInStore(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, imgBlock)
	o := Options{Channel: "C1", TS: "1.0", ViewContext: expandable.ViewChannel}
	key := expandable.Key(expandable.BlockImage, "1.0", expandable.Opts{BlockID: "pic"})
	t.Cleanup(func() { forgetExpandable(key) })
	v := layoutAt(st, d, o, 700)
	if len(imgsWithURL(&v.d, "https://img.test/a.png")) != 1 || !strings.Contains(string(v.d.plain), "(12 kB)") {
		t.Fatalf("the image block: %d images, plain %q", len(imgsWithURL(&v.d, "https://img.test/a.png")), v.d.plain)
	}
	tg := expTarget(v, key)
	if tg < 0 || v.d.targets[tg].on {
		t.Fatalf("no collapse caret for %s", key)
	}
	v.activate(tg, image.Point{}, nil)
	if on, ok := xp().Expanded(key); !ok || on {
		t.Fatalf("the caret left %v %v", on, ok)
	}
	for _, w := range []*View{v, layoutAt(st, d, o, 700)} {
		w.relayout(st, 700, 1, 1)
		if len(imgsWithURL(&w.d, "https://img.test/a.png")) != 0 || len(boxesOf(&w.d, bCaretRight)) != 1 {
			t.Errorf("collapsed: %d images, %d right carets", len(imgsWithURL(&w.d, "https://img.test/a.png")), len(boxesOf(&w.d, bCaretRight)))
		}
	}
	v.activate(expTarget(v, key), image.Point{}, nil)
	v.relayout(st, 700, 1, 1)
	if len(imgsWithURL(&v.d, "https://img.test/a.png")) != 1 {
		t.Error("the caret didn't expand it again")
	}
}

// testImageBlockTooLarge: over 20 MB with obey_inline_img_limit (uipref's
// default) the image starts collapsed behind the trigger's warning; its
// "expand it anyway" expands it, "open it in a new window" is the image's
// link.
func testImageBlockTooLarge(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, strings.Replace(imgBlock, `"image_bytes":12345`, `"image_bytes":25000000`, 1))
	o := Options{Channel: "C1", TS: "1.0", ViewContext: expandable.ViewChannel}
	key := expandable.Key(expandable.BlockImage, "1.0", expandable.Opts{BlockID: "pic"})
	t.Cleanup(func() { forgetExpandable(key) })
	v := layoutAt(st, d, o, 700)
	want := "(Not automatically expanded because 25 MB is too large. You can expand it anyway or open it in a new window.)"
	if len(imgsWithURL(&v.d, "https://img.test/a.png")) != 0 || !strings.Contains(string(v.d.plain), want) {
		t.Fatalf("too large: %d images, plain %q", len(imgsWithURL(&v.d, "https://img.test/a.png")), v.d.plain)
	}
	open := fragWith(t, &v.d, "window")
	if tg := v.d.targets[open.target]; tg.kind != tLink || tg.url != "https://img.test/a.png" {
		t.Errorf("open it in a new window: %+v", tg)
	}
	anyway := fragWith(t, &v.d, "anyway")
	tg := v.d.targets[anyway.target]
	if tg.kind != tExpandable || tg.id != key || !tg.on {
		t.Fatalf("expand it anyway: %+v", tg)
	}
	v.activate(anyway.target, image.Point{}, nil)
	v.relayout(st, 700, 1, 1)
	if len(imgsWithURL(&v.d, "https://img.test/a.png")) != 1 || strings.Contains(string(v.d.plain), "Not automatically") {
		t.Errorf("after expand it anyway: plain %q", v.d.plain)
	}
}

// imgMenus records ImageMenu calls.
type imgMenus struct {
	recHandler
	menus  [][2]string
	closed func() // the open menu's
}

func (h *imgMenus) ImageMenu(href, key string, _ image.Rectangle, closed func()) {
	h.menus = append(h.menus, [2]string{href, key})
	h.closed = closed
}

// testImageActionsGroup: hovering an image block's image shows
// AttachmentImageActions at top 10, right 10: Open in new window (the
// image's link) and More actions (the menu, with the image's expandable
// for Hide image); its Expand only with animations off.
func testImageActionsGroup(t *testing.T) {
	h := &imgMenus{}
	key := expandable.Key(expandable.BlockImage, "1.0", expandable.Opts{BlockID: "pic"})
	hs := &harness{st: newTestStyle(), v: New(kitDoc(t, imgBlock), Options{Channel: "C1", TS: "1.0"}), h: h, w: 700}
	hs.frame()
	if len(hs.v.d.expands) != 1 || !hs.v.d.expands[0].full || hs.v.d.expands[0].key != key {
		t.Fatalf("groups %+v", hs.v.d.expands)
	}
	img := imgsWithURL(&hs.v.d, "https://img.test/a.png")[0]
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: rectCenter(img.r)})
	acts := hs.v.expandActs(hs.st, 0)
	bar, btns := hs.v.expandBar(0, len(acts))
	if len(acts) != 2 || acts[0] != imgActOpen || acts[1] != imgActMore || bar.Max.X != img.r.Max.X-10 || bar.Min.Y != img.r.Min.Y+10 || btns[0].Dx() != 32 {
		t.Fatalf("the group %v %v in %v: %v", bar, btns, img.r, acts)
	}
	more := rectCenter(btns[1])
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: more})
	hs.send(press(more, 0), release(more, 20*1e6))
	if len(h.menus) != 1 || h.menus[0] != [2]string{"https://img.test/a.png", key} {
		t.Fatalf("More actions: %v", h.menus)
	}
	open := rectCenter(btns[0])
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: open})
	hs.send(press(open, 1e9), release(open, 1e9+20*1e6))
	if len(h.urls) != 1 || h.urls[0] != "https://img.test/a.png" || len(h.images) != 0 {
		t.Errorf("Open in new window: urls %v images %v", h.urls, h.images)
	}
}

// dlHandler records the group's downloads (ImageDownloadHandler).
type dlHandler struct {
	imgMenus
	dl []*rt.File
}

func (h *dlHandler) DownloadImageFile(f *rt.File) { h.dl = append(h.dl, f) }

// testImageActionsDownload: an image that is a Slack file the client
// holds (Expander.ImageFile) leads its group with Download (UvHM:
// Download, Open in new window, More actions), which downloads the file.
// A host that can't download, or an image that isn't a file, has none.
func testImageActionsDownload(t *testing.T) {
	file := &rt.File{ID: "F0IMAGE0001", Name: "shot.png", Download: "https://files.slack.com/files-pri/T1-F0IMAGE0001/download/shot.png"}
	useExpander(t, &fakeExp{files: map[string]*rt.File{"https://img.test/a.png": file}})
	h := &dlHandler{}
	hs := &harness{st: newTestStyle(), v: New(kitDoc(t, imgBlock), Options{Channel: "C1", TS: "1.0"}), h: h, w: 700}
	hs.frame()
	img := imgsWithURL(&hs.v.d, "https://img.test/a.png")[0]
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: rectCenter(img.r)})
	acts := hs.v.expandActs(hs.st, 0)
	if len(acts) != 3 || acts[0] != imgActDownload || acts[1] != imgActOpen || acts[2] != imgActMore {
		t.Fatalf("the group %v, want Download, Open in new window, More actions", acts)
	}
	_, btns := hs.v.expandBar(0, len(acts))
	dl := rectCenter(btns[0])
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: dl})
	hs.send(press(dl, 0), release(dl, 20*1e6))
	if len(h.dl) != 1 || h.dl[0] != file {
		t.Errorf("Download: %v", h.dl)
	}

	// a host that can't download: no Download
	hs = &harness{st: newTestStyle(), v: New(kitDoc(t, imgBlock), Options{Channel: "C1", TS: "1.0"}), h: &imgMenus{}, w: 700}
	hs.frame()
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: rectCenter(img.r)})
	if acts := hs.v.expandActs(hs.st, 0); len(acts) == 0 || acts[0] == imgActDownload {
		t.Errorf("the group %v: Download without a host that downloads", acts)
	}
	// an image that isn't a file: no Download
	useExpander(t, &fakeExp{})
	hs = &harness{st: newTestStyle(), v: New(kitDoc(t, imgBlock), Options{Channel: "C1", TS: "1.0"}), h: &dlHandler{}, w: 700}
	hs.frame()
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: rectCenter(img.r)})
	if acts := hs.v.expandActs(hs.st, 0); len(acts) == 0 || acts[0] == imgActDownload {
		t.Errorf("the group %v: Download for an image that isn't a file", acts)
	}
}

// testImageActionsNoMenuHost: a host without ImageMenuHandler gets the
// group without More actions, a button that would do nothing (and a
// corner of the image that no longer opened it).
func testImageActionsNoMenuHost(t *testing.T) {
	hs := &harness{st: newTestStyle(), v: New(kitDoc(t, imgBlock), Options{Channel: "C1", TS: "1.0"}), h: &recHandler{}, w: 700}
	hs.frame()
	img := imgsWithURL(&hs.v.d, "https://img.test/a.png")[0]
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: rectCenter(img.r)})
	if acts := hs.v.expandActs(hs.st, 0); len(acts) != 1 || acts[0] != imgActOpen {
		t.Errorf("the group's buttons %v, want Open in new window alone", acts)
	}
}

// testImageActionsGroupHolds: the group stays up while its More menu is
// open (p-attachment_image_actions--menu-open: the menu's scrim takes
// the pointer and the View is left) until the host says the menu went,
// and over a button that stands out of a short image, here below it
// over the next block (:hover holds over the container's own buttons).
func testImageActionsGroupHolds(t *testing.T) {
	h := &imgMenus{}
	hs := &harness{st: newTestStyle(), v: New(kitDoc(t, imgBlock), Options{Channel: "C1", TS: "1.0"}), h: h, w: 700}
	hs.frame()
	img := imgsWithURL(&hs.v.d, "https://img.test/a.png")[0]
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: rectCenter(img.r)})
	_, btns := hs.v.expandBar(0, len(hs.v.expandActs(hs.st, 0)))
	more := rectCenter(btns[len(btns)-1])
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: more})
	hs.send(press(more, 0), release(more, 20*1e6))
	if len(h.menus) != 1 || h.closed == nil {
		t.Fatalf("More actions: %v", h.menus)
	}
	hs.v.left() // the menu's scrim has the pointer
	if !hs.v.expandOn(hs.st, 0) {
		t.Error("the group hid while its menu is open")
	}
	h.closed()
	if hs.v.menuImg != nil || hs.v.expandOn(hs.st, 0) {
		t.Error("the group stayed up after its menu went")
	}

	// a 200x24 image over a section: the 40px group stands out of its
	// bottom, over the section
	short := strings.Replace(strings.Replace(imgBlock, `"image_width":400`, `"image_width":200`, 1), `"image_height":200`, `"image_height":24`, 1)
	short = strings.TrimSuffix(short, "]") + `,{"type":"section","block_id":"s","text":{"type":"mrkdwn","text":"after the image"}}]`
	hs = &harness{st: newTestStyle(), v: New(kitDoc(t, short), Options{Channel: "C1", TS: "2.0"}), h: h, w: 700}
	hs.frame()
	img = imgsWithURL(&hs.v.d, "https://img.test/a.png")[0]
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: rectCenter(img.r)})
	_, btns = hs.v.expandBar(0, len(hs.v.expandActs(hs.st, 0)))
	var out f32.Point
	found := false
	for _, b := range btns {
		if c := rectCenter(b); !image.Pt(int(c.X), int(c.Y)).In(img.r) {
			out, found = c, true
			break
		}
	}
	if !found {
		t.Fatalf("no button outside the %v image: %v", img.r, btns)
	}
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: out})
	if !hs.v.expandOn(hs.st, 0) {
		t.Error("the group hid with the pointer on its own button")
	}
}

// testUnverifiedDisclosure: an image the unverified sender rule hides
// (an outsider in a DM) shows the disclosure under its title: "just show
// this one" expands it, "Allow all previews" allows the sender.
func testUnverifiedDisclosure(t *testing.T) {
	x := &fakeExp{unverified: map[string]bool{"UEXT/D9": true}}
	useExpander(t, x)
	st := newTestStyle()
	d := kitDoc(t, imgBlock)
	o := Options{Channel: "D9", TS: "1.0", Sender: "UEXT"}
	key := expandable.Key(expandable.BlockImage, "1.0", expandable.Opts{BlockID: "pic"})
	v := layoutAt(st, d, o, 700)
	plain := string(v.d.plain)
	if len(imgsWithURL(&v.d, "https://img.test/a.png")) != 0 ||
		!strings.Contains(plain, "This preview is hidden because Ext Person is from outside your organization.") ||
		!strings.Contains(plain, "Allow all previews from Ext Person, or\u00a0just show this one.") {
		t.Fatalf("disclosure: plain %q", plain)
	}
	all := fragWith(t, &v.d, "Allow")
	v.activate(all.target, image.Point{}, nil)
	if len(x.allowed) != 1 || x.allowed[0] != "UEXT" {
		t.Errorf("Allow all previews: %v", x.allowed)
	}
	one := fragWith(t, &v.d, "one")
	v.activate(one.target, image.Point{}, nil)
	v.relayout(st, 700, 1, 1)
	if on, ok := x.Expanded(key); !ok || !on || len(imgsWithURL(&v.d, "https://img.test/a.png")) != 1 {
		t.Errorf("just show this one: %v %v, %d images", on, ok, len(imgsWithURL(&v.d, "https://img.test/a.png")))
	}
	// the same sender in a channel: shown
	if w := layoutAt(st, d, Options{Channel: "C1", TS: "2.0", Sender: "UEXT"}, 700); len(imgsWithURL(&w.d, "https://img.test/a.png")) != 1 {
		t.Error("the rule hid a channel's image")
	}
}

// TestFilesUnverifiedDisclosure: an unverified outsider's files in a DM
// start collapsed under their meta line (FilesMetaTextWrapper's
// collapseFromUnverifiedUser) with the UnverifiedDisclosure pillow under
// it: 4px down, a 426px card padded 12 16, the c-icon--exclamation-circle
// glyph in its 20px box at margin-left -2, the text 12px right of it.
// "just show this one" expands the files.
func TestFilesUnverifiedDisclosure(t *testing.T) {
	x := &fakeExp{unverified: map[string]bool{"UEXT/D9": true}}
	useExpander(t, x)
	st := newTestStyle()
	img := func() *rt.File {
		return &rt.File{ID: "F1", Name: "image.png", IsImage: true, Thumb: &rt.Image{URL: "https://files.test/i.png", W: 800, H: 400}}
	}
	o := Options{Channel: "D9", TS: "1.0", ViewContext: expandable.ViewChannel, Sender: "UEXT"}
	v := layoutAt(st, doc(fileBlock(img())), o, 600)
	if len(imgsWithURL(&v.d, "https://files.test/i.png")) != 0 || len(boxesOf(&v.d, bCaretRight)) != 1 ||
		!strings.Contains(string(v.d.plain), "This preview is hidden because Ext Person is from outside your organization.") {
		t.Fatalf("collapsed files: plain %q", v.d.plain)
	}
	// the meta line's 22, then the disclosure's 4
	cards := boxesOf(&v.d, bBorder)
	if len(cards) != 1 || cards[0].r.Min != image.Pt(0, 22+4) || cards[0].r.Dx() != 426 {
		t.Fatalf("the pillow %+v", cards)
	}
	icons := imgsWithURL(&v.d, iconURL+"exclamation-circle-font")
	if want := image.Rect(16-2, 26+12, 16-2+20, 26+12+20); len(icons) != 1 || icons[0].r != want {
		t.Fatalf("the icon %+v, want one at %v", icons, want)
	}
	if f := fragWith(t, &v.d, "This"); f.x != 16-2+20+12 {
		t.Errorf("the text starts at %v, want 46", f.x)
	}
	// the same sender's files in a channel: shown, no disclosure
	if w := layoutAt(st, doc(fileBlock(img())), Options{Channel: "C1", TS: "2.0", Sender: "UEXT"}, 600); len(imgsWithURL(&w.d, "https://files.test/i.png")) != 1 || strings.Contains(string(w.d.plain), "This preview") {
		t.Error("the rule hid a channel's files")
	}
	one := fragWith(t, &v.d, "one")
	v.activate(one.target, image.Point{}, nil)
	v.relayout(st, 600, 1, 1)
	if on, ok := x.Expanded(fileKeyFor(o, "F1")); !ok || !on || len(imgsWithURL(&v.d, "https://files.test/i.png")) != 1 || strings.Contains(string(v.d.plain), "This preview") {
		t.Errorf("just show this one: %v %v, plain %q", on, ok, v.d.plain)
	}
}

// testAttachmentMediaInStore: a link preview's image (MessageAttachment
// v1) is shown until its expandable, getExpandableKey("attachment", ts,
// {id, imageUrl, viewContext}), is collapsed (/collapse, Hide image);
// another view's key leaves it shown.
func testAttachmentMediaInStore(t *testing.T) {
	st := newTestStyle()
	m := slack.Message{TS: "1.0", Attachments: []slack.Attachment{{ID: 1, Title: "A page", ImageURL: "https://img.test/p.png", ImageWidth: 400, ImageHeight: 200}}}
	d := rt.FromMessage(codeRes{}, &m)
	o := Options{Channel: "C1", TS: "1.0", ViewContext: expandable.ViewChannel}
	key := expandable.AttachmentKey(&m.Attachments[0], "1.0", expandable.ViewChannel)
	if key != "img_msg_1.01Channel" {
		t.Fatalf("key %q", key)
	}
	t.Cleanup(func() {
		forgetExpandable(key)
		forgetExpandable(key[:len(key)-len("Channel")] + "Thread")
	})
	if v := layoutAt(st, d, o, 700); len(imgsWithURL(&v.d, "https://img.test/p.png")) != 1 {
		t.Fatal("the preview's image isn't drawn")
	}
	SetExpandable(key[:len(key)-len("Channel")]+"Thread", false)
	if v := layoutAt(st, d, o, 700); len(imgsWithURL(&v.d, "https://img.test/p.png")) != 1 {
		t.Error("the thread's collapse hid the channel's image")
	}
	SetExpandable(key, false)
	v := layoutAt(st, d, o, 700)
	if len(imgsWithURL(&v.d, "https://img.test/p.png")) != 0 {
		t.Error("collapsed: the image is still drawn")
	}
	if !strings.Contains(string(v.d.plain), "A page") {
		t.Errorf("the card went with its image: %q", v.d.plain)
	}
}

// TestAttachmentsOverLimit: a message draws its first 20 attachments and
// "+ N more attachments" (MessageAttachmentOverLimitButton); the button
// opens the rest, which then end with "Show fewer attachments", under
// getExpandableKey("attachmentsOverLimit", ts, {limit: 20, viewContext}).
// With an attachment that has blocks the limit is 10.
func TestAttachmentsOverLimit(t *testing.T) {
	st := newTestStyle()
	msg := func(n int, kit bool) slack.Message {
		m := slack.Message{TS: "1700000000.000100"}
		for i := 1; i <= n; i++ {
			m.Attachments = append(m.Attachments, slack.Attachment{ID: i, Text: fmt.Sprintf("att-%02d", i)})
		}
		if kit {
			m.Attachments[0].Blocks = json.RawMessage(`[{"type":"section","block_id":"k","text":{"type":"mrkdwn","text":"att-kit"}}]`)
		}
		return m
	}
	m := msg(22, false)
	o := Options{Channel: "C1", TS: m.TS, ViewContext: expandable.ViewChannel}
	key := expandable.Key(expandable.AttachmentsOverLimit, m.TS, expandable.Opts{Limit: 20, ViewContext: expandable.ViewChannel})
	if key != "attach_over_20_1700000000.000100Channel" {
		t.Fatalf("key %q", key)
	}
	t.Cleanup(func() { forgetExpandable(key) })
	d := rt.FromMessage(codeRes{}, &m)
	v := layoutAt(st, d, o, 700)
	plain := string(v.d.plain)
	if !strings.Contains(plain, "att-20") || strings.Contains(plain, "att-21") || !strings.Contains(plain, "+ 2 more attachments") {
		t.Fatalf("collapsed: plain %q", plain)
	}
	btn := fragWith(t, &v.d, "+")
	if tg := v.d.targets[btn.target]; tg.kind != tExpandable || tg.id != key || !tg.on {
		t.Fatalf("the button's target %+v, want %s on", tg, key)
	}
	v.activate(btn.target, image.Point{}, nil)
	if on, ok := xp().Expanded(key); !ok || !on {
		t.Fatalf("the button left %v %v", on, ok)
	}
	v.relayout(st, 700, 1, 1)
	plain = string(v.d.plain)
	if !strings.Contains(plain, "att-22") || !strings.Contains(plain, "Show fewer attachments") ||
		strings.Index(plain, "Show fewer attachments") < strings.Index(plain, "att-22") {
		t.Errorf("open: plain %q", plain)
	}
	// another View of the message reads the store: open too
	if w := layoutAt(st, d, o, 700); !strings.Contains(string(w.d.plain), "att-22") {
		t.Error("a new View of the message is collapsed again")
	}

	// one attachment with blocks: 10, "+ 1 more attachment" for 11
	k := msg(11, true)
	k.TS = "1700000000.000200"
	kd := rt.FromMessage(codeRes{}, &k)
	v = layoutAt(st, kd, Options{Channel: "C1", TS: k.TS, ViewContext: expandable.ViewChannel}, 700)
	plain = string(v.d.plain)
	if !strings.Contains(plain, "att-10") || strings.Contains(plain, "att-11") || !strings.Contains(plain, "+ 1 more attachment") ||
		strings.Contains(plain, "attachments") {
		t.Errorf("an attachment with blocks: plain %q", plain)
	}

	// twenty draw whole: no button
	twenty := msg(20, false)
	if w := layoutAt(st, rt.FromMessage(codeRes{}, &twenty), o, 700); strings.Contains(string(w.d.plain), "more attachment") {
		t.Error("a button for twenty attachments")
	}
}

// The remove tooltip test's reads (remove_tip_test.go).

func hideTipsT() { theme.HideTooltips() }

// removeTipUpT reports whether the remove button's tooltip is up at now.
func removeTipUpT(v *View, now time.Time) bool {
	return v.remHot == 1 && v.copyGen == theme.TipGen() && !now.Before(v.copyTipAt.Add(removeTipDelay))
}

// An attachment's remove button has AttachmentDeleteButton's Tooltip:
// "Remove preview", above it, after BaseTooltip's 150 ms; Escape or a
// menu opening (the TooltipManager) hides it until the pointer leaves.
func TestRemoveButtonTooltip(t *testing.T) {
	st := newTestStyle()
	v := New(embedDoc(t, "x post"), Options{Own: true})
	var r input.Router
	var ops op.Ops
	const w, h = 900, 400
	t0 := time.Unix(1000, 0)
	frame := func(now time.Time) {
		ops.Reset()
		paint.FillShape(&ops, st.Palette.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(w, h))}
		v.Layout(gtx, st, &removeRec{})
		r.Frame(&ops)
	}
	frame(t0)
	if len(v.d.removes) != 1 {
		t.Fatalf("%d remove buttons", len(v.d.removes))
	}
	card := cardBox(t, v)
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(card.Min.X+20), float32(card.Min.Y+20))})
	frame(t0)
	rm := v.d.removes[0].r
	c := f32.Pt(float32(rm.Min.X+rm.Max.X)/2, float32(rm.Min.Y+rm.Max.Y)/2)
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: c})
	frame(t0)
	above := image.Rect(rm.Min.X-60, rm.Min.Y-40, rm.Max.X+60, rm.Min.Y-6).Intersect(image.Rect(0, 0, w, h))
	frame(t0.Add(100 * time.Millisecond))
	if removeTipUpT(v, t0.Add(100*time.Millisecond)) {
		t.Error("the remove button's tooltip showed before BaseTooltip's 150 ms")
	}
	frame(t0.Add(170 * time.Millisecond))
	if !removeTipUpT(v, t0.Add(170*time.Millisecond)) {
		t.Fatal("no tooltip over the remove button after 150 ms")
	}
	hideTipsT()
	frame(t0.Add(300 * time.Millisecond))
	if removeTipUpT(v, t0.Add(300*time.Millisecond)) {
		t.Error("the tooltip stayed after HideTooltips (Escape, a menu opening)")
	}
	// off the button and back: it waits its delay again, then shows; the
	// pixels (CI's GPU steps; skipped without one)
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(card.Min.X+20), float32(card.Min.Y+20))})
	frame(t0.Add(400 * time.Millisecond))
	t1 := t0.Add(500 * time.Millisecond)
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: c})
	frame(t1)
	frame(t1.Add(50 * time.Millisecond))
	if removeTipUpT(v, t1.Add(50*time.Millisecond)) {
		t.Error("back on the button, the tooltip showed before its delay")
	}
	early := pixeltest.Render(t, w, h, &ops)
	frame(t1.Add(170 * time.Millisecond))
	if !removeTipUpT(v, t1.Add(170*time.Millisecond)) {
		t.Fatal("back on the button, no tooltip after its delay")
	}
	late := pixeltest.Render(t, w, h, &ops)
	if n := pixeltest.Count(early, above, st.Palette.TooltipBg, 8); n > 30 {
		t.Errorf("tooltip pixels before the delay (%d)", n)
	}
	if n := pixeltest.Count(late, above, st.Palette.TooltipBg, 8); n < 100 {
		t.Errorf("no tooltip drawn above the remove button (%d px)", n)
	}
}

// scaledImages serves synthetic sources the way imgcache does: scaled down
// (never up) with CatmullRom so the larger side is at most px.
type scaledImages struct {
	src  map[string]*image.RGBA
	got  map[string]int // the last px asked for, per URL
	ops  map[[2]any]paint.ImageOp
	dims map[[2]any]image.Point
}

func (s *scaledImages) Get(url string, px int) (paint.ImageOp, bool) {
	s.got[url] = px
	k := [2]any{url, px}
	if op, ok := s.ops[k]; ok {
		return op, true
	}
	src, ok := s.src[url]
	if !ok {
		return paint.ImageOp{}, false
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if m := max(w, h); m > px {
		w, h = max(1, (w*px+m/2)/m), max(1, (h*px+m/2)/m)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Src, nil)
	op := paint.NewImageOp(dst)
	s.ops[k], s.dims[k] = op, image.Pt(w, h)
	return op, true
}

// edgeImage is w x h, dark left of the middle and light right of it.
func edgeImage(w, h int) *image.RGBA {
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{20, 40, 60, 255}
			if x >= w/2 {
				c = color.RGBA{230, 220, 200, 255}
			}
			im.SetRGBA(x, y, c)
		}
	}
	return im
}

// Karim (karim-1113c): a link unfurl's thumbnail looked blurry. The row
// card (MessageAttachmentDefaultV3, thumb_url) covers a 106px box with a
// 1200x630 og:image; Clack asked for the copy whose larger side was the
// box's and stretched its 55px height to 104. The copy that covers the
// box's device pixels is drawn 1:1, on whole pixels: the image's hard edge
// stays a 1-2 pixel step at 1x, 1.25x and 2x, and the favicon is asked
// for at its drawn size.
func TestUnfurlThumbSharp(t *testing.T) {
	const og, fav = "http://img.test/og.png", "http://img.test/favicon.png"
	d := attDoc("https://example.test/pricing", slack.Attachment{ID: 1, ServiceName: "example.test", ServiceIcon: fav,
		Title: "Pricing", TitleLink: "https://example.test/pricing", Text: "Synthetic plans and prices.",
		ThumbURL: og, ThumbWidth: 1200, ThumbHeight: 630, FromURL: "https://example.test/pricing", OriginalURL: "https://example.test/pricing"})
	for _, scale := range []float32{1, 1.25, 2} {
		name := strconv.FormatFloat(float64(scale), 'f', -1, 32) + "x"
		ims := &scaledImages{src: map[string]*image.RGBA{og: edgeImage(1200, 630), fav: edgeImage(64, 64)},
			got: map[string]int{}, ops: map[[2]any]paint.ImageOp{}, dims: map[[2]any]image.Point{}}
		st := NewStyle(themeShaper(), ims, LightPalette())
		v := New(d, Options{})
		w, h := int(720*scale), int(220*scale)
		var ops op.Ops
		frame := func() {
			ops.Reset()
			paint.FillShape(&ops, st.Palette.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
			gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}, Constraints: layout.Exact(image.Pt(w, h))}
			v.Layout(gtx, st, &recHandler{})
		}
		var thumb, icon image.Rectangle
		for range 3 { // the first frame asks for the larger copy
			frame()
		}
		for _, im := range v.d.imgs {
			switch im.url {
			case og:
				thumb = im.r
			case fav:
				icon = im.r
			}
		}
		if thumb.Empty() {
			t.Fatalf("%s: no thumbnail laid out (imgs %+v)", name, v.d.imgs)
		}
		got := ims.dims[[2]any{og, ims.got[og]}]
		if got.X < thumb.Dx() || got.Y < thumb.Dy() {
			t.Errorf("%s: the thumb's copy is %v for a %v box (asked for %dpx): stretched", name, got, thumb.Size(), ims.got[og])
		}
		if got.Y > thumb.Dy()+1 {
			t.Errorf("%s: the thumb's copy is %v for a %v box: more than it covers", name, got, thumb.Size())
		}
		if !icon.Empty() && ims.got[fav] != max(icon.Dx(), icon.Dy()) {
			t.Errorf("%s: favicon asked for at %dpx, drawn %v", name, ims.got[fav], icon.Size())
		}
		img := pixeltest.Render(t, w, h, &ops)
		if dir := os.Getenv("EMBEDS_SHOTS_DIR"); dir != "" {
			if f, err := os.Create(filepath.Join(dir, "unfurl-thumb-"+name+".png")); err == nil {
				png.Encode(f, img)
				f.Close()
			}
		}
		// across the edge in the box's middle row: the pixels between the
		// two colors (10%..90% of the way) are the blur
		y := (thumb.Min.Y + thumb.Max.Y) / 2
		mid := 0
		for x := thumb.Min.X + 2; x < thumb.Max.X-2; x++ {
			r := img.RGBAAt(x, y).R
			if f := (float64(r) - 20) / 210; f > 0.1 && f < 0.9 {
				mid++
			}
		}
		if mid > 2 {
			t.Errorf("%s: the thumb's edge spans %d blended pixels, want at most 2 (sharp)", name, mid)
		}
	}
}

// An image Slack made no thumbnails for (a 828×25208 phone screenshot
// comes with no thumb_* and no original_w/h) isn't fileIsImage in Slack,
// so FileGallery draws it as a file card (SINGLE_FILE, getFileType
// "generic"): Clack lays out the same card and never loads the original
// (a blank 108px tile before: imgcache refuses a side past MaxSide). The
// same image with its size but no thumbs too; a thumbnailed one stays a
// gallery tile from its thumb.
func testUnthumbedImageIsFileCard(t *testing.T) {
	st := newTestStyle()
	docOf := func(file string) rt.Doc {
		t.Helper()
		var f slack.File
		if err := json.Unmarshal([]byte(file), &f); err != nil {
			t.Fatal(err)
		}
		m := slack.Message{Type: "message", TS: "1762700000.000100", User: "U1", Upload: true, Files: []slack.File{f}}
		return rt.FromMessage(codeRes{}, &m)
	}
	const base = `"mimetype":"image/png","filetype":"png","pretty_type":"PNG","size":3272505,"mode":"hosted",` +
		`"url_private":"https://files.slack.com/files-pri/T1-F1/img_0001.png","permalink":"https://ws.slack.com/files/U1/F1/img_0001.png",` +
		`"media_display_type":"unknown","file_access":"visible","name":"IMG_0001.png","title":"IMG_0001"`
	for _, tc := range []struct{ name, js string }{
		{"no size", `{"id":"F1",` + base + `}`},
		{"with its size", `{"id":"F1",` + base + `,"original_w":828,"original_h":25208}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := layoutAt(st, docOf(tc.js), Options{CompactFiles: true}, 600)
			if len(v.d.imgs) != 0 {
				t.Errorf("%d images drawn (%s), want none: Slack draws a file card", len(v.d.imgs), v.d.imgs[0].url)
			}
			rs := v.FileRects()
			if len(rs) != 1 || rs[0].File.IsImage || rs[0].File.Thumb != nil {
				t.Fatalf("file rects %+v, want the one card", rs)
			}
			// genericFile: the 36px icon, 12px padding, 2px of border
			if want := 36 + 2*12 + 2; rs[0].R.Dy() != want || v.d.size.Y != want {
				t.Errorf("card %v, view %v: want %dpx tall", rs[0].R, v.d.size, want)
			}
			if rs[0].File.URL == "" || rs[0].File.Permalink == "" {
				t.Errorf("the card lost its file's links: %+v", rs[0].File)
			}
		})
	}

	// thumbnailed: the gallery tile from thumb_360, unchanged
	v := layoutAt(st, docOf(`{"id":"F2",`+base+`,"original_w":828,"original_h":1792,`+
		`"thumb_360":"https://files.slack.com/files-tmb/T1-F2/360.png","thumb_360_w":166,"thumb_360_h":360}`), Options{CompactFiles: true}, 600)
	if len(v.d.imgs) != 1 || v.d.imgs[0].url != "https://files.slack.com/files-tmb/T1-F2/360.png" {
		t.Fatalf("thumbnailed image: %+v, want its thumb_360 tile", v.d.imgs)
	}
	// gallery 574 (medium): portrait cap 276 → 127x276
	if r := v.d.imgs[0].r; r.Dx() != 127 || r.Dy() != 276 {
		t.Errorf("thumbnailed tile %v, want 127x276", r)
	}
}

const videoBlk = `[{"type":"video","block_id":"vid","title":{"type":"plain_text","text":"Demo"},"title_url":"https://v.test/w",` +
	`"video_url":"https://v.test/embed","thumbnail_url":"https://v.test/t.jpg","alt_text":"demo","author_name":"Someone",` +
	`"provider_name":"VidSite","provider_icon_url":"https://v.test/i.png","description":{"type":"plain_text","text":"A short description"}}]`

// TestVideoBlockLikeSlack: Slack's VideoBlock (u8h8) draws the provider
// row (its icon, name and the author), the description, the title linked
// to title_url with the trigger's caret after it, then the 360x283 player
// (450x354 in a modal or App Home), letterboxed, with its "Video" pill.
// The caret collapses the player under block_video_<ts>_<block_id>, and a
// new View of the message reads it collapsed (the store); a video block
// without a block_id keys "block_video_<ts>_" (processProps' ?? "").
func TestVideoBlockLikeSlack(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, videoBlk)
	o := Options{Channel: "C1", TS: "1700000000.000100", ViewContext: expandable.ViewChannel}
	key := expandable.VideoBlockKey(o.TS, "vid")
	if key != "block_video_1700000000.000100_vid" {
		t.Fatalf("key %q", key)
	}
	t.Cleanup(func() { forgetExpandable(key) })
	v := layoutAt(st, d, o, 700)
	thumbs := imgsWithURL(&v.d, "https://v.test/t.jpg")
	if len(thumbs) != 1 || thumbs[0].r.Dx() != 360 || thumbs[0].r.Dy() != 283 || !thumbs[0].fit {
		t.Fatalf("the player %+v", thumbs)
	}
	if icons := imgsWithURL(&v.d, "https://v.test/i.png"); len(icons) != 1 || icons[0].r.Dx() != 16 {
		t.Errorf("the provider's icon %+v", icons)
	}
	plain := string(v.d.plain)
	order := []string{"VidSite", "Someone", "A short description", "Demo", "Video"}
	at := -1
	for _, s := range order {
		i := strings.Index(plain, s)
		if i < at {
			t.Fatalf("plain %q: %q out of order (provider, author, description, title, the pill)", plain, s)
		}
		at = i
	}
	title := fragWith(t, &v.d, "Demo")
	if tg := v.d.targets[title.target]; tg.kind != tLink || tg.url != "https://v.test/w" {
		t.Errorf("the title's target %+v", tg)
	}
	if title.y > thumbs[0].r.Min.Y {
		t.Errorf("the title (baseline %d) isn't above the player (%v)", title.y, thumbs[0].r)
	}

	// the caret: collapsed, here and in a new View of the message
	tg := expTarget(v, key)
	if tg < 0 || v.d.targets[tg].on {
		t.Fatalf("no collapse caret for %s", key)
	}
	v.activate(tg, image.Point{}, nil)
	v.relayout(st, 700, 1, 1)
	if len(imgsWithURL(&v.d, "https://v.test/t.jpg")) != 0 || len(boxesOf(&v.d, bCaretRight)) != 1 {
		t.Error("the caret didn't collapse the player")
	}
	if w := layoutAt(st, d, o, 700); len(imgsWithURL(&w.d, "https://v.test/t.jpg")) != 0 {
		t.Error("a new View of the message drew the collapsed player")
	}
	forgetExpandable(key)

	// a modal's (FillBlocks): 450x354
	if w := layoutAt(st, d, Options{FillBlocks: true}, 700); len(imgsWithURL(&w.d, "https://v.test/t.jpg")) != 1 ||
		imgsWithURL(&w.d, "https://v.test/t.jpg")[0].r.Dx() != 450 || imgsWithURL(&w.d, "https://v.test/t.jpg")[0].r.Dy() != 354 {
		t.Errorf("a modal's player %+v", imgsWithURL(&w.d, "https://v.test/t.jpg"))
	}
	// no block_id
	nd := kitDoc(t, strings.Replace(videoBlk, `"block_id":"vid",`, "", 1))
	nk := expandable.VideoBlockKey("1700000000.000200", "")
	t.Cleanup(func() { forgetExpandable(nk) })
	if w := layoutAt(st, nd, Options{Channel: "C1", TS: "1700000000.000200"}, 700); expTarget(w, "block_video_1700000000.000200_") < 0 {
		t.Error("a video block without a block_id: no block_video_<ts>_ caret")
	}
}
