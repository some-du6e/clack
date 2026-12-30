package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/desktop"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/slick"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/idleprobe"
	"github.com/some-du6e/clack/internal/workspaces"
)

// bgRecorder collects the detach handler's calls and the lifecycle events.
type bgRecorder struct {
	calls  []string
	events []BackgroundEvent
	err    error
}

func (r *bgRecorder) install(a *App) {
	a.SetDetachHandler(func(key string, c *core.App) error {
		r.calls = append(r.calls, key)
		return r.err
	})
	a.SetBackgroundEvents(func(e BackgroundEvent) { r.events = append(r.events, e) })
}

func TestCases(t *testing.T) {
	t.Run("DetachForegroundKeepsCoreRunning", testDetachForegroundKeepsCoreRunning)
	t.Run("DetachForegroundRefusesWithoutHandler", testDetachForegroundRefusesWithoutHandler)
	t.Run("DetachForegroundHandlerRefusalKeepsSession", testDetachForegroundHandlerRefusalKeepsSession)
	t.Run("DetachForegroundRefusesWhileBooting", testDetachForegroundRefusesWhileBooting)
	t.Run("DetachForegroundKeyMustBeOpen", testDetachForegroundKeyMustBeOpen)
	t.Run("DetachedWorkspaceReattachesUnderSameKey", testDetachedWorkspaceReattachesUnderSameKey)
	t.Run("WorkspaceKeyMatchesWorkspacesKey", testWorkspaceKeyMatchesWorkspacesKey)
	t.Run("DetachForegroundRefusesWhileTautStarts", testDetachForegroundRefusesWhileTautStarts)
	t.Run("DetachForegroundClearsGlobalsAndRoute", testDetachForegroundClearsGlobalsAndRoute)
	t.Run("DetachForegroundShowsOpeningState", testDetachForegroundShowsOpeningState)
	t.Run("DetachForegroundStopsOpenFilesSaver", testDetachForegroundStopsOpenFilesSaver)
	t.Run("QueuedDetachRunsAfterBoot", testQueuedDetachRunsAfterBoot)
}

// A detach hands the running core to the caller: same core, not released,
// still answering, and the old session's UI callbacks no longer apply.
func testDetachForegroundKeepsCoreRunning(t *testing.T) {
	a, old, _ := themeOldSession(t)
	c := a.Core()
	t.Cleanup(func() { _ = c.Close() })
	var r bgRecorder
	r.install(a)
	key := WorkspaceKey(c)

	got, err := a.DetachForeground(key)
	if err != nil {
		t.Fatalf("DetachForeground: %v", err)
	}
	if got != c {
		t.Errorf("detach returned a different core than the session's")
	}
	if !reflect.DeepEqual(r.calls, []string{key}) {
		t.Errorf("detach handler calls %v, want [%s]", r.calls, key)
	}
	if c.Released() {
		t.Error("detach released the core")
	}
	if n := len(c.Snapshot().Convs); n == 0 {
		t.Error("the detached core no longer answers with its conversations")
	}
	if a.data != nil {
		t.Error("the window still holds a session after detach")
	}
	ran := false
	old.post(a, func() { ran = true })
	a.drain()
	if ran {
		t.Error("a callback of the detached session ran on the window")
	}
	if want := []BackgroundEvent{{Kind: BackgroundDetached, Key: key}}; !reflect.DeepEqual(r.events, want) {
		t.Errorf("lifecycle events %+v, want %+v", r.events, want)
	}
}

// Without a handler the caller hasn't decided: detach refuses and the session
// stays.
func testDetachForegroundRefusesWithoutHandler(t *testing.T) {
	a, old, _ := themeOldSession(t)
	_, err := a.DetachForeground(WorkspaceKey(a.Core()))
	if !errors.Is(err, errNoDetachHandler) {
		t.Fatalf("err %v, want errNoDetachHandler", err)
	}
	if a.data != old || !old.live(a) {
		t.Error("the refused detach changed the open session")
	}
}

// The handler's refusal keeps the workspace exactly as it was.
func testDetachForegroundHandlerRefusalKeepsSession(t *testing.T) {
	a, old, _ := themeOldSession(t)
	var r bgRecorder
	r.err = errors.New("keep it open")
	r.install(a)
	_, err := a.DetachForeground(WorkspaceKey(a.Core()))
	if !errors.Is(err, r.err) {
		t.Fatalf("err %v, want the handler's refusal", err)
	}
	if a.data != old || !old.live(a) {
		t.Error("a refused detach changed the open session")
	}
	if len(r.events) != 0 {
		t.Errorf("a refused detach emitted %+v", r.events)
	}
}

// A workspace still booting keeps its Boot: detach refuses.
func testDetachForegroundRefusesWhileBooting(t *testing.T) {
	fs, cache, a := fakeWorkspaceApp(t)
	a.Attach(core.New(slack.New(fs.Creds()), store.New(cache)), cache) // not started: Boot hasn't run
	c := a.Core()
	t.Cleanup(func() { _ = c.Close() })
	var r bgRecorder
	r.install(a)
	_, err := a.DetachForeground(WorkspaceKey(c))
	if !errors.Is(err, errDetachBooting) {
		t.Fatalf("err %v, want errDetachBooting", err)
	}
	if a.data == nil || len(r.calls) != 0 {
		t.Errorf("a booting detach reached the handler or dropped the session (calls %v)", r.calls)
	}
}

// The key must name the open workspace.
func testDetachForegroundKeyMustBeOpen(t *testing.T) {
	a, _, _ := themeOldSession(t)
	var r bgRecorder
	r.install(a)
	if _, err := a.DetachForeground("T999:U999"); !errors.Is(err, errNotForeground) {
		t.Fatalf("err %v, want errNotForeground", err)
	}
	if len(r.calls) != 0 || a.data == nil {
		t.Error("a wrong key reached the handler or closed the session")
	}
}

func TestBackground(t *testing.T) {
	t.Run("Registry", testBackgroundRegistry)
	t.Run("RegistryKeepsGridAndDuplicateUsersApart", testBackgroundRegistryKeepsGridAndDuplicateUsersApart)
	t.Run("OSClickSwitchesWorkspaceAndNavigates", testBackgroundOSClickSwitchesWorkspaceAndNavigates)
	t.Run("UnreadsAggregateDockTrayAndSwitcher", testBackgroundUnreadsAggregateDockTrayAndSwitcher)
	t.Run("NotificationClickQueuedWhileBooting", testBackgroundNotificationClickQueuedWhileBooting)
	t.Run("PrivacyFilterFailsClosedWithActivePlugins", testBackgroundPrivacyFilterFailsClosedWithActivePlugins)
	t.Run("PrivacyDoesNotFailOpenDuringSwitch", testBackgroundPrivacyDoesNotFailOpenDuringSwitch)
}

// Background registry: keys are the core's WorkspaceKey, unique, never the
// open workspace's, and a detach hands the core back.
func testBackgroundRegistry(t *testing.T) {
	a, _, _ := themeOldSession(t)
	var r bgRecorder
	r.install(a)

	fsBg := themeNewWorkspace(t)
	bgCreds := fsBg.Creds() // a different workspace and viewer than the open one
	bgCreds.Team, bgCreds.UserID = "T-BG", "U-BG"
	bg := core.New(slack.New(bgCreds), store.New(t.TempDir()))
	t.Cleanup(func() { _ = bg.Close() })
	key := WorkspaceKey(bg)

	if err := a.AttachBackground("wrong", bg); !errors.Is(err, errBgKeyMismatch) {
		t.Errorf("wrong key: %v, want errBgKeyMismatch", err)
	}
	if err := a.AttachBackground(WorkspaceKey(a.Core()), a.Core()); !errors.Is(err, errBgIsForeground) {
		t.Errorf("the open workspace as background: %v, want errBgIsForeground", err)
	}
	if err := a.AttachBackground(key, bg); err != nil {
		t.Fatalf("AttachBackground: %v", err)
	}
	if err := a.AttachBackground(key, bg); !errors.Is(err, errBgDuplicate) {
		t.Errorf("duplicate: %v, want errBgDuplicate", err)
	}
	if got := a.BackgroundKeys(); !reflect.DeepEqual(got, []string{key}) {
		t.Errorf("BackgroundKeys %v, want [%s]", got, key)
	}
	got, err := a.DetachBackground(key)
	if err != nil || got != bg {
		t.Fatalf("DetachBackground: %v (same core %v)", err, got == bg)
	}
	if _, err := a.DetachBackground(key); !errors.Is(err, errNoBackgroundKey) {
		t.Errorf("second detach: %v, want errNoBackgroundKey", err)
	}
	if bg.Released() {
		t.Error("detaching the background workspace released its core")
	}
	want := []BackgroundEvent{{Kind: BackgroundAttached, Key: key}, {Kind: BackgroundDetached, Key: key}}
	if !reflect.DeepEqual(r.events, want) {
		t.Errorf("lifecycle events %+v, want %+v", r.events, want)
	}
}

