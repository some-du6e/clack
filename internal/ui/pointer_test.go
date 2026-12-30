package ui

import (
	"context"
	"image"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/op"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/ctxclick"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Taut's ClickToLoad through the whole window (ui-taut): a Spotify
// unfurl's media is Slack's AttachmentMedia on its own (the card's right
// box), with audioHtml and audioHtmlHeight from the attachment, so the
// plugin's patch replaces the player with its "Load Spotify" placeholder
// (Slack's click-to-play markup, drawn with Slack's rules and the legacy
// icon font's play glyph) while the card's title, text and footer stay.
// A screenshot goes to TAUT_SHOTS_DIR. Synthetic data only.

func TestTautViewClickToLoad(t *testing.T) {
	dir := os.Getenv("TAUT_PLUGINS_DIR")
	if dir == "" {
		t.Skip("TAUT_PLUGINS_DIR not set: the ui-taut workflow builds Taut's plugins and runs this")
	}
	const track = "https://open.spotify.com/track/0SyntheticTrack00000"
	e := newSV(t, func(home string, a *App, ca *core.App) {
		ca.S.SetLatest(ttGen, []slack.Message{{Type: "message", TS: "1700000000.000100", User: svBob, Text: "<" + track + ">",
			Attachments: []slack.Attachment{{ID: 1, ServiceName: "Spotify", ServiceIcon: "https://avatars.invalid/spotify.png",
				Title: "A Synthetic Song", TitleLink: track, FromURL: track, OriginalURL: track, Text: "Song · Synthetic Band · 2025",
				ThumbURL: "https://thumbs.invalid/synthetic-cover.jpg", ThumbWidth: 300, ThumbHeight: 300,
				AudioHTML:  `<iframe width="400" height="152" frameborder="0" allowtransparency="true" src="https://open.spotify.com/embed/track/0SyntheticTrack00000?utm_source=oembed"></iframe>`,
				AudioHTMLH: 152}}}}, false)
	})
	tt := e.a.Taut()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	code, err := os.ReadFile(filepath.Join(dir, "ClickToLoad.js"))
	if err != nil {
		t.Fatal(err)
	}
	id, err := tt.Import(ctx, code, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.SetEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	e.until(10*time.Second, "AttachmentMedia patched", func() bool { return slackc.Patched("AttachmentMedia") })
	e.until(15*time.Second, "the Load Spotify placeholder in the card's media", func() bool {
		return e.tree("taut-click-to-load", "Load Spotify") != ""
	})
	// the placeholder stands for the player: it read the provider from
	// audioHtml's iframe ("Load Spotify") and took audioHtmlHeight as its
	// height; it covers the media alone, not the card's title
	tr := e.tree("taut-click-to-load", "Load Spotify")
	if !strings.Contains(tr, `"height":152`) {
		t.Errorf("the placeholder's height isn't audio_html_height's 152: %.600s", tr)
	}
	if strings.Contains(tr, "A Synthetic Song") {
		t.Errorf("the media's tree holds the card's title: the patch should cover the media alone")
	}
	sh := newSVShooter(t, e)
	sh.dir = os.Getenv("TAUT_SHOTS_DIR")
	for i := 0; i < 5; i++ {
		e.frame()
	}
	img := sh.shot()
	sh.save("click-to-load", img)
	if sh.dir != "" {
		x := int(theme.RailW) + e.a.sidebar.width
		sh.save("click-to-load-pane", img.SubImage(image.Rect(x, int(theme.TopNavH), e.sz.X, e.sz.Y)).(*image.RGBA))
	}
}

// ctxShell is the whole window over an offline core (no plugins), driven
// through a real input.Router: svEnv's helpers without Slick.
func ctxShell(t *testing.T) *svEnv {
	t.Helper()
	a, ca := ttApp(t, t.TempDir())
	ca.S.PutUsers([]slack.User{{ID: svAlice, Name: "alice", RealName: "Alice Example", Profile: slack.Profile{DisplayName: "alice", RealName: "Alice Example"}}})
	ca.S.PutConv(slack.Conversation{ID: svRandom, Name: "random", IsChannel: true, IsMember: true, NumMembers: 3})
	ca.S.PutConv(slack.Conversation{ID: svDM, IsIM: true, User: svAlice, IsMember: true})
	b := newBackend(ca, "")
	b.app = a
	b.ctx, b.cancel = context.WithCancel(context.Background())
	t.Cleanup(b.cancel)
	for _, ch := range []string{ttGen, svRandom, svDM} {
		b.fetched[ch] = time.Now() // offline: no tabs/facepile fetches
	}
	a.data = b
	b.apply(a, ca.Snapshot())
	m := &b.m
	m.Sections = []sbSection{
		{ID: "Lchannels", Name: "Channels", Type: "channels", Rows: []string{ttGen, svRandom}},
		{ID: "Ldms", Name: "Direct messages", Type: "direct_messages", Rows: []string{svDM}},
	}
	m.version++
	e := &svEnv{t: t, a: a, ca: ca, ops: new(op.Ops), rt: new(input.Router), sz: image.Pt(1280, 860), trees: map[uint64][]byte{}}
	sbMenuTap = e.menu
	t.Cleanup(func() { sbMenuTap = nil })
	a.Navigate("c/" + ttGen)
	for i := 0; i < 5; i++ {
		e.frame()
	}
	return e
}

// Sidebar rows open their menu on a right-click, and on macOS on a
// Ctrl+click, which doesn't also open the conversation.
func TestSidebarRowContextMenu(t *testing.T) {
	e := ctxShell(t)
	e.rightClick(svRandom)
	if e.lastMenu(svRandom) == nil {
		t.Fatal("right-clicking #random's row opened no menu")
	}
	if got := e.a.router.Current(); got != Route("c/"+ttGen) {
		t.Errorf("the right-click navigated to %q", got)
	}

	e.a.overlays = nil // the open menu's scrim would take the next press
	e.frame()
	prev := ctxclick.Mac
	ctxclick.Mac = true
	t.Cleanup(func() { ctxclick.Mac = prev })
	p, ok := e.rowPos(svDM)
	if !ok {
		t.Fatal("no row for the DM")
	}
	e.clock += time.Second
	e.rt.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: e.clock},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Modifiers: key.ModCtrl, Position: p, Time: e.clock + 10*time.Millisecond},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Modifiers: key.ModCtrl, Position: p, Time: e.clock + 60*time.Millisecond},
	)
	e.frame()
	e.frame()
	if e.lastMenu(svDM) == nil {
		t.Error("Ctrl+click on the DM's row (macOS) opened no menu")
	}
	if got := e.a.router.Current(); got != Route("c/"+ttGen) {
		t.Errorf("Ctrl+click (macOS) navigated to %q", got)
	}
}

