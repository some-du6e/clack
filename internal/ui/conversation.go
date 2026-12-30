package ui

import (
	"context"
	"image"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/ui/composer"
	"github.com/some-du6e/clack/internal/ui/keepmove"
	"github.com/some-du6e/clack/internal/ui/slackc"
)

// originTracker learns a widget's window position from pointer events:
// Gio exposes no global transform, but a pass-through handler sees the same
// pointer event in local coordinates that the root tracker sees in window
// coordinates, so origin = window - local.
type originTracker struct {
	tag    int
	origin image.Point
	ok     bool
}

// KeepMove: a move teaches the same origin again (keepmove).
func (t *originTracker) KeepMove(e pointer.Event) bool {
	return (e.Kind == pointer.Move || e.Kind == pointer.Enter) && t.ok
}

func (t *originTracker) track(gtx layout.Context, a *App) {
	keepmove.Moves(gtx, &t.tag, t)
	for {
		e, ok := gtx.Event(pointer.Filter{Target: &t.tag, Kinds: pointer.Move | pointer.Enter | pointer.Press | pointer.Drag})
		if !ok {
			break
		}
		if pe, ok := e.(pointer.Event); ok && a.ptrOK {
			t.origin = a.ptrWin.Sub(image.Pt(int(pe.Position.X+.5), int(pe.Position.Y+.5)))
			t.ok = true
		}
	}
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &t.tag)
}

// get returns the learned origin, or fallback until the pointer visits.
func (t *originTracker) get(fallback image.Point) image.Point {
	if t.ok {
		return t.origin
	}
	return fallback
}

// readRootPointer consumes the root handler's pointer events at the START
// of a frame, so origin trackers laid out later in the frame pair each local
// event with the same event's window position.
func (a *App) readRootPointer(gtx layout.Context) {
	// where the last frame's root was in the router's coordinates: Gio's
	// own title bar (Wayland with no server-side decorations, GNOME's
	// Mutter) draws the frame below it, and the router's areas include
	// that offset where FrameEvent coordinates don't (FrameOrigin)
	if full, _, ok := gtx.Source.AreaBounds(&a.ptrTag); ok {
		a.frameOrg = full.Min
	}
	keepmove.Moves(gtx, &a.ptrTag, (*rootKeep)(a))
	for {
		e, ok := gtx.Event(pointer.Filter{Target: &a.ptrTag, Kinds: pointer.Move | pointer.Enter | pointer.Press | pointer.Drag | pointer.Release})
		if !ok {
			break
		}
		if pe, ok := e.(pointer.Event); ok {
			a.ptrWin = image.Pt(int(pe.Position.X+.5), int(pe.Position.Y+.5))
			a.ptrOK = true
			composer.NotePointer(a.ptrWin) // the editors' context menus open here
			if pe.Kind == pointer.Press {
				composer.NotePress() // a click may move the focus (editor_focus.go)
				a.notePress()        // a click ends keyboard mode (keyboard_mode.go)
			}
			a.navButtons(pe)
			a.railPeekPointer(pe)  // the More peek's safe area (rail_peek.go)
			a.tabPeekPointer(pe)   // the tab peeks' (rail_tab_peek.go)
			a.focusPeekPointer(pe) // the focus mode peek's (focus_peek.go)
			a.splitPointer(pe)     // click modifiers, the split view's focus (split.go)
			a.globalPointer(gtx, pe)
		}
	}
}

// rootKeep says which moves change nothing for readRootPointer's readers
// (keepmove).
type rootKeep App

func (k *rootKeep) KeepMove(e pointer.Event) bool {
	a := (*App)(k)
	if e.Kind != pointer.Move || !a.ptrOK || e.Buttons != a.ptrBtns ||
		a.login != nil || a.inspActive() || len(a.overlays) > 0 || slackc.HasOverlays() || // their menus follow the pointer
		slackc.WantsGlobal("mousemove") { // globalPointer
		return false
	}
	if _, _, open := a.hover.ctl.Open(); open {
		return false
	}
	// the peeks: open, they watch every move (the safe triangle); closed
	// by Escape, the next moves over their button arm them again
	if p := &a.peek; p.menu != nil || p.dismissed || p.rearm {
		return false
	}
	for _, p := range a.tpeeks.m {
		if p.mounted && (p.dismissed || p.rearm || p.hasPending || a.tabPeekOpen(p.key)) {
			return false
		}
	}
	if f, ok := focusModes[a]; ok && f.peek.mounted {
		if p := &f.peek; p.dismissed || p.rearm || p.hasPending || a.focusPeekOpen() {
			return false
		}
	}
	pt := image.Pt(int(e.Position.X+.5), int(e.Position.Y+.5))
	for _, r := range [2]image.Rectangle{a.sidebar.hoverR, a.split.hoverR} { // hovered by where the pointer is
		if pt.In(r) != a.ptrWin.In(r) {
			return false
		}
	}
	// what runs between frames asks where the pointer is (a menu opened
	// there)
	a.ptrWin = pt
	composer.NotePointer(pt)
	return true
}

