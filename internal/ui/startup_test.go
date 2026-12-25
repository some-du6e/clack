package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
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

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/uiguard"
)

// sidebarSig is the sidebar's rows as "kind:key:label".
func sidebarSig(a *App) []string {
	out := make([]string, 0, len(a.sidebar.rows))
	for _, r := range a.sidebar.rows {
		out = append(out, fmt.Sprintf("%d:%s:%s", r.kind, r.key, r.label))
	}
	return out
}

// unreadSig is each sidebar conversation's unread state.
func unreadSig(a *App) map[string]string {
	out := map[string]string{}
	for id, c := range a.model().Convs {
		out[id] = fmt.Sprintf("%v/%d", c.Unread, c.Mentions)
	}
	return out
}

// headerSig is ch's tab bar and facepile as drawn.
func headerSig(a *App, ch string) string {
	var tabs []string
	for _, t := range a.data.tabCache[ch] {
		tabs = append(tabs, t.key+":"+t.label+":"+t.icon)
	}
	sd := a.data.side[ch]
	if sd == nil {
		sd = &chSide{}
	}
	return fmt.Sprintf("tabs=%s members=%v num=%d", strings.Join(tabs, ","), sd.members, sd.num)
}

// setUIRoute makes the next start in home open on route (ui.json, as a
// returning user's), keeping the rest of ui.json.
func setUIRoute(t *testing.T, home, route string) {
	t.Helper()
	p := filepath.Join(home, "ui.json")
	m := map[string]any{}
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	m["route"] = route
	if ch, ok := strings.CutPrefix(route, "c/"); ok {
		m["last_channel"] = ch
	}
	m["realtime"] = false
	b, _ := json.Marshal(m)
	writeFile(t, p, b)
}

// holdCalls holds fs's answers to methods until release (also run at
// cleanup); held counts the calls waiting.
func holdCalls(t *testing.T, fs *fakeslack.Server, methods ...string) (release func(), held func() int) {
	t.Helper()
	ch := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	n := 0
	release = func() { once.Do(func() { close(ch) }) }
	fs.SetHook(func(m string, _ url.Values) (any, bool) {
		if slices.Contains(methods, m) {
			select {
			case <-ch:
			default:
				mu.Lock()
				n++
				mu.Unlock()
				<-ch
			}
		}
		return nil, false
	})
	t.Cleanup(func() { release(); fs.SetHook(nil) })
	return release, func() int { mu.Lock(); defer mu.Unlock(); return n }
}

func TestStartup(t *testing.T) {
	t.Run("WarmBootRevealsBeforeNetwork", testWarmBootRevealsBeforeNetwork)
	t.Run("WarmBootWithoutCachedHeader", testWarmBootWithoutCachedHeader)
	t.Run("MergeTabReads", testMergeTabReads)
	t.Run("ConvoCacheKeepsTheChannelInUse", testConvoCacheKeepsTheChannelInUse)
}

