package core

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// History rewritten on Slack's side (a bulk delete, retention): Slack
// tells the clients with channel_history_changed and with client.counts'
// history_invalid and updated, and the client lets go of what it cached
// (history_changed.go). Without them the deleted messages stayed in the
// cached history as ghosts, and the edited ones in their old text. The
// fake rewrites its history quietly and sends the event, or the counts.
// Synthetic data only.

// hcEnv is rtApp with ch's newest page cached, read forward after the
// connect (newHCEnv).
type hcEnv struct {
	t   *testing.T
	a   *App
	fs  *fakeslack.Server
	log *eventLog
	ch  string
	tss []string // ch's history on the fake, oldest first
}

// newHCEnv holds the socket's hello until boot's prefetch has read ch, one
// of the fake's unread channels, so the slow connect makes ch's window end
// stale and the first History reads it forward (reached_end.go catchUp), as
// when the prefetch beats the connect. It waits for that read: its
// conversations.history isn't the tests' to count. Left racing it, the
// read sometimes went out after a test had counted the calls before its
// own (TestCountsFirstAnswerIsBaseline: "the baseline counts read the
// history again (1 conversations.history)", full-test 45313234515). With
// HC_SLOW_CATCHUP set the read is that late every time (slowCatchUp).
func newHCEnv(t *testing.T) *hcEnv {
	t.Helper()
	var ch string
	var slow *slowCatchUp
	var wrap func(http.RoundTripper) http.RoundTripper
	if os.Getenv("HC_SLOW_CATCHUP") != "" {
		wrap = func(rt http.RoundTripper) http.RoundTripper {
			slow = &slowCatchUp{base: rt, release: make(chan struct{}), done: make(chan struct{})}
			return slow
		}
	}
	a, fs, l := rtAppHeld(t, func(a *App, fs *fakeslack.Server) bool {
		ch = fs.ChannelIDs()[1]
		return a.S.Timeline(ch) != nil
	}, wrap)
	e := &hcEnv{t: t, a: a, fs: fs, log: l, ch: ch}
	e.tss = fs.HistoryTS(e.ch)
	if len(e.tss) < 40 {
		t.Fatalf("%s has %d messages; the test needs 40", e.ch, len(e.tss))
	}
	if _, err := a.History(context.Background(), e.ch, ""); err != nil {
		t.Fatal(err)
	}
	if slow != nil {
		slow.armed.Store(true)
	}
	e.until("the connect's catch-up of the prefetched window", func() bool {
		_, _, stale := a.S.EndOf(e.ch)
		return !stale
	})
	return e
}

// slowCatchUp holds the first catch-up read (conversations.history from an
// oldest: reached_end.go catchUp) in the client's transport until the
// first client.counts call once armed (newHCEnv arms it after its History)
// or 300 ms, whichever comes first, and that counts call goes out once the
// read is answered: the read History starts reaches the fake after the
// test has counted the calls so far and before the counts that follow, as
// the catch-up's goroutine did on full-test 45313234515's loaded runner.
type slowCatchUp struct {
	base    http.RoundTripper
	armed   atomic.Bool
	held    atomic.Bool   // the first catch-up read came
	release chan struct{} // closed: it may go
	once    sync.Once
	done    chan struct{} // closed: it was answered
}

func (s *slowCatchUp) RoundTrip(r *http.Request) (*http.Response, error) {
	switch path.Base(r.URL.Path) {
	case "conversations.history":
		if catchUpRead(r) && s.held.CompareAndSwap(false, true) {
			select {
			case <-s.release:
			case <-time.After(300 * time.Millisecond):
			}
			defer close(s.done)
		}
	case "client.counts":
		if s.armed.Load() {
			s.once.Do(func() { close(s.release) })
			select {
			case <-s.done:
			case <-time.After(5 * time.Second):
			}
		}
	}
	return s.base.RoundTrip(r)
}

// catchUpRead reports whether r reads forward from an oldest, as only
// catchUp's conversations.history does.
func catchUpRead(r *http.Request) bool {
	if r.GetBody == nil {
		return false
	}
	body, err := r.GetBody()
	if err != nil {
		return false
	}
	defer body.Close()
	b, err := io.ReadAll(body)
	if err != nil {
		return false
	}
	f, err := url.ParseQuery(string(b))
	return err == nil && f.Get("oldest") != ""
}

// page is ch's newest page as History gives it.
func (e *hcEnv) page() []string {
	e.t.Helper()
	p, err := e.a.History(context.Background(), e.ch, "")
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for i := range p.Messages {
		out = append(out, p.Messages[i].TS)
	}
	return out
}

