package views

// Activity: Slack's 2026 Activity page (/client/<team>/activity-inbox).
// Full width: a header (title, Detailed/Dense toggle, kebab, tabs All /
// DMs / Mentions / Threads / "+"), a filter bar (select-all, Unreads,
// filter menu, search) and an edge-to-edge virtualized feed. Clicking a
// row selects it and opens a 50/50 preview pane on the right (the Host's
// real thread/channel pane when it implements Panes). Measurements are
// from /tmp/ui-views-spec/activity.md.

import (
	"context"
	"image"
	"image/color"
	"log"
	"maps"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/gesture"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/expandable"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/ui/chanent"
	"github.com/some-du6e/clack/internal/ui/ctxclick"
	"github.com/some-du6e/clack/internal/ui/hovercard"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

const actMentionTypes = "at_user,at_user_group,at_channel,at_everyone,keyword,unjoined_channel_mention"

// Tabs. "" types means core's "all" view; DMs filters "all" client-side.
var (
	actTabLabels = []string{"All", "DMs", "Mentions", "Threads"}
	actTabIcons  = []string{"", "dms", "at", "threads"}
	actTabTypes  = []string{"", "", actMentionTypes, "thread_v2"}
	actSegIcons  = []string{"table", "menu"} // Detailed, Dense (ActivityFilterLayoutToggle's icons)
)

// actFilter is one checkbox row of the filter menu.
type actFilter struct {
	label, icon, types string
	dm                 bool   // restrict to DMs (client-side)
	off                bool   // not supported: drawn disabled
	trail              string // trailing icon
	nocheck            bool
}

// Slack's ActivityFilterByMenu rows (icons are Slack's SvgIcon names;
// the label keeps Slack's straight quotes).
var actFilters = [...]actFilter{
	{label: "DMs", icon: "direct-messages", dm: true},
	{label: "Mentions", icon: "mentions", types: actMentionTypes, trail: "caret-down"},
	{label: "Threads", icon: "threads", types: "thread_v2"},
	{label: `Channels set to "all new posts"`, icon: "channel", types: "channel"},
	{label: "Reactions", icon: "emoji", types: "message_reaction"},
	{label: "Invitations", icon: "paper-plane", types: "internal_channel_invite,external_channel_invite,external_dm_invite,quietly_added_to_channel"},
	{label: "Apps", icon: "apps", types: "bot_dm_bundle"},
	{label: "Reminders", icon: "reminder", types: "saved_reminder"},
}

const actFilterReactions = 4

var actExtras = [...]actFilter{
	{label: "VIP", icon: "vip"},
	{label: "Cleared items", icon: "eraser"},
	{label: "Specific channel or section", icon: "channel", off: true, nocheck: true},
}

const (
	actHeadH   unit.Dp = 87 // header (53) + tabs (33) + 1px border
	actBarTop  unit.Dp = 16 // filter bar offset below the header
	actBarH    unit.Dp = 32
	actAvatar  unit.Dp = 28
	actPeekAv  unit.Dp = 36
	actDenseAv unit.Dp = 20
	actLimit           = 20 // Slack's activity.feed limit
)

type actLoad uint8

const (
	actFresh   actLoad = iota // tab/filter change: clear and load page 1
	actRefresh                // realtime: reload page 1, keep later pages
	actMore                   // pagination: append the next page
)

type actMenu uint8

const (
	actMenuNone actMenu = iota
	actMenuFilter
	actMenuPlus
	actMenuSelect   // the select-all caret: Select all / reads / unreads, Custom select
	actMenuSettings // the header kebab (ActivitySettingsMenu)
)

// actDesc is the precomputed text of one feed row, built once per load so
// Layout doesn't re-resolve names or flatten documents every frame.
type actDesc struct {
	name      string // sender (reactor, inviter, app)
	body      string // plain body when there is no message (invites)
	prev      string // one-line preview (dense rows)
	foot      string // "Mention in #general"
	footIcon  string
	footEmoji string  // reaction emoji image (replaces footIcon)
	footAlt   string  // the reaction's ":name:", drawn when footEmoji is ""
	footName  string  // the reaction's name, resolved again at draw (reactionEmoji)
	footBold  bool    // footer is a bold label ("App")
	reacted   bool    // the pill is "Reacted" followed by the emoji
	pill      bool    // the row has a footer (text or its type icon)
	footText  bool    // the footer has text (ft)
	ft        actFoot // the footer's text parts
	loc       string  // Dense: the location column
	locIcon   string  // Dense: an icon before loc (a list's lists icon)
	locOn     bool
	typeIcon  string // Dense: the 20px type icon after the status
	list      *actListBody
	nameDense string // the sender in Dense rows ("Ana +2")
	// nameBlank: an empty name is blank, not BaseMissingMember's bar
	// (BaseInviteSenderName names an inviter the store can't name "")
	nameBlank bool
	team      string // a Slack Connect inviter's organisation, after the name
	teamIcon  string // its icon (TeamIcon, 16px), in both densities
	subtext   string // before the message body ("You: ", "Ana Example: ")
	lines     int    // the body's line cap (0: the density's)
	subReact  bool   // ReactionContent's "Reacted {emoji} to:" / "Reacted to:"
	avatar    string
	tile      bool // channel tile instead of an avatar
	at        time.Time
	when      string // non-relative timestamp (timestamp_variant_wide)
	// whenNarrow is when's narrow variant (timestamp_variant_narrow: a
	// container 285px or narrower, the Dense timestamp)
	whenNarrow string
	title      string // conversation title ("" while a channel's name loads)
	// ent is a channel conversation's InlineChannelEntity (entOn), which
	// the footer (ft.ent) and the Dense location (locEnt) draw
	ent    chanent.Ent
	entOn  bool
	locEnt bool
	topic  string
	thread string // thread ts the item opens into
	invite bool
	dm     bool
	hay    string // lower-cased search haystack
	// waits are the members (and bots) the row named without a name yet
	// (missing_member.go): the sender's bar, a participant's, a group
	// DM's member left out of its title. "names" listing one describes
	// the row again (membersIn).
	waits []string
	// reads are all the members the description looked up: a "user"
	// event for one describes the row again (activity_settle.go)
	reads []string
}

type actRow struct {
	click widget.Clickable
	check widget.Clickable // the triage row's checkbox (RowCheckbox)
	bar   widget.Clickable // hover area of the action bar
	btns  [actBtnCount]widget.Clickable
	// btnTips are the buttons' tooltips (MessageActionButton's label);
	// menu is the More actions menu the bar opened, which holds the bar
	// up while it is open (ActionsOverflowMenu's setActionsVisible)
	btnTips [actBtnCount]popups.TipState
	menu    interface{ Dismissed() bool }
	// clickLater is a click whose press came in the same frame, decided
	// in the next (ControlledClick's marks are this frame's layout's)
	clickLater, clickSplit bool
	clickFrame             uint64   // the frame it came in (frameNo)
	ctx                    struct{} // the row's context-menu press target
	d                      actDesc
	built                  bool
	gen                    uint64 // i18n.Gen d was described in

	// This frame's row context, read by the Slack boundaries
	// (ActivityItem and its parts) through method expressions.
	v       *Activity
	it      *core.ActivityItem
	key     string
	unread  bool
	cur     *actDesc // d, or pd when a plugin overrode msg
	pd      actDesc
	nameW   font.Weight
	nameCol color.NRGBA
	nameMax int // dense rows: the name's width cap (px)
	bodyCol color.NRGBA
	// Overrides from ActivityThread (BetterBlock): the message the row
	// previews instead of it.Msg, and the unread count.
	pm    *core.Message
	tm    *core.Message // the last thread message pm was looked up as
	count int

	// a plugin's text for the item's message (ActivityItem's msg,
	// textOverride), parsed: the preview after pm
	om     *core.Message
	ovSrc  *core.Message
	ovText string
	ovMsg  core.Message

	// The item as the row draws it (activity_msgs.go rowItem): its
	// message and thread root the newest copies Activity has, where they
	// came from (liSrc: 0 the feed's), and where the copies d was
	// described from came from (dSrc).
	li          core.ActivityItem
	liSrc, dSrc [2]uint64
	// msgGone: there's no message to draw (deleted, or Slack has none:
	// isNonExistent), so no body and no shimmer
	msgGone bool
	// what the row sent ActivityItem and ActivityThread of its message,
	// each level apart (a plugin's rewrite in ActivityItem is what the
	// row hands the components inside it, not props it sent ActivityItem:
	// activity_msgs.go sentSet)
	itemSent, threadSent sentSet
	// threadRev is the revision of the ActivityThread props, new with
	// each messageTs (threadRevTS), unique across rows (actThreadRevs): a
	// tree carrying another one was rendered from props before the
	// item's; revSent is the msg ts each of the latest ones sent
	// (slick.go threadOverride)
	threadRev   uint64
	threadRevTS string
	revSent     []actRevSent

	// nameHov is Slack's ProfileHoverTrigger on a reaction row's reactor
	// (ActivityItemMember in "X reacted to your message").
	nameHov hovercard.Trigger
	// missTip is the sender's BaseMissingMember tooltip (missing_member.go)
	missTip missTip

	// The read row's mark (actMark) and its tooltip; the Detailed
	// reminder's Mark Complete button; the invite's text actions.
	mark         actMark
	markOK       bool
	markHov      gesture.Hover
	markTipState popups.TipState
	// the typing dots' tooltip (typingStatus)
	typeHov  gesture.Hover
	typeTip  popups.TipState
	complete widget.Clickable
	invC     [3]widget.Clickable

	// The agent's status (agent_status_in_activity): processing or
	// suspended, until when processing holds; its tooltip.
	agent      string
	agentUntil time.Time
	agentHov   gesture.Hover
	agentTip   popups.TipState

	// The agent entry's Block Kit actions (activity_leftovers.go): its
	// element host, the block's size last frame and the press target over
	// the buttons it drew.
	actRq   actRowActions
	actEls  *actActionsEls
	actSize image.Point
	actTag  struct{}
	// where the hover bar went last (its top on the row, its right inset)
	barY, barRight int
	// The super narrow Dense row's borders this frame (the container's
	// border-top unless --follows-divider; border-bottom unless --selected
	// or --precedes-header), the Dense content box's middle (the hover
	// bar's top 50%) and the parts' last layout.
	snTop, snBottom bool
	// the list position the row components are told (multiProps)
	idx                                      int
	hasFocus, followsDivider, precedesHeader bool
	denseMid                                 int
	dn                                       actDenseBox
}

// actDenseBox is a Dense row's last layout in px: the leading block's
// width, the sender's room, the status and type icon, the message, the
// location and the time (the "·" included on the super narrow second
// line), the lines and the row's height.
type actDenseBox struct {
	lead, name, status, typeIcon, msg, loc, time, lines, h int
}

// Activity is the Activity view.
type Activity struct {
	base

	tabs  *tabs
	strip actTabStrip // the tab strip's drag and badges (activity_tabs.go)
	pageW int         // the page's width: the view, or its sidebar column (activity_panel.go)
	plus  widget.Clickable
	plusX int
	seg   [2]widget.Clickable
	dense bool
	// frameAt and frameN count the frames the view laid out, for a host
	// without a frame count (frameNo)
	frameAt time.Time
	frameN  uint64
	// superNarrow is ActivityList's isSuperNarrowDense this frame (eH: the
	// list's width under 625px; never in the peek, which has no column
	// width): the list's --super_narrow_dense, the Dense row on two lines.
	// denseLoc is --activity_single_line_location_width (actDenseLoc).
	superNarrow bool
	denseLoc    int
	kebab       widget.Clickable

	// Bulk selection (ActivityFilterBulkAction, activity_bulk.go): picked
	// holds the selected item keys (P0K2 bulkItems), bulkMode is Custom
	// select's bulk action mode, serverAll server-side select-all, lastBulk
	// the last row picked (Shift ranges).
	bulkMode, serverAll             bool
	lastBulk                        string
	picked                          map[string]bool
	selAllBtn, selMenuBtn           widget.Clickable
	selC                            [4]widget.Clickable
	bulkRead, bulkClear, bulkUnread widget.Clickable
	bannerLink                      widget.Clickable
	setC                            [4]widget.Clickable // Settings menu rows
	emptyPick                       int                 // which random "all caught up" Unreads empty state

	// Saved views (activity_views.go): the VIP filter and the view's
	// sections and channels (with filters, unread and showCleared: the
	// view's actState), the custom views, the hidden default types, each
	// view's filters by key, the tab strip's slots and their context
	// targets, the global sort, the header sort and the settings menu's
	// Sort and Density rows, the filter menu's view buttons; selUnread is
	// the opened row's unread state when it was opened.
	vip                        bool
	sections, channels         []string
	customs                    []core.ActivityView
	hidden                     map[string]bool
	stateOf                    map[string]actState
	viewIdx                    map[string]int // a view's place in activity.views' answer
	slots                      []int
	tabCtx                     []actTabCtx
	viewsLoaded                bool
	globalSort                 string
	sortBtn                    widget.Clickable
	setSortC, setDenseC        [2]widget.Clickable
	saveViewBtn, deleteViewBtn widget.Clickable
	selUnread                  bool
	lastViewModal              *actViewModal // the save-view modal last opened (tests)

	// Keyboard (activity_keys.go): the list's focus target, whether it
	// has the focus and came by keyboard (the ring), the focused row and
	// the change ⌘Z undoes.
	kbTag             actKbTag
	kbFocused, kbMode bool
	focusKey          string
	lastUndo          *actUndo
	focusList         bool // the list takes the focus at its next draw (FocusList, openStep)

	// Live updates (activity_live.go): the newest unread entry the
	// "New activity" banner announces.
	newUnreadTS string
	bannerNew   widget.Clickable
	// msgs are the page's messages as the socket and the message lists
	// on screen have them now (activity_msgs.go)
	msgs actMsgs

	unread    toggle
	filterBtn widget.Clickable
	filterX   int

	// The filter menu (activity_filters.go): the mention sub-filters, the
	// automation filters (filterExcludeAutomationsSelected /
	// filterAutomationsOnlySelected) and showFilterIn (the bar's "In"
	// picker, activity_in.go), with the menu's own state.
	subs               [actSubN]bool
	exclAuto, autoOnly bool
	showIn             bool
	fl                 actFilterUI
	in                 actInPicker

	searchBtn widget.Clickable
	searchOn  bool
	query     *search

	menu        actMenu
	scrim       widget.Clickable
	menuBg      widget.Clickable
	menuClose   widget.Clickable
	filters     [len(actFilters)]bool
	filterC     [len(actFilters)]widget.Clickable
	extraC      [len(actExtras)]widget.Clickable
	showCleared bool
	plusC       []widget.Clickable // the "+" menu's rows (plusItems)

	data async[core.ActivityPage]
	// live is the keys realtime entries upserted since the latest load
	// went out (liveUpsert writes them, that load's merge reads them)
	live struct {
		mu   sync.Mutex
		keys map[string]bool
	}
	list     widget.List
	pk       actPeek // the rail's Activity peek (activity_peek.go)
	rows     map[string]*actRow
	rowsPrev map[string]*actRow // the rows before a fresh load, for what they sent (rowFor)
	override map[string]bool    // local read state: true = read, false = unread
	cleared  map[string]bool
	// visSel is the opened row the latest rebuild kept under Unreads
	// (actUnreadsHides): a new selection or none rebuilds the list.
	visSel  string
	notes   actNotes
	patchOn bool
	// shown: whether the page or its peek drew in the latest frame; its
	// realtime watcher redraws only then (watchItems)
	shown    shownTracker
	shimmers int             // the loading shimmers drawn so far (shimmerLine)
	wmu      sync.Mutex      // serializes core activity writes
	listsReq map[string]bool // lists asked for so list rows can name their item
	// densityReq: the saved layout was asked for (activity.views);
	// densitySet: the user picked one since, which wins over the answer.
	densityReq, densitySet bool
	// With activity_global_settings off each tab is a saved view with its
	// own density (activity.views; updateActivityViewsByApi saves it with
	// activity.views.update, except for All): views by tab, their density.
	views     [len(actTabIDs)]core.ActivityView
	viewDense [len(actTabIDs)]bool

	// zeroRead are the rows the badges' zero marked read (readAllLocal),
	// each with the loads started by then: an answer of a load started
	// later that lists the row has the server's state, which wins
	// (settle); the rows it doesn't list (older pages a refresh keeps, a
	// page after) keep the mark. fresh is the latest load's answer's keys,
	// written by its goroutine (freshMu).
	zeroRead map[string]uint64
	loads    uint64
	freshMu  sync.Mutex
	fresh    actAnswered

	// pending is the marks whose writes are out (activity_marks.go)
	pending actPending

	// Reminder rows' saved items (saved.get), by compound key: known,
	// non-existent, asked for; the files reminder footers name.
	saved      map[string]core.SavedItem
	savedGone  map[string]bool
	savedReq   map[string]bool
	fileReq    map[string]bool
	fileTitles map[string]string
	// clearAll is the "Notifications cleared." toast (realtime
	// activity_clear_all_completed); offline: the last page failed for
	// want of a network (ActivityRowLoader's offline indicator).
	clearAll actClearToast
	offline  bool
	// forked is the open IgnoreForkedModal's two choices (tests press
	// them; the modal's rows call them).
	forked     [2]func()
	flights    scFlights // the invites whose Accept flow runs (sc_invite_actions.go)
	flightWake wake      // their loading spinners' frames

	// undo is the "cleared" snackbar after Clear, with its Undo link.
	undo struct {
		item  core.ActivityItem
		key   string
		until time.Time
		btn   widget.Clickable
	}
	vis   []int // indices into the page after client-side filters; -1-i is Slack's day divider before item i
	visN  int
	dirty bool
	w     watcher

	mode         actLoad
	wasBusy      bool
	loadedFrom   core.ActivityPage // the page the last load started from (settle)
	paging       bool
	pageCursor   string
	failedCursor string
	retry        widget.Clickable
	retryMore    widget.Clickable
	more         actMoreGate // when the list reads its next page by itself
	showAll      widget.Clickable

	sel      core.ActivityItem
	selLive  actRow // liveCopy's buffers: sel's (previewBody), the focused row's (focusedItem)
	keyLive  actRow
	selKey   string
	selOK    bool
	selSec   bool // the item opened in the app's secondary column (activity_panel.go)
	selOut   bool // the app took the item (its column or the split view): no pane in the view
	selDesc  actDesc
	open     widget.Clickable
	nameBtn  widget.Clickable
	closeBtn widget.Clickable
	prevList widget.List

	// paneFileKey is the item whose click the persistent detail panel's
	// pane opened as a canvas or list (activity_canvas.go paneFileJump);
	// paneLast is what the pane drew last, which it keeps drawing while a
	// jump resolves (nil: ActivityEmptyView, or the preview it can't keep)
	paneFileKey string
	paneLast    layout.Widget

	locGen uint64 // i18n.Gen the rows were built in

	// typing is who's typing where, for the status column (rZx3 z8;
	// activity_rows.go); stk the sticky section header (Eojr e5).
	typing actTyping
	stk    actStickyHdr
	// lo is the tab strip's More, the tooltips and the sort button's
	// "new" badge (activity_leftovers.go).
	lo actLeftovers
}

// NewActivity builds the Activity view; it loads on first Layout.
func NewActivity(h Host) *Activity {
	v := &Activity{
		// its rows' expandables: the page's wS({id: ACTIVITY_PAGE})
		base:     newBaseIn(h, expandable.ViewActivityPage),
		tabs:     newTabs(actTabLabels...),
		query:    newSearchIn(nsActivity, "Type to filter"), // ActivityFilterSearch
		rows:     map[string]*actRow{},
		override: map[string]bool{},
		cleared:  map[string]bool{},
		picked:   map[string]bool{},
		hidden:   map[string]bool{},
		stateOf:  map[string]actState{},

		saved:      map[string]core.SavedItem{},
		savedGone:  map[string]bool{},
		savedReq:   map[string]bool{},
		fileReq:    map[string]bool{},
		fileTitles: map[string]string{},
	}
	v.tabs.Tr = v.tabTr
	v.list.Axis = layout.Vertical
	v.prevList.Axis = layout.Vertical
	return v
}

// watchItems collects realtime "activity" events that carry an item, so
// Layout can patch the loaded row (read state from another client, or the
// echo of our own write) without waiting for the throttled reload.
func (v *Activity) watchItems() {
	if v.patchOn {
		return
	}
	v.patchOn = true
	ch, _ := v.h.Core().Subscribe()
	go func() {
		for ev := range ch {
			if ev.Type == "typing" || ev.Type == "message" {
				// the status column's typing indicator (rZx3 z8), for the
				// rows on screen
				if v.typing.apply(ev, v.h.Core().Self().ID) && v.shown.shown(v.h) {
					v.h.Invalidate()
				}
				continue
			}
			if v.msgs.wakes(ev) {
				// a message on the page changed (an edit, a vote's
				// chat.update, a reaction, a deletion): the next frame
				// reads it from core's log, no feed reload
				// (activity_msgs.go)
				if v.shown.shown(v.h) {
					v.h.Invalidate()
				}
				continue
			}
			// Off screen the page takes realtime changes for its next
			// draw without drawing now, one pending pass of each kind
			// however many come (a busy workspace's socket)
			shown := v.shown.shown(v.h)
			if v.noteStale(ev) && shown { // a profile, conversation or team change (activity_settle.go)
				v.h.Invalidate()
			}
			if ev.Type == "user" || ev.Type == "team" {
				continue
			}
			if ev.Type == "conv" {
				// channel_updated: an agent session's status (the rows'
				// agent status) may have changed
				v.notes.mu.Lock()
				if !v.notes.dirtyQueued {
					v.notes.dirtyQueued = true
					v.notes.fns = append(v.notes.fns, func() {
						v.notes.mu.Lock()
						v.notes.dirtyQueued = false
						v.notes.mu.Unlock()
						v.dirty = true
					})
				}
				v.notes.mu.Unlock()
				if shown {
					v.h.Invalidate()
				}
				continue
			}
			if ev.Type == "names" {
				// core looked a conversation up (LookupConv) or named
				// channels in the background: the rows waiting for a
				// channel's name read it again, as Slack's entities
				// render again once the fetch upserts the channel; the
				// member fetcher's (and bots.info's) carry the people a
				// row drew without a name (membersIn)
				ids := ev.Users
				if len(ids) > 0 {
					conv := actConvIDs(ids)
					v.notes.mu.Lock()
					if conv && !v.notes.namesQueued {
						v.notes.namesQueued = true
						v.notes.fns = append(v.notes.fns, func() {
							v.notes.mu.Lock()
							v.notes.namesQueued = false
							v.notes.mu.Unlock()
							v.namesIn()
						})
					}
					if v.notes.members == nil {
						v.notes.members = map[string]bool{}
					}
					if len(v.notes.members) == 0 {
						v.notes.fns = append(v.notes.fns, func() {
							v.notes.mu.Lock()
							ids := make([]string, 0, len(v.notes.members))
							for id := range v.notes.members {
								ids = append(ids, id)
							}
							clear(v.notes.members)
							v.notes.mu.Unlock()
							v.membersIn(ids)
						})
					}
					for _, id := range ids {
						v.notes.members[id] = true
					}
					v.notes.mu.Unlock()
					if shown {
						v.h.Invalidate()
					}
				}
				continue
			}
			if ev.Type == "activity_badges" && ev.Name == core.ActivityBadgesZero {
				// badge_counts_updated summing to 0: the unread rows are
				// read, locally (readAllLocal), in order with the
				// realtime entries around it, and once however many come
				// before the next draw
				v.notes.mu.Lock()
				if n := len(v.notes.items); n == 0 || !v.notes.items[n-1].zero {
					v.notes.items = append(v.notes.items, actPatch{zero: true})
				}
				v.notes.mu.Unlock()
				if shown {
					v.h.Invalidate()
				}
				continue
			}
			if ev.Type == "thread_read" || ev.Type == "marked" {
				// a thread's last read (thread_marked, the viewer's
				// subscriptions.thread.mark) or a conversation's
				// (channel_marked, conversations.mark): its rows up to it
				// are read now, in order with the entries around it
				// (activity_marks.go)
				if ev.Channel != "" && ev.TS != "" {
					v.notes.mu.Lock()
					v.notes.items = append(v.notes.items, actPatch{read: &actReadUpTo{ch: ev.Channel, thread: ev.ThreadTS, cursor: ev.TS, gen: ev.BadgesGen}})
					v.notes.mu.Unlock()
					if shown {
						v.h.Invalidate()
					}
				}
				continue
			}
			if actMissed(ev) {
				v.queueReread(ev.Type, shown)
				continue
			}
			if ev.Type != "activity" {
				continue
			}
			// handleActivityRTMEvent: activity_deleted drops the entry,
			// activity_updated carries it (activity_invalidated reloads,
			// through the watcher).
			v.notes.mu.Lock()
			switch {
			case ev.Name == "activity_deleted" && ev.ID != "":
				v.notes.gone = append(v.notes.gone, ev.ID)
			case ev.Name == "activity_clear_all_completed" && ev.ID != "":
				key := ev.ID
				v.notes.fns = append(v.notes.fns, func() { v.clearAllCompleted(key) })
			case ev.Name == "activity_invalidated":
				// activityInvalidated: fetch the feed again
				v.notes.fns = append(v.notes.fns, func() {
					if !(v.data.busy() && v.mode == actFresh) {
						v.load(actRefresh)
					}
				})
			case ev.Name == "activity_views_updated":
				raw := ev.Raw
				v.notes.fns = append(v.notes.fns, func() { v.viewsEvent(raw) })
			case ev.Activity != nil:
				v.notes.items = append(v.notes.items, actPatch{it: *ev.Activity})
			}
			v.notes.mu.Unlock()
			v.h.Invalidate()
		}
	}()
}

// actMissed reports whether ev means entries may have come that the list
// never heard of: a slow reconnect (zKj6's activity fetch managers,
// markStaleAfterSlowReconnect; a fast one replays what it missed), a poll
// with the socket off or down, or events dropped on their way here. Core
// reads the badge's counts again then, so a list that didn't stayed old
// under a new badge.
func actMissed(ev core.Event) bool {
	switch ev.Type {
	case "connection":
		return ev.Connected && !ev.Fast
	case "poll", "resync":
		return true
	}
	return false
}

// queueReread fetches the feed again at the next draw, once however many
// gaps come before it (the event goroutine).
func (v *Activity) queueReread(why string, shown bool) {
	v.notes.mu.Lock()
	if !v.notes.rereadQueued {
		v.notes.rereadQueued = true
		v.notes.fns = append(v.notes.fns, func() {
			v.notes.mu.Lock()
			v.notes.rereadQueued = false
			v.notes.mu.Unlock()
			if !(v.data.busy() && v.mode == actFresh) {
				log.Printf("activity: reading the feed again (%s)", why)
				v.load(actRefresh)
			}
		})
	}
	v.notes.mu.Unlock()
	if shown {
		v.h.Invalidate()
	}
}

// actConvIDs reports whether ids hold a conversation's (a "names" event
// after a channel lookup; the member fetcher's carry users, a message
// slug's answer "channel/ts": the slug reads it as it draws).
func actConvIDs(ids []string) bool {
	for _, id := range ids {
		if core.IsMessageKey(id) {
			continue
		}
		if strings.HasPrefix(id, "C") || strings.HasPrefix(id, "G") || strings.HasPrefix(id, "D") {
			return true
		}
	}
	return false
}

// namesIn describes again the rows whose channel was still loading
// (the unknown stub's bar), keeping their widgets: core has the channel
// now, or knows it can't have it.
func (v *Activity) namesIn() {
	for _, r := range v.rows {
		if r.built && r.d.entOn && r.d.ent.Loading() {
			r.built = false
			v.dirty = true
		}
	}
}

// membersIn describes again the rows that drew a member (or a bot) "names"
// lists without a name (actDesc.waits), keeping their widgets: the store
// has them now, or knows they don't exist, as Slack's rows render again
// once the fetch upserts the member.
func (v *Activity) membersIn(ids []string) {
	for _, r := range v.rows {
		if r.built && namesAny(r.d.waits, ids) {
			r.built = false
			v.dirty = true
		}
	}
}

// applyPatches updates loaded rows from realtime activity items, and the
// badges' zero, in the order the socket brought them: the server's read
// state replaces any local override for that row.
func (v *Activity) applyPatches() {
	v.notes.mu.Lock()
	items, gone := v.notes.items, v.notes.gone
	v.notes.items, v.notes.gone = nil, nil
	v.notes.mu.Unlock()
	if len(items) == 0 && len(gone) == 0 {
		return
	}
	v.data.mutate(func(p *core.ActivityPage) {
		if len(gone) > 0 {
			drop := map[string]bool{}
			for _, k := range gone {
				drop[k] = true
			}
			kept := p.Items[:0:0]
			for i := range p.Items {
				if it := &p.Items[i]; !drop[actKey(it)] && !drop[it.Key] {
					kept = append(kept, *it)
				}
			}
			p.Items = kept
		}
		for _, in := range items {
			if in.fn != nil {
				in.fn()
			} else if in.read != nil {
				v.readUpTo(p, *in.read) // activity_marks.go
			} else if in.zero {
				v.readAllLocal(p)
			} else {
				v.liveUpsert(p, in.it) // activity_live.go
			}
		}
	})
	v.dirty = true
}

// Layout draws the view.
func (v *Activity) Layout(gtx C) D {
	v.shown.mark(v.h)
	v.frame()
	v.watchItems()
	v.loadDensity()
	if !v.data.started() {
		v.load(actFresh)
	}
	v.notes.drain(v.h)
	v.applyPatches()
	v.applyMsgs(gtx) // activity_msgs.go
	if v.viewsLoaded {
		v.syncTabs()
	}
	v.keys(gtx)
	v.tabMenus(gtx)
	v.update(gtx)
	v.settle()

	st := actPageClass.Enter(gtx, 0, 0)
	defer st.Leave()
	size := gtx.Constraints.Max
	fill(gtx, image.Rectangle{Max: size}, st.Background(v.p.Bg))
	if v.h.Core().ActivityRemovePersistentDetailPanel() {
		// the inbox is the Primary view; an opened item is a secondary
		// view beside it (main's pane)
		v.pageW = size.X
		layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(v.head),
			layout.Flexed(1, v.main),
		)
	} else {
		v.persistentLayout(gtx) // activity_panel.go
	}
	v.undoBar(gtx)
	v.clearAllToast(gtx)
	v.menus(gtx)
	return D{Size: size}
}