// The channel header's title opens the channel menu at the pointer on a
// right-click (Slack's ChannelContextMenu around the title).
func TestHeaderTitleContextMenu(t *testing.T) {
	e := ctxShell(t)
	a := e.a
	conv := a.model().conv(ttGen)
	if conv == nil {
		t.Fatal("no #general")
	}
	var rt input.Router
	ops := new(op.Ops)
	frame := func() {
		ops.Reset()
		gtx := ttContext(ops, image.Pt(900, 49))
		gtx.Source = rt.Source()
		a.layoutChannelHeader(gtx, ttGen, conv)
		rt.Frame(ops)
	}
	frame()
	menus := func() int {
		n := 0
		for _, o := range a.overlays {
			if m, ok := o.(*popups.Menu); ok {
				for _, it := range m.Items() {
					if it.Label == "Copy" && len(it.Sub) > 0 {
						n++
						break
					}
				}
			}
		}
		return n
	}
	press := func(p f32.Point, b pointer.Buttons, mods key.Modifiers, at time.Duration) {
		rt.Queue(
			pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: at},
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: b, Modifiers: mods, Position: p, Time: at + 10*time.Millisecond},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Modifiers: mods, Position: p, Time: at + 60*time.Millisecond},
		)
		frame()
		frame()
	}
	title := f32.Pt(70, 24) // the title button starts at x 52
	press(title, pointer.ButtonSecondary, 0, time.Second)
	if menus() != 1 {
		t.Fatalf("right-clicking the header title opened %d channel menus", menus())
	}
	press(f32.Pt(25, 24), pointer.ButtonSecondary, 0, 2*time.Second) // the star button
	if menus() != 1 {
		t.Errorf("right-clicking the star opened a channel menu")
	}

	prev := ctxclick.Mac
	ctxclick.Mac = true
	t.Cleanup(func() { ctxclick.Mac = prev })
	press(title, pointer.ButtonPrimary, key.ModCtrl, 3*time.Second)
	if menus() != 2 {
		t.Errorf("Ctrl+click (macOS) on the header title opened %d more channel menus", menus()-1)
	}
}

