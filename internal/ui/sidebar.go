package ui

import (
	"image"
	"image/color"
	"strconv"
	"strings"

	"gioui.org/font"
	"gioui.org/gesture"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

type sbKind uint8

const (
	sbLink sbKind = iota
	sbHeading
	sbConv
	sbAction
	sbGap
	sbNote
	sbDivider
	sbNoResults // the text filter's TextFilterNoResultsRow (sidebar_filter.go)
)

type sbRow struct {
	kind    sbKind
	key     string // click key / route / conv id
	label   string
	icon    string
	emoji   string // section headings: the section emoji's image URL, drawn instead of icon
	section string
	gap     int               // dp, for sbGap
	itemKey string            // Slack's data-item-key ("" = untagged spacer)
	tr      i18n.NS           // label is Slack's string in this namespace ("" = data, drawn as is)
	btn     *widget.Clickable // resolved once per rebuild (no per-frame key strings)
	open    bool              // a heading drawn expanded whatever its state (the text filter's isCollapsed: false)
	// disabled is a page link in organize mode (PageRow's isDisabled: .64
	// opacity, no hover tile, no click)
	disabled bool
}

type sidebarState struct {
	pane  keptPane[sidebarKey] // what it drew last (keep_pane.go)
	width int                  // dp: the width drawn (widthFor, each layout)
	sbWidthState
	hidden    bool
	list      widget.List
	rows      []sbRow
	builtFor  int    // model version
	viewsFor  string // sbViewsKey the rows were built with
	collapsed map[string]bool
	// acctCollapsed is each section's collapsed state in the last model
	// (the account's channel_sections), to tell its changes from a
	// model that predates a toggle
	acctCollapsed map[string]bool
	rowCount      int
	hover         bool            // pointer over the sidebar (.p-channel_sidebar:hover)
	hoverR        image.Rectangle // where that is, window px (rootKeep)
	headTags      map[string]*int // section headings' right-click tags (create_channel.go)
	headHovers    map[string]*gesture.Hover
	headCtl       string // the heading whose ⋯ (and +) this frame drew, "" for none

	// Drafts & sent's badge list: hovering it shows Slack's tooltip
	// ("N Drafts" / "N Scheduled", to the right).
	outboxHover gesture.Hover
	outboxTip   popups.TipState
	codeTips    map[string]*codeRowTip // code channel rows' name tooltips (codechannel.go)
	sharedTips  map[string]*codeRowTip // shared channel rows' name tooltips (sidebar_connect.go)
	nameTips    map[string]*codeRowTip // other rows' truncated-name tooltips (sidebar_connect.go)
	teamAsked   map[string]bool        // external teams asked for (sidebar_connect.go)

	// ChannelSidebar (slick_shell.go)
	gen       int   // bumped by every rebuild
	propRows  []any // rows as Slack-shaped props, for gen propsGen
	propsGen  int
	shown     []int // rows a plugin left (nil: all), from shownFrom
	shownFrom []any
	shownGen  int

	// the text filter (sidebar_filter.go): its input, and what the rows
	// were built with (fq: the debounced text, "" for none)
	filter    sbTextFilter
	filterFor string
	fq        string
	fm2, fm3  bool

	// the draft pencils (sidebar_draft.go): each row's tooltip and menu
	// trigger, and the slot the row being laid out put its pencil in
	drafts    map[string]*sbDraftUI
	draftSlot image.Rectangle
	draftFg   color.NRGBA
	draftMenu bool
	// headInd is the room the heading being laid out gave its
	// SectionHuddleIndicator, its 4px gap included (px; 0 for none):
	// sbHeadingControls puts ⋯ and + left of it
	headInd int

	// the keyboard (sidebar_keys.go) and organize mode
	// (sidebar_organize.go)
	kb   sbKeys
	edit sbEdit
	// origin is the sidebar's top-left in window coordinates; listTop the
	// list's top in the sidebar
	origin  image.Point
	listTop int
	// restore puts the list back at restoreTop px (focusOnExitEditMode)
	restore    bool
	restoreTop int
	// builtEdit is the mode the rows were built for; improveMute
	// improve_mute_pref's group then (sbEditRows)
	builtEdit, improveMute bool

	// the Starred section's "New" badge (sidebar_starred.go): the section
	// whose heading carries it and the one it holds collapsed ("" for
	// none, as of the last sbStale), and whether its heading was clicked
	// (MGQu's local state)
	starBadgeID, starForcedID string
	starClicked               bool
	// the huddles the rows were built for (huddle_wire.go sbHuddleSync):
	// the controller's Gen when last checked and its HuddleChannels then
	hudGen uint64
	hudKey string

	// floating "↑/↓ More unreads" pills over the list (sidebar_more_unreads.go)
	moreUnreads sbMoreUnreads
	sb          sbScrollbar
	selFor      string
	draftChans  map[string]bool
}

// sbLinks are the page links in Slack's order (client-channel-list-view
// bG: Unreads, Threads, Huddles, Drafts & sent, Saved). Unreads is
// UnreadsSidebarIcon's mark-as-unread, shown only while
// enable_unread_view is true (shouldShowAllUnreadsLink).
var sbLinks = []sbRow{
	{kind: sbLink, key: "unreads", label: "Unreads", icon: "mark-unread", tr: "all_unreads"},
	{kind: sbLink, key: "threads", label: "Threads", icon: "threads", tr: "channel_sidebar"},
	{kind: sbLink, key: "huddles", label: "Huddles", icon: "huddle", tr: "huddles"},
	{kind: sbLink, key: "drafts", label: "Drafts & sent", icon: "paper-plane-alt", tr: "outbox"}, // Slack's OutboxPageIcon
	{kind: sbLink, key: "saved", label: "Saved", icon: "saved", tr: "saved_for_later"},
	{kind: sbLink, key: "directories", label: "Directories", icon: "directories", tr: "channel_sidebar"},
}

// sbViewPref is each link's Preferences > Home pref (off: hidden).
var sbViewPref = map[string]string{"unreads": "enable_unread_view", "threads": "enable_threads_view", "huddles": "enable_huddles_home_view",
	"drafts": "enable_sent_view", "saved": "enable_saved_view", "directories": "enable_unified_directory_view"}

// outboxCount is the drafts count Drafts & sent shows: Slack's
// OutboxLinkContent renders maxCount 99 and over as "99+".
func outboxCount(n int) string {
	if n > 99 {
		return "99+"
	}
	return strconv.Itoa(n)
}

// outboxTip is the badge list's tooltip: one line per badge, Slack's
// "{numDrafts, plural, =1 {# Draft} other {# Drafts}}" and
// "{numScheduled} Scheduled".
func outboxTip(drafts, sched int) string {
	var lines []string
	switch {
	case drafts == 1:
		lines = append(lines, "1 Draft")
	case drafts > 1:
		lines = append(lines, strconv.Itoa(drafts)+" Drafts")
	}
	if sched > 0 {
		lines = append(lines, strconv.Itoa(sched)+" Scheduled")
	}
	return strings.Join(lines, "\n")
}

// sbViewsKey is the links turned off, for rebuilding when they change.
func sbViewsKey() string { return strings.Join(uipref.Get().HiddenViews, ",") }

func sectionIcon(typ string) string {
	switch typ {
	case "stars":
		return "star"
	case "channels":
		return "channels-section"
	case "direct_messages":
		return "dms"
	case "recent_apps", "apps":
		return "apps"
	case "coding_channels": // Slack's Code channels heading carries the code glyph
		return "code"
	case "priority": // VIP unreads: getIconPrefix's vip glyph
		return "vip"
	case "slack_connect": // External connections (iNkd getSectionIconName)
		return "buildings"
	case "temporary_channels":
		return "hourglass"
	}
	return "list-view"
}

// sbEmoji is the emoji image a heading row draws instead of icon: only
// while icon is the section's own (collapsed and hover carets win).
func sbEmoji(r *sbRow, icon string) string {
	if r.kind != sbHeading || icon != r.icon {
		return ""
	}
	return r.emoji
}

// rebuild flattens the model into sidebar rows (only when the model changes).
func (s *sidebarState) rebuild(m *model) {
	if s.collapsed == nil {
		s.collapsed = map[string]bool{}
	}
	if s.acctCollapsed == nil {
		s.acctCollapsed = map[string]bool{}
	}
	rows := s.rows[:0]
	s.viewsFor = sbViewsKey()
	if s.fq != "" {
		rows = s.rebuildFiltered(m, rows)
	} else {
		rows = s.rebuildRows(m, rows)
	}
	for i := range rows {
		r := &rows[i]
		switch r.kind {
		case sbHeading:
			r.itemKey = "sectionHeading-" + r.key
		case sbLink, sbConv:
			r.itemKey = r.key
		case sbAction:
			r.itemKey = "sectionFooter-" + r.section + "-" + r.key
		case sbNoResults, sbNote:
			r.itemKey = r.key
		}
	}
	s.rows = rows
	s.gen++
	s.builtFor = m.version
	s.builtEdit = s.edit.on
	s.rowCount = len(rows)
}

// rebuildRows is the sidebar without a text filter: the page links, their
// divider, then every section with its footer. In organize mode the links
// are disabled, a section collapsed for the mode shows nothing, an open
// one its sbEditRows, and there are no footers or notes.
func (s *sidebarState) rebuildRows(m *model, rows []sbRow) []sbRow {
	edit := s.edit.on
	for _, l := range sbLinks { // Home > "Always show in the sidebar"
		if !strings.Contains(","+s.viewsFor+",", ","+sbViewPref[l.key]+",") {
			l.disabled = edit
			rows = append(rows, l)
		}
	}
	rows = append(rows, sbRow{kind: sbDivider, gap: 24})
	secs := sbEffectiveSections(m, s.selFor, s.draftChans)
	for i := range secs {
		sec := secs[i]
		if i > 0 {
			rows = append(rows, sbRow{kind: sbGap, gap: 10})
		}
		hr := sbRow{kind: sbHeading, key: sec.ID, label: sec.Name, icon: sectionIcon(sec.Type), emoji: sec.EmojiURL, section: sec.ID}
		if sec.DefaultName {
			hr.tr = "channel_sidebar"
		}
		rows = append(rows, hr)
		// the account's state (channel_sections "c") wins whenever it
		// changes: first sight, another client's pref_change, our own
		// write coming back. A model older than a toggle keeps the toggle.
		col, seen := s.collapsed[sec.ID]
		if acct, had := s.acctCollapsed[sec.ID]; !seen || !had || acct != sec.Collapsed {
			col = sec.Collapsed
			s.collapsed[sec.ID] = col
		}
		s.acctCollapsed[sec.ID] = sec.Collapsed
		if edit {
			if s.edit.collapsed[sec.ID] {
				continue
			}
			for _, id := range sbEditRows(m, &secs[i], s.improveMute) {
				rows = append(rows, sbRow{kind: sbConv, key: id, section: sec.ID})
			}
			continue
		}
		if s.starForcedID != "" && sec.ID == s.starForcedID { // the "New" badge holds Starred collapsed (sidebar_starred.go)
			col = true
		}
		ids := sec.Rows
		if col { // collapsed: Slack's unread rows (core's CollapsedChannels)
			ids = sec.CollapsedRows
		}
		for _, id := range ids {
			if m.conv(id) == nil {
				continue
			}
			rows = append(rows, sbRow{kind: sbConv, key: id, section: sec.ID})
		}
		if col {
			continue
		}
		switch sec.Type {
		case "stars":
			// EmptyStarredSectionRow: an open Starred section with no rows
			// while core's showEmptyStarredSectionBanner holds (not in
			// organize mode or under the text filter: neither gets here)
			if len(sec.Rows) == 0 && sec.StarredBanner {
				rows = append(rows, sbRow{kind: sbNote, key: sbStarredBannerKey, label: "Drag and drop important stuff here", tr: "channel_sidebar", section: sec.ID})
			}
		case "channels":
			rows = append(rows, sbRow{kind: sbAction, key: "add-channels", label: "Add channels", icon: "channel-plus", tr: "channel_sidebar"})
		case "direct_messages":
			rows = append(rows, sbRow{kind: sbAction, key: "browse-people", label: "Browse all people", icon: "contact", tr: "channel_sidebar"})
		case "recent_apps", "apps":
			rows = append(rows, sbRow{kind: sbAction, key: "add-apps", label: "Add apps", icon: "plus-small", tr: "channel_sidebar"})
		}
	}
	return append(rows, sbRow{kind: sbGap, gap: 16})
}

// sbStale reports whether the rows need rebuilding, and records the text
// filter they are to be built with.
func (a *App) sbStale(m *model) bool {
	s := &a.sidebar
	q, m2, m3 := a.sbFilterKey()
	key := q
	if q != "" {
		key += "\x00" + strconv.FormatBool(m2) + strconv.FormatBool(m3)
	}
	im := a.exp("improve_mute_pref") == "on"
	badge, forced := a.sbStarredBadge(m)
	stale := s.rows == nil || s.builtFor != m.version || s.viewsFor != sbViewsKey() || s.filterFor != key || s.builtEdit != s.edit.on ||
		s.edit.on && s.improveMute != im || s.starBadgeID != badge || s.starForcedID != forced
	s.fq, s.fm2, s.fm3, s.filterFor = q, m2, m3, key
	s.improveMute = im
	s.starBadgeID, s.starForcedID = badge, forced
	s.selFor = a.router.Current().Channel()
	if a.data != nil {
		s.draftChans = a.data.draftChans
	} else {
		s.draftChans = nil
	}
	return stale
}

func (a *App) model() *model {
	if a.data == nil {
		return &emptyModel
	}
	return &a.data.m
}

var emptyModel = model{TeamName: AppName, Convs: map[string]*convInfo{}}

// layoutSidebar draws the sidebar through Slack's ChannelSidebar.
func (a *App) layoutSidebar(gtx layout.Context) layout.Dimensions {
	return slackc.Component(gtx, "ChannelSidebar", a, (*App).sidebarProps, (*App).layoutSidebarNative)
}

// layoutSidebarNative draws the sidebar header, jump box and scrolling
// list. Under a patch it draws only the rows p's rows still list.
func (a *App) layoutSidebarNative(gtx layout.Context, p slackc.Props) layout.Dimensions {
	sz := gtx.Constraints.Max
	sbst := clsSidebar.Enter(gtx, hoverState(a.sidebar.hover), a.sidebarScopeMod())
	defer sbst.Leave()
	if sbst.Hidden() {
		return layout.Dimensions{Size: sz}
	}
	c := a.sidebarPalette()
	m := a.model()
	a.sidebar.headCtl = ""
	a.tickSidebarFilter(gtx)
	a.sbHuddleSync() // a huddle starting or ending moves rows (core's sidebar rules read the huddles)
	if a.sbStale(m) {
		a.sidebar.rebuild(m)
		for i := range a.sidebar.rows {
			r := &a.sidebar.rows[i]
			switch r.kind {
			case sbHeading:
				r.btn = a.clicks.get("sbh." + r.key)
			case sbLink, sbConv, sbAction:
				r.btn = a.clicks.get("sbr." + r.key)
			}
		}
	}

	// header: team name 18px/900 + chevron; settings + compose on the right.
	// Record the ellipsized title first so the chevron hugs the drawn text
	// instead of leaving dead space up to the maximum width budget.
	hh := gtx.Dp(49)
	h := gtx.Dp(32)
	maxNameW := max(0, sz.X-gtx.Dp(114))
	rec := op.Record(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Constraints{Max: image.Pt(maxNameW, h)}
	nd := a.th.Label(lg, 18, theme.Black, c.SidebarTextUnread, m.TeamName)
	nameCall := rec.Stop()
	drawnW := min(nd.Size.X, maxNameW)
	btnW := gtx.Dp(8) + drawnW + gtx.Dp(2) + gtx.Dp(16) + gtx.Dp(6)
	at(gtx, image.Pt(gtx.Dp(8), gtx.Dp(9)), image.Pt(btnW, h), func(gtx layout.Context) layout.Dimensions {
		return clickArea(gtx, a.clicks.get("sb.team"), func(gtx layout.Context, sz image.Point, hovered bool) {
			if hovered {
				theme.RRect(gtx, image.Rectangle{Max: sz}, gtx.Dp(6), c.SidebarHover)
			}
		}, func(gtx layout.Context) layout.Dimensions {
			ny := max(0, (h-nd.Size.Y)/2)
			st := op.Offset(image.Pt(gtx.Dp(8), ny)).Push(gtx.Ops)
			nameCall.Add(gtx.Ops)
			st.Pop()
			at(gtx, image.Pt(gtx.Dp(10)+drawnW, (h-gtx.Dp(16))/2+gtx.Dp(1)), image.Pt(gtx.Dp(16), gtx.Dp(16)), func(gtx layout.Context) layout.Dimensions {
				return icons.Get("chevron-down")(gtx, 16, c.SidebarTextUnread)
			})
			return layout.Dimensions{Size: image.Pt(btnW, h)}
		})
	})
	if clicked(a.clicks.get("sb.team")) {
		a.openTeamMenu(image.Pt(gtx.Dp(theme.RailW)-gtx.Dp(12), gtx.Dp(theme.TopNavH)+gtx.Dp(51))) // Slack: menu at (58, 91)
	}
	for i, b := range []string{"compose", "settings"} {
		x := sz.X - gtx.Dp(8) - gtx.Dp(28)*(i+1) - gtx.Dp(6)*i
		btn := a.clicks.get("sb." + b)
		col := c.SidebarText // .p-ia4_sidebar_header__controls: content-inv-sec at rest, content-inv-pry on hover
		if btn.Hovered() {
			col = c.SidebarTextUnread
		}
		at(gtx, image.Pt(x, gtx.Dp(11)), image.Pt(gtx.Dp(28), gtx.Dp(28)), func(gtx layout.Context) layout.Dimensions {
			return iconButton(gtx, btn, b, 28, 20, col, c.SidebarHover, 6)
		})
	}
	if clicked(a.clicks.get("sb.compose")) {
		a.compose()
	}
	if clicked(a.clicks.get("sb.settings")) {
		a.openPrefs()
	}

	// SidebarTextFilterInput (sidebar_text_filter): the header slot's
	// .headerWrapper__pdaIJ (margin 0 8px, padding 8px 0 4px under the
	// header) holds the 28px input; the list's own 6px top spacer follows.
	// Without the experiment there's no input: the list starts under the
	// header (sidebar_filter.go).
	filterOn := a.sbFilterOn()
	top := hh + gtx.Dp(6)
	if !filterOn {
		a.sidebar.filter.focused = false
	}
	if filterOn {
		fh := gtx.Dp(28)
		fy := hh + gtx.Dp(8)
		at(gtx, image.Pt(gtx.Dp(8), fy), image.Pt(sz.X-gtx.Dp(16), fh), func(gtx layout.Context) layout.Dimensions {
			return a.layoutSidebarFilter(gtx, gtx.Constraints.Max)
		})
		top = fy + fh + gtx.Dp(10)
	}

	// scrolling list
	barH := a.huddles().BarHeight(gtx) // the huddle bar sits under the list
	if barH > 0 {
		at(gtx, image.Pt(0, sz.Y-barH), image.Pt(sz.X, barH), func(gtx layout.Context) layout.Dimensions {
			return a.huddles().LayoutBar(gtx, a.th)
		})
	}
	orgH := 0 // organize mode's OrganizeModeMenu, under the list (sidebar_organize.go)
	if a.sidebar.edit.on {
		orgH = organizeBarHeight(gtx)
		oy := sz.Y - barH - orgH
		at(gtx, image.Pt(0, oy), image.Pt(sz.X, orgH), func(gtx layout.Context) layout.Dimensions {
			a.layoutOrganizeBar(gtx, gtx.Constraints.Max, a.sidebar.origin.Add(image.Pt(0, oy)))
			return layout.Dimensions{Size: gtx.Constraints.Max}
		})
	}
	listH := sz.Y - top - barH - orgH
	a.sidebar.listTop = top
	at(gtx, image.Pt(0, top), image.Pt(sz.X, listH), func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min = gtx.Constraints.Max
		ls := clsSbList.Enter(gtx, 0, 0)
		defer ls.Leave()
		s := &a.sidebar
		s.list.Axis = layout.Vertical
		shown := s.sidebarShown(p)
		// the keyboard's view of the rows (sidebar_keys.go), then its keys,
		// over the list (its rows draw inside the focus area)
		order := s.kb.order[:0]
		if shown != nil {
			order = append(order, shown...)
		} else {
			for i := range s.rows {
				order = append(order, i)
			}
		}
		a.sbLayoutRows(gtx, order)
		s.kb.listH = listH
		a.sbBeforeList(gtx)
		a.sbListEvents(gtx)
		area := a.sbListFocusArea(gtx, gtx.Constraints.Max)
		defer area.Pop()
		var d layout.Dimensions
		if shown != nil {
			d = s.list.List.Layout(gtx, len(shown), func(gtx layout.Context, i int) layout.Dimensions {
				return a.layoutSidebarRow(gtx, &s.rows[shown[i]])
			})
		} else {
			d = s.list.List.Layout(gtx, len(s.rows), func(gtx layout.Context, i int) layout.Dimensions {
				return a.layoutSidebarRow(gtx, &s.rows[i])
			})
		}
		a.layoutSidebarMoreUnreads(gtx, sz.X, listH)
		a.layoutSidebarScrollbar(gtx, sz.X, listH)
		return d
	})
	// the Home header's divider (.p-ia4_home_header--with_divider: box-shadow
	// 0 1px 0 0 rgba(var(--sk_foreground_low), .13)) shows once the list
	// leaves the top (--at_scroll_top), and never with the text filter's
	// input under it (--text_filter_visible)
	if pos := a.sidebar.list.Position; !filterOn && (pos.First > 0 || pos.Offset > 0) {
		theme.Fill(gtx, image.Rect(0, hh, sz.X, hh+max(1, gtx.Dp(1))), theme.Over(a.th.C.SidebarRule, a.sbBase))
	}
	return layout.Dimensions{Size: sz}
}

// sbRowIndent returns Slack's channel/action row left indent past the row's
// 8dp padding: 16dp regular (.p-channel_sidebar__channel { padding-left: 24px }),
// tightened to 8dp when the sidebar is compact (< 220dp wide,
// .p-channel_sidebar--compact .p-channel_sidebar__channel { padding-left: 16px }).
func (a *App) sbRowIndent(gtx layout.Context) int {
	if a.sidebar.width > 0 && a.sidebar.width < 220 {
		return gtx.Dp(8)
	}
	return gtx.Dp(16)
}

// sbRowH is --sidebar_item_height (X4Y6 getSidebarItemHeight):
// space.175 (28px), space.275 (44px) in Simplified layout mode.
func (a *App) sbRowH(gtx layout.Context) int {
	if a.bbmOn() {
		return gtx.Dp(44)
	}
	return gtx.Dp(theme.SidebarRowH)
}

// sbBBMBox: in the simplified layout conversation and page rows are boxes
// (.p-channel_sidebar__channel--bbm, …__link--page--bbm) with a 12px
// spacer after each (xnuR pushBBMChannelSpacer, BBMPagesLinkSpacer).
func (a *App) sbBBMBox(r *sbRow) bool {
	return a.bbmOn() && (r.kind == sbConv || r.kind == sbLink)
}

// sbTouchMembers: a DM's row (a group DM's, its members) reads its
// members through getMemberById on every render in Slack, so the members
// cache keeps the sidebar's people (store/members.go); the row drew them
// from the last snapshot and only touches them.
func (a *App) sbTouchMembers(conv *convInfo) {
	c := a.Core()
	if c == nil {
		return
	}
	if conv.User != "" {
		c.S.TouchMember(conv.User)
	}
	for _, id := range conv.Members {
		c.S.TouchMember(id)
	}
}

func (a *App) layoutSidebarRow(gtx layout.Context, r *sbRow) layout.Dimensions {
	c := &a.sbPal
	w := gtx.Constraints.Max.X
	rowH := a.sbRowH(gtx)
	pad := gtx.Dp(8)
	switch r.kind {
	case sbGap:
		return layout.Dimensions{Size: image.Pt(w, gtx.Dp(unit.Dp(r.gap)))}
	case sbDivider:
		// Slack's pagesDivider under the links (divider__QhKlG): margin
		// 12px, border-bottom 1px rgba(var(--sk_foreground_low), .13)
		// (SidebarRule: 232,232,232 in dark mode and an inverted sidebar,
		// 29,28,29 in a light one).
		h := gtx.Dp(unit.Dp(r.gap))
		m := gtx.Dp(12)
		theme.Fill(gtx, image.Rect(m, m, w-m, m+gtx.Dp(1)), theme.Over(a.th.C.SidebarRule, a.sbBase))
		return layout.Dimensions{Size: image.Pt(w, h)}
	case sbNote:
		return a.layoutStarredBanner(gtx, r, w, pad)
	case sbNoResults:
		d := a.layoutSidebarNoResults(gtx, w)
		a.sbFocusRing(gtx, r, d.Size)
		return d
	}

	route := a.router.Current()
	var (
		sel      bool
		label    = r.label
		icon     = r.icon
		weight   = theme.Regular
		col      = c.SidebarText
		mentions int
		indent   = 0
		conv     *convInfo
		suffix   string
	)
	if r.tr != "" {
		label = r.tr.T(label)
	}
	clickPrefix := "sbr."
	switch r.kind {
	case sbLink:
		sel = string(route) == r.key
		// the Unreads page's sidebar.hasUnreads (hasUnreadsPageUnreads:
		// totalUnsuppressedUnreadsInChannels > 0) makes the link bold
		if r.key == "unreads" && a.model().unsuppressedUnreads() {
			weight = theme.Black
			col = c.SidebarTextUnread
		}
		// the Huddles page's hasUnreads (getActiveInviteForCurrentTeam):
		// --unread, except under focus mode (isSilentSidebarActive)
		if r.key == "huddles" && a.huddles().Link().Unread && !a.focusQuiet() {
			weight = theme.Black
			col = c.SidebarTextUnread
		}
		// AllThreadsRowElement: hasUnreads (the threads' unread state)
		// bolds it, but under focus mode, and channel_badges'
		// thread_mentions is its badge (core ThreadsLink)
		if r.key == "threads" {
			if a.model().threadsUnread && !a.focusQuiet() {
				weight = theme.Black
				col = c.SidebarTextUnread
			}
			mentions = a.model().threadMentions
		}
	case sbHeading:
		clickPrefix = "sbh."
		if a.sbCollapsed(r) {
			icon = "caret-right"
		}
	case sbConv:
		conv = a.model().conv(r.key)
		if conv == nil {
			return layout.Dimensions{}
		}
		indent = a.sbRowIndent(gtx)
		label = conv.displayName()
		a.sbTouchMembers(conv)
		// organize mode highlights the picks, not the open conversation
		// (isChannelUiSelected = isEditModeSelected)
		sel = (route.Channel() == conv.ID || sbDocSelected(conv, route)) && !a.sidebar.edit.on
		if conv.Unread && !conv.Muted && !a.focusQuietIn(conv.ID) { // focus mode: no bolding (focus_mode.go)
			weight = theme.Black
			col = c.SidebarTextUnread
		}
		if conv.Muted { // --muted: theme-content-inv-ter
			col = theme.Over(a.th.C.SidebarTextTer, a.sbBase)
		}
		mentions = conv.Mentions
		if conv.Self {
			suffix = "you"
		}
	case sbAction:
		indent = a.sbRowIndent(gtx)
	}
	if a.sbBBMBox(r) {
		sel = false // "--selected" is only added outside the mode (Jbto: n&&!w)
	}
	btn := r.btn
	if btn == nil {
		btn = a.clicks.get(clickPrefix + r.key)
	}
	takeClicks(gtx, btn) // the text's colour and :hover are this frame's, as the tile is
	hovered := btn.Hovered()
	var headHov *gesture.Hover
	if r.kind == sbHeading {
		// a heading's :hover is the whole row's, its ⋯ and + buttons
		// included (registered over them below): the row's own button
		// loses the pointer to them
		headHov = a.sidebar.headingHover(r.key)
		hovered = headHov.Update(gtx.Source)
	}
	if hovered && !sel && !r.disabled && col == c.SidebarText && (conv != nil || r.kind == sbLink) {
		// :hover keeps content-inv-sec, translucent: the browser mixes it
		// over the hover tile, not over the bare sidebar
		col = theme.Over(a.th.C.SidebarText, c.SidebarHover)
	}
	hov := hoverState(hovered)
	item := clsSbItem.EnterAttr(gtx, hov, 0, "data-item-key", r.itemKey)
	defer item.Leave()
	if item.Hidden() {
		return layout.Dimensions{}
	}
	a.sidebar.draftSlot = image.Rectangle{}
	a.sidebar.headInd = 0
	var inner slackc.Styled
	switch {
	case conv != nil:
		var mods uint64
		if conv.Unread && !a.focusQuietIn(conv.ID) {
			mods |= 1
		}
		if conv.Muted {
			mods |= 2
		}
		s := 0
		if sel {
			s = 1
		}
		inner = clsSbChannel[sbChanType(conv.Kind)][s].EnterAttr(gtx, hov, mods, "data-qa-channel-sidebar-channel-id", conv.ID)
	case r.kind == sbLink:
		inner = clsSbLink.Enter(gtx, hov, 0)
	case r.kind == sbHeading:
		inner = clsSbHeading.Enter(gtx, hov, 0)
	}
	defer inner.Leave()
	if inner.Hidden() {
		return layout.Dimensions{}
	}
	d := item.Wrap(gtx, func(gtx layout.Context) layout.Dimensions {
		return at(gtx, image.Pt(pad, 0), image.Pt(w-pad*2, rowH), func(gtx layout.Context) layout.Dimensions {
			return inner.Wrap(gtx, func(gtx layout.Context) layout.Dimensions {
				rs := sbRowState{hovered: hovered, sel: sel, label: label, icon: icon, emoji: sbEmoji(r, icon), weight: weight, col: col, mentions: mentions, indent: indent, conv: conv, suffix: suffix, rowH: rowH}
				if conv != nil && a.sidebar.edit.on {
					rs.edit, rs.picked = true, a.sidebar.edit.sel[conv.ID]
					if rs.picked {
						rs.joinUp, rs.joinDown = a.sbPickNeighbours(r)
					}
				}
				if conv != nil {
					// ConnectedChannel > Channel > ChannelContextMenu > trigger
					rs.fg = col
					if sel {
						rs.fg = c.SidebarActiveText
					}
					return slackc.Component(gtx, "ConnectedChannel", sbConvRow{a: a, r: r, btn: btn, rs: rs}, sbConvRow.connectedProps, sbConvRow.layoutConnected)
				}
				return a.sidebarRowBody(gtx, r, btn, rs, nil)
			})
		})
	})
	if conv != nil {
		a.sbRowInput(gtx, conv.ID, btn, image.Pt(w, d.Size.Y))
		if slot := a.sidebar.draftSlot; !slot.Empty() { // the pencil's tooltip and menu, over the row
			a.layoutSbDraft(gtx, conv.ID, slot.Add(image.Pt(pad, 0)), a.sidebar.draftFg, a.sidebar.draftMenu)
		}
	}
	if r.kind == sbHeading {
		a.sbHeadingControls(gtx, r, hovered, image.Pt(w, d.Size.Y))
		// the row's hover, over its buttons, passing every event through
		pass := pointer.PassOp{}.Push(gtx.Ops)
		area := clip.Rect{Max: image.Pt(w, d.Size.Y)}.Push(gtx.Ops)
		headHov.Add(gtx.Ops)
		area.Pop()
		pass.Pop()
	}
	if clicked(btn) {
		switch r.kind {
		case sbLink:
			if !r.disabled { // organize mode's disabled page links do nothing
				a.sbLinkClicked(r.key)
			}
		case sbHeading:
			// the huddle stack sits outside toggleAndLabel: its click
			// doesn't toggle the section
			if !a.huddles().SectionIndicatorHovered(gtx, r.key) {
				a.sbSetCollapsed(r, !a.sbCollapsed(r))
				a.sbStarredHeadingClicked(r) // handleSectionHeaderClick: then onBadgeClick
			}
		case sbConv:
			if a.sidebar.edit.on { // onEditModeSelect: pick (Shift: a range)
				a.sbEditClick(r.key, lastClickMods[btn].Contain(key.ModShift))
				break
			}
			a.openSidebarConv(r.key) // a canvas or list row opens its document (sidebar_docs.go)
		case sbAction:
			a.sidebarAction(r.key)
		}
	}
	a.sbFocusRing(gtx, r, image.Pt(w, d.Size.Y))
	if a.sbBBMBox(r) {
		return layout.Dimensions{Size: image.Pt(w, d.Size.Y+gtx.Dp(12))} // SpacerRow (height 12)
	}
	return layout.Dimensions{Size: image.Pt(w, d.Size.Y)}
}

// sbLinkClicked opens a page link's page. The row of the page on screen
// clicked again tells the page: Slack's AllThreadsRowElement dispatches
// incrementAllThreadsRefreshCounter when its row is the selected one, and
// the Threads view reloads (views.Threads.Reselect).
func (a *App) sbLinkClicked(route string) {
	if r := Route(route); r == a.router.Current() {
		if v, ok := a.views[r].(interface{ Reselect() }); ok {
			v.Reselect()
		}
	}
	a.Navigate(route)
}

// sbHeadingHuddle is the channel whose huddle a heading's
// SectionHuddleIndicator shows (render SectionMenuNewInternal: X && f &&
// n, the experiment, the section collapsed, its channelIds), "" for none.
// A collapsed heading's channelIds are lJBI's channelsAssociatedOrdered,
// every conversation the section holds.
func (a *App) sbHeadingHuddle(r *sbRow) string {
	if r.kind != sbHeading || !a.sbCollapsed(r) {
		return ""
	}
	sec := a.sectionByID(r.key)
	if sec == nil || len(sec.All) == 0 {
		return ""
	}
	return a.huddles().SectionHuddle(sec.All)
}

// presenceDot draws Slack's 12px presence badge: filled green when active,
// hollow ring when away; ringed with the row background.
func (a *App) presenceDot(gtx layout.Context, center image.Point, active, sel bool) {
	c := &a.sbPal
	ring := a.sbBase
	if sel {
		ring = c.SidebarActive
	}
	theme.Circle(gtx, center, gtx.Dp(10), ring)
	if active {
		theme.Circle(gtx, center, gtx.Dp(7), c.Presence)
		return
	}
	fg := c.SidebarText
	if sel {
		fg = c.SidebarActiveText
	}
	theme.Circle(gtx, center, gtx.Dp(7), fg)
	theme.Circle(gtx, center, gtx.Dp(4), ring)
}

// presenceHeart is presenceDot for Slackbot and the Slack system user:
// BasePresence's status-slackbot-filled (isSystemUser) in the d×d box,
// colored like the dot. Every presence glyph is drawn in the same 20-unit
// box, where the member circle is 9 units across, so the heart's box is
// the 7dp dot's ·20/9, centred on it.
func (a *App) presenceHeart(gtx layout.Context, d int, active, sel bool) {
	c := &a.sbPal
	col := c.SidebarText
	if sel {
		col = c.SidebarActiveText
	}
	if active {
		col = c.Presence
	}
	sz := float32(7) * 20 / 9
	off := (gtx.Dp(unit.Dp(sz)) - d) / 2
	t := op.Offset(image.Pt(-off, -off)).Push(gtx.Ops)
	icons.Get("status-slackbot-filled")(gtx, unit.Dp(sz), col)
	t.Pop()
}

var _ color.NRGBA

// sbRowState is what layoutSidebarRow resolved for a row.
type sbRowState struct {
	hovered  bool // the row is hovered (a heading: anywhere in it, its buttons too)
	sel      bool
	label    string
	icon     string
	emoji    string // image URL drawn in place of icon (section emoji)
	weight   font.Weight
	col      color.NRGBA
	mentions int
	indent   int
	conv     *convInfo
	suffix   string
	rowH     int         // px
	fg       color.NRGBA // conversation rows: the name colour
	// organize mode: a conversation row (edit), picked, and whether the
	// rows above / below it are picked too (their tiles join)
	edit, picked     bool
	joinUp, joinDown bool
}

// sidebarRowBody draws a row's tile, icon, name and badge. Conversation
// rows draw their name through Slack's ListChannelEntity and their suffix
// through BaseChannelSuffix; p is their trigger's props under a patch.
func (a *App) sidebarRowBody(gtx layout.Context, r *sbRow, btn *widget.Clickable, rs sbRowState, p slackc.Props) layout.Dimensions {
	c := &a.sbPal
	rw := gtx.Constraints.Max.X
	rowH := a.sbRowH(gtx)
	pad := gtx.Dp(8)
	sel, conv := rs.sel, rs.conv
	box := a.sbBBMBox(r)
	bg := func(gtx layout.Context, s image.Point, hovered bool) {
		if conv != nil && !hovered { // the draft menu trigger sits over the row: it keeps the row hovered
			if d := a.sidebar.drafts[conv.ID]; d != nil && d.btn.Hovered() {
				hovered = true
			}
		}
		switch {
		case box:
			// border 1px theme-otl-inv-pry, radius 4, the
			// theme-surf-ter-pressed fill (drawn as the sidebar's lilac at
			// .22, its dark-ramp value), theme-surf-ter on hover (drawn as
			// the sidebar hover over it)
			rr := image.Rectangle{Max: s}
			bg := theme.Over(theme.WithAlpha(a.th.C.SidebarButton, 0x38), a.sbBase) // the sidebar scope's surf-inv-pry
			if hovered {
				bg = theme.Over(a.th.C.SidebarHover, bg)
			}
			theme.RRect(gtx, rr, gtx.Dp(4), bg)
			theme.Border(gtx, rr, gtx.Dp(4), max(1, gtx.Dp(1)), c.SidebarDivider)
		case rs.picked:
			// a pick's tile; picked neighbours join (selectedTop / Middle /
			// Bottom square the inner corners)
			rad := gtx.Dp(6)
			rr := clip.RRect{Rect: image.Rectangle{Max: s}, NW: rad, NE: rad, SE: rad, SW: rad}
			if rs.joinUp {
				rr.NW, rr.NE = 0, 0
			}
			if rs.joinDown {
				rr.SW, rr.SE = 0, 0
			}
			st := rr.Push(gtx.Ops)
			paint.ColorOp{Color: c.SidebarActive}.Add(gtx.Ops)
			paint.PaintOp{}.Add(gtx.Ops)
			st.Pop()
		case sel:
			theme.RRect(gtx, image.Rectangle{Max: s}, gtx.Dp(6), c.SidebarActive)
		case hovered && r.kind != sbHeading && !r.disabled:
			theme.RRect(gtx, image.Rectangle{Max: s}, gtx.Dp(6), c.SidebarHover)
		}
	}
	body := func(gtx layout.Context) layout.Dimensions {
		fg := rs.col
		if sel && !r.disabled || rs.picked {
			fg = c.SidebarActiveText
		}
		icon := rs.icon
		if r.kind == sbHeading && rs.hovered && !a.sbCollapsed(r) {
			icon = "caret-down"
		}
		ix := pad + rs.indent
		iy := (rowH - gtx.Dp(16) + 1) / 2 // align-items center, rounded (35px rows at 1.25x put a 20px icon at 8)
		right := rw - gtx.Dp(6)
		if rs.edit {
			// renderEditModeCheckbox: 1em of the row's 15px, centred in its
			// 26px box 1px after the row's 10px padding (.64 until picked,
			// as the browser mixes it over the sidebar: Gio blends in linear
			// light); the rest moves 24px right, the right padding 2px in
			cbox, es := gtx.Dp(26), gtx.Dp(15)
			cx := gtx.Dp(10) + gtx.Dp(1) + cbox/2
			name, cc := "real-checkbox-empty", theme.LinearAlpha(theme.WithAlpha(fg, uint8(float32(fg.A)*0.64+0.5)), a.sbBase)
			if rs.picked {
				name, cc = "real-checkbox-checked", fg
			}
			at(gtx, image.Pt(cx-es/2, (rowH-es)/2), image.Pt(es, es), func(gtx layout.Context) layout.Dimensions {
				return icons.Get(name)(gtx, 15, cc)
			})
			ix += gtx.Dp(24)
			right -= gtx.Dp(2)
		}
		// BaseChannelSuffix's draft mark (showDraft: a draft here, the
		// channel not open, and the viewer can post in it) goes just
		// before the badge
		draft := conv != nil && !sel && !conv.Archived && !conv.Preview && a.data != nil && a.data.draftChans[conv.ID] &&
			a.Core() != nil && a.Core().PrefBool("has_drafted_message", true)
		if rs.mentions > 0 {
			m := op.Record(gtx.Ops)
			bd := a.badge(gtx, rs.mentions, c.Badge, c.BadgeText)
			call := m.Stop()
			quiet := a.focusQuiet()
			if conv != nil {
				quiet = a.focusQuietIn(conv.ID) // a breakthrough's conversation keeps its count
			}
			if quiet && !btn.Hovered() {
				// focus mode: c-badge--dot, the pill clipped to a 16px circle
				// at scale .4445 (the count shows again on hover)
				ctr := image.Pt(right-bd.Size.X/2, rowH/2)
				theme.Circle(gtx, ctr, gtx.Dp(16)*4445/10000, c.Badge)
			} else {
				// .p-channel_sidebar__badge: margin-right 2px inside the
				// row's --has-badge 6px padding
				t := op.Offset(image.Pt(right-gtx.Dp(2)-bd.Size.X, (rowH-bd.Size.Y+1)/2)).Push(gtx.Ops)
				call.Add(gtx.Ops)
				t.Pop()
			}
			right -= gtx.Dp(2) + bd.Size.X + gtx.Dp(4) // and .c-badge's margin-left 4px
			if !draft {
				right -= gtx.Dp(8) // the row's gap: 8px between the name and the suffix
			}
		}
		// Drafts & sent's badges (Slack's OutboxLinkContent): "✎ N" for
		// unsent drafts, capped at maxCount 99 ("99+"), then "schedule-send
		// N" for scheduled messages (uncapped). Each p-outbox_link__badge
		// is 13px text 8px after the previous, its 13px icon 2px before
		// the number; the list ends at the row's 8px padding.
		if d := a.data; d != nil {
			switch {
			case r.kind == sbLink && r.key == "drafts" && (d.draftN > 0 || d.schedN > 0):
				right = rw - gtx.Dp(8)
				badge := func(icon, num string) {
					nw := a.th.Measure(gtx, 13, theme.Regular, num)
					right -= nw
					at(gtx, image.Pt(right, 0), image.Pt(nw+2, rowH), func(gtx layout.Context) layout.Dimensions {
						return vcenter(gtx, rowH, func(gtx layout.Context) layout.Dimensions {
							return a.th.Label(gtx, 13, theme.Regular, fg, num)
						})
					})
					right -= gtx.Dp(2) + gtx.Dp(13)
					at(gtx, image.Pt(right, (rowH-gtx.Dp(13))/2), image.Pt(gtx.Dp(13), gtx.Dp(13)), func(gtx layout.Context) layout.Dimensions {
						return icons.Get(icon)(gtx, 13, fg)
					})
					right -= gtx.Dp(8)
				}
				// laid out right to left
				if d.schedN > 0 {
					badge("schedule-send", strconv.Itoa(d.schedN))
				}
				if d.draftN > 0 {
					badge("edit", outboxCount(d.draftN))
				}
				// the p-outbox_link__badge_list span (its first badge's
				// 8px padding included) carries the tooltip
				lr := image.Rect(right, 0, rw-gtx.Dp(8), rowH)
				t := op.Offset(lr.Min).Push(gtx.Ops)
				pass := pointer.PassOp{}.Push(gtx.Ops)
				area := clip.Rect(image.Rectangle{Max: lr.Size()}).Push(gtx.Ops)
				a.sidebar.outboxHover.Add(gtx.Ops)
				area.Pop()
				pass.Pop()
				popups.Tooltip(gtx, a.th, &a.sidebar.outboxTip, a.sidebar.outboxHover.Update(gtx.Source), lr.Size(), popups.Right, outboxTip(d.draftN, d.schedN), "")
				t.Pop()
			case draft:
				// BaseChannelSuffixDraftIcon: the icon font's pencil
				// (c-icon--pencil, inline, size inherit) in a 20px
				// p-channel_sidebar__suffix_generic at 14px, the row's
				// colour (a muted channel's suffix at .64); the suffix ends
				// at the row's 8px padding (6px with a badge, which it
				// abuts)
				if rs.mentions == 0 {
					right = rw - gtx.Dp(8)
				}
				slot, gs := gtx.Dp(20), gtx.Dp(14)
				right -= slot
				pc := fg
				if conv.Muted {
					pc = theme.WithAlpha(pc, uint8(float32(pc.A)*0.64+0.5))
				}
				// o && l && _: the menu trigger replaces the glyph (drawn
				// over the row, sidebar_draft.go)
				menu := a.sbDraftMenuOn() && a.data != nil && len(a.data.chanDrafts[conv.ID]) > 0
				if !menu {
					at(gtx, image.Pt(right+(slot-gs)/2, (rowH-gs)/2), image.Pt(gs, gs), func(gtx layout.Context) layout.Dimensions {
						return icons.Get("pencil-glyph")(gtx, 14, pc)
					})
				}
				a.sidebar.draftSlot = image.Rect(right, (rowH-slot)/2, right+slot, (rowH+slot)/2)
				a.sidebar.draftFg, a.sidebar.draftMenu = pc, menu
				right -= gtx.Dp(6)
			}
		}
		if r.kind == sbLink && r.key == "huddles" {
			right = a.layoutHuddlesLinkFacepile(gtx, rw, rowH, right)
		}
		if conv != nil {
			// a huddle is on here: Slack's BaseChannelSuffixHuddleIcon
			// (the faces and the headphones badge, huddleui)
			right = a.huddles().SidebarSuffix(gtx, a.th, conv.ID, right, rowH, sel)
			rs.fg = fg
			a.layoutConvBody(gtx, sbConvRow{a: a, r: r, btn: btn, rs: rs}, p, ix, right)
			return layout.Dimensions{Size: image.Pt(rw, rowH)}
		}
		if ch := a.sbHeadingHuddle(r); ch != "" {
			// a collapsed section with a huddle on in it: Slack's
			// SectionHuddleIndicator ends the heading's buttonsContainer
			// (huddleui), at the ⋯ button's right edge
			if l := a.huddles().SectionIndicator(gtx, a.th, r.key, ch, rw, rowH); l < rw {
				a.sidebar.headInd = rw - l + gtx.Dp(4) // the container's gap
				right = min(right, l)
			}
		}
		switch {
		case rs.emoji != "" && icon == rs.icon:
			// a custom section's emoji (Slack: 16px, where the icon goes);
			// the hover caret still replaces it
			es := gtx.Dp(16)
			at(gtx, image.Pt(ix, iy), image.Pt(es, es), func(gtx layout.Context) layout.Dimensions {
				if img, ok := a.images.Get(rs.emoji, es); ok {
					return theme.Image(gtx, img, image.Pt(es, es), 0)
				}
				return layout.Dimensions{Size: image.Pt(es, es)}
			})
		case icon != "":
			at(gtx, image.Pt(ix, iy), image.Pt(gtx.Dp(16), gtx.Dp(16)), func(gtx layout.Context) layout.Dimensions {
				return icons.Get(icon)(gtx, 16, fg)
			})
		}
		tx := ix + gtx.Dp(24)
		tw := right - tx
		ns := clsSbName.Enter(gtx, 0, 0)
		defer ns.Leave()
		if ns.Hidden() {
			return layout.Dimensions{Size: image.Pt(rw, rowH)}
		}
		size := ns.FontSize(15)
		weight := cssWeight(ns, rs.weight)
		nfg := ns.Color(fg)
		nw := a.th.Measure(gtx, size, weight, rs.label)
		// the Starred heading's "New" (sidebar_starred.go) follows the
		// label, which ellipsizes first
		tagW := a.sbStarredTagWidth(gtx, r)
		if nw > tw-tagW {
			nw = max(0, tw-tagW)
		}
		at(gtx, image.Pt(tx, gtx.Dp(1)), image.Pt(nw, rowH) /* Slack: text 1px below center */, func(gtx layout.Context) layout.Dimensions {
			return ns.Wrap(gtx, func(gtx layout.Context) layout.Dimensions {
				return vcenter(gtx, rowH, func(gtx layout.Context) layout.Dimensions {
					return a.th.Label(gtx, size, weight, nfg, rs.label)
				})
			})
		})
		if tagW > 0 {
			a.layoutStarredTag(gtx, tx+nw, rowH)
		}
		return layout.Dimensions{Size: image.Pt(rw, rowH)}
	}
	if r.disabled {
		// organize mode's page link (.p-channel_sidebar__link--page--disabled):
		// .64 opacity, the default cursor, no hover tile and no click; the
		// open page's keeps its tile, its text content-inv-sec. Gio
		// composites the layer in linear light: its opacity is the one that
		// lands the row's text on the browser's .64 mix over the sidebar.
		o := float32(theme.LinearAlpha(theme.WithAlpha(rs.col, 0xa3), a.sbBase).A) / 255
		defer paint.PushOpacity(gtx.Ops, o).Pop()
		m := op.Record(gtx.Ops)
		d := body(gtx)
		call := m.Stop()
		bg(gtx, d.Size, false)
		call.Add(gtx.Ops)
		return d
	}
	return clickArea(gtx, btn, bg, body)
}
