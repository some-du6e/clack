package messages

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// The thread pane's states and the reply bar's drafts (docs/THREADS-AUDIT.md
// "Loading", "Load error", "Drafts and scheduled replies", "j"), against
// Slack's CDN build 4d0c78085232: ThreadsFlexpane and ThreadsError
// (client-boot-shared puxw), FlexpaneLoading (usav), ReplyBar's
// getLinkTextWithScheduledDrafts (v8ac) and ThreadsFlexpane's onKeyDown.
// Synthetic only: internal/fakeslack, nothing talks to Slack.

func testReplyBarLinkLikeSlack(t *testing.T) {
	for _, c := range []struct {
		replies, sched int
		draft, open    bool
		text, icon     string
	}{
		{3, 0, false, false, "3 replies", ""},
		{1, 0, true, false, "1 reply & 1 draft", ""},
		{3, 0, true, true, "3 replies", ""},
		{3, 2, false, false, "3 replies & 2 scheduled", ""},
		{3, 2, false, true, "3 replies & 2 scheduled", ""},
		{3, 1, true, false, "3 replies, 1 scheduled, 1 draft", ""},
		{3, 1, true, true, "3 replies & 1 scheduled", ""},
		{0, 2, true, false, "2 scheduled & 1 draft", ""},
		{0, 2, true, true, "2 scheduled", ""},
		{0, 0, true, false, "1 draft", "pencil"},
		{0, 0, true, true, "", "pencil"},
		{0, 1, false, false, "1 scheduled", "scheduled-send"},
	} {
		text, icon := replyBarLink(c.replies, c.draft, c.sched, c.open)
		if text != c.text || icon != c.icon {
			t.Errorf("%d replies, draft %v, %d scheduled, open %v: %q (%q), Slack %q (%q)", c.replies, c.draft, c.sched, c.open, text, icon, c.text, c.icon)
		}
	}
	// ThreadReplies / ReplyBar: no bar without anything to show, none
	// for the open thread whose only content is the draft in its composer
	for _, c := range []struct {
		replies, sched int
		draft, open    bool
		want           bool
	}{
		{0, 0, false, false, false}, {0, 0, true, false, true}, {0, 0, true, true, false}, {0, 1, false, true, true}, {2, 0, false, true, true},
	} {
		if got := replyBarShown(c.replies, c.draft, c.sched, c.open); got != c.want {
			t.Errorf("shown(%d replies, draft %v, %d scheduled, open %v) = %v, want %v", c.replies, c.draft, c.sched, c.open, got, c.want)
		}
	}
}