// update handles input that changes what is loaded or shown.
func (v *Activity) update(gtx C) {
	before := v.uiState()
	defer func() {
		// Input handled here can change what the rest of this frame (or
		// the previous one) drew: make sure the change reaches the screen.
		if v.uiState() != before {
			gtx.Execute(op.InvalidateCmd{})
		}
	}()
	reload := false
	prev := v.slot()
	if v.tabs.update(gtx) {
		v.switchView(prev) // activity_views.go: each view keeps its filters and layout
		reload = true
	}
	if v.unread.Update(gtx) {
		reload = true
	}
	if v.retry.Clicked(gtx) {
		reload = true
	}
	if v.retryMore.Clicked(gtx) {
		v.failedCursor = ""
		v.more = actMoreGate{} // "Load more" reads the next page now
	}
	if v.showAll.Clicked(gtx) {
		// "Show all activity": the All view, nothing filtered
		was := v.slot()
		v.tabs.Sel = 0
		if was != 0 {
			v.switchView(was)
		}
		v.setState(actState{})
		v.query.ed.SetText("")
		reload = true
	}
	if v.kebab.Clicked(gtx) {
		v.menu = actToggleMenu(v.menu, actMenuSettings)
	}
	if v.sortBtn.Clicked(gtx) {
		// the header's ActivityFilterSort (bottom-right of its 28px button)
		v.sortMenu(image.Pt(v.pageWidth(gtx)-gtx.Dp(16+28+8), gtx.Dp(14+28+4)))
	}
	v.bulkClicks(gtx) // activity_bulk.go
	v.settingsClicks(gtx)
	if v.filterBtn.Clicked(gtx) {
		v.menu = actToggleMenu(v.menu, actMenuFilter)
	}
	if v.plus.Clicked(gtx) {
		v.plusClick()
	}
	if v.scrim.Clicked(gtx) || v.menuClose.Clicked(gtx) {
		v.menu = actMenuNone
	}
	if v.menuClicks(gtx) { // activity_filters.go
		reload = true
	}
	if v.inClicks(gtx) { // activity_in.go
		reload = true
	}
	if v.undo.btn.Clicked(gtx) && !v.undo.until.IsZero() {
		v.unclear(&v.undo.item, v.undo.key)
		v.undo.until = time.Time{}
	}
	v.plusClicks(gtx) // activity_views.go
	if v.searchBtn.Clicked(gtx) {
		v.searchOn = !v.searchOn
		if v.searchOn {
			gtx.Execute(key.FocusCmd{Tag: &v.query.ed})
		} else {
			v.query.ed.SetText("")
			v.dirty = true
		}
	}
	if v.searchOn {
		if _, changed, _ := v.query.update(gtx); changed {
			v.dirty = true
		}
	}
	if v.closeBtn.Clicked(gtx) {
		v.closeSecondary() // the detail's close, drawn in the app's column
		v.selOK = false
	}
	v.followSecondary() // activity_panel.go
	if v.selOK && v.sel.Channel != "" && (v.open.Clicked(gtx) || v.nameBtn.Clicked(gtx)) {
		if v.selDesc.thread != "" {
			v.h.OpenThread(v.sel.Channel, v.selDesc.thread)
		} else {
			v.h.Navigate("c/" + v.sel.Channel)
		}
	}
	if reload {
		v.endSelect()
		v.emptyPick = int(time.Now().UnixNano() % int64(len(actUnreadsEmpty)))
		v.load(actFresh)
	}
}

// actUI is the input-driven view state compared around update.
type actUI struct {
	showIn, subOpen, inOpen                bool
	menu                                   actMenu
	sel, search, triage, dense, unread, cl bool
	picked                                 int
	tab, filters                           int
	vip, serverAll                         bool
}

func (v *Activity) uiState() actUI {
	return actUI{showIn: v.showIn, subOpen: v.fl.subOpen, inOpen: v.in.pick.open, menu: v.menu, sel: v.selOK, search: v.searchOn, triage: v.triage(), dense: v.dense, picked: len(v.picked),
		unread: v.unread.Value, cl: v.showCleared, tab: v.tabs.Sel, filters: v.filterCount(), vip: v.vip, serverAll: v.serverAll}
}

func actToggleMenu(cur, m actMenu) actMenu {
	if cur == m {
		return actMenuNone
	}
	return m
}

// filterCount is the "(N)" shown on the filter menu button: m+ho eZ,
// the active filters (3x6A ug: Unreads, the automation filters, every
// type, a mention sub-filter each, VIP, Cleared items) without the
// specific channels and, on the All tab and the default views, Unreads.
func (v *Activity) filterCount() int {
	n := 0
	for _, on := range v.filters {
		if on {
			n++
		}
	}
	for _, on := range v.subs {
		if on {
			n++
		}
	}
	if v.exclAuto {
		n++
	}
	if v.autoOnly {
		n++
	}
	if v.showCleared {
		n++
	}
	if v.vip {
		n++
	}
	if _, ok := v.customView(); ok && v.unread.Value {
		n++ // eZ keeps Unreads in a custom view's count
	}
	return n
}

func (v *Activity) dmOnly() bool {
	if v.slot() == 1 {
		return true
	}
	for i, f := range actFilters {
		if f.dm && v.filters[i] {
			return true
		}
	}
	return false
}

// types returns the activity.feed types for the tab and filter menu, and
// whether the combination can't match anything.
func (v *Activity) types() (string, bool) {
	tab := ""
	if s := v.slot(); s < len(actTabTypes) {
		tab = actTabTypes[s]
	}
	var fl []string
	for i, f := range actFilters {
		if i == actRowMentions {
			if t := v.curState().mentionFeedTypes(); t != "" {
				fl = append(fl, t)
			}
			continue
		}
		if v.filters[i] && f.types != "" {
			fl = append(fl, f.types)
		}
	}
	if len(fl) == 0 {
		return tab, false
	}
	ft := strings.Join(fl, ",")
	if tab == "" {
		return ft, false
	}
	x := actIntersect(tab, ft)
	return x, x == ""
}

func actIntersect(a, b string) string {
	in := map[string]bool{}
	for _, t := range strings.Split(b, ",") {
		in[t] = true
	}
	var out []string
	for _, t := range strings.Split(a, ",") {
		if in[t] {
			out = append(out, t)
		}
	}
	return strings.Join(out, ",")
}

// settle runs once after each load finishes: rebuilds the cached text of
// the rows the answer changed (activity_settle.go) and records a failed
// pagination cursor so it is not retried in a loop.
func (v *Activity) settle() {
	if !v.wasBusy || v.data.busy() {
		return
	}
	v.wasBusy = false
	page, _, err := v.data.get()
	if err == nil {
		// the rows the answer lists, from a load started after the
		// badges' zero marked them, are as the server has them now
		v.freshMu.Lock()
		f := v.fresh
		v.freshMu.Unlock()
		for k := range f.keys {
			if at, ok := v.zeroRead[k]; ok && f.load > at {
				delete(v.zeroRead, k)
			}
		}
	}
	v.unbuildChanged(v.loadedFrom, page)
	v.loadedFrom = core.ActivityPage{}
	v.dirty = true
	v.offline = err != nil && actOffline(err)
	if v.paging {
		v.paging = false
		if err != nil {
			v.failedCursor = v.pageCursor
		}
	}
}

func (v *Activity) load(mode actLoad) {
	c := v.h.Core()
	v.startMsgs() // the page's messages change from here on (activity_msgs.go)
	types, none := v.types()
	opts := core.ActivityOpts{View: "all", Types: types, Unread: v.unread.Value, Archived: v.showCleared, Limit: actLimit,
		Priority: v.vip, SectionIDs: v.sections, ChannelIDs: v.channels, Mode: v.feedMode(),
		ExcludeAutomations: v.exclAuto, AutomationsOnly: v.autoOnly}
	// An earlier load whose answer landed but no frame has settled (the
	// peek opened again off screen, an activity_invalidated reload that
	// notes.drain runs before settle) is settled first, so the rows built
	// before it see what it changed; one still out (this load cancels it)
	// leaves loadedFrom as it was, the page the rows were built from.
	v.settle()
	old, _, _ := v.data.get()
	if !v.wasBusy {
		v.loadedFrom = old // settle compares the answer with it
	}
	if mode == actMore {
		opts.Cursor = old.Next
		v.pageCursor = old.Next
	}
	if mode != actMore {
		v.more = actMoreGate{} // a new list pages by itself again
	}
	if mode == actFresh {
		// the rows start over, what each sent its patched components
		// aside: slackc keeps a same-$key root's tree a few seconds, and
		// a tree from before is judged by what the row sent then (rowFor)
		v.rowsPrev = v.rows
		v.rows = map[string]*actRow{}
		v.list.Position = layout.Position{}
		v.failedCursor = ""
		v.vis = v.vis[:0]
		v.dirty = true
	}
	// how the answer joins the list (tsND O upsertActivityItems,
	// activity_order.go), as it is when the answer lands: a page is merged
	// in, the page's copies winning (but a realtime entry's newer one), and
	// the list sorted. A reload keeps actReloadKeeps' rows besides the page
	// (the list's keys now: keysBeforeRefresh; under Unreads the rows you
	// marked unread here: pendingUnreadMarkKeys). A fresh list starts
	// empty, so it keeps only what came in on the socket while the request
	// was out.
	up := actUpsertOpts{reload: mode == actRefresh, sticky: opts.Unread, vip: v.sortVIP()}
	if mode == actRefresh {
		up.before = make(map[string]bool, len(old.Items))
		for i := range old.Items {
			up.before[actKey(&old.Items[i])] = true
		}
		if opts.Unread {
			up.unreadMarks = map[string]bool{}
			for k, read := range v.override {
				if !read {
					up.unreadMarks[k] = true
				}
			}
		}
	}
	// the keys a realtime entry upserts from here on (liveUpsert): newer
	// than this request's answer
	v.live.mu.Lock()
	clear(v.live.keys)
	v.live.mu.Unlock()
	v.mode, v.paging, v.wasBusy = mode, mode == actMore, true
	v.loads++ // zeroRead: what this load's answer lists is the server's state from now
	load := v.loads
	v.data.loadMerge(v.h, mode != actFresh, func(ctx context.Context) (core.ActivityPage, error) {
		if none {
			return core.ActivityPage{}, nil
		}
		p, err := c.Activity(ctx, opts)
		if err != nil {
			return p, err
		}
		v.noteFresh(load, p.Items)
		return p, nil
	}, func(cur, p core.ActivityPage) core.ActivityPage {
		v.live.mu.Lock()
		if len(v.live.keys) > 0 {
			up.touched = maps.Clone(v.live.keys)
		}
		v.live.mu.Unlock()
		return actUpsertPage(p, cur, up)
	})
}

// actAnswered is a load's answer's keys: the rows it read from the server.
type actAnswered struct {
	load uint64
	keys map[string]bool
}

// noteFresh records the keys load's answer lists (its goroutine), for
// settle: a later load's answer replaces an earlier one's.
func (v *Activity) noteFresh(load uint64, items []core.ActivityItem) {
	keys := make(map[string]bool, len(items))
	for i := range items {
		keys[actKey(&items[i])] = true
	}
	v.freshMu.Lock()
	if load >= v.fresh.load {
		v.fresh = actAnswered{load: load, keys: keys}
	}
	v.freshMu.Unlock()
}

// actTSLess compares Slack timestamps ("1730000000.123456") numerically.
func actTSLess(a, b string) bool {
	as, af, _ := strings.Cut(a, ".")
	bs, bf, _ := strings.Cut(b, ".")
	if len(as) != len(bs) {
		return len(as) < len(bs)
	}
	if as != bs {
		return as < bs
	}
	for len(af) < len(bf) {
		af += "0"
	}
	for len(bf) < len(af) {
		bf += "0"
	}
	return af < bf
}

// actRefs merges conversation refs into a new map (never mutating maps the
// UI goroutine may be reading).
func actRefs(a, b map[string]core.ConvRef) map[string]core.ConvRef {
	out := make(map[string]core.ConvRef, len(a)+len(b))
	for k, r := range a {
		out[k] = r
	}
	for k, r := range b {
		out[k] = r
	}
	return out
}

func actKey(it *core.ActivityItem) string {
	if it.Key != "" {
		return it.Key
	}
	return it.Type + "/" + it.Channel + "/" + it.TS + "/" + it.FeedTS
}

// actThread returns the thread an item opens into, or "".
func actThread(it *core.ActivityItem) string {
	if it.ThreadTS != "" && (it.ThreadTS != it.TS || it.Type == "thread_v2") {
		return it.ThreadTS
	}
	return ""
}

func actIsMention(t string) bool {
	switch t {
	case "at_user", "at_user_group", "at_channel", "at_everyone", "keyword":
		return true
	}
	return false
}

// actAlertLabel is Slack's footer for a generic_system_alert category.
func actAlertLabel(category string) string {
	switch category {
	case "CHANNEL":
		return nsActivity.T("Channel")
	case "USER_GROUP":
		return nsActivity.T("User group")
	case "EXTERNAL_CHANNEL":
		return nsActivity.T("External channel")
	case "WORKFLOW":
		return nsActivity.T("Workflow")
	case "INVITATION":
		return nsActivity.T("Invitation")
	}
	return nsActivity.T("Notification")
}

func actReplies(n int, adj string) string {
	if adj == "" {
		return nsThreads.T("{count, plural, =1 {# reply} other {# replies}}", "count", n) // the reply bar's
	}
	w := "replies"
	if n == 1 {
		w = "reply"
	}
	return strconv.Itoa(n) + " " + adj + " " + w
}

// actStamp is the message timestamp next to a name: "3:04 PM" today, else
// "Nov 4th at 3:04 PM" (with the year when it differs).
func actStamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	now := time.Now()
	if sameDay(t, now) {
		return clock(t)
	}
	if l := i18n.Locale(); l != i18n.EnUS {
		d := i18n.CalendarDate(l, t, i18n.CalendarOpts{ShortenMonth: true, ExcludeYear: t.Year() == now.Year()})
		return nsMessage.T("{calendarDate} at {time}", "calendarDate", d, "time", clock(t))
	}
	s := t.Format("Jan 2") + ordinal(t.Day())
	if t.Year() != now.Year() {
		s += ", " + strconv.Itoa(t.Year())
	}
	return s + " at " + clock(t)
}

func (v *Activity) rowFor(key string) *actRow {
	r := v.rows[key]
	if r == nil {
		r = &actRow{}
		if old := v.rowsPrev[key]; old != nil { // before a fresh load (load)
			r.itemSent, r.threadSent = old.itemSent, old.threadSent
			r.threadRev, r.threadRevTS, r.revSent = old.threadRev, old.threadRevTS, old.revSent
			delete(v.rowsPrev, key)
		}
		v.rows[key] = r
	}
	return r
}

func (v *Activity) isUnread(it *core.ActivityItem, key string) bool {
	if read, ok := v.override[key]; ok {
		return !read
	}
	if _, ok := v.zeroRead[key]; ok {
		return false // the badges' zero, newer than the answer the row came from
	}
	return it.Unread
}

// describe is the row's text for it, with the members it couldn't name
// yet (waits): the row is described again when "names" lists one.
func (v *Activity) describe(it *core.ActivityItem, refs map[string]core.ConvRef) actDesc {
	var d actDesc
	waits, reads := v.recordingReads(func() { d = v.describeItem(it, refs) })
	d.waits, d.reads = waits, reads
	return d
}

