package core

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// catchUpEnv is a booted App with its socket up. The fake's Quietly methods
// change the account as another device does while that socket is down.
type catchUpEnv struct {
	t   *testing.T
	a   *App
	fs  *fakeslack.Server
	log *eventLog
}

func newCatchUpEnv(t *testing.T, background bool, seed func(*fakeslack.Server)) *catchUpEnv {
	t.Helper()
	sz := fakeslack.Small
	sz.FewSections = true // nothing in Starred but what stars.add put there, as Slack's list has it
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	if seed != nil {
		seed(fs)
	}
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	a.catchup.every, a.catchup.retry = time.Millisecond, time.Hour
	a.SetBackgroundMode(background)
	e := &catchUpEnv{t: t, a: a, fs: fs, log: &eventLog{}}
	evs, stop := a.Subscribe()
	t.Cleanup(stop)
	go func() {
		for ev := range evs {
			e.log.add(ev)
		}
	}()
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.SetRealtime(true)
	waitFor(t, "the socket", 15*time.Second, func() bool { return a.RTM.Connected() && fs.Sockets() > 0 })
	return e
}

// drop cuts the socket, changes the account, and waits for the slow connect.
func (e *catchUpEnv) drop(change func()) {
	e.t.Helper()
	n := e.a.slowConnectionCount().Load()
	if change != nil {
		change()
	}
	e.fs.DropSockets()
	waitFor(e.t, "the slow reconnect", 20*time.Second, func() bool {
		return e.a.slowConnectionCount().Load() > n && e.a.RTM.Connected()
	})
}

// idle waits until the n-th reread is done.
func (e *catchUpEnv) idle(n int64) {
	e.t.Helper()
	waitFor(e.t, "the reread to finish", 20*time.Second, func() bool {
		st := &e.a.catchup
		st.mu.Lock()
		defer st.mu.Unlock()
		return !st.running && e.fs.CallCount("client.channels") >= n
	})
}

// events is every event emitted so far: the log's goroutine may be behind.
func (e *catchUpEnv) events() []Event {
	e.t.Helper()
	e.a.emit(Event{Type: "test_mark"})
	n := e.a.EmitSeq()
	e.log.wait(e.t, "the log to catch up", func(evs []Event) bool {
		return len(evs) > 0 && evs[len(evs)-1].EmitSeq >= n
	})
	return e.log.all()
}

func (e *catchUpEnv) member(id string) bool { _, ok := e.a.S.Conv(id); return ok }

func (e *catchUpEnv) muted(id string) bool { return e.a.Count(id).Muted }

// Every kind of change made on another device while the socket was down
// shows after a slow reconnect.
func TestCatchUpAfterSlowReconnect(t *testing.T) {
	for _, bg := range []bool{false, true} {
		name := "Foreground"
		if bg {
			name = "Background"
		}
		t.Run(name, func(t *testing.T) { testCatchUp(t, bg) })
	}
}

