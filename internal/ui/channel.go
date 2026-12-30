package ui

import (
	"encoding/json"
	"image"
	"image/color"
	"strings"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/richtext"

	"github.com/some-du6e/clack/internal/ui/composer"
	"github.com/some-du6e/clack/internal/ui/ctxclick"
	"github.com/some-du6e/clack/internal/ui/huddleui"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// channelPane holds per-channel shell state (the views are cached in
// a.views so switching back is instant).
type channelPane struct {
	tab int // 0 = Messages, then bookmarks/pins/canvases
}

func (a *App) layoutChannel(gtx layout.Context, ch string) layout.Dimensions {
	sz := gtx.Constraints.Max
	c := &a.th.C
	conv := a.model().conv(ch)
	if a.data != nil {
		a.data.shown(ch) // the header's reads for a pane that didn't navigate here
	}
	if conv == nil && a.data != nil {
		conv = a.data.resolved(ch) // closed DM / channel outside the sidebar
	}
	hh := gtx.Dp(theme.HeaderH)
	th := gtx.Dp(theme.TabsH)

	atExact(gtx, image.Pt(0, 0), image.Pt(sz.X, hh), func(gtx layout.Context) layout.Dimensions {
		return a.layoutChannelHeader(gtx, ch, conv)
	})
	dm := a.appDM(ch) // app DMs: Home / Messages / About (blockkit)
	// Draw the 1dp tab-bar divider before the tabs so the 2dp active tab
	// underline (.c-tabs__tab--active box-shadow: inset 0 -2px 0 0) sits
	// flush on top of it instead of being clipped down to 1dp.
	theme.Fill(gtx, image.Rect(0, hh+th-gtx.Dp(1), sz.X, hh+th), c.Border)
	atExact(gtx, image.Pt(0, hh), image.Pt(sz.X, th), func(gtx layout.Context) layout.Dimensions {
		if dm != nil {
			return dm.LayoutTabs(gtx)
		}
		return a.layoutChannelTabs(gtx, ch)
	})

	body := image.Rect(0, hh+th, sz.X, sz.Y)
	if a.chBodyW > 0 && a.chBodyW < sz.X {
		body.Max.X = a.chBodyW
	}
	if dm != nil && dm.Tab() == "tasks" { // an agent's Tasks tab (agent_tasks_tab.go)
		atExact(gtx, body.Min, body.Size(), a.agentTasksTab(ch).Layout)
		return layout.Dimensions{Size: sz}
	}
	if dm != nil && dm.Tab() != "messages" {
		atExact(gtx, body.Min, body.Size(), dm.LayoutBody)
		return layout.Dimensions{Size: sz}
	}
	if v := a.canvasTabView(ch); v != nil { // a canvas tab (mount_features_canvas.go)
		atExact(gtx, body.Min, body.Size(), v.Layout)
		return layout.Dimensions{Size: sz}
	}
	if v := a.listTabView(ch); v != nil { // a list tab (mount_features_lists.go)
		atExact(gtx, body.Min, body.Size(), v.Layout)
		return layout.Dimensions{Size: sz}
	}
	if v := a.workflowsTabView(ch); v != nil { // the Workflows tab (workflows_tab.go)
		atExact(gtx, body.Min, body.Size(), v.Layout)
		return layout.Dimensions{Size: sz}
	}
	if v := a.filesTabView(ch); v != nil { // the Files & links tab (files_tab.go)
		atExact(gtx, body.Min, body.Size(), v.Layout)
		return layout.Dimensions{Size: sz}
	}
	if v := a.pinsTabView(ch); v != nil { // the Pins tab (pins_tab.go)
		atExact(gtx, body.Min, body.Size(), v.Layout)
		return layout.Dimensions{Size: sz}
	}
	if t, ok := a.selectedTab(ch); ok && isFolderTab(t) { // a bookmark folder with its FileDragDrop (drop_folder.go)
		atExact(gtx, body.Min, body.Size(), func(gtx layout.Context) layout.Dimensions {
			return a.layoutFolderTab(gtx, ch, t, a.primaryOrigin.Add(body.Min))
		})
		return layout.Dimensions{Size: sz}
	}
	cv := a.convoFor(ch, "")
	atExact(gtx, body.Min, body.Size(), func(gtx layout.Context) layout.Dimensions {
		mp := clsMessagePane.Enter(gtx, 0, 0)
		defer mp.Leave()
		return a.layoutConvo(gtx, cv, a.primaryOrigin.Add(body.Min))
	})
	return layout.Dimensions{Size: sz}
}

func (a *App) layoutChannelHeader(gtx layout.Context, ch string, conv *convInfo) layout.Dimensions {
	sz := gtx.Constraints.Max
	vh := clsViewHeader.Enter(gtx, 0, 0)
	defer vh.Leave()
	defer slackc.InspectArea(gtx, image.Rectangle{Max: sz}) // over what it draws (the inspect tool)
	if vh.Hidden() {
		return layout.Dimensions{Size: sz}
	}
	c := &a.th.C
	if vh.Has("background-color") { // a theme's .p-view_header background
		theme.Fill(gtx, image.Rectangle{Max: sz}, theme.Over(vh.Background(c.Bg), c.Bg))
	}
	h := sz.Y
	x := gtx.Dp(18) // Slack: 28px star button at +18, title icon at +54

	// FlexpaneBackButton while the split view has a back stack
	if a.pane == paneSplit {
		x = a.splitBackButton(gtx, x, h)
	}
	// Slack's header has no star (ViewHeaderEntitySectionSelector) and no
	// notifications bell for a channel the viewer isn't in: the preview's
	// title sits at +18 (C08E083LZ9A, 2026-11-08). A code channel shows
	// ViewHeaderCodeIcon where the star goes, member or not (#test).
	preview := conv != nil && conv.Preview
	switch {
	case conv != nil && conv.Code != nil:
		at(gtx, image.Pt(x, (h-gtx.Dp(28))/2), image.Pt(gtx.Dp(28), gtx.Dp(28)), a.codeHeaderTile)
		x += gtx.Dp(34) // title button at +52
	case !preview:
		a.layoutHeaderStar(gtx, ch, conv, image.Pt(x, (h-gtx.Dp(28))/2))
		x += gtx.Dp(34) // title button at +52
	}

	// right-side controls, laid out right-to-left first so the title can
	// ellipsize into the remaining space.
	right := sz.X - gtx.Dp(14)
	if a.pane == paneSplit { // the split view's close button ends the header
		right = a.splitCloseButton(gtx, right, h)
	} else if p := a.secChannelPane(ch); p != nil { // in the secondary column (secondary_channel.go)
		right = p.closeButton(gtx, right, h)
	}
	btn := gtx.Dp(28)
	y := (h - btn) / 2
	kebabX := 0
	actEnd := right
	acts := insHdrActions.Inspect(0) // the inspect tool's .p-view_header__actions
	// Slack's app DMs keep only the bell and the kebab: no search, Huddle
	// or member count.
	appDM := conv != nil && conv.Kind == "app"
	hdrBtns := []string{"kebab", "search", "bell"}
	switch {
	case appDM:
		hdrBtns = []string{"kebab", "bell"}
	case preview:
		hdrBtns = []string{"kebab", "search"}
	}
	// a narrow column moves buttons out (useActionsToMoveToMenu, split.go)
	// doesChannelSupportHuddles: no huddle button in a channel you're
	// previewing without huddle_join_from_preview (huddleui.SupportsHuddles)
	hdrBtns, hudBtn, narrow := a.headerFit(gtx, sz.X, conv, hdrBtns, !appDM && a.huddles().SupportsHuddles(ch))
	for _, k := range hdrBtns {
		k := k
		if k == "search" {
			// ViewHeaderSearch, a boundary a plugin may widen (HideResolved's
			// toggle before it): measured, then right-aligned
			call, d := measured(gtx, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints = layout.Constraints{Max: image.Pt(max(right-x, 0), btn)} // the room left, as the other boundaries
				acts := clsHdrActions.Enter(gtx, 0, 0)
				defer acts.Leave()
				return slackc.Component(gtx, "ViewHeaderSearch", hdrSearch{a: a, ch: ch, conv: conv, btn: btn}, hdrSearch.props, hdrSearch.layout)
			})
			right -= d.Size.X
			place(gtx, call, image.Pt(right, y+(btn-d.Size.Y)/2))
			if hdrSearchTap != nil {
				o := image.Pt(right, y+(btn-d.Size.Y)/2)
				hdrSearchTap(ch, image.Rectangle{Min: o, Max: o.Add(d.Size)}, hdrSearchDrawn)
			}
			right -= gtx.Dp(6)
			continue
		}
		right -= btn
		if k == "kebab" {
			kebabX = right
		}
		at(gtx, image.Pt(right, y), image.Pt(btn, btn), func(gtx layout.Context) layout.Dimensions {
			name := k
			if k == "bell" {
				name = a.headerBellIcon(ch, conv)
			}
			d := iconButton(gtx, a.clicks.get("hdr."+k), name, 28, 20, c.FgMuted, c.BgHover, 8)
			if k == "bell" {
				// NotificationsButton's Tooltip, below the button
				dm := conv != nil && (conv.Kind == "im" || conv.Kind == "app")
				muted := conv != nil && conv.Muted
				hov := a.clicks.get("hdr.bell").Hovered()
				var lines []popups.TipLine
				if hov {
					lines = popups.NotifyButtonTip(a, ch, dm, muted)
				}
				popups.TooltipLines(gtx, a.th, &a.hdrX().bellTip, hov, d.Size, popups.Below, lines)
			}
			return d
		})
		right -= gtx.Dp(6)
	}
	if clicked(a.clicks.get("hdr.kebab")) {
		// popups take window coordinates; the pointer is on the kebab (this
		// header is also drawn inside views' panes, where offsets differ)
		_ = kebabX
		// Slack opens it right-aligned 6px inside the kebab's right edge, its
		// top at y 74 (the header is always 40px down and its kebab sits 14px
		// from the pane's right edge, before the split view's close button).
		a.openChannelMenu(ch, image.Pt(a.headerEnd()-gtx.Dp(14)-gtx.Dp(6), gtx.Dp(theme.TopNavH)+gtx.Dp(34)))
	}
	if clicked(a.clicks.get("hdr.search")) {
		a.searchInChannel(ch) // Slack's searchInChannel: the ⌘F pane
	}
	if clicked(a.clicks.get("hdr.bell")) {
		a.openNotifPrefs(ch)
	}

	if hudBtn {
		// Huddle split button, 48×28: the start button (4px, the 20px
		// headphones, 4px) and the 20px caret; Slack 2026's --polish variant
		// has no outline, only hover fills. Slack puts the word "Huddle"
		// after the headphones only for people new to huddles
		// (isSelfUserNewToHuddles: first_login at most 5 days ago), at any
		// width. Clack doesn't fetch first_login, so it draws what every
		// older account sees. While a huddle is on, huddleui draws Slack's
		// live button: mint with faces, headphones and a bare count, or
		// solid jade with the leave headphones when you're in it.
		hud := a.huddles()
		hud.Seed()
		sw := gtx.Dp(28) // the start button
		hw := sw + gtx.Dp(20)
		live := hud.HeaderLive(ch)
		if live {
			hw = hud.HeaderPillWidth(gtx, a.th, ch)
		}
		right -= hw
		hudAt := image.Pt(right, y)
		hdrHuddleRect = image.Rectangle{Min: hudAt, Max: hudAt.Add(image.Pt(hw, btn))}
		hudOrg := a.hudOrigin[ch]
		if hudOrg == nil {
			if a.hudOrigin == nil {
				a.hudOrigin = map[string]*originTracker{}
			}
			hudOrg = &originTracker{}
			a.hudOrigin[ch] = hudOrg
		}
		caretX := sw // the caret's x in the button
		if live {
			caretX = hud.HeaderCaretX(gtx, a.th, ch)
			at(gtx, image.Pt(right, y), image.Pt(hw, btn), func(gtx layout.Context) layout.Dimensions {
				d := hud.HeaderPill(gtx, a.th, ch, btn)
				hudOrg.track(gtx, a)
				return d
			})
		} else {
			at(gtx, image.Pt(right, y), image.Pt(hw, btn), func(gtx layout.Context) layout.Dimensions {
				r := image.Rect(0, 0, hw, btn)
				at(gtx, image.Pt(0, 0), image.Pt(sw, btn), func(gtx layout.Context) layout.Dimensions {
					return clickArea(gtx, a.clicks.get("hdr.huddle"), func(gtx layout.Context, s image.Point, hov bool) {
						if hov {
							theme.RRect(gtx, image.Rectangle{Max: s}, gtx.Dp(8), c.BgHover)
						}
					}, func(gtx layout.Context) layout.Dimensions {
						at(gtx, image.Pt(gtx.Dp(4), (btn-gtx.Dp(20))/2), image.Pt(gtx.Dp(20), gtx.Dp(20)), func(gtx layout.Context) layout.Dimensions {
							return icons.Get("huddle")(gtx, 20, c.FgMuted)
						})
						return layout.Dimensions{Size: image.Pt(sw, btn)}
					})
				})
				hud.StartTip(gtx, a.th, ch, a.clicks.get("hdr.huddle").Hovered(), image.Pt(sw, btn))
				at(gtx, image.Pt(sw, 0), image.Pt(gtx.Dp(20), btn), func(gtx layout.Context) layout.Dimensions {
					return clickArea(gtx, a.clicks.get("hdr.huddlemore"), nil, func(gtx layout.Context) layout.Dimensions {
						at(gtx, image.Pt(0, (btn-gtx.Dp(20))/2), image.Pt(gtx.Dp(20), gtx.Dp(20)), func(gtx layout.Context) layout.Dimensions {
							return icons.Get("chevron-down")(gtx, 20, c.FgMuted) // Slack's caret-down glyph
						})
						return layout.Dimensions{Size: image.Pt(gtx.Dp(20), btn)}
					})
				})
				at(gtx, image.Pt(sw, 0), image.Pt(gtx.Dp(20), btn), func(gtx layout.Context) layout.Dimensions {
					hud.CaretTip(gtx, a.th, ch, a.clicks.get("hdr.huddlemore").Hovered(), image.Pt(gtx.Dp(20), btn))
					return layout.Dimensions{}
				})
				hudOrg.track(gtx, a)
				return layout.Dimensions{Size: r.Size()}
			})
		}
		if clicked(a.clicks.get("hdr.huddle")) {
			hud.Begin(ch, huddleui.EntryHeaderButton)
		}
		if clicked(a.clicks.get("hdr.huddlemore")) || hud.TakeCaret(ch) {
			// the pointer is on the caret, so the tracker knows the button's
			// window position (fallback: where it sits in the main pane)
			fb := image.Pt(a.paneRight()-(sz.X-hudAt.X), gtx.Dp(theme.TopNavH)+hudAt.Y)
			org := hudOrg.get(fb)
			caret := image.Rect(caretX, 0, caretX+gtx.Dp(20), btn).Add(org)
			a.openHuddleMenu(gtx, ch, caret)
		}
		right -= gtx.Dp(6)
	}

	// channel_header_with_agents: AgentCountButton between the avatar
	// stack and the huddle button (g2K5's action order; agent_count.go)
	if !appDM && a.showAgentCount(ch, conv) {
		call, d := measured(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(max(right-x, 0), btn)}
			return a.agentCountButton(gtx, ch, btn)
		})
		right -= d.Size.X
		place(gtx, call, image.Pt(right, y))
		if a.secChannelPane(ch) == nil { // the main pane's header ends at headerEnd
			wx := a.headerEnd() - (sz.X - right)
			a.agentCountRect = image.Rect(wx, gtx.Dp(theme.TopNavH)+y, wx+d.Size.X, gtx.Dp(theme.TopNavH)+y+d.Size.Y)
		}
		right -= gtx.Dp(6)
	}

	// member facepile (up to 3 avatars, 20px, overlapped) + count: Slack's
	// BaseAvatarStack, whose width a plugin may change (HumanCount).
	if conv != nil && conv.Kind != "im" && !appDM && conv.NumMembers > 0 {
		call, d := measured(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(max(right-x, 0), btn)}
			hook := clsAutoclogHook.Enter(gtx, 0, 0) // AutoClog's div.p-autoclog__hook
			defer hook.Leave()
			return slackc.Component(gtx, "BaseAvatarStack", hdrStack{a: a, ch: ch, conv: conv, btn: btn}, hdrStack.props, hdrStack.layout)
		})
		right -= d.Size.X
		place(gtx, call, image.Pt(right, y+(btn-d.Size.Y)/2))
		if hdrStackTap != nil {
			o := image.Pt(right, y+(btn-d.Size.Y)/2)
			hdrStackTap(ch, image.Rectangle{Min: o, Max: o.Add(d.Size)}, hdrStackDrawn)
		}
		if clicked(a.clicks.get("hdr.members")) {
			a.OpenDetails(ch)
		}
		if d.Size.X > 0 {
			right -= gtx.Dp(6)
		}
	}
	acts.EndAt(gtx, image.Rect(min(right+gtx.Dp(6), actEnd), 0, actEnd, h))

	// a group DM's title is MPDMTitle (channel_mpdm.go)
	if conv != nil && conv.Kind == "mpim" {
		tw := a.layoutMpdmTitle(gtx, ch, conv, x, max(right-x-gtx.Dp(16), 0), h)
		if clicked(a.clicks.get("hdr.title")) {
			a.OpenDetails(ch)
		}
		a.headerTitleMenu(gtx, ch, image.Rect(x, (h-gtx.Dp(32))/2, x+tw, (h+gtx.Dp(32))/2))
		x += tw + gtx.Dp(16)
		a.layoutHeaderTopicSlot(gtx, ch, conv, sz.X, x, right, h)
		return layout.Dimensions{Size: sz}
	}

	// title: icon + name 18px/900, clickable → details.
	// Slack's InlineChannelIcon (client-boot IVwK → jbvY) draws bold
	// channel-filled for public channel headers and lock-filled for private.
	name := a.convTitle(conv, ch)
	icon := "hash-filled"
	if conv != nil {
		switch conv.Kind {
		case "private":
			icon = "lock-filled"
		case "im", "app":
			icon = ""
		}
	}
	// under 600px Slack hides the topic (@container
	// .p-view_header__topic_container): the title runs to the actions
	tgap := gtx.Dp(16)
	if narrow {
		tgap = gtx.Dp(4)
	}
	avail := right - x - tgap
	nw := a.th.Measure(gtx, 18, theme.Black, name)
	// Slack (measured): button padding 2px 4px, 18px icon, name 20px after
	// it, no chevron, title min-width 88px; the topic starts 16px after.
	iconW := 0
	if icon != "" {
		iconW = gtx.Dp(20)
	} else if conv != nil {
		iconW = gtx.Dp(28)
	}
	titleW := max(iconW+nw, gtx.Dp(88)) + gtx.Dp(8)
	if titleW > avail {
		// the title's column shrinks (.p-view_header__text: flex 1 1 0,
		// min-width 0) but the button keeps its min-width 96: in a narrow
		// column it runs under the actions, whose opaque background
		// (.p-view_header__actions, --dt_color-base-pry) covers the rest
		fit := max(avail, gtx.Dp(88)+gtx.Dp(8))
		nw -= titleW - fit
		titleW = fit
	}
	if nw < 0 {
		nw = 0
	}
	actL := right + gtx.Dp(6) // the actions' left edge: the title shows up to it
	tcl := clip.Rect{Max: image.Pt(actL, h)}.Push(gtx.Ops)
	at(gtx, image.Pt(x, (h-gtx.Dp(32))/2), image.Pt(titleW, gtx.Dp(32)), func(gtx layout.Context) layout.Dimensions {
		defer insHdrTitle.Inspect(0).End(gtx, image.Pt(titleW, gtx.Dp(32)))
		return clickArea(gtx, a.clicks.get("hdr.title"), func(gtx layout.Context, s image.Point, hov bool) {
			if hov {
				theme.RRect(gtx, image.Rectangle{Max: s}, gtx.Dp(6), c.BgHover)
			}
		}, func(gtx layout.Context) layout.Dimensions {
			th := gtx.Dp(32)
			ix := gtx.Dp(4)
			if icon != "" {
				at(gtx, image.Pt(ix, (th-gtx.Dp(18))/2), image.Pt(gtx.Dp(18), gtx.Dp(18)), func(gtx layout.Context) layout.Dimensions {
					defer insHdrIcon.Inspect(0).End(gtx, image.Pt(gtx.Dp(18), gtx.Dp(18)))
					return icons.Get(icon)(gtx, 18, c.Fg)
				})
			} else if conv != nil {
				at(gtx, image.Pt(ix, (th-gtx.Dp(24))/2), image.Pt(gtx.Dp(24), gtx.Dp(24)), func(gtx layout.Context) layout.Dimensions {
					return a.avatar(gtx, conv.Avatar, conv.Name, gtx.Dp(24), gtx.Dp(6))
				})
			}
			at(gtx, image.Pt(ix+iconW, 0), image.Pt(nw, th), func(gtx layout.Context) layout.Dimensions {
				defer insHdrName.Inspect(0).End(gtx, image.Pt(nw, th))
				return vcenter(gtx, th, func(gtx layout.Context) layout.Dimensions {
					return a.th.Label(gtx, 18, theme.Black, c.Fg, name)
				})
			})
			return layout.Dimensions{Size: image.Pt(titleW, th)}
		})
	})
	tcl.Pop()
	if clicked(a.clicks.get("hdr.title")) {
		a.OpenDetails(ch)
	}
	a.headerTitleMenu(gtx, ch, image.Rect(x, (h-gtx.Dp(32))/2, max(x, min(x+titleW, actL)), (h+gtx.Dp(32))/2))
	x += titleW + gtx.Dp(16)

	a.layoutHeaderTopicSlot(gtx, ch, conv, sz.X, x, right, h)
	return layout.Dimensions{Size: sz}
}