// A detached workspace can be reattached as a background one under the same
// key, so a Park then a Promote round-trip keeps the same identity.
func testDetachedWorkspaceReattachesUnderSameKey(t *testing.T) {
	a, _, _ := themeOldSession(t)
	c := a.Core()
	t.Cleanup(func() { _ = c.Close() })
	a.SetDetachHandler(func(string, *core.App) error { return nil })
	key := WorkspaceKey(c)

	if _, err := a.DetachForeground(key); err != nil {
		t.Fatalf("DetachForeground: %v", err)
	}
	if err := a.AttachBackground(key, c); err != nil {
		t.Fatalf("AttachBackground after detach: %v", err)
	}
	if got, err := a.DetachBackground(key); err != nil || got != c {
		t.Errorf("reattached workspace: %v", err)
	}
}

// The key is workspaces.Key exactly: TEAM/USER, or ENTERPRISE/TEAM/USER on a
// Grid org. The same user in two teams, or in one team under two orgs, is two
// workspaces.
func testWorkspaceKeyMatchesWorkspacesKey(t *testing.T) {
	cases := []struct {
		name  string
		creds slack.Creds
		want  string
	}{
		{"plain", slack.Creds{Team: "T1", UserID: "U1"}, "T1/U1"},
		{"grid", slack.Creds{EnterpriseID: "E1", Team: "T1", UserID: "U1"}, "E1/T1/U1"},
		{"same user, other team", slack.Creds{Team: "T2", UserID: "U1"}, "T2/U1"},
		{"same team and user, other org", slack.Creds{EnterpriseID: "E2", Team: "T1", UserID: "U1"}, "E2/T1/U1"},
	}
	for _, tc := range cases {
		c := core.New(slack.New(tc.creds), store.New(t.TempDir()))
		t.Cleanup(func() { _ = c.Close() })
		if got := WorkspaceKey(c); got != tc.want {
			t.Errorf("%s: key %q, want %q", tc.name, got, tc.want)
		}
		if got := WorkspaceKey(c); got != workspaces.Key(tc.creds) {
			t.Errorf("%s: key %q differs from workspaces.Key %q", tc.name, got, workspaces.Key(tc.creds))
		}
	}
}

// Those four workspaces are distinct to the registry, so none is refused.
func testBackgroundRegistryKeepsGridAndDuplicateUsersApart(t *testing.T) {
	a, _, _ := themeOldSession(t)
	creds := []slack.Creds{
		{Team: "T1", UserID: "U1"},
		{EnterpriseID: "E1", Team: "T1", UserID: "U1"},
		{Team: "T2", UserID: "U1"},
	}
	var keys []string
	for _, cr := range creds {
		c := core.New(slack.New(cr), store.New(t.TempDir()))
		t.Cleanup(func() { _ = c.Close() })
		k := WorkspaceKey(c)
		if err := a.AttachBackground(k, c); err != nil {
			t.Fatalf("AttachBackground(%s): %v", k, err)
		}
		keys = append(keys, k)
	}
	if got := a.BackgroundKeys(); len(got) != 3 || !reflect.DeepEqual(got, []string{"E1/T1/U1", "T1/U1", "T2/U1"}) {
		t.Errorf("BackgroundKeys %v, want the three distinct keys (attached %v)", got, keys)
	}
}

// A workspace still starting refuses detach, and a refusal changes nothing.
func testDetachForegroundRefusesWhileTautStarts(t *testing.T) {
	a, old, _ := themeOldSession(t)
	var r bgRecorder
	r.install(a)
	old.tautStarting = true
	_, err := a.DetachForeground(WorkspaceKey(a.Core()))
	old.tautStarting = false
	if !errors.Is(err, errDetachBooting) {
		t.Fatalf("err %v, want errDetachBooting while Taut starts", err)
	}
	if a.data != old || len(r.calls) != 0 {
		t.Error("a refused detach reached the handler or closed the session")
	}
}

// Detach leaves no UI global or Taut runtime pointing at the old core, and the
// route goes as on a switch.
func testDetachForegroundClearsGlobalsAndRoute(t *testing.T) {
	a, old, _ := themeOldSession(t)
	c := a.Core()
	t.Cleanup(func() { _ = c.Close() })
	var r bgRecorder
	r.install(a)
	a.router.Push(Route("c/" + wsOldChannel))

	memberReadOwner.mu.Lock()
	owned := memberReadOwner.c == c
	memberReadOwner.mu.Unlock()
	if !owned {
		t.Fatal("the window's member reads don't name the session's core; the check proves nothing")
	}

	if _, err := a.DetachForeground(WorkspaceKey(c)); err != nil {
		t.Fatalf("DetachForeground: %v", err)
	}
	memberReadOwner.mu.Lock()
	stillOwned := memberReadOwner.c == c
	memberReadOwner.mu.Unlock()
	if stillOwned {
		t.Error("the member-read hook still points at the detached core")
	}
	if tautOwner.Load() != nil {
		t.Error("the Taut bridge still belongs to the detached session")
	}
	if old.taut != nil || old.slick != nil {
		t.Error("the detached session still holds its Taut or Slick runtime")
	}
	deadline := time.Now().Add(10 * time.Second)
	for tautClosing.Load() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the detached Taut runtime never finished closing (count %d)", tautClosing.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if cur := a.router.Current(); cur != "" {
		t.Errorf("route after detach is %q; the detached workspace's route must go", cur)
	}
	if c.Released() {
		t.Error("detach released the core")
	}
}

// After a detach the window shows the opening state (the switch card), not the
// sign-in card, so the next session attaches over it as a switch does.
func testDetachForegroundShowsOpeningState(t *testing.T) {
	a, _, _ := themeOldSession(t)
	var r bgRecorder
	r.install(a)
	if _, err := a.DetachForeground(WorkspaceKey(a.Core())); err != nil {
		t.Fatalf("DetachForeground: %v", err)
	}
	if a.login == nil || !a.login.switching {
		t.Errorf("after detach the card is %+v, want the switching (opening) state", a.login)
	}
}

// The detached core's open-files saver is cleared: its later changes don't
// write the window's prefs. Before the detach the saver does write them.
func testDetachForegroundStopsOpenFilesSaver(t *testing.T) {
	a, _, _ := themeOldSession(t)
	c := a.Core()
	t.Cleanup(func() { _ = c.Close() })
	var r bgRecorder
	r.install(a)
	team := c.C.Creds.Team

	c.AddOpenFile("F0OPENBEFORE")
	a.drain()
	if _, ok := a.prefs.OpenFiles[team]; !ok {
		t.Fatal("the saver didn't write the open files before the detach; the check proves nothing")
	}
	if _, err := a.DetachForeground(WorkspaceKey(c)); err != nil {
		t.Fatalf("DetachForeground: %v", err)
	}
	before := a.prefs.OpenFiles
	c.AddOpenFile("F0OPENAFTER")
	a.drain()
	if !reflect.DeepEqual(a.prefs.OpenFiles, before) {
		t.Errorf("the detached core's open-files change reached the window's prefs: %+v", a.prefs.OpenFiles)
	}
}

// A detach asked for while the workspace starts runs once it has booted.
func testQueuedDetachRunsAfterBoot(t *testing.T) {
	fs, cache, a := fakeWorkspaceApp(t)
	a.Attach(core.New(slack.New(fs.Creds()), store.New(cache)), cache) // not started yet
	b := a.data
	c := b.core
	t.Cleanup(func() { _ = c.Close() })
	var r bgRecorder
	r.install(a)
	key := WorkspaceKey(c)

	var gotCore *core.App
	var gotErr error
	called := 0
	a.DetachForegroundWhenReady(key, func(cc *core.App, err error) { called++; gotCore, gotErr = cc, err })
	if called != 0 || a.data != b {
		t.Fatal("a detach queued while starting ran or closed the session at once")
	}
	if err := a.bgs.waiting; err == nil {
		t.Fatal("nothing is queued")
	}
	b.booted = time.Now() // the boot finished (backend's boot calls runQueuedDetach)
	a.runQueuedDetach(b)
	if called != 1 || gotErr != nil || gotCore != c {
		t.Fatalf("queued detach: called %d, err %v, core ok %v", called, gotErr, gotCore == c)
	}
	if a.data != nil || c.Released() {
		t.Error("the queued detach left the session open or released the core")
	}
}