// ghosts is the ts among gone that tss holds.
func ghosts(tss, gone []string) []string {
	g := map[string]bool{}
	for _, ts := range gone {
		g[ts] = true
	}
	var out []string
	for _, ts := range tss {
		if g[ts] {
			out = append(out, ts)
		}
	}
	return out
}

// until polls cond for up to 10 s.
func (e *hcEnv) until(what string, cond func() bool) {
	e.t.Helper()
	for dl := time.Now().Add(10 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(dl) {
			e.t.Fatalf("timed out waiting for %s; events: %s", what, evTypes(e.log.all()))
		}
	}
}

// fence pushes a message into ch and waits for core's event of it:
// every event pushed before it was handled. (Not for the message in the
// store: with no history of ch cached, there's none to hold it.)
func (e *hcEnv) fence() {
	e.t.Helper()
	ts, ev := e.fs.PostQuiet(e.ch, e.fs.UserIDs()[3], "fence")
	e.fs.Push(ev)
	e.log.wait(e.t, "the fence message", func(evs []Event) bool {
		for _, x := range evs {
			if x.Type == "message" && x.Channel == e.ch && (x.TS == ts || x.Msg != nil && x.Msg.TS == ts) {
				return true
			}
		}
		return false
	})
}

// A channel_history_changed for a cached conversation: what was cached
// before its latest goes, so the deleted messages are no longer drawn,
// and the older pages come from Slack again, without them.
func TestHistoryChangedDropsCachedMessages(t *testing.T) {
	e := newHCEnv(t)
	n := len(e.tss)
	gone := append([]string(nil), e.tss[n-30:n-20]...)
	if g := ghosts(e.page(), gone); len(g) != len(gone) {
		t.Fatalf("control: the cached page holds %d of the 10 messages to delete", len(g))
	}
	if d := e.fs.DeleteQuiet(e.ch, gone...); d != len(gone) {
		t.Fatalf("control: the fake deleted %d of %d", d, len(gone))
	}
	e.fs.Push(fakeslack.HistoryChangedEvent("channel_history_changed", e.ch, e.tss[n-20], false))
	e.fence()
	if g := ghosts(e.page(), gone); len(g) > 0 {
		t.Errorf("after channel_history_changed the cached page still holds %d deleted messages (%v)", len(g), g)
	}
	// the older page, read again: from Slack, without them
	p := e.page()
	if len(p) == 0 {
		t.Fatal("the page is empty")
	}
	older, err := e.a.History(context.Background(), e.ch, p[0])
	if err != nil {
		t.Fatal(err)
	}
	var tss []string
	for i := range older.Messages {
		tss = append(tss, older.Messages[i].TS)
	}
	if g := ghosts(tss, gone); len(g) > 0 {
		t.Errorf("the older page holds %d deleted messages (%v)", len(g), g)
	}
}

// A thread of the conversation: its replies before the event's latest go
// with the rest, so a reply deleted on Slack's side leaves the thread.
func TestHistoryChangedDropsCachedReplies(t *testing.T) {
	e := newHCEnv(t)
	root := e.tss[len(e.tss)-5]
	user := e.fs.UserIDs()[2]
	var rs []string
	for i := 0; i < 6; i++ {
		rs = append(rs, e.fs.PostReplyQuiet(e.ch, root, user, fmt.Sprintf("synthetic reply %d", i)))
	}
	ctx := context.Background()
	sl, err := e.a.ThreadAt(ctx, e.ch, root, root)
	if err != nil {
		t.Fatal(err)
	}
	replies := func(sl ThreadSlice) []string {
		var out []string
		for i := range sl.Msgs {
			out = append(out, sl.Msgs[i].TS)
		}
		return out
	}
	if g := ghosts(replies(sl), rs[:2]); len(g) != 2 {
		t.Fatalf("control: the thread's slice holds %d of the 2 replies to delete (%v)", len(g), replies(sl))
	}
	for _, ts := range rs[:2] {
		if !e.fs.DeleteReplyQuiet(e.ch, root, ts) {
			t.Fatalf("control: the fake has no reply %s", ts)
		}
	}
	e.fs.Push(fakeslack.HistoryChangedEvent("channel_history_changed", e.ch, rs[2], false))
	e.fence()
	sl, err = e.a.ThreadAt(ctx, e.ch, root, root)
	if err != nil {
		t.Fatal(err)
	}
	if g := ghosts(replies(sl), rs[:2]); len(g) > 0 {
		t.Errorf("after channel_history_changed the thread still holds %d deleted replies (%v)", len(g), g)
	}
}