// The channel's reply bars count the thread's draft and scheduled
// replies, and a thread with a draft but no replies gets a bar.
func testReplyBarDraftsLikeSlack(t *testing.T) {
	app, _, ts := shotsApp(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := app.SaveDraft(ctx, core.DraftOpts{Channel: tShots, ThreadTS: ts["root"], Text: "half a reply"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SaveDraft(ctx, core.DraftOpts{Channel: tShots, ThreadTS: ts["b1"], Text: "a first reply"}); err != nil {
		t.Fatal(err)
	}
	host := coreHost{app: app, th: theme.New(false)}
	v := NewChannelView(host, tShots)
	v.Preview = true
	f := frameFn(v)
	link := func(key string) string {
		if r := v.s.rows[ts[key]]; r != nil {
			return r.replyLink
		}
		return ""
	}
	until(t, 5*time.Second, "the reply bars", f, func() bool { return link("root") != "" && link("b1") != "" })
	if got := link("root"); got != "3 replies & 1 draft" {
		t.Errorf("root's reply bar %q, want \"3 replies & 1 draft\"", got)
	}
	if got := link("b1"); got != "1 draft" {
		t.Errorf("b1 (no replies, a draft): %q, want \"1 draft\" after the pencil", got)
	}
	// its description: getThreadLatestDraftText of the draft just saved
	// (last_updated_ts is in milliseconds)
	if r := v.s.rows[ts["b1"]]; r == nil {
		t.Error("no b1 row")
	} else if d := r.replyBarNoReplies(time.Now(), false); d != "Last edited today at "+clock(draftUpdated(r.draftAt)) && d != "Last edited 1 minute ago" {
		t.Errorf("b1's description %q (draft updated %q)", d, r.draftAt)
	}
	// a scheduled reply joins the count
	at := time.Now().Add(48 * time.Hour).Unix()
	if _, err := app.SaveDraft(ctx, core.DraftOpts{Channel: tShots, ThreadTS: ts["root"], Text: "later", DateScheduled: at}); err != nil {
		t.Fatal(err)
	}
	until(t, 5*time.Second, "the scheduled reply", f, func() bool { return link("root") == "3 replies, 1 scheduled, 1 draft" })
}

// thread fetches held or failed by the fake's hook
type repliesGate struct {
	mu      sync.Mutex
	hold    chan struct{}
	failure string // the error conversations.replies answers with ("" passes)
	calls   atomic.Int32
}

func (g *repliesGate) hook(method string, f url.Values) (any, bool) {
	if method != "conversations.replies" {
		return nil, false
	}
	g.calls.Add(1)
	g.mu.Lock()
	hold := g.hold
	g.mu.Unlock()
	if hold != nil {
		<-hold
	}
	g.mu.Lock()
	failure := g.failure // what the test set while the call was held
	g.mu.Unlock()
	if failure != "" {
		return map[string]any{"ok": false, "error": failure}, true
	}
	// the root alone (the store has the message; the fake doesn't know
	// the shots channel)
	return map[string]any{"ok": true, "has_more": false, "messages": []any{map[string]any{"type": "message", "ts": f.Get("ts"),
		"user": "UBEN00001", "text": "root", "thread_ts": f.Get("ts")}}}, true
}

func paneLabels(f func()) []string {
	var mu sync.Mutex
	var got []string
	labelHook = func(txt string, _ textStyle) { mu.Lock(); got = append(got, txt); mu.Unlock() }
	f()
	labelHook = nil
	return got
}

func TestThreadPaneLoadingAndErrorLikeSlack(t *testing.T) {
	app, fs, ts := shotsApp(t)
	g := &repliesGate{hold: make(chan struct{})}
	fs.SetHook(g.hook)
	host := coreHost{app: app, th: theme.New(false)}

	// isLoading: FlexpaneLoading's "Loading thread…", no skeleton rows,
	// and no reply box: ThreadsFlexpane is initializing (no timestamps),
	// so getThreadRowsAndKeys leaves out the input row (build 2cd9270e786c)
	tv := NewThreadView(host, tShots, ts["b1"])
	f := frameFn(tv)
	until(t, 5*time.Second, "the fetch", f, func() bool { return g.calls.Load() > 0 })
	ls := paneLabels(f)
	if !drewLabel(ls, "Loading thread…") || !tv.HidesComposer() {
		t.Errorf("loading: labels %q, composer hidden %v; want \"Loading thread…\" over the pane and no reply box", ls, tv.HidesComposer())
	}

	// a failed fetchReplies: ThreadsError, and no composer
	g.mu.Lock()
	g.failure = "internal_error"
	close(g.hold)
	g.hold = nil
	g.mu.Unlock()
	until(t, 10*time.Second, "the error", f, func() bool { return tv.s.threadErrored(host) })
	if !tv.HidesComposer() {
		t.Error("ThreadsError keeps the reply box")
	}
	ls = paneLabels(f)
	for _, want := range []string{"Couldn’t load thread", "If the problem persists, please ", "drop us a line."} {
		if !drewLabel(ls, want) {
			t.Errorf("ThreadsError lacks %q (drew %q)", want, ls)
		}
	}
	// Try Again fetches again
	g.mu.Lock()
	g.failure = ""
	g.mu.Unlock()
	n := g.calls.Load()
	tv.s.retryBtn.Click()
	until(t, 10*time.Second, "the retry", f, func() bool { return g.calls.Load() > n && !tv.HidesComposer() && tv.s.snap.loaded })

	// thread_not_found: "This message was deleted.", nothing else
	g.mu.Lock()
	g.failure = "thread_not_found"
	g.mu.Unlock()
	tv2 := NewThreadView(host, tShots, ts["b2"])
	f2 := frameFn(tv2)
	until(t, 10*time.Second, "the deleted thread", f2, func() bool { return tv2.s.threadErrored(host) })
	ls = paneLabels(f2)
	if !drewLabel(ls, "This message was deleted.") || drewLabel(ls, "drop us a line.") || drewLabel(ls, "Couldn’t load thread") {
		t.Errorf("thread_not_found drew %q", ls)
	}
}

// Replies still loading after the root is known: getThreadRowsAndKeys'
// "loading" row, "Loading replies…" in 96px.
func TestThreadLoadingRepliesRow(t *testing.T) {
	app, _, ts := shotsApp(t)
	host := coreHost{app: app, th: theme.New(false)}
	tv := NewThreadView(host, tShots, ts["c1"])
	s := tv.s
	s.snap = snap{msgs: []entry{{rev: 1, m: core.Message{TS: ts["c1"], Channel: tShots, User: "UCARA0001", Text: "x"}}}}
	s.build(host, time.Now())
	if n := len(s.items); n == 0 || s.items[n-1].kind != itLoading {
		t.Fatalf("items %+v: want the loading row last", s.items)
	}
	ops := new(op.Ops)
	gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(480, 400)), Now: time.Now()}
	var got []string
	labelHook = func(txt string, st textStyle) {
		if st.italic {
			got = append(got, txt)
		}
	}
	d := s.loadingRepliesRow(gtx, host, colorsFor(host.th), 480)
	labelHook = nil
	ok := len(got) > 0
	for _, l := range got {
		ok = ok && l == "Loading replies\u2026" // measured, then drawn
	}
	if d.Size.Y != 96 || !ok {
		t.Errorf("row %v, italic labels %q", d.Size, got)
	}
	// the "loading-end" row stands where the input goes: no reply box
	// until the end is reached (reachedEnd || prevReachedEnd)
	if !tv.HidesComposer() {
		t.Error("the reply box shows while the replies load")
	}
	// loaded, its slice from the root short of the thread's end
	// (thread_load.go): the "loading-end" row still, and no reply box
	s.snap.loaded = true
	s.snap.th.reachedStart = true
	s.build(host, time.Now())
	if n := len(s.items); n == 0 || s.items[n-1].kind != itLoading || s.items[0].kind == itLoading {
		t.Errorf("a slice short of the end: items %+v, want the loading row last and none first", s.items)
	}
	if !tv.HidesComposer() {
		t.Error("the reply box shows over a slice short of the thread's end")
	}
	// the whole thread: both ends reached
	s.snap.th.reachedEnd = true
	s.build(host, time.Now())
	for _, it := range s.items {
		if it.kind == itLoading {
			t.Error("a loaded thread keeps its loading row")
		}
	}
	if tv.HidesComposer() {
		t.Error("a loaded thread has no reply box")
	}
}

// Offline with nothing loaded (ThreadsFlexpane renderBody: isOffline &&
// isEmpty(timestamps)): LargeOfflineIndicator (nMFb) is the pane's only
// content, with no FlexpaneLoading and no reply box, announced once as it
// shows; back online, the pane loads as usual.
func TestThreadPaneOfflineLikeSlack(t *testing.T) {
	app, fs, ts := shotsApp(t)
	g := &repliesGate{hold: make(chan struct{})}
	fs.SetHook(g.hook)
	t.Cleanup(func() {
		g.mu.Lock()
		if g.hold != nil {
			close(g.hold)
			g.hold = nil
		}
		g.mu.Unlock()
	})
	var online atomic.Bool
	prev := clientOnline
	clientOnline = func(Host) bool { return online.Load() }
	t.Cleanup(func() { clientOnline = prev })
	host := coreHost{app: app, th: theme.New(false)}
	tv := NewThreadView(host, tShots, ts["b1"])
	f := frameFn(tv)
	ls := paneLabels(func() { f(); f() })
	if !drewLabel(ls, " No connection") || !drewLabel(ls, "Go online to get the latest messages.") || drewLabel(ls, "Loading thread…") {
		t.Errorf("offline: drew %q; want LargeOfflineIndicator alone", ls)
	}
	if !tv.HidesComposer() {
		t.Error("offline: the reply box shows")
	}
	want := []string{" No connectionGo online to get the latest messages."}
	if got := tv.Announced(); !reflect.DeepEqual(got, want) {
		t.Errorf("announced %q, want %q (once)", got, want)
	}
	// the headline and caption styles (client-boot-styles)
	var head, capt bool
	for _, l := range []struct {
		txt string
		ok  *bool
		st  textStyle
	}{{" No connection", &head, textStyle{size: 28, weight: theme.Black, lineH: 34}}, {"Go online to get the latest messages.", &capt, textStyle{size: 13, lineH: 18}}} {
		labelHook = func(txt string, st textStyle) {
			if txt == l.txt && st.size == l.st.size && st.weight == l.st.weight && st.lineH == l.st.lineH {
				*l.ok = true
			}
		}
		f()
	}
	labelHook = nil
	if !head || !capt {
		t.Errorf("headline 28px/34 Black %v, caption 13px/18 %v", head, capt)
	}

	// online again: FlexpaneLoading while the fetch is held
	online.Store(true)
	ls = paneLabels(f)
	if !drewLabel(ls, "Loading thread…") || drewLabel(ls, " No connection") {
		t.Errorf("online: drew %q, want FlexpaneLoading", ls)
	}
	if n := len(tv.Announced()); n != 1 {
		t.Errorf("announced %d times", n)
	}
	g.mu.Lock()
	close(g.hold)
	g.hold = nil
	g.mu.Unlock()
	until(t, 10*time.Second, "the replies", f, func() bool { return tv.s.snap.loaded && !tv.HidesComposer() })
	// loaded, offline again: the rows stay (the indicator needs no timestamps)
	online.Store(false)
	ls = paneLabels(f)
	if drewLabel(ls, " No connection") || tv.HidesComposer() {
		t.Errorf("offline with the thread loaded: drew %q, composer hidden %v", ls, tv.HidesComposer())
	}
}

// Mod+J (ThreadsFlexpane onKeyDown): firstUnreadTs's row to the top, or
// "No unread messages" for a thread the pane opened unfollowed.
func TestThreadJumpToUnreadLikeSlack(t *testing.T) {
	app, _ := auditEnv(t)
	tv, _, _ := auditPane(t, app, fakeslack.ThreadsAuditUnread, false, 300)
	want := fakeslack.ThreadsAuditReply(fakeslack.ThreadsAuditUnread, 3) // read to r2
	if got := tv.s.firstUnreadTs(); got != want {
		t.Fatalf("firstUnreadTs %q, want r3 %q", got, want)
	}
	if !tv.JumpToUnread() {
		t.Fatal("nothing to jump to")
	}
	idx := -1
	for i, it := range tv.s.items {
		if it.kind == itMsg && it.key == want {
			idx = i
		}
	}
	if p := tv.s.list.Position; p.First != idx || p.Offset != 0 || !p.BeforeEnd {
		t.Errorf("position %+v, want r3 (item %d) at the top", p, idx)
	}
	if len(tv.announced) != 0 {
		t.Errorf("announced %q", tv.announced)
	}

	// read to the end: originalLastRead itself
	tr, _, _ := auditPane(t, app, fakeslack.ThreadsAuditRead, false, 300)
	if tr.s.firstUnreadTs() != tr.s.thr.open || tr.s.thr.open == "" {
		t.Errorf("a read thread: firstUnreadTs %q, want its lastRead %q", tr.s.firstUnreadTs(), tr.s.thr.open)
	}

	tl, _, _ := auditPane(t, app, fakeslack.ThreadsAuditLong, false, 300)
	if tl.JumpToUnread() || !reflect.DeepEqual(tl.announced, []string{"No unread messages"}) {
		t.Errorf("an unfollowed thread: announced %q, want \"No unread messages\"", tl.announced)
	}
}

// TestThreadPaneAfterSlowConnect: a thread pane at its thread's end goes
// stale at a slow connect with the channel windows (core resets both in
// one go before it tells the lists of the connection; the hub's thread
// model mirrors it, staleThreadEnd): someone's reply the socket brings
// then waits past the stale end, as Slack's addTimestamps puts it in a
// slice of its own, until the pane's read joins it; the viewer's own
// send from the reply box is drawn at once and kept through every
// re-read of a slice that doesn't reach the end yet, as the channel
// list keeps the viewer's sends through its catch-up; the read that
// reaches the end ends that.
func TestThreadPaneAfterSlowConnect(t *testing.T) {
	const ch, root = "C1", "1700000000.000100"
	ts := func(i int) string { return fmt.Sprintf("%d.000100", 1700000000+i) }
	reply := func(i int, user string) core.Message {
		return core.Message{TS: ts(i), ThreadTS: root, Channel: ch, User: user, Text: "a synthetic reply"}
	}
	rootMsg := core.Message{TS: root, ThreadTS: root, Channel: ch, User: "U1", ReplyCount: 2}
	hb := &hub{chans: map[string]*model{}, thread: map[string]*model{}}
	m := hb.threadModel(ch, root)
	slice := func(end int, reachedEnd, prev bool, extra ...core.Message) core.ThreadSlice {
		msgs := []core.Message{rootMsg}
		for i := 1; i <= end; i++ {
			msgs = append(msgs, reply(i, "U2"))
		}
		return core.ThreadSlice{Root: &rootMsg, Msgs: append(msgs, extra...), Start: root, End: ts(end),
			ReachedStart: true, ReachedEnd: reachedEnd, PrevReachedEnd: prev, Held: true}
	}
	m.mu.Lock()
	m.setThreadSlice(slice(2, true, false), nil)
	m.loaded = true
	m.mu.Unlock()
	held := func(i int) bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.find(ts(i)) >= 0
	}

	hb.apply(core.Event{Type: "connection", Connected: true}) // slow: Fast false
	m.mu.Lock()
	reached, prev, gap := m.th.reachedEnd, m.th.prevReachedEnd, m.th.endGap
	m.mu.Unlock()
	if reached || !prev || !gap {
		t.Fatalf("after a slow connect: reachedEnd %v prevReachedEnd %v endGap %v; want the end stale", reached, prev, gap)
	}
	r3 := reply(3, "U3")
	hb.apply(core.Event{Type: "message", Channel: ch, Msg: &r3})
	if held(3) {
		t.Error("someone's reply past the stale end was drawn before the read joined it")
	}
	own := reply(4, "USELF")
	own.Pending = true
	hb.apply(core.Event{Type: "message", Channel: ch, Msg: &own})
	if !held(4) {
		t.Fatal("the viewer's pending reply wasn't drawn")
	}
	// the reload reads the store's slice, the send in a slice of its own
	m.mu.Lock()
	m.setThreadSlice(slice(2, false, true), map[string]bool{})
	m.mu.Unlock()
	if !held(4) {
		t.Error("the reload dropped the viewer's pending reply")
	}
	// a page short of the end: prevReachedEnd gone, the send still drawn
	m.mu.Lock()
	m.setThreadSlice(slice(3, false, false), map[string]bool{})
	m.mu.Unlock()
	if !held(4) || !held(3) {
		t.Errorf("a page short of the end: own reply %v, the page's reply %v; want both", held(4), held(3))
	}
	// the read that reaches the end: the store's slice holds the send
	confirmed := reply(4, "USELF")
	m.mu.Lock()
	m.setThreadSlice(slice(3, true, false, confirmed), nil)
	gap = m.th.endGap
	m.mu.Unlock()
	if !held(4) || gap {
		t.Errorf("at the end again: own reply %v, endGap %v", held(4), gap)
	}
	// a fast reconnect resets nothing
	hb.apply(core.Event{Type: "connection", Connected: true, Fast: true})
	m.mu.Lock()
	reached = m.th.reachedEnd
	m.mu.Unlock()
	if !reached {
		t.Error("a fast reconnect made the thread's end stale")
	}
}

