package core

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// The Activity inbox against internal/fakeslack's feed (Size.Views): one
// entry per item type, made-up content only.

func actFake(t *testing.T) (*App, *fakeslack.Server) {
	t.Helper()
	sz := fakeslack.Small
	sz.Views = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	return New(slack.New(fs.Creds()), store.New("")), fs
}

// "Clear all before…" is activity.clearBefore {before_ts, filters}: the
// older entries leave the inbox and show under Cleared items.
func TestActivityClearBefore(t *testing.T) {
	a, fs := actFake(t)
	ctx := context.Background()
	if err := a.ClearActivityBefore(ctx, "1762700400.000100", nil); err != nil {
		t.Fatal(err)
	}
	if err := a.ClearActivityBefore(ctx, "1762700400.000100", &ActivityFilters{EntryTypes: []string{"at_user"}, UnreadOnly: true}); err != nil {
		t.Fatal(err)
	}
	ws := fs.ActivityWrites()
	if len(ws) != 2 || ws[0].Method != "activity.clearBefore" || ws[0].Form.Get("before_ts") != "1762700400.000100" || ws[0].Form.Has("filters") {
		t.Fatalf("writes %+v", ws)
	}
	var f map[string]any
	if err := json.Unmarshal([]byte(ws[1].Form.Get("filters")), &f); err != nil || f["unread_only"] != true || f["entry_types"] == nil {
		t.Errorf("filters %q (%v)", ws[1].Form.Get("filters"), err)
	}
	page, _ := a.Activity(ctx, ActivityOpts{View: "all"})
	for _, it := range page.Items {
		if it.FeedTS < "1762700400.000100" {
			t.Errorf("%s (%s) still in the inbox", it.Key, it.FeedTS)
		}
	}
	cleared, _ := a.Activity(ctx, ActivityOpts{View: "all", Archived: true})
	if len(cleared.Items) == 0 || len(cleared.Items) != len(fs.ActivityArchived()) {
		t.Errorf("cleared items %d, archived %v", len(cleared.Items), fs.ActivityArchived())
	}
}

// The layout toggle round-trips through Slack's global prefs:
// activity.views' prefs.density, activity.prefs.update {density}.
func TestActivityDensityRoundTrip(t *testing.T) {
	a, fs := actFake(t)
	ctx := context.Background()
	dense, ok, err := a.ActivityDensity(ctx)
	if err != nil || !ok || dense {
		t.Fatalf("first read: dense %v ok %v err %v, want Detailed", dense, ok, err)
	}
	saved, err := a.SetActivityDensity(ctx, true)
	if err != nil || !saved {
		t.Fatalf("SetActivityDensity: saved %v err %v", saved, err)
	}
	ws := fs.ActivityWrites()
	if len(ws) != 1 || ws[0].Method != "activity.prefs.update" || ws[0].Form.Get("density") != "dense" {
		t.Fatalf("writes %+v", ws)
	}
	if dense, ok, _ := a.ActivityDensity(ctx); !ok || !dense {
		t.Errorf("after saving Dense: dense %v ok %v", dense, ok)
	}
	// without activity_global_settings Slack keeps the All view's density
	// in the page only, and reads the All view's own density
	a.SetExperimentGroup("activity_global_settings", "off")
	if saved, err := a.SetActivityDensity(ctx, false); saved || err != nil {
		t.Errorf("flag off: saved %v err %v, want nothing written", saved, err)
	}
	if len(fs.ActivityWrites()) != 1 {
		t.Errorf("flag off wrote: %+v", fs.ActivityWrites())
	}
}

