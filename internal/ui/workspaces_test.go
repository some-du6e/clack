package ui

import (
	"encoding/json"
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/io/key"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/shortcut"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/workspaces"
)

// wsHandlers records the switcher's calls: add notifications and the keys
// switchTo was asked for.
type wsHandlers struct {
	mu       sync.Mutex
	adds     int
	switched []string
}

func (h *wsHandlers) wire(a *App, list []Workspace) {
	a.SetWorkspaceHandlers(
		func() []Workspace { return list },
		func() { h.mu.Lock(); h.adds++; h.mu.Unlock() },
		h.switch_,
	)
}

func (h *wsHandlers) switch_(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.switched = append(h.switched, id)
}

func (h *wsHandlers) switchedTo() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.switched...)
}

func (h *wsHandlers) addCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.adds
}

// menuRow finds the switcher row with key in rows (including submenu items).
func menuRow(rows []popups.MenuItem, key string) (popups.MenuItem, bool) {
	for _, r := range rows {
		if r.Key == key {
			return r, true
		}
		if sub, ok := menuRow(r.Sub, key); ok {
			return sub, true
		}
	}
	return popups.MenuItem{}, false
}

var twoWorkspaces = []Workspace{
	{ID: "T111/U1", Name: "Acme", Domain: "acme.slack.com"},
	{ID: "T222/U1", Name: "Hack Club", Domain: "hackclub.enterprise.slack.com"},
}

// cardEnv draws the sign-in card of a, which must have a login screen.
func cardEnv(t *testing.T, a *App, sz image.Point) *signInEnv {
	t.Helper()
	a.motionOverride = -1
	if a.login == nil {
		a.login = newLoginScreen()
	}
	s := &signInEnv{introEnv: newIntroEnv(t, a, sz)}
	stubBrowser(t, &s.opened)
	prevOS := loginOS
	loginOS = "linux"
	t.Cleanup(func() { loginOS = prevOS })
	a.login.rec = &s.strs
	s.run(time.Second)
	return s
}

// waitFor drains the UI's posted work until ok holds or the deadline passes.
func wsWait(t *testing.T, a *App, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		a.drain()
		time.Sleep(5 * time.Millisecond)
	}
	a.drain()
}

func TestWorkspaces(t *testing.T) {
	t.Run("WorkspaceMenuRows", testWorkspaceMenuRows)
	t.Run("WorkspaceMenuRowsWithoutHandlers", testWorkspaceMenuRowsWithoutHandlers)
	t.Run("WorkspacePickAsksCaller", testWorkspacePickAsksCaller)
	t.Run("CurrentWorkspaceIDFromMain", testCurrentWorkspaceIDFromMain)
	t.Run("SwitchFailureReturnsToCard", testSwitchFailureReturnsToCard)
	t.Run("SwitchTimesOut", testSwitchTimesOut)
	t.Run("ChoicesOnSignInCard", testChoicesOnSignInCard)
	t.Run("ChoicesAfterSessionEnd", testChoicesAfterSessionEnd)
	t.Run("ChoicesFitSmallWindow", testChoicesFitSmallWindow)
	t.Run("SwitchingCardRefusesSignIn", testSwitchingCardRefusesSignIn)
	t.Run("SwitchWorkspaceCallsSwitchAccount", testSwitchWorkspaceCallsSwitchAccount)
	t.Run("SwitchFailureSurvivesRestore", testSwitchFailureSurvivesRestore)
}

// The team menu's switcher: a "Switch workspaces" submenu holding rich Slack
// workspace rows (with icons, domains, badges, and Mod+1..9 hints) and
// "Add a workspace"; nothing without handlers or sign-in.
func testWorkspaceMenuRows(t *testing.T) {
	a := loginApp(t, func(slack.SignInInput) error { return nil })
	a.login = nil // signed in: the menu's rows
	h := &wsHandlers{}
	h.wire(a, twoWorkspaces)
	a.SetCurrentWorkspaceID(func() string { return "T111/U1" })
	a.SetBackgroundUnread("T222/U1", core.UnreadSummary{Desktop: core.DesktopUnreads{Count: 3, HasUnreads: true}})

	rows := a.workspaceMenuRows()
	if len(rows) != 1 || rows[0].Key != "switch-workspaces" || rows[0].Label != "Switch workspaces" {
		t.Fatalf("rows = %+v, want single Switch workspaces submenu", rows)
	}
	if rows[0].BadgeCount != 3 {
		t.Errorf("Switch workspaces badge = %d, want 3", rows[0].BadgeCount)
	}
	sub := rows[0].Sub
	for _, w := range twoWorkspaces {
		r, ok := menuRow(sub, "workspace-"+w.ID)
		if !ok || r.Label != w.Name || r.Widget == nil || r.Disabled {
			t.Errorf("row for %s: %+v (found %v)", w.ID, r, ok)
		}
	}
	if _, ok := menuRow(rows, "workspaces-note"); ok {
		t.Error("unexpected verbose workspaces-note row in team menu")
	}
	add, ok := menuRow(sub, "add-workspace")
	if !ok || add.Label != "Add a workspace" || add.Do == nil || add.Widget == nil {
		t.Fatalf("Add a workspace row: %+v (found %v)", add, ok)
	}
	if sub[len(sub)-1].Key != "add-workspace" {
		t.Errorf("Add a workspace isn't last: %q", sub[len(sub)-1].Key)
	}

	// Rail switcher entries carry domain, unread counts, and shortcut hints.
	entries := a.workspaceEntriesFor("T111/U1")
	if len(entries) != 2 || !entries[0].Current || entries[0].Shortcut == "" || entries[1].Mentions != 3 || entries[1].Domain != "hackclub.enterprise.slack.com" {
		t.Fatalf("entries = %+v", entries)
	}
	a.toggleWorkspaceSwitcher(image.Rect(17, 48, 53, 84))
	if !a.workspaceSwitcherOpen() {
		t.Fatal("toggleWorkspaceSwitcher did not open the rail switcher popover")
	}
	a.toggleWorkspaceSwitcher(image.Rect(17, 48, 53, 84))
	if a.workspaceSwitcherOpen() {
		t.Fatal("second toggleWorkspaceSwitcher did not close the rail switcher popover")
	}
}