// The message subtype of the same name is no message: Slack's
// messageReceived ignores it.
func TestHistoryChangedSubtypeIsNoMessage(t *testing.T) {
	e := newHCEnv(t)
	ev := fakeslack.HistoryChangedEvent("channel_history_changed", e.ch, e.tss[0], true)
	e.fs.Push(ev)
	e.fence()
	if m, ok := e.a.S.Find(e.ch, ev["ts"].(string)); ok {
		t.Errorf("the channel_history_changed message subtype is a message in the history: %+v", m)
	}
}

// client.counts' history_invalid newer than the applied one purges the
// conversation's cached history: the newest page comes from Slack again,
// without what was deleted.
func TestCountsHistoryInvalidPurgesHistory(t *testing.T) {
	e := newHCEnv(t)
	n := len(e.tss)
	old := fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix())
	e.baseline(old)
	gone := append([]string(nil), e.tss[n-12:n-8]...)
	e.fs.DeleteQuiet(e.ch, gone...)
	now := time.Now().Unix()
	e.fs.SetMutationTimestamps(e.ch, fmt.Sprintf("%d.000100", now), fmt.Sprintf("%d.000100", now))
	e.a.refreshCounts(context.Background())
	if g := ghosts(e.page(), gone); len(g) > 0 {
		t.Errorf("after counts with a newer history_invalid the page still holds %d deleted messages (%v)", len(g), g)
	}
}

// client.counts' updated newer than the applied one marks the cached
// history stale: the next read draws it and reads it again, and the
// lists hear when the new copy is in ("history_caught_up").
func TestCountsUpdatedRereadsHistory(t *testing.T) {
	e := newHCEnv(t)
	ctx := context.Background()
	hi := fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix())
	// the applied timestamps, before anything changed
	e.fs.SetMutationTimestamps(e.ch, hi, hi)
	e.a.refreshCounts(ctx)
	e.page()
	// newHCEnv's own catch-up said history_caught_up already: only the
	// re-read's counts
	mark := len(e.log.all())
	target := e.tss[len(e.tss)-3]
	if !e.fs.EditQuiet(e.ch, target, "synthetic edited quietly") {
		t.Fatal("control: the fake has no such message")
	}
	e.fs.SetMutationTimestamps(e.ch, hi, fmt.Sprintf("%d.000100", time.Now().Unix()))
	e.a.refreshCounts(ctx)
	text := func() string {
		if m, ok := e.a.S.Find(e.ch, target); ok {
			return m.Text
		}
		return ""
	}
	e.until("the edited copy", func() bool {
		e.page() // a list reading the conversation
		return strings.Contains(text(), "edited quietly")
	})
	e.log.wait(t, "history_caught_up after the re-read", func(evs []Event) bool {
		for _, ev := range evs[mark:] {
			if ev.Type == "history_caught_up" && ev.Channel == e.ch {
				return true
			}
		}
		return false
	})
}

// The socket's own change advances the applied history_invalid: counts
// that report it afterwards purge nothing (the history the socket kept
// current stays).
func TestSocketHistoryChangeAdvancesHistoryInvalid(t *testing.T) {
	e := newHCEnv(t)
	ctx := context.Background()
	hi := fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix())
	e.fs.SetMutationTimestamps(e.ch, hi, hi)
	e.a.refreshCounts(ctx) // counts applied: the socket's changes advance the timestamps from now
	e.page()               // the first applied history_invalid purged it: cached again
	ev := fakeslack.HistoryChangedEvent("channel_history_changed", e.ch, e.tss[0], false)
	e.fs.Push(ev)
	e.fence()
	if e.a.S.Timeline(e.ch) == nil {
		t.Fatal("control: the history went at the event")
	}
	e.fs.SetMutationTimestamps(e.ch, ev["event_ts"].(string), hi)
	e.a.refreshCounts(ctx)
	if e.a.S.Timeline(e.ch) == nil {
		t.Error("counts reporting the history change the socket brought purged the history again")
	}
}

// baseline applies counts carrying hi as ch's history_invalid and
// updated (the first answer: taken as is), with ch's history cached.
func (e *hcEnv) baseline(hi string) {
	e.t.Helper()
	e.fs.SetMutationTimestamps(e.ch, hi, hi)
	e.a.refreshCounts(context.Background())
	if e.a.S.Timeline(e.ch) == nil {
		e.t.Fatal("the first counts with mutation timestamps purged the history")
	}
}

