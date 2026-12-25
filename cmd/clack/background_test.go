package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/desktop"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui"
	"github.com/some-du6e/clack/internal/workspaces"
)

func TestBackground(t *testing.T) {
	t.Run("StartAfterBootGate", testStartAfterBootGate)
	t.Run("CloseBackgroundIsBoundedAndCleans", testCloseBackgroundIsBoundedAndCleans)
	t.Run("HandoffPassesThroughUnpooledTarget", testHandoffPassesThroughUnpooledTarget)
	t.Run("HandoffPromotesPooledAndParksTheWindow", testHandoffPromotesPooledAndParksTheWindow)
	t.Run("HandoffRefusesWindowThatIsNotTheLiveCore", testHandoffRefusesWindowThatIsNotTheLiveCore)
	t.Run("HandoffPromoteFailureKeepsTheWindow", testHandoffPromoteFailureKeepsTheWindow)
	t.Run("SharedIdentityIsRefusedAgainstPooledAccount", testSharedIdentityIsRefusedAgainstPooledAccount)
	t.Run("BackgroundParksPerAccountWithRotationsAndNoRealtime", testBackgroundParksPerAccountWithRotationsAndNoRealtime)
	t.Run("BackgroundRotationsPersistPerAccount", testBackgroundRotationsPersistPerAccount)
	t.Run("StartSavedRefusesSharedIdentityBeforeBuild", testStartSavedRefusesSharedIdentityBeforeBuild)
	t.Run("BGNotifyRoutableChecksAppNotifier", testBGNotifyRoutableChecksAppNotifier)
	t.Run("BGMonitorsDefaultGateFollowsDeviceGate", testBGMonitorsDefaultGateFollowsDeviceGate)
	t.Run("BGMonitorsOnePerAccountAndStopAll", testBGMonitorsOnePerAccountAndStopAll)
	t.Run("BGMonitorsRefuseSessionWithoutCore", testBGMonitorsRefuseSessionWithoutCore)
	t.Run("BGMonitorSignedOutReachesManagerForItsAccountOnly", testBGMonitorSignedOutReachesManagerForItsAccountOnly)
	t.Run("BGMonitorReRegistrationAfterSignedOutAndEndedWithGenerationGuard", testBGMonitorReRegistrationAfterSignedOutAndEndedWithGenerationGuard)
	t.Run("ForegroundCookieRotationUpdatesClaims", testForegroundCookieRotationUpdatesClaims)
	t.Run("MoveMonitorsGivesWindowMonitorToItsAccount", testMoveMonitorsGivesWindowMonitorToItsAccount)
	t.Run("RealtimeAllowedRespectsClaimsAndNoRealtime", testRealtimeAllowedRespectsClaimsAndNoRealtime)
	t.Run("EndToEndBackgroundWorkspaceNotificationsBadgesAndClickSwitch", testEndToEndBackgroundWorkspaceNotificationsBadgesAndClickSwitch)
	t.Run("BackgroundStartOrderParkFirst", testBackgroundStartOrderParkFirst)
	t.Run("BackgroundNoRealtimeStillBootsWithoutSocket", testBackgroundNoRealtimeStillBootsWithoutSocket)
	t.Run("BackgroundDistinctOrgsEachGetOneSocket", testBackgroundDistinctOrgsEachGetOneSocket)
	t.Run("BackgroundGridOrgUserDuplicateRefusedBeforeAnyCall", testBackgroundGridOrgUserDuplicateRefusedBeforeAnyCall)
	t.Run("BackgroundSharedCookieRefusedBeforeAnyCall", testBackgroundSharedCookieRefusedBeforeAnyCall)
	t.Run("NormalizeCookieDedupesSpellings", testNormalizeCookieDedupesSpellings)
	t.Run("BackgroundLiveDroppedClaimsFreeIdentity", testBackgroundLiveDroppedClaimsFreeIdentity)
	t.Run("BackgroundSkipsLivePooledAndBlockedWithoutBuilding", testBackgroundSkipsLivePooledAndBlockedWithoutBuilding)
	t.Run("BackgroundUnreadableSignOutRecordBlocksEverything", testBackgroundUnreadableSignOutRecordBlocksEverything)
	t.Run("BackgroundParkFailureIsolatedAndDropsNothing", testBackgroundParkFailureIsolatedAndDropsNothing)
	t.Run("BackgroundStartSavedIsOneShot", testBackgroundStartSavedIsOneShot)
	t.Run("BackgroundBootFailureDropsPooledClientAndReleasesClaims", testBackgroundBootFailureDropsPooledClientAndReleasesClaims)
	t.Run("BackgroundOkBootIsNotDropped", testBackgroundOkBootIsNotDropped)
	t.Run("BackgroundDropErrorReported", testBackgroundDropErrorReported)
	t.Run("BackgroundCloseCancelsBootsThenTearsDown", testBackgroundCloseCancelsBootsThenTearsDown)
	t.Run("BackgroundCloseReturnsTeardownError", testBackgroundCloseReturnsTeardownError)
	t.Run("BackgroundNewRejectsMissingDeps", testBackgroundNewRejectsMissingDeps)
	t.Run("BackgroundStatusSortedAndCoversEveryAccount", testBackgroundStatusSortedAndCoversEveryAccount)
	t.Run("SocketClaimsRefusePartialClaims", testSocketClaimsRefusePartialClaims)
	t.Run("BackgroundConcurrentStartAndCloseRace", testBackgroundConcurrentStartAndCloseRace)
	t.Run("RealPoolDropKeepsSavedAccount", testRealPoolDropKeepsSavedAccount)
	t.Run("RealPoolDropFlushesRotationFirst", testRealPoolDropFlushesRotationFirst)
	t.Run("RealOrchestratorRefusesGridDuplicateBeforeBuild", testRealOrchestratorRefusesGridDuplicateBeforeBuild)
	t.Run("RealOrchestratorFailedBootKeepsSavedAccount", testRealOrchestratorFailedBootKeepsSavedAccount)
	t.Run("BackgroundTransientBootFailureRetriesAndRecovers", testBackgroundTransientBootFailureRetriesAndRecovers)
	t.Run("BackgroundBootRetryStopsAtLimit", testBackgroundBootRetryStopsAtLimit)
	t.Run("BackgroundAuthFailureDoesNotRetry", testBackgroundAuthFailureDoesNotRetry)
	t.Run("SocketClaimsReplaceUpdatesRotatedCookie", testSocketClaimsReplaceUpdatesRotatedCookie)
	t.Run("BackgroundFormerActiveAccountStartsAfterSwitch", testBackgroundFormerActiveAccountStartsAfterSwitch)
	t.Run("BackgroundRefusedAccountStartsAfterHolderDrops", testBackgroundRefusedAccountStartsAfterHolderDrops)
	t.Run("BackgroundExhaustedRetriesCanRestartOnNextStartSaved", testBackgroundExhaustedRetriesCanRestartOnNextStartSaved)
}

// Integration tests for main.go's background wiring: the switch hook, the
// startup gate, the bounded shutdown, and the orchestrator over the real pool.
// Real hubs, pools and cores (no network, nothing booted against Slack).
// integBuild is main's build: a desktop client with the hub's persister and a
// real core and cache store. Nothing is sent.
func integBuild(t *testing.T, h *accountHub) func(slack.Creds) session {
	return func(c slack.Creds) session {
		cl := slack.New(c)
		if c.Desktop() {
			cl.PersistSession(h.persist(cl))
		}
		dir := t.TempDir()
		st := store.New(dir)
		svc := core.New(cl, st)
		t.Cleanup(func() { svc.Release() })
		return session{c: cl, svc: svc, st: st, creds: c, dir: dir}
	}
}

// credsTeam is the team creds.json names.
func credsTeam(t *testing.T, path string) string {
	t.Helper()
	c, err := slack.ReadCreds(path)
	if err != nil {
		t.Fatalf("creds.json: %v", err)
	}
	return c.Team
}

// integWindow is a bgWire whose attach records what it was asked to show.
type integWindow struct {
	mu    sync.Mutex
	shown []string
}

func (w *integWindow) attach(s session) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.shown = append(w.shown, workspaces.Key(s.c.SessionCreds()))
}

func (w *integWindow) log() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.shown...)
}

func testStartAfterBootGate(t *testing.T) {
	ok := func() error { return nil }
	live := func() bool { return false }
	t.Run("starts once the boot succeeded", func(t *testing.T) {
		ready, stop := make(chan struct{}), make(chan struct{})
		ran := make(chan bool, 1)
		go func() { ran <- startAfterBoot(ready, stop, ok, live, func() {}) }()
		select {
		case <-ran:
			t.Fatal("started before the window's boot")
		case <-time.After(30 * time.Millisecond):
		}
		close(ready)
		if !<-ran {
			t.Fatal("did not start after a successful boot")
		}
	})
	t.Run("a failed boot never starts the background", func(t *testing.T) {
		ready := make(chan struct{})
		close(ready)
		bad := func() error { return errors.New("boot failed") }
		if startAfterBoot(ready, make(chan struct{}), bad, live, func() { t.Error("started after a failed boot") }) {
			t.Fatal("reported a start after a failed boot")
		}
	})
	t.Run("a released core never starts the background", func(t *testing.T) {
		ready := make(chan struct{})
		close(ready)
		released := func() bool { return true }
		if startAfterBoot(ready, make(chan struct{}), ok, released, func() { t.Error("started on a released core") }) {
			t.Fatal("reported a start on a released core")
		}
	})
	t.Run("shutdown before the boot abandons the wait", func(t *testing.T) {
		stop := make(chan struct{})
		close(stop)
		if startAfterBoot(make(chan struct{}), stop, ok, live, func() { t.Error("started during shutdown") }) {
			t.Fatal("started during shutdown")
		}
	})
}

// blockingCloser stands for a background Close that never finishes.
type blockingCloser struct {
	release chan struct{}
	err     error
}

func (b blockingCloser) Close() error {
	<-b.release
	return b.err
}

