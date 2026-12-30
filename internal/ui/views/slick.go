package views

// Slack component boundaries Slick plugins patch in the views
// (docs/PLUGINS-components.md §9: BetterBlock, CallTimer, LetMeSee,
// BetterHuddles). Same rules as slackc.go: one atomic load when nothing
// is patched, props built only under a patch, and natives that honour the
// props a plugin hands to <Original>. A plugin that renders null in place
// of a boundary hides that part of the view (BetterBlock's blocked people).

import (
	"encoding/json"
	"sync/atomic"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/slackc"
)

// ---- Activity: the parts of an ActivityItem ----
//
//	ActivityItem
//	└ ActivityThread (thread items) | ActivityDM (DM items) | —
//	  └ ActivityRowContentMultiLine (Detailed) | ActivityRowContentSingleLine (Dense)
//	    └ ActivityRowContentDetailed | ActivityRowContentDense
//	      └ ActivityRowContentSenderAvatarLayout, ActivityPrivacyBlurredName, …

// msg is the message the row previews: an ActivityThread override, a
// plugin's text for it (ActivityItem's msg), or the item's own.
func (r *actRow) msg() *core.Message {
	if r.pm != nil {
		return r.pm
	}
	if r.om != nil {
		return r.om
	}
	return r.it.Msg
}

// isThread reports a thread item (Slack's thread / thread_v2 rows).
func (r *actRow) isThread() bool {
	return r.it.ThreadTS != "" && (r.it.Type == "thread_v2" || r.it.Type == "thread")
}

func (r *actRow) rowKind(gtx C) D {
	switch {
	case r.isThread():
		return slackc.Component(gtx, "ActivityThread", r, (*actRow).threadProps, (*actRow).layoutThread)
	case r.d.dm:
		return slackc.Component(gtx, "ActivityDM", r, (*actRow).dmProps, (*actRow).layoutDM)
	}
	return r.lines(gtx)
}

// rowBase is the props every inner activity boundary gets.
func (r *actRow) rowBase(part string) slackc.Props { return r.rowBaseWith(part, msgProps(r.msg())) }

// rowBaseWith is rowBase with the msg props already built.
func (r *actRow) rowBaseWith(part string, msg slackc.Props) slackc.Props {
	return slackc.Props{"$key": r.key + "/" + part, "activityItem": r.itemShape(), "msg": msg,
		"density": r.density(), "isDmTab": r.v.dmOnly()}
}

// actThreadRevs numbers ActivityThread's props revisions across every row:
// a row made again (a fresh load replaces the rows) never reuses an older
// row's number, as slackc keeps a same-$key root and its tree a few
// seconds.
var actThreadRevs atomic.Uint64

// actRevSent is the ts of the msg a row sent ActivityThread with one of
// its props revisions.
type actRevSent struct {
	rev uint64
	ts  string
}

// threadProps: ActivityThread {activityItem, msg, messageTs, minUnreadTs,
// unreadCount}.
func (r *actRow) threadProps() slackc.Props {
	m := r.msg()
	p := r.rowBaseWith("thread", r.threadSent.send(m)) // what ActivityThread's tree is judged by (echoed)
	if r.threadRev == 0 || r.it.TS != r.threadRevTS {
		r.threadRev, r.threadRevTS = actThreadRevs.Add(1), r.it.TS
		ts := ""
		if m != nil {
			ts = m.TS
		}
		r.revSent = append(r.revSent, actRevSent{r.threadRev, ts})
		if len(r.revSent) > 4 {
			r.revSent = r.revSent[len(r.revSent)-4:]
		}
	}
	p["$rev"] = int64(r.threadRev) // which props a tree was rendered from (threadOverride); props hash ints, not uint64
	p["messageTs"] = r.it.TS
	p["threadTs"] = r.it.ThreadTS
	p["unreadCount"] = r.it.Count
	if r.it.MinUnreadTS != "" {
		p["minUnreadTs"] = r.it.MinUnreadTS
	}
	return p
}