func TestQueuedDetachFailsWhenSessionEndsCases(t *testing.T) {
	t.Run("QueuedDetachFailsWhenSessionEnds", testQueuedDetachFailsWhenSessionEnds)
	t.Run("QueuedDetachRefusesSecond", testQueuedDetachRefusesSecond)
	t.Run("SwitchHandoffTakenKeepsLiveCoreRunning", testSwitchHandoffTakenKeepsLiveCoreRunning)
	t.Run("SwitchHandoffRefusalKeepsSession", testSwitchHandoffRefusalKeepsSession)
	t.Run("SwitchHandoffNotTakenRunsTeardown", testSwitchHandoffNotTakenRunsTeardown)
	t.Run("SwitchHandoffSkippedForOpenWorkspace", testSwitchHandoffSkippedForOpenWorkspace)
	t.Run("SwitchHandoffOnSignInCardWithoutCore", testSwitchHandoffOnSignInCardWithoutCore)
	t.Run("SwitchHandoffRefusalOnSignInCard", testSwitchHandoffRefusalOnSignInCard)
	t.Run("SwitchHandoffRefusesWhileStarting", testSwitchHandoffRefusesWhileStarting)
	t.Run("SwitchWithoutHandoffTearsDown", testSwitchWithoutHandoffTearsDown)
	t.Run("CrossWorkspaceLedgerDedupAcrossBackgroundAndForeground", testCrossWorkspaceLedgerDedupAcrossBackgroundAndForeground)
	t.Run("RealtimeAllowedGatePreventsBackendOverride", testRealtimeAllowedGatePreventsBackendOverride)
}

// A workspace that ends before its queued detach runs fails the detach; the
// switch never waits on it.
func testQueuedDetachFailsWhenSessionEnds(t *testing.T) {
	fs, cache, a := fakeWorkspaceApp(t)
	a.Attach(core.New(slack.New(fs.Creds()), store.New(cache)), cache)
	c := a.Core()
	t.Cleanup(func() { _ = c.Close() })
	var r bgRecorder
	r.install(a)

	var gotErr error
	a.DetachForegroundWhenReady(WorkspaceKey(c), func(_ *core.App, err error) { gotErr = err })
	a.endSession(false)                // the switch ends the session
	time.Sleep(300 * time.Millisecond) // stop's background saves finish before the temp dir goes

	if !errors.Is(gotErr, errDetachSwitched) {
		t.Errorf("queued detach err %v, want errDetachSwitched", gotErr)
	}
	if a.bgs.waiting != nil {
		t.Error("the failed detach is still queued")
	}
}

// One queued detach at a time: a second is refused at once.
func testQueuedDetachRefusesSecond(t *testing.T) {
	fs, cache, a := fakeWorkspaceApp(t)
	a.Attach(core.New(slack.New(fs.Creds()), store.New(cache)), cache)
	c := a.Core()
	t.Cleanup(func() { _ = c.Close() })
	var r bgRecorder
	r.install(a)
	key := WorkspaceKey(c)
	a.DetachForegroundWhenReady(key, func(*core.App, error) {})
	var gotErr error
	a.DetachForegroundWhenReady(key, func(_ *core.App, err error) { gotErr = err })
	if !errors.Is(gotErr, errDetachQueued) {
		t.Errorf("second queued detach err %v, want errDetachQueued", gotErr)
	}
	a.failWaitingDetach()
}

// handoffRecorder is a SwitchHandoff fake. It records each call and returns
// the configured outcome. attached counts the Attach closures the UI ran.
type handoffRecorder struct {
	targets  []string
	lives    []*core.App
	outcome  SwitchOutcome
	err      error
	attached int
	// attach is what the Taken outcome shows (the promoted target).
	attach func()
}

func (r *handoffRecorder) install(a *App) {
	a.SetSwitchHandoff(func(target string, live *core.App) (SwitchOutcome, error) {
		r.targets = append(r.targets, target)
		r.lives = append(r.lives, live)
		if r.err != nil {
			return SwitchOutcome{}, r.err
		}
		out := r.outcome
		if out.Taken && out.Attach == nil {
			out.Attach = func() {
				r.attached++
				if r.attach != nil {
					r.attach()
				}
			}
		}
		return out, nil
	})
}

// switchCounter stands in for main's SwitchAccount.
type switchCounter struct{ got []slack.Creds }

func (s *switchCounter) install(a *App) {
	a.opts.SwitchAccount = func(c slack.Creds) { s.got = append(s.got, c) }
}

// handoffTarget is a workspace other than the fakes' default one (its key
// differs, so it is never the open workspace).
func handoffTarget(t *testing.T) slack.Creds {
	t.Helper()
	return slack.Creds{Token: "xoxc-test", Cookie: "xoxd-fake", Team: "T222", UserID: "U222"}
}

// A taken handoff: the caller's core is not stopped or released, the window
// lets go of it, the target's Attach shows it, and SwitchAccount never runs.
func testSwitchHandoffTakenKeepsLiveCoreRunning(t *testing.T) {
	a, old, _ := themeOldSession(t)
	live := a.Core()
	t.Cleanup(func() { _ = live.Close() })
	cache := t.TempDir()
	target := handoffTarget(t)

	var h handoffRecorder
	var sw switchCounter
	h.install(a)
	sw.install(a)
	var shown *core.App
	h.outcome = SwitchOutcome{Taken: true}
	h.attach = func() {
		shown = core.New(slack.New(target), store.New(cache))
		a.Attach(shown, cache)
	}
	t.Cleanup(func() {
		if shown != nil {
			_ = shown.Close()
		}
	})

	a.switchAccount(target)

	if want := []string{workspaces.Key(target)}; len(h.targets) != 1 || h.targets[0] != want[0] {
		t.Fatalf("handoff targets %v, want %v", h.targets, want)
	}
	if h.lives[0] != live {
		t.Errorf("handoff got live core %p, want the open one %p", h.lives[0], live)
	}
	if h.attached != 1 {
		t.Errorf("Attach ran %d times, want 1", h.attached)
	}
	if len(sw.got) != 0 {
		t.Errorf("SwitchAccount ran after a taken handoff: %+v", sw.got)
	}
	if live.Released() {
		t.Error("the taken core was released by the window")
	}
	if n := len(live.Snapshot().Convs); n == 0 {
		t.Error("the taken core no longer answers: it was stopped")
	}
	if a.Core() != shown {
		t.Error("the window doesn't show the promoted target")
	}
	ran := false
	old.post(a, func() { ran = true })
	a.drain()
	if ran {
		t.Error("a callback of the released session ran on the window")
	}
}

// A refused handoff changes nothing: the open session stays, its core keeps
// running, SwitchAccount doesn't run, and the toast shows a safe user-facing
// message rather than raw Go error text.
func testSwitchHandoffRefusalKeepsSession(t *testing.T) {
	a, old, _ := themeOldSession(t)
	live := a.Core()
	t.Cleanup(func() { _ = live.Close() })
	var h handoffRecorder
	var sw switchCounter
	h.install(a)
	sw.install(a)
	h.err = errors.New("open /secret/creds.json: permission denied")

	a.switchAccount(handoffTarget(t))

	if a.data != old || a.Core() != live {
		t.Error("a refused switch changed the open session")
	}
	if live.Released() {
		t.Error("a refused switch released the core")
	}
	if len(sw.got) != 0 {
		t.Errorf("SwitchAccount ran after a refused handoff: %+v", sw.got)
	}
	if a.toast.text != switchRefusedOpenMsg {
		t.Errorf("toast %q, want safe refusal %q", a.toast.text, switchRefusedOpenMsg)
	}
}

