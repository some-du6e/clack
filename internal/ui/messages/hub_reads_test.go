package messages

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// hubReadsPage is a channel's newest page: ten messages, oldest first.
func hubReadsPage(ch string) []core.Message {
	var page []core.Message
	for i := 0; i < 10; i++ {
		page = append(page, core.Message{TS: fmt.Sprintf("1762500%03d.000100", 10+i), Channel: ch, Text: fmt.Sprintf("synthetic %d", i)})
	}
	return page
}

// hubReadsEnv is a hub with no core, holding the channel ch's model, its
// newest page loaded and older history beyond it (hasMore).
func hubReadsEnv(ch string) (*hub, *model) {
	hb := &hub{chans: map[string]*model{}, thread: map[string]*model{}}
	m := &model{ch: ch, typing: map[string]typingEntry{}}
	m.setAll(hubReadsPage(ch))
	m.hasMore, m.loaded = true, true
	hb.chans[ch] = m
	return hb, m
}

func hubTSs(m *model) []string {
	out := make([]string, len(m.msgs))
	for i := range m.msgs {
		out[i] = m.msgs[i].m.TS
	}
	return out
}

// A revision of an old message the channel list never loaded (an Activity
// or Saved row's copy read again, a Threads root, a refetch: core
// announces each as an "update") changes it where a list holds it and
// nowhere else: the open channel's list doesn't take it in above its
// oldest loaded message, which would skip the history between at the
// next load-older (its cursor is the oldest message) and draw a 3-day-old
// message right above today's. message_replied for such a root is the
// same. A message inside what the list loaded is taken as before.
func TestHubUpdateOutsideLoadedHistory(t *testing.T) {
	const ch = "C0HUBREAD1"
	hb, m := hubReadsEnv(ch)
	before := hubTSs(m)
	old := core.Message{TS: "1762300000.000100", Channel: ch, Text: "a synthetic message from three days ago, edited"}
	if hb.apply(core.Event{Type: "update", Channel: ch, TS: old.TS, Msg: &old}) {
		t.Error("the update of a message the list never loaded changed it")
	}
	root := core.Message{TS: "1762300100.000100", ThreadTS: "1762300100.000100", Channel: ch, Text: "an old synthetic root",
		ReplyCount: 3, LatestReply: "1762500999.000100"}
	hb.apply(core.Event{Type: "update", Channel: ch, TS: root.TS, Msg: &root}) // message_replied's
	if got := hubTSs(m); fmt.Sprint(got) != fmt.Sprint(before) {
		t.Fatalf("the list after updates of older messages: %v, want %v", got, before)
	}
	if m.msgs[0].m.TS != before[0] || !m.hasMore {
		t.Fatalf("load-older would read before %s (hasMore %v), want before %s", m.msgs[0].m.TS, m.hasMore, before[0])
	}
	// a message the list holds takes its revision
	held := m.msgs[3].m
	held.Text = "synthetic 3, edited"
	if !hb.apply(core.Event{Type: "update", Channel: ch, TS: held.TS, Msg: &held}) || m.msgs[3].m.Text != held.Text {
		t.Errorf("a held message's update: %q", m.msgs[3].m.Text)
	}
	// one inside the loaded range that it doesn't hold goes in
	in := core.Message{TS: "1762500012.500100", Channel: ch, Text: "a synthetic message the list missed"}
	if !hb.apply(core.Event{Type: "update", Channel: ch, TS: in.TS, Msg: &in}) || m.find(in.TS) < 0 {
		t.Error("the update of a message inside the loaded history stayed out")
	}
	// a list that loaded the whole history (no hasMore) holds every
	// message's place
	m.hasMore = false
	if !hb.apply(core.Event{Type: "update", Channel: ch, TS: old.TS, Msg: &old}) || m.find(old.TS) != 0 {
		t.Error("a list holding the whole history left out an older message's update")
	}
}