// layoutThread honours BetterBlock's projection of a thread item: msg
// replaced by the latest visible message of the thread (its sender and
// preview), and unreadCount without the hidden replies.
func (r *actRow) layoutThread(gtx C, p slackc.Props) D {
	if p != nil {
		r.threadOverride(p)
	}
	return r.lines(gtx)
}

func (r *actRow) threadOverride(p slackc.Props) {
	// a tree rendered from props before the item's (another reply was its
	// latest: one landed while JS hadn't drawn it again) is no plugin's
	// projection of the item now: its count and sender are the earlier
	// reply's. The props' revision tells it, which a plugin passes on with
	// the rest (BetterBlock's projection rewrites messageTs itself). One
	// that projected away from what the row sent with that revision, a
	// plugin hiding the thread's messages at work (BetterBlock's latest
	// visible reply for a blocked person's), keeps its projection until JS
	// draws the new revision: drawing the item natively meanwhile would
	// show what the plugin hides.
	if rev, ok := p["$rev"].(float64); ok && uint64(rev) != r.threadRev {
		mp := p.Map("msg")
		sent, known := r.sentTSOf(uint64(rev))
		if !known || mp == nil || mp.StrOr("ts", sent) == sent {
			return
		}
	}
	if n, ok := p["unreadCount"].(float64); ok {
		r.count = max(0, int(n))
	} else if ai := p.Map("activityItem"); ai != nil {
		if n, ok := ai["unreadCount"].(float64); ok {
			r.count = max(0, int(n))
		}
	}
	mp := p.Map("msg")
	it := r.it
	if mp == nil || it.Msg == nil || r.d.invite || it.Reaction != nil {
		return
	}
	src := it.Msg
	if ts := mp.StrOr("ts", src.TS); ts != src.TS {
		if m := r.threadMsg(ts); m != nil {
			src, r.pm = m, m
		}
	}
	// a revision before, from a tree JS hasn't drawn since the message
	// changed, is the props the row sent, not a plugin's text (echoed)
	if src != it.Msg || !r.threadSent.echoed(mp) {
		if om := r.textOverride(src, mp); om != nil {
			r.pm = om
		}
	}
	om := msgOverride(src, mp)
	r.pd = *r.cur
	if n, av := r.v.authorOf(&om); n != "" {
		r.pd.name, r.pd.avatar = n, av
	}
	r.cur = &r.pd
}

// sentTSOf is the ts of the msg the row sent ActivityThread with props
// revision rev, among its latest ones.
func (r *actRow) sentTSOf(rev uint64) (string, bool) {
	for _, x := range r.revSent {
		if x.rev == rev {
			return x.ts, true
		}
	}
	return "", false
}

// textOverride is src with the text and blocks of a plugin's msg (Slick
// Censorship's masked copy), which the row previews as Slack does, or nil
// when they're src's own. Parsed once per change.
func (r *actRow) textOverride(src *core.Message, mp slackc.Props) *core.Message {
	t, ok := mp.Str("text")
	if !ok || t == src.Text {
		return nil
	}
	if r.ovSrc == src && r.ovText == t {
		return &r.ovMsg
	}
	m := *src
	m.Text = t
	if app := r.v.h.Core(); app != nil && app.S != nil {
		raw, _ := json.Marshal(mp["blocks"])
		if string(raw) == "null" {
			raw = nil
		}
		doc := richtext.FromMessage(app.S, &slack.Message{Type: "message", TS: src.TS, User: src.User, Text: t, Blocks: raw})
		for _, b := range src.Doc.Blocks { // files and unfurls aren't in msg.blocks
			if b.Kind == richtext.FileBlock || b.Kind == richtext.AttachmentBlock {
				doc.Blocks = append(doc.Blocks, b)
			}
		}
		m.Doc = doc
	}
	r.ovSrc, r.ovText, r.ovMsg = src, t, m
	return &r.ovMsg
}

// dmProps: ActivityDM {channelId, activityItem, msg, isDmTab}.
func (r *actRow) dmProps() slackc.Props {
	p := r.rowBase("dm")
	p["channelId"] = r.it.Channel
	return p
}

