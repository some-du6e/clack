package ui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"
	"github.com/some-du6e/clack/internal/ui/menubar"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// rateLimited is desktop.RateLimitError's shape.
type rateLimited struct{ until time.Time }

func (e rateLimited) Error() string      { return "403 rate limited" }
func (e rateLimited) RetryAt() time.Time { return e.until }

// statusErr is desktop.StatusError's shape.
type statusErr string

func (e statusErr) Error() string      { return "update check: " + string(e) }
func (e statusErr) HTTPStatus() string { return string(e) }

var offline = &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: network is unreachable")}

func TestUpdateCases(t *testing.T) {
	t.Run("SchedWallClock", testUpdateSchedWallClock)
	t.Run("SchedPersists", testUpdateSchedPersists)
	t.Run("LoopSchedule", testUpdateLoopSchedule)
	t.Run("CheckNowStates", testUpdateCheckNowStates)
	t.Run("SchedPending", testUpdateSchedPending)
	t.Run("LoopPending", testUpdateLoopPending)
	t.Run("ProgressText", testUpdateProgressText)
	t.Run("ProgressThrottle", testUpdateProgressThrottle)
	t.Run("ProgressRowCancelRetry", testUpdateProgressRowCancelRetry)
}

// The schedule is wall clock: an hour between automatic checks, counted
// across sleeps (the "slept 10 h" jump), errors retried sooner, GitHub's
// rate limit waited out, a clock set back not freezing checks forever.
func testUpdateSchedWallClock(t *testing.T) {
	t0 := time.Date(2026, 11, 8, 9, 0, 0, 0, time.Local)
	back := updateSched{Last: t0}
	back.record(t0, ErrUpdatePending)
	if back.due(t0) || !back.due(t0.Add(-48*time.Hour)) {
		t.Fatal("pending release retry must respect backoff but recover from clock rollback")
	}
	var s updateSched
	if !s.due(t0) {
		t.Fatal("never checked: not due")
	}
	s.record(t0, nil)
	for _, d := range []time.Duration{0, 5 * time.Minute, 59 * time.Minute} {
		if s.due(t0.Add(d)) {
			t.Errorf("due %v after a check", d)
		}
	}
	if !s.due(t0.Add(time.Hour)) {
		t.Error("not due an hour later")
	}
	// A monotonic reading would say only minutes passed across a sleep;
	// Round(0) compares the wall clock, which says 10 h.
	woke := time.Now().Add(10 * time.Hour) // carries a monotonic reading
	var s2 updateSched
	s2.record(time.Now(), nil)
	if !s2.due(woke) {
		t.Error("not due after sleeping 10 h")
	}
	if s2.due(time.Now().Add(30 * time.Minute)) {
		t.Error("due 30 min after a check")
	}
	if strings.Contains(s2.Last.String(), "m=") {
		t.Errorf("the last check keeps a monotonic reading: %v", s2.Last)
	}

	// a failed check: retried after 5, 10, 20… minutes, at most hourly
	s3 := updateSched{Last: t0}
	now := t0.Add(2 * time.Hour)
	want := []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 40 * time.Minute, time.Hour, time.Hour}
	for i, w := range want {
		s3.record(now, offline)
		if s3.due(now.Add(w - time.Second)) {
			t.Errorf("failure %d: due before %v", i+1, w)
		}
		if !s3.due(now.Add(w)) {
			t.Errorf("failure %d: not due after %v", i+1, w)
		}
		now = now.Add(w)
	}
	s3.record(now, nil)
	if s3.fails != 0 || !s3.retry.IsZero() || s3.due(now.Add(10*time.Minute)) {
		t.Errorf("success didn't reset the backoff: %+v", s3)
	}

	// rate limited for 40 min: nothing before, due after
	s4 := updateSched{Last: t0}
	now = t0.Add(3 * time.Hour)
	s4.record(now, rateLimited{now.Add(40 * time.Minute)})
	if s4.due(now.Add(39 * time.Minute)) {
		t.Error("due while rate limited")
	}
	if until, on := s4.limited(now.Add(time.Minute)); !on || !until.Equal(now.Add(40*time.Minute)) {
		t.Errorf("limited: %v %v", until, on)
	}
	if !s4.due(now.Add(40 * time.Minute)) {
		t.Error("not due once the limit ends")
	}
	// a reset in the past still waits a minute
	s4.record(now, rateLimited{now.Add(-time.Hour)})
	if s4.due(now.Add(30*time.Second)) || !s4.due(now.Add(time.Minute)) {
		t.Error("past reset")
	}

	// the clock was set back a day: check rather than wait a day
	s5 := updateSched{Last: t0.Add(24 * time.Hour)}
	if !s5.due(t0) {
		t.Error("clock set back: not due")
	}
	if s5.due(t0.Add(24*time.Hour - time.Minute)) {
		t.Error("a minute of skew counts as set back")
	}
}

// The schedule survives a restart through ui.json: a relaunch right after
// a check doesn't ask GitHub again.
func testUpdateSchedPersists(t *testing.T) {
	dir := t.TempDir()
	a := New(Options{ConfigDir: dir, NoRealtime: true}, nil)
	at := time.Now().Round(0).Truncate(time.Second)
	s := updateSched{}
	s.record(at, nil)
	a.updateChecked(updateResult{at: at, sched: s})
	a.flushPrefs()
	b := New(Options{ConfigDir: dir, NoRealtime: true}, nil)
	got := b.updateSchedule()
	if !got.Last.Equal(at) || got.due(at.Add(10*time.Minute)) || !got.due(at.Add(time.Hour)) {
		t.Fatalf("after a restart: %+v", got)
	}
	lim := at.Add(30 * time.Minute)
	s.record(at, rateLimited{lim})
	b.updateChecked(updateResult{at: at, err: rateLimited{lim}, sched: s})
	b.flushPrefs()
	c := New(Options{ConfigDir: dir, NoRealtime: true}, nil)
	if got := c.updateSchedule(); !got.Limited.Equal(lim) || got.due(at.Add(29*time.Minute)) {
		t.Fatalf("rate limit after a restart: %+v", got)
	}
}

// fakeCheck is Options.CheckUpdate answering from a script.
type fakeCheck struct {
	calls  atomic.Int32
	mu     sync.Mutex
	answer func() (UpdateInfo, bool, error)
	gate   chan struct{} // non-nil: each call waits for a value
}

func (f *fakeCheck) set(info UpdateInfo, ok bool, err error) {
	f.mu.Lock()
	f.answer = func() (UpdateInfo, bool, error) { return info, ok, err }
	f.mu.Unlock()
}

func (f *fakeCheck) check(ctx context.Context) (UpdateInfo, bool, error) {
	f.calls.Add(1)
	f.mu.Lock()
	gate := f.gate
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.answer()
}

func (f *fakeCheck) setGate(g chan struct{}) {
	f.mu.Lock()
	f.gate = g
	f.mu.Unlock()
}