func testCloseBackgroundIsBoundedAndCleans(t *testing.T) {
	t.Run("a stuck close is reported at the bound", func(t *testing.T) {
		b := blockingCloser{release: make(chan struct{})}
		t.Cleanup(func() { close(b.release) })
		stopped := false
		start := time.Now()
		err := closeBackground(b, func() { stopped = true }, 50*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "didn't stop") {
			t.Fatalf("err %v, want the bound reported", err)
		}
		if !stopped {
			t.Error("the pending start wasn't abandoned")
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("close took %v, the bound is 50ms", d)
		}
	})
	t.Run("a finished close reports its own error", func(t *testing.T) {
		want := errors.New("saving a cookie failed")
		err := closeBackground(blockingCloserDone{err: want}, func() {}, time.Second)
		if !errors.Is(err, want) {
			t.Fatalf("err %v, want the close's error", err)
		}
	})
	t.Run("a clean close returns nil", func(t *testing.T) {
		if err := closeBackground(blockingCloserDone{}, func() {}, time.Second); err != nil {
			t.Fatalf("err %v", err)
		}
	})
}

type blockingCloserDone struct{ err error }

func (b blockingCloserDone) Close() error { return b.err }

// integSetup is a hub with its saved set and a real pool. c1 is the window's
// live account, signed in through the hub.
func integSetup(t *testing.T) (*lifecycle, *accountPool, session) {
	t.Helper()
	l, p := poolSetup(t)
	live, _, err := l.hub.signIn(integBuild(t, l.hub), poolDeskCreds(1), true)
	if err != nil {
		t.Fatalf("sign in: %v", err)
	}
	t.Cleanup(func() { live.c.PersistSession(nil) })
	return l, p, live
}

func testHandoffPassesThroughUnpooledTarget(t *testing.T) {
	l, p, _ := integSetup(t)
	w := &bgWire{hub: l.hub, pool: p}
	out, err := w.handoff(workspaces.Key(poolDeskCreds(2)), nil)
	if err != nil || out.Taken {
		t.Fatalf("unpooled target: taken %v, err %v; want the plain switch", out.Taken, err)
	}
}

func testHandoffPromotesPooledAndParksTheWindow(t *testing.T) {
	l, p, live := integSetup(t)
	c2 := poolDeskCreds(2)
	key1, key2 := workspaces.Key(poolDeskCreds(1)), workspaces.Key(c2)
	if err := p.Park(integBuild(t, l.hub)(c2), true); err != nil {
		t.Fatalf("park: %v", err)
	}
	win := &integWindow{}
	w := &bgWire{hub: l.hub, pool: p, attach: win.attach}
	w.fg.set(live, key1)

	out, err := w.handoff(key2, live.svc)
	if err != nil || !out.Taken || out.Attach == nil {
		t.Fatalf("handoff: taken %v, attach %v, err %v", out.Taken, out.Attach != nil, err)
	}
	if got := l.hub.liveKey(); got != key2 {
		t.Fatalf("live account %s, want the promoted %s", got, key2)
	}
	if !p.Has(key1) {
		t.Fatal("the window's account wasn't parked in the pool")
	}
	if live.svc.Released() {
		t.Fatal("the parked window core was released")
	}
	if got := credsTeam(t, l.creds); got != c2.Team {
		t.Fatalf("creds.json names %s, want the promoted team %s", got, c2.Team)
	}
	out.Attach()
	if got := win.log(); len(got) != 1 || got[0] != key2 {
		t.Fatalf("window attached %v, want [%s]", got, key2)
	}
}

func testHandoffRefusesWindowThatIsNotTheLiveCore(t *testing.T) {
	l, p, live := integSetup(t)
	c2 := poolDeskCreds(2)
	key1 := workspaces.Key(poolDeskCreds(1))
	if err := p.Park(integBuild(t, l.hub)(c2), true); err != nil {
		t.Fatalf("park: %v", err)
	}
	w := &bgWire{hub: l.hub, pool: p}
	w.fg.set(live, key1)
	out, err := w.handoff(workspaces.Key(c2), &core.App{}) // some other core
	if err == nil || out.Taken {
		t.Fatalf("a foreign core was accepted: taken %v, err %v", out.Taken, err)
	}
	if !p.Has(workspaces.Key(c2)) || l.hub.liveKey() != key1 {
		t.Fatal("a refused handoff changed the pool or the live account")
	}
}

func testHandoffPromoteFailureKeepsTheWindow(t *testing.T) {
	l, p, live := integSetup(t)
	c2 := poolDeskCreds(2)
	key1, key2 := workspaces.Key(poolDeskCreds(1)), workspaces.Key(c2)
	if err := p.Park(integBuild(t, l.hub)(c2), true); err != nil {
		t.Fatalf("park: %v", err)
	}
	refusing := &poolRefuseStore{Store: l.ws}
	refusing.setRefuse(key2)
	l.hub.ws = refusing
	w := &bgWire{hub: l.hub, pool: p}
	w.fg.set(live, key1)

	out, err := w.handoff(key2, live.svc)
	if err == nil || out.Taken {
		t.Fatalf("a refused promotion was taken: taken %v, err %v", out.Taken, err)
	}
	if l.hub.liveKey() != key1 || !p.Has(key2) || p.Has(key1) {
		t.Fatal("the failed promotion moved an account")
	}
	if live.svc.Released() {
		t.Fatal("the window's core was released by a failed promotion")
	}
	if got := credsTeam(t, l.creds); got != poolDeskCreds(1).Team {
		t.Fatalf("creds.json names %s after a failed promotion", got)
	}
}

// Grid org+user and d cookie identities: a pooled account holds them, and a
// plain switch or sign-in to another key that shares one is refused.
func testSharedIdentityIsRefusedAgainstPooledAccount(t *testing.T) {
	l, p, _ := integSetup(t)
	bg, err := newBackgroundSessions(bgTestDeps(newBGFake(), nil, false))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bg.Close() })
	w := &bgWire{hub: l.hub, pool: p, bg: bg}

	c3 := poolDeskCreds(3)
	c3.EnterpriseID = "E0000001"
	c3.UserID = "U0000003"
	if err := p.Park(integBuild(t, l.hub)(c3), true); err != nil {
		t.Fatalf("park: %v", err)
	}
	if _, ok := bg.claims.claim(workspaces.Key(c3), c3); !ok {
		t.Fatal("claiming the pooled account's identities failed")
	}

	grid := poolDeskCreds(4) // another team in the same Grid org, same user
	grid.EnterpriseID, grid.UserID = c3.EnterpriseID, c3.UserID
	if id, bad := w.pooledConflict(grid); !bad || id.Kind != "org+user" {
		t.Fatalf("grid conflict = %+v, %v; want org+user", id, bad)
	}
	cookie := poolDeskCreds(5) // another workspace, the same d cookie
	cookie.Cookie = c3.Cookie
	if id, bad := w.pooledConflict(cookie); !bad || id.Kind != "cookie" {
		t.Fatalf("cookie conflict = %+v, %v; want cookie", id, bad)
	}
	if _, bad := w.pooledConflict(c3); bad {
		t.Fatal("the pooled account conflicts with itself")
	}

	if err := l.ws.Upsert(grid, "grid"); err != nil {
		t.Fatal(err)
	}
	if out, err := w.handoff(workspaces.Key(grid), nil); err == nil || out.Taken {
		t.Fatalf("a Grid conflict switched: taken %v, err %v", out.Taken, err)
	}
}

