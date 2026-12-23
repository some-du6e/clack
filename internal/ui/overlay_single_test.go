package ui

// A shortcut or menu item pressed again never stacks a second copy of its
// dialog. Synthetic data on internal/fakeslack.

import (
	"testing"
	"time"

	"gioui.org/io/key"

	"github.com/some-du6e/clack/internal/ui/popups"
)

// popupCount is the open dialogs and popovers (the async pump draws
// nothing).
func popupCount(a *App) int {
	n := 0
	for _, o := range a.overlays {
		if !o.Dismissed() && !invisible(o) && !peeking(o) && !companion(o) {
			n++
		}
	}
	return n
}

// escapeAll closes what is open, one Escape a layer.
func escapeAll(t *testing.T, e *perfEnv) {
	t.Helper()
	for range 4 {
		if popupCount(e.a) == 0 {
			return
		}
		e.press(key.NameEscape, 0)
	}
	if n := popupCount(e.a); n != 0 {
		t.Fatalf("Escape left %d popups", n)
	}
}

type dialogShortcut struct {
	name string
	key  key.Name
	mods key.Modifiers
}

func dialogShortcuts() []dialogShortcut {
	mod, shift := key.ModShortcut, key.ModShortcut|key.ModShift
	return []dialogShortcut{
		{"preferences", ",", mod},
		{"set a status", "Y", shift},
		{"downloads", "J", shift},
		{"search", "G", mod},
		{"quick switcher", "T", mod},
		{"compose", "N", mod},
		{"mark all as read", key.NameEscape, key.ModShift},
	}
}

func TestShortcutsNeverStackDialogs(t *testing.T) {
	e, _ := sectionEnv(t)
	a := e.a
	e.openChannel(dkChannel(t, a))
	e.settle(300 * time.Millisecond)

	all := append(dialogShortcuts(),
		dialogShortcut{"search toggle", "K", key.ModShortcut},
		dialogShortcut{"find", "F", key.ModShortcut},
	)
	for _, first := range dialogShortcuts() {
		escapeAll(t, e)
		e.press(first.key, first.mods)
		e.until(first.name, 10*time.Second, func() bool { return popupCount(a) == 1 })
		e.settle(200 * time.Millisecond)
		top := a.topPopup()
		_, search := top.(*popups.SearchPopover)
		for _, next := range all {
			// ⌘K and ⌘T close the search popover they're pressed over,
			// and Shift+Esc is an Escape to it
			if search && (next.key == "K" || next.key == "T" || next.key == key.NameEscape) {
				continue
			}
			for range 2 {
				e.press(next.key, next.mods)
			}
			e.settle(100 * time.Millisecond)
			if n := popupCount(a); n != 1 || a.topPopup() != top {
				t.Fatalf("%s over %s: %d popups, top %T", next.name, first.name, n, a.topPopup())
			}
		}
	}
}

// Two presses handled in one frame, before the first one's dialog is drawn.
func TestDoublePressOpensOneDialog(t *testing.T) {
	e, _ := sectionEnv(t)
	a := e.a
	for _, s := range dialogShortcuts() {
		if s.key == "T" { // a toggle: TestSearchShortcutToggles
			continue
		}
		escapeAll(t, e)
		e.key(s.key, s.mods)
		e.key(s.key, s.mods)
		e.until(s.name, 10*time.Second, func() bool { return popupCount(a) > 0 })
		e.settle(200 * time.Millisecond)
		if n := popupCount(a); n != 1 {
			t.Errorf("%s pressed twice: %d popups", s.name, n)
		}
	}
}

func TestSearchShortcutToggles(t *testing.T) {
	e, _ := sectionEnv(t)
	a := e.a
	for _, k := range []key.Name{"K", "T"} {
		for _, want := range []int{1, 0, 1, 0} {
			e.press(k, key.ModShortcut)
			e.settle(100 * time.Millisecond)
			if n := popupCount(a); n != want {
				t.Fatalf("⌘%s: %d popups, want %d", k, n, want)
			}
		}
	}
}

// The menu bar, tray and plugins call the openers themselves, past the
// shortcuts' gate.
func TestOpenersNeverStackDialogs(t *testing.T) {
	e, _ := sectionEnv(t)
	a := e.a
	for _, c := range []struct {
		name string
		open func()
	}{
		{"preferences", a.openPrefs},
		{"preferences section", func() { a.OpenPreferences("appearance") }},
		{"set a status", a.setStatusPrompt},
		{"set a status shortcut", a.openStatusFromShortcut},
		{"new channel", a.OpenCreateChannel},
		{"invite people", a.openInviteFromMenu},
		{"full history", a.openShowAllHistory},
		{"downloads", a.openDownloadsModal},
		{"start a huddle", func() { a.OpenHuddleStart("") }},
		{"switcher", a.openSwitcher},
		{"search", func() { a.openSearch("") }},
		{"search with a query", func() { a.openSearch("synthetic") }},
	} {
		escapeAll(t, e)
		c.open()
		e.until(c.name, 10*time.Second, func() bool { return popupCount(a) > 0 })
		e.settle(100 * time.Millisecond)
		c.open()
		c.open()
		e.settle(200 * time.Millisecond)
		if n := popupCount(a); n != 1 {
			t.Errorf("%s opened three times: %d popups", c.name, n)
		}
	}
}

// A second open that names a tab moves the open Preferences there; ⌘, again
// leaves it where it is.
func TestPreferencesReopenKeepsOneDialog(t *testing.T) {
	e, _ := sectionEnv(t)
	a := e.a
	e.press(",", key.ModShortcut)
	e.until("preferences", 10*time.Second, func() bool { return popupCount(a) == 1 })
	a.OpenPreferences("appearance")
	e.until("the Appearance tab", 10*time.Second, func() bool { return a.prefsDlg.section == "appearance" })
	e.press(",", key.ModShortcut)
	a.openPrefs()
	e.settle(200 * time.Millisecond)
	if n := popupCount(a); n != 1 || a.prefsDlg.section != "appearance" {
		t.Fatalf("%d popups on %q", n, a.prefsDlg.section)
	}
	escapeAll(t, e)
	e.press(",", key.ModShortcut)
	e.until("preferences again", 10*time.Second, func() bool { return popupCount(a) == 1 })
}