// redirHost is a Host whose thread panes hand a reply-rooted thread on
// (ReplyRootRedirector), counting the hand-overs.
type redirHost struct {
	coreHost
	mu    sync.Mutex
	calls []string
}

func (h *redirHost) ReplyAsThreadRoot(ch, reply, root string) {
	h.mu.Lock()
	h.calls = append(h.calls, ch+" "+reply+" "+root)
	h.mu.Unlock()
}

func (h *redirHost) handOvers() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.calls...)
}

// TestReplyRootedPaneHandsOnEachOpen: a thread pane opened with a reply's
// ts hands the thread on to the reply's parent once each time it opens
// (Reopen: Slack mounts a new pane), not once for the life of its list:
// the list of a pane that opens with the reply's ts again, its messages
// cached, hands on again instead of drawing "Loading thread…" for good.
// Synthetic thread fixture on fakeslack.
func TestReplyRootedPaneHandsOnEachOpen(t *testing.T) {
	SetTaut(nil)
	sz := fakeslack.Small
	sz.ThreadHeader = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	app := core.New(slack.New(fs.Creds()), store.New(""))
	t.Cleanup(app.Shutdown)
	th := theme.New(false)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	h := &redirHost{coreHost: coreHost{app: app, th: th}}
	pub, root, reply := fakeslack.ThreadPublicID, fakeslack.ThreadRootTS, fakeslack.ThreadReplyTS(1)
	v := NewThreadView(h, pub, reply)
	frame := frameFn(v)
	until(t, 15*time.Second, "the pane handing the thread on", frame, func() bool { return len(h.handOvers()) == 1 })
	for range 5 {
		frame() // still drawing its loading state: one hand-over per open
	}
	if got := h.handOvers(); len(got) != 1 {
		t.Fatalf("hand-overs while the pane stayed open: %q, want one", got)
	}
	v.Reopen() // the pane opens with the reply's ts again
	until(t, 10*time.Second, "the pane handing the thread on after it opened again", frame, func() bool { return len(h.handOvers()) == 2 })
	if got, want := h.handOvers()[1], pub+" "+reply+" "+root; got != want {
		t.Errorf("the second hand-over %q, want %q", got, want)
	}
}