func (v *Activity) describeItem(it *core.ActivityItem, refs map[string]core.ConvRef) actDesc {
	d := actDesc{at: tsTime(it.FeedTS), thread: actThread(it)}
	d.when, d.whenNarrow = actWhen(time.Now(), d.at, false), actWhen(time.Now(), d.at, true) // activity_time.go
	kind := ""
	if it.Channel != "" {
		ref, ok := refs[it.Channel]
		if ok {
			kind = ref.Kind
		} else {
			kind = v.h.Core().ConvRef(it.Channel).Kind
		}
		if isDMKind(kind) || strings.HasPrefix(it.Channel, "D") {
			d.title = v.convTitle(it.Channel, refs)
		} else {
			// a channel is InlineChannelEntity (channel_entity.go), never
			// its id: one the store can't name yet is looked up, and the
			// row is described again once it's in (namesIn)
			ref.ID = it.Channel
			d.ent, d.entOn = v.refEnt(ref), true
			if fid, ok, pending := v.canvasChannel(it); ok || pending {
				// a canvas's file channel is its canvas (chanent.Canvas):
				// the row is described again when files.info names it
				// (core's "names" with the file id: membersIn)
				if ent, known := v.canvasEnt(fid, it.Channel); known {
					d.ent = ent
				} else {
					d.ent = chanent.Ent{Bar: chanent.BarWidth(fid)}
					v.noteWait(fid)
				}
			}
			d.title = d.ent.Title()
		}
		if c, ok := v.h.Core().Conv(it.Channel); ok {
			d.topic = oneLine(actMrkdwnPlain(v.h.Core(), c.Topic)) // #name, not <#C…>
		}
	}
	d.dm = isDMKind(kind) || strings.HasPrefix(it.Channel, "D")
	dest := v.destOf(it, kind)

	// The sender (ActivityRowContentSenderName): the message's author, or
	// the person behind an item without one.
	name, av := v.authorOf(it.Msg)
	author := ""
	if it.Msg != nil {
		author = it.Msg.User
	}
	if it.Author != "" {
		author = firstNonEmpty(author, it.Author)
		if name == "" {
			name = v.userName(it.Author)
		}
		if av == "" {
			if u, ok := v.user(it.Author); ok {
				av = u.Avatar
			}
		}
	}
	actor, actorAv := it.ActorName, ""
	if it.Actor != "" {
		if u, ok := v.user(it.Actor); ok {
			actor, actorAv = displayName(u), u.Avatar
		}
	}
	// the item has a person behind it, named or not yet (an actor the
	// store can't name is "": the sender's bar)
	hasActor := actor != "" || it.Actor != ""
	if name == "" && actor != "" {
		name, av = actor, actorAv
	}
	if author == "USLACKBOT" && it.Type != "message_reaction" && it.Type != "thread_v2" {
		name = nsActivity.T("Slackbot")
	}
	d.name, d.avatar = name, av
	d.prev = v.preview(it.Msg)
	self := v.selfID()

	// body sets the text Slack draws instead of a message.
	body := func(s string) {
		d.body, d.invite = s, true
		d.prev = s
	}
	switch {
	case it.Type == "generic_system_alert":
		d.name, d.avatar = nsActivity.T("Slack"), ""
		body(oneLine(it.Text))
	case it.Type == "saved_reminder":
		d.name, d.avatar = nsActivity.T("Reminder"), ""
		switch {
		case it.Msg != nil:
			// ReminderMessage: "{author}: " before the message
			if u, ok := v.user(it.Msg.User); ok {
				d.subtext = firstNonEmpty(u.RealName, displayName(u)) + ": "
			} else if name != "" {
				d.subtext = name + ": "
			}
			d.lines = 1
		case it.ReminderItem == "file":
			body(nsActivity.T("You set a reminder about this file"))
		default:
			body(oneLine(it.Text))
		}
	case it.Type == "message_reaction":
		v.reactionSender(it, &d)
		// QTZf ReactionContent with the layout revisions: "Reacted
		// {emoji} to:" in Detailed, "Reacted to:" in Dense; one line
		d.subReact, d.lines = true, 1
	case it.Type == "thread_v2":
		v.threadSender(it, &d, author)
		if it.Msg != nil && it.Msg.User == self {
			d.subtext = nsActivity.T("You: ")
		}
	case actExternal(it.Type):
		// InviteSenderName: "{user} from {team}", else "Slack Connect
		// Invitation"; ExternalInviteContent for the body. The user is
		// BaseInviteSenderName's getPrefCompliantMemberNameById, ""
		// for an inviter the store can't name yet: blank, not the bar.
		d.name, d.avatar = actor, actorAv
		if !hasActor {
			d.name = i18n.T("slack_connect", "Slack Connect Invitation")
		} else {
			d.nameBlank = actor == ""
			d.team = it.Team
			if it.Invite != nil {
				d.teamIcon = it.Invite.TeamIcon
			}
		}
		switch {
		case it.InviteStatus == "revoked" || it.InviteStatus == "expired" || !hasActor:
			body(nsActivity.T("You received an invitation that has been ignored, expired, or is no longer available for another reason."))
		case it.Type == "external_dm_invite":
			body(nsActivity.T("invited you to direct message"))
		case it.Title != "":
			body(nsActivity.T("invited you to {channelName}", "channelName", "#"+strings.TrimPrefix(it.Title, "#")))
		default:
			body("")
		}
		d.tile = d.avatar == ""
	case it.Type == "internal_channel_invite" || it.Type == "quietly_added_to_channel":
		// InviteContent: the message text becomes "invited you to <#C>".
		// The channel_join message's user is the joiner (self); the inviter
		// is in Actor.
		if hasActor {
			d.name, d.avatar = actor, actorAv
		}
		// "invited you to <#{channelId}|{channelName}>": the channel
		// token drawn as its label, getDisplayNameForChannel's ("#name",
		// a private channel's bare name, "unknown-channel")
		label := d.title
		if d.entOn {
			label = d.ent.Disp
		}
		body(strings.Replace(nsActivity.T("invited you to <#{channelId}|{channelName}>", "channelId", "\x00", "channelName", "\x01"), "<#\x00|\x01>", label, 1))
		d.tile = d.avatar == ""
	case it.Type == "shared_workspace_invite":
		body("")
	case it.Type == "team_joiner_invite":
		if hasActor {
			d.name, d.avatar = actor, actorAv
		}
		if it.JoinerReminder {
			body(nsActivity.T("Joined your workspace. A welcome from you will help them get started."))
		} else {
			body(nsActivity.T("Accepted your invitation to join Slack \u2014\u00a0take a second to say hello."))
		}
	case it.Type == "prejoin_dm_welcome_party_alert":
		if hasActor {
			d.name, d.avatar = actor, actorAv
		}
		body(nsActivity.T("Was invited to join {teamName} \u2014 take a second to say hello.", "teamName", v.teamName()))
	case actIsList(it.Type):
		// the sender (hliv EM): assigned_by, edited_by, mentioned_by; the
		// rest name the message author, which they don't have
		d.name, d.avatar = "", ""
		switch it.Type {
		case "list_record_assigned", "list_record_edited", "list_user_mentioned":
			d.name, d.avatar = actor, actorAv
		}
		if lb, ok := v.listBody(it); ok {
			d.list = &lb
			body(lb.pre + lb.item + lb.post)
		} else {
			body("")
		}
	default: // mentions, DMs, apps, channel posts
		if it.Msg != nil && it.Msg.User == self {
			d.subtext = nsActivity.T("You: ")
		}
	}
	if d.nameDense == "" {
		d.nameDense = d.name
	}
	if d.avatar == "" && !d.tile && it.Msg == nil && it.Actor == "" && it.Author == "" {
		d.tile = true
	}

	// The footer (Detailed) and the location and type icon (Dense), as
	// ActivityRowContentMultiLine / SingleLine draw them.
	icon := actEntryKind(it)
	if f, ok := v.footerText(it, dest, d.title); ok {
		d.ft, d.footText = f, true
	}
	if actStandaloneIcon(icon) {
		d.footIcon = actIconName(icon)
	}
	d.pill = d.footText || d.footIcon != ""
	d.foot = d.ft.text()
	d.loc, d.locIcon, d.locOn = v.location(it, dest, d.title)
	// a channel destination is its InlineChannelEntity: the icon (a
	// private channel's lock) and the name, the loading bar, the Private
	// channel chip (chanEntity)
	d.ft.ent = d.ft.ent && d.entOn
	if d.ft.ent {
		d.ft.nameIcon = d.ent.Icon
	}
	if d.locEnt = d.locOn && d.entOn && dest == destChannel; d.locEnt {
		d.locIcon = d.ent.Icon
	}
	if dest != destUnknown {
		d.typeIcon = actIconName(icon)
	}
	if icon == "reaction" && it.Reaction != nil {
		d.footEmoji = it.Reaction.URL
		d.footAlt = actEmojiText(it.Reaction.Name)
		d.footName = strings.Trim(it.Reaction.Name, ":")
	}
	d.hay = strings.ToLower(d.name + "\n" + d.prev + "\n" + d.title + "\n" + d.foot)
	return d
}

// rebuild recomputes row text and the client-side filtered index list.
func (v *Activity) rebuild(page *core.ActivityPage) {
	v.vis = v.vis[:0]
	q := strings.ToLower(v.query.text())
	if !v.searchOn {
		q = ""
	}
	dm := v.dmOnly()
	// plugins' member/channel/message patches land asynchronously: re-derive
	// row text while any is active (otherwise rows stay cached).
	patchedViews := v.viewsPatched()
	c := v.h.Core()
	xi, inbox := c.ActivityLayoutRevisions(), c.ActivityInbox()
	var lastDay time.Time
	now := time.Now()
	v.ensureLists(page)
	v.ensureSaved(page)
	v.ensureFileTitles(page)
	// VIP unreads on top (activity_views.go actVIPOrder): the unread VIP
	// items under "VIP unreads", then "Everything else"; no day dividers
	// in the first group nor on the first row after the second header
	order, split := []int(nil), -1
	if v.sortVIP() {
		order, split = v.actVIPOrder(page)
	}
	shown := 0
	// Unreads (ActivityList selector Q): only the unread rows and the
	// opened one; "Everything else" heads the first of its rows shown
	v.visSel = v.unreadsSel()
	elseAt := split
	for n := range page.Items {
		i := n
		if order != nil {
			i = order[n]
		}
		if v.actUnreadsHides(&page.Items[i]) {
			if n == elseAt {
				elseAt++
			}
			continue
		}
		if order != nil {
			switch {
			case split > 0 && n == 0:
				v.vis = append(v.vis, actVisVIP)
			case split > 0 && n == elseAt:
				if xi {
					// e0: a section_spacer before every header but the
					// first (16px in the bordered-separators list)
					v.vis = append(v.vis, actVisSpacer)
				}
				v.vis = append(v.vis, actVisElse)
			}
		}
		inVIP := split > 0 && n < split
		it := &page.Items[i]
		key := actKey(it)
		r := v.rowFor(key)
		// the row's message as it is now (activity_msgs.go); a store copy
		// to take past the change table's floor waits for the row to draw,
		// unless the search filters on the text
		li := v.rowItemAdopt(r, it, v.searchOn && v.query.text() != "")
		if !r.built || r.gen != i18n.Gen() || patchedViews || r.dSrc != r.liSrc {
			r.d, r.built, r.gen, r.dSrc = v.describe(li, page.Convs), true, i18n.Gen(), r.liSrc
			if v.selOK && key == v.selKey {
				v.selDesc = r.d // the preview's header names the channel too
			}
		}
		// the store-backed marks (drafts, your replies and reactions,
		// the reminder's saved item) follow every rebuild
		r.mark, r.markOK = v.readMark(li)
		r.agent, r.agentUntil = c.ActivityAgentStatus(li, now) // activity_rows.go agentStatus
		// cleared: true = cleared here (hide from the inbox), false =
		// restored here (hide from the archive).
		if c, ok := v.cleared[key]; ok && c != v.showCleared {
			continue
		}
		if dm && !r.d.dm {
			continue
		}
		if q != "" && !strings.Contains(r.d.hay, q) {
			continue
		}
		// Slack groups the feed by day (U5s4 ActivityList's items): a
		// divider ("Yesterday", "Monday, November 3rd", …) where the day
		// changes, but none over a first row from today (f), in the VIP
		// group (c) or on the first row after it when that's today or
		// with layout revisions (u), and with layout revisions none over
		// the first row at all (v).
		if t := tsTime(it.FeedTS); !t.IsZero() && (lastDay.IsZero() || !sameDay(t, lastDay)) {
			today, first := sameDay(t, now), shown == 0
			boundary := split > 0 && n == elseAt
			f := inbox && first && today
			g := inVIP || boundary && (today || xi)
			vv := xi && first && len(v.vis) == 0 && !today
			if !(f || g || vv) {
				v.vis = append(v.vis, -1-i)
			}
			lastDay = t
		}
		v.vis = append(v.vis, i)
		shown++
	}
	if split > 0 && shown == 0 {
		v.vis = v.vis[:0]
	}
	v.visN, v.dirty = len(page.Items), false
}

// OpenedItem is the opened row's key ("" while none is): the --selected
// row, its item beside the list or in the view's own pane. (Not
// Selected: bbm's breadcrumb reads a view's Selected as a conversation.)
func (v *Activity) OpenedItem() string {
	if v.selOK {
		return v.selKey
	}
	return ""
}

// PaneThread is the thread the view's own pane draws beside the inbox
// (pane: the persistent detail panel, Slack's Primary view on the
// Activity tab), "" ts while it draws none: no item, a channel's, a
// file's (paneFileOf), or an item opened as a secondary view
// (openSecondary under activity_inbox_remove_persistent_detail_panel).
func (v *Activity) PaneThread() (channel, ts string) {
	if !v.paneInView() || v.sel.Channel == "" || v.selDesc.thread == "" {
		return "", ""
	}
	if fid, wait := v.paneFileOf(); fid != "" || wait {
		return "", ""
	}
	return v.sel.Channel, v.selDesc.thread
}

// unreadsSel is the opened row's key while Unreads is on ("" otherwise),
// the one read row its list keeps.
func (v *Activity) unreadsSel() string {
	if v.unread.Value && v.selOK {
		return v.selKey
	}
	return ""
}

// actUnreadsHides reports whether the Unreads filter leaves it out: the
// ActivityList selector Q (3x6A, build c07ab895506f) keeps, with
// filterUnreadsSelected, only `selected?.key === e.key || e.isUnread`.
// A row read here or elsewhere leaves Unreads at once unless it's the
// one opened; the All list keeps every row.
func (v *Activity) actUnreadsHides(it *core.ActivityItem) bool {
	if !v.unread.Value {
		return false
	}
	key := actKey(it)
	return key != v.visSel && !v.isUnread(it, key)
}

// actVisVIP and actVisElse mark ActivitySectionHeader's "VIP unreads" and
// "Everything else" rows in v.vis (below every day divider's -1-i).
const (
	actVisVIP    = -1 << 30
	actVisElse   = actVisVIP + 1
	actVisSpacer = actVisVIP + 2 // p-activity_ia4_list__section_spacer
)

// ---- header ----

func (v *Activity) head(gtx C) D {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			return v.header(gtx, nsActivity.T("Activity"),
				layout.Rigid(func(gtx C) D {
					if !v.globalSettings() {
						return D{} // ActivityFilterLayoutToggle sits in the filter bar
					}
					return v.layoutToggle(gtx)
				}),
				layout.Rigid(func(gtx C) D {
					// ActivityFilterSort (HEADER): the 20px sort icon button
					if !v.headerSort() {
						return D{}
					}
					return layout.Inset{Left: 8}.Layout(gtx, v.sortTrigger) // activity_leftovers.go
				}),
				hgap(8),
				layout.Rigid(func(gtx C) D { return v.iconButton(gtx, &v.kebab, "more", 28, 20, v.p.Sec) }),
			)
		}),
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Left: 16, Right: 16}.Layout(gtx, func(gtx C) D {
				tg := gtx
				tg.Constraints.Min.X = 0 // natural width: the "+" sits right after the tabs
				// activity_views.go: the saved views
				d := v.viewTabs(tg)
				x := d.Size.X + gtx.Dp(8)
				bs := gtx.Dp(24)
				st := op.Offset(image.Pt(x, (d.Size.Y-bs)/2)).Push(gtx.Ops)
				g := gtx
				g.Constraints.Min = image.Point{}
				plusCol := v.p.Sec
				tip := nsActivity.T("Add new view")
				if v.viewCount() >= actMaxViews {
					plusCol = v.p.Faint // isAddTabDisabled: 15 views
					tip = nsActivity.T("You can only save up to {maxTabCount} tabs. Delete one to save a new tab.", "maxTabCount", actMaxViews)
				}
				pd := v.iconButton(g, &v.plus, "plus", 24, 16, plusCol)
				// CustomAddTabItem's tooltip, above it (eT tooltipText)
				popups.Tooltip(g, v.th, &v.lo.plusTip, v.plus.Hovered(), pd.Size, popups.Above, tip, "")
				st.Pop()
				v.plusX = gtx.Dp(16) + x
				return D{Size: image.Pt(gtx.Constraints.Max.X, d.Size.Y)}
			})
		}),
		layout.Rigid(func(gtx C) D { return hline(gtx, v.p.Border) }),
	)
}

// ---- main area: list (+ preview pane) ----

func (v *Activity) main(gtx C) D {
	size := gtx.Constraints.Max
	listW := size.X
	if v.paneInView() {
		listW = size.X / 2
	}
	func() {
		g := gtx
		g.Constraints = layout.Exact(image.Pt(listW, size.Y))
		defer clipMax(g).Pop()
		v.listArea(g)
	}()
	if v.paneInView() {
		pr := image.Rect(listW, 0, size.X, size.Y)
		func() {
			defer clip.Rect(image.Rectangle{Max: size}).Push(gtx.Ops).Pop()
			theme.Shadow(gtx, pr, 0, gtx.Dp(12), argb(0x1a000000))
		}()
		func() {
			defer op.Offset(pr.Min).Push(gtx.Ops).Pop()
			g := gtx
			g.Constraints = layout.Exact(pr.Size())
			v.pane(g)
		}()
	}
	return D{Size: size}
}

func (v *Activity) listArea(gtx C) D {
	top := 0
	d := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Top: actBarTop, Bottom: 16}.Layout(gtx, v.filterBar)
		}),
		layout.Rigid(func(gtx C) D {
			// ActivityBulkSelectionBanner under the bar in triage mode
			if !v.triage() {
				return D{}
			}
			return v.banner(gtx)
		}),
		layout.Flexed(1, func(gtx C) D {
			top = gtx.Constraints.Max.Y
			return v.items(gtx)
		}),
	)
	v.newActivityBanner(gtx, d.Size.Y-top)
	return d
}

// actAt lays w out at x with loose constraints and returns its size.
func actAt(gtx C, x int, w W) D {
	defer op.Offset(image.Pt(x, 0)).Push(gtx.Ops).Pop()
	g := gtx
	g.Constraints.Min = image.Point{}
	g.Constraints.Max.X = max(0, g.Constraints.Max.X-x)
	return w(g)
}

// actAtAs is actAt for the part of the bar Slack draws as component
// name, marked so for the inspect tool (slackc.InspectAs).
func actAtAs(gtx C, x int, name string, w W) D {
	defer op.Offset(image.Pt(x, 0)).Push(gtx.Ops).Pop()
	g := gtx
	g.Constraints.Min = image.Point{}
	g.Constraints.Max.X = max(0, g.Constraints.Max.X-x)
	mk := slackc.InspectAs(name)
	d := w(g)
	mk.End(g, d.Size)
	return d
}

// filterBar is ActivityFilterBar; its parts are marked with Slack's
// component names for the inspect tool (docs/PLUGINS-props-live.md's
// ActivityFilter* rows).
func (v *Activity) filterBar(gtx C) D {
	defer slackc.InspectAs("ActivityFilterBar").End(gtx, image.Pt(gtx.Constraints.Max.X, gtx.Dp(actBarH)))
	gap := gtx.Dp(8)
	x := gtx.Dp(16)
	x += actAtAs(gtx, x, "ActivityFilterBulkAction", v.selAllGroup).Size.X
	if v.triage() {
		// triage mode: ActivityFilterBulkAction alone (the bulk buttons
		// after the select group, margin-left 8px each)
		v.bulkRows(gtx, x)
		return D{Size: image.Pt(gtx.Constraints.Max.X, gtx.Dp(actBarH))}
	}
	x += gap
	x += actAtAs(gtx, x, "ActivityFilterUnreadsButton", v.unreadsBtn).Size.X + gap
	v.filterX = x
	x += actAtAs(gtx, x, "ActivityFilterByMenu", v.filterMenuBtn).Size.X + gap
	if v.showIn {
		// ActivityFilterBySpecific after the menu (m+ho tC: es &&), 8px on
		x += actAtAs(gtx, x, "ActivityFilterBySpecific", v.inPill).Size.X + gap
	}
	x += actAtAs(gtx, x, "ActivityFilterSearch", func(gtx C) D { return v.outlineIcon(gtx, &v.searchBtn, "search", false) }).Size.X + gap
	if v.searchOn {
		x += actAtAs(gtx, x, "ActivityFilterSearch", func(gtx C) D {
			gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(260))
			return v.searchBox(gtx, v.query, actBarH)
		}).Size.X + gap
	}
	if !v.globalSettings() {
		// p-activity_ia4_page__filter_bar_right: the layout toggle
		// (entry point FILTER_BAR) at the bar's end, 16px in.
		mk := slackc.InspectAs("ActivityFilterLayoutToggle")
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints.Min = image.Point{}
		d := v.layoutToggle(g)
		call := m.Stop()
		at := image.Pt(max(x, gtx.Constraints.Max.X-gtx.Dp(16)-d.Size.X), (gtx.Dp(actBarH)-d.Size.Y)/2)
		st := op.Offset(at).Push(gtx.Ops)
		call.Add(gtx.Ops)
		mk.End(gtx, d.Size)
		st.Pop()
	}
	return D{Size: image.Pt(gtx.Constraints.Max.X, gtx.Dp(actBarH))}
}

// layoutToggle is ActivityFilterLayoutToggle: Detailed (table) and Dense
// (menu).
func (v *Activity) layoutToggle(gtx C) D {
	sel := 0
	if v.dense {
		sel = 1
	}
	d, c := v.segmented(gtx, v.seg[:], actSegIcons, sel)
	if c >= 0 && v.dense != (c == 1) {
		v.setDense(c == 1)
	}
	// FgHy's tooltips: above with the layout revisions, else below
	core := v.h.Core()
	tips := [2]string{nsActivity.T("View as detailed"), nsActivity.T("View as dense")}
	switch {
	case core.ActivityLayoutRevisions():
		tips = [2]string{nsActivity.T("Multi-line view"), nsActivity.T("Single-line view")}
	case v.globalSettings():
		tips = [2]string{nsActivity.T("Detailed view"), nsActivity.T("Dense view")}
	}
	side := popups.Below
	if core.ActivityLayoutRevisions() {
		side = popups.Above
	}
	sw := d.Size.X / len(v.seg)
	for i := range v.seg {
		func() {
			defer op.Offset(image.Pt(i*sw, 0)).Push(gtx.Ops).Pop()
			popups.Tooltip(gtx, v.th, &v.fl.segTips[i], v.seg[i].Hovered(), image.Pt(sw, d.Size.Y), side, tips[i], "")
		}()
	}
	return d
}

