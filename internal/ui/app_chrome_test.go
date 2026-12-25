package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"github.com/some-du6e/clack/internal/pluginlib"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/shortcut"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

// Karim, 2026-11-13 (macOS): "menu bar and app icon lying": the title
// said "16 new items" over an Activity badge of 25. Slack's title
// (WorkspaceDocumentTitle → DocumentTitle appBadgeCount), the Dock badge
// and the Windows taskbar overlay (getDesktopUnreads' unreadHighlights)
// are one count, getAppBadgeCount: under activity_inbox the Activity
// badge. Each platform's decision is checked: the Dock (macOS), the
// overlay (Windows) and the title (every OS).
func TestTitleDockTaskbarAgreeLikeSlack(t *testing.T) {
	e := badgeEnv(t, map[string]int{"at_user": 20, "thread_v2": 5, "message_reaction": 7})
	a := e.a
	var mu sync.Mutex
	var dock []string
	dockAnyOS = true
	oldB := dockBadge
	dockBadge = func(l string) { mu.Lock(); dock = append(dock, l); mu.Unlock() }
	t.Cleanup(func() { dockAnyOS, dockBadge = false, oldB })
	tb := fakeTaskbar(t)
	lastDock := func() string {
		mu.Lock()
		defer mu.Unlock()
		if len(dock) == 0 {
			return "<none>"
		}
		return dock[len(dock)-1]
	}
	lastOverlay := func() string {
		c := tb.take()
		if len(c) == 0 {
			return ""
		}
		return c[len(c)-1]
	}
	check := func(name string, want int) {
		t.Helper()
		var title string
		e.until(name+": the counts", 5*time.Second, func() bool {
			a.dock.set, a.dock.tbSet = false, false // set again
			a.updateDock()
			title = a.windowTitle()
			return a.desktopUnreads().Count == want
		})
		suffix := " - " + strconv.Itoa(want) + " new items - "
		if want == 1 {
			suffix = " - 1 new item - "
		}
		if want > 0 && !strings.Contains(title, suffix) || want == 0 && strings.Contains(title, "new item") {
			t.Errorf("%s: title %q, want %q in it", name, title, suffix)
		}
		if want > 0 && lastDock() != strconv.Itoa(want) {
			t.Errorf("%s: Dock badge %q, want %d", name, lastDock(), want)
		}
		if o := lastOverlay(); !strings.Contains(o, " "+strconv.Itoa(want)+" ") {
			t.Errorf("%s: taskbar overlay %q, want %d", name, o, want)
		}
	}
	// activity_inbox: the Activity badge (reactions not summed), not Home's
	check("inbox", 25)
	if n := activityBadge(e); n != 25 {
		t.Errorf("rail Activity badge %d, want 25 like the title", n)
	}
	// badge_counts_updated moves all three; DMs are in Activity by default,
	// so activity_v2's dm is in the Activity badge (and so in the app's)
	injectBadges(e, map[string]int{"at_user": 20, "thread_v2": 5, "dm": 3})
	check("inbox, new counts", 28)

	// nothing counted but something unread: the Dock's "•" (mac_ssb_bullet)
	injectBadges(e, map[string]int{})
	e.until("no activity badge", 5*time.Second, func() bool { return a.Core().ActivityBadgeCount() == 0 })
	m := a.model()
	m.HomeUnread = true
	a.dock.set = false
	a.updateDock()
	if l := lastDock(); a.desktopUnreads().Count == 0 && l != "•" {
		t.Errorf("unread, no count: Dock %q, want •", l)
	}

	// without the inbox: the unread highlights (Home's count) everywhere
	a.Core().SetExperimentGroup("activity_inbox", "off")
	e.until("the classic rail", 5*time.Second, func() bool { return !a.model().Rail.ActivityInbox })
	check("no inbox", a.model().HomeCount)
}

func renderAppMenu(items []MenuItem, depth int, b *strings.Builder) {
	for _, it := range items {
		b.WriteString(strings.Repeat("  ", depth))
		if it.Divider {
			b.WriteString("---\n")
			continue
		}
		b.WriteString(it.Label)
		if it.Disabled {
			b.WriteString(" (off)")
		}
		b.WriteString("\n")
		renderAppMenu(it.Sub, depth+1, b)
	}
}