// TestJumpHighlightKeyframes: a jump's highlight is Slack's
// c-message_kit__background--highlight, `animation: 3s forwards` over
// keyframes 20% and 60% at #f2c74433 (CSS's default ease, no dark-mode
// override): it eases in over the first 0.6 s, holds until 1.8 s, eases
// out and is gone at 3 s. The curve at fixed times (highlightAlpha), and
// a jump's row drawn lit and then clear. Clack held it at full for 2 s
// and faded it until 4 s, and drew it at half strength in dark mode.
func TestJumpHighlightKeyframes(t *testing.T) {
	want := color.NRGBA{R: 0xf2, G: 0xc7, B: 0x44, A: 0x33}
	if lightColors.Highlight != want || darkColors.Highlight != want {
		t.Errorf("the highlight's colour: light %v, dark %v; want #f2c74433 in both", lightColors.Highlight, darkColors.Highlight)
	}
	for _, c := range []struct {
		el     time.Duration
		lo, hi float32
	}{
		{0, 0, 0},
		{300 * time.Millisecond, 0.01, 0.99}, // easing in
		{600 * time.Millisecond, 1, 1},       // the 20% keyframe
		{1200 * time.Millisecond, 1, 1},
		{1800 * time.Millisecond, 1, 1},       // the 60% keyframe
		{2400 * time.Millisecond, 0.01, 0.99}, // easing out
		{3 * time.Second, 0, 0},
		{3500 * time.Millisecond, 0, 0},
	} {
		if got := highlightAlpha(c.el); got < c.lo || got > c.hi {
			t.Errorf("%v in: %.3f, want %.2f…%.2f", c.el, got, c.lo, c.hi)
		}
	}
	app, _, ts := shotsApp(t)
	th := theme.New(false)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	v := NewChannelView(coreHost{app: app, th: th}, tShots)
	frame := frameFn(v)
	target := ts["b1"]
	drawn := func() float32 {
		for _, r := range v.Senders() {
			if r.TS == target {
				return r.Highlight
			}
		}
		return -1
	}
	until(t, 10*time.Second, "the conversation", frame, func() bool { return drawn() >= 0 })
	v.Highlight(target)
	until(t, 3*time.Second, "the jump's row lit", frame, func() bool { return drawn() > 0 })
	time.Sleep(highlightFor + 200*time.Millisecond)
	frame()
	if hl := drawn(); hl != 0 {
		t.Errorf("%.2f drawn after 3 s, want the highlight gone", hl)
	}
}