func testCatchUp(t *testing.T, background bool) {
	var ids []string
	e := newCatchUpEnv(t, background, func(fs *fakeslack.Server) {
		ids = fs.ChannelIDs()
		fs.AddClosedDM("D0SYNCLOSED", fs.UserIDs()[40])
		fs.MuteQuietly(ids[9], true)
	})
	a, fs := e.a, e.fs
	left, archived, renamed, muted, unmuted, starred, unstarred := ids[5], ids[6], ids[7], ids[8], ids[9], ids[10], ids[11]
	const opened, closed = "D0SYNCLOSED", "D0FAKE00001"
	if err := a.Star(context.Background(), unstarred, true); err != nil {
		t.Fatal(err)
	}
	if !e.muted(unmuted) || e.muted(muted) || a.dmOpen(opened) || !a.dmOpen(closed) || !e.member(left) || !e.member(archived) {
		t.Fatal("the fixture isn't as the test starts from")
	}
	user := fs.UserIDs()[41]
	e.drop(func() {
		fs.JoinQuietly(slack.Conversation{ID: "C0SYNJOINED", Name: "synthetic-joined", IsChannel: true}, false)
		fs.JoinQuietly(slack.Conversation{ID: "C0SYNCREATE", Name: "synthetic-created", IsChannel: true}, true)
		fs.JoinQuietly(slack.Conversation{ID: "D0SYNSTART", IsIM: true, User: user, IsOpen: true}, true)
		fs.LeaveQuietly(left)
		fs.EditQuietly(archived, func(c *slack.Conversation) { c.IsArchived = true })
		fs.EditQuietly(renamed, func(c *slack.Conversation) { c.Name = "synthetic-renamed" })
		fs.EditQuietly(opened, func(c *slack.Conversation) { c.IsOpen = true })
		fs.EditQuietly(closed, func(c *slack.Conversation) { c.IsOpen = false })
		fs.StarQuietly(starred, true)
		fs.StarQuietly(unstarred, false)
		fs.MuteQuietly(muted, true)
		fs.MuteQuietly(unmuted, false)
		fs.SetPrefs(map[string]any{"highlight_words": "synthetic-word"})
	})
	end := time.Now().Add(8 * time.Second) // one deadline for all: without the reread each of them misses it
	for _, c := range []struct {
		name string
		ok   func() bool
	}{
		{"Joined", func() bool { return e.member("C0SYNJOINED") }},
		{"Created", func() bool { return e.member("C0SYNCREATE") }},
		{"Left", func() bool { return !e.member(left) }},
		{"Archived", func() bool {
			c, ok := a.S.ExtConv(archived)
			return !e.member(archived) && ok && c.IsArchived
		}},
		{"Renamed", func() bool { c, ok := a.S.Conv(renamed); return ok && c.Name == "synthetic-renamed" }},
		{"DMStarted", func() bool { return e.member("D0SYNSTART") && a.dmOpen("D0SYNSTART") }},
		{"DMOpened", func() bool { return a.dmOpen(opened) }},
		{"DMClosed", func() bool { return !a.dmOpen(closed) }},
		{"Starred", func() bool { return a.Starred(starred) }},
		{"Unstarred", func() bool { return !a.Starred(unstarred) }},
		{"Muted", func() bool { return e.muted(muted) }},
		{"Unmuted", func() bool { return !e.muted(unmuted) }},
		{"Pref", func() bool { return a.PrefString("highlight_words") == "synthetic-word" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			waitFor(t, c.name, max(time.Until(end), 50*time.Millisecond), c.ok)
		})
	}
	if t.Failed() {
		return
	}
	e.idle(1)
	said := map[string]bool{}
	for _, ev := range e.events() {
		said[ev.Type+" "+ev.Channel] = true
	}
	for _, want := range []string{"conv C0SYNJOINED", "conv C0SYNCREATE", "conv " + renamed, "conv_removed " + left, "conv_removed " + archived, "sidebar_changed ", "prefs "} {
		if !said[want] {
			t.Errorf("no %q event", want)
		}
	}
	// one of each request, and only what changed is looked up
	for m, want := range map[string]int64{"client.channels": 1, "users.conversations": 1, "sidebar.dms": 1, "stars.list": 1} {
		if n := fs.CallCount(m); n != want {
			t.Errorf("%d %s calls, want %d", n, m, want)
		}
	}
}