// Karim, 2026-11-13: "i have like 27 notifs and it shows 3 sometimes".
// With ~30 unread mentions over pages of 20 (and string invites in the
// feed, which used to fail a page and stop the paging), every entry
// comes back by its cursor, Unreads on and off, and the rail's badge
// (activity_v2 summed over the badged types) is the number of unread
// rows of those types the list shows.
func TestActivityBadgeAgreesWithPagedList(t *testing.T) {
	a, fs := actFake(t)
	fs.SetActivityInviteIDs(true)
	const bulk = 30
	fs.SetActivityBulk(bulk)
	ctx := context.Background()
	all := func(unread bool) []ActivityItem {
		var out []ActivityItem
		cursor := ""
		for range 20 {
			p, err := a.Activity(ctx, ActivityOpts{View: "all", Unread: unread, Limit: 20, Cursor: cursor})
			if err != nil {
				t.Fatalf("unread %v, cursor %q: %v", unread, cursor, err)
			}
			out = append(out, p.Items...)
			if p.Next == "" {
				return out
			}
			cursor = p.Next
		}
		t.Fatal("the feed never ended")
		return nil
	}
	for _, unread := range []bool{false, true} {
		items := all(unread)
		n := 0
		for _, it := range items {
			if strings.HasPrefix(it.Key, "fa-bulk-") {
				n++
			}
		}
		if n != bulk {
			t.Errorf("unread %v: %d of the %d bulk mentions over %d rows", unread, n, bulk, len(items))
		}
		if len(items) < bulk+5 {
			t.Errorf("unread %v: %d rows", unread, len(items))
		}
	}
	a.refreshCounts(ctx)
	types := a.activityBadgeTypes()
	want := 0
	for _, it := range all(false) {
		if it.Unread && types[it.Type] && it.Type != "message_reaction" {
			want++
		}
	}
	// the badge counts system alerts (9OWn j, under
	// generic_system_user_alert), which the All feed's types don't ask
	// for (hgTi j): they come in live. The fixture's unread ones, read by
	// their own type
	if types["generic_system_alert"] {
		p, err := a.Activity(ctx, ActivityOpts{Types: "generic_system_alert", Unread: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range p.Items {
			if it.Unread {
				want++
			}
		}
	}
	if got := a.ActivityBadgeCount(); got != want || got < bulk {
		t.Errorf("badge %d, the list's unread badged rows %d (bulk %d)", got, want, bulk)
	}
}

// The events Activity orders against its entries (activity_later.go): the
// badges' counts, zero or not, and a clear-all's undo toast come out after
// an entry the socket sent before them, however long that entry's lookups
// take, and in socket order; with no entry pending they go out at once,
// before handle returns. The busy paths were reached only by scheduling
// luck (α.110's review). Synthetic data only.

// Karim, 2026-11-12: every reply in a thread they were in showed in
// Activity twice, as a mention (@) and as the thread. The server pushes a
// thread_reply entry per reply next to the thread's thread_v2 bundle;
// Slack's activityUpdatedV2 drops every type outside its J list, and
// getActivityIconType draws an unknown type with the @ glyph.

func threadV2Entry(ch, thread, latest string) map[string]any {
	return map[string]any{"type": "activity", "subtype": "activity_updated", "entry": map[string]any{
		"key": "thread_v2-" + ch + "-" + thread, "feed_ts": latest, "is_unread": true,
		"item": map[string]any{"type": "thread_v2", "bundle_info": map[string]any{"payload": map[string]any{
			"thread_entry": map[string]any{"channel_id": ch, "thread_ts": thread, "latest_ts": latest, "unread_msg_count": 1}}}}}}
}

func threadReplyEntry(ch, thread, ts, author string) map[string]any {
	return map[string]any{"type": "activity", "subtype": "activity_updated", "entry": map[string]any{
		"key": "thread_reply-" + ch + "-" + ts, "feed_ts": ts, "is_unread": true,
		"item": map[string]any{"type": "thread_reply", "message": map[string]any{
			"ts": ts, "channel": ch, "thread_ts": thread, "author_user_id": author, "is_broadcast": false}}}}
}

func TestActivityThreadReplyNotAMention(t *testing.T) {
	for _, tc := range []struct {
		name            string
		started         bool // the viewer's own thread, else one they follow
		replyEntryFirst bool
	}{
		{"own thread, thread_reply first", true, true},
		{"own thread, thread_v2 first", true, false},
		{"followed thread, thread_reply first", false, true},
		{"followed thread, thread_v2 first", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, fs, log := rtApp(t)
			ch := fixtureCh
			p, _, _ := threadFixture(a, ch)
			if tc.started {
				a.S.Mutate(ch, p.TS, func(m *slack.Message) { m.User = fakeslack.SelfID; m.Subscribed = true })
			} else {
				a.S.Mutate(ch, p.TS, func(m *slack.Message) { m.Subscribed = true })
			}
			before := a.Count(ch).Mentions
			// no mention of the viewer, but the channel's name and a word
			// like it, as in Karim's reply
			r := slack.Message{TS: fmtTS(time.Now().Unix() - 30), ThreadTS: p.TS, User: "U0FAKE00003",
				Text: "Clack does this, and clack does that"}
			fs.Push(map[string]any{"type": "message", "channel": ch, "ts": r.TS, "thread_ts": p.TS, "user": r.User,
				"text": r.Text, "parent_user_id": map[bool]string{true: fakeslack.SelfID, false: p.User}[tc.started], "event_ts": r.TS})
			evs := []map[string]any{threadReplyEntry(ch, p.TS, r.TS, r.User), threadV2Entry(ch, p.TS, r.TS)}
			if !tc.replyEntryFirst {
				evs[0], evs[1] = evs[1], evs[0]
			}
			for _, ev := range evs {
				fs.Push(ev)
			}
			flush(t, a, fs, log)
			// let the activity items hydrate (activityItems fetches the messages)
			log.wait(t, "the thread_v2 item", func(evs []Event) bool {
				for _, ev := range evs {
					if ev.Type == "activity" && ev.Activity != nil && ev.Activity.Type == "thread_v2" {
						return true
					}
				}
				return false
			})
			flush(t, a, fs, log)
			rows := 0
			for _, ev := range log.all() {
				switch {
				case ev.Type == "activity" && ev.Activity != nil:
					rows++
					if ev.Activity.Type != "thread_v2" {
						t.Errorf("a realtime %q item reached the views", ev.Activity.Type)
					}
				case ev.Type == "activity" && ev.Name == "activity_updated":
					t.Errorf("an activity_updated event without its item reached the views")
				case ev.Type == "message" && ev.TS == r.TS:
					if ev.Mention {
						t.Error("the reply counts as a mention")
					}
					if ev.Msg == nil || a.MentionsViewerInReply(ev.Msg) {
						t.Error("the reply would notify as a mention (replyNotifies)")
					}
				}
			}
			if rows != 1 {
				t.Errorf("%d realtime activity rows, want 1 (the thread)", rows)
			}
			if got := a.Count(ch).Mentions; got != before {
				t.Errorf("mention count %d → %d for a reply without a mention", before, got)
			}
		})
	}
}

// The control: a reply that @-mentions the viewer is a mention (at_user,
// with the thread_v2 next to it, as Slack lists both).
func TestActivityThreadReplyWithMention(t *testing.T) {
	a, fs, log := rtApp(t)
	ch := fixtureCh
	p, _, _ := threadFixture(a, ch)
	r := slack.Message{TS: fmtTS(time.Now().Unix() - 30), ThreadTS: p.TS, User: "U0FAKE00003", Text: "hey <@" + fakeslack.SelfID + ">"}
	fs.Push(map[string]any{"type": "message", "channel": ch, "ts": r.TS, "thread_ts": p.TS, "user": r.User, "text": r.Text, "event_ts": r.TS})
	fs.Push(map[string]any{"type": "activity", "subtype": "activity_updated", "entry": map[string]any{
		"key": "at_user-" + r.TS, "feed_ts": r.TS, "is_unread": true,
		"item": map[string]any{"type": "at_user", "message": map[string]any{"ts": r.TS, "channel": ch, "thread_ts": p.TS, "author_user_id": r.User}}}})
	fs.Push(threadV2Entry(ch, p.TS, r.TS))
	log.wait(t, "both items", func(evs []Event) bool {
		n := 0
		for _, ev := range evs {
			if ev.Type == "activity" && ev.Activity != nil {
				n++
			}
		}
		return n == 2
	})
	for _, ev := range log.all() {
		if ev.Type == "message" && ev.TS == r.TS && (!ev.Mention || ev.Msg == nil || !a.MentionsViewerInReply(ev.Msg)) {
			t.Error("an @-mention in a reply isn't a mention")
		}
	}
}

// The views audit (2026-11-09) against internal/fakeslack's views
// fixtures: synthetic threads and drafts only.

// UnscheduleDraft is Slack's "Cancel schedule and save to drafts": the
// scheduled message is updated with date_scheduled 0 and stays as a
// draft with its text and destination.
func TestUnscheduleDraft(t *testing.T) {
	sz := fakeslack.Small
	sz.Views = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	var mu sync.Mutex
	var forms []url.Values
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method == "drafts.update" {
			mu.Lock()
			forms = append(forms, f)
			mu.Unlock()
		}
		return nil, false
	})
	ctx := context.Background()
	a := New(slack.New(fs.Creds()), store.New(""))
	ds, err := a.Drafts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var sched *Draft
	for i := range ds {
		if ds[i].DateScheduled > 0 && ds[i].ThreadTS == "" {
			sched = &ds[i]
		}
	}
	if sched == nil {
		t.Fatalf("no scheduled message in %+v", ds)
	}
	d, err := a.UnscheduleDraft(ctx, sched.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != sched.ID || d.DateScheduled != 0 || d.Channel != fakeslack.ViewsChannel {
		t.Fatalf("unscheduled draft %+v", d)
	}
	mu.Lock()
	if len(forms) != 1 || forms[0].Get("date_scheduled") != "0" || forms[0].Get("draft_id") != sched.ID {
		t.Fatalf("drafts.update forms %v, want one with date_scheduled 0", forms)
	}
	mu.Unlock()
	for _, sd := range fs.LiveDrafts() {
		if sd.ID == sched.ID && sd.DateScheduled != 0 {
			t.Fatalf("server still has it scheduled: %+v", sd)
		}
	}
	ds, _ = a.Drafts(ctx)
	for _, x := range ds {
		if x.ID == sched.ID && (x.DateScheduled != 0 || x.Text != "a synthetic scheduled update") {
			t.Fatalf("reloaded %+v", x)
		}
	}
}

