package ui

import (
	"fmt"
	"image"
	"image/color"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/applog"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// The boot placeholder: Slack's client.
//
// Slack's page holds div.p-client_container_placeholder (a theme
// background, a sidebar block and a content panel; page.html's inline
// style) under div.p-client_container. client-boot's "Render Placeholder"
// hook (beforeDynamicImportsStart, renderBootPlaceholder) colours it from
// what the last session stored for the team ("Save channel sidebar and team
// switcher colors", renderComplete): the window gradient of the stored
// iaTheming (flat primary without window gradients), the sidebar block
// rgba(255,255,255,.9) (.11 for an inverted light sidebar,
// rgba(16,18,20,.6) dark) as wide as viewLayoutLastSidebarWidth, the
// content panel #fff (rgb(26,29,33) dark); with nothing stored it stays
// page.html's #bbbabb / #282828 (dark). React mounts the client over it in
// renderApp ("Render React"), after bootDataFinished ("Finish waiting for
// boot data"), or straight from the persisted store on a warm boot (every
// boot API is "nonblocking" then: core warmboot.go); inside the client the
// channel then shows its own loading state (c-channel_loading_state) until
// its history arrives.
//
// Clack draws that placeholder until its client would render the same way:
//
//   - the sidebar's data: the boot data from disk on a warm start (core
//     WarmSnapshot, Slack's persisted store), else core booted
//     (users.conversations, counts, sections, prefs, stars…: Slack's boot
//     data);
//   - the restored channel's header (tabs, bookmarks, member count), which
//     Slack's boot data carries in the channel object: on a warm start the
//     header cache's (core header_cache.go), or none if it hasn't the
//     channel (Slack renders whatever its persisted store has), else its
//     reads;
//   - on a cold start, the plugins enabled at start registered and their
//     first renders delivered: Taut patches Slack's components before its
//     first render, and those patches render synchronously with Slack's
//     React; Clack's plugins render on their own thread, so the
//     placeholder waits until their deliveries go quiet (pluginQuiet). A
//     warm start doesn't wait: the slots the plugins' trees took last
//     session stay reserved until their first trees come (slackc
//     reserve.go), so they fill space that was already there.
//
// Messages and images don't hold it (Slack shows its loading states).
// pluginCap bounds the plugin/header wait after boot. Only the real
// window (Run) draws it; tests drive App.frame directly.

const (
	pluginQuiet = 60 * time.Millisecond
	// pluginCap is how long after the data is ready (boot data and the
	// channel header) the placeholder may wait for plugins: past it the
	// client renders and late plugin output takes the slot reserved for it
	// (pluginslots.go), so nothing shifts.
	pluginCap = 100 * time.Millisecond
	// sheetsCap bounds a warm start's wait for the plugin runtimes'
	// Go-only setup (the user CSS, the Slick theme): ms when all is well.
	sheetsCap = time.Second
)

type revealState struct {
	inRun       bool
	done        bool
	doneAtomic  atomic.Bool  // true once revealFrame finished: noteDelivery stops tracking roots
	dataAt      time.Time    // boot data and the channel header in: pluginCap counts from here
	lastDeliver atomic.Int64 // unix ns of the last plugin tree delivery (taut_wire.go)
	deliveries  atomic.Int64 // plugin tree deliveries before the reveal
	roots       sync.Map     // root id -> deliveries (the reveal log line)
	wake        *time.Timer
	tag         int
	blocker     string // what the cover waited for last (the log line)
}

// revealBlocker names what the client still waits for ("" = render now).
func (a *App) revealBlocker(now time.Time) string {
	if a.login != nil || a.data == nil {
		return ""
	}
	if a.th.Shaper == nil {
		return "fonts"
	}
	b := a.data
	if b.core.SignedOut() {
		return ""
	}
	if b.booted.IsZero() && b.warmAt.IsZero() {
		return "boot data"
	}
	// On a warm start the header is the header cache's when it has the
	// channel (headerFromCache fills it with the boot data); when it
	// doesn't, the client renders without waiting for the reads, as
	// Slack's does with every boot API nonblocking.
	if ch := a.router.Current().Channel(); ch != "" && !b.tabsDone[ch] && b.warmAt.IsZero() {
		return "channel header"
	}
	if a.rv.dataAt.IsZero() {
		a.rv.dataAt = now
		applog.Mark("data-ready", "")
	}
	if !b.warmAt.IsZero() {
		// A warm start shows the last session's client at once, as
		// Slack's renders straight from its persisted store, in its
		// theme: taut.New and slick.New install the user CSS and the
		// Slick theme (Go only, ms after the start), and a client frame
		// before them would be repainted whole (sheetsCap bounds it).
		if b.tautStarting && now.Sub(a.rv.dataAt) <= sheetsCap {
			return "plugin styles"
		}
		// The plugins' chrome: when this frame drew a component last
		// session's plugins patched, outside a slot kept for its tree
		// (slackc expect.go), or they styled the page themselves, the
		// launch waits for them up to pluginCap, as a cold start does
		// (their trees and sheets would come a moment after the client).
		// Otherwise nothing of theirs is on screen yet: the slots their
		// trees took stay reserved (slackc reserve.go), and the client
		// shows now.
		if !slackc.ExpectedDrawn() && !a.prefs.PluginStyled {
			return ""
		}
	}
	if now.Sub(a.rv.dataAt) > pluginCap {
		return ""
	}
	if b.tautStarting {
		return "plugins"
	}
	if b.taut != nil && !closed(b.taut.StartDone()) {
		return "plugins"
	}
	if b.slick != nil && !closed(b.slick.StartDone()) {
		return "plugins"
	}
	if last := a.rv.lastDeliver.Load(); last != 0 && now.Sub(time.Unix(0, last)) < pluginQuiet {
		return "plugin renders"
	}
	return ""
}

func closed(c <-chan struct{}) bool {
	if c == nil {
		return false
	}
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// revealFrame runs after Run laid out the frame and reports whether the
// placeholder still covers it (then Run submits drawCover instead of the
// laid-out client). UI goroutine.
func (a *App) revealFrame() bool {
	if a.rv.done {
		return false
	}
	now := time.Now()
	blk := a.revealBlocker(now)
	if blk == "" {
		a.rv.done = true
		slackc.SetExpected(nil) // the client is up: nothing more to watch for (expect.go)
		why := "ready"
		if !a.rv.dataAt.IsZero() && now.Sub(a.rv.dataAt) > pluginCap {
			why = "cap, was waiting for " + a.rv.blocker
		}
		n, roots, busiest, most := a.rv.deliveries.Load(), 0, uint64(0), int64(0)
		a.rv.roots.Range(func(k, v any) bool {
			roots++
			if c := v.(*atomic.Int64).Load(); c > most {
				busiest, most = k.(uint64), c
			}
			return true
		})
		applog.Mark("reveal", fmt.Sprintf("%s; %d plugin deliveries from %d roots (most: root %d, %d)", why, n, roots, busiest, most))
		a.rv.doneAtomic.Store(true)
		a.rv.roots.Clear()
		a.sw.lastChange = now
		return false
	}
	if blk != a.rv.blocker {
		applog.Debugf("startup: boot placeholder, waiting for %s", blk)
		a.rv.blocker = blk
	}
	if a.rv.wake == nil { // quiet periods end without an event: look again
		a.rv.wake = time.AfterFunc(20*time.Millisecond, func() {
			a.Post(func() { a.rv.wake = nil })
		})
	}
	return true
}

// drawCover is the frame submitted while the placeholder is up: the
// placeholder alone, taking the pointer.
func (a *App) drawCover(gtx layout.Context) {
	sz := gtx.Constraints.Max
	area := clip.Rect(image.Rectangle{Max: sz}).Push(gtx.Ops)
	event.Op(gtx.Ops, &a.rv.tag)
	a.drawBootPlaceholder(gtx)
	area.Pop()
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: &a.rv.tag, Kinds: pointer.Press | pointer.Release | pointer.Move | pointer.Drag | pointer.Enter | pointer.Leave}); !ok {
			break
		}
	}
	// Windows' caption buttons are the window's, not the page's: they
	// show over the placeholder (page.html has no drag region)
	a.layoutWCO(gtx, a.wcoPlaceholderLook())
}