// fakeClock is updateLoop's clock in a test: wall time set by the test.
type fakeClock struct {
	mu   sync.Mutex
	t    time.Time
	tick chan time.Time
	stop chan struct{}
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

// fire is a tick; the loop has handled it once a second one is taken.
func (c *fakeClock) fire() {
	c.tick <- c.now()
	c.tick <- c.now()
}

func startLoop(t *testing.T, a *App, s updateSched, t0 time.Time) *fakeClock {
	c := &fakeClock{t: t0, tick: make(chan time.Time), stop: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		a.updateLoop(s, updateClock{now: c.now, tick: c.tick, stop: c.stop})
		close(done)
	}()
	t.Cleanup(func() { close(c.stop); <-done })
	return c
}

func waitUpd(t *testing.T, a *App, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		a.drain()
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// The loop against a scripted GitHub: ticks check only when due by the
// wall clock, a 10 h sleep is noticed on the next tick, "Check for
// updates" off stops automatic checks but not Check now, and a rate limit
// holds every request (Check now says so without asking).
func testUpdateLoopSchedule(t *testing.T) {
	SetVersion("v0.1.0-alpha.12")
	t.Cleanup(func() { SetVersion("") })
	f := &fakeCheck{}
	f.set(UpdateInfo{}, false, nil)
	a := New(Options{ConfigDir: t.TempDir(), NoRealtime: true, CheckUpdate: f.check}, nil)
	t0 := time.Date(2026, 11, 8, 9, 0, 0, 0, time.Local)
	clk := startLoop(t, a, updateSched{}, t0)

	clk.fire() // never checked: due
	waitUpd(t, a, "the first check", func() bool { return a.update.check.upToDate })
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("%d checks on the first tick", n)
	}
	if a.prefs.UpdateCheckedAt != t0.Unix() {
		t.Errorf("last check not persisted: %d", a.prefs.UpdateCheckedAt)
	}
	for _, d := range []time.Duration{5 * time.Minute, 30 * time.Minute, 55 * time.Minute} {
		clk.set(t0.Add(d))
		clk.fire()
	}
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("%d checks within the hour", n)
	}
	// slept 10 h: the next tick (or the focus nudge) checks
	clk.set(t0.Add(10 * time.Hour))
	a.nudgeUpdates()
	waitUpd(t, a, "the check after sleeping", func() bool { return f.calls.Load() == 2 })
	clk.fire()
	if n := f.calls.Load(); n != 2 {
		t.Fatalf("%d checks after waking", n)
	}

	// checks off: ticks don't ask, Check now does
	a.toggleUpdateChecks()
	clk.set(t0.Add(20 * time.Hour))
	clk.fire()
	if n := f.calls.Load(); n != 2 {
		t.Fatalf("checked automatically with checks off (%d)", n)
	}
	f.set(UpdateInfo{Tag: "v0.1.0-alpha.14", URL: "https://github.com/r/v0.1.0-alpha.14"}, true, nil)
	a.checkForUpdates(false)
	waitUpd(t, a, "Check now with checks off", func() bool { return a.update.info.Tag == "v0.1.0-alpha.14" })
	if a.update.phase == updNone || !a.update.manual {
		t.Errorf("Check now found an update with checks off: phase %d, manual %v", a.update.phase, a.update.manual)
	}
	a.toggleUpdateChecks()

	// rate limited for 40 min: no automatic check, and Check now answers
	// without asking GitHub (asking only pushes the limit out)
	calls := f.calls.Load()
	T := t0.Add(20*time.Hour + 20*time.Minute)
	lim := T.Add(40 * time.Minute)
	f.set(UpdateInfo{}, false, rateLimited{lim})
	clk.set(T)
	a.checkForUpdates(false)
	waitUpd(t, a, "the rate-limited check", func() bool { return !a.update.check.checking })
	if f.calls.Load() != calls+1 || a.prefs.UpdateLimitedUntil != lim.Unix() {
		t.Fatalf("rate limit: %d calls, limited until %d (want %d)", f.calls.Load()-calls, a.prefs.UpdateLimitedUntil, lim.Unix())
	}
	if !strings.Contains(a.update.check.err, "Try again in 40 minutes") {
		t.Errorf("rate limited: %q", a.update.check.err)
	}
	f.set(UpdateInfo{}, false, nil)
	clk.set(T.Add(10 * time.Minute))
	clk.fire()
	a.checkForUpdates(false)
	waitUpd(t, a, "Check now while limited", func() bool { return !a.update.check.checking })
	if f.calls.Load() != calls+1 {
		t.Fatal("asked GitHub while rate limited")
	}
	if !strings.Contains(a.update.check.err, "Try again in 30 minutes") {
		t.Errorf("rate-limited Check now: %q", a.update.check.err)
	}
	// the limit is over (and the last answer over an hour old): checks resume
	clk.set(lim.Add(5 * time.Minute))
	clk.fire()
	waitUpd(t, a, "the check after the limit", func() bool { return f.calls.Load() == calls+2 })
	waitUpd(t, a, "the limit cleared", func() bool { return a.prefs.UpdateLimitedUntil == 0 && a.update.check.upToDate })
}

func checkApp(t *testing.T, f *fakeCheck, dl *fakeUpdater) *App {
	t.Helper()
	opts := Options{ConfigDir: t.TempDir(), NoRealtime: true, CheckUpdate: f.check}
	if dl != nil {
		opts.DownloadUpdate = func(ctx context.Context, u UpdateInfo, _ func(UpdateProgress)) error {
			dl.downloads.Add(1)
			select {
			case err := <-dl.release:
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		opts.InstallUpdate = func(u UpdateInfo) error { dl.installs.Add(1); return dl.installErr }
	}
	a := New(opts, nil)
	sh := theme.NewShaper()
	a.th.SetShapers(sh, sh)
	if dl != nil {
		a.update.quit = func() { dl.quits++ }
	}
	return a
}

// prefsRow lays out Preferences > Clack > Updates (handling its clicks)
// and returns what the row says.
func prefsRow(a *App, p *prefsModal) updateStatus {
	a.drain()
	p.section = clackTabID
	gtx := ttContext(new(op.Ops), image.Pt(800, 624))
	a.slackcFrame(gtx)
	p.layout(gtx)
	a.drain()
	return a.updateStatusAt(time.Now())
}

// rowClick clicks the row's button, which must read label, and returns
// the row after it.
func rowClick(t *testing.T, a *App, p *prefsModal, label string) updateStatus {
	t.Helper()
	st := a.updateStatusAt(time.Now())
	if st.button != label {
		t.Fatalf("the row's button is %q, want %q (%+v)", st.button, label, st)
	}
	b, ok := p.clicks["update_row"]
	if !ok {
		t.Fatalf("no row button laid out (have %v)", keysOf(p.clicks))
	}
	b.Click()
	return prefsRow(a, p)
}

// Check for Updates' states: Checking for Update, Up to date (with
// when), a newer release with Download → Downloading Update → Restart to
// Apply Update, and errors in plain words, all driven by clicks on the
// Preferences row's one button.
func testUpdateCheckNowStates(t *testing.T) {
	SetVersion("v0.1.0-alpha.12")
	t.Cleanup(func() { SetVersion("") })
	f := &fakeCheck{}
	gate := make(chan struct{})
	f.setGate(gate)
	dl := &fakeUpdater{release: make(chan error, 1)}
	a := checkApp(t, f, dl)
	a.toggleUpdateDownloads() // "Download updates automatically" off: the Download button
	startLoop(t, a, updateSched{}, time.Now())
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}, section: clackTabID}
	click := func(label string) updateStatus { t.Helper(); return rowClick(t, a, p, label) }
	answer := func(info UpdateInfo, ok bool, err error) {
		f.set(info, ok, err)
		gate <- struct{}{}
		waitUpd(t, a, "the answer", func() bool { return !a.update.check.checking })
	}

	if st := prefsRow(a, p); st.title != "Not checked yet." || st.desc != "" || st.button != "Check for Updates" || !st.enabled {
		t.Fatalf("before any check: %+v", st)
	}
	// Checking for Update: the button is disabled, a second click doesn't ask twice
	if st := click("Check for Updates"); st.title != "Checking for Update" || st.enabled {
		t.Fatalf("checking: %+v", st)
	}
	a.checkForUpdates(false)
	answer(UpdateInfo{}, false, nil)
	if st := prefsRow(a, p); st.title != "Up to date" || st.desc != "Checked just now." || !st.enabled {
		t.Fatalf("up to date: %+v", st)
	}
	if n := f.calls.Load(); n != 1 {
		t.Errorf("%d checks for a double click", n)
	}
	if got := a.updateStatusAt(time.Now().Add(42 * time.Minute)).desc; !strings.HasSuffix(got, "Checked 42 minutes ago.") {
		t.Errorf("later: %q", got)
	}

	// errors, in plain words
	for _, c := range []struct {
		err  error
		want string
	}{
		{offline, "Couldn’t reach GitHub. Check your internet connection and try again."},
		{context.DeadlineExceeded, "GitHub didn’t answer in time. Check your internet connection and try again."},
		{statusErr("502 Bad Gateway"), "GitHub couldn’t answer right now (502 Bad Gateway). Try again later."},
	} {
		click("Check for Updates")
		answer(UpdateInfo{}, false, c.err)
		st := prefsRow(a, p)
		if st.title != "Couldn’t update Clack" || st.desc != c.want || st.button != "Check for Updates" || !st.enabled {
			t.Errorf("%v: %+v", c.err, st)
		}
	}
	// (TestUpdateLoopSchedule drives a rate limit through the loop)
	now := time.Now()
	if got := updateErrText(rateLimited{now.Add(12*time.Minute + 5*time.Second)}, now); got != "GitHub is limiting update checks from your network. Try again in 13 minutes." {
		t.Errorf("rate limited: %q", got)
	}
	if got := updateErrText(errors.New("update check: no published release"), now); got != "Couldn’t check for updates: update check: no published release" {
		t.Errorf("other: %q", got)
	}

	// alpha.14 is out: available, Download, downloading, ready, restart
	f.setGate(nil)
	f.set(newerInfo, true, nil)
	click("Check for Updates")
	waitUpd(t, a, "the newer release", func() bool { return a.update.info.Tag == newerInfo.Tag })
	st := prefsRow(a, p)
	if st.title != "An Update Is Available" || st.desc != "Clack v0.1.0-alpha.14 is ready to download." || !st.notes || st.button != "Download" || !st.primary {
		t.Fatalf("available: %+v", st)
	}
	if dl.downloads.Load() != 0 {
		t.Fatal("downloaded with downloads off")
	}
	if a.prefs.UpdateFound != newerInfo.Tag {
		t.Errorf("the found release isn't kept for the next launch: %q", a.prefs.UpdateFound)
	}
	if st := click("Download"); st.title != "Downloading Update" || st.button != "Cancel" || st.primary || !st.bar || st.frac >= 0 {
		t.Fatalf("downloading: %+v", st)
	}
	dl.release <- errors.New("update: the download doesn't match the release's SHA256SUMS")
	waitUpd(t, a, "the failed download", func() bool { return a.update.phase == updAvailable })
	if st := prefsRow(a, p); st.title != "Couldn’t update Clack" || !strings.Contains(st.desc, "SHA256SUMS") || st.button != "Try Again" {
		t.Fatalf("download failed: %+v", st)
	}
	click("Try Again")
	dl.release <- nil
	waitUpd(t, a, "the download", func() bool { return a.update.phase == updReady })
	if st := prefsRow(a, p); st.title != "Restart to Apply Update" || !strings.Contains(st.desc, "Curious what’s new?") || !st.notes || st.button != "Restart Clack" || !st.primary {
		t.Fatalf("ready: %+v", st)
	}
	if dl.installs.Load() != 0 {
		t.Fatal("installed without the click")
	}
	click("Restart Clack")
	waitUpd(t, a, "the install", func() bool { return dl.quits == 1 })
	if dl.installs.Load() != 1 {
		t.Errorf("%d installs", dl.installs.Load())
	}
}