// Clicking images in messages through Gio's router against fakeslack's
// #files-gallery (synthetic files only): every gallery tile opens Slack's
// image viewer on its own file, the "+ N" tile on the file under it, in
// the channel and in a thread; small and wide-short screenshots (thumbs
// only up to thumb_360) draw as gallery images, not "FILE" cards.

type openedImage struct {
	img richtext.Image
	ts  string
}

// recordLightbox makes OpenLightbox report what it opened (the viewer
// still opens).
func recordLightbox(t *testing.T) func() []openedImage {
	var mu sync.Mutex
	var got []openedImage
	prev := mkLightbox
	mkLightbox = func(a *App, img richtext.Image, m core.Message) Overlay {
		mu.Lock()
		got = append(got, openedImage{img, m.TS})
		mu.Unlock()
		return prev(a, img, m)
	}
	t.Cleanup(func() { mkLightbox = prev })
	return func() []openedImage {
		mu.Lock()
		defer mu.Unlock()
		return append([]openedImage(nil), got...)
	}
}

// clickAt is a primary click with its own timestamps (two clicks at the
// same time would be a double click).
func (e *perfEnv) clickAt(p image.Point, at time.Duration) {
	pt := f32.Pt(float32(p.X), float32(p.Y))
	e.r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt, Time: at},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt, Time: at + time.Millisecond},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt, Time: at + 2*time.Millisecond},
	)
}

func (e *perfEnv) channelFiles(ch string) []messages.FileRect {
	if c := e.a.convos[ch+"/"]; c != nil {
		if l, ok := c.list.(channelList); ok {
			return l.FileRects()
		}
	}
	return nil
}

func (e *perfEnv) threadFiles(ch, ts string) []messages.FileRect {
	if c := e.a.convos[ch+"/"+ts]; c != nil {
		if l, ok := c.list.(threadList); ok {
			return l.FileRects()
		}
	}
	return nil
}

func rectsOf(rs []messages.FileRect, ts string) []messages.FileRect {
	var out []messages.FileRect
	for _, r := range rs {
		if r.TS == ts {
			out = append(out, r)
		}
	}
	return out
}

// clickTiles clicks the middle of every tile of message ts (rects from
// get) and checks the viewer opened on that tile's file; files are the
// message's files, so the last tile of a "+ N" gallery must be the file
// under it.
func clickTiles(t *testing.T, e *perfEnv, opened func() []openedImage, name, ts string, files []*richtext.File, get func() []messages.FileRect, clock *time.Duration) {
	t.Helper()
	rs := rectsOf(get(), ts)
	if len(rs) == 0 {
		t.Errorf("%s: no file on screen", name)
		return
	}
	if len(rs) > len(files) {
		t.Errorf("%s: %d tiles for %d files", name, len(rs), len(files))
		return
	}
	for i, r := range rs {
		if r.File.ID != files[i].ID {
			t.Errorf("%s: tile %d is %s, want %s", name, i, r.File.ID, files[i].ID)
		}
		if !r.File.IsImage {
			continue // videos open the player, not the image viewer
		}
		if r.R.Dy() < 100 || r.R.Dx() < 100 {
			t.Errorf("%s: tile %d is %v, not a gallery tile", name, i, r.R)
		}
		before := len(opened())
		*clock += 500 * time.Millisecond
		c := r.R.Min.Add(r.R.Max).Div(2)
		e.clickAt(c, *clock)
		for k := 0; k < 4; k++ {
			e.frame()
		}
		got := opened()
		if len(got) != before+1 {
			t.Errorf("%s: clicking tile %d (%s at %v) didn't open the image viewer", name, i, r.File.ID, c)
			continue
		}
		if o := got[len(got)-1]; o.img.URL != files[i].URL || o.ts != ts {
			t.Errorf("%s: tile %d opened %s (message %s), want %s (%s)", name, i, o.img.URL, o.ts, files[i].URL, ts)
		}
		e.a.dismissTop()
		for k := 0; k < 3; k++ {
			e.frame()
		}
	}
}

