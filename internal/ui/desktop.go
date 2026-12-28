package ui

import (
	"context"
	"errors"
	"log"
	"net/url"
	"runtime"
	"strings"

	"gioui.org/io/system"
	"gioui.org/widget"
)

// Desktop integration the shell exposes to cmd/clack: OS deep links, raise
// and quit (single instance, tray), and the update phases (update_ui.go
// draws them the way Slack desktop does).

// OpenURL opens a slack:// link the OS handed Clack (its URL handler, or a
// second launch forwarding its argument). It goes through Slack's
// handleDeepLink thunk, so plugins see it like an in-app link, and lands
// in the shell's deep-link handler (UIHooks.DeepLink). Safe from any
// goroutine, also before the window or the workspace is up.
func (a *App) OpenURL(uri string) {
	a.Post(func() {
		a.dispatch("handleDeepLink", map[string]any{"uri": uri},
			func(ctx context.Context, args map[string]any) (any, error) {
				u := argStr(args, "uri")
				ok := a.openDeepLink(u)
				if !ok {
					log.Printf("ui: deep link not handled: %s", linkKind(u)) // its path and query can name a workspace or a message
				}
				return ok, nil
			})
	})
}

// linkKind is what a log line says of a link: its scheme, and a slack:
// link's command, never its path or query (they can name a workspace, a
// conversation or a message).
func linkKind(u string) string {
	p, err := url.Parse(u)
	switch {
	case err != nil || p.Scheme == "":
		return "an unparsable link"
	case p.Scheme == "slack":
		if slackIDRE.MatchString(p.Host) && strings.ContainsAny(p.Host, "0123456789") {
			return "slack://" + logTag(p.Host) // a team-scoped link's host is the workspace's id (slack://T…/magic-login)
		}
		return "slack://" + p.Host
	}
	return "a " + p.Scheme + " link"
}

// foreignTeam reports a slack:// link into another workspace: team= is
// a workspace id (T…) that isn't this one's, and core doesn't know the
// conversation (jumpToMessage's "Could not find suitable target
// workspace").
func (a *App) foreignTeam(uri, ch string) bool {
	u, err := url.Parse(uri)
	c := a.Core()
	if err != nil || c == nil {
		return false
	}
	team := u.Query().Get("team")
	if team == "" || !strings.HasPrefix(team, "T") {
		return false
	}
	c.S.RLock()
	own := c.S.TeamID
	c.S.RUnlock()
	if own == "" || team == own {
		return false
	}
	if _, ok := c.S.Conv(ch); ok {
		return false
	}
	_, ok := c.S.ExtConv(ch)
	return !ok
}

// openDeepLink is the shell's slack:// handler: it navigates (or opens a
// profile) on the UI goroutine and reports whether it understood uri.
func (a *App) openDeepLink(uri string) bool {
	if act := appAction(uri); act != "" { // slack://app?action=… (tray.go)
		return a.runAppAction(act)
	}
	if ch, tab := channelTabOfLink(uri); ch != "" { // slack://channel?id=…&tab=…
		a.Post(func() { a.openChannelTab(ch, tab) })
		return true
	}
	if ch, ts, thread, latest, ok := deepLinkMessage(uri); ok { // slack://channel?id=…&message=…&thread_ts=…
		if a.foreignTeam(uri, ch) {
			return false
		}
		a.Post(func() {
			a.withVia("a deep link", func() {
				if latest {
					a.jumpLatest(ch, thread)
				} else {
					a.jumpToMessage(ch, ts, thread, false)
				}
			})
		})
		return true
	}
	if key, ok := savedForLaterLink(uri); ok { // slack://saved-for-later?item_id=… (notify_saved.go)
		a.Post(func() { a.withVia("a deep link", func() { a.openSavedKey(key) }) })
		return true
	}
	route, user, ok := deepLinkRoute(uri)
	if ok {
		a.Post(func() {
			if user != "" {
				a.OpenUserProfile(user)
			} else {
				a.withVia("a deep link", func() { a.Navigate(route) })
			}
		})
	}
	return ok
}

// Raise brings the window to the front (restoring it if minimized). Safe
// from any goroutine; it doesn't wait for a frame, which a minimized window
// may never get.
func (a *App) Raise() {
	a.perform(system.ActionRaise)
	if runtime.GOOS == "windows" || taskbarAnyOS {
		a.Post(a.foregrounded) // FOREGROUND_APP's badge, the flash stopped (dock.go)
	}
}

// Quit closes the window; Run then returns. Safe from any goroutine. It
// is Slack's QUIT_APP: app.isQuitting is set first, so the close isn't
// runFromTray's hide (runfromtray.go).
func (a *App) Quit() { a.QuitBecause("Quit") }

// QuitBecause is Quit, with why for the exit line (ExitReason): the tray
// menu's Quit, the update's restart, Windows ending the session. The
// first reason given stays. Safe from any goroutine.
func (a *App) QuitBecause(why string) {
	a.noteExit(why)
	a.quitting.Store(true)
	a.perform(system.ActionClose)
}

