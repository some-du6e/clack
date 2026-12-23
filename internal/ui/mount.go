package ui

import (
	"image"
	"image/color"

	"gioui.org/io/event"
	"gioui.org/layout"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Mount points for the feature packages. Each returns a placeholder until the
// owning package is merged into the ui branch; mount_features.go (added at
// merge time) replaces these via the factory variables.
var (
	mkChannelView func(a *App, ch string) View
	mkThreadView  func(a *App, ch, ts string) View
	mkComposer    func(a *App, ch, ts string) View
	mkDetails     func(a *App, ch string) View
	mkProfile     func(a *App, user string) View
	mkPage        func(a *App, r Route) View
	// installHooks sets feature packages' callback hooks (once, in Run).
	installHooks func(a *App)
	// onWindow runs once the window exists; onEvent sees every window event.
	onWindow func(a *App)
	onEvent  func(e event.Event)
	mkModal  func(a *App, title string, body layout.Widget, done func()) Overlay
	// mkPrefsModal is Slack's Preferences dialog frame: 800 wide, 76px
	// header, no footer, a full-width body that draws its own columns.
	mkPrefsModal func(a *App, title string, body layout.Widget, done func()) Overlay
	// mkEditComposer opens an edit composer for one of the viewer's messages.
	// inThread: it opens in a thread (the processor's inThread).
	mkEditComposer func(a *App, m core.Message, inThread bool, onDone func()) composerView
)

func (a *App) mountChannel(ch string) View {
	if mkChannelView != nil {
		return mkChannelView(a, ch)
	}
	return &placeholder{a: a, text: "Messages (ui-messages)"}
}

// mountThread is the secondary-pane thread: the thread list with its
// composer, on a floating card.
func (a *App) mountThread(ch, ts string) View {
	if c := a.convos[ch+"/"+ts]; c != nil {
		c.inputShown = false // a new pane: its input row mounts again (thread_focus_input.go)
	}
	return &threadPane{a: a, ch: ch, ts: ts}
}

func (a *App) mountThreadList(ch, ts string) View {
	if mkThreadView != nil {
		return mkThreadView(a, ch, ts)
	}
	return &paneStub{a: a, title: "Thread", text: "Thread view (ui-messages)"}
}

func (a *App) mountComposer(ch, ts string) View {
	if mkComposer != nil {
		return mkComposer(a, ch, ts)
	}
	return &composerStub{a: a}
}

func (a *App) mountDetails(ch string) View {
	if mkDetails != nil {
		return mkDetails(a, ch)
	}
	return &paneStub{a: a, title: "Details", text: "Channel details (ui-views)"}
}

func (a *App) mountProfile(user string) View {
	if mkProfile != nil {
		return mkProfile(a, user)
	}
	return &paneStub{a: a, title: "Profile", text: "Profile (ui-popups)"}
}

func (a *App) layoutPage(gtx layout.Context, r Route) layout.Dimensions {
	if r == "" {
		return layout.Dimensions{Size: gtx.Constraints.Max}
	}
	v := a.view(r, func() View {
		if mkPage != nil {
			if v := mkPage(a, r); v != nil {
				return v
			}
		}
		return &paneStub{a: a, title: pageTitle(r), text: "(ui-views)"}
	})
	if s, ok := v.(bbmSplitView); ok && a.bbmOn() {
		// Simplified layout mode: the tab's list (Slack's sidebar view) or
		// what was picked in it, one at a time (bbm.go)
		if a.bbm.cont == bbmSidebar {
			return s.LayoutList(gtx)
		}
		return s.LayoutPane(gtx)
	}
	return v.Layout(gtx)
}

// bbmSplitView is a page that draws a list beside a pane (DMs, Files):
// the simplified layout draws them one at a time.
type bbmSplitView interface {
	LayoutList(gtx layout.Context) layout.Dimensions
	LayoutPane(gtx layout.Context) layout.Dimensions
}

// ---- placeholders ----

type placeholder struct {
	a    *App
	text string
}

func (p *placeholder) Layout(gtx layout.Context) layout.Dimensions {
	sz := gtx.Constraints.Max
	c := &p.a.th.C
	tw := p.a.th.Measure(gtx, 15, theme.Regular, p.text)
	at(gtx, image.Pt((sz.X-tw)/2, sz.Y/2-gtx.Dp(11)), image.Pt(tw+2, gtx.Dp(22)), func(gtx layout.Context) layout.Dimensions {
		return p.a.th.Label(gtx, 15, theme.Regular, c.FgSubtle, p.text)
	})
	return layout.Dimensions{Size: sz}
}

// paneStub is a titled pane (secondary pane or page) placeholder.
type paneStub struct {
	a           *App
	title, text string
}

func (p *paneStub) Layout(gtx layout.Context) layout.Dimensions {
	sz := gtx.Constraints.Max
	c := &p.a.th.C
	hh := gtx.Dp(theme.HeaderH)
	at(gtx, image.Pt(gtx.Dp(20), 0), image.Pt(sz.X-gtx.Dp(60), hh), func(gtx layout.Context) layout.Dimensions {
		return vcenter(gtx, hh, func(gtx layout.Context) layout.Dimensions {
			return p.a.th.Label(gtx, 18, theme.Black, c.Fg, p.title)
		})
	})
	theme.Fill(gtx, image.Rect(0, hh-gtx.Dp(1), sz.X, hh), c.Border)
	ph := &placeholder{a: p.a, text: p.text}
	atExact(gtx, image.Pt(0, hh), image.Pt(sz.X, sz.Y-hh), ph.Layout)
	return layout.Dimensions{Size: sz}
}

// composerStub reserves the composer's space with Slack's outline.
type composerStub struct{ a *App }

func (s *composerStub) SetOrigin(image.Point) {}
func (s *composerStub) SetOnEditLast(func())  {}
func (s *composerStub) Done() bool            { return false }
func (s *composerStub) Focus()                {}
func (s *composerStub) Close()                {}

func (s *composerStub) Layout(gtx layout.Context) layout.Dimensions {
	w := gtx.Constraints.Max.X
	c := &s.a.th.C
	h := gtx.Dp(118) + gtx.Dp(20)
	r := image.Rect(gtx.Dp(20), 0, w-gtx.Dp(20), gtx.Dp(118))
	theme.Border(gtx, r, gtx.Dp(8), gtx.Dp(1), c.BorderStrong)
	at(gtx, image.Pt(r.Min.X+gtx.Dp(12), gtx.Dp(48)), image.Pt(r.Dx(), gtx.Dp(22)), func(gtx layout.Context) layout.Dimensions {
		return s.a.th.Label(gtx, 15, theme.Regular, c.FgSubtle, "Message")
	})
	return layout.Dimensions{Size: image.Pt(w, h)}
}

// ---- actions that open popups (wired to ui-popups when merged) ----

var (
	mkTeamMenu    func(a *App, anchor image.Point) Overlay
	mkUserMenu    func(a *App, anchor image.Point) Overlay
	mkChannelMenu func(a *App, anchor image.Point, ch string) Overlay
	mkStatusModal func(a *App, fromShortcut bool) Overlay
	mkSwitcher    func(a *App) Overlay
	mkSearch      func(a *App, query string) Overlay
	mkMenu        func(a *App, anchor image.Point, items []MenuItem) Overlay
	mkEmojiPicker func(a *App, anchor image.Point, onPick func(string)) Overlay
)

// MenuItem is a generic menu entry the shell builds (team, channel, more,
// history menus).
type MenuItem struct {
	Key      string // Slack's template key / data-qa ("" derives one from the label)
	Label    string
	Icon     string
	Hint     string // shortcut text on the right
	Subtitle string // second line under the label (the rail's More menu)
	Right    string // a submenu's current value before its chevron ("A–Z")
	Danger   bool
	Divider  bool // draws a separator instead of an item
	Header   bool // a small non-interactive heading row
	Disabled bool
	Checked  bool // a radio item's check
	Radio    bool // Slack's radio row: the check in a left gutter, blue when checked (popups.MenuItem.Radio)
	// Indeterminate draws a checked radio's dash instead of the check
	// (popups.MenuItem.Indeterminate); IconURL an image in the icon's place.
	Indeterminate bool
	IconURL       string
	Sub           []MenuItem // a submenu
	Do            func()
	// LabelText draws the label in place of the menu's own text (the
	// font select draws each option in its font); Label stays the row's
	// name.
	LabelText func(gtx layout.Context, c color.NRGBA) layout.Dimensions
}

func (a *App) menu(anchor image.Point, items []MenuItem) Overlay {
	var o Overlay
	if mkMenu != nil {
		o = mkMenu(a, anchor, items)
	} else {
		o = newShellMenu(a, anchor, items)
	}
	a.ShowOverlay(o)
	return o
}

func (a *App) openSwitcher() {
	if a.searchPopoverAt() >= 0 {
		return
	}
	if mkSwitcher != nil {
		a.ShowOverlay(mkSwitcher(a))
		return
	}
	a.Toast("Quick switcher arrives with ui-popups")
}

// toggleSwitcher is ⌘T: like ⌘K, it closes the popover when it's up.
func (a *App) toggleSwitcher() {
	if i := a.searchPopoverAt(); i >= 0 {
		a.dismissAt(i)
		return
	}
	a.openSwitcher()
}

// openSearch opens the search popover; one already up stays, unless a query
// replaces it.
func (a *App) openSearch(q string) {
	if i := a.searchPopoverAt(); i >= 0 {
		if q == "" {
			return
		}
		a.dismissAt(i)
	}
	if mkSearch != nil {
		a.ShowOverlay(mkSearch(a, q))
		return
	}
	a.Toast("Search arrives with ui-popups")
}

// threadPane draws a thread (list + composer) in the secondary pane.
type threadPane struct {
	a      *App
	ch, ts string
}

func (p *threadPane) Layout(gtx layout.Context) layout.Dimensions {
	c := p.a.convoFor(p.ch, p.ts)
	d := p.a.layoutConvo(gtx, c, p.a.secondaryOrigin)
	p.a.recordThreadVisit(p.ch, p.ts, c)
	return d
}
