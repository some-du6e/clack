package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// formsOf is the params of every call to method, in order.
func formsOf(f *fakeSlack, method string) []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []url.Values
	for i, c := range f.calls {
		if c == method {
			out = append(out, f.forms[i])
		}
	}
	return out
}

// TestReplyThreadOpenRoot is getThreadTsToOpen (wc0P): a reply opens its
// parent's thread; with openThreadForRootMessage (every mrkdwn and
// rich_text link, BaseMrkdwnLink) a thread's parent opens its own, except
// in a DM with Slackbot or a bot user (DUy0 G: isBotUser, is_bot or
// Slackbot); without the flag a parent opens its conversation at it.
// Synthetic messages.
func TestReplyThreadOpenRoot(t *testing.T) {
	a, _ := testApp(t)
	const root, reply = "1700000000.000100", "1700000060.000200"
	a.S.PutConv(slack.Conversation{ID: "DB", IsIM: true, User: "UB"})        // a bot user (testApp's UB)
	a.S.PutConv(slack.Conversation{ID: "DS", IsIM: true, User: "USLACKBOT"}) // Slackbot
	for _, ch := range []string{"C1", "D1", "DB", "DS"} {
		a.S.SetThread(ch, root, []slack.Message{
			{TS: root, ThreadTS: root, User: "U1", ReplyCount: 1},
			{TS: reply, ThreadTS: root, User: "U2"},
		})
	}
	for _, c := range []struct {
		ch, ts   string
		openRoot bool
		want     string
	}{
		{"C1", root, true, root},
		{"C1", root, false, ""},
		{"C1", reply, false, root},
		{"C1", reply, true, root},
		{"D1", root, true, root}, // a person's DM
		{"DB", root, true, ""},   // a bot's DM: the conversation at the parent
		{"DB", reply, true, root},
		{"DS", root, true, ""},
	} {
		if got, found := a.CachedReplyThread(c.ch, c.ts, c.openRoot); !found || got != c.want {
			t.Errorf("%s %s openRoot=%v: %q (%v), want %q", c.ch, c.ts, c.openRoot, got, found, c.want)
		}
	}
}

// TestReplyThreadSingleFlight: lookups of one message share one
// messages.list request (ensureMessages' debouncer, fetchMessagesByIds):
// clicks on the same link while the first lookup is out ask once, and
// the answer is remembered.
func TestReplyThreadSingleFlight(t *testing.T) {
	a, f := testApp(t)
	const ts, thread = "1700000200.000500", "1700000180.000100"
	f.reply["messages.list"] = `{"ok":true,"messages":{"C1":[{"ts":"` + ts + `","thread_ts":"` + thread + `","user":"U1"}]}}`
	release := make(chan struct{})
	f.hooks["messages.list"] = func(url.Values) { <-release }
	ctx := context.Background()
	got := make([]string, 3)
	var wg sync.WaitGroup
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], _ = a.ReplyThread(ctx, "C1", ts, false)
		}()
	}
	time.Sleep(300 * time.Millisecond) // every lookup waiting on the first request
	close(release)
	wg.Wait()
	if n := countCalls(f, "messages.list"); n != 1 {
		t.Errorf("%d messages.list requests for one message, want 1", n)
	}
	for i, g := range got {
		if g != thread {
			t.Errorf("lookup %d: %q, want the reply's thread %s", i, g, thread)
		}
	}
	if g, found := a.CachedReplyThread("C1", ts, false); !found || g != thread {
		t.Errorf("after the lookup: %q (%v), want it remembered", g, found)
	}
}

// TestHistoryAround: a conversation opened at a message it doesn't hold
// loads the window around it as Slack's message pane opened at startTs
// does (fetchHistory's requestHistory({latest, oldest})): two
// conversations.history calls, the page ending at the message and the
// page starting at it, inclusive, 28 each; the window holds each message
// once, ascending, and its ends are the pages' has_more.
func TestHistoryAround(t *testing.T) {
	a, f := testApp(t)
	const at = "1700000100.000100"
	// the fake answers both calls alike: the merge keeps each message once
	f.reply["conversations.history"] = `{"ok":true,"has_more":true,"messages":[
		{"ts":"1700000200.000100","user":"U1","text":"synthetic newer"},
		{"ts":"` + at + `","user":"U2","text":"synthetic target"},
		{"ts":"1700000050.000100","user":"U1","text":"synthetic older"}]}`
	w, err := a.HistoryAround(context.Background(), "C1", at)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	for _, p := range formsOf(f, "conversations.history") {
		calls = append(calls, "latest="+p.Get("latest")+" oldest="+p.Get("oldest")+" inclusive="+p.Get("inclusive")+" limit="+p.Get("limit"))
	}
	slices.Sort(calls)
	want := []string{"latest= oldest=" + at + " inclusive=true limit=28", "latest=" + at + " oldest= inclusive=true limit=28"}
	if !slices.Equal(calls, want) {
		t.Errorf("conversations.history %q\nwant %q", calls, want)
	}
	var ts []string
	for _, m := range w.Messages {
		ts = append(ts, m.TS)
	}
	if !slices.Equal(ts, []string{"1700000050.000100", at, "1700000200.000100"}) || !w.HasOlder || !w.HasNewer {
		t.Errorf("window %q older %v newer %v, want three messages ascending, more on both sides", ts, w.HasOlder, w.HasNewer)
	}
}

// TestRepliesForReplyKeyedByParent: conversations.replies with a reply's
// ts answers its whole thread (Slack's ts is "a thread's parent message
// or a message in the thread"). Core keeps it under the parent's ts only
// and remembers the reply's thread, so the parent's pane the reply's
// hands on to reads it without a second request. Synthetic messages.
func TestRepliesForReplyKeyedByParent(t *testing.T) {
	a, f := testApp(t)
	const root, reply = "1700000000.000100", "1700000060.000200"
	f.reply["conversations.replies"] = `{"ok":true,"has_more":false,"messages":[
		{"ts":"` + root + `","thread_ts":"` + root + `","user":"U1","reply_count":1,"text":"synthetic root"},
		{"ts":"` + reply + `","thread_ts":"` + root + `","user":"U2","text":"synthetic reply"}]}`
	ctx := context.Background()
	msgs, err := a.Replies(ctx, "C1", reply)
	if err != nil || len(msgs) != 2 || msgs[0].TS != root {
		t.Fatalf("Replies for the reply: %d messages (%v), want its thread from the root", len(msgs), err)
	}
	if th, ok := a.S.Thread("C1", reply); ok {
		t.Errorf("%d messages kept under the reply's ts as a thread of its own", len(th))
	}
	if th, ok := a.S.Thread("C1", root); !ok || len(th) != 2 {
		t.Errorf("the parent's thread: %d messages (%v), want the answer under the parent's ts", len(th), ok)
	}
	if p, ok := a.ReplyParent("C1", reply); !ok || p != root {
		t.Errorf("ReplyParent: %q (%v), want %s", p, ok, root)
	}
	// the parent's pane the reply's hands on to starts at the reply
	// (ReplyAsThreadRoot's openThreadAtIn: threadStartAt), and draws the
	// page the reply's ts read
	if sl, err := a.ThreadAt(ctx, "C1", root, reply); err != nil || len(sl.Msgs) == 0 || sl.Root == nil || sl.Root.TS != root {
		t.Errorf("the parent's thread at the reply: %d messages (%v)", len(sl.Msgs), err)
	}
	if n := countCalls(f, "conversations.replies"); n != 1 {
		t.Errorf("%d conversations.replies requests, want 1 (the parent's pane reads the answer)", n)
	}
}

// TestLatestReply is resolveLatestThreadReplyTs (cdTA): a thread's
// newest reply from conversations.replies limit 1 (its root's
// latest_reply), else from the root core holds, else the thread itself.
func TestLatestReply(t *testing.T) {
	a, f := testApp(t)
	const root, latest = "1700000000.000100", "1700000300.000100"
	f.reply["conversations.replies"] = `{"ok":true,"messages":[{"ts":"` + root + `","thread_ts":"` + root + `","latest_reply":"` + latest + `","user":"U1"}]}`
	ctx := context.Background()
	if got := a.LatestReply(ctx, "C1", root); got != latest {
		t.Errorf("LatestReply %q, want the root's latest_reply %s", got, latest)
	}
	if p := f.last("conversations.replies"); p.Get("ts") != root || p.Get("limit") != "1" {
		t.Errorf("conversations.replies %v, want ts=%s limit=1", p, root)
	}
	f.reply["conversations.replies"] = `{"ok":false,"error":"thread_not_found"}`
	a.S.SetThread("C1", root, []slack.Message{{TS: root, ThreadTS: root, User: "U1", LatestReply: "1700000400.000100"}})
	if got := a.LatestReply(ctx, "C1", root); got != "1700000400.000100" {
		t.Errorf("LatestReply when the request fails %q, want the stored root's latest_reply", got)
	}
	if got := a.LatestReply(ctx, "C1", "1700000900.000100"); got != "1700000900.000100" {
		t.Errorf("LatestReply of an unknown thread %q, want the thread itself", got)
	}
}