// unreadsBtn is the Unreads quick filter ("Filter unreads"); pressed (aria-pressed) it also
// gets Slack's small lift shadow.
func (v *Activity) unreadsBtn(gtx C) D {
	m := op.Record(gtx.Ops)
	d := v.filterButton(gtx, &v.unread, "mark-as-unread", nsActivity.T("Unreads")) // Slack's svg mark-as-unread
	call := m.Stop()
	if v.unread.Value {
		theme.Shadow(gtx, image.Rectangle{Max: d.Size}.Add(image.Pt(0, gtx.Dp(1))), gtx.Dp(8), gtx.Dp(2), argb(0x19000000))
	}
	call.Add(gtx.Ops)
	return d
}

// selAllGroup is ActivityFilterBulkAction's select group (54x32): the
// "Select all" checkbox (28 wide, checked while anything is selected)
// and the outline "Select options" caret button (24 wide, a 16px
// caret-down) that opens Select all / reads / unreads / Custom select.
func (v *Activity) selAllGroup(gtx C) D {
	sz := image.Pt(gtx.Dp(54), gtx.Dp(actBarH))
	r := image.Rectangle{Max: sz}
	rad := gtx.Dp(8)
	rrect(gtx, r, rad, v.p.Bg)
	cw := gtx.Dp(28)
	func() {
		g := gtx
		g.Constraints = layout.Exact(image.Pt(cw, sz.Y))
		v.selAllBtn.Layout(g, func(gtx C) D {
			pointerCursor(gtx)
			if v.selAllBtn.Hovered() {
				rrect(gtx, image.Rect(0, 0, cw, sz.Y), rad, v.p.Hover)
			}
			cb := gtx.Dp(16)
			defer op.Offset(image.Pt(gtx.Dp(6), (sz.Y-cb)/2)).Push(gtx.Ops).Pop()
			// checked with anything picked; indeterminate in triage mode
			// while only some of the rows shown are
			if n := len(v.picked); v.triage() && n > 0 && n != v.shownCount() {
				v.actCheckDash(gtx, 16)
			} else {
				v.actCheck(gtx, 16, len(v.picked) > 0)
			}
			return D{Size: image.Pt(cw, sz.Y)}
		})
	}()
	func() {
		defer op.Offset(image.Pt(cw, 0)).Push(gtx.Ops).Pop()
		bw := sz.X - cw
		g := gtx
		g.Constraints = layout.Exact(image.Pt(bw, sz.Y))
		v.selMenuBtn.Layout(g, func(gtx C) D {
			pointerCursor(gtx)
			if v.selMenuBtn.Hovered() || v.menu == actMenuSelect {
				rrect(gtx, image.Rect(0, 0, bw, sz.Y), rad, v.p.Hover)
			}
			cs := gtx.Dp(16)
			defer op.Offset(image.Pt((bw-cs)/2-gtx.Dp(1), (sz.Y-cs)/2)).Push(gtx.Ops).Pop()
			v.icon(gtx, "caret-down", 16, v.p.Sec)
			return D{Size: image.Pt(bw, sz.Y)}
		})
	}()
	border(gtx, r, rad, max(1, gtx.Dp(1)), v.p.Border)
	return D{Size: sz}
}

// bulkButton is a small outline p-refine_button: a 16px icon and the
// label, disabled (faint) while nothing is selected.
func (v *Activity) bulkButton(gtx C, c *widget.Clickable, icon, label string, on bool) D {
	fg := v.p.Text
	if !on {
		fg = v.p.Sec // c-button--disabled: content-sec on base-ter, no border
	}
	return c.Layout(gtx, func(gtx C) D {
		if on {
			pointerCursor(gtx)
		}
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 8, Right: 8}.Layout(gtx, func(gtx C) D {
			g := gtx
			g.Constraints.Min.Y = gtx.Dp(actBarH)
			return layout.W.Layout(g, func(gtx C) D {
				return row(gtx, layout.Middle,
					layout.Rigid(func(gtx C) D { return v.icon(gtx, icon, 16, fg) }),
					layout.Rigid(func(gtx C) D {
						if label == "" {
							return D{} // isSmallWidth: the icon alone
						}
						return layout.Inset{Left: 4}.Layout(gtx, func(gtx C) D { return v.label(gtx, 13, wBold, fg, label) })
					}),
				)
			})
		})
		call := m.Stop()
		r := image.Rectangle{Max: d.Size}
		rad := gtx.Dp(8)
		if !on {
			rrect(gtx, r, rad, v.p.Track)
		} else {
			rrect(gtx, r, rad, v.p.Bg)
			if c.Hovered() {
				rrect(gtx, r, rad, v.p.Hover)
			}
			border(gtx, r, rad, max(1, gtx.Dp(1)), v.p.Border)
		}
		call.Add(gtx.Ops)
		return d
	})
}

// shownCount is how many items the list shows (after client-side
// filters).
func (v *Activity) shownCount() int {
	n := 0
	for _, i := range v.vis {
		if i >= 0 {
			n++
		}
	}
	return n
}

// filterMenuBtn is the filter icon + caret outline button; it grows to
// show "(N)" when filters are applied (58 -> 73 wide).
func (v *Activity) filterMenuBtn(gtx C) D {
	n := v.filterCount()
	return v.filterBtn.Layout(gtx, func(gtx C) D {
		pointerCursor(gtx)
		on := n > 0 || v.menu == actMenuFilter
		fg := v.p.Sec
		if n > 0 {
			fg = v.p.PillOnFg
		}
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 9, Right: 9}.Layout(gtx, func(gtx C) D {
			g := gtx
			g.Constraints.Min.Y = gtx.Dp(actBarH)
			return layout.W.Layout(g, func(gtx C) D {
				return row(gtx, layout.Middle,
					layout.Rigid(func(gtx C) D { return v.icon(gtx, "filter", 20, fg) }),
					layout.Rigid(func(gtx C) D {
						if n == 0 {
							return D{}
						}
						return layout.Inset{Left: 2}.Layout(gtx, func(gtx C) D {
							return v.label(gtx, 13, wBold, fg, "("+strconv.Itoa(n)+")")
						})
					}),
					layout.Rigid(func(gtx C) D { return v.icon(gtx, "caret-down", 20, fg) }),
				)
			})
		})
		call := m.Stop()
		r := image.Rectangle{Max: d.Size}
		rad := gtx.Dp(8)
		switch {
		case n > 0:
			rrect(gtx, r, rad, v.p.PillOnBg)
			border(gtx, r, rad, max(1, gtx.Dp(1)), v.p.PillOnFg)
		default:
			rrect(gtx, r, rad, v.p.Bg)
			if on || v.filterBtn.Hovered() {
				rrect(gtx, r, rad, v.p.Hover)
			}
			border(gtx, r, rad, max(1, gtx.Dp(1)), v.p.Border)
		}
		call.Add(gtx.Ops)
		return d
	})
}

// actCheck draws a checkbox: radius 4, 1px border; checked is link blue
// with a white check.
func (b *base) actCheck(gtx C, size unit.Dp, on bool) D {
	s := gtx.Dp(size)
	sz := image.Pt(s, s)
	r := image.Rectangle{Max: sz}
	rad := gtx.Dp(4)
	if on {
		rrect(gtx, r, rad, b.p.Link)
		g := gtx
		g.Constraints = layout.Exact(sz)
		layout.Center.Layout(g, func(gtx C) D { return b.icon(gtx, "check", size-3, rgb(0xffffff)) })
	} else {
		rrect(gtx, r, rad, b.p.Bg)
		border(gtx, r, rad, max(1, gtx.Dp(1)), b.p.BorderStr)
	}
	return D{Size: sz}
}

// actCheckDash is the indeterminate checkbox: link blue under a white
// 8x2 dash.
func (b *base) actCheckDash(gtx C, size unit.Dp) D {
	s := gtx.Dp(size)
	rrect(gtx, image.Rect(0, 0, s, s), gtx.Dp(4), b.p.Link)
	w, h := gtx.Dp(8), max(1, gtx.Dp(2))
	fill(gtx, image.Rect((s-w)/2, (s-h)/2, (s+w)/2, (s-h)/2+h), rgb(0xffffff))
	return D{Size: image.Pt(s, s)}
}

func (v *Activity) items(gtx C) D {
	page, loaded, err := v.data.get()
	if g := i18n.Gen(); g != v.locGen {
		v.locGen, v.dirty = g, true // row text in the new locale
	}
	if v.unreadsSel() != v.visSel {
		v.dirty = true // Unreads keeps the opened row only while it's open
	}
	if v.dirty || v.visN != len(page.Items) {
		v.rebuild(&page)
	}
	n := len(v.vis)
	switch {
	case !loaded && len(page.Items) == 0:
		return v.skeleton(gtx, 6, v.avSize())
	case err != nil && len(page.Items) == 0:
		return v.errorState(gtx, err, &v.retry)
	}
	failed := v.failedCursor != "" && v.failedCursor == page.Next
	if n == 0 {
		// Client-side filters (DMs, Starred, search) can hide a whole page:
		// keep paging for a while before calling it empty.
		if page.Next != "" && !failed && (v.data.busy() || len(page.Items) < 300) {
			if !v.data.busy() {
				v.load(actMore)
			}
			return v.skeleton(gtx, 6, v.avSize())
		}
		return v.actEmpty(gtx)
	}
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	// ActivityList's eH (isSuperNarrowDense): the column's width under
	// 625px; the peek has no column layout, so never there
	v.superNarrow = v.dense && !v.pk.peeking && gtx.Constraints.Max.X < gtx.Dp(625)
	v.denseLoc = v.actDenseLoc(gtx)
	// the list is the keyboard's focus target (activity_keys.go), the rows
	// inside its area
	v.listFocusEvents(gtx)
	area := v.listFocusArea(gtx, image.Rectangle{Max: gtx.Constraints.Max})
	v.stk.begin()
	lead := v.leadIn(gtx) // activity_rows.go
	v.stk.lead = lead
	d := v.scrollList(gtx, &v.list, n+1, func(gtx C, i int) D {
		if i == 0 && lead > 0 {
			// the lead-in above the first item, outside its hit area
			st := op.Offset(image.Pt(0, lead)).Push(gtx.Ops)
			d := v.listItem(gtx, &page, i, n, failed)
			st.Pop()
			d.Size.Y += lead
			v.stk.h[i] = d.Size.Y
			return d
		}
		d := v.listItem(gtx, &page, i, n, failed)
		v.stk.h[i] = d.Size.Y
		return d
	})
	// the VIP sort's sticky section header over the list (activity_rows.go)
	v.stickyHeader(gtx, d.Size)
	area.Pop()
	if page.Next != "" && !failed && !v.data.busy() && v.list.Position.First+v.list.Position.Count >= n-5 && v.autoMoreOK(n) {
		v.load(actMore)
	}
	return d
}

// actMoreGate stops the feed paging on its own: the next page is read near
// the list's end only when you scrolled since the last one was asked for,
// or that page added rows (the list may still not fill the window). A page
// that added none while the list stayed put (its entries all filtered out,
// or rows that draw nothing) pauses the paging, with a "Load more" button
// in the footer, instead of reading page after page with every frame
// (2026-12-17: 60 pages in 40s, the window frozen while each one landed).
type actMoreGate struct {
	armed  bool
	pos    layout.Position // the list's position when the last page was asked for
	n      int             // the rows shown then
	paused bool
}

func (v *Activity) autoMoreOK(n int) bool {
	g := &v.more
	pos := v.list.Position
	moved := pos.First != g.pos.First || pos.Offset != g.pos.Offset
	if g.armed && !moved && n <= g.n {
		g.paused = true
		return false
	}
	g.armed, g.pos, g.n, g.paused = true, pos, n, false
	return true
}

// listItem is the list's item i: a row, a day divider, a section header
// or its spacer, or the footer after the n items.
func (v *Activity) listItem(gtx C, page *core.ActivityPage, i, n int, failed bool) D {
	if i >= n {
		return v.footer(gtx, failed)
	}
	idx := v.vis[i]
	switch {
	case idx == actVisVIP || idx == actVisElse:
		return v.sectionHeader(gtx, idx == actVisVIP)
	case idx == actVisSpacer:
		return D{Size: image.Pt(gtx.Constraints.Max.X, gtx.Dp(16))}
	case idx < 0:
		if j := -1 - idx; j < len(page.Items) {
			return v.dayDivider(gtx, tsTime(page.Items[j].FeedTS))
		}
		return D{}
	}
	if idx >= len(page.Items) {
		return D{}
	}
	return v.row(gtx, &page.Items[idx], i)
}

// dayDivider is Slack's p-activity_page__date_divider: a 50px row with the
// day in 700 13px/18 (#454447) at (16, 16) on the list background.
func (v *Activity) dayDivider(gtx C, t time.Time) D {
	h := gtx.Dp(50)
	w := gtx.Constraints.Max.X
	func() {
		defer op.Offset(image.Pt(gtx.Dp(16), gtx.Dp(16))).Push(gtx.Ops).Pop()
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(max(w-gtx.Dp(32), 0), gtx.Dp(18))}
		popups.TextBox(g, v.th, theme.TextStyle{Size: 13, Weight: theme.Bold, Color: v.p.Sec, LineHeight: 18, MaxLines: 1}, draftsDay(t))
	}()
	return D{Size: image.Pt(w, h)}
}

// avSize is the row's avatar: 20px Dense; Detailed is size "small" (28px),
// "large" (36px) in the peek (ActivityRowContentMultiLine).
func (v *Activity) avSize() unit.Dp {
	switch {
	case v.dense:
		return actDenseAv
	case v.pk.peeking:
		return actPeekAv
	}
	return actAvatar
}

func (v *Activity) filtered() bool {
	return v.slot() != 0 || v.unread.Value || v.filterCount() > 0 || (v.searchOn && v.query.text() != "")
}

// actEmptyState is one of Slack's Activity empty states
// (getActivityEmptyStateData, client-boot MmpO): the large emoji, the
// title, the description and whether "Show all activity" shows.
type actEmptyState struct {
	emoji, title, body string
	showAll            bool
}

// actUnreadsEmpty is getUnreadsEmptyPageData: Unreads on in the All tab
// picks one at random.
var actUnreadsEmpty = [...]actEmptyState{
	{"raised_hands", "You’re all caught up", "Nice work!", true},
	{"sun_with_face", "Nothing new", "Carry on.", true},
	{"tada", "Ta-da!", "You’re up to date.", true},
	{"horse", "You’ve read all the unreads", "Here’s a pony.", true},
	{"otter", "No unread activity", "Isn’t that nice?", true},
}

// actTabIDs are the saved views' ids, which Slack's "No unread {filter}"
// prints as they are.
var actTabIDs = [...]string{"all", "dms", "mentions", "threads"}

// emptyState picks the empty state the way Slack does with the activity
// inbox on: Unreads in All picks a random getUnreadsEmptyPageData entry,
// Unreads in another tab its getUnreadsEmptyPageDataForFilter entry ("No
// unread mentions"), a search finds "Nothing found", anything else is
// "All caught up" (with "Show all activity" when filters narrow it).
func (v *Activity) emptyState() actEmptyState {
	pick := v.emptyPick % len(actUnreadsEmpty)
	switch {
	case v.unread.Value && (v.slot() == 0 || v.slot() >= actSlotN):
		return actUnreadsEmpty[pick].local()
	case v.unread.Value:
		e := actUnreadsEmpty[pick].local()
		e.title = strings.TrimSpace(nsMentions.T("{emoji} No unread {filter}", "emoji", "", "filter", actTabIDs[v.slot()]))
		return e
	case v.searchOn && v.query.text() != "":
		return actEmptyState{"thinking_face", "Nothing found", "Filtering from recent notifications.", true}.local()
	}
	return actEmptyState{"white_check_mark", "All caught up",
		"Looks like things are quiet for now. When there’s new activity, it’ll be here.", v.filtered() || v.showCleared}.local()
}

// local is e in the active locale: MmpO's titles are "{emoji} {title}"
// strings (Clack draws the emoji above, so it formats to nothing) and its
// descriptions plain ones, all in the mentions namespace.
func (e actEmptyState) local() actEmptyState {
	e.title = strings.TrimSpace(nsMentions.T("{emoji} "+e.title, "emoji", ""))
	e.body = nsMentions.T(e.body)
	return e
}

// actEmpty draws the empty state: the 32px emoji, the 16px bold title,
// the 15px description and the "Show all activity" link.
func (v *Activity) actEmpty(gtx C) D {
	e := v.emptyState()
	return layout.Center.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(372))
		gtx.Constraints.Min.X = 0
		return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Bottom: 8}.Layout(gtx, func(gtx C) D {
					if u, _, ok := v.h.Core().Emoji(e.emoji); ok && u != "" {
						return v.emojiImg(gtx, u, 32)
					}
					return v.icon(gtx, "check-circle", 32, v.p.Presence)
				})
			}),
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Bottom: 4}.Layout(gtx, func(gtx C) D { return v.centered(gtx, 16, wBold, v.p.Text, e.title) })
			}),
			layout.Rigid(func(gtx C) D {
				return popups.TextBox(gtx, v.th, theme.TextStyle{Size: 15, LineHeight: 22, Color: v.p.Text, Align: text.Middle}, e.body)
			}),
			layout.Rigid(func(gtx C) D {
				if !e.showAll {
					return D{}
				}
				return layout.Inset{Top: 12}.Layout(gtx, func(gtx C) D { return v.linkButton(gtx, &v.showAll, 15, nsMentions.T("Show all activity")) })
			}),
		)
	})
}

func (v *Activity) footer(gtx C, failed bool) D {
	switch {
	case v.paging:
		// ActivityRowLoader: Slack's loading spinner under the last row.
		return layout.Inset{Top: 12, Bottom: 16}.Layout(gtx, func(gtx C) D {
			return layout.Center.Layout(gtx, func(gtx C) D { return actSpinner(gtx, gtx.Dp(20), v.p.Muted) })
		})
	case failed && v.offline:
		// ActivityRowLoader without a connection: InlineOfflineIndicator
		return v.offlineFooter(gtx)
	case failed, v.more.paused:
		return layout.Inset{Top: 12, Bottom: 16}.Layout(gtx, func(gtx C) D {
			return layout.Center.Layout(gtx, func(gtx C) D {
				return v.button(gtx, &v.retryMore, btnOutline, true, "Load more")
			})
		})
	}
	return D{Size: image.Pt(gtx.Constraints.Min.X, gtx.Dp(16))}
}

// ---- rows ----

func (v *Activity) row(gtx C, it *core.ActivityItem, i int) D {
	key := actKey(it)
	r := v.rowFor(key)
	// the row's message as a list on screen draws it this frame, else the
	// newest copy Activity has (activity_msgs.go)
	v.pollLists(it)
	it = v.rowItem(r, it)
	if actRowGone(it, r.msgGone) {
		return D{} // the item renders null (actRowGone)
	}
	if r.built && r.dSrc != r.liSrc {
		// a newer copy than the row was described from: its text and
		// marks follow in this frame
		page, _, _ := v.data.get()
		hay := r.d.hay
		r.d, r.gen, r.dSrc = v.describe(it, page.Convs), i18n.Gen(), r.liSrc
		r.mark, r.markOK = v.readMark(it)
		if v.selOK && v.selKey == key {
			v.selDesc = r.d
		}
		if v.searchOn && v.query.text() != "" && r.d.hay != hay {
			v.dirty = true // the search filters on the text
		}
	}
	// a click on an agent entry's action button (activity_leftovers.go)
	// marks the row read and doesn't open it (ControlledClick skips a
	// BUTTON target)
	onActions := v.agentActionsClicked(gtx, r)
	// a deferred click is the next frame's to decide, and only its: a row
	// not laid out then (scrolled off, the page changed) drops it
	// (a row laid out again in its click's frame leaves it be)
	late, split := false, v.splitClick()
	if fn := v.frameNo(gtx); r.clickLater && fn != r.clickFrame { // a later frame (the view may lay out twice a frame: the peek)
		late, r.clickLater = fn == r.clickFrame+1, false
		if late {
			split = r.clickSplit // the click's own frame's
		}
	}
	clicked := r.click.Clicked(gtx) && !onActions
	if h := r.click.History(); clicked && len(h) > 0 && h[len(h)-1].Start.Equal(gtx.Now) {
		// pressed and released in this frame: what took the press (a
		// pill, a link) marks it as this frame lays the row out, so the
		// click is decided in the next, with this frame's modifiers
		r.clickLater, r.clickSplit, r.clickFrame, clicked = true, split, v.frameNo(gtx), false
		gtx.Execute(op.InvalidateCmd{})
	}
	clicked = clicked || late
	if clicked && (pressedOn(&r.click, v.ctlPress) || pressedOn(&r.click, v.pillPress)) {
		// ControlledClick: a link, mention, button or reaction pill took
		// the click (content_menu.go)
		clicked = false
	}
	if onActions && v.isUnread(it, key) {
		v.markRead(it, key)
	}
	if clicked && v.pk.peeking { // the peek's row: maybeClosePeek, then the item in Activity
		v.openFromPeek(it, key, r)
	} else if clicked {
		// a click opens the row, in triage mode too (its checkbox picks
		// it); the list's focus moves to it
		v.focusKey = key
		switch {
		case v.splitOpenIf(split, it, key): // a split modifier click (activity_split.go)
		case v.selOK && v.selKey == key:
			v.selOK = false
			v.closeSecondary()
		default:
			v.choose(it, key, r)
		}
	}
	unread := v.isUnread(it, key)
	for b := range r.btns {
		if !ctxclick.Clicked(gtx, &r.btns[b]) {
			continue
		}
		switch actBtn(b) {
		case actBtnMarkRead:
			v.markRead(it, key)
			unread = false
		case actBtnMarkUnread:
			v.markUnread(it, key)
			unread = true
		case actBtnClear:
			v.clear(it, key)
		case actBtnRestore:
			v.unclear(it, key)
		case actBtnMore:
			// ActionsOverflowMenu: a 300px menu at the button's
			// bottom-right, 6px below it, holding the bar up while open
			r.menu = v.actMenuAt(v.btnRect(gtx, &r.btns[b]), *it, key, unread)
		case actBtnComplete:
			v.markComplete(it)
		case actBtnReschedule:
			if ph, ok := v.h.(popups.Host); ok {
				if items := v.rescheduleMenu(ph, it); len(items) > 0 {
					ph.ShowOverlay(popups.NewMenuOpts(ph, items, popups.MenuOpts{Anchor: image.Rectangle{Min: v.pointerAt(), Max: v.pointerAt()}, Width: 240}))
				}
			}
		}
	}
	if r.complete.Clicked(gtx) {
		v.markComplete(it)
	}
	for i, a := range v.inviteActions(it) {
		if i >= len(r.invC) {
			continue
		}
		c := &r.invC[i]
		if a != core.InviteActIgnore && it.Invite != nil && v.flights.busy(it.Invite.ID) {
			for c.Clicked(gtx) { // Accept loading while its flow runs: not pressable
			}
			continue
		}
		if c.Clicked(gtx) {
			for c.Clicked(gtx) { // one flow per frame (sc_invite_actions.go)
			}
			v.inviteClicked(it, a)
		}
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &r.ctx, Kinds: pointer.Press})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok && ctxclick.Press(e) {
			v.actMenuOpen(v.pointerAt(), *it, key, unread)
		}
	}
	if r.built && len(r.d.waits) > 0 && v.waitOver(r.d.waits) {
		// a member the row drew without a name is in the store now (or
		// known not to exist) before a "names" said so, e.g. another
		// view's fetch: describe it again (missing_member.go)
		r.built = false
		v.dirty = true
	}
	if v.dirty {
		// A click above changed rows (or the pane) already drawn this
		// frame: draw again.
		gtx.Execute(op.InvalidateCmd{})
	}
	sel := v.selOK && v.selKey == key
	focused := v.kbFocused && v.focusKey == key
	r.v, r.it, r.key, r.unread = v, it, key, unread
	r.idx, r.hasFocus = i, focused
	r.followsDivider = i > 0 && i <= len(v.vis) && v.vis[i-1] < 0 && v.vis[i-1] != actVisSpacer
	next := i + 1
	if next < len(v.vis) && v.vis[next] == actVisSpacer {
		next++
	}
	r.precedesHeader = v.isHeader(next)
	if v.superNarrow {
		// ActivityRowContentSingleLine's --follows-divider (the item
		// before is a date divider or a section header) and
		// --precedes-header (the next, past a spacer, is a header)
		prev, next := -1, i+1
		if i > 0 {
			prev = v.vis[i-1]
		}
		if next < len(v.vis) && v.vis[next] == actVisSpacer {
			next++
		}
		r.snTop = !(i > 0 && prev < 0 && prev != actVisSpacer)
		r.snBottom = !sel && !v.isHeader(next)
	}
	r.denseMid = -1 // denseContent's, unless a plugin drew the row
	var d D
	if v.triage() {
		// activity_multi_line_row_triage_container: 22px, the 16px
		// checkbox, the card 10px after it, 16px at its right
		lead, end := gtx.Dp(actTriageLead), gtx.Dp(actTriageEnd)
		func() {
			defer op.Offset(image.Pt(lead, 0)).Push(gtx.Ops).Pop()
			g := gtx
			g.Constraints.Max.X = max(0, gtx.Constraints.Max.X-lead-end)
			g.Constraints.Min.X = g.Constraints.Max.X
			d = slackc.Component(g, "ActivityItem", r, (*actRow).itemProps, (*actRow).layoutItem)
		}()
		v.rowCheck(gtx, r, d.Size.Y)
		if focused && v.kbMode {
			func() {
				defer op.Offset(image.Pt(lead, 0)).Push(gtx.Ops).Pop()
				v.focusRing(gtx, d.Size)
			}()
		}
		d.Size.X = gtx.Constraints.Max.X
	} else {
		d = slackc.Component(gtx, "ActivityItem", r, (*actRow).itemProps, (*actRow).layoutItem)
		if focused && v.kbMode {
			v.focusRing(gtx, d.Size)
		}
	}
	// Drain the bar's hover events even when it isn't drawn this frame, so
	// moving from the row onto the bar keeps it up.
	for {
		if _, ok := r.bar.Update(gtx); !ok {
			break
		}
	}
	if r.menu != nil && r.menu.Dismissed() {
		r.menu = nil // onPopoverClose: setActionsVisible(false)
	}
	if (sel || focused || r.click.Hovered() || r.bar.Hovered() || r.menu != nil) && !v.underSticky(gtx, i) {
		// activity_multi_line_row_content__actions_toggle, inside the
		// content box (the container's 12px padding): top 2px,
		// translateY(-100%), above the row; --firstEntry (the row after
		// the top-anchor-hack item, list item 0) top 4px with no
		// transform, inside it; --peek top -4px, right 0, inside it
		y, right := -gtx.Dp(25), gtx.Dp(16)
		switch {
		case v.dense:
			// activity_single_line_row_content__actions_toggle: centred on
			// the content box (top 50%, translateY(-50%)), right -4px,
			// over the text (no space kept for it but the wide row's
			// location padding)
			mid := r.denseMid
			if mid < 0 {
				mid = d.Size.Y / 2
			}
			y = mid - gtx.Dp(40)/2
		case v.pk.peeking:
			y, right = gtx.Dp(12-4), gtx.Dp(20)
		case i == 0:
			y = gtx.Dp(12 + 4)
		}
		barW := d.Size.X
		if v.triage() {
			barW -= gtx.Dp(actTriageEnd) // the card's right edge
		}
		r.barY, r.barRight = y, right
		v.hoverBar(gtx, r, unread, barW, y, right)
	}
	return d
}

