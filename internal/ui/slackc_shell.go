package ui

import (
	"image"
	"image/color"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/shortcut"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

// The shell's Slack component boundaries and class tags for Taut plugins
// (docs/PLUGINS-components.md §1.6, §1.11, §2.3, §5): BaseAvatarStack in
// the channel header, HelpButton in the top nav, ListChannelEntity and
// BasePresence in the sidebar, Tabs in Preferences, plus the ancestor
// classes descendant selectors need. Unpatched and with no CSS active,
// every boundary is an atomic load and a direct call.

// Ancestor classes (§5.2): the chain .p-client_container > .p-ia… must be
// on the element stack for plugin selectors to match.
var (
	clsClient      = slackc.Class("p-client_container")
	clsIA          = slackc.Class("p-ia4_client_container p-ia4_client p-ia")
	clsTopNav      = slackc.Class("p-ia4_top_nav p-top_nav").Mods(invertedScope)
	clsTopNavLeft  = slackc.Class("p-ia4_top_nav__left_container")
	clsTopNavRight = slackc.Class("p-ia4_top_nav__right_container p-top_nav__right").FlexItems() // a flex row: a HelpButton patch's buttons sit beside it
	clsHelp        = slackc.Class("c-button-unstyled p-top_nav__button p-top_nav__help", "data-qa", "top-nav-help-button", "aria-label", "Help").Tag("button")
	clsPrimaryView = slackc.Class("p-workspace__primary_view p-view_contents p-view_contents--primary")
	clsSecondary   = slackc.Class("p-workspace__secondary_view p-view_contents p-view_contents--secondary")
	clsViewHeader  = slackc.Class("p-view_header p-view_header--tiles")
	clsMessagePane = slackc.Class("p-message_pane p-message_pane--classic-nav")
	clsAvatarStack = slackc.Class("c-button-unstyled p-avatar_stack--details", "data-qa", "avatar_stack").Tag("button")
	clsAvatarCount = slackc.Class("p-avatar_stack--details__count").Tag("span")
	// the header's avatar stack sits in an AutoClog impression hook (the
	// header's "avatar_stack" item: AutoClog clogImpression, eventId
	// 300167, round the connected BaseAvatarStack), display:contents in
	// Slack's sheet: a BaseAvatarStack patch's tree is its children, which
	// OnlineCount's .p-autoclog__hook:has(> .slick-online-count) makes a
	// flex row of the stack and its count
	clsAutoclogHook = slackc.Class("p-autoclog__hook").FlexItems()
	// the header's big buttons' row (ViewHeaderBigButton's
	// div.p-view_header__actions.p-view_header__actions--gap-6px): a
	// ViewHeaderSearch patch's tree is its flex items, 6px apart
	clsHdrActions = slackc.Class("p-view_header__actions p-view_header__actions--gap-6px").FlexItems()

	clsSidebar = slackc.Class("p-channel_sidebar p-channel_sidebar--classic-nav").Mods(invertedScope)
	clsSbList  = slackc.Class("p-channel_sidebar__list p-channel_sidebar__static_list", "role", "tree")
	// every sidebar row; data-item-key is the dynamic attribute.
	clsSbItem = slackc.Class("p-channel_sidebar__static_list__item", "role", "treeitem")
	// the top links (Threads, Huddles, …): Slack's seasonal hashed class
	// prefix, so SlackFixes' [class*="spookySidebarLinkContainer__"] rule
	// reaches them.
	clsSbLink    = slackc.Class("p-channel_sidebar__link spookySidebarLinkContainer__clack").Tag("a")
	clsSbHeading = slackc.Class("p-channel_sidebar__section_heading", "data-qa", "section_heading")
	clsSbName    = slackc.Class("p-channel_sidebar__name").Tag("span")
	clsSbIcon    = slackc.Class("p-channel_sidebar__channel_icon_prefix c-channel_icon")
	clsPresence  = slackc.Class("c-presence c-avatar__presence").Tag("span").
			Mods("c-presence--active", "c-presence--away")
)

// The chrome's elements as the inspect tool sees them (slackc
// ClassDef.Inspect: recorded for the picker alone, so no selector matches
// them and nothing draws differently): Slack's classes and data-qa for
// what Clack draws without a component around it, so the picker reaches
// the header's title, a tab's title or the Activity button the way a
// browser's inspector reaches any element (gantry boot-shared and
// boot-render, build 7879320ed1f9; the header's actions and topic
// container from the live DOM).
var (
	insHdrTitle   = slackc.Class("c-button-unstyled p-view_header__big_button p-view_header__big_button--channel").Tag("button")
	insHdrName    = slackc.Class("p-view_header__channel_title").Tag("span")
	insHdrIcon    = slackc.Class("p-view_header__channel_title_icon").Tag("span")
	insHdrTopic   = slackc.Class("p-view_header__topic_container")
	insHdrActions = slackc.Class("p-view_header__actions")
	insTabMenu    = slackc.Class("c-tabs__tab_menu", "role", "tablist")
	insTab        = slackc.Class("c-button-unstyled c-tabs__tab", "role", "tab").Tag("button").Mods("c-tabs__tab--active")
	insTabIcon    = slackc.Class("c-tabs__tab_icon--left").Tag("span")
	insTabLabel   = slackc.Class("c-tabs__tab_content").Tag("span")
	insRail       = slackc.Class("p-tab_rail", "role", "tablist")
	insRailIcon   = slackc.Class("p-tab_rail__button__icon")
	insRailLabel  = slackc.Class("p-tab_rail__button__label")
	insRailMe     = slackc.Class("p-ia__nav__user__button", "data-qa", "user-button").Tag("button")
	insSearch     = slackc.Class("c-button-unstyled p-top_nav__search", "data-qa", "top_nav_search").Tag("button")
	insSearchText = slackc.Class("p-top_nav__search__text").Tag("span")
	insNavButton  = slackc.Class("c-button-unstyled p-ia4_history_buttons__button").Tag("button").
			Mods("p-ia4_history_buttons__button-back", "p-ia4_history_buttons__button-forward")
	insNavHistory = slackc.Class("c-button-unstyled p-ia4_history_menu_button").Tag("button")
)

// insRailButton is a tab rail button (TabRail's tabs: c-tabs__tab with
// p-tab_rail__button, --active while its view shows), with the data-qa
// Slack gives the tabs it names (ed.sp.TAB_RAIL_*_BUTTON).
var insRailButton = func() map[string]*slackc.ClassDef {
	m := map[string]*slackc.ClassDef{}
	for _, k := range []string{"home", "dms", "activity", "later", "files", "browse"} {
		m[k] = slackc.Class("c-button-unstyled c-tabs__tab p-tab_rail__button", "role", "tab", "data-qa", "tab_rail_"+k+"_button").
			Tag("button").Mods("p-tab_rail__button--active")
	}
	m[""] = slackc.Class("c-button-unstyled c-tabs__tab p-tab_rail__button", "role", "tab").Tag("button").Mods("p-tab_rail__button--active")
	return m
}()

func insRailButtonFor(key string) *slackc.ClassDef {
	if d := insRailButton[key]; d != nil {
		return d
	}
	return insRailButton[""]
}

// insMod is mods bit 0 when on.
func insMod(on bool) uint64 {
	if on {
		return 1
	}
	return 0
}

// clsSbChannel is .p-channel_sidebar__channel per channel type and
// selection (static attributes); the channel id is EnterAttr's.
var clsSbChannel = func() (t [5][2]*slackc.ClassDef) {
	for k, typ := range sbChanTypes {
		for s, sel := range [2]string{"false", "true"} {
			cls := "p-channel_sidebar__channel"
			if s == 1 {
				cls += " p-channel_sidebar__channel--selected"
			}
			t[k][s] = slackc.Class(cls,
				"data-qa", "channel-sidebar-channel",
				"data-qa-channel-sidebar-channel-type", typ,
				"data-qa-channel-sidebar-channel-is-selected", sel,
			).Tag("div").Mods("p-channel_sidebar__channel--unread", "p-channel_sidebar__channel--muted")
		}
	}
	return
}()

var sbChanTypes = [5]string{"channel", "private", "im", "mpim", "app"}

func sbChanType(kind string) int {
	for i, t := range sbChanTypes {
		if t == kind {
			return i
		}
	}
	return 0
}

// hoverState is css.StateHover when hov.
func hoverState(hov bool) css.State {
	if hov {
		return css.StateHover
	}
	return 0
}

// measured lays out w and returns its recorded ops with its size, for
// right-aligned boundaries whose width a plugin may change.
func measured(gtx layout.Context, w layout.Widget) (op.CallOp, layout.Dimensions) {
	m := op.Record(gtx.Ops)
	d := w(gtx)
	return m.Stop(), d
}

// place adds a recorded widget at p.
func place(gtx layout.Context, call op.CallOp, p image.Point) {
	defer op.Offset(p).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
}

// ---- ViewHeaderSearch (HideResolved) ----

// nsHdrSearch is ViewHeaderSearch's strings' namespace (its "search").
var nsHdrSearch = i18n.NS("search")

// hdrSearch is the channel header's search button: Slack's ViewHeaderSearch
// (module 1au8), the "search" big button ViewHeaderBigButton renders last
// but for code (3C61's list: every channel, DM and group DM), an IconButton
// (medium: 28px, the 20px "search" icon, no border:
// .p-view_header_search_action_button--no-border, data-qa
// search_in_channel_button) under Tooltip "Search in channel (⌘F)", or
// "Search in DM (⌘F)" in a DM or group DM (JM: isIm || isMpim), below it.
// Its click is Search in channel (⌘F; Clack has no Find in channel
// popover, whose flag swaps the strings and icon). A plugin patching it
// draws beside it in .p-view_header__actions (HideResolved's toggle).
type hdrSearch struct {
	a    *App
	ch   string
	conv *convInfo
	btn  int // px
}

// props: ViewHeaderSearch's, {channel} as Slack's live fibers carry it
// (docs/PLUGINS-props-live.md), the channel as Slack's channels store has
// it. canOpenFindInChannelPopover, the Find in channel popover's flag, is
// unset there, as in Clack, which has no such popover.
func (h hdrSearch) props() slackc.Props {
	kind, name := "", ""
	if h.conv != nil {
		kind, name = h.conv.Kind, h.conv.Name
	}
	return slackc.Props{
		"$key": "hdr-search:" + h.ch,
		"channel": slackc.Props{
			"id": h.ch, "name": name,
			"is_channel": kind == "channel" || kind == "private", "is_group": kind == "private",
			"is_private": kind == "private" || kind == "im" || kind == "mpim",
			"is_im":      kind == "im", "is_mpim": kind == "mpim",
		},
	}
}

// tip is ViewHeaderSearch's tooltip.
func (h hdrSearch) tip() string {
	key := shortcut.Format("Mod+F")
	if h.conv != nil && (h.conv.Kind == "im" || h.conv.Kind == "mpim") {
		return nsHdrSearch.T("Search in DM ({shortcut})", "shortcut", key)
	}
	return nsHdrSearch.T("Search in channel ({shortcut})", "shortcut", key)
}

// clsHdrSearch is the search button's element as Slack's IconButton
// renders it (medium, no border), with its data-qa and aria-label, for
// plugins' selectors; clsHdrSearchDM is a DM's or group DM's.
var (
	clsHdrSearch   = slackc.Class("c-button-unstyled c-icon_button c-icon_button--size_medium p-view_header_search_action_button--no-border c-icon_button--default", "data-qa", "search_in_channel_button", "aria-label", "Search in channel").Tag("button")
	clsHdrSearchDM = slackc.Class("c-button-unstyled c-icon_button c-icon_button--size_medium p-view_header_search_action_button--no-border c-icon_button--default", "data-qa", "search_in_channel_button", "aria-label", "Search in DM").Tag("button")
)

// layout draws the button at the origin with its tooltip.
func (h hdrSearch) layout(gtx layout.Context, _ slackc.Props) layout.Dimensions {
	a := h.a
	c := &a.th.C
	cl := a.clicks.get("hdr.search")
	def := clsHdrSearch
	if h.conv != nil && (h.conv.Kind == "im" || h.conv.Kind == "mpim") {
		def = clsHdrSearchDM
	}
	var st css.State
	if cl.Hovered() {
		st |= css.StateHover
	}
	el := def.Enter(gtx, st, 0)
	defer el.Leave()
	if el.Hidden() {
		return layout.Dimensions{}
	}
	d := iconButton(gtx, cl, "search", 28, 20, c.FgMuted, c.BgHover, 8)
	popups.Tooltip(gtx, a.th, &a.hdrX().searchTip, cl.Hovered(), d.Size, popups.Below, h.tip(), "")
	if hdrSearchTap != nil {
		hdrSearchDrawn = d.Size
	}
	return d
}

// hdrSearchTap, when set (tests), sees where the channel header placed its
// search button's component (a patch's tree and all: HideResolved's
// toggle before it) for ch, and the size the button itself drew
// (hdrSearchDrawn).
var (
	hdrSearchTap   func(ch string, placed image.Rectangle, button image.Point)
	hdrSearchDrawn image.Point
)

// ---- BaseAvatarStack (#47, HumanCount) ----

// hdrStack is the channel header facepile + member count.
type hdrStack struct {
	a    *App
	ch   string
	conv *convInfo
	btn  int // px
}

func (h hdrStack) faces() []string {
	faces := h.conv.Members
	if len(faces) > 3 {
		faces = faces[:3]
	}
	return faces
}

// props: Slack's BaseAvatarStack shape (props.md): channelId, memberCount,
// member1..3 + memberName/IsActive1..5, display flags, callbacks.
func (h hdrStack) props() slackc.Props {
	a := h.a
	p := slackc.Props{
		"$key":                                 h.ch,
		"channelId":                            h.ch,
		"channelIsIm":                          h.conv.Kind == "im",
		"memberCount":                          h.conv.NumMembers,
		"showFiveAvatars":                      false,
		"showIconOnly":                         false,
		"showPresence":                         false,
		"hideOutline":                          false,
		"hasHuddleParticipants":                false,
		"isQuipDoc":                            false,
		"experimentChannelIaMembershipGroupOn": false,
		"openAboutChannelModal":                func() { a.OpenDetails(h.ch) },
	}
	c := a.Core()
	for i := 0; i < 5; i++ {
		n := itoa(i + 1)
		p["memberIsActive"+n] = false
		if i >= len(h.conv.Members) || i >= 3 {
			continue
		}
		id := h.conv.Members[i]
		m := slackc.Props{"id": id}
		name := ""
		if c != nil {
			if u, ok := c.User(id); ok {
				name = u.Name
				m["name"] = u.Handle
				m["real_name"] = u.RealName
				m["is_bot"] = u.IsBot
				m["deleted"] = u.Deleted
				m["is_restricted"] = u.Guest
				m["profile"] = slackc.Props{"display_name": u.Name, "real_name": u.RealName, "image_24": u.Avatar, "image_48": u.Avatar}
				p["memberIsActive"+n] = u.Presence == "active"
			}
		}
		p["member"+n] = m
		p["memberName"+n] = name
	}
	return p
}

// layout draws the facepile at the origin. Under a patch it honours
// memberCount (HumanCount), member1..3 ids, a string label replacing the
// count, and showIconOnly.
func (h hdrStack) layout(gtx layout.Context, p slackc.Props) layout.Dimensions {
	a := h.a
	c := &a.th.C
	btn := h.btn
	cnt := ""
	faces := h.faces()
	if p == nil {
		cnt = itoa(h.conv.NumMembers)
	} else {
		cnt = p.StrOr("label", itoa(p.IntOr("memberCount", h.conv.NumMembers)))
		if p.Has("member1") {
			var ids [3]string
			n := 0
			for i := 0; i < 3; i++ {
				if id := p.Map("member"+itoa(i+1)).StrOr("id", ""); id != "" {
					ids[n] = id
					n++
				}
			}
			faces = ids[:n]
		}
		if p.Bool("showIconOnly") {
			faces = nil
		}
	}
	if len(faces) == 0 && h.conv.NumMembers > 0 && (p == nil || !p.Bool("showIconOnly")) && len(h.conv.Members) == 0 {
		// members not fetched yet: gray rounded squares (avatar()'s
		// skeleton for an empty URL), never just the count
		var blank [3]string
		faces = blank[:min(3, h.conv.NumMembers)]
	}
	st := clsAvatarStack.Enter(gtx, hoverState(a.clicks.get("hdr.members").Hovered()), 0)
	defer st.Leave()
	if st.Hidden() {
		return layout.Dimensions{}
	}
	cs := clsAvatarCount.Enter(gtx, 0, 0)
	fg := cs.Color(st.Color(c.FgMuted))
	fs := cs.FontSize(13)
	cs.Leave()
	cw := a.th.Measure(gtx, fs, theme.Bold, cnt)
	pw := gtx.Dp(8) + len(faces)*gtx.Dp(16) + gtx.Dp(6) + cw + gtx.Dp(8)
	if len(faces) > 0 {
		pw += gtx.Dp(4)
	}
	d := st.Wrap(gtx, func(gtx layout.Context) layout.Dimensions {
		return clickArea(gtx, a.clicks.get("hdr.members"), func(gtx layout.Context, s image.Point, hov bool) {
			// Slack 2026 (--polish): no outline, only the hover fill.
			if hov {
				theme.RRect(gtx, image.Rectangle{Max: s}, gtx.Dp(8), c.BgHover)
			}
		}, func(gtx layout.Context) layout.Dimensions {
			fx := gtx.Dp(6)
			for _, uid := range faces {
				url := a.userAvatar(uid)
				at(gtx, image.Pt(fx, (btn-gtx.Dp(20))/2), image.Pt(gtx.Dp(20), gtx.Dp(20)), func(gtx layout.Context) layout.Dimensions {
					s := gtx.Dp(20)
					theme.RRect(gtx, image.Rect(-gtx.Dp(2), -gtx.Dp(2), s+gtx.Dp(2), s+gtx.Dp(2)), gtx.Dp(6), c.Bg)
					return a.avatar(gtx, url, "", s, gtx.Dp(4))
				})
				fx += gtx.Dp(16)
			}
			if len(faces) > 0 {
				fx += gtx.Dp(8)
			}
			at(gtx, image.Pt(fx, 0), image.Pt(cw+2, btn), func(gtx layout.Context) layout.Dimensions {
				return vcenter(gtx, btn, func(gtx layout.Context) layout.Dimensions {
					return a.th.Label(gtx, fs, theme.Bold, fg, cnt)
				})
			})
			return layout.Dimensions{Size: image.Pt(pw, btn)}
		})
	})
	if hdrStackTap != nil {
		hdrStackDrawn = d.Size
	}
	return d
}

// hdrStackTap, when set (tests), sees where the channel header placed its
// avatar stack's component (a patch's tree and all: OnlineCount's count)
// for ch, and the size the stack itself drew (hdrStackDrawn).
var (
	hdrStackTap   func(ch string, placed image.Rectangle, stack image.Point)
	hdrStackDrawn image.Point
)

// ---- HelpButton (#48, StreamerMode, whatsNew) ----

type navHelp struct {
	a   *App
	org image.Point // window position (chrome hover composite)
	b   int         // px
}

// layout is Clack's help button. Plugins render siblings before it
// (<>{button}<Original/></>), so the caller right-aligns whatever width
// comes back.
func (h navHelp) layout(gtx layout.Context, _ slackc.Props) layout.Dimensions {
	a := h.a
	btn := a.clicks.get("nav.help")
	st := clsHelp.Enter(gtx, hoverState(btn.Hovered()), 0)
	defer st.Leave()
	if st.Hidden() {
		return layout.Dimensions{}
	}
	col := st.Color(a.th.C.ChromeText)
	return st.Wrap(gtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Constraints{Max: image.Pt(h.b, h.b)}
		d := a.chromeButton(gtx, h.org, btn, "help", 26, 20, col, 4)
		a.helpBadge(gtx, d.Size.X) // a downloaded update (update_ui.go)
		return d
	})
}