// The first counts since launch to carry a conversation's mutation
// timestamps are its baseline (Slack's persisted ones, the boot's
// conversations.view): the history just read stays.
func TestCountsFirstAnswerIsBaseline(t *testing.T) {
	e := newHCEnv(t)
	n := e.fs.CallCount("conversations.history")
	e.baseline(fmt.Sprintf("%d.000100", time.Now().Unix()))
	e.page()
	if m := e.fs.CallCount("conversations.history"); m != n {
		t.Errorf("the baseline counts read the history again (%d conversations.history)", m-n)
	}
}

// The applied value the socket advanced while a counts call was out
// stays: an answer older than it doesn't move it back, and the counts
// that report the socket's change purge nothing.
func TestCountsKeepNewerApplied(t *testing.T) {
	e := newHCEnv(t)
	ctx := context.Background()
	old := fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix())
	e.baseline(old)
	ev := fakeslack.HistoryChangedEvent("channel_history_changed", e.ch, e.tss[0], false)
	e.fs.Push(ev)
	e.fence()
	e.a.refreshCounts(ctx) // read before the change: the old values
	e.fs.SetMutationTimestamps(e.ch, ev["event_ts"].(string), old)
	e.a.refreshCounts(ctx)
	if e.a.S.Timeline(e.ch) == nil {
		t.Error("counts reporting the change the socket brought purged the history (an older answer moved the applied value back)")
	}
}

// The socket's message_deleted advances the applied history_invalid:
// the counts reporting it purge nothing.
func TestSocketDeleteAdvancesHistoryInvalid(t *testing.T) {
	e := newHCEnv(t)
	ctx := context.Background()
	e.baseline(fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix()))
	target := e.tss[len(e.tss)-2]
	e.fs.DeleteQuiet(e.ch, target)
	evTS := fmt.Sprintf("%d.000200", time.Now().Unix())
	e.fs.Push(map[string]any{"type": "message", "subtype": "message_deleted", "channel": e.ch, "deleted_ts": target, "ts": evTS, "event_ts": evTS})
	e.fence()
	e.fs.SetMutationTimestamps(e.ch, evTS, evTS)
	e.a.refreshCounts(ctx)
	if e.a.S.Timeline(e.ch) == nil {
		t.Error("counts reporting the deletion the socket brought purged the history")
	}
}

// A fast reconnect fetches no counts (fetchAndApplyReconnectCounts: the
// socket replays what it missed), and counts are applied at once.
func TestFastReconnectFetchesNoCounts(t *testing.T) {
	e := newHCEnv(t)
	// a fast reconnect resumes at a reconnect_url the gateway sent
	e.fs.SendReconnectURLs(100 * time.Millisecond)
	t.Cleanup(func() { e.fs.SendReconnectURLs(0) })
	time.Sleep(400 * time.Millisecond)
	n := e.fs.CallCount("client.counts")
	e.fs.DropSockets()
	e.log.wait(t, "a fast reconnect", func(evs []Event) bool {
		for _, ev := range evs {
			if ev.Type == "connection" && ev.Connected && ev.Fast {
				return true
			}
		}
		return false
	})
	time.Sleep(500 * time.Millisecond)
	if m := e.fs.CallCount("client.counts"); m != n {
		t.Errorf("a fast reconnect fetched client.counts %d times", m-n)
	}
	h := e.a.histMuts()
	h.mu.Lock()
	applied := h.applied
	h.mu.Unlock()
	if !applied {
		t.Error("after a fast reconnect counts aren't applied: the socket's changes don't advance the timestamps")
	}
}

// A stale mark (the counts' updated) is cleared by any newest-page read
// of the conversation begun after it, not only by the stale read.
func TestFreshReadClearsStale(t *testing.T) {
	e := newHCEnv(t)
	ctx := context.Background()
	other := e.fs.ChannelIDs()[2]
	old := fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix())
	e.baseline(old)
	if _, err := e.a.History(ctx, other, ""); err != nil { // another conversation open: ch's read waits for a list
		t.Fatal(err)
	}
	e.fs.SetMutationTimestamps(e.ch, old, fmt.Sprintf("%d.000100", time.Now().Unix()))
	e.a.refreshCounts(ctx)
	if !e.a.historyStale(e.ch) {
		t.Fatal("control: the newer updated didn't mark the history stale")
	}
	if _, err := e.a.Refresh(ctx, e.ch); err != nil {
		t.Fatal(err)
	}
	if e.a.historyStale(e.ch) {
		t.Error("a newest-page read after the mark left it stale")
	}
}