// api.threads.usePane() as Taut's ThreadJump calls it: jumpToReply loads a
// reply the pane doesn't hold (it answered false and nothing moved), puts
// it at the top even when it is on screen already, and topReply is the
// message at the top edge (it was the first loaded reply, so ±100 counted
// from the wrong place). Synthetic data only (the fake's huge thread).

func TestThreadPaneJumpToReply(t *testing.T) {
	app, fs := headerEnv(t)
	th := fs.AddHugeThread("pane-jump-fixture", 200000, 40)
	h := coreHost{app: app, th: theme.New(false)}
	tv := NewThreadView(h, th.Channel, th.Root)
	fh := newFindHarness(tv, h.th)
	fh.until(t, "the thread's first page", func() bool { return len(tv.s.snap.msgs) > 20 && !tv.s.snap.loading })
	reply := fs.HugeThreadReplyTS
	top := func() string {
		ts, _ := ThreadPane("topReply", th.Channel, th.Root, "").(string)
		return ts
	}
	jump := func(what, ts string) {
		t.Helper()
		if ok, _ := ThreadPane("jumpToReply", th.Channel, th.Root, ts).(bool); !ok {
			t.Fatalf("jumpToReply to %s answered false", what)
		}
		fh.until(t, what+" at the top of the pane", func() bool { return top() == ts && onScreen(tv, ts) })
	}
	jump("a reply far past the loaded ones", reply(150000))
	jump("a reply already on screen", reply(150003))
	if ok, _ := ThreadPane("jumpToReply", th.Channel, th.Root, th.Root).(bool); !ok {
		t.Fatal("jumpToReply to the root answered false")
	}
	fh.until(t, "the root on screen", func() bool { return onScreen(tv, th.Root) })
}