// What is heard on the socket or done here while the rereads are out is
// newer than their answers.
func TestCatchUpKeepsNewerChanges(t *testing.T) {
	var ids []string
	e := newCatchUpEnv(t, false, func(fs *fakeslack.Server) { ids = fs.ChannelIDs() })
	a, fs, ctx := e.a, e.fs, context.Background()
	left, renamed, starred, unstarred, muted := ids[5], ids[7], ids[10], ids[11], ids[8]
	const dm = "D0FAKE00001"
	if err := a.Star(ctx, unstarred, true); err != nil {
		t.Fatal(err)
	}
	// renamed elsewhere meanwhile, so the older answer says something of it
	fs.EditQuietly(renamed, func(c *slack.Conversation) { c.Name = "synthetic-older" })
	release, held, _ := holdStale(t, fs, "client.channels", "users.prefs.get")
	e.drop(nil)
	held(15 * time.Second)

	if err := a.Leave(ctx, left); err != nil {
		t.Fatal(err)
	}
	if err := a.Star(ctx, starred, true); err != nil {
		t.Fatal(err)
	}
	if err := a.Mute(ctx, muted, true); err != nil {
		t.Fatal(err)
	}
	fs.Push(map[string]any{"type": "star_removed", "item": map[string]any{"type": "channel", "channel": unstarred}})
	fs.Push(map[string]any{"type": "im_close", "channel": dm})
	fs.Push(map[string]any{"type": "pref_change", "name": "highlight_words", "value": "synthetic-newer"})
	fs.SetPrefs(map[string]any{"highlight_words": "synthetic-newer"})
	fs.EditQuietly(renamed, func(c *slack.Conversation) { c.Name = "synthetic-newer" })
	fs.Push(map[string]any{"type": "channel_rename", "channel": map[string]any{"id": renamed, "name": "synthetic-newer"}})
	fs.JoinQuietly(slack.Conversation{ID: "C0SYNJOINED", Name: "synthetic-joined", IsChannel: true}, true)
	fs.Push(map[string]any{"type": "channel_joined", "channel": map[string]any{"id": "C0SYNJOINED", "name": "synthetic-joined", "is_channel": true}})
	checks := []struct {
		name string
		ok   func() bool
	}{
		{"Left", func() bool { return !e.member(left) }},
		{"Starred", func() bool { return a.Starred(starred) }},
		{"Unstarred", func() bool { return !a.Starred(unstarred) }},
		{"Muted", func() bool { return e.muted(muted) }},
		{"DMClosed", func() bool { return !a.dmOpen(dm) }},
		{"Pref", func() bool { return a.PrefString("highlight_words") == "synthetic-newer" }},
		{"Renamed", func() bool { c, ok := a.S.Conv(renamed); return ok && c.Name == "synthetic-newer" }},
		{"Joined", func() bool { return e.member("C0SYNJOINED") }},
	}
	for _, c := range checks {
		waitFor(t, c.name+" before the answers", 10*time.Second, c.ok)
	}
	release()
	e.idle(1)
	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			if !c.ok() {
				t.Error("the older answer undid it")
			}
		})
	}
}

// A reread that fails, or answers in part, takes nothing away.
func TestCatchUpFailedReadsDropNothing(t *testing.T) {
	var ids []string
	e := newCatchUpEnv(t, false, func(fs *fakeslack.Server) {
		ids = fs.ChannelIDs()
		fs.MuteQuietly(ids[9], true)
		fs.StarQuietly(ids[10], true)
	})
	a, fs := e.a, e.fs
	// each read asks Slack: the request guard would answer one that just
	// failed with that failure
	ctx := slack.NoBackoff(context.Background())
	if err := a.Star(ctx, ids[10], true); err != nil {
		t.Fatal(err)
	}
	a.S.RLock()
	before := len(a.S.Convs)
	a.S.RUnlock()
	whole := func(t *testing.T) {
		t.Helper()
		a.S.RLock()
		n := len(a.S.Convs)
		a.S.RUnlock()
		if n != before || !a.Starred(ids[10]) || !e.muted(ids[9]) || !a.dmOpen("D0FAKE00001") {
			t.Errorf("%d conversations (want %d), starred %v, muted %v, DM open %v", n, before, a.Starred(ids[10]), e.muted(ids[9]), a.dmOpen("D0FAKE00001"))
		}
	}
	// the channel is gone and the DM closed, so a whole answer would act
	fs.LeaveQuietly(ids[5])
	fs.EditQuietly("D0FAKE00001", func(c *slack.Conversation) { c.IsOpen = false })
	var served atomic.Int32
	hook := func(m string, out any) {
		served.Store(0)
		fs.SetHook(func(method string, _ url.Values) (any, bool) {
			if method == m {
				served.Add(1)
				return out, true
			}
			return nil, false
		})
	}
	defer fs.SetHook(nil)
	for _, c := range []struct {
		name, method string
		out          any
	}{
		{"ChannelsError", "client.channels", map[string]any{"ok": false, "error": "internal_error"}},
		{"ChannelsEmpty", "client.channels", map[string]any{"ok": true}},
		{"ChannelsNoOpenList", "client.channels", map[string]any{"ok": true, "channels": map[string]any{"channels": []any{}, "ims": []any{}, "mpims": []any{}}}},
		{"NothingListed", "client.channels", map[string]any{"ok": true, "channels": map[string]any{"channels": []any{}, "ims": []any{}, "mpims": []any{}, "is_open": []any{}}}},
		{"PrefsError", "users.prefs.get", map[string]any{"ok": false, "error": "internal_error"}},
		{"PrefsEmpty", "users.prefs.get", map[string]any{"ok": true, "prefs": map[string]any{}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			hook(c.method, c.out)
			if a.catchUpOnce(ctx) {
				t.Error("it passed for a whole answer")
			}
			if served.Load() == 0 {
				t.Fatal("the read never reached the fake")
			}
			if c.method == "client.channels" {
				whole(t)
			} else if !e.muted(ids[9]) {
				t.Error("the mute went")
			}
		})
	}
	// the channel list is whole, but nothing says what became of the one missing
	t.Run("MembershipUnknown", func(t *testing.T) {
		fs.SetHook(nil)
		fs.LeaveQuietly(ids[6])
		fs.SetFault("edge/channels/info", fakeslack.Fault{Error: "internal_error"})
		n := fs.CallCount("edge/channels/info")
		if !e.member(ids[6]) {
			t.Fatal("the fixture")
		}
		if a.catchUpOnce(ctx) || !e.member(ids[6]) {
			t.Errorf("a channel went on an unanswered lookup (still held: %v)", e.member(ids[6]))
		}
		if fs.CallCount("edge/channels/info") == n {
			t.Fatal("the lookup never reached the fake")
		}
		fs.SetFault("edge/channels/info", fakeslack.Fault{})
		if !a.catchUpOnce(ctx) || e.member(ids[6]) {
			t.Error("the next whole reread didn't take it out")
		}
	})
}