// After a whole eviction the model holds nothing and has loaded nothing:
// an update doesn't make a one-message list (drawn under the
// conversation's intro, hasMore false), and the next load's page decides
// what the list holds and whether older history exists.
func TestHubUpdateAfterWholeEviction(t *testing.T) {
	const ch = "C0HUBREAD2"
	hb, m := hubReadsEnv(ch)
	m.evict("")
	old := core.Message{TS: "1762300000.000100", Channel: ch, Text: "a synthetic message from three days ago, edited"}
	hb.apply(core.Event{Type: "update", Channel: ch, TS: old.TS, Msg: &old})
	if len(m.msgs) != 0 {
		t.Fatalf("an evicted model took an update in: %v", hubTSs(m))
	}
	// whatever an unloaded model holds, its first load's page and hasMore
	// win (ensureLoaded: takeLive, mergeNewest, keepLive)
	m.upsert(old, 1)
	m.loading = true
	live := m.takeLive()
	m.mergeNewest(hubReadsPage(ch), true)
	m.keepLive(live)
	m.loading, m.loaded = false, true
	if !m.hasMore || len(m.msgs) != 10 || m.find(old.TS) >= 0 {
		t.Fatalf("the first load after the eviction: %d msgs %v, hasMore %v; want the page, older history beyond it", len(m.msgs), hubTSs(m), m.hasMore)
	}
}

// An update that lands while the model's first load is out, of a message
// the model doesn't hold yet: the load's page takes it where it holds the
// message (its answer may predate the update), and nowhere else.
func TestHubUpdateDuringFirstLoad(t *testing.T) {
	const ch = "C0HUBREAD3"
	hb := &hub{chans: map[string]*model{}, thread: map[string]*model{}}
	m := &model{ch: ch, typing: map[string]typingEntry{}, loading: true}
	hb.chans[ch] = m
	page := hubReadsPage(ch)
	edited := page[4]
	edited.Text = "synthetic 4, edited"
	hb.apply(core.Event{Type: "update", Channel: ch, TS: edited.TS, Msg: &edited})
	old := core.Message{TS: "1762300000.000100", Channel: ch, Text: "a synthetic old message, edited"}
	hb.apply(core.Event{Type: "update", Channel: ch, TS: old.TS, Msg: &old})
	if len(m.msgs) != 0 {
		t.Fatalf("a model with nothing loaded took updates in: %v", hubTSs(m))
	}
	live := m.takeLive()
	m.mergeNewest(page, true)
	m.keepLive(live)
	m.loading, m.loaded = false, true
	if i := m.find(edited.TS); i < 0 || m.msgs[i].m.Text != edited.Text {
		t.Errorf("the page's copy of the message edited while it was out: %+v", m.msgs[max(i, 0)].m)
	}
	if m.find(old.TS) >= 0 || len(m.msgs) != 10 {
		t.Errorf("the load kept an update of a message outside its page: %v", hubTSs(m))
	}
}

// A send that failed long ago and is kept at the top of the list (older
// than the page from Slack: msg-latency keeps unconfirmed sends whatever
// the page's range) doesn't widen what the list loaded: the range starts
// at its oldest message from Slack, where load-older reads from, so an
// update of a message between the two stays out.
func TestHubUpdateAfterLocalCopyAtTop(t *testing.T) {
	const ch = "C0HUBREAD4"
	hb, m := hubReadsEnv(ch)
	m.upsert(core.Message{TS: "1762200000.000100", Channel: ch, Text: "a synthetic send that failed", Failed: true}, 1)
	before := hubTSs(m)
	between := core.Message{TS: "1762300000.000100", Channel: ch, Text: "an older synthetic message, edited"}
	hb.apply(core.Event{Type: "update", Channel: ch, TS: between.TS, Msg: &between})
	if got := hubTSs(m); fmt.Sprint(got) != fmt.Sprint(before) {
		t.Fatalf("the list after an update between a kept failed send and the page: %v, want %v", got, before)
	}
}