// layoutHeaderTopicSlot fills the space between the title (ending at x)
// and the right-side controls (from right): the topic (13px muted), or a
// named group DM's member names; nothing in a header under 600px
// (@container (width < 600px)).
func (a *App) layoutHeaderTopicSlot(gtx layout.Context, ch string, conv *convInfo, headerW, x, right, h int) {
	if conv == nil || headerW < gtx.Dp(600) || right-x <= gtx.Dp(40) {
		return
	}
	r := image.Rect(x, 0, right-gtx.Dp(12), h)
	if conv.Topic != "" {
		a.layoutHeaderTopic(gtx, ch, conv, r, headerW)
		return
	}
	if conv.Kind == "mpim" { // ViewHeaderTopic: a named group DM without a topic
		if c := a.Core(); c != nil {
			if _, named := c.MpdmCustomName(ch); named {
				a.layoutMpdmSubtitle(gtx, conv, r)
			}
		}
	}
}

// headerBellIcon is the bell's glyph (NotificationsControl, source
// channel_header, boot-shared vpVS): n9iP Nl of the calculated desktop
// setting, the ringing bell for All new posts and notifications-off when
// muted; 1:1 DMs show notifications / notifications-off.
func (a *App) headerBellIcon(ch string, conv *convInfo) string {
	muted := conv != nil && conv.Muted
	if conv != nil && (conv.Kind == "im" || conv.Kind == "app") {
		return popups.NotifyIcon("", muted)
	}
	return popups.ChannelNotifyIcon(a, ch, muted)
}

