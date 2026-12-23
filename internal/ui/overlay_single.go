package ui

import (
	"slices"

	"github.com/some-du6e/clack/internal/ui/popups"
)

// One of each dialog. A click can't reach an opener under a dialog's scrim,
// but the macOS menu bar, plugins and two key presses in one frame can.

// The dialogs showOnce keeps single.
const (
	singlePrefs         = "prefs"
	singleStatus        = "status"
	singleCreateChannel = "create-channel"
	singleInvite        = "invite"
	singleHistory       = "history"
	singleDownloads     = "downloads"
	singleHuddleStart   = "huddle-start"
	singleCSS           = "custom-css"
)

// overlayUp reports o still open on the stack.
func (a *App) overlayUp(o Overlay) bool {
	return o != nil && slices.Contains(a.overlays, o) && !o.Dismissed()
}

// singleUp reports the dialog key already open.
func (a *App) singleUp(key string) bool { return a.overlayUp(a.singles[key]) }

// setSingle records o as the open dialog key.
func (a *App) setSingle(key string, o Overlay) {
	if a.singles == nil {
		a.singles = map[string]Overlay{}
	}
	a.singles[key] = o
}

// pruneSingles lets go of the closed dialogs (layoutOverlays).
func (a *App) pruneSingles() {
	for key, o := range a.singles {
		if !a.overlayUp(o) {
			delete(a.singles, key)
			if key == singlePrefs {
				a.prefsDlg = nil
			}
		}
	}
}

// showOnce shows mk's dialog unless key's is already open.
func (a *App) showOnce(key string, mk func() Overlay) {
	if a.singleUp(key) {
		return
	}
	o := mk()
	a.setSingle(key, o)
	a.ShowOverlay(o)
}

// searchPopoverAt is the stack index of the open search popover or quick
// switcher, -1 when neither is up.
func (a *App) searchPopoverAt() int {
	for i := len(a.overlays) - 1; i >= 0; i-- {
		if p, ok := a.overlays[i].(*popups.SearchPopover); ok && !p.Dismissed() {
			return i
		}
	}
	return -1
}

// ---- shortcuts over an open dialog or popover ----

// shortcutOver says when a global binding still fires with a dialog or
// popover open. Slack ignores its key commands then (their ignoreIf is
// !isUserAttentionOnChat), which is what keeps a second ⌘, from stacking a
// second Preferences.
type shortcutOver uint8

const (
	overNothing    shortcutOver = iota // not over any
	overAny                            // Esc, zoom, Back and Forward, huddle
	overSearch                         // ⌘K, ⌘T: over the switcher, to close it
	overWorkspaces                     // the workspace keys: over their switcher
)

// topPopup is the topmost open dialog or popover (nil: none). Hover peeks,
// the async pump and a dialog's companions are neither.
func (a *App) topPopup() Overlay {
	for i := len(a.overlays) - 1; i >= 0; i-- {
		if o := a.overlays[i]; !o.Dismissed() && !invisible(o) && !peeking(o) && !companion(o) {
			return o
		}
	}
	return nil
}

// shortcutAllowed reports whether a binding fires over what is open now.
func (a *App) shortcutAllowed(over shortcutOver) bool {
	if over == overAny {
		return true
	}
	top := a.topPopup()
	switch {
	case top == nil:
		return true
	case over == overSearch:
		_, ok := top.(*popups.SearchPopover)
		return ok
	case over == overWorkspaces:
		return a.workspaceSwitcherOpen() && top == Overlay(a.ws.switcher)
	}
	return false
}