func testWorkspaceMenuRowsWithoutHandlers(t *testing.T) {
	a := loginApp(t, nil)
	a.login = nil
	if rows := a.workspaceMenuRows(); len(rows) != 0 {
		t.Errorf("no handlers, no sign-in: rows %+v", rows)
	}
	a.opts.Login = func(slack.SignInInput) error { return nil }
	rows := a.workspaceMenuRows()
	if len(rows) != 1 || rows[0].Key != "add-workspace" {
		t.Errorf("sign-in without a list: rows %+v", rows)
	}
	a.SetWorkspaceHandlers(func() []Workspace { return twoWorkspaces }, nil, nil)
	if r, _ := menuRow(a.workspaceMenuRows(), "workspace-T111/U1"); !r.Disabled {
		t.Error("a workspace row without a switchTo handler isn't disabled")
	}
}

// Picking another workspace from the menu asks the caller for its key; the
// open one and an empty key ask for nothing.
func testWorkspacePickAsksCaller(t *testing.T) {
	a := loginApp(t, func(slack.SignInInput) error { return nil })
	a.login = nil
	h := &wsHandlers{}
	h.wire(a, twoWorkspaces)
	a.SetCurrentWorkspaceID(func() string { return "T111/U1" })
	r, _ := menuRow(a.workspaceMenuRows(), "workspace-T222/U1")
	r.Do()
	if r, _ := menuRow(a.workspaceMenuRows(), "workspace-T111/U1"); !r.Checked {
		t.Error("the open workspace isn't checked")
	}
	a.requestSwitch("T111/U1") // the open one: nothing
	a.requestSwitch("")
	if got := h.switchedTo(); len(got) != 1 || got[0] != "T222/U1" {
		t.Errorf("switchTo asked for %v, want [T222/U1]", got)
	}
}

// The open workspace's key comes from the caller only: a Grid session's
// key is checked on its row, the plain key of the same team and user is not,
// and with no caller key nothing is checked and Back isn't offered.
func testCurrentWorkspaceIDFromMain(t *testing.T) {
	a := loginApp(t, func(slack.SignInInput) error { return nil })
	a.login = nil
	h := &wsHandlers{}
	grid := workspaces.Key(slack.Creds{Team: "T1", EnterpriseID: "E1", UserID: "U1"})
	plain := workspaces.Key(slack.Creds{Team: "T1", UserID: "U1"})
	if grid != "E1/T1/U1" || plain != "T1/U1" {
		t.Fatalf("keys %q, %q", grid, plain)
	}
	h.wire(a, []Workspace{{ID: grid, Name: "Org"}, {ID: plain, Name: "Same team, plain"}})
	a.SetCurrentWorkspaceID(func() string { return grid })
	rows := a.workspaceMenuRows()
	if r, _ := menuRow(rows, "workspace-"+grid); !r.Checked {
		t.Error("the open Grid workspace isn't checked")
	}
	if r, _ := menuRow(rows, "workspace-"+plain); r.Checked {
		t.Error("the plain workspace of the same team and user is checked")
	}

	// no key from main: nothing checked, and adding leaves no Back
	a.SetCurrentWorkspaceID(func() string { return "" })
	if r, _ := menuRow(a.workspaceMenuRows(), "workspace-"+grid); r.Checked {
		t.Error("checked with no key from main")
	}
	a.BeginAddWorkspace()
	waitFor(t, a, "the add card", func() bool { return a.login != nil && a.login.adding })
	if a.canBackFromAdd(a.login) {
		t.Error("Back offered with no key from main")
	}
}

func TestBWorkspaces(t *testing.T) {
	t.Run("BeginAddWorkspaceShowsCard", testBeginAddWorkspaceShowsCard)
	t.Run("BackFromAddEndToEnd", testBackFromAddEndToEnd)
}

// Add workspace opens the sign-in card: the caller hears about it first and
// the card is up with empty fields.
func testBeginAddWorkspaceShowsCard(t *testing.T) {
	a := loginApp(t, func(slack.SignInInput) error { return nil })
	a.login = nil
	h := &wsHandlers{}
	h.wire(a, twoWorkspaces)
	a.BeginAddWorkspace()
	waitFor(t, a, "the add card", func() bool { return a.login != nil && a.login.adding })
	if h.addCount() != 1 {
		t.Errorf("add hook ran %d times, want 1", h.addCount())
	}
}

func TestAddWorkspace(t *testing.T) {
	t.Run("BackAsksCallerOnce", testAddWorkspaceBackAsksCallerOnce)
	t.Run("EscGoesBack", testAddWorkspaceEscGoesBack)
	t.Run("BackGuards", testAddWorkspaceBackGuards)
	t.Run("IgnoresOutsideLink", testAddWorkspaceIgnoresOutsideLink)
	t.Run("AllowsLinkAfterOpenSignIn", testAddWorkspaceAllowsLinkAfterOpenSignIn)
	t.Run("NoClipboardCheck", testAddWorkspaceNoClipboardCheck)
}

// Back, Esc and the back button go to the workspace the card came from, once.
func testAddWorkspaceBackAsksCallerOnce(t *testing.T) {
	a := loginApp(t, func(slack.SignInInput) error { return nil })
	h := &wsHandlers{}
	h.wire(a, twoWorkspaces)
	l := a.login
	l.adding, l.backTo, l.backName = true, "T111/U1", "Acme"
	s := cardEnv(t, a, image.Pt(1440, 900))
	l.back.Click()
	s.frame(time.Second / 60)
	a.drain()
	s.frame(time.Second / 60)
	if got := h.switchedTo(); len(got) != 1 || got[0] != "T111/U1" {
		t.Fatalf("Back asked switchTo for %v, want [T111/U1]", got)
	}
	a.backFromAddWorkspace()
	if got := h.switchedTo(); len(got) != 1 {
		t.Errorf("second Back asked again: %v", got)
	}
}

