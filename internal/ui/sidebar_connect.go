package ui

import (
	"context"
	"image"
	"slices"
	"strconv"
	"strings"
	"time"

	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"

	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Slack Connect in the sidebar, as Slack's ConnectedChannel row draws it
// (boot-render PZNh, boot-shared Un00 BaseChannelName, web client build
// of 2026-11-12). The row's prefix icon has no shared variant
// (getChannelPrefixKind / UGOO getIconTypeForChannelPrefix: public,
// private, archived, mpim…), so the markers are:
//
//   - an external DM: BaseChannelNameImName's externalOrgNameForMember
//     (the partner isExternal, their team known: its name) after the
//     person's name, span.p-channel_sidebar__member_label.caption:
//     margin-left 8px, 13px regular (.caption, line-height 1.25),
//     theme-content-inv-ter (theme-content-hgl-1 on the selected row);
//   - an externally shared channel: the name's tooltip,
//     SharedChannelTooltipContent (popups.SharedChannelTip), the external
//     teams' icons and "{externalTeamName} is in this channel".
//
// Not ported: "externally-shared-pending" (a channel frozen in its grace
// period after a Slack Connect trial, F9tY isFrozenAndInGracePeriod, which
// Clack doesn't read) and "org-shared" (Enterprise Grid's multi-workspace
// channels).

// sbTeam is a team's name and its icon for px, asking core for a team it
// doesn't know yet (Slack's getTeamById fetches a missing team); the row
// draws it once it arrives.
func (a *App) sbTeam(id string, px int) (name, icon string, ok bool) {
	if a.data == nil || a.data.core == nil || id == "" {
		return "", "", false
	}
	c := a.data.core
	if name, icon, ok = c.Team(id, px); ok {
		return name, icon, true
	}
	if a.sidebar.teamAsked == nil {
		a.sidebar.teamAsked = map[string]bool{}
	}
	if !a.sidebar.teamAsked[id] {
		a.sidebar.teamAsked[id] = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			c.EnsureTeam(ctx, id)
			a.Post(func() { a.Invalidate() })
		}()
	}
	return "", "", false
}

// sbIsExternalDM reports whether conv is a Slack Connect DM with an external
// partner (another organization). Slack's conversation payloads often omit
// is_ext_shared on 1:1 external IMs while marking the partner user external
// (PeerTeam != ""); Slack still lists them in External connections when that
// section is active.
func sbIsExternalDM(conv *convInfo) bool {
	return conv != nil && (conv.Kind == "im" || conv.Kind == "app") && conv.PeerTeam != "" && !conv.Self
}

// sbEffectiveSections returns the sidebar sections with external DMs from
// Direct messages routed into External connections (slack_connect) whenever
// the workspace shows an External connections section. DMs placed in custom
// sections, Starred, or VIP unreads stay in those sections.
func sbEffectiveSections(m *model, selID string, draftChans map[string]bool) []sbSection {
	if m == nil || len(m.Sections) == 0 {
		return nil
	}
	connectIdx, dmIdx := -1, -1
	for i := range m.Sections {
		switch m.Sections[i].Type {
		case "slack_connect":
			if connectIdx < 0 {
				connectIdx = i
			}
		case "direct_messages":
			if dmIdx < 0 {
				dmIdx = i
			}
		}
	}
	if connectIdx < 0 || dmIdx < 0 {
		return m.Sections
	}
	dmSec := &m.Sections[dmIdx]
	scSec := &m.Sections[connectIdx]

	rowSet := make(map[string]bool, len(dmSec.Rows))
	for _, id := range dmSec.Rows {
		rowSet[id] = true
	}
	colSet := make(map[string]bool, len(dmSec.CollapsedRows))
	for _, id := range dmSec.CollapsedRows {
		colSet[id] = true
	}
	mutedHidden := make(map[string]bool, len(dmSec.HiddenMuted))
	for _, id := range dmSec.HiddenMuted {
		mutedHidden[id] = true
	}
	dormantHidden := make(map[string]bool, len(dmSec.HiddenDormant))
	for _, id := range dmSec.HiddenDormant {
		dormantHidden[id] = true
	}

	var extAll, extRows, extCollapsed []string
	moved := map[string]bool{}
	addCand := func(id string) {
		if moved[id] {
			return
		}
		conv := m.conv(id)
		if !sbIsExternalDM(conv) {
			return
		}
		moved[id] = true
		extAll = append(extAll, id)
		if colSet[id] || conv.Unread || conv.Mentions > 0 {
			extCollapsed = append(extCollapsed, id)
		}
		hasDraft := draftChans != nil && draftChans[id]
		if sbKeepConnectDM(conv, scSec.Filter, rowSet[id], mutedHidden[id], dormantHidden[id], id == selID, hasDraft) {
			extRows = append(extRows, id)
		}
	}
	for _, id := range dmSec.All {
		addCand(id)
	}
	for _, id := range dmSec.Rows {
		addCand(id)
	}
	for _, id := range dmSec.CollapsedRows {
		addCand(id)
	}
	if len(extAll) == 0 {
		return m.Sections
	}

	out := make([]sbSection, len(m.Sections))
	copy(out, m.Sections)

	filterOut := func(ids []string) []string {
		if len(ids) == 0 {
			return ids
		}
		res := make([]string, 0, len(ids))
		for _, id := range ids {
			if !moved[id] {
				res = append(res, id)
			}
		}
		return res
	}
	dm := out[dmIdx]
	dm.Rows = filterOut(dm.Rows)
	dm.CollapsedRows = filterOut(dm.CollapsedRows)
	dm.All = filterOut(dm.All)
	dm.HiddenRead = filterOut(dm.HiddenRead)
	dm.HiddenMuted = filterOut(dm.HiddenMuted)
	dm.HiddenDormant = filterOut(dm.HiddenDormant)
	dm.HiddenUnread = filterOut(dm.HiddenUnread)
	out[dmIdx] = dm

	sc := out[connectIdx]
	sc.All = sbAppendUnique(sc.All, extAll)
	sc.Rows = sbMergeConnectRows(m, sc.Rows, extRows, sc.Sort)
	sc.CollapsedRows = sbMergeConnectRows(m, sc.CollapsedRows, extCollapsed, sc.Sort)
	out[connectIdx] = sc
	return out
}

