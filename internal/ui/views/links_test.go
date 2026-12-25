package views

import (
	"fmt"
	"image"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// linkHost records a view's link clicks: Slack's Link (the ui root's
// FollowLink), the pill's jumpToMessage, and what reached the deep-link
// handler instead (OpenURL).
type linkHost struct {
	Host
	follows, urls, jumps []string
}

func (h *linkHost) FollowLink(u string, openRoot bool) bool {
	h.follows = append(h.follows, fmt.Sprintf("%s openRoot=%v", u, openRoot))
	return true
}
func (h *linkHost) OpenURL(u string) { h.urls = append(h.urls, u) }
func (h *linkHost) JumpToMessage(ch, ts, thread string) {
	h.jumps = append(h.jumps, ch+" "+ts+" "+thread)
}

// TestRowLinksFollowSlackLinks: a link in a view's row (Activity, saved
// items, files and the rest) is Slack's Link click: a permalink goes
// through openPermalink (a mrkdwn link's with openThreadForRootMessage),
// a slack: link to handleDeepLink, a message_mention pill to
// jumpToMessage with its own ids, and a file's page (a PDF in the Files
// view) is a link like any other. Clack handed every link to the
// deep-link handler, which opened nothing for a permalink, a help article
// or a file's page and logged its path.
func TestRowLinksFollowSlackLinks(t *testing.T) {
	h := &linkHost{}
	hh := hostHandler{h}
	const ch, root = "C0THPUBLIC1", "1762516000.000100"
	perma := "https://fakeclub.slack.com/archives/" + ch + "/p1762516000000100"
	deep := "slack://channel?team=T0FAKE&id=" + ch + "&message=1762516060.000100"
	hh.OpenURL(perma)
	hh.OpenURL(deep)
	pdf := "https://fakeclub.slack.com/files/U0FAKE00002/F0SYNTH0001/plan.pdf"
	openFile(h, fileItem{core.File{ID: "F0SYNTH0001", Filetype: "pdf", Permalink: pdf}})
	tab := "https://fakeclub.slack.com/archives/" + ch + "/tabs/Ct0SYNTH01" // a channel's Links tab row (LinkEntity)
	(&ChannelFiles{base: base{h: h}}).openLink(tab)
	if m, ok := any(hh).(interface{ OpenMrkdwnLink(url, text string) }); ok {
		m.OpenMrkdwnLink(perma, "the launch thread")
	} else {
		t.Errorf("a row's mrkdwn link has no click of its own: a thread's parent wouldn't open its thread")
	}
	if p, ok := any(hh).(interface {
		OpenMessageMention(ch, ts, thread, url string)
	}); ok {
		p.OpenMessageMention(ch, root, root, perma)
	} else {
		t.Errorf("a row's message_mention pill has no click of its own")
	}
	if want := []string{perma + " openRoot=false", deep + " openRoot=false", pdf + " openRoot=false", tab + " openRoot=false",
		perma + " openRoot=true"}; !slices.Equal(h.follows, want) {
		t.Errorf("Link clicks %q\nwant %q", h.follows, want)
	}
	if len(h.urls) > 0 {
		t.Errorf("links reached the deep-link handler: %q", h.urls)
	}
	if want := []string{ch + " " + root + " " + root}; !slices.Equal(h.jumps, want) {
		t.Errorf("the pill's jumps %q, want %q (its channel_id, message_ts and thread_ts)", h.jumps, want)
	}
}

// openAtHost records the navigations to a message whose thread is known
// (popups.MessageOpener).
type openAtHost struct {
	*vaHost
	mu    sync.Mutex
	opens []string
}

func (h *openAtHost) OpenAtMessage(ch, ts, thread string, highlightRoot bool) {
	h.mu.Lock()
	h.opens = append(h.opens, fmt.Sprintf("%s %s thread %s highlightRoot=%v", ch, ts, thread, highlightRoot))
	h.mu.Unlock()
}

// TestActivityOpenInHomeOpensAtReply: Activity's "Open in home" on a
// thread's item (WabB) is toThread({channelId, threadTs, replyTs: ts,
// highlightRoot}): the thread at the item's reply, highlighted, its root
// highlighted in the conversation. Clack opened the thread at its top,
// the reply neither placed nor highlighted.
func TestActivityOpenInHomeOpensAtReply(t *testing.T) {
	log := &callLog{}
	app := actFeedAppWith(t, log.rec)
	h := &openAtHost{vaHost: &vaHost{slickHost: &slickHost{app: app, th: theme.New(false)}}}
	v := NewActivity(h)
	e := &vaEnv{size: image.Pt(1200, 900)}
	e.draw = func(gtx layout.Context) { v.Layout(gtx) }
	e.until(t, "the activity feed", func() bool { return len(actPage(v).Items) >= actFeedLen })
	e.frame()
	it := actItem(t, v, "k-thread-many")
	thread := actThread(it)
	if thread == "" || it.TS == "" || it.TS == thread {
		t.Fatalf("k-thread-many: ts %q, thread %q; want a reply in a thread", it.TS, thread)
	}
	var open func()
	for _, mi := range v.itemMenu(h, *it, actKey(it), false) {
		if mi.Key == "open_in_home" {
			open = mi.Do
		}
	}
	if open == nil {
		t.Fatal("the item's menu has no Open in home")
	}
	open()
	h.mu.Lock()
	got := slices.Clone(h.opens)
	h.mu.Unlock()
	if want := []string{it.Channel + " " + it.TS + " thread " + thread + " highlightRoot=true"}; !slices.Equal(got, want) {
		t.Errorf("Open in home opened %q, want %q (toThread at the reply, highlightRoot)", got, want)
	}
}

// timeHost records the message times clicked and the menus shown.
type timeHost struct {
	*kbHost
	mu     sync.Mutex
	opened []string
	shown  []popups.Overlay
}

func (h *timeHost) OpenMessageTime(ch, ts, thread string, tile bool) {
	h.mu.Lock()
	h.opened = append(h.opened, fmt.Sprintf("%s/%s/%s/%v", ch, ts, thread, tile))
	h.mu.Unlock()
}

func (h *timeHost) ShowOverlay(o popups.Overlay) {
	h.mu.Lock()
	h.shown = append(h.shown, o)
	h.mu.Unlock()
}

// The Threads view's times are MessageTimestamp's links (ThreadSender
// AndTimestampGeneric): a click is handleTimestampClick for the message
// (Cmd: a tile), a right-click the link's menu.
func testThreadsTimeIsALink(t *testing.T) {
	ch := fakeslack.ViewsChannel
	app, fs := vaFake(t)
	fs.SetHook(func(method string, _ url.Values) (any, bool) {
		if method == "subscriptions.thread.getView" {
			return thrOrderAnswer(thrOrderFix(ch, thrA, thrAReply, "U0FAKE00002", true)), true
		}
		return nil, false
	})
	h := &timeHost{kbHost: newKBHost(app, false)}
	v := NewThreads(h)
	e := thrViewEnv(t, v, 1)
	link := func() *popups.TimeLink {
		for _, c := range v.cards {
			if s := c.msgs[thrAReply]; s != nil {
				return &s.time
			}
		}
		return nil
	}
	var p f32.Point
	e.until(t, "the reply's time", func() bool {
		l := link()
		if l == nil || !l.Shown() {
			return false
		}
		full, _, ok := e.r.AreaBounds(l.Tag())
		if !ok || full.Empty() {
			return false
		}
		c := full.Min.Add(full.Size().Div(2))
		p = f32.Pt(float32(c.X), float32(c.Y))
		return true
	})
	at := time.Second
	press := func(b pointer.Buttons, mods key.Modifiers) {
		e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: at},
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: b, Position: p, Modifiers: mods, Time: at + time.Millisecond},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p, Modifiers: mods, Time: at + 2*time.Millisecond})
		at += time.Second
		for k := 0; k < 3; k++ {
			e.frame()
		}
	}
	press(pointer.ButtonPrimary, 0)
	if !link().Hovered() {
		t.Error("the pointer on the reply's time doesn't hover it")
	}
	press(pointer.ButtonPrimary, key.ModShortcut)
	h.mu.Lock()
	got := fmt.Sprint(h.opened)
	h.mu.Unlock()
	if want := fmt.Sprint([]string{ch + "/" + thrAReply + "/" + thrA + "/false", ch + "/" + thrAReply + "/" + thrA + "/true"}); got != want {
		t.Errorf("clicks on the reply's time opened %s, want %s (a click, then a Cmd click)", got, want)
	}
	press(pointer.ButtonSecondary, 0)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.shown) == 0 {
		t.Fatal("a right-click on the time showed no menu")
	}
	m, ok := h.shown[len(h.shown)-1].(*popups.Menu)
	if !ok || len(m.Items()) < 2 || m.Items()[0].Label != "Copy Link" || m.Items()[1].Label != "Open Link" {
		t.Errorf("the time's right-click showed %T %v, want the link menu (Copy Link, Open Link)", h.shown[len(h.shown)-1], m)
	}
}