// Esc closes Advanced first; on the card itself it goes back.
func testAddWorkspaceEscGoesBack(t *testing.T) {
	a := loginApp(t, func(slack.SignInInput) error { return nil })
	h := &wsHandlers{}
	h.wire(a, twoWorkspaces)
	l := a.login
	l.adding, l.backTo, l.backName = true, "T111/U1", "Acme"
	l.advanced = true
	s := cardEnv(t, a, image.Pt(1440, 900))
	s.key(key.NameEscape)
	s.run(time.Second)
	if got := h.switchedTo(); len(got) != 0 || l.advanced || !l.adding {
		t.Fatalf("Esc with Advanced open: switched %v, advanced %v, adding %v", got, l.advanced, l.adding)
	}
	s.key(key.NameEscape)
	s.run(time.Second)
	if got := h.switchedTo(); len(got) != 1 || got[0] != "T111/U1" {
		t.Errorf("Esc on the card: switched %v, want [T111/U1]", got)
	}
}

// Back is not offered with nothing to return to, and a busy card ignores it.
func testAddWorkspaceBackGuards(t *testing.T) {
	a := loginApp(t, func(slack.SignInInput) error { return nil })
	h := &wsHandlers{}
	h.wire(a, twoWorkspaces)
	l := a.login
	l.adding = true // no backTo
	a.backFromAddWorkspace()
	l.backTo, l.busy = "T111/U1", true
	a.backFromAddWorkspace()
	if got := h.switchedTo(); len(got) != 0 {
		t.Errorf("guarded Back asked for %v", got)
	}
}

// End to end, on a real session: Attach opens one workspace, Add workspace
// ends it, Back reconnects it through the caller, and the caller's
// SwitchAccount attaches it. The card is gone at the end and shows
// "Opening…" in between.
func testBackFromAddEndToEnd(t *testing.T) {
	fs, cache, a := fakeWorkspaceApp(t)
	key := workspaces.Key(fs.Creds())
	a.Attach(core.New(slack.New(fs.Creds()), store.New(cache)), cache)
	a.SetCurrentWorkspaceID(func() string {
		if a.data == nil {
			return ""
		}
		return key
	})
	var switched []string
	a.SetWorkspaceHandlers(func() []Workspace { return []Workspace{{ID: key, Name: "Acme"}} }, nil, func(id string) {
		switched = append(switched, id)
		a.SwitchWorkspace(fs.Creds()) // main loads the creds, then calls this
	})
	attaches := 0
	a.SetSwitchAccount(func(c slack.Creds) {
		a.Post(func() {
			attaches++
			a.Attach(core.New(slack.New(c), store.New(cache)), cache)
		})
	})
	a.BeginAddWorkspace()
	waitFor(t, a, "the add card", func() bool { return a.login != nil && a.login.adding })
	if a.data != nil || a.login.backTo != key {
		t.Fatalf("add: session %v, backTo %q; want no session, backTo %q", a.data != nil, a.login.backTo, key)
	}
	s := cardEnv(t, a, image.Pt(1440, 900))
	s.a.login.back.Click()
	s.frame(time.Second / 60)
	if !s.drew("Opening ") || !s.drew("Clack is signing in to that workspace.") {
		t.Errorf("Back: the card doesn't say a workspace is opening: %q", s.strs)
	}
	waitFor(t, a, "Attach to end the card", func() bool { return a.data != nil })
	if a.login != nil {
		t.Errorf("Attach left the sign-in card up")
	}
	if len(switched) != 1 || switched[0] != key || attaches != 1 {
		t.Errorf("switchTo %v, SwitchAccount attaches %d; want [%s] and 1", switched, attaches, key)
	}
	if a.login != nil || a.data == nil || a.data.core == nil {
		t.Errorf("after the switch: card %v, session %v", a.login != nil, a.data != nil)
	}
}

// When the switch fails, the card says why and stays for another choice or
// a sign-in; no session is opened.
func testSwitchFailureReturnsToCard(t *testing.T) {
	a := loginApp(t, func(slack.SignInInput) error { return nil })
	a.login = nil
	const msg = "Clack couldn't open Acme. Try again, or sign in."
	a.SetWorkspaceHandlers(func() []Workspace { return twoWorkspaces }, nil, func(id string) {
		a.SwitchWorkspace(slack.Creds{Token: "xoxc-test", Team: "T111", UserID: "U1"})
	})
	a.SetSwitchAccount(func(c slack.Creds) { a.SwitchWorkspaceFailed(msg) })
	s := cardEnv(t, a, image.Pt(1440, 900))
	waitFor(t, a, "the choices", func() bool { return len(a.login.choices) == 2 })
	s.frame(time.Second / 60)
	a.login.choiceBtns[0].Click()
	s.frame(time.Second / 60)
	waitFor(t, a, "the failure", func() bool { return !a.login.switching })
	s.frame(time.Second / 60)
	if a.login == nil || a.data != nil || a.login.err != msg {
		t.Fatalf("after failure: card %v, session %v, err %q", a.login != nil, a.data != nil, a.login.err)
	}
	if !s.drew(msg) || !s.drew("Continue to Acme") {
		t.Errorf("the card doesn't show the failure and its choices: %q", s.strs)
	}
}

// A switch that never reports back gives up after switchTimeout.
func testSwitchTimesOut(t *testing.T) {
	a := loginApp(t, func(slack.SignInInput) error { return nil })
	a.login = nil
	a.SetWorkspaceHandlers(func() []Workspace { return twoWorkspaces }, nil, func(string) {})
	a.SetSwitchAccount(func(slack.Creds) {}) // main's: this one never reports back
	s := cardEnv(t, a, image.Pt(1440, 900))
	a.SwitchWorkspace(slack.Creds{Token: "xoxc-test", Team: "T111"})
	waitFor(t, a, "the card to open the workspace", func() bool { return a.login != nil && a.login.switching })
	s.frame(time.Second / 60)
	a.login.switchAt = a.login.now.Add(-switchTimeout - time.Second)
	s.frame(time.Second / 60)
	if a.login.switching || a.login.err == "" {
		t.Errorf("after the timeout: switching %v, err %q", a.login.switching, a.login.err)
	}
}

