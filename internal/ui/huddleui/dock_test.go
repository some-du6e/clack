package huddleui

import (
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/op"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/huddle"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Slack's rule for the docked bar: HuddleBottomBar (render nMFj) draws
// whenever you're in a huddle (/+fI: `tm && <div
// className="p-client__huddle_bottom_bar">`), none for an external guest
// when external huddles are on (`!_`, SfHq U), and HuddleBottomBarContent
// is the 48px collapsed bar while U = S || B || H: the huddle window open,
// the huddle starting or ending (isHuddleTransitionState), or just started
// with the window never having had it.

func TestDockStatesLikeSlack(t *testing.T) {
	e := newShotEnv(t, false)
	e.c.NoWindow = true // no OS window: the window's state is set by hand
	fk := huddle.NewFake(nil, t.Errorf)
	t.Cleanup(fk.Close)
	e.c.Client = fk.Caller()
	e.c.Tweak = func(o *huddle.Options) { o.Device = huddle.NewToneDevice(440) }
	t.Cleanup(e.c.Close)
	var ops op.Ops
	dp := func() int { return e.c.DockHeight(shotCtx(&ops, 1000, 200)) / shotScale }
	const collapsed, full = dockCollapsed + dockPad, dockBar + dockPad

	e.c.Start(hcChannel)
	if got := dp(); got != collapsed {
		t.Errorf("STARTING: the bar is %d dp, Slack's collapsed %d (B: isHuddleTransitionState)", got, collapsed)
	}
	for dl := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if s := e.c.Session(); s != nil && s.State().Phase == huddle.Connected {
			break
		}
		if time.Now().After(dl) {
			t.Fatal("the huddle never connected")
		}
	}
	if got := dp(); got != collapsed {
		t.Errorf("just started, the window never had it: the bar is %d dp, Slack's collapsed %d (H)", got, collapsed)
	}
	e.c.mu.Lock()
	e.c.attachWindow(e.w) // OpenWindow's
	e.c.mu.Unlock()
	if got := dp(); got != collapsed {
		t.Errorf("the window open: the bar is %d dp, Slack's collapsed %d (S)", got, collapsed)
	}
	e.c.mu.Lock()
	e.c.win = nil
	e.c.mu.Unlock()
	if got := dp(); got != full {
		t.Errorf("the window closed after it had the call: the bar is %d dp, Slack's full %d", got, full)
	}
	e.c.Leave()
	if got := dp(); got != collapsed && got != 0 {
		t.Errorf("ENDING: the bar is %d dp, Slack's collapsed %d (B)", got, collapsed)
	}
}

func TestDockHiddenForAnExternalGuestLikeSlack(t *testing.T) {
	e := newShotEnv(t, false)
	e.join(nil, nil)
	app := e.h.app
	me, ok := app.S.User(huddle.FakeSelfUser)
	if !ok {
		t.Fatal("no self user")
	}
	g := *me
	g.IsRestricted, g.RestrictedUserType = true, "external_guest"
	app.S.PutUsers([]slack.User{g})
	var ops op.Ops
	app.SetExperimentGroup(extHuddles, "on")
	if got := e.c.DockHeight(shotCtx(&ops, 1000, 200)); got != 0 {
		t.Errorf("an external guest in external huddles has a %d px bar; Slack's HuddleBottomBar draws none (SfHq U)", got)
	}
	app.SetExperimentGroup(extHuddles, "off")
	if got := e.c.DockHeight(shotCtx(&ops, 1000, 200)); got == 0 {
		t.Error("with external huddles off an external guest lost the bar")
	}
}

// An external guest has no bar, so the main window draws none, and the
// huddle window must still follow the main window's theme: the main
// window's every frame asks DockHeight first, which notes it
// (window_theme.go).
func TestExternalGuestWindowFollowsYourTheme(t *testing.T) {
	e := newShotEnv(t, false)
	e.join(nil, nil)
	app := e.h.app
	me, ok := app.S.User(huddle.FakeSelfUser)
	if !ok {
		t.Fatal("no self user")
	}
	g := *me
	g.IsRestricted, g.RestrictedUserType = true, "external_guest"
	app.S.PutUsers([]slack.User{g})
	app.SetExperimentGroup(extHuddles, "on")
	main := e.h.th
	var ops op.Ops
	frame := func() int { return e.c.DockHeight(shotCtx(&ops, 1000, 200)) }
	if h := frame(); h != 0 {
		t.Fatalf("an external guest has a %d px bar", h)
	}
	main.SetDark(!main.Dark) // you switch the mode mid-huddle
	frame()
	if wt := e.c.mainTheme(); !wt.set || wt.dark != main.Dark || wt.gen != main.Gen {
		t.Errorf("the huddle window has your theme as dark=%v, gen %d (set %v); the main window's is dark=%v, gen %d",
			wt.dark, wt.gen, wt.set, main.Dark, main.Gen)
	}
}