func TestFilesClickOpensViewer(t *testing.T) {
	opened := recordLightbox(t)
	e := filesEnv(t, image.Pt(1440, 6000), false)
	ch := fakeslack.FilesChannelID
	var clock time.Duration
	e.until("file tiles on screen", 10*time.Second, func() bool { return len(e.channelFiles(ch)) > 20 })
	cases := []string{"one image", "portrait image", "two images", "three images", "four images", "six images",
		"image and video", "own image", "wide short image", "tiny image"}
	for _, name := range cases {
		m := e.filesMsg(name)
		files := docFiles(m)
		for _, f := range files {
			if !f.IsImage && !f.IsVideo {
				continue
			}
			if f.IsImage && f.Thumb == nil {
				t.Errorf("%s: %s has no inline thumb (draws as a file card)", name, f.ID)
			}
		}
		clickTiles(t, e, opened, name, m.TS, files, func() []messages.FileRect { return e.channelFiles(ch) }, &clock)
	}
	if rs := rectsOf(e.channelFiles(ch), e.filesMsg("six images").TS); len(rs) >= 6 {
		t.Errorf("six images: %d tiles, want a \"+ N\" tile", len(rs))
	}

	// the same in a thread (narrower: the "+ N" tile comes sooner)
	root := ""
	for _, c := range e.fs.FilesCases() {
		if c.Name == fakeslack.FilesThread {
			root = c.TS
		}
	}
	e.a.OpenThread(ch, root)
	e.until("the thread's files", 15*time.Second, func() bool { return len(e.threadFiles(ch, root)) >= 2 })
	e.settle(300 * time.Millisecond)
	replies := e.fs.FilesReplies(root)
	if len(replies) != 4 {
		t.Fatalf("thread fixture: %d messages", len(replies))
	}
	c := e.a.data.core
	for _, r := range replies[1:] {
		m := c.MessageFromSlack(ch, &r)
		clickTiles(t, e, opened, "thread "+r.Text, r.TS, docFiles(m), func() []messages.FileRect { return e.threadFiles(ch, root) }, &clock)
	}
}