// rootPointer registers the window-wide pass-through handler (last each
// frame, so it sits above everything without blocking it).
func (a *App) rootPointer(gtx layout.Context) {
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &a.ptrTag)
}

// FrameOrigin is the frame's origin in the router's coordinates, as the
// last frame put it: subtract it from an AreaBounds rectangle (Gio patch
// 53, and 57's FollowArea) to get the FrameEvent coordinates everything
// else uses. Nonzero only under Gio's own decorations (app.Window's
// decorate: a title bar decoHeight tall).
func (a *App) FrameOrigin() image.Point { return a.frameOrg }

// PointerPos is the last pointer position in window coordinates (popup
// anchors; messages.PointerHost).
func (a *App) PointerPos() image.Point { return a.ptrWin }

// anchor returns p unless it's zero (unknown), else the pointer position.
func (a *App) anchor(p image.Point) image.Point {
	if p == (image.Point{}) {
		return a.ptrWin
	}
	return p
}

// typer is implemented by messages.ChannelView/ThreadView.
type typer interface{ Typing() string }

// originSetter covers the feature widgets with an exported Origin field
// (set through a small adapter in mount_features.go).
type originSetter interface{ SetOrigin(image.Point) }

// layoutComposerIn lays comp out with its plugin components in slackc
// pane pane (composer.LayoutIn); a composer without one lays out as it is.
func layoutComposerIn(comp composerView, gtx layout.Context, pane string) layout.Dimensions {
	if p, ok := comp.(interface {
		LayoutIn(layout.Context, string) layout.Dimensions
	}); ok {
		return p.LayoutIn(gtx, pane)
	}
	return comp.Layout(gtx)
}

// composerView is what the shell needs from composer.Composer.
type composerView interface {
	View
	SetOrigin(image.Point)
	SetOnEditLast(func())
	Done() bool
	Focus()
	Close()
}

// convo is one conversation surface: message list + composer, for a
// channel (ts == "") or a thread.
type convo struct {
	ch, ts   string
	list     View
	pane     *keptPane[listKey] // what list drew last (keep_pane.go); nil once off the screen
	comp     composerView
	edit     composerView // Up-to-edit / "Edit message" composer, replaces comp
	org      originTracker
	compH    int
	compRect image.Rectangle // window coords (emoji picker anchor)
	jp       *joinPane       // the join pane / archived bar in place of the composer (joinpane.go)
	banner   *joinBanner     // the channel join banner over the composer (joinbanner.go)
	bannerH  int             // its height last frame
	post     core.Posting    // posting restrictions, cached at postAt
	postAt   time.Time
	// zeroSince is when the composer started laying out to no height (zero:
	// it has its height); rebuiltAt when it was last replaced for that
	// (composer_guard.go).
	zeroSince, rebuiltAt time.Time
	// focusKnown: a navigation here wanted the composer focused while the
	// channel's membership was unknown (footPending); the first frame that
	// knows it gives the composer the focus, if it has one
	focusKnown bool
	// inputShown: the reply box drew last pass (Slack's thread 'input'
	// row is mounted). The pass that first draws it again gives it a
	// pending focusInput's focus (thread_focus_input.go).
	inputShown bool
	// place is where each layout of the convo in the last frame put its
	// box, by the order of the frame's layouts (placeAt, placeN): a convo
	// two containers draw in one frame (the side pane and Activity's
	// persistent detail panel showing the same thread, ThreadPane) guesses
	// each layout's place from that layout's last, where one place shared
	// had each see the other's and ask for another frame, every frame
	place   [2]boxPlace
	placeAt time.Time
	placeN  int
	// edits is the user's edits to editsOf, the composer drawn here, as
	// last seen
	editsOf composerView
	edits   uint64
}