// The saved workspaces are on the sign-in card after sign-out or a session
// end, one button each. Nothing is signed in by itself: a button does it.
func testChoicesOnSignInCard(t *testing.T) {
	a := loginApp(t, func(slack.SignInInput) error { return nil })
	h := &wsHandlers{}
	h.wire(a, twoWorkspaces)
	s := cardEnv(t, a, image.Pt(1440, 900))
	if !s.drew("Continue to Acme") || !s.drew("Continue to Hack Club") {
		t.Fatalf("the card doesn't offer the saved workspaces: %q", s.strs)
	}
	s.run(3 * time.Second)
	if got := h.switchedTo(); len(got) != 0 {
		t.Fatalf("switched without a click: %v", got)
	}
	a.login.choiceBtns[1].Click()
	s.frame(time.Second / 60)
	if got := h.switchedTo(); len(got) != 1 || got[0] != "T222/U1" {
		t.Errorf("the Hack Club button asked for %v", got)
	}
	if !a.login.switching || !s.drew("Opening Hack Club") {
		t.Errorf("the card doesn't show Hack Club opening: %q", s.strs)
	}
}

// Session end: the card is rebuilt, and the saved choices come back on it.
func testChoicesAfterSessionEnd(t *testing.T) {
	a := loginApp(t, func(slack.SignInInput) error { return nil })
	a.login = nil
	h := &wsHandlers{}
	h.wire(a, twoWorkspaces)
	a.sessionEnded()
	s := cardEnv(t, a, image.Pt(1440, 900))
	if !s.drew("Continue to Acme") {
		t.Errorf("no choices after the session ended: %q", s.strs)
	}
}

// With several saved workspaces the card still fits a small window.
func testChoicesFitSmallWindow(t *testing.T) {
	a := loginApp(t, func(slack.SignInInput) error { return nil })
	var many []Workspace
	for i := 0; i < 5; i++ {
		many = append(many, Workspace{ID: "T" + string(rune('1'+i)) + "/U1", Name: "Workspace " + string(rune('A'+i))})
	}
	h := &wsHandlers{}
	h.wire(a, many)
	sz := image.Pt(800, 500)
	s := cardEnv(t, a, sz)
	if c := a.login.card; c.Empty() || !c.In(image.Rectangle{Max: sz}) {
		t.Errorf("%v: card %v doesn't fit with %d workspaces", sz, c, len(many))
	}
	if !s.drew("Continue to Workspace E") {
		t.Errorf("the last choice isn't drawn: %q", s.strs)
	}
}

// Sign-in links from outside Clack are not used while the add card is up,
// unless the card is waiting after Open Slack sign-in.
func testAddWorkspaceIgnoresOutsideLink(t *testing.T) {
	var mu sync.Mutex
	var signedIn []string
	a := loginApp(t, func(in slack.SignInInput) error {
		mu.Lock()
		defer mu.Unlock()
		signedIn = append(signedIn, in.Link)
		return nil
	})
	l := a.login
	l.adding = true
	a.SignInWithLink(testMagicLink)
	a.drain()
	time.Sleep(20 * time.Millisecond)
	a.drain()
	mu.Lock()
	defer mu.Unlock()
	if len(signedIn) != 0 {
		t.Errorf("an outside link signed in while adding: %v", signedIn)
	}
	if a.login != l || l.busy || l.link.Text() != "" {
		t.Errorf("card changed: login %v, busy %v, link %q", a.login == l, l.busy, l.link.Text())
	}
}

// After Open Slack sign-in (the card is waiting), the link that comes back
// from the browser is accepted on the add card.
func testAddWorkspaceAllowsLinkAfterOpenSignIn(t *testing.T) {
	var mu sync.Mutex
	var signedIn []string
	a := loginApp(t, func(in slack.SignInInput) error {
		mu.Lock()
		defer mu.Unlock()
		signedIn = append(signedIn, in.Link)
		return nil
	})
	l := a.login
	l.adding, l.waiting = true, true
	a.SignInWithLink(testMagicLink)
	waitFor(t, a, "the link to sign in", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(signedIn) > 0
	})
	mu.Lock()
	defer mu.Unlock()
	if len(signedIn) != 1 || signedIn[0] != testMagicLink {
		t.Errorf("link after Open Slack sign-in: signed in with %v", signedIn)
	}
}

// The window coming to the front doesn't read the clipboard for a link while
// the add card is up (unless it's waiting).
func testAddWorkspaceNoClipboardCheck(t *testing.T) {
	a := loginApp(t, nil)
	l := a.login
	l.adding = true
	a.loginWindowFocused()
	if l.clipAsk {
		t.Error("the window's focus asked for the clipboard while adding a workspace")
	}
}

// A link the user pastes on the add card still signs in.
func TestAddWorkspacePasteStillSignsIn(t *testing.T) {
	var mu sync.Mutex
	var signedIn []string
	a := loginApp(t, func(in slack.SignInInput) error {
		mu.Lock()
		defer mu.Unlock()
		signedIn = append(signedIn, in.Link)
		return nil
	})
	a.login.adding = true
	a.startLogin(slack.SignInInput{Link: testMagicLink})
	waitFor(t, a, "the pasted link to sign in", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(signedIn) > 0
	})
	mu.Lock()
	defer mu.Unlock()
	if len(signedIn) != 1 || signedIn[0] != testMagicLink {
		t.Errorf("the pasted link: signed in with %v", signedIn)
	}
}

// While a switch is opening, the card takes no sign-in.
func testSwitchingCardRefusesSignIn(t *testing.T) {
	var mu sync.Mutex
	n := 0
	a := loginApp(t, func(slack.SignInInput) error {
		mu.Lock()
		defer mu.Unlock()
		n++
		return nil
	})
	a.login.switching = true
	a.startLogin(slack.SignInInput{Link: testMagicLink})
	a.drain()
	mu.Lock()
	defer mu.Unlock()
	if n != 0 {
		t.Errorf("sign-in ran while a workspace was opening")
	}
}

