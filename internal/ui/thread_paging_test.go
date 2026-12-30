package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/views"
)

// The threads-ship review's blockers in the thread pane (wf_15e6e96d-4f5;
// /root/clack-ops/next-briefs/threads-ship-findings.md): a pane closed or
// hidden while it pages, reopened after a jump, refreshed by a poll with
// the socket away, and Mod+Z and Up reading the slice the reply box sits
// on. Each is red on e89cc02a. Synthetic data only.

// shipFake is a fake whose threads answer a page at a time, as live
// Slack does.
func shipFake(t *testing.T) *fakeslack.Server {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	fs.PagedReplies = true
	return fs
}

// readChannel is a channel the viewer is in with nothing unread.
func readChannel(t *testing.T, app *core.App, fs *fakeslack.Server) string {
	t.Helper()
	for _, id := range fs.ChannelIDs()[1:] {
		if c := app.Count(id); !c.Unread && c.Mentions == 0 {
			return id
		}
	}
	t.Fatal("no read channel in the fixture")
	return ""
}

// shipThread posts a synthetic thread of n replies in ch, unpushed: the
// root two hours old, a reply a second after it, by author(i) (the
// directory's people in turn when nil); reply(i) is reply i's ts.
func shipThread(fs *fakeslack.Server, ch string, n int, author func(int) string) (root string, reply func(int) string) {
	base := time.Now().Add(-2 * time.Hour).Unix()
	root = fmt.Sprintf("%d.000100", base)
	us := fs.UserIDs()
	if author == nil {
		author = func(i int) string { return us[1+i%3] }
	}
	fs.PostAtQuiet(ch, root, us[1], "synthetic: a thread for the threads-ship tests")
	reply = func(i int) string { return fmt.Sprintf("%d.000100", base+int64(i)) }
	for i := 1; i <= n; i++ {
		fs.ReplyAtQuiet(ch, root, reply(i), author(i), fmt.Sprintf("synthetic reply %d", i))
	}
	return root, reply
}

func paneHas(tv *messages.ThreadView, ts string) bool {
	if tv == nil {
		return false
	}
	for _, r := range tv.RowRects() {
		if r.TS == ts {
			return true
		}
	}
	return false
}

// paneMid is a point in the middle of the pane's list.
func paneMid(tv *messages.ThreadView) image.Point {
	r := tv.ListRect()
	return image.Pt((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2)
}

// newerPages counts a thread's loadPost reads ({oldest} past the root),
// from the fake's hook.
type newerPages struct {
	mu       sync.Mutex
	ch, root string
	n        atomic.Int32
}

func (p *newerPages) set(ch, root string) {
	p.mu.Lock()
	p.ch, p.root = ch, root
	p.mu.Unlock()
}

func (p *newerPages) see(method string, form url.Values) {
	p.mu.Lock()
	ch, root := p.ch, p.root
	p.mu.Unlock()
	if method == "conversations.replies" && ch != "" && form.Get("channel") == ch && form.Get("ts") == root &&
		form.Get("oldest") != "" && form.Get("oldest") != root && form.Get("latest") == "" {
		p.n.Add(1)
	}
}

// waitPoll waits for core's next poll (pollLoop, every 20 s with the
// socket off, as in these tests): its "poll" event.
func waitPoll(t *testing.T, app *core.App) {
	t.Helper()
	evs, stop := app.Subscribe()
	defer stop()
	dl := time.After(45 * time.Second)
	for {
		select {
		case ev := <-evs:
			if ev.Type == "poll" {
				return
			}
		case <-dl:
			t.Fatal("no poll within 45 s")
		}
	}
}

// TestThreadPaneClosedWhilePageLoads (finding 3): a thread in a public
// channel the viewer isn't in (Karim's huge thread is one) whose pane
// closes while its next page is out: closing lets the thread's history go
// (truncateThreadHistory's removeAllTimestamps), and the page lands after
// that. Reopened from the reply bar at once, the pane draws the thread
// again, root and replies, as a pane mounted afresh. The code before kept
// the model "loaded" through the close, and the late page made its
// messages the empty slice at the pane's start in a history holding only
// that page: a blank pane for the next 30 s, and a reply sent there not
// drawn.
func TestThreadPaneClosedWhilePageLoads(t *testing.T) {
	fs := shipFake(t)
	th := fs.AddHugeThread("closed-while-paging", 100000, 40)
	ch, root := th.Channel, th.Root
	reply := fs.HugeThreadReplyTS
	// the first loadPost waits in the fake until released
	release := make(chan struct{})
	var held atomic.Bool
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		if method == "conversations.replies" && form.Get("channel") == ch && form.Get("oldest") != "" && form.Get("oldest") != root &&
			held.CompareAndSwap(false, true) {
			<-release
		}
		return nil, false
	})
	t.Cleanup(func() { free(); fs.SetHook(nil) })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	app := e.a.data.core
	e.a.OpenThread(ch, root)
	e.until("the root's page", 20*time.Second, func() bool { return paneHas(e.threadView(ch, root), reply(1)) })
	tv := e.threadView(ch, root)
	pt := paneMid(tv)
	for i := 0; !held.Load(); i++ {
		if i > 1500 {
			t.Fatal("no newer page asked for after 1500 wheel steps")
		}
		e.scroll(pt, 80)
		e.frame()
		time.Sleep(2 * time.Millisecond)
	}
	e.until("the channel known", 10*time.Second, func() bool {
		c, ok := app.Conv(ch)
		return ok && c.Kind == "channel" && !c.Member
	})
	e.a.CloseSecondary()
	e.frame()
	e.frame()
	free() // the page lands after the close
	e.settle(500 * time.Millisecond)
	e.a.OpenThread(ch, root) // the reply bar, within 30 s
	e.until("the reopened pane's root and first reply", 15*time.Second, func() bool {
		tv := e.threadView(ch, root)
		return paneHas(tv, root) && paneHas(tv, reply(1))
	})
}

// TestThreadPaneHiddenAndShownKeepsPaging (the review's "pane unmount
// clears th.start but leaves the model loaded"): a 200-reply thread in a
// channel the viewer is in, read down a few pages, its pane hidden and
// shown again (Mod+. twice: the pane unmounts), then scrolled on: the
// next page lands in the slice the pane draws, which stays drawn. The
// code before cleared the model's start at the unmount and kept the model
// loaded; the next page landed as the slice at no start, which is empty
// short of the thread's end, and the pane went blank for 30 s.
func TestThreadPaneHiddenAndShownKeepsPaging(t *testing.T) {
	fs := shipFake(t)
	pages := &newerPages{}
	fs.SetHook(func(method string, form url.Values) (any, bool) { pages.see(method, form); return nil, false })
	t.Cleanup(func() { fs.SetHook(nil) })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	ch := readChannel(t, e.a.data.core, fs)
	root, reply := shipThread(fs, ch, 200, nil)
	pages.set(ch, root)
	e.a.OpenThread(ch, root)
	e.until("the root's page", 20*time.Second, func() bool { return paneHas(e.threadView(ch, root), reply(1)) })
	scrollPages := func(n int32) {
		t.Helper()
		want := pages.n.Load() + n
		pt := paneMid(e.threadView(ch, root))
		for i := 0; pages.n.Load() < want; i++ {
			if i > 1500 {
				t.Fatalf("%d of %d newer pages after 1500 wheel steps", pages.n.Load(), want)
			}
			e.scroll(pt, 80)
			e.frame()
			time.Sleep(2 * time.Millisecond)
		}
		e.settle(500 * time.Millisecond)
	}
	scrollPages(2)
	e.a.toggleSecondary() // Mod+.: hidden
	e.frame()
	e.frame()
	e.a.toggleSecondary() // and shown
	e.frame()
	e.until("the shown pane's rows", 10*time.Second, func() bool { return len(e.threadView(ch, root).RowRects()) > 0 })
	scrollPages(1)
	if rows := e.threadView(ch, root).RowRects(); len(rows) == 0 {
		t.Fatal("the pane went blank at the page after it was hidden and shown")
	}
}