// canSetTopic is canUserSetTopicForChannelWithReasonById (boot-shared
// iJOl, core.CanSetTopic): outside 1:1 DMs only permissions/info's
// SET_CHANNEL_TOPIC grant. A preview or a code channel never offers it.
func (a *App) canSetTopic(ch string, conv *convInfo) bool {
	if conv == nil || conv.Archived || conv.Preview || conv.Code != nil {
		return false
	}
	c := a.Core()
	return c != nil && c.CanSetTopic(ch)
}

// layoutHeaderTopic is Slack's ViewHeaderTopic / ModelInfoTopic
// (view-header chunk W58+): the topic, one 13px line ellipsized in r,
// is a button that opens openChannelTopicDialog unless the topic is read
// only, and an "Edit" link (aria-label "Edit channel topic", "Edit topic"
// in DMs; .p-classic_nav__model__title__info__topic__edit: link blue,
// 8px after the topic, underlined on its own hover) shows while the
// pointer is over the topic container. A topic too wide for the header
// is --truncated (channel_topic.go): capped at min(70%, 540px), and
// hovering it opens the card with the whole topic.
func (a *App) layoutHeaderTopic(gtx layout.Context, ch string, conv *convInfo, r image.Rectangle, contentW int) {
	hdrTopicRect = r
	c := &a.th.C
	h := r.Dy()
	editable := a.canSetTopic(ch, conv)
	editW := 0
	if editable {
		editW = a.th.Measure(gtx, 13, theme.Regular, "Edit")
	}
	avail := r.Dx()
	full := a.headerTopicWidth(gtx, conv)
	truncated := topicTruncated(gtx, full, avail, editW)
	tw := topicButtonWidth(gtx, full, avail, truncated)
	if editable && tw+gtx.Dp(8)+editW > avail {
		tw = avail - gtx.Dp(8) - editW
	}
	if tw <= 0 {
		return
	}
	hdrTopicTruncated, hdrTopicCardShown = truncated, false
	hov := a.clicks.get("hdr.topicbox")
	btn := a.clicks.get("hdr.topic")
	card := a.clicks.get("hdr.topiccard")
	showCard := truncated && (btn.Hovered() || card.Hovered())
	at(gtx, r.Min, r.Size(), func(gtx layout.Context) layout.Dimensions {
		defer insHdrTopic.Inspect(0).End(gtx, r.Size())
		return hov.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			at(gtx, image.Point{}, image.Pt(tw, h), func(gtx layout.Context) layout.Dimensions {
				draw := func(gtx layout.Context) layout.Dimensions {
					if showCard { // the line becomes the card (layoutTopicCard)
						return layout.Dimensions{Size: image.Pt(tw, h)}
					}
					spans := a.topicSpans(conv)
					if len(spans) == 0 {
						return vcenter(gtx, h, func(gtx layout.Context) layout.Dimensions {
							return a.th.Layout(gtx, theme.TextStyle{Size: 13, Weight: theme.Regular, Color: c.FgMuted, MaxLines: 1, Wrap: text.WrapGraphemes}, oneLine(conv.Topic))
						})
					}
					return a.inlineSpansEmoji(gtx, spans, 13, topicEmojiSize(gtx), c.FgMuted, h)
				}
				if !editable { // a read-only topic is still the hover card's button
					return btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						draw(gtx)
						return layout.Dimensions{Size: image.Pt(tw, h)}
					})
				}
				return clickArea(gtx, btn, nil, func(gtx layout.Context) layout.Dimensions {
					draw(gtx)
					return layout.Dimensions{Size: image.Pt(tw, h)}
				})
			})
			if editable && (hov.Hovered() || card.Hovered()) {
				at(gtx, image.Pt(tw+gtx.Dp(8), 0), image.Pt(editW, h), func(gtx layout.Context) layout.Dimensions {
					return clickArea(gtx, a.clicks.get("hdr.topicedit"), func(gtx layout.Context, s image.Point, over bool) {
						if over { // :hover text-decoration underline
							y := h/2 + gtx.Dp(7)
							theme.Fill(gtx, image.Rect(0, y, s.X, y+max(1, gtx.Dp(1))), c.Link)
						}
					}, func(gtx layout.Context) layout.Dimensions {
						return vcenter(gtx, h, func(gtx layout.Context) layout.Dimensions {
							return a.th.Label(gtx, 13, theme.Regular, c.Link, "Edit")
						})
					})
				})
			}
			return layout.Dimensions{Size: r.Size()}
		})
	})
	if showCard {
		lineTop := (h - gtx.Sp(18)) / 2
		a.layoutTopicCard(gtx, ch, conv, r.Min.Add(image.Pt(0, lineTop)), topicCardWidth(gtx, tw, contentW), editable)
	}
	if clicked(a.clicks.get("hdr.topic")) || clicked(a.clicks.get("hdr.topicedit")) {
		a.openTopicDialog(ch, conv)
	}
}