func (r *actRow) layoutDM(gtx C, _ slackc.Props) D { return r.lines(gtx) }

// lines is the row layout for the density: Slack's MultiLine row holds
// the Detailed content, its SingleLine row the Dense one.
func (r *actRow) lines(gtx C) D {
	if r.v.dense {
		return slackc.Component(gtx, "ActivityRowContentSingleLine", r, (*actRow).singleProps, (*actRow).layoutSingle)
	}
	return slackc.Component(gtx, "ActivityRowContentMultiLine", r, (*actRow).multiProps, (*actRow).layoutMulti)
}

// multiProps: ActivityRowContentMultiLine / SingleLine {activityItem,
// itemId, index, hasFocus, isFirstEntry, followsDivider, precedesHeader}.
func (r *actRow) multiProps() slackc.Props {
	p := r.rowBase("multi")
	p["itemId"], p["index"], p["hasFocus"] = r.key, r.idx, r.hasFocus
	p["isFirstEntry"], p["followsDivider"], p["precedesHeader"] = r.idx == 0, r.followsDivider, r.precedesHeader
	return p
}

func (r *actRow) singleProps() slackc.Props {
	p := r.multiProps()
	p["$key"] = r.key + "/single"
	p["isSuperNarrowDense"] = r.v.superNarrow
	return p
}

func (r *actRow) layoutMulti(gtx C, _ slackc.Props) D {
	return slackc.Component(gtx, "ActivityRowContentDetailed", r, (*actRow).detailedProps, (*actRow).layoutDetailed)
}

func (r *actRow) layoutSingle(gtx C, _ slackc.Props) D {
	return slackc.Component(gtx, "ActivityRowContentDense", r, (*actRow).denseProps, (*actRow).layoutDense)
}

// detailedProps / denseProps: ActivityRowContentDetailed|Dense
// {activityItem, density, msg}.
func (r *actRow) detailedProps() slackc.Props { return r.rowBase("detailed") }
func (r *actRow) denseProps() slackc.Props    { return r.rowBase("dense") }

func (r *actRow) layoutDetailed(gtx C, _ slackc.Props) D { return r.v.detailedContent(gtx, r) }
func (r *actRow) layoutDense(gtx C, _ slackc.Props) D    { return r.v.denseContent(gtx, r) }

// threadMsg is the thread message ts an ActivityThread override points
// at: the root, a copy the socket or a list on screen brought
// (activity_msgs.go), or a cached reply (converted once, kept on the row
// until the row is described again).
func (r *actRow) threadMsg(ts string) *core.Message {
	it := r.it
	if it.Root != nil && it.Root.TS == ts {
		return it.Root
	}
	if m, src := r.v.msgFor(actMsgKey{it.Channel, ts}, nil, 0); src != 0 {
		return m
	}
	if r.tm != nil && r.tm.TS == ts && r.tm.Channel == it.Channel {
		return r.tm
	}
	a := r.v.h.Core()
	sm, ok := a.S.FindHeld(it.Channel, ts)
	if !ok {
		return nil
	}
	m := a.MessageFromSlack(it.Channel, &sm)
	r.tm = &m
	return r.tm
}

// ---- DMs page: DmsList › DmsListItem › DmsChannel ----

// dmChannel is a DM's conversation in Slack's channel shape (what
// BetterBlock reads when the channel isn't in the store).
func dmChannel(dm *core.DM) slackc.Props {
	im := dm.Conv.Kind == "im" || dm.Conv.Kind == "" && dm.Conv.User != ""
	c := slackc.Props{"id": dm.Channel, "is_im": im, "is_mpim": dm.Conv.Kind == "mpim"}
	if dm.Conv.User != "" {
		c["user"] = dm.Conv.User
	}
	if dm.Conv.Name != "" {
		c["name"] = dm.Conv.Name
	}
	return c
}