// SwitchWorkspace with empty credentials shows the sign-in card, as
// switchAccount does; with credentials it reaches SwitchAccount.
func testSwitchWorkspaceCallsSwitchAccount(t *testing.T) {
	a := loginApp(t, nil)
	a.login = nil
	var mu sync.Mutex
	var got []slack.Creds
	a.opts.SwitchAccount = func(c slack.Creds) { mu.Lock(); got = append(got, c); mu.Unlock() }
	a.SwitchWorkspace(slack.Creds{Token: "xoxc-test", Team: "T222"})
	waitFor(t, a, "SwitchAccount", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got) > 0
	})
	mu.Lock()
	if len(got) != 1 || got[0].Team != "T222" {
		t.Errorf("SwitchAccount got %+v", got)
	}
	mu.Unlock()
	a.SwitchWorkspace(slack.Creds{})
	waitFor(t, a, "the sign-in card", func() bool { return a.login != nil })
}

// fakeWorkspaceApp is a fresh app on a fake Slack workspace, with its cache
// and no session open.
func fakeWorkspaceApp(t *testing.T) (*fakeslack.Server, string, *App) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	home := t.TempDir()
	cache := filepath.Join(home, "cache")
	images := imgcache.New(fs.Fetch, "", nil)
	a := New(Options{ConfigDir: home, NoRealtime: true}, images)
	t.Cleanup(func() {
		if a.data != nil {
			<-a.data.stop()
			a.data = nil
		}
	})
	sh := theme.NewShaper()
	a.th.SetShapers(sh, sh)
	a.SetLogin(func(slack.SignInInput) error { return nil })
	a.intro = nil
	return fs, cache, a
}

// A switch that fails and restores the previous session: the failure stays as
// a toast after the restoring Attach clears the card.
func testSwitchFailureSurvivesRestore(t *testing.T) {
	fs, cache, a := fakeWorkspaceApp(t)
	const msg = "Couldn't open Acme. Still signed in to Hack Club."
	a.SetWorkspaceHandlers(func() []Workspace { return twoWorkspaces }, nil, func(string) {})
	a.SetSwitchAccount(func(slack.Creds) {
		a.Post(func() {
			a.SwitchWorkspaceFailed(msg)
			a.Attach(core.New(slack.New(fs.Creds()), store.New(cache)), cache) // the previous session comes back
		})
	})
	a.login = nil
	a.SwitchWorkspace(slack.Creds{Token: "xoxc-test", Team: "T111"})
	wsWait(t, a, "the restored session and its toast", func() bool { return a.data != nil && a.toast.text == msg })
	if a.login != nil {
		t.Error("the restored session left the card up")
	}
	if a.toast.text != msg {
		t.Errorf("toast %q, want the failure after the restore", a.toast.text)
	}
}

func TestWorkspacesCases(t *testing.T) {
	t.Run("SwitchFailureToastText", testSwitchFailureToastText)
	t.Run("WorkspaceShortcutsBound", testWorkspaceShortcutsBound)
	t.Run("WorkspaceDigitsPickByPosition", testWorkspaceDigitsPickByPosition)
	t.Run("WorkspaceDigitSameAndPastEnd", testWorkspaceDigitSameAndPastEnd)
	t.Run("WorkspaceShortcutsWithoutSavedWorkspaces", testWorkspaceShortcutsWithoutSavedWorkspaces)
	t.Run("WorkspaceShortcutsWhileBusy", testWorkspaceShortcutsWhileBusy)
	t.Run("WorkspaceCycle", testWorkspaceCycle)
	t.Run("WorkspaceCycleFromUnsavedOrNoSession", testWorkspaceCycleFromUnsavedOrNoSession)
	t.Run("WorkspaceCycleSingle", testWorkspaceCycleSingle)
	t.Run("WorkspaceBracketAndSwitcherShortcuts", testWorkspaceBracketAndSwitcherShortcuts)
	t.Run("SignOutOrderOnSuccess", testSignOutOrderOnSuccess)
	t.Run("SignOutTautFailureKeepsSession", testSignOutTautFailureKeepsSession)
}

// A menu switch that fails before the session ends shows its message as a
// toast, and leaves no card.
func testSwitchFailureToastText(t *testing.T) {
	a := loginApp(t, func(slack.SignInInput) error { return nil })
	a.login = nil
	const msg = "Couldn't open Acme. Still signed in to Hack Club."
	a.SwitchWorkspaceFailed(msg)
	wsWait(t, a, "the toast", func() bool { return a.toast.text == msg })
	if a.login != nil {
		t.Error("a menu switch failure opened the card")
	}
}

// wsShortcutRig is an App with the workspace handlers wired: list is the
// saved set in the order the caller returns it, cur the open session's key,
// and got the ids requestSwitch asked switchTo for.
type wsShortcutRig struct {
	a   *App
	got []string
}

func newWsShortcutRig(list []Workspace, cur string) *wsShortcutRig {
	r := &wsShortcutRig{a: &App{}}
	r.a.SetWorkspaceHandlers(
		func() []Workspace { return list },
		nil,
		func(id string) { r.got = append(r.got, id) },
	)
	r.a.SetCurrentWorkspaceID(func() string { return cur })
	return r
}

// press runs the binding registered for name and mods, as process does
// after an exact modifier match.
func (r *wsShortcutRig) press(t *testing.T, name key.Name, mods key.Modifiers) {
	t.Helper()
	for _, b := range r.a.defaultShortcuts().list {
		if b.name == name && b.mods == mods {
			b.do(r.a)
			return
		}
	}
	t.Fatalf("no binding for %q with %v", name, mods)
}

// digit presses Mod+n.
func (r *wsShortcutRig) digit(t *testing.T, n int) {
	t.Helper()
	r.press(t, key.Name(itoa(n)), shortcut.Mod())
}