func TestAppChrome(t *testing.T) {
	t.Run("AppMenuWinLinux", testAppMenuWinLinux)
	t.Run("AppMenuFileItems", testAppMenuFileItems)
	t.Run("AboutIsAboutClack", testAboutIsAboutClack)
	t.Run("AttentionLostCounts", testAttentionLostCounts)
}

// The Linux and Windows app menu: macMenus without AppKit's items, the
// app menu's Preferences, Sign Out and Quit in File, and Help >
// Troubleshooting with the logs, the freeze reports and Copy Diagnostics.
func testAppMenuWinLinux(t *testing.T) {
	a := New(Options{ConfigDir: t.TempDir(), NoRealtime: true,
		CheckUpdate: func(context.Context) (UpdateInfo, bool, error) { return UpdateInfo{}, false, nil }}, nil)
	var b strings.Builder
	renderAppMenu(a.appMenuItems(), 0, &b)
	got := b.String()
	var tops []string
	for _, l := range strings.Split(got, "\n") {
		if l != "" && !strings.HasPrefix(l, " ") {
			tops = append(tops, l)
		}
	}
	if w := "File|Edit|View|Go|History|Help"; strings.Join(tops, "|") != w {
		t.Errorf("menus %q, want %q\n%s", tops, w, got)
	}
	for _, want := range []string{
		"  Preferences…", "  Sign Out", "  Quit Clack",
		"  Troubleshooting\n    Show Logs in File Manager\n    Show Freeze Reports\n    Copy Diagnostics\n",
		"  Release Notes",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	for _, bad := range []string{"Services", "Hide Clack", "Cut", "Paste", "Minimize", "Toggle Full Screen", "About Clack"} {
		if strings.Contains(got, "  "+bad+"\n") {
			t.Errorf("%q is AppKit's, not in the app menu:\n%s", bad, got)
		}
	}
	// signed out: the web client's items are greyed
	if !strings.Contains(got, "New Message (off)") {
		t.Errorf("signed out, New Message isn't greyed:\n%s", got)
	}
}

// File on Linux and Windows: getFileMenuItems' New Message, New Channel,
// New Canvas (Ctrl+Shift+N) and Invite People (order 11, after the
// Workspace submenu's separator), then the app menu's Preferences; with
// Invite People left out its separator goes too.
func testAppMenuFileItems(t *testing.T) {
	a, ca, _ := fakeApp(t, nil)
	file := func() ([]MenuItem, string) {
		for _, m := range a.appMenuItems() {
			if m.Label == "File" {
				var b strings.Builder
				renderAppMenu(m.Sub, 0, &b)
				return m.Sub, b.String()
			}
		}
		t.Fatal("no File menu")
		return nil, ""
	}
	items, got := file()
	if want := "New Message\nNew Channel\nNew Canvas\n---\nInvite People\n---\nPreferences…\n"; !strings.HasPrefix(got, want) {
		t.Errorf("File:\n%s\nwant it to start:\n%s", got, want)
	}
	for _, it := range items {
		if it.Key == menuNewCanvas && it.Hint != shortcut.Format("Mod+Shift+N") {
			t.Errorf("New Canvas hint %q", it.Hint)
		}
		if (it.Key == menuNewChannel || it.Key == menuInvitePeople) && it.Hint != "" {
			t.Errorf("%s hint %q: Slack gives it no accelerator", it.Label, it.Hint)
		}
	}
	ca.SetTeamPrefs(map[string]json.RawMessage{"invites_only_admins": json.RawMessage("true")})
	if _, got := file(); !strings.HasPrefix(got, "New Message\nNew Channel\nNew Canvas\n---\nPreferences…\n") {
		t.Errorf("without Invite People:\n%s", got)
	}
}

// Plugins > About is about Clack (Karim: Taut's own blurb there was
// "so awkward"): its name and version, the README's line and its
// repository; then the credits: what makes plugins work (Clack's plugin
// compatibility layer, linking Taut and Slick, no mention or channel
// chips) and everyone who made a plugin, Jeremy and Rowan first. Each
// plugin's own "X by Y" line is on its page, not here (Karim 2026-11-13:
// "half of this stuff should go to their respecting plugins sections").
func testAboutIsAboutClack(t *testing.T) {
	if !strings.HasPrefix(aboutClack, "A fast Slack client for the desktop") || !strings.Contains(aboutClack, "<https://github.com/some-du6e/clack|") {
		t.Errorf("About's line: %q", aboutClack)
	}
	if !strings.Contains(aboutLayer, "compatibility layer") || !strings.Contains(aboutLayer, "<https://github.com/jeremy46231/taut|Taut>") ||
		!strings.Contains(aboutLayer, "<https://github.com/3kh0/slick|Slick>") {
		t.Errorf("About's credit for plugins: %q", aboutLayer)
	}
	lines := []string{aboutClack, aboutLayer}
	for _, s := range lines {
		for _, bad := range []string{"<@", "<#", "made by", "say hi", "client mod", "no Taut code"} {
			if strings.Contains(s, bad) {
				t.Errorf("%q has %q", s, bad)
			}
		}
	}
	// everyone, once, Jeremy and Rowan first, then by name
	es := []pluginlib.Entry{
		{Authors: []pluginlib.Author{{Name: "Sahil", SlackID: "U08PUHSMW4V"}, {Name: "Rowan", SlackID: "U080A3QP42C"}}},
		{Authors: []pluginlib.Author{{Name: "Jeremy", SlackID: "U06UYA5GMB5"}}, Contributors: []string{"zed"}},
		{Contributors: []string{"Ani", "rowan", "Zed"}},
	}
	more := []creditPerson{{Name: "Izie", SlackID: "U09KKMHLS15"}, {Name: "Sahil"}}
	if got := (creditResolver{}).contributors(es, more); got != "Jeremy, Rowan, Ani, Izie, Sahil, zed" {
		t.Errorf("contributors elsewhere: %q", got)
	}
	if got := (creditResolver{hc: true}).contributors(es, more); got != "<@U06UYA5GMB5|Jeremy>, <@U080A3QP42C|Rowan>, <@U01D9DWGEB0|Ani>, <@U09KKMHLS15|Izie>, <@U08PUHSMW4V|Sahil>, zed" {
		t.Errorf("contributors in the Hack Club Slack: %q", got)
	}

	a, _ := ttApp(t, t.TempDir())
	a.data.startTaut(a)
	t.Cleanup(func() { a.data.stopTaut() })
	if a.Taut() == nil {
		t.Fatal("taut didn't start")
	}
	tp := newTautPage(a)
	tp.go_("about", "")
	var b strings.Builder
	theme.DrawHook = func(s string) { b.WriteString(s + "\n") }
	defer func() { theme.DrawHook = nil }()
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(523, 600)), Now: time.Now()}
	tp.layout(gtx)
	got := b.String()
	for _, want := range []string{AppName + " " + appVersion(), "Credits"} {
		if !strings.Contains(got, want) {
			t.Errorf("About doesn't draw %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "No plugins installed") {
		t.Errorf("About still says no plugins are installed:\n%s", got)
	}
	// the contributors line About draws (mrkdwn, which DrawHook doesn't
	// see): Jeremy and Rowan first, whoever the installed plugins credit
	who := strings.Split(a.credits().contributors(nil, a.installedPeople()), ", ")
	if len(who) < 2 || !strings.Contains(who[0], "Jeremy") || !strings.Contains(who[1], "Rowan") {
		t.Errorf("About's contributors: %q", who)
	}
}

// Karim (karim-1113c, macOS): "does the app icon on mac really have to
// bounce every time you get a notif". Slack's rule: the web client's
// maybeBounceDockIcon bounces only with mac_ssb_bounce set ("long":
// dock.bounceIndefinitely, Electron's "critical"; anything else
// dock.bounceOnce, "informational"; "" never), and the macOS shell's
// SLACK_BOUNCE_DOCK skips the bounce while Do Not Disturb or a Focus is on.
func TestDockBounceLikeSlack(t *testing.T) {
	for pref, want := range map[string][2]bool{"": {false, false}, "short": {true, false}, "long": {true, true}, "once": {true, false}} {
		if b, c := dockBounceKind(pref); b != want[0] || c != want[1] {
			t.Errorf("mac_ssb_bounce %q: bounce %v critical %v, want %v", pref, b, c, want)
		}
	}
	t.Cleanup(uipref.Reset)
	dockAnyOS = true
	var bounces []bool
	dnd := false
	oldB, oldD := dockBounce, doNotDisturb
	dockBounce = func(c bool) { bounces = append(bounces, c) }
	doNotDisturb = func() bool { return dnd }
	t.Cleanup(func() { dockAnyOS, dockBounce, doNotDisturb = false, oldB, oldD })
	a := &App{}
	for _, c := range []struct {
		pref string
		dnd  bool
	}{{"", false}, {"short", false}, {"long", false}, {"short", true}, {"long", true}} {
		uipref.Set(store.Prefs{MorePrefs: store.MorePrefs{MacBounce: c.pref}})
		dnd = c.dnd
		a.bounceDock()
	}
	if !reflect.DeepEqual(bounces, []bool{false, true}) {
		t.Errorf("bounces %v, want once (short) then critical (long), none unset or under Do Not Disturb", bounces)
	}
}

// taskbarRec records the Windows taskbar calls dock.go makes, with the
// window and the system's idle time faked (taskbarAnyOS).
type taskbarRec struct {
	mu      sync.Mutex
	calls   []string
	visible bool
	idle    int
	toasts  bool
}

func (r *taskbarRec) add(f string, args ...any) {
	r.mu.Lock()
	r.calls = append(r.calls, fmt.Sprintf(f, args...))
	r.mu.Unlock()
}

func (r *taskbarRec) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.calls
	r.calls = nil
	return c
}