// Not taken (the target isn't pooled): the old switch runs, the open session
// is stopped, and SwitchAccount runs.
func testSwitchHandoffNotTakenRunsTeardown(t *testing.T) {
	a, _, _ := themeOldSession(t)
	live := a.Core()
	var h handoffRecorder
	var sw switchCounter
	h.install(a)
	sw.install(a)

	target := handoffTarget(t)
	a.switchAccount(target)
	waitFor(t, a, "the open core to close", live.Released)

	if len(h.targets) != 1 {
		t.Fatalf("handoff ran %d times, want 1", len(h.targets))
	}
	if a.data != nil {
		t.Error("the old session is still open after a switch that wasn't taken")
	}
	if len(sw.got) != 1 || sw.got[0].Team != target.Team {
		t.Errorf("SwitchAccount got %+v, want the target", sw.got)
	}
}

// Switching to the open workspace is a reconnect: no handoff, and the route
// is kept (endSession with keepRoute).
func testSwitchHandoffSkippedForOpenWorkspace(t *testing.T) {
	a, _, _ := themeOldSession(t)
	live := a.Core()
	var h handoffRecorder
	var sw switchCounter
	h.install(a)
	sw.install(a)

	a.switchAccount(live.C.Creds)
	waitFor(t, a, "the open core to close", live.Released)

	if len(h.targets) != 0 {
		t.Errorf("handoff ran for the open workspace: %v", h.targets)
	}
	if len(sw.got) != 1 {
		t.Errorf("SwitchAccount ran %d times, want 1", len(sw.got))
	}
}

// No open core (the sign-in card): the hook still runs, with live nil, and a
// taken outcome shows the target and clears the card.
func testSwitchHandoffOnSignInCardWithoutCore(t *testing.T) {
	_, cache, a := fakeWorkspaceApp(t)
	a.login = nil
	a.beginSwitch("")
	var h handoffRecorder
	var sw switchCounter
	h.install(a)
	sw.install(a)
	h.outcome = SwitchOutcome{Taken: true}
	target := handoffTarget(t)
	h.attach = func() {
		c := core.New(slack.New(target), store.New(cache))
		t.Cleanup(func() { _ = c.Close() })
		a.Attach(c, cache)
	}

	a.switchAccount(target)

	if len(h.lives) != 1 || h.lives[0] != nil {
		t.Fatalf("handoff live core %v, want nil on the sign-in card", h.lives)
	}
	if h.attached != 1 || a.data == nil || a.login != nil {
		t.Errorf("taken switch: attached %d, session %v, card %v; want 1, open, cleared", h.attached, a.data != nil, a.login != nil)
	}
	if len(sw.got) != 0 {
		t.Errorf("SwitchAccount ran after a taken handoff: %+v", sw.got)
	}
}

// A refused switch from the sign-in card keeps the card and shows the error on
// it, since no session is open to fall back to.
func testSwitchHandoffRefusalOnSignInCard(t *testing.T) {
	_, _, a := fakeWorkspaceApp(t)
	a.login = nil
	a.beginSwitch("")
	var h handoffRecorder
	h.install(a)
	var sw switchCounter
	sw.install(a)
	h.err = errors.New("internal store error: /secret/workspaces.json")

	a.switchAccount(handoffTarget(t))
	waitFor(t, a, "the card error", func() bool { return a.login != nil && a.login.err == switchRefusedSignInMsg })

	if a.login == nil || a.login.err != switchRefusedSignInMsg || a.login.switching {
		t.Errorf("card after refusal: want the safe error %q and no opening state (got %q, card up: %v)", switchRefusedSignInMsg, a.login.err, a.login != nil)
	}
}

// A switch while the open workspace is still starting is refused before the
// hook runs, and the session stays.
func testSwitchHandoffRefusesWhileStarting(t *testing.T) {
	a, old, _ := themeOldSession(t)
	live := a.Core()
	t.Cleanup(func() { _ = live.Close() })
	booted := old.booted
	old.booted = time.Time{}
	t.Cleanup(func() { old.booted = booted })
	var h handoffRecorder
	var sw switchCounter
	h.install(a)
	sw.install(a)

	a.switchAccount(handoffTarget(t))

	if len(h.targets) != 0 {
		t.Errorf("handoff ran while the workspace was starting")
	}
	if a.data != old || len(sw.got) != 0 {
		t.Error("a switch during startup changed the session")
	}
	if a.toast.text != switchBootingMsg {
		t.Errorf("toast %q, want the startup refusal %q", a.toast.text, switchBootingMsg)
	}
}

// Without a hook the switch is the same as before the hook existed.
func testSwitchWithoutHandoffTearsDown(t *testing.T) {
	a, _, _ := themeOldSession(t)
	live := a.Core()
	var sw switchCounter
	sw.install(a)

	a.switchAccount(handoffTarget(t))
	waitFor(t, a, "the open core to close", live.Released)

	if a.data != nil || len(sw.got) != 1 {
		t.Errorf("no hook: session %v, SwitchAccount %d calls; want closed and 1", a.data != nil, len(sw.got))
	}
}