// ---- ListChannelEntity (#49, PrivateChannel) ----

// sbEntity is a sidebar conversation's icon (or avatar + presence) and
// name, drawn from the row's icon column. Under a patch it honours name
// (the label) and isPrivate/isMpim (the icon).
type sbEntity struct {
	a      *App
	conv   *convInfo
	label  string
	suffix string
	fg     color.NRGBA
	weight font.Weight
	sel    bool
	rowH   int
	width  int // px from the icon column to the badge
}

// cssWeight is the CSS font-weight (100..900) when a rule set one, as a
// Gio weight (relative to 400), else def.
func cssWeight(st slackc.Styled, def font.Weight) font.Weight {
	return font.Weight(st.FontWeight(int(def)+400) - 400)
}

func (e sbEntity) props() slackc.Props {
	k := e.conv.Kind
	return slackc.Props{
		"$key":         e.conv.ID,
		"id":           e.conv.ID,
		"name":         e.label,
		"isPrivate":    k == "private",
		"isMpim":       k == "mpim",
		"isIm":         k == "im" || k == "app",
		"isMember":     true,
		"isMuted":      e.conv.Muted,
		"isArchived":   e.conv.Archived,
		"isUnread":     e.conv.Unread,
		"isSelected":   e.sel,
		"mentionCount": e.conv.Mentions,
	}
}

