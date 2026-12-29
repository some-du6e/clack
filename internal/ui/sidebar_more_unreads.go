package ui

import (
	"image"
	"image/color"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Floating "↑ More unreads" / "↓ More unreads" (and "VIP unreads" /
// "More mentions") pills over the scrolling channel sidebar list, matching
// Slack's ChannelList banners (.p-channel_sidebar__banner--unreads / --mentions).

type sbMoreUnreads struct {
	topBtn, botBtn               widget.Clickable
	above, below                 bool
	aboveVIP, belowVIP           bool
	aboveMentions, belowMentions bool
	aboveTarget, belowTarget     int
	topRect, botRect             image.Rectangle // list-local coordinates
}

type sbOffscreenState struct {
	above, below                 bool
	aboveVIP, belowVIP           bool
	aboveMentions, belowMentions bool
	aboveTarget, belowTarget     int
}

// sbOffscreenUnreads reports whether any unread, VIP-unread, or mentioned
// conversation rows in display order lie above or below the viewport
// [viewTop, viewTop+viewH), along with the nearest target display position in
// each direction.
func sbOffscreenUnreads(rows []sbRow, order, rowOff []int, viewTop, viewH int, m *model, quiet func(string) bool) sbOffscreenState {
	st := sbOffscreenState{aboveTarget: -1, belowTarget: -1}
	if m == nil || viewH <= 0 || len(order) == 0 || len(rowOff) <= len(order) {
		return st
	}
	viewBot := viewTop + viewH
	lastUnreadAbove, lastVIPAbove, lastMentionAbove := -1, -1, -1
	firstUnreadBelow, firstVIPBelow, firstMentionBelow := -1, -1, -1

	for p, idx := range order {
		if idx < 0 || idx >= len(rows) {
			continue
		}
		r := &rows[idx]
		if r.kind != sbConv {
			continue
		}
		conv := m.conv(r.key)
		if conv == nil || conv.Muted {
			continue
		}
		if quiet != nil && quiet(conv.ID) {
			continue
		}
		hasMention := conv.Mentions > 0
		if !conv.Unread && !hasMention {
			continue
		}
		isVIP := r.section == core.PrioritySectionID
		rowTop, rowBot := rowOff[p], rowOff[p+1]
		rowMid := (rowTop + rowBot) / 2
		if rowMid < viewTop {
			st.above = true
			lastUnreadAbove = p
			if isVIP {
				st.aboveVIP = true
				lastVIPAbove = p
			}
			if hasMention {
				st.aboveMentions = true
				lastMentionAbove = p
			}
		} else if rowMid > viewBot {
			st.below = true
			if firstUnreadBelow < 0 {
				firstUnreadBelow = p
			}
			if isVIP {
				st.belowVIP = true
				if firstVIPBelow < 0 {
					firstVIPBelow = p
				}
			}
			if hasMention {
				st.belowMentions = true
				if firstMentionBelow < 0 {
					firstMentionBelow = p
				}
			}
		}
	}
	switch {
	case st.aboveMentions:
		st.aboveTarget = lastMentionAbove
	case st.aboveVIP:
		st.aboveTarget = lastVIPAbove
	default:
		st.aboveTarget = lastUnreadAbove
	}
	switch {
	case st.belowMentions:
		st.belowTarget = firstMentionBelow
	case st.belowVIP:
		st.belowTarget = firstVIPBelow
	default:
		st.belowTarget = firstUnreadBelow
	}
	return st
}

// layoutSidebarMoreUnreads computes offscreen unreads after the list layout
// (using the current frame's scroll offset) and paints floating top/bottom
// pills over the list.
func (a *App) layoutSidebarMoreUnreads(gtx layout.Context, listW, listH int) {
	s := &a.sidebar
	mu := &s.moreUnreads
	mu.above, mu.below = false, false
	mu.aboveVIP, mu.belowVIP = false, false
	mu.aboveMentions, mu.belowMentions = false, false
	mu.aboveTarget, mu.belowTarget = -1, -1
	mu.topRect, mu.botRect = image.Rectangle{}, image.Rectangle{}

	if s.edit.on || s.fq != "" || listW <= 0 || listH <= 0 {
		return
	}
	st := sbOffscreenUnreads(s.rows, s.kb.order, s.kb.rowOff, s.scrollTop(), listH, a.model(), a.focusQuietIn)
	mu.above, mu.below = st.above, st.below
	mu.aboveVIP, mu.belowVIP = st.aboveVIP, st.belowVIP
	mu.aboveMentions, mu.belowMentions = st.aboveMentions, st.belowMentions
	mu.aboveTarget, mu.belowTarget = st.aboveTarget, st.belowTarget

	if !st.above && !st.below {
		return
	}

	h := gtx.Dp(28)
	vPad := gtx.Dp(8)
	topY := vPad
	botY := listH - h - vPad
	drawTop := st.above && topY >= 0 && topY+h <= listH
	drawBot := st.below && botY >= 0 && botY+h <= listH
	if drawTop && drawBot && botY < topY+h+gtx.Dp(4) {
		drawTop = false // prefer the bottom pill when the list is very short
	}

	if drawTop {
		mu.topRect = a.drawMoreUnreadsPill(gtx, &mu.topBtn, listW, topY, h, "arrow-up", st.aboveMentions, st.aboveVIP)
		if clicked(&mu.topBtn) && st.aboveTarget >= 0 {
			a.sbScrollToOffscreenTarget(st.aboveTarget, listH)
			gtx.Execute(op.InvalidateCmd{})
		}
	}
	if drawBot {
		mu.botRect = a.drawMoreUnreadsPill(gtx, &mu.botBtn, listW, botY, h, "arrow-down", st.belowMentions, st.belowVIP)
		if clicked(&mu.botBtn) && st.belowTarget >= 0 {
			a.sbScrollToOffscreenTarget(st.belowTarget, listH)
			gtx.Execute(op.InvalidateCmd{})
		}
	}
}

func (a *App) sbScrollToOffscreenTarget(target, listH int) {
	s := &a.sidebar
	if target < 0 || target+1 >= len(s.kb.rowOff) {
		return
	}
	rowTop := s.kb.rowOff[target]
	rowH := s.kb.rowOff[target+1] - rowTop
	s.setScrollTop(rowTop - max(0, (listH-rowH)/2))
}

func (a *App) moreUnreadsPillColors(mentions bool) (bg, fg color.NRGBA, shadowAlpha uint8) {
	c := &a.sbPal
	if mentions {
		return c.Badge, c.BadgeText, 0x38
	}
	// Slack's unreads / VIP unreads pill sits on a translucent theme-tinted
	// surface matching the sidebar's light or dark scope rather than the
	// solid selected-row fill.
	lightSidebar := !a.th.Dark && (int(a.sbBase.R)*299+int(a.sbBase.G)*587+int(a.sbBase.B)*114) > 128000
	if lightSidebar {
		bg = theme.Over(theme.WithAlpha(a.th.C.ChromeA, 0x26), a.th.C.Bg)
		return bg, c.SidebarTextUnread, 0x1e
	}
	bg = theme.Over(theme.WithAlpha(a.th.C.SidebarButton, 0x45), a.sbBase)
	return bg, c.SidebarTextUnread, 0x38
}

func (a *App) drawMoreUnreadsPill(gtx layout.Context, btn *widget.Clickable, listW, y, h int, iconName string, mentions, vip bool) image.Rectangle {
	label := i18n.T("channel_sidebar", "More unreads")
	if vip {
		label = i18n.T("channel_sidebar", "VIP unreads")
	}
	if mentions {
		label = i18n.T("channel_sidebar", "More mentions")
	}
	bg, fg, shadowAlpha := a.moreUnreadsPillColors(mentions)
	iconPx := gtx.Dp(14)
	padL := gtx.Dp(10)
	gap := gtx.Dp(5)
	padR := gtx.Dp(12)
	textW := a.th.Measure(gtx, 13, theme.Bold, label)
	pillW := padL + iconPx + gap + textW + padR
	if maxW := listW - gtx.Dp(16); maxW > 0 && pillW > maxW {
		pillW = maxW
	}
	if pillW <= 0 {
		return image.Rectangle{}
	}
	x := max(0, (listW-pillW)/2)
	rect := image.Rect(x, y, x+pillW, y+h)
	rad := h / 2
	bw := max(1, gtx.Dp(1))

	at(gtx, rect.Min, rect.Size(), func(gtx layout.Context) layout.Dimensions {
		return clickArea(gtx, btn, func(gtx layout.Context, sz image.Point, hovered bool) {
			r := image.Rectangle{Max: sz}
			fill := bg
			if hovered {
				fill = theme.Over(a.th.C.SidebarHover, fill)
			}
			// subtle elevation shadow below the floating pill
			shadow := theme.WithAlpha(color.NRGBA{A: 0xff}, shadowAlpha)
			theme.RRect(gtx, r.Add(image.Pt(0, gtx.Dp(2))).Inset(-gtx.Dp(1)), rad+gtx.Dp(1), shadow)
			border := theme.Over(a.th.C.SidebarDivider, fill)
			theme.RRect(gtx, r, rad, border)
			theme.RRect(gtx, r.Inset(bw), max(0, rad-bw), fill)
		}, func(gtx layout.Context) layout.Dimensions {
			at(gtx, image.Pt(padL, (h-iconPx)/2), image.Pt(iconPx, iconPx), func(gtx layout.Context) layout.Dimensions {
				return icons.Get(iconName)(gtx, 14, fg)
			})
			tx := padL + iconPx + gap
			tw := max(0, pillW-tx-padR)
			at(gtx, image.Pt(tx, 0), image.Pt(tw, h), func(gtx layout.Context) layout.Dimensions {
				return vcenter(gtx, h, func(gtx layout.Context) layout.Dimensions {
					return a.th.Label(gtx, 13, theme.Bold, fg, label)
				})
			})
			return layout.Dimensions{Size: image.Pt(pillW, h)}
		})
	})
	return rect
}