// endProcess is QuitBecause for a handover to another app, where a window
// that won't close mustn't leave Clack behind: the shell's Options.EndProcess
// also ends the process if the quit takes too long.
func (a *App) endProcess(why string) {
	a.noteExit(why)
	a.quitting.Store(true)
	if f := a.opts.EndProcess; f != nil {
		f(why)
		return
	}
	a.QuitBecause(why)
}

// noteExit records why Run is about to end, unless a reason is already
// recorded.
func (a *App) noteExit(why string) {
	a.exitWhy.CompareAndSwap(nil, &why)
}

// ExitReason is why Run ended (cmd/clack's exit line): the reason Quit was
// given, why a close wasn't runFromTray's hide, or the window's end.
// Call it after Run returns.
func (a *App) ExitReason() string {
	if p := a.exitWhy.Load(); p != nil {
		return *p
	}
	return "the window closed"
}

func (a *App) perform(act system.Action) {
	if w := a.winLive.Load(); w != nil && a.winEvented.Load() {
		w.Perform(act) // runs on the window's event loop
		return
	}
	// before the window's first event (Window.init still running: a
	// slack:// launch's Raise), on the UI goroutine at the next one
	a.Post(func() { a.win.Perform(act) })
}

// ---- updates ----

// UpdateInfo describes a newer Clack release.
type UpdateInfo struct {
	Tag   string // e.g. v0.3.1
	URL   string // its GitHub release page
	Notes string // GitHub release body (plain/markdown release notes)
	// Release is the shell's own description of it (cmd/clack: the
	// desktop.Release), handed back to DownloadUpdate.
	Release any
}

// ErrUpdateManual (from Options.InstallUpdate): the package opened in the
// system's installer for the user to finish; Clack keeps running.
var ErrUpdateManual = errors.New("update opened in the system installer")

// ErrUpdatePending (from Options.CheckUpdate, wrapped): a newer release
// is out but its files are still uploading. Not offered or downloaded
// yet; the loop checks again in a few minutes, and only a manual check
// says anything (gently: it's a race with the release, not a failure).
var ErrUpdatePending = errors.New("a newer version is still being published")

// updatePhase is where an update is. Slack's updateStatus (app.asar,
// dist/main.bundle.cjs: nt) has the same steps: update-available,
// downloading-update, update-downloaded, restart-to-apply.
type updatePhase int

const (
	updNone        updatePhase = iota
	updAvailable               // found, not downloaded (downloads off, or the download failed)
	updDownloading             // in the background: the menus say "Downloading Update"
	updReady                   // verified: the Help dot, "Restart to Apply Update"
	updInstalling              // after the user chose to restart
	updManual                  // the system installer is open
	updFailed                  // the install didn't work
)

type updateState struct {
	info  UpdateInfo
	phase updatePhase
	err   string
	// manual: a check the user asked for (Check now, Check for
	// Updates…) found it, so it downloads and shows even with "Check
	// for updates" off.
	manual bool
	dlErr  string             // the last download failed: why
	cancel context.CancelFunc // the running download
	// prog is the running download's progress (update_progress.go);
	// canceled the tag whose download the user canceled, which only
	// Download, Retry or a menu check starts again.
	prog     UpdateProgress
	sink     *progressSink
	canceled string
	gen      int              // counts downloads: a stopped one's late answers are dropped
	check    updateCheckState // update_check.go
	// card is Help's "Take action" card; keys its header's Keyboard
	// shortcuts button (update_ui.go); notesRow the Preferences row's
	// release notes link.
	card, keys, close, notesRow widget.Clickable
	pop                         updatePopover // the top nav button's (chrome.go)
	// dialog is the "Restart and update Clack?" dialog, box the last
	// updater message box ("You’re all good") and boxTitle its title.
	dialog   *updateDialog
	box      Overlay
	boxTitle string
	// quit closes Clack after a successful InstallUpdate (tests replace it).
	quit func()
}

// updateFound takes a check's newer release (UI goroutine). manual: the
// user asked for the check, so the banner shows whatever the settings.
func (a *App) updateFound(info UpdateInfo, manual bool) {
	u := &a.update
	if info.Tag == u.info.Tag && u.phase != updAvailable && u.phase != updNone {
		if manual {
			u.manual = true
			a.Invalidate()
		}
		return // already downloading, ready or installing this one
	}
	if u.cancel != nil {
		u.cancel()
		u.cancel = nil
	}
	same := info.Tag == u.info.Tag
	if !same {
		u.dlErr = ""
	}
	u.manual = manual || u.manual && same
	u.info, u.phase, u.err = info, updAvailable, ""
	a.startUpdateDownload(false)
	a.Invalidate()
}