// boxPlace is where one layout of a convo drew its composer or footer.
// A thread's reply box is its list's last row (threadInputRow): inputY
// is where the box went (the row's top, the pane's bottom with the row
// out of view), inputYOK that it did, and inputVis that the box was
// wholly in the list's view. fitH is a thread that fits the pane with its
// box or footer: the box's top under it (0: it doesn't).
type boxPlace struct {
	inputY             int
	inputYOK, inputVis bool
	fitH               int
}

// fitHeight is the last layout's fitH (tests).
func (c *convo) fitHeight() int { return c.place[c.placeN].fitH }

// boxPlaceFor is this layout's boxPlace: the frame's first layout of c
// gets the first, a second one in the same frame the next.
func (c *convo) boxPlaceFor(now time.Time) *boxPlace {
	switch {
	case now.IsZero() || !now.Equal(c.placeAt):
		c.placeAt, c.placeN = now, 0
	case c.placeN < len(c.place)-1:
		c.placeN++
	}
	return &c.place[c.placeN]
}

// threadInputRow is a thread list whose last row is the reply box
// (messages.ThreadView: Slack's getThreadRowsAndKeys "input" row): the
// composer lays out first, the row takes its height, and the composer is
// drawn where the list put the row.
type threadInputRow interface {
	SetInputRow(bool)
	SetInputHeight(int)
	InputRow() (y int, ok bool, list image.Rectangle)
	ScrollToBottom()
}

func (a *App) convoFor(ch, ts string) *convo {
	k := ch + "/" + ts
	if a.convos == nil {
		a.convos = map[string]*convo{}
	}
	if c := a.convos[k]; c != nil {
		a.convoOrder = lruTouch(a.convoOrder, k) // view_lru.go
		return c
	}
	c := &convo{ch: ch, ts: ts}
	if ts == "" {
		c.list = a.mountChannel(ch)
	} else {
		c.list = a.mountThreadList(ch, ts)
	}
	a.attachComposer(c)
	a.convos[k] = c
	a.convoOrder = append(a.convoOrder, k)
	if len(a.convoOrder) > maxConvos {
		old := a.convoOrder[0] // the least recently used
		a.convoOrder = a.convoOrder[1:]
		if oc := a.convos[old]; oc != nil {
			if oc.comp != nil {
				oc.comp.Close() // saves the draft
			}
			oc.pane.release()
		}
		delete(a.convos, old)
		noteEvicted("convo", old)
	}
	return c
}

// attachComposer mounts c's composer and wires it to c's list.
func (a *App) attachComposer(c *convo) {
	cv, ok := a.mountComposer(c.ch, c.ts).(composerView)
	if !ok {
		return
	}
	c.comp = cv
	c.comp.SetOnEditLast(func() { a.editLast(c) })
	if fl, ok := c.comp.(interface{ SetOnFocusList(func()) }); ok {
		fl.SetOnFocusList(func() { a.focusList(c) })
	}
	if pk, ok := c.comp.(interface{ SetOnPageKeyEmpty(func(string)) }); ok {
		pk.SetOnPageKeyEmpty(func(name string) {
			if l, ok := c.list.(interface{ PageKey(string) }); ok {
				l.PageKey(name)
			}
		})
	}
	if sn, ok := c.comp.(interface{ SetOnSend(func(string, bool)) }); ok {
		sn.SetOnSend(func(cid string, files bool) { jumpToOwnSend(c, cid, files) })
	}
	a.wireSteal(c) // a key the list has the focus for, typed into c's input (type_steal.go)
}