// The orchestrator over the real pool and the real hub: parks happen before a
// boot, no realtime when it's disabled, one client per account, and each
// account's rotated cookies persist to its own saved entry.
func testBackgroundParksPerAccountWithRotationsAndNoRealtime(t *testing.T) {
	l, p, _ := integSetup(t)
	c2, c3 := poolDeskCreds(2), poolDeskCreds(3)
	for _, c := range []slack.Creds{c2, c3} {
		if err := l.ws.Upsert(c, workspaceName(c)); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	parkedAtBoot := map[string]bool{}
	var realtime []bool
	builds := map[string]int{}
	deps := bgDeps{
		Pool:    p,
		Saved:   l.hub.accounts,
		Blocked: l.hub.blocks,
		Build: func(c slack.Creds) session {
			mu.Lock()
			builds[workspaces.Key(c)]++
			mu.Unlock()
			return poolBuild(l.hub)(c)
		},
		Prepare:  func(s session) {},
		Activate: func(s session) {},
		SetRealtime: func(s session, on bool) {
			mu.Lock()
			realtime = append(realtime, on)
			mu.Unlock()
		},
		Boot: func(ctx context.Context, s session) error {
			mu.Lock()
			parkedAtBoot[workspaces.Key(s.creds)] = p.Has(workspaces.Key(s.creds))
			mu.Unlock()
			return nil
		},
		NoRealtime: true,
	}
	bg, err := newBackgroundSessions(deps)
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := bg.NoteLive(poolDeskCreds(1)); !ok {
		t.Fatalf("the live account conflicts: %s", id.reason())
	}
	bg.StartSaved()
	bg.StartSaved() // one-shot: nothing new
	if err := bg.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	key2, key3 := workspaces.Key(c2), workspaces.Key(c3)
	for _, k := range []string{key2, key3} {
		if builds[k] != 1 {
			t.Errorf("%s built %d times, want 1", k, builds[k])
		}
		if !parkedAtBoot[k] {
			t.Errorf("%s booted before it was parked", k)
		}
	}
	if builds[workspaces.Key(poolDeskCreds(1))] != 0 {
		t.Error("the live account was started in the background")
	}
	if len(realtime) != 2 || realtime[0] || realtime[1] {
		t.Errorf("realtime %v with -no-realtime, want two offs", realtime)
	}
}

func testBackgroundRotationsPersistPerAccount(t *testing.T) {
	l, p, _ := integSetup(t)
	c2 := poolDeskCreds(2)
	if err := p.Park(integBuild(t, l.hub)(c2), true); err != nil {
		t.Fatal(err)
	}
	key2 := workspaces.Key(c2)
	p.h.mu.Lock()
	s := p.entries[key2].s
	p.h.mu.Unlock()
	poolRotate(s, "xoxd-rotated")
	if got, ok := poolStored(l, key2); !ok || got != "xoxd-rotated" {
		t.Fatalf("saved cookie %q, want the rotation", got)
	}
	if got := poolCredsCookie(t, l); got != poolDeskCreds(1).Cookie {
		t.Fatalf("creds.json cookie changed by a background rotation: %s", got)
	}
}

// A saved account whose d cookie another saved account already holds is refused
// before anything is built, and so is one with a shared Grid org+user.
func testStartSavedRefusesSharedIdentityBeforeBuild(t *testing.T) {
	c6, c7 := poolDeskCreds(6), poolDeskCreds(7)
	c7.Cookie = c6.Cookie
	c8, c9 := poolDeskCreds(8), poolDeskCreds(9)
	c8.EnterpriseID, c8.UserID = "E0000002", "U0000008"
	c9.EnterpriseID, c9.UserID = c8.EnterpriseID, c8.UserID
	saved := []workspaces.Account{bgAcct("six", c6), bgAcct("seven", c7), bgAcct("eight", c8), bgAcct("nine", c9)}

	f := newBGFake()
	b, err := newBackgroundSessions(bgTestDeps(f, saved, false))
	if err != nil {
		t.Fatal(err)
	}
	b.StartSaved()
	_ = b.Close()

	st := map[string]string{}
	for _, s := range b.Status() {
		st[s.Key] = s.State
	}
	for _, pair := range [][2]workspaces.Account{{saved[0], saved[1]}, {saved[2], saved[3]}} {
		refused := 0
		for _, a := range pair {
			if st[a.ID] == BGSwitch {
				refused++
				if f.buildCount(a.ID) != 0 {
					t.Errorf("%s was built though it was refused", a.ID)
				}
			}
		}
		if refused != 1 {
			t.Errorf("pair %v: %d refused, want exactly one", fmt.Sprint(pair[0].ID, pair[1].ID), refused)
		}
	}
}

// ---- background notifications: monitors, the OS sink, the click route ----

// bgTestMon is a monitor that records its Stop. No network: startFn is faked.
type bgTestMon struct{ stops int }

func (m *bgTestMon) Stop() { m.stops++ }

// bgTestMons is a manager whose starts are recorded instead of running a monitor.
func bgTestMons(t *testing.T) (*bgMonitors, *[]ui.BGMonitorConfig, *[]*bgTestMon) {
	t.Helper()
	var cfgs []ui.BGMonitorConfig
	var mons []*bgTestMon
	m := newBGMonitors(nil, nil, func() bool { return true }, nil, nil, nil, nil)
	m.startFn = func(cfg ui.BGMonitorConfig) (bgMonitor, error) {
		cfgs = append(cfgs, cfg)
		mon := &bgTestMon{}
		mons = append(mons, mon)
		return mon, nil
	}
	return m, &cfgs, &mons
}

// bgTestSession is a session with a real (offline) core and no boot.
func bgTestSession(t *testing.T, c slack.Creds) session {
	t.Helper()
	cl := slack.New(c)
	svc := core.New(cl, store.New(t.TempDir()))
	t.Cleanup(func() { _ = svc.Close() })
	return session{c: cl, svc: svc, creds: c}
}

func testBGNotifyRoutableChecksAppNotifier(t *testing.T) {
	if ok, why := bgNotifyRoutable(nil); ok || why == "" {
		t.Fatalf("nil app should not be routable: ok=%v why=%q", ok, why)
	}
	a := ui.New(ui.Options{ConfigDir: t.TempDir(), NoRealtime: true}, imgcache.New(nil, "", nil))
	ok, why := bgNotifyRoutable(a)
	if runtime.GOOS == "darwin" && !desktop.UserNotificationsAvailable() {
		// Outside Clack.app on macOS (or unsupported OS), UNUserNotificationCenter
		// is unavailable and bgNotifyRoutable must fail closed with a clear reason.
		if ok {
			t.Fatal("bare macOS binary without Clack.app must fail closed")
		}
		if why == "" {
			t.Fatal("missing reason when OS notifications are unavailable")
		}
		if _, err := a.NewBGOSSink(ui.NewBGRoutes(nil), func(string) bool { return false }); err == nil {
			t.Fatal("NewBGOSSink should refuse when no OS notifier is available")
		}
	}
}

func testBGMonitorsDefaultGateFollowsDeviceGate(t *testing.T) {
	on := true
	var cfgs []ui.BGMonitorConfig
	m := newBGMonitors(nil, nil, func() bool { return on }, nil, nil, nil, nil)
	m.startFn = func(cfg ui.BGMonitorConfig) (bgMonitor, error) {
		cfgs = append(cfgs, cfg)
		return &bgTestMon{}, nil
	}
	a := bgTestSession(t, slack.Creds{Token: "xoxc-fake", Cookie: "xoxd-fake", Team: "T1", UserID: "U1"})
	if err := m.start("T1/U1", a); err != nil {
		t.Fatal(err)
	}
	if !cfgs[0].Gate() {
		t.Fatal("background monitor gate should allow delivery when device notifications are on")
	}
	on = false
	if cfgs[0].Gate() {
		t.Fatal("background monitor gate must stop delivery when device notifications turn off")
	}
}

func testBGMonitorsOnePerAccountAndStopAll(t *testing.T) {
	m, cfgs, mons := bgTestMons(t)
	a := bgTestSession(t, slack.Creds{Token: "xoxc-fake", Cookie: "xoxd-fake", Team: "T1", UserID: "U1"})
	b := bgTestSession(t, slack.Creds{Token: "xoxc-fake", Cookie: "xoxd-other", Team: "T2", UserID: "U2"})

	if err := m.start("T1/U1", a); err != nil {
		t.Fatal(err)
	}
	if err := m.start("T1/U1", a); err == nil {
		t.Fatal("a second monitor for the same account must be refused")
	}
	if err := m.start("T2/U2", b); err != nil {
		t.Fatal(err)
	}
	if len(*cfgs) != 2 {
		t.Fatalf("want 2 monitors started, got %d", len(*cfgs))
	}
	m.stop("T1/U1")
	if (*mons)[0].stops != 1 {
		t.Fatalf("stop should end T1's monitor once, got %d", (*mons)[0].stops)
	}
	if err := m.start("T1/U1", a); err != nil {
		t.Fatalf("after stop the account may be monitored again: %v", err)
	}
	m.stopAll()
	if (*mons)[1].stops != 1 || (*mons)[2].stops != 1 {
		t.Fatalf("stopAll should end every live monitor, got %d and %d", (*mons)[1].stops, (*mons)[2].stops)
	}
	if err := m.start("T2/U2", b); err == nil {
		t.Fatal("a stopped manager must refuse new monitors")
	}
}

func testBGMonitorsRefuseSessionWithoutCore(t *testing.T) {
	m, cfgs, _ := bgTestMons(t)
	if err := m.start("T1/U1", session{}); err == nil {
		t.Fatal("a session with no core must not be monitored")
	}
	if len(*cfgs) != 0 {
		t.Fatal("no monitor should be started without a core")
	}
}

func testBGMonitorSignedOutReachesManagerForItsAccountOnly(t *testing.T) {
	m, cfgs, _ := bgTestMons(t)
	var gone []string
	m.signedOut = func(key string) { gone = append(gone, key) }
	a := bgTestSession(t, slack.Creds{Token: "xoxc-fake", Cookie: "xoxd-fake", Team: "T1", UserID: "U1"})
	if err := m.start("T1/U1", a); err != nil {
		t.Fatal(err)
	}
	cfg := (*cfgs)[0]
	cfg.OnLifecycle(ui.BGLifecycle{Account: "T1/U1", State: ui.BGAccountActive, Gap: true})
	if len(gone) != 0 {
		t.Fatal("a gap notice is not a sign-out")
	}
	cfg.OnLifecycle(ui.BGLifecycle{Account: "T1/U1", State: ui.BGAccountSignedOut, Code: "invalid_auth"})
	if len(gone) != 1 || gone[0] != "T1/U1" {
		t.Fatalf("sign-out should name only its own account, got %v", gone)
	}
}

func testBGMonitorReRegistrationAfterSignedOutAndEndedWithGenerationGuard(t *testing.T) {
	m, cfgs, _ := bgTestMons(t)
	var gone, cleared []string
	m.signedOut = func(key string) { gone = append(gone, key) }
	m.clearUnread = func(key string) { cleared = append(cleared, key) }

	s1 := bgTestSession(t, slack.Creds{Token: "xoxc-1", Cookie: "xoxd-1", Team: "T1", UserID: "U1"})
	s2 := bgTestSession(t, slack.Creds{Token: "xoxc-2", Cookie: "xoxd-2", Team: "T1", UserID: "U1"})
	s3 := bgTestSession(t, slack.Creds{Token: "xoxc-3", Cookie: "xoxd-3", Team: "T1", UserID: "U1"})

	// Gen 1 signs out -> live entry removed so gen 2 can register.
	if err := m.start("T1/U1", s1); err != nil {
		t.Fatalf("start gen 1: %v", err)
	}
	cfg1 := (*cfgs)[0]
	cfg1.OnLifecycle(ui.BGLifecycle{Account: "T1/U1", State: ui.BGAccountSignedOut, Code: "invalid_auth"})
	if len(gone) != 1 || len(cleared) != 1 {
		t.Fatalf("gen 1 sign-out: gone=%v cleared=%v, want 1 each", gone, cleared)
	}

	if err := m.start("T1/U1", s2); err != nil {
		t.Fatalf("re-register after sign-out failed: %v", err)
	}
	cfg2 := (*cfgs)[1]

	// Late stale callback from gen 1 must not remove gen 2 or re-trigger sign-out.
	cfg1.OnLifecycle(ui.BGLifecycle{Account: "T1/U1", State: ui.BGAccountSignedOut, Code: "invalid_auth"})
	cfg1.OnLifecycle(ui.BGLifecycle{Account: "T1/U1", State: ui.BGAccountEnded})
	if len(gone) != 1 || len(cleared) != 1 {
		t.Fatalf("stale gen 1 callback affected gen 2: gone=%v cleared=%v", gone, cleared)
	}
	if err := m.start("T1/U1", s3); err == nil {
		t.Fatal("gen 2 should still be active after stale gen 1 callbacks")
	}

	// Ordinary core release (BGAccountEnded) on gen 2 removes it so gen 3 can register.
	cfg2.OnLifecycle(ui.BGLifecycle{Account: "T1/U1", State: ui.BGAccountEnded})
	if len(cleared) != 2 || len(gone) != 1 {
		t.Fatalf("gen 2 ended: gone=%v cleared=%v, want 1 sign-out and 2 clears", gone, cleared)
	}
	if err := m.start("T1/U1", s3); err != nil {
		t.Fatalf("re-register after core ended failed: %v", err)
	}
	m.stopAll()
}

func testForegroundCookieRotationUpdatesClaims(t *testing.T) {
	l, p, live := integSetup(t)
	bg, err := newBackgroundSessions(bgTestDeps(newBGFake(), nil, false))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bg.Close() })
	l.hub.onRotate = func(c slack.Creds) { bg.UpdateClaims(c) }
	w := &bgWire{hub: l.hub, pool: p, bg: bg}
	w.noteForeground(live)

	oldCreds := live.c.SessionCreds()
	poolRotate(live, "xoxd-fg-rotated")
	newCreds := live.c.SessionCreds()

	if !bg.HasClaims(newCreds) {
		t.Fatal("foreground cookie rotation did not update socketClaims")
	}
	if bg.claims.holds(workspaces.Key(oldCreds), oldCreds) {
		t.Fatal("stale foreground cookie hash remained claimed after rotation")
	}
	other := poolDeskCreds(2)
	other.Cookie = "xoxd-fg-rotated"
	if conf, ok := bg.claims.claim(workspaces.Key(other), other); ok || conf.Kind != "cookie" {
		t.Fatalf("other account claimed rotated foreground cookie: conf=%+v ok=%v", conf, ok)
	}
}