// drawBootPlaceholder is renderBootPlaceholder over page.html's
// .p-client_container_placeholder styles (see the comment at the top).
// Clack's window has no workspace switcher, so there's no tab-rail block:
// the sidebar starts at --tab-rail-width.
func (a *App) drawBootPlaceholder(gtx layout.Context) {
	sz := gtx.Constraints.Max
	dark := a.th.Dark
	stored := a.acct.set // ui.json's acct_theme: what the last session saved
	var side, content color.NRGBA
	if stored {
		a.grad.layout(gtx, a.th.C.ChromeA, a.th.C.ChromeB) // the stored iaTheming's window background
		switch {
		case dark:
			side = color.NRGBA{R: 16, G: 18, B: 20, A: 153} // rgba(16,18,20,0.6)
		case a.acct.t.SidebarInverted:
			side = color.NRGBA{R: 255, G: 255, B: 255, A: 28} // rgba(255,255,255,0.11)
		default:
			side = color.NRGBA{R: 255, G: 255, B: 255, A: 230} // rgba(255,255,255,0.9)
		}
		content = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
		if dark {
			content = color.NRGBA{R: 26, G: 29, B: 33, A: 255} // rgb(26, 29, 33)
		}
	} else { // nothing stored: page.html's defaults (.sk-boot-theme--dark for dark)
		bg := color.NRGBA{R: 0xbb, G: 0xba, B: 0xbb, A: 255}
		side = color.NRGBA{R: 255, G: 255, B: 255, A: 230}
		content = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
		if dark {
			bg = color.NRGBA{R: 0x28, G: 0x28, B: 0x28, A: 255}
			side = color.NRGBA{R: 16, G: 18, B: 20, A: 153}
			content = color.NRGBA{R: 0x1d, G: 0x1c, B: 0x1d, A: 255}
		}
		paint.FillShape(gtx.Ops, bg, clip.Rect{Max: sz}.Op())
	}
	rail, top, pad := gtx.Dp(theme.RailW), gtx.Dp(theme.TopNavH), gtx.Dp(theme.PanelInset)
	sw := gtx.Dp(unit.Dp(a.sidebar.width)) // viewLayoutLastSidebarWidth
	r6 := gtx.Dp(6)
	sideR := image.Rect(rail, top, rail+sw, sz.Y-pad)
	paint.FillShape(gtx.Ops, side, clip.RRect{Rect: sideR, NW: r6, SW: r6}.Op(gtx.Ops))
	contR := image.Rect(rail+sw, top, sz.X-pad, sz.Y-pad)
	if contR.Dx() > 0 && contR.Dy() > 0 {
		// box-shadow: 0 4px rgba(0,0,0,.05), 0 0 20px rgba(0,0,0,.1)
		theme.Shadow(gtx, contR, r6, gtx.Dp(20), color.NRGBA{A: 26})
		paint.FillShape(gtx.Ops, color.NRGBA{A: 13}, clip.RRect{Rect: contR.Add(image.Pt(0, gtx.Dp(4))), NE: r6, SE: r6}.Op(gtx.Ops))
		paint.FillShape(gtx.Ops, content, clip.RRect{Rect: contR, NE: r6, SE: r6}.Op(gtx.Ops))
	}
}