// startUpdateDownload fetches the available release in the background
// (UI goroutine): when downloads are on, or force (Preferences'
// Download button).
func (a *App) startUpdateDownload(force bool) {
	u := &a.update
	if u.phase != updAvailable || a.opts.DownloadUpdate == nil {
		return
	}
	if !force && (!a.updateDownloadsOn() || a.prefs.NoUpdateCheck && !u.manual || u.canceled == u.info.Tag) {
		return
	}
	info := u.info
	ctx, cancel := context.WithCancel(context.Background())
	u.gen++
	gen := u.gen
	u.phase, u.cancel, u.prog, u.canceled = updDownloading, cancel, UpdateProgress{}, ""
	// progress reaches the UI at most every updateProgressEvery, as one
	// Post (which redraws) carrying the latest count
	every := updateProgressEvery
	if a.updProgressEvery > 0 {
		every = a.updProgressEvery
	}
	sink := newProgressSink(every, func(p UpdateProgress) {
		a.Post(func() {
			if u.gen == gen && u.phase == updDownloading {
				u.prog = p
			}
		})
	})
	u.sink = sink
	go func() {
		err := a.opts.DownloadUpdate(ctx, info, sink.report)
		sink.stop()
		a.Post(func() {
			if u.gen != gen || u.info.Tag != info.Tag || u.phase != updDownloading {
				return
			}
			u.cancel, u.sink = nil, nil
			cancel()
			if err != nil {
				log.Printf("ui: update download: %v", err)
				u.phase = updAvailable // the release page, as without downloads
				u.dlErr = err.Error()
				a.Invalidate()
				return
			}
			u.phase, u.dlErr = updReady, ""
			a.Invalidate()
		})
	}()
}

// installUpdate is the user's choice to restart into the update ("Restart
// Clack" in the update dialog, "Restart to Apply Update" in the menus,
// Preferences' "Install and restart"); otherwise a downloaded update goes
// in as Clack quits (InstallUpdateOnQuit).
func (a *App) installUpdate() {
	u := &a.update
	if u.phase != updReady && u.phase != updFailed || a.opts.InstallUpdate == nil {
		return
	}
	info := u.info
	u.phase, u.err = updInstalling, ""
	go func() {
		err := a.opts.InstallUpdate(info)
		a.Post(func() {
			switch {
			case err == nil:
				if u.quit != nil {
					u.quit()
				} else {
					a.QuitBecause("restarting to install " + info.Tag) // the helper starts the new version once Clack exits
				}
			case errors.Is(err, ErrUpdateManual):
				u.phase = updManual
				a.Toast("Finish installing " + AppName + " " + info.Tag + " in the window that opened, then restart " + AppName + ".")
			default:
				log.Printf("ui: update install: %v", err)
				u.phase, u.err = updFailed, err.Error()
				a.updateMessageBox("Couldn’t update "+AppName, u.err)
			}
			a.Invalidate()
		})
	}()
}

// InstallUpdateOnQuit installs a downloaded update the user didn't
// restart into (Options.InstallUpdateOnQuit), as Slack desktop's update
// is applied when it quits: without it, a Mac that quit and reopened
// Clack ran the build it was installed with, downloading the update anew
// every session (Karim's stayed on alpha.139 for 19 releases). Call it
// after Run returns; tag is the update it installed ("" for none).
func (a *App) InstallUpdateOnQuit() (tag string, err error) {
	u := &a.update
	f := a.opts.InstallUpdateOnQuit
	if f == nil || u.phase != updReady || u.info.Tag == "" {
		return "", nil
	}
	return u.info.Tag, f(u.info)
}

// updateChecksOn is Preferences > Clack > "Check for updates"
// (automatic checks; Check now works either way).
func (a *App) updateChecksOn() bool { return !a.prefs.NoUpdateCheck }

func (a *App) toggleUpdateChecks() {
	a.prefs.NoUpdateCheck = !a.prefs.NoUpdateCheck
	a.updatesOff.Store(a.prefs.NoUpdateCheck)
	if a.prefs.NoUpdateCheck {
		a.stopUpdateDownload()
		a.update.info, a.update.phase, a.update.manual = UpdateInfo{}, updNone, false
	}
	a.savePrefs()
}

// updateDownloadsOn is Preferences > Clack > "Download updates
// automatically" (on unless turned off).
func (a *App) updateDownloadsOn() bool { return !a.prefs.NoUpdateDownload }

func (a *App) toggleUpdateDownloads() {
	a.prefs.NoUpdateDownload = !a.prefs.NoUpdateDownload
	if a.prefs.NoUpdateDownload {
		a.stopUpdateDownload()
	} else {
		a.startUpdateDownload(false)
	}
	a.savePrefs()
}

// stopUpdateDownload cancels a running download (a finished one stays
// ready to install). The partial file stays, so the next one resumes.
func (a *App) stopUpdateDownload() {
	u := &a.update
	if u.phase == updDownloading {
		if u.cancel != nil {
			u.cancel()
			u.cancel = nil
		}
		if u.sink != nil {
			u.sink.stop()
			u.sink = nil
		}
		u.gen++ // its answer, when it comes, is for a download no one wants
		u.phase, u.prog = updAvailable, UpdateProgress{}
	}
}

// cancelUpdateDownload is the row's Cancel: the download stops and stays
// stopped for this release until the user asks again (Download, a menu
// check); the hourly check doesn't restart it.
func (a *App) cancelUpdateDownload() {
	u := &a.update
	if u.phase != updDownloading {
		return
	}
	a.stopUpdateDownload()
	u.canceled, u.dlErr = u.info.Tag, ""
}