// listProps: DmsList {channelIds, dms: [{channel, latest}]}, the DMs in
// list order.
func (d *DMs) listProps() slackc.Props {
	ids := make([]any, 0, len(d.view))
	dms := make([]any, 0, len(d.view))
	for _, e := range d.view {
		if e.dm < 0 {
			continue
		}
		dm := &d.items[e.dm]
		ids = append(ids, dm.Channel)
		r := slackc.Props{"channel": dmChannel(dm), "unread": dmsUnread(dm)}
		if dm.Latest != nil {
			r["latest"] = dm.Latest.TS
			r["message"] = msgProps(dm.Latest)
		}
		dms = append(dms, r)
	}
	return slackc.Props{"$key": "dms-list", "channelIds": ids, "dms": dms, "selectedChannelId": d.sel}
}

// listOverride is the view with only the DMs the plugin's channelIds and
// dms still list (headings and directory people stay).
func (d *DMs) listOverride(p slackc.Props) []dmsEntry {
	var ids, dms map[string]bool
	if p.Has("channelIds") {
		ids = map[string]bool{}
		for _, x := range p.List("channelIds") {
			if s, ok := x.(string); ok {
				ids[s] = true
			}
		}
	}
	if p.Has("dms") {
		dms = map[string]bool{}
		for _, x := range p.List("dms") {
			var r slackc.Props
			switch x := x.(type) {
			case slackc.Props:
				r = x
			case map[string]any:
				r = slackc.Props(x)
			}
			if c := r.Map("channel"); c != nil {
				dms[c.StrOr("id", "")] = true
			}
		}
	}
	d.pview = d.pview[:0]
	for _, e := range d.view {
		if e.dm >= 0 {
			ch := d.items[e.dm].Channel
			if ids != nil && !ids[ch] || dms != nil && !dms[ch] {
				continue
			}
		}
		d.pview = append(d.pview, e)
	}
	return d.pview
}

// visible is the list as last drawn.
func (d *DMs) visible() []dmsEntry {
	if d.pviewOn {
		return d.pview
	}
	return d.view
}

// itemProps: DmsListItem {channelId, result: {channel}, isSelected}.
func (r *dmsRow) itemProps() slackc.Props {
	dm := r.dm
	return slackc.Props{"$key": dm.Channel, "channelId": dm.Channel, "result": slackc.Props{"channel": dmChannel(dm)},
		"isSelected": dm.Channel == r.v.sel, "isUnread": dmsUnread(dm)}
}

func (r *dmsRow) layoutItem(gtx C, _ slackc.Props) D { return r.v.dmRow(gtx, r.dm) }

// channelProps: DmsChannel {channelId, channel}, the row's content.
func (r *dmsRow) channelProps() slackc.Props {
	dm := r.dm
	return slackc.Props{"$key": dm.Channel + "/channel", "channelId": dm.Channel, "channel": dmChannel(dm)}
}

func (r *dmsRow) layoutChannel(gtx C, _ slackc.Props) D { return r.content(gtx) }

// ---- Directories: PeopleGrid ----

// peopleProps: PeopleGrid {users: Slack members, query, total}.
func (d *Directories) peopleProps() slackc.Props {
	st, _, _ := d.people.get()
	users := make([]any, len(st.list))
	for i := range st.list {
		users[i] = memberProps(&st.list[i])
	}
	return slackc.Props{"$key": "people-grid", "users": users, "query": st.q, "total": st.total}
}

// memberProps is a core.User in Slack's member shape (the fields Clack
// has).
func memberProps(u *core.User) slackc.Props {
	prof := slackc.Props{"display_name": u.Name, "real_name": u.RealName}
	set := func(k, v string) {
		if v != "" {
			prof[k] = v
		}
	}
	set("title", u.Title)
	set("pronouns", u.Pronouns)
	set("image_72", u.Avatar)
	set("image_192", u.Avatar192)
	set("image_512", u.Avatar512)
	set("status_text", u.StatusText)
	set("status_emoji", u.StatusEmoji)
	m := slackc.Props{"id": u.ID, "name": u.Handle, "real_name": u.RealName, "profile": prof,
		"is_bot": u.IsBot, "deleted": u.Deleted}
	if u.Presence != "" {
		m["presence"] = u.Presence
	}
	return m
}