// TestReplyThreadForgetsChangedMessages: what a lookup found is forgotten
// once the message changes (message_replied, message_changed), so a
// message looked up before it had replies opens its thread after (Slack's
// store keeps the message, and messageReplied updates it there).
// Synthetic messages.
func TestReplyThreadForgetsChangedMessages(t *testing.T) {
	a, f := testApp(t)
	const ts = "1700000300.000600"
	f.reply["messages.list"] = `{"ok":true,"messages":{"C1":[{"ts":"` + ts + `","user":"U1"}]}}`
	ctx := context.Background()
	if got, found := a.ReplyThread(ctx, "C1", ts, true); !found || got != "" {
		t.Fatalf("a message without replies: %q (%v), want no thread", got, found)
	}
	a.Inject(rtm("message", map[string]any{"subtype": "message_replied", "channel": "C1",
		"message": map[string]any{"ts": ts, "thread_ts": ts, "reply_count": 1, "user": "U1", "latest_reply": "1700000400.000100"}}))
	if got, found := a.CachedReplyThread("C1", ts, true); found && got == "" {
		t.Errorf("the lookup is remembered after the message got replies: no thread")
	}
	f.reply["messages.list"] = `{"ok":true,"messages":{"C1":[{"ts":"` + ts + `","thread_ts":"` + ts + `","reply_count":1,"user":"U1"}]}}`
	if got, found := a.ReplyThread(ctx, "C1", ts, true); !found || got != ts {
		t.Errorf("a parent link after it got replies: %q (%v), want its thread %s", got, found, ts)
	}
}

// hugeApp boots core against the fake with a thread of n synthetic
// replies (fakeslack huge_thread.go).
func hugeApp(t *testing.T, n int) (*App, *fakeslack.Server, fakeslack.HugeThread) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	th := fs.AddHugeThread("largest-thread-fixture", n, 233)
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.History(context.Background(), th.Channel, ""); err != nil { // the channel's copy of the root
		t.Fatal(err)
	}
	return a, fs, th
}

// repliesReq is what of a conversations.replies request the client
// decides: its bounds, its limit, whether it is inclusive, its cursor.
func repliesReq(v url.Values) string {
	var b strings.Builder
	for _, k := range []string{"oldest", "latest", "limit", "inclusive", "cursor"} {
		if x := v.Get(k); x != "" {
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(k + "=" + x)
		}
	}
	return b.String()
}

// TestThreadOpensLikeSlack: opening a thread of 1,078,423 replies reads
// what Slack's thread pane reads (requestReplies, gOq3, build
// 35b42de8b870): from the root, one conversations.replies {oldest: root,
// inclusive: true, limit: 28}, the root and its first 28 replies (the
// server counts only replies: live Slack answers 29 messages), the start
// reached and the end not; at a reply in the middle, two at once
// ({latest: reply} and {oldest: reply}, 28 each) and a slice of 55 that
// reaches neither end and leaves the root out (the store keeps its copy).
// loadPre and loadPost page from the slice's ends, and the pages merge
// into it. Nothing reads the whole thread.
func TestThreadOpensLikeSlack(t *testing.T) {
	const n = 1078423
	a, fs, th := hugeApp(t, n)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ch, root := th.Channel, th.Root

	if got := a.ThreadStartTs(ch, root, "", "", false); got != root {
		t.Fatalf("an unfollowed thread starts at %q, want the root", got)
	}
	sl, err := a.ThreadAt(ctx, ch, root, root)
	if err != nil {
		t.Fatal(err)
	}
	reqs := fs.HugeThreadRequests()
	if len(reqs) != 1 || repliesReq(reqs[0]) != "oldest="+root+" limit=28 inclusive=true" {
		t.Fatalf("the open from the root asked %d: %v", len(reqs), reqs)
	}
	if len(sl.Msgs) != 29 || sl.Msgs[0].TS != root || sl.Msgs[1].TS != fs.HugeThreadReplyTS(1) || sl.Msgs[28].TS != fs.HugeThreadReplyTS(28) {
		t.Fatalf("the slice from the root: %d messages", len(sl.Msgs))
	}
	if !sl.ReachedStart || sl.ReachedEnd {
		t.Errorf("from the root: reachedStart %v reachedEnd %v, want true false", sl.ReachedStart, sl.ReachedEnd)
	}
	if sl.Root == nil || sl.Root.ReplyCount != n {
		t.Errorf("rootMsg: %+v", sl.Root)
	}
	// held now: the same open reads nothing
	if _, err := a.ThreadAt(ctx, ch, root, root); err != nil || len(fs.HugeThreadRequests()) != 1 {
		t.Errorf("a held slice was read again (%d requests, %v)", len(fs.HugeThreadRequests()), err)
	}
	// loadPost: the page after the slice's end, merged into it
	if err := a.ThreadNewer(ctx, ch, root, sl.End); err != nil {
		t.Fatal(err)
	}
	reqs = fs.HugeThreadRequests()
	if len(reqs) != 2 || repliesReq(reqs[1]) != "oldest="+fs.HugeThreadReplyTS(28)+" limit=28 inclusive=true" {
		t.Fatalf("loadPost asked %v", reqs[1:])
	}
	if sl = a.ThreadSliceAt(ch, root, root); len(sl.Msgs) != 56 || sl.Msgs[55].TS != fs.HugeThreadReplyTS(55) {
		t.Fatalf("after loadPost the slice has %d messages", len(sl.Msgs))
	}

	// a reply in the middle: two reads around it
	mid := n / 2
	x := fs.HugeThreadReplyTS(mid)
	before := len(fs.HugeThreadRequests())
	sl, err = a.ThreadAt(ctx, ch, root, x)
	if err != nil {
		t.Fatal(err)
	}
	reqs = fs.HugeThreadRequests()[before:]
	got := map[string]bool{}
	for _, r := range reqs {
		got[repliesReq(r)] = true
	}
	if len(reqs) != 2 || !got["latest="+x+" limit=28 inclusive=true"] || !got["oldest="+x+" limit=28 inclusive=true"] {
		t.Fatalf("the open at reply %d asked %v", mid, reqs)
	}
	if len(sl.Msgs) != 55 || sl.Msgs[0].TS != fs.HugeThreadReplyTS(mid-27) || sl.Msgs[54].TS != fs.HugeThreadReplyTS(mid+27) {
		t.Fatalf("the slice around reply %d: %d messages", mid, len(sl.Msgs))
	}
	if sl.ReachedStart || sl.ReachedEnd || sl.Root == nil {
		t.Errorf("around a reply: reachedStart %v reachedEnd %v, rootMsg %v", sl.ReachedStart, sl.ReachedEnd, sl.Root != nil)
	}
	// loadPre: the page before it
	if err := a.ThreadOlder(ctx, ch, root, sl.Start); err != nil {
		t.Fatal(err)
	}
	reqs = fs.HugeThreadRequests()
	if r := reqs[len(reqs)-1]; repliesReq(r) != "latest="+fs.HugeThreadReplyTS(mid-27)+" limit=28 inclusive=true" {
		t.Fatalf("loadPre asked %v", r)
	}
	if sl = a.ThreadSliceAt(ch, root, x); len(sl.Msgs) != 82 || sl.Msgs[0].TS != fs.HugeThreadReplyTS(mid-54) {
		t.Fatalf("after loadPre the slice has %d messages, from %q", len(sl.Msgs), sl.Msgs[0].TS)
	}
	// the slice from the root is still its own
	if s0 := a.ThreadSliceAt(ch, root, root); len(s0.Msgs) != 56 {
		t.Errorf("the root's slice: %d messages", len(s0.Msgs))
	}
	if all := len(fs.HugeThreadRequests()); all != 5 {
		t.Errorf("%d replies reads in all, want 5 (the root's page, loadPost, two around the reply, loadPre)", all)
	}
	// the messages store holds only what was read: the root and 55+82 replies
	if held, _ := a.S.Thread(ch, root); len(held) != 1+55+82 {
		t.Errorf("the store holds %d of the thread", len(held))
	}
	// closing the pane in a public channel the viewer isn't in lets it go
	// (conversations.info names it, which the history's side read asks)
	for dl := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if c, ok := a.Conv(ch); ok && c.Kind == "channel" && !c.Member {
			break
		}
		if time.Now().After(dl) {
			t.Fatal("core never knew the channel as a public one the viewer isn't in")
		}
	}
	if !a.CloseThread(ch, root) || a.S.ThreadHeld(ch, root) {
		t.Error("the closed thread's history stayed")
	}
}

// TestThreadNewestPageLikeSlack: with threads_perf_quality on, a pane
// that starts at the root's latest_reply (a followed thread read to its
// end) reads the newest page alone, {latest: latest_reply}, and the slice
// reaches the end.
func TestThreadNewestPageLikeSlack(t *testing.T) {
	a, fs, th := hugeApp(t, 5000)
	a.SetExperimentGroup("threads_perf_quality", "on")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sl, err := a.ThreadAt(ctx, th.Channel, th.Root, th.Latest)
	if err != nil {
		t.Fatal(err)
	}
	reqs := fs.HugeThreadRequests()
	if len(reqs) != 1 || repliesReq(reqs[0]) != "latest="+th.Latest+" limit=28 inclusive=true" {
		t.Fatalf("the newest page asked %v", reqs)
	}
	if len(sl.Msgs) != 28 || sl.Msgs[27].TS != th.Latest || !sl.ReachedEnd || sl.ReachedStart {
		t.Fatalf("the newest page: %d messages, reachedEnd %v reachedStart %v", len(sl.Msgs), sl.ReachedEnd, sl.ReachedStart)
	}
}