// --- Slack boundaries of an activity row (docs/PLUGINS-components.md §1.7) ---

// itemShape is Slack's activityItem prop.
func (r *actRow) itemShape() slackc.Props {
	it := r.it
	p := slackc.Props{"key": r.key, "type": it.Type, "channelId": it.Channel, "messageTs": it.TS,
		"feedTs": it.FeedTS, "ts": it.FeedTS, "isUnread": r.unread, "isArchived": it.Archived, "isPriority": it.Priority}
	set := func(k, s string) {
		if s != "" {
			p[k] = s
		}
	}
	set("threadTs", it.ThreadTS)
	// a bundle's latest and first unread messages: BetterBlock counts the
	// blocked replies it takes off a thread's badge from minUnreadTs on
	set("latestTs", it.LatestTS)
	set("minUnreadTs", it.MinUnreadTS)
	// the person behind an item without a message, where Slack's item keeps
	// them (BetterBlock hides a blocked person's rows by these)
	payload := func(k, field string) {
		if it.Actor != "" {
			p[k] = slackc.Props{field: it.Actor}
		}
	}
	switch it.Type {
	case "quietly_added_to_channel":
		payload("quietlyAddedToChannelPayload", "inviter_user_id")
	case "unjoined_channel_mention":
		payload("unjoinedChannelMentionPayload", "inviter_user_id")
	case "list_user_mentioned":
		payload("listUserMentionPayload", "mentioned_by")
	case "list_record_edited":
		payload("listEditPayload", "edited_by")
	case "list_record_assigned":
		payload("listPayload", "assigned_by")
	case "team_joiner_invite":
		set("invite", it.Actor) // the joiner
	default:
		set("invite", it.InviteID)
	}
	if it.Count > 0 {
		p["unreadCount"] = it.Count
	}
	if rx := it.Reaction; rx != nil {
		p["reactionName"], p["reactionUser"] = rx.Name, rx.User
	}
	return p
}

func (r *actRow) density() string {
	if r.v.dense {
		return "dense"
	}
	return "detailed"
}

// itemProps: ActivityItem {activityItem, msg, className, isRead, density}.
func (r *actRow) itemProps() slackc.Props {
	v := r.v
	return slackc.Props{"$key": r.key, "activityItem": r.itemShape(), "msg": r.itemSent.send(r.it.Msg),
		"className": "", "isRead": !r.unread, "isSelected": v.selOK && v.selKey == r.key,
		"density": r.density(), "showAsCard": false, "inTriageMode": false, "isDmTab": v.dmOnly()}
}

// layoutItem is the row (ActivityItem's native). Under a patch it honours
// className (the known StreamerMode classes, for CSS) and msg (the sender's
// name and avatar, e.g. ShowRealUser).
func (r *actRow) layoutItem(gtx C, p slackc.Props) D {
	v, it := r.v, r.it
	r.cur = &r.d
	sel := v.selOK && v.selKey == r.key
	hov := r.click.Hovered()
	var mods uint64
	if !slackc.Patched("ActivityItem") {
		r.om = nil
	}
	if p != nil {
		mods = classMods(p.StrOr("className", ""), actItemMods)
		r.om = nil
		// a tree of another message (the item's latest reply before a new
		// one landed, JS not having drawn it again) says nothing of this
		// one: neither its text nor its sender
		if mp := p.Map("msg"); mp != nil && it.Msg != nil && !r.d.invite && it.Reaction == nil && mp.StrOr("ts", it.Msg.TS) == it.Msg.TS {
			// a tree JS hasn't drawn since the message changed hands back
			// a revision before: that's the props the row sent, not the
			// plugin's text (activity_msgs.go echoed)
			if !r.itemSent.echoed(mp) {
				r.om = r.textOverride(it.Msg, mp)
			}
			om := msgOverride(it.Msg, mp)
			r.pd = r.d
			if n, av := v.authorOf(&om); n != "" {
				r.pd.name, r.pd.avatar, r.pd.nameDense = n, av, n
			}
			r.cur = &r.pd
		}
	}
	if hov {
		mods |= actModHovered
	}
	if sel {
		mods |= actModSelected
	}
	def := actItemClass
	if !slackc.Styles.Empty() && channelIcon(v.h.Core(), it.Channel, "") == "lock-filled" {
		def = actItemPrivateClass // its destination's lock icon, for :has() (Slick StreamerMode)
	}
	st := def.Enter(gtx, hoverState(hov), mods)
	defer st.Leave()
	if st.Hidden() {
		return D{}
	}
	if !st.Active() {
		return r.itemBody(gtx, st, sel)
	}
	return st.Wrap(gtx, func(gtx C) D { return r.itemBody(gtx, st, sel) })
}

func (r *actRow) itemBody(gtx C, st slackc.Styled, sel bool) D {
	v := r.v
	return r.click.Layout(gtx, func(gtx C) D {
		pointerCursor(gtx)
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		m := op.Record(gtx.Ops)
		// the item is cursor: pointer (.p-activity_ia4_page__item:hover,
		// .activity_row_content_container), every kind's body under the
		// hand (handBody)
		dims := v.handBody(gtx, func(gtx C) D { return v.rowContent(gtx, r) })
		call := m.Stop()
		rect := image.Rectangle{Max: dims.Size}
		bg := v.p.ReadFill
		if r.unread {
			bg = v.p.Bg
			if v.picked[r.key] {
				// --bulk-selected (base-hgl-1) beats --unread's base-pry;
				// a read row's --read-fill wins over it (Slack's cascade)
				bg = v.p.PillOnBg
			}
		}
		if sel {
			bg = v.p.SelBg
		}
		if r.click.Hovered() {
			// bordered separators: a hovered row is base-pry under the
			// base-pry-hover overlay, read or not (selected rows keep theirs)
			if !sel {
				bg = v.actHover(v.p.Bg)
			}
		}
		fill(gtx, rect, st.Background(bg))
		call.Add(gtx.Ops)
		cl := clip.Rect(rect).Push(gtx.Ops)
		pass := pointer.PassOp{}.Push(gtx.Ops)
		event.Op(gtx.Ops, &r.ctx)
		pass.Pop()
		cl.Pop()
		h := max(1, gtx.Dp(1))
		if v.dense && v.superNarrow {
			// --super_narrow_dense: border-top 1px otl-ter, border-bottom
			// none, which the later bordered separators' rule puts back on
			// rows neither selected nor before a header
			if r.snTop {
				fill(gtx, image.Rect(0, 0, dims.Size.X, h), v.p.Border)
			}
			if r.snBottom {
				fill(gtx, image.Rect(0, dims.Size.Y-h, dims.Size.X, dims.Size.Y), v.p.Border)
			}
			return dims
		}
		fill(gtx, image.Rect(0, dims.Size.Y-h, dims.Size.X, dims.Size.Y), v.p.Border)
		return dims
	})
}

func (r *actRow) avSize() unit.Dp { return r.v.avSize() }

// avatarProps: ActivityRowContentSenderAvatarLayout {activityItem, size,
// density, isCentered, children: the avatar}. Both of Slack's rows pass
// density "dense"; size is "large" only for the peek's Detailed rows
// (ShowSendingBot sizes its badge from it).
func (r *actRow) avatarProps() slackc.Props {
	size := "small"
	if r.avSize() == actPeekAv {
		size = "large"
	}
	av := slackc.Props{"size": int(r.avSize()), "isInteractive": false}
	if m := r.it.Msg; m != nil {
		if m.User != "" {
			av["userId"] = m.User
		}
		if m.BotID != "" {
			av["botId"] = m.BotID
		}
	}
	return slackc.Props{"$key": r.key + "/avatar", "activityItem": r.itemShape(), "size": size, "density": "dense", "isCentered": r.v.dense,
		"children": slackc.Child("ConnectedBaseAvatar", av, func(gtx C, _ slackc.Props) D {
			return r.v.actAvatarOf(gtx, r.cur, r.avSize())
		})}
}

func (r *actRow) layoutAvatar(gtx C, p slackc.Props) D {
	var mods uint64
	if r.v.dense {
		mods = 1
	}
	st := actAvatarClass.Enter(gtx, 0, mods)
	defer st.Leave()
	if st.Hidden() {
		return D{}
	}
	// entry_avatar / single_line avatar: opacity .8 until unread, on the
	// wrapper, so a plugin's children have it too
	if !r.unread {
		defer paint.PushOpacity(gtx.Ops, 0.8).Pop()
	}
	if e, ok := slackc.PropChildren(p); ok {
		return slackc.LayoutElement(gtx, e)
	}
	if !st.Active() {
		return r.v.actAvatarOf(gtx, r.cur, r.avSize())
	}
	return st.Wrap(gtx, func(gtx C) D { return r.v.actAvatarOf(gtx, r.cur, r.avSize()) })
}

// nameProps: ActivityPrivacyBlurredName {activityItem, children: the name}.
// Clack's own prop "blurred" draws the blurred variant.
func (r *actRow) nameProps() slackc.Props {
	return slackc.Props{"$key": r.key + "/name", "activityItem": r.itemShape(), "blurred": false,
		"children": slackc.Child("ActivityItemName", slackc.Props{"name": r.cur.name}, func(gtx C, _ slackc.Props) D {
			return r.nameText(gtx, slackc.Styled{}, false)
		})}
}

// layoutName is the sender/conversation name (ActivityPrivacyBlurredName's
// native): plugin children laid out in its place, or the name, blurred
// when the blurred prop is set.
func (r *actRow) layoutName(gtx C, p slackc.Props) D {
	st := actNameClass.Enter(gtx, 0, 0)
	defer st.Leave()
	if st.Hidden() {
		return D{}
	}
	if r.nameMax > 0 {
		gtx.Constraints.Max.X = r.nameMax
	}
	if e, ok := slackc.PropChildren(p); ok {
		return slackc.LayoutElement(gtx, e)
	}
	blur := p.Bool("blurred") || p.Bool("isBlurred")
	if !st.Active() {
		return r.nameText(gtx, st, blur)
	}
	return st.Wrap(gtx, func(gtx C) D { return r.nameText(gtx, st, blur) })
}

func (r *actRow) nameText(gtx C, st slackc.Styled, blur bool) D {
	v := r.v
	col := st.Color(r.nameCol)
	size := st.FontSize(15)
	name := r.cur.name
	if v.dense && r.cur.nameDense != "" {
		name = r.cur.nameDense
	}
	if r.nameMax > 0 {
		gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, r.nameMax)
	}
	line := func(gtx C, s string) D {
		switch {
		case blur:
			return v.blurPara(gtx, size, 22, r.nameW, col, s)
		case v.dense:
			return v.label(gtx, size, r.nameW, col, s)
		}
		return v.para(gtx, size, 22, r.nameW, col, 1, s)
	}
	if name == "" {
		if r.cur.nameBlank {
			return line(gtx, "")
		}
		// no sender, or one the store can't name yet: BaseMissingMember
		// (missing_member.go), its default type, on the name's line
		return v.missingBar(gtx, false, &r.missTip, func(gtx C) D { return line(gtx, "") })
	}
	d := line(gtx, name)
	if !blur {
		r.nameHov.Layout(gtx, r.reactor(), d.Size)
	}
	return d
}

// reactor is the member a reaction row's name stands for ("" otherwise).
func (r *actRow) reactor() string {
	if it := r.it; it != nil && it.Type == "message_reaction" && it.Reaction != nil && r.cur == &r.d {
		return it.Reaction.User
	}
	return ""
}

// preview is the message body, tagged data-qa="activity-item-message".
func (r *actRow) preview(gtx C, lines int) D {
	st := actMsgClass.Enter(gtx, 0, 0)
	defer st.Leave()
	if st.Hidden() {
		return D{}
	}
	if !st.Active() {
		return r.v.msgBodySub(gtx, r.msg(), !r.unread, lines, "", r.inertPreview())
	}
	return st.Wrap(gtx, func(gtx C) D { return r.v.msgBodySub(gtx, r.msg(), !r.unread, lines, "", r.inertPreview()) })
}

func (v *Activity) choose(it *core.ActivityItem, key string, r *actRow) {
	v.selUnread = v.isUnread(it, key) // selectedItemUnreadState (the VIP order keeps it)
	v.sel, v.selKey, v.selOK, v.selDesc = *it, key, true, r.d
	v.focusKey = key
	v.markRead(it, key)
	if it.ListID != "" && it.ListRecord != "" { // a list item opens its pane (mount_features_lists.go)
		if lo, ok := v.h.(interface{ OpenListItem(listID, recID string) }); ok {
			lo.OpenListItem(it.ListID, it.ListRecord)
		}
	}
	v.openSecondary() // activity_panel.go: beside the inbox, in the app's column
	v.jumpPane()      // or in the view's own pane, at the message
	v.prevList.Position = layout.Position{}
	v.dirty = true
}

// markRead marks an item read: locally right away, then in Slack
// (activity.markRead). A failed write puts the row back.
func (v *Activity) markRead(it *core.ActivityItem, key string) {
	if !v.isUnread(it, key) {
		return
	}
	v.setRead(key, true, *it, "Couldn’t mark as read: ", func(ctx context.Context, c *core.App, item core.ActivityItem) error {
		return c.MarkActivityRead(ctx, item)
	})
}

// Search opens the list's search field with q in it, as typing q there
// does (the ui tests' idle window with the search open).
func (v *Activity) Search(q string) {
	v.searchOn = true
	v.query.ed.SetText(q)
	v.dirty = true
}

// readAllLocal is badge_counts_updated with its counts at 0 (VxbD
// handleBadgeCountsUpdatedRTMEvent): each unread row of p is marked read
// here alone, with no activity.markRead (Japw m$ with isLocalOnlyUpdate),
// but for the reactions' and the rows whose message the store doesn't
// hold (m$ reads getMessageByTimestamp of the row's latestTs under the
// inbox, else its messageTs, and stops without one). The badges are the
// event's, already 0. The mark is a write to the page Activity holds, as
// Slack's is to its store's item: a load that went out after it brings
// the server's state, which replaces it (zeroRead).
func (v *Activity) readAllLocal(p *core.ActivityPage) {
	c := v.h.Core()
	if c == nil {
		return
	}
	inbox := c.ActivityInbox()
	for i := range p.Items {
		it := &p.Items[i]
		key := actKey(it)
		if it.Type == "message_reaction" || !v.isUnread(it, key) {
			continue
		}
		ts := actMessageTS(it)
		if inbox && it.LatestTS != "" {
			ts = it.LatestTS
		}
		if it.Channel == "" || ts == "" {
			continue
		}
		if _, ok := c.S.FindHeld(it.Channel, ts); !ok {
			continue
		}
		if read, ok := v.override[key]; ok && !read {
			delete(v.override, key) // a row marked unread here: the zero is newer
		}
		if v.zeroRead == nil {
			v.zeroRead = map[string]uint64{}
		}
		v.zeroRead[key] = v.loads
		v.dirty = true
	}
}

// markUnread is the hover bar's "Mark as unread" (activity.markUnread).
func (v *Activity) markUnread(it *core.ActivityItem, key string) {
	v.setRead(key, false, *it, "Couldn’t mark as unread: ", func(ctx context.Context, c *core.App, item core.ActivityItem) error {
		return c.MarkActivityUnread(ctx, item)
	})
}

func (v *Activity) setRead(key string, read bool, item core.ActivityItem, fail string, write func(context.Context, *core.App, core.ActivityItem) error) {
	// the badge loses what the row showed unread, not what the server last
	// said: a row marked unread here still has item.Unread false
	// (decActivityBadges)
	item.Unread = v.isUnread(&item, key)
	prev, had := v.override[key]
	v.override[key] = read
	v.dirty = true
	// a mark the realtime entries meanwhile can't undo (activity_marks.go)
	id := v.pending.record(key, !read, item.FeedTS)
	v.writeThen(fail, func(ctx context.Context, c *core.App) error { return write(ctx, c, item) }, func() {
		if had {
			v.override[key] = prev
		} else {
			delete(v.override, key)
		}
		v.dirty = true
	}, func() { v.pending.clear(key, id) })
}

// markAllRead is select-all's "Mark as read": the whole inbox at once
// (activity.markAllRead) when nothing narrows it, else the unread rows
// shown.
func (v *Activity) markAllRead() {
	page, _, _ := v.data.get()
	var items []core.ActivityItem
	var keys []string
	for _, i := range v.vis {
		if i >= len(page.Items) {
			continue
		}
		it := &page.Items[i]
		if k := actKey(it); v.isUnread(it, k) {
			cp := *it
			cp.Unread = true // as the row shows it (setRead)
			items, keys = append(items, cp), append(keys, k)
		}
	}
	if len(items) == 0 {
		return
	}
	prev := make(map[string]bool, len(keys))
	for _, k := range keys {
		if r, ok := v.override[k]; ok {
			prev[k] = r
		}
		v.override[k] = true
	}
	v.dirty = true
	ended := v.recordMarks(keys, items, false) // markItemsAsReadOrUnread's pending marks (activity_marks.go)
	all := !v.filtered() && !v.showCleared
	v.writeThen("Couldn’t mark as read: ", func(ctx context.Context, c *core.App) error {
		if all {
			return c.MarkAllActivityRead(ctx, "all")
		}
		return c.MarkActivityRead(ctx, items...)
	}, func() {
		for _, k := range keys {
			if r, ok := prev[k]; ok {
				v.override[k] = r
			} else {
				delete(v.override, k)
			}
		}
		v.dirty = true
	}, ended)
}

// clear archives an item (activity.archive): it leaves the inbox at once
// and a snackbar offers Undo, like Slack.
func (v *Activity) clear(it *core.ActivityItem, key string) {
	v.cleared[key] = true
	if v.selOK && v.selKey == key {
		v.selOK = false
	}
	v.dirty = true
	item := *it
	v.undo.item, v.undo.key, v.undo.until = item, key, time.Now().Add(6*time.Second)
	v.write("Couldn’t clear the item: ", func(ctx context.Context, c *core.App) error {
		return c.ClearActivity(ctx, item)
	}, func() {
		delete(v.cleared, key)
		v.undo.until = time.Time{}
		v.dirty = true
	})
}

// unclear restores a cleared item (activity.unarchive).
func (v *Activity) unclear(it *core.ActivityItem, key string) {
	prev, had := v.cleared[key]
	v.cleared[key] = false
	v.dirty = true
	item := *it
	v.write("Couldn’t restore the item: ", func(ctx context.Context, c *core.App) error {
		err := c.UnclearActivity(ctx, item)
		if err == nil {
			// A refresh may have dropped the row while it was cleared:
			// reload so a restored inbox row comes back.
			v.notes.mu.Lock()
			v.notes.fns = append(v.notes.fns, func() {
				if !v.showCleared {
					v.load(actRefresh)
				}
			})
			v.notes.mu.Unlock()
			v.h.Invalidate()
		}
		return err
	}, func() {
		if had {
			v.cleared[key] = prev
		} else {
			delete(v.cleared, key)
		}
		v.dirty = true
	})
}

// write runs a core activity write off the UI goroutine; on failure it
// toasts and runs revert on the UI goroutine. Writes run one at a time so
// Clear then Undo reach Slack in that order.
func (v *Activity) write(fail string, f func(context.Context, *core.App) error, revert func()) {
	v.writeThen(fail, f, revert, nil)
}