func sbKeepConnectDM(conv *convInfo, filter string, inDMRows, mutedHidden, dormantHidden, selected, hasDraft bool) bool {
	if conv == nil || conv.Archived {
		return false
	}
	if selected || hasDraft {
		return true
	}
	switch filter {
	case "hid":
		return conv.Unread || conv.Mentions > 0
	case "mentions":
		return conv.Mentions > 0
	case "active":
		if mutedHidden && conv.Muted && !conv.Unread && conv.Mentions == 0 {
			return false
		}
		if dormantHidden && !conv.Unread && conv.Mentions == 0 {
			return false
		}
		return true
	case "all":
		if mutedHidden && conv.Muted && !conv.Unread && conv.Mentions == 0 {
			return false
		}
		return true
	default:
		return inDMRows || conv.Unread || conv.Mentions > 0
	}
}

func sbAppendUnique(base, extra []string) []string {
	if len(extra) == 0 {
		return base
	}
	have := make(map[string]bool, len(base))
	out := make([]string, 0, len(base)+len(extra))
	for _, id := range base {
		have[id] = true
		out = append(out, id)
	}
	for _, id := range extra {
		if !have[id] {
			have[id] = true
			out = append(out, id)
		}
	}
	return out
}

// sbMergeConnectRows merges external DMs into External connections alongside
// external channels, preserving Slack's unmuted-before-muted ordering.
func sbMergeConnectRows(m *model, existing, extDMs []string, sortOrder string) []string {
	if len(extDMs) == 0 {
		return existing
	}
	have := make(map[string]bool, len(existing))
	var unmutedCh, mutedCh []string
	for _, id := range existing {
		have[id] = true
		if c := m.conv(id); c != nil && c.Muted {
			mutedCh = append(mutedCh, id)
		} else {
			unmutedCh = append(unmutedCh, id)
		}
	}
	var unmutedDM, mutedDM []string
	for _, id := range extDMs {
		if have[id] {
			continue
		}
		have[id] = true
		if c := m.conv(id); c != nil && c.Muted {
			mutedDM = append(mutedDM, id)
		} else {
			unmutedDM = append(unmutedDM, id)
		}
	}
	sortIDs := func(ids []string) {
		if len(ids) <= 1 {
			return
		}
		slices.SortStableFunc(ids, func(a, b string) int {
			ca, cb := m.conv(a), m.conv(b)
			if sortOrder == "recent" {
				la, lb := sbParseTS(ca), sbParseTS(cb)
				if la != lb {
					if la > lb {
						return -1
					}
					return 1
				}
			}
			na, nb := strings.ToLower(ca.displayName()), strings.ToLower(cb.displayName())
			return strings.Compare(na, nb)
		})
	}
	sortIDs(unmutedDM)
	sortIDs(mutedDM)
	out := make([]string, 0, len(unmutedCh)+len(unmutedDM)+len(mutedCh)+len(mutedDM))
	out = append(out, unmutedCh...)
	out = append(out, unmutedDM...)
	out = append(out, mutedCh...)
	out = append(out, mutedDM...)
	return out
}

func sbParseTS(c *convInfo) float64 {
	if c == nil || c.Latest == "" {
		return 0
	}
	f, _ := strconv.ParseFloat(c.Latest, 64)
	return f
}