// hdrHuddleRect is the last header Huddle button, in the pane's
// coordinates (tests).
var hdrHuddleRect image.Rectangle

// hdrTopicRect is the last header topic box, in the pane's coordinates
// (tests hover it); hdrTopicTruncated whether that topic was --truncated
// and hdrTopicCardShown whether its hover card was drawn.
var (
	hdrTopicRect      image.Rectangle
	hdrTopicTruncated bool
	hdrTopicCardShown bool
)

// topicEmojiSize is the header topic's emoji box: ModelInfoTopic formats
// the topic with emojiSize SMALL, .c-emoji__small's 16px.
func topicEmojiSize(gtx layout.Context) int { return gtx.Dp(16) }

// headerTopicWidth is the topic line's natural width.
func (a *App) headerTopicWidth(gtx layout.Context, conv *convInfo) int {
	spans := a.topicSpans(conv)
	if len(spans) == 0 {
		return a.th.Measure(gtx, 13, theme.Regular, oneLine(conv.Topic))
	}
	w := 0
	es := topicEmojiSize(gtx)
	for _, s := range spans {
		if s.Kind == richtext.Break {
			break
		}
		if s.Kind == richtext.Emoji {
			u := a.spanEmojiURL(&s)
			if u != "" {
				w += es
				continue
			}
		}
		wt := theme.Bold
		if s.Style&richtext.Bold == 0 {
			wt = theme.Regular
		}
		w += a.th.Measure(gtx, 13, wt, strings.ReplaceAll(s.Text, "\n", " "))
	}
	return w
}