const testHWND = 0x1234

func fakeTaskbar(t *testing.T) *taskbarRec {
	r := &taskbarRec{visible: true, toasts: true}
	old := []any{taskbarOverlay, frameFlash, winVisible, winShowInactive, winMinimize, systemIdleTime, toastsEnabled}
	taskbarAnyOS = true
	taskbarHWNDHook = func() uintptr { return testHWND }
	taskbarOverlay = func(h uintptr, n int, desc string) error { r.add("overlay %#x %d %q", h, n, desc); return nil }
	frameFlash = func(h uintptr, on bool) { r.add("flash %#x %v", h, on) }
	winVisible = func(uintptr) bool { r.mu.Lock(); defer r.mu.Unlock(); return r.visible }
	winShowInactive = func(h uintptr) { r.add("showInactive %#x", h); r.mu.Lock(); r.visible = true; r.mu.Unlock() }
	winMinimize = func(h uintptr) { r.add("minimize %#x", h) }
	systemIdleTime = func() int { r.mu.Lock(); defer r.mu.Unlock(); return r.idle }
	toastsEnabled = func() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.toasts }
	t.Cleanup(func() {
		taskbarAnyOS, taskbarHWNDHook = false, nil
		taskbarOverlay = old[0].(func(uintptr, int, string) error)
		frameFlash = old[1].(func(uintptr, bool))
		winVisible = old[2].(func(uintptr) bool)
		winShowInactive = old[3].(func(uintptr))
		winMinimize = old[4].(func(uintptr))
		systemIdleTime = old[5].(func() int)
		toastsEnabled = old[6].(func() bool)
	})
	return r
}