// TestThreadReplyBoxStaysAfterSlowConnect (threads-ship finding 7): a pane
// at its thread's end keeps its reply box through a slow connect until
// its read past the old end lands, also once a reply the socket brought
// makes the store's slice for the pane no longer the thread's last (its
// prevReachedEnd goes: Slack's reducer gives that reply a slice of its own
// past the stale end). The pane had reached the end (endGap), and Clack's
// box sits under the list, where the viewer may be typing: Slack's input
// is a row of the list, scrolled away with it. The code before hid the
// box at the next re-read of the store (the 30 s reload, a loadPre
// landing) and drew the "loading-end" row in its place, and what was
// typed then was dropped. Synthetic data only.
func TestThreadReplyBoxStaysAfterSlowConnect(t *testing.T) {
	app, _, ts := shotsApp(t)
	host := coreHost{app: app, th: theme.New(false)}
	root := ts["c1"]
	tv := NewThreadView(host, tShots, root)
	s, m := tv.s, tv.s.m
	// the pane's own first load lands before the test sets the model
	for dl := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		m.mu.Lock()
		done := m.loaded && !m.loading
		m.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(dl) {
			t.Fatal("the pane's first load never landed")
		}
	}
	sec, _ := strconv.ParseInt(strings.SplitN(root, ".", 2)[0], 10, 64)
	at := func(i int) string { return strconv.FormatInt(sec+int64(i), 10) + ".000100" }
	rootMsg := core.Message{TS: root, ThreadTS: root, Channel: tShots, User: "UCARA0001", Text: "x", ReplyCount: 3}
	reply := func(i int) core.Message {
		return core.Message{TS: at(i), ThreadTS: root, Channel: tShots, User: "UCARA0001", Text: "a synthetic reply"}
	}
	slice := func(reachedEnd bool) core.ThreadSlice {
		return core.ThreadSlice{Root: &rootMsg, Msgs: []core.Message{rootMsg, reply(1), reply(2)}, Start: root, End: at(2),
			ReachedStart: true, ReachedEnd: reachedEnd, Held: true}
	}
	view := func() {
		s.snap.rev = 0
		m.snapshot(&s.snap)
		s.build(host, time.Now())
	}
	loadingEnd := func() bool {
		for _, it := range s.items {
			if it.key == "loading-end" {
				return true
			}
		}
		return false
	}
	m.mu.Lock()
	m.setThreadSlice(slice(true), nil)
	m.loaded = true
	m.mu.Unlock()
	view()
	if tv.HidesComposer() || loadingEnd() {
		t.Fatal("no reply box at the thread's end")
	}

	s.hb.apply(core.Event{Type: "connection", Connected: true}) // slow: the end goes stale
	view()
	if tv.HidesComposer() || loadingEnd() {
		t.Fatal("the reply box went at the slow connect")
	}
	// a reply the socket brought sits past the stale end in a slice of its
	// own; the store's next slice for the pane has no prevReachedEnd
	m.mu.Lock()
	m.setThreadSlice(slice(false), map[string]bool{})
	m.mu.Unlock()
	view()
	if tv.HidesComposer() {
		t.Error("the reply box went at the store's re-read after a reply past the stale end: what's typed there is lost")
	}
	if loadingEnd() {
		t.Error("the loading-end row took the reply box's place before the pane's read past the old end landed")
	}
	// that read reaches the end: the box stays, and the gap is over
	m.mu.Lock()
	m.setThreadSlice(slice(true), nil)
	gap := m.th.endGap
	m.mu.Unlock()
	view()
	if tv.HidesComposer() || gap {
		t.Errorf("at the end again: the box hidden %v, endGap %v", tv.HidesComposer(), gap)
	}
	// a slice short of the end the pane never reached has no box, as before
	m.mu.Lock()
	m.th = threadState{gen: m.th.gen + 1}
	m.setThreadSlice(slice(false), nil)
	m.mu.Unlock()
	view()
	if !tv.HidesComposer() || !loadingEnd() {
		t.Error("a slice short of the thread's end, never at it, shows the reply box")
	}
}