// A reread in which nothing changed announces nothing and keeps every
// stored conversation as it is: no sidebar rebuild, no message converted.
func TestCatchUpUnchangedIsQuiet(t *testing.T) {
	e := newCatchUpEnv(t, false, nil)
	a := e.a
	id := e.fs.ChannelIDs()[3]
	a.refreshConv(context.Background(), id) // conversations.info's fuller copy
	waitFor(t, "the frecency", 10*time.Second, func() bool {
		a.frec.mu.Lock()
		defer a.frec.mu.Unlock()
		return a.frec.loaded && !a.frec.loading
	})
	a.S.RLock()
	held := make(map[string]*slack.Conversation, len(a.S.Convs))
	for k, v := range a.S.Convs {
		held[k] = v
	}
	prefs := a.S.RawPrefs
	a.S.RUnlock()
	from, builds := len(e.events()), a.SnapshotBuilds()
	for range 2 {
		if !a.catchUpOnce(context.Background()) {
			t.Fatal("the reread failed")
		}
	}
	a.S.RLock()
	for k, v := range a.S.Convs {
		if held[k] != v {
			t.Errorf("%s was stored again", k)
		}
	}
	if len(prefs) != len(a.S.RawPrefs) {
		t.Errorf("%d prefs, had %d", len(a.S.RawPrefs), len(prefs))
	}
	a.S.RUnlock()
	for _, ev := range e.events()[from:] {
		switch ev.Type {
		case "conv", "conv_removed", "tabs", "sidebar_changed", "prefs", "resync":
			t.Errorf("a %q event (%s) with nothing changed", ev.Type, ev.Channel)
		}
	}
	if n := a.SnapshotBuilds(); n != builds {
		t.Errorf("%d snapshots built", n-builds)
	}
}

// An archived channel the answer names only by id is looked up once, not at
// every reconnect, and gets no row.
func TestCatchUpArchivedLookedUpOnce(t *testing.T) {
	e := newCatchUpEnv(t, false, nil)
	e.fs.JoinQuietly(slack.Conversation{ID: "C0SYNARCHIV", Name: "synthetic-archived", IsChannel: true, IsArchived: true}, false)
	for i := range 2 {
		n := e.fs.CallCount("edge/channels/info")
		if !e.a.catchUpOnce(context.Background()) || e.member("C0SYNARCHIV") {
			t.Fatalf("reread %d: archived channel held %v", i, e.member("C0SYNARCHIV"))
		}
		if got := e.fs.CallCount("edge/channels/info") - n; got != int64(1-i) {
			t.Errorf("reread %d: %d lookups, want %d", i, got, 1-i)
		}
	}
}