func testMoveMonitorsGivesWindowMonitorToItsAccount(t *testing.T) {
	m, cfgs, mons := bgTestMons(t)
	var cleared []string
	m.clearUnread = func(k string) { cleared = append(cleared, k) }
	w := &bgWire{mons: m}
	a := bgTestSession(t, slack.Creds{Token: "xoxc-fake", Cookie: "xoxd-fake", Team: "T1", UserID: "U1"})
	b := bgTestSession(t, slack.Creds{Token: "xoxc-fake", Cookie: "xoxd-other", Team: "T2", UserID: "U2"})
	if err := m.start("T2/U2", b); err != nil {
		t.Fatal(err)
	}
	// the window moves from T1 to T2; T1's session is parked and needs a monitor
	w.moveMonitors("T2/U2", a)
	if (*mons)[0].stops != 1 {
		t.Fatal("the target account's monitor should stop: the window owns it now")
	}
	if len(cleared) != 1 || cleared[0] != "T2/U2" {
		t.Fatalf("stopping target monitor should clear its background unread, got %v", cleared)
	}
	if len(*cfgs) != 2 || (*cfgs)[1].Account != "T1/U1" {
		t.Fatalf("the parked session should get a monitor, got %d starts", len(*cfgs))
	}
	m.stopAll()
}

func testRealtimeAllowedRespectsClaimsAndNoRealtime(t *testing.T) {
	l, p, live := integSetup(t)
	bg, err := newBackgroundSessions(bgTestDeps(newBGFake(), nil, false))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bg.Close() })
	w := &bgWire{hub: l.hub, pool: p, bg: bg}

	// Before claiming, realtimeAllowed refuses opening a socket.
	if w.realtimeAllowed(live.svc) {
		t.Fatal("realtimeAllowed must refuse a core that does not hold its claims")
	}
	w.noteForeground(live)
	if !w.realtimeAllowed(live.svc) {
		t.Fatal("realtimeAllowed must allow the foreground core once it holds its claims")
	}
	// Another session sharing live's cookie is refused by noteForeground and kept off realtime.
	c2 := poolDeskCreds(2)
	c2.Cookie = live.c.SessionCreds().Cookie
	s2 := integBuild(t, l.hub)(c2)
	s2.svc.SetRealtime(true)
	if err := p.Park(integBuild(t, l.hub)(poolDeskCreds(3)), true); err != nil {
		t.Fatal(err)
	}
	// Put live in pool so noteForeground(s2) keeps live's claims and conflicts with s2.
	if err := p.Park(live, true); err == nil {
		t.Fatal("expected live park error")
	}
	// Claim c2's cookie under a third pooled account and verify noteForeground denies realtime on s2.
	c3 := poolDeskCreds(3)
	c3.Cookie = c2.Cookie
	bg.claims.release(workspaces.Key(live.c.SessionCreds()))
	if _, ok := bg.claims.claim(workspaces.Key(c3), c3); !ok {
		t.Fatal("claim c3 failed")
	}
	w.noteForeground(s2)
	if s2.svc.Realtime() {
		t.Fatal("noteForeground left realtime on despite an identity conflict")
	}
	if w.realtimeAllowed(s2.svc) {
		t.Fatal("realtimeAllowed must return false when another account holds the claims")
	}
	bg.deps.NoRealtime = true
	if w.realtimeAllowed(live.svc) {
		t.Fatal("realtimeAllowed must return false when -no-realtime is set")
	}
}

// fakeBGSink records delivered background toasts for end-to-end tests.
type fakeBGSink struct {
	mu     sync.Mutex
	toasts []ui.BGToast
}

func (s *fakeBGSink) Show(t ui.BGToast) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.toasts = append(s.toasts, t)
	return nil
}

func (s *fakeBGSink) snapshot() []ui.BGToast {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ui.BGToast(nil), s.toasts...)
}

// rewriteHostRT routes requests for a test https://*.slack.com host to a local
// fakeslack loopback server so CheckCredsHosts stays intact during e2e tests.
type rewriteHostRT struct {
	base   http.RoundTripper
	target *url.URL
}

func (r rewriteHostRT) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	u := *clone.URL
	u.Scheme = r.target.Scheme
	u.Host = r.target.Host
	if strings.EqualFold(clone.Header.Get("Upgrade"), "websocket") {
		u.Path = "/ws"
	}
	clone.URL = &u
	clone.Host = r.target.Host
	return r.base.RoundTrip(clone)
}