// openTopicDialog is openChannelTopicDialog: Slack's "Edit topic".
func (a *App) openTopicDialog(ch string, conv *convInfo) {
	if a.Core() == nil || conv == nil {
		return
	}
	name := a.convTitle(conv, ch)
	if conv.Kind == "channel" || conv.Kind == "private" {
		name = "#" + conv.Name
	}
	a.ShowOverlay(popups.NewTopicDialog(a, ch, conv.Kind, name, conv.Topic, func(text, ph string) popups.TopicInput {
		return composer.NewTextyInput(a, text, ph, 250) // useChannelTopicInput's maxLength
	}))
}

// inlineSpans draws rich spans on one line (topic, previews): text, links
// and mentions as labels, emoji as images; ellipsized at the max width.
// Emoji take no margin (Slack's .c-emoji is its size), so tiles touch.
func (a *App) inlineSpans(gtx layout.Context, spans []richtext.Span, size unit.Sp, col color.NRGBA, h int) layout.Dimensions {
	return a.inlineSpansEmoji(gtx, spans, size, gtx.Sp(size*18/13), col, h)
}

// inlineSpansEmoji is inlineSpans with es px emoji.
func (a *App) inlineSpansEmoji(gtx layout.Context, spans []richtext.Span, size unit.Sp, es int, col color.NRGBA, h int) layout.Dimensions {
	maxW := gtx.Constraints.Max.X
	x := 0
	ell := a.th.Measure(gtx, size, theme.Regular, "…")
	for _, s := range spans {
		if s.Kind == richtext.Break {
			break
		}
		if s.Kind == richtext.Emoji {
			u := a.spanEmojiURL(&s)
			if u != "" {
				if x+es > maxW {
					break
				}
				at(gtx, image.Pt(x, (h-es)/2), image.Pt(es, es), func(gtx layout.Context) layout.Dimensions {
					if img, ok := a.images.Get(u, es); ok {
						return theme.Image(gtx, img, image.Pt(es, es), 0)
					}
					return layout.Dimensions{Size: image.Pt(es, es)}
				})
				x += es
				continue
			}
		}
		txt := strings.ReplaceAll(s.Text, "\n", " ")
		if i := strings.IndexByte(txt, '\n'); i >= 0 {
			txt = txt[:i]
		}
		if txt == "" {
			continue
		}
		w := theme.Bold
		if s.Style&richtext.Bold == 0 {
			w = theme.Regular
		}
		fg := col
		switch s.Kind {
		case richtext.Link, richtext.User, richtext.Channel, richtext.Usergroup, richtext.Broadcast:
			fg = a.th.C.Link
		}
		tw := a.th.Measure(gtx, size, w, txt)
		trunc := x+tw > maxW
		if trunc {
			tw = maxW - x - ell
			if tw <= 0 {
				break
			}
		}
		at(gtx, image.Pt(x, 0), image.Pt(tw+ell, h), func(gtx layout.Context) layout.Dimensions {
			return vcenter(gtx, h, func(gtx layout.Context) layout.Dimensions {
				return a.th.Layout(gtx, theme.TextStyle{Size: size, Weight: w, Italic: s.Style&richtext.Italic != 0, Color: fg, MaxLines: 1, Wrap: text.WrapGraphemes}, txt)
			})
		})
		x += tw
		if trunc {
			break
		}
	}
	return layout.Dimensions{Size: image.Pt(maxW, h)}
}

func oneLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i] + " …"
	}
	return s
}

type chTab struct {
	key, label, icon string
	typ              string // Slack's tab type (core.Tab.Type): files, canvas, list, …
	fileID           string
	folder           string // a folder tab's data.folder_bookmark_id
	appID            string // the tab's data.app_id (the Channel Expert's folder)
	unread           bool   // Slack's blue dot on the tab icon (unopened canvas)
	// a list tab's default view (core.Tab DefaultView) and its name;
	// labeled when the tab has a label of its own (useTabLabel then shows
	// it, no view name)
	defaultView, viewName string
	labeled               bool
	rawLabel              string // the tab's own label (core.Tab.Label; "" none)
	// spans is the label with its :emoji: codes resolved (Slack draws a
	// canvas tab's title through its Emoji text renderer), bold; nil for a
	// label without emoji.
	spans []richtext.Span
	// doc: Slack draws the tab as a document label (a file tab without a
	// label of its own: tab_emoji_icon.go), its icon in a 20px box;
	// emojiIcon is then the title's leading emoji's image, which replaces
	// the type icon ("" none).
	doc       bool
	emojiIcon string
}

// withListViewName is useTabLabel (boot-shared 83sY) under
// list_channel_tab_show_view_name_fe: a list tab without a label of its
// own whose default view (listsChannelTabDefaultRefineViewId) is one of
// the list's views reads "<list title>: <view name>".
func withListViewName(t chTab) chTab {
	if t.icon != "list-tab" || t.labeled || t.viewName == "" {
		return t
	}
	suffix := ": " + t.viewName
	t.label += suffix
	if t.spans != nil {
		t.spans = append(append([]richtext.Span(nil), t.spans...), richtext.Span{Text: suffix, Style: richtext.Bold})
	}
	return t
}

// tabSpans is a tab's label spans: an unlabeled canvas tab's title_blocks
// (core.Tab.TitleSpans) drawn as Slack's tab draws them, else the label
// with its :emoji: resolved (tabLabelSpans).
func tabSpans(t core.Tab, label string, emoji func(name string) (url, text string, ok bool)) []richtext.Span {
	if len(t.TitleSpans) > 0 {
		return tabTitleSpansEmoji(t.TitleSpans, emoji)
	}
	return tabLabelSpans(label, emoji)
}

// resolveEmoji gives the emoji in sp that have no image yet (a title
// converted before the store could name them: richtext.TitleBlocks keeps
// them as Emoji spans without a URL) the store's image, as Slack's Emoji
// component reads the emoji store on every render; sp is copied only when
// one changes.
func resolveEmoji(sp []richtext.Span, emoji func(name string) (url, text string, ok bool)) []richtext.Span {
	if emoji == nil {
		return sp
	}
	var out []richtext.Span
	for i, s := range sp {
		if !s.KeptEmoji() {
			continue
		}
		if u, _, ok := emoji(s.ID); ok && u != "" {
			if out == nil {
				out = append([]richtext.Span(nil), sp...)
			}
			out[i].URL = u
		}
	}
	if out == nil {
		return sp
	}
	return out
}