// revealed reports whether the window shows the real UI (always, outside Run).
func (a *App) revealed() bool { return !a.rv.inRun || a.rv.done }

// noteDelivery counts a plugin tree delivery (any goroutine).
func (a *App) noteDelivery(root uint64) {
	a.rv.lastDeliver.Store(time.Now().UnixNano())
	a.rv.deliveries.Add(1)
	if a.rv.doneAtomic.Load() {
		return
	}
	v, _ := a.rv.roots.LoadOrStore(root, new(atomic.Int64))
	v.(*atomic.Int64).Add(1)
}

// settlePluginSlots runs once plugins started: when their renders have been
// quiet for a second (at most 10 s after start), the slots kept for
// components no plugin drew are released, and the slots learned this
// session are saved for the next start (then every 30 s, as plugins are
// turned on or off). Off the UI goroutine; UI work is posted.
func (a *App) settlePluginSlots(b *backend) {
	deadline := time.Now().Add(10 * time.Second)
	select {
	case <-b.pluginsReady:
	case <-b.ctx.Done():
		return
	case <-time.After(time.Until(deadline)):
	}
	for time.Now().Before(deadline) {
		if b.ctx.Err() != nil {
			return
		}
		if last := a.rv.lastDeliver.Load(); last == 0 || time.Since(time.Unix(0, last)) > time.Second {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	var ver uint64
	save := func() {
		// what the plugins showed, for the next launch's reveal and its
		// plugins' start (prefs.PluginPatched, PluginStyled)
		if a.data == b {
			names, styled := slackc.PatchedNames(), b.pluginStyled.Load()
			if !slices.Equal(names, a.prefs.PluginPatched) || styled != a.prefs.PluginStyled {
				a.prefs.PluginPatched, a.prefs.PluginStyled = names, styled
				a.savePrefsSoon()
			}
		}
		freed := slackc.UnreserveAll()
		m, v := slackc.Learned()
		if v == ver && v != 0 && !freed {
			return
		}
		ver = v
		if !sameSlots(a.prefs.PluginSlots, m) {
			a.prefs.PluginSlots = m
			a.savePrefsSoon()
		}
		a.Invalidate()
	}
	a.Post(save)
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-b.ctx.Done():
			return
		case <-t.C:
			// Slots are learned while frames are drawn, so a window
			// that draws nothing has nothing new: check before the
			// next frame, without asking for one (postLazy).
			a.postLazy(save)
		}
	}
}

func sameSlots(a, b map[string]slackc.Insets) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