// testEndToEndBackgroundWorkspaceNotificationsBadgesAndClickSwitch exercises
// two real fakeslack servers, real accountHub/accountPool/backgroundSessions,
// bgMonitors, ui.App, BGRoutes, unread badges, cookie rotation, click-to-switch
// promotion without duplicate builds, and cross-workspace dedup.
func testEndToEndBackgroundWorkspaceNotificationsBadgesAndClickSwitch(t *testing.T) {
	fsA, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fsA.Close() })
	fsB, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fsB.Close() })

	urlA, err := url.Parse(fsA.Creds().TeamURL)
	if err != nil {
		t.Fatal(err)
	}
	urlB, err := url.Parse(fsB.Creds().TeamURL)
	if err != nil {
		t.Fatal(err)
	}

	// Configure workspace B with loud prefs on its channels so background messages notify.
	chB := fsB.ChannelIDs()[0]
	fsB.SetPrefs(map[string]any{
		"all_notifications_prefs": fmt.Sprintf(`{"channels":{"%s":{"muted":false,"desktop":"all"}},"global":{"desktop":"all"}}`, chB),
	})

	l, p := poolSetup(t)
	credsA := fsA.Creds()
	credsA.Team, credsA.UserID, credsA.EnterpriseID = "T0E2EAAA", "U0E2EAAA", ""
	credsA.TeamURL, credsA.EnterpriseURL = "https://e2e-a.slack.com/", ""
	credsA.Session = slack.SessionDesktop
	credsA.Cookie = "xoxd-e2e-aaa"
	credsB := fsB.Creds()
	credsB.Team, credsB.UserID, credsB.EnterpriseID = "T0E2EBBB", "U0E2EBBB", ""
	credsB.TeamURL, credsB.EnterpriseURL = "https://e2e-b.slack.com/", ""
	credsB.Session = slack.SessionDesktop
	credsB.Cookie = "xoxd-e2e-bbb"
	keyA, keyB := workspaces.Key(credsA), workspaces.Key(credsB)

	if err := l.ws.Upsert(credsB, "Workspace B"); err != nil {
		t.Fatal(err)
	}

	targets := map[string]*url.URL{keyA: urlA, keyB: urlB}
	var mu sync.Mutex
	builds := map[string]int{}
	build := func(c slack.Creds) session {
		key := workspaces.Key(c)
		mu.Lock()
		builds[key]++
		mu.Unlock()
		s := integBuild(t, l.hub)(c)
		if u := targets[key]; u != nil {
			s.c.HTTP.Transport = rewriteHostRT{base: s.c.HTTP.Transport, target: u}
			s.c.EdgeURL = strings.TrimSuffix(u.String(), "/") + "/api/edge/"
		}
		return s
	}

	home := t.TempDir()
	app := ui.New(ui.Options{ConfigDir: home}, imgcache.New(nil, "", nil))
	bgw := &bgWire{app: app, hub: l.hub, pool: p}
	sink := &fakeBGSink{}
	routes := ui.NewBGRoutes(func(act ui.BGActivation) {
		out, err := bgw.handoff(act.Account, app.Core())
		if err != nil {
			t.Errorf("click handoff failed: %v", err)
			return
		}
		if !out.Taken || out.Attach == nil {
			t.Errorf("click handoff was not taken: %+v", out)
			return
		}
		out.Attach()
	})

	var unreadsMu sync.Mutex
	unreadB := core.UnreadSummary{}
	bgw.mons = newBGMonitors(
		sink, routes, app.BackgroundNotifyGate(), app.NotificationLedger(),
		func(account string, s core.UnreadSummary) {
			app.SetBackgroundUnread(account, s)
			if account == keyB {
				unreadsMu.Lock()
				unreadB = s
				unreadsMu.Unlock()
			}
		},
		app.ClearBackgroundUnread,
		func(key string) {
			app.PurgeNotificationAccount(p.Core(key))
			app.ClearBackgroundUnread(key)
			if bgw.bg != nil {
				bgw.bg.DropClaims(key)
			}
			_ = p.Drop(key)
		},
	)
	p.onRotate = func(c slack.Creds) {
		if bgw.bg != nil {
			bgw.bg.UpdateClaims(c)
		}
	}

	bg, err := newBackgroundSessions(bgDeps{
		Pool:        p,
		Saved:       l.hub.accounts,
		Blocked:     l.hub.blocks,
		Build:       build,
		Prepare:     func(session) {},
		Activate:    func(s session) { s.c.FlushSession() },
		SetRealtime: setSessionRealtime,
		Boot: func(ctx context.Context, s session) error {
			if err := bootSessionCore(ctx, s); err != nil {
				return err
			}
			// Keep fakeslack's team id distinct per server for routing checks.
			s.svc.S.Lock()
			s.svc.S.TeamID = s.c.SessionCreds().Team
			s.svc.S.TeamName = "Workspace B"
			s.svc.S.Unlock()
			return bgw.mons.start(workspaces.Key(s.c.SessionCreds()), s)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	bgw.bg = bg
	t.Cleanup(func() {
		bgw.mons.stopAll()
		_ = bg.Close()
	})

	attach := func(s session) {
		bgw.noteForeground(s)
		app.Attach(s.svc, home)
	}
	bgw.attach = attach
	app.SetSwitchHandoff(bgw.handoff)
	app.SetRealtimeAllowed(bgw.realtimeAllowed)
	app.SetCurrentWorkspaceID(l.hub.liveKey)
	app.SetSwitchAccount(func(slack.Creds) {
		t.Error("SwitchAccount must not be called when promoting a pooled background session")
	})
	app.SetWorkspaceHandlers(
		func() []ui.Workspace {
			return []ui.Workspace{{ID: keyA, Name: "Workspace A"}, {ID: keyB, Name: "Workspace B"}}
		},
		func() {},
		func(id string) {
			if acc, ok := resolveAccount(l.hub.accounts(), id); ok {
				app.SwitchWorkspace(acc.Creds)
			}
		},
	)

	// 1. Sign in and boot Workspace A in the foreground.
	sessA, _, err := l.hub.signIn(build, credsA, true)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := sessA.svc.Boot(ctx); err != nil {
		t.Fatalf("boot A: %v", err)
	}
	attach(sessA)

	// 2. Start saved background Workspace B and wait until ready & connected.
	bg.StartSaved()
	waitFor(t, "workspace B ready", func() bool {
		for _, st := range bg.Status() {
			if st.Key == keyB && st.State == BGReady {
				return true
			}
		}
		return false
	})
	coreB := p.Core(keyB)
	if coreB == nil {
		t.Fatal("workspace B core is not pooled")
	}
	waitFor(t, "workspace B websocket connected", func() bool { return coreB.Snapshot().Connected })

	// 3. Inject a realtime message on Workspace B mentioning the viewer.
	const msgTS = "1762900123.000400"
	fsB.Push(map[string]any{
		"type":    "message",
		"channel": chB,
		"user":    "U0OTHERUSER",
		"text":    "hello <@" + coreB.S.SelfID() + "> from B",
		"ts":      msgTS,
	})
	waitFor(t, "background toast for workspace B", func() bool { return len(sink.snapshot()) >= 1 })
	toasts := sink.snapshot()
	toast := toasts[0]
	if toast.Account != keyB || toast.Team != "T0E2EBBB" || toast.Activation.Channel != chB || toast.Activation.TS != msgTS {
		t.Fatalf("unexpected background toast: %+v", toast)
	}
	waitFor(t, "background unread summary for workspace B", func() bool {
		unreadsMu.Lock()
		defer unreadsMu.Unlock()
		return unreadB.Desktop.HasUnreads || unreadB.Desktop.Count > 0 || unreadB.HomeUnread || unreadB.DMUnread
	})

	// 4. Rotate cookie on background Workspace B: persists to workspaces.json,
	// does not touch creds.json, and updates socketClaims.
	p.h.mu.Lock()
	sessB := p.entries[keyB].s
	p.h.mu.Unlock()
	poolRotate(sessB, "xoxd-e2e-bbb-rotated")
	if got, ok := poolStored(l, keyB); !ok || got != "xoxd-e2e-bbb-rotated" {
		t.Fatalf("rotated B cookie = %q (ok %v)", got, ok)
	}
	if got := poolCredsCookie(t, l); got != "xoxd-e2e-aaa" {
		t.Fatalf("creds.json cookie modified by background rotation: %q", got)
	}
	if !bg.HasClaims(sessB.c.SessionCreds()) {
		t.Fatal("socketClaims did not update for rotated B cookie")
	}

	// 5. Click the OS toast: promotes B in-place (zero duplicate build),
	// parks A alive in the pool, and keeps B's core intact.
	if !routes.Activate(ui.BGClick{Account: toast.Account, ID: toast.ID, Team: toast.Team}) {
		t.Fatal("BGRoutes.Activate refused a valid background toast click")
	}
	// Run posted UI closures synchronously on this goroutine using a small drain loop.
	waitFor(t, "click-to-switch promotion to B", func() bool {
		// App has no window loop running here; drain via Post barrier is internal,
		// so test promotion via handoff directly if Post queue isn't drained externally.
		return l.hub.liveKey() == keyB || app.Core() == coreB
	})
	if !p.Has(keyA) {
		t.Fatal("workspace A was not parked in the pool on promotion")
	}
	if sessA.svc.Released() {
		t.Fatal("parked workspace A core was released")
	}
	mu.Lock()
	bBuilds := builds[keyB]
	mu.Unlock()
	if bBuilds != 1 {
		t.Fatalf("workspace B built %d times, want 1 (in-place promotion)", bBuilds)
	}
	// Ledger must already record (chB, msgTS) so promotion cannot duplicate it.
	if !app.NotificationLedger().Shown(ui.WorkspaceAccountFor(coreB), chB, msgTS) {
		t.Fatal("shared notification ledger did not record background toast")
	}
}

// bgFake is the shared state of the fake steps: an ordered event log and
// per-key knobs. Every step notes its name, so tests can check the order.
type bgFake struct {
	mu          sync.Mutex
	events      []string
	builds      map[string]int
	parked      map[string]bool
	blocked     map[string]bool
	parkErr     map[string]error
	bootErr     map[string]error
	rt          map[string]bool
	dropErr     error
	teardowns   int
	teardownErr error
	gate        chan struct{} // nil: boots return at once; else a boot waits for gate or its ctx
}

func newBGFake() *bgFake {
	return &bgFake{
		builds: map[string]int{}, parked: map[string]bool{}, blocked: map[string]bool{},
		parkErr: map[string]error{}, bootErr: map[string]error{}, rt: map[string]bool{},
	}
}

func (f *bgFake) note(e string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
}

func (f *bgFake) log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.events...)
}

// pos is the index of the first event equal to e, or -1.
func pos(events []string, e string) int {
	for i, x := range events {
		if x == e {
			return i
		}
	}
	return -1
}

// touched lists the events that name key, so a refused account's steps can be
// checked: there must be none.
func touched(events []string, key string) []string {
	var out []string
	for _, e := range events {
		if strings.Contains(e, key) {
			out = append(out, e)
		}
	}
	return out
}

func (f *bgFake) buildCount(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.builds[key]
}

func (f *bgFake) realtimeOf(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rt[key]
}

// bgFakePool implements bgPool with the Park contract of accountPool: one
// client per key, and Has reports pooled keys.
type bgFakePool struct{ f *bgFake }

func (p *bgFakePool) Park(s session, fresh bool) error {
	key := workspaces.Key(s.creds)
	p.f.note(fmt.Sprintf("park:%s:fresh=%t", key, fresh))
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	if err := p.f.parkErr[key]; err != nil {
		return err
	}
	if p.f.parked[key] {
		return errors.New("already parked")
	}
	p.f.parked[key] = true
	return nil
}

func (p *bgFakePool) Has(key string) bool {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	return p.f.parked[key]
}

func (p *bgFakePool) Drop(key string) error {
	p.f.note("drop:" + key)
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	delete(p.f.parked, key)
	return p.f.dropErr
}

func (p *bgFakePool) Teardown() error {
	p.f.mu.Lock()
	p.f.teardowns++
	err := p.f.teardownErr
	p.f.mu.Unlock()
	p.f.note("teardown")
	return err
}

// bgTestDeps wires fakes for every step. Each step notes "<step>:<key>".
func bgTestDeps(f *bgFake, saved []workspaces.Account, noRealtime bool) bgDeps {
	return bgDeps{
		Pool:  &bgFakePool{f: f},
		Saved: func() []workspaces.Account { return saved },
		Blocked: func(c slack.Creds) bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.blocked[workspaces.Key(c)]
		},
		Build: func(c slack.Creds) session {
			key := workspaces.Key(c)
			f.mu.Lock()
			f.builds[key]++
			f.mu.Unlock()
			f.note("build:" + key)
			return session{creds: c}
		},
		Prepare: func(s session) { f.note("prepare:" + workspaces.Key(s.creds)) },
		Activate: func(s session) {
			f.note("activate:" + workspaces.Key(s.creds))
		},
		SetRealtime: func(s session, on bool) {
			key := workspaces.Key(s.creds)
			f.mu.Lock()
			f.rt[key] = on
			f.mu.Unlock()
			f.note(fmt.Sprintf("realtime:%s:%t", key, on))
		},
		Boot: func(ctx context.Context, s session) error {
			key := workspaces.Key(s.creds)
			f.note("boot:" + key)
			f.mu.Lock()
			err := f.bootErr[key]
			gate := f.gate
			f.mu.Unlock()
			if gate != nil {
				select {
				case <-gate:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return err
		},
		NoRealtime: noRealtime,
	}
}

func bgAcct(name string, c slack.Creds) workspaces.Account {
	return workspaces.Account{ID: workspaces.Key(c), Name: name, Creds: c}
}

// gridCreds is a Grid account: its org, team, user and d cookie.
func gridCreds(org, team, user, cookie string) slack.Creds {
	return slack.Creds{EnterpriseID: org, Team: team, UserID: user, Cookie: cookie}
}

func mustBG(t *testing.T, d bgDeps) *backgroundSessions {
	t.Helper()
	b, err := newBackgroundSessions(d)
	if err != nil {
		t.Fatalf("newBackgroundSessions: %v", err)
	}
	return b
}

func statusOf(t *testing.T, b *backgroundSessions, key string) BackgroundStatus {
	t.Helper()
	for _, st := range b.Status() {
		if st.Key == key {
			return st
		}
	}
	t.Fatalf("no status for %s; have %+v", key, b.Status())
	return BackgroundStatus{}
}

// waitFor polls cond for up to 5 s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func testBackgroundStartOrderParkFirst(t *testing.T) {
	f := newBGFake()
	c := slack.Creds{Team: "T1", UserID: "U1", Cookie: "xoxd-1"}
	b := mustBG(t, bgTestDeps(f, []workspaces.Account{bgAcct("one", c)}, false))
	b.StartSaved()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	key := workspaces.Key(c)
	ev := f.log()
	want := []string{
		"build:" + key,
		fmt.Sprintf("park:%s:fresh=false", key),
		"prepare:" + key,
		"activate:" + key,
		fmt.Sprintf("realtime:%s:true", key),
		"boot:" + key,
	}
	last := -1
	for _, w := range want {
		p := pos(ev, w)
		if p <= last {
			t.Fatalf("event %q at %d; want after %d. log: %v", w, p, last, ev)
		}
		last = p
	}
	if st := statusOf(t, b, key); st.State != BGReady || !st.Realtime {
		t.Fatalf("status = %+v; want ready with realtime", st)
	}
}