// tabTitleSpans is a canvas title's spans in the tab bar: bold, and every
// mention or link plain text in the tab's colour. Slack renders the title
// blocks with noInlineLinks (QuipTitleParsedId), so BaseMrkdwnChannel and
// the member slugs draw an unlinked c-member_slug, which
// .p-quip_title__blocks_simple gives color: inherit and no background.
// Emoji stay images; the rest stops at the first line break.
func tabTitleSpans(in []richtext.Span) []richtext.Span { return tabTitleSpansEmoji(in, nil) }

// tabTitleSpansEmoji is tabTitleSpans with the title's emoji that had no
// image when it was converted resolved through emoji (resolveEmoji); one
// the store still can't name reads as its ":name:".
func tabTitleSpansEmoji(in []richtext.Span, emoji func(name string) (url, text string, ok bool)) []richtext.Span {
	in = resolveEmoji(in, emoji)
	out := make([]richtext.Span, 0, len(in))
	for _, s := range in {
		if s.Kind == richtext.Break {
			break
		}
		if s.Kind == richtext.Emoji && s.URL != "" {
			out = append(out, s)
			continue
		}
		if s.Text == "" {
			continue
		}
		if n := len(out); n > 0 && out[n-1].Kind == richtext.Text && out[n-1].Style == s.Style|richtext.Bold {
			out[n-1].Text += s.Text
			continue
		}
		out = append(out, richtext.Span{Kind: richtext.Text, Text: s.Text, Style: s.Style | richtext.Bold})
	}
	return out
}

// tabLabelSpans resolves a tab label's :emoji: codes to emoji spans, as
// Slack's tab label does; nil when the label has none that resolve.
func tabLabelSpans(label string, emoji func(name string) (url, text string, ok bool)) []richtext.Span {
	if strings.Count(label, ":") < 2 || emoji == nil {
		return nil
	}
	var out []richtext.Span
	found := false
	text := func(t string) {
		if t == "" {
			return
		}
		if n := len(out); n > 0 && out[n-1].Kind == richtext.Text {
			out[n-1].Text += t
			return
		}
		out = append(out, richtext.Span{Kind: richtext.Text, Text: t, Style: richtext.Bold})
	}
	rest := label
	for {
		i := strings.IndexByte(rest, ':')
		if i < 0 {
			break
		}
		j := strings.IndexByte(rest[i+1:], ':')
		if j < 0 {
			break
		}
		name := rest[i+1 : i+1+j]
		if name == "" || strings.ContainsAny(name, " \t") {
			text(rest[:i+1])
			rest = rest[i+1:]
			continue
		}
		url, uni, ok := emoji(name)
		if !ok || (url == "" && uni == "") {
			text(rest[:i+1])
			rest = rest[i+1:]
			continue
		}
		text(rest[:i])
		found = true
		if url != "" {
			out = append(out, richtext.Span{Kind: richtext.Emoji, Text: ":" + name + ":", URL: url})
		} else {
			text(uni)
		}
		rest = rest[i+2+j:]
	}
	text(rest)
	if !found {
		return nil
	}
	return out
}

// spansWidth is inlineSpans' width for spans at size (emoji at 18/13 of
// the text size, with no gap).
func (a *App) spansWidth(gtx layout.Context, spans []richtext.Span, size unit.Sp) int {
	return a.spansWidthEmoji(gtx, spans, size, gtx.Sp(size*18/13))
}

// spansWidthEmoji is spansWidth with es px emoji.
func (a *App) spansWidthEmoji(gtx layout.Context, spans []richtext.Span, size unit.Sp, es int) int {
	w := 0
	for _, s := range spans {
		if s.Kind == richtext.Emoji {
			u := a.spanEmojiURL(&s)
			if u != "" {
				w += es
				continue
			}
		}
		wt := theme.Regular
		if s.Style&richtext.Bold != 0 {
			wt = theme.Bold
		}
		w += a.th.Measure(gtx, size, wt, s.Text)
	}
	return w
}

func (a *App) channelTabs(ch string) []chTab {
	tabs := []chTab{{key: "messages", label: "Messages", icon: "threads"}}
	if a.data != nil {
		tabs = append(tabs, a.data.tabs(ch)...)
	}
	if a.shouldShowAddCanvasTab(ch, tabs) {
		add := chTab{key: "tab:channel_canvas", label: "Add canvas", icon: "add-channel-canvas", typ: "channel_canvas"}
		tabs = append(tabs[:1], append([]chTab{add}, tabs[1:]...)...)
	}
	return tabs
}

// shouldShowAddCanvasTab mirrors Slack's makeChannelTabsSelector
// (client-boot): a regular non-preview, non-archived, non-code channel
// without an existing canvas tab shows the default "Add canvas" tab right
// after Messages unless properties.tabs/tabz explicitly disabled
// channel_canvas (or hide_add_canvas_tab_after_tab_creation is treatment
// and another tab already exists).
func (a *App) shouldShowAddCanvasTab(ch string, tabs []chTab) bool {
	if a.data == nil || !a.data.tabsDone[ch] {
		return false
	}
	conv := a.model().conv(ch)
	if conv == nil || conv.Preview || conv.Archived || conv.Code != nil || conv.Kind == "app" {
		return false
	}
	c := a.Core()
	if c == nil || c.Experiment("canvas_read_only_role") == "on" {
		return false
	}
	if c.AddCanvasTabDisabled(ch) {
		return false
	}
	for _, t := range tabs {
		if t.typ == "canvas" || t.typ == "channel_canvas" {
			return false
		}
	}
	if c.Experiment("hide_add_canvas_tab_after_tab_creation") == "treatment" && len(tabs) > 1 {
		return false
	}
	return true
}