// A warm start renders from disk, the way Slack renders from its
// persisted store on a warm boot: with users.conversations, users.prefs
// and the restored channel's header reads (conversations.info, files.info,
// bookmarks.list) all held, the boot placeholder's data gates open from
// the boot data and the header cache, the sidebar is the last session's
// (same rows, same unread state) and so is the channel's tab bar. When
// Slack then answers with the same data, nothing on screen changes.
func testWarmBootRevealsBeforeNetwork(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	home := freezeHome(t)    // background writers may land a file just after the test
	ch := fs.ChannelIDs()[0] // read, with a canvas tab and a Files tab

	// session 1: a full boot, the channel's header read, quit
	e := startEnv(t, fs, home)
	e.waitReady()
	e.openChannel(ch)
	e.until("the channel's header", 10*time.Second, func() bool { return e.a.data.tabsDone[ch] && len(e.a.data.tabCache[ch]) > 0 })
	e.settle(400 * time.Millisecond)
	wantRows, wantUnread, wantHeader := sidebarSig(e.a), unreadSig(e.a), headerSig(e.a, ch)
	if len(wantRows) < 10 {
		t.Fatalf("session 1's sidebar has %d rows", len(wantRows))
	}
	<-e.a.data.stop()
	e.shutdown()
	for _, n := range []string{store.BootDataFile, store.HeadersFile, "meta.json"} {
		fi, err := os.Stat(filepath.Join(home, "cache", n))
		if err != nil {
			t.Fatalf("session 1 left no %s: %v", n, err)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %o, want 0600", n, fi.Mode().Perm())
		}
	}
	setUIRoute(t, home, "c/"+ch)

	// session 2: Slack's boot data and the header's reads are held
	release, held := holdCalls(t, fs, "users.conversations", "users.prefs.get", "conversations.info", "files.info", "bookmarks.list")
	t0 := time.Now()
	e2 := startEnv(t, fs, home)
	a := e2.a
	gate := func() string { return a.revealBlocker(time.Now()) }
	e2.until("the boot placeholder's data gates", 10*time.Second, func() bool {
		b := gate()
		return b != "boot data" && b != "channel header" && b != "fonts"
	})
	opened := time.Since(t0)
	t.Logf("warm start: the placeholder's data gates opened %v after start with the network held (blocker now %q)", opened.Round(time.Millisecond), gate())
	if !a.data.booted.IsZero() {
		t.Fatal("core finished booting while users.conversations was held")
	}
	if a.data.warmAt.IsZero() || !a.data.core.Warm() {
		t.Fatal("session 2 didn't render from the boot data")
	}
	if held() == 0 {
		t.Fatal("no call was held (the hook never ran)")
	}
	e2.settle(200 * time.Millisecond)
	if got := sidebarSig(a); !slices.Equal(got, wantRows) {
		t.Errorf("the warm sidebar isn't session 1's: %s", rowsDiff(got, wantRows))
	}
	for id, w := range wantUnread {
		if g := unreadSig(a)[id]; g != w {
			t.Errorf("%s: warm unread %s, want session 1's %s", id, g, w)
		}
	}
	if got := headerSig(a, ch); got != wantHeader {
		t.Errorf("the restored channel's header from the cache:\n got %s\nwant %s", got, wantHeader)
	}

	// Slack answers with the same data: the same frame
	rows, unread, header := sidebarSig(a), unreadSig(a), headerSig(a, ch)
	cached, _ := a.data.core.CachedHeader(ch)
	release()
	e2.waitReady()
	e2.until("the header revalidated", 10*time.Second, func() bool {
		h, _ := a.data.core.CachedHeader(ch)
		return h.At > cached.At
	})
	e2.settle(600 * time.Millisecond)
	if got := sidebarSig(a); !slices.Equal(got, rows) {
		t.Errorf("the sidebar changed when Slack answered with the same data: %s", rowsDiff(got, rows))
	}
	for id, w := range unread {
		if g := unreadSig(a)[id]; g != w {
			t.Errorf("%s: unread %s after Slack answered, was %s", id, g, w)
		}
	}
	if got := headerSig(a, ch); got != header {
		t.Errorf("the header changed when its reads answered the same:\n got %s\nwant %s", got, header)
	}
}

// rowsDiff says how got differs from want: rows only in one of them, else
// the first position where the order differs.
func rowsDiff(got, want []string) string {
	in := func(s []string) map[string]bool {
		m := map[string]bool{}
		for _, x := range s {
			m[x] = true
		}
		return m
	}
	g, w := in(got), in(want)
	var extra, missing []string
	for _, x := range got {
		if !w[x] {
			extra = append(extra, x)
		}
	}
	for _, x := range want {
		if !g[x] {
			missing = append(missing, x)
		}
	}
	if len(extra)+len(missing) > 0 {
		return fmt.Sprintf("%d rows, want %d; extra %v; missing %v", len(got), len(want), extra, missing)
	}
	for i := range got {
		if got[i] != want[i] {
			return fmt.Sprintf("the same rows, reordered from %d: got %q, want %q", i, got[i], want[i])
		}
	}
	return "equal"
}