// HuddleBottomBarContent's W (render nMFj ~:270) is an effect on the
// huddle's state and isHuddleWindowOpen, not on the bar's drawing: it
// becomes STARTED once the window is open in the call, whether the main
// window draws or not. Clack's main window draws nothing while it is
// minimized or closed to the tray (Gio's runLoop draws only a visible,
// unminimized window), and the invite window's Join starts a huddle
// without raising it. So a huddle joined that way has its window take the
// call unseen, and once you close the window and bring Clack back, the
// bar is the full one, not H's collapsed bar.
func TestDockFullAfterAnUnseenWindowLikeSlack(t *testing.T) {
	e := newShotEnv(t, false)
	e.c.NoWindow = true // no OS window: the window's state by hand
	fk := huddle.NewFake(nil, t.Errorf)
	t.Cleanup(fk.Close)
	e.c.Client = fk.Caller()
	e.c.Tweak = func(o *huddle.Options) { o.Device = huddle.NewToneDevice(440) }
	t.Cleanup(e.c.Close)

	// Start opens the window before it joins (its goroutine's OpenWindow)
	e.c.mu.Lock()
	e.c.win = e.w
	e.c.mu.Unlock()
	e.c.Start(hcChannel)
	for dl := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if s := e.c.Session(); s != nil && s.State().Phase == huddle.Connected {
			break
		}
		if time.Now().After(dl) {
			t.Fatal("the huddle never connected")
		}
	}
	// the main window drew no frame meanwhile; you close the huddle window
	// (its DestroyEvent) and bring Clack back
	e.c.mu.Lock()
	e.c.win = nil
	e.c.mu.Unlock()
	var ops op.Ops
	if got, want := e.c.DockHeight(shotCtx(&ops, 1000, 200))/shotScale, dockBar+dockPad; got != want {
		t.Errorf("the window had the call while the main window drew nothing, then closed: the bar is %d dp, Slack's full %d (H ended when the window had the call)", got, want)
	}
}

// Karim, α.112: "should be a bar down here if i close the window". Slack's
// client shows HuddleBottomBar whenever you're in a huddle (/+fI: ts =
// getActiveHuddleReference, `tm && <div class="p-client__huddle_bottom_bar">`;
// nMFj HuddleBottomBar: `!_ && (p || u || c)`), collapsed while
// isHuddleWindowOpen and full once the window is gone. Here the huddle
// window is a real one (Xvfb on linux, the runner's desktop on Windows:
// CLACK_HUDDLE_WINDOW_TESTS=1), closed the way you close it, and the bar
// has to take its full shape at once, with the main window asked to draw it.

// invalHost counts the main window's redraws.
type invalHost struct {
	*hcHost
	n atomic.Int64
}

func (h *invalHost) Invalidate() { h.n.Add(1) }

func until(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestDockAfterHuddleWindowCloses(t *testing.T) { dockAfterHuddleWindowCloses(t, true) }

// The same with the main window drawing nothing while the huddle window
// has the call: minimized, or closed to the tray (the invite window's Join
// doesn't raise it). HuddleBottomBarContent's W became STARTED while the
// window was open in the call (an effect, not a paint: nMFj ~:270), so the
// bar the main window draws once it's back is the full one.
func TestDockAfterAnUnseenHuddleWindowCloses(t *testing.T) { dockAfterHuddleWindowCloses(t, false) }

func dockAfterHuddleWindowCloses(t *testing.T, seen bool) {
	if os.Getenv("CLACK_HUDDLE_WINDOW_TESTS") == "" {
		t.Skip("CLACK_HUDDLE_WINDOW_TESTS not set (opens a real huddle window)")
	}
	st := store.New("")
	st.PutUsers([]slack.User{
		{ID: huddle.FakeSelfUser, Name: "me", RealName: "Test Self"},
		{ID: huddle.FakeRemoteUser, Name: "remote", RealName: "Remote Example"},
	})
	st.PutConv(slack.Conversation{ID: hcChannel, Name: "huddle-test", IsChannel: true, IsMember: true, NumMembers: 2})
	app := core.New(slack.New(slack.Creds{}), st)
	if u, ok := st.User(huddle.FakeSelfUser); ok {
		app.S.Self = *u
	}
	h := &invalHost{hcHost: &hcHost{app: app, th: theme.New(false)}}
	c := New(h)
	fk := huddle.NewFake(nil, t.Errorf)
	t.Cleanup(fk.Close)
	c.Client, c.SelfID = fk.Caller(), huddle.FakeSelfUser
	c.Tweak = func(o *huddle.Options) { o.Device = huddle.NewToneDevice(440) }
	t.Cleanup(c.Close)

	c.Start(hcChannel)
	until(t, "the huddle, connected, with its window open", 20*time.Second, func() bool {
		s := c.Session()
		return s != nil && s.State().Phase == huddle.Connected && c.WindowOpen()
	})
	c.mu.Lock()
	w := c.win
	c.mu.Unlock()
	until(t, "the huddle window on screen", 10*time.Second, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.w != nil
	})
	time.Sleep(time.Second) // its first frames
	var ops op.Ops
	if seen { // the main window draws the bar meanwhile
		if got, want := c.DockHeight(shotCtx(&ops, 1000, 200)), (dockCollapsed+dockPad)*shotScale; got != want {
			t.Fatalf("with the window open the bar is %d px, want the collapsed %d", got, want)
		}
	}

	n0 := h.n.Load()
	closeHuddleWindowLikeYou(t, w)
	until(t, "the huddle window gone (isHuddleWindowOpen false)", 10*time.Second, func() bool { return !c.WindowOpen() })
	if c.Session() == nil {
		t.Fatal("closing the huddle window left the huddle")
	}
	until(t, "the main window asked to draw the bar", 5*time.Second, func() bool { return h.n.Load() > n0 })
	if got, want := c.DockHeight(shotCtx(&ops, 1000, 200)), (dockBar+dockPad)*shotScale; got != want {
		t.Fatalf("with the window closed the bar is %d px, want the full %d (main window drawing while the huddle window was open: %v)", got, want, seen)
	}
	drawn := hudStrings(hudSurface{w: 1000, h: dockBar + dockPad, draw: func(gtx C) { c.LayoutDock(gtx, h.th) }})
	for _, want := range []string{"Huddle in #huddle-test", "Leave"} {
		if !slices.Contains(drawn, want) {
			t.Fatalf("the bar after the window closed doesn't draw %q: %q", want, drawn)
		}
	}
	t.Logf("window closed: the bar is full (%d px), drew %q", c.DockHeight(shotCtx(&ops, 1000, 200)), drawn)
}