// Find in thread over a thread too long to page through (threads-ship
// finding 8): a result the pane's slice doesn't hold loads the slice at
// it, as a jump to a reply does (two pages of 28 around it), and lands
// on screen, flashed. Slack's loadAndScrollToTs pages older from the
// slice's start until the result shows or the thread's start is reached
// (boot-shared l6n6 loadMoreForPendingScroll, checkPendingScrollToTs),
// and so did Clack: a result newer than the slice never landed, an old
// one in a long thread was thousands of pages away, and closing the bar
// left the paging going. Synthetic data only: the fake's huge thread
// makes every reply up on request (huge_thread.go).

// findHuge opens a 200,000-reply thread in its pane, with find_in_thread
// on, and its search answering needle with reply far and haystack with
// reply old.
func findHuge(t *testing.T, far, old int, at func(*ThreadView, func(int) string)) (*ThreadView, *fakeslack.Server, *findHarness, func(int) string) {
	t.Helper()
	app, fs := headerEnv(t)
	th := fs.AddHugeThread("find-in-thread-fixture", 200000, 40)
	fs.SetHugeThreadFind("needle", far)
	fs.SetHugeThreadFind("haystack", old)
	h := coreHost{app: app, th: theme.New(false)}
	tv := NewThreadView(h, th.Channel, th.Root)
	reply := fs.HugeThreadReplyTS
	if at != nil {
		at(tv, reply)
	}
	fh := newFindHarness(tv, h.th)
	fh.until(t, "the thread's first page", func() bool { return len(tv.s.snap.msgs) > 20 && !tv.s.snap.loading })
	app.SetExperimentGroup("find_in_thread", "on")
	fh.frame()
	if !tv.OpenFind() {
		t.Fatal("no find bar with find_in_thread on")
	}
	fh.frame()
	return tv, fs, fh, reply
}