// The UI goroutine never waits for core's Boot: with users.conversations
// held (Boot can't finish), a start restored to each page lays out its
// frames, and on a channel the composer's autocomplete runs. A core call
// that would wait is recorded by uiguard (backend.go's boot-wait hook);
// a frame that waits anyway is caught by the watchdog below, which then
// lets Boot finish so the test can end. α.89 painted nothing for 2.3 s
// on a launch restored to Activity: its first frame waited in Snapshot.
func TestUINeverWaitsForBoot(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	ch := fs.ChannelIDs()[1]
	for _, route := range []string{"activity", "unreads", "threads", "later", "c/" + ch} {
		for _, warm := range []bool{false, true} {
			t.Run(strings.ReplaceAll(route, "/", "_")+map[bool]string{false: "-cold", true: "-warm"}[warm], func(t *testing.T) {
				home := freezeHome(t)
				if warm { // a session before this one wrote the caches
					e := startEnv(t, fs, home)
					e.waitReady()
					e.settle(200 * time.Millisecond)
					<-e.a.data.stop()
					e.shutdown()
				}
				setUIRoute(t, home, route)
				release, _ := holdCalls(t, fs, "users.conversations")
				uiguard.Reset()
				uiguard.MarkUI()
				defer uiguard.Unmark()
				e := startEnv(t, fs, home)
				frame := func(what string) {
					t.Helper()
					stuck := time.AfterFunc(5*time.Second, func() {
						buf := make([]byte, 1<<20)
						n := runtime.Stack(buf, true)
						t.Errorf("%s: a frame waited 5 s with Boot held:\n%s", what, buf[:n])
						release() // let it finish
					})
					e.frame()
					stuck.Stop()
				}
				for i := 0; i < 5; i++ {
					frame("first frames")
					time.Sleep(10 * time.Millisecond)
				}
				if warm {
					for dl := time.Now().Add(5 * time.Second); e.a.data.warmAt.IsZero() && time.Now().Before(dl); {
						frame("the warm sidebar")
						time.Sleep(5 * time.Millisecond)
					}
					if e.a.data.warmAt.IsZero() {
						t.Error("the warm start's boot data never rendered")
					}
				}
				for i := 0; i < 20; i++ {
					frame("frames before boot")
					time.Sleep(5 * time.Millisecond)
				}
				if route == "c/"+ch {
					e.click(composerPoint(e))
					frame("composer focused")
					e.typeText("@a")
					for i := 0; i < 5; i++ {
						frame("composer autocomplete")
					}
				}
				if !e.a.data.booted.IsZero() {
					t.Fatal("core booted while users.conversations was held")
				}
				if v := uiguard.Violations(); len(v) > 0 {
					t.Errorf("waited for boot on the UI goroutine: %v", v)
				}
				release()
				e.waitReady()
			})
		}
	}
}

// composerPoint is inside the open channel's message box (bottom of the
// window, right of the sidebar).
func composerPoint(e *perfEnv) image.Point {
	return image.Pt(int(float32(e.size.X)*0.6), e.size.Y-60)
}