// layoutConvo draws the list with the composer under it. fallback is the
// widget's window origin when known from layout (primary panel), used until
// the origin tracker has seen the pointer.
//
// The composer (or the footer in its place) lays out first. A channel's
// list gets the height it leaves. A thread's reply box is the thread
// list's last row, as Slack's is (getThreadRowsAndKeys' "input"): the row
// takes the box's height, the list the whole pane, and the box goes where
// the list put the row once it has laid out in this frame (placeInputRow),
// so a short thread has it right under its last reply and a long one has
// it at its end, scrolled with the replies. Every decision is this
// frame's: a decision from the last frame's list left a thread's reply box
// out of the frame that drew its replies, and with nothing else to draw,
// the window drew no other frame until some input came.
func (a *App) layoutConvo(gtx layout.Context, c *convo, fallback image.Point) layout.Dimensions {
	sz := gtx.Constraints.Max
	origin := c.org.get(fallback)
	c.org.track(gtx, a)
	pl := c.boxPlaceFor(gtx.Now) // this layout's place: its last frame's guess

	// a thread's reply box is its list's last row unless a footer stands
	// in its place: the list hears which before it builds its rows
	foot := a.footerFor(c)
	ir, _ := c.list.(threadInputRow)
	if ir != nil {
		ir.SetInputRow(c.ts != "" && foot == footNone)
	}
	// the list's copy of the conversation for this frame, the one it then
	// draws (messages.ThreadView.Prepare): the reply box goes with it
	if p, ok := c.list.(interface{ Prepare(layout.Context) }); ok {
		p.Prepare(gtx)
	}
	comp := c.comp
	if c.edit != nil {
		if c.edit.Done() {
			c.edit = nil
			if c.comp != nil {
				c.comp.Focus()
			}
		} else {
			comp = c.edit
		}
	}
	// ThreadsError is the thread pane's only content: no reply input
	// (messages.ThreadView.HidesComposer)
	hc, _ := c.list.(interface{ HidesComposer() bool })
	if hc != nil && hc.HidesComposer() {
		comp = nil
	}
	// the composer's (or footer's) window origin while it lays out (its
	// popups, rects): where the last frame put it; the list says where it
	// goes in this frame
	guess := sz.Y - c.compH
	switch {
	case pl.inputYOK:
		guess = pl.inputY // a thread's reply box: where its row was
	case pl.fitH > 0:
		guess = pl.fitH // a thread that fits over its footer (or box): right under it
	}
	compH, mx, bannerH := 0, 0, 0
	var call op.CallOp
	if foot != footPending && c.focusKnown {
		// the navigation's focus, held while membership was unknown
		// (focusAfterNavigate): MessagePaneInput's onFocusTransition once
		// the input mounts
		c.focusKnown = false
		if foot == footNone && c.comp != nil && c.edit == nil && a.router.Current().Channel() == c.ch && !a.overlayOpen() {
			c.comp.Focus()
		}
	}
	switch foot {
	case footNone:
	case footPending:
		comp = nil // membership unknown: neither the composer nor a footer yet
	default:
		// a preview or an archived channel: Slack's footer, no composer
		comp = nil
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Min: image.Pt(sz.X, 0), Max: image.Pt(sz.X, sz.Y*6/10)}
		d := a.layoutFooter(g, c, foot, origin.Add(image.Pt(0, guess)))
		call = m.Stop()
		compH = d.Size.Y
		c.compH = compH
	}
	// the input row mounts (InputContainer.componentDidMount with
	// focusInputOnMount, l6n6.js:10074, KafO.js:880): a thread focusInput
	// names takes the focus. No box this pass (loading, ThreadsError, a
	// footer) is no row yet; an edit composer standing in leaves it alone.
	// Under an open modal or menu the box mounts unfocused: Slack's
	// componentDidMount focuses regardless, but a modal's focus trap takes
	// the focus straight back, and Clack's overlays have none (as
	// focusKnown's focus above).
	mounted := false
	switch {
	case comp == nil:
		c.inputShown = false
	case comp == c.comp && !c.inputShown:
		c.inputShown = true
		if a.threadFocusWanted(c) && !a.overlayOpen() {
			c.comp.Focus()
			mounted = true
		}
	}
	if comp != nil {
		// Edit composers draw just the box: give them the same side and
		// bottom margins as the normal composer (20px channel, 16px thread).
		mb := 0
		if comp == c.edit {
			mx = gtx.Dp(20)
			if c.ts != "" {
				mx = gtx.Dp(16)
			}
			mb = gtx.Dp(24)
		}
		comp.SetOrigin(origin.Add(image.Pt(mx, guess)))
		a.composerRoadblock(c, comp)
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Min: image.Pt(sz.X-2*mx, 0), Max: image.Pt(sz.X-2*mx, sz.Y*6/10)}
		st := op.Offset(image.Pt(mx, 0)).Push(gtx.Ops)
		// in its list's slackc pane: the plugin roots are this
		// conversation's, never another place's composer for it
		pane := ""
		if p, ok := c.list.(interface{ PaneID() string }); ok {
			pane = p.PaneID()
		}
		d := layoutComposerIn(comp, g, pane)
		if a.composerHeight(gtx, g, c, comp, d.Size.Y) { // no height: a new composer (composer_guard.go)
			comp = c.comp
			if mounted {
				comp.Focus() // the box mounting now is the new one
			}
			comp.SetOrigin(origin.Add(image.Pt(mx, guess)))
			a.composerRoadblock(c, comp)
			d = layoutComposerIn(comp, g, pane)
		}
		st.Pop()
		call = m.Stop()
		compH = d.Size.Y + mb
		c.compH = compH
		// the channel join banner sits over the composer (message pane
		// input chrome); the list gives up its height. Channels only, so
		// no short thread moves it.
		bm := op.Record(gtx.Ops)
		bd := a.layoutJoinBanner(gtx, c, origin.Add(image.Pt(0, sz.Y-compH-c.bannerH)))
		bcall := bm.Stop()
		if bd.Size.Y > 0 {
			inner := call
			m := op.Record(gtx.Ops)
			bcall.Add(gtx.Ops)
			t := op.Offset(image.Pt(0, bd.Size.Y)).Push(gtx.Ops)
			inner.Add(gtx.Ops)
			t.Pop()
			call = m.Stop()
			compH += bd.Size.Y
		}
		bannerH = bd.Size.Y
		if c.bannerH != bd.Size.Y {
			c.bannerH = bd.Size.Y
			a.Invalidate()
		}
	}
	// a thread's reply box is its list's last row (Slack's "input" row):
	// the row takes the box's height, the list the whole pane, and the
	// box goes where the list puts the row. A footer in its place stays
	// under the list.
	inList := ir != nil && c.ts != "" && foot == footNone
	if ir != nil {
		h := 0
		if inList && comp != nil {
			h = compH
		}
		ir.SetInputHeight(h)
	}
	if inList && comp != nil {
		// typing (or pasting) into a box scrolled out of the list's view
		// brings it in, as Chromium scrolls a focused editor's caret into
		// view after an edit; the box's own focus doesn't (Slack's texty
		// focuses with preventScroll)
		if ed, ok := comp.(interface{ Edits() uint64 }); ok {
			n := ed.Edits()
			if c.editsOf == comp && n != c.edits && !pl.inputVis {
				ir.ScrollToBottom()
			}
			c.editsOf, c.edits = comp, n
		}
	}
	// the list in what the composer leaves
	availH := sz.Y - compH
	if inList {
		availH = sz.Y
	}
	if s, ok := c.list.(originSetter); ok {
		s.SetOrigin(origin)
	}
	a.threadListFocusNow(c) // after the box's mount focus: keyboard mode's list focus wins a frame drawing both
	lm := op.Record(gtx.Ops)
	atExact(gtx, image.Point{}, image.Pt(sz.X, availH), func(gtx layout.Context) layout.Dimensions { return a.layoutKeptList(gtx, c, origin) })
	lcall := lm.Stop()
	if inList {
		cl := clip.Rect{Max: image.Pt(sz.X, availH)}.Push(gtx.Ops)
		lcall.Add(gtx.Ops)
		cl.Pop()
		if a.placeInputRow(gtx, c, pl, ir, comp, call, guess, mx, compH, origin, sz, hc) {
			// it laid out where it wasn't (the thread loaded, scrolled,
			// grew or shrank, the box's height changed), or it shows now:
			// again, so what it anchors in window coordinates is where it is
			a.Invalidate()
		}
		// the list's scrollbar after the box, the pointer over the box
		// counting as over the list: the thread pane is one scroll
		// container with the box inside it
		if sb, ok := c.list.(interface{ DrawScrollbar(layout.Context) }); ok {
			cl := clip.Rect{Max: image.Pt(sz.X, availH)}.Push(gtx.Ops)
			sb.DrawScrollbar(gtx)
			cl.Pop()
		}
		a.dropZone(c, image.Rectangle{Min: origin, Max: origin.Add(sz)}, foot)
		a.layoutDropOverlay(gtx, c, sz)
		return layout.Dimensions{Size: sz}
	}
	pl.inputYOK, pl.inputVis = false, false
	// a thread that fits over its box ends where the list drew its last
	// reply in this frame (messages.ThreadView.ContentHeight): the list is
	// clipped there and the box goes under it
	fit := 0
	if ch, ok := c.list.(interface{ ContentHeight() int }); ok && c.ts != "" {
		if h := ch.ContentHeight(); h > 0 && h < availH {
			fit = h
		}
	}
	pl.fitH = fit
	listH := availH
	if fit > 0 {
		listH = fit
	}
	cl := clip.Rect{Max: image.Pt(sz.X, listH)}.Push(gtx.Ops)
	lcall.Add(gtx.Ops)
	cl.Pop()
	compY := listH + bannerH // the composer's top (the footer's: no banner)
	if comp != nil {
		comp.SetOrigin(origin.Add(image.Pt(mx, compY))) // BoxRect, popups
		top := origin.Add(image.Pt(0, compY))
		c.compRect = image.Rectangle{Min: top, Max: top.Add(image.Pt(sz.X, compH-bannerH))}
	} else {
		// no composer this frame (a preview's or archived channel's
		// footer, membership unknown, ThreadsError): the emoji picker
		// anchors on the composer this frame drew, not one from before
		c.compRect = image.Rectangle{}
	}
	switch {
	case comp != nil || (foot != footNone && foot != footPending):
		t := op.Offset(image.Pt(0, listH)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		t.Pop()
		if compY != guess {
			// it laid out where it was (the thread loaded, grew or shrank,
			// the composer's height changed): again, so what it anchors
			// in window coordinates is where it is
			a.Invalidate()
		}
	case foot == footNone && c.comp != nil && hc != nil && !hc.HidesComposer():
		a.Invalidate() // the thread's box shows now (its list changed under the decision)
	}
	// Slack's FileDragDrop around the pane: its drop zone, and the drop
	// overlay over list and composer while files hover it (drop_overlay.go)
	a.dropZone(c, image.Rectangle{Min: origin, Max: origin.Add(sz)}, foot)
	a.layoutDropOverlay(gtx, c, sz)
	return layout.Dimensions{Size: sz}
}