// writeThen is write, with after run on the UI goroutine once f answered
// (failed or not): the end of a pending mark (activity_marks.go). With an
// after, the answer (revert, then after) is applied in order with the
// realtime entries (applyPatches): one that came before the answer still
// meets the mark, and one after it the reverted state.
func (v *Activity) writeThen(fail string, f func(context.Context, *core.App) error, revert, after func()) {
	c := v.h.Core()
	go func() {
		v.wmu.Lock()
		defer v.wmu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err := f(ctx, c)
		if err == nil && after == nil {
			return
		}
		v.notes.mu.Lock()
		if err != nil && fail != "" {
			v.notes.msgs = append(v.notes.msgs, fail+friendlyErr(err))
		}
		switch {
		case after == nil:
			v.notes.fns = append(v.notes.fns, revert)
		case err != nil:
			v.notes.items = append(v.notes.items, actPatch{fn: func() { revert(); after() }})
		default:
			v.notes.items = append(v.notes.items, actPatch{fn: after})
		}
		v.notes.mu.Unlock()
		v.h.Invalidate()
	}()
}

// undoBar is the snackbar after Clear: a dark pill at the bottom center
// of the list with "Item cleared" and an Undo link, for six seconds.
func (v *Activity) undoBar(gtx C) {
	if v.undo.until.IsZero() {
		return
	}
	left := v.undo.until.Sub(gtx.Now)
	if left <= 0 {
		v.undo.until = time.Time{}
		return
	}
	gtx.Execute(op.InvalidateCmd{At: v.undo.until})
	size := gtx.Constraints.Max
	listW := size.X // centred under the list (main's split)
	if v.paneInView() {
		listW = size.X / 2
	}
	bg, fg, link := rgb(0x1d1c1d), rgb(0xffffff), rgb(0x1d9bd1)
	if v.th.Dark {
		// base-inv-pry / content-inv-pry / content-inv-hgl-1 in dark
		bg, fg, link = rgb(0x212428), rgb(0xf8f8f8), rgb(0x2ba5ce)
	}
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints.Min = image.Point{}
	d := layout.Inset{Top: 10, Bottom: 10, Left: 16, Right: 16}.Layout(g, func(gtx C) D {
		return row(gtx, layout.Middle,
			layout.Rigid(func(gtx C) D { return v.label(gtx, 15, wReg, fg, nsActivity.T("Activity item cleared")) }), // g+cq's toast
			hgap(16),
			layout.Rigid(func(gtx C) D {
				return v.undo.btn.Layout(gtx, func(gtx C) D {
					pointerCursor(gtx)
					return v.label(gtx, 15, wBold, link, nsActivity.T("Undo"))
				})
			}),
		)
	})
	call := m.Stop()
	at := image.Pt(max(0, (listW-d.Size.X)/2), size.Y-d.Size.Y-gtx.Dp(24))
	defer op.Offset(at).Push(gtx.Ops).Pop()
	r := image.Rectangle{Max: d.Size}
	theme.Shadow(gtx, r, gtx.Dp(8), gtx.Dp(6), argb(0x29000000))
	rrect(gtx, r, gtx.Dp(8), bg)
	call.Add(gtx.Ops)
}

// actNotes queues toasts from background goroutines; Layout shows them on
// the UI goroutine (Host.Toast isn't goroutine-safe).
type actNotes struct {
	mu    sync.Mutex
	msgs  []string
	fns   []func()   // reverts of failed writes (Activity)
	items []actPatch // realtime activity items and the badges' zero, in socket order (Activity)
	gone  []string   // keys of realtime activity_deleted items
	// the realtime watcher's pending passes (Activity): one each in fns
	// however many events come before a draw
	dirtyQueued, namesQueued bool
	rereadQueued             bool            // queueReread's
	members                  map[string]bool // the people "names" named since the last draw
	// what changed under the rows' descriptions since the last draw
	// (Activity.noteStale): members, conversations, or everything
	staleQueued, staleAll  bool
	staleUsers, staleConvs map[string]bool
}

// actPatch is a realtime activity item, or (zero) a badge_counts_updated
// summing to 0 (Activity.readAllLocal).
type actPatch struct {
	it   core.ActivityItem
	zero bool
	read *actReadUpTo // a thread or conversation read (activity_marks.go)
	fn   func()       // a mark's write answered (writeThen)
}

func (n *actNotes) add(h Host, s string) {
	n.mu.Lock()
	n.msgs = append(n.msgs, s)
	n.mu.Unlock()
	h.Invalidate()
}

func (n *actNotes) drain(h Host) {
	n.mu.Lock()
	msgs, fns := n.msgs, n.fns
	n.msgs, n.fns = nil, nil
	n.mu.Unlock()
	for _, f := range fns {
		f()
	}
	for _, s := range msgs {
		h.Toast(s)
	}
}

func (v *Activity) rowWhen(gtx C, d *actDesc, narrow bool) string {
	if d.at.IsZero() {
		return ""
	}
	if age := gtx.Now.Sub(d.at); age < time.Hour { // rK: "Just now" from the future too
		s, left := actRel(age)
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(left)})
		return s
	}
	if narrow {
		return d.whenNarrow
	}
	return d.when
}

// rowContent is the inside of an ActivityItem: the row's colours and
// time for this frame, then the Slack boundaries Slack renders there
// (rowKind). Read rows: sender and body content-sec, 400; unread:
// content-pry, the sender 900 in Detailed (activity_multi_line_row_content
// --unread) and 700 in Dense (activity_single_line_row_content--unread).
func (v *Activity) rowContent(gtx C, r *actRow) D {
	nameW, nameCol, bodyCol := wReg, v.p.Sec, v.p.Sec
	if r.unread {
		nameW, nameCol, bodyCol = wBlack, v.p.Text, v.p.Text
		if v.dense {
			nameW = wBold
		}
	}
	r.nameW, r.nameCol, r.nameMax, r.bodyCol = nameW, nameCol, 0, bodyCol
	r.pm, r.count = nil, actUnreadCount(r.it)
	return r.rowKind(gtx)
}

// detailedContent is ActivityRowContentMultiLine (gantry boot-render
// U5s4, CSS activity_multi_line_row_content*): the container's padding
// 12px 20px 12px 16px (grouped, bordered separators); avatar padding-top
// 6px; the stack padding-top 2px: name row 22px (sender, 8px, a 54px
// 13px timestamp), the body (15px/22px, 2 lines), the footer (padding-top
// 8px, 13px/18px: the 16px type icon, 4px, the text); then the status
// column (padding 5px 0 2px), 8px from the stack.
func (v *Activity) detailedContent(gtx C, r *actRow) D {
	d, unread := r.cur, r.unread
	// the row is the timestamp's container (activity_multi_line_row_content)
	bodyCol, when := r.bodyCol, v.rowWhen(gtx, d, gtx.Constraints.Max.X <= gtx.Dp(actNarrowW))
	return layout.Inset{Top: 12, Bottom: 12, Left: 16, Right: 20}.Layout(gtx, func(gtx C) D {
		return row(gtx, layout.Start,
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Top: 6}.Layout(gtx, func(gtx C) D {
					gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(r.avSize()))
					return slackc.Component(gtx, "ActivityRowContentSenderAvatarLayout", r, (*actRow).avatarProps, (*actRow).layoutAvatar)
				})
			}),
			hgap(8),
			layout.Flexed(1, func(gtx C) D {
				return layout.Inset{Top: 2}.Layout(gtx, func(gtx C) D {
					return col(gtx,
						layout.Rigid(func(gtx C) D {
							g := gtx
							g.Constraints.Min.Y = gtx.Dp(22)
							return row(g, layout.Middle,
								layout.Flexed(1, func(gtx C) D {
									gtx.Constraints.Min.X = 0
									return row(gtx, layout.Middle,
										layout.Rigid(func(gtx C) D {
											gtx.Constraints.Max.X = max(0, gtx.Constraints.Max.X-gtx.Dp(62))
											return slackc.Component(gtx, "ActivityPrivacyBlurredName", r, (*actRow).nameProps, (*actRow).layoutName)
										}),
										layout.Rigid(func(gtx C) D { return v.teamIcon(gtx, d) }),
										layout.Rigid(func(gtx C) D {
											if d.team == "" { // InviteSenderName: the inviter's organisation (Detailed)
												return D{}
											}
											return layout.Inset{Left: 4}.Layout(gtx, func(gtx C) D { return v.para(gtx, 15, 22, wReg, r.nameCol, 1, d.team) })
										}),
										hgap(8),
										layout.Rigid(func(gtx C) D {
											// entry_name_timestamp: 54px wide, padding-top 2px
											return layout.Inset{Top: 2}.Layout(gtx, func(gtx C) D { return v.actTime(gtx, when, false) })
										}),
									)
								}),
							)
						}),
						layout.Rigid(func(gtx C) D { return v.actBody(gtx, r, 2, bodyCol) }),
						layout.Rigid(func(gtx C) D {
							// ReminderMessage / ReminderText: Mark Complete
							// under the body while the to-do is incomplete
							// (cZ "detailed" "details")
							if r.it.Type != "saved_reminder" || r.it.ReminderItem != "message" && r.it.ReminderItem != "reminder" || !v.reminderIncomplete(r.it) {
								return D{}
							}
							return v.markCompleteButton(gtx, r)
						}),
						layout.Rigid(func(gtx C) D {
							if !d.pill {
								return D{}
							}
							return layout.Inset{Top: 8}.Layout(gtx, func(gtx C) D { return v.actFooter(gtx, d, unread) })
						}),
						layout.Rigid(func(gtx C) D {
							// entry_extras: the reaction row's reactions,
							// the Slack Connect invite's text actions
							// (activity_rows.go)
							return v.entryExtras(gtx, r)
						}),
					)
				})
			}),
			hgap(8),
			layout.Rigid(func(gtx C) D {
				switch {
				case r.agentOn(gtx):
					return layout.Inset{Top: 5, Bottom: 2}.Layout(gtx, func(gtx C) D { return v.agentStatus(gtx, r) })
				case v.typingOn(gtx, r.it): // ahead of the badge (activity_rows.go)
					return layout.Inset{Top: 5, Bottom: 2}.Layout(gtx, func(gtx C) D { return v.typingStatus(gtx, r) })
				case unread:
					return layout.Inset{Top: 5, Bottom: 2}.Layout(gtx, func(gtx C) D { return v.actStatus(gtx, r.count, unread) })
				case r.markOK: // read rows: the completed to-do, Draft, replied, reacted
					return layout.Inset{Top: 5, Bottom: 2}.Layout(gtx, func(gtx C) D { return v.markIcon(gtx, r) })
				}
				return D{}
			}),
		)
	})
}

// actDenseH is the Dense row's height: activity_row_content_container
// --dense --design-v3, 50px (padding 10px 12px; the grouped container's
// sides 20px), its bottom border included. --super_narrow_dense makes it
// height auto with a min-height of 50px (denseNarrow).
const actDenseH unit.Dp = 50

// actDenseLoc is --activity_single_line_location_width: clamp(100px,
// --activity_single_line_dm_location_width, 150px), the DM width being
// what ActivitySingleLineLocationSizer measures, ActivityDirectMessageLabel
// in bold 13px rounded up (ActivityList puts it on the list's style).
func (v *Activity) actDenseLoc(gtx C) int {
	return min(max(v.th.Measure(gtx, 13, wBold, nsActivity.T("Direct message")), gtx.Dp(100)), gtx.Dp(150))
}

// denseContent is ActivityRowContentSingleLine (gantry boot-render U5s4,
// CSS activity_single_line_row_content*), one line, 8px gaps: the leading
// block (flex-shrink 0, calc(200px - the location width + 100px): 200px
// unless the DM label is wider than 100px; 100px in a container 300px or
// narrower, 200px from 800px) with the 20px avatar, the sender (15px,
// flex 1, min-width 0: what gives way, with an ellipsis) and the status
// (flex-shrink 0: the unread badge or mark, then the 20px type icon); then
// the centre (flex 1, min-width 0; gaps 16px, 4px at 625px or narrower):
// the message (15px, one line, flex 1: what gives way there), the
// location (13px, flex-shrink 0, the location width, 224px from 800px)
// and the time (13px, 54px, flex-shrink 0, right-aligned, hidden while
// the row is hovered). The blocks are centred on the row; in the centre the
// message, the location and the time share a baseline (align-items:
// baseline). In a list under 625px it's denseNarrow.
func (v *Activity) denseContent(gtx C, r *actRow) D {
	if v.superNarrow {
		return v.denseNarrow(gtx, r)
	}
	d, unread := r.cur, r.unread
	// the 54px timestamp is its own container: the narrow variant
	bodyCol, when := r.bodyCol, v.rowWhen(gtx, d, true)
	hov := r.click.Hovered() || r.bar.Hovered()
	g := gtx
	g.Constraints = layout.Exact(image.Pt(gtx.Constraints.Max.X, gtx.Dp(actDenseH))) // the bottom border is drawn inside
	r.dn = actDenseBox{lines: 1, h: g.Constraints.Max.Y}
	r.denseMid = g.Constraints.Max.Y / 2
	return layout.Inset{Left: 20, Right: 20}.Layout(g, func(gtx C) D {
		cw := gtx.Constraints.Max.X
		locW := v.denseLoc
		lead, centreGap := gtx.Dp(200)-locW+gtx.Dp(100), unit.Dp(16)
		switch {
		case cw <= gtx.Dp(300):
			lead = gtx.Dp(100)
		case cw >= gtx.Dp(800):
			lead, locW = gtx.Dp(200), gtx.Dp(224)
		}
		if cw <= gtx.Dp(625) {
			centreGap = 4
		}
		r.dn.lead = lead
		return layout.W.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			base := v.denseBaseline(gtx)
			return row(gtx, layout.Middle,
				layout.Rigid(func(gtx C) D {
					gtx.Constraints = layout.Exact(image.Pt(lead, gtx.Dp(30)))
					return v.denseLeading(gtx, r)
				}),
				hgap(8),
				layout.Flexed(1, func(gtx C) D {
					gtx.Constraints.Min.X = 0
					return row(gtx, layout.Middle,
						layout.Flexed(1, func(gtx C) D {
							gtx.Constraints.Min.X = gtx.Constraints.Max.X
							r.dn.msg = gtx.Constraints.Max.X
							return v.denseMessage(gtx, r, bodyCol)
						}),
						layout.Rigid(func(gtx C) D {
							if !d.locOn {
								return D{}
							}
							return layout.Inset{Left: centreGap}.Layout(gtx, func(gtx C) D {
								box := image.Pt(locW, gtx.Constraints.Min.Y)
								room := locW
								if hov || r.key == v.focusKey && v.kbFocused {
									// __locationReserved (hovered or focused):
									// border-box, padding-inline-end 32px under
									// the actions; the box keeps its width
									room = max(0, locW-gtx.Dp(32))
								}
								onBaseline(gtx, base, room, func(gtx C) D { return v.denseLocation(gtx, d, unread) })
								r.dn.loc = box.X
								return D{Size: box}
							})
						}),
						layout.Rigid(func(gtx C) D {
							return layout.Inset{Left: centreGap}.Layout(gtx, func(gtx C) D {
								r.dn.time = gtx.Dp(54)
								box := image.Pt(gtx.Dp(54), gtx.Constraints.Min.Y)
								if !hov {
									onBaseline(gtx, base, box.X, func(gtx C) D { return v.actTime(gtx, when, true) })
								}
								return D{Size: box}
							})
						}),
					)
				}),
			)
		})
	})
}

// denseBaseline is where the Dense row's centre puts its text baseline,
// from the row's top: the message's 22px line centred in gtx's height.
func (v *Activity) denseBaseline(gtx C) int {
	h := gtx.Constraints.Min.Y
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(1<<20, h)}
	d := v.para(g, 15, 22, wReg, v.p.Text, 1, "x")
	m.Stop()
	return (h-d.Size.Y)/2 + d.Size.Y - d.Baseline
}

// onBaseline draws w, at most width wide, with its baseline base px down.
func onBaseline(gtx C, base, width int, w W) {
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(width, gtx.Constraints.Max.Y)}
	d := w(g)
	call := m.Stop()
	defer op.Offset(image.Pt(0, base-(d.Size.Y-d.Baseline))).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
}

// denseNarrow is ActivityRowContentSingleLine in a list under 625px
// (--super_narrow_dense): the container is height auto, min-height 50px,
// with border-top 1px (itemBody draws the borders); the row aligns its
// parts to the top; the leading block is 152px (__leadingSuperNarrow, but
// 100px in a container 300px or narrower: that container query comes
// later in the sheet and wins); the centre wraps (padding-top 1px, row-gap
// 2px): the message across the first line (flex-basis 100%), then __meta
// (flex, baseline): the location (width auto, min-width 0, at most 175px,
// flex-shrink 1: what gives way, with an ellipsis) and the timestamp
// (flex-shrink 0, width auto, start-aligned, no container of its own)
// after a "·" with 4px either side. The timestamp stays while the row is
// hovered and the location keeps no room for the actions, which sit over
// the text.
func (v *Activity) denseNarrow(gtx C, r *actRow) D {
	d, unread := r.cur, r.unread
	px := max(1, gtx.Dp(1))
	top, bottom := 0, 0
	if r.snTop {
		top = px
	}
	if r.snBottom {
		bottom = px
	}
	w := gtx.Constraints.Max.X
	cw := max(0, w-gtx.Dp(40))
	lead := gtx.Dp(152)
	if cw <= gtx.Dp(300) {
		lead = gtx.Dp(100)
	}
	// the timestamp's variant follows the row's container
	// (timestamp_variant_narrow at 285px or narrower)
	when := v.rowWhen(gtx, d, cw <= gtx.Dp(285))
	r.dn = actDenseBox{lead: lead, lines: 2}
	pad := gtx.Dp(10)
	var ch int
	func() {
		defer op.Offset(image.Pt(gtx.Dp(20), top+pad)).Push(gtx.Ops).Pop()
		g := gtx
		g.Constraints = layout.Constraints{Min: image.Pt(cw, 0), Max: image.Pt(cw, max(gtx.Constraints.Max.Y, gtx.Dp(200)))}
		ch = row(g, layout.Start,
			layout.Rigid(func(gtx C) D {
				// __leading: the 22px line of the sender, its parts centred
				gtx.Constraints = layout.Constraints{Min: image.Pt(lead, gtx.Dp(22)), Max: image.Pt(lead, gtx.Constraints.Max.Y)}
				return v.denseLeading(gtx, r)
			}),
			hgap(8),
			layout.Flexed(1, func(gtx C) D {
				gtx.Constraints.Min.X = 0
				r.dn.msg = gtx.Constraints.Max.X
				return layout.Inset{Top: 1}.Layout(gtx, func(gtx C) D {
					return col(gtx,
						layout.Rigid(func(gtx C) D {
							gtx.Constraints.Min.X = gtx.Constraints.Max.X
							gtx.Constraints.Min.Y = gtx.Dp(22)
							return v.denseMessage(gtx, r, r.bodyCol)
						}),
						vgap(2),
						layout.Rigid(func(gtx C) D { return v.denseMeta(gtx, r, when, unread) }),
					)
				})
			}),
		).Size.Y
	}()
	h := max(gtx.Dp(actDenseH), top+pad+ch+pad+bottom)
	// the content box (height 100%) and its middle, the actions' top 50%
	r.denseMid = top + pad + (h-top-bottom-2*pad)/2
	r.dn.h = h
	return D{Size: image.Pt(w, h)}
}

// denseMeta is the super narrow row's second line, __meta: the location
// (at most 175px, giving way to the timestamp) and the timestamp with its
// "·" (:before, margin 0 4px), 13px content-ter.
func (v *Activity) denseMeta(gtx C, r *actRow, when string, unread bool) D {
	d := r.cur
	avail, h := gtx.Constraints.Max.X, gtx.Dp(18)
	tm := op.Record(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Constraints{Max: image.Pt(1<<20, h)}
	td := row(lg, layout.Middle,
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Left: 4, Right: 4}.Layout(gtx, func(gtx C) D { return v.label(gtx, 13, wReg, v.p.Muted, "·") })
		}),
		layout.Rigid(func(gtx C) D { return v.label(gtx, 13, wReg, v.p.Muted, when) }),
	)
	tcall := tm.Stop()
	x := 0
	if d.locOn {
		g := gtx
		g.Constraints = layout.Constraints{Min: image.Pt(0, h), Max: image.Pt(max(0, min(gtx.Dp(175), avail-td.Size.X)), h)}
		x = layout.W.Layout(g, func(gtx C) D { return v.denseLocation(gtx, d, unread) }).Size.X
	}
	func() {
		defer op.Offset(image.Pt(x, max(0, h-td.Size.Y)/2)).Push(gtx.Ops).Pop()
		tcall.Add(gtx.Ops)
	}()
	r.dn.loc, r.dn.time = x, td.Size.X
	return D{Size: image.Pt(min(avail, x+td.Size.X), h)}
}

// denseLeading is __leading's inside, in gtx's box: __user (flex 1,
// min-width 0: the 20px avatar, 8px, the sender, which gives way with an
// ellipsis) and __status (flex-shrink 0, 8px after it: the status
// indicator, then the 20px type icon, 8px apart). Every part is centred
// at its own height (align-items: center).
func (v *Activity) denseLeading(gtx C, r *actRow) D {
	// The block's height stays out of the parts' constraints: a patched
	// part (the avatar) stretched to it and drew at its top.
	h := gtx.Constraints.Min.Y
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints.Min.Y = 0
	parts := v.denseLeadingParts(g, r)
	call := m.Stop()
	size := image.Pt(parts.Size.X, max(h, parts.Size.Y))
	defer op.Offset(image.Pt(0, (size.Y-parts.Size.Y)/2)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return D{Size: size}
}

func (v *Activity) denseLeadingParts(gtx C, r *actRow) D {
	d, unread := r.cur, r.unread
	r.dn.status, r.dn.typeIcon = 0, 0
	return row(gtx, layout.Middle,
		layout.Flexed(1, func(gtx C) D {
			// __user: flex 1, so the status sits at the leading block's end
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return row(gtx, layout.Middle,
				layout.Rigid(func(gtx C) D {
					gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(r.avSize()))
					d := slackc.Component(gtx, "ActivityRowContentSenderAvatarLayout", r, (*actRow).avatarProps, (*actRow).layoutAvatar)
					// centre the avatar, not a patched boundary's line box
					// (taller, the avatar at its top)
					d.Size.Y = min(d.Size.Y, gtx.Dp(r.avSize()))
					return d
				}),
				hgap(8),
				layout.Flexed(1, func(gtx C) D {
					gtx.Constraints.Min.X = 0
					r.nameMax = gtx.Constraints.Max.X
					if d.teamIcon != "" {
						r.nameMax = max(0, r.nameMax-gtx.Dp(20))
					}
					r.dn.name = r.nameMax
					return row(gtx, layout.Middle,
						layout.Rigid(func(gtx C) D {
							return slackc.Component(gtx, "ActivityPrivacyBlurredName", r, (*actRow).nameProps, (*actRow).layoutName)
						}),
						layout.Rigid(func(gtx C) D { return v.teamIcon(gtx, d) }),
					)
				}),
			)
		}),
		layout.Rigid(func(gtx C) D {
			var s D
			switch {
			case r.agentOn(gtx):
				s = layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return v.agentStatus(gtx, r) })
			case v.typingOn(gtx, r.it):
				s = layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return v.typingStatus(gtx, r) })
			case unread:
				s = layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return v.actStatus(gtx, r.count, unread) })
			case r.markOK:
				s = layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return v.markIcon(gtx, r) })
			}
			r.dn.status = s.Size.X
			return s
		}),
		layout.Rigid(func(gtx C) D {
			if d.typeIcon == "" {
				return D{}
			}
			s := layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return v.actTypeIcon(gtx, d) })
			r.dn.typeIcon = s.Size.X
			return s
		}),
	)
}