// An answer that starts the list over (msg-latency's takeNewest, the
// window started again at a page past a gap) takes back none of what the
// events changed during its load that it doesn't hold and that is older
// than its range: those messages are from before the gap. A message newer
// than the answer goes in as before.
func TestHubKeepLiveAfterStartOver(t *testing.T) {
	const ch = "C0HUBREAD5"
	_, m := hubReadsEnv(ch)
	m.loading = true
	pre := m.msgs[2].m
	pre.Text += ", reacted"
	m.upsert(pre, 1)
	m.noteLive(pre.TS, false)
	late := core.Message{TS: "1762900000.000100", Channel: ch, Text: "a synthetic message posted during the load"}
	m.upsert(late, 1)
	m.noteLive(late.TS, false)
	live := m.takeLive()
	var fresh []core.Message
	for i := 0; i < 5; i++ {
		fresh = append(fresh, core.Message{TS: fmt.Sprintf("1762800%03d.000100", i), Channel: ch, Text: fmt.Sprintf("after the gap %d", i)})
	}
	m.setAll(fresh) // takeNewest's start-over
	m.hasMore = true
	m.keepLive(live)
	m.loading = false
	if m.find(pre.TS) >= 0 {
		t.Errorf("a pre-gap message noted during the load came back above the new page: %v", hubTSs(m))
	}
	if m.find(late.TS) < 0 {
		t.Errorf("a message posted during the load stayed out: %v", hubTSs(m))
	}
}

// A message_changed of a message older than core's window (a vote on a
// poll 80 messages back, a root's reply count after a reply's deletion)
// stays out of the window, so the open list, loading again from it, keeps
// its oldest message and load-older's cursor.
func TestHubReloadKeepsRangeAfterOldChange(t *testing.T) {
	app, _ := newTestApp(t)
	const ch = "C0HUBOLD01"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "old-changes", IsChannel: true, IsMember: true, NumMembers: 3})
	var page []slack.Message
	for i := 0; i < 10; i++ {
		page = append(page, slack.Message{Type: "message", TS: fmt.Sprintf("1762500%03d.000100", 10+i), User: "UALICE", Text: fmt.Sprintf("synthetic %d", i)})
	}
	app.S.SetLatest(ch, page, true)
	old := slack.Message{Type: "message", TS: "1762300000.000100", User: "UBOB", Text: "votes: 1"}
	app.S.PutFetched(ch, []slack.Message{old}, app.S.LiveSeq()) // Activity's copy
	hb := hubFor(coreHost{app: app, th: theme.New(false)})
	m := hb.channel(ch)
	load := func() {
		t.Helper()
		m.mu.Lock()
		m.fetched = time.Time{}
		m.mu.Unlock()
		hb.ensureLoaded(m)
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			m.mu.Lock()
			done := m.loaded && !m.loading
			m.mu.Unlock()
			if done {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("the list never loaded")
			}
		}
	}
	load()
	m.mu.Lock()
	first := m.msgs[0].m.TS
	m.mu.Unlock()
	edited := old
	edited.Text = "votes: 2"
	raw, _ := json.Marshal(map[string]any{"type": "message", "subtype": "message_changed", "hidden": true, "channel": ch,
		"ts": "1762500100.000100", "message": edited, "previous_message": old})
	app.Inject(slack.Event{Type: "message", Subtype: "message_changed", Channel: json.RawMessage(`"` + ch + `"`), Raw: raw})
	if w := app.S.Timeline(ch); w == nil || w.Msgs[0].TS != page[0].TS {
		t.Errorf("core's window after the change starts at %v, want %s", w.Msgs[0].TS, page[0].TS)
	}
	load()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.msgs[0].m.TS != first || !m.hasMore || m.find(old.TS) >= 0 {
		t.Fatalf("the list loaded again from %s (hasMore %v, holds the old message %v); load-older would read before it, want %s",
			m.msgs[0].m.TS, m.hasMore, m.find(old.TS) >= 0, first)
	}
}

// The lists' side of a history rewritten on Slack's side
// (hub_history_changed.go): a load out across the change doesn't bring
// what went back, and an open inline edit survives the purge. Core's
// side is played here as core plays it (store TruncateHistoryBefore and
// DropHistory, then the events). Synthetic history on the fake.

// hcLoading reports whether the list's model has a load out.
func (e *winEnv) hcLoading() bool {
	m := e.v.s.m
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loading
}

func hcHas(tss []string, ts string) bool {
	for _, x := range tss {
		if x == ts {
			return true
		}
	}
	return false
}