// placeInputRow draws a thread's reply box (call: comp laid out compH tall
// at guess) where its list put the "input" row this pass, clipped to the
// list's view: right under the last reply at the thread's end, below the
// view (clipped away, still laid out, so its focus and draft stay: Slack
// keeps the row mounted) when the reader scrolled up. What the box
// anchors in window coordinates (its popups, its rects) laid out at guess:
// it reports whether the box needs the next pass, laid out where the row
// is (or the box shows now, its list changed under the decision).
func (a *App) placeInputRow(gtx layout.Context, c *convo, pl *boxPlace, ir threadInputRow, comp composerView, call op.CallOp, guess, mx, compH int,
	origin, sz image.Point, hc interface{ HidesComposer() bool }) bool {
	pl.fitH = 0
	if comp == nil {
		c.compRect = image.Rectangle{}
		pl.inputYOK, pl.inputVis = false, false
		return c.comp != nil && hc != nil && !hc.HidesComposer()
	}
	y, ok, lr := ir.InputRow()
	view := image.Rect(0, 0, sz.X, sz.Y)
	if ok {
		view = lr.Intersect(view)
	} else {
		y = sz.Y - compH // no row this pass (the list changed under the decision): the pane's bottom
	}
	if ch, ok := c.list.(interface{ ContentHeight() int }); ok && ch.ContentHeight() > 0 {
		pl.fitH = y // the thread and its box fit the pane: the box right under the thread
	}
	comp.SetOrigin(origin.Add(image.Pt(mx, y))) // BoxRect, popups
	top := origin.Add(image.Pt(0, y))
	c.compRect = image.Rectangle{Min: top, Max: top.Add(image.Pt(sz.X, compH))}
	cl := clip.Rect(view).Push(gtx.Ops)
	t := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	t.Pop()
	cl.Pop()
	pl.inputY, pl.inputYOK = y, true
	pl.inputVis = y >= view.Min.Y && y+compH <= view.Max.Y
	if !pl.inputVis {
		// the autocomplete open over a box the list's view no longer
		// shows whole closes, as Escape does (until its token changes):
		// its list is drawn deferred, unclipped, and would float over the
		// replies; typing brings the box back and opens it again
		if p, ok := comp.(interface{ DismissPopup() }); ok {
			p.DismissPopup()
		}
	}
	return y != guess
}