// tab presses Ctrl+Tab (back is false) or Ctrl+Shift+Tab (back is true).
func (r *wsShortcutRig) tab(t *testing.T, back bool) {
	t.Helper()
	mods := key.ModCtrl
	if back {
		mods |= key.ModShift
	}
	r.press(t, key.NameTab, mods)
}

// wsTestList returns n saved workspaces with IDs T1..Tn.
func wsTestList(n int) []Workspace {
	var out []Workspace
	for i := 1; i <= n; i++ {
		out = append(out, Workspace{ID: "T" + itoa(i), Name: "Workspace " + itoa(i)})
	}
	return out
}

func wantSwitches(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: switchTo asked for %v, want %v", what, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s: switchTo asked for %v, want %v", what, got, want)
		}
	}
}

// The bindings exist with exactly the modifiers process matches on: Mod+1..9
// and Ctrl+Tab / Ctrl+Shift+Tab, each bound once, and Mod+0 still zooms.
func testWorkspaceShortcutsBound(t *testing.T) {
	s := (&App{}).defaultShortcuts()
	count := func(name key.Name, mods key.Modifiers) int {
		n := 0
		for _, b := range s.list {
			if b.name == name && b.mods == mods {
				n++
			}
		}
		return n
	}
	for i := 1; i <= 9; i++ {
		if n := count(key.Name(itoa(i)), shortcut.Mod()); n != 1 {
			t.Errorf("Mod+%d bound %d times, want once", i, n)
		}
	}
	if n := count(key.NameTab, key.ModCtrl); n != 1 {
		t.Errorf("Ctrl+Tab bound %d times, want once", n)
	}
	if n := count(key.NameTab, key.ModCtrl|key.ModShift); n != 1 {
		t.Errorf("Ctrl+Shift+Tab bound %d times, want once", n)
	}
	if n := count("0", shortcut.Mod()); n != 1 {
		t.Errorf("Mod+0 bound %d times, want the zoom reset", n)
	}
	// nothing else claims Ctrl+Tab either way, or a plain Tab
	if n := count(key.NameTab, 0); n != 0 {
		t.Errorf("plain Tab is bound %d times", n)
	}
}

// Mod+1..9 take the first nine saved workspaces in list order.
func testWorkspaceDigitsPickByPosition(t *testing.T) {
	list := wsTestList(10)
	list = append(list[2:], list[:2]...) // T3..T10, T1, T2: the caller's order
	r := newWsShortcutRig(list, "")
	for d := 1; d <= 9; d++ {
		r.digit(t, d)
	}
	var want []string
	for _, w := range list[:9] {
		want = append(want, w.ID)
	}
	wantSwitches(t, "Mod+1..9 with ten saved", r.got, want...)
}

// The open workspace is never asked for again, and an unknown position asks
// for nothing.
func testWorkspaceDigitSameAndPastEnd(t *testing.T) {
	r := newWsShortcutRig(wsTestList(3), "T2")
	r.digit(t, 2) // already open
	r.digit(t, 4) // only three saved
	r.digit(t, 9)
	wantSwitches(t, "Mod+2 open, Mod+4 and Mod+9 past the end", r.got)

	r.digit(t, 3)
	wantSwitches(t, "Mod+3", r.got, "T3")
}

// No saved workspace (nil or empty list) or no switchTo: nothing happens and
// nothing panics.
func testWorkspaceShortcutsWithoutSavedWorkspaces(t *testing.T) {
	for _, list := range [][]Workspace{nil, {}} {
		r := newWsShortcutRig(list, "")
		r.digit(t, 1)
		r.tab(t, false)
		r.tab(t, true)
		wantSwitches(t, "no saved workspace", r.got)
	}

	r := &wsShortcutRig{a: &App{}}
	r.a.SetWorkspaceHandlers(func() []Workspace { return wsTestList(2) }, nil, nil)
	r.digit(t, 1)
	r.tab(t, false)
	wantSwitches(t, "no switchTo handler", r.got)

	// no list handler at all
	bare := &wsShortcutRig{a: &App{}}
	bare.digit(t, 1)
	bare.tab(t, false)
	wantSwitches(t, "no list handler", bare.got)
}

// While a sign-in or a switch is in progress the shortcuts ask for nothing.
func testWorkspaceShortcutsWhileBusy(t *testing.T) {
	for _, set := range []func(*loginScreen){
		func(l *loginScreen) { l.switching = true },
		func(l *loginScreen) { l.busy = true },
	} {
		r := newWsShortcutRig(wsTestList(3), "T1")
		r.a.login = newLoginScreen()
		set(r.a.login)
		r.digit(t, 2)
		r.tab(t, false)
		r.tab(t, true)
		wantSwitches(t, "while busy", r.got)
	}
}

// Ctrl+Tab goes to the next saved workspace and Ctrl+Shift+Tab to the
// previous one, wrapping at both ends.
func testWorkspaceCycle(t *testing.T) {
	list := wsTestList(3)
	cases := []struct {
		name string
		cur  string
		back bool
		want string
	}{
		{"next", "T1", false, "T2"},
		{"next from middle", "T2", false, "T3"},
		{"next wraps", "T3", false, "T1"},
		{"previous", "T2", true, "T1"},
		{"previous wraps", "T1", true, "T3"},
	}
	for _, c := range cases {
		r := newWsShortcutRig(list, c.cur)
		r.tab(t, c.back)
		wantSwitches(t, c.name, r.got, c.want)
	}

	// the caller's order, not the IDs'
	r := newWsShortcutRig([]Workspace{{ID: "T9", Name: "a"}, {ID: "T1", Name: "b"}, {ID: "T5", Name: "c"}}, "T9")
	r.tab(t, false)
	wantSwitches(t, "next from T9", r.got, "T1")
}

// With no open workspace in the list, next starts at the first and previous
// at the last. The open one is only ever a no-op through requestSwitch.
func testWorkspaceCycleFromUnsavedOrNoSession(t *testing.T) {
	list := wsTestList(3)
	for _, cur := range []string{"", "T9"} {
		r := newWsShortcutRig(list, cur)
		r.tab(t, false)
		wantSwitches(t, "next from "+cur, r.got, "T1")

		r = newWsShortcutRig(list, cur)
		r.tab(t, true)
		wantSwitches(t, "previous from "+cur, r.got, "T3")
	}
}