// newerInfo is the release Karim's alpha.12 should have been offered.
var newerInfo = UpdateInfo{Tag: "v0.1.0-alpha.14", URL: "https://github.com/some-du6e/clack/releases/tag/v0.1.0-alpha.14"}

func keysOf(m map[string]*widget.Clickable) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}

// Clack > Check for Updates… (macOS) and the workspace menu's item
// (Linux, Windows) run the same check and answer like Slack's manual
// check (yI, yR): a message box when there's nothing new or it failed;
// a newer release downloads (even with downloads off), the item says
// Downloading Update, then Restart to Apply Update, which installs.
func TestCheckForUpdatesMenus(t *testing.T) {
	SetVersion("v0.1.0-alpha.12")
	t.Cleanup(func() { SetVersion("") })
	f := &fakeCheck{}
	f.set(UpdateInfo{}, false, nil)
	dl := &fakeUpdater{release: make(chan error, 1)}
	a := checkApp(t, f, dl)
	startLoop(t, a, updateSched{}, time.Now())
	var item *menubar.Item
	eachItem(a.macMenus(), func(it menubar.Item) {
		if it.ID == "menuitem-update-status" {
			item = &it
		}
	})
	if item == nil || item.Title != "Check for Updates…" || item.Do == nil {
		t.Fatalf("app menu item: %+v", item)
	}
	if app := a.macMenus()[0]; app.Kind != "app" || app.Items[1].ID != "menuitem-update-status" {
		t.Error("Check for Updates… isn't right after About Clack")
	}
	menuTitle := func() (string, bool) {
		t.Helper()
		title, ok := a.updateMenuItem()
		st := a.menuState(menuKey{update: title, updateOff: !ok}) // signed out: the update item is the shell's own
		return st.Titles[menuUpdate], !st.Disabled[menuUpdate]
	}
	item.Do() // menubar runs it on its own goroutine: it only posts
	waitUpd(t, a, "the menu's check", func() bool { return f.calls.Load() == 1 && !a.update.check.checking })
	if got := a.updateBoxShown(); got != "You’re all good" {
		t.Errorf("up to date: message box %q", got)
	}
	// an error: "Couldn’t update Clack", saying why; it replaces the first box
	f.set(UpdateInfo{}, false, offline)
	item.Do()
	waitUpd(t, a, "the failing check", func() bool { return f.calls.Load() == 2 && !a.update.check.checking })
	if got := a.updateBoxShown(); got != "Couldn’t update Clack" || !strings.HasPrefix(a.update.check.err, "Couldn’t reach GitHub") {
		t.Errorf("error: message box %q (%q)", got, a.update.check.err)
	}
	if n := len(a.overlays); n != 2 || !a.overlays[0].Dismissed() {
		t.Errorf("%d overlays, the first dismissed: %v", n, n > 0 && a.overlays[0].Dismissed())
	}
	a.update.box.(dismisser).Dismiss()

	// a newer release with downloads and checks off: the menu's check
	// downloads it anyway, without a message box
	a.toggleUpdateDownloads()
	a.toggleUpdateChecks()
	f.set(newerInfo, true, nil)
	item.Do()
	waitUpd(t, a, "the newer release", func() bool { return a.update.phase == updDownloading })
	if got := a.updateBoxShown(); got != "" {
		t.Errorf("found: message box %q", got)
	}
	if title, ok := menuTitle(); title != "Downloading Update" || ok {
		t.Errorf("downloading: %q enabled %v", title, ok)
	}
	if a.updatePending() {
		t.Error("the Help dot before the download finished")
	}
	dl.release <- nil
	waitUpd(t, a, "the download", func() bool { return a.update.phase == updReady })
	if title, ok := menuTitle(); title != "Restart to Apply Update" || !ok || !a.updatePending() {
		t.Errorf("ready: %q enabled %v, pending %v", title, ok, a.updatePending())
	}
	if dl.installs.Load() != 0 {
		t.Fatal("installed without the user choosing to")
	}

	// Linux and Windows: the workspace menu's item; macOS has the menu bar
	if a.menuCheckForUpdatesOn("darwin") != nil || a.menuCheckForUpdatesOn("linux") == nil || a.menuCheckForUpdatesOn("windows") == nil {
		t.Error("workspace menu item per OS")
	}
	if (&App{}).menuCheckForUpdatesOn("linux") != nil {
		t.Error("an item without update checks (dev build)")
	}
	// Restart to Apply Update restarts right away (Slack's restart-to-apply)
	a.menuCheckForUpdatesOn("linux")()
	waitUpd(t, a, "the restart", func() bool { return dl.quits == 1 })
	if dl.installs.Load() != 1 {
		t.Errorf("%d installs", dl.installs.Load())
	}
	// no update checks: no menu bar item either
	if hasItem((&App{}).macMenus(), "menuitem-update-status") {
		t.Error("menu bar item without update checks")
	}
}

func hasItem(menus []menubar.Menu, id string) bool {
	found := false
	eachItem(menus, func(it menubar.Item) { found = found || it.ID == id })
	return found
}