func testBackgroundNoRealtimeStillBootsWithoutSocket(t *testing.T) {
	f := newBGFake()
	c := gridCreds("E1", "T1", "U1", "xoxd-1")
	b := mustBG(t, bgTestDeps(f, []workspaces.Account{bgAcct("one", c)}, true))
	b.StartSaved()
	if _, ok := b.NoteLive(gridCreds("E2", "T9", "U9", "xoxd-live")); !ok {
		t.Fatal("NoteLive refused a clean identity under -no-realtime")
	}
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	key := workspaces.Key(c)
	if f.realtimeOf(key) {
		t.Fatal("socket opened under -no-realtime")
	}
	st := statusOf(t, b, key)
	if st.State != BGReady || st.Realtime || pos(f.log(), "boot:"+key) < 0 {
		t.Fatalf("status = %+v; want ready (polling) with no socket", st)
	}
}

func testBackgroundDistinctOrgsEachGetOneSocket(t *testing.T) {
	f := newBGFake()
	a := gridCreds("E1", "T1", "U1", "xoxd-a")
	c := gridCreds("E2", "T1", "U1", "xoxd-c") // same user, other org
	b := mustBG(t, bgTestDeps(f, []workspaces.Account{bgAcct("a", a), bgAcct("c", c)}, false))
	b.StartSaved()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	for _, cr := range []slack.Creds{a, c} {
		if key := workspaces.Key(cr); !statusOf(t, b, key).Realtime || !f.realtimeOf(key) {
			t.Fatalf("%s: want its own socket", key)
		}
	}
}

// A second Grid org+user is refused before anything is built, with or
// without -no-realtime: polling is API traffic too.
func testBackgroundGridOrgUserDuplicateRefusedBeforeAnyCall(t *testing.T) {
	for _, noRT := range []bool{false, true} {
		f := newBGFake()
		liveCreds := gridCreds("E1", "T1", "U1", "xoxd-live")
		other := gridCreds("E1", "T2", "U1", "xoxd-other") // same org and user, other team
		b := mustBG(t, bgTestDeps(f, []workspaces.Account{bgAcct("other", other)}, noRT))
		if _, ok := b.NoteLive(liveCreds); !ok {
			t.Fatal("the foreground should claim on a clean start")
		}
		b.StartSaved()
		if err := b.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		key := workspaces.Key(other)
		if n := f.buildCount(key); n != 0 {
			t.Fatalf("noRT=%t: built %d times for a refused account", noRT, n)
		}
		if ev := touched(f.log(), key); len(ev) != 0 {
			t.Fatalf("noRT=%t: refused account touched: %v", noRT, ev)
		}
		st := statusOf(t, b, key)
		if st.State != "switch to connect" || st.Realtime {
			t.Fatalf("noRT=%t: status = %+v; want switch to connect", noRT, st)
		}
		if !strings.Contains(st.Reason, "Grid org and user") || !strings.Contains(st.Reason, workspaces.Key(liveCreds)) {
			t.Fatalf("noRT=%t: reason %q doesn't name the holder", noRT, st.Reason)
		}
	}
}

// A shared d cookie is refused, and the cookie's spelling doesn't matter:
// the browser's URL encoding and the decoded form are the same session.
func testBackgroundSharedCookieRefusedBeforeAnyCall(t *testing.T) {
	f := newBGFake()
	live := slack.Creds{Team: "T1", UserID: "U1", Cookie: "xoxd%2Babc%2Fdef"}
	other := slack.Creds{Team: "T2", UserID: "U2", Cookie: "xoxd+abc/def"}
	b := mustBG(t, bgTestDeps(f, []workspaces.Account{bgAcct("other", other)}, false))
	b.NoteLive(live)
	b.StartSaved()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	key := workspaces.Key(other)
	if n := f.buildCount(key); n != 0 {
		t.Fatalf("built %d times for a shared cookie", n)
	}
	st := statusOf(t, b, key)
	if st.State != BGSwitch || !strings.Contains(st.Reason, "this Slack session") {
		t.Fatalf("status = %+v; want switch to connect", st)
	}
	for _, s := range []string{"xoxd", "abc", "def"} {
		if strings.Contains(st.Reason, s) {
			t.Fatalf("reason leaked cookie text %q", s)
		}
	}
}

func testNormalizeCookieDedupesSpellings(t *testing.T) {
	same := []string{"xoxd%2Babc%2Fdef", "xoxd+abc/def", `"xoxd+abc/def"`, "  xoxd+abc/def  "}
	for _, s := range same {
		if got := normalizeCookie(s); got != "xoxd+abc/def" {
			t.Fatalf("normalizeCookie(%q) = %q", s, got)
		}
	}
	// a value that doesn't decode is used as it is
	if got := normalizeCookie("xoxd%zz"); got != "xoxd%zz" {
		t.Fatalf("undecodable cookie = %q", got)
	}
	if a, b := socketIdentities(slack.Creds{Cookie: "xoxd%2Ba"}), socketIdentities(slack.Creds{Cookie: "xoxd+a"}); len(a) != 1 || a[0] != b[0] {
		t.Fatalf("identities differ: %v vs %v", a, b)
	}
}

func testBackgroundLiveDroppedClaimsFreeIdentity(t *testing.T) {
	f := newBGFake()
	liveCreds := gridCreds("E1", "T1", "U1", "xoxd-live")
	other := gridCreds("E1", "T2", "U1", "xoxd-other")
	b := mustBG(t, bgTestDeps(f, []workspaces.Account{bgAcct("other", other)}, false))
	b.NoteLive(liveCreds)
	b.DropClaims(workspaces.Key(liveCreds)) // the live client was retired
	b.StartSaved()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !f.realtimeOf(workspaces.Key(other)) {
		t.Fatalf("still refused after the holder was dropped: %+v", statusOf(t, b, workspaces.Key(other)))
	}
}

func testBackgroundSkipsLivePooledAndBlockedWithoutBuilding(t *testing.T) {
	f := newBGFake()
	live := slack.Creds{Team: "T1", UserID: "U1"}
	pooled := slack.Creds{Team: "T2", UserID: "U2"}
	blocked := slack.Creds{Team: "T3", UserID: "U3"}
	normal := slack.Creds{Team: "T4", UserID: "U4"}
	f.parked[workspaces.Key(pooled)] = true
	f.blocked[workspaces.Key(blocked)] = true
	saved := []workspaces.Account{bgAcct("live", live), bgAcct("pooled", pooled), bgAcct("blocked", blocked), bgAcct("normal", normal)}
	b := mustBG(t, bgTestDeps(f, saved, false))
	b.NoteLive(live)
	b.StartSaved()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	for _, c := range []slack.Creds{live, pooled, blocked} {
		if n := f.buildCount(workspaces.Key(c)); n != 0 {
			t.Fatalf("%s built %d times; want none", workspaces.Key(c), n)
		}
	}
	if f.buildCount(workspaces.Key(normal)) != 1 {
		t.Fatal("the normal account was not started")
	}
	if st := statusOf(t, b, workspaces.Key(blocked)); st.State != BGSkipped || !strings.Contains(st.Reason, "sign-out") {
		t.Fatalf("blocked status = %+v", st)
	}
	if st := statusOf(t, b, workspaces.Key(live)); st.State != BGSkipped || !strings.Contains(st.Reason, "active") {
		t.Fatalf("live status = %+v", st)
	}
}

func testBackgroundUnreadableSignOutRecordBlocksEverything(t *testing.T) {
	f := newBGFake()
	c1 := slack.Creds{Team: "T1", UserID: "U1"}
	c2 := slack.Creds{Team: "T2", UserID: "U2"}
	deps := bgTestDeps(f, []workspaces.Account{bgAcct("1", c1), bgAcct("2", c2)}, false)
	deps.Blocked = func(slack.Creds) bool { return true } // hub.blocks on an unreadable record
	b := mustBG(t, deps)
	b.StartSaved()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if f.buildCount(workspaces.Key(c1))+f.buildCount(workspaces.Key(c2)) != 0 {
		t.Fatal("an account was built while the sign-out record was unreadable")
	}
}

func testBackgroundParkFailureIsolatedAndDropsNothing(t *testing.T) {
	f := newBGFake()
	bad := gridCreds("E1", "T1", "U1", "xoxd-bad")
	good := slack.Creds{Team: "T2", UserID: "U2"}
	f.parkErr[workspaces.Key(bad)] = errors.New("refused")
	b := mustBG(t, bgTestDeps(f, []workspaces.Account{bgAcct("bad", bad), bgAcct("good", good)}, false))
	b.StartSaved()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	ev := f.log()
	if ev := touched(ev, workspaces.Key(bad)); len(ev) != 2 { // build and park only
		t.Fatalf("a failed park went on: %v", ev)
	}
	if pos(ev, "drop:"+workspaces.Key(bad)) >= 0 {
		t.Fatal("a failed park was dropped; Park already discards its own session")
	}
	if st := statusOf(t, b, workspaces.Key(bad)); st.State != BGFailed {
		t.Fatalf("status = %+v; want failed", st)
	}
	if st := statusOf(t, b, workspaces.Key(good)); st.State != BGReady {
		t.Fatalf("a failed neighbour stopped the next account: %+v", st)
	}
	if n := b.claims.count(); n != 0 {
		t.Fatalf("claims = %d after a failed park; want 0", n)
	}
}

func testBackgroundStartSavedIsOneShot(t *testing.T) {
	f := newBGFake()
	c := slack.Creds{Team: "T1", UserID: "U1"}
	b := mustBG(t, bgTestDeps(f, []workspaces.Account{bgAcct("one", c)}, false))
	b.StartSaved()
	b.StartSaved()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if n := f.buildCount(workspaces.Key(c)); n != 1 {
		t.Fatalf("built %d sessions for one key; want 1", n)
	}
}

