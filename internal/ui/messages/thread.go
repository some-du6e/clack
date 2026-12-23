package messages

import (
	"bytes"
	"context"
	_ "embed"
	"image"
	"image/draw"
	"image/gif"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/composer"

	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// ThreadView is the thread pane: header "Thread" and the conversation, the parent
// message, an "N replies" divider and the replies. The composer is embedded
// by the ui root below it.
type ThreadView struct {
	h  Host
	ch string
	ts string
	s  *listState

	// Origin is the view's top-left in window coordinates (see ChannelView).
	Origin image.Point

	top int // header (+ admin tools) height of the last frame

	bellBtn, moreBtn, nameBtn widget.Clickable
	backBtn                   widget.Clickable // FlexpaneBackButton (PaneBack)
	bellTip, moreTip, nameTip popups.TipState
	closeTip                  popups.TipState
	tt                        threadTitleUI          // the header's title row (thread_title.go)
	banner                    threadBanner           // jump to unread (thread_banner.go)
	nameRect                  image.Rectangle        // the subtitle, view coordinates (last frame)
	nameSub                   HeaderSubtitle         // what it showed
	resolving                 bool                   // the conversation is being looked up for the subtitle
	follow                    *bool                  // the bell's state clicked, until the root message has it
	followAt                  time.Time              // when follow was set
	failed                    atomic.Pointer[string] // the subscribe request's error (set off the UI goroutine)
	find                      threadFind             // find in thread (thread_find.go)
	// announced is what Slack's announcer API would have said (a live
	// region; Clack has no screen-reader bridge yet): tests read it.
	announced   []string
	offlineSaid bool // LargeOfflineIndicator was up last frame (announced as it showed)
	// cmt is a canvas comment thread's state (thread_comment.go): the
	// canvas's files.info and the header's Resolve / Re-open button.
	cmt commentThread
}

// ContentHeight is the height the pane needs to show the whole thread (header,
// parent, divider and replies) as of its last layout, its reply box's row
// aside, or 0 when the thread and its box are taller than the pane. Slack
// top-aligns a short thread with its reply box right under the last reply:
// the list draws a short thread from its top (Gio patch 45).
func (v *ThreadView) ContentHeight() int {
	if v.s.contentH <= 0 || len(v.s.items) == 0 {
		return 0
	}
	return v.top + v.s.contentH
}

// SetInputRow says whether the host draws the reply box in the thread's
// "input" row (no footer in its place), before the frame's Prepare: the
// row is then the list's last once its slice reaches the thread's end.
// A host that never says so keeps the list without it.
func (v *ThreadView) SetInputRow(on bool) {
	if s := v.s; s.inputOn != on {
		s.inputOn = on
		s.snap.rev = 0 // the rows again, with or without it
	}
}

// SetInputHeight gives the thread's "input" row the reply box's height
// for the next Layout: Slack's reply box is the thread list's last row
// (getThreadRowsAndKeys' "input", boot-shared eTbq), so it scrolls with
// the replies, sits right under the last one at the thread's end, and
// takes room nothing else does. 0 when the host draws no box there.
func (v *ThreadView) SetInputHeight(h int) { v.s.inputH = max(h, 0) }

// InputRow is where the last Layout put the "input" row, for the host to
// draw the reply box there: its top in the view's coordinates (the list's
// bottom when the row was below the list's view, the box then drawn
// clipped away: Slack keeps the row mounted, getPersistentKeys), whether
// the list ends with the row (not while a slice short of the thread's end
// shows its "loading" row instead), and the list's box in the view, which
// the reply box is clipped to.
func (v *ThreadView) InputRow() (y int, ok bool, list image.Rectangle) {
	s := v.s
	n := len(s.items) - 1
	if n < 0 || s.items[n].kind != itInput {
		return 0, false, image.Rectangle{}
	}
	return v.top + s.inputY, true, image.Rect(0, v.top, s.size.X, v.top+s.size.Y)
}

// DrawScrollbar draws the thread list's scrollbar after what the host drew
// on the list since Layout (the reply box in the "input" row): Slack's
// thread pane is one scroll container with the input inside it, so the
// scrollbar's track runs down beside the box in its row (the box keeps
// 16px from the sides, the track 4px), the bar is above everything in the
// container (z-index 1), and the pointer over the box counts as over the
// list, showing the bar (.c-scrollbar:hover). Each Layout draws it once.
func (v *ThreadView) DrawScrollbar(gtx layout.Context) {
	s := v.s
	if !s.sbDeferred {
		return
	}
	s.sbDeferred = false
	if !gtx.Now.Equal(s.sbAt) {
		return // recorded in another frame: its ops are gone
	}
	t := op.Offset(image.Pt(0, v.top)).Push(gtx.Ops)
	s.sbCall.Add(gtx.Ops)
	// the pointer anywhere over the list's box, the reply box drawn on it
	// and the bar included: on top, pass-through, so the box, the rows
	// and the bar get it as before
	area := clip.Rect(image.Rectangle{Max: s.size}).Push(gtx.Ops)
	pass := pointer.PassOp{}.Push(gtx.Ops)
	event.Op(gtx.Ops, &s.sb.over)
	pass.Pop()
	area.Pop()
	t.Pop()
}

// ScrollThumb is the list's scrollbar thumb in window coordinates as the
// last frame drew it, empty while it was hidden (tests).
func (v *ThreadView) ScrollThumb() image.Rectangle {
	if r := v.s.sb.thumb; !r.Empty() {
		return r.Add(v.s.origin)
	}
	return image.Rectangle{}
}

// NewestRowBottom is the window y of the newest reply's (or, with none,
// the root's) bottom edge as of the last frame, false when it wasn't on
// screen.
func (v *ThreadView) NewestRowBottom() (int, bool) { return v.s.newestBottom() }

// Prepare brings the pane's copy of the thread up to date for the frame
// gtx lays out, before the ui root reads it to decide on the reply box
// (HidesComposer). The list then draws that same copy (it doesn't sync
// again in the frame), so the frame that draws the first replies draws
// the box under them: the replies' load wakes the window once, and a
// decision from the last frame's copy left the box out until some other
// input drew another frame.
func (v *ThreadView) Prepare(gtx layout.Context) { v.s.prepare(v.h, gtx.Now) }

// NewThreadView returns the thread pane for the thread rooted at ts.
func NewThreadView(h Host, ch, ts string) *ThreadView { return NewThreadViewIn(h, ch, ts, "") }

// NewThreadViewIn is NewThreadView in view container pane ("split":
// Slack's split view), with a list state of its own (stateIn).
func NewThreadViewIn(h Host, ch, ts, pane string) *ThreadView {
	v := &ThreadView{h: h, ch: ch, ts: ts, s: stateIn(h, ch, ts, pane)}
	v.s.kb.jumpTo = v.JumpTo // End's jumpToReply (kbnav.go focusInput)
	v.s.closeEdits()
	v.Reopen()
	v.s.hb.ensureLoaded(v.s.m)
	return v
}

// Reopen is the pane showing the thread again (Slack mounts a new
// ThreadsFlexpane, or a new thread list after a thread switch): the "New"
// marker is decided afresh from the subscription's lastRead, and the
// reading position is kept, as Slack restores the scrollmark it saved on
// close (maybeSaveThreadScrollmarks), except in a public channel the
// viewer isn't in, where it saves none and the pane opens at its start
// position again, as it does after a thread switch, which saves none
// (CloseThread; the start picked again, repickThread). The thread leaves
// ThreadsMarkedUnread, as the pane's componentDidMount and a thread switch
// (componentDidUpdate) call removeThreadFromManuallyMarkedUnreadArray:
// showing it is reading it.
func (v *ThreadView) Reopen() {
	v.s.thrOpening = true // a new pane: a jump starts it at getThreadStartPosition's message
	v.closeFind(false)    // ThreadSearchBar unmounts with the pane
	v.s.thr = threadRead{}
	v.s.mountLoaded = false    // initializing: a new mount loads first (HidesComposer)
	v.s.rootHandedOn = false   // opened with a reply's ts again: hand on again (ReplyRootRedirector)
	v.s.snap.rev = 0           // rebuild the rows with the new marker
	v.s.hb.repickThread(v.s.m) // a list mounting after a thread switch: getThreadStartTs again
	if app := v.h.Core(); app != nil {
		app.ForgetThreadMarkedUnread(v.ch, v.ts)
		if cv, ok := app.Conv(v.ch); ok && cv.Kind == "channel" && cv.Preview {
			v.s.positioned = false
		}
	}
}

// Esc is the pane's escape handler (ThreadsFlexpane onEsc): with
// something to mark (shouldMarkThreadAsRead) it marks the thread read,
// drops the "New" marker and reports true; false lets the secondary
// view's Escape close the pane.
func (v *ThreadView) Esc() bool {
	if !v.s.shouldMarkThreadRead() {
		return false
	}
	v.s.markThreadRead(v.h)
	v.h.Invalidate()
	return true
}

// PaneID is the list's slackc pane: the thread's composer draws its
// plugin components in it too (composer.LayoutIn).
func (v *ThreadView) PaneID() string { return v.s.paneID }

// Channel and TS identify the thread.
func (v *ThreadView) Channel() string { return v.ch }
func (v *ThreadView) TS() string      { return v.ts }

// EditLast edits the viewer's most recent reply (composer.OnEditLast).
func (v *ThreadView) EditLast() bool { return v.s.editLast(v.h) }

// Edit starts inline editing of message ts.
func (v *ThreadView) Edit(ts string) { v.s.startEdit(v.h, ts) }

// Leave closes any inline editor in the thread.
func (v *ThreadView) Leave() { v.s.closeEdits() }

// EditComposer is the reply being edited inline here, or nil.
func (v *ThreadView) EditComposer() *composer.Composer { return v.s.editComposer() }

// Typing returns the "X is typing" text for this thread.
func (v *ThreadView) Typing() string { return typingText(v.s.snap.typing) }

// ScrollToBottom jumps to the newest reply drawn: the list's end (toEnd:
// Position{} is the top of a slice short of the thread's end, which
// doesn't keep to its end).
func (v *ThreadView) ScrollToBottom() { v.s.toEnd() }

// JumpToOwnSend is the pane's reply box sending the viewer's reply, with
// or without files (composer.OnSend): the list goes to its end, and its
// ScrollToEnd keeps the reply in view when it comes in.
//
// Slack's reply has a thread_ts, so its sendMessage dispatches no
// jumpToTimestamp (client-boot n6uE: `E || jumpToTimestamp`). The reply
// still shows because the reply box is the list's last row
// (getThreadRowsAndKeys' "input", boot-shared eTbq). The box you type in
// is on screen only with the list at its end: ThreadsFlexpane's
// focusInputIfAvailable scrolls to it (focusOnKey("input")), and
// Chromium scrolls a focused editor into view as you type. AnchorLayout
// then holds the end while the reply goes in above the box
// (stickToBottom, 62rv). Clack's box stays under the list wherever the
// list is, so the send puts the list where Slack's is when you send.
func (v *ThreadView) JumpToOwnSend(cid string, files bool) {
	s := v.s
	s.toEnd() // the list's end, kept to or not (a slice short of the thread's end)
	s.positioned = true
	s.pendingJump = "" // a JumpTo still waiting for its reply
	s.place = jumpPlace{}
	v.h.Invalidate()
}

// JumpTo is the thread metadata Slack's jumpToThreadReply sets when the
// pane opens at a message (client-boot 6IaZ over CSo3 GC, from toThread's
// replyTs and uiState.highlightTs): the list starts at ts (startTs) and,
// with flash, ts is highlighted (highlightTs) the way a permalink's
// message is (ChannelView.Highlight). The pane draws the slice ts falls
// in (thread_load.go): one that doesn't hold it gives way to the store's
// slice at ts, read around ts (two pages of 28) when the store has none,
// and a ts the thread doesn't have is dropped once that is in. Where the
// list starts is the thread list's (ThreadsFlexpane, boot-shared 4M8N;
// its BaseMessageList Twp/), once that slice is in (placeThreadJump waits
// for it):
//   - a pane that just opened starts at getThreadStartPosition's message,
//     100px under the top or at the top (placeThreadJump, threadStart),
//     and with no highlight its saved place wins (the scrollmark);
//   - a pane already showing the thread scrolls the reply's top to the
//     list's top unless that's on screen already (a new highlightKey:
//     scrollToKey(startTs, {lazy: true}), the anchor line at the top).
//
// Nothing holds the reply there after (the anchor drops at the scroll's
// echo).
func (v *ThreadView) JumpTo(ts string, flash bool) {
	s := v.s
	opening := s.thrOpening || !s.positioned
	s.thrOpening = false
	if !flash && opening && (s.positioned && s.laidOut || s.thrMark.key != "") {
		s.highlight = ""
		return // no highlight: the reopened pane's own place (getThreadStartPosition's scrollmark)
	}
	// the slice ts falls in first: placeThreadJump places and flashes the
	// reply once it is loaded
	if s.hb.jumpThread(s.m, ts) {
		s.snap.rev = 0 // the slice at ts: rebuild from it
	}
	flashing := flash && s.highlight == ts && time.Since(s.highlightAt) < highlightFor && s.mounted()
	switch {
	case flashing: // a repeat jump: the running flash goes on (rFp4)
	case flash:
		s.highlight, s.highlightAt, s.hlSeen = ts, time.Now(), false
	default:
		s.highlight = ""
	}
	s.hlRestart = !flashing
	s.pendingJump, s.jumpLazy, s.jumpExact = ts, !opening, false
	s.place = jumpPlace{}
	s.positioned = true // the jump places the list, not the thread's start position
}

// Highlighted is the message the pane highlights now (JumpTo's flash),
// "" for none.
func (v *ThreadView) Highlighted() string {
	if s := v.s; s.highlight != "" && time.Since(s.highlightAt) < highlightFor {
		return s.highlight
	}
	return ""
}

// JumpPending is the message a jump waits to place ("" for none).
func (v *ThreadView) JumpPending() string { return v.s.pendingJump }

// Layout draws the header and the list: Slack's Serialized(ThreadsFlexpane).
func (v *ThreadView) Layout(gtx layout.Context) layout.Dimensions {
	defer slackc.EndPane(slackc.Pane(v.s.paneID))
	return slackc.Component(gtx, "Serialized(ThreadsFlexpane)", v, (*ThreadView).flexpaneProps, (*ThreadView).layoutPane)
}

// flexpaneProps are ThreadsFlexpane's: the loaded reply timestamps and a
// ref with scrollToTs / listRef.getScrollmark (Go funcs return nothing to
// JS: scrollToTs scrolls, getScrollmark is a no-op).
func (v *ThreadView) flexpaneProps() slackc.Props {
	ts := make([]any, len(v.s.snap.msgs))
	for i := range v.s.snap.msgs {
		ts[i] = v.s.snap.msgs[i].m.TS
	}
	scrollTo := func(ts string) { v.s.scrollTo(ts); v.h.Invalidate() }
	return v.s.paneProps(slackc.Props{"$key": v.ch + "-" + v.ts, "channelId": v.ch, "threadTs": v.ts, "windowId": "main",
		"timestamps": ts, "highlightKey": v.s.highlight,
		"ref": slackc.Props{"current": slackc.Props{"scrollToTs": scrollTo,
			"listRef": slackc.Props{"current": slackc.Props{"getScrollmark": func() {}}}}}})
}

func (v *ThreadView) layoutPane(gtx layout.Context, _ slackc.Props) layout.Dimensions {
	size := gtx.Constraints.Max
	st := threadClass.Enter(gtx, 0, 0)
	defer st.Leave()
	if st.Hidden() {
		return layout.Dimensions{}
	}
	if st.Active() {
		return st.Wrap(gtx, func(gtx layout.Context) layout.Dimensions { return v.pane(gtx, size) })
	}
	return v.pane(gtx, size)
}

func (v *ThreadView) pane(gtx layout.Context, size image.Point) layout.Dimensions {
	th := v.h.Theme()
	c := colorsFor(th)
	fill(gtx.Ops, image.Rectangle{Max: size}, c.Bg)
	hh := dp(gtx, 49)
	hs := flexHeaderClass.Enter(gtx, 0, 0)
	if !hs.Hidden() {
		v.header(gtx, th, c, size.X, hh)
	}
	hs.Leave()
	// ThreadFlexpaneAdminTools: nothing natively; plugin content pushes
	// the list down.
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(size.X, max(0, size.Y-hh))}
	ad := at(g, 0, hh, func(gtx layout.Context) layout.Dimensions {
		return slackc.Component(gtx, "ThreadFlexpaneAdminTools", v, (*ThreadView).adminToolsProps, (*ThreadView).layoutEmpty)
	})
	top := hh + ad.Size.Y
	v.top = top
	t := op.Offset(image.Pt(0, top)).Push(gtx.Ops)
	g.Constraints = layout.Exact(image.Pt(size.X, max(0, size.Y-top)))
	// find in thread: a search's answer, then the rows' highlight words
	// and current result (thread_find.go)
	v.findTick(g)
	v.s.findWords, v.s.findTS = v.find.words, v.findCurrent()
	shown(&lastThread, v.s)
	v.s.offlineDrawn = false
	v.s.layoutList(g, v.h, v.Origin.Add(image.Pt(0, top)))
	if v.s.offlineDrawn != v.offlineSaid { // AsAnnouncerAPIMessage: once as it mounts
		v.offlineSaid = v.s.offlineDrawn
		if v.offlineSaid {
			v.announced = append(v.announced, offlineAnnouncement())
		}
	}
	v.layoutBanner(g, g.Constraints.Max) // "N new replies" (thread_banner.go)
	if v.find.active {
		v.layoutFindBar(g, th, c, size.X) // over p-threads_flexpane__content's top right
		v.find.bar = v.find.bar.Add(image.Pt(0, top))
	}
	t.Pop()
	return layout.Dimensions{Size: size}
}