// Preferences > Clack > Updates in each state, light and dark
// (UPDATE_SHOTS_DIR, the updater workflow's prefs-shots job): one row, the
// box, label and step on the left and its one button on the right.
func TestUpdatePrefsShots(t *testing.T) {
	SetVersion("v0.1.0-alpha.12")
	t.Cleanup(func() { SetVersion("") })
	f := &fakeCheck{}
	f.set(UpdateInfo{}, false, nil)
	dl := &fakeUpdater{release: make(chan error, 1)}
	a := checkApp(t, f, dl)
	shots := os.Getenv("UPDATE_SHOTS_DIR")
	r := &ttRenderer{t: t, a: a, sz: image.Pt(600, 330), dir: shots}
	if shots != "" {
		w, err := pixeltest.NewWindow(r.sz.X, r.sz.Y)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		r.win = w
		defer w.Release()
	}
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}, section: clackTabID}
	draw := func(gtx layout.Context) {
		op.Offset(image.Pt(24, 20)).Push(gtx.Ops)
		gtx.Constraints = layout.Exact(image.Pt(523, 300))
		f := p.form(gtx)
		p.clackCard(f, "Updates & setup", func(f *prefsForm) cardRowFn { return p.updateRow(f, a.updateStatusAt(time.Now())) })
	}
	now := time.Now().Round(0)
	info := UpdateInfo{Tag: "v0.1.0-alpha.14", URL: "https://github.com/x"}
	u := &a.update
	reset := func() {
		u.info, u.phase, u.err, u.dlErr, u.prog = UpdateInfo{}, updNone, "", "", UpdateProgress{}
		u.check = updateCheckState{}
		a.prefs.UpdateCheckedAt, a.prefs.UpdateFound = 0, ""
	}
	states := []struct {
		name          string
		set           func()
		title, button string
	}{
		{"idle", func() {}, "Not checked yet.", "Check for Updates"},
		{"last-checked", func() { a.prefs.UpdateCheckedAt = now.Add(-2 * time.Hour).Unix() }, "Up to date", "Check for Updates"},
		// the last session found one, and nothing has asked again yet
		{"found-before", func() { a.prefs.UpdateCheckedAt, a.prefs.UpdateFound = now.Add(-2*time.Hour).Unix(), info.Tag }, "An Update Is Available", "Check for Updates"},
		{"checking", func() { u.check.checking = true }, "Checking for Update", "Check for Updates"},
		{"up-to-date", func() { u.check.upToDate, u.check.at = true, now.Add(-3*time.Minute) }, "Up to date", "Check for Updates"},
		{"error-offline", func() { u.check.err = updateErrText(offline, now) }, "Couldn’t update Clack", "Check for Updates"},
		{"error-rate-limited", func() { u.check.err = updateErrText(rateLimited{now.Add(25 * time.Minute)}, now) }, "Couldn’t update Clack", "Check for Updates"},
		{"available", func() { u.info, u.phase = info, updAvailable }, "An Update Is Available", "Download"},
		{"download-failed", func() {
			u.info, u.phase, u.dlErr = info, updAvailable, "update: the download doesn't match the release's SHA256SUMS"
		}, "Couldn’t update Clack", "Try Again"},
		{"downloading", func() { u.info, u.phase = info, updDownloading }, "Downloading Update", "Cancel"},
		// a third of the way in (Karim asked to see this)
		{"downloading-progress", func() {
			u.info, u.phase = info, updDownloading
			u.prog = UpdateProgress{Stage: UpdateDownloading, Done: 12_700_000, Total: 37_330_000}
		}, "Downloading Update", "Cancel"},
		{"downloading-unknown-size", func() {
			u.info, u.phase = info, updDownloading
			u.prog = UpdateProgress{Stage: UpdateDownloading, Done: 5 << 20}
		}, "Downloading Update", "Cancel"},
		{"verifying", func() {
			u.info, u.phase = info, updDownloading
			u.prog = UpdateProgress{Stage: UpdateVerifying, Done: 30 << 20, Total: 40 << 20}
		}, "Downloading Update", "Cancel"},
		{"staging", func() {
			u.info, u.phase = info, updDownloading
			u.prog = UpdateProgress{Stage: UpdateStaging, Done: 40 << 20, Total: 40 << 20}
		}, "Downloading Update", "Cancel"},
		{"ready", func() { u.info, u.phase = info, updReady }, "Restart to Apply Update", "Restart Clack"},
		{"installing", func() { u.info, u.phase = info, updInstalling }, "Restart to Apply Update", "Restart Clack"},
		{"installer-open", func() { u.info, u.phase = info, updManual }, "Restart to Apply Update", ""},
		{"install-failed", func() {
			u.info, u.phase, u.err = info, updFailed, "update: moving the old copy aside: permission denied"
		}, "Couldn’t update Clack", "Try Again"},
	}
	for _, dark := range []bool{false, true} {
		a.setDark(dark)
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		for _, s := range states {
			reset()
			s.set()
			if st := a.updateStatusAt(now); st.title != s.title || st.button != s.button {
				t.Errorf("%s: %q [%s], want %q [%s]", s.name, st.title, st.button, s.title, s.button)
			}
			r.frame(draw)
			r.save("updates-"+s.name+"-"+mode, r.frame(draw), r.sz.Y)
		}
	}
}

// pendingErr is cmd/clack's answer while a newer release's files are
// still uploading.
var pendingErr = fmt.Errorf("%w: update: the release's files are still uploading (v0.1.0-alpha.14 has no SHA256SUMS yet)", ErrUpdatePending)

// A newer release still uploading isn't a clean answer (that waits an
// hour) nor a failure: the check is due again in 5, 10, 20… minutes,
// even right after a clean check, and a clean answer ends it.
func testUpdateSchedPending(t *testing.T) {
	t0 := time.Date(2026, 11, 15, 3, 0, 0, 0, time.Local)
	s := updateSched{}
	s.record(t0, nil)
	now := t0.Add(2 * time.Minute) // a Check now, minutes after the last check
	for i, w := range []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 40 * time.Minute, time.Hour, time.Hour} {
		s.record(now, pendingErr)
		if s.due(now.Add(w - time.Second)) {
			t.Errorf("pending %d: due before %v", i+1, w)
		}
		if !s.due(now.Add(w)) {
			t.Errorf("pending %d: not due after %v", i+1, w)
		}
		now = now.Add(w)
	}
	if !s.Last.Equal(t0) || s.fails != 0 {
		t.Errorf("pending counted as an answer or a failure: %+v", s)
	}
	s.record(now, nil)
	if s.due(now.Add(10*time.Minute)) || s.pending != 0 || !s.soon.IsZero() {
		t.Errorf("a clean answer didn't end the pending retries: %+v", s)
	}
}

// The loop with a release whose files are still uploading: an automatic
// check offers nothing, downloads nothing and says nothing, and checks
// again five minutes later; a manual check says, gently, that it's on its
// way; once the files are up it's found and downloaded.
func testUpdateLoopPending(t *testing.T) {
	SetVersion("v0.1.0-alpha.12")
	t.Cleanup(func() { SetVersion("") })
	f := &fakeCheck{}
	f.set(UpdateInfo{Tag: newerInfo.Tag, URL: newerInfo.URL}, false, pendingErr)
	dl := &fakeUpdater{release: make(chan error, 1)}
	a := checkApp(t, f, dl)
	t0 := time.Date(2026, 11, 15, 3, 27, 0, 0, time.Local)
	clk := startLoop(t, a, updateSched{}, t0)

	clk.fire()
	waitUpd(t, a, "the automatic check", func() bool { return f.calls.Load() == 1 })
	a.drain()
	c := &a.update.check
	if a.update.phase != updNone || a.update.info.Tag != "" || dl.downloads.Load() != 0 {
		t.Fatalf("pending offered: phase %d, tag %q, %d downloads", a.update.phase, a.update.info.Tag, dl.downloads.Load())
	}
	if c.err != "" || c.pending || a.updateBoxShown() != "" || a.prefs.UpdateFound != "" {
		t.Errorf("an automatic pending check said something: err %q, pending %v, box %q, found %q", c.err, c.pending, a.updateBoxShown(), a.prefs.UpdateFound)
	}
	if st := a.updateStatusAt(t0); st.title != "Not checked yet." || st.desc != "" {
		t.Errorf("the row after an automatic pending check: %+v", st)
	}
	// again in five minutes, not an hour
	clk.set(t0.Add(4 * time.Minute))
	clk.fire()
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("checked again after 4 minutes (%d)", n)
	}
	clk.set(t0.Add(5 * time.Minute))
	clk.fire()
	waitUpd(t, a, "the re-check", func() bool { return f.calls.Load() == 2 })

	// the menu's Check for Updates…: a gentle box, not "Couldn’t update"
	a.checkForUpdates(true)
	waitUpd(t, a, "the manual check", func() bool { return f.calls.Load() == 3 && !c.checking })
	if got := a.updateBoxShown(); got != "A new version is on the way" {
		t.Errorf("manual pending: message box %q", got)
	}
	want := "Clack v0.1.0-alpha.14 is still being published. Try again in a minute."
	if st := a.updateStatusAt(t0); st.title != "A new version is on the way" || st.desc != want || st.button != "Check for Updates" || !st.enabled {
		t.Errorf("the row after a manual pending check: %+v", st)
	}
	if a.update.phase != updNone || dl.downloads.Load() != 0 {
		t.Errorf("manual pending: phase %d, %d downloads", a.update.phase, dl.downloads.Load())
	}
	a.update.box.(dismisser).Dismiss()

	// the files are up: the next due check finds it and downloads it
	// (the manual check was the third pending answer: 20 minutes)
	f.set(newerInfo, true, nil)
	clk.set(t0.Add(5*time.Minute + 20*time.Minute - time.Second))
	clk.fire()
	if n := f.calls.Load(); n != 3 {
		t.Fatalf("checked before the backoff ran out (%d)", n)
	}
	clk.set(t0.Add(5*time.Minute + 20*time.Minute))
	clk.fire()
	waitUpd(t, a, "the release once uploaded", func() bool { return a.update.phase == updDownloading && dl.downloads.Load() == 1 })
	if a.update.info.Tag != newerInfo.Tag || c.pending {
		t.Errorf("found: tag %q, pending %v", a.update.info.Tag, c.pending)
	}
	dl.release <- nil
	waitUpd(t, a, "the download", func() bool { return a.update.phase == updReady })
}