func (e sbEntity) layout(gtx layout.Context, p slackc.Props) layout.Dimensions {
	a := e.a
	c := &a.sbPal
	conv := e.conv
	rowH := e.rowH
	label := e.label
	kind := conv.Kind
	if p != nil {
		label = p.StrOr("name", label)
		switch {
		case p.Bool("isPrivate"):
			kind = "private"
		case p.Bool("isMpim"):
			kind = "mpim"
		case kind == "private" && p.Has("isPrivate"):
			kind = "channel"
		}
	}
	fg := e.fg
	iy := (rowH - gtx.Dp(16) + 1) / 2 // align-items center, rounded (sidebar.go)
	if (kind == "im" || kind == "app") && !uipref.Get().SidebarAvatars {
		// show_sidebar_avatars off: BaseChannelPrefix draws the presence
		// badge in the icon's place (BaseChannelPrefixPresence)
		s := gtx.Dp(10)
		at(gtx, image.Pt((gtx.Dp(16)-s)/2, (rowH-s)/2), image.Pt(gtx.Dp(120), s), func(gtx layout.Context) layout.Dimensions {
			return slackc.Component(gtx, "BasePresence", sbPresence{a: a, active: conv.Active, sel: e.sel, self: conv.Self, system: sbSystemUser(conv.User), key: conv.ID}, sbPresence.props, sbPresence.layout)
		})
	} else if kind == "im" || kind == "app" {
		at(gtx, image.Pt(0, iy), image.Pt(gtx.Dp(16), gtx.Dp(16)), func(gtx layout.Context) layout.Dimensions {
			return a.avatar(gtx, conv.Avatar, conv.Name, gtx.Dp(16), gtx.Dp(4))
		})
		// BaseAvatar (YN+Y) badges presence only when showPresence &&
		// !isSystemUser, and ConnectedBaseAvatar (+JEQ) passes isSystemUser
		// for USLACKBOT and USLACK: their avatars carry no badge
		if kind == "im" && !conv.Bot && !sbSystemUser(conv.User) {
			s := gtx.Dp(10)
			ctr := image.Pt(gtx.Dp(15), iy+gtx.Dp(14))
			at(gtx, ctr.Sub(image.Pt(s/2, s/2)), image.Pt(gtx.Dp(120), s), func(gtx layout.Context) layout.Dimensions {
				return slackc.Component(gtx, "BasePresence", sbPresence{a: a, active: conv.Active, sel: e.sel, self: conv.Self, system: sbSystemUser(conv.User), key: conv.ID}, sbPresence.props, sbPresence.layout)
			})
		}
	} else if conv.Code != nil {
		// a code channel: AgentChannelStatusDot (codechannel.go) in place of the #
		at(gtx, image.Pt(0, iy), image.Pt(gtx.Dp(16), gtx.Dp(16)), func(gtx layout.Context) layout.Dimensions {
			return a.codeStatusDot(gtx, conv, fg, conv.Muted)
		})
	} else {
		icon := "hash"
		switch {
		case conv.Doc != "": // a canvas or list (core/sidebar_docs.go)
			icon = a.sbDocIcon(conv.Doc)
		case kind == "private":
			icon = "lock"
		case kind == "mpim":
			icon = "people"
		default:
			// BaseChannelPrefixIcon: an unread channel that isn't muted
			// (the row's --unread, bold) gets channel-filled
			if e.weight == theme.Black && conv.Unread && !conv.Muted {
				icon = "hash-filled"
			}
		}
		is := clsSbIcon.Enter(gtx, 0, 0)
		if !is.Hidden() {
			ic := is.Color(fg)
			at(gtx, image.Pt(0, iy+gtx.Dp(1)), image.Pt(gtx.Dp(16), gtx.Dp(16)), func(gtx layout.Context) layout.Dimensions {
				return is.Wrap(gtx, func(gtx layout.Context) layout.Dimensions {
					return icons.Get(icon)(gtx, 16, ic)
				})
			})
		}
		is.Leave()
	}
	tx := gtx.Dp(24)
	tw := e.width - tx
	ns := clsSbName.Enter(gtx, 0, 0)
	size := ns.FontSize(15)
	nw, trunc := 0, false
	if !ns.Hidden() {
		nfg := ns.Color(fg)
		weight := cssWeight(ns, e.weight)
		nw = a.th.Measure(gtx, size, weight, label)
		trunc = nw > tw
		if nw > tw {
			nw = tw
		}
		spans := conv.NameSpans
		if label != conv.displayName() {
			spans = nil // a plugin renamed the row: its text, as given
		}
		if spans != nil { // a document's name: FormatTextWithEmoji (sidebar_docs.go)
			nw, trunc = a.sbSpansWidth(gtx, spans, size, weight), false
			if nw > tw {
				nw, trunc = tw, true
			}
		}
		at(gtx, image.Pt(tx, gtx.Dp(1)), image.Pt(nw, rowH) /* Slack: text 1px below center */, func(gtx layout.Context) layout.Dimensions {
			return ns.Wrap(gtx, func(gtx layout.Context) layout.Dimensions {
				if spans != nil {
					return a.sbSpans(gtx, spans, size, weight, nfg, rowH)
				}
				return vcenter(gtx, rowH, func(gtx layout.Context) layout.Dimensions {
					return a.th.Label(gtx, size, weight, nfg, label)
				})
			})
		})
	}
	ns.Leave()
	if conv.Code != nil { // BaseChannelName's code channel tooltip (codechannel.go)
		a.codeRowTooltip(gtx, conv, label, image.Rect(tx, 0, tx+nw, rowH), trunc)
	} else if conv.Shared { // SharedChannelTooltipContent (sidebar_connect.go)
		a.sharedRowTooltip(gtx, conv, label, image.Rect(tx, 0, tx+nw, rowH), trunc)
	} else { // BaseChannelName's tooltip over a truncated name
		a.nameRowTooltip(gtx, conv.ID, label, image.Rect(tx, 0, tx+nw, rowH), trunc)
	}
	if (kind == "im" || kind == "app") && conv.PeerTeam != "" && !trunc && !ns.Hidden() {
		// an external DM partner's org (sidebar_connect.go), on the name's
		// baseline: the name is drawn 1px below the row's middle
		m := op.Record(gtx.Ops)
		nd := a.th.Label(gtx, size, cssWeight(ns, e.weight), fg, label)
		m.Stop()
		base := gtx.Dp(1) + (rowH-nd.Size.Y)/2 + (nd.Size.Y - nd.Baseline)
		nw += a.sbOrgLabel(gtx, conv, tx+nw, base, tw-nw, e.sel)
	}
	if conv.StatusEmoji != "" && nw+gtx.Dp(26) < tw {
		// status emoji after the name (Slack: 16px, 6px gap)
		es := gtx.Dp(16)
		at(gtx, image.Pt(tx+nw+gtx.Dp(6), (rowH-es)/2), image.Pt(es, es), func(gtx layout.Context) layout.Dimensions {
			if img, ok := a.images.Get(conv.StatusEmoji, es*2); ok {
				return theme.Image(gtx, img, image.Pt(es, es), 0)
			}
			return layout.Dimensions{Size: image.Pt(es, es)}
		})
		nw += es + gtx.Dp(6)
	}
	if e.suffix != "" && nw+gtx.Dp(8) < tw {
		sc := theme.Over(a.th.C.SidebarTextTer, a.sbBase) // .p-channel_sidebar__member_label: theme-content-inv-ter
		if e.sel {
			sc = c.SidebarActiveText // --selected's theme-content-hgl-1, opaque
		}
		at(gtx, image.Pt(tx+nw+gtx.Dp(6), gtx.Dp(1)), image.Pt(tw-nw-gtx.Dp(6), rowH), func(gtx layout.Context) layout.Dimensions {
			return vcenter(gtx, rowH, func(gtx layout.Context) layout.Dimensions {
				return a.th.Label(gtx, size, theme.Regular, sc, e.suffix)
			})
		})
	}
	return layout.Dimensions{Size: image.Pt(e.width, rowH)}
}