// A pasted screenshot whose message event beats Slack's processing (the
// file has a name and url_private but no mimetype, filetype or thumbs)
// starts as a file card, becomes a gallery image once files.info has the
// processed file, and then opens the viewer.
func TestFilesUnprocessedPasteBecomesImage(t *testing.T) {
	opened := recordLightbox(t)
	e := filesEnv(t, image.Pt(1440, 6000), false)
	ch := fakeslack.FilesChannelID
	const id, ts = "F0FILESPST01", "1762609000.000100"
	stub := map[string]any{"id": id, "created": 1762609000, "timestamp": 1762609000, "name": "image.png", "title": "image.png",
		"mimetype": "", "filetype": "", "pretty_type": "", "user": "U0FAKE00001", "size": 0, "mode": "hosted",
		"is_external": false, "url_private": e.fs.URL + "img/1022x125/" + id + ".png", "media_display_type": "unknown",
		"permalink": e.fs.URL + "files/" + id + "/image.png", "has_rich_preview": false, "file_access": "visible"}
	processed := map[string]any{}
	for k, v := range stub {
		processed[k] = v
	}
	for k, v := range map[string]any{"mimetype": "image/png", "filetype": "png", "pretty_type": "PNG", "size": 9000,
		"original_w": 1022, "original_h": 125, "thumb_64": e.fs.URL + "img/64x8/" + id + ".png", "thumb_160": e.fs.URL + "img/160x20/" + id + ".png",
		"thumb_360": e.fs.URL + "img/360x44/" + id + ".png", "thumb_360_w": 360, "thumb_360_h": 44} {
		processed[k] = v
	}
	var mu sync.Mutex
	infos := 0
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "files.info" || f.Get("file") != id {
			return nil, false
		}
		mu.Lock()
		defer mu.Unlock()
		infos++
		if infos == 1 { // still processing
			return map[string]any{"ok": true, "file": stub}, true
		}
		return map[string]any{"ok": true, "file": processed}, true
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
	c := e.a.data.core
	evs, stop := c.Subscribe()
	defer stop()
	c.SetRealtime(true)
	dl := time.After(10 * time.Second)
	for up := false; !up; {
		select {
		case ev := <-evs:
			up = ev.Type == "connection" && ev.Connected
		case <-dl:
			t.Fatal("no realtime connection")
		}
	}
	e.fs.Push(map[string]any{"type": "message", "subtype": "file_share", "channel": ch, "ts": ts, "event_ts": ts, "user": "U0FAKE00001",
		"text": "this too", "upload": true, "files": []any{stub}})
	e.until("the paste in the channel", 10*time.Second, func() bool { return len(rectsOf(e.channelFiles(ch), ts)) > 0 })
	e.until("the paste as a gallery image", 20*time.Second, func() bool {
		rs := rectsOf(e.channelFiles(ch), ts)
		return len(rs) == 1 && rs[0].File.IsImage && rs[0].File.Thumb != nil
	})
	m, ok := c.S.Find(ch, ts)
	if !ok {
		t.Fatal("the paste isn't stored")
	}
	var clock time.Duration
	clickTiles(t, e, opened, "processed paste", ts, docFiles(c.MessageFromSlack(ch, &m)), func() []messages.FileRect { return e.channelFiles(ch) }, &clock)
}

// timePoint is the middle of message ts's time in the pane's list (router
// coordinates), waiting for the row to draw it.
func (e *perfEnv) timePoint(t *testing.T, pane, ch, list, ts string) image.Point {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		for _, r := range e.paneRows(pane, ch, list) {
			if r.TS != ts || r.TimeTag == nil {
				continue
			}
			if full, _, ok := e.r.AreaBounds(r.TimeTag); ok && !full.Empty() {
				return full.Min.Add(full.Size().Div(2))
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("message %s's time isn't drawn in %s/%s: %s", ts, ch, list, drawnState(e.paneRows(pane, ch, list)))
		}
		e.frame()
		time.Sleep(time.Millisecond)
	}
}

// timeClick clicks the time at p (mods held), at a distinct time.
func (e *perfEnv) timeClick(p image.Point, mods key.Modifiers, at time.Duration) {
	pt := f32.Pt(float32(p.X), float32(p.Y))
	e.r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt, Time: at},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt, Modifiers: mods, Time: at + time.Millisecond},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt, Modifiers: mods, Time: at + 2*time.Millisecond},
	)
	for k := 0; k < 4; k++ {
		e.frame()
	}
}