// The Downloading Update row's description and the menus' title at each
// stage and size.
func testUpdateProgressText(t *testing.T) {
	const tag = "v0.1.0-alpha.26"
	const mib = 1 << 20
	for _, c := range []struct {
		p          UpdateProgress
		want, menu string
		frac       float32
	}{
		{UpdateProgress{}, "Clack v0.1.0-alpha.26 · Starting…", "Downloading Update", -1},
		{UpdateProgress{Total: 37_330_000}, "Clack v0.1.0-alpha.26 · 0.0\u00a0of\u00a035.6\u00a0MB (0%)", "Downloading Update… 0%", 0},
		{UpdateProgress{Done: 12_700_000, Total: 37_330_000}, "Clack v0.1.0-alpha.26 · 12.1\u00a0of\u00a035.6\u00a0MB (34%)", "Downloading Update… 34%", 0.3402},
		{UpdateProgress{Done: 37_329_999, Total: 37_330_000}, "Clack v0.1.0-alpha.26 · 35.6\u00a0of\u00a035.6\u00a0MB (99%)", "Downloading Update… 99%", 1},
		{UpdateProgress{Done: 37_330_000, Total: 37_330_000}, "Clack v0.1.0-alpha.26 · 35.6\u00a0of\u00a035.6\u00a0MB (100%)", "Downloading Update… 100%", 1},
		{UpdateProgress{Done: 300 << 10, Total: 900 << 10}, "Clack v0.1.0-alpha.26 · 300\u00a0of\u00a0900\u00a0KB (33%)", "Downloading Update… 33%", 0.3333},
		{UpdateProgress{Done: 40 * mib, Total: 30 * mib}, "Clack v0.1.0-alpha.26 · 30.0\u00a0of\u00a030.0\u00a0MB (100%)", "Downloading Update… 100%", 1},
		// size unknown: what's in so far, an indeterminate bar
		{UpdateProgress{Done: 512 << 10}, "Clack v0.1.0-alpha.26 · 512 KB", "Downloading Update", -1},
		{UpdateProgress{Done: 12*mib + mib/10}, "Clack v0.1.0-alpha.26 · 12.1 MB", "Downloading Update", -1},
		{UpdateProgress{Stage: UpdateVerifying, Done: 9 * mib, Total: 36 * mib}, "Clack v0.1.0-alpha.26 · Checking it against SHA256SUMS… 25%", "Downloading Update", 0.25},
		{UpdateProgress{Stage: UpdateVerifying}, "Clack v0.1.0-alpha.26 · Checking it against SHA256SUMS…", "Downloading Update", -1},
		{UpdateProgress{Stage: UpdateStaging, Done: mib, Total: mib}, "Clack v0.1.0-alpha.26 · Preparing…", "Downloading Update", -1},
		{UpdateProgress{Stage: UpdateStaged, Done: mib, Total: mib}, "Clack v0.1.0-alpha.26 · Preparing…", "Downloading Update", -1},
	} {
		if got := updateProgressText(tag, c.p); got != c.want {
			t.Errorf("%+v: %q, want %q", c.p, got, c.want)
		}
		if got := updateMenuProgress(c.p); got != c.menu {
			t.Errorf("%+v menu: %q, want %q", c.p, got, c.menu)
		}
		if got := c.p.frac(); got < c.frac-0.001 || got > c.frac+0.001 {
			t.Errorf("%+v bar: %v, want %v", c.p, got, c.frac)
		}
	}
}

// However fast the downloader reports, the sink posts at most once per
// interval, and the last post carries the last report.
func testUpdateProgressThrottle(t *testing.T) {
	var mu sync.Mutex
	var posts []UpdateProgress
	s := newProgressSink(50*time.Millisecond, func(p UpdateProgress) {
		mu.Lock()
		posts = append(posts, p)
		mu.Unlock()
	})
	start := time.Now()
	var n int64
	for time.Since(start) < 300*time.Millisecond {
		n++
		s.report(UpdateProgress{Done: n, Total: 1 << 40})
	}
	took := time.Since(start)
	time.Sleep(120 * time.Millisecond) // the trailing post
	mu.Lock()
	got := append([]UpdateProgress(nil), posts...)
	mu.Unlock()
	if limit := int(took/(50*time.Millisecond)) + 2; len(got) > limit {
		t.Errorf("%d posts for %d reports in %v (want ≤ %d)", len(got), n, took, limit)
	}
	if len(got) < 3 {
		t.Errorf("%d posts in %v: nothing in between", len(got), took)
	}
	if last := got[len(got)-1]; last.Done != n {
		t.Errorf("last post %+v, want the last report (%d)", last, n)
	}
	s.stop()
	s.report(UpdateProgress{Done: n + 1})
	time.Sleep(60 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(posts) != len(got) {
		t.Error("posted after stop")
	}
}

// progressFake is a downloader the test drives: it hands over its
// progress callback and waits to be told how to end (or cancelled).
type progressFake struct {
	starts   atomic.Int32
	cancels  atomic.Int32
	progress chan func(UpdateProgress)
	release  chan error
}

func progressApp(t *testing.T, f *progressFake) *App {
	t.Helper()
	a := New(Options{ConfigDir: t.TempDir(), NoRealtime: true,
		CheckUpdate: func(context.Context) (UpdateInfo, bool, error) { return UpdateInfo{}, false, nil },
		DownloadUpdate: func(ctx context.Context, u UpdateInfo, progress func(UpdateProgress)) error {
			f.starts.Add(1)
			f.progress <- progress
			select {
			case err := <-f.release:
				return err
			case <-ctx.Done():
				f.cancels.Add(1)
				return ctx.Err()
			}
		},
		InstallUpdate: func(UpdateInfo) error { return nil },
	}, nil)
	sh := theme.NewShaper()
	a.th.SetShapers(sh, sh)
	a.update.quit = func() {}
	return a
}

func pendingPosts(a *App) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.pending)
}