// TestThreadReopenAfterJumpStartsAtItsStart (finding 4): a pane that
// jumped into the middle of a long thread the viewer doesn't follow (a
// Later item, Activity), closed, and reopened from the reply bar once its
// model is stale (a poll), opens as a pane mounted afresh does: at
// getThreadStartPosition's message, the root, its saved scrollmark being
// a message the slice it draws now doesn't hold. The code before kept the
// list's row index from the jump's slice and laid the root's page out at
// it: near the bottom of that page, paging on, neither the root nor the
// place left.
func TestThreadReopenAfterJumpStartsAtItsStart(t *testing.T) {
	fs := shipFake(t)
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	app := e.a.data.core
	ch := readChannel(t, app, fs)
	root, reply := shipThread(fs, ch, 200, nil)
	e.a.jumpToMessage(ch, reply(100), root, false)
	e.until("the jump's reply in the pane", 20*time.Second, func() bool { return paneHas(e.threadView(ch, root), reply(100)) })
	e.settle(300 * time.Millisecond)
	e.a.CloseSecondary()
	e.frame()
	e.frame()
	waitPoll(t, app) // every model stale, as 30 s would make it
	e.a.OpenThread(ch, root)
	e.until("the reopened pane's rows", 20*time.Second, func() bool { return len(e.threadView(ch, root).RowRects()) > 0 })
	e.settle(500 * time.Millisecond)
	tv := e.threadView(ch, root)
	rows := tv.RowRects()
	if len(rows) == 0 || rows[0].TS != root || rows[0].R.Min.Y > tv.ListRect().Min.Y+40 {
		first := "none"
		if len(rows) > 0 {
			first = rows[0].TS
		}
		t.Errorf("the reopened pane's top row is %s, want the root %s at the top (reply 100 is %s)", first, root, reply(100))
	}
}

// TestThreadPaneRefreshesAtPoll (finding 2, the pane's side): with the
// socket off, the pane tells core which replies it shows, and the next
// poll reads them again: an edit, a deletion and a reaction made
// meanwhile show in the pane. The code before read nothing of a thread
// whose history hadn't reached its end.
func TestThreadPaneRefreshesAtPoll(t *testing.T) {
	fs := shipFake(t)
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	app := e.a.data.core
	ch := readChannel(t, app, fs)
	root, reply := shipThread(fs, ch, 60, nil)
	e.a.OpenThread(ch, root)
	e.until("the replies on screen", 20*time.Second, func() bool { return paneHas(e.threadView(ch, root), reply(5)) })
	e.settle(300 * time.Millisecond)
	us := fs.UserIDs()
	const edited = "synthetic reply 3, edited while the socket was away"
	if !fs.EditReplyQuiet(ch, root, reply(3), edited) || !fs.DeleteReplyQuiet(ch, root, reply(5)) ||
		!fs.ReactReplyQuiet(ch, root, reply(4), "eyes", us[2]) {
		t.Fatal("the fake didn't take the changes")
	}
	e.until("the edit and the deletion in the pane", 45*time.Second, func() bool {
		tv := e.threadView(ch, root)
		txt, _, ok := tv.RowText(reply(3))
		return ok && strings.Contains(txt, "edited while the socket was away") && !paneHas(tv, reply(5))
	})
	if m, ok := app.S.Find(ch, reply(4)); !ok || len(m.Reactions) == 0 {
		t.Error("reply 4 has no reaction after the poll")
	}
}

// TestUndoAndEditLastReadTheNewestSlice (findings 6 and 9): Mod+Z and Up
// in a thread's empty reply box find the viewer's last message in the
// thread's newest slice, as Slack's undo send and edit-last selectors
// read dTxY tp(threadKey, null) (boot-shared P5Eq Rw, qszY W4): a long
// thread the viewer doesn't follow, opened near its end, the viewer's
// reply sent there. Replies, which both read before, is the slice at the
// thread's default start (the root's page, where the viewer's reply 5 is),
// so Mod+Z offered, or with no confirmation deleted, reply 5.
func TestUndoAndEditLastReadTheNewestSlice(t *testing.T) {
	fs := shipFake(t)
	app := core.New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(app.Shutdown)
	ctx := context.Background()
	if err := app.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	ch := readChannel(t, app, fs)
	self := app.S.SelfID()
	us := fs.UserIDs()
	root, reply := shipThread(fs, ch, 100, func(i int) string {
		if i == 5 {
			return self
		}
		return us[1+i%3]
	})
	if _, err := app.ThreadAt(ctx, ch, root, reply(95)); err != nil { // opened at a reply near the end
		t.Fatal(err)
	}
	sent, err := app.Send(ctx, core.SendOpts{Channel: ch, ThreadTS: root, Text: "synthetic: mine, just sent"})
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := lastOwnMessage(ctx, app, ch, root, self); !ok || m.TS != sent.TS {
		t.Errorf("Mod+Z found %q (%v), want the reply just sent %s (reply 5, the viewer's too, is %s)", m.TS, ok, sent.TS, reply(5))
	}
	if m, ok := lastEditable(ctx, app, ch, root, self); !ok || m.TS != sent.TS {
		t.Errorf("Up found %q (%v), want the reply just sent %s (reply 5, the viewer's too, is %s)", m.TS, ok, sent.TS, reply(5))
	}
}

// The threads-ship tests' calls into what the fix added
// (threads_ship_test.go calls only these, so an evidence run on the code
// before can swap them).

// lastEditable is the message Up in an empty composer edits when the list
// has no row editor of its own (editLast's lookup).
func lastEditable(ctx context.Context, svc *core.App, ch, threadTS, self string) (core.Message, bool) {
	m, found, ok := lastOwnEditable(ctx, svc, ch, threadTS, self)
	return m, found && ok
}

// A jump's window is a slice of its own, as Slack's channelHistory slices
// are (client-boot 1qrw addTimestamps, invH insert, B0mF
// getTimestampsByChannelId; boot-shared K+Na MessagePane; build
// 2c0d02ca130f):
//
//   - the window is the list's own: a jump in the split view leaves the
//     main view of the same conversation at its newest messages;
//   - paging inside the window stays inside it: the conversation's newest
//     messages (core's timeline) never take a page of it, so "Latest
//     messages" draws them with no gap;
//   - the window's messages take live changes (a reaction on one), and a
//     new message joins the newest messages, drawn once the list is back
//     at them;
//   - entering the conversation again is Slack's determineTimestamps:
//     where it was left (the scrollmark, the window too) with nothing
//     new, its newest messages once it has unreads;
//   - a jump into a conversation not loaded yet loads only the window
//     (two calls), never the newest page first;
//   - after a reply-rooted pane hands on, the conversation highlights the
//     thread's root even when the window around the reply came first.
//
// Synthetic fakeslack history; nothing talks to Slack.

// longEnv is a workspace whose channels C0FAKE00001…3 hold 3,000 messages
// each, with the thread header fixtures; its read channels are read to
// their newest message (ReadCursors), so they open at it.
func longEnv(t *testing.T) *perfEnv {
	t.Helper()
	sz := fakeslack.Small
	sz.ThreadHeader, sz.ReadCursors = true, true
	sz.LongChannels, sz.LongHistory = 3, 3000
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	return e
}

// longRead is a long channel that starts read (fakeslack makes every
// tenth channel from the second unread, and core prefetches those).
const longRead = "C0FAKE00002"

// plainAt is the first message from the i-th newest back in ch that isn't
// a thread's parent.
func plainAt(t *testing.T, fs *fakeslack.Server, ch string, i int) string {
	t.Helper()
	for k := i; k < i+100; k++ {
		if m, ok := fs.HistoryAt(ch, k); ok && m.ThreadTS == "" {
			return m.TS
		}
	}
	t.Fatalf("no plain message %d back in %s", i, ch)
	return ""
}

func drewRow(rows []messages.SenderView, ts string) bool {
	for _, r := range rows {
		if r.TS == ts {
			return true
		}
	}
	return false
}

// openAtOld opens ch's newest messages, then the message far back:
// the window around it, the message drawn highlighted.
func (e *perfEnv) openAtOld(t *testing.T, ch, target string) {
	t.Helper()
	newest, _ := e.fs.HistoryAt(ch, 0)
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.a.Navigate("c/" + ch + "/m/" + target)
	e.waitDrawn(t, "the old message, highlighted", 30*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return lit(rows, target) })
}