func TestHistoryChangeAcrossMultipleCuts(t *testing.T) {
	for _, tc := range []struct {
		first, second string
		kept          int
	}{
		{"3.000000", "2.000000", 1},
		{"2.000000", "3.000000", 1},
		{"", "2.000000", 0},
		{"2.000000", "", 0},
	} {
		m := &model{loading: true}
		hb := &hub{chans: map[string]*model{"C1": m}}
		hb.historyChanged("C1", tc.first)
		hb.historyChanged("C1", tc.second)
		m.setAll([]core.Message{{TS: "2.000000"}, {TS: "3.000000"}})
		m.applyCut()
		if len(m.msgs) != tc.kept || (tc.kept == 1 && m.msgs[0].m.TS != "3.000000") || m.cutSet {
			t.Errorf("cuts %q then %q left %d messages, pending=%v", tc.first, tc.second, len(m.msgs), m.cutSet)
		}
	}
}

// A newest-page load that read core's cached history before the change
// and lands after it: the messages before the change don't come back
// (mergeNewest kept everything older than the page's first for good).
func TestHistoryChangeAcrossALoad(t *testing.T) {
	const ch = "C0HCRACE01"
	e, fs := guardEnv(t, ch, nil, nil)
	loaded := e.v.LoadedTS()
	n := len(loaded)
	if n < 30 {
		t.Fatalf("control: the list holds %d messages", n)
	}
	gone, latest := append([]string(nil), loaded[n-25:n-15]...), loaded[n-15]
	release := HoldLoad(ch, "")
	defer release()
	e.v.s.hb.refresh(e.v.s.m) // a reload out: its answer is core's history as it is now
	e.await(t, "the reload out", func() bool { return e.hcLoading() })
	time.Sleep(100 * time.Millisecond) // its answer read (HoldLoad holds it once it's in)
	fs.DeleteQuiet(ch, gone...)
	app := e.h.app
	for _, g := range app.S.TruncateHistoryBefore(ch, latest, nil) {
		ts := g.Oldest
		if g.Whole {
			ts = ""
		}
		e.v.s.hb.apply(core.Event{Type: "evicted", Channel: g.Channel, ThreadTS: g.Thread, TS: ts})
	}
	e.v.s.hb.apply(core.Event{Type: "history_changed", Channel: ch, TS: latest})
	release()
	e.await(t, "the reload landed", func() bool { return !e.hcLoading() })
	for k := 0; k < 5; k++ {
		e.rt.frame()
	}
	var ghosts []string
	for _, ts := range e.v.LoadedTS() {
		if hcHas(gone, ts) {
			ghosts = append(ghosts, ts)
		}
	}
	if len(ghosts) > 0 {
		t.Errorf("the load out across the change brought back %d messages from before it (%v)", len(ghosts), ghosts)
	}
	if !hcHas(e.v.LoadedTS(), loaded[n-1]) {
		t.Errorf("the newest message went with the history before the change")
	}
}

// An inline edit open with text typed when core purges the conversation
// (counts' newer history_invalid): its row comes back with the newest
// page, and the editor with it, the text kept (keepEdit).
func TestHistoryPurgeKeepsTheInlineEdit(t *testing.T) {
	const ch = "C0HCEDIT01"
	e, _ := guardEnv(t, ch, func(i int) bool { return i == 235 }, nil)
	mine := e.tss[235]
	e.v.Edit(mine)
	e.await(t, "the editor", func() bool {
		ed := e.v.EditComposer()
		return ed != nil && strings.Contains(ed.DocText(), "note 235")
	})
	ed := e.v.EditComposer()
	ed.InsertText(" and more")
	want := ed.DocText()
	app := e.h.app
	for _, g := range app.S.DropHistory(ch, nil) {
		e.v.s.hb.apply(core.Event{Type: "evicted", Channel: g.Channel, ThreadTS: g.Thread})
	}
	e.v.s.hb.apply(core.Event{Type: "history_changed", Channel: ch})
	e.await(t, "the newest page again, with the edited message", func() bool { return e.drawn(e.newest()) && hcHas(e.v.LoadedTS(), mine) })
	e.frames(200 * time.Millisecond)
	got := e.v.EditComposer()
	if got == nil {
		t.Fatalf("after the purge the inline edit is gone: %s", e.state())
	}
	if got.DocText() != want {
		t.Errorf("after the purge the editor holds %q, want %q", got.DocText(), want)
	}
}