// testBackgroundOSClickSwitchesWorkspaceAndNavigates verifies the full UI
// click-to-switch path through App.NewBGOSSink, BGRoutes, and
// OpenBackgroundNotification: clicking a background workspace's OS toast
// switches to that workspace and navigates directly to the message/thread (or
// Later reminder) once attached, and toggling device Notifications live-gates
// background delivery.
func testBackgroundOSClickSwitchesWorkspaceAndNavigates(t *testing.T) {
	fsA, cacheA, a := fakeWorkspaceApp(t)
	fsB, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fsB.Close() })
	cacheB := t.TempDir()

	// Install a fake shared OS notifier so this test is platform-independent
	// (macOS go-test runs outside Clack.app where UNUserNotificationCenter is off).
	fake := &bgosNoteFake{}
	a.notify = fake

	if ok, why := a.BackgroundNotificationsAvailable(); !ok {
		t.Fatalf("BackgroundNotificationsAvailable = false (%q), want true with fake notifier", why)
	}

	credsA := fsA.Creds()
	credsA.Team, credsA.UserID, credsA.EnterpriseID = "T0BGAAA1", "U0BGAAA1", ""
	credsB := fsB.Creds()
	credsB.Team, credsB.UserID, credsB.EnterpriseID = "T0BGBBB2", "U0BGBBB2", ""
	keyA, keyB := workspaces.Key(credsA), workspaces.Key(credsB)

	coreA := core.New(slack.New(credsA), store.New(cacheA))
	t.Cleanup(func() { _ = coreA.Close() })
	coreB := core.New(slack.New(credsB), store.New(cacheB))
	t.Cleanup(func() { _ = coreB.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := coreB.Boot(ctx); err != nil {
		t.Fatalf("boot B: %v", err)
	}
	coreB.S.Lock()
	coreB.S.TeamID = credsB.Team
	coreB.S.TeamName = "Beta Workspace"
	coreB.S.Unlock()

	curKey := keyA
	a.SetCurrentWorkspaceID(func() string { return curKey })
	a.SetSwitchAccount(func(slack.Creds) {
		t.Error("SwitchAccount should not run when handoff promotes B")
	})
	a.SetSwitchHandoff(func(target string, live *core.App) (SwitchOutcome, error) {
		if target != keyB {
			return SwitchOutcome{}, nil
		}
		return SwitchOutcome{Taken: true, Attach: func() {
			curKey = keyB
			a.Attach(coreB, cacheB)
			if a.data != nil {
				a.data.start(a)
			}
		}}, nil
	})
	a.SetWorkspaceHandlers(
		func() []Workspace {
			return []Workspace{{ID: keyA, Name: "Alpha"}, {ID: keyB, Name: "Beta Workspace"}}
		},
		func() {},
		func(id string) {
			if id == keyB {
				a.SwitchWorkspace(credsB)
			}
		},
	)

	a.Attach(coreA, cacheA)
	a.data.booted = time.Now() // workspace A has finished booting so handoff is allowed

	// Device Notifications gate follows toggleNotify() live.
	gate := a.BackgroundNotifyGate()
	if !gate() {
		t.Fatal("BackgroundNotifyGate should start true")
	}
	a.toggleNotify()
	if gate() {
		t.Fatal("BackgroundNotifyGate should turn false after toggleNotify")
	}
	a.toggleNotify()
	if !gate() {
		t.Fatal("BackgroundNotifyGate should turn true again")
	}

	routes := NewBGRoutes(a.OpenBackgroundNotification)
	sink, err := a.NewBGOSSink(routes, func(string) bool { return false })
	if err != nil {
		t.Fatalf("NewBGOSSink: %v", err)
	}

	chB := fsB.ChannelIDs()[0]
	const tsB = "1762900555.000100"
	toast := BGToast{
		Account:    keyB,
		ID:         buildNotificationID(credsB.Team, noteTypeMessage, messageNotificationPayload(chB, tsB, "")...),
		GroupID:    buildNotificationID(credsB.Team, noteTypeMessage, chB),
		Title:      "New message in #general",
		Body:       "ping from beta",
		Team:       credsB.Team,
		Workspace:  "Beta Workspace",
		Activation: BGActivation{Account: keyB, Team: credsB.Team, Channel: chB, TS: tsB},
	}
	routes.remember(toast)
	if err := sink.Show(toast); err != nil {
		t.Fatalf("BGOSSink.Show: %v", err)
	}
	notes := fake.all()
	if len(notes) != 1 {
		t.Fatalf("notes shown = %d, want 1", len(notes))
	}

	// Simulate clicking the OS toast while A is open.
	notes[0].Activated(toastActivation{Type: "notification"})
	wsWait(t, a, "switch and navigate to B's message", func() bool {
		return a.Core() == coreB && a.router.Current() == Route("c/"+chB+"/m/"+tsB)
	})

	// Clicking a Later reminder toast for the now-active workspace opens Later.
	savedKey := chB + "-" + tsB
	savedToast := BGToast{
		Account:    keyB,
		ID:         buildNotificationID(credsB.Team, noteTypeSaved, savedKey, "1"),
		Title:      "Reminder due",
		Body:       "check this",
		Team:       credsB.Team,
		Workspace:  "Beta Workspace",
		Activation: BGActivation{Account: keyB, Team: credsB.Team, Channel: chB, TS: tsB, SavedKey: savedKey},
	}
	routes.remember(savedToast)
	if err := sink.Show(savedToast); err != nil {
		t.Fatalf("Show saved toast: %v", err)
	}
	notes = fake.all()
	notes[1].Activated(toastActivation{Type: "notification"})
	wsWait(t, a, "navigate to Later", func() bool {
		return a.router.Current().Page() == "later"
	})
}

// testBackgroundUnreadsAggregateDockTrayAndSwitcher verifies that background
// workspace unread summaries aggregate into Dock/taskbar/tray counts and
// switcher rows without double-counting the foreground workspace or polluting
// the foreground window title.
func testBackgroundUnreadsAggregateDockTrayAndSwitcher(t *testing.T) {
	fsA, cacheA, a := fakeWorkspaceApp(t)
	a.notify = &bgosNoteFake{}
	credsA := fsA.Creds()
	credsA.Team, credsA.UserID, credsA.EnterpriseID = "T0UNRAAA", "U0UNRAAA", ""
	keyA := workspaces.Key(credsA)
	const keyB = "T0UNRBBB/U0UNRBBB"
	const keyC = "T0UNRCCC/U0UNRCCC"

	coreA := core.New(slack.New(credsA), store.New(cacheA))
	t.Cleanup(func() { _ = coreA.Close() })
	a.Attach(coreA, cacheA)
	a.data.booted = time.Now() // workspace A has finished booting so handoff is allowed
	a.SetCurrentWorkspaceID(func() string { return keyA })
	a.SetWorkspaceHandlers(
		func() []Workspace {
			return []Workspace{
				{ID: keyA, Name: "Alpha"},
				{ID: keyB, Name: "Beta"},
				{ID: keyC, Name: "Gamma"},
			}
		},
		func() {},
		func(string) {},
	)

	a.SetBackgroundUnread(keyB, core.UnreadSummary{Desktop: core.DesktopUnreads{Count: 3, HasUnreads: true, Bullet: true}, HomeUnread: true})
	a.SetBackgroundUnread(keyC, core.UnreadSummary{Desktop: core.DesktopUnreads{Count: 0, HasUnreads: true, Bullet: true}, HomeUnread: true})
	// Even if a stale entry for the foreground key were passed, desktopUnreads must not double-count it.
	a.SetBackgroundUnread(keyA, core.UnreadSummary{Desktop: core.DesktopUnreads{Count: 99, HasUnreads: true, Bullet: true}})
	a.drain()

	du := a.desktopUnreads()
	if du.Count != 3 || !du.HasUnreads {
		t.Fatalf("desktopUnreads = %+v, want Count=3 HasUnreads=true", du)
	}
	if fg := a.foregroundDesktopUnreads(); fg.Count != 0 {
		t.Fatalf("foregroundDesktopUnreads polluted by background: %+v", fg)
	}
	if state, tip := trayState(du); state != desktop.TrayHighlight || tip != TrayTooltip(3, true) {
		t.Fatalf("trayState = (%v, %q)", state, tip)
	}

	rows := a.workspaceRowsFor(keyA)
	if r, ok := menuRow(rows, "workspace-"+keyB); !ok || r.Right != "3" {
		t.Fatalf("workspace B row = %+v (ok %v), want Right=\"3\"", r, ok)
	}
	if r, ok := menuRow(rows, "workspace-"+keyC); !ok || r.Right != "•" {
		t.Fatalf("workspace C row = %+v (ok %v), want Right=\"•\"", r, ok)
	}
	if r, ok := menuRow(rows, "workspace-"+keyA); !ok || r.Right != "" {
		t.Fatalf("active workspace A row = %+v, want empty Right", r)
	}

	a.ClearBackgroundUnread(keyB)
	a.drain()
	du = a.desktopUnreads()
	if du.Count != 0 || !du.HasUnreads {
		t.Fatalf("after clearing B: desktopUnreads = %+v, want Count=0 HasUnreads=true", du)
	}
	a.ClearBackgroundUnread(keyC)
	a.drain()
	du = a.desktopUnreads()
	if du.Count != 0 || du.HasUnreads {
		t.Fatalf("after clearing C: desktopUnreads = %+v, want zero", du)
	}
}

// testCrossWorkspaceLedgerDedupAcrossBackgroundAndForeground verifies that a
// notification delivered in the background is suppressed in the foreground
// after promotion (and vice versa), a sink error releases the claim, and
// PurgeNotificationAccount clears claims on sign-out.
func testCrossWorkspaceLedgerDedupAcrossBackgroundAndForeground(t *testing.T) {
	fs, cache, a := fakeWorkspaceApp(t)
	creds := fs.Creds()
	creds.Team, creds.UserID, creds.EnterpriseID = "T0DEDUP1", "U0DEDUP1", ""
	key := workspaces.Key(creds)

	c := core.New(slack.New(creds), store.New(cache))
	t.Cleanup(func() { _ = c.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := c.Boot(ctx); err != nil {
		t.Fatalf("boot: %v", err)
	}
	ch := fs.ChannelIDs()[0]

	failSink := &bgErrSink{err: errors.New("os refused")}
	okSink := &bgFakeSink{}
	ledger := a.NotificationLedger()

	// 1. A sink failure releases the ledger claim so a retry is not suppressed.
	nFail, err := NewBGNotifier(BGSession{Account: key, Core: c, SelfID: c.S.SelfID(), Ledger: ledger}, failSink, nil, bgGateOn())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nFail.Close)
	nFail.deliverDedup(BGToast{Account: key, ID: "id-1", Team: creds.Team}, ch, "1762900001.000100", true)
	if ledger.Shown(WorkspaceAccountFor(c), ch, "1762900001.000100") {
		t.Fatal("failed sink delivery should release its ledger claim")
	}

	// 2. A successful background delivery records in the shared ledger and
	// suppresses a duplicate claim for the same recipient/channel/ts.
	nOK, err := NewBGNotifier(BGSession{Account: key, Core: c, SelfID: c.S.SelfID(), Ledger: ledger}, okSink, nil, bgGateOn())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nOK.Close)
	if !nOK.deliverDedup(BGToast{Account: key, ID: "id-2", Team: creds.Team}, ch, "1762900002.000100", true) {
		t.Fatal("first delivery was unexpectedly suppressed")
	}
	if nOK.deliverDedup(BGToast{Account: key, ID: "id-2", Team: creds.Team}, ch, "1762900002.000100", true) {
		t.Fatal("duplicate delivery for same account/channel/ts should be suppressed")
	}
	if got := len(okSink.toasts()); got != 1 {
		t.Fatalf("sink deliveries = %d, want 1", got)
	}

	// 3. Sign-out purge removes the account's entries.
	if removed := a.PurgeNotificationAccount(c); removed != 1 {
		t.Fatalf("PurgeNotificationAccount removed %d, want 1", removed)
	}
	if ledger.Shown(WorkspaceAccountFor(c), ch, "1762900002.000100") {
		t.Fatal("purged entry still present in ledger")
	}
}

type bgErrSink struct{ err error }

func (s *bgErrSink) Show(BGToast) error { return s.err }

// testRealtimeAllowedGatePreventsBackendOverride verifies that SetRealtimeAllowed
// prevents backend.start from enabling realtime when the caller's claim gate
// refuses it.
func testRealtimeAllowedGatePreventsBackendOverride(t *testing.T) {
	fs, cache, a := fakeWorkspaceApp(t)
	a.opts.NoRealtime = false // normally backend.start would call SetRealtime(true)
	c := core.New(slack.New(fs.Creds()), store.New(cache))
	t.Cleanup(func() { _ = c.Close() })
	a.SetRealtimeAllowed(func(*core.App) bool { return false })
	a.Attach(c, cache)
	a.data.start(a)
	if c.Realtime() {
		t.Fatal("backend.start enabled realtime despite SetRealtimeAllowed returning false")
	}
}

// testBackgroundNotificationClickQueuedWhileBooting verifies that clicking a
// background notification while the current foreground workspace is still
// booting queues the switch instead of refusing and dropping it, then promotes
// and navigates once the foreground finishes starting.
func testBackgroundNotificationClickQueuedWhileBooting(t *testing.T) {
	fsA, cacheA, a := fakeWorkspaceApp(t)
	fsB, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fsB.Close() })
	cacheB := t.TempDir()

	credsA := fsA.Creds()
	credsA.Team, credsA.UserID, credsA.EnterpriseID = "T0QAAA1", "U0QAAA1", ""
	credsB := fsB.Creds()
	credsB.Team, credsB.UserID, credsB.EnterpriseID = "T0QBBB2", "U0QBBB2", ""
	keyA, keyB := workspaces.Key(credsA), workspaces.Key(credsB)

	coreA := core.New(slack.New(credsA), store.New(cacheA))
	t.Cleanup(func() { _ = coreA.Close() })
	coreB := core.New(slack.New(credsB), store.New(cacheB))
	t.Cleanup(func() { _ = coreB.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := coreB.Boot(ctx); err != nil {
		t.Fatalf("boot B: %v", err)
	}

	curKey := keyA
	a.SetCurrentWorkspaceID(func() string { return curKey })
	a.SetSwitchAccount(func(slack.Creds) {
		t.Error("SwitchAccount should not run for a pooled promotion")
	})
	a.SetSwitchHandoff(func(target string, live *core.App) (SwitchOutcome, error) {
		if target != keyB {
			return SwitchOutcome{}, nil
		}
		return SwitchOutcome{Taken: true, Attach: func() {
			curKey = keyB
			a.Attach(coreB, cacheB)
			if a.data != nil {
				a.data.start(a)
			}
		}}, nil
	})
	a.SetWorkspaceHandlers(
		func() []Workspace { return []Workspace{{ID: keyA, Name: "A"}, {ID: keyB, Name: "B"}} },
		func() {},
		func(id string) {
			if id == keyB {
				a.SwitchWorkspace(credsB)
			}
		},
	)

	// Attach A while still booting (a.data.booted is zero -> starting() == true).
	a.Attach(coreA, cacheA)
	chB := fsB.ChannelIDs()[0]
	const tsB = "1762900777.000100"

	a.OpenBackgroundNotification(BGActivation{Account: keyB, Team: credsB.Team, Channel: chB, TS: tsB})
	a.drain()
	if a.Core() != coreA {
		t.Fatal("switch should wait while workspace A is still booting")
	}
	if a.bgs.pendingNav == nil || !a.bgs.pendingNav.waitingSwitch {
		t.Fatal("notification click should be queued with waitingSwitch=true while booting")
	}

	// Workspace A finishes booting -> queued switch runs, promotes B, and navigates.
	a.data.booted = time.Now()
	a.runQueuedBGSwitch(a.data)
	wsWait(t, a, "queued click switch and navigate to B", func() bool {
		return a.Core() == coreB && a.router.Current() == Route("c/"+chB+"/m/"+tsB)
	})
}

// testBackgroundPrivacyFilterFailsClosedWithActivePlugins verifies that
// App.NewBGOSSink allows background toasts when no notification/privacy plugins
// are active, and fails closed without passing background message text to the
// foreground plugin runtime when plugins are starting or when a Taut
// showNotification plugin (such as StreamerMode) or Slick notification filter
// is active.
func testBackgroundPrivacyFilterFailsClosedWithActivePlugins(t *testing.T) {
	fs, cache, a := fakeWorkspaceApp(t)
	c := core.New(slack.New(fs.Creds()), store.New(cache))
	t.Cleanup(func() { _ = c.Close() })
	fake := &bgosNoteFake{}
	a.notify = fake
	routes := NewBGRoutes(nil)
	sink, err := a.NewBGOSSink(routes, func(string) bool { return false })
	if err != nil {
		t.Fatalf("NewBGOSSink: %v", err)
	}

	const acct = "T0PRIV1/U0PRIV1"
	mkToast := func(ts, body string) BGToast {
		return BGToast{
			Account:    acct,
			ID:         buildNotificationID("T0PRIV1", noteTypeMessage, messageNotificationPayload("C1", ts, "")...),
			Title:      "New message in #secret",
			Body:       body,
			Team:       "T0PRIV1",
			Workspace:  "Secret Co",
			Activation: BGActivation{Account: acct, Team: "T0PRIV1", Channel: "C1", TS: ts},
		}
	}

	// 1. No active notification plugins -> allowed.
	if err := sink.Show(mkToast("1.1", "allowed body")); err != nil {
		t.Fatalf("Show with no plugins: %v", err)
	}
	if len(fake.all()) != 1 {
		t.Fatalf("notes = %d, want 1 with no plugins active", len(fake.all()))
	}

	// 2. Plugins still starting -> fail closed.
	a.setBGPluginPending()
	if err := sink.Show(mkToast("1.2", "secret while starting")); err != nil {
		t.Fatalf("Show while starting: %v", err)
	}
	if len(fake.all()) != 1 {
		t.Fatalf("notes = %d, want 1 (must fail closed while plugins are starting)", len(fake.all()))
	}

	// 3. Active Taut showNotification plugin (like StreamerMode) -> fail closed
	// and never pass the background message text into the foreground JS runtime.
	tt, err := taut.New(taut.Options{App: c, Dir: t.TempDir(), CredsPath: t.TempDir() + "/creds.json"})
	if err != nil {
		t.Fatalf("taut.New: %v", err)
	}
	t.Cleanup(func() { _ = tt.Close() })
	rt, err := tt.JS()
	if err != nil {
		t.Fatalf("tt.JS: %v", err)
	}
	if _, err := rt.Eval("test.js", `globalThis.__seen = []; globalThis.TautAPI.redux.patchThunk('showNotification', (orig) => (arg) => { globalThis.__seen.push(arg); return orig(arg); });`); err != nil {
		t.Fatalf("patch showNotification: %v", err)
	}
	wsWait(t, a, "showNotification patched", func() bool { return tt.ThunkPatched("showNotification") })
	a.setBGPluginReady(tt, nil)
	if err := sink.Show(mkToast("1.3", "TOP-SECRET-BG-TEXT")); err != nil {
		t.Fatalf("Show with active showNotification plugin: %v", err)
	}
	if len(fake.all()) != 1 {
		t.Fatalf("notes = %d, want 1 (must suppress when showNotification plugin is active)", len(fake.all()))
	}
	v, err := rt.Eval("check.js", `String(globalThis.__seen.length)`)
	if err != nil {
		t.Fatalf("check __seen: %v", err)
	}
	if got := v.String(); got != "0" {
		t.Fatalf("foreground plugin runtime saw %s background toast(s); must never leak across workspaces", got)
	}

	// 4. Clearing plugin state (unpatched / no filters) allows delivery again.
	sl, err := slick.New(slick.Options{Dir: t.TempDir(), Taut: tt})
	if err != nil {
		t.Fatalf("slick.New: %v", err)
	}
	t.Cleanup(func() { _ = sl.Close() })
	a.setBGPluginReady(nil, sl)
	if err := sink.Show(mkToast("1.4", "allowed again")); err != nil {
		t.Fatalf("Show with idle Slick: %v", err)
	}
	if len(fake.all()) != 2 {
		t.Fatalf("notes = %d, want 2 once no notification plugins are active", len(fake.all()))
	}
}

// TestParkedForegroundToastClickRoutesBackToOwningWorkspace verifies that
// clicking an older foreground-issued toast after its workspace was parked in
// the background routes back to that workspace and navigates to the message,
// while replies, buttons, and unparked-account toasts remain safely dropped.
func TestParkedForegroundToastClickRoutesBackToOwningWorkspace(t *testing.T) {
	fsA, cacheA, a := fakeWorkspaceApp(t)
	fsB, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fsB.Close() })
	cacheB := t.TempDir()

	credsA := fsA.Creds()
	credsA.Team, credsA.UserID, credsA.EnterpriseID = "T0PARK1", "U0PARK1", ""
	credsB := fsB.Creds()
	credsB.Team, credsB.UserID, credsB.EnterpriseID = "T0PARK2", "U0PARK2", ""
	keyA, keyB := workspaces.Key(credsA), workspaces.Key(credsB)

	coreA := core.New(slack.New(credsA), store.New(cacheA))
	t.Cleanup(func() { _ = coreA.Close() })
	coreB := core.New(slack.New(credsB), store.New(cacheB))
	t.Cleanup(func() { _ = coreB.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := coreA.Boot(ctx); err != nil {
		t.Fatalf("boot A: %v", err)
	}
	if err := coreB.Boot(ctx); err != nil {
		t.Fatalf("boot B: %v", err)
	}

	curKey := keyA
	parked := map[string]bool{}
	a.SetCurrentWorkspaceID(func() string { return curKey })
	a.SetBackgroundAccountCheck(func(k string) bool { return parked[k] })
	a.SetSwitchAccount(func(slack.Creds) {
		t.Error("SwitchAccount must not run when promoting parked A")
	})
	a.SetSwitchHandoff(func(target string, live *core.App) (SwitchOutcome, error) {
		if target == keyA && parked[keyA] {
			delete(parked, keyA)
			parked[keyB] = true
			return SwitchOutcome{Taken: true, Attach: func() {
				curKey = keyA
				a.Attach(coreA, cacheA)
				if a.data != nil {
					a.data.start(a)
				}
			}}, nil
		}
		return SwitchOutcome{}, nil
	})
	a.SetWorkspaceHandlers(
		func() []Workspace { return []Workspace{{ID: keyA, Name: "A"}, {ID: keyB, Name: "B"}} },
		func() {},
		func(id string) {
			if id == keyA {
				a.SwitchWorkspace(credsA)
			}
		},
	)

	// Workspace A is open and issues a foreground toast.
	a.Attach(coreA, cacheA)
	chA := fsA.ChannelIDs()[0]
	const tsA = "1762900888.000100"
	noteA := a.messageNote(chA, tsA, "")
	btnRan := 0
	noteA.Buttons = []noteButton{{Content: "Mark read", Do: func() { btnRan++ }}}

	// Switch to B and mark A as parked alive in the pool.
	curKey = keyB
	parked[keyA] = true
	a.Attach(coreB, cacheB)
	a.data.booted = time.Now()

	// Replies and action buttons on parked A's older toast must stay dropped.
	a.toastActivated(noteA, toastActivation{Type: "reply", Channel: chA, MessageID: tsA, NotificationID: noteA.ID, Reply: "nope"})
	a.toastActivated(noteA, toastActivation{Type: "action", Index: 0})
	a.drain()
	if btnRan != 0 || a.Core() != coreB {
		t.Fatalf("reply/action on parked toast ran unexpectedly: btnRan=%d openCore=%v", btnRan, a.Core() == coreB)
	}

	// Clicking the body of parked A's older toast routes back to A and opens the message.
	a.toastActivated(noteA, toastActivation{Type: "notification", Channel: chA, MessageID: tsA, NotificationID: noteA.ID})
	wsWait(t, a, "switch back to parked A and navigate", func() bool {
		return a.Core() == coreA && a.router.Current() == Route("c/"+chA+"/m/"+tsA)
	})
}

// testBackgroundPrivacyDoesNotFailOpenDuringSwitch exercises a real workspace
// switch/handoff sequence while a Taut showNotification privacy plugin (such as
// StreamerMode) is active on the outgoing workspace, and verifies that no
// background toast leaks during detachTaut, between detach and Attach, or while
// the incoming workspace's plugins are still starting.
func testBackgroundPrivacyDoesNotFailOpenDuringSwitch(t *testing.T) {
	fsA, cacheA, a := fakeWorkspaceApp(t)
	fsB, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fsB.Close() })
	cacheB := t.TempDir()

	fake := &bgosNoteFake{}
	a.notify = fake
	sink, err := a.NewBGOSSink(NewBGRoutes(nil), func(string) bool { return false })
	if err != nil {
		t.Fatalf("NewBGOSSink: %v", err)
	}

	credsA := fsA.Creds()
	credsA.Team, credsA.UserID, credsA.EnterpriseID = "T0SWAAA1", "U0SWAAA1", ""
	credsB := fsB.Creds()
	credsB.Team, credsB.UserID, credsB.EnterpriseID = "T0SWBBB2", "U0SWBBB2", ""
	keyA, keyB := workspaces.Key(credsA), workspaces.Key(credsB)

	coreA := core.New(slack.New(credsA), store.New(cacheA))
	t.Cleanup(func() { _ = coreA.Close() })
	coreB := core.New(slack.New(credsB), store.New(cacheB))
	t.Cleanup(func() { _ = coreB.Close() })

	// Start workspace A with an active Taut showNotification privacy patch.
	a.Attach(coreA, cacheA)
	a.data.app = a
	a.data.booted = time.Now()
	ttA, err := taut.New(taut.Options{App: coreA, Dir: t.TempDir(), CredsPath: t.TempDir() + "/creds.json"})
	if err != nil {
		t.Fatalf("taut.New A: %v", err)
	}
	t.Cleanup(func() { _ = ttA.Close() })
	rtA, err := ttA.JS()
	if err != nil {
		t.Fatalf("ttA.JS: %v", err)
	}
	if _, err := rtA.Eval("streamer.js", `globalThis.TautAPI.redux.patchThunk('showNotification', (orig) => (arg) => orig(arg));`); err != nil {
		t.Fatalf("patch showNotification A: %v", err)
	}
	wsWait(t, a, "A showNotification patched", func() bool { return ttA.ThunkPatched("showNotification") })
	a.data.installTaut(a, ttA, nil)

	const bgAcct = "T0SWBG3/U0SWBG3"
	mkBGToast := func(ts, body string) BGToast {
		return BGToast{
			Account:    bgAcct,
			ID:         buildNotificationID("T0SWBG3", noteTypeMessage, messageNotificationPayload("C1", ts, "")...),
			Title:      "New message in #private",
			Body:       body,
			Team:       "T0SWBG3",
			Workspace:  "Private BG",
			Activation: BGActivation{Account: bgAcct, Team: "T0SWBG3", Channel: "C1", TS: ts},
		}
	}

	// Sanity: before switch, active privacy plugin suppresses background toast.
	if err := sink.Show(mkBGToast("1.0", "SECRET-BEFORE-SWITCH")); err != nil {
		t.Fatalf("Show before switch: %v", err)
	}
	if got := len(fake.all()); got != 0 {
		t.Fatalf("before switch: %d notes leaked, want 0", got)
	}

	// Real switchAccount -> handOff -> releaseForeground -> detachTaut -> Attach(B).
	// Probe background toast delivery right inside out.Attach BEFORE Attach(B) runs
	// (the exact window after detachTaut and before the new session's plugins settle).
	leakedDuringHandoff := -1
	leakedRightAfterAttach := -1
	a.SetSwitchAccount(func(slack.Creds) {
		t.Error("SwitchAccount should not run on a taken handoff")
	})
	a.SetSwitchHandoff(func(target string, live *core.App) (SwitchOutcome, error) {
		if target != keyB || live != coreA {
			t.Fatalf("handoff got (%q, %p), want (%q, %p)", target, live, keyB, coreA)
		}
		return SwitchOutcome{Taken: true, Attach: func() {
			// Window 1: detachTaut has already run inside releaseForeground,
			// and coreB has not attached or started plugins yet.
			if err := sink.Show(mkBGToast("2.0", "SECRET-BETWEEN-DETACH-AND-ATTACH")); err != nil {
				t.Errorf("Show between detach and attach: %v", err)
			}
			leakedDuringHandoff = len(fake.all())

			a.Attach(coreB, cacheB)
			// Window 2: coreB attached, before its plugin runtime has settled.
			if err := sink.Show(mkBGToast("3.0", "SECRET-BEFORE-NEW-PLUGINS-SETTLE")); err != nil {
				t.Errorf("Show before B plugins settle: %v", err)
			}
			leakedRightAfterAttach = len(fake.all())
		}}, nil
	})
	a.SetCurrentWorkspaceID(func() string { return keyA })

	a.switchAccount(credsB)

	if leakedDuringHandoff != 0 {
		t.Fatalf("fail-open privacy leak between detachTaut and Attach: %d toast(s) escaped", leakedDuringHandoff)
	}
	if leakedRightAfterAttach != 0 {
		t.Fatalf("fail-open privacy leak after Attach before new plugins settled: %d toast(s) escaped", leakedRightAfterAttach)
	}

	// Once workspace B starts with an isolated clean plugin home (no privacy
	// plugins enabled), plugins settle and background toasts resume cleanly.
	t.Setenv("CLACK_HOME", t.TempDir())
	a.data.start(a)
	wsWait(t, a, "workspace B plugins settled", func() bool {
		blocked, _ := a.bgNotificationFiltersBlocked()
		return !blocked
	})
	if err := sink.Show(mkBGToast("4.0", "ALLOWED-AFTER-CLEAN-SETTLE")); err != nil {
		t.Fatalf("Show after B plugins settled cleanly: %v", err)
	}
	if got := len(fake.all()); got != 1 {
		t.Fatalf("after clean settle: notes = %d, want 1", got)
	}
}