// latestMessages clicks the conversation's "Latest messages" pill.
func (e *perfEnv) latestMessages(t *testing.T, ch string, at time.Duration) {
	t.Helper()
	var r image.Rectangle
	e.until("Latest messages", 10*time.Second, func() bool {
		if cv := e.channelView(ch); cv != nil {
			r = cv.LatestMessagesRect()
		}
		return !r.Empty()
	})
	e.clickAt(rectMid(r), at)
}

// TestJumpWindowIsTheListsOwn: the split view opened at a message far back
// shows the window around it, and the main view of the same conversation
// keeps its newest messages (Slack's panes each read their own startTs's
// slice). Clack swapped the conversation's one model for the window, so
// the main view jumped too.
func TestJumpWindowIsTheListsOwn(t *testing.T) {
	e := longEnv(t)
	ch := longRead
	newest, _ := e.fs.HistoryAt(ch, 0)
	target := plainAt(t, e.fs, ch, 2500)
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.a.OpenSplit("c/" + ch + "/m/" + target)
	e.waitDrawn(t, "the split view at the old message", 30*time.Second, paneSplit, ch, "", func(rows []messages.SenderView) bool {
		return lit(rows, target)
	})
	e.settle(300 * time.Millisecond)
	if rows := e.paneRows("", ch, ""); !drewRow(rows, newest.TS) || drewRow(rows, target) {
		t.Errorf("the main view moved with the split view's jump: it drew %s; want its newest message %s, not %s", drawnState(rows), newest.TS, target)
	}
}

// TestJumpWindowPagesWithinItself: scrolling up inside the window loads
// the page before it (requestOlder: latest its start, inclusive, 28) into
// the window only; core's newest messages are as they were, and "Latest
// messages" draws them with nothing of the window beside them. Clack
// prepended the window's older page to the conversation's newest
// messages, leaving 2,400 messages missing between them with no gap.
func TestJumpWindowPagesWithinItself(t *testing.T) {
	e := longEnv(t)
	ch := longRead
	newest, _ := e.fs.HistoryAt(ch, 0)
	target := plainAt(t, e.fs, ch, 2500)
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	tl := e.a.Core().S.Timeline(ch)
	if tl == nil || len(tl.Msgs) == 0 {
		t.Fatalf("no newest messages in core for %s", ch)
	}
	start, n := tl.Msgs[0].TS, len(tl.Msgs)
	e.a.Navigate("c/" + ch + "/m/" + target)
	e.waitDrawn(t, "the old message, highlighted", 30*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return lit(rows, target) })
	calls := e.recordCalls("conversations.history")
	older := func() int {
		k := 0
		for _, c := range calls.of("conversations.history", ch, "latest") {
			if c != "latest=" {
				k++
			}
		}
		return k
	}
	deadline := time.Now().Add(30 * time.Second)
	for older() == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("scrolling up the window asked for no older page: %q", calls.of("conversations.history", ch, "latest", "oldest", "limit"))
		}
		e.scroll(e.listPoint(), -3000)
		e.frame()
		time.Sleep(20 * time.Millisecond)
	}
	e.settle(800 * time.Millisecond)
	if tl := e.a.Core().S.Timeline(ch); tl == nil || len(tl.Msgs) != n || tl.Msgs[0].TS != start {
		got := "none"
		if tl != nil && len(tl.Msgs) > 0 {
			got = fmt.Sprintf("%d messages from %s", len(tl.Msgs), tl.Msgs[0].TS)
		}
		t.Errorf("core's newest messages after paging the window: %s; want them as they were, %d from %s", got, n, start)
	}
	e.latestMessages(t, ch, 2*time.Second)
	e.waitDrawn(t, "the newest messages again", 15*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.settle(300 * time.Millisecond)
	for _, r := range e.paneRows("", ch, "") {
		if slackTSBefore(r.TS, start) {
			t.Errorf("the newest messages drew %s, from before their first message %s: a page of the window joined them", r.TS, start)
			break
		}
	}
}

// slackTSBefore compares Slack timestamps.
func slackTSBefore(a, b string) bool {
	x, _ := strconv.ParseFloat(a, 64)
	y, _ := strconv.ParseFloat(b, 64)
	return x < y
}

// TestJumpWindowTakesLiveChanges: a message in the window takes another
// member's reaction (core holds the window's messages, so the event finds
// it), and a new message joins the newest messages: not the window, and
// drawn once "Latest messages" goes back to them. Clack kept the window
// outside core's store, so the reaction never showed.
func TestJumpWindowTakesLiveChanges(t *testing.T) {
	e := longEnv(t)
	ch := longRead
	target := plainAt(t, e.fs, ch, 2500)
	e.openAtOld(t, ch, target)
	who := e.fs.UserIDs()[3]
	raw, _ := json.Marshal(map[string]any{"type": "reaction_added", "user": who, "reaction": "tada",
		"item": map[string]any{"type": "message", "channel": ch, "ts": target}, "event_ts": fmt.Sprintf("%d.000200", time.Now().Unix())})
	e.a.Core().Inject(slack.Event{Type: "reaction_added", Raw: raw})
	e.until("the reaction on the old message", 10*time.Second, func() bool {
		cv := e.channelView(ch)
		if cv == nil {
			return false
		}
		for _, r := range cv.ReactionRects() {
			if r.TS == target && r.Name == "tada" {
				return true
			}
		}
		return false
	})
	ts := fmt.Sprintf("%d.000300", time.Now().Unix())
	raw, _ = json.Marshal(map[string]any{"type": "message", "channel": ch, "user": who, "text": "synthetic live message", "ts": ts})
	e.a.Core().Inject(slack.Event{Type: "message", Channel: json.RawMessage(strconv.Quote(ch)), Raw: raw})
	e.settle(500 * time.Millisecond)
	if rows := e.paneRows("", ch, ""); drewRow(rows, ts) {
		t.Errorf("the new message joined the window: %s", drawnState(rows))
	}
	e.latestMessages(t, ch, 2*time.Second)
	e.waitDrawn(t, "the new message among the newest", 15*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, ts) })
}

// TestEnteringConversationAfterJump is Slack's determineTimestamps for a
// navigation with no message to start at: with nothing new the
// conversation opens where it was left (MessagePane's startTs falls back
// to the channel's scrollmark), the window too; once it has unreads the
// scrollmark goes and its newest messages show, the new one in them.
// Clack kept the window either way, the new message never drawn.
func TestEnteringConversationAfterJump(t *testing.T) {
	e := longEnv(t)
	ch, other := longRead, fakeslack.ThreadPrivateID
	target := plainAt(t, e.fs, ch, 2500)
	e.openAtOld(t, ch, target)
	e.openChannel(other)
	e.settle(300 * time.Millisecond)
	e.openChannel(ch)
	e.settle(500 * time.Millisecond)
	if cv := e.channelView(ch); cv == nil || !cv.InWindow() || !drewRow(e.paneRows("", ch, ""), target) {
		t.Errorf("entered with nothing new: drew %s; want where it was left, the window at %s", drawnState(e.paneRows("", ch, "")), target)
	}
	e.openChannel(other)
	e.settle(300 * time.Millisecond)
	ts := fmt.Sprintf("%d.000400", time.Now().Unix())
	raw, _ := json.Marshal(map[string]any{"type": "message", "channel": ch, "user": e.fs.UserIDs()[3], "text": "synthetic new message", "ts": ts})
	e.a.Core().Inject(slack.Event{Type: "message", Channel: json.RawMessage(strconv.Quote(ch)), Raw: raw})
	e.until("the conversation unread", 10*time.Second, func() bool { return e.a.Core().Count(ch).Unread })
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages, the new one in them", 15*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, ts) })
	if cv := e.channelView(ch); cv != nil && cv.InWindow() {
		t.Errorf("entered with unreads: still the window")
	}
}