func (v *ThreadView) adminToolsProps() slackc.Props {
	return v.s.paneProps(slackc.Props{"$key": v.ch + "-" + v.ts, "channelId": v.ch, "threadTs": v.ts, "isLockedThread": false, "maxMarkableTs": v.ts})
}

func (v *ThreadView) searchButtonProps() slackc.Props {
	return v.s.paneProps(slackc.Props{"$key": v.ch + "-" + v.ts, "threadKey": v.ch + "-" + v.ts, "windowId": "main", "isThreadTypeSupported": true})
}

// layoutEmpty is the native of boundaries Clack has no surface for
// (ThreadFlexpaneAdminTools): plugin siblings show.
func (v *ThreadView) layoutEmpty(gtx layout.Context, _ slackc.Props) layout.Dimensions {
	return layout.Dimensions{}
}

// PrimaryHost is optional: the channel the primary view shows ("" when it
// isn't a channel), for the thread header's channel name.
type PrimaryHost interface {
	PrimaryChannel() string
}

// HeaderSubtitle is the header's conversation name after "Thread":
// Slack's threads Header (client-boot-shared NCqL). Channels draw
// InlineChannelEntity (an icon from getChannelIconType, then the name,
// " (archived)" after an archived one's); a DM the partner's name; a
// group DM "Direct message with N others" with the members in a tooltip;
// a canvas's file channel the canvas (thread_file.go).
type HeaderSubtitle struct {
	Icon string // Slack icon name, "" for DMs
	Text string
	Tip  string
	// Link: the name links to the root's permalink (once the root is
	// loaded, like Slack's permalink prop).
	Link bool
	// File: a canvas's SmallFileEntity, Icon in its 20px box or the image
	// Emoji instead, then the title Spans (Text their plain text) in bold.
	// Without File, Spans is another file channel's name with its emoji
	// (ChannelName's FormatText), drawn in place of Text.
	File  bool
	Emoji string
	Spans []richtext.Span
}