// ---- BasePresence (#57, LastSeen) in the sidebar ----

type sbPresence struct {
	a                 *App
	active, sel, self bool
	// system: the partner is Slackbot or the Slack system user
	// (ConnectedPresence, client-boot Bh6F: isSystemUser for USLACKBOT and
	// USLACK), whose BasePresence (MSOq) is the status-slackbot-filled heart
	system bool
	key    string
}

// sbSystemUser is ConnectedPresence's isSystemUser for a DM partner.
func sbSystemUser(user string) bool { return user == "USLACKBOT" || user == "USLACK" }

// props: Slack's BasePresence shape (props.md).
func (s sbPresence) props() slackc.Props {
	return slackc.Props{
		"$key":            "sb:" + s.key,
		"className":       "c-presence c-avatar__presence",
		"isActive":        s.active,
		"isDnd":           false,
		"isSelf":          s.self,
		"isSystemUser":    s.system,
		"userType":        "member",
		"inline":          false,
		"inheritIconSize": false,
		"showText":        false,
	}
}

// layout draws the 10dp presence badge at the origin; under a patch it
// honours isActive and showText ("Active"/"Away" after the dot).
func (s sbPresence) layout(gtx layout.Context, p slackc.Props) layout.Dimensions {
	a := s.a
	active := s.active
	text := false
	if p != nil {
		if p.Has("isActive") {
			active = p.Bool("isActive")
		}
		text = p.Bool("showText")
	}
	var mods uint64 = 2
	if active {
		mods = 1
	}
	st := clsPresence.Enter(gtx, 0, mods)
	defer st.Leave()
	if st.Hidden() {
		return layout.Dimensions{}
	}
	system := s.system
	if p != nil && p.Has("isSystemUser") {
		system = p.Bool("isSystemUser")
	}
	d := gtx.Dp(10)
	return st.Wrap(gtx, func(gtx layout.Context) layout.Dimensions {
		if system {
			a.presenceHeart(gtx, d, active, s.sel)
		} else {
			a.presenceDot(gtx, image.Pt(d/2, d/2), active, s.sel)
		}
		if !text {
			return layout.Dimensions{Size: image.Pt(d, d)}
		}
		t := "Away"
		if active || system { // getPresenceText (MSOq): a system user is "Active"
			t = "Active"
		}
		fg := st.Color(a.sbPal.SidebarText)
		ld := at(gtx, image.Pt(d+gtx.Dp(4), 0), image.Pt(gtx.Constraints.Max.X, d), func(gtx layout.Context) layout.Dimensions {
			return vcenter(gtx, d, func(gtx layout.Context) layout.Dimensions {
				return a.th.Label(gtx, st.FontSize(13), theme.Regular, fg, t)
			})
		})
		return layout.Dimensions{Size: image.Pt(d+gtx.Dp(4)+ld.Size.X, d)}
	})
}