// SET_BADGE_EPIC (win32 main.bundle.cjs @1171101): the overlay follows the
// summed unread highlights, set only when the count changes, cleared at 0
// with no text, set again on FOREGROUND_APP (Raise), which also stops a
// flash (rj's flashFrame(false)).
func TestTaskbarOverlayFollowsCount(t *testing.T) {
	a, _, _ := fakePrefsApp(t)
	// without activity_inbox the count is the unread highlights (Home's);
	// with it, the Activity badge (TestTitleDockTaskbarAgreeLikeSlack)
	a.Core().SetExperimentGroup("activity_inbox", "off")
	r := fakeTaskbar(t)
	m := a.model()
	m.HomeCount = 3
	a.updateDock()
	a.updateDock() // unchanged: nothing
	m.HomeCount = 120
	a.updateDock()
	m.HomeCount = 0
	a.updateDock()
	want := []string{
		`overlay 0x1234 3 "You have unread messages"`,
		`overlay 0x1234 120 "You have unread messages"`,
		`overlay 0x1234 0 "You have unread messages"`, // desktop.SetTaskbarOverlay drops the text at 0
	}
	if got := r.take(); !reflect.DeepEqual(got, want) {
		t.Fatalf("overlay calls\n%q\nwant\n%q", got, want)
	}
	a.foregrounded()
	if got, want := r.take(), []string{"flash 0x1234 false", `overlay 0x1234 0 "You have unread messages"`}; !reflect.DeepEqual(got, want) {
		t.Fatalf("FOREGROUND_APP: %q, want %q", got, want)
	}
	// a new window (Win32ViewEvent's HWND) gets the badge again
	taskbarHWNDHook = func() uintptr { return 0x99 }
	m.HomeCount = 2
	a.syncTaskbar()
	a.syncTaskbar()
	if got, want := r.take(), []string{`overlay 0x99 2 "You have unread messages"`}; !reflect.DeepEqual(got, want) {
		t.Fatalf("new window: %q, want %q", got, want)
	}
	// no window yet: nothing
	taskbarHWNDHook = func() uintptr { return 0 }
	m.HomeCount = 5
	a.updateDock()
	if got := r.take(); len(got) != 0 {
		t.Fatalf("no window: %q", got)
	}
}