// lookupBehindDelay is how long each pass's lookup takes to answer: past
// the harness's max budget (latMaxBudget), so a message that waits for it
// can't pass.
const lookupBehindDelay = 900 * time.Millisecond

// TestMessageBehindLookupLatency: a message that comes right behind a
// socket event whose lookup is slow draws in Slack's next frame, not once
// the lookup answers (Karim: "messages show late"). The lookups ran on
// core's event pump: users.prefs after a pref_change or a
// search_frecency (Clack's own frecency saves bring one about once a
// minute), the sections reread, conversations.info after a self-join, a
// channel_joined, a group DM's conversion or a message in a conversation
// core didn't know, dnd.info after the viewer's dnd_updated, a saved
// message's messages.list and an assistant status's bot's users/info;
// every message behind one waited for its round trip. Each pass makes one
// lookup slow (lookupBehindDelay) and times the open channel's messages
// right behind its event, with TestMessageLatency's budgets.
func TestMessageBehindLookupLatency(t *testing.T) {
	if os.Getenv("CLACK_LATENCY_TESTS") == "" {
		t.Skip("CLACK_LATENCY_TESTS not set: flake-check's pump-lookups job runs this")
	}
	e := newLatEnv(t, latEnvOpts{rtt: latRTT})
	ids := e.fs.ChannelIDs()
	p := newLatProbe(t, e, ids[0])
	self := fakeslack.SelfID
	now := func() string {
		n := time.Now()
		return fmt.Sprintf("%d.%06d", n.Unix(), n.Nanosecond()/1000)
	}
	passes := []struct {
		name   string
		method string // the slow lookup, as fakeslack's faults name it
		ev     func(i int) map[string]any
	}{
		{"a pref_change", "users.prefs.get", func(i int) map[string]any {
			return map[string]any{"type": "pref_change", "name": "display_real_names", "value": i%2 == 1}
		}},
		{"a search_frecency", "users.prefs.get", func(int) map[string]any {
			return map[string]any{"type": "search_frecency", "value": "updated"}
		}},
		{"a sections change", "users.channelSections.list", func(int) map[string]any {
			return map[string]any{"type": "channel_sections_upserted", "channel_section_id": "S0FAKESECT"}
		}},
		{"the viewer's join", "conversations.info", func(int) map[string]any {
			return map[string]any{"type": "member_joined_channel", "channel": ids[1], "user": self}
		}},
		{"a channel_joined", "conversations.info", func(int) map[string]any {
			return map[string]any{"type": "channel_joined", "channel": map[string]any{"id": ids[2], "name": "joined-again"}}
		}},
		{"a group DM's conversion", "conversations.info", func(i int) map[string]any {
			return map[string]any{"type": "mpim_close", "channel": fmt.Sprintf("G0FAKEGONE%d", i), "converted_to": ids[3]}
		}},
		{"a message of a conversation core doesn't know", "conversations.info", func(i int) map[string]any {
			return map[string]any{"type": "message", "channel": fmt.Sprintf("C0NEWCHAN%03d", i), "user": self, "ts": now(), "text": "somewhere new"}
		}},
		{"the viewer's dnd_updated", "dnd.info", func(i int) map[string]any {
			return map[string]any{"type": "dnd_updated", "user": self, "dnd_status": map[string]any{"dnd_enabled": false, "next_dnd_start_ts": 1762600000 + i, "next_dnd_end_ts": 1762603600 + i}}
		}},
		{"a saved message", "messages.list", func(i int) map[string]any {
			return map[string]any{"type": "saved_added", "saved": map[string]any{"item_id": ids[0], "item_type": "message",
				"ts": fmt.Sprintf("1762700%03d.000100", i), "state": "in_progress", "date_created": 1762700000 + i}}
		}},
		{"an assistant status's new bot", "edge/users/info", func(i int) map[string]any {
			return map[string]any{"type": "ai_assistant_status", "channel_id": ids[0], "thread_ts": "1762700000.000100",
				"bot_user_id": latMember(9000 + i), "status": "is thinking…"}
		}},
	}
	res := map[string]map[string]latDist{}
	for _, ps := range passes {
		asked := e.fs.CallCount(ps.method)
		e.fs.SetFault(ps.method, fakeslack.Fault{Delay: lookupBehindDelay})
		ws := p.behind(3, func(i int) { e.fs.Push(ps.ev(i)) })
		e.fs.SetFault(ps.method, fakeslack.Fault{})
		name := "behind " + ps.name
		res[name] = latReport(t, latPass{name: name}, ws, true)
		if e.fs.CallCount(ps.method) == asked {
			t.Errorf("%s: no %s call: the pass measured no lookup", name, ps.method)
		}
		e.settle(lookupBehindDelay) // the last lookup's answer, before the next pass
	}
	latWrite(t, "TestMessageBehindLookupLatency", res)
}