func (a *App) layoutChannelTabs(gtx layout.Context, ch string) layout.Dimensions {
	sz := gtx.Constraints.Max
	defer insTabMenu.Inspect(0).End(gtx, sz) // the inspect tool's tab bar
	c := &a.th.C
	x := gtx.Dp(16)
	viewNames := a.Core() != nil && a.Core().Experiment("list_channel_tab_show_view_name_fe") == "on"
	all := a.channelTabs(ch)
	if id := a.takeTabLink(ch, all); id >= 0 && (all[id].key == "messages" || bodyTab(all[id])) { // a tab permalink (files_tab.go)
		a.selectChannelTab(ch, id, all[id])
	}
	cur := a.chTab[ch]
	a.publishTabView(ch, all, cur)
	canEdit := a.Core() != nil && a.Core().CanEditTabs(ch)
	if ci := a.model().conv(ch); ci != nil && ci.Preview {
		canEdit = false
	}
	a.tabDragEvents(gtx, ch, canEdit) // tab_drag.go: last frame's tab rects
	drag := a.tabDrag()
	rects := make([]tabRect, 0, len(all))
	dropAt, dropOK := a.dragTarget(drag) // last frame's rects: the folder centre's fill goes under its tab
	ws := make([]int, len(all))
	lws := make([]int, len(all))
	for i := range all {
		t := &all[i]
		t.label = i18n.T("tabbed-channel", t.label) // the standard tabs are Slack's; a bookmark's own name misses and stays
		if viewNames {
			*t = withListViewName(*t)
		}
		lws[i] = a.tabLabelWidth(gtx, *t)
		ws[i] = tabWidth(gtx, *t, lws[i])
	}
	// measureVisibleTabs: all of them, or those 80px clear of the bar's
	// end, then the More tab (channel_tabs_more.go)
	last := tabsLastVisible(ws, x, gtx.Dp(4), sz.X-gtx.Dp(48), gtx.Dp(tabsOverflowReserve))
	for i, t := range all {
		i, t := i, t
		if i > last {
			break
		}
		lw, w := lws[i], ws[i]
		btn := a.clicks.get("tab." + ch + "." + t.key)
		id := tabID(t)
		rects = append(rects, tabRect{key: t.key, id: id, typ: t.typ, label: t.label, fileID: t.fileID, folder: t.folder, idx: i,
			r: image.Rect(x, 0, x+w, sz.Y), drag: canEdit && t.key != "messages" && core.DraggableTab(id, t.typ)})
		source := drag.dragging && drag.src.key == t.key
		if dropOK && !dropAt.inMenu && dropAt.key == t.key && dropAt.typ == "folder" && drag.posOf(dropAt) == "center" {
			a.fillDropTarget(gtx, image.Rect(x, 0, x+w, sz.Y), 0xff) // .channel_tab_folder_hovered
		}
		var fade paint.OpacityStack
		if source {
			fade = paint.PushOpacity(gtx.Ops, .5) // channel_tab_is_dragging
		}
		at(gtx, image.Pt(x, 0), image.Pt(w, sz.Y), func(gtx layout.Context) layout.Dimensions {
			defer insTab.Inspect(insMod(i == cur)).End(gtx, image.Pt(w, sz.Y))
			return clickArea(gtx, btn, func(gtx layout.Context, s image.Point, hov bool) {
				if hov && i != cur {
					theme.RRect(gtx, image.Rect(0, gtx.Dp(5), s.X, s.Y-gtx.Dp(5)), gtx.Dp(6), c.BgHover)
				}
				if i == cur {
					theme.Fill(gtx, image.Rect(0, s.Y-gtx.Dp(2), s.X, s.Y), c.Accent)
				}
			}, func(gtx layout.Context) layout.Dimensions {
				a.tabContent(gtx, t, lw, sz.Y, i == cur)
				return layout.Dimensions{Size: image.Pt(w, sz.Y)}
			})
		})
		if source {
			fade.Pop()
		}
		if clicked(btn) && !drag.swallow { // a drop isn't a click
			a.selectChannelTab(ch, i, t)
		}
		a.tabCtx(gtx, ch, t, image.Rect(x, 0, x+w, sz.Y)) // the tab's right-click menu (files_tab_more.go)
		x += w + gtx.Dp(4)
	}
	if n := len(rects); n > 0 {
		rects[n-1].last = true
	}
	drag.rects, drag.all, drag.last, drag.cur = rects, all, last, cur
	drag.more = image.Rectangle{}
	if last < len(all)-1 {
		mr := image.Rect(x, 0, x+a.tabsMoreWidth(gtx), sz.Y)
		drag.more = mr
		if drag.overMore() { // draggable_overflow_menu_hovered: base-ter, radius 4 4 1 1
			a.fillDropTarget(gtx, mr, 0xff)
		}
		x += a.layoutTabsMore(gtx, ch, all, last, cur, x, sz) + gtx.Dp(4)
	} else {
		a.tabsMoreFor(ch).hidden = nil
	}
	a.tabDragOverlay(gtx, sz)
	if ci := a.model().conv(ch); ci != nil && ci.Preview {
		return layout.Dimensions{Size: sz} // Slack: no "+" (add a tab) for a channel you aren't in
	}
	at(gtx, image.Pt(x+gtx.Dp(4), (sz.Y-gtx.Dp(28))/2), image.Pt(gtx.Dp(28), gtx.Dp(28)), func(gtx layout.Context) layout.Dimensions {
		return iconButton(gtx, a.clicks.get("tab.add"), "plus", 28, 18, c.FgMuted, c.BgHover, 6)
	})
	if clicked(a.clicks.get("tab.add")) {
		a.addTabMenu(ch) // mount_features_canvas.go
	}
	return layout.Dimensions{Size: sz}
}

// tabContent is a tab's icon (filled when active), unread dot and label
// (lw wide), h tall.
func (a *App) tabContent(gtx layout.Context, t chTab, lw, h int, active bool) {
	c := &a.th.C
	col := c.FgMuted
	if active {
		col = c.Fg
		if a.th.Dark {
			col = color.NRGBA{R: 0xf8, G: 0xf8, B: 0xf8, A: 0xff} // Slack: --dt_color-content-pry
		}
	}
	icon := t.icon
	if t.key == "messages" && active {
		icon = "messages-filled" // Slack fills the active Messages bubble
	} else if active && icons.Has(icon+"-filled") {
		icon += "-filled" // and the active Home (app DMs) etc.
	}
	box := image.Pt(gtx.Dp(tabIconBox(t)), gtx.Dp(16)) // c-file_entity__icon: 20 wide in a document label
	at(gtx, image.Pt(gtx.Dp(8), (h-gtx.Dp(16))/2), box, func(gtx layout.Context) layout.Dimensions {
		defer insTabIcon.Inspect(0).End(gtx, box)
		if t.emojiIcon != "" { // c-file_entity_emoji_container: the 16px emoji at the box's left
			es := gtx.Dp(16)
			if img, ok := a.images.Get(t.emojiIcon, es); ok {
				theme.Image(gtx, img, image.Pt(es, es), 0)
			}
			return layout.Dimensions{Size: box}
		}
		return icons.Get(icon)(gtx, 16, col)
	})
	if t.unread {
		// Slack's p-channel_tab_unread_badge: 12px, 2px ring in the
		// header background around the blue dot, on the icon's corner.
		ctr := image.Pt(gtx.Dp(8+16-2), (h-gtx.Dp(16))/2+gtx.Dp(2))
		theme.Circle(gtx, ctr, gtx.Dp(12), c.Bg)
		theme.Circle(gtx, ctr, gtx.Dp(8), c.Link)
	}
	at(gtx, image.Pt(gtx.Dp(8+tabIconBox(t)+4), 0), image.Pt(lw+2, h), func(gtx layout.Context) layout.Dimensions {
		defer insTabLabel.Inspect(0).End(gtx, image.Pt(lw+2, h)) // the tab's title, for the inspect tool
		if t.spans != nil {
			es := tabLabelEmoji(gtx, t)
			return a.inlineSpansEmoji(gtx, a.fitTabSpans(gtx, t.spans, es, lw+2), 13, es, col, h)
		}
		return vcenter(gtx, h, func(gtx layout.Context) layout.Dimensions {
			// cut at a character, not a word (text-overflow: ellipsis)
			return a.th.Layout(gtx, theme.TextStyle{Size: 13, Weight: theme.Bold, Color: col, MaxLines: 1, Wrap: text.WrapGraphemes}, t.label)
		})
	})
}

// tabIconBox is a tab's icon box width: the 16px icon, or a document
// label's 20px c-file_entity__icon.
func tabIconBox(t chTab) unit.Dp {
	if t.doc {
		return 20
	}
	return 16
}

// tabLabelEmoji is the px size of the emoji in a tab's 13px label: 16 in
// a document label (.channel_tab_document_label__xSKTO
// .c-file_entity__text .c-emoji), else inlineSpans' 18/13 of the text.
func tabLabelEmoji(gtx layout.Context, t chTab) int {
	if t.doc {
		return gtx.Dp(16)
	}
	return gtx.Sp(18)
}

