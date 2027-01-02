package ui

import (
	"image"
	"time"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Kept panes: while the mouse is all that moves, or a trackpad scrolls, a
// pane it isn't over shows its last ops again instead of being laid out.
//
// Clack lays the whole window out for each frame, and the pointer crossing
// the message list asks for one per row: a third of each layout went to the
// sidebar and a sixth to the composer, neither of which had changed. Quiet
// frames (quiet.go) do this for the whole window when only an animation asked
// for the frame; a hover changes one pane.
//
// A scroll changes one list as a hover does, and comes in every frame: with
// plugins the sidebar took a fifth of each frame's layout.
//
// So does a plugin's tree (treeChanged): it changes the panes that draw it,
// and every other may be kept.
//
// A frame may keep panes (hoverOnly) when nothing but the mouse, with no
// button down, brought it: no App.Invalidate since the last frame, no work
// posted, nothing the last layout asked for due, the same size and scale. A
// pane is then shown again when its key (whatever it draws from that can
// change without an Invalidate) is the same, no event waits for a widget in
// it, and nothing in this frame has invalidated so far (Gio patch 72,
// Source.PartAgain, has its widgets carry on as if laid out). Anything that
// changes data invalidates, and so lays every pane out.
type keptPane[K comparable] struct {
	ops   op.Ops
	part  input.Part
	imgs  imgcache.PartImages
	roots slackc.PartRoots
	key   K
	dims  layout.Dimensions
	ok    bool
	at    time.Time     // the frame its ops went out in last
	laid  time.Time     // the frame it was laid out in last
	max   time.Duration // how long after that it may be shown again (0: any time)
	again uint64        // frames it was shown again in (tests)
}

// The numbers a pane's deferred states start at (op.Ops.StatesFrom): the
// window's own ops count from 0, and never near this many, nor do a pane's.
// A frame may draw two lists (the channel's, the split view's), each with
// numbers of its own.
const (
	sidebarStates = 1024
	listStates    = 2048
	paneStates    = 1024
)

// hoverOnlyFrame reports whether the mouse, or plugins' new trees, are all that
// brought the frame
// quietFrame just refused. UI goroutine, before the frame's posted work and
// layout.
func (a *App) hoverOnlyFrame(now time.Time, same bool, src input.Source) bool {
	if a.quietWhy != whyNoAnimation && a.quietWhy != whyWindowAsked && a.quietWhy != whyTree || !same || !a.quiet.ok ||
		slackc.SubFrames() != a.quiet.subs || a.login != nil || a.inspActive() || src.WakeDue(now) || !src.OnlyHover() {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.pending) == 0
}

// release drops the cached ops, input part, image pins and slackc root
// references of an off-screen kept pane so cached conversations do not retain
// recorded frames and unmounted plugin trees in memory.
//
// The list a pane drew still points at the recording (layout.List's children
// and the day pills are calls into it), so dropping the pane alone kept a
// screen of plugin trees, pictures and glyph paths for each conversation left.
func (p *keptPane[K]) release() {
	if p == nil {
		return
	}
	p.ok = false
	p.ops = op.Ops{}
	p.part = input.Part{}
	p.imgs = imgcache.PartImages{}
	p.roots.Clear()
}

// releaseOffscreenPanes drops kept-pane buffers for every cached conversation
// that was not drawn during the frame at now.
func (a *App) releaseOffscreenPanes(now time.Time) {
	for _, c := range a.convos {
		if c.pane != nil && !c.pane.at.Equal(now) {
			c.pane.release()
			c.pane = nil
		}
	}
	for _, c := range a.split.pane.convos {
		if c.pane != nil && !c.pane.at.Equal(now) {
			c.pane.release()
			c.pane = nil
		}
	}
}

// layout lays the pane out with w, or shows it again as it was for key.
func (p *keptPane[K]) layout(gtx layout.Context, a *App, states uint32, key K, w layout.Widget) layout.Dimensions {
	if !gtx.Source.Enabled() { // a measure pass: the pane's own comes after
		return w(gtx)
	}
	if a.inspActive() || !gtx.Now.IsZero() && gtx.Now.Equal(p.at) {
		// the tool records what lays out; or this frame has its ops already
		// (two containers draw it, a click navigated mid-frame): they stay
		p.ok = false
		return w(gtx)
	}
	p.at = gtx.Now
	if p.ok && a.hoverOnly && !a.layoutDue.Load() && p.key == key && (p.max == 0 || gtx.Now.Sub(p.laid) < p.max) && p.roots.Same() && gtx.Source.PartAgain(&p.part, gtx.Now) {
		p.again++
		a.images.PartRedrawn(&p.imgs)
		p.roots.Redrawn(gtx)
		p.ops.Whole().Add(gtx.Ops)
		return p.dims
	}
	p.ok = false
	p.ops.Reset()
	p.ops.StatesFrom(states)
	g := gtx
	g.Ops = &p.ops
	gtx.Source.BeginPart(&p.part)
	a.images.BeginPart(&p.imgs)
	slackc.BeginPart(&p.roots)
	p.dims = w(g)
	slackc.EndPart()
	a.images.EndPart()
	gtx.Source.EndPart(&p.part)
	p.key, p.ok, p.laid = key, true, gtx.Now
	p.ops.Whole().Add(gtx.Ops)
	return p.dims
}

// sidebarKey is what the sidebar draws from besides its own state.
type sidebarKey struct {
	cons   layout.Constraints
	origin image.Point
	hover  bool
	css    uint64
	pal    theme.Palette
	thGen  uint64
	route  Route
	model  int
	hud    uint64
	silent bool
}

func (a *App) sidebarPaneKey(gtx layout.Context) sidebarKey {
	return sidebarKey{cons: gtx.Constraints, origin: a.sidebar.origin, hover: a.sidebar.hover, css: slackc.StackKey(), pal: a.th.C, thGen: a.th.Gen,
		route: a.router.Current(), model: a.model().version, hud: a.huddles().Gen(), silent: a.focusQuiet()}
}

// layoutKeptSidebar is layoutSidebar, kept while the mouse is elsewhere.
func (a *App) layoutKeptSidebar(gtx layout.Context) layout.Dimensions {
	return a.sidebar.pane.layout(gtx, a, sidebarStates, a.sidebarPaneKey(gtx), a.layoutSidebar)
}

// keptList is what a conversation needs to keep its list
// (messages.ChannelView, through channelList). A thread's has the reply box
// among its rows and is always laid out.
type keptList interface {
	Keepable(now time.Time) (messages.KeepKey, bool)
	Redrawn(layout.Context)
}

// listKey is what a conversation's list draws from besides its own state.
type listKey struct {
	keep   messages.KeepKey
	cons   layout.Constraints
	origin image.Point
	win    image.Point
	states uint32
	css    uint64
	pal    theme.Palette
	thGen  uint64
	model  int
}

// layoutKeptList lays out c's list, whose window origin is origin, or shows
// it again while the mouse is elsewhere: crossing the sidebar laid all its
// rows out for each row of the sidebar passed.
func (a *App) layoutKeptList(gtx layout.Context, c *convo, origin image.Point) layout.Dimensions {
	l, _ := c.list.(keptList)
	if l == nil || !gtx.Source.Enabled() {
		return c.list.Layout(gtx)
	}
	if c.pane == nil {
		c.pane = &keptPane[listKey]{max: messages.KeepMax}
	}
	keep, ok := l.Keepable(gtx.Now)
	if !ok || len(a.overlays) > 0 || a.hover.ctl.OpenKey() != nil || a.hover.ctl.PendingKey() != nil {
		c.pane.ok = false // a menu's or a card's row says in every frame that it is there
	}
	states := listStates + paneStates*a.listsLaid
	a.listsLaid++
	was := c.pane.again
	d := c.pane.layout(gtx, a, states, listKey{keep: keep, cons: gtx.Constraints, origin: origin, win: a.winSize, states: states,
		css: slackc.StackKey(), pal: a.th.C, thGen: a.th.Gen, model: a.model().version}, c.list.Layout)
	if c.pane.again != was {
		l.Redrawn(gtx)
	} else if k, ok := l.Keepable(gtx.Now); ok {
		c.pane.key.keep = k // what this layout left it at
	}
	return d
}