// sbOrgLabel draws an external DM partner's org name 8px after the name
// (whose baseline is base, from the row's top) in at most avail px, and
// returns the width it took (0: no label).
func (a *App) sbOrgLabel(gtx layout.Context, conv *convInfo, x, base, avail int, sel bool) int {
	if conv.PeerTeam == "" || conv.Self {
		return 0
	}
	name, _, ok := a.sbTeam(conv.PeerTeam, gtx.Dp(32))
	if !ok || name == "" {
		return 0
	}
	gap := gtx.Dp(8)
	if avail-gap < gtx.Dp(12) {
		return 0
	}
	col := theme.Over(a.th.C.SidebarTextTer, a.sbBase) // theme-content-inv-ter
	if sel {
		col = a.th.C.SidebarActiveText // theme-content-hgl-1
	}
	m := op.Record(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Constraints{Max: image.Pt(avail-gap, gtx.Dp(40))}
	d := a.th.Label(lg, 13, theme.Regular, col, name)
	call := m.Stop()
	top := base - (d.Size.Y - d.Baseline) // the caption shares the name's baseline
	w := min(d.Size.X, avail-gap)
	st := op.Offset(image.Pt(x+gap, top)).Push(gtx.Ops)
	cl := clip.Rect{Max: image.Pt(w, d.Size.Y)}.Push(gtx.Ops)
	call.Add(gtx.Ops)
	cl.Pop()
	st.Pop()
	return gap + w
}

// nameRowTooltip is BaseChannelName's tooltip (boot-shared, CDN build
// 36d315d11944: delay 600, position top) over a sidebar row's name that
// didn't fit (isTruncated: the name parts' offsetWidth under their
// scrollWidth): BaseChannelNameTooltipContent's name, the whole of it. A
// name that fits has none. r is the name's bounds in the row.
func (a *App) nameRowTooltip(gtx layout.Context, id, name string, r image.Rectangle, truncated bool) {
	if r.Empty() || name == "" {
		return
	}
	if !truncated {
		if st := a.sidebar.nameTips[id]; st != nil {
			st.tip.Reset()
		}
		return
	}
	if a.sidebar.nameTips == nil || len(a.sidebar.nameTips) > 500 {
		a.sidebar.nameTips = map[string]*codeRowTip{}
	}
	st := a.sidebar.nameTips[id]
	if st == nil {
		st = &codeRowTip{}
		st.tip.Delay = 600 * time.Millisecond
		st.tip.MaxWidth = 200 // .c-tooltip__tip max-width
		a.sidebar.nameTips[id] = st
	}
	t := op.Offset(r.Min).Push(gtx.Ops)
	defer t.Pop()
	pass := pointer.PassOp{}.Push(gtx.Ops)
	area := clip.Rect(image.Rectangle{Max: r.Size()}).Push(gtx.Ops)
	st.hover.Add(gtx.Ops)
	area.Pop()
	pass.Pop()
	popups.Tooltip(gtx, a.th, &st.tip, st.hover.Update(gtx.Source), r.Size(), popups.Above, name, "")
}

// sharedRowTooltip is BaseChannelName's tooltip over an externally shared
// channel's name (r: the name's bounds in the row; truncated: the name
// didn't fit, so the sentence names the channel).
func (a *App) sharedRowTooltip(gtx layout.Context, conv *convInfo, name string, r image.Rectangle, truncated bool) {
	if !conv.Shared || len(conv.Teams) == 0 || r.Empty() {
		return
	}
	if a.sidebar.sharedTips == nil {
		a.sidebar.sharedTips = map[string]*codeRowTip{}
	}
	st := a.sidebar.sharedTips[conv.ID]
	if st == nil {
		st = &codeRowTip{}
		st.tip.Delay = 600 * time.Millisecond // as the code channel's (BaseChannelName)
		st.tip.MaxWidth = 200                 // .c-tooltip__tip max-width
		a.sidebar.sharedTips[conv.ID] = st
	}
	t := op.Offset(r.Min).Push(gtx.Ops)
	defer t.Pop()
	pass := pointer.PassOp{}.Push(gtx.Ops)
	area := clip.Rect(image.Rectangle{Max: r.Size()}).Push(gtx.Ops)
	st.hover.Add(gtx.Ops)
	area.Pop()
	pass.Pop()
	hovered := st.hover.Update(gtx.Source)
	var teams []popups.SharedTeam
	count := len(conv.Teams)
	if hovered {
		// 6a40 y: the first three teams the client knows (a missing one
		// is asked for and counted once it's known)
		count = 0
		for _, id := range conv.Teams {
			n, icon, ok := a.sbTeam(id, gtx.Dp(40))
			if !ok {
				continue
			}
			count++
			if len(teams) < 3 {
				teams = append(teams, popups.SharedTeam{Name: n, Icon: icon})
			}
		}
	}
	popups.SharedChannelTip(gtx, a, a.th, &st.tip, hovered && len(teams) > 0, r.Size(), teams, count, name, truncated)
}