// denseMessage is __message: the body on one 15px/22px line (clamped to
// it) or the row's preview text.
func (v *Activity) denseMessage(gtx C, r *actRow, bodyCol color.NRGBA) D {
	d := r.cur
	if m := r.msg(); m != nil && !d.invite && len(m.Doc.Blocks) > 0 {
		gtx.Constraints.Min.Y, gtx.Constraints.Max.Y = gtx.Dp(22), gtx.Dp(22)
		defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
		return v.actBody(gtx, r, 1, bodyCol)
	}
	return layout.W.Layout(gtx, func(gtx C) D { return v.para(gtx, 15, 22, wReg, bodyCol, 1, d.prev) })
}

// denseLocation is __location's content at its own width within gtx's
// (white-space nowrap, an ellipsis): the channel's InlineChannelEntity, or
// the location's icon and text; bold on unread rows.
func (v *Activity) denseLocation(gtx C, d *actDesc, unread bool) D {
	w := wReg
	if unread {
		w = wBold
	}
	gtx.Constraints.Min.X = 0
	if d.locEnt {
		return v.chanEntity(gtx, d.ent, 13, w, v.p.Muted)
	}
	return row(gtx, layout.Middle,
		layout.Rigid(func(gtx C) D {
			if d.locIcon == "" {
				return D{}
			}
			return layout.Inset{Right: 4}.Layout(gtx, func(gtx C) D { return v.icon(gtx, icons.Slack(d.locIcon), 13, v.p.Muted) })
		}),
		layout.Rigid(func(gtx C) D {
			gtx.Constraints.Min.X = 0
			return v.para(gtx, 13, 18, w, v.p.Muted, 1, d.loc)
		}),
	)
}

// actTypeIcon is the Dense row's ActivityDecoupledTypeIcon: a 20px box,
// content-ter, holding the type's 20px icon or the reaction's emoji.
func (v *Activity) actTypeIcon(gtx C, d *actDesc) D {
	s := gtx.Dp(20)
	g := gtx
	g.Constraints = layout.Exact(image.Pt(s, s))
	return layout.Center.Layout(g, func(gtx C) D {
		if d.typeIcon == "reaction" {
			// the img inherits the type icon's colour (content-ter) and
			// the row's 15px font for its alt text
			return v.reactionEmoji(gtx, d, 15, wReg, v.p.Muted)
		}
		return v.icon(gtx, icons.Slack(d.typeIcon), 20, v.p.Muted)
	})
}

// actFooter draws the Detailed footer (activity_multi_line_row_content
// __entry_footer): 13px/18px content-ter; the 16px type icon and 4px when
// the type has one; the text with the destination in bold
// (activity_row_content__footer_name, 700), a list's lists icon before
// its title.
func (v *Activity) actFooter(gtx C, d *actDesc, unread bool) D {
	f := d.ft
	ch := []layout.FlexChild{
		layout.Rigid(func(gtx C) D {
			if d.footIcon == "" {
				return D{}
			}
			return layout.Inset{Right: 4}.Layout(gtx, func(gtx C) D { return v.icon(gtx, icons.Slack(d.footIcon), 16, v.p.Muted) })
		}),
	}
	if d.footText {
		if f.pre != "" {
			ch = append(ch, layout.Rigid(func(gtx C) D { return v.label(gtx, 13, wReg, v.p.Muted, f.pre) }))
		}
		switch {
		case f.ent:
			// the channel's InlineChannelEntity, bold (footer_name)
			ch = append(ch, layout.Rigid(func(gtx C) D { return v.chanEntity(gtx, d.ent, 13, wBold, v.p.Muted) }))
		case f.nameIcon != "":
			ch = append(ch, layout.Rigid(func(gtx C) D {
				return layout.Inset{Right: 4}.Layout(gtx, func(gtx C) D { return v.icon(gtx, icons.Slack(f.nameIcon), 13, v.p.Muted) })
			}))
		}
		if f.name != "" && !f.ent {
			ch = append(ch, layout.Rigid(func(gtx C) D { return v.label(gtx, 13, wBold, v.p.Muted, f.name) }))
		}
		if f.post != "" {
			ch = append(ch, layout.Rigid(func(gtx C) D { return v.label(gtx, 13, wReg, v.p.Muted, f.post) }))
		}
	}
	g := gtx
	g.Constraints.Min.Y = gtx.Dp(18)
	return row(g, layout.Middle, ch...)
}

// actEmojiText is the text aJri gives the reaction's Emoji (":name:"),
// which vbPY keeps as its displayText (an English name is its own
// localized one).
func actEmojiText(name string) string {
	if name == "" {
		return ""
	}
	return ":" + strings.Trim(name, ":") + ":"
}

// reactionEmoji is the reaction's vbPY Emoji (c-emoji__small, 16px) as
// ReactionContent and ActivityEntryTypeIcon draw it: the URL comes from the
// emoji store at render (p.i_ reads the reaction from redux each render), so
// a custom emoji that arrives after the feed was built still draws its
// image; with no URL, renderEmojiFallback's alt text in the surrounding
// font (size, weight, col).
func (v *Activity) reactionEmoji(gtx C, d *actDesc, size unit.Sp, weight font.Weight, col color.NRGBA) D {
	if u := v.reactionURL(d); u != "" {
		return v.emojiImg(gtx, u, 16)
	}
	return v.emojiAltFont(gtx, d.footAlt, 16, size, weight, col)
}

// reactionURL is the reaction emoji's image as the store has it now, else
// the one the item was built with.
func (v *Activity) reactionURL(d *actDesc) string {
	if d.footName != "" {
		if u, _, ok := v.h.Core().Emoji(d.footName); ok && u != "" {
			return u
		}
	}
	return d.footEmoji
}

// emojiAlt is vbPY's Emoji with no image URL (a custom emoji the store
// doesn't have): renderEmojiFallback still draws the <img>, with no src
// and alt ":name:", and Chrome paints the alt text from the top left of
// the size x size box (c-emoji__small, overflow hidden), clipped. A
// ":tada_custom:" reaction reads "Reacted :ta".
func (v *Activity) emojiAlt(gtx C, alt string, size unit.Dp) D {
	return v.emojiAltFont(gtx, alt, size, 13, wReg, v.p.Muted)
}

// emojiAltFont is emojiAlt with the alt text in the font the <img>
// inherits.
func (v *Activity) emojiAltFont(gtx C, alt string, size unit.Dp, ts unit.Sp, weight font.Weight, col color.NRGBA) D {
	sz := gtx.Dp(size)
	lg := gtx
	lg.Constraints = layout.Constraints{Max: image.Pt(1<<20, 1<<20)}
	m := op.Record(gtx.Ops)
	v.label(lg, ts, weight, col, alt)
	call := m.Stop()
	defer clip.Rect{Max: image.Pt(sz, sz)}.Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return D{Size: image.Pt(sz, sz)}
}

// actBody is ActivityRowContentDetails' message: the subtext ("You: ")
// then the message clipped to lines (the item's own cap when it has one),
// or the text Slack draws instead of a message, or Slack's loading
// shimmer while the message isn't known.
func (v *Activity) actBody(gtx C, r *actRow, lines int, col color.NRGBA) D {
	d := r.cur
	if d.lines > 0 {
		lines = d.lines
	}
	if !v.h.Core().ActivityLayoutRevisions() {
		lines = 1 // /ad9 ActivityMessage: L = R ? S : 1
	}
	if lb := d.list; lb != nil {
		// ListContent: the sentence around ListItemName (its list-item icon
		// before the title), one line
		return row(gtx, layout.Middle,
			layout.Rigid(func(gtx C) D { return v.label(gtx, 15, wReg, col, lb.pre) }),
			layout.Rigid(func(gtx C) D {
				if !lb.icon {
					return D{}
				}
				return layout.Inset{Right: 4}.Layout(gtx, func(gtx C) D { return v.icon(gtx, icons.Slack("list-item"), 16, col) })
			}),
			layout.Flexed(1, func(gtx C) D {
				gtx.Constraints.Min.X = 0
				return v.para(gtx, 15, 22, wReg, col, 1, lb.item+lb.post)
			}),
		)
	}
	if d.invite {
		if d.body == "" {
			return D{}
		}
		return v.para(gtx, 15, 22, wReg, col, lines, d.body)
	}
	if r.msg() == nil {
		if r.it.Channel == "" || r.msgGone || v.gaveUp(r.it) {
			// ActivityRowContentDetails draws no body for a message the
			// store doesn't have (deleted since: activity_msgs.go; or none
			// at all: isNonExistent, MsgGone), the shimmer only for one
			// it's still fetching (isUnknown). One whose fetches failed
			// until core gave up (MessageGaveUp) isn't deleted: its row
			// stays, with no body and no skeleton for ever, until an
			// answer brings the message
			return D{}
		}
		return v.shimmerLine(gtx, 240)
	}
	if d.subReact && (v.dense || !v.h.Core().ActivityLayoutRevisions()) {
		// QTZf ReactionContent's span.margin_right_25 subtext ("Reacted
		// to:" in Dense, "You:" before your message without the layout
		// revisions) runs inline in ActivityMessage's one truncated line:
		// the message's own text run, its colour and baseline, the 4px
		// margin a space (Lato's at 15px: 3.9px)
		sub := nsActivity.T("Reacted to:")
		if !v.h.Core().ActivityLayoutRevisions() {
			sub = nsActivity.T("You:")
		}
		return r.previewSub(gtx, 1, sub+" ")
	}
	if d.subReact {
		// ReactionContent: "Reacted {emoji} to:" (Detailed: the emoji
		// drawn where the locale puts it), "Reacted to:" (Dense), in
		// span.p-activity_ia4_page__item__activity_subtext (15px under the
		// page's threads_v2, weight initial, the row's colour) and the
		// message right after it, inline: one line box, one baseline, and
		// ActivityMessage's Truncate with truncate 1 (one line in Detailed
		// too, the ellipsis at the message's end)
		return row(gtx, layout.Baseline,
			layout.Rigid(func(gtx C) D { return v.reactPrefix(gtx, d, col) }),
			layout.Flexed(1, func(gtx C) D { return r.preview(gtx, 1) }))
	}
	if d.subtext == "" {
		return r.preview(gtx, lines)
	}
	// the subtext runs inline, inside the clamp (activity_rows.go)
	return r.previewSub(gtx, lines, d.subtext)
}

// reactPrefix is ReactionContent's Detailed subtext with the layout
// revisions: span.reaction_prefix (700, margin-right 4px) around "Reacted
// {emoji} to:"; span.reaction_emoji (relative, top 3px) holds the 16px img,
// vertical-align top in the 22px line, so 3px down: the line's middle.
//
// It reports the text's baseline, so the message after it shares the
// line: the emoji's top is 3px below the 22px line box's top, the
// labels sit in that line box's middle (half-leading).
func (v *Activity) reactPrefix(gtx C, d *actDesc, col color.NRGBA) D {
	before, after := around(nsActivity, "Reacted {emoji} to:", "emoji")
	lg := gtx
	lg.Constraints.Min = image.Point{}
	rec := func(w W) (D, op.CallOp) {
		m := op.Record(gtx.Ops)
		dd := w(lg)
		return dd, m.Stop()
	}
	var bd D
	var bc op.CallOp
	if before != "" {
		bd, bc = rec(func(gtx C) D { return v.label(gtx, 15, wBold, col, before) })
	}
	ed, ec := rec(func(gtx C) D { return v.reactionEmoji(gtx, d, 15, wBold, col) })
	ad, ac := rec(func(gtx C) D { return v.label(gtx, 15, wBold, col, after) })
	lh := max(bd.Size.Y, ad.Size.Y)
	asc := ad.Size.Y - ad.Baseline   // the labels' baseline from their top
	lineTop := (lh - gtx.Dp(22)) / 2 // the 22px line box around the labels
	eTop := lineTop + gtx.Dp(3)
	top := min(0, eTop) // shift everything down if the emoji pokes above
	put := func(c op.CallOp, x, y int) {
		st := op.Offset(image.Pt(x, y-top)).Push(gtx.Ops)
		c.Add(gtx.Ops)
		st.Pop()
	}
	x := 0
	if before != "" {
		put(bc, x, 0)
		x += bd.Size.X
	}
	put(ec, x, eTop)
	x += ed.Size.X
	put(ac, x, 0)
	x += ad.Size.X + gtx.Dp(4) // reaction_prefix margin-right 4px
	h := max(lh, eTop+ed.Size.Y) - top
	return D{Size: image.Pt(x, h), Baseline: h - (asc - top)}
}

// shimmerLine is Slack's loading placeholder (applyShimmer) for a body
// whose message hasn't loaded: one rounded bar.
func (v *Activity) shimmerLine(gtx C, width unit.Dp) D {
	v.shimmers++
	w := min(gtx.Constraints.Max.X, gtx.Dp(width))
	h := gtx.Dp(22)
	bar := image.Rect(0, gtx.Dp(5), w, h-gtx.Dp(5))
	rrect(gtx, bar, gtx.Dp(4), v.p.Skel)
	return D{Size: image.Pt(w, h)}
}

// actStatus is the right column: the unread count pill, or the gray
// "done" check for read items.
func (v *Activity) actStatus(gtx C, count int, unread bool) D {
	if unread {
		return v.countBadge(gtx, max(1, count))
	}
	s := gtx.Dp(20)
	c := rgb(0xd7d7da)
	if v.th.Dark {
		c = rgb(0x212428) // plt-gray-10
	}
	theme.Circle(gtx, image.Pt(s/2, s/2), s, c)
	g := gtx
	g.Constraints = layout.Exact(image.Pt(s, s))
	layout.Center.Layout(g, func(gtx C) D { return v.icon(gtx, "check", 12, v.p.Text) })
	return D{Size: image.Pt(s, s)}
}

// actAvatarOf draws the row's avatar, or a channel tile for invitations.
func (v *Activity) actAvatarOf(gtx C, d *actDesc, size unit.Dp) D {
	if !d.tile {
		return v.avatar(gtx, d.avatar, size)
	}
	s := gtx.Dp(size)
	sz := image.Pt(s, s)
	v.th.Placeholder(gtx, sz, avatarRadius(gtx, size))
	g := gtx
	g.Constraints = layout.Exact(sz)
	layout.Center.Layout(g, func(gtx C) D { return v.icon(gtx, "hash", size*0.6, v.p.Sec) })
	return D{Size: sz}
}

// hoverBar is the row's floating action bar (ActivityRowContentActions):
// at the top-right, straddling the row's top border; 32x32 buttons with
// 18px icons, 4px padding, as many as the item has (hoverButtons).
func (v *Activity) hoverBar(gtx C, r *actRow, unread bool, rowW, y, right int) {
	btns := v.hoverButtons(r.it, unread)
	if len(btns) == 0 {
		return
	}
	bw, bh := gtx.Dp(8)+len(btns)*gtx.Dp(32), gtx.Dp(40)
	if len(btns) > 0 && btns[0] == actBtnComplete {
		bw += gtx.Dp(12) // markCompleteIconButton: margin-right 12px
	}
	x := max(0, rowW-bw-right)
	defer op.Offset(image.Pt(x, y)).Push(gtx.Ops).Pop()
	g := gtx
	g.Constraints = layout.Exact(image.Pt(bw, bh))
	r.bar.Layout(g, func(gtx C) D {
		rect := image.Rect(0, 0, bw, bh)
		rad := gtx.Dp(12)
		theme.Shadow(gtx, rect, rad, gtx.Dp(3), argb(0x14000000))
		rrect(gtx, rect, rad, v.p.Surface)
		border(gtx, rect, rad, max(1, gtx.Dp(1)), v.p.Border)
		func() {
			defer op.Offset(image.Pt(gtx.Dp(4), gtx.Dp(4))).Push(gtx.Ops).Pop()
			g := gtx
			g.Constraints.Min = image.Point{}
			ch := make([]layout.FlexChild, 0, len(btns))
			for _, b := range btns {
				b := b
				icon, _ := actBtnIcon(b)
				ch = append(ch, layout.Rigid(func(gtx C) D {
					switch b {
					case actBtnComplete:
						// markCompleteIconButton: base-inv-hgl-2 under
						// content-inv-pry, then 12px and the bar's 2px rule
						bg, fg := rgb(0x007a5a), rgb(0xffffff)
						if v.th.Dark {
							bg, fg = rgb(0x177e56), rgb(0xf8f8f8)
						}
						s := gtx.Dp(32)
						rrect(gtx, image.Rect(0, 0, s, s), gtx.Dp(8), bg)
						d := v.iconButton(gtx, &r.btns[b], icons.Slack(icon), 32, 18, fg)
						rrect(gtx, image.Rect(s+gtx.Dp(5), (s-gtx.Dp(22))/2, s+gtx.Dp(7), (s+gtx.Dp(22))/2), 0, v.p.Border)
						return D{Size: image.Pt(d.Size.X+gtx.Dp(12), d.Size.Y)}
					case actBtnReschedule:
						if _, loading, _ := v.reminderSaved(r.it); loading {
							return v.actActionBtn(gtx, r, b, icon, true) // isDisabled
						}
					}
					return v.actActionBtn(gtx, r, b, icon, false)
				}))
			}
			row(g, layout.Middle, ch...)
		}()
		return D{Size: rect.Max}
	})
}

// actActionBtn is one of the bar's MessageActionButtons
// (.c-message_actions__button: 32px, radius 8, 18px icon): the icon in
// foreground_max_solid, on hover in primary_foreground over
// foreground_min at 4%, as a channel's toolbar buttons; disabled
// foreground_mid at 30% and no hover. Its tooltip is its label, above it.
// It has no pressed or open look (Slack's has none: :active only lifts
// its z-index).
func (v *Activity) actActionBtn(gtx C, r *actRow, b actBtn, icon string, disabled bool) D {
	c := &r.btns[b]
	fg, hfg, hbg := rgb(0x616061), rgb(0x1d1c1d), argb(0x0a1d1c1d)
	if v.th.Dark {
		fg, hfg, hbg = rgb(0xababad), rgb(0xd1d2d3), argb(0x0ae8e8e8)
	}
	if disabled {
		fg = argb(0x4d1d1c1d)
		if v.th.Dark {
			fg = argb(0x4de8e8e8)
		}
	}
	d := c.Layout(gtx, func(gtx C) D {
		s := gtx.Dp(32)
		col := fg
		if !disabled {
			pointerCursor(gtx)
			if c.Hovered() {
				rrect(gtx, image.Rect(0, 0, s, s), gtx.Dp(8), hbg)
				col = hfg
			}
		}
		g := gtx
		g.Constraints = layout.Exact(image.Pt(s, s))
		layout.Center.Layout(g, func(gtx C) D { return v.icon(gtx, icons.Slack(icon), 18, col) })
		return D{Size: image.Pt(s, s)}
	})
	_, label := actBtnIcon(b)
	popups.Tooltip(gtx, v.th, &r.btnTips[b], c.Hovered() && r.menu == nil, d.Size, popups.Above, label, "")
	return d
}

// btnRect is c's 32px button in window coordinates, from its last press
// (the pointer, less where on the button it was).
func (v *Activity) btnRect(gtx C, c *widget.Clickable) image.Rectangle {
	at := v.pointerAt()
	if h := c.History(); len(h) > 0 {
		at = at.Sub(h[len(h)-1].Position)
	}
	s := gtx.Dp(32)
	return image.Rectangle{Min: at, Max: at.Add(image.Pt(s, s))}
}

// frameNo is the window's frame being laid out (the host's FrameSeq),
// for a deferred row click (clickLater): its next frame decides it,
// however long that frame took to come, and a frame that doesn't lay the
// row out drops it. A host without a frame count: the frames this view
// laid out (by gtx.Now; the peek's second layout of a frame is the same
// frame).
func (v *Activity) frameNo(gtx C) uint64 {
	if fc, ok := v.h.(frameCounter); ok {
		return fc.FrameSeq()
	}
	if !gtx.Now.Equal(v.frameAt) {
		v.frameAt, v.frameN = gtx.Now, v.frameN+1
	}
	return v.frameN
}

// gaveUp reports whether core stopped fetching the row's message after
// its fetches failed (core.MessageGaveUp).
func (v *Activity) gaveUp(it *core.ActivityItem) bool {
	k, _, ok := actMsgRef(it)
	c := v.h.Core()
	return ok && c != nil && c.MessageGaveUp(k.ch, k.ts)
}

// actRowGone is Slack's item components returning null for a message
// that is no more: a mention's (ActivityAtMention and its kin: !a || W)
// and a reaction's (ActivityReaction: !v || N) when the message is
// isNonExistent (messages.list had none, or a fetch gave up online:
// gone), a tombstone, or moderated or thread_hidden (r34X V). A thread's
// row stays for its latest reply (it draws no body then); its own
// message, the first unread reply, takes the entry out when deleted.
func actRowGone(it *core.ActivityItem, gone bool) bool {
	if it.Type != "message_reaction" && !actMentionType(it.Type) {
		return false
	}
	if gone {
		return true
	}
	m := it.Msg
	return m != nil && (m.Tombstone || m.Subtype == "tombstone" || m.Subtype == "moderated" || m.Subtype == "thread_hidden")
}

// pointerAt is where the pointer is, for menus opened from a press.
func (v *Activity) pointerAt() image.Point {
	if pp, ok := v.h.(interface{ PointerPos() image.Point }); ok {
		return pp.PointerPos()
	}
	if theme.WindowPointer != nil { // the ui root's, for a host without one
		if p, ok := theme.WindowPointer(); ok {
			return p
		}
	}
	return image.Point{}
}

// ---- preview pane ----

func (v *Activity) pane(gtx C) D {
	defer clipMax(gtx).Pop()
	fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, v.p.Bg)
	// a canvas's or list's file channel: the file (activity_canvas.go).
	// While its jump resolves the pane keeps what it drew, as Slack's
	// Primary keeps its view until openDoc navigates it
	fid, wait := v.paneFileOf()
	if wait {
		if v.paneLast != nil {
			return v.paneLast(gtx)
		}
		return v.activityEmpty(gtx)
	}
	var w layout.Widget
	if fo, ok := v.h.(FileOpener); ok && fid != "" {
		w = fo.FilePane(fid)
	} else if ps, ok := v.h.(Panes); ok && v.sel.Channel != "" {
		if v.selDesc.thread != "" {
			w = ps.ThreadPane(v.sel.Channel, v.selDesc.thread)
		} else {
			w = ps.ChannelPane(v.sel.Channel)
		}
	}
	v.paneLast = w
	if w != nil {
		return w(gtx)
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(v.previewHead),
		layout.Flexed(1, v.previewBody),
	)
}