// findFor types q in the bar and waits for its one result.
func (fh *findHarness) findFor(t *testing.T, q string) {
	t.Helper()
	fh.tv.SetFindQuery(q)
	fh.frame()
	fh.until(t, "the answer for "+q, func() bool {
		_, res, _, loading := fh.tv.FindState()
		return !loading && len(res) == 1
	})
}

func onScreen(tv *ThreadView, ts string) bool {
	for _, r := range tv.RowRects() {
		if r.TS == ts {
			return true
		}
	}
	return false
}

// TestFindInThreadNewerResultLands: the pane open at the root of the
// thread, its slice the root's page; the result is reply 150,009: it
// lands on screen and flashes, with the two reads around it.
func TestFindInThreadNewerResultLands(t *testing.T) {
	const far = 150009
	tv, fs, fh, reply := findHuge(t, far, 30, nil)
	before := len(fs.HugeThreadRequests())
	fh.findFor(t, "needle")
	fh.until(t, "the result on screen", func() bool { return onScreen(tv, reply(far)) })
	if n := len(fs.HugeThreadRequests()) - before; n > 3 {
		t.Errorf("the result took %d replies reads to land, want the two around it", n)
	}
	if tv.s.findFlash != reply(far) {
		t.Errorf("flashing %q, want the result %s", tv.s.findFlash, reply(far))
	}
}

// TestFindInThreadClosedStopsReading: the pane open at reply 150,000 (a
// jump); the result is reply 30, far older than the slice, and the bar
// closes as soon as it answers: the result's slice loads (the two reads
// around it), and nothing more is read for the find.
func TestFindInThreadClosedStopsReading(t *testing.T) {
	const old = 30
	tv, fs, fh, reply := findHuge(t, 150009, old, func(tv *ThreadView, reply func(int) string) { tv.JumpTo(reply(150000), false) })
	if onScreen(tv, reply(old)) {
		t.Fatal("the result is on screen before the find")
	}
	fh.findFor(t, "haystack")
	fh.press(key.NameEscape, 0)
	if tv.find.active {
		t.Fatal("Escape left the bar open")
	}
	settle := func(d time.Duration) {
		for dl := time.Now().Add(d); time.Now().Before(dl); time.Sleep(20 * time.Millisecond) {
			fh.frame()
		}
	}
	settle(time.Second)
	at := len(fs.HugeThreadRequests())
	settle(2 * time.Second)
	if n := len(fs.HugeThreadRequests()) - at; n > 0 {
		t.Errorf("%d replies reads after the bar closed: %v", n, fs.HugeThreadRequests()[at:])
	}
}

// threadsManuallyMarkedUnread in the thread pane (ThreadsFlexpane, eTbq):
// its checkUnreads marks a thread read only while the viewer hasn't
// marked it unread, and showing the thread (componentDidMount, a thread
// switch) lets the mark go, so the pane then marks it read.
func testThreadsAuditManualUnreadLikeSlack(t *testing.T) {
	app, fs := auditEnv(t)
	root := fakeslack.ThreadsAuditUnread
	ch := fakeslack.ThreadsAuditChannel
	tv, host, frame := auditPane(t, app, root, false, 700)
	newest := fakeslack.ThreadsAuditReply(root, 5)
	readMark := func() bool {
		for _, m := range fs.ThreadsAuditMarks() {
			if m.TS == newest {
				return true
			}
		}
		return false
	}
	if err := app.MarkThreadUnreadFrom(context.Background(), ch, root, fakeslack.ThreadsAuditReply(root, 3), core.MarkedInThreadsView); err != nil {
		t.Fatal(err)
	}
	host.attention.Store(true)
	for end := time.Now().Add(700 * time.Millisecond); time.Now().Before(end); {
		frame()
		time.Sleep(20 * time.Millisecond)
	}
	if readMark() {
		t.Fatalf("the pane marked the thread read while the viewer had it marked unread: %v", fs.ThreadsAuditMarks())
	}
	tv.Reopen()
	if o := app.ThreadMarkedUnread(ch, root); o != "" {
		t.Errorf("the pane showed the thread again and left it marked unread (%s)", o)
	}
	until(t, 10*time.Second, "the read mark once the pane showed the thread", frame, readMark)
}