// historyCalls opens a channel whose history fails with code, draws frames
// for d (like a window repainting on every invalidate), and counts the
// conversations.history requests.
func historyCalls(t *testing.T, code string, d time.Duration, during func(v *ChannelView)) (int, *ChannelView) {
	n, v, _ := historyCallsAPI(t, code, d, during)
	return n, v
}

func historyCallsAPI(t *testing.T, code string, d time.Duration, during func(v *ChannelView)) (int, *ChannelView, *fakeSlack) {
	app, api := newTestApp(t)
	api.mu.Lock()
	api.fail["conversations.history"] = code
	api.mu.Unlock()
	v := NewChannelView(coreHost{app: app, th: theme.New(false)}, tEmpty)
	v.Preview = true
	f := frameFn(v)
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		f()
		if during != nil {
			during(v)
		}
		time.Sleep(16 * time.Millisecond)
	}
	return len(api.called("conversations.history")), v, api
}

// How a failed history load is retried, or not.
func TestHistoryRetry(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"backoff", testHistoryFailureBacksOff},
		{"auth failure", testHistoryAuthFailureStops},
		{"auth_failed event", testAuthFailedEventStops},
		{"reconnect", testHistoryRetriesOnReconnect},
	} {
		t.Run(c.name, c.run)
	}
}

// A failing load backs off (1 s, 2 s, 4 s …) instead of refetching every
// frame: at most 3 requests in 3.5 s (0 s, 1 s, 3 s), not ~3 a second.
func testHistoryFailureBacksOff(t *testing.T) {
	n, v := historyCalls(t, "fatal_error", 3500*time.Millisecond, nil)
	t.Logf("conversations.history: %d calls in 3.5 s", n)
	if n < 2 || n > 3 {
		t.Errorf("%d history calls in 3.5 s, want 2–3 (exponential backoff)", n)
	}
	if v.s.snap.err == nil || v.s.snap.loaded {
		t.Errorf("no error state: err=%v loaded=%v", v.s.snap.err, v.s.snap.loaded)
	}
	if backoff(1) != time.Second || backoff(3) != 4*time.Second || backoff(20) != maxBackoff {
		t.Errorf("backoff: %v %v %v", backoff(1), backoff(3), backoff(20))
	}
}

// An auth failure stops loading: one request, then none.
func testHistoryAuthFailureStops(t *testing.T) {
	n, v, api := historyCallsAPI(t, "invalid_auth", 2500*time.Millisecond, nil)
	if n != 1 {
		t.Errorf("%d history calls after invalid_auth, want 1", n)
	}
	if !v.s.hb.authFailed.Load() {
		t.Error("invalid_auth didn't stop the hub")
	}
	// core stops all Slack traffic once the session ended: Retry can't
	// load until the user signs in again (no request goes out), and the
	// list keeps showing "Couldn't load messages · Retry".
	if !v.s.hb.app.SignedOut() {
		t.Error("core didn't record the ended session")
	}
	v.s.hb.retry(v.s.m)
	f := frameFn(v)
	for i := 0; i < 60; i++ {
		f()
		time.Sleep(16 * time.Millisecond)
	}
	if got := len(api.called("conversations.history")); got != 1 {
		t.Errorf("%d history calls after Retry on an ended session, want still 1", got)
	}
	if v.s.snap.err == nil || v.s.snap.loaded {
		t.Errorf("no error state after Retry: err=%v loaded=%v", v.s.snap.err, v.s.snap.loaded)
	}
	// the Retry link is the sign-in prompt now
	sh := &signInHost{coreHost: coreHost{app: v.s.hb.app, th: theme.New(false)}}
	v.s.retryBtn.Click()
	v2 := &ChannelView{h: sh, ch: tEmpty, s: v.s}
	frameFn(v2)()
	if sh.shown != 1 {
		t.Errorf("Retry on an ended session showed sign-in %d times, want 1", sh.shown)
	}
	if got := len(api.called("conversations.history")); got != 1 {
		t.Errorf("%d history calls after the sign-in Retry, want 1", got)
	}
}