// A failed boot drops the pooled client (before teardown), gives its claims
// back, and never starts the account again.
func testBackgroundBootFailureDropsPooledClientAndReleasesClaims(t *testing.T) {
	f := newBGFake()
	c := gridCreds("E1", "T1", "U1", "xoxd-1")
	key := workspaces.Key(c)
	f.bootErr[key] = errors.New("network down")
	b := mustBG(t, bgTestDeps(f, []workspaces.Account{bgAcct("one", c)}, false))
	b.StartSaved()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	st := statusOf(t, b, key)
	if st.State != BGFailed || !strings.Contains(st.Reason, "network down") {
		t.Fatalf("status = %+v; want failed with the boot error", st)
	}
	ev := f.log()
	if pos(ev, "drop:"+key) < 0 || pos(ev, "drop:"+key) > pos(ev, "teardown") {
		t.Fatalf("drop missing or after teardown: %v", ev)
	}
	if n := b.claims.count(); n != 0 {
		t.Fatalf("claims kept after a failed boot: %d", n)
	}
	if b.deps.Pool.Has(key) {
		t.Fatal("pool still has the failed client")
	}
}

func testBackgroundOkBootIsNotDropped(t *testing.T) {
	f := newBGFake()
	c := slack.Creds{Team: "T1", UserID: "U1"}
	b := mustBG(t, bgTestDeps(f, []workspaces.Account{bgAcct("one", c)}, false))
	b.StartSaved()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if pos(f.log(), "drop:"+workspaces.Key(c)) >= 0 {
		t.Fatal("a booted account was dropped")
	}
}

func testBackgroundDropErrorReported(t *testing.T) {
	f := newBGFake()
	f.dropErr = errors.New("disk full")
	c := slack.Creds{Team: "T1", UserID: "U1"}
	f.bootErr[workspaces.Key(c)] = errors.New("network down")
	b := mustBG(t, bgTestDeps(f, []workspaces.Account{bgAcct("one", c)}, false))
	b.StartSaved()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if st := statusOf(t, b, workspaces.Key(c)); !strings.Contains(st.Reason, "disk full") {
		t.Fatalf("status = %+v; want the drop error reported", st)
	}
}

func testBackgroundCloseCancelsBootsThenTearsDown(t *testing.T) {
	f := newBGFake()
	f.gate = make(chan struct{}) // never opened: boots run until Close cancels them
	c := slack.Creds{Team: "T1", UserID: "U1"}
	key := workspaces.Key(c)
	b := mustBG(t, bgTestDeps(f, []workspaces.Account{bgAcct("one", c)}, false))
	b.StartSaved()
	waitFor(t, "boot to start", func() bool { return pos(f.log(), "boot:"+key) >= 0 })

	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	ev := f.log()
	if ev[len(ev)-1] != "teardown" {
		t.Fatalf("last event = %q; want teardown after the boots stopped. log: %v", ev[len(ev)-1], ev)
	}
	if st := statusOf(t, b, key); st.State != BGFailed || st.Reason != "stopped by shutdown" {
		t.Fatalf("status = %+v; want stopped by shutdown", st)
	}
	f.mu.Lock()
	td := f.teardowns
	f.mu.Unlock()
	if td != 1 {
		t.Fatalf("teardowns = %d; want 1", td)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	b.StartSaved()
	if n := f.buildCount(key); n != 1 {
		t.Fatalf("StartSaved after Close built again: %d", n)
	}
	f.mu.Lock()
	td = f.teardowns
	f.mu.Unlock()
	if td != 1 {
		t.Fatalf("teardowns after second Close = %d; want 1", td)
	}
}

func testBackgroundCloseReturnsTeardownError(t *testing.T) {
	f := newBGFake()
	f.teardownErr = errors.New("flush failed")
	b := mustBG(t, bgTestDeps(f, nil, false))
	if err := b.Close(); err == nil || err.Error() != "flush failed" {
		t.Fatalf("Close = %v; want the teardown error", err)
	}
	if err := b.Close(); err == nil || err.Error() != "flush failed" {
		t.Fatalf("second Close = %v; want the same error", err)
	}
}

func testBackgroundNewRejectsMissingDeps(t *testing.T) {
	f := newBGFake()
	full := bgTestDeps(f, nil, false)
	if _, err := newBackgroundSessions(bgDeps{}); err == nil {
		t.Fatal("empty deps accepted")
	}
	noBoot := full
	noBoot.Boot = nil
	if _, err := newBackgroundSessions(noBoot); err == nil || !strings.Contains(err.Error(), "Boot") {
		t.Fatalf("missing Boot: err = %v", err)
	}
	if _, err := newBackgroundSessions(full); err != nil {
		t.Fatalf("full deps rejected: %v", err)
	}
}

func testBackgroundStatusSortedAndCoversEveryAccount(t *testing.T) {
	f := newBGFake()
	saved := []workspaces.Account{
		bgAcct("z", slack.Creds{Team: "TZ", UserID: "UZ"}),
		bgAcct("a", slack.Creds{Team: "TA", UserID: "UA"}),
	}
	b := mustBG(t, bgTestDeps(f, saved, false))
	b.StartSaved()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	st := b.Status()
	if len(st) != 2 || st[0].Key != "TA/UA" || st[1].Key != "TZ/UZ" {
		t.Fatalf("Status = %+v; want two entries sorted by key", st)
	}
}

func testSocketClaimsRefusePartialClaims(t *testing.T) {
	s := &socketClaims{held: map[string]string{}}
	if _, ok := s.claim("a", gridCreds("E1", "T1", "U1", "xoxd-a")); !ok {
		t.Fatal("first claim refused")
	}
	// Shares the org+user with a, and has its own cookie: must take nothing.
	if conf, ok := s.claim("b", gridCreds("E1", "T2", "U1", "xoxd-b")); ok || conf.Kind != "org+user" || conf.Owner != "a" {
		t.Fatalf("conflict = %+v ok=%t; want org+user held by a", conf, ok)
	}
	// The refused cookie was not taken by b, so an unrelated owner gets it.
	if _, ok := s.claim("c", slack.Creds{Cookie: "xoxd-b"}); !ok {
		t.Fatal("a refused claim left its cookie behind")
	}
	s.release("a")
	s.release("c")
	if _, ok := s.claim("b", gridCreds("E1", "T2", "U1", "xoxd-b")); !ok {
		t.Fatal("identity not freed by release")
	}
	// The same owner claiming again is a no-op, not a conflict.
	if _, ok := s.claim("b", gridCreds("E1", "T2", "U1", "xoxd-b")); !ok {
		t.Fatal("re-claim by the same owner refused")
	}
}

func testBackgroundConcurrentStartAndCloseRace(t *testing.T) {
	f := newBGFake()
	var saved []workspaces.Account
	for i := 0; i < 8; i++ {
		saved = append(saved, bgAcct(fmt.Sprint(i), gridCreds("E1", fmt.Sprintf("T%d", i), "U1", fmt.Sprintf("xoxd-%d", i))))
	}
	f.gate = make(chan struct{})
	b := mustBG(t, bgTestDeps(f, saved, false))
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); b.StartSaved() }()
	}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = b.Close() }()
	}
	wg.Wait()
	total := 0
	for _, acc := range saved {
		n := f.buildCount(workspaces.Key(acc.Creds))
		if n > 1 {
			t.Fatalf("%s built %d times", workspaces.Key(acc.Creds), n)
		}
		total += n
	}
	// All eight share one Grid org+user: at most one of them may ever be built.
	if total > 1 {
		t.Fatalf("%d sessions built for one Grid org+user", total)
	}
}

// The tests below use the real accountPool and accountHub (desktop clients,
// temp files, no network). Only Boot is faked.

// realBGDeps wires the real pool and hub. builds counts Build calls.
func realBGDeps(l *lifecycle, p *accountPool, saved []workspaces.Account, boot func(context.Context, session) error, builds *int) bgDeps {
	return bgDeps{
		Pool:    p,
		Saved:   func() []workspaces.Account { return saved },
		Blocked: l.hub.blocks,
		Build: func(c slack.Creds) session {
			*builds++
			return poolBuild(l.hub)(c)
		},
		Prepare:     func(session) {},
		Activate:    func(s session) { s.c.FlushSession() },
		SetRealtime: setSessionRealtime,
		Boot:        boot,
	}
}

func testRealPoolDropKeepsSavedAccount(t *testing.T) {
	l, p := poolSetup(t)
	c1, c2 := poolDeskCreds(1), poolDeskCreds(2)
	poolLive(t, l, c1)
	poolPark(t, p, c2)
	before := poolFileBytes(t, l.creds)
	if err := p.Drop(workspaces.Key(c2)); err != nil {
		t.Fatalf("Drop: %v", err)
	}
	if p.Has(workspaces.Key(c2)) {
		t.Fatal("dropped client still pooled")
	}
	if _, ok := poolStored(l, workspaces.Key(c2)); !ok {
		t.Fatal("Drop deleted the saved account")
	}
	if poolFileBytes(t, l.creds) != before {
		t.Fatal("Drop changed creds.json")
	}
	if err := p.Drop(workspaces.Key(c2)); err != nil {
		t.Fatalf("Drop of an unknown key: %v", err)
	}
	if err := p.Drop(workspaces.Key(c1)); !errors.Is(err, errActiveAccount) {
		t.Fatalf("Drop of the active account: %v", err)
	}
}

// Drop saves the client's last rotation first, and a rotation after the drop
// saves nothing.
func testRealPoolDropFlushesRotationFirst(t *testing.T) {
	l, p := poolSetup(t)
	c1, c2 := poolDeskCreds(1), poolDeskCreds(2)
	poolLive(t, l, c1)
	s2 := poolPark(t, p, c2)
	key := workspaces.Key(c2)
	s2.c.SetSessionCookie("xoxd-2-rotated") // not flushed yet
	if err := p.Drop(key); err != nil {
		t.Fatalf("Drop: %v", err)
	}
	if got, ok := poolStored(l, key); !ok || got != "xoxd-2-rotated" {
		t.Fatalf("saved cookie = %q (ok %t); want the rotation Drop flushed", got, ok)
	}
	poolRotate(s2, "xoxd-2-late")
	if got, _ := poolStored(l, key); got != "xoxd-2-rotated" {
		t.Fatalf("a rotation after Drop saved: %q", got)
	}
}