// One saved workspace, and it is the open one: Ctrl+Tab in either direction
// asks for nothing. With no session open, it asks for that one.
func testWorkspaceCycleSingle(t *testing.T) {
	one := wsTestList(1)
	r := newWsShortcutRig(one, "T1")
	r.tab(t, false)
	r.tab(t, true)
	wantSwitches(t, "one workspace, open", r.got)

	r = newWsShortcutRig(one, "")
	r.tab(t, false)
	wantSwitches(t, "one workspace, none open", r.got, "T1")
}

// Mod+Shift+[ / Mod+Shift+] (and shifted "{" / "}" reported on macOS) cycle
// previous / next workspace, and Mod+Shift+S toggles the workspace switcher
// popover when workspace switching is wired.
func testWorkspaceBracketAndSwitcherShortcuts(t *testing.T) {
	list := wsTestList(3)
	modShift := shortcut.Mod() | key.ModShift
	for _, c := range []struct {
		name key.Name
		want string
	}{
		{"[", "T1"},
		{"{", "T1"},
		{"]", "T3"},
		{"}", "T3"},
	} {
		r := newWsShortcutRig(list, "T2")
		r.press(t, c.name, modShift)
		wantSwitches(t, "Mod+Shift+"+string(c.name), r.got, c.want)
	}

	r := newWsShortcutRig(list, "T1")
	r.press(t, "S", modShift)
	if !r.a.workspaceSwitcherOpen() {
		t.Fatal("Mod+Shift+S did not open workspace switcher popover")
	}
	// Switching via Mod+2 closes the open switcher popover and asks for T2.
	r.digit(t, 2)
	if r.a.workspaceSwitcherOpen() {
		t.Error("switching via Mod+2 left the workspace switcher open")
	}
	wantSwitches(t, "Mod+2 while switcher open", r.got, "T2")
}

// signOutRig is an attached session on a fake workspace, with the calls
// Taut's cleanup and the stored-credentials callback make recorded.
type signOutRig struct {
	a        *App
	steps    []string // in order: "taut", "stored"
	tautErr  error
	storeErr error
	tautCred slack.Creds
	savedDir string // the folder the offline edit was asked for
	savedErr error
}

func newSignOutRig(t *testing.T, withTaut bool) *signOutRig {
	t.Helper()
	fs, cache, a := fakeWorkspaceApp(t)
	r := &signOutRig{a: a}
	a.Attach(core.New(slack.New(fs.Creds()), store.New(cache)), cache)
	if withTaut {
		dir := t.TempDir()
		tt, err := taut.New(taut.Options{App: a.Core(), Dir: dir, CredsPath: filepath.Join(dir, "creds.json")})
		if err != nil {
			t.Fatalf("taut.New: %v", err)
		}
		a.data.taut = tt
	}
	prev := tautForget
	tautForget = func(_ *taut.Taut, c slack.Creds) error {
		r.steps = append(r.steps, "taut")
		r.tautCred = c
		return r.tautErr
	}
	t.Cleanup(func() { tautForget = prev })
	prevSaved := tautForgetSaved
	tautForgetSaved = func(dir string, _ slack.Creds) error {
		r.steps = append(r.steps, "saved")
		r.savedDir = dir
		return r.savedErr
	}
	t.Cleanup(func() { tautForgetSaved = prevSaved })
	a.opts.SignOut = func() error {
		r.steps = append(r.steps, "stored")
		return r.storeErr
	}
	return r
}

// signOutFailed is a failed sign-out's toast. It claims no signed-in state.
const signOutFailed = "Couldn't finish signing out. Try again."

// Success: Taut's copy goes first, then the stored credentials, then the
// session is torn down and the sign-in card shows.
func testSignOutOrderOnSuccess(t *testing.T) {
	r := newSignOutRig(t, true)
	fsCreds := r.a.Core().C.Creds
	r.a.signOut()
	if len(r.steps) != 2 || r.steps[0] != "taut" || r.steps[1] != "stored" {
		t.Fatalf("steps %v, want [taut stored]", r.steps)
	}
	if r.tautCred.Team != fsCreds.Team || r.tautCred.UserID != fsCreds.UserID {
		t.Errorf("Taut forgot %+v, the open workspace is %+v", r.tautCred, fsCreds)
	}
	if r.a.data != nil || r.a.login == nil {
		t.Errorf("signed out: session %v, card %v", r.a.data != nil, r.a.login != nil)
	}
}

// Taut's copy fails: nothing is forgotten, the session stays open, and the
// sign-in card isn't shown.
func testSignOutTautFailureKeepsSession(t *testing.T) {
	r := newSignOutRig(t, true)
	r.tautErr = errors.New("disk full")
	r.a.signOut()
	if len(r.steps) != 1 || r.steps[0] != "taut" {
		t.Errorf("steps %v, want only the Taut step", r.steps)
	}
	if r.a.data == nil || r.a.login != nil {
		t.Errorf("after a Taut failure: session %v, card %v; want the session kept", r.a.data != nil, r.a.login != nil)
	}
	if got := r.a.toast.text; got != signOutFailed {
		t.Errorf("Taut failure toast %q, want %q", got, signOutFailed)
	}
}

func TestSignOut(t *testing.T) {
	t.Run("StoreFailureKeepsSession", testSignOutStoreFailureKeepsSession)
	t.Run("WithoutTaut", testSignOutWithoutTaut)
	t.Run("RuntimeAbsentEditsOffline", testSignOutRuntimeAbsentEditsOffline)
	t.Run("RefusesWhileTautStarts", testSignOutRefusesWhileTautStarts)
	t.Run("RefusesWhileTautCloses", testSignOutRefusesWhileTautCloses)
	t.Run("OfflineFailureKeepsSession", testSignOutOfflineFailureKeepsSession)
	t.Run("OfflineRemovesOnlyThisWorkspace", testSignOutOfflineRemovesOnlyThisWorkspace)
}