// FLASH_WINDOW_ON_NOTIFICATION (@1168880) per win32.windowFlashBehavior:
// always flashes; idle (the default) flashes only after more than 20 s
// without input, first showing a window hidden to the tray inactive and
// minimized; never doesn't. A notification Windows won't show (the app's
// toasts turned off) is no NEW_NOTIFICATION, so no flash.
func TestFlashOnNotification(t *testing.T) {
	a, _, _ := fakePrefsApp(t)
	r := fakeTaskbar(t)
	a.notify = &recNotifier{}
	notify := func() []string {
		t.Helper()
		r.take()
		a.Notify("t", "b")
		time.Sleep(100 * time.Millisecond)
		drainPosted(a)
		return r.take()
	}
	if a.windowFlashBehavior() != flashIdle {
		t.Fatalf("default windowFlashBehavior %q, want idle", a.windowFlashBehavior())
	}
	r.idle = 20 // getSystemIdleTime() 20: still active
	if got := notify(); len(got) != 0 {
		t.Fatalf("idle mode, active user: %q", got)
	}
	r.idle = 21
	if got, want := notify(), []string{"flash 0x1234 true"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("idle mode, idle user: %q, want %q", got, want)
	}
	r.visible = false // hidden to the tray
	if got, want := notify(), []string{"showInactive 0x1234", "minimize 0x1234", "flash 0x1234 true"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("idle mode, hidden window: %q, want %q", got, want)
	}
	a.prefs.WindowFlashBehavior = flashAlways
	r.idle, r.visible = 0, false
	if got, want := notify(), []string{"flash 0x1234 true"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("always: %q, want %q (no revive: always never hides the window)", got, want)
	}
	r.toasts = false
	if got := notify(); len(got) != 0 {
		t.Fatalf("toasts off in Windows: %q", got)
	}
	r.toasts = true
	a.prefs.WindowFlashBehavior = flashNever
	r.idle = 100
	if got := notify(); len(got) != 0 {
		t.Fatalf("never: %q", got)
	}
}

// drainPosted runs what was posted (the UI goroutine's pending work).
func drainPosted(a *App) {
	a.mu.Lock()
	p := a.pending
	a.pending = nil
	a.mu.Unlock()
	for _, f := range p {
		f()
	}
}