// Activity asks activity.feed with the web client's params (captured from
// the Activity inbox on 2026-11-09): limit 20 and the automation and
// Salesforce flags off.
func TestActivityFeedParams(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	got := make(chan url.Values, 1)
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method == "activity.feed" {
			select {
			case got <- f:
			default:
			}
			return map[string]any{"ok": true, "items": []any{}}, true
		}
		return nil, false
	})
	a := New(slack.New(fs.Creds()), store.New(""))
	if _, err := a.Activity(context.Background(), ActivityOpts{View: "all"}); err != nil {
		t.Fatal(err)
	}
	f := <-got
	want := map[string]string{"limit": "20", "mode": "chrono_v1", "archive_only": "false", "unread_only": "false",
		"priority_only": "false", "is_activity_inbox": "true", "only_salesforce_channels": "false",
		"exclude_automations": "false", "automations_only": "false"}
	for k, v := range want {
		if f.Get(k) != v {
			t.Errorf("activity.feed %s = %q, want %q", k, f.Get(k), v)
		}
	}
	if f.Get("types") != activityTypes["all"] {
		t.Errorf("types = %q", f.Get("types"))
	}
}

func TestActivityInviteActivityEvents(t *testing.T) {
	// Every fixture entry comes back located and, when it is about a message,
	// hydrated through messages.list.
	t.Run("ActivityFakeslackFeed", func(t *testing.T) {
		a, _ := actFake(t)
		ctx := context.Background()
		page, err := a.Activity(ctx, ActivityOpts{View: "all"})
		if err != nil {
			t.Fatal(err)
		}
		keys := map[string]*ActivityItem{}
		for i := range page.Items {
			keys[page.Items[i].Key] = &page.Items[i]
		}
		// generic_system_alert and team_joiner_invite aren't in the all view's
		// types (Ku1y j, build c07ab895506f, never asks for team_joiner_invite)
		for _, k := range fakeslack.ActivityKeys() {
			if keys[k] == nil && k != "fa-alert" && k != "fa-joiner" {
				t.Errorf("%s missing from the all view", k)
			}
		}
		every, err := a.Activity(ctx, ActivityOpts{Types: "generic_system_alert,team_joiner_invite"})
		if err != nil || len(every.Items) != 2 {
			t.Errorf("explicit types: %d items (%v), want the alert and the joiner", len(every.Items), err)
		}
		for _, k := range []string{"fa-at-user", "fa-at-channel", "fa-at-group", "fa-keyword", "fa-reaction", "fa-channel", "fa-dm", "fa-invite", "fa-reminder"} {
			if it := keys[k]; it != nil && it.Msg == nil {
				t.Errorf("%s: message not hydrated (%s %s)", k, it.Channel, it.TS)
			}
		}
		if it := keys["fa-reaction"]; it != nil && (it.Reaction == nil || it.Reaction.User != "U0FAKE00001" || it.Msg == nil || len(it.Msg.Reactions) == 0) {
			t.Errorf("fa-reaction: %+v", it)
		}
		if it := keys["fa-ext-invite"]; it != nil && (it.Team != "Partner Co" || it.Title != "synthetic-partners") {
			t.Errorf("fa-ext-invite: team %q title %q", it.Team, it.Title)
		}
		if it := keys["fa-reminder-plain"]; it != nil && (it.ReminderItem != "reminder" || it.Text != "water the synthetic plants") {
			t.Errorf("fa-reminder-plain: %q %q", it.ReminderItem, it.Text)
		}
	})

	// The tabs' types, Unreads and Mark as read / unread round-trip through
	// the fixture like Slack's server.
	t.Run("ActivityFakeslackFiltersAndReads", func(t *testing.T) {
		a, fs := actFake(t)
		ctx := context.Background()
		page, err := a.Activity(ctx, ActivityOpts{View: "mentions"})
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range page.Items {
			if !strings.Contains(activityTypes["mentions"], it.Type) {
				t.Errorf("mentions view returned %s (%s)", it.Key, it.Type)
			}
		}
		if len(page.Items) != 4 {
			t.Errorf("mentions: %d items, want 4", len(page.Items))
		}
		unread, err := a.Activity(ctx, ActivityOpts{View: "all", Unread: true})
		if err != nil {
			t.Fatal(err)
		}
		var target ActivityItem
		for _, it := range unread.Items {
			if !it.Unread {
				t.Errorf("unread_only returned read %s", it.Key)
			}
			if it.Key == "fa-at-user" {
				target = it
			}
		}
		if target.Key == "" {
			t.Fatal("fa-at-user isn't unread")
		}
		if err := a.MarkActivityRead(ctx, target); err != nil {
			t.Fatal(err)
		}
		again, _ := a.Activity(ctx, ActivityOpts{View: "all", Unread: true})
		for _, it := range again.Items {
			if it.Key == target.Key {
				t.Error("fa-at-user still unread after activity.markRead")
			}
		}
		if err := a.MarkActivityUnread(ctx, target); err != nil {
			t.Fatal(err)
		}
		ws := fs.ActivityWrites()
		if len(ws) != 2 || ws[0].Method != "activity.markRead" || ws[0].Form.Get("key") != "fa-at-user" || ws[0].Form.Get("feed_ts") != target.FeedTS ||
			ws[1].Method != "activity.markUnread" {
			t.Errorf("writes %+v", ws)
		}
	})

	// Slack's feed sends item.invite as a string: the joiner's user id for
	// team_joiner_invite, the connect invite's id for external invites
	// (/29I, rZx3 senderId: t.invite, oC getConnectInviteById). Karim's
	// Activity failed on it every time, with the Unreads filter on and off
	// (2026-11-13): "json: cannot unmarshal string into Go struct field
	// .items.item.invite of type core.actInvite". Both of the All tab's
	// requests load, and the invites come from connectInvites.list as
	// Slack's inbox reads them.
	t.Run("ActivityStringInviteAllAndUnreads", func(t *testing.T) {
		for _, unread := range []bool{false, true} {
			name := map[bool]string{false: "all", true: "all+unreads"}[unread]
			t.Run(name, func(t *testing.T) {
				a, fs := actFake(t)
				fs.SetActivityInviteIDs(true)
				ctx := context.Background()
				page, err := a.Activity(ctx, ActivityOpts{View: "all", Unread: unread})
				if err != nil {
					t.Fatalf("the All tab (unread %v) failed: %v", unread, err)
				}
				keys := map[string]*ActivityItem{}
				for i := range page.Items {
					keys[page.Items[i].Key] = &page.Items[i]
				}
				for _, k := range []string{"fa-ext-invite", "fa-ext-dm-invite"} {
					it := keys[k]
					if it == nil {
						t.Errorf("%s missing", k)
						continue
					}
					if it.Invite == nil || it.Invite.Sig == "" || it.Invite.TeamID != fakeslack.ExternalTeamID || it.Actor != "U0PARTNER1" {
						t.Errorf("%s: invite not read from connectInvites.list: %+v (actor %q)", k, it.Invite, it.Actor)
					}
				}
				if it := keys["fa-ext-invite"]; it != nil && (it.Title != "synthetic-partners" || it.Invite == nil || it.Invite.ID != fakeslack.ActivityInviteChannel) {
					t.Errorf("fa-ext-invite: title %q invite %+v", it.Title, it.Invite)
				}
				w := actWrite(t, fs, "connectInvites.list")
				if w.Form.Get("direction") != "incoming" || w.Form.Get("reason") != "slack-connect-fetch-invites-for-activity-feed" ||
					w.Form.Get("invite_types") != `["channel","im"]` {
					t.Errorf("connectInvites.list %v", w.Form)
				}
				if unread {
					for _, it := range page.Items {
						if !it.Unread {
							t.Errorf("%s is read under Unreads", it.Key)
						}
					}
				}
				// the joiner (the All feed never asks for team_joiner_invite)
				j, err := a.Activity(ctx, ActivityOpts{Types: "team_joiner_invite", Unread: unread})
				if err != nil || len(j.Items) != 1 || j.Items[0].Actor != "U0FAKE00002" {
					t.Errorf("team_joiner_invite: %+v %v, want the joiner U0FAKE00002 from item.invite", j.Items, err)
				}
			})
		}
	})

	// One odd entry never fails the page: a field of another type than
	// Clack's decodes as missing, an entry that isn't an object is skipped,
	// and the rest of the page is intact.
	t.Run("ActivityOddEntriesKeepThePage", func(t *testing.T) {
		body := `{"items":[
		{"key":"a","feed_ts":"1.1","is_unread":true,"item":{"type":"at_user","message":{"ts":"1.1","channel":"C1","author_user_id":"U1"}}},
		{"key":"b","feed_ts":"1.2","is_unread":"yes","item":{"type":"team_joiner_invite","invite":"U2","team_joiner_invite_payload":{"channel_id":"C1","is_reminder":"no"}}},
		"not an entry",
		null,
		{"key":"c","feed_ts":"1.3","is_unread":true,"item":{"type":"thread_v2","bundle_info":{"unread_count":"3","payload":{"thread_entry":{"channel_id":"C1","latest_ts":"1.3","thread_ts":"1.0","unread_msg_count":2}}}}},
		{"key":"d","feed_ts":"1.4","is_unread":true,"item":{"type":"external_channel_invite","invite":7}},
		{"key":"e","feed_ts":"1.5","is_unread":true,"item":{"type":"external_dm_invite","invite":{"id":"I5","date_invalid":"soon","inviting_user":{"id":"U9"}}}},
		{"key":"f","feed_ts":"1.6","is_unread":true,"item":{"type":"keyword","message":"C1/1.6"}}
	]}`
		var feed struct {
			Items []activityRaw `json:"items"`
		}
		if err := json.Unmarshal([]byte(body), &feed); err != nil {
			t.Fatalf("the page failed: %v", err)
		}
		got := map[string]ActivityItem{}
		for i := range feed.Items {
			if feed.Items[i].skip {
				continue
			}
			it, _ := activityItem(&feed.Items[i])
			got[it.Key] = it
		}
		if len(got) != 6 {
			t.Fatalf("%d entries, want 6 (the string and null skipped): %v", len(got), got)
		}
		if it := got["a"]; it.Channel != "C1" || it.TS != "1.1" || it.Author != "U1" {
			t.Errorf("a: %+v", it)
		}
		if it := got["b"]; it.Actor != "U2" || it.Channel != "C1" {
			t.Errorf("b: the joiner from item.invite: %+v", it)
		}
		if it := got["c"]; it.Channel != "C1" || it.ThreadTS != "1.0" || it.Count != 2 {
			t.Errorf("c: the thread kept the rest of its bundle: %+v", it)
		}
		if it := got["d"]; it.Invite != nil || it.InviteID != "" {
			t.Errorf("d: a numeric invite is no invite: %+v", it)
		}
		if it := got["e"]; it.Invite == nil || it.Invite.ID != "I5" || it.Actor != "U9" {
			t.Errorf("e: the invite object kept its other fields: %+v", it.Invite)
		}
		if it := got["f"]; it.Type != "keyword" {
			t.Errorf("f: %+v", it)
		}
	})

	// A realtime entry with an odd shape still reaches the views: it used to
	// decode as an empty entry and be dropped as `activity_updated ""`
	// (Karim: "i got a ping but it didnt show up in activity", 2026-11-13).
	t.Run("ActivityRealtimeOddShapeArrives", func(t *testing.T) {
		_, fs, log := rtApp(t)
		ch := fixtureCh
		push := func(key, ts string, item map[string]any) {
			fs.Push(map[string]any{"type": "activity", "subtype": "activity_updated", "key": key, "entry": map[string]any{
				"key": key, "feed_ts": ts, "is_unread": true, "item": item}})
		}
		push("ping-1", "1762709000.000100", map[string]any{"type": "at_user", "invite": "I0ODD",
			"message": map[string]any{"ts": "1762709000.000100", "channel": ch, "author_user_id": "U0FAKE00003"}})
		push("ping-2", "1762709001.000100", map[string]any{"type": "prejoin_dm_welcome_party_alert",
			"prejoin_dm_welcome_party_payload": map[string]any{"channel_id": ch, "is_reminder": "sometimes"}})
		// activityUpdatedV2 (c07ab895506f) drops team_joiner_invite: not in its
		// allow-list. Events apply in order, so once ping-3 is in, ping-joiner
		// was handled.
		push("ping-joiner", "1762709002.000100", map[string]any{"type": "team_joiner_invite", "invite": "U0FAKE00003",
			"team_joiner_invite_payload": map[string]any{"channel_id": ch, "is_reminder": "sometimes"}})
		push("ping-3", "1762709003.000100", map[string]any{"type": "at_user",
			"message": map[string]any{"ts": "1762709003.000100", "channel": ch, "author_user_id": "U0FAKE00003"}})
		log.wait(t, "the realtime entries", func(evs []Event) bool {
			n := 0
			for _, ev := range evs {
				if ev.Type == "activity" && ev.Activity != nil && (ev.Activity.Key == "ping-1" || ev.Activity.Key == "ping-2" || ev.Activity.Key == "ping-3") {
					n++
				}
			}
			return n == 3
		})
		for _, ev := range log.all() {
			if ev.Type != "activity" || ev.Activity == nil {
				continue
			}
			switch it := ev.Activity; it.Key {
			case "ping-1":
				if it.Type != "at_user" || it.Channel != ch || it.Author != "U0FAKE00003" || !it.Unread {
					t.Errorf("ping-1: %+v", it)
				}
			case "ping-2":
				if it.Type != "prejoin_dm_welcome_party_alert" || it.Channel != ch {
					t.Errorf("ping-2: %+v", it)
				}
			case "ping-joiner":
				t.Errorf("a realtime team_joiner_invite reached the views: %+v", it)
			}
		}
	})

	// The channel invite's Accept against fakeslack (dcZX, Me1V, I6kl, WlHm,
	// nZov; docs/ACTIVITY.md "Accepting a Slack Connect channel invite"):
	// the eligibility read with its args, the Grid retry on the accepted
	// workspace, acceptSharedInvite's snake-cased args, joinConnectedShared,
	// and connectInvites.list read back pending (both organisations still to
	// review) and approved.
	t.Run("ConnectChannelAcceptRoundTrip", func(t *testing.T) {
		a, fs := actFake(t)
		ctx := context.Background()
		el, err := a.ChannelInviteEligible(ctx, fakeslack.ActivityInviteChannelSig)
		if err != nil || !el.IsEligible || el.RequiredPrivacy() != "" || el.CanJoinChannel() {
			t.Fatalf("eligibility %+v %v", el, err)
		}
		w := actWrite(t, fs, "conversations.sharedInviteAcceptanceEligibility")
		if w.Form.Get("sig") != fakeslack.ActivityInviteChannelSig || w.Form.Get("include_eligible_alternative_actions") != "true" ||
			w.Form.Get("reason") != "fetch-and-upsert-channel-acceptance-eligibility" || w.Form.Has("team_id") {
			t.Errorf("eligibility args %v", w.Form)
		}

		// grid_workspace_required: asked again on the workspace the user
		// accepted on (accepting_sub_team)
		fs.SetChannelInviteEligibility(map[string]any{"is_eligible": false, "reason": "grid_workspace_required", "team_id": fakeslack.TeamID,
			"connect_invite": map[string]any{"acceptances": []any{map[string]any{"accepting_team": map[string]any{"id": fakeslack.TeamID},
				"accepting_sub_team": map[string]any{"id": "T0FAKESUB1"}}}}})
		if _, err := a.ChannelInviteEligible(ctx, fakeslack.ActivityInviteChannelSig); err != nil {
			t.Fatal(err)
		}
		if w := actWrite(t, fs, "conversations.sharedInviteAcceptanceEligibility"); w.Form.Get("team_id") != "T0FAKESUB1" {
			t.Errorf("the Grid retry's team_id %q", w.Form.Get("team_id"))
		}
		// the requirements and the alternatives
		fs.SetChannelInviteEligibility(map[string]any{"is_eligible": true, "requirements": map[string]any{"channel_privacy": map[string]any{"privacy": "private"}}})
		if el, _ := a.ChannelInviteEligible(ctx, fakeslack.ActivityInviteChannelSig); el.RequiredPrivacy() != "private" {
			t.Errorf("required privacy %q", el.RequiredPrivacy())
		}
		fs.SetChannelInviteEligibility(map[string]any{"is_eligible": false, "alternative_actions": map[string]any{"join_channel": map[string]any{}}})
		if el, _ := a.ChannelInviteEligible(ctx, fakeslack.ActivityInviteChannelSig); !el.CanJoinChannel() {
			t.Error("join_channel alternative not read")
		}
		if err := a.JoinConnectedChannel(ctx, fakeslack.ActivityInviteChannelSig, fakeslack.ActivityInviteChannel); err != nil {
			t.Fatal(err)
		}
		if w := actWrite(t, fs, "conversations.joinConnectedShared"); w.Form.Get("reason") != "slack-connect-accept-channel-invite-join-channel" ||
			w.Form.Get("invite_id") != fakeslack.ActivityInviteChannel || w.Form.Get("sig") != fakeslack.ActivityInviteChannelSig {
			t.Errorf("joinConnectedShared %v", w.Form)
		}
		fs.SetChannelInviteEligibility(nil)

		if _, err := a.AcceptConnectChannelInvite(ctx, AcceptChannelInviteOpts{Sig: fakeslack.ActivityInviteChannelSig,
			InviteID: fakeslack.ActivityInviteChannel, ChannelName: "partners-shared", Private: true}); err != nil {
			t.Fatal(err)
		}
		w = actWrite(t, fs, "conversations.acceptSharedInvite")
		for k, want := range map[string]string{"reason": "slack-connect-accept-channel-invite", "sig": fakeslack.ActivityInviteChannelSig,
			"invite_id": fakeslack.ActivityInviteChannel, "channel_name": "partners-shared", "is_private": "true", "free_trial_accepted": "false"} {
			if got := w.Form.Get(k); got != want {
				t.Errorf("acceptSharedInvite %s = %q, want %q", k, got, want)
			}
		}
		if w.Form.Has("team_id") {
			t.Error("team_id sent for the current workspace")
		}

		st, err := a.ConnectChannelInvite(ctx, fakeslack.ActivityInviteChannel)
		if err != nil || !st.Found {
			t.Fatalf("connectInvites.list %+v %v", st, err)
		}
		if st.Approved || st.ChannelID != fakeslack.ActivityInviteChannelID || st.ChannelName != "partners-shared" || !st.ChannelPrivate ||
			!slices.Equal(st.PendingTeams, []string{fakeslack.TeamID, fakeslack.ExternalTeamID}) || st.InvitingTeam != "Partner Co" {
			t.Errorf("pending invite %+v", st)
		}
		if w := actWrite(t, fs, "connectInvites.list"); w.Form.Get("invite_ids") != `["`+fakeslack.ActivityInviteChannel+`"]` ||
			w.Form.Get("invite_types") != `["channel"]` || w.Form.Get("reason") != "open-welcome-modal" {
			t.Errorf("connectInvites.list %v", w.Form)
		}
		fs.SetChannelInviteApproved(true)
		if st, _ := a.ConnectChannelInvite(ctx, fakeslack.ActivityInviteChannel); !st.Approved || len(st.PendingTeams) != 0 {
			t.Errorf("approved invite %+v", st)
		}
	})
}

