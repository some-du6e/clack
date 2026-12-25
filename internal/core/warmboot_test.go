package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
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

// warmSession boots a client on dir against fs and closes it the way the
// UI does at quit (StopTraffic, then Close: the warm boot's files and
// meta.json are written).
func warmSession(t *testing.T, fs *fakeslack.Server, dir string, creds slack.Creds, during func(a *App)) Snapshot {
	t.Helper()
	a := New(slack.New(creds), store.New(dir))
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if during != nil {
		during(a)
	}
	snap := a.Snapshot()
	a.StopTraffic()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	a.Shutdown()
	return snap
}

// holdMethods makes fs hold the given methods' answers until the returned
// release is called (once is enough; the test's cleanup calls it too).
func holdMethods(t *testing.T, fs *fakeslack.Server, methods ...string) (release func()) {
	t.Helper()
	ch := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(ch) }) }
	fs.SetHook(func(m string, _ url.Values) (any, bool) {
		if slices.Contains(methods, m) {
			<-ch
		}
		return nil, false
	})
	t.Cleanup(func() { release(); fs.SetHook(nil) })
	return release
}

func convIDs(s Snapshot) []string {
	var ids []string
	for _, c := range s.Convs {
		ids = append(ids, c.ID)
	}
	slices.Sort(ids)
	return ids
}

func sectionRows(s Snapshot) []string {
	var out []string
	for _, sec := range s.Sections {
		out = append(out, sec.ID+":"+strings.Join(sec.Channels, ","))
	}
	return out
}

func closedChan() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

// holdStale makes fs answer the first call of each method with what it
// would have answered when that call arrived (fakeslack Answer), sent only
// once release runs: Slack's answer computed before the client's writes
// that follow, still on its way. Later calls answer as usual. held waits
// until each method's first call has its answer computed: before the call
// arrives, a write's own call of one of them (MoveToSection rereads the
// sections list) can reach the fake first and be the one held, its write
// waiting until the client gives up (60 s), with release behind it; before
// its answer is computed, a write can still land in it, and the answer is
// no longer stale. stale fails the test unless every held answer was
// computed before at: one computed after it, or still being computed,
// carries what was written since.
func holdStale(t *testing.T, fs *fakeslack.Server, methods ...string) (release func(), held func(d time.Duration), stale func(at time.Time)) {
	t.Helper()
	ch := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(ch) }) }
	var mu sync.Mutex
	got := map[string]bool{}           // a first call arrived
	answered := map[string]time.Time{} // and its answer was computed, then
	fs.SetHook(func(m string, f url.Values) (any, bool) {
		if !slices.Contains(methods, m) {
			return nil, false
		}
		mu.Lock()
		first := !got[m]
		got[m] = true
		mu.Unlock()
		if !first {
			return nil, false
		}
		out := fs.Answer(m, f)
		mu.Lock()
		answered[m] = time.Now()
		mu.Unlock()
		<-ch
		return out, out != nil
	})
	t.Cleanup(func() { release(); fs.SetHook(nil) })
	held = func(d time.Duration) {
		t.Helper()
		for end := time.Now().Add(d); ; time.Sleep(5 * time.Millisecond) {
			mu.Lock()
			var missing []string
			for _, m := range methods {
				if _, ok := answered[m]; !ok {
					missing = append(missing, m)
				}
			}
			mu.Unlock()
			if len(missing) == 0 {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("no answer to %v computed while they were held", missing)
			}
		}
	}
	stale = func(at time.Time) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		for _, m := range methods {
			done, ok := answered[m]
			if !ok {
				t.Fatalf("the held answer to %s was still being computed after the writes began: it isn't stale", m)
			}
			if done.After(at) {
				t.Fatalf("the held answer to %s was computed %v after the writes began: it isn't stale", m, done.Sub(at))
			}
		}
	}
	return release, held, stale
}