// MAIN_WINDOW_CLOSE on win32 (@1149121, gP @1151399): "always" flashing
// is keepAppInTaskbar, so a close minimizes the window even with
// runFromTray off, and the first one shows the WindowFlash balloon
// instead of RunFromTray's.
func TestCloseKeepsAppInTaskbar(t *testing.T) {
	a, _, _ := fakePrefsApp(t)
	r := fakeTaskbar(t)
	hides := 0
	a.hideHook = func() bool { hides++; return true }
	tray := &fakeTray{}
	a.SetTray(tray)
	a.prefs.WindowFlashBehavior = flashAlways
	a.setRunFromTray(false)
	if !a.closeToTray() || hides != 0 {
		t.Fatalf("always flash, runFromTray off: closeToTray didn't keep the window (%d hides)", hides)
	}
	if got, want := r.take(), []string{"minimize 0x1234"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("close: %q, want %q", got, want)
	}
	want := [2]string{"Why didn’t Clack quit?", "Clack’s set to always flash when you get notifications. To change this, visit Preferences > Notifications."}
	waitFor(t, a, "the WindowFlash balloon", func() bool { return len(tray.got()) == 1 })
	if got := tray.got(); got[0] != want {
		t.Errorf("balloon %q, want %q", got[0], want)
	}
	if !a.prefs.HasExplainedWindowFlash || a.prefs.HasRunFromTray {
		t.Errorf("hasExplainedWindowFlash %v hasRunFromTray %v, want true false", a.prefs.HasExplainedWindowFlash, a.prefs.HasRunFromTray)
	}
	if !a.closeToTray() {
		t.Fatal("second close quit")
	}
	time.Sleep(50 * time.Millisecond)
	if n := len(tray.got()); n != 1 {
		t.Errorf("%d balloons after the second close, want 1", n)
	}
	// without a tray icon the minimize still keeps Clack running
	a.SetTray(nil)
	if !a.closeToTray() {
		t.Error("no tray, always flash: the close quit")
	}
	// back to idle with runFromTray off: a quit
	a.prefs.WindowFlashBehavior = flashIdle
	if a.closeToTray() {
		t.Error("idle flash, runFromTray off, no tray: the close was aborted")
	}
	a.SetTray(tray)
	if a.closeToTray() {
		t.Error("idle flash, runFromTray off: the close was aborted")
	}
	a.setRunFromTray(true)
	if !a.closeToTray() || hides != 1 {
		t.Fatalf("runFromTray on: no hide (%d hides)", hides)
	}
}

// WindowsAppearancePref (prefs-dialog b5a3ec9f): the flash radios, the
// delivery select (winrt by default, html adds the position selects), and
// none of the selects under force_native_notifications.
func TestWindowsAppearancePref(t *testing.T) {
	a, ca, _ := fakePrefsApp(t)
	winAppearanceAnyOS = true
	t.Cleanup(func() { winAppearanceAnyOS = false })
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	tail := func() []prefsDrawn {
		rows := pageRows(t, a, p, "notifications")
		for i, r := range rows {
			if r.Label == "Flash window when a notification is received" {
				return rows[i:]
			}
		}
		t.Fatalf("no Windows block in %v", rows)
		return nil
	}
	got := tail()
	want := []prefsDrawn{
		{Kind: "label", Label: "Flash window when a notification is received", Enabled: true},
		{Kind: "radio", Key: "flashwindow=never", Label: "Never", Enabled: true},
		{Kind: "radio", Key: "flashwindow=idle", Label: "When left idle", On: true, Enabled: true},
		{Kind: "radio", Key: "flashwindow=always", Label: "Always", Enabled: true},
		{Kind: "text", Label: "Deliver notifications via…", Enabled: true},
		{Kind: "select", Key: "sel.winssb_notification_method", Label: "Windows Action Center", Enabled: true},
	}
	if len(got) < len(want) || !reflect.DeepEqual(got[:len(want)], want) {
		t.Fatalf("Windows block\n%+v\nwant\n%+v", got, want)
	}
	if len(got) != len(want) {
		t.Fatalf("rows after the select: %+v", got[len(want):])
	}
	p.clicks["flashwindow=always"].Click()
	tail()
	if a.prefs.WindowFlashBehavior != flashAlways {
		t.Fatalf("windowFlashBehavior %q after Always", a.prefs.WindowFlashBehavior)
	}
	a.setDesktopSetting(func(u *prefs) { u.NotificationMethod = "html" })
	got = tail()
	var labels []string
	for _, r := range got[len(want)-1:] {
		labels = append(labels, r.Kind+":"+r.Label)
	}
	if w := []string{"select:Slack’s built-in notifications", "label:Notification position", "select:bottom-right", "label:Display", "select:same display as app"}; !reflect.DeepEqual(labels, w) {
		t.Fatalf("html: %q, want %q", labels, w)
	}
	ca.SetExperimentGroup("force_native_notifications", "on")
	got = tail()
	if len(got) != 4 {
		t.Fatalf("force_native_notifications on: %+v, want only the flash radios", got)
	}
}