// Reconnects in a row share rereads: one at a time, and one more for all
// that came during it, no sooner than catchUpEvery after the last began.
func TestCatchUpRereadsDontPileUp(t *testing.T) {
	a, f := testApp(t)
	a.catchup.every = 400 * time.Millisecond
	t.Cleanup(a.Shutdown)
	f.mu.Lock()
	f.reply["client.channels"] = `{"ok":true,"channels":{"channels":[{"id":"C1","name":"general","is_channel":true}],"ims":[{"id":"D1","is_im":true,"user":"U1"}],"mpims":[],"is_open":["D1"]}}`
	f.reply["users.prefs.get"] = `{"ok":true,"prefs":{"tz":"Etc/UTC"}}`
	var out, most atomic.Int32
	var at [8]atomic.Int64
	var n atomic.Int32
	f.hooks["client.channels"] = func(url.Values) {
		at[n.Add(1)-1].Store(time.Now().UnixNano())
		if v := out.Add(1); v > most.Load() {
			most.Store(v)
		}
		time.Sleep(100 * time.Millisecond)
		out.Add(-1)
	}
	f.mu.Unlock()
	a.socketConnected(false) // boot's own
	a.socketConnected(true)
	time.Sleep(100 * time.Millisecond)
	if n.Load() != 0 {
		t.Fatal("boot's own connect or a fast one reread the lists")
	}
	for range 6 {
		a.socketConnected(false)
		time.Sleep(10 * time.Millisecond)
	}
	waitFor(t, "the second reread", 5*time.Second, func() bool { return n.Load() == 2 })
	time.Sleep(700 * time.Millisecond)
	if n.Load() != 2 || most.Load() != 1 {
		t.Errorf("%d rereads for 6 reconnects (want 2), %d at once", n.Load(), most.Load())
	}
	if gap := time.Duration(at[1].Load() - at[0].Load()); gap < 350*time.Millisecond {
		t.Errorf("rereads %v apart", gap)
	}
}

// What a list's copy of a conversation may and may not change.
func TestMergeConvsSince(t *testing.T) {
	s := store.New("")
	ro := true
	s.PutConv(slack.Conversation{ID: "C1", Name: "synthetic-one", IsChannel: true, IsMember: true, NumMembers: 7, LastRead: "5.000000", IsReadOnly: &ro,
		Properties: json.RawMessage(`{"tabs":[{"id":"a"}],"tabz":[{"id":"a","type":"files"}],"x":{"a":1,"b":2}}`)})
	merge := func(c slack.Conversation) (changed, tabs []string) {
		changed, tabs, _ = s.MergeConvsSince([]slack.Conversation{c}, s.Seq())
		return changed, tabs
	}
	same := slack.Conversation{ID: "C1", Name: "synthetic-one", IsChannel: true, IsMember: true,
		Properties: json.RawMessage(`{"x":{"b":2,"a":1},"tabz":[{"type":"files","id":"a"}]}`)}
	if c, tb := merge(same); len(c)+len(tb) != 0 {
		t.Errorf("the same channel in a list's form: changed %v, tabs %v", c, tb)
	}
	tabs := same
	tabs.Properties = json.RawMessage(`{"x":{"a":1,"b":2},"tabz":[{"id":"b","type":"files"}]}`)
	if c, tb := merge(tabs); len(c) != 0 || !slices.Equal(tb, []string{"C1"}) {
		t.Errorf("another tab: changed %v, tabs %v", c, tb)
	}
	both := same
	both.Name = "synthetic-two"
	if c, tb := merge(both); !slices.Equal(c, []string{"C1"}) || !slices.Equal(tb, []string{"C1"}) {
		t.Errorf("a rename with another tab: changed %v, tabs %v", c, tb)
	}
	got, _ := s.Conv("C1")
	if got.NumMembers != 7 || got.LastRead != "5.000000" || got.IsReadOnly == nil || !got.IsMember {
		t.Errorf("the merge lost what only conversations.info says: %+v", got)
	}
}