// TestColdJumpLoadsOnlyTheWindow: a jump to a message far back in a
// conversation this session never loaded is Slack's pane mounted at
// startTs: requestAround, two conversations.history calls, and the newest
// page is neither fetched nor drawn first. Clack fetched and drew the
// newest page, then sent the two calls: three requests, and a flash of
// the wrong page.
func TestColdJumpLoadsOnlyTheWindow(t *testing.T) {
	e := longEnv(t)
	e.coldJump(t, nil)
}

// TestColdJumpRefreshedBeforeFirstFrame: core's names landing between the
// navigation and the list's first frame (refreshVisible) don't load the
// newest page for the jump's list: it still loads only the window. The
// refresh loaded the newest page, then the window: three calls, and the
// newest page drawn first.
func TestColdJumpRefreshedBeforeFirstFrame(t *testing.T) {
	e := longEnv(t)
	e.coldJump(t, e.a.refreshVisible)
}

// coldJump is TestColdJumpLoadsOnlyTheWindow's jump and checks, with
// between run after the navigation, before the first frame.
func (e *perfEnv) coldJump(t *testing.T, between func()) {
	t.Helper()
	ch := "C0FAKE00003" // read: not prefetched
	if e.a.Core().S.Timeline(ch) != nil {
		t.Fatalf("%s's history is loaded already", ch)
	}
	newest, _ := e.fs.HistoryAt(ch, 0)
	target := plainAt(t, e.fs, ch, 500)
	calls := e.recordCalls("conversations.history")
	e.a.Navigate("c/" + ch + "/m/" + target)
	if between != nil {
		between()
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		rows := e.paneRows("", ch, "")
		if drewRow(rows, newest.TS) {
			t.Fatalf("the newest page was drawn first: %s", drawnState(rows))
		}
		if lit(rows, target) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the old message never drew highlighted: %s", drawnState(rows))
		}
		e.frame()
		time.Sleep(time.Millisecond)
	}
	got := calls.of("conversations.history", ch, "latest", "oldest", "inclusive", "limit")
	slices.Sort(got)
	want := []string{
		"latest= oldest=" + target + " inclusive=true limit=28",
		"latest=" + target + " oldest= inclusive=true limit=28",
	}
	if !slices.Equal(got, want) {
		t.Errorf("conversations.history for the jump: %q\nwant only the window around the message: %q", got, want)
	}
}

// TestHandOverHighlightsRootAfterWindow: a slack://…thread_ts=<reply>
// link for a reply far back has the conversation load the window around
// the reply's time first (highlightRoot with the reply's ts, a message the
// channel never holds, so that jump gives up); once the pane learns the
// reply's thread (conversations.replies, answered after the window) and
// hands on, the conversation highlights the thread's root. Clack lost the
// root highlight when the window landed first.
func TestHandOverHighlightsRootAfterWindow(t *testing.T) {
	e := longEnv(t)
	ch := longRead
	root := plainAt(t, e.fs, ch, 2500)
	sec, _, _ := strings.Cut(root, ".")
	n, _ := strconv.ParseInt(sec, 10, 64)
	reply := strconv.FormatInt(n+1, 10) + ".000700" // in the thread only, never the channel's history
	who := e.fs.UserIDs()[2]
	newest, _ := e.fs.HistoryAt(ch, 0)
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "conversations.replies" || f.Get("channel") != ch || f.Get("ts") != reply && f.Get("ts") != root {
			return nil, false
		}
		time.Sleep(1500 * time.Millisecond) // after the window's two calls
		return map[string]any{"ok": true, "has_more": false, "messages": []any{
			map[string]any{"type": "message", "ts": root, "thread_ts": root, "user": who, "text": "synthetic old root", "reply_count": 1,
				"latest_reply": reply, "reply_users": []string{who}},
			map[string]any{"type": "message", "ts": reply, "thread_ts": root, "user": who, "text": "synthetic old reply"}}}, true
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
	e.a.OpenURL("slack://channel?team=" + fakeslack.TeamID + "&id=" + ch + "&thread_ts=" + reply)
	e.waitDrawn(t, "the reply's thread, at it", 20*time.Second, "", ch, root, func(rows []messages.SenderView) bool {
		return len(rows) == 2 && rows[0].TS == root && lit(rows, reply)
	})
	e.waitDrawn(t, "the root highlighted in the conversation", 15*time.Second, "", ch, "", func(rows []messages.SenderView) bool {
		return lit(rows, root)
	})
}

// TestJumpWindowKeepsReactionsAfterOtherJumps: a window a list shows
// stays core's while the list shows it, however many jumps elsewhere come
// after (Slack's slices stay until their own channel's
// truncateChannelHistory): a reaction on its message still shows. Core
// kept the 8 windows loaded last across every conversation, so nine old
// search results opened elsewhere dropped the shown window, and the
// socket's reactions (the viewer's own too) found no message to change.
func TestJumpWindowKeepsReactionsAfterOtherJumps(t *testing.T) {
	e := longEnv(t)
	ch := longRead
	target := plainAt(t, e.fs, ch, 2500)
	e.openAtOld(t, ch, target)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for _, other := range []string{"C0FAKE00001", "C0FAKE00003"} {
		for _, back := range []int{400, 800, 1200, 1600, 2000} { // windows far apart: one each
			if _, err := e.a.Core().HistoryAround(ctx, other, plainAt(t, e.fs, other, back)); err != nil {
				t.Fatalf("a window in %s: %v", other, err)
			}
		}
	}
	e.settle(200 * time.Millisecond)
	who := e.fs.UserIDs()[3]
	raw, _ := json.Marshal(map[string]any{"type": "reaction_added", "user": who, "reaction": "tada",
		"item": map[string]any{"type": "message", "channel": ch, "ts": target}, "event_ts": fmt.Sprintf("%d.000500", time.Now().Unix())})
	e.a.Core().Inject(slack.Event{Type: "reaction_added", Raw: raw})
	e.until("the reaction on the window's message after ten jumps elsewhere", 10*time.Second, func() bool {
		cv := e.channelView(ch)
		if cv == nil {
			return false
		}
		for _, r := range cv.ReactionRects() {
			if r.TS == target && r.Name == "tada" {
				return true
			}
		}
		return false
	})
}

// TestWindowNewerFailureDoesNotBlockOlder: a window's requestNewer that
// keeps failing backs off on its own (Slack's requestHistory limits each
// request: {oldest} and {latest} apart), and never holds up scrolling up
// in the window. Clack counted a newer failure as an older one, so each
// failed page at the window's end pushed the older page's retry out
// again, and asked for the newer page every second.
func TestWindowNewerFailureDoesNotBlockOlder(t *testing.T) {
	e := longEnv(t)
	ch := longRead
	target := plainAt(t, e.fs, ch, 2500)
	e.openAtOld(t, ch, target)
	var failed atomic.Int32 // the newer pages failed (recordCalls replaced the hook once: none)
	calls := e.recordCallsThen(func(method string, f url.Values) (any, bool) {
		if method == "conversations.history" && f.Get("channel") == ch && f.Get("oldest") != "" && f.Get("latest") == "" {
			failed.Add(1)
			return map[string]any{"ok": false, "error": "synthetic_failure"}, true // every newer page fails
		}
		return nil, false
	}, "conversations.history")
	newer := func() int { // newer pages asked so far
		k := 0
		for _, c := range calls.of("conversations.history", ch, "oldest", "latest") {
			if c != "oldest= latest=" && strings.HasSuffix(c, " latest=") {
				k++
			}
		}
		return k
	}
	older := func() int {
		k := 0
		for _, c := range calls.of("conversations.history", ch, "latest") {
			if c != "latest=" {
				k++
			}
		}
		return k
	}
	// to the window's end: its newer page fails, again and again
	for dl := time.Now().Add(15 * time.Second); newer() < 1; {
		if time.Now().After(dl) {
			t.Fatalf("no newer page asked at the window's end: %q", calls.of("conversations.history", ch, "latest", "oldest"))
		}
		e.scroll(e.listPoint(), 3000)
		e.frame()
		time.Sleep(20 * time.Millisecond)
	}
	e.settle(6 * time.Second) // the window's end in view all along
	if failed.Load() == 0 {
		t.Fatal("no newer page failed: the hook didn't run")
	}
	if n := newer(); n > 4 {
		t.Errorf("%d newer pages asked in about 6 s with each one failing; want the retries to back off", n)
	}
	before := older()
	for dl := time.Now().Add(4 * time.Second); older() == before; {
		if time.Now().After(dl) {
			t.Fatalf("after the failed newer pages, scrolling up asked for no older page in 4 s")
		}
		e.scroll(e.listPoint(), -3000)
		e.frame()
		time.Sleep(20 * time.Millisecond)
	}
}