// A warm start whose restored channel's header isn't in the header cache
// (opened after the last save, or its last read failed) still reveals from
// the boot data: Slack's warm boot renders whatever its persisted store
// has, with every boot API nonblocking. The tabs come with their read.
// And a change made before Boot finished (a star) shows at once: the
// sidebar reads the store from DataReady on, not after Boot.
func testWarmBootWithoutCachedHeader(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	home := freezeHome(t)
	cached, uncached := fs.ChannelIDs()[0], fs.ChannelIDs()[2]
	e := startEnv(t, fs, home)
	e.waitReady()
	e.openChannel(cached)
	e.until("the header", 10*time.Second, func() bool { return e.a.data.tabsDone[cached] })
	e.settle(200 * time.Millisecond)
	<-e.a.data.stop()
	e.shutdown()
	setUIRoute(t, home, "c/"+uncached)

	release, _ := holdCalls(t, fs, "users.conversations", "conversations.info")
	e2 := startEnv(t, fs, home)
	a := e2.a
	if _, ok := a.data.core.CachedHeader(uncached); ok {
		t.Fatalf("%s has a cached header: pick another", uncached)
	}
	e2.until("the boot placeholder's data gates", 10*time.Second, func() bool {
		b := a.revealBlocker(time.Now())
		return b != "boot data" && b != "channel header" && b != "fonts"
	})
	if !a.data.booted.IsZero() || a.data.tabsDone[uncached] {
		t.Fatalf("revealed on the network's answers (booted %v, header read %v), not the boot data", !a.data.booted.IsZero(), a.data.tabsDone[uncached])
	}

	// a star before Boot finished shows in the sidebar before Boot does
	star := ""
	for _, id := range fs.ChannelIDs()[3:] {
		if c := a.model().Convs[id]; c != nil && !c.Starred && c.Kind == "channel" {
			star = id
			break
		}
	}
	if star == "" {
		t.Fatal("no unstarred channel in the warm sidebar")
	}
	if err := a.data.core.Star(context.Background(), star, true); err != nil {
		t.Fatal(err)
	}
	e2.until("the star in the sidebar", 5*time.Second, func() bool {
		c := a.model().Convs[star]
		return c != nil && c.Starred
	})
	if !a.data.booted.IsZero() {
		t.Fatal("Boot finished with users.conversations held")
	}
	release()
	e2.waitReady()
	e2.settle(300 * time.Millisecond)
	if c := a.model().Convs[star]; c == nil || !c.Starred {
		t.Error("the star was undone when Boot answered")
	}
}

// A tab read whose file or bookmarks read failed keeps those parts from
// the last good read (the header cache), and isn't complete (never
// cached) while a part is still unknown.
func testMergeTabReads(t *testing.T) {
	prev := []core.Tab{
		{ID: "t1", Type: "canvas", FileID: "F1", Title: "Project plan", FileTitle: "Project plan"},
		{ID: "t2", Type: "folder", Title: "Bookmarks", Bookmarks: []core.Bookmark{{ID: "b1", Title: "Docs"}}},
		{ID: "t4", Type: "canvas", FileID: "F4", Title: "Old file"},
	}
	ts := []core.Tab{
		{ID: "t1", Type: "canvas", FileID: "F1", Title: "Untitled", TitleUnknown: true},
		{ID: "t2", Type: "folder", Title: "Bookmarks", BookmarksUnknown: true},
		{ID: "t3", Type: "canvas", FileID: "F3", Title: "Untitled", TitleUnknown: true}, // new: nothing to keep
		{ID: "t4", Type: "canvas", FileID: "F5", Title: "Untitled", TitleUnknown: true}, // points at another file now
	}
	got := mergeTabReads(ts, prev)
	if got[0].Title != "Project plan" || got[0].TitleUnknown {
		t.Errorf("t1: %+v", got[0])
	}
	if len(got[1].Bookmarks) != 1 || got[1].BookmarksUnknown {
		t.Errorf("t2: %+v", got[1])
	}
	if !got[2].TitleUnknown || !got[3].TitleUnknown || got[3].Title != "Untitled" {
		t.Errorf("t3/t4 were filled: %+v %+v", got[2], got[3])
	}
	if ts[0].Title != "Untitled" {
		t.Error("mergeTabReads changed its input")
	}
	if tabsComplete(got) || !tabsComplete(got[:2]) {
		t.Error("tabsComplete")
	}
}

func TestHeaderCases(t *testing.T) {
	t.Run("CacheFillsAnEarlyFailedRead", testHeaderCacheFillsAnEarlyFailedRead)
	t.Run("CountLandsAfterPage", testHeaderCountLandsAfterPage)
}