// subtitle is what the header shows after "Thread", false for nothing:
// ThreadSubtitle hides it (hideChannelName) when the primary view shows
// the thread's own channel. That holds for a DM with an app or bot too:
// EnsureAppViewType (client-boot) turns an app DM's AppSpace view back
// into a Channel view unless the app is the workspace's Slack channel
// expert (UDTh isAppSlackChannelExpert), so a thread opened in the app's
// own DM says "Thread" alone and one opened from Activity "Thread
// <app>". Slack Connect channels draw like any channel: InlineChannelEntity
// gets no truncateWidth here, and ChannelTeam only names the team for an
// Enterprise Grid channel from another workspace. Clack draws nothing
// until core knows the
// conversation's name (Slack draws its "Loading…" shimmer then): an
// unknown or nameless conversation, as a thread opened from Activity can
// be, is looked up through core (ResolveConv) and an unknown DM partner
// with users.info.
func (v *ThreadView) subtitle() (HeaderSubtitle, bool) {
	if v.besideCanvas() { // hideChannelName (thread_file.go)
		return HeaderSubtitle{}, false
	}
	app := v.h.Core()
	if app == nil {
		return HeaderSubtitle{}, false
	}
	if app.AgentAppChannel(v.ch) { // renderThreadSubtitle: none for an agent app's DM
		return HeaderSubtitle{}, false
	}
	cv, ok := app.Conv(v.ch)
	if !ok || (cv.Kind == "im" && cv.User == "") || (cv.Kind != "im" && cv.Name == "") {
		v.resolve(app)
		return HeaderSubtitle{}, false
	}
	switch cv.Kind {
	case "im":
		// memberName is getPrefCompliantMemberName (client-boot vUCu sE):
		// "Name hidden" for a hidden user, the display name unless
		// display_real_names is on, else the real name. An app's bot user
		// (users.info; an app DM, Slackbot's too) has no display name, so
		// it's the real name: Slack draws no handle or bot_profile name, and
		// nothing for a member with neither name.
		if _, ok := app.User(cv.User); !ok {
			return HeaderSubtitle{}, false // asked for; "names" draws it
		}
		n, _ := app.S.MemberName(cv.User)
		if n == "" {
			return HeaderSubtitle{}, false
		}
		return HeaderSubtitle{Text: n}, true
	case "mpim":
		// a group DM with a custom name shows it (hasCustomMpdmName &&
		// mpimName: tpcx JM, mpdm_naming)
		if n, ok := app.MpdmCustomName(cv.ID); ok {
			return HeaderSubtitle{Text: n}, true
		}
		n, names := mpimMembers(app, cv) // members it misses are asked for
		return HeaderSubtitle{Text: "Direct message with " + strconv.Itoa(n-1) + " others", Tip: names}, true
	}
	// a canvas's or list's conversation names its file (thread_file.go)
	if cv.File {
		if sub, ok := v.fileSubtitle(app, cv); ok {
			return sub, true
		}
	}
	// getChannelIconType: archived (or frozen) first, then private, else
	// the channel hash; InlineChannelIcon asks for the filled variant for a
	// private channel. Shared channels draw the same icons. ChannelName
	// adds " (archived)".
	sub := HeaderSubtitle{Icon: "channel", Text: cv.Name}
	private := cv.Kind == "private"
	switch {
	case cv.IsArchived && private:
		sub.Icon, sub.Text = "archive-filled", cv.Name+" (archived)"
	case cv.IsArchived:
		sub.Icon, sub.Text = "archive", cv.Name+" (archived)"
	case private:
		sub.Icon = "lock-filled"
	}
	return sub, true
}