// The Threads page loads afresh when its sidebar row is clicked while it
// shows and when it comes back on screen (views.Threads' Reselect and
// PageLeft, from sbLinkClicked and afterRoute). Slack's row dispatches
// incrementAllThreadsRefreshCounter on a click while selected
// (AllThreadsRowElement), which ThreadsView answers with reloadThreads, and
// the view mounts again on the way back (componentDidMount's loadThreads).
// The page is cached across visits here, so nothing reloaded it.

func TestThreadsPageReloadsLikeSlack(t *testing.T) {
	sz := fakeslack.Small
	sz.Views = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	getViews := func() int64 { return fs.CallCount("subscriptions.thread.getView") }
	// a click while the view's load is out does nothing (Slack's
	// this.loading), so each step waits for the view to settle
	settled := func() bool {
		v, ok := e.a.views[Route("threads")].(*views.Threads)
		return ok && v.Settled()
	}
	e.a.Navigate("threads")
	e.until("the Threads page's load", 15*time.Second, func() bool { return getViews() > 0 && settled() })
	n := getViews()
	for _, step := range []struct {
		what  string
		route string
		want  int64
	}{
		{"its row clicked again", "threads", n + 1},
		{"another page", "huddles", n + 1},
		{"back on it", "threads", n + 2},
	} {
		e.a.sbLinkClicked(step.route)
		e.until(step.what, 15*time.Second, func() bool { return getViews() >= step.want && settled() })
		e.settle(300 * time.Millisecond)
		if got := getViews(); got != step.want {
			t.Errorf("%s: %d getView calls, want %d", step.what, got, step.want)
		}
	}
}

// Karim, 2026-11-20: "https://hackclub.slack.com/archives/C06QV2T1P4G/p1710818631730789
// make this thread load really fucking fast make no mistakes". That
// thread has 1,078,423 replies from 233 people. Clack read every one of
// them (conversations.replies, 200 a page, about 5,400 requests) before
// the pane drew a reply; Slack's thread pane reads one page of 28, or two
// around a reply, and pages as it scrolls (core thread_pages.go, messages
// thread_load.go). The fake serves a thread of the same size, every reply
// made up on request (fakeslack huge_thread.go: nothing of the real
// thread is read or kept), in a public channel the viewer isn't in, and
// the pane opens on it the three ways Karim reaches it:
//
//   - through its permalink (the channel at the root, then the root's
//     reply bar);
//   - from the channel (the reply bar);
//   - from Activity, at a reply in the middle that mentions the viewer.
//
// Each open must draw its first replies within a few seconds, with
// Slack's requests and page size: one {oldest: root, inclusive, limit 28}
// from the root, two {latest: reply} and {oldest: reply} around a reply.
// Scrolled, the pane pages with {oldest: the slice's end} (down) and
// {latest: its start} (up), one page at a time, the rows on screen not
// moving as a page lands above them; it never sits at a slice's end that
// stops short of the thread's, and shows no reply box there. Memory stays
// with the pages read (the store holds the root and those replies, and
// lets the thread go when the pane closes: truncateThreadHistory in a
// channel the viewer isn't in), and frames stay short while scrolling up
// through older pages. The measurements are logged (time to the first
// replies, requests, frames, heap). Synthetic data only.