// core's auth_failed event stops every load, even ones that would retry.
func testAuthFailedEventStops(t *testing.T) {
	sent := false
	n, v := historyCalls(t, "fatal_error", 3500*time.Millisecond, func(v *ChannelView) {
		if !sent {
			sent = true
			v.s.hb.apply(core.Event{Type: "auth_failed"})
		}
	})
	if n > 1 {
		t.Errorf("%d history calls after auth_failed, want at most the one in flight", n)
	}
	// the connection coming back resumes
	v.s.hb.apply(core.Event{Type: "connection", Connected: true})
	if v.s.hb.authFailed.Load() {
		t.Error("still stopped after reconnecting")
	}
}

type signInHost struct {
	coreHost
	shown int
}

func (h *signInHost) ShowSignIn() { h.shown++ }

// The socket coming back ends a failed load's backoff, the one still out
// included.
func testHistoryRetriesOnReconnect(t *testing.T) {
	app, _ := newTestApp(t)
	hb := &hub{app: app, chans: map[string]*model{}, thread: map[string]*model{}}
	m := hb.channel(tEmpty)
	m.fails, m.retryAt = 6, time.Now().Add(time.Minute)
	hb.apply(core.Event{Type: "connection", Connected: true})
	if m.fails != 0 || !m.retryAt.IsZero() {
		t.Errorf("backoff stands: fails=%d retryAt=%v", m.fails, m.retryAt)
	}
	m.loading = true
	hb.apply(core.Event{Type: "connection", Connected: true})
	m.failed(hb, context.DeadlineExceeded, false, time.Now())
	if !m.retryAt.IsZero() {
		t.Errorf("a load sent before the reconnect backs off until %v", m.retryAt)
	}
}

// core trimmed a conversation to Slack's message cache budget
// (core/evict.go, "evicted"): its model drops the same messages and says
// older ones exist, or starts over when the whole history went; a list
// that isn't on screen lets its rows and copy of the messages go, and one
// on screen keeps them (its next sync prunes what went).
func TestEvictedModelAndRows(t *testing.T) {
	m := &model{ch: "C1", typing: map[string]typingEntry{}}
	var page []core.Message
	for i := 0; i < 10; i++ {
		page = append(page, core.Message{TS: fmt.Sprintf("1762500%03d.000100", i), Channel: "C1"})
	}
	m.setAll(page)
	m.loaded = true
	rev := m.rev
	m.evict("1762500004.000100")
	if len(m.msgs) != 6 || m.msgs[0].m.TS != "1762500004.000100" || !m.hasMore || m.rev == rev {
		t.Fatalf("after evicting before 4: %d msgs from %s, hasMore %v", len(m.msgs), m.msgs[0].m.TS, m.hasMore)
	}

	s := &listState{m: m, rows: map[string]*row{"1762500004.000100": {}}, items: make([]item, 3)}
	s.snap.msgs = make([]entry, 6)
	s.snap.rev = 7
	prevC, prevT := lastChannel, lastThread
	defer func() { lastChannel, lastThread = prevC, prevT }()
	lastChannel, lastThread = s, nil
	if s.releaseEvicted() || len(s.rows) != 1 {
		t.Fatal("the list on screen let its rows go")
	}
	lastChannel = nil
	if !s.releaseEvicted() || len(s.rows) != 0 || s.items != nil || s.snap.msgs != nil || s.snap.rev != 0 {
		t.Fatalf("the list off screen kept %d rows", len(s.rows))
	}
	if s.releaseEvicted() {
		t.Fatal("released twice for one eviction")
	}

	m.evict("")
	if len(m.msgs) != 0 || m.loaded || m.hasMore {
		t.Fatalf("a whole eviction left %d msgs (loaded %v)", len(m.msgs), m.loaded)
	}
	if !s.releaseEvicted() {
		t.Fatal("the second eviction wasn't seen")
	}
}