// The Preferences row and the menus follow a download's progress; a
// storm of reports is a handful of redraws; Cancel stops the download
// (the hourly check doesn't restart it, Download does); a failure offers
// Try Again.
func testUpdateProgressRowCancelRetry(t *testing.T) {
	SetVersion("v0.1.0-alpha.25")
	t.Cleanup(func() { SetVersion("") })
	f := &progressFake{progress: make(chan func(UpdateProgress), 1), release: make(chan error, 1)}
	a := progressApp(t, f)
	a.updProgressEvery = 40 * time.Millisecond
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}, section: clackTabID}
	click := func(label string) updateStatus { t.Helper(); return rowClick(t, a, p, label) }
	info := UpdateInfo{Tag: "v0.1.0-alpha.26", URL: "https://github.com/x"}
	a.updateFound(info, false)
	if a.update.phase != updDownloading {
		t.Fatalf("phase %d after finding an update", a.update.phase)
	}
	report := <-f.progress

	// a burst: thousands of reports, a post or two
	a.drain()
	for i := int64(1); i <= 5000; i++ {
		report(UpdateProgress{Done: i * 2540, Total: 37_330_000})
	}
	if n := pendingPosts(a); n > 2 {
		t.Errorf("%d posts for a burst of 5000 reports", n)
	}
	waitUpd(t, a, "the burst's last count", func() bool { return a.update.prog.Done == 5000*2540 })
	report(UpdateProgress{Done: 12_700_000, Total: 37_330_000})
	waitUpd(t, a, "34%", func() bool { return a.update.prog.Done == 12_700_000 })
	st := prefsRow(a, p)
	if st.title != "Downloading Update" || st.desc != "Clack v0.1.0-alpha.26 · 12.1\u00a0of\u00a035.6\u00a0MB (34%)" || !st.bar || st.frac < 0.33 || st.frac > 0.35 {
		t.Fatalf("mid-download row: %+v", st)
	}
	if st.button != "Cancel" || st.primary || !st.enabled {
		t.Errorf("mid-download button %q (primary %v, enabled %v)", st.button, st.primary, st.enabled)
	}
	if title, ok := a.updateMenuItem(); title != "Downloading Update… 34%" || ok {
		t.Errorf("menu item %q (enabled %v)", title, ok)
	}
	report(UpdateProgress{Stage: UpdateVerifying, Done: 1, Total: 4})
	waitUpd(t, a, "verifying", func() bool { return a.update.prog.Stage == UpdateVerifying })
	if st := prefsRow(a, p); st.desc != "Clack v0.1.0-alpha.26 · Checking it against SHA256SUMS… 25%" {
		t.Errorf("verifying row: %q", st.desc)
	}

	// Cancel: stopped, back to Download; late reports don't come back
	st = click("Cancel")
	if a.update.phase != updAvailable || st.title != "An Update Is Available" || st.button != "Download" || !st.primary || st.bar {
		t.Fatalf("after Cancel: phase %d, %+v", a.update.phase, st)
	}
	waitUpd(t, a, "the download to see the cancel", func() bool { return f.cancels.Load() == 1 })
	report(UpdateProgress{Done: 99, Total: 100})
	time.Sleep(60 * time.Millisecond)
	a.drain()
	if a.update.phase != updAvailable || a.update.dlErr != "" || a.update.prog != (UpdateProgress{}) {
		t.Errorf("after the cancelled download returned: phase %d, dlErr %q, prog %+v", a.update.phase, a.update.dlErr, a.update.prog)
	}
	// the next automatic check finds the same release: stays cancelled
	a.updateFound(info, false)
	if a.update.phase != updAvailable || f.starts.Load() != 1 {
		t.Fatalf("the hourly check restarted a cancelled download (phase %d, %d starts)", a.update.phase, f.starts.Load())
	}

	// Download again: it fails, Try Again, it finishes
	prefsRow(a, p) // lays out the Download button
	if st := click("Download"); st.title != "Downloading Update" {
		t.Fatalf("Download again: %+v", st)
	}
	<-f.progress
	f.release <- context.DeadlineExceeded
	waitUpd(t, a, "the failure", func() bool { return a.update.phase == updAvailable })
	prefsRow(a, p)
	st = prefsRow(a, p)
	if st.title != "Couldn’t update Clack" || !strings.Contains(st.desc, "deadline exceeded") || st.button != "Try Again" || !st.primary {
		t.Fatalf("failed: %+v", st)
	}
	click("Try Again")
	report = <-f.progress
	report(UpdateProgress{Stage: UpdateStaging, Done: 4, Total: 4})
	waitUpd(t, a, "staging", func() bool { return a.update.prog.Stage == UpdateStaging })
	if st := prefsRow(a, p); st.desc != "Clack v0.1.0-alpha.26 · Preparing…" || !st.bar || st.frac >= 0 {
		t.Errorf("staging row: %+v", st)
	}
	f.release <- nil
	waitUpd(t, a, "ready", func() bool { return a.update.phase == updReady })
	if st := prefsRow(a, p); st.title != "Restart to Apply Update" || st.button != "Restart Clack" || st.bar {
		t.Errorf("ready row: %+v", st)
	}
	if n := f.starts.Load(); n != 3 {
		t.Errorf("%d downloads, want 3", n)
	}
}

// A downloaded update the user didn't restart into installs as Clack
// quits (Slack desktop's is applied on quit), and only then: Karim's Mac
// ran alpha.139 for 19 releases because each launch downloaded the newest
// and nothing ever installed it without "Restart to Apply Update". Cheap:
// no window, no session.
func TestInstallUpdateOnQuit(t *testing.T) {
	var got []string
	a := &App{}
	a.opts.InstallUpdateOnQuit = func(u UpdateInfo) error { got = append(got, u.Tag); return nil }
	a.update.info = UpdateInfo{Tag: "v0.1.0-alpha.157"}
	for _, ph := range []updatePhase{updNone, updAvailable, updDownloading, updInstalling, updFailed, updManual} {
		a.update.phase = ph
		if tag, _ := a.InstallUpdateOnQuit(); tag != "" || len(got) != 0 {
			t.Fatalf("phase %v: installed %q (%v) on quit", ph, tag, got)
		}
	}
	a.update.phase = updReady
	if tag, err := a.InstallUpdateOnQuit(); tag != "v0.1.0-alpha.157" || err != nil || len(got) != 1 || got[0] != tag {
		t.Errorf("a ready update on quit: %q, %v (installed %v)", tag, err, got)
	}
	a.opts.InstallUpdateOnQuit = nil // a build without the updater
	if tag, _ := a.InstallUpdateOnQuit(); tag != "" {
		t.Errorf("no installer: %q", tag)
	}
}

type fakeUpdater struct {
	downloads, installs atomic.Int32
	release             chan error // each download waits for one value
	installErr          error
	quits               int
}