// The window is usable from the boot data while Boot's calls are out
// (the warm reveal), so the user can mark a channel read, leave a
// channel, close a DM, open a closed one and move a channel into a
// section before the sidebar's answers land. Those answers were computed
// before the writes reached Slack; installed as they are they undid every
// one of them for the session (and the next boot data). Boot merges them
// with the writes (store/journal.go): each write stays.
func TestWarmWindowWritesSurviveBoot(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	const closed, closedUser = "D0CLOSED0001", "U0FAKE00050"
	fs.AddClosedDM(closed, closedUser)
	dir := t.TempDir()
	first := warmSession(t, fs, dir, fs.Creds(), nil)
	// the target: the first standard section; what moves into it: a read
	// channel from another standard one (not Starred: moving there stars)
	secType := map[string]string{} // conversation -> the type of the section it's in
	var section string
	for _, s := range first.Sections {
		if s.Type == "standard" && section == "" {
			section = s.ID
		}
		for _, id := range s.Channels {
			secType[id] = s.Type
			if s.ID == section {
				secType[id] = "target"
			}
		}
	}
	var unread, left, moved, openDM string
	for _, c := range first.Convs {
		read := !first.Counts[c.ID].Unread
		switch {
		case c.Kind == "im" && c.ID != closed && openDM == "":
			openDM = c.ID
		case c.Kind != "channel" || c.IsGeneral || secType[c.ID] == "target":
		case unread == "" && !read:
			unread = c.ID
		case left == "" && read && secType[c.ID] != "stars":
			left = c.ID
		case moved == "" && read && secType[c.ID] == "standard":
			moved = c.ID
		}
	}
	if section == "" || unread == "" || left == "" || moved == "" || openDM == "" {
		t.Fatalf("the fixture lacks a case: section %q unread %q left %q moved %q dm %q", section, unread, left, moved, openDM)
	}

	release, held, stale := holdStale(t, fs, "users.conversations", "client.counts", "sidebar.dms", "users.channelSections.list")
	a := New(slack.New(fs.Creds()), store.New(dir))
	t.Cleanup(a.Shutdown)
	ctx := context.Background()
	booted := make(chan error, 1)
	go func() { booted <- a.Boot(ctx) }()
	select {
	case <-a.DataReady():
	case <-time.After(15 * time.Second):
		t.Fatal("no boot data")
	}
	if !a.Warm() || !a.dmOpen(openDM) || a.dmOpen(closed) {
		t.Fatalf("the warm start's state: warm %v, %s open %v, %s open %v", a.Warm(), openDM, a.dmOpen(openDM), closed, a.dmOpen(closed))
	}
	// the writes, every sidebar answer still out: Boot's, each asked for
	// before them (topic-edit-mentions 2026-11-20 held MoveToSection's own
	// sections reread instead, and waited on it for 60 s)
	held(15 * time.Second)
	writes := time.Now()
	if _, err := a.Mark(ctx, unread, a.Count(unread).Latest); err != nil {
		t.Fatal(err)
	}
	if err := a.Leave(ctx, left); err != nil {
		t.Fatal(err)
	}
	if err := a.Leave(ctx, openDM); err != nil { // conversations.close
		t.Fatal(err)
	}
	if _, err := a.OpenDM(ctx, closedUser); err != nil {
		t.Fatal(err)
	}
	if err := a.MoveToSection(ctx, section, []string{moved}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-a.Ready():
		t.Fatal("Boot finished with its answers held")
	default:
	}
	// every held answer was Slack's before the writes: one computed after
	// them would carry them, and Boot's merge would have nothing to keep
	stale(writes)
	release()
	if err := <-booted; err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		if a.Count(unread).Unread {
			t.Errorf("%s: %s marked read is unread again", when, unread)
		}
		if _, ok := a.S.Conv(left); ok {
			t.Errorf("%s: %s left is back in the sidebar", when, left)
		}
		if a.dmOpen(openDM) {
			t.Errorf("%s: %s closed is open again", when, openDM)
		}
		if !a.dmOpen(closed) {
			t.Errorf("%s: %s opened is closed again", when, closed)
		}
		in := false
		a.S.RLock()
		for _, s := range a.S.Sections {
			if s.ID == section {
				in = slices.Contains(s.ChannelIDsPage.ChannelIDs, moved)
			}
		}
		a.S.RUnlock()
		if !in {
			t.Errorf("%s: %s moved into %s is out of it again", when, moved, section)
		}
	}
	check("after Boot")
	// the post-Boot rereads (counts, sections) agree, and so does the
	// boot data written from them
	time.Sleep(1500 * time.Millisecond)
	check("after the rereads")
	a.SaveWarm()
	team, user := a.bootAccount()
	d := a.S.ReadBootData(team, user)
	if d == nil {
		t.Fatal("no boot data written")
	}
	for _, e := range d.Counts {
		if e.ID == unread && e.HasUnreads {
			t.Errorf("boot data: %s unread", unread)
		}
	}
	for _, c := range d.Convs {
		if c.ID == left {
			t.Errorf("boot data lists %s, left", left)
		}
	}
	if d.DMsOpen[openDM] || !d.DMsOpen[closed] {
		t.Errorf("boot data's DMs: %s open %v, %s open %v", openDM, d.DMsOpen[openDM], closed, d.DMsOpen[closed])
	}
}