// A header read that failed or came back partial before the header cache
// loaded (an offline warm start reads at once, the cache waits for
// meta.json) doesn't keep the cache out: when it loads, the cached tab bar
// fills the failed read and the gaps of the partial one (whose known parts
// win); a read that answered every part keeps the cache out.
func testHeaderCacheFillsAnEarlyFailedRead(t *testing.T) {
	c := core.New(slack.New(slack.Creds{Token: "xoxc-test", UserID: "USELF", Team: "T1", TeamURL: "http://127.0.0.1:1/"}), store.New(""))
	b := newBackend(c, "")
	const ch = "C1"
	labels := func() []string {
		var out []string
		for _, t := range b.tabCache[ch] {
			out = append(out, t.label)
		}
		return out
	}
	// the read failed first: an empty bar, done
	b.tabsDone = map[string]bool{ch: true}
	b.headerReads = map[string]headerRead{ch: {}}
	c.SetCachedHeader(ch, core.ChannelHeader{Tabs: []core.Tab{{ID: "t1", Type: "canvas", FileID: "F1", Title: "Plan"}}, Num: 5, Members: []string{"U1"}})
	if !b.headerFromCache(ch) || !slices.Equal(labels(), []string{"Plan"}) || b.side[ch].num != 5 {
		t.Fatalf("after a failed read: tabs %v, side %+v", labels(), b.side[ch])
	}
	// a partial read: t1's title unknown (the cache's fills it), t2 new
	b.headerReads[ch] = headerRead{tabs: []core.Tab{
		{ID: "t1", Type: "canvas", FileID: "F1", Title: "Untitled", TitleUnknown: true},
		{ID: "t2", Type: "canvas", FileID: "F2", Title: "Fresh"}}}
	if !b.headerFromCache(ch) || !slices.Equal(labels(), []string{"Plan", "Fresh"}) {
		t.Errorf("after a partial read: %v", labels())
	}
	// a complete read: the cache doesn't override it
	b.headerReads[ch] = headerRead{complete: true, tabs: []core.Tab{{ID: "t2", Type: "canvas", FileID: "F2", Title: "Fresh"}}}
	if b.headerFromCache(ch) {
		t.Error("the cache filled over a complete read")
	}
}

// Switching around the app: a channel's page doesn't wait for its
// header's member count, a press on a sidebar row starts the channel's
// history read before the release (Slack's prefetchPointerdownHistory),
// and the view caches keep the views used most recently. Synthetic data
// (internal/fakeslack) only.

// The channel's messages show while edge users/counts is still out (core
// History's side read), and the header's count draws when it lands: the
// "member_count" event. conversations.info fails here, so the header's own
// read (backend.opened's ChannelInfo) can't be what brings it.
func testHeaderCountLandsAfterPage(t *testing.T) {
	e, fs := organizeEnv(t, nil)
	// a member channel nothing opened yet (boot opens one; its header read
	// its count)
	ch := ""
	for _, s := range e.a.model().Sections {
		for _, id := range s.Rows {
			c := e.a.model().conv(id)
			if c == nil || c.Kind != "channel" || c.Preview || c.Archived || c.File || id == e.a.router.Current().Channel() {
				continue
			}
			if _, ok := e.a.data.core.MemberCountCached(id); !ok && ch == "" {
				ch = id
			}
		}
	}
	if ch == "" {
		t.Fatal("no member channel without a member count in the sidebar")
	}
	const people = 4321
	hold := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(hold) }) }
	t.Cleanup(release)
	fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
		var c string
		_ = json.Unmarshal(body["channel"], &c)
		if method != "edge/users/counts" || c != ch {
			return nil, false
		}
		<-hold
		return map[string]any{"ok": true, "counts": map[string]int{"people": people, "members": people, "everyone": people}}, true
	})
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		if method == "conversations.info" && form.Get("channel") == ch {
			return map[string]any{"ok": false, "error": "fatal_error"}, true
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetHook(nil); fs.SetEdgeHook(nil) })

	e.openChannel(ch)
	e.until("the channel's messages while users/counts is out", 10*time.Second, func() bool {
		l, ok := e.a.convoFor(ch, "").list.(channelList)
		if !ok {
			return false
		}
		msgs, loaded, _ := l.LayoutSig()
		return loaded && msgs > 0
	})
	if c := e.a.model().conv(ch); c == nil || c.NumMembers == people {
		t.Fatalf("the header has users/counts' count before it answered: %+v", c)
	}
	release()
	e.until("the header's member count", 10*time.Second, func() bool {
		c := e.a.model().conv(ch)
		return c != nil && c.NumMembers == people
	})
	if !frameStrings(e)[itoa(people)] {
		t.Errorf("the header doesn't draw the count %d", people)
	}
}