// subtitleWidth is the subtitle's natural width (its icon and name), 0
// when there is none.
func (v *ThreadView) subtitleWidth(gtx layout.Context, th *theme.Theme) int {
	sub, ok := v.subtitle()
	if !ok {
		return 0
	}
	if sub.File {
		return v.fileEntityWidth(gtx, th, sub)
	}
	ns := textStyle{size: 13, lineH: 18}
	w := measure(gtx, th, ns, sub.Text).X
	if len(sub.Spans) > 0 { // a file channel's name with its emoji (thread_file.go)
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(1<<20, gtx.Sp(unit.Sp(ns.lineH)))}
		w = v.fileTitle(g, th, sub.Spans, ns).Size.X
		m.Stop()
	}
	if sub.Icon != "" {
		w += gtx.Sp(unit.Sp(ns.size)) + dp(gtx, 2)
	}
	return w
}

// resolve looks the thread's conversation up once (off the UI goroutine).
func (v *ThreadView) resolve(app *core.App) {
	if v.resolving {
		return
	}
	v.resolving = true
	ch, h := v.ch, v.h
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, ok := app.ResolveConv(ctx, ch); ok {
			h.Invalidate()
		}
	}()
}

// mpimMembers is a group DM's member count (the viewer included, Slack's
// getMpimMembers) and getMpimDisplayNameAlphabetical: the others' names,
// sorted, comma-separated. Without a member list the mpdm-a--b--c-1 name
// lists the handles.
func mpimMembers(app *core.App, cv core.Conv) (int, string) {
	self := app.Self()
	var names []string
	n := len(cv.Members)
	for _, id := range cv.Members {
		if id == self.ID {
			continue
		}
		// getMpimDisplayNameAlphabetical: each member's pref-compliant
		// name ("Name hidden" for a hidden one)
		if n, ok := app.S.MemberName(id); ok && n != "" {
			names = append(names, n)
		}
	}
	if n == 0 {
		hs := strings.TrimPrefix(cv.Name, "mpdm-")
		if i := strings.LastIndexByte(hs, '-'); i > 0 && strings.Trim(hs[i+1:], "0123456789") == "" {
			hs = hs[:i]
		}
		for _, h := range strings.Split(hs, "--") {
			n++
			if h != self.Handle {
				names = append(names, h)
			}
		}
	}
	sort.Slice(names, func(i, j int) bool { return strings.ToLower(names[i]) < strings.ToLower(names[j]) })
	return n, strings.Join(names, ", ")
}

// replyRoot is the thread a thread list's root is a reply in, once its
// messages loaded: its ts was a reply's (Slack's isReply, a thread_ts
// that isn't its own ts). "" for a real root, or before the load.
func (s *listState) replyRoot() string {
	if !s.thread {
		return ""
	}
	for i := range s.snap.msgs {
		if m := &s.snap.msgs[i].m; m.TS == s.ts {
			if m.ThreadTS != "" && m.ThreadTS != m.TS {
				return m.ThreadTS
			}
			return ""
		}
	}
	return ""
}

// RootLoaded reports whether the pane's root message has loaded, and
// whether it turned out to be a reply (the pane was opened with a reply's
// ts and hands on to its thread): the ui root records the thread's visit
// only for a root.
func (v *ThreadView) RootLoaded() (isReply, loaded bool) {
	m, ok := v.root()
	if !ok {
		return false, false
	}
	return m.ThreadTS != "" && m.ThreadTS != m.TS, true
}

// root is the thread's parent message, once loaded: the slice's row when
// the slice holds it, else the store's copy (rootMsg) wherever the slice
// is, as Slack's thread Header reads getMessage(channel, threadTs) (O+gL
// mapStateToProps) for its permalink. A thread opened at a reply far from
// its root (a mention deep in a huge thread) never has the root in its
// slice, and its header's name was no link.
func (v *ThreadView) root() (core.Message, bool) {
	for i := range v.s.snap.msgs {
		if m := &v.s.snap.msgs[i].m; m.TS == v.ts {
			return *m, true
		}
	}
	if r, ok := v.s.threadRoot(); ok {
		return *r, true
	}
	return core.Message{}, false
}

// subscribed is whether the viewer follows the thread: the root's
// subscribed flag, or the toggle just clicked until the store has it.
func (v *ThreadView) subscribed(m core.Message) bool {
	if v.follow != nil {
		if *v.follow == m.FollowingThread || time.Since(v.followAt) > 10*time.Second {
			v.follow = nil
		} else {
			return *v.follow
		}
	}
	return m.FollowingThread
}

// threadExperiment reports whether one of the thread pane's Slack
// experiments is on for the account (core.App.Experiment; its defaults
// are the account's, docs/THREADS-AUDIT.md).
func (v *ThreadView) threadExperiment(name string) bool {
	app := v.h.Core()
	return app != nil && app.Experiment(name) == "on"
}

// bellShown is the flexpane header's eX (client-boot-shared XVla): the
// bell only under thread_header_mute_button (off for the account: Follow
// is in the ⋮ menu) once the root is loaded, then module 5mp4's null
// cases (ojBT returns null for a channel the viewer isn't in unless they
// already follow the thread).
func (v *ThreadView) bellShown(m core.Message, ok bool) bool {
	if !ok || v.h.Core() == nil || !v.threadExperiment("thread_header_mute_button") {
		return false
	}
	if cv, found := v.h.Core().Conv(v.ch); found && cv.Preview && !v.subscribed(m) {
		return false
	}
	return true
}

// toggleFollow is toggleThreadSubscription: flip the flag now, then
// subscriptions.thread.add / remove.
func (v *ThreadView) toggleFollow(m core.Message) {
	app := v.h.Core()
	if app == nil {
		return
	}
	on := !v.subscribed(m)
	v.follow, v.followAt = &on, time.Now()
	ch, ts, h := v.ch, v.ts, v.h
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := app.SubscribeThread(ctx, ch, ts, on); err != nil {
			msg := "Couldn't do that: " + err.Error()
			v.failed.Store(&msg)
		}
		h.Invalidate()
	}()
}