// behind draws frames as the window does while, n times 700 ms apart, the
// socket brings push's event and right behind it someone's message in the
// open channel; it returns the messages' waits.
func (p *latProbe) behind(n int, push func(i int)) []*latWait {
	e := p.e
	p.mu.Lock()
	p.waits = nil
	p.mu.Unlock()
	senders := p.known(2)
	stop := make(chan struct{})
	var bg sync.WaitGroup
	bg.Add(1)
	go func() {
		defer bg.Done()
		for i := 0; i < n; i++ {
			select {
			case <-stop:
				return
			case <-time.After(700 * time.Millisecond):
			}
			push(i)
			p.post(senders[i%len(senders)], fmt.Sprintf("right behind %d %d", i, time.Now().UnixNano()%1e6))
		}
	}()
	done := func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		k := 0
		for _, w := range p.waits {
			if !w.done {
				return false
			}
			k++
		}
		return k >= n
	}
	askedAt, asked := e.r.WakeupTime()
	last := time.Now()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline) && !done(); {
		var due <-chan time.Time
		if asked {
			due = time.After(max(time.Until(askedAt), 0))
		}
		select {
		case <-p.wake:
		case <-due:
		case <-time.After(10 * time.Millisecond):
			continue
		}
		if w := time.Until(last.Add(idleprobe.Vsync)); w > 0 { // the next vsync
			time.Sleep(w)
		}
		last = time.Now()
		e.quietFrame(asked, askedAt)
		p.check()
		askedAt, asked = e.r.WakeupTime()
	}
	close(stop)
	bg.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*latWait(nil), p.waits...)
}