// What only this client has survives a history change (the
// history-changed review's blocker): a send that failed is the only copy
// of its text (restoreSend refills only an empty composer), and a purge
// or a truncation let it go with the cached history, its row and its
// Retry gone the moment the network came back. Synthetic data only.

// failedSend sends text into ch with chat.postMessage failing, and
// returns the failed copy's ts.
func (e *hcEnv) failedSend(text string) string {
	e.t.Helper()
	e.fs.SetFault("chat.postMessage", fakeslack.Fault{Error: "internal_error"})
	if _, err := e.a.Send(context.Background(), SendOpts{Channel: e.ch, Text: text}); err == nil {
		e.t.Fatal("control: the send didn't fail")
	}
	e.fs.SetFault("chat.postMessage", fakeslack.Fault{})
	ts := e.failedIn(text)
	if ts == "" {
		e.t.Fatal("control: no failed copy in the history")
	}
	return ts
}

// failedIn is the ts of the failed copy with text in ch's newest page
// ("" for none).
func (e *hcEnv) failedIn(text string) string {
	e.t.Helper()
	p, err := e.a.History(context.Background(), e.ch, "")
	if err != nil {
		e.t.Fatal(err)
	}
	for i := range p.Messages {
		if m := &p.Messages[i]; m.Text == text && m.Failed {
			return m.TS
		}
	}
	return ""
}

// Synthetic fixtures only.

// Boot's prefetch loads unread conversations three at a time. One queued
// behind the other three must not refetch a channel opened (History) while
// it waited: its page, read from Slack after the open, replaced the cached
// one and wiped a message sent in between
// (TestRealtimeSendEchoOneMessage/echo_before_reply, CI 2026-11-11).
func TestPrefetchSkipsLoadedWhileQueued(t *testing.T) {
	a, fs := canvasApp(t)
	ctx := context.Background()
	// boot's own prefetch first: every unread conversation loaded
	waitForms(t, "boot's prefetch", 1, func() int {
		var unread []string
		a.S.RLock()
		for id, e := range a.S.Counts {
			if _, ok := a.S.Convs[id]; ok && (e.HasUnreads || e.MentionCount > 0) && !a.S.Muted[id] {
				unread = append(unread, id)
			}
		}
		a.S.RUnlock()
		for _, id := range unread {
			if a.S.Timeline(id) == nil {
				return 0
			}
		}
		return 1
	})
	// four read channels turn unread: three with mentions go first and are
	// held at the fake, the fourth queues behind them
	held := []string{"C0FAKE00002", "C0FAKE00003", "C0FAKE00004"}
	target := "C0FAKE00005"
	a.S.Lock()
	for i, id := range append(append([]string(nil), held...), target) {
		if _, ok := a.S.Convs[id]; !ok {
			a.S.Unlock()
			t.Fatalf("%s isn't a member channel", id)
		}
		a.S.Counts[id] = &slack.CountEntry{ID: id, HasUnreads: true, MentionCount: 3 - i, LastRead: "1762400000.000000", Latest: "1762516800.000000"}
	}
	a.S.Unlock()
	for _, id := range append(append([]string(nil), held...), target) {
		if a.S.Timeline(id) != nil {
			t.Fatalf("%s already loaded", id)
		}
	}
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	var mu sync.Mutex
	calls := map[string]int{}
	var holding atomic.Int32
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "conversations.history" {
			return nil, false
		}
		ch := f.Get("channel")
		mu.Lock()
		calls[ch]++
		mu.Unlock()
		for _, h := range held {
			if ch == h {
				holding.Add(1)
				<-gate
			}
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetHook(nil) })

	done := make(chan struct{})
	go func() { defer close(done); a.prefetch(ctx) }()
	// three fetches held: the loop has seen the target unloaded and waits
	// for a slot
	waitForms(t, "the held fetches", 3, func() int { return int(holding.Load()) })
	if _, err := a.History(ctx, target, ""); err != nil {
		t.Fatal(err)
	}
	text := "sent while the prefetch waited"
	if _, err := a.Send(ctx, SendOpts{Channel: target, Text: text}); err != nil {
		t.Fatal(err)
	}
	release()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("prefetch never finished")
	}
	mu.Lock()
	n := calls[target]
	mu.Unlock()
	if n != 1 {
		t.Errorf("%s history fetched %d times, want 1 (History's)", target, n)
	}
	if got := countWhere(timelineOf(a, target), func(m *slack.Message) bool { return m.Text == text }); got != 1 {
		t.Errorf("%d copies of the message sent after the open, want 1", got)
	}
}