// editLast opens the edit composer on the viewer's newest message (Up in
// an empty composer, like Slack).
func (a *App) editLast(c *convo) {
	// ui-messages edits inside the row (pale-yellow row, Cancel/Save).
	if e, ok := c.list.(interface{ EditLast() bool }); ok && e.EditLast() {
		return
	}
	if a.data == nil {
		return
	}
	svc := a.data.core
	self := a.model().SelfID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		m, found, ok := lastOwnEditable(ctx, svc, c.ch, c.ts, self) // the newest slice's (unsend.go)
		switch {
		case !ok:
		case found:
			a.Post(func() { a.startEdit(c, m) })
		default:
			a.Post(func() { a.Toast("You haven't sent anything here yet") })
		}
	}()
}

// focusList moves keyboard focus to the conversation's message list with
// the newest message selected (Up in the composer with Accessibility's
// "Move focus to the message list"); leaving it focuses the composer.
func (a *App) focusList(c *convo) {
	if l, ok := c.list.(interface{ FocusNewest(func()) bool }); ok {
		l.FocusNewest(func() {
			if c.comp != nil {
				c.comp.Focus()
			}
		})
	}
}

// jumpToOwnSend is the conversation's composer sending a message (its
// OnSend): the list beside it, in the same view container, moves to it
// the way Slack's does (messages.ChannelView.JumpToOwnSend for the
// sendMessage thunk's jumpToTimestamp, ThreadView.JumpToOwnSend for the
// thread pane, whose reply box is its list's last row).
func jumpToOwnSend(c *convo, cid string, files bool) {
	if l, ok := c.list.(interface{ JumpToOwnSend(string, bool) }); ok {
		l.JumpToOwnSend(cid, files)
	}
}