// Real orchestrator: a Grid org+user already connected refuses the second
// account before anything is built, and the live account is untouched.
func testRealOrchestratorRefusesGridDuplicateBeforeBuild(t *testing.T) {
	l, p := poolSetup(t)
	live := poolDeskCreds(1)
	live.EnterpriseID, live.UserID = "E1", "UGRID"
	dup := poolDeskCreds(2)
	dup.EnterpriseID, dup.UserID = "E1", "UGRID"
	poolLive(t, l, live)
	builds := 0
	boot := func(context.Context, session) error { return nil }
	b := mustBG(t, realBGDeps(l, p, []workspaces.Account{bgAcct("dup", dup)}, boot, &builds))
	if _, ok := b.NoteLive(live); !ok {
		t.Fatal("the foreground should claim")
	}
	b.StartSaved()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if builds != 0 || p.Has(workspaces.Key(dup)) {
		t.Fatalf("builds=%d pooled=%t for a refused duplicate", builds, p.Has(workspaces.Key(dup)))
	}
	if st := statusOf(t, b, workspaces.Key(dup)); st.State != "switch to connect" {
		t.Fatalf("status = %+v", st)
	}
	if _, ok := poolStored(l, workspaces.Key(live)); !ok {
		t.Fatal("the live account's saved entry is gone")
	}
}

// Real orchestrator: a failed boot removes the pooled client and keeps the
// saved account, so it can be switched to later.
func testRealOrchestratorFailedBootKeepsSavedAccount(t *testing.T) {
	l, p := poolSetup(t)
	c := poolDeskCreds(3)
	if err := l.ws.Upsert(c, "three"); err != nil {
		t.Fatal(err)
	}
	builds := 0
	boot := func(context.Context, session) error { return errors.New("network down") }
	b := mustBG(t, realBGDeps(l, p, []workspaces.Account{bgAcct("three", c)}, boot, &builds))
	b.StartSaved()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	key := workspaces.Key(c)
	if builds != 1 {
		t.Fatalf("builds = %d; want 1", builds)
	}
	if p.Has(key) {
		t.Fatal("failed boot left the client pooled")
	}
	if _, ok := poolStored(l, key); !ok {
		t.Fatal("failed boot deleted the saved account")
	}
	if st := statusOf(t, b, key); st.State != BGFailed {
		t.Fatalf("status = %+v; want failed", st)
	}
}

func testBackgroundTransientBootFailureRetriesAndRecovers(t *testing.T) {
	f := newBGFake()
	c := gridCreds("E1", "T1", "U1", "xoxd-retry")
	key := workspaces.Key(c)
	attempts := 0
	deps := bgTestDeps(f, []workspaces.Account{bgAcct("one", c)}, false)
	deps.RetryDelays = []time.Duration{5 * time.Millisecond, 10 * time.Millisecond}
	deps.Boot = func(ctx context.Context, s session) error {
		f.mu.Lock()
		attempts++
		n := attempts
		f.mu.Unlock()
		if n == 1 {
			return errors.New("temporary dns error")
		}
		return nil
	}
	b := mustBG(t, deps)
	b.StartSaved()
	waitFor(t, "retry to succeed", func() bool {
		for _, st := range b.Status() {
			if st.Key == key && st.State == BGReady {
				return true
			}
		}
		return false
	})
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if n := f.buildCount(key); n != 2 {
		t.Fatalf("builds = %d, want 2 (initial + 1 retry)", n)
	}
}

func testBackgroundBootRetryStopsAtLimit(t *testing.T) {
	f := newBGFake()
	c := gridCreds("E1", "T1", "U1", "xoxd-fail")
	key := workspaces.Key(c)
	f.bootErr[key] = errors.New("persistent error")
	deps := bgTestDeps(f, []workspaces.Account{bgAcct("one", c)}, false)
	deps.RetryDelays = []time.Duration{2 * time.Millisecond, 2 * time.Millisecond}
	b := mustBG(t, deps)
	b.StartSaved()
	waitFor(t, "retries exhausted", func() bool {
		return f.buildCount(key) == 3 && !b.deps.Pool.Has(key) && b.claims.count() == 0
	})
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if st := statusOf(t, b, key); st.State != BGFailed || !strings.Contains(st.Reason, "persistent error") {
		t.Fatalf("status = %+v; want failed after retries exhausted", st)
	}
}

func testBackgroundAuthFailureDoesNotRetry(t *testing.T) {
	f := newBGFake()
	c := slack.Creds{Team: "T1", UserID: "U1", Cookie: "xoxd-auth"}
	key := workspaces.Key(c)
	deps := bgTestDeps(f, []workspaces.Account{bgAcct("one", c)}, false)
	deps.RetryDelays = []time.Duration{2 * time.Millisecond, 2 * time.Millisecond}
	deps.Boot = func(context.Context, session) error { return errSignedOut }
	b := mustBG(t, deps)
	b.StartSaved()
	time.Sleep(30 * time.Millisecond)
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if n := f.buildCount(key); n != 1 {
		t.Fatalf("auth failure retried: builds = %d, want 1", n)
	}
}

func testSocketClaimsReplaceUpdatesRotatedCookie(t *testing.T) {
	s := &socketClaims{held: map[string]string{}}
	c1 := gridCreds("E1", "T1", "U1", "xoxd-old")
	if _, ok := s.replace("E1/T1/U1", c1); !ok {
		t.Fatal("initial replace failed")
	}
	c1Rot := gridCreds("E1", "T1", "U1", "xoxd-new")
	if _, ok := s.replace("E1/T1/U1", c1Rot); !ok {
		t.Fatal("cookie rotation replace failed")
	}
	if !s.holds("E1/T1/U1", c1Rot) {
		t.Fatal("owner should hold rotated cookie")
	}
	if s.holds("E1/T1/U1", c1) {
		t.Fatal("stale cookie hash should have been replaced")
	}
	// Another owner taking the rotated cookie must be refused.
	if conf, ok := s.claim("T2/U2", slack.Creds{Cookie: "xoxd-new"}); ok || conf.Kind != "cookie" {
		t.Fatalf("expected cookie conflict on rotated hash, got %+v ok=%v", conf, ok)
	}
}

// Repro: live=B, StartSaved skips B; then B leaves foreground (DropClaims(B),
// NoteLive(C)), and StartSaved must start B in the background without creating
// duplicates on repeated calls.
func testBackgroundFormerActiveAccountStartsAfterSwitch(t *testing.T) {
	f := newBGFake()
	cB := slack.Creds{Team: "TB", UserID: "UB", Cookie: "xoxd-b"}
	cC := slack.Creds{Team: "TC", UserID: "UC", Cookie: "xoxd-c"}
	keyB := workspaces.Key(cB)
	b := mustBG(t, bgTestDeps(f, []workspaces.Account{bgAcct("B", cB), bgAcct("C", cC)}, false))
	t.Cleanup(func() { _ = b.Close() })

	if _, ok := b.NoteLive(cB); !ok {
		t.Fatal("NoteLive(B) refused")
	}
	b.StartSaved()
	waitFor(t, "C ready", func() bool { return statusOf(t, b, workspaces.Key(cC)).State == BGReady })
	if n := f.buildCount(keyB); n != 0 {
		t.Fatalf("active account B was built %d times", n)
	}
	if st := statusOf(t, b, keyB); st.State != BGSkipped {
		t.Fatalf("active account B status = %+v, want skipped", st)
	}

	// Switch foreground from B to C (non-pooled / Add workspace transition).
	b.DropClaims(keyB)
	if _, ok := b.NoteLive(cC); !ok {
		t.Fatal("NoteLive(C) refused")
	}
	b.StartSaved()
	waitFor(t, "former active B ready in background", func() bool {
		return statusOf(t, b, keyB).State == BGReady
	})
	// Repeat StartSaved must not duplicate B.
	b.StartSaved()
	if n := f.buildCount(keyB); n != 1 {
		t.Fatalf("B built %d times, want 1", n)
	}
}

// A Grid-conflicting account refused with BGSwitch can start once the holder
// releases its claims.
func testBackgroundRefusedAccountStartsAfterHolderDrops(t *testing.T) {
	f := newBGFake()
	cA := gridCreds("E1", "T1", "U1", "xoxd-a")
	cB := gridCreds("E1", "T2", "U1", "xoxd-b")
	keyA, keyB := workspaces.Key(cA), workspaces.Key(cB)
	b := mustBG(t, bgTestDeps(f, []workspaces.Account{bgAcct("B", cB)}, false))
	t.Cleanup(func() { _ = b.Close() })

	if _, ok := b.NoteLive(cA); !ok {
		t.Fatal("NoteLive(A) refused")
	}
	b.StartSaved()
	if st := statusOf(t, b, keyB); st.State != BGSwitch {
		t.Fatalf("B status = %+v, want switch to connect", st)
	}
	if f.buildCount(keyB) != 0 {
		t.Fatal("refused B was built")
	}

	b.DropClaims(keyA)
	b.StartSaved()
	waitFor(t, "B ready after A dropped", func() bool {
		return statusOf(t, b, keyB).State == BGReady
	})
	if n := f.buildCount(keyB); n != 1 {
		t.Fatalf("B built %d times, want 1", n)
	}
}

// Exhausting boot retries leaves the account eligible for a later StartSaved
// once network conditions recover, rather than stuck until process restart.
func testBackgroundExhaustedRetriesCanRestartOnNextStartSaved(t *testing.T) {
	f := newBGFake()
	c := slack.Creds{Team: "T1", UserID: "U1", Cookie: "xoxd-recover"}
	key := workspaces.Key(c)
	f.bootErr[key] = errors.New("offline")
	deps := bgTestDeps(f, []workspaces.Account{bgAcct("one", c)}, false)
	deps.RetryDelays = []time.Duration{2 * time.Millisecond}
	b := mustBG(t, deps)
	t.Cleanup(func() { _ = b.Close() })

	b.StartSaved()
	waitFor(t, "retries exhausted", func() bool {
		b.mu.Lock()
		busy := b.inFlight[key]
		b.mu.Unlock()
		return f.buildCount(key) == 2 && !busy && !b.deps.Pool.Has(key)
	})

	f.mu.Lock()
	delete(f.bootErr, key)
	f.mu.Unlock()

	b.StartSaved()
	waitFor(t, "recovered after next StartSaved", func() bool {
		return statusOf(t, b, key).State == BGReady
	})
	if n := f.buildCount(key); n != 3 {
		t.Fatalf("builds = %d, want 3 (2 failed + 1 recovered)", n)
	}
}