// A message's time is Slack's c-timestamp link (MessageTimestamp): a
// click opens its permalink, which highlights the message (the channel's,
// a reply's in its thread); Cmd on a reply opens its thread in the split
// view; a right-click is the link's menu, Copy Link and Open Link, for
// the message's permalink.
func TestMessageTimeIsAPermalink(t *testing.T) {
	e := threadHeaderEnv(t, false)
	pub, root := fakeslack.ThreadPublicID, fakeslack.ThreadRootTS
	e.openChannel(pub)
	e.settle(800 * time.Millisecond)

	// the root's time in the channel: its permalink, the root highlighted
	p := e.timePoint(t, "", pub, "", root)
	e.timeClick(p, 0, time.Second)
	e.waitDrawn(t, "a click on the root's time (its permalink)", 10*time.Second, "", pub, "",
		func(rows []messages.SenderView) bool { return lit(rows, root) })
	if r := e.a.router.Current(); r.Channel() != pub {
		t.Errorf("after the click the route is %q, want the channel %s", r, pub)
	}

	// a right-click: the shell's link menu for the permalink
	n := len(e.a.overlays)
	p = e.timePoint(t, "", pub, "", root)
	pt := f32.Pt(float32(p.X), float32(p.Y))
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt, Time: 3 * time.Second},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonSecondary, Position: pt, Time: 3*time.Second + time.Millisecond},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt, Time: 3*time.Second + 2*time.Millisecond})
	e.until("the time's menu", 10*time.Second, func() bool { e.frame(); return len(e.a.overlays) > n })
	m, ok := e.a.overlays[len(e.a.overlays)-1].(*popups.Menu)
	if !ok {
		t.Fatalf("the right-click opened %T", e.a.overlays[len(e.a.overlays)-1])
	}
	var labels []string
	for _, it := range m.Items() {
		labels = append(labels, it.Label)
	}
	if got := strings.Join(labels, "|"); !strings.HasPrefix(got, "Copy Link|Open Link") {
		t.Errorf("the time's right-click menu is %q, want the link menu (Copy Link, Open Link)", got)
	}
	m.Dismiss()
	e.frame()

	// a reply's time inside its thread: the reply highlighted there (a
	// reply that starts a group: its time is the header's, drawn at rest;
	// a grouped one's gutter time shows only under the pointer)
	e.a.OpenThread(pub, root)
	e.settle(800 * time.Millisecond)
	reply := ""
	tries := 0
	e.until("a reply's time", 10*time.Second, func() bool {
		e.frame()
		rows := e.paneRows("", pub, root)
		var rootRow *messages.SenderView
		for i := range rows {
			if rows[i].TS == root {
				rootRow = &rows[i]
			}
			if rows[i].TS != root && rows[i].TimeTag != nil {
				reply = rows[i].TS
				return true
			}
		}
		// every reply grouped: the pointer on the last one shows its
		// gutter time (placed from the root's time and the rows' tops)
		if tries++; tries > 20 && rootRow != nil && rootRow.TimeTag != nil && len(rows) > 1 {
			if full, _, ok := e.r.AreaBounds(rootRow.TimeTag); ok {
				last := rows[len(rows)-1]
				y := full.Min.Y + (last.Top - rootRow.Top) + 10
				e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(full.Min.X+40), float32(y)), Time: 4 * time.Second})
			}
		}
		return false
	})
	p = e.timePoint(t, "", pub, root, reply)
	e.timeClick(p, 0, 5*time.Second)
	// openPermalink's jumpToMessage: the thread at the reply; its
	// highlight is jumpToThreadReply's (client-boot 6IaZ): under the
	// nested view none when the navigation came from the thread's own
	// conversation, as it does here (openThreadAt's flash)
	e.until("the thread at the reply", 10*time.Second, func() bool {
		e.frame()
		s := e.a.secondary
		return s.kind == secThread && s.channel == pub && s.ts == root && s.at == reply
	})
	if r := e.a.router.Current(); r != Route("c/"+pub+"/t/"+root) {
		t.Errorf("a click on the reply's time: route %q, want the thread c/%s/t/%s", r, pub, root)
	}
	if lit(e.paneRows("", pub, root), reply) && e.a.nestedSecondary() {
		t.Errorf("a click on the reply's time in its own conversation's thread highlighted it; jumpToThreadReply doesn't under the nested view")
	}

	// Cmd on a reply's time: its thread in the split view (shouldOpenInTile)
	p = e.timePoint(t, "", pub, root, reply)
	e.timeClick(p, key.ModShortcut, 7*time.Second)
	if got, want := e.a.splitTop(), Route("c/"+pub+"/t/"+root); got != want {
		t.Errorf("a Cmd click on the reply's time: split view %q, want %q", got, want)
	}
}