func TestHugeThreadLoadsLikeSlack(t *testing.T) {
	const n = 1078423
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	th := fs.AddHugeThread("largest-thread-fixture", n, 233)
	mid := n / 2
	midTS := fs.SetHugeThreadMention(mid)
	ch, root := th.Channel, th.Root
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	app := e.a.data.core
	reply := fs.HugeThreadReplyTS
	reqs := func() []string {
		var out []string
		for _, r := range fs.HugeThreadRequests() {
			var b []string
			for _, k := range []string{"oldest", "latest", "limit", "inclusive", "cursor"} {
				if v := r.Get(k); v != "" {
					b = append(b, k+"="+v)
				}
			}
			out = append(out, strings.Join(b, " "))
		}
		return out
	}
	page := func(bound, ts string) string { return bound + "=" + ts + " limit=28 inclusive=true" }
	heap0 := liveHeapMB()
	t.Logf("heap before any open: %.1f MB", heap0)

	// opened runs frames from the open until the pane lays ts's row out
	// on screen (a frame after the open: a closed pane keeps its rows),
	// and logs how long that took and in how many frames
	opened := func(t *testing.T, what, ts string, open func()) {
		t.Helper()
		t0 := time.Now()
		open()
		frames := 1
		e.frame()
		drawn := e.untilSoft(20*time.Second, func() bool {
			frames++
			tv := e.threadView(ch, root)
			if tv == nil {
				return false
			}
			for _, r := range tv.RowRects() {
				if r.TS == ts {
					return true
				}
			}
			return false
		})
		el := time.Since(t0)
		if !drawn {
			rows := 0
			if tv := e.threadView(ch, root); tv != nil {
				rows = len(tv.RowRects())
			}
			held, _ := app.S.Thread(ch, root)
			t.Fatalf("%s: no first replies drawn %v after the open (%d frames): %d replies requests so far, %d rows on screen, the store holds %d of the thread",
				what, el.Round(time.Millisecond), frames, len(fs.HugeThreadRequests()), rows, len(held))
		}
		t.Logf("%s: first replies drawn %v after the open, in %d frames; %d replies requests so far", what, el.Round(time.Millisecond), frames, len(fs.HugeThreadRequests()))
		if el > 5*time.Second {
			t.Errorf("%s: the first replies took %v (a 10-reply thread's open draws in well under a second)", what, el)
		}
	}
	// closed closes the pane and checks the store let the thread go
	closed := func(t *testing.T, what string) {
		t.Helper()
		// truncateThreadHistory reads the channel (conversations.info,
		// which opening it asked for)
		e.until("the channel known", 10*time.Second, func() bool {
			c, ok := app.Conv(ch)
			return ok && c.Kind == "channel" && !c.Member
		})
		e.a.CloseSecondary()
		e.frame()
		e.frame()
		if threadHistoryHeld(app, ch, root) {
			t.Errorf("%s: the closed thread's history stayed (a public channel the viewer isn't in: removeAllTimestamps)", what)
		}
		if held, ok := app.S.Thread(ch, root); ok && len(held) > 1 {
			t.Errorf("%s: the store kept %d of the closed thread's messages", what, len(held))
		}
	}
	checkHeld := func(t *testing.T, what string, max int) {
		t.Helper()
		held, _ := app.S.Thread(ch, root)
		t.Logf("%s: the store holds %d of the thread's messages", what, len(held))
		if len(held) > max {
			t.Errorf("%s: the store holds %d of the thread's messages, more than the %d the pages read", what, len(held), max)
		}
	}

	// 1. the permalink: the channel at the root, then its reply bar
	t.Run("permalink", func(t *testing.T) {
		u := "https://fake.slack.com/archives/" + ch + "/p" + strings.ReplaceAll(root, ".", "")
		pl, ok := core.ParsePermalink(u)
		if !ok || pl.Kind != "message" || pl.ChannelID != ch || pl.TS != root {
			t.Fatalf("the permalink parses as %+v", pl)
		}
		e.a.Navigate("c/" + pl.ChannelID + "/m/" + pl.TS) // what following it in the client navigates to (slackc slackRoute)
		e.until("the channel at the root", 20*time.Second, func() bool {
			c := e.a.convos[ch+"/"]
			if c == nil {
				return false
			}
			l, ok := c.list.(channelList)
			return ok && l.ChannelView.RowText(root) != ""
		})
		opened(t, "permalink", reply(1), func() {
			e.a.OpenThread(ch, root) // the reply bar's click
			e.a.FocusThreadComposer(ch, root)
		})
		got := reqs()
		if len(got) == 0 || got[0] != page("oldest", root) {
			t.Fatalf("the open from the root asked %v; want one %q first", got, page("oldest", root))
		}
		e.settle(time.Second)
		for i, r := range reqs()[1:] {
			if !strings.HasPrefix(r, "oldest=") || !strings.HasSuffix(r, " limit=28 inclusive=true") {
				t.Errorf("request %d after the open: %q, not loadPost's", i+1, r)
			}
		}
		if got := len(reqs()); got > 3 {
			t.Errorf("%d replies requests a second after the open", got)
		}
		tv := e.threadView(ch, root)
		if !tv.HidesComposer() {
			t.Error("the reply box shows over a slice short of the thread's end (getThreadRowsAndKeys: loading-end, no input)")
		}
		checkHeld(t, "permalink", 1+28*len(reqs()))
		closed(t, "permalink")
	})

	// 2. the channel's reply bar, then three pages down
	t.Run("channel", func(t *testing.T) {
		e.a.Navigate("c/" + ch)
		e.until("the channel", 20*time.Second, func() bool {
			c := e.a.convos[ch+"/"]
			if c == nil {
				return false
			}
			l, ok := c.list.(channelList)
			return ok && l.ChannelView.RowText(root) != ""
		})
		before := len(reqs())
		opened(t, "channel", reply(1), func() {
			e.a.OpenThread(ch, root)
			e.a.FocusThreadComposer(ch, root)
		})
		if got := reqs()[before:]; len(got) == 0 || got[0] != page("oldest", root) {
			t.Fatalf("the open from the channel asked %v", got)
		}
		e.settle(300 * time.Millisecond)
		tv := e.threadView(ch, root)
		r := tv.ListRect()
		pt := image.Pt((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2)
		start := len(reqs())
		// wheel down until three more loadPost pages came in, in order
		for i := 0; len(reqs()) < start+3; i++ {
			if i > 1500 {
				t.Fatalf("no third newer page after %d wheel steps; requests %v", i, reqs()[before:])
			}
			e.scroll(pt, 80)
			e.frame()
			time.Sleep(2 * time.Millisecond)
		}
		e.settle(500 * time.Millisecond)
		got := reqs()[before:]
		end := 28
		for i, q := range got[1:] {
			if want := page("oldest", reply(end)); q != want {
				t.Errorf("newer page %d: %q, want %q (loadPost from the slice's end)", i+1, q, want)
				break
			}
			end += 27
		}
		tv = e.threadView(ch, root)
		if !tv.HidesComposer() {
			t.Error("the reply box shows over a slice short of the thread's end")
		}
		checkHeld(t, "channel", 1+28*len(got))
		closed(t, "channel")
	})

	// 3. Activity: the mention in the middle of the thread, then older
	// pages scrolled up through
	t.Run("activity", func(t *testing.T) {
		on := "on"
		inbox := map[string]*string{"activity_inbox": &on, "nested_secondary_view": &on, "secondary_view_default_width": &on,
			"activity_inbox_remove_persistent_detail_panel": &on, "activity_entry_layout_revisions_2": &on, "activity_global_settings": &on}
		app.SetExperimentGroups(inbox)
		e.a.Navigate("activity")
		e.frame()
		e.until("the activity feed", 20*time.Second, func() bool { return fs.CallCount("activity.feed") > 0 })
		e.settle(time.Second)
		act, _ := e.a.views[Route("activity")].(*views.Activity)
		if act == nil {
			t.Fatal("no Activity view")
		}
		before := len(reqs())
		opened(t, "activity", midTS, func() {
			e.until("the mention open beside the feed", 20*time.Second, func() bool {
				if !e.a.secondary.open() {
					act.StepItem(1, false) // Alt+Down: the item opens as its click opens it
				}
				return e.a.secondary.open() && e.a.secondary.kind == secThread
			})
		})
		if h := e.threadView(ch, root).Highlighted(); h != midTS {
			t.Errorf("the mention's reply isn't flashing (highlighted %q): jumpToThreadReply's highlightTs from Activity", h)
		}
		got := reqs()[before:]
		sorted := append([]string(nil), got...)
		sort.Strings(sorted)
		want := []string{page("latest", midTS), page("oldest", midTS)}
		if len(sorted) != 2 || sorted[0] != want[0] || sorted[1] != want[1] {
			t.Fatalf("the open at reply %d asked %v; want the two reads around it, %v", mid, got, want)
		}
		e.settle(300 * time.Millisecond)
		if got := len(reqs()) - before; got != 2 {
			t.Errorf("%d replies requests after the open settled, want the 2 around the reply", got)
		}
		tv := e.threadView(ch, root)
		r := tv.ListRect()
		pt := image.Pt((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2)
		var frames []time.Duration
		frame := func() {
			t0 := time.Now()
			e.frame()
			frames = append(frames, time.Since(t0))
		}
		start := mid - 27 // the slice's start: the older read's
		const pages = 8
		for p := 1; p <= pages; p++ {
			n0 := len(reqs())
			// the page's answer waits (HoldLoad) until the wheel has
			// stopped, so the rows' places before it lands are the
			// reader's
			release := messages.HoldLoad(ch, root)
			for i := 0; len(reqs()) == n0; i++ {
				if i > 1500 {
					release()
					t.Fatalf("older page %d: no loadPre after %d wheel steps", p, i)
				}
				e.scroll(pt, -80)
				frame()
				time.Sleep(2 * time.Millisecond)
			}
			if q, want := reqs()[n0], page("latest", reply(start)); q != want {
				release()
				t.Fatalf("older page %d: %q, want %q (loadPre from the slice's start)", p, q, want)
			}
			// no wheel while it lands: the rows on screen stay where they are
			var ys map[string]int
			for stable := 0; stable < 3; {
				frame()
				now := map[string]int{}
				for _, rr := range e.threadView(ch, root).RowRects() {
					now[rr.TS] = rr.R.Min.Y
				}
				if len(now) > 0 && len(now) == len(ys) && sameYs(now, ys) {
					stable++
				} else {
					stable = 0
				}
				ys = now
				time.Sleep(5 * time.Millisecond)
			}
			release()
			e.until("older page landed", 10*time.Second, func() bool {
				frame()
				first := paneSliceFirst(e.threadView(ch, root))
				return first == reply(start-27)
			})
			for i := 0; i < 3; i++ {
				frame()
			}
			moved := 0
			for _, rr := range e.threadView(ch, root).RowRects() {
				if y, ok := ys[rr.TS]; ok && y != rr.R.Min.Y {
					moved++
					if moved == 1 {
						t.Errorf("older page %d: reply %s moved from y %d to %d as the page landed above it", p, rr.TS, y, rr.R.Min.Y)
					}
				}
			}
			start -= 27
		}
		e.settle(500 * time.Millisecond)
		got = reqs()[before:]
		if len(got) != 2+pages {
			t.Errorf("%d replies requests for the open and %d older pages, want %d", len(got), pages, 2+pages)
		}
		ds := append([]time.Duration(nil), frames...)
		sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
		p95 := ds[len(ds)*95/100]
		t.Logf("scrolling up through %d older pages: %d frames, median %v, p95 %v, longest %v", pages, len(ds),
			ds[len(ds)/2].Round(time.Microsecond), p95.Round(time.Microsecond), ds[len(ds)-1].Round(time.Microsecond))
		if p95 > 150*time.Millisecond || ds[len(ds)-1] > time.Second {
			t.Errorf("frames while scrolling up: p95 %v, longest %v", p95, ds[len(ds)-1])
		}
		checkHeld(t, "activity", 1+28*len(got))
		heap := liveHeapMB()
		t.Logf("heap with %d older pages read: %.1f MB (%.1f MB over before any open)", pages, heap, heap-heap0)
		if heap-heap0 > 96 {
			t.Errorf("the heap grew %.1f MB for a few pages of one thread", heap-heap0)
		}
		closed(t, "activity")
		t.Logf("replies requests over the three opens: %d (all of the thread would be about %d at 200 a page)", len(reqs()), n/200+1)
		for k := range inbox {
			inbox[k] = nil // the experiments as the account has them again
		}
		app.SetExperimentGroups(inbox)
	})

	// 4. a jump to a reply deep in the thread while the pane shows it from
	// its root (a notification's click, a reply's permalink, a shared
	// message: jumpToMessage, then openThreadAt's JumpTo): the pane loads
	// the page that holds the reply (the two reads around it, as Slack's
	// jumpToThreadReply sets the start the slice is read around) and
	// lands on it, flashing it, instead of dropping a jump its slice
	// doesn't hold or showing the newest page
	t.Run("jump", func(t *testing.T) {
		// without the nested secondary view a jump from the thread's own
		// channel highlights its reply (jumpToThreadReply's highlight rule,
		// openThreadAt); under it, only one from elsewhere does
		app.SetExperimentGroup("nested_secondary_view", "")
		defer app.ClearExperimentGroup("nested_secondary_view")
		e.a.Navigate("c/" + ch)
		e.until("the channel", 20*time.Second, func() bool {
			c := e.a.convos[ch+"/"]
			if c == nil {
				return false
			}
			l, ok := c.list.(channelList)
			return ok && l.ChannelView.RowText(root) != ""
		})
		opened(t, "jump: the thread from its root", reply(1), func() { e.a.OpenThread(ch, root) })
		e.settle(300 * time.Millisecond)
		deep := n / 3
		deepTS := reply(deep)
		before := len(reqs())
		t0 := time.Now()
		e.a.jumpToMessage(ch, deepTS, root, false)
		landed := e.untilSoft(20*time.Second, func() bool {
			tv := e.threadView(ch, root)
			if tv == nil {
				return false
			}
			for _, r := range tv.RowRects() {
				if r.TS == deepTS {
					return true
				}
			}
			return false
		})
		el := time.Since(t0)
		tv := e.threadView(ch, root)
		first, last, _, _ := tv.SliceRange()
		if !landed {
			t.Fatalf("the jump to reply %d never landed on it (%v; %d requests since: %v; the pane draws %s..%s)",
				deep, el.Round(time.Millisecond), len(reqs())-before, reqs()[before:], first, last)
		}
		t.Logf("jump to reply %d: on screen %v after the jump, %d requests", deep, el.Round(time.Millisecond), len(reqs())-before)
		if h := tv.Highlighted(); h != deepTS {
			t.Errorf("the reply jumped to isn't flashing (highlighted %q)", h)
		}
		got := append([]string(nil), reqs()[before:]...)
		sort.Strings(got)
		if want := []string{page("latest", deepTS), page("oldest", deepTS)}; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
			t.Errorf("the jump asked %v; want the two reads around the reply, %v", got, want)
		}
		r := tv.ListRect()
		for _, rr := range tv.RowRects() {
			if rr.TS == deepTS && rr.R.Min.Y > r.Min.Y+r.Dy()/2 {
				t.Errorf("the reply landed at y %d, below the middle of the list (%v)", rr.R.Min.Y, r)
			}
		}
		closed(t, "jump")
	})
}

func sameYs(a, b map[string]int) bool {
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// The huge-thread test's reads of what the fix added (thread_load_speed_test.go
// calls only these, so an evidence run on the code before can swap them).

// threadHistoryHeld reports whether the store holds any of the thread's
// history (its replies reads' slices).
func threadHistoryHeld(app *core.App, ch, ts string) bool { return app.S.ThreadHeld(ch, ts) }

// paneSliceFirst is the first message of the slice the pane drew last.
func paneSliceFirst(tv *messages.ThreadView) string {
	first, _, _, _ := tv.SliceRange()
	return first
}

// A reply by someone else in a thread the viewer started toasts and makes
// an Activity item, as Slack's does (Karim, 2026-11-22, Clack for Windows:
// "istg i did not get this notif in windows", a reply in a thread whose
// root was his own). Slack's client toasts such a reply from the server's
// desktop_notification for the thread's follower alone:
// shouldShowNotificationForChannelMessage returns 6 for any reply that
// doesn't mention the viewer (client-boot Fpyc rr, SPMg isReply), and
// shouldShowNotificationForDesktopNotification shows a followed thread's
// reply unless that thread is open in a focused window or read to it
// (Fpyc gA, boot-render /+fI maybeShowNotification). The thread's
// thread_v2 bundle is its Activity item. Everything comes over the
// socket, as the server sends it to a follower (fakeslack
// PushFollowedReplyLive). Synthetic people and text only.

func TestReplyInOwnThreadToastsAndShowsInActivity(t *testing.T) {
	t.Setenv("CLACK_HOME", t.TempDir()) // no plugin state shared with other tests
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	c := e.a.data.core
	c.SetRealtime(true)
	e.until("the socket", 20*time.Second, func() bool { return c.RTM != nil && c.RTM.Connected() })
	rec := &timedNotes{}
	e.a.notify = rec

	// the Activity items core makes of the server's entries
	evs, stop := c.Subscribe()
	t.Cleanup(stop)
	var ch string // the case's channel (state's and the subscription's)
	var mu sync.Mutex
	var acts []core.ActivityItem
	var seen []string // core's events about ch, in order (ids only)
	go func() {
		for ev := range evs {
			mu.Lock()
			if ev.Type == "activity" && ev.Activity != nil {
				acts = append(acts, *ev.Activity)
				seen = append(seen, fmt.Sprintf("%s activity %s %s/%s", time.Now().Format("15:04:05.000"), ev.Activity.Type, ev.Activity.Channel, ev.Activity.ThreadTS))
			} else if ch != "" && ev.Channel == ch {
				var raw struct {
					Msg      string `json:"msg"`
					ThreadTS string `json:"thread_ts"`
				}
				_ = json.Unmarshal(ev.Raw, &raw)
				seen = append(seen, fmt.Sprintf("%s %s ts=%s msg=%s thread=%s", time.Now().Format("15:04:05.000"), ev.Type, ev.TS, raw.Msg, raw.ThreadTS))
			}
			mu.Unlock()
		}
	}()
	// state reports where a missing notification stopped (ids only)
	state := func(root, ts string) string {
		b := e.a.data
		m, held := c.S.Find(ch, root)
		sub, subKnown := c.S.ThreadSub(ch, root)
		b.notes.mu.Lock()
		waits, posted := len(b.notes.waits), b.notes.posted[ch]
		b.notes.mu.Unlock()
		mu.Lock()
		evs := strings.Join(seen, "; ")
		mu.Unlock()
		tt := e.a.Taut()
		return fmt.Sprintf("shown key %v; root held %v, its last_read %q; subscription %v %+v; noteOrder waits %d, posted[ch] %d; focused %v; taut %v, showNotification patched %v; core's events: %s",
			b.noteWasShown(noteShownKey(ch, ts)), held, m.LastRead, subKnown, sub, waits, posted, e.a.focused, tt != nil, tt.ThunkPatched("showNotification"), evs)
	}
	replier := fs.UserIDs()[3]
	cases := []struct {
		name          string
		activityFirst bool // the Activity entries before the reply's message events
		openThread    bool // the thread's pane open, the window not focused
	}{
		{"the reply's events first, a thread nobody opened", false, false},
		{"the Activity entries first", true, false},
		{"its thread open in a window without the focus", false, true},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// a channel of its own each (one the viewer is in, not the one a
			// launch opens): fakeslack numbers a thread's quiet replies within
			// the second, so two threads' first replies in one channel can share
			// a ts, which Slack's never do, and the second read as shown
			mu.Lock()
			ch, seen = fs.ChannelIDs()[2+i], nil
			mu.Unlock()
			if _, known := c.S.Conv(ch); !known {
				t.Fatalf("core doesn't know %s, a channel the viewer is in", ch)
			}
			// getDisplayNameForChannel: "#name" for a public channel, a private one's bare name
			name := strings.TrimPrefix(c.S.ChannelName(ch), "#")
			if k, _ := c.S.ConvKind(ch); k == "public" {
				name = "#" + name
			}
			title := "New message in " + name
			root, _ := fs.PostQuiet(ch, fakeslack.SelfID, "a synthetic question the viewer asked")
			if tc.openThread {
				e.a.OpenThread(ch, root)
				e.until("the thread's pane", 15*time.Second, func() bool {
					return e.a.secondary.kind == secThread && e.a.secondary.open() && e.threadView(ch, root) != nil
				})
			}
			e.a.focused = false // the viewer is in another app (shouldSuppressNotificationInActiveThread needs a focused window)
			text := "a synthetic answer in the viewer's thread, number " + string(rune('1'+i))
			ts := fs.PushFollowedReplyLive(ch, root, replier, text, tc.activityFirst)

			var got *desktopNote
			if !e.untilSoft(10*time.Second, func() bool {
				rec.mu.Lock()
				defer rec.mu.Unlock()
				for _, n := range rec.notes {
					if strings.Contains(n.Body, text) {
						got = n
						return true
					}
				}
				return false
			}) {
				rec.mu.Lock()
				n := len(rec.notes)
				rec.mu.Unlock()
				t.Errorf("no notification for the reply in the viewer's own thread (%d other notifications); %s", n, state(root, ts))
			} else {
				if got.Title != title {
					t.Errorf("the notification's title is %q, want %q (getNotificationTitle)", got.Title, title)
				}
				if got.Channel != ch || got.Msg != ts || got.ThreadTS != root {
					t.Errorf("the notification opens %s %s in thread %s, want %s %s in thread %s", got.Channel, got.Msg, got.ThreadTS, ch, ts, root)
				}
			}
			if !e.untilSoft(10*time.Second, func() bool {
				mu.Lock()
				defer mu.Unlock()
				for _, it := range acts {
					if it.Type == "thread_v2" && it.Channel == ch && it.ThreadTS == root {
						return true
					}
				}
				return false
			}) {
				t.Errorf("no Activity item for the thread's reply (its thread_v2 bundle); %s", state(root, ts))
			}
		})
	}
}