func (v *ThreadView) header(gtx layout.Context, th *theme.Theme, c *colors, w, hh int) {
	if msg := v.failed.Swap(nil); msg != nil { // the request failed: back to the store's state
		v.follow = nil
		v.h.Toast(*msg)
	}
	px := dp(gtx, 16)
	// .p-flexpane__title_container: 18px/24px Black, the subtitle 8px
	// after it (margin 0 8px); p-flexpane_header--smaller
	// (smaller_secondary_headers) makes the title 15px/22px Black and the
	// controls 4px apart (gap 4 over --gap's 6).
	smaller := v.h.Core() != nil && v.h.Core().SmallerSecondaryHeaders() // kl02 I$: only under the nested view
	tsT := textStyle{size: 18, weight: theme.Black, col: c.Text, lineH: 24}
	gap := dp(gtx, 6)
	if smaller {
		tsT.size, tsT.lineH, gap = 15, 22, dp(gtx, 4)
	}
	// FlexpaneBackButton while the view container has a back stack (the
	// split view's view.prev): 28px, margin-right 6 plus the header's gap.
	pb, back := v.h.(PaneBack)
	back = back && pb.PaneBack()
	if back {
		px += dp(gtx, 28) + dp(gtx, 6) + gap
		if v.backBtn.Clicked(gtx) {
			pb.GoPaneBack()
		}
	}
	ty := (hh - gtx.Sp(unit.Sp(tsT.lineH))) / 2
	// header controls, right to left gap apart: close, ⋮
	// (SecondaryHeaderMore), the bell (thread-mute-button), then plugin
	// content in ThreadSearchButton. Slack's viewHeaderActionButton is
	// 28×28, radius 8, the close 12px from the edge.
	bs := dp(gtx, 28)
	cx := w - dp(gtx, 12) - bs
	root, rootOK := v.root()
	sub := v.subscribed(root)
	bell := v.bellShown(root, rootOK)
	mx := cx - gap - bs
	left := mx
	// ArchiveCommentButton (a canvas comment thread) sits before the ⋮,
	// the bell before it
	arch := v.archiveShown(root, rootOK)
	v.cmt.rect = image.Rectangle{}
	ax := mx
	if arch {
		ax = mx - gap - bs
		left = ax
	}
	if bell {
		left = ax - gap - bs
	}
	// a ThreadSearchButton patch's items are as wide as they are, in the
	// header row's height, in what the title leaves them (Slack's title
	// column shrinks first)
	bgtx := gtx
	// (an agent session's long title shrinks before it: the space kept
	// for the title is at most "Thread"'s)
	title := v.headerTitle(root, rootOK)
	tw := v.titleWidth(gtx, th, tsT, title)
	keep := min(tw, measure(gtx, th, tsT, threadsNS.T("Thread")).X)
	bgtx.Constraints = layout.Constraints{Max: image.Pt(max(left-gap-px-keep, 0), hh)}
	rec := op.Record(gtx.Ops)
	hs := flexPrimaryClass.Enter(bgtx, 0, 0)
	sd := slackc.Component(bgtx, "ThreadSearchButton", v, (*ThreadView).searchButtonProps, (*ThreadView).layoutSearchButton)
	hs.Leave()
	call := rec.Stop()
	end := left // where the title column ends
	v.find.btnRect = image.Rectangle{}
	if sd.Size.X > 0 {
		end = left - gap - sd.Size.X
		if !slackc.Patched("ThreadSearchButton") { // the native's own Search in thread
			v.find.btnRect = image.Rect(end, (hh-sd.Size.Y)/2, end+sd.Size.X, (hh+sd.Size.Y)/2)
		}
		t := op.Offset(image.Pt(end, (hh-sd.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		t.Pop()
	}
	// the title (renderThreadTitle) and the subtitle share the row
	// between px and end, shrinking in proportion when both don't fit
	titleMax := max(0, end-px)
	if sw := v.subtitleWidth(gtx, th); sw > 0 {
		if over := tw + dp(gtx, 16) + sw - (end - px); over > 0 {
			titleMax = max(0, tw-over*tw/(tw+sw))
		}
	}
	d := v.layoutTitle(gtx, th, c, px, ty, min(tw, titleMax), tsT, title)
	v.layoutSubtitle(gtx, th, c, px+d.Size.X+dp(gtx, 8), ty+(d.Size.Y-d.Baseline), end-dp(gtx, 8), rootOK)
	if v.s.closeBtn.Clicked(gtx) {
		v.h.CloseSecondary()
	}
	if v.moreBtn.Clicked(gtx) {
		r := image.Rect(mx, (hh-bs)/2, mx+bs, (hh+bs)/2).Add(v.Origin)
		m := root
		v.h.ShowOverlay(popups.NewThreadHeaderMenu(v.h, r, m, sub, bell, func() { v.toggleFollow(m) }))
	}
	if v.bellBtn.Clicked(gtx) && bell {
		v.toggleFollow(root)
		sub = !sub
	}
	if v.cmt.btn.Clicked(gtx) && arch {
		v.toggleResolved(root)
	}
	st := flexControlClass.Enter(gtx, btnState(gtx, &v.s.closeBtn), 0)
	defer st.Leave()
	if st.Hidden() {
		return
	}
	// tooltip delays: the bell's 300, More actions' BaseTooltip default
	// 150, Close 300 (the header has additional buttons)
	v.bellTip.Delay, v.moreTip.Delay, v.closeTip.Delay = 300*time.Millisecond, 150*time.Millisecond, 300*time.Millisecond
	if back { // no tooltip: Slack's FlexpaneBackButton only has its aria-label "Back"
		at(gtx, dp(gtx, 16), (hh-bs)/2, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Exact(image.Pt(bs, bs))
			return v.backBtn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				if v.backBtn.Hovered() {
					rrect(gtx.Ops, image.Rectangle{Max: image.Pt(bs, bs)}, dp(gtx, 8), st.Background(c.CloseHover))
				}
				is := dp(gtx, 20)
				at(gtx, (bs-is)/2, (bs-is)/2, func(gtx layout.Context) layout.Dimensions {
					return icons.Get("caret-left-full")(gtx, unit.Dp(20), st.Color(c.Text3))
				})
				return layout.Dimensions{Size: image.Pt(bs, bs)}
			})
		})
	}
	if bell {
		icon := "notifications-off"
		if sub {
			icon = "notifications"
		}
		v.headerButton(gtx, th, c, st, &v.bellBtn, &v.bellTip, image.Pt(left, (hh-bs)/2), bs, icon, popups.ThreadFollowLabel(sub))
	}
	if arch {
		v.archiveButton(gtx, th, c, st, image.Pt(ax, (hh-bs)/2), bs, root)
	}
	v.headerButton(gtx, th, c, st, &v.moreBtn, &v.moreTip, image.Pt(mx, (hh-bs)/2), bs, "ellipsis-vertical-filled", "More actions")
	at(gtx, cx, (hh-bs)/2, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Exact(image.Pt(bs, bs))
		var d layout.Dimensions
		if st.Active() {
			d = st.Wrap(gtx, func(gtx layout.Context) layout.Dimensions { return v.closeButton(gtx, c, st, bs) })
		} else {
			d = v.closeButton(gtx, c, st, bs)
		}
		// Flexpane's close: tip "Close", position bottom-right
		popups.Tooltip(gtx, th, &v.closeTip, v.s.closeBtn.Hovered(), d.Size, popups.BelowRight, i18n.T("flexpane", "Close"), "")
		return d
	})
}