// The stored credentials can't be forgotten: the session stays open. A later
// retry works.
func testSignOutStoreFailureKeepsSession(t *testing.T) {
	r := newSignOutRig(t, true)
	r.storeErr = errors.New("locked")
	r.a.signOut()
	if r.a.data == nil || r.a.login != nil {
		t.Fatalf("after a store failure: session %v, card %v; want the session kept", r.a.data != nil, r.a.login != nil)
	}
	if got := r.a.toast.text; got != signOutFailed {
		t.Errorf("stored-credentials failure toast %q, want %q", got, signOutFailed)
	}
	r.storeErr = nil
	r.a.signOut()
	if r.a.data != nil || r.a.login == nil {
		t.Errorf("retry: session %v, card %v; want signed out", r.a.data != nil, r.a.login != nil)
	}
}

// Taut isn't running (it failed to start): sign-out still forgets the
// stored credentials and tears down, and Taut's step is skipped.
func testSignOutWithoutTaut(t *testing.T) {
	r := newSignOutRig(t, false)
	r.a.signOut()
	if len(r.steps) != 2 || r.steps[0] != "saved" || r.steps[1] != "stored" {
		t.Errorf("steps %v, want [saved stored]", r.steps)
	}
	if r.savedDir != "" {
		t.Errorf("offline folder %q, want \"\" (Taut's default)", r.savedDir)
	}
	if r.a.data != nil {
		t.Error("session still open after sign-out")
	}
}

// No runtime, nothing starting or closing: the saved copy is edited offline,
// in the inert folder's taut dir (the normal app: Taut's default, "").
func testSignOutRuntimeAbsentEditsOffline(t *testing.T) {
	r := newSignOutRig(t, false)
	dir := t.TempDir()
	r.a.inert, r.a.opts.ConfigDir = true, dir
	r.a.signOut()
	if len(r.steps) != 2 || r.steps[0] != "saved" || r.steps[1] != "stored" {
		t.Fatalf("steps %v, want [saved stored]", r.steps)
	}
	if want := filepath.Join(dir, "taut"); r.savedDir != want {
		t.Errorf("offline folder %q, want %q", r.savedDir, want)
	}
	if r.a.data != nil {
		t.Error("session still open after sign-out")
	}
}

// Taut still starting (its runtime may be built and write back): no offline
// edit, no stored-credentials step, and the session stays.
func testSignOutRefusesWhileTautStarts(t *testing.T) {
	r := newSignOutRig(t, false)
	r.a.data.tautStarting = true
	r.a.signOut()
	if len(r.steps) != 0 {
		t.Errorf("steps %v, want none while Taut starts", r.steps)
	}
	if r.a.data == nil || r.a.login != nil {
		t.Errorf("session %v, card %v; want the session kept", r.a.data != nil, r.a.login != nil)
	}
}

// A detached runtime still closing (counted until closeTaut returns): same
// refusal.
func testSignOutRefusesWhileTautCloses(t *testing.T) {
	r := newSignOutRig(t, false)
	tautClosing.Add(1)
	defer tautClosing.Add(-1)
	r.a.signOut()
	if len(r.steps) != 0 {
		t.Errorf("steps %v, want none while a runtime closes", r.steps)
	}
	if r.a.data == nil {
		t.Error("session torn down while a runtime was closing")
	}
}

// The offline edit fails: nothing is forgotten, the session stays.
func testSignOutOfflineFailureKeepsSession(t *testing.T) {
	r := newSignOutRig(t, false)
	r.savedErr = errors.New("taut: secrets.json is unreadable")
	r.a.signOut()
	if len(r.steps) != 1 || r.steps[0] != "saved" {
		t.Errorf("steps %v, want only the offline step", r.steps)
	}
	if r.a.data == nil || r.a.login != nil {
		t.Errorf("session %v, card %v; want the session kept", r.a.data != nil, r.a.login != nil)
	}
}

// The real offline edit on disk, no runtime: this workspace's saved account
// goes, the other workspace's entry and the other secrets stay byte for byte.
func testSignOutOfflineRemovesOnlyThisWorkspace(t *testing.T) {
	fs, cache, a := fakeWorkspaceApp(t)
	dir := t.TempDir()
	a.inert, a.opts.ConfigDir = true, dir
	sdir := filepath.Join(dir, "taut")
	if err := os.MkdirAll(sdir, 0o700); err != nil {
		t.Fatal(err)
	}
	creds := fs.Creds()
	key := workspaces.Key(creds)
	accounts := map[string]any{
		key:     map[string]any{"userId": creds.UserID, "teamId": creds.Team, "xoxd": "xoxd-secret", "clackCreds": creds},
		"T9/U9": map[string]any{"userId": "U9", "teamId": "T9", "xoxd": "xoxd-keep", "clackCreds": slack.Creds{Team: "T9", UserID: "U9", Token: "keep"}},
	}
	raw, _ := json.Marshal(accounts)
	secrets := map[string]string{"accounts": string(raw), "other": "untouched"}
	b, _ := json.Marshal(secrets)
	path := filepath.Join(sdir, "secrets.json")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	a.Attach(core.New(slack.New(creds), store.New(cache)), cache)
	a.signOut()
	if a.data != nil {
		t.Fatal("session still open after sign-out")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "xoxd-secret") {
		t.Error("this workspace's saved secret is still on disk")
	}
	var after map[string]string
	if err := json.Unmarshal(got, &after); err != nil {
		t.Fatal(err)
	}
	if after["other"] != "untouched" {
		t.Errorf("other secret changed: %q", after["other"])
	}
	var accs map[string]json.RawMessage
	if err := json.Unmarshal([]byte(after["accounts"]), &accs); err != nil {
		t.Fatal(err)
	}
	if _, ok := accs[key]; ok {
		t.Errorf("this workspace's entry %q is still saved", key)
	}
	if _, ok := accs["T9/U9"]; !ok || !strings.Contains(after["accounts"], "xoxd-keep") {
		t.Error("the other workspace's entry was lost")
	}
}