// The reply bar's "Unread" mark stays true to the server's thread state
// when the socket can't keep it current (thread-reply-toast round 3's
// review): after a slow reconnect the channel's thread activity is
// fetched again, and a fetch that failed is tried again. Synthetic people
// and text only.

// replyBarEnv is a live client of a fakeslack whose activity.feed answers
// (Views), with the reply bar's Unread mark on and the window in the
// background.
func replyBarEnv(t *testing.T) (*perfEnv, *fakeslack.Server) {
	t.Helper()
	t.Setenv("CLACK_HOME", t.TempDir())
	sz := fakeslack.Small
	sz.Views = true // activity.feed answers from the feed, the live entries with it
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	c := e.a.data.core
	c.SetRealtime(true)
	e.until("the socket", 20*time.Second, func() bool { return c.RTM != nil && c.RTM.Connected() })
	e.a.notify = &timedNotes{}
	c.SetExperimentGroup("unread_thread_indication_in_replybar", "on")
	e.a.focused = false
	return e, fs
}

// nextSecond waits for the clock's second after ts's: fakeslack numbers a
// thread's quiet replies from its root's second, so two roots of one
// second would give their first replies one ts.
func nextSecond(ts string) {
	sec, _ := strconv.ParseInt(strings.Split(ts, ".")[0], 10, 64)
	for time.Now().Unix() <= sec {
		time.Sleep(20 * time.Millisecond)
	}
}