// layoutSubtitle draws the subtitle from x to at most maxX, on the
// title's baseline bl (align-items: baseline). Slack's
// .p-threads_flexpane__header_channel_name: 13px/18px, one line with an
// ellipsis, foreground at 70% (unchanged on hover, no underline, pointer
// cursor), the inline icon 1em with 2px after it. It is a link to the
// root's permalink (getPermalinkForMessage without thread_ts): Clack's
// c/<id>/m/<ts> route, which opens the channel scrolled to the root and
// flashes it, the thread pane staying open on its own channel.
func (v *ThreadView) layoutSubtitle(gtx layout.Context, th *theme.Theme, c *colors, x, bl, maxX int, link bool) {
	v.nameRect = image.Rectangle{}
	sub, ok := v.subtitle()
	if !ok || maxX <= x {
		return
	}
	// a known file's permalink comes from the file, not the root
	// (O+gL: getFilePermalink with focus_thread_ts)
	link = link || sub.File || sub.Icon == "lists"
	if link && v.nameBtn.Clicked(gtx) {
		v.h.Navigate("c/" + v.ch + "/m/" + v.ts)
	}
	ns := textStyle{size: 13, col: c.Text2, lineH: 18}
	if sub.File { // SmallFileEntity's 20px line
		ns.lineH = 20
	}
	top := bl - cssBaseline(gtx, ns.size, ns.lineH)
	d := at(gtx, x, top, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Constraints{Max: image.Pt(maxX-x, gtx.Sp(unit.Sp(ns.lineH)))}
		w := func(gtx layout.Context) layout.Dimensions {
			if sub.File {
				d := v.layoutFileEntity(gtx, th, sub, ns.col)
				if link {
					defer clip.Rect{Max: d.Size}.Push(gtx.Ops).Pop()
					pointer.CursorPointer.Add(gtx.Ops)
				}
				return d
			}
			// a channel is Slack's InlineChannelEntity (className
			// p-threads_flexpane__header_channel_name, truncate): its icon
			// and name are the elements plugins' rules see (StreamerMode
			// blurs a private channel's name)
			var nst slackc.Styled
			if sub.Icon != "" {
				ent := thrHeaderEntity.Enter(gtx, btnState(gtx, &v.nameBtn), v.ch, sub.Icon)
				defer ent.Leave()
				if ent.Hidden() {
					return layout.Dimensions{}
				}
				nst = thrHeaderEntity.Name(ent)
			}
			ix := 0
			if sub.Icon != "" {
				is := gtx.Sp(unit.Sp(ns.size))
				at(gtx, 0, (gtx.Sp(unit.Sp(ns.lineH))-is)/2, func(gtx layout.Context) layout.Dimensions {
					return icons.Get(icons.Slack(sub.Icon))(gtx, unit.Dp(float32(is)/gtx.Metric.PxPerDp), ns.col)
				})
				ix = is + dp(gtx, 2)
			}
			g := gtx
			g.Constraints.Max.X = max(0, gtx.Constraints.Max.X-ix)
			td := at(g, ix, 0, func(gtx layout.Context) layout.Dimensions {
				name := func(gtx layout.Context) layout.Dimensions {
					if len(sub.Spans) > 0 { // ChannelName formats a file channel's emoji (16px)
						return v.fileTitle(gtx, th, sub.Spans, ns)
					}
					return lineBox(gtx, ns, func(gtx layout.Context) layout.Dimensions { return label(gtx, th, ns, sub.Text) })
				}
				if nst.Active() {
					return nst.Wrap(gtx, name)
				}
				return name(gtx)
			})
			sz := image.Pt(ix+td.Size.X, gtx.Sp(unit.Sp(ns.lineH)))
			if link {
				defer clip.Rect{Max: sz}.Push(gtx.Ops).Pop()
				pointer.CursorPointer.Add(gtx.Ops)
			}
			return layout.Dimensions{Size: sz}
		}
		var d layout.Dimensions
		if link {
			d = v.nameBtn.Layout(gtx, w)
		} else {
			d = w(gtx)
		}
		if sub.Tip != "" {
			popups.Tooltip(gtx, th, &v.nameTip, v.nameBtn.Hovered(), d.Size, popups.Above, sub.Tip, "")
		}
		return d
	})
	sub.Link = link
	v.nameRect, v.nameSub = image.Rectangle{Min: image.Pt(x, top), Max: image.Pt(x, top).Add(d.Size)}, sub
}

// HeaderName is the header's subtitle as drawn last frame and where it
// is in window coordinates; ok is false when there is none.
func (v *ThreadView) HeaderName() (sub HeaderSubtitle, r image.Rectangle, ok bool) {
	if v.nameRect.Empty() {
		return HeaderSubtitle{}, image.Rectangle{}, false
	}
	return v.nameSub, v.nameRect.Add(v.Origin), true
}

// headerButton is a 28px header icon button with its tooltip below
// (Slack's: position bottom, delay 300ms).
func (v *ThreadView) headerButton(gtx layout.Context, th *theme.Theme, c *colors, st slackc.Styled, btn *widget.Clickable, tip *popups.TipState, pos image.Point, bs int, icon, label string) {
	at(gtx, pos.X, pos.Y, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Exact(image.Pt(bs, bs))
		d := btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			if btn.Hovered() {
				rrect(gtx.Ops, image.Rectangle{Max: image.Pt(bs, bs)}, dp(gtx, 8), st.Background(c.CloseHover))
			}
			is := dp(gtx, 20)
			at(gtx, (bs-is)/2, (bs-is)/2, func(gtx layout.Context) layout.Dimensions {
				return icons.Get(icons.Slack(icon))(gtx, unit.Dp(20), st.Color(c.Text3))
			})
			return layout.Dimensions{Size: image.Pt(bs, bs)}
		})
		popups.Tooltip(gtx, th, tip, btn.Hovered(), d.Size, popups.Below, label, "")
		return d
	})
}

func (v *ThreadView) closeButton(gtx layout.Context, c *colors, st slackc.Styled, bs int) layout.Dimensions {
	return v.s.closeBtn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		if v.s.closeBtn.Hovered() {
			rrect(gtx.Ops, image.Rectangle{Max: image.Pt(bs, bs)}, dp(gtx, 8), st.Background(c.CloseHover))
		}
		is := dp(gtx, 20)
		at(gtx, (bs-is)/2, (bs-is)/2, func(gtx layout.Context) layout.Dimensions {
			return icons.Get("close")(gtx, unit.Dp(20), st.Color(c.Text3))
		})
		return layout.Dimensions{Size: image.Pt(bs, bs)}
	})
}

// ---- before the replies arrive (ThreadsFlexpane, client-boot-shared puxw) ----

// threadPending draws the pane while it has no messages yet, as
// ThreadsFlexpane does (CDN build 4d0c78085232):
//
//   - isOffline with no timestamps (renderBody's first case, build
//     2cd9270e786c; isOffline is !isClientOnline, mG45 Pb): the pane's
//     only content is LargeOfflineIndicator (offlineIndicator below): no
//     list, so no reply input, and no FlexpaneLoading.
//   - isLoading (no timestamps yet): FlexpaneLoading (usav) with the
//     loadingMessage "Loading thread…" (the threads I18n): .p-flexpane_loading,
//     absolute 200px from the pane's top, centred, 13px in
//     rgba(sk_foreground_high, .5), Slack's loading_hash_animation (40px,
//     margin 0 16px 8px 8px; the _dark one in the dark theme), a line
//     break, then the message. The list has no rows: getThreadRowsAndKeys
//     leaves out the input while initializing (set while the timestamps
//     are empty and fetchReplies hasn't answered), so there is no reply
//     box (HidesComposer).
//   - a failed fetchReplies (isThreadErrored): ThreadsError, the pane's
//     only content (no list, no composer): .p-threads_flexpane__error, a
//     column centred in the pane: :mag: at 64px (margin-bottom 16),
//     "Couldn’t load thread" (22px/1.36365 Black, margin-bottom 4), "If
//     the problem persists, please drop us a line." (15px/1.46668,
//     margin-bottom 16; the link is https://slack.com/help/contact) and a
//     primary "Try Again" (tryAgain: fetch again). thread_not_found
//     (deletedThreadKey) says "This message was deleted." (the message
//     I18n) under the :mag: and nothing else.
//
// False leaves the pane to the list (signed out: its sign-in prompt).
func (s *listState) threadPending(gtx layout.Context, h Host, c *colors, size image.Point) bool {
	if s.threadOffline(h) {
		s.offlineIndicator(gtx, h, c, size)
		return true
	}
	if s.snap.err != nil && !s.snap.loading {
		if app := h.Core(); app != nil && app.SignedOut() {
			return false
		}
		s.threadsError(gtx, h, c, size, threadNotFound(s.snap.err))
		return true
	}
	s.flexpaneLoading(gtx, h, c, size)
	return true
}

// threadNotFound: fetchReplies failed with thread_not_found (the root is
// gone).
func threadNotFound(err error) bool {
	return err != nil && strings.Contains(err.Error(), "thread_not_found")
}

// threadErrored is ThreadsFlexpane's isThreadErrored with nothing loaded:
// ThreadsError is all the pane shows.
func (s *listState) threadErrored(h Host) bool {
	if !s.thread || s.snap.loaded || len(s.snap.msgs) > 0 || s.snap.err == nil || s.snap.loading {
		return false
	}
	app := h.Core()
	return app == nil || !app.SignedOut()
}

// threadLoading is isLoading: the pane has no messages yet and no error.
func (s *listState) threadLoading() bool {
	return s.thread && !s.snap.loaded && len(s.snap.msgs) == 0 && (s.snap.err == nil || s.snap.loading)
}