func TestActivityOrderedEventsWaitForPendingEntry(t *testing.T) {
	a, fs := actFake(t)
	a.SetExperimentGroup("activity_inbox", "on") // the badges are activity_v2's
	t.Cleanup(func() { a.ClearExperimentGroup("activity_inbox") })
	evs, stop := a.Subscribe()
	defer stop()
	// the entry's users/info is held until released
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	fs.SetEdgeHook(func(method string, _ map[string]json.RawMessage) (any, bool) {
		if method == "edge/users/info" {
			<-release
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetEdgeHook(nil) })

	js := func(v map[string]any) json.RawMessage {
		b, _ := json.Marshal(v)
		return b
	}
	entry := js(map[string]any{"type": "activity", "subtype": "activity_updated", "entry": map[string]any{
		"key": "fa-held", "feed_ts": "1762702100.000100", "is_unread": true,
		"item": map[string]any{"type": "at_user", "message": map[string]any{"ts": "1762700100.000100",
			"channel": fakeslack.ViewsChannel, "author_user_id": "U0HELDAUTH1"}}}})
	badges := func(n int) slack.Event {
		return slack.Event{Type: "badge_counts_updated", Raw: js(map[string]any{"type": "badge_counts_updated",
			"activity_v2": map[string]int{"at_user": n, "thread_v2": 0}})}
	}
	undo := func(key string) slack.Event {
		return slack.Event{Type: "activity_clear_all_completed", Raw: js(map[string]any{"type": "activity_clear_all_completed", "undo_key": key})}
	}
	label := func(ev Event) string {
		switch {
		case ev.Type == "activity" && ev.Name == "activity_clear_all_completed":
			return "undo " + ev.ID
		case ev.Type == "activity" && ev.ID == "fa-held":
			return "entry"
		case ev.Type == "activity_badges" && ev.Name == ActivityBadgesZero:
			return "badges zero"
		case ev.Type == "activity_badges":
			return "badges"
		}
		return ""
	}
	next := func(d time.Duration) (string, bool) {
		dl := time.After(d)
		for {
			select {
			case ev := <-evs:
				if l := label(ev); l != "" {
					return l, true
				}
			case <-dl:
				return "", false
			}
		}
	}

	a.handle(slack.Event{Type: "activity", Subtype: "activity_updated", Raw: entry})
	a.handle(badges(2))
	a.handle(badges(0))
	a.handle(undo("uk-held"))
	if l, ok := next(500 * time.Millisecond); ok {
		if l == "entry" {
			t.Fatal("the entry came out with its users/info held: the test holds nothing")
		}
		t.Fatalf("%q came out while the entry before it waited for its lookups", l)
	}
	free()
	for _, want := range []string{"entry", "badges", "badges zero", "undo uk-held"} {
		l, ok := next(10 * time.Second)
		if !ok {
			t.Fatalf("%q never came out", want)
		}
		if l != want {
			t.Fatalf("%q came out where %q should: after the entry, in socket order", l, want)
		}
	}

	// the queue idle: each goes out before handle returns
	for dl := time.Now().Add(10 * time.Second); !a.ActivitySettled(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(dl) {
			t.Fatal("the activity queue never settled")
		}
	}
	now := func() string {
		for {
			select {
			case ev := <-evs:
				if l := label(ev); l != "" {
					return l
				}
			default:
				return ""
			}
		}
	}
	a.handle(badges(0))
	if l := now(); l != "badges zero" {
		t.Errorf("with no entry pending the badges' zero didn't go out at once (got %q)", l)
	}
	a.handle(undo("uk-idle"))
	if l := now(); l != "undo uk-idle" {
		t.Errorf("with no entry pending the clear-all's undo didn't go out at once (got %q)", l)
	}
}