// channelTabMaxW is the widest a channel tab gets, padding and icon
// included (.channel_tab_label, .channel_tab_document_label: max-width
// 200px); a longer label ends in "…".
const channelTabMaxW = unit.Dp(200)

// tabLabelWidth is the width a tab's label is drawn in: its own (its spans
// when it has some), up to what channelTabMaxW leaves it.
func (a *App) tabLabelWidth(gtx layout.Context, t chTab) int {
	var w int
	if t.spans != nil {
		w = a.spansWidthEmoji(gtx, t.spans, 13, tabLabelEmoji(gtx, t))
	} else {
		w = a.th.Measure(gtx, 13, theme.Bold, t.label)
	}
	return min(w, gtx.Dp(channelTabMaxW)-tabWidth(gtx, t, 0))
}

// fitTabSpans readies a label too wide for maxW for inlineSpansEmoji, which
// ellipsizes a text span it can cut but not a label that runs out on an
// emoji or with no room left for the "…": there the "…" takes the place of
// what doesn't fit.
func (a *App) fitTabSpans(gtx layout.Context, spans []richtext.Span, es, maxW int) []richtext.Span {
	if a.spansWidthEmoji(gtx, spans, 13, es) <= maxW {
		return spans
	}
	ell := a.th.Measure(gtx, 13, theme.Bold, "…")
	x := 0
	for i, s := range spans {
		w := a.spansWidthEmoji(gtx, spans[i:i+1], 13, es)
		if x+w <= maxW-ell {
			x += w
			continue
		}
		emoji := s.Kind == richtext.Emoji && a.spanEmojiURL(&s) != ""
		if !emoji && x+w > maxW && x < maxW-ell {
			return spans[:i+1] // inlineSpansEmoji cuts this one
		}
		out := append([]richtext.Span(nil), spans[:i]...)
		if !emoji {
			r := []rune(s.Text)
			for len(r) > 0 {
				s.Text = string(r)
				if x+a.spansWidthEmoji(gtx, []richtext.Span{s}, 13, es) <= maxW-ell {
					out = append(out, s)
					break
				}
				r = r[:len(r)-1]
			}
		}
		return append(out, richtext.Span{Kind: richtext.Text, Text: "…", Style: richtext.Bold})
	}
	return spans
}

// tabWidth is a tab's width for a label lw wide (tabLabelWidth): padding 8,
// the icon box, a 4px gap, the label, padding 8.
func tabWidth(gtx layout.Context, t chTab, lw int) int {
	return gtx.Dp(8) + gtx.Dp(tabIconBox(t)) + gtx.Dp(4) + lw + gtx.Dp(8)
}

// selectChannelTab is a tab's click: Messages, a body tab (a canvas or
// list, Workflows, Files & links) or one that opens elsewhere.
func (a *App) selectChannelTab(ch string, i int, t chTab) {
	if a.chTab == nil {
		a.chTab = map[string]int{}
	}
	if a.chTabPicked == nil {
		a.chTabPicked = map[string]bool{}
	}
	a.chTabPicked[ch] = true // Slack's view is now the tab's (slackTabView)
	if t.key == "messages" {
		a.chTab[ch] = 0
	} else if t.typ == "channel_canvas" && t.fileID == "" {
		a.chTab[ch] = 0
		a.newChannelCanvas(ch)
	} else if bodyTab(t) {
		a.chTab[ch] = i // the canvas, list, Workflows, Files & links, Pins or folder tab opens in the channel's body
	} else {
		a.chTab[ch] = 0
		a.openTab(ch, t.key)
	}
}

// tabID is a channel tab's id in Slack's tab list: its own, "channel" for
// Messages.
func tabID(t chTab) string {
	if t.key == "messages" {
		return "channel"
	}
	return strings.TrimPrefix(t.key, "tab:")
}

// slackTabView is Slack's primary view for channel ch showing tab t, as
// JSON, for plugins (Slick.SetTabView: ChatTabs comes back to the canvas,
// files or pins a channel had open). A canvas or list tab's is its Canvas or
// List view in the channel's tab (toCanvas or toList, then inChannelTab:
// parentTab and tabId); any other tab's is the channel's view with the
// tab's id (toChannelTab), Messages' too once a tab of the channel was
// picked (client-boot jhdg); "" for the channel as a plain navigation shows
// it.
func slackTabView(ch string, t chTab, picked bool) string {
	id := tabID(t)
	var v map[string]any
	switch {
	case t.key == "messages" && !picked:
		return ""
	case (t.typ == "canvas" || t.typ == "channel_canvas") && t.fileID != "":
		ent := "Qp:" + t.fileID // toCanvas's entity id for the file (Slick's ChatTabs tests)
		v = map[string]any{"id": ent, "viewType": "Canvas", "params": map[string]any{"entityId": ent, "parentTab": ch, "tabId": id}}
	case t.typ == "list" && t.fileID != "":
		p := map[string]any{"listId": t.fileID, "parentTab": ch, "tabId": id}
		if t.defaultView != "" {
			p["listViewId"] = t.defaultView
		}
		v = map[string]any{"id": t.fileID, "viewType": "List", "params": p}
	default:
		v = map[string]any{"id": ch, "viewType": "Channel", "params": map[string]any{"tabId": id, "parentTab": ch}}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// publishTabView tells Slick the header tab the window shows in its
// channel (slackTabView), when ch is the routed channel; worked out again
// only when the tab, or whether one was picked, changed.
func (a *App) publishTabView(ch string, all []chTab, cur int) {
	s := a.Slick()
	if s == nil || ch != a.router.Current().Channel() || len(all) == 0 {
		return
	}
	if cur < 0 || cur >= len(all) {
		cur = 0
	}
	key := ch + "\x00" + all[cur].key + "\x00" + all[cur].fileID + "\x00" + all[cur].defaultView
	if a.chTabPicked[ch] {
		key += "\x00picked"
	}
	if key == a.tabViewKey && s == a.tabViewTo {
		return
	}
	a.tabViewKey, a.tabViewTo = key, s
	s.SetTabView(ch, slackTabView(ch, all[cur], a.chTabPicked[ch]))
}

// bodyTab: the tab's view is drawn in the channel's body (a canvas or list
// tab, workflows_tab.go, files_tab.go, Pins and folders: pins_tab.go).
func bodyTab(t chTab) bool {
	return (t.icon == "canvas" || t.icon == "list-tab") && t.fileID != "" || t.icon == "workflow" || isFilesTab(t) ||
		isPinsTab(t) || isFolderTab(t)
}

// convTitle is the header name: channel name, DM partner, or group list.
func (a *App) convTitle(conv *convInfo, ch string) string {
	if conv == nil {
		return ch
	}
	return conv.displayName()
}

// headerTitleMenu opens the channel menu at the pointer on a right-click
// (or macOS Ctrl+click) of the header's title (r, header coordinates):
// Slack wraps the title in ChannelContextMenu{id}.
func (a *App) headerTitleMenu(gtx layout.Context, ch string, r image.Rectangle) {
	tag := a.hdrCtx[ch]
	if tag == nil {
		if a.hdrCtx == nil {
			a.hdrCtx = map[string]*int{}
		}
		tag = new(int)
		a.hdrCtx[ch] = tag
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Press})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok && ctxclick.Press(e) {
			a.ShowOverlay(popups.NewChannelContextMenu(a, a.ptrWin, ch))
		}
	}
	defer clip.Rect(r).Push(gtx.Ops).Pop()
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, tag)
}