// HidesComposer reports that Slack's thread list has no "input" row, the
// reply box (getThreadRowsAndKeys, boot-shared, build 2cd9270e786c):
//
//   - with no timestamps, while initializing: ThreadsFlexpane starts with
//     initializing = isEmpty(timestamps) and fetchReplies clears it, so a
//     loading thread has no reply box; one loaded since it was shown and
//     loading again keeps it (mountLoaded);
//   - with timestamps, until reachedEnd or prevReachedEnd: the
//     "loading-end" row takes its place (a slice short of the thread's
//     end: thread_load.go); a pane that was at the end when a slow
//     connect made it stale keeps the box until its read past the old end
//     lands (endGap: list.go build);
//   - ThreadsError or LargeOfflineIndicator replaces the whole pane.
//
// Signed out, the list's sign-in prompt keeps the old composer.
func (v *ThreadView) HidesComposer() bool {
	s := v.s
	if s.replyRoot() != "" {
		return true // a reply as the root: loading until the Host moves on (layoutList)
	}
	if s.thread && s.snap.loaded && len(s.snap.msgs) > 0 && !s.snap.th.reachedEnd && !s.snap.th.prevReachedEnd && !s.snap.th.endGap {
		return true // the "loading-end" row in its place
	}
	if !s.thread || s.snap.loaded {
		return false
	}
	if s.threadOffline(v.h) {
		return true
	}
	if s.mountLoaded && s.snap.err == nil {
		// loaded since the pane was shown, now loading again (a history
		// change let its replies go: hub_history_changed.go): Slack's
		// initializing is the mount's, so the box stays, with its draft
		return false
	}
	if s.snap.err != nil && !s.snap.loading {
		return s.threadErrored(v.h) // with the root known, the list keeps the box
	}
	return true
}

// clientOnline is isClientOnline (core.App.ClientOnline; tests replace it).
var clientOnline = func(h Host) bool {
	app := h.Core()
	return app == nil || app.ClientOnline()
}

// threadOffline is renderBody's isOffline && isEmpty(timestamps).
func (s *listState) threadOffline(h Host) bool {
	return s.thread && !s.snap.loaded && len(s.snap.msgs) == 0 && !clientOnline(h)
}

// offlineAnnouncement is LargeOfflineIndicator's AsAnnouncerAPIMessage:
// the indicator's textContent. The icon has no text and the paragraphs
// join without a space.
func offlineAnnouncement() string {
	return " " + offlineNS.T("No connection") + offlineNS.T("Go online to get the latest messages.")
}

// offlineIndicator is LargeOfflineIndicator (boot-shared nMFb), the
// offline_mode I18n: .p-large_offline_indicator (absolute, inset 0: the
// pane under its header; a centred flex column) holds two paragraphs:
// __headline, 28px/1.2143 Black, the cloud-offline icon then " No
// connection"; __caption, 13px/1.38463, "Go
// online to get the latest messages." Neither sets a colour (the pane's
// content-pry) or a margin, so each keeps the client's p margin (0 0 1rem,
// as .github/scripts/threads_ref.py draws Slack's markup): flex items'
// margins don't collapse, the column is 34+16+18+16px tall. The icon is
// Slack Kit's Icon (gantry-v2-vendors utKz) at size "inherit", inline:
// <svg data-yc6 class="is-inline">, [data-yc6] { width: 1em; height: 1em }
// and .is-inline { vertical-align: -.125em } (modern.vendor CSS), so 28px
// with its bottom 3.5px under Lato's baseline (27.8px down the 34px line):
// its top 3px down the line.
func (s *listState) offlineIndicator(gtx layout.Context, h Host, c *colors, size image.Point) {
	th := h.Theme()
	head := textStyle{size: 28, weight: theme.Black, col: c.Text, lineH: 34}
	capt := textStyle{size: 13, col: c.Text, lineH: 18}
	hl := " " + offlineNS.T("No connection")
	cl := offlineNS.T("Go online to get the latest messages.")
	is := dp(gtx, 28)
	hw := is + measure(gtx, th, head, hl).X
	cw := measure(gtx, th, capt, cl).X
	headH, capH, mb := dp(gtx, 34), dp(gtx, 18), dp(gtx, 16)
	y := (size.Y - (headH + mb + capH + mb)) / 2
	x := (size.X - hw) / 2
	at(gtx, x, y+(headH-is)/2, func(gtx layout.Context) layout.Dimensions {
		return icons.Get("cloud-offline")(gtx, unit.Dp(28), c.Text)
	})
	at(gtx, x+is, y, func(gtx layout.Context) layout.Dimensions { return label(gtx, th, head, hl) })
	y += headH + mb
	at(gtx, (size.X-cw)/2, y, func(gtx layout.Context) layout.Dimensions { return label(gtx, th, capt, cl) })
	s.offlineDrawn = true
}

// flexpaneLoading is FlexpaneLoading with "Loading thread…".
func (s *listState) flexpaneLoading(gtx layout.Context, h Host, c *colors, size image.Point) {
	th := h.Theme()
	if s.pendAt.IsZero() {
		s.pendAt = gtx.Now
	}
	col := c.Muted70 // sk_foreground_high (Muted70's rgb) at .5
	col.A = 128
	ts := textStyle{size: 13, col: col, lineH: 19}
	msg := threadsNS.T("Loading thread…")
	// the line box of the 40px image: its bottom margin edge (8px) on the
	// baseline of a 13px line
	sp := dp(gtx, 40)
	top := dp(gtx, 200)
	inline := dp(gtx, 8) + sp + dp(gtx, 16)
	x := (size.X-inline)/2 + dp(gtx, 8)
	m := measure(gtx, th, ts, msg)
	desc := dp(gtx, 6) // the image's line box below its baseline (Slack's markup: the text's ink 17px under the image)
	hashSpinner(gtx, th.Dark, image.Rect(x, top, x+sp, top+sp), s.pendAt)
	y := top + sp + dp(gtx, 8) + desc
	at(gtx, (size.X-m.X)/2, y, func(gtx layout.Context) layout.Dimensions { return label(gtx, th, ts, msg) })
}

