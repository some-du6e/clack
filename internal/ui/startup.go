package ui

import (
	"fmt"
	"time"

	"github.com/some-du6e/clack/internal/applog"
)

// The startup timeline's UI half (applog/startup.go has the format): the
// milestones only the window knows, and the re-layout count. Each frame
// until the timeline settles, startupFrame compares what the sidebar and
// the open channel drew with the frame before:
//
//   - sidebar: the rows (sections, conversations, their order and labels)
//     changed after they were painted;
//   - unreads: a painted row's unread/mention state changed;
//   - messages: a painted message row moved or resized;
//   - theme: the account theme changed after the first frame (setAcct).
//
// It settles once Slack answered (sidebar-live), the open channel's
// messages and the visible images are in, the plugins (if any) attached,
// and nothing moved for settleQuiet; or at settleTimeout.

const (
	settleQuiet   = 1500 * time.Millisecond
	settleTimeout = 60 * time.Second
)

type startupWatch struct {
	done       bool
	painted    bool
	sideGen    int
	sideSig    uint64
	unreadSig  uint64
	msgCh      string
	msgSig     uint64
	msgN       int
	lastChange time.Time
	wake       *time.Timer
	wakeReady  bool // whether wake is waiting on settleQuiet (vs settleTimeout)
	themeFinal bool // the account's prefs (cached or live) are applied
}

func (a *App) startupChange(now time.Time) { a.sw.lastChange = now }

// startupMark is applog.Mark that also counts as a change for settling.
func (a *App) startupMark(name, detail string) {
	if !applog.Marked(name) {
		applog.Mark(name, detail)
		a.sw.lastChange = time.Now()
	}
}

// FNV-1a, inline: startupFrame runs every frame until settled and must
// not allocate (the frame benchmarks count allocations).
const (
	fnvOffset = 14695981039346656037
	fnvPrime  = 1099511628211
)

func fnvStr(h uint64, s string) uint64 {
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= fnvPrime
	}
	return h
}

func fnvInt(h uint64, v int) uint64 {
	for i := 0; i < 8; i++ {
		h ^= uint64(byte(v >> (8 * i)))
		h *= fnvPrime
	}
	return h
}

// startupFrame runs at the end of every laid-out frame (UI goroutine).
func (a *App) startupFrame() {
	sw := &a.sw
	if sw.done {
		return
	}
	if applog.Settled() { // another session in this process (tests) ended it
		sw.done = true
		return
	}
	now := time.Now()
	if sw.lastChange.IsZero() {
		sw.lastChange = now
	}
	a.startupMark("first-text", "")
	if sw.themeFinal {
		if !applog.Marked("theme") {
			a.startupMark("theme", map[bool]string{true: "account", false: "default"}[a.acct.set])
		}
	}
	// the sidebar
	m := a.model()
	if a.sidebar.rowCount > 0 && len(m.Convs) > 0 {
		if !applog.Marked("sidebar") {
			a.startupMark("sidebar", fmt.Sprintf("%d rows", a.sidebar.rowCount))
		}
		if a.sidebar.gen != sw.sideGen {
			sw.sideGen = a.sidebar.gen
			h := uint64(fnvOffset)
			for _, r := range a.sidebar.rows {
				h = fnvInt(h, int(r.kind))
				h = fnvStr(h, r.key)
				h = fnvInt(h, 0)
				h = fnvStr(h, r.label)
			}
			if s := h; s != sw.sideSig {
				if sw.sideSig != 0 {
					a.relayout("sidebar")
					a.startupChange(now)
				}
				sw.sideSig = s
			}
		}
		h := uint64(fnvOffset)
		for _, r := range a.sidebar.rows {
			if r.kind != sbConv {
				continue
			}
			if c := m.Convs[r.key]; c != nil {
				h = fnvStr(h, r.key)
				if c.Unread {
					h = fnvInt(h, 1)
				}
				h = fnvInt(h, c.Mentions)
			}
		}
		if s := h; s != sw.unreadSig {
			if sw.unreadSig != 0 {
				a.relayout("unreads")
				a.startupChange(now)
			}
			sw.unreadSig = s
		}
	}
	// the open channel
	ch := a.router.Current().Channel()
	if ch != sw.msgCh { // navigated: a new list isn't a move
		sw.msgCh, sw.msgSig, sw.msgN = ch, 0, 0
	}
	if cv := a.convos[ch+"/"]; ch != "" && cv != nil {
		if l, ok := cv.list.(interface{ LayoutSig() (int, bool, uint64) }); ok {
			n, loaded, sig := l.LayoutSig()
			if n > 0 && loaded {
				if !applog.Marked("messages") {
					a.startupMark("messages", fmt.Sprintf("%d msgs", n))
				}
				if sig != sw.msgSig {
					if sw.msgSig != 0 && sw.msgN > 0 {
						a.relayout("messages")
						a.startupChange(now)
					}
					sw.msgSig, sw.msgN = sig, n
				}
			}
		}
	}
	if applog.Marked("messages") && applog.Marked("sidebar") && a.images.Pending() == 0 {
		a.startupMark("images", "")
	}
	sw.painted = true
	// settled?
	ready := applog.Marked("sidebar-live") && applog.Marked("images") && (ch == "" || applog.Marked("messages"))
	if !applog.Marked("plugins") {
		ready = false // plugins still starting (startTautAsync marks it, with or without any)
	}
	if !a.revealed() {
		ready = false // still under the cover (reveal.go)
	}
	started := a.opts.Started
	switch {
	case ready && now.Sub(sw.lastChange) >= settleQuiet:
		sw.done = true
		if sw.wake != nil {
			sw.wake.Stop()
			sw.wake = nil
		}
		applog.Settle(sw.lastChange, "quiet")
	case !started.IsZero() && now.Sub(started) > settleTimeout:
		sw.done = true
		if sw.wake != nil {
			sw.wake.Stop()
			sw.wake = nil
		}
		applog.Settle(now, "timeout")
	default: // come back when the quiet period (or timeout) would end
		if ready && !sw.wakeReady && sw.wake != nil {
			sw.wake.Stop()
			sw.wake = nil
		}
		if sw.wake == nil {
			var wait time.Duration
			if ready {
				wait = max(settleQuiet-now.Sub(sw.lastChange), time.Millisecond)
			} else if !started.IsZero() {
				wait = max(settleTimeout-now.Sub(started), time.Millisecond)
			}
			if wait > 0 {
				sw.wakeReady = ready
				sw.wake = time.AfterFunc(wait, func() {
					a.Post(func() { a.sw.wake = nil })
				})
			}
		}
	}
}

// startupTheme counts an account theme change after the first painted
// frame (the flash a cold start shows) and notes that the account's prefs
// arrived.
func (a *App) startupTheme(changed bool) {
	if a.sw.done {
		return
	}
	if changed && a.sw.painted {
		a.relayout("theme")
		a.startupChange(time.Now())
	}
}

// relayout counts a visible move: under the reveal cover nothing is
// visible, so nothing counts.
func (a *App) relayout(what string) {
	if a.revealed() {
		applog.Relayout(what)
	}
}