// pinTimeHost records the message times clicked in the pins view.
type pinTimeHost struct {
	*pfHost
	mu     sync.Mutex
	opened []string
}

func (h *pinTimeHost) OpenMessageTime(ch, ts, thread string, tile bool) {
	h.mu.Lock()
	h.opened = append(h.opened, fmt.Sprintf("%s/%s/%v", ch, ts, tile))
	h.mu.Unlock()
}

// A pin's time is BasePinnedMessage's MessageTimestamp (clickable, full):
// the message's permalink as a link, whose click is handleTimestampClick
// (not the row's open); a right-click on it is the pin's own menu.
func testPinsTimeIsALink(t *testing.T) {
	app, fs := pfCore(t)
	ph := pfHostFor(t, app, fs, false)
	h := &pinTimeHost{pfHost: ph}
	v := NewChannelPins(h, fakeslack.PinsChannelID)
	e := &vaEnv{size: image.Pt(1100, 900)}
	pfDraw(e, ph, v.Layout)
	e.until(t, "the pins", func() bool { return v.Loaded() && len(v.Items()) == 4 })
	e.frame()
	key := fakeslack.PinnedTS[0]
	r := v.rows[key]
	if r == nil {
		t.Fatal("no row for the first pin")
	}
	tl := pinTimeT(r)
	full, _, ok := e.r.AreaBounds(tl.Tag())
	if !ok || full.Empty() {
		t.Fatalf("the first pin's time has no area (%v, %v)", full, ok)
	}
	c := full.Min.Add(full.Size().Div(2))
	p := f32.Pt(float32(c.X)+.5, float32(c.Y)+.5)
	at := time.Second
	press := func(b pointer.Buttons) {
		e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: at},
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: b, Position: p, Time: at + time.Millisecond},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p, Time: at + 2*time.Millisecond})
		at += time.Second
		for k := 0; k < 3; k++ {
			e.frame()
		}
	}
	press(pointer.ButtonPrimary)
	if !tl.Hovered() {
		t.Error("the pointer on the pin's time doesn't hover its link")
	}
	h.mu.Lock()
	got := fmt.Sprint(h.opened)
	h.mu.Unlock()
	if want := fmt.Sprint([]string{fakeslack.PinsChannelID + "/" + key + "/false"}); got != want {
		t.Errorf("a click on the pin's time opened %s, want %s (handleTimestampClick)", got, want)
	}
	// a right-click on the time is the pin's own menu, as on the rest of
	// the row (BasePinnedMessage's row takes it before the <a>)
	var want []string
	for _, it := range v.Items() {
		if it.Key() == key {
			for _, mi := range v.menuItems(it) {
				want = append(want, mi.Label)
			}
		}
	}
	n := len(ph.open())
	press(pointer.ButtonSecondary)
	os := ph.open()
	if len(os) <= n {
		t.Fatal("a right-click on the pin's time showed no menu")
	}
	m, ok := os[len(os)-1].(*popups.Menu)
	var labels []string
	if ok {
		for _, mi := range m.Items() {
			labels = append(labels, mi.Label)
		}
	}
	if !ok || len(want) == 0 || fmt.Sprint(labels) != fmt.Sprint(want) {
		t.Errorf("the pin time's right-click showed %T %v, want the pin's menu %v", os[len(os)-1], labels, want)
	}
}

func TestTimeLinks(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"PinsTimeIsALink", testPinsTimeIsALink},
		{"ThreadsTimeIsALink", testThreadsTimeIsALink},
	} {
		t.Run(c.name, c.run)
	}
}

// pinTimeT is a pin row's time link (pins_time_link_test.go).
func pinTimeT(r *cpRow) *popups.TimeLink { return &r.time }