// threadsError is ThreadsError (puxw).
func (s *listState) threadsError(gtx layout.Context, h Host, c *colors, size image.Point, deleted bool) {
	th := h.Theme()
	if s.retryBtn.Clicked(gtx) {
		s.hb.retry(s.m) // tryAgain: the pane fetches again
	}
	if s.helpLink.Clicked(gtx) {
		openURL("https://slack.com/help/contact")
	}
	es := dp(gtx, 64)
	head := textStyle{size: 22, weight: theme.Black, col: c.Text, lineH: 30}
	body := textStyle{size: 15, col: c.Text, lineH: 22}
	link := body
	link.col = c.Link
	var hdr string
	if deleted {
		hdr = msgNS.T("This message was deleted.")
	} else {
		hdr = threadsNS.T("Couldn’t load thread")
	}
	var parts []i18n.Part
	btnH := 0
	h1 := es + dp(gtx, 16) + dp(gtx, 30)
	if !deleted {
		parts = threadsNS.RT("If the problem persists, please <a>drop us a line.</a>")
		btnH = dp(gtx, 36)
		h1 += dp(gtx, 4) + dp(gtx, 22) + dp(gtx, 16) + btnH
	}
	y := max(0, (size.Y-h1)/2)
	// :mag:
	ex := (size.X - es) / 2
	if app := h.Core(); app != nil {
		url, txt, _ := app.Emoji("mag")
		if !drawEmoji(gtx, h, url, image.Rect(ex, y, ex+es, y+es)) && txt != "" {
			es := textStyle{size: 48, col: c.Text, lineH: 64}
			w := measure(gtx, th, es, txt).X
			at(gtx, (size.X-w)/2, y, func(gtx layout.Context) layout.Dimensions { return label(gtx, th, es, txt) })
		}
	}
	y += es + dp(gtx, 16)
	hw := measure(gtx, th, head, hdr).X
	at(gtx, (size.X-hw)/2, y, func(gtx layout.Context) layout.Dimensions { return label(gtx, th, head, hdr) })
	y += dp(gtx, 30)
	if deleted {
		return
	}
	y += dp(gtx, 4)
	// the body: its text, the link (Link, underlined under the pointer)
	w := 0
	for _, p := range parts {
		st := body
		if p.Tag == "a" {
			st = link
		}
		w += measure(gtx, th, st, p.Text).X
	}
	x := (size.X - w) / 2
	for _, p := range parts {
		if p.Tag != "a" {
			d := at(gtx, x, y, func(gtx layout.Context) layout.Dimensions { return label(gtx, th, body, p.Text) })
			x += d.Size.X
			continue
		}
		d := at(gtx, x, y, func(gtx layout.Context) layout.Dimensions {
			return s.helpLink.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				d := label(gtx, th, link, p.Text)
				if s.helpLink.Hovered() {
					base := d.Size.Y - d.Baseline
					fill(gtx.Ops, image.Rect(0, base+dp(gtx, 1), d.Size.X, base+dp(gtx, 2)), c.Link)
				}
				return d
			})
		})
		x += d.Size.X
	}
	y += dp(gtx, 22) + dp(gtx, 16)
	// Try Again: a primary Button (R2sM), medium
	rec := op.Record(gtx.Ops)
	gtx.Constraints.Min = image.Point{} // the button's own width, not the pane's
	bd := popups.Button(gtx, th, &s.retryBtn, popups.BtnPrimary, popups.BtnMedium, threadsNS.T("Try Again"), "", 0)
	call := rec.Stop()
	t := op.Offset(image.Pt((size.X-bd.Size.X)/2, y)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	t.Pop()
}

// loadingRepliesRow is getThreadRowsAndKeys' "loading" row while the
// replies load after some are known (reachedEnd false): "Loading
// replies…" (the threads I18n) in .p-threads_flexpane__loading, 96px
// tall, centred, 13px italic in sk_foreground_high_solid.
func (s *listState) loadingRepliesRow(gtx layout.Context, h Host, c *colors, w int) layout.Dimensions {
	th := h.Theme()
	col := c.Edited
	if th.Dark {
		col = rgb(0x818385)
	}
	ts := textStyle{size: 13, italic: true, col: col, lineH: 96}
	msg := threadsNS.T("Loading replies…")
	m := measure(gtx, th, ts, msg)
	at(gtx, (w-m.X)/2, 0, func(gtx layout.Context) layout.Dimensions { return label(gtx, th, ts, msg) })
	return layout.Dimensions{Size: image.Pt(w, dp(gtx, 96))}
}

// Slack's loading_hash_animation@2x (light and dark), the image
// FlexpaneLoading shows: 80px frames for a 40px box, 30ms each.
var (
	//go:embed assets/loading_hash_animation_2x.gif
	hashGIFLight []byte
	//go:embed assets/loading_hash_animation_2x_dark.gif
	hashGIFDark []byte
)

// hashAnim is the decoded animation, composed frame by frame (each frame
// draws over the last: disposal "none").
type hashAnim struct {
	once   sync.Once
	frames []paint.ImageOp
	ends   []time.Duration
	total  time.Duration
}

var hashAnims [2]hashAnim // light, dark

func (a *hashAnim) load(raw []byte) {
	a.once.Do(func() {
		g, err := gif.DecodeAll(bytes.NewReader(raw))
		if err != nil || len(g.Image) == 0 {
			return
		}
		bounds := image.Rect(0, 0, g.Config.Width, g.Config.Height)
		canvas := image.NewRGBA(bounds)
		for i, f := range g.Image {
			var prev *image.RGBA
			disp := byte(0)
			if i < len(g.Disposal) {
				disp = g.Disposal[i]
			}
			if disp == gif.DisposalPrevious {
				prev = image.NewRGBA(bounds)
				draw.Draw(prev, bounds, canvas, image.Point{}, draw.Src)
			}
			draw.Draw(canvas, f.Bounds(), f, f.Bounds().Min, draw.Over)
			out := image.NewRGBA(bounds)
			draw.Draw(out, bounds, canvas, image.Point{}, draw.Src)
			a.frames = append(a.frames, paint.NewImageOp(out))
			d := 30 * time.Millisecond
			if i < len(g.Delay) && g.Delay[i] > 0 {
				d = time.Duration(g.Delay[i]) * 10 * time.Millisecond
			}
			a.total += d
			a.ends = append(a.ends, a.total)
			switch disp {
			case gif.DisposalBackground:
				draw.Draw(canvas, f.Bounds(), image.Transparent, image.Point{}, draw.Src)
			case gif.DisposalPrevious:
				canvas = prev
			}
		}
	})
}

// hashSpinner draws the animation's frame for now in r, from its start,
// and asks for the frame after it (an InvalidateCmd deadline, so nothing
// redraws once the pane stops drawing it).
func hashSpinner(gtx layout.Context, dark bool, r image.Rectangle, start time.Time) {
	a, raw := &hashAnims[0], hashGIFLight
	if dark {
		a, raw = &hashAnims[1], hashGIFDark
	}
	a.load(raw)
	if len(a.frames) == 0 || a.total <= 0 {
		return
	}
	now := gtx.Now
	if now.IsZero() {
		now = time.Now()
	}
	el := now.Sub(start) % a.total
	if el < 0 {
		el = 0
	}
	i := sort.Search(len(a.ends), func(i int) bool { return a.ends[i] > el })
	i = min(i, len(a.frames)-1)
	img := a.frames[i]
	sz := img.Size()
	t := op.Offset(r.Min).Push(gtx.Ops)
	sc := op.Affine(f32.Affine2D{}.Scale(f32.Point{}, f32.Pt(float32(r.Dx())/float32(sz.X), float32(r.Dy())/float32(sz.Y)))).Push(gtx.Ops)
	img.Filter = paint.FilterLinear
	img.Add(gtx.Ops)
	cl := clip.Rect(image.Rectangle{Max: sz}).Push(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	cl.Pop()
	sc.Pop()
	t.Pop()
	gtx.Execute(op.InvalidateCmd{At: start.Add(now.Sub(start) - el + a.ends[i])})
}

// ---- Mod+J ----

// JumpToUnread is ThreadsFlexpane's onKeyDown for j with the desktop
// modifier (isDesktopApp, isCmdKey: ⌘ on macOS, Ctrl elsewhere) while
// the key focus is in the pane and no overlay is up: jumpToUnread scrolls
// firstUnreadTs's row to the list's top (scrollToKey, offset 0); without
// one it announces "No unread messages" (the threads I18n). Reports
// whether there was a reply to jump to.
func (v *ThreadView) JumpToUnread() bool {
	ts := v.s.firstUnreadTs()
	if ts == "" {
		v.announced = append(v.announced, threadsNS.T("No unread messages"))
		return false
	}
	if v.s.scrollToFind(ts, 0) {
		v.h.Invalidate()
	}
	return true
}

// Announced is what the pane's announcer said (Slack's live region;
// Clack has no screen-reader bridge yet), oldest first.
func (v *ThreadView) Announced() []string { return append([]string(nil), v.announced...) }

// firstUnreadTs is ThreadsFlexpane's: the first of the thread's
// timestamps after originalLastRead (the lastRead the pane opened with)
// that isn't the root, else originalLastRead itself; "" when the pane
// opened on a thread it doesn't follow.
func (s *listState) firstUnreadTs() string {
	lr := s.thr.open
	if lr == "" {
		return ""
	}
	for i := range s.snap.msgs {
		if ts := s.snap.msgs[i].m.TS; ts != s.ts && tsLess(lr, ts) {
			return ts
		}
	}
	return lr
}