// The App counts the times the viewer's attention went (AttentionLost,
// for the views that compare the attention of the frames they draw): the
// window losing the focus (a ConfigEvent, a hide to the notification
// area), and an overlay that counts opening over the focused window. A
// loss while unfocused, an overlay over an unfocused window or an
// invisible one (the popups pump) counts nothing.
func testAttentionLostCounts(t *testing.T) {
	a := &App{}
	check := func(what string, want uint64) {
		t.Helper()
		if got := a.AttentionLost(); got != want {
			t.Errorf("%s: AttentionLost %d, want %d", what, got, want)
		}
	}
	a.setFocused(true)
	check("the window focused", 0)
	a.setFocused(false)
	check("the focus lost", 1)
	a.setFocused(false)
	check("a loss while unfocused", 1)
	a.ShowOverlay(&testOverlay{})
	check("an overlay over the unfocused window", 1)
	a.overlays, a.overlayPane = nil, nil
	a.setFocused(true)
	a.ShowOverlay(&testOverlay{invisible: true})
	check("an invisible overlay", 1)
	a.ShowOverlay(&testOverlay{})
	check("an overlay over the focused window", 2)
	a.overlays, a.overlayPane = nil, nil
	a.loseFocus() // closeToTray's hide
	check("a hide to the notification area", 3)
}

// TestSlackTabViews: the primary view Slack has for a channel showing one
// of its header tabs, as plugins read it (Slick's ChatTabs comes back to
// it): a canvas or list tab's Canvas or List view in the channel's tab
// (toCanvas or toList, then inChannelTab), any other tab the channel's view
// with the tab's id (toChannelTab), Messages too once a tab was picked; ""
// (the channel as a plain navigation shows it) before. A tab link for
// "channel" (navigate's, for Messages) takes the Messages tab.
func TestSlackTabViews(t *testing.T) {
	const ch = "C0GENERAL1"
	for _, c := range []struct {
		tab    chTab
		picked bool
		want   string
	}{
		{chTab{key: "messages"}, false, ""},
		{chTab{key: "messages"}, true, `{"id":"C0GENERAL1","params":{"parentTab":"C0GENERAL1","tabId":"channel"},"viewType":"Channel"}`},
		{chTab{key: "tab:Ct0CANVAS1", typ: "canvas", fileID: "F0CANVAS1"}, true,
			`{"id":"Qp:F0CANVAS1","params":{"entityId":"Qp:F0CANVAS1","parentTab":"C0GENERAL1","tabId":"Ct0CANVAS1"},"viewType":"Canvas"}`},
		{chTab{key: "tab:Ct0LIST01", typ: "list", fileID: "F0LIST001", defaultView: "View0ALL"}, true,
			`{"id":"F0LIST001","params":{"listId":"F0LIST001","listViewId":"View0ALL","parentTab":"C0GENERAL1","tabId":"Ct0LIST01"},"viewType":"List"}`},
		{chTab{key: "tab:files", typ: "files"}, false, `{"id":"C0GENERAL1","params":{"parentTab":"C0GENERAL1","tabId":"files"},"viewType":"Channel"}`},
		{chTab{key: "tab:pins", typ: "pins"}, true, `{"id":"C0GENERAL1","params":{"parentTab":"C0GENERAL1","tabId":"pins"},"viewType":"Channel"}`},
	} {
		if got := slackTabView(ch, c.tab, c.picked); got != c.want {
			t.Errorf("%s (picked %v): %s, want %s", c.tab.key, c.picked, got, c.want)
		}
	}
	a := &App{}
	tabs := []chTab{{key: "messages"}, {key: "tab:Ct0CANVAS1"}, {key: "tab:files"}}
	for id, want := range map[string]int{"channel": 0, "Ct0CANVAS1": 1, "files": 2} {
		a.wantTabLink(ch, id)
		if i := a.takeTabLink(ch, tabs); i != want {
			t.Errorf("a tab link for %q took tab %d, want %d", id, i, want)
		}
	}
}