func updateApp(t *testing.T, f *fakeUpdater) *App {
	t.Helper()
	a := New(Options{ConfigDir: t.TempDir(), NoRealtime: true,
		DownloadUpdate: func(ctx context.Context, u UpdateInfo, progress func(UpdateProgress)) error {
			f.downloads.Add(1)
			select {
			case err := <-f.release:
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		InstallUpdate: func(u UpdateInfo) error {
			f.installs.Add(1)
			return f.installErr
		},
	}, nil)
	sh := theme.NewShaper()
	a.th.SetShapers(sh, sh)
	a.update.quit = func() { f.quits++ }
	return a
}

func TestTopNavUpdateClick(t *testing.T) {
	f := &fakeUpdater{release: make(chan error, 1)}
	a := updateApp(t, f)
	a.update.info = UpdateInfo{Tag: "v0.2.0"}
	a.update.phase = updAvailable
	click := func() {
		a.clicks.get("nav.update").Click()
		a.layoutTopNavUpdate(ttContext(new(op.Ops), image.Pt(800, 40)), 400, 750, 40)
	}
	click()
	if a.update.phase != updDownloading {
		t.Fatal("update icon did not start download")
	}
	f.release <- nil
	waitPhase(t, a, updReady)
	click()
	if a.update.phase != updInstalling {
		t.Fatal("ready icon did not start installation")
	}
	click()
	waitUpd(t, a, "restart", func() bool { return f.quits == 1 })
	if f.installs.Load() != 1 || f.downloads.Load() != 1 {
		t.Fatal("repeated click started duplicate update work")
	}
}

func waitPhase(t *testing.T, a *App, want updatePhase) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for a.update.phase != want {
		if time.Now().After(deadline) {
			t.Fatalf("phase %d, want %d", a.update.phase, want)
		}
		time.Sleep(5 * time.Millisecond)
		a.drain()
	}
}

// helpFrame lays out the secondary pane (the Help flexpane) and the
// overlays, handling their clicks, like App.frame.
func helpFrame(a *App) {
	a.drain()
	gtx := ttContext(new(op.Ops), image.Pt(1000, 700))
	if v := a.secondary.view; v != nil && a.secondary.open() {
		atExact(gtx, image.Pt(600, 0), image.Pt(400, 700), v.Layout)
	}
	for _, o := range a.overlays {
		if !o.Dismissed() {
			o.Layout(gtx)
		}
	}
	a.drain()
}

// press is a click on one of the update dialog's buttons.
func press(d *updateDialog, b *popups.ModalButton) {
	if b.Do == nil || b.Do() {
		d.modal.Dismiss()
	}
}

// Each phase in Slack's presentation: found but not downloaded (no dot,
// "An Update Is Available"), downloading (no dot, "Downloading Update"),
// downloaded (the Help dot, the Take action card, "Restart to Apply
// Update"), and nothing installs until the user picks Restart.
func TestUpdatePhasesPresentation(t *testing.T) {
	f := &fakeUpdater{release: make(chan error, 1)}
	a := updateApp(t, f)
	menu := func() string {
		t.Helper()
		title, ok := a.updateMenuItem()
		if !ok {
			title += " (greyed)"
		}
		return title
	}
	if got := menu(); got != "Check for Updates…" || a.updatePending() {
		t.Fatalf("idle: %q, pending %v", got, a.updatePending())
	}
	a.update.check.checking = true
	if got := menu(); got != "Checking for Update (greyed)" {
		t.Errorf("checking: %q", got)
	}
	a.update.check.checking = false

	// available: downloads off, so it waits for the user
	a.toggleUpdateDownloads()
	a.updateFound(UpdateInfo{Tag: "v0.2.0", URL: "https://github.com/x"}, false)
	if a.update.phase != updAvailable || a.updatePending() || menu() != "An Update Is Available" {
		t.Fatalf("available: phase %d, pending %v, menu %q", a.update.phase, a.updatePending(), menu())
	}
	a.helpClick() // no dot: Help is the Keyboard Shortcuts pane (shortcuts_pane.go)
	if a.secondary.kind != secShortcuts {
		t.Errorf("Help without an update: pane %d, toast %q", a.secondary.kind, a.toast.text)
	}
	a.CloseSecondary()
	a.updateMenuClick() // An Update Is Available: Preferences > Clack (openPrefsModal)
	waitUpd(t, a, "Preferences", func() bool { return len(a.overlays) > 0 })
	if len(a.overlays) != 1 {
		t.Errorf("An Update Is Available opened %d overlays", len(a.overlays))
	}
	a.overlays = nil

	// downloading
	a.toggleUpdateDownloads()
	if a.update.phase != updDownloading || a.updatePending() || menu() != "Downloading Update (greyed)" {
		t.Fatalf("downloading: phase %d, pending %v, menu %q", a.update.phase, a.updatePending(), menu())
	}
	a.updateMenuClick() // greyed: does nothing
	// the same release found again doesn't download twice
	a.updateFound(UpdateInfo{Tag: "v0.2.0", URL: "https://github.com/x"}, false)
	f.release <- nil
	waitPhase(t, a, updReady)
	if n := f.downloads.Load(); n != 1 {
		t.Errorf("%d downloads", n)
	}

	// ready: the dot, the menu item, the Take action card
	if !a.updatePending() || menu() != "Restart to Apply Update" {
		t.Fatalf("ready: pending %v, menu %q", a.updatePending(), menu())
	}
	a.helpClick()
	if a.secondary.kind != secHelp || !a.secondary.open() {
		t.Fatalf("Help with an update: pane %d", a.secondary.kind)
	}
	if title, desc := a.updateCardText(); title != "Clack v0.2.0" || desc != "Click to update to a new version of the app." {
		t.Errorf("card %q / %q", title, desc)
	}
	for i := 0; i < 5; i++ {
		helpFrame(a)
	}
	a.updateFound(UpdateInfo{Tag: "v0.2.0"}, false)
	helpFrame(a)
	if n := f.installs.Load(); n != 0 || a.update.phase != updReady || a.update.dialog.open() {
		t.Fatalf("frames went by: %d installs, phase %d, dialog %v", n, a.update.phase, a.update.dialog.open())
	}

	// the card opens "Restart and update Clack?", once
	a.update.card.Click()
	helpFrame(a)
	d := a.update.dialog
	if !d.open() || d.notNow.Label != "Not Now" || d.restart.Label != "Restart Clack" {
		t.Fatalf("dialog: %+v", d)
	}
	a.update.card.Click()
	helpFrame(a)
	if a.update.dialog != d || len(a.overlays) != 1 {
		t.Errorf("a second click stacked a dialog (%d overlays)", len(a.overlays))
	}
	// Not Now: closed, still pending, nothing installed; no snooze either
	press(d, d.notNow)
	helpFrame(a)
	if d.open() || !a.updatePending() || f.installs.Load() != 0 {
		t.Errorf("Not Now: open %v, pending %v, %d installs", d.open(), a.updatePending(), f.installs.Load())
	}

	// Restart Clack: installs once, then quits
	a.update.card.Click()
	helpFrame(a)
	press(a.update.dialog, a.update.dialog.restart)
	deadline := time.Now().Add(5 * time.Second)
	for f.quits == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
		a.drain()
	}
	if f.installs.Load() != 1 || f.quits != 1 {
		t.Errorf("after Restart: %d installs, %d quits", f.installs.Load(), f.quits)
	}

	// Help toggles its pane; the pane's × closes it
	a.helpClick()
	if a.secondary.kind == secHelp {
		t.Error("Help again didn't close the pane")
	}
	a.helpClick()
	a.update.close.Click()
	helpFrame(a)
	if a.secondary.kind == secHelp {
		t.Error("× didn't close the Help pane")
	}

	// checks off: nothing pending, no dot
	a.toggleUpdateChecks()
	if a.updatePending() || menu() != "Check for Updates…" {
		t.Errorf("checks off: pending %v, menu %q", a.updatePending(), menu())
	}
}

// What a restart that doesn't install looks like, and the fallbacks: a
// failed download goes back to "available" (no dot), an unverified
// download never installs.
func TestUpdateErrorsPresentation(t *testing.T) {
	f := &fakeUpdater{release: make(chan error, 2)}
	a := updateApp(t, f)
	a.updateFound(UpdateInfo{Tag: "v0.2.0"}, false)
	f.release <- errors.New("update: the download doesn't match the release's SHA256SUMS")
	waitPhase(t, a, updAvailable)
	if a.updatePending() || a.update.dlErr == "" {
		t.Errorf("failed download: pending %v, dlErr %q", a.updatePending(), a.update.dlErr)
	}
	if title, _ := a.updateMenuItem(); title != "An Update Is Available" {
		t.Errorf("failed download: menu %q", title)
	}
	a.installUpdate()
	a.openAppUpdateDialog()
	if f.installs.Load() != 0 || a.update.dialog.open() {
		t.Error("an unverified update could be installed")
	}

	// the system installer opened instead: a toast, the card says so
	a.startUpdateDownload(true)
	f.release <- nil
	waitPhase(t, a, updReady)
	f.installErr = ErrUpdateManual
	a.openAppUpdateDialog()
	press(a.update.dialog, a.update.dialog.restart)
	waitPhase(t, a, updManual)
	if !strings.HasPrefix(a.toast.text, "Finish installing Clack v0.2.0") || f.quits != 0 || !a.updatePending() {
		t.Errorf("manual: toast %q, %d quits, pending %v", a.toast.text, f.quits, a.updatePending())
	}
	if _, desc := a.updateCardText(); !strings.HasPrefix(desc, "Finish installing") {
		t.Errorf("manual card %q", desc)
	}
	a.openAppUpdateDialog() // nothing to restart into
	if a.update.dialog.open() {
		t.Error("the dialog opened while the installer runs")
	}

	// the install failed: Slack's "Couldn’t update" box, the card says why,
	// the dialog can try again
	f.installErr = errors.New("update: moving the old copy aside: permission denied")
	a.update.phase = updReady
	a.openAppUpdateDialog()
	press(a.update.dialog, a.update.dialog.restart)
	waitPhase(t, a, updFailed)
	if got := a.updateBoxShown(); got != "Couldn’t update Clack" || f.quits != 0 {
		t.Errorf("failed: box %q, %d quits", got, f.quits)
	}
	if _, desc := a.updateCardText(); !strings.Contains(desc, "permission denied") || !a.updatePending() {
		t.Errorf("failed card %q", desc)
	}
	if title, ok := a.updateMenuItem(); title != "Check for Updates…" || !ok {
		t.Errorf("failed: menu %q", title)
	}
	f.installErr = nil
	a.openAppUpdateDialog()
	press(a.update.dialog, a.update.dialog.restart)
	deadline := time.Now().Add(5 * time.Second)
	for f.quits == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
		a.drain()
	}
	if f.quits != 1 {
		t.Error("retry after a failed install didn't restart")
	}

	// downloads off: found, nothing fetched; on starts it, off cancels it
	f2 := &fakeUpdater{release: make(chan error, 1)}
	a2 := updateApp(t, f2)
	a2.toggleUpdateDownloads()
	a2.updateFound(UpdateInfo{Tag: "v0.3.0"}, false)
	if a2.update.phase != updAvailable || f2.downloads.Load() != 0 {
		t.Errorf("downloads off: phase %d, %d downloads", a2.update.phase, f2.downloads.Load())
	}
	a2.toggleUpdateDownloads()
	if a2.update.phase != updDownloading {
		t.Errorf("downloads on: phase %d", a2.update.phase)
	}
	a2.toggleUpdateDownloads()
	if a2.update.phase != updAvailable {
		t.Errorf("downloads off again: phase %d", a2.update.phase)
	}
	if b := New(Options{ConfigDir: a2.opts.ConfigDir}, nil); b.updateDownloadsOn() {
		t.Error("download choice not saved")
	}
}