// A primary press on a sidebar row starts the channel's history read
// before the release; the click's view takes that load (one
// conversations.history). A Shift press, the open conversation's row, and
// an account outside pointerdown_history_prefetch's treatment prefetch
// nothing.
func TestSidebarPressPrefetchesHistory(t *testing.T) {
	e, fs := organizeEnv(t, nil)
	c := e.a.Core()
	var mu sync.Mutex
	reads := map[string]int{}
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		if method == "conversations.history" && form.Get("latest") == "" {
			mu.Lock()
			reads[form.Get("channel")]++
			mu.Unlock()
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetHook(nil) })
	readsOf := func(ch string) int { mu.Lock(); defer mu.Unlock(); return reads[ch] }

	// read channel rows nothing loaded yet (unread ones may be prefetched
	// at boot), not the open one
	var cold []string
	for _, r := range e.a.sidebar.rows {
		if r.kind != sbConv {
			continue
		}
		cv := e.a.model().conv(r.key)
		if cv == nil || cv.Kind != "channel" || cv.Unread || cv.Preview || cv.Archived || cv.File ||
			r.key == e.a.router.Current().Channel() || c.S.Timeline(r.key) != nil || readsOf(r.key) > 0 {
			continue
		}
		cold = append(cold, r.key)
	}
	if len(cold) < 3 {
		t.Fatalf("%d cold channel rows, want 3", len(cold))
	}
	at := func(ch string) f32.Point {
		p := e.sbRowPoint(t, ch)
		return f32.Pt(float32(p.X), float32(p.Y))
	}
	press := func(pt f32.Point, mods key.Modifiers) {
		e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt, Modifiers: mods})
		e.frame()
		e.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt, Modifiers: mods})
		e.frame()
	}
	release := func(pt f32.Point, mods key.Modifiers) {
		e.r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt, Modifiers: mods})
		e.frame()
		e.frame()
	}
	waitRead := func(ch string) bool {
		for dl := time.Now().Add(5 * time.Second); time.Now().Before(dl); time.Sleep(5 * time.Millisecond) {
			if readsOf(ch) > 0 {
				return true
			}
		}
		return false
	}
	noRead := func(ch, why string) {
		t.Helper()
		for dl := time.Now().Add(300 * time.Millisecond); time.Now().Before(dl); time.Sleep(10 * time.Millisecond) {
			e.frame()
		}
		if n := readsOf(ch); n > 0 {
			t.Errorf("%s: %d history reads for %s before the release", why, n, ch)
		}
	}

	// the account's group, then the press
	c.SetExperimentGroup("pointerdown_history_prefetch", "treatment")
	ch := cold[0]
	pt := at(ch)
	press(pt, 0)
	if !waitRead(ch) {
		t.Fatalf("the press on %s's row started no history read", ch)
	}
	if cur := e.a.router.Current().Channel(); cur == ch {
		t.Fatal("the press navigated before the release")
	}
	release(pt, 0)
	if cur := e.a.router.Current().Channel(); cur != ch {
		t.Fatalf("the click opened %q, want %s", cur, ch)
	}
	e.until("the channel's messages", 10*time.Second, func() bool {
		l, ok := e.a.convoFor(ch, "").list.(channelList)
		if !ok {
			return false
		}
		msgs, loaded, _ := l.LayoutSig()
		return loaded && msgs > 0
	})
	if n := readsOf(ch); n != 1 {
		t.Errorf("%d history reads for %s, want the press's one (the view takes it)", n, ch)
	}

	// Shift: no prefetch (Slack's handlePointerDown ignores modified presses)
	shift := cold[1]
	pt = at(shift)
	press(pt, key.ModShift)
	noRead(shift, "Shift press")
	release(pt, key.ModShift)

	// the open conversation's row: nothing to prefetch
	e.openChannel(cold[0])
	pt = at(cold[0])
	before := readsOf(cold[0])
	press(pt, 0)
	if n := readsOf(cold[0]); n != before {
		t.Errorf("a press on the open conversation's row read its history again (%d → %d)", before, n)
	}
	release(pt, 0)

	// not in the treatment: Slack doesn't prefetch
	c.SetExperimentGroup("pointerdown_history_prefetch", "control")
	off := cold[2]
	pt = at(off)
	press(pt, 0)
	noRead(off, "control group")
	release(pt, 0)

	// d7's app_dm: a DM only with a person the member store holds
	person := ""
	for _, cv := range e.a.model().Convs {
		if cv.Kind == "im" && cv.User != "" && cv.User != "USLACKBOT" {
			if u, ok := c.User(cv.User); ok && !u.IsBot {
				person = cv.User
				break
			}
		}
	}
	if person == "" {
		t.Fatal("no DM with a person in the sidebar")
	}
	for _, x := range []struct {
		cv   convInfo
		want bool
	}{
		{convInfo{Kind: "channel"}, true},
		{convInfo{Kind: "im", User: person}, true},
		{convInfo{Kind: "im", User: "U0NOTLOADED1"}, false}, // a partner not loaded yet
		{convInfo{Kind: "im", User: "USLACKBOT"}, false},
		{convInfo{Kind: "im", User: "USLACK"}, false},
		{convInfo{Kind: "app", User: person}, false},
	} {
		if got := e.a.sbPrefetchDM(&x.cv); got != x.want {
			t.Errorf("sbPrefetchDM(%s %s) = %v, want %v", x.cv.Kind, x.cv.User, got, x.want)
		}
	}
}