func TestHistory(t *testing.T) {
	// With no socket (realtime off), the viewer's own delete advances the
	// applied history_invalid: the counts that carry it purge nothing.
	t.Run("OwnDeleteAdvancesWithoutSocket", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { fs.Close() })
		a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
		t.Cleanup(a.Shutdown)
		ctx := context.Background()
		if err := a.Boot(ctx); err != nil {
			t.Fatal(err)
		}
		ch := fs.ChannelIDs()[1]
		if _, err := a.History(ctx, ch, ""); err != nil {
			t.Fatal(err)
		}
		old := fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix())
		fs.SetMutationTimestamps(ch, old, old)
		a.refreshCounts(ctx)
		tss := fs.HistoryTS(ch)
		if err := a.Delete(ctx, ch, tss[len(tss)-2]); err != nil {
			t.Fatal(err)
		}
		fs.SetMutationTimestamps(ch, fmt.Sprintf("%d.000100", time.Now().Unix()), old)
		a.refreshCounts(ctx)
		if a.S.Timeline(ch) == nil {
			t.Error("with no socket, counts carrying the viewer's own delete purged the history")
		}
	})

	// client.counts' newer history_invalid purges the conversation: the
	// failed send stays, failed (its Retry), and the newest page read again
	// comes in around it.
	t.Run("CountsPurgeKeepsFailedSend", func(t *testing.T) {
		e := newHCEnv(t)
		ctx := context.Background()
		const text = "synthetic: mine, it failed before the purge"
		e.failedSend(text)
		old := fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix())
		e.fs.SetMutationTimestamps(e.ch, old, old)
		e.a.refreshCounts(ctx)
		e.fs.SetMutationTimestamps(e.ch, fmt.Sprintf("%d.000100", time.Now().Unix()), old)
		e.a.refreshCounts(ctx)
		if e.failedIn(text) == "" {
			t.Fatal("after the counts' purge the failed send is gone")
		}
		newest := e.tss[len(e.tss)-1]
		e.until("the newest page around the failed send", func() bool {
			for _, ts := range e.page() {
				if ts == newest {
					return e.failedIn(text) != ""
				}
			}
			return false
		})
	})

	// A cached channel's History doesn't wait for the header's side reads:
	// with edge users/counts held back, the page comes at once, the count
	// isn't known yet, and when users/counts answers a "member_count" event
	// carries the conversation with its count (the header repaints on it).
	t.Run("CachedSkipsMemberCountWait", func(t *testing.T) {
		a, f := testApp(t)
		hold := make(chan struct{})
		var once sync.Once
		release := func() { once.Do(func() { close(hold) }) }
		t.Cleanup(release) // before the fake server's Close, which waits for the held call
		f.mu.Lock()
		f.reply["counts"] = `{"ok":true,"counts":{"people":42,"members":42,"apps":0,"guests":1}}`
		f.hooks["counts"] = func(url.Values) { <-hold }
		f.mu.Unlock()
		a.S.SetLatest("C1", []slack.Message{{TS: "1.000001", User: "U1", Text: "a"}, {TS: "1.000002", User: "U2", Text: "b"}}, false)
		evs, stop := a.Subscribe()
		defer stop()

		type result struct {
			p   Page
			err error
		}
		done := make(chan result, 1)
		go func() {
			p, err := a.History(context.Background(), "C1", "")
			done <- result{p, err}
		}()
		select {
		case r := <-done:
			if r.err != nil || len(r.p.Messages) != 2 {
				t.Fatalf("history: %+v %v", r.p, r.err)
			}
		case <-time.After(3 * time.Second):
			release()
			t.Fatal("a cached History waited for users/counts")
		}
		if n, ok := a.MemberCountCached("C1"); ok {
			t.Fatalf("count %d before users/counts answered", n)
		}
		called := func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, m := range f.calls {
				if m == "counts" {
					return true
				}
			}
			return false
		}
		for deadline := time.Now().Add(2 * time.Second); !called(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("no users/counts read for the header")
			}
		}

		release()
		ev := next(t, evs, "member_count")
		if ev.Channel != "C1" || ev.Conv == nil || ev.Conv.NumMembers != 42 {
			t.Fatalf("member_count event: %+v (conv %+v)", ev, ev.Conv)
		}
		if c, _ := a.Conv("C1"); c.NumMembers != 42 {
			t.Errorf("Conv(C1).NumMembers = %d, want users/counts' 42", c.NumMembers)
		}
		if g := a.GuestCountCached("C1"); g != 1 {
			t.Errorf("guests %d, want 1", g)
		}

		// known now: the next open starts no read, and a read that brings the
		// same count announces nothing
		n := 0
		f.mu.Lock()
		for _, m := range f.calls {
			if m == "counts" {
				n++
			}
		}
		f.mu.Unlock()
		if _, err := a.History(context.Background(), "C1", ""); err != nil {
			t.Fatal(err)
		}
		a.loadMemberCount(context.Background(), "C1")
		f.mu.Lock()
		m := 0
		for _, c := range f.calls {
			if c == "counts" {
				m++
			}
		}
		f.mu.Unlock()
		if m != n+1 {
			t.Errorf("%d users/counts reads after the count was known, want only the explicit one", m-n)
		}
		quiet := time.After(150 * time.Millisecond)
	drain:
		for {
			select {
			case ev := <-evs:
				if ev.Type == "member_count" {
					t.Errorf("an unchanged count was announced: %+v", ev)
				}
			case <-quiet:
				break drain
			}
		}
		a.Shutdown() // waits for the side reads
	})

	// Shutdown waits for a side read History left running, and no new one
	// starts once the session is over.
	t.Run("SideReadsEndWithTheSession", func(t *testing.T) {
		a, f := testApp(t)
		started := make(chan struct{})
		var once sync.Once
		f.mu.Lock()
		f.hooks["counts"] = func(url.Values) { once.Do(func() { close(started) }) }
		f.mu.Unlock()
		a.S.SetLatest("C1", []slack.Message{{TS: "1.000001", User: "U1", Text: "a"}}, false)
		if _, err := a.History(context.Background(), "C1", ""); err != nil {
			t.Fatal(err)
		}
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("no side read started")
		}
		a.Shutdown()
		if !a.side.done {
			t.Error("Shutdown left side reads open")
		}
		if count, conv := a.historySide("C1"); count != nil || conv != nil {
			t.Error("a side read started after Shutdown")
		}
	})

	// A caller that joins a member-count read in flight waits only as long as
	// its own ctx allows (a send's @channel check has 10 s), and the side
	// reads Close waits for end when the session's context does, whoever owns
	// the read they joined.
	t.Run("MemberCountWaitersKeepTheirContext", func(t *testing.T) {
		a, f := testApp(t)
		hold := make(chan struct{})
		var once sync.Once
		release := func() { once.Do(func() { close(hold) }) }
		t.Cleanup(release)
		f.mu.Lock()
		f.reply["counts"] = `{"ok":true,"counts":{"people":7,"members":7}}`
		f.hooks["counts"] = func(url.Values) { <-hold }
		f.mu.Unlock()
		owner := make(chan struct{})
		go func() { // a caller without a deadline owns the read (a popup's)
			defer close(owner)
			a.loadMemberCount(context.Background(), "C1")
		}()
		for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			a.mu.Lock()
			_, out := a.inflight["mc:C1"]
			a.mu.Unlock()
			if out {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the owner's users/counts read never started")
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		joined := make(chan struct{})
		go func() {
			defer close(joined)
			a.loadMemberCount(ctx, "C1")
		}()
		select {
		case <-joined:
		case <-time.After(3 * time.Second):
			release()
			<-joined
			<-owner
			t.Fatal("a joining caller with a 150 ms context waited for another caller's read")
		}
		if _, ok := a.MemberCountCached("C1"); ok {
			t.Error("the count is known before users/counts answered")
		}

		// History's side read joins the same read; sign-out cancels the
		// session's context and Close returns without the owner's answer
		a.S.SetLatest("C1", []slack.Message{{TS: "1.000001", User: "U1", Text: "a"}}, false)
		if _, err := a.History(context.Background(), "C1", ""); err != nil {
			t.Fatal(err)
		}
		a.StopTraffic()
		closed := make(chan struct{})
		go func() {
			defer close(closed)
			_ = a.Close()
		}()
		select {
		case <-closed:
		case <-time.After(3 * time.Second):
			release()
			<-closed
			t.Fatal("Close waited for another caller's users/counts read")
		}
		release()
		<-owner
	})

	// The sidebar's press prefetch only fills the store: the conversation on
	// screen (watch, what the poll refetches and typing's lookups read) stays
	// the open one, and the open's History then reads the page from memory.
	t.Run("PrefetchHistoryLeavesTheOpenConversation", func(t *testing.T) {
		a, f := testApp(t)
		a.S.PutConv(slack.Conversation{ID: "C2", Name: "random", IsChannel: true, IsMember: true})
		f.mu.Lock()
		f.reply["conversations.history"] = `{"ok":true,"messages":[{"ts":"7.000001","user":"U2","text":"hi"}],"has_more":false}`
		f.mu.Unlock()
		a.S.SetLatest("C1", []slack.Message{{TS: "1.000001", User: "U1", Text: "a"}}, false)
		if _, err := a.History(context.Background(), "C1", ""); err != nil {
			t.Fatal(err)
		}
		if !a.PrefetchHistory("C2") {
			t.Fatal("no prefetch for a conversation without a page")
		}
		for deadline := time.Now().Add(3 * time.Second); a.S.Timeline("C2") == nil; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the prefetch never filled C2's page")
			}
		}
		if !a.watching("C1", "") || a.watching("C2", "") {
			a.mu.Lock()
			w := a.watchCh
			a.mu.Unlock()
			t.Errorf("the prefetch moved the conversation on screen to %q", w)
		}
		if a.PrefetchHistory("C2") {
			t.Error("a second prefetch for a page core holds")
		}
		reads := func() int {
			f.mu.Lock()
			defer f.mu.Unlock()
			n := 0
			for _, m := range f.calls {
				if m == "conversations.history" {
					n++
				}
			}
			return n
		}
		before := reads()
		if p, err := a.History(context.Background(), "C2", ""); err != nil || len(p.Messages) != 1 {
			t.Fatalf("history after the prefetch: %+v %v", p, err)
		}
		if n := reads(); n != before {
			t.Errorf("History read C2 again after the prefetch (%d → %d)", before, n)
		}
		a.Shutdown()
	})

	// Close returns promptly while a view's History is slow: the press
	// prefetch skips a conversation whose history is loading (d7's loading)
	// instead of joining the view's read, and History's side read that joined
	// a lookup another caller owns (a popup's, with no deadline) stops waiting
	// when sign-out cancels core's background context.
	t.Run("CloseDoesNotWaitOnSlowReads", func(t *testing.T) {
		a, f := testApp(t)
		hold := make(chan struct{})
		var once sync.Once
		release := func() { once.Do(func() { close(hold) }) }
		t.Cleanup(release)
		f.mu.Lock()
		f.reply["conversations.history"] = `{"ok":true,"messages":[{"ts":"7.000001","user":"U2","text":"hi"}],"has_more":false}`
		f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"D9","is_im":true,"user":"U2"}}`
		f.hooks["conversations.history"] = func(url.Values) { <-hold }
		f.hooks["conversations.info"] = func(url.Values) { <-hold }
		f.mu.Unlock()
		a.S.PutConv(slack.Conversation{ID: "C2", Name: "random", IsChannel: true, IsMember: true})
		inflight := func(key string) {
			t.Helper()
			for deadline := time.Now().Add(3 * time.Second); !a.inFlight(key); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("%s never went out", key)
				}
			}
		}
		var wg sync.WaitGroup
		defer wg.Wait()
		defer release()
		wg.Add(2)
		go func() { // a view's History, under the view's own 45 s context
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			_, _ = a.History(ctx, "C2", "")
		}()
		inflight("h:C2")
		if a.PrefetchHistory("C2") {
			t.Error("a press prefetched a conversation whose history is loading")
		}
		go func() { // a popup's lookup with no deadline
			defer wg.Done()
			a.ResolveConv(context.Background(), "D9")
		}()
		inflight("ci:D9")
		a.S.SetLatest("D9", []slack.Message{{TS: "1.000001", User: "U2", Text: "a"}}, false)
		if _, err := a.History(context.Background(), "D9", ""); err != nil { // cached: its side read joins the lookup
			t.Fatal(err)
		}
		a.StopTraffic()
		closed := make(chan struct{})
		go func() {
			defer close(closed)
			_ = a.Close()
		}()
		select {
		case <-closed:
		case <-time.After(3 * time.Second):
			release()
			<-closed
			t.Fatal("Close waited for reads another caller owns")
		}
	})
}

// A channel_history_changed past the failed send: it stays, failed.
func TestHistoryChangedKeepsFailedSend(t *testing.T) {
	e := newHCEnv(t)
	const text = "synthetic: mine, it failed before the change"
	e.failedSend(text)
	latest := fmt.Sprintf("%d.000100", time.Now().Add(time.Minute).Unix())
	e.fs.Push(fakeslack.HistoryChangedEvent("channel_history_changed", e.ch, latest, false))
	e.fence()
	if e.failedIn(text) == "" {
		t.Fatal("after channel_history_changed the failed send is gone")
	}
}