// The new presentation drawn in each phase, light and dark: the top nav's
// Help button (no dot while available or downloading, the dot once
// downloaded), the Help flexpane's Take action card (ready, installing,
// installer open, failed), the update dialog (with the huddle warning
// too) and the manual check's message boxes. With UPDATE_SHOTS_DIR set
// (the updater workflow's prefs-shots job) each is saved as a PNG.
func TestUpdateUIShots(t *testing.T) {
	f := &fakeUpdater{release: make(chan error, 1)}
	a := updateApp(t, f)
	shots := os.Getenv("UPDATE_SHOTS_DIR")
	big := image.Pt(760, 420)
	r := &ttRenderer{t: t, a: a, sz: big, dir: shots}
	if shots != "" {
		w, err := pixeltest.NewWindow(big.X, big.Y)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		r.win = w
		defer w.Release()
	}
	u := &a.update
	info := UpdateInfo{Tag: "v0.1.0-alpha.15", URL: "https://github.com/some-du6e/clack/releases/tag/v0.1.0-alpha.15"}
	set := func(p updatePhase, err string) {
		u.info, u.phase, u.err = info, p, err
	}
	// the top nav's right end with the Help button (chrome.go's layout)
	nav := func(gtx layout.Context) {
		c := &a.th.C
		theme.Fill(gtx, image.Rect(0, 0, 240, 44), c.ChromeB)
		b := gtx.Dp(26)
		defer op.Offset(image.Pt(240-gtx.Dp(8)-b, (44-b)/2)).Push(gtx.Ops).Pop()
		navHelp{a: a, b: b}.layout(gtx, nil)
	}
	pane := func(gtx layout.Context) {
		atExact(gtx, image.Point{}, image.Pt(380, 260), (&helpPane{a: a}).Layout)
	}
	overlays := func(gtx layout.Context) {
		for _, o := range a.overlays {
			if !o.Dismissed() {
				o.Layout(gtx)
			}
		}
	}
	closeAll := func() {
		for _, o := range a.overlays {
			if d, ok := o.(dismisser); ok {
				d.Dismiss()
			}
		}
		a.overlays = nil
	}
	shot := func(name string, w func(gtx layout.Context), h int) {
		t.Helper()
		r.frame(w) // first frame: text shaping, slackc styles settle
		r.save(name, r.frame(w), h)
	}
	for _, dark := range []bool{false, true} {
		a.setDark(dark)
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		for _, s := range []struct {
			name  string
			phase updatePhase
			err   string
			dot   bool
			card  string
		}{
			{"available", updAvailable, "", false, ""},
			{"downloading", updDownloading, "", false, ""},
			{"ready", updReady, "", true, "Click to update to a new version of the app."},
			{"installing", updInstalling, "", true, "Installing Clack v0.1.0-alpha.15…"},
			{"installer-open", updManual, "", true, "Finish installing in the window that opened, then restart Clack."},
			{"install-failed", updFailed, "update: moving the old copy aside: permission denied", true, "Couldn’t install: update: moving the old copy aside: permission denied"},
		} {
			set(s.phase, s.err)
			if a.updatePending() != s.dot {
				t.Errorf("%s: dot %v", s.name, a.updatePending())
			}
			shot("nav-"+s.name+"-"+mode, nav, 44)
			if s.dot {
				if _, desc := a.updateCardText(); desc != s.card {
					t.Errorf("%s: card %q, want %q", s.name, desc, s.card)
				}
				shot("help-pane-"+s.name+"-"+mode, pane, 260)
			}
		}
		set(updReady, "")
		a.openAppUpdateDialog()
		shot("dialog-"+mode, overlays, big.Y)
		on := true
		huddleOverride = &on
		shot("dialog-in-huddle-"+mode, overlays, big.Y)
		huddleOverride = nil
		closeAll()
		a.updateMessageBox("You’re all good", "You’ve got the latest version of Clack; thanks for staying on the ball.")
		shot("box-up-to-date-"+mode, overlays, big.Y)
		closeAll()
		a.updateMessageBox("Couldn’t update Clack", updateErrText(offline, time.Now()))
		shot("box-check-failed-"+mode, overlays, big.Y)
		closeAll()
	}
}

// The whole window against the fake Slack (internal/fakeslack), light and
// dark: an update downloading (no dot), downloaded (the Help dot), Help's
// Take action card, the restart dialog, and Preferences > Clack while it
// downloads and once it's ready. UPDATE_SHOTS_DIR only (the
// updater workflow's prefs-shots job, under xvfb).
func TestUpdateAppShots(t *testing.T) {
	dir := os.Getenv("UPDATE_SHOTS_DIR")
	if dir == "" {
		t.Skip("UPDATE_SHOTS_DIR not set")
	}
	t.Setenv("CLACK_BENCH_GPU", "1")
	e, _ := sectionEnv(t)
	a := e.a
	if s := sectionOfType(a, "channels"); s != nil && len(s.Rows) > 0 {
		a.Navigate("c/" + s.Rows[0])
	}
	e.settle(800 * time.Millisecond)
	// a release build's checker, so Preferences > Clack has its update row
	a.opts.CheckUpdate = func(context.Context) (UpdateInfo, bool, error) { return UpdateInfo{}, false, nil }
	u := &a.update
	u.info = UpdateInfo{Tag: "v0.1.0-alpha.15", URL: "https://github.com/some-du6e/clack/releases/tag/v0.1.0-alpha.15"}
	closeAll := func() {
		for _, o := range a.overlays {
			if d, ok := o.(dismisser); ok {
				d.Dismiss()
			}
		}
		a.overlays = nil
		a.CloseSecondary()
		e.frame()
	}
	for _, dark := range []bool{false, true} {
		a.th.SetDark(dark)
		a.Invalidate()
		e.settle(6 * time.Second) // llvmpipe frames are slow; tokens restyle over several
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		shot := func(name string) {
			e.frame()
			e.frame()
			e.frame()
			e.shotTo(t, dir, "app-"+name+"-"+mode)
		}
		u.phase = updDownloading
		shot("1-downloading")
		u.phase = updReady
		shot("2-ready-help-dot")
		a.helpClick()
		if a.secondary.kind != secHelp {
			t.Fatal("Help didn't open its pane")
		}
		shot("3-help-take-action")
		a.openAppUpdateDialog()
		shot("4-restart-dialog")
		closeAll()
		// Preferences > Clack: the Updates row downloading (a third in)
		// and ready, in the dialog with its nav
		u.phase, u.prog = updDownloading, UpdateProgress{Stage: UpdateDownloading, Done: 12_700_000, Total: 37_330_000}
		a.showPrefs(clackTabID)
		shot("5-prefs-clack-downloading")
		closeAll()
		u.phase, u.prog = updReady, UpdateProgress{}
		a.showPrefs(clackTabID)
		shot("6-prefs-clack-ready")
		closeAll()
	}
}