func replyBarRows(e *perfEnv, ch string, roots ...string) *messages.ChannelView {
	e.until("the roots' rows", 20*time.Second, func() bool {
		cv := e.channelView(ch)
		if cv == nil {
			return false
		}
		for _, r := range roots {
			if _, _, ok := cv.ReplyBarState(r); !ok {
				return false
			}
		}
		return true
	})
	return e.channelView(ch)
}

// The socket drops; meanwhile the first thread is read in another client
// and the second gets an unread reply, so the server's count for the
// channel stays at 1 and nothing the socket would have said comes. After
// the slow reconnect the channel's thread activity is fetched again: the
// first thread's mark goes and the second's comes. Clack fetched it once
// per list, so the first thread read as unread for the rest of the
// session.
func TestReplyBarRefetchesAfterASlowReconnect(t *testing.T) {
	e, fs := replyBarEnv(t)
	c := e.a.data.core
	ch := fs.ChannelIDs()[2]
	fs.SetThreadsByChannel(map[string]int{ch: 1}) // client.counts: one unread thread in ch throughout
	replier := fs.UserIDs()[3]
	t1, _ := fs.PostQuiet(ch, fakeslack.SelfID, "a synthetic question, the first")
	nextSecond(t1)
	t2, _ := fs.PostQuiet(ch, fakeslack.SelfID, "a synthetic question, the second")
	fs.PostReplyQuiet(ch, t2, replier, "an earlier synthetic answer to the second, read") // its reply bar, no mark
	e.openChannel(ch)
	cv := replyBarRows(e, ch, t1, t2)
	r1 := fs.PushFollowedReplyLive(ch, t1, replier, "a synthetic answer to the first", false)
	e.until("the first thread's Unread mark", 20*time.Second, func() bool { _, u, _ := cv.ReplyBarState(t1); return u })

	fs.DropSockets()
	e.until("the socket down", 10*time.Second, func() bool { return !c.RTM.Connected() })
	r2 := fs.PostReplyQuiet(ch, t2, replier, "a synthetic answer to the second, unread")
	fs.UpsertActivity(fakeslack.ActivityThreadEntry(ch, t1, r1, "", 0)) // read in another client
	fs.UpsertActivity(fakeslack.ActivityThreadEntry(ch, t2, r2, r2, 1))
	e.until("the socket back", 30*time.Second, func() bool { return c.RTM.Connected() })
	if !e.untilSoft(20*time.Second, func() bool {
		_, u1, _ := cv.ReplyBarState(t1)
		_, u2, _ := cv.ReplyBarState(t2)
		return !u1 && u2
	}) {
		_, u1, _ := cv.ReplyBarState(t1)
		_, u2, _ := cv.ReplyBarState(t2)
		t.Errorf("after a slow reconnect the first (read) thread's mark is %v and the second (unread) thread's %v; want only the second's (the list fetched again)", u1, u2)
	}
}

// The first fetch of the channel's thread activity fails: once the
// channel's unread thread count moves, it is fetched again and the mark
// comes. Clack never fetched it again, so the channel showed no marks for
// the session.
func TestReplyBarRetriesAFailedFetch(t *testing.T) {
	e, fs := replyBarEnv(t)
	c := e.a.data.core
	ch := fs.ChannelIDs()[2]
	fs.SetThreadsByChannel(map[string]int{ch: 1})
	replier := fs.UserIDs()[3]
	root, _ := fs.PostQuiet(ch, fakeslack.SelfID, "a synthetic question the viewer asked")
	// failing from before the pane opens: the counts read at the socket's
	// first connect may answer after SetThreadsByChannel (the pane fetches
	// as it opens) or before it (at the reply's thread state)
	before := fs.CallCount("activity.feed")
	fs.SetFault("activity.feed", fakeslack.Fault{Error: "ratelimited"})
	e.openChannel(ch)
	cv := replyBarRows(e, ch, root)
	fs.PushFollowedReplyLive(ch, root, replier, "a synthetic answer", false)
	e.until("the failed fetch", 15*time.Second, func() bool { return fs.CallCount("activity.feed") > before })
	e.settle(300 * time.Millisecond)
	fs.SetFault("activity.feed", fakeslack.Fault{}) // the server answers again
	// another thread of ch gets an unread reply: the count moves to 2
	fs.SetThreadsByChannel(map[string]int{ch: 2})
	fs.Push(map[string]any{"type": "update_thread_state", "has_unreads": true, "mention_count": 0,
		"unread_count_by_channel": map[string]int{ch: 2}, "mention_count_by_channel": map[string]int{}, "org_wide": c.IsEnterprise()})
	if !e.untilSoft(20*time.Second, func() bool { _, u, _ := cv.ReplyBarState(root); return u }) {
		t.Errorf("after a failed fetch and a new count the reply bar has no Unread mark (activity.feed calls %d, %d before the reply)", fs.CallCount("activity.feed"), before)
	}
}