// FocusMessage gives channel ch's message list the keyboard focus at
// message ts once it has it (views.MessageFocuser: the Threads view's
// Enter, transitionFocusTo MESSAGE_PANE_MESSAGE_LIST); leaving the list
// goes back to the composer, as focusList's does.
func (a *App) FocusMessage(ch, ts string) {
	c := a.convoFor(ch, "")
	if l, ok := c.list.(interface{ FocusMessage(string, func()) }); ok {
		l.FocusMessage(ts, func() {
			if c.comp != nil {
				c.comp.Focus()
			}
		})
	}
}

// startEdit swaps the conversation's composer for an edit composer on m.
func (a *App) startEdit(c *convo, m core.Message) {
	if mkEditComposer == nil {
		return
	}
	c.edit = mkEditComposer(a, m, c.ts != "", func() { a.Invalidate() })
	c.edit.Focus()
	a.Invalidate()
}

// editMessage starts editing m in its conversation (message menu "Edit").
func (a *App) editMessage(m core.Message) {
	c := a.convoFor(m.Channel, "")
	if m.ThreadTS != "" && m.ThreadTS != m.TS {
		c = a.convoFor(m.Channel, m.ThreadTS) // a reply: edit in the thread pane
	}
	if e, ok := c.list.(interface{ Edit(string) }); ok {
		e.Edit(m.TS) // inline in the row
		return
	}
	a.startEdit(c, m)
}

var _ = f32.Point{}

// refreshVisible re-reads the conversations on screen (after core resolved
// names in the background).
func (a *App) refreshVisible() {
	type refresher interface{ Refresh() }
	want := map[string]bool{}
	if ch := a.router.Current().Channel(); ch != "" {
		want[ch+"/"] = true
	}
	if a.secondary.kind == secThread {
		want[a.secondary.channel+"/"+a.secondary.ts] = true
	}
	for k, c := range a.convos {
		if !want[k] {
			continue
		}
		if r, ok := c.list.(refresher); ok {
			r.Refresh()
		}
	}
	// the split view's (split.go)
	if top := a.splitTop(); top != "" && a.pane == "" {
		if c := a.split.pane.convos[top.Channel()+"/"+top.Thread()]; c != nil {
			if r, ok := c.list.(refresher); ok {
				r.Refresh()
			}
		}
	}
}
