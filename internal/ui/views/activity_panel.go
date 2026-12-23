package views

// The persistent detail panel, as Slack lays the inbox out with
// activity_inbox_remove_persistent_detail_panel off (client-boot 5Ns/ Bb,
// VlLO EnsureActivityInboxMiddleware, L1Ms, gantry GMkG
// handleOnClickActivityItem, client-activity-empty-view Ezzs; build
// 4d0c78085232; docs/ACTIVITY.md "Detail panel"):
//
//   - Bb is on with activity_inbox, nested secondary views
//     (nested_secondary_view, not under agentic_ia) and the experiment:
//     the inbox is the Primary view at the full width and an opened item
//     is a secondary view beside it (Activity.main).
//   - Otherwise the inbox lives in the Sidebar container, the Host's
//     wide sidebar (WideSidebar: extra wide under activity_inbox, the
//     ActivityInbox tab; the DMs list's wide one without), with its own
//     colors (the
//     p-view_contents--sidebar rules keep the tabs content-sec /
//     content-pry), and Primary always shows something: the item opened
//     (a click navigates Primary, no split view: GMkG eG is false), or
//     ActivityEmptyView, "Select a notification to view the details."
//     (p-empty_page: centred; 15px/22px, content-ter, at most 320px).

import (
	"image"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// ActivitySecondary is optionally implemented by the Host: with
// activity_inbox_remove_persistent_detail_panel Slack opens an item
// beside the inbox as a secondary view (gantry boot-shared GMkG
// handleOnClickActivityItem: forceRenderInSecondary, forceTab
// ActivityInbox), a thread as the thread pane (Host.OpenThread), anything
// else as its conversation. Hosts without it keep the item in the
// view's own pane.
type ActivitySecondary interface {
	OpenChannelSecondary(ch string)
	SecondaryShows(ch, ts string) bool
	// OpenDetailSecondary shows draw, the view's own detail for item key
	// (one without a conversation: a reminder, a system notification), in
	// the column, as Slack opens those (ActivityLaterReminderDetailsView,
	// ActivitySystemNotificationView).
	OpenDetailSecondary(key string, draw layout.Widget)
	SecondaryShowsDetail(key string) bool
}

// openSecondary opens the chosen item in the app's secondary column
// (Bb on, a Host with one, an item with a conversation): a thread at its
// reply (toThread's replyTs, highlighted), a message's conversation at the
// message (toMessage: startTs and highlightTs), the conversation itself
// for an item that points at none (selJumpTS). A file channel's
// conversation is what Slack's RedirectFileChannel makes of it (the app
// does: a canvas mention's thread view, activity_canvas.go), and a list
// record's thread reply its record (selListRecord).
func (v *Activity) openSecondary() {
	v.selSec, v.selOut = false, false
	sh, ok := v.h.(ActivitySecondary)
	if !ok || !v.selOK || !v.h.Core().ActivityRemovePersistentDetailPanel() {
		return
	}
	ts := v.selJumpTS()
	at, _ := v.h.(SavedSecondary)
	lo, _ := v.h.(interface{ OpenListItem(listID, recID string) })
	list, rec := v.selListRecord()
	switch {
	case rec != "" && lo != nil:
		lo.OpenListItem(list, rec)
	case v.sel.Channel == "":
		sh.OpenDetailSecondary(v.selKey, v.pane)
	case v.selDesc.thread != "" && ts != "" && at != nil:
		at.OpenThreadAt(v.sel.Channel, v.selDesc.thread, ts)
	case v.selDesc.thread != "":
		v.h.OpenThread(v.sel.Channel, v.selDesc.thread)
	case ts != "" && at != nil:
		at.OpenMessageSecondary(v.sel.Channel, ts)
	default:
		sh.OpenChannelSecondary(v.sel.Channel)
	}
	// the app shows it: in the column beside the inbox, or in the split
	// view (opened from there, or with the split modifier click)
	v.selOut = true
	v.selSec = v.secondaryShows(sh)
}

// PaneJumper is optionally implemented by the Host: the conversation its
// ChannelPane draws started at message ts and the message highlighted
// (jpad R9's startTs and highlightTs), or with a thread the thread its
// ThreadPane draws started at reply ts, highlighted (toThread's replyTs and
// uiState.highlightTs).
type PaneJumper interface {
	JumpPane(ch, thread, ts string)
}

// jumpPane is the persistent detail panel's half of a click (Bb off): GMkG
// handleOnClickActivityItem's jumpToMessage({channelId, threadTs, ts}) in
// the Primary beside the list, which the view's own pane draws.
func (v *Activity) jumpPane() {
	if !v.paneInView() || v.sel.Channel == "" {
		return
	}
	if v.paneFileJump() { // a canvas's or list's file channel opens the file in the pane (activity_canvas.go)
		return
	}
	if j, ok := v.h.(PaneJumper); ok {
		if ts := v.selJumpTS(); ts != "" {
			j.JumpPane(v.sel.Channel, v.selDesc.thread, ts)
		}
	}
}

// selJumpTS is the message GMkG handleOnClickActivityItem opens the chosen
// item at ("" for the conversation itself):
//
//   - a "channel" item, an internal channel invite or a quietly added
//     channel (Gjwd lN), and a read "dm" whose latest message is the
//     viewer's: toChannel, no message;
//   - thread_v2: once read the latest reply (feedTs under activity_inbox,
//     latestTs without), while unread the first unread one (minUnreadTs);
//   - anything else with a message: the message (a reply's own ts).
func (v *Activity) selJumpTS() string {
	it := &v.sel
	switch it.Type {
	case "channel", "internal_channel_invite", "quietly_added_to_channel":
		return ""
	case "dm":
		if !v.selUnread && it.Msg != nil && it.Msg.User != "" && it.Msg.User == v.selfID() {
			return ""
		}
	case "thread_v2":
		switch {
		case v.selUnread && it.MinUnreadTS != "":
			return it.MinUnreadTS
		case v.selUnread:
			return it.TS
		case v.h.Core().ActivityInbox() && it.FeedTS != "":
			return it.FeedTS
		case it.LatestTS != "":
			return it.LatestTS
		}
	}
	if it.Msg == nil && it.TS == "" {
		return ""
	}
	return it.TS
}

// secondaryShows reports whether the app's column shows the chosen item.
// For a file channel's item that is what Slack's rules open instead
// (activity_canvas.go): the thread view on its message, its canvas, its
// list or record, as well as the conversation a wait gave up on.
func (v *Activity) secondaryShows(sh ActivitySecondary) bool {
	ch := v.sel.Channel
	if ch == "" {
		return sh.SecondaryShowsDetail(v.selKey)
	}
	if sh.SecondaryShows(ch, v.selDesc.thread) {
		return true
	}
	if !v.h.Core().IsFileChannelID(ch) {
		return false
	}
	if ts := v.selJumpTS(); v.selDesc.thread == "" && ts != "" && sh.SecondaryShows(ch, ts) {
		return true
	}
	fo, ok := v.h.(FileOpener)
	return ok && fo.FileShown(core.FileOfChannel(ch))
}

// closeSecondary closes the item's secondary view (the selected row
// clicked again).
func (v *Activity) closeSecondary() {
	if v.selSec {
		v.selSec = false
		v.h.CloseSecondary()
	}
}

// followSecondary ends the selection once the app's column no longer
// shows the item (closed, ⌘., Esc, another view opened there).
func (v *Activity) followSecondary() {
	if v.selOK && v.selOut && !v.selSec && v.h.Core().IsFileChannelID(v.sel.Channel) {
		// a file channel's item whose view opened after the click (files.info
		// waited for, or its message fetched first; or the conversation the
		// wait gave up on): the column shows the item now
		if sh, ok := v.h.(ActivitySecondary); ok && v.secondaryShows(sh) {
			v.selSec = true
		}
	}
	if !v.selOK || !v.selSec {
		return
	}
	if sh, ok := v.h.(ActivitySecondary); !ok || !v.secondaryShows(sh) {
		v.selOK, v.selSec = false, false
	}
}

// paneInView reports whether the opened item shows in the view's own
// pane beside the list: only when the app didn't take it (a Host without
// a secondary column, or the experiment off). An item the app opened
// never halves the inbox.
func (v *Activity) paneInView() bool { return v.selOK && !v.selOut }

// pageWidth is the Activity page's width: the view's, or its sidebar
// column's with the persistent panel.
func (v *Activity) pageWidth(gtx C) int {
	if v.pageW > 0 {
		return v.pageW
	}
	return gtx.Constraints.Max.X
}

// persistentLayout draws the page in the sidebar column and Primary
// beside it.
func (v *Activity) persistentLayout(gtx C) {
	size := gtx.Constraints.Max
	// the Host's wide sidebar (host.go): extra wide for the inbox
	// (zfm1 tabHasExtraWideSidebar: ActivityInbox)
	extra := v.h.Core().ActivityInbox()
	lw := wideSidebarWidth(gtx, v.h, size.X, extra)
	v.pageW = lw
	func() {
		g := gtx
		g.Constraints = layout.Exact(image.Pt(lw, size.Y))
		defer clipMax(g).Pop()
		layout.Flex{Axis: layout.Vertical}.Layout(g,
			layout.Rigid(v.head),
			layout.Flexed(1, v.listArea),
		)
	}()
	line := max(1, gtx.Dp(1))
	fill(gtx, image.Rect(lw, 0, lw+line, size.Y), v.p.Border)
	func() {
		pr := image.Rect(lw+line, 0, size.X, size.Y)
		defer op.Offset(pr.Min).Push(gtx.Ops).Pop()
		g := gtx
		g.Constraints = layout.Exact(pr.Size())
		if v.selOK {
			v.pane(g)
			return
		}
		v.paneLast = nil // Primary shows ActivityEmptyView now
		v.activityEmpty(g)
	}()
	wideSidebarHandle(gtx, v.h, lw, size.Y, extra)
}

// activityEmpty is ActivityEmptyView.
func (v *Activity) activityEmpty(gtx C) D {
	defer clipMax(gtx).Pop()
	size := gtx.Constraints.Max
	fill(gtx, image.Rectangle{Max: size}, v.p.Bg)
	return layout.Center.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(320))
		gtx.Constraints.Min.X = 0
		gtx.Constraints.Min.Y = 0
		return popups.TextBox(gtx, v.th, theme.TextStyle{Size: 15, Weight: wReg, Color: v.p.Muted, LineHeight: 22, Align: text.Middle},
			nsActivity.T("Select a notification to view the details.")) // ActivityEmptyView
	})
}