func TestWarmBoot(t *testing.T) {
	// A warm boot renders from the boot data the session before saved, as
	// Slack renders from its persisted store with every boot API nonblocking:
	// with users.conversations and users.prefs held, DataReady closes and
	// WarmSnapshot is the last session's sidebar (conversations, sections,
	// unread counts) while Boot is still waiting. When Slack answers, its
	// list replaces the cached one: a channel left meanwhile leaves.
	t.Run("FromBootData", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fs.Close() })
		dir := t.TempDir()
		first := warmSession(t, fs, dir, fs.Creds(), nil)
		if len(first.Convs) == 0 || len(first.Sections) == 0 {
			t.Fatalf("session 1 has %d convs, %d sections", len(first.Convs), len(first.Sections))
		}
		for _, n := range []string{store.BootDataFile, "meta.json"} {
			fi, err := os.Stat(filepath.Join(dir, n))
			if err != nil {
				t.Fatalf("session 1 left no %s: %v", n, err)
			}
			if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
				t.Errorf("%s: mode %o, want 0600", n, fi.Mode().Perm())
			}
		}

		// Slack's state moves on: one channel is left from elsewhere
		gone := fs.ChannelIDs()[3]
		if err := slack.New(fs.Creds()).Call(context.Background(), "conversations.leave", url.Values{"channel": {gone}}, nil); err != nil {
			t.Fatal(err)
		}
		release := holdMethods(t, fs, "users.conversations", "users.prefs.get")
		a := New(slack.New(fs.Creds()), store.New(dir))
		t.Cleanup(a.Shutdown)
		booted := make(chan error, 1)
		go func() { booted <- a.Boot(context.Background()) }()
		select {
		case <-a.DataReady():
		case <-time.After(15 * time.Second):
			t.Fatal("DataReady didn't close from the boot data")
		}
		select {
		case <-a.Ready():
			t.Fatal("Boot finished while users.conversations was held")
		default:
		}
		ws, ok := a.WarmSnapshot()
		if !ok || !a.Warm() {
			t.Fatal("no warm snapshot from the boot data")
		}
		if !slices.Contains(convIDs(ws), gone) {
			t.Fatalf("the boot data lacks %s, which session 1 had", gone)
		}
		if got, want := convIDs(ws), convIDs(first); !slices.Equal(got, want) {
			t.Errorf("warm conversations differ from session 1's:\n got %v\nwant %v", got, want)
		}
		if got, want := sectionRows(ws), sectionRows(first); !slices.Equal(got, want) {
			t.Errorf("warm sections differ from session 1's:\n got %v\nwant %v", got, want)
		}
		for id, c := range first.Counts {
			if w := ws.Counts[id]; w.Unread != c.Unread || w.Mentions != c.Mentions {
				t.Errorf("%s: warm unread %v/%d, want session 1's %v/%d", id, w.Unread, w.Mentions, c.Unread, c.Mentions)
			}
		}
		// readers that never wait see it too
		if n := len(a.RecentSnapshot().Convs); n != len(ws.Convs) {
			t.Errorf("RecentSnapshot has %d convs before Boot, want the boot data's %d", n, len(ws.Convs))
		}
		// the restored channel's header read (the UI's opened) refreshes the
		// cached copy of the channel left elsewhere before Boot answers
		if _, err := a.ChannelInfo(context.Background(), gone); err != nil {
			t.Logf("conversations.info %s: %v", gone, err)
		}
		release()
		if err := <-booted; err != nil {
			t.Fatal(err)
		}
		live := a.Snapshot()
		if slices.Contains(convIDs(live), gone) {
			t.Errorf("%s was left on the server but stays after Boot answered", gone)
		}
		want := slices.DeleteFunc(convIDs(first), func(id string) bool { return id == gone })
		if got := convIDs(live); !slices.Equal(got, want) {
			t.Errorf("after Boot: conversations\n got %v\nwant %v", got, want)
		}
		if _, ok := a.WarmSnapshot(); ok || !a.Warm() {
			t.Error("after Boot the warm snapshot should be let go, and Warm still true")
		}
	})

	// Boot data names its account: another user (or workspace) on the same
	// cache directory starts cold, a sign-out deletes the warm boot's files,
	// and nothing writes them again afterwards. (Each account also has its
	// own directory: cmd/clack's store.AccountDir.)
	t.Run("BootDataIsPerAccount", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fs.Close() })
		dir := t.TempDir()
		warmSession(t, fs, dir, fs.Creds(), func(a *App) {
			a.SetCachedHeader(fs.ChannelIDs()[0], ChannelHeader{Tabs: []Tab{{ID: "files", Type: "files", Title: "Files"}}, Num: 7})
		})
		creds := fs.Creds()
		team := firstNonEmpty(creds.Team, creds.EnterpriseID)
		st := store.New(dir)
		if st.ReadBootData(team, creds.UserID) == nil {
			t.Fatal("no boot data for the account that wrote it")
		}
		if st.ReadBootData(team, "U0OTHER001") != nil || st.ReadBootData("T0OTHER001", creds.UserID) != nil {
			t.Fatal("boot data read for another account")
		}
		for _, other := range []slack.Creds{
			func() slack.Creds { c := fs.Creds(); c.UserID = "U0OTHER001"; return c }(),
			func() slack.Creds { c := fs.Creds(); c.Team = "T0OTHER001"; return c }(),
		} {
			a := New(slack.New(other), store.New(dir))
			a.S.LoadCache() // the directory's metadata cache is there: only the account check keeps it cold
			a.loadWarm(closedChan())
			if a.Warm() {
				t.Errorf("user %s team %s: warm from another account's boot data", other.UserID, other.Team)
			}
			if _, ok := a.CachedHeader(fs.ChannelIDs()[0]); ok {
				t.Errorf("user %s team %s: another account's header cache", other.UserID, other.Team)
			}
		}
		// the account itself: warm, with its header
		a := New(slack.New(fs.Creds()), store.New(dir))
		t.Cleanup(a.Shutdown)
		a.S.LoadCache()
		a.loadWarm(closedChan())
		if !a.Warm() {
			t.Fatal("the account's own boot data didn't load")
		}
		if h, ok := a.CachedHeader(fs.ChannelIDs()[0]); !ok || h.Num != 7 || len(h.Tabs) != 1 {
			t.Fatalf("header cache: %+v %v", h, ok)
		}
		// sign-out
		<-a.DropCache()
		for _, n := range []string{store.BootDataFile, store.HeadersFile} {
			if _, err := os.Stat(filepath.Join(dir, n)); !os.IsNotExist(err) {
				t.Errorf("%s still there after sign-out: %v", n, err)
			}
		}
		a.setBootOK()
		a.SetCachedHeader("C1", ChannelHeader{Num: 1})
		a.SaveWarm()
		for _, n := range []string{store.BootDataFile, store.HeadersFile} {
			if _, err := os.Stat(filepath.Join(dir, n)); !os.IsNotExist(err) {
				t.Errorf("%s written after sign-out", n)
			}
		}
	})

	// No message reaches the boot data: a conversation's latest (a message,
	// as conversations.info returns it) is dropped when it's written.
	t.Run("BootDataHasNoMessages", func(t *testing.T) {
		dir := t.TempDir()
		c := slack.New(slack.Creds{Token: "xoxc-test", UserID: "USELF", Team: "T1", TeamURL: "http://127.0.0.1:1/"})
		s := store.New(dir)
		s.PutConv(slack.Conversation{ID: "C1", Name: "general", IsChannel: true,
			Latest: json.RawMessage(`{"type":"message","ts":"1.0","text":"a secret message body"}`)})
		a := New(c, s)
		a.setBootOK()
		a.SaveWarm()
		b, err := os.ReadFile(filepath.Join(dir, store.BootDataFile))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "secret message body") || strings.Contains(string(b), `"latest":{`) {
			t.Fatalf("boot_data.json holds a message: %s", b)
		}
		if !strings.Contains(string(b), `"general"`) {
			t.Fatalf("boot_data.json lacks the conversation: %s", b)
		}
		if c, ok := s.Conv("C1"); !ok || len(c.Latest) == 0 {
			t.Error("saving dropped the store's own copy of latest")
		}
	})

	// Snapshot and BootErr wait for Boot, so a call before it finished is
	// reported with its caller (the UI turns the report into a uiguard
	// violation, and core logs a wait over 50 ms); the readers the UI
	// goroutine uses never wait and report nothing.
	t.Run("BootWaitIsReported", func(t *testing.T) {
		a, _ := testApp(t)
		var mu sync.Mutex
		var got []string
		SetBootWaitHook(func(method, caller string) {
			mu.Lock()
			got = append(got, method+" "+caller)
			mu.Unlock()
		})
		t.Cleanup(func() { SetBootWaitHook(nil) })
		a.SnapshotNow()
		a.RecentSnapshot()
		if _, ok := a.CachedHeader("C1"); ok {
			t.Error("a header before any read")
		}
		mu.Lock()
		if len(got) != 0 {
			t.Errorf("non-waiting readers reported a wait: %v", got)
		}
		mu.Unlock()
		done := make(chan Snapshot)
		go func() { done <- a.Snapshot() }()
		deadline := time.Now().Add(5 * time.Second)
		for {
			mu.Lock()
			n := len(got)
			mu.Unlock()
			if n > 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("a Snapshot before Boot reported no wait")
			}
			time.Sleep(5 * time.Millisecond)
		}
		select {
		case <-done:
			t.Fatal("Snapshot returned before Boot finished")
		default:
		}
		a.ServeOffline()
		if s := <-done; len(s.Convs) == 0 {
			t.Error("Snapshot after ServeOffline is empty")
		}
		select {
		case <-a.DataReady():
		default:
			t.Error("ServeOffline left DataReady open")
		}
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasPrefix(got[0], "Snapshot internal/core/warmboot_test.go:") {
			t.Errorf("reported %q, want Snapshot with this file as the caller", got[0])
		}
	})

	// The header cache keeps the headerKeep most recently read conversations
	// on disk, and a session's own read wins over what the disk had.
	t.Run("HeaderCacheKeepsRecent", func(t *testing.T) {
		dir := t.TempDir()
		creds := slack.Creds{Token: "xoxc-test", UserID: "USELF", Team: "T1", TeamURL: "http://127.0.0.1:1/"}
		id := func(i int) string { return "C000" + string(rune('A'+i%26)) + string(rune('A'+i/26)) }
		total := headerKeep + 20
		a := New(slack.New(creds), store.New(dir))
		a.loadHeaders("T1", "USELF")
		now := time.Now().UnixMilli()
		for i := 0; i < total; i++ {
			a.SetCachedHeader(id(i), ChannelHeader{Num: i, At: now - int64(total-i)})
		}
		a.saveHeaders()
		b := New(slack.New(creds), store.New(dir))
		newest := id(total - 1)
		b.SetCachedHeader(newest, ChannelHeader{Num: 999}) // read before the disk loaded
		b.loadHeaders("T1", "USELF")
		b.warm.headers.mu.Lock()
		n := len(b.warm.headers.m)
		b.warm.headers.mu.Unlock()
		if n != headerKeep {
			t.Errorf("%d headers after reload, want %d", n, headerKeep)
		}
		if h, _ := b.CachedHeader(newest); h.Num != 999 {
			t.Errorf("the session's own read lost to the disk's: %+v", h)
		}
		if h, ok := b.CachedHeader(id(total - 2)); !ok || h.Num != total-2 {
			t.Errorf("a recent header didn't survive: %+v %v", h, ok)
		}
		if _, ok := b.CachedHeader(id(0)); ok {
			t.Error("the oldest header outlived the keep limit")
		}
	})

	// refreshCounts while a message lands in a channel that was marked
	// partway: Slack's mention count below the cursor (only Slack knows it) is
	// taken, not dropped with the whole entry; the newer message stays unread;
	// and the counts are read once more (the answer was partly older than
	// Slack), not again after that.
	t.Run("RefreshCountsMergesAMessageAndRereadsOnce", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["client.counts"] = `{"ok":true,"channels":[{"id":"C1","last_read":"1700000001.000000","latest":"1700000005.000000","has_unreads":true,"mention_count":2}],"ims":[],"mpims":[]}`
		var calls atomic.Int32
		f.hooks["client.counts"] = func(url.Values) {
			if calls.Add(1) == 1 { // while the first call is out
				a.S.NoteMessage("C1", &slack.Message{TS: "1700000006.000000", User: "U1"}, false)
			}
		}
		a.refreshCounts(context.Background())
		if c := a.Count("C1"); c.Mentions != 2 || !c.Unread || c.Latest != "1700000006.000000" {
			t.Errorf("after a message during the call: %+v, want Slack's 2 mentions, unread, the newer latest", c)
		}
		deadline := time.Now().Add(6 * time.Second)
		for calls.Load() < 2 && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if calls.Load() < 2 {
			t.Fatal("no second client.counts after a merged answer")
		}
		time.Sleep(2500 * time.Millisecond) // refreshCountsSoon's delay, and some
		if n := calls.Load(); n != 2 {
			t.Errorf("%d client.counts calls, want 2 (one re-read)", n)
		}
		if c := a.Count("C1"); c.Mentions != 2 {
			t.Errorf("after the re-read: %+v", c)
		}
	})

	// Multi-workspace Enterprise Grid boot: users.conversations on one workspace
	// token returns only that sub-workspace's channels, while client.counts,
	// users.channelSections.list and sidebar.dms span the whole org. Boot must
	// hydrate the missing sub-workspace channels via edge channels/info (and
	// conversations.genericInfo fallback), display the org name/icon rather than
	// one sub-workspace, and read history in other sub-workspaces via the org host.
	t.Run("GridBootHydratesAllSubWorkspaceChannelsAndOrgHeader", func(t *testing.T) {
		var (
			mu          sync.Mutex
			histHosts   []string
			edgeBatches int
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/")
			if strings.HasPrefix(path, "edge/") {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				switch {
				case strings.HasSuffix(path, "/users/info"):
					_ = json.NewEncoder(w).Encode(map[string]any{
						"ok": true,
						"results": []map[string]any{
							{
								"id": "U1", "name": "alex",
								"enterprise_user": map[string]any{
									"id": "U1", "enterprise_id": "E1", "enterprise_name": "Full Org",
									"teams": []string{"T1", "T2", "T3"},
								},
							},
							{"id": "U2", "name": "peer"},
						},
					})
				case strings.HasSuffix(path, "/channels/info"):
					mu.Lock()
					edgeBatches++
					mu.Unlock()
					_ = json.NewEncoder(w).Encode(map[string]any{
						"ok": true,
						"results": []map[string]any{
							{"id": "C_SUB2", "name": "sub2-chan", "is_channel": true, "is_member": true, "context_team_id": "T2"},
							{"id": "C_ARCH", "name": "archived-sub2", "is_channel": true, "is_archived": true, "is_member": true, "context_team_id": "T2"},
							{"id": "C_LEFT", "name": "left-chan", "is_channel": true, "is_member": false, "context_team_id": "T2"},
							{"id": "D_SUB2", "is_im": true, "user": "U2"},
						},
						"failed_ids": []string{"C_SUB3"},
					})
				default:
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
				}
				return
			}

			host, _, _ := strings.Cut(path, "/")
			method := path[strings.LastIndex(path, "/")+1:]
			_ = r.ParseForm()
			switch method {
			case "users.conversations":
				// Sub-workspace T1 only returns its own channel.
				if host != "team" {
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "enterprise_is_restricted"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": true,
					"channels": []map[string]any{
						{"id": "C_SUB1", "name": "sub1-only", "is_channel": true, "context_team_id": "T1"},
					},
				})
			case "client.counts":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": true,
					"channels": []map[string]any{
						{"id": "C_SUB1", "latest": "1.0", "last_read": "1.0"},
						{"id": "C_SUB2", "latest": "2.0", "last_read": "1.0", "has_unreads": true},
						{"id": "C_SUB3", "latest": "3.0", "last_read": "3.0"},
						{"id": "C_ARCH", "latest": "1.0", "last_read": "1.0"},
					},
					"ims": []map[string]any{
						{"id": "D_SUB2", "latest": "4.0", "last_read": "4.0"},
					},
				})
			case "users.channelSections.list":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": true,
					"channel_sections": []map[string]any{
						{
							"channel_section_id": "L_CUSTOM", "name": "Classes", "type": "standard",
							"channel_ids_page": map[string]any{"channel_ids": []string{"C_SUB2", "C_SUB3", "C_LEFT"}},
						},
						{"channel_section_id": "L_CH", "name": "Channels", "type": "channels"},
						{"channel_section_id": "L_DM", "name": "Direct messages", "type": "direct_messages"},
					},
				})
			case "sidebar.dms":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":  true,
					"ims": []map[string]any{{"id": "D_SUB2", "user": "U2", "is_open": true}},
				})
			case "conversations.genericInfo":
				if host != "ent" {
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "channel_not_found"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": true,
					"channels": []map[string]any{
						{"id": "C_SUB3", "name": "sub3-priv", "is_channel": true, "is_private": true, "is_member": true, "context_team_id": "T3"},
					},
				})
			case "conversations.history":
				mu.Lock()
				histHosts = append(histHosts, host+":"+r.PostForm.Get("token"))
				mu.Unlock()
				if host != "ent" && r.PostForm.Get("channel") == "C_SUB2" {
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "channel_not_found"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":       true,
					"messages": []map[string]any{{"ts": "2.0", "user": "U2", "text": "hello from sub2"}},
				})
			case "team.info":
				if r.PostForm.Get("team") == "E1" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"ok": true,
						"team": map[string]any{
							"id": "E1", "name": "Full Org", "domain": "fullorg",
							"icon": map[string]any{"image_88": "https://img.example/org-88.png"},
						},
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": true,
					"team": map[string]any{
						"id": "T1", "name": "Sub-Workspace 1", "domain": "sub1", "enterprise_id": "E1",
						"icon": map[string]any{"image_88": "https://img.example/sub1-88.png"},
					},
				})
			case "team.prefs.get":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":    true,
					"prefs": map[string]any{"use_workspace_icon_for_single_workspace_users": true},
				})
			case "users.prefs.get":
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "prefs": map[string]any{}})
			case "experiments.getByUser":
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "assignments": map[string]any{}})
			case "stars.list":
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "items": []any{}})
			case "saved.list":
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "saved_items": []any{}})
			case "emoji.list":
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "emoji": map[string]any{}})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			}
		}))
		defer srv.Close()

		c := slack.New(slack.Creds{
			Token: "xoxc-t1", EnterpriseToken: "xoxc-e1", Cookie: "xoxd-1",
			Team: "T1", EnterpriseID: "E1", UserID: "U1",
			TeamURL: srv.URL + "/team/", EnterpriseURL: srv.URL + "/ent/",
		})
		c.EdgeURL = srv.URL + "/edge/"
		a := New(c, store.New(""))
		defer a.Shutdown()

		ctx := context.Background()
		if err := a.Boot(ctx); err != nil {
			t.Fatalf("Boot: %v", err)
		}
		snap := a.Snapshot()
		if snap.Team.Name != "Full Org" {
			t.Errorf("Team.Name = %q, want Full Org", snap.Team.Name)
		}
		if snap.Team.Icon != "https://img.example/org-88.png" {
			t.Errorf("Team.Icon = %q, want org icon", snap.Team.Icon)
		}

		gotIDs := make([]string, 0, len(snap.Convs))
		for _, cv := range snap.Convs {
			gotIDs = append(gotIDs, cv.ID)
		}
		for _, want := range []string{"C_SUB1", "C_SUB2", "C_SUB3", "D_SUB2"} {
			if !slices.Contains(gotIDs, want) {
				t.Errorf("missing org-wide conversation %s; got %v", want, gotIDs)
			}
		}
		for _, unwanted := range []string{"C_ARCH", "C_LEFT"} {
			if slices.Contains(gotIDs, unwanted) {
				t.Errorf("unwanted conversation %s appeared in snapshot; got %v", unwanted, gotIDs)
			}
		}

		var classes []string
		for _, sec := range snap.Sections {
			if sec.ID == "L_CUSTOM" {
				classes = sec.Channels
			}
		}
		if !slices.Contains(classes, "C_SUB2") || !slices.Contains(classes, "C_SUB3") {
			t.Errorf("Classes section = %v, want C_SUB2 and C_SUB3", classes)
		}

		// Opening a channel from sub-workspace T2 must route through the org host.
		page, err := a.History(ctx, "C_SUB2", "")
		if err != nil {
			t.Fatalf("History(C_SUB2): %v", err)
		}
		if len(page.Messages) != 1 || page.Messages[0].Text != "hello from sub2" {
			t.Errorf("History(C_SUB2) = %+v", page.Messages)
		}
		mu.Lock()
		defer mu.Unlock()
		if edgeBatches == 0 {
			t.Error("expected edge channels/info hydration call")
		}
		if len(histHosts) == 0 || histHosts[0] != "ent:xoxc-e1" {
			t.Errorf("conversations.history went to %v, want ent:xoxc-e1", histHosts)
		}
	})

	t.Run("GridSingleWorkspaceAndTeamRenameDisplay", func(t *testing.T) {
		a, f := testApp(t)
		a.C.Creds.EnterpriseID, a.C.Creds.Team = "E1", "T1"
		a.S.Lock()
		a.S.TeamID, a.S.TeamName = "T1", "Solo Workspace"
		a.S.Unlock()
		a.setTeamName("T1", "Solo Workspace")
		a.S.PutUsers([]slack.User{{ID: "USELF", Name: "me", EnterpriseUser: &slack.EnterpriseUser{
			ID: "USELF", EnterpriseID: "E1", EnterpriseName: "Parent Org", Teams: []string{"T1"},
		}}})
		f.reply["team.prefs.get"] = `{"ok":true,"prefs":{"use_workspace_icon_for_single_workspace_users":true}}`
		f.reply["team.info"] = `{"ok":true,"team":{"id":"T1","name":"Solo Workspace","icon":{"image_88":"https://img.example/ws.png"}}}`
		close(a.ready)

		a.refreshTeamIcon(context.Background())
		if got := a.Snapshot().Team.Name; got != "Solo Workspace" {
			t.Fatalf("single-workspace Grid Team.Name = %q, want Solo Workspace", got)
		}

		// Multi-workspace user switches display to the org name; a sub-workspace
		// team_rename must not clobber the org name, while an org rename updates it.
		a.S.PutUsers([]slack.User{{ID: "USELF", Name: "me", EnterpriseUser: &slack.EnterpriseUser{
			ID: "USELF", EnterpriseID: "E1", EnterpriseName: "Parent Org", Teams: []string{"T1", "T2"},
		}}})
		f.reply["team.info"] = `{"ok":true,"team":{"id":"E1","name":"Parent Org","icon":{"image_88":"https://img.example/org.png"}}}`
		a.refreshTeamIcon(context.Background())
		if got := a.Snapshot().Team.Name; got != "Parent Org" {
			t.Fatalf("multi-workspace Grid Team.Name = %q, want Parent Org", got)
		}
		a.handle(rtm("team_rename", map[string]any{"team_id": "T1", "name": "Renamed Sub-Workspace"}))
		if got := a.Snapshot().Team.Name; got != "Parent Org" {
			t.Errorf("sub-workspace rename clobbered org name: %q", got)
		}
		a.handle(rtm("team_rename", map[string]any{"team_id": "E1", "name": "Renamed Org"}))
		if got := a.Snapshot().Team.Name; got != "Renamed Org" {
			t.Errorf("org rename did not update Team.Name: %q", got)
		}
	})
}