// A followed thread's reply in a conversation core is still looking up (a
// group DM it never saw): the reply's desktop_notification, and a
// dnd_override for the message ahead of it, wait behind the
// conversation's held messages and go out after them in the socket's
// order, as Slack's routeMessages dispatches each event only once
// preprocessRtmMessage has fetched the channel for the messages before
// it. Emitted at once (α.137), the UI showed the reply's toast ahead of
// the message before it and looked the conversation up a second time.
func TestDesktopNotificationWaitsBehindHeldConversation(t *testing.T) {
	a, f := testApp(t)
	evs, stop := a.Subscribe()
	defer stop()
	const ch = "C0GRPHELD1"
	f.mu.Lock()
	f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"` + ch + `","name":"mpdm-alice--bob--me-9","is_mpim":true}}`
	f.mu.Unlock()
	release, started := gateOnce(f, "conversations.info")
	defer release()
	const root, first, reply = "1762518900.000100", "1762518901.000100", "1762518902.000100"
	a.handle(rtm("message", map[string]any{"channel": ch, "ts": first, "user": "U2", "text": "synthetic"}))
	a.handle(rtm("message", map[string]any{"channel": ch, "ts": reply, "thread_ts": root, "user": "U1", "text": "synthetic"}))
	a.handle(rtm("desktop_notification", map[string]any{"channel": ch, "ts": reply, "msg": reply, "thread_ts": root, "user": "U1", "content": "synthetic"}))
	a.handle(rtm("dnd_override", map[string]any{"channel": ch, "timestamp": first}))
	waitFor(t, "the group DM's conversations.info", 3*time.Second, started)

	// what core announced about ch, in order (ids only)
	var got []string
	take := func(d time.Duration, want int) {
		deadline := time.After(d)
		for len(got) < want {
			select {
			case ev := <-evs:
				if ev.Channel != ch {
					continue
				}
				switch ev.Type {
				case "message":
					got = append(got, "message "+ev.TS)
				case "desktop_notification":
					var e struct {
						Msg string `json:"msg"`
					}
					_ = json.Unmarshal(ev.Raw, &e)
					got = append(got, "desktop_notification "+e.Msg)
				case "dnd_override":
					got = append(got, "dnd_override "+ev.TS)
				}
			case <-deadline:
				return
			}
		}
	}
	take(200*time.Millisecond, 1)
	if len(got) > 0 {
		t.Errorf("core announced %q while the conversation's lookup was out, ahead of its held messages", got)
	}
	release()
	take(5*time.Second, 4)
	a.laterDone(t)
	want := []string{"message " + first, "message " + reply, "desktop_notification " + reply, "dnd_override " + first}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("core announced %q, want the socket's order %q", got, want)
	}
}

// update_thread_state takes the threads' unread state at once, as Slack's
// updateThreadState does: the reply bar's Unread mark (ThreadsUnreadIn)
// and the threads' state move with the event, not with the client.counts
// read 1.5 s later (Karim, 2026-11-22: "i swear i saw your new reply
// before the Unread thing popped up"). A client.counts answer requested
// before the event doesn't put the older state back; an event whose
// org_wide isn't the client's is rejected (THpq: !!org_wide !==
// isEnterprise).
func TestUpdateThreadStateAtOnce(t *testing.T) {
	a, f := testApp(t)
	evs, stop := a.Subscribe()
	defer stop()
	// the backstop read the event also asks for stays off: the test reads
	// the event's state alone
	a.mu.Lock()
	hold := time.AfterFunc(time.Hour, func() {})
	a.countsTimer = hold
	a.mu.Unlock()
	t.Cleanup(func() { hold.Stop() })
	org := a.IsEnterprise()
	f.mu.Lock()
	f.reply["client.counts"] = `{"ok":true,"threads":{"has_unreads":false,"mention_count":0},"channels":[],"ims":[],"mpims":[]}`
	f.mu.Unlock()
	release, started := gateOnce(f, "client.counts")
	defer release()
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.refreshCounts(context.Background()) // a read that went out before the reply
	}()
	waitFor(t, "client.counts out", 3*time.Second, started)

	a.handle(rtm("update_thread_state", map[string]any{"has_unreads": true, "mention_count": 0,
		"unread_count_by_channel": map[string]int{"C1": 2}, "mention_count_by_channel": map[string]int{},
		"timestamp": "1762520000.000100", "org_wide": org}))
	if n := a.ThreadsUnreadIn("C1"); n != 2 {
		t.Errorf("right after update_thread_state C1 has %d unread threads, want the event's 2", n)
	}
	if !a.ThreadsState().Unread {
		t.Error("right after update_thread_state the threads read as read")
	}
	next(t, evs, "threads_state")

	a.handle(rtm("update_thread_state", map[string]any{"has_unreads": false, "mention_count": 0,
		"unread_count_by_channel": map[string]int{}, "org_wide": !org}))
	if n := a.ThreadsUnreadIn("C1"); n != 2 || !a.ThreadsState().Unread {
		t.Errorf("an update_thread_state whose org_wide isn't the client's was taken: C1 %d, unread %v", n, a.ThreadsState().Unread)
	}

	release()
	<-done
	if n := a.ThreadsUnreadIn("C1"); n != 2 || !a.ThreadsState().Unread {
		t.Errorf("a client.counts answer requested before the event put its older state back: C1 %d, unread %v", n, a.ThreadsState().Unread)
	}
}

// Locked threads (thread_lock.go): the root's is_locked reaches
// core.Message and isThreadLocked; the socket's message_locked turns it
// on and off on the stored root (messageLocked, locallyUpdateThreadLock)
// and ignores events without a boolean is_locked, a thread_ts, a known
// channel or a stored root.
func TestThreadLocked(t *testing.T) {
	a, _ := testApp(t)
	const root, r1, open = "1.000001", "1.000002", "2.000001"
	var m slack.Message
	if err := json.Unmarshal([]byte(`{"type":"message","ts":"1.000001","thread_ts":"1.000001","user":"U1","text":"a synthetic root",
		"reply_count":1,"is_locked":true,"locked_by_team_id":"T1"}`), &m); err != nil {
		t.Fatal(err)
	}
	if !m.IsLocked || m.LockedByTeamID != "T1" {
		t.Fatalf("decoded is_locked %v, locked_by_team_id %q", m.IsLocked, m.LockedByTeamID)
	}
	a.S.SetThread("C1", root, []slack.Message{m, {TS: r1, ThreadTS: root, User: "U2", Text: "one"}})
	a.S.SetThread("C1", open, []slack.Message{{TS: open, ThreadTS: open, User: "U1", Text: "another root", ReplyCount: 1}})
	if v := a.message("C1", &m); !v.Locked || v.LockedByTeam != "T1" {
		t.Errorf("core.Message locked %v by %q", v.Locked, v.LockedByTeam)
	}
	for _, c := range []struct {
		ch, ts string
		want   bool
	}{
		{"C1", root, true}, {"C1", open, false}, {"C1", "", false}, {"", root, false}, {"C1", "9.000001", false},
	} {
		if got := a.ThreadLocked(c.ch, c.ts); got != c.want {
			t.Errorf("ThreadLocked(%q, %q) = %v, want %v", c.ch, c.ts, got, c.want)
		}
	}

	evs, stop := a.Subscribe()
	defer stop()
	lock := func(fields map[string]any) {
		fields["subtype"] = "message_locked"
		a.handle(rtm("message", fields))
	}
	lock(map[string]any{"channel": "C1", "thread_ts": open, "is_locked": true, "locked_by_team_id": "T1"})
	if e := next(t, evs, "update"); e.Msg.TS != open || !e.Msg.Locked || e.Msg.LockedByTeam != "T1" {
		t.Errorf("message_locked: update %s locked %v by %q", e.Msg.TS, e.Msg.Locked, e.Msg.LockedByTeam)
	}
	if !a.ThreadLocked("C1", open) {
		t.Error("message_locked didn't lock the stored root")
	}
	lock(map[string]any{"channel": "C1", "thread_ts": root, "is_locked": false})
	if e := next(t, evs, "update"); e.Msg.TS != root || e.Msg.Locked {
		t.Errorf("unlock: update %s locked %v", e.Msg.TS, e.Msg.Locked)
	}
	if a.ThreadLocked("C1", root) {
		t.Error("is_locked false left the thread locked")
	}
	// messageLocked's guards: a boolean is_locked and a thread_ts; the
	// channel and the root must be known
	lock(map[string]any{"channel": "C1", "thread_ts": root, "is_locked": "true"})
	lock(map[string]any{"channel": "C1", "thread_ts": root})
	lock(map[string]any{"channel": "C1", "is_locked": true})
	lock(map[string]any{"channel": "C9", "thread_ts": root, "is_locked": true})
	lock(map[string]any{"channel": "C1", "thread_ts": "9.000001", "is_locked": true})
	noUpdates(t, evs)
	if a.ThreadLocked("C1", root) {
		t.Error("an event messageLocked ignores locked the thread")
	}
}

// noUpdates fails on any update left in evs (the guarded events above).
func noUpdates(t *testing.T, evs <-chan Event) {
	t.Helper()
	for {
		select {
		case e := <-evs:
			if e.Type == "update" {
				t.Errorf("an ignored message_locked emitted an update for %s", e.TS)
			}
		default:
			return
		}
	}
}

// useThreadLockedCopy's feat_flag_message_hide_replies read: "on" only.
func TestHideRepliesExperiment(t *testing.T) {
	a, _ := testApp(t)
	for _, c := range []struct {
		group string
		want  bool
	}{{"on", true}, {"off", false}, {"control", false}, {"", false}} {
		a.setExperiments(map[string]string{ExpHideReplies: c.group})
		if got := a.HideRepliesOn(); got != c.want {
			t.Errorf("group %q: HideRepliesOn %v, want %v", c.group, got, c.want)
		}
	}
}

// The threads-ship review's blockers in core (wf_15e6e96d-4f5; findings
// 2 and 5 of /root/clack-ops/next-briefs/threads-ship-findings.md): a
// thread the viewer follows opens at its last read when no window holds
// its root, and a poll with the socket away brings the pane's rows the
// edits, deletions and reactions it missed. Synthetic data only.

// shipApp is a booted app over a fake whose threads answer a page at a
// time as live Slack does, with no socket, and a channel the viewer is
// in with nothing unread (boot's prefetch reads no window of it).
func shipApp(t *testing.T) (*App, *fakeslack.Server, string) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	fs.PagedReplies = true
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, id := range fs.ChannelIDs()[1:] {
		if c := a.Count(id); !c.Unread && c.Mentions == 0 {
			return a, fs, id
		}
	}
	t.Fatal("no read channel in the fixture")
	return nil, nil, ""
}

// shipThread posts a synthetic thread of n replies in ch, unpushed: the
// root age old, a reply a second after it; reply(i) is reply i's ts.
func shipThread(fs *fakeslack.Server, ch string, n int, age time.Duration) (root string, reply func(int) string) {
	base := time.Now().Add(-age).Unix()
	root = fmt.Sprintf("%d.000100", base)
	us := fs.UserIDs()
	fs.PostAtQuiet(ch, root, us[1], "synthetic: a thread for the threads-ship tests")
	reply = func(i int) string { return fmt.Sprintf("%d.000100", base+int64(i)) }
	for i := 1; i <= n; i++ {
		fs.ReplyAtQuiet(ch, root, reply(i), us[1+i%3], fmt.Sprintf("synthetic reply %d", i))
	}
	return root, reply
}

// TestThreadStartTsFollowedWithoutRoot (finding 5): a pane opened with no
// reply asked for (Pins, Drafts, Activity's Open button, a file's thread,
// canvas comments) starts a thread the viewer follows at its last read,
// as Slack's withOriginalLastRead reads the subscription by the thread's
// key (boot-shared l6n6 over client-boot YFI6 getSubscriptionState),
// with no window or cached thread holding the root: the subscription the
// store knows by key, else the one a copy of the root fetched by id
// carries. The code before looked for the root in the windows and cached
// threads only, and started such a thread at its root: no "New" divider,
// and nothing marked read until the reader paged past the last read.
func TestThreadStartTsFollowedWithoutRoot(t *testing.T) {
	a, fs, ch := shipApp(t)
	ctx := context.Background()

	// known by its key alone (a thread_subscribed event, the Threads view):
	// no copy of the root anywhere
	root1, reply1 := shipThread(fs, ch, 40, 3*time.Hour)
	a.S.SetThreadSub(ch, root1, func(s *store.ThreadSub) { s.Subscribed, s.LastRead = true, reply1(30) })
	if _, held := a.S.FindHeld(ch, root1); held {
		t.Fatal("the store holds a copy of the first root: the case needs none")
	}
	if got := a.ThreadStartTs(ch, root1, "", "", false); got != reply1(30) {
		t.Errorf("a followed thread known by its subscription starts at %s, want its last read %s (the root is %s)", got, reply1(30), root1)
	}

	// a copy of the root fetched by id (Activity, Pins and Drafts hold
	// theirs so), the subscription on it
	root2, reply2 := shipThread(fs, ch, 40, 2*time.Hour)
	if !fs.FollowQuiet(ch, root2, reply2(35)) {
		t.Fatal("the fake has no second root")
	}
	if got := a.hydrate(ctx, map[string][]string{ch: {root2}}); got[ch+"/"+root2].TS != root2 {
		t.Fatalf("messages.list didn't bring the second root: %v", got)
	}
	if _, inWindow := a.S.Find(ch, root2); inWindow {
		t.Fatal("a window or cached thread holds the second root: the case needs a fetched copy only")
	}
	if got := a.ThreadStartTs(ch, root2, "", "", false); got != reply2(35) {
		t.Errorf("a followed thread whose root is a fetched copy starts at %s, want its last read %s (the root is %s)", got, reply2(35), root2)
	}

	// one the viewer doesn't follow still starts at its root
	root3, _ := shipThread(fs, ch, 5, time.Hour)
	if got := a.ThreadStartTs(ch, root3, "", "", false); got != root3 {
		t.Errorf("a thread nobody follows starts at %s, want its root %s", got, root3)
	}
}

// TestThreadPollRefreshesPaneRows (finding 2): with the socket down or
// off, a poll reads the replies the thread's pane has on screen again, a
// page of 28 at a time as loadPost reads (fetchReplies {oldest}), so an
// edit, a deletion and a reaction made meanwhile reach the pane within a
// poll, as each replies read of Slack's brings the changes in its range
// (its cached_latest_updates answer lists the changed and the deleted).
// The code before read only past the end of a thread whose history had
// reached it, so a pane opened at the root of a long thread kept an
// edited reply's old text and a deleted reply for the rest of the
// session.
func TestThreadPollRefreshesPaneRows(t *testing.T) {
	a, fs, ch := shipApp(t)
	ctx := context.Background()
	root, reply := shipThread(fs, ch, 60, 2*time.Hour)
	if _, err := a.ThreadAt(ctx, ch, root, root); err != nil { // the pane opens at the root
		t.Fatal(err)
	}
	if sl := a.ThreadSliceAt(ch, root, root); sl.ReachedEnd || len(sl.Msgs) < 20 {
		t.Fatalf("the first page: %d messages, reachedEnd %v; want the root's page of a longer thread", len(sl.Msgs), sl.ReachedEnd)
	}
	noteThreadRows(a, ch, root, reply(1), reply(20)) // what the pane draws on screen
	us := fs.UserIDs()
	if !fs.EditReplyQuiet(ch, root, reply(3), "synthetic reply 3, edited") || !fs.DeleteReplyQuiet(ch, root, reply(5)) ||
		!fs.ReactReplyQuiet(ch, root, reply(4), "eyes", us[2]) {
		t.Fatal("the fake didn't take the changes")
	}
	a.pollOnce(ctx)
	byTS := map[string]Message{}
	for _, m := range a.ThreadSliceAt(ch, root, root).Msgs {
		byTS[m.TS] = m
	}
	if m, ok := byTS[reply(3)]; !ok || m.Text != "synthetic reply 3, edited" {
		t.Errorf("after the poll reply 3 reads %q (held %v), want the edit", m.Text, ok)
	}
	if _, ok := byTS[reply(5)]; ok {
		t.Error("after the poll the pane's slice still holds reply 5, deleted meanwhile")
	}
	if m := byTS[reply(4)]; len(m.Reactions) == 0 {
		t.Error("after the poll reply 4 has no reaction, added meanwhile")
	}
	if _, ok := byTS[reply(6)]; !ok {
		t.Error("after the poll the pane's slice lost reply 6, which nobody deleted")
	}
}

// The threads-ship tests' calls into what the fix added
// (only these reach it, so an evidence run on the code before can swap
// them).

// noteThreadRows is the thread list telling core which replies its pane
// has on screen.
func noteThreadRows(a *App, ch, ts, first, last string) { a.NoteThreadView(ch, ts, first, last) }

// A thread parent's reply_count comes from the server (message_replied, a
// broadcast's root, the parent's message_changed), never from counting
// replies locally (thread_meta.go). Karim's thread showed "2 replies" for
// one: message_replied came first and the reply's own event bumped it again.

// fixtureFlushCh is a channel the fixture doesn't use: a message there,
// pushed after the events under test, tells when they've been applied.
// The socket's events are handled in order, but those of a conversation
// core doesn't know wait for its lookup, each conversation on its own
// (holdForConv, pump_later.go, as Slack's preprocessRtmMessage): neither
// fixture channel is known, so flush waits for every conversation's held
// events too. Before it did, the flush's lookup sometimes answered
// before the fixture's, and a test read the parent before its
// message_replied went in (TestReplyCountEventOrders: "parent reply_count
// 2 … want 3", full-test 45351461160).
const fixtureFlushCh = "C0TESTFIX02"

var flushN atomic.Int64

func flush(t *testing.T, a *App, fs *fakeslack.Server, log *eventLog) {
	t.Helper()
	ts := fmt.Sprintf("%d.%06d", time.Now().Unix(), 900000+flushN.Add(1))
	fs.Push(map[string]any{"type": "message", "channel": fixtureFlushCh, "ts": ts, "user": "U0FAKE00003", "text": "flush", "event_ts": ts})
	log.wait(t, "flush", func(evs []Event) bool {
		for _, ev := range evs {
			if ev.Type == "message" && ev.TS == ts {
				return true
			}
		}
		return false
	})
	waitFor(t, "the events held for their conversations' lookups", 10*time.Second, func() bool { return heldConvs(a) == 0 })
}

// heldConvs is how many conversations have events waiting for their
// lookup (holdForConv).
func heldConvs(a *App) int {
	a.convHoldMu.Lock()
	defer a.convHoldMu.Unlock()
	return len(a.convHold)
}

// slowLookup holds the fake's conversations.info for ch d long: ch's
// events wait for it (holdForConv), and a flush's channel, looked up at
// once, comes out ahead of them.
func slowLookup(fs *fakeslack.Server, ch string, d time.Duration) {
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		if method == "conversations.info" && form.Get("channel") == ch {
			time.Sleep(d)
		}
		return nil, false
	})
}

// replyEvent is a reply's message event; replied the parent's
// message_replied with n replies, the latest at latest.
func replyEvent(ch string, r slack.Message) map[string]any {
	return map[string]any{"type": "message", "channel": ch, "ts": r.TS, "thread_ts": r.ThreadTS, "user": r.User, "text": r.Text, "event_ts": r.TS}
}

func repliedEvent(ch string, p slack.Message, n int, users []string, latest string) map[string]any {
	return map[string]any{"type": "message", "subtype": "message_replied", "hidden": true, "channel": ch, "event_ts": latest, "ts": latest,
		"message": map[string]any{"type": "message", "ts": p.TS, "thread_ts": p.TS, "user": p.User, "text": p.Text,
			"reply_count": n, "reply_users": users, "reply_users_count": len(users), "latest_reply": latest}}
}

func parentCount(t *testing.T, a *App, ch, ts string) slack.Message {
	t.Helper()
	m, ok := a.S.Find(ch, ts)
	if !ok {
		t.Fatalf("parent %s not cached", ts)
	}
	return m
}

func threadCopies(a *App, ch, parent, ts string) int {
	th, _ := a.S.Thread(ch, parent)
	return countWhere(th, func(m *slack.Message) bool { return m.TS == ts })
}

// Both orders of a reply and its message_replied, and both delivered twice.
// The fixture channel's lookup answers late (slowLookup), so its
// message_replied goes in after the flush's channel is announced, every
// run: flush waits for it.
func TestReplyCountEventOrders(t *testing.T) {
	for _, tc := range []struct {
		name         string
		repliedFirst bool
		twice        bool
	}{
		{"reply then message_replied", false, false},
		{"message_replied then reply", true, false}, // Karim's thread, 2026-11-12
		{"duplicate delivery, reply first", false, true},
		{"duplicate delivery, message_replied first", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, fs, log := rtApp(t)
			ch := fixtureCh
			slowLookup(fs, ch, 100*time.Millisecond)
			p, _, _ := threadFixture(a, ch)
			r3 := slack.Message{TS: fmtTS(time.Now().Unix() - 30), ThreadTS: p.TS, User: "U0FAKE00003", Text: "three"}
			users := []string{"U0FAKE00002", "U0FAKE00003"}
			evs := []map[string]any{replyEvent(ch, r3), repliedEvent(ch, p, 3, users, r3.TS)}
			if tc.repliedFirst {
				evs[0], evs[1] = evs[1], evs[0]
			}
			if tc.twice {
				evs = append(evs, evs...)
			}
			for _, ev := range evs {
				fs.Push(ev)
			}
			flush(t, a, fs, log)
			m := parentCount(t, a, ch, p.TS)
			if m.ReplyCount != 3 || m.LatestReply != r3.TS || len(m.ReplyUsers) != 2 {
				t.Errorf("parent reply_count %d latest %s users %v; want 3, %s, 2 users", m.ReplyCount, m.LatestReply, m.ReplyUsers, r3.TS)
			}
			if n := threadCopies(a, ch, p.TS, r3.TS); n != 1 {
				t.Errorf("reply cached %d times in its thread", n)
			}
			if v := a.message(ch, &timelineOf(a, ch)[0]); v.ReplyCount != 3 {
				t.Errorf("UI parent reply count %d", v.ReplyCount)
			}
		})
	}
}

// messageReplied drops an event older than the stored parent's
// latest_reply; a reply alone (message_replied lost) doesn't count.
func TestReplyCountStaleReplied(t *testing.T) {
	a, fs, log := rtApp(t)
	ch := fixtureCh
	p, r1, r2 := threadFixture(a, ch)
	fs.Push(repliedEvent(ch, p, 1, []string{r1.User}, r1.TS)) // older than the cached latest_reply (r2)
	r3 := slack.Message{TS: fmtTS(time.Now().Unix() - 30), ThreadTS: p.TS, User: "U0FAKE00003", Text: "three"}
	fs.Push(replyEvent(ch, r3))
	flush(t, a, fs, log)
	if m := parentCount(t, a, ch, p.TS); m.ReplyCount != 2 || m.LatestReply != r2.TS {
		t.Errorf("parent %d / %s, want the cached 2 / %s", m.ReplyCount, m.LatestReply, r2.TS)
	}
	if staleReplied("", &p) || !staleReplied(r1.TS, &p) || staleReplied(r2.TS, &p) || staleReplied(r1.TS, &slack.Message{LatestReply: r2.TS}) {
		t.Error("staleReplied disagrees with messageReplied's guard")
	}
}

// The viewer's own reply: the echo, the chat.postMessage reply and
// message_replied in every order give one reply and the server's count.
func TestReplyCountOwnSend(t *testing.T) {
	for _, tc := range []struct {
		name  string
		order string // e: echo, r: message_replied, both pushed before the API reply unless after
		after bool
	}{
		{"echo, replied, then API reply", "er", false},
		{"replied, echo, then API reply", "re", false},
		{"API reply, then echo, replied", "er", true},
		{"API reply, then replied, echo", "re", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, fs, log := rtApp(t)
			ch := fixtureCh
			p, _, _ := threadFixture(a, ch)
			var mu sync.Mutex
			var events []map[string]any
			fs.OnPost = func(_ url.Values, msg map[string]any) {
				echo := map[string]any{"type": "message", "channel": ch, "event_ts": msg["ts"]}
				for k, v := range msg {
					echo[k] = v
				}
				ts, _ := msg["ts"].(string)
				replied := repliedEvent(ch, p, 3, []string{"U0FAKE00002", fakeslack.SelfID}, ts)
				evs := []map[string]any{echo, replied}
				if tc.order == "re" {
					evs = []map[string]any{replied, echo}
				}
				if !tc.after {
					for _, ev := range evs {
						fs.Push(ev)
					}
					time.Sleep(50 * time.Millisecond) // let them land before the reply
					return
				}
				mu.Lock()
				events = evs
				mu.Unlock()
			}
			got, err := a.Send(context.Background(), SendOpts{Channel: ch, ThreadTS: p.TS, Text: "mine"})
			if err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			for _, ev := range events {
				fs.Push(ev)
			}
			mu.Unlock()
			log.wait(t, "message_replied applied", func([]Event) bool { return parentCount(t, a, ch, p.TS).LatestReply == got.TS })
			flush(t, a, fs, log)
			if m := parentCount(t, a, ch, p.TS); m.ReplyCount != 3 {
				t.Errorf("parent reply_count %d, want 3", m.ReplyCount)
			}
			if n := threadCopies(a, ch, p.TS, got.TS); n != 1 {
				t.Errorf("own reply cached %d times", n)
			}
		})
	}
}

// A broadcast's root carries the parent's metadata (makeBroadcastRootObject);
// a root without it leaves the parent alone, and message_replied after
// either agrees.
func TestReplyCountBroadcast(t *testing.T) {
	a, fs, log := rtApp(t)
	ch := fixtureCh
	p, _, _ := threadFixture(a, ch)
	ts := fmtTS(time.Now().Unix() - 30)
	users := []string{"U0FAKE00002", "U0FAKE00003"}
	fs.Push(map[string]any{"type": "message", "subtype": "thread_broadcast", "channel": ch, "ts": ts, "thread_ts": p.TS, "event_ts": ts,
		"user": "U0FAKE00003", "text": "also sent to the channel",
		"root": map[string]any{"type": "message", "ts": p.TS, "thread_ts": p.TS, "user": p.User, "text": p.Text,
			"reply_count": 3, "reply_users": users, "reply_users_count": 2, "latest_reply": ts}})
	flush(t, a, fs, log)
	if m := parentCount(t, a, ch, p.TS); m.ReplyCount != 3 || m.LatestReply != ts || len(m.ReplyUsers) != 2 {
		t.Errorf("parent after the broadcast %d / %s / %v", m.ReplyCount, m.LatestReply, m.ReplyUsers)
	}
	fs.Push(repliedEvent(ch, p, 3, users, ts))
	flush(t, a, fs, log)
	if m := parentCount(t, a, ch, p.TS); m.ReplyCount != 3 {
		t.Errorf("parent after message_replied %d, want 3", m.ReplyCount)
	}
	// a root with no thread fields: nothing to take
	ts2 := fmtTS(time.Now().Unix() - 20)
	fs.Push(map[string]any{"type": "message", "subtype": "thread_broadcast", "channel": ch, "ts": ts2, "thread_ts": p.TS, "event_ts": ts2,
		"user": "U0FAKE00003", "text": "again", "root": map[string]any{"type": "message", "ts": p.TS, "user": p.User, "text": p.Text}})
	flush(t, a, fs, log)
	if m := parentCount(t, a, ch, p.TS); m.ReplyCount != 3 || m.LatestReply != ts {
		t.Errorf("a bare root changed the parent: %d / %s", m.ReplyCount, m.LatestReply)
	}
	if n := countWhere(timelineOf(a, ch), func(m *slack.Message) bool { return m.TS == ts || m.TS == ts2 }); n != 2 {
		t.Errorf("%d broadcasts in the channel, want 2", n)
	}
}

// A reply deleted afterwards: message_deleted only removes it
// (setMessageDeleted); the parent's message_changed brings the count down.
func TestReplyCountDeletedReply(t *testing.T) {
	a, fs, log := rtApp(t)
	ch := fixtureCh
	p, _, _ := threadFixture(a, ch)
	r3 := slack.Message{TS: fmtTS(time.Now().Unix() - 30), ThreadTS: p.TS, User: "U0FAKE00003", Text: "three"}
	users := []string{"U0FAKE00002", "U0FAKE00003"}
	fs.Push(repliedEvent(ch, p, 3, users, r3.TS))
	fs.Push(replyEvent(ch, r3))
	flush(t, a, fs, log)
	if m := parentCount(t, a, ch, p.TS); m.ReplyCount != 3 {
		t.Fatalf("parent %d before the delete, want 3", m.ReplyCount)
	}
	fs.Push(map[string]any{"type": "message", "subtype": "message_deleted", "hidden": true, "channel": ch, "deleted_ts": r3.TS, "event_ts": r3.TS,
		"previous_message": map[string]any{"type": "message", "ts": r3.TS, "thread_ts": p.TS, "user": r3.User, "text": r3.Text}})
	flush(t, a, fs, log)
	if n := threadCopies(a, ch, p.TS, r3.TS); n != 0 {
		t.Errorf("deleted reply still in the thread")
	}
	if m := parentCount(t, a, ch, p.TS); m.ReplyCount != 3 {
		t.Errorf("message_deleted alone moved the parent to %d; Slack waits for its message_changed", m.ReplyCount)
	}
	fs.Push(map[string]any{"type": "message", "subtype": "message_changed", "hidden": true, "channel": ch, "event_ts": r3.TS,
		"message": map[string]any{"type": "message", "ts": p.TS, "thread_ts": p.TS, "user": p.User, "text": p.Text,
			"reply_count": 2, "reply_users": []string{"U0FAKE00002"}, "reply_users_count": 1, "latest_reply": fmtTS(time.Now().Unix() - 58)}})
	flush(t, a, fs, log)
	if m := parentCount(t, a, ch, p.TS); m.ReplyCount != 2 {
		t.Errorf("parent after its message_changed %d, want 2", m.ReplyCount)
	}
}

// ReplyThread is jumpToMessage's lookup before it routes a message that
// came without a thread_ts: the store first (a cached thread, a
// broadcast in the timeline), else messages.list; only a reply has a
// thread to open. Synthetic messages on the fake API.
func TestReplyThread(t *testing.T) {
	a, f := testApp(t)
	ctx := context.Background()
	const root, reply, broadcast, plain = "1700000000.000100", "1700000060.000200", "1700000090.000300", "1700000120.000400"
	a.S.SetThread("C1", root, []slack.Message{
		{TS: root, ThreadTS: root, User: "U1", ReplyCount: 1},
		{TS: reply, ThreadTS: root, User: "U2"},
	})
	a.S.SetLatest("C1", []slack.Message{
		{TS: root, ThreadTS: root, User: "U1", ReplyCount: 2},
		{TS: broadcast, ThreadTS: root, User: "U2", Subtype: "thread_broadcast"},
		{TS: plain, User: "U1"},
	}, false)

	// cached: no request
	for _, c := range []struct {
		ts, want string
	}{{reply, root}, {broadcast, root}, {root, ""}, {plain, ""}} {
		got, found := a.CachedReplyThread("C1", c.ts, false)
		if !found || got != c.want {
			t.Errorf("CachedReplyThread(%s) = %q %v, want %q (a reply's thread, else none)", c.ts, got, found, c.want)
		}
		if got, found := a.ReplyThread(ctx, "C1", c.ts, false); !found || got != c.want {
			t.Errorf("ReplyThread(%s) = %q %v, want %q", c.ts, got, found, c.want)
		}
	}
	if f.last("messages.list") != nil {
		t.Errorf("a cached message was looked up with messages.list")
	}

	// not cached: messages.list (jumpToMessage:resolveThreadTs)
	f.reply["messages.list"] = `{"ok":true,"messages":{"C1":[
		{"ts":"1700000200.000500","thread_ts":"1700000180.000100","user":"U1"},
		{"ts":"1700000300.000600","user":"U1"}]}}`
	if got, found := a.ReplyThread(ctx, "C1", "1700000200.000500", false); !found || got != "1700000180.000100" {
		t.Errorf("an uncached reply: %q %v, want its thread from messages.list", got, found)
	}
	if ids := formVal(f.last("messages.list"), "message_ids"); !strings.Contains(ids, "1700000200.000500") || !strings.Contains(ids, `"C1"`) {
		t.Errorf("messages.list asked for %s, want C1's message", ids)
	}
	if got, found := a.ReplyThread(ctx, "C1", "1700000300.000600", false); !found || got != "" {
		t.Errorf("an uncached top-level message: %q %v, want no thread", got, found)
	}
	// gone, or the request failed: not found (Slack navigates without a thread)
	f.reply["messages.list"] = `{"ok":true,"messages":{}}`
	if got, found := a.ReplyThread(ctx, "C1", "1700000400.000700", false); found || got != "" {
		t.Errorf("a message messages.list doesn't have: %q %v, want not found", got, found)
	}
	f.reply["messages.list"] = `{"ok":false,"error":"channel_not_found"}`
	if _, found := a.ReplyThread(ctx, "C1", "1700000500.000800", false); found {
		t.Errorf("a failed messages.list found the message")
	}
	if _, found := a.ReplyThread(ctx, "", reply, false); found {
		t.Errorf("no channel: found")
	}
}

func TestThreads(t *testing.T) {
	// Karim, 2026-11-14 (testing on Slack Extra's messages): "latest read in
	// thread doesnt seem like its working". Slack keeps a thread's
	// subscription apart from its messages (store/thread_subs.go); Clack kept
	// it on each copy of the root, so the root's message_changed (Slack Extra's
	// anchor deletes the replies its message gets, and Slack sends the parent
	// a message_changed with no "subscribed") made a followed thread read as
	// unfollowed, and thread_marked's update carried the channel's copy of
	// the root, which never had the subscription.
	t.Run("ThreadSubscriptionLikeSlack", func(t *testing.T) {
		a, f := testApp(t)
		ctx := context.Background()
		const root, r1, r2 = "1700000000.000100", "1700000060.000100", "1700000120.000100"
		// the channel's copy of the root, which came without a subscription
		// (a live message: socket copies carry none)
		a.S.SetLatest("C1", []slack.Message{{Type: "message", TS: root, ThreadTS: root, User: "U1", Text: "a synthetic root", ReplyCount: 2, LatestReply: r2}}, false)
		// conversations.replies: the root with the viewer's subscription
		f.reply["conversations.replies"] = `{"ok":true,"has_more":false,"messages":[` +
			`{"type":"message","ts":"` + root + `","thread_ts":"` + root + `","user":"U1","text":"a synthetic root","reply_count":2,"latest_reply":"` + r2 + `","subscribed":true,"last_read":"` + r1 + `"},` +
			`{"type":"message","ts":"` + r1 + `","thread_ts":"` + root + `","user":"U2","text":"one"},` +
			`{"type":"message","ts":"` + r2 + `","thread_ts":"` + root + `","user":"U2","text":"two"}]}`
		msgs, err := a.Replies(ctx, "C1", root)
		if err != nil || len(msgs) != 3 {
			t.Fatalf("replies: %d %v", len(msgs), err)
		}
		if m := msgs[0]; !m.FollowingThread || m.ThreadLastRead != r1 {
			t.Fatalf("the replies' root: following %v, last read %q; want following, r1", m.FollowingThread, m.ThreadLastRead)
		}
		// every copy reads the thread's subscription, the channel's too
		if v := a.message("C1", &a.S.Timeline("C1").Msgs[0]); !v.FollowingThread || v.ThreadLastRead != r1 {
			t.Errorf("the channel's copy: following %v, last read %q; want the thread's subscription", v.FollowingThread, v.ThreadLastRead)
		}

		evs, stop := a.Subscribe()
		defer stop()
		// another client read the thread: thread_marked's update (Mutate hands
		// back the channel's copy) still says followed
		a.handle(rtm("thread_marked", map[string]any{"subscription": map[string]any{"type": "thread", "channel": "C1", "thread_ts": root, "last_read": r2}}))
		if e := next(t, evs, "update"); e.Msg.TS != root || !e.Msg.FollowingThread || e.Msg.ThreadLastRead != r2 {
			t.Errorf("thread_marked: update %s following %v, last read %q; want following, r2", e.Msg.TS, e.Msg.FollowingThread, e.Msg.ThreadLastRead)
		}

		// the root's message_changed (an edit; the same as the parent's when a
		// reply under it is deleted): no "subscribed", so the subscription stays
		a.handle(rtm("message", map[string]any{"subtype": "message_changed", "hidden": true, "channel": "C1", "ts": "1700000200.000100",
			"message": map[string]any{"type": "message", "ts": root, "thread_ts": root, "user": "U1", "text": "a synthetic root, edited",
				"reply_count": 2, "latest_reply": r2, "edited": map[string]any{"user": "U1", "ts": "1700000200.000100"}}}))
		e := next(t, evs, "update")
		if e.Msg.TS != root || e.Msg.Text != "a synthetic root, edited" || !e.Msg.FollowingThread || e.Msg.ThreadLastRead != r2 {
			t.Errorf("message_changed: update %q following %v, last read %q; want the edit, following, r2", e.Msg.Text, e.Msg.FollowingThread, e.Msg.ThreadLastRead)
		}
		if msgs, _ = a.Replies(ctx, "C1", root); !msgs[0].FollowingThread || msgs[0].ThreadLastRead != r2 {
			t.Errorf("the thread after message_changed: following %v, last read %q", msgs[0].FollowingThread, msgs[0].ThreadLastRead)
		}
		for _, m := range []slack.Message{a.S.Timeline("C1").Msgs[0], func() slack.Message { th, _ := a.S.Thread("C1", root); return th[0] }()} {
			if !m.Subscribed || m.LastRead != r2 || m.Text != "a synthetic root, edited" {
				t.Errorf("a cached copy after message_changed: subscribed %v, last read %q, %q", m.Subscribed, m.LastRead, m.Text)
			}
		}

		// a copy with a "subscribed" of its own is the subscription: unfollowed
		// elsewhere, as a message_changed that says so
		a.handle(rtm("message", map[string]any{"subtype": "message_changed", "hidden": true, "channel": "C1", "ts": "1700000201.000100",
			"message": map[string]any{"type": "message", "ts": root, "thread_ts": root, "user": "U1", "text": "a synthetic root, edited",
				"reply_count": 2, "latest_reply": r2, "subscribed": false}}))
		if e := next(t, evs, "update"); e.Msg.FollowingThread {
			t.Error(`a copy with "subscribed": false left the thread followed`)
		}
	})

	// Mark unread in a thread (setThreadLastRead read false, v4te): the read
	// point goes just before the reply at once (moveTimestampBackInTime),
	// then subscriptions.thread.mark {ts: the reply, read 0}; a failure puts
	// it back.
	t.Run("MarkThreadUnreadLikeSlack", func(t *testing.T) {
		a, f := testApp(t)
		ctx := context.Background()
		const root, r1, r2 = "1700000000.000100", "1700000060.000100", "1700000120.000100"
		f.reply["conversations.replies"] = `{"ok":true,"has_more":false,"messages":[` +
			`{"type":"message","ts":"` + root + `","thread_ts":"` + root + `","user":"U1","text":"root","reply_count":2,"subscribed":true,"last_read":"` + r2 + `"},` +
			`{"type":"message","ts":"` + r1 + `","thread_ts":"` + root + `","user":"U2","text":"one"},` +
			`{"type":"message","ts":"` + r2 + `","thread_ts":"` + root + `","user":"U2","text":"two"}]}`
		if _, err := a.Replies(ctx, "C1", root); err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var atSend string
		f.hooks["subscriptions.thread.mark"] = func(url.Values) {
			sub, _ := a.S.ThreadSub("C1", root)
			mu.Lock()
			atSend = sub.LastRead
			mu.Unlock()
		}
		f.reply["subscriptions.thread.mark"] = `{"ok":true}`
		if err := a.MarkThreadUnread(ctx, "C1", root, r1); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		got := atSend
		mu.Unlock()
		if want := "1700000060.000099"; got != want {
			t.Errorf("the read point as the mark went out: %q, want just before the reply %q", got, want)
		}
		if p := f.last("subscriptions.thread.mark"); p.Get("ts") != r1 || p.Get("read") != "0" || p.Get("thread_ts") != root {
			t.Errorf("subscriptions.thread.mark %v", p)
		}
		// a failed mark puts the read point back
		f.reply["subscriptions.thread.mark"] = `{"ok":false,"error":"internal_error"}`
		if err := a.MarkThreadUnread(ctx, "C1", root, root); err == nil {
			t.Fatal("the failed mark returned no error")
		}
		if sub, _ := a.S.ThreadSub("C1", root); sub.LastRead != "1700000060.000099" {
			t.Errorf("after a failed mark the read point is %q, want it back at %q", sub.LastRead, "1700000060.000099")
		}
	})

	// The message menu's pin (Slack's pinMessage, fBOF) and unpin
	// (unpinMessage, 4mNC): the message and the Pins tab's rows change before
	// pins.add / pins.remove go out (with Slack's reason), and a failure
	// takes both back. Clack used to wait for the socket's pin_added, so a
	// pin showed only once the event came round.
	t.Run("PinLikeSlack", func(t *testing.T) {
		a, f := testApp(t)
		ctx := context.Background()
		const t1, t2 = "1700000000.000100", "1700000060.000100"
		a.S.SetLatest("C1", []slack.Message{
			{Type: "message", TS: t1, User: "U1", Text: "a synthetic message"},
			{Type: "message", TS: t2, User: "U2", Text: "another synthetic message"},
		}, false)
		// the channel's Pins tab, read once: nothing pinned
		f.reply["pins.list"] = `{"ok":true,"items":[]}`
		a.PinsTab("C1")
		dl := time.Now().Add(5 * time.Second)
		for {
			if _, loaded := a.PinsTab("C1"); loaded {
				break
			}
			if time.Now().After(dl) {
				t.Fatal("the Pins tab never loaded")
			}
			time.Sleep(5 * time.Millisecond)
		}
		type seen struct {
			pinned bool
			by     string
			rows   []string
		}
		var mu sync.Mutex
		var at seen
		look := func(ts string) func(url.Values) {
			return func(url.Values) {
				m, _ := a.S.Find("C1", ts)
				v := a.message("C1", &m)
				items, _ := a.PinsTab("C1")
				mu.Lock()
				at = seen{v.Pinned, v.PinnedBy, pinKeys(items)}
				mu.Unlock()
			}
		}
		sent := func() seen {
			mu.Lock()
			defer mu.Unlock()
			return at
		}
		state := func(ts string) seen {
			m, _ := a.S.Find("C1", ts)
			v := a.message("C1", &m)
			items, _ := a.PinsTab("C1")
			return seen{v.Pinned, v.PinnedBy, pinKeys(items)}
		}
		evs, stop := a.Subscribe()
		defer stop()

		f.hooks["pins.add"] = look(t1)
		f.reply["pins.add"] = `{"ok":true}`
		if err := a.Pin(ctx, "C1", t1); err != nil {
			t.Fatal(err)
		}
		if s := sent(); !s.pinned || s.by != "USELF" || strings.Join(s.rows, ",") != t1 {
			t.Errorf("as pins.add went out: pinned %v by %q, rows %v; want pinned by you, the row first", s.pinned, s.by, s.rows)
		}
		if p := f.last("pins.add"); p.Get("channel") != "C1" || p.Get("timestamp") != t1 || p.Get("reason") != "pin-message" {
			t.Errorf("pins.add %v", p)
		}
		if e := next(t, evs, "update"); e.Msg.TS != t1 || !e.Msg.Pinned || e.Msg.PinnedBy != "USELF" {
			t.Errorf("the update: %s pinned %v by %q", e.Msg.TS, e.Msg.Pinned, e.Msg.PinnedBy)
		}

		// a channel at its 100 pins: both go back, and the caller can tell
		f.hooks["pins.add"] = look(t2)
		f.reply["pins.add"] = `{"ok":false,"error":"too_many_pins"}`
		if err := a.Pin(ctx, "C1", t2); !IsTooManyPins(err) {
			t.Errorf("Pin's error %v, want too_many_pins", err)
		}
		if s := sent(); !s.pinned || strings.Join(s.rows, ",") != t2+","+t1 {
			t.Errorf("as the refused pins.add went out: pinned %v, rows %v", s.pinned, s.rows)
		}
		if s := state(t2); s.pinned || strings.Join(s.rows, ",") != t1 {
			t.Errorf("after too_many_pins: pinned %v, rows %v; want neither", s.pinned, s.rows)
		}

		// unpin: gone before pins.remove goes out
		f.hooks["pins.remove"] = look(t1)
		f.reply["pins.remove"] = `{"ok":true}`
		if err := a.Unpin(ctx, "C1", t1); err != nil {
			t.Fatal(err)
		}
		if s := sent(); s.pinned || len(s.rows) != 0 {
			t.Errorf("as pins.remove went out: pinned %v, rows %v; want neither", s.pinned, s.rows)
		}
		if p := f.last("pins.remove"); p.Get("channel") != "C1" || p.Get("timestamp") != t1 || p.Get("reason") != "unpin-message" {
			t.Errorf("pins.remove %v", p)
		}

		// a failed unpin puts both back
		f.reply["pins.add"] = `{"ok":true}`
		f.hooks["pins.add"] = nil
		if err := a.Pin(ctx, "C1", t1); err != nil {
			t.Fatal(err)
		}
		f.reply["pins.remove"] = `{"ok":false,"error":"internal_error"}`
		if err := a.Unpin(ctx, "C1", t1); err == nil {
			t.Fatal("the failed unpin returned no error")
		}
		if s := state(t1); !s.pinned || strings.Join(s.rows, ",") != t1 {
			t.Errorf("after a failed pins.remove: pinned %v, rows %v; want both back", s.pinned, s.rows)
		}
	})

	// getView's threads are followed ones: core.Threads seeds their
	// subscriptions from the roots (processThreads runs every root through
	// slurpThreadSubscriptions, udbq), so the viewer's own mark (MarkThread)
	// and a thread_marked move only the last read, and the thread stays
	// followed whether its root is cached or not. A last read alone for a
	// thread core knows nothing of records nothing (readers fall back to the
	// root's copy, as Slack's do on its unset subscribed), a thread_marked's
	// too: Slack's threadMarked reads no active.
	t.Run("SeedSubscriptionsLikeSlack", func(t *testing.T) {
		a, f := testApp(t)
		ctx := context.Background()
		const root, reply, other, late = "1700000000.000100", "1700000060.000100", "1700000100.000100", "1700000160.000100"
		f.reply["subscriptions.thread.getView"] = `{"ok":true,"has_more":false,"threads":[{"root_msg":` +
			`{"type":"message","channel":"C1","ts":"` + root + `","thread_ts":"` + root + `","user":"U1","text":"root","reply_count":1,` +
			`"reply_users":["U2"],"latest_reply":"` + reply + `","subscribed":true,"last_read":"` + root + `"},` +
			`"latest_replies":[{"type":"message","channel":"C1","ts":"` + reply + `","thread_ts":"` + root + `","user":"U2","text":"one"}],` +
			`"unread_replies":[{"type":"message","channel":"C1","ts":"` + reply + `","thread_ts":"` + root + `","user":"U2","text":"one"}]}]}`
		p, err := a.Threads(ctx, "", 8)
		if err != nil {
			t.Fatal(err)
		}
		if sub, ok := a.S.ThreadSub("C1", root); !ok || !sub.Subscribed || sub.LastRead != root {
			t.Fatalf("after getView the subscription is %+v (known %v), want followed, read to the root", sub, ok)
		}
		if r := p.Threads[0].Root; !r.FollowingThread || r.ThreadLastRead != root {
			t.Errorf("the listed root: following %v, last read %q", r.FollowingThread, r.ThreadLastRead)
		}
		f.reply["subscriptions.thread.mark"] = `{"ok":true}`
		if err := a.MarkThread(ctx, "C1", root, reply); err != nil {
			t.Fatal(err)
		}
		if sub, _ := a.S.ThreadSub("C1", root); !sub.Subscribed || sub.LastRead != reply {
			t.Errorf("after the viewer's mark: %+v, want followed, read to the reply", sub)
		}
		a.handle(rtm("thread_marked", map[string]any{"subscription": map[string]any{"type": "thread", "channel": "C1",
			"thread_ts": root, "last_read": reply, "active": false}}))
		if sub, _ := a.S.ThreadSub("C1", root); !sub.Subscribed || sub.LastRead != reply {
			t.Errorf("after thread_marked (active false): %+v, want followed, read to the reply", sub)
		}
		// a thread nothing seeded and no cached root
		if err := a.MarkThread(ctx, "C1", other, late); err != nil {
			t.Fatal(err)
		}
		if sub, ok := a.S.ThreadSub("C1", other); ok {
			t.Errorf("a mark recorded an unknown thread as %+v", sub)
		}
		a.handle(rtm("thread_marked", map[string]any{"subscription": map[string]any{"type": "thread", "channel": "C1",
			"thread_ts": other, "last_read": late, "active": true}}))
		if sub, ok := a.S.ThreadSub("C1", other); ok {
			t.Errorf("thread_marked recorded an unknown thread as %+v: Slack's threadMarked sets only its last read", sub)
		}
	})

	// threadsManuallyMarkedUnread's origins (markOrigin): Mark unread records
	// where it came from; a failed one puts back the thread's earlier mark
	// (v4te's previousManualMark) or takes the thread out when it had none.
	// Activity's Mark as unread on a thread's item marks its thread
	// (markActivityItemAsUnread, 54V6: ACTIVITY_PAGE), not on a reaction's,
	// and a failure leaves it.
	t.Run("MarkedUnreadOriginsLikeSlack", func(t *testing.T) {
		a, f := testApp(t)
		ctx := context.Background()
		const root, r1, other = "1700000000.000100", "1700000060.000100", "1700000300.000100"
		f.reply["subscriptions.thread.mark"] = `{"ok":true}`
		if err := a.MarkThreadUnreadFrom(ctx, "C1", root, r1, MarkedInThreadsView); err != nil {
			t.Fatal(err)
		}
		if o := a.ThreadMarkedUnread("C1", root); o != MarkedInThreadsView {
			t.Fatalf("marked from %q, want %q", o, MarkedInThreadsView)
		}
		f.reply["subscriptions.thread.mark"] = `{"ok":false,"error":"internal_error"}`
		if err := a.MarkThreadUnreadFrom(ctx, "C1", root, r1, MarkedInThread); err == nil {
			t.Fatal("the failed mark returned no error")
		}
		if o := a.ThreadMarkedUnread("C1", root); o != MarkedInThreadsView {
			t.Errorf("after a failed mark the thread is marked from %q, want the earlier mark's %q", o, MarkedInThreadsView)
		}
		if err := a.MarkThreadUnreadFrom(ctx, "C1", other, other, MarkedInThread); err == nil {
			t.Fatal("the failed mark returned no error")
		}
		if o := a.ThreadMarkedUnread("C1", other); o != "" {
			t.Errorf("a failed first mark left the thread marked from %q", o)
		}
		f.reply["activity.markUnread"] = `{"ok":false,"error":"internal_error"}`
		_ = a.MarkActivityUnread(ctx, ActivityItem{Type: "thread_v2", Key: "k1", Channel: "C1", TS: r1, ThreadTS: other},
			ActivityItem{Type: "message_reaction", Key: "k2", Channel: "D1", TS: r1, ThreadTS: root})
		if o := a.ThreadMarkedUnread("C1", other); o != MarkedInActivity {
			t.Errorf("Activity's Mark as unread on a thread's item: marked from %q, want %q", o, MarkedInActivity)
		}
		if o := a.ThreadMarkedUnread("D1", root); o != "" {
			t.Errorf("a reaction's item marked its thread (%q)", o)
		}
		a.ForgetThreadMarkedUnread("C1", root)
		if o := a.ThreadMarkedUnread("C1", root); o != "" {
			t.Errorf("forgotten, the thread is still marked from %q", o)
		}
		a.ForgetThreadMarkedUnread("", "")
		if m := a.ThreadsMarkedUnread(); m != nil {
			t.Errorf("after clearing: %v", m)
		}
	})

	// client.counts' unread_count_by_channel, and fetchActivitiesForChannel's
	// request and getUnreadThreadsCountForMessage's counting (thread_v2 items
	// per thread ts; read items and reactions don't count).
	t.Run("ChannelUnreadThreads", func(t *testing.T) {
		a, f := testApp(t)
		c := &slack.Counts{}
		c.Threads.UnreadCountByChannel = map[string]int{"C1": 2}
		a.S.SetCounts(c)
		if n := a.ThreadsUnreadIn("C1"); n != 2 {
			t.Errorf("ThreadsUnreadIn(C1) = %d, want 2", n)
		}
		if n := a.ThreadsUnreadIn("C9"); n != 0 {
			t.Errorf("ThreadsUnreadIn(C9) = %d, want 0", n)
		}
		thread := func(key, ts string, unread bool) string {
			u := "false"
			if unread {
				u = "true"
			}
			return `{"key":"` + key + `","feed_ts":"1700000100.000000","is_unread":` + u + `,"item":{"type":"thread_v2","bundle_info":{"payload":{"thread_entry":{"channel_id":"C1","thread_ts":"` + ts + `","latest_ts":"1700000099.000100","unread_msg_count":3}}}}}`
		}
		f.reply["activity.feed"] = `{"ok":true,"items":[` + thread("t1", "1700000001.000100", true) + `,` + thread("t2", "1700000002.000100", false) + `,` +
			`{"key":"r1","is_unread":true,"item":{"type":"message_reaction","message":{"channel":"C1","ts":"1700000003.000100","thread_ts":"1700000003.000100"},"reaction":{"user":"U1","name":"tada"}}}],"response_metadata":{"next_cursor":""}}`
		f.reply["messages.list"] = `{"ok":true,"messages":{}}`
		got, err := a.ChannelUnreadThreads(context.Background(), "C1")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got["1700000001.000100"] != 1 {
			t.Errorf("unread threads %v, want only 1700000001.000100 once", got)
		}
		p := f.last("activity.feed")
		for k, want := range map[string]string{"channel_ids": "C1", "types": "thread_v2", "unread_only": "true", "mode": "chrono_unreads", "limit": "10"} {
			if v := p.Get(k); v != want {
				t.Errorf("activity.feed %s = %q, want %q", k, v, want)
			}
		}
	})
}