// The conversation views kept are the ones used most recently: a channel
// open all along survives 40 other conversations opened after it. The
// cache used to let views go in the order they were made, so the channel
// opened first went first however often it was used.
func testConvoCacheKeepsTheChannelInUse(t *testing.T) {
	sz := fakeslack.Small
	sz.Channels = 45
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	ids := fs.ChannelIDs()
	freq := ids[0]
	keep := e.a.convoFor(freq, "")
	for _, id := range ids[1:41] {
		e.a.convoFor(id, "")
		e.a.convoFor(freq, "") // drawn every frame while it's open
	}
	if got := e.a.convos[freq+"/"]; got != keep {
		t.Errorf("the channel used all along was let go (%v)", got)
	}
	if n := len(e.a.convos); n > maxConvos {
		t.Errorf("%d conversation views kept, want at most %d", n, maxConvos)
	}
	if e.a.convos[ids[1]+"/"] != nil {
		t.Error("the least recently used conversation is still kept")
	}

	// the page views (App.view) the same way
	mk := func() View { return &paneStub{a: e.a, title: "synthetic"} }
	page := e.a.view("lru-test/frequent", mk)
	for i := 0; i < 40; i++ {
		e.a.view(Route(fmt.Sprintf("lru-test/other-%d", i)), mk)
		e.a.view("lru-test/frequent", mk)
	}
	if got := e.a.views["lru-test/frequent"]; got != page {
		t.Error("the page view used all along was let go")
	}
	if _, ok := e.a.views["lru-test/other-0"]; ok {
		t.Error("the least recently used page view is still kept")
	}
	var calls atomic.Int32
	e.a.view("lru-test/frequent", func() View { calls.Add(1); return mk() })
	if calls.Load() != 0 {
		t.Error("the kept page view was built again")
	}
}