// previewHead: h 49, padding 0 12px 0 18px, gap 4px, no bottom border;
// channel name button (15px 900, padding 2px 4px, radius 4), topic 13px
// #454447, open button, close.
func (v *Activity) previewHead(gtx C) D {
	d := &v.selDesc
	w, h := gtx.Constraints.Max.X, gtx.Dp(49)
	btn := nsMessage.T("Open in channel")
	switch {
	case d.invite:
		btn = i18n.T("user_groups", "Open channel") // Slack's only "Open channel"
	case d.thread != "":
		btn = nsMessage.T("View thread")
	}
	g := gtx
	g.Constraints = layout.Exact(image.Pt(w, h))
	layout.Inset{Left: 18, Right: 12}.Layout(g, func(gtx C) D {
		return row(gtx, layout.Middle,
			layout.Rigid(func(gtx C) D {
				if d.title == "" {
					return D{}
				}
				return v.nameBtn.Layout(gtx, func(gtx C) D {
					pointerCursor(gtx)
					m := op.Record(gtx.Ops)
					dd := layout.Inset{Top: 2, Bottom: 2, Left: 4, Right: 4}.Layout(gtx, func(gtx C) D {
						return v.label(gtx, 15, wBlack, v.p.Text, d.title)
					})
					call := m.Stop()
					if v.nameBtn.Hovered() {
						rrect(gtx, image.Rectangle{Max: dd.Size}, gtx.Dp(4), v.p.Hover)
					}
					call.Add(gtx.Ops)
					return dd
				})
			}),
			hgap(4),
			layout.Flexed(1, func(gtx C) D { return v.label(gtx, 13, wReg, v.p.Sec, d.topic) }),
			hgap(4),
			layout.Rigid(func(gtx C) D {
				if v.sel.Channel == "" {
					return D{}
				}
				return v.button(gtx, &v.open, btnOutline, true, btn)
			}),
			hgap(4),
			layout.Rigid(func(gtx C) D { return v.iconButton(gtx, &v.closeBtn, "close", 28, 16, v.p.Sec) }),
		)
	})
	return D{Size: image.Pt(w, h)}
}

func (v *Activity) previewBody(gtx C) D {
	d, it := &v.selDesc, v.liveCopy(&v.sel, &v.selLive) // its message as it is now (activity_msgs.go)
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	return v.scrollList(gtx, &v.prevList, 5, func(gtx C, i int) D {
		switch i {
		case 0:
			if !d.pill {
				return D{Size: image.Pt(0, gtx.Dp(8))}
			}
			return layout.Inset{Top: 8, Bottom: 4, Left: 20, Right: 20}.Layout(gtx, func(gtx C) D { return v.actFooter(gtx, d, false) })
		case 1:
			if it.Root == nil {
				return D{}
			}
			return v.actMsg(gtx, it.Root, color.NRGBA{}, 20)
		case 2:
			if it.Root == nil || it.Root.ReplyCount == 0 {
				return D{}
			}
			return layout.Inset{Top: 4, Bottom: 4, Left: 20, Right: 20}.Layout(gtx, func(gtx C) D {
				return row(gtx, layout.Middle,
					layout.Rigid(func(gtx C) D { return v.label(gtx, 13, wReg, v.p.Muted, actReplies(it.Root.ReplyCount, "")) }),
					hgap(12),
					layout.Flexed(1, func(gtx C) D { return hline(gtx, v.p.Border) }),
				)
			})
		case 3:
			if it.Msg == nil || d.invite {
				if d.body == "" {
					return D{}
				}
				return layout.Inset{Top: 8, Bottom: 8, Left: 20, Right: 20}.Layout(gtx, func(gtx C) D {
					return v.para(gtx, 15, 22, wReg, v.p.Text, 0, d.body)
				})
			}
			var hl color.NRGBA
			if it.Root != nil {
				hl = v.p.Yellow // the linked reply, like Slack's jump highlight
			}
			return v.actMsg(gtx, it.Msg, hl, 20)
		}
		return D{Size: image.Pt(0, gtx.Dp(16))}
	})
}

// ---- popovers ----

// menus draws the open popover above everything, with a transparent scrim
// that closes it on an outside click.
func (v *Activity) menus(gtx C) {
	if v.menu == actMenuNone {
		return
	}
	size := gtx.Constraints.Max
	g := gtx
	g.Constraints = layout.Exact(size)
	v.scrim.Layout(g, func(gtx C) D { return D{Size: size} })
	switch v.menu {
	case actMenuFilter:
		y := gtx.Dp(actHeadH+actBarTop+actBarH) + gtx.Dp(4)
		v.popover(gtx, image.Pt(v.filterX, y), 300, 4, v.filterMenu)
	case actMenuPlus:
		v.popover(gtx, image.Pt(v.plusX, gtx.Dp(actHeadH)-gtx.Dp(1)), 280, 8, v.plusMenu)
	case actMenuSelect:
		y := gtx.Dp(actHeadH+actBarTop+actBarH) + gtx.Dp(4)
		v.popover(gtx, image.Pt(gtx.Dp(16), y), 220, 8, v.selectMenu)
	case actMenuSettings:
		// right-aligned under the 28px kebab (header row: 14px down, 16px in)
		w := gtx.Dp(300)
		v.popover(gtx, image.Pt(v.pageWidth(gtx)-gtx.Dp(16)-w, gtx.Dp(14+28+4)), 300, 8, v.settingsMenu)
	}
}

// popover: bg #fff, padding 8px 0, shadow 0 0 0 1px #1d1c1d21 + 0 4px
// 12px rgba(0,0,0,.12).
func (v *Activity) popover(gtx C, at image.Point, w, rad unit.Dp, content W) {
	size := gtx.Constraints.Max
	pw := gtx.Dp(w)
	if at.X+pw > size.X {
		at.X = max(0, size.X-pw-gtx.Dp(8))
	}
	defer op.Offset(at).Push(gtx.Ops).Pop()
	g := gtx
	g.Constraints = layout.Constraints{Min: image.Pt(pw, 0), Max: image.Pt(pw, max(0, size.Y-at.Y))}
	m := op.Record(gtx.Ops)
	d := v.menuBg.Layout(g, func(gtx C) D {
		return layout.Inset{Top: 8, Bottom: 8}.Layout(gtx, content)
	})
	call := m.Stop()
	r := image.Rectangle{Max: d.Size}
	radius := gtx.Dp(rad)
	theme.Shadow(gtx, r, radius, gtx.Dp(12), argb(0x1f000000))
	rrect(gtx, r, radius, v.p.Surface)
	call.Add(gtx.Ops)
	border(gtx, r, radius, max(1, gtx.Dp(1)), flatten(actRaw(v.th.Dark).Ring, v.p.Surface))
}

// actStack lays out n children top to bottom (a tiny non-scrolling list).
func actStack(gtx C, n int, el layout.ListElement) D {
	y := 0
	w := gtx.Constraints.Max.X
	for i := 0; i < n; i++ {
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints.Min.Y = 0
		d := el(g, i)
		call := m.Stop()
		st := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		st.Pop()
		y += d.Size.Y
	}
	return D{Size: image.Pt(w, y)}
}

// selectMenu is the "Select options" menu.
func (v *Activity) selectMenu(gtx C) D {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	labels := [4]string{nsActivity.T("Select all"), nsActivity.T("Select reads"), nsActivity.T("Select unreads"), nsActivity.T("Custom select")} // BulkActionsSelect
	return actStack(gtx, len(labels), func(gtx C, i int) D {
		return v.menuItem(gtx, &v.selC[i], "", labels[i], false, false)
	})
}

// actSettings are ActivitySettingsMenu's "What to show in Activity"
// rows: DMs and group DMs (the user pref activity_dms_opt_out, inverted),
// Channels set to “All new posts” and Reminders from to-dos (the global
// notification prefs global_channels_in_activity and
// global_reminders_in_activity, default on), then "See all notification
// settings".
func (v *Activity) settingState() (dms, chans, rem bool) {
	c := v.h.Core()
	return !c.PrefBool("activity_dms_opt_out", false), c.GlobalNotifyBool("global_channels_in_activity", false),
		c.GlobalNotifyBool("global_reminders_in_activity", true)
}

func (v *Activity) settingsClicks(gtx C) {
	v.settingsSectionClicks(gtx) // Sort and Density (activity_views.go)
	dms, chans, rem := v.settingState()
	c := v.h.Core()
	set := func(f func(ctx context.Context) error) {
		v.menu = actMenuNone
		v.write("Couldn’t save the setting: ", func(ctx context.Context, _ *core.App) error { return f(ctx) }, func() {})
	}
	switch {
	case v.setC[0].Clicked(gtx):
		set(func(ctx context.Context) error { return c.SetPref(ctx, "activity_dms_opt_out", dms) })
	case v.setC[1].Clicked(gtx):
		set(func(ctx context.Context) error {
			return c.SetGlobalNotifyPref(ctx, "global_channels_in_activity", !chans)
		})
	case v.setC[2].Clicked(gtx):
		set(func(ctx context.Context) error {
			return c.SetGlobalNotifyPref(ctx, "global_reminders_in_activity", !rem)
		})
	case v.setC[3].Clicked(gtx):
		v.menu = actMenuNone
		if o, ok := v.h.(interface{ OpenPreferences(section string) }); ok {
			o.OpenPreferences("notifications")
		}
	}
}

func (v *Activity) settingsMenu(gtx C) D {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	dms, chans, rem := v.settingState()
	check := func(i int, label string, on bool) layout.FlexChild {
		return layout.Rigid(func(gtx C) D {
			f := actFilter{label: label, nocheck: false}
			return v.settingRow(gtx, &v.setC[i], &f, on)
		})
	}
	// vzfm: [Sort by …] [Density …] (activity_in_home_prototype), then
	// What to show in Activity
	rows := v.settingsSections()
	rows = append(rows,
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Top: 4, Bottom: 4, Left: 16, Right: 16}.Layout(gtx, func(gtx C) D {
				return v.label(gtx, 13, wBold, v.p.Muted, i18n.T("prefs", "What to show in Activity")) // ActivitySettingsMenu (vzfm)
			})
		}),
		check(0, i18n.T("prefs", "DMs and group DMs"), dms),
		check(1, i18n.T("prefs", "Channels set to “All new posts”"), chans),
		check(2, i18n.T("prefs", "Reminders from to-dos"), rem),
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Top: 8, Bottom: 8}.Layout(gtx, func(gtx C) D { return hline(gtx, v.p.Border) })
		}),
		layout.Rigid(func(gtx C) D {
			return v.menuItem(gtx, &v.setC[3], "", nsMentions.T("See all notification settings"), false, false)
		}),
	)
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
}

// settingRow is a menuitemcheckbox: a 28px row with the checkbox and the
// 15px label (no icon).
func (v *Activity) settingRow(gtx C, c *widget.Clickable, f *actFilter, on bool) D {
	return c.Layout(gtx, func(gtx C) D {
		pointerCursor(gtx)
		w, h := gtx.Constraints.Max.X, gtx.Dp(28)
		if c.Hovered() {
			fill(gtx, image.Rect(0, 0, w, h), v.actHover(v.p.Surface))
		}
		g := gtx
		g.Constraints = layout.Exact(image.Pt(w, h))
		layout.Inset{Left: 16, Right: 16}.Layout(g, func(gtx C) D {
			return row(gtx, layout.Middle,
				layout.Rigid(func(gtx C) D { return v.actCheck(gtx, 13, on) }),
				hgap(12),
				layout.Flexed(1, func(gtx C) D { return v.label(gtx, 15, wReg, v.p.Text, f.label) }),
			)
		})
		return D{Size: image.Pt(w, h)}
	})
}

// ---- shared with Threads ----

// actRaw is the unflattened palette: palOf pre-flattens translucent
// tokens over Bg only, so overlays on other fills (read rows, cards,
// popovers) flatten the raw token over their own base.
func actRaw(dark bool) *pal {
	if dark {
		return &darkPal
	}
	return &lightPal
}

// actHover is the hover overlay (#454447@.06) flattened over base.
func (b *base) actHover(base color.NRGBA) color.NRGBA {
	return flatten(actRaw(b.th.Dark).Hover, base)
}

// actMsg draws a message the way Slack's message list does: 36px avatar,
// 15px 900 name, 12px muted time, rich body, reactions. bg (if any) fills
// the full row width; padX is the horizontal padding.
func (b *base) actMsg(gtx C, m *core.Message, bg color.NRGBA, padX unit.Dp) D {
	name, av := b.authorOf(m)
	return background(gtx, 0, bg, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Inset{Top: 8, Bottom: 8, Left: padX, Right: padX}.Layout(gtx, func(gtx C) D {
			return row(gtx, layout.Start,
				layout.Rigid(func(gtx C) D { return b.msgAvatar(gtx, m, av, 36) }),
				hgap(8),
				layout.Flexed(1, func(gtx C) D {
					return col(gtx,
						layout.Rigid(func(gtx C) D {
							return row(gtx, layout.Baseline,
								layout.Rigid(func(gtx C) D { return b.label(gtx, 15, wBlack, b.p.Text, name) }),
								hgap(8),
								layout.Rigid(func(gtx C) D { return b.label(gtx, 12, wReg, b.p.Muted, actStamp(tsTime(m.TS))) }),
							)
						}),
						layout.Rigid(func(gtx C) D { return b.actPaneBody(gtx, m) }),
						layout.Rigid(func(gtx C) D {
							if len(m.Reactions) == 0 {
								return D{}
							}
							return layout.Inset{Top: 4}.Layout(gtx, func(gtx C) D { return b.actReactions(gtx, m) })
						}),
					)
				}),
			)
		})
	})
}

// actPaneBody draws a message body in the preview pane. It must not share
// the list row's richview.View (msgBody keys by channel/ts): a View
// records into its own op.Ops, so laying the same View out twice in one
// frame at two widths resets the ops the first CallOp points to, and the
// rest of the frame (footer, later rows, the pane) never paints.
func (b *base) actPaneBody(gtx C, m *core.Message) D {
	m, emo := b.lateEmoji(m)
	if len(m.Doc.Blocks) == 0 {
		return b.body(gtx, m.Doc, m.Text, 0)
	}
	// the message's identity (its Block Kit cards act on it: an event's
	// RSVP and Copy, MessageTruncatedBlocks' channelId and messageTs) and
	// sender: its previews' expandables (the Pins tab's BasePinnedMessage
	// draws MessageFiles with the msg)
	o := richview.Options{Edited: m.DisplaysEdited(), Muted: m.System, Channel: m.Channel, TS: m.TS, Sender: m.User, ViewContext: b.viewCtx}
	return b.richDoc(gtx, "pane:"+m.Channel+"/"+m.TS, b.msgVerOf(m)+emo, m.Doc, o, 0)
}

// actPill is one reaction group's native pill (Reaction unpatched): a
// 24px pill, the group's 16px emoji (ten, then "…"), the 11px bold count;
// blue tint and border when the viewer reacted, the hover ring when hov.
func (b *base) actPill(gtx C, m *core.Message, g messages.ReactionGroup, self, hov bool) D {
	a := &actReact{b: b, m: m, g: g}
	h := gtx.Dp(24)
	padL, padR := gtx.Dp(6), gtx.Dp(8)
	rec := op.Record(gtx.Ops)
	cg := gtx
	cg.Constraints = layout.Constraints{Max: image.Pt(max(gtx.Constraints.Max.X-padL-padR, 0), h)}
	cd := a.content(cg, slackc.Styled{})
	call := rec.Stop()
	size := image.Pt(padL+cd.Size.X+padR, h)
	b.actPillBoxStyled(gtx, self, hov, size, slackc.Styled{})
	st := op.Offset(image.Pt(padL, 0)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	st.Pop()
	return D{Size: size}
}

// actPillColors are a pill's fill and text: blue when the viewer reacted.
func (b *base) actPillColors(self bool) (bg, fg color.NRGBA) {
	if self {
		return argb(0x1a1d9bd1), b.p.Link
	}
	return b.p.Chip, b.p.Muted
}

// actPillBoxStyled draws a pill's rounded fill (and the reacted border)
// at size, for the pill styled st: a rule's background replaces the fill
// and its box-shadow the border (OwlMode rings every pill in its colour),
// painted once by st's WrapRounded; filled here again, a translucent one
// showed twice as strong. Hovered (.c-reaction:hover) a pill the viewer
// didn't react with is the add button's hover: no fill, a 1px ring
// (box-shadow 0 0 0 1px otl-pry); a reacted one keeps its look
// (.c-reaction--reacted:hover).
func (b *base) actPillBoxStyled(gtx C, self, hov bool, size image.Point, st slackc.Styled) {
	rect := image.Rectangle{Max: size}
	bg, _ := b.actPillColors(self)
	if hov && !self {
		if !st.Has("box-shadow") {
			hb := rgb(0x7c7a7f)
			if b.th.Dark {
				hb = argb(0x4de8e8e8)
			}
			border(gtx, rect, size.Y/2, max(1, gtx.Dp(1)), hb)
		}
		return
	}
	if !st.Has("background-color") {
		rrect(gtx, rect, size.Y/2, bg)
	}
	if self && !st.Has("box-shadow") {
		border(gtx, rect, size.Y/2, max(1, gtx.Dp(1)), rgb(0x1d9bd1))
	}
}

// actSpinner is Slack's loading ring (a 3/4 arc turning once a second) in
// a d-pixel box; it keeps frames coming while drawn.
func actSpinner(gtx C, d int, c color.NRGBA) D { return actSpinnerVia(gtx, d, c, nil) }

// actSpinnerVia is actSpinner with its next frame asked through wake
// (no op.InvalidateCmd mid-layout) when set.
func actSpinnerVia(gtx C, d int, c color.NRGBA, wake func(now, at time.Time)) D {
	t := float64(gtx.Now.UnixMilli()%1000) / 1000
	r := float32(d)/2 - float32(gtx.Dp(2))/2
	ctr := f32.Pt(float32(d)/2, float32(d)/2)
	a0 := float32(t * 2 * math.Pi)
	var p clip.Path
	p.Begin(gtx.Ops)
	p.MoveTo(f32.Pt(ctr.X+r*float32(math.Cos(float64(a0))), ctr.Y+r*float32(math.Sin(float64(a0)))))
	p.ArcTo(ctr, ctr, 1.5*math.Pi)
	st := clip.Stroke{Path: p.End(), Width: float32(gtx.Dp(2))}.Op().Push(gtx.Ops)
	paint.ColorOp{Color: c}.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	st.Pop()
	if wake != nil {
		wake(gtx.Now, gtx.Now.Add(33*time.Millisecond))
		return D{Size: image.Pt(d, d)}
	}
	gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(33 * time.Millisecond)})
	return D{Size: image.Pt(d, d)}
}

// ensureLists loads the lists list items point at (ListContent and the
// pill read the list's record and column names), then redraws those rows.
func (v *Activity) ensureLists(page *core.ActivityPage) {
	c := v.h.Core()
	for i := range page.Items {
		id := page.Items[i].ListID
		if id == "" || v.listsReq[id] || c.CachedList(id) != nil {
			continue
		}
		if v.listsReq == nil {
			v.listsReq = map[string]bool{}
		}
		v.listsReq[id] = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if _, err := c.List(ctx, id); err != nil {
				return
			}
			v.notes.mu.Lock()
			v.notes.fns = append(v.notes.fns, func() {
				pg, _, _ := v.data.get()
				for j := range pg.Items {
					if pg.Items[j].ListID == id {
						v.rowFor(actKey(&pg.Items[j])).built = false
					}
				}
				v.dirty = true
			})
			v.notes.mu.Unlock()
			v.h.Invalidate()
		}()
	}
}

// loadDensity reads the saved views once (fetchActivityViews: the views,
// their densities and the global prefs, activity_views.go loadViews) and
// applies the layout unless the toggle was used meanwhile: with
// activity_global_settings the prefs' density (formatFilterViewState lays
// it over every view), else the view's own.
func (v *Activity) loadDensity() {
	if v.densityReq {
		return
	}
	v.densityReq = true
	v.loadViews()
}

// setDense is the layout toggle (ActivityFilterLayoutToggle in the
// header): the page switches at once and Slack's global prefs are
// written (core SetActivityDensity: activity.prefs.update {density}); a
// failed write puts the old layout back.
func (v *Activity) setDense(dense bool) {
	was := v.dense
	v.dense, v.densitySet, v.dirty = dense, true, true
	if !v.globalSettings() {
		v.setViewDense(dense, was)
		return
	}
	v.write("Couldn’t save the layout: ", func(ctx context.Context, c *core.App) error {
		_, err := c.SetActivityDensity(ctx, dense)
		return err
	}, func() { v.dense, v.dirty = was, true })
}

// globalSettings is activity_global_settings (5Ns/ XW): one layout for
// every view, its toggle in the page header. Off, each saved view has its
// own and the toggle sits in the filter bar.
func (v *Activity) globalSettings() bool {
	return v.h.Core().Experiment("activity_global_settings") == "on"
}

// setViewDense is updateActivityViewsByApi {density, isAutoSave} from the
// filter bar's toggle: the All view only changes the page; any other
// saved view (a custom one too) writes activity.views.update {view_id,
// sort, density}.
func (v *Activity) setViewDense(dense, was bool) {
	slot := v.slot()
	vw := v.slotView(slot)
	if slot < actSlotN {
		v.viewDense[slot] = dense
	} else {
		v.customs[slot-actSlotN].Density = map[bool]string{true: "dense", false: "compact"}[dense]
	}
	if slot == 0 || vw.ID == "" {
		return
	}
	v.write("Couldn’t save the layout: ", func(ctx context.Context, c *core.App) error {
		return c.UpdateActivityView(ctx, vw, dense)
	}, func() {
		if slot < actSlotN {
			v.viewDense[slot] = was
		} else if k := slot - actSlotN; k < len(v.customs) && v.customs[k].ID == vw.ID {
			v.customs[k].Density = map[bool]string{true: "dense", false: "compact"}[was]
		}
		if v.slot() == slot {
			v.dense, v.dirty = was, true
		}
	})
}

// actTime is the rows' 54px timestamp column (white-space: nowrap, no
// ellipsis): a time that fits sits at its start, or its end when end is
// set (Dense: text-align end); a longer one ("Nov 14, 2023") overflows to
// the right as Chrome draws it.
func (v *Activity) actTime(gtx C, when string, end bool) D {
	w := gtx.Dp(54)
	lg := gtx
	lg.Constraints = layout.Constraints{Max: image.Pt(1<<20, gtx.Dp(18))}
	m := op.Record(gtx.Ops)
	d := v.label(lg, 13, wReg, v.p.Muted, when)
	call := m.Stop()
	x := 0
	if end && d.Size.X < w {
		x = w - d.Size.X
	}
	func() {
		defer op.Offset(image.Pt(x, 0)).Push(gtx.Ops).Pop()
		call.Add(gtx.Ops)
	}()
	h := max(d.Size.Y, gtx.Dp(18))
	return D{Size: image.Pt(w, h), Baseline: d.Baseline + h - d.Size.Y}
}