// peopleOverride keeps the people whose ids the plugin's users list
// still has, in Clack's order.
func (d *Directories) peopleOverride(p slackc.Props, us []core.User) []core.User {
	if !p.Has("users") {
		return us
	}
	keep := map[string]bool{}
	for _, x := range p.List("users") {
		switch x := x.(type) {
		case slackc.Props:
			keep[x.StrOr("id", "")] = true
		case map[string]any:
			keep[slackc.Props(x).StrOr("id", "")] = true
		}
	}
	d.pusers = d.pusers[:0]
	for _, u := range us {
		if keep[u.ID] {
			d.pusers = append(d.pusers, u)
		}
	}
	return d.pusers
}

// ---- Huddles ----
//
// The live call's components (HuddleMvaWindowTitle, HuddleBottomBarContent,
// HuddleRecordingIndicator, BaseDrawRenderer, HuddleMiniPanel) are patch
// points in huddleui's call window and sidebar bar. A live huddle's card
// on the Huddles page keeps the join point:
//
//	HuddleInviteWindowWithPreviewContent the card's Join Huddle (onHuddleJoin)

func roomChannel(r huddleRoom) string {
	if len(r.Channels) > 0 {
		return r.Channels[0]
	}
	return ""
}

// huddleBase is the props every huddle point gets.
func huddleBase(r huddleRoom, part string) slackc.Props {
	return slackc.Props{"$key": r.ID + "/" + part, "huddleId": r.ID, "channelId": roomChannel(r), "isActive": r.Active}
}

// joinPoint is HuddleInviteWindowWithPreviewContent {channelId, huddleId,
// onHuddleJoin} around the live card's Join Huddle: its click joins
// through the onHuddleJoin a plugin left (BetterHuddles notes the
// preview's devices, then calls Clack's).
func (v *Huddles) joinPoint(gtx C, r huddleRoom, w W) D {
	return slackc.RenderLazy(gtx, "HuddleInviteWindowWithPreviewContent", func() slackc.Props {
		p := huddleBase(r, "join")
		id := r.ID
		p["onHuddleJoin"] = func() { v.join(id) }
		return p
	}, func(gtx C, p slackc.Props) D {
		if f, ok := p.Func("onHuddleJoin"); ok {
			if jf, ok := f.(slackc.JSFunc); ok {
				if v.joinFn == nil {
					v.joinFn = map[string]slackc.JSFunc{}
				}
				v.joinFn[r.ID] = jf
			} else {
				delete(v.joinFn, r.ID)
			}
		} else {
			delete(v.joinFn, r.ID)
		}
		return w(gtx)
	})
}

// joinClicked is a click on a live card's Join Huddle: through the
// plugin's onHuddleJoin when the Join point is patched, else straight to
// join.
func (v *Huddles) joinClicked(id string) {
	if f, ok := v.joinFn[id]; ok && f.ID != 0 {
		f.Call()
		return
	}
	v.join(id)
}

// join is the card's Join Huddle (use_on_start_or_join_huddle_with_speedbump,
// entry point huddles_page_live_huddle_card).
func (v *Huddles) join(id string) {
	r, ok := v.roomByID(id)
	if !ok || roomChannel(r) == "" {
		huddleAttempt(v.h, v.tt, startHuddleArgs{HuddleID: id})
		return
	}
	v.joinOrStart(roomChannel(r), &r, "huddles_page_live_huddle_card")
}

func (v *Huddles) roomByID(id string) (huddleRoom, bool) {
	v.mu.Lock()
	r, ok := v.live[id]
	if info, has := v.info[id]; has {
		if len(info.Channels) == 0 {
			info.Channels = r.Channels
		}
		if len(info.Participants) == 0 {
			info.Participants = r.Participants
		}
		r, ok = info, true
	}
	if !ok {
		for _, h := range v.hist.huddles {
			if h.ID == id {
				r, ok = h, true
				break
			}
		}
	}
	v.mu.Unlock()
	return r, ok
}
