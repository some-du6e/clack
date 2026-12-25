package core

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// The Activity experiments (activity_agent.go) and what they change in
// core, against internal/fakeslack (Size.Views). Synthetic content only.

func itoa64(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// The synthetic feed (testdata/activity_feed.json) has one entry per item
// type the web client handles. Every one must locate its subject: the
// "all new posts" channel item (channel_entry) used to come out with no
// channel, ts or author, which drew an empty row.
func TestActivityItemShapes(t *testing.T) {
	b, err := os.ReadFile("testdata/activity_feed.json")
	if err != nil {
		t.Fatal(err)
	}
	var feed struct {
		Items []activityRaw `json:"items"`
	}
	if err := json.Unmarshal(b, &feed); err != nil {
		t.Fatal(err)
	}
	type want struct{ ch, ts, thread, author, actor, title, team, text string }
	cases := map[string]want{
		"k-channel":         {ch: "C1", ts: "1700000101.000100"},
		"k-channel-many":    {ch: "C1", ts: "1700000102.000100"},
		"k-channel-gone":    {ch: "C1", ts: "1700000199.000100"},
		"k-dm":              {ch: "D1", ts: "1700000104.000100"},
		"k-at-user":         {ch: "C1", ts: "1700000105.000100", author: "U1"},
		"k-at-channel":      {ch: "C1", ts: "1700000106.000100", author: "U2"},
		"k-at-everyone":     {ch: "C1", ts: "1700000107.000100", author: "U2"},
		"k-at-group":        {ch: "C1", ts: "1700000108.000100", author: "U1"},
		"k-keyword":         {ch: "C1", ts: "1700000109.000100", author: "U2"},
		"k-thread":          {ch: "C1", ts: "1700000111.000100", thread: "1700000110.000100"},
		"k-reaction":        {ch: "C1", ts: "1700000110.000100"},
		"k-bot":             {ch: "D1", ts: "1700000113.000100"},
		"k-invite":          {ch: "C2", ts: "1700000114.000100", author: "U1"},
		"k-quiet":           {ch: "C2", actor: "U1"},
		"k-unjoined":        {ch: "C2", ts: "1700000116.000100"},
		"k-code-review":     {ch: "C1", ts: "1700000117.000100"},
		"k-ext-channel":     {actor: "U9EXT", title: "partners", team: "Example Co", text: "come chat"},
		"k-ext-dm":          {actor: "U9EXT", team: "Example Co"},
		"k-joiner":          {ch: "C1", ts: "1700000120.000100"},
		"k-prejoin":         {ch: "D1", actor: "U2"},
		"k-list-assigned":   {actor: "U1"},
		"k-list-edited":     {actor: "U2"},
		"k-list-mention":    {actor: "U1"},
		"k-list-todo":       {},
		"k-list-approval":   {actor: "U2"},
		"k-reminder":        {ch: "C1", ts: "1700000105.000100"},
		"k-reminder-plain":  {text: "water the synthetic plants"},
		"k-calendar":        {title: "Synthetic standup"},
		"k-alert":           {title: "CHANNEL", text: "A synthetic channel was archived."},
		"k-future":          {ch: "C1", ts: "1700000131.000100", author: "U2"},
		"k-future-bare":     {},
		"k-reaction-many":   {ch: "C1", ts: "1700000132.000100"},
		"k-thread-many":     {ch: "C1", ts: "1700000135.000100", thread: "1700000134.000100"},
		"k-mpdm":            {ch: "G1", ts: "1700000137.000100"},
		"k-joiner-reminder": {ch: "C1", ts: "1700000120.000100"},
		"k-ext-revoked":     {actor: "U9EXT", title: "old-partners", team: "Example Co"},
		"k-reminder-file":   {},
		"k-mine":            {ch: "C1", ts: "1700000142.000100", author: "USELF"},
	}
	if len(feed.Items) != len(cases) {
		t.Fatalf("fixture has %d items, cases %d", len(feed.Items), len(cases))
	}
	for i := range feed.Items {
		it, _ := activityItem(&feed.Items[i])
		w, ok := cases[it.Key]
		if !ok {
			t.Errorf("no case for %s", it.Key)
			continue
		}
		got := want{it.Channel, it.TS, it.ThreadTS, it.Author, it.Actor, it.Title, it.Team, it.Text}
		if got != w {
			t.Errorf("%s (%s):\n got %+v\nwant %+v", it.Key, it.Type, got, w)
		}
		if it.Type == "" || it.FeedTS == "" {
			t.Errorf("%s lost its type or feed ts", it.Key)
		}
		// the payload fields Slack's renderers read (w4rX, wM7g, aJri)
		switch it.Key {
		case "k-joiner", "k-joiner-reminder":
			if it.JoinerReminder != (it.Key == "k-joiner-reminder") {
				t.Errorf("%s: JoinerReminder %v", it.Key, it.JoinerReminder)
			}
		case "k-ext-revoked":
			if it.InviteStatus != "revoked" {
				t.Errorf("%s: InviteStatus %q", it.Key, it.InviteStatus)
			}
		case "k-reminder", "k-reminder-plain", "k-reminder-file":
			want := map[string]string{"k-reminder": "message", "k-reminder-plain": "reminder", "k-reminder-file": "file"}[it.Key]
			if it.ReminderItem != want {
				t.Errorf("%s: ReminderItem %q, want %q", it.Key, it.ReminderItem, want)
			}
		}
	}
}

// Activity's live events and badges as Slack's (manage.go, activity_badges.go):
// the V1 allow-list without the activity inbox, is_breakthrough, and the
// All badge's kinds. Synthetic data on internal/fakeslack.

// rsDMEntry is a dm bundle's activity_updated entry for ch, and
// rsMentionEntry an at_user one; breakthrough sets is_breakthrough.
func rsDMEntry(ch, ts string, breakthrough bool) map[string]any {
	return map[string]any{"type": "activity", "subtype": "activity_updated", "entry": map[string]any{
		"key": "dm-" + ch, "feed_ts": ts, "is_unread": true, "is_breakthrough": breakthrough,
		"item": map[string]any{"type": "dm", "bundle_info": map[string]any{"payload": map[string]any{
			"dm_entry": map[string]any{"channel_id": ch, "latest_message": map[string]any{"ts": ts, "channel": ch}}}}}}}
}

func rsMentionEntry(ch, ts string, breakthrough bool) map[string]any {
	return map[string]any{"type": "activity", "subtype": "activity_updated", "entry": map[string]any{
		"key": "at_user-" + ch + "-" + ts, "feed_ts": ts, "is_unread": true, "is_breakthrough": breakthrough,
		"item": map[string]any{"type": "at_user", "message": map[string]any{"ts": ts, "channel": ch, "author_user_id": "U0FAKE00001"}}}}
}

// heard reports whether the log has an activity event for key.
func heard(evs []Event, key string) bool {
	for _, ev := range evs {
		if ev.Type == "activity" && ev.ID == key {
			return true
		}
	}
	return false
}

// The Activity rows' own actions (activity_rows.go) against
// internal/fakeslack's feed: each write's method and arguments as Slack's
// fetchers send them, and the state fakeslack keeps after it.

func actWrite(t *testing.T, fs *fakeslack.Server, method string) fakeslack.ActivityWrite {
	t.Helper()
	ws := fs.ActivityWrites()
	for i := len(ws) - 1; i >= 0; i-- {
		if ws[i].Method == method {
			return ws[i]
		}
	}
	t.Fatalf("no %s write (have %d writes)", method, len(ws))
	return fakeslack.ActivityWrite{}
}

func actItems(t *testing.T, a *App) map[string]*ActivityItem {
	t.Helper()
	page, err := a.Activity(context.Background(), ActivityOpts{View: "all"})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*ActivityItem{}
	for i := range page.Items {
		out[page.Items[i].Key] = &page.Items[i]
	}
	return out
}

// The reminder rows' saved items: saved.get by Gjwd qy's keys, Mark
// Complete (saved.update mark/todo_state completed, date_due 0) and
// Reschedule (saved.update date_due).
func TestActivityReminderWrites(t *testing.T) {
	a, fs := actFake(t)
	ctx := context.Background()
	items := actItems(t, a)
	var keys []SavedKey
	for _, k := range []string{"fa-reminder", "fa-reminder-file", "fa-reminder-plain", "fa-reminder-done"} {
		it := items[k]
		if it == nil {
			t.Fatalf("%s missing", k)
		}
		key, ok := ReminderKey(it)
		if !ok {
			t.Fatalf("%s: no saved key", k)
		}
		keys = append(keys, key)
	}
	if keys[0] != (SavedKey{ItemID: fakeslack.ViewsChannel, ItemType: "message", TS: "1762700100.000100"}) || keys[1].ItemID != fakeslack.ActivityReminderFile {
		t.Errorf("keys %+v", keys)
	}
	got, err := a.SavedGet(ctx, keys)
	if err != nil || len(got) != 4 {
		t.Fatalf("saved.get: %d items, %v", len(got), err)
	}
	by := map[string]SavedItem{}
	for _, s := range got {
		by[s.ItemID] = s
	}
	if by["Rm0FAKE2"].Completed() == false || by[fakeslack.ViewsChannel].Completed() {
		t.Errorf("states %+v", by)
	}
	if err := a.CompleteSavedItem(ctx, by[fakeslack.ViewsChannel]); err != nil {
		t.Fatal(err)
	}
	w := actWrite(t, fs, "saved.update")
	for k, want := range map[string]string{"item_type": "message", "item_id": fakeslack.ViewsChannel, "ts": "1762700100.000100",
		"mark": "completed", "todo_state": "completed", "date_due": "0"} {
		if w.Form.Get(k) != want {
			t.Errorf("Mark Complete %s = %q, want %q", k, w.Form.Get(k), want)
		}
	}
	if err := a.SetSavedItemDue(ctx, by[fakeslack.ActivityReminderFile], 1762800000); err != nil {
		t.Fatal(err)
	}
	w = actWrite(t, fs, "saved.update")
	if w.Form.Get("item_type") != "file" || w.Form.Get("date_due") != "1762800000" || w.Form.Has("ts") || w.Form.Has("mark") {
		t.Errorf("Reschedule %v", w.Form)
	}
	again, _ := a.SavedGet(ctx, keys[:2])
	for _, s := range again {
		if s.ItemType == "message" && !s.Completed() || s.ItemType == "file" && s.DateDue != 1762800000 {
			t.Errorf("after the writes: %+v", s)
		}
	}
}

// The clear-all toast's Undo (activity.clearAll {undo_key}), the
// realtime event that raises it, saved views' density
// (activity.views.update), and "Don't notify for @here and @channel".
func TestActivityClearAllViewsAndSuppress(t *testing.T) {
	a, fs := actFake(t)
	ctx := context.Background()
	evs, stop := a.Subscribe()
	defer stop()
	a.handle(slack.Event{Type: "activity_clear_all_completed", Raw: json.RawMessage(`{"type":"activity_clear_all_completed","undo_key":"uk-1"}`)})
	select {
	case ev := <-evs:
		if ev.Type != "activity" || ev.Name != "activity_clear_all_completed" || ev.ID != "uk-1" {
			t.Errorf("event %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no activity event")
	}
	if err := a.UndoClearAll(ctx, "uk-1"); err != nil {
		t.Fatal(err)
	}
	if w := actWrite(t, fs, "activity.clearAll"); w.Form.Get("undo_key") != "uk-1" || w.Form.Get("reason") != "undo-clear-all" {
		t.Errorf("clearAll %v", w.Form)
	}
	views, err := a.ActivityViews(ctx)
	if err != nil || len(views) != 4 {
		t.Fatalf("views %v %v", views, err)
	}
	var mentions ActivityView
	for _, v := range views {
		if v.Type == "mentions" {
			mentions = v
		}
	}
	if err := a.UpdateActivityView(ctx, mentions, true); err != nil {
		t.Fatal(err)
	}
	if w := actWrite(t, fs, "activity.views.update"); w.Form.Get("view_id") != mentions.ID || w.Form.Get("density") != "dense" || w.Form.Get("sort") != "newest" {
		t.Errorf("views.update %v", w.Form)
	}
	views, _ = a.ActivityViews(ctx)
	for _, v := range views {
		if want := map[bool]string{true: "dense", false: "compact"}[v.ID == mentions.ID]; v.Density != want {
			t.Errorf("view %s density %s, want %s", v.Type, v.Density, want)
		}
	}
	if err := a.SetSuppressAtChannel(ctx, fakeslack.ViewsChannel, true); err != nil {
		t.Fatal(err)
	}
	if !a.NotifyPrefs(fakeslack.ViewsChannel).SuppressAtChannel {
		t.Error("suppress_at_channel not set")
	}
}

// The read rows' marks: getYouRepliedMessageTs and the reactions you
// added, from the cached conversations.
func TestActivityRepliedReacted(t *testing.T) {
	a, _ := actFake(t)
	items := actItems(t, a)
	self := a.S.SelfID()
	msg := func(ts, user, thread string) slack.Message {
		return slack.Message{Type: "message", TS: ts, User: user, ThreadTS: thread}
	}
	a.S.SetLatest(fakeslack.ViewsChannel, []slack.Message{
		msg("1762700100.000100", "U0FAKE00001", ""), msg("1762700200.000100", "U0FAKE00002", ""),
		msg("1762700900.000100", self, ""),
	}, false)
	keyword := items["fa-keyword"]
	if got := a.YouRepliedTS(keyword); got != "1762700900.000100" {
		t.Errorf("keyword replied %q", got)
	}
	// someone wrote after you: not replied
	a.S.SetLatest(fakeslack.ViewsChannel, []slack.Message{msg("1762700900.000100", self, ""), msg("1762700950.000100", "U0FAKE00002", "")}, false)
	if got := a.YouRepliedTS(keyword); got != "" {
		t.Errorf("replied after someone else wrote: %q", got)
	}
	// a thread entry whose latest reply isn't the one that notified you
	th := *items["fa-thread"]
	th.LatestTS, th.FeedTS = "1762600300.000100", "1762600200.000100"
	if got := a.YouRepliedTS(&th); got != th.LatestTS {
		t.Errorf("thread replied %q", got)
	}
	dm := items["fa-dm-reacted"]
	m := slack.Message{Type: "message", TS: "1762700750.000100", User: "U0FAKE00001",
		Reactions: []slack.Reaction{{Name: "eyes", Count: 1, Users: []string{self}}, {Name: "tada", Count: 1, Users: []string{"U0FAKE00002"}}}}
	a.S.SetLatest("D0FAKE00000", []slack.Message{m}, false)
	if got := a.YouReacted(dm); len(got) != 1 || got[0] != "eyes" {
		t.Errorf("reacted %v", got)
	}
	if got := a.YouRepliedTS(dm); got != "" {
		t.Errorf("dm replied %q", got)
	}
}

// The saved views and the bulk writes (activity_views.go) against
// internal/fakeslack (Size.Views). Synthetic content only.

func actLastWrite(t *testing.T, fs *fakeslack.Server, method string) fakeslack.ActivityWrite {
	t.Helper()
	ws := fs.ActivityWrites()
	for i := len(ws) - 1; i >= 0; i-- {
		if ws[i].Method == method {
			return ws[i]
		}
	}
	t.Fatalf("no %s write in %+v", method, ws)
	return fakeslack.ActivityWrite{}
}

func TestActivity(t *testing.T) {
	// team_joiner_invite never counts toward the All tab (3x6A, build
	// c07ab895506f: TeamJoinerInvite sits with the skipped types and nothing
	// reads inviter_joiner_first_dm_v2), whatever that experiment's group: the
	// test account's control, a forced treatment, or none.
	t.Run("BadgeSkipsTeamJoinerInvite", func(t *testing.T) {
		a, _ := testApp(t)
		a.setActivityBadges(map[string]int{"at_user": 2, "team_joiner_invite": 5, "message_reaction": 7, "quietly_added_to_channel": 1})
		for _, group := range []string{"control", "treatment", ""} {
			a.SetExperimentGroup("inviter_joiner_first_dm_v2", group)
			c, ok := a.ActivityTabCounts()
			if !ok || c[0] != 3 {
				t.Errorf("inviter_joiner_first_dm_v2 %q: All %d (ok %v), want 3 (at_user + quietly_added, no joiner or reaction)", group, c[0], ok)
			}
			if a.ActivityBadgeCount() != c[0] {
				t.Errorf("inviter_joiner_first_dm_v2 %q: the rail badge %d differs from All %d", group, a.ActivityBadgeCount(), c[0])
			}
		}
		// the gate next to it is unchanged: code_review_requested_in_activity
		a.setActivityBadges(map[string]int{"code_review_requested": 4, "team_joiner_invite": 5})
		a.SetExperimentGroup("code_review_requested_in_activity", "on")
		if c, _ := a.ActivityTabCounts(); c[0] != 4 || c[2] != 4 {
			t.Errorf("code reviews: All %d Mentions %d, want 4 and 4", c[0], c[2])
		}
	})

	// The view's automation filters reach activity.feed as eP2o sends them,
	// and the fixture's server splits the feed on the entries' is_bot.
	t.Run("AutomationFilters", func(t *testing.T) {
		a, fs := actFake(t)
		ctx := context.Background()
		var mu sync.Mutex
		var forms []url.Values
		fs.SetHook(func(method string, f url.Values) (any, bool) {
			if method == "activity.feed" {
				mu.Lock()
				forms = append(forms, f)
				mu.Unlock()
			}
			return nil, false
		})
		last := func() url.Values {
			mu.Lock()
			defer mu.Unlock()
			if len(forms) == 0 {
				t.Fatal("no activity.feed")
			}
			return forms[len(forms)-1]
		}
		all, err := a.Activity(ctx, ActivityOpts{View: "all"})
		if err != nil {
			t.Fatal(err)
		}
		if f := last(); f.Get("exclude_automations") != "false" || f.Get("automations_only") != "false" {
			t.Errorf("plain feed: exclude_automations=%q automations_only=%q", f.Get("exclude_automations"), f.Get("automations_only"))
		}
		bots := 0
		for _, it := range all.Items {
			if it.IsBot {
				bots++
				if it.Key != "fa-slackbot" {
					t.Errorf("%s is_bot", it.Key)
				}
			}
		}
		if bots != 1 {
			t.Fatalf("%d bot entries, want the Slackbot DM", bots)
		}
		people, err := a.Activity(ctx, ActivityOpts{View: "all", ExcludeAutomations: true})
		if err != nil {
			t.Fatal(err)
		}
		if f := last(); f.Get("exclude_automations") != "true" || f.Get("automations_only") != "false" {
			t.Errorf("People only: %v", f)
		}
		if len(people.Items) != len(all.Items)-1 {
			t.Errorf("People only: %d items of %d", len(people.Items), len(all.Items))
		}
		for _, it := range people.Items {
			if it.IsBot {
				t.Errorf("People only listed %s", it.Key)
			}
		}
		autos, err := a.Activity(ctx, ActivityOpts{View: "all", AutomationsOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		if f := last(); f.Get("automations_only") != "true" || f.Get("exclude_automations") != "false" {
			t.Errorf("Apps and agents only: %v", f)
		}
		if len(autos.Items) != 1 || autos.Items[0].Key != "fa-slackbot" {
			t.Errorf("Apps and agents only: %+v", autos.Items)
		}
	})

	// The Activity getters follow 5Ns/ in every group: each is behind
	// activity_inbox, the detail panel's needs nested secondary views
	// (off under agentic_ia), agent status isn't behind the inbox.
	t.Run("ExperimentGroups", func(t *testing.T) {
		a, _ := actFake(t)
		type getter struct {
			name string
			exp  string
			get  func() bool
		}
		gs := []getter{
			{"xi", "activity_entry_layout_revisions_2", a.ActivityLayoutRevisions},
			{"Bb", "activity_inbox_remove_persistent_detail_panel", a.ActivityRemovePersistentDetailPanel},
			{"zK", "activity_bot_item_type_reads", a.ActivityBotItemTypeReads},
			{"LS", "activity_automations_only", a.ActivityAutomationsOnly},
			{"UK", "exclude_automations_filter", a.ActivityExcludeAutomationsFilter},
		}
		for _, g := range gs {
			if !g.get() {
				t.Errorf("%s off in the account's groups", g.name)
			}
			for _, grp := range []string{"off", "control", ""} {
				a.SetExperimentGroup(g.exp, grp)
				if g.get() {
					t.Errorf("%s on with %s %q", g.name, g.exp, grp)
				}
			}
			a.ClearExperimentGroup(g.exp)
			a.SetExperimentGroup("activity_inbox", "off")
			if g.get() {
				t.Errorf("%s on without activity_inbox", g.name)
			}
			a.ClearExperimentGroup("activity_inbox")
			if !g.get() {
				t.Errorf("%s off after clearing the forced groups", g.name)
			}
		}
		a.SetExperimentGroup("nested_secondary_view", "")
		if a.ActivityRemovePersistentDetailPanel() {
			t.Error("Bb without nested secondary views")
		}
		a.ClearExperimentGroup("nested_secondary_view")
		a.SetExperimentGroup("agentic_ia", "on")
		if a.ActivityRemovePersistentDetailPanel() {
			t.Error("Bb under agentic_ia (kl02 W7 is off)")
		}
		a.ClearExperimentGroup("agentic_ia")
		a.SetExperimentGroup("activity_inbox", "off")
		if !a.AgentStatusInActivity() {
			t.Error("agent status is M/qt ji, not behind the inbox")
		}
		a.ClearExperimentGroup("activity_inbox")
		a.SetExperimentGroup("agent_status_in_activity", "off")
		if a.AgentStatusInActivity() {
			t.Error("agent status on with the experiment off")
		}
	})

	// useAgentActivityStatus: Processing and Suspended show, for channel
	// posts, threads, DMs and app DMs only, from a conversation's
	// agent_session or a thread root's; processing lapses at its expiry; off
	// with agent_status_in_activity off.
	t.Run("AgentStatusLikeSlack", func(t *testing.T) {
		a, _ := actFake(t)
		now := time.Unix(1762800000, 0)
		props := func(status string, expire int64) json.RawMessage {
			s := map[string]any{"status": status}
			if expire > 0 {
				s["date_status_processing_expire"] = expire
			}
			b, _ := json.Marshal(map[string]any{"agent_session": s, "code_channel": map[string]any{}})
			return b
		}
		a.S.PutConv(slack.Conversation{ID: "C0AGENT01", Name: "agent-work", IsChannel: true, IsMember: true, Properties: props("processing", 0)})
		a.S.PutConv(slack.Conversation{ID: "C0AGENT02", Name: "agent-wait", IsChannel: true, IsMember: true, Properties: props("suspended", 0)})
		a.S.PutConv(slack.Conversation{ID: "C0AGENT03", Name: "agent-late", IsChannel: true, IsMember: true, Properties: props("processing", now.Unix()-5)})
		a.S.PutConv(slack.Conversation{ID: "C0AGENT04", Name: "agent-soon", IsChannel: true, IsMember: true, Properties: props("processing", now.Unix()+60)})
		a.S.PutConv(slack.Conversation{ID: "C0AGENT05", Name: "agent-done", IsChannel: true, IsMember: true, Properties: props("closed", 0)})
		a.S.PutConv(slack.Conversation{ID: "C0PLAIN01", Name: "plain", IsChannel: true, IsMember: true})
		root := func(status string, expire int64) *Message {
			m := &Message{TS: "1762790000.000100", Channel: "C0PLAIN01"}
			if status != "" {
				m.AgentSession = &slack.MessageAgentSession{Status: status}
				if expire > 0 {
					m.AgentSession.ProcessingExpire = json.Number(itoa64(expire))
				}
			}
			return m
		}
		cases := []struct {
			name string
			it   ActivityItem
			want string
		}{
			{"channel processing", ActivityItem{Type: "channel", Channel: "C0AGENT01"}, AgentProcessing},
			{"dm suspended", ActivityItem{Type: "dm", Channel: "C0AGENT02"}, AgentSuspended},
			{"app dm processing", ActivityItem{Type: "bot_dm_bundle", Channel: "C0AGENT01"}, AgentProcessing},
			{"processing lapsed", ActivityItem{Type: "channel", Channel: "C0AGENT03"}, ""},
			{"processing until later", ActivityItem{Type: "channel", Channel: "C0AGENT04"}, AgentProcessing},
			{"closed shows nothing", ActivityItem{Type: "channel", Channel: "C0AGENT05"}, ""},
			{"a mention never asks", ActivityItem{Type: "at_user", Channel: "C0AGENT01"}, ""},
			{"a reaction never asks", ActivityItem{Type: "message_reaction", Channel: "C0AGENT02"}, ""},
			{"no session", ActivityItem{Type: "channel", Channel: "C0PLAIN01"}, ""},
			{"thread root processing", ActivityItem{Type: "thread_v2", Channel: "C0PLAIN01", ThreadTS: "1762790000.000100", Root: root("processing", 0)}, AgentProcessing},
			{"thread root suspended", ActivityItem{Type: "thread_v2", Channel: "C0PLAIN01", ThreadTS: "1762790000.000100", Root: root("suspended", 0)}, AgentSuspended},
			{"thread root lapsed", ActivityItem{Type: "thread_v2", Channel: "C0PLAIN01", ThreadTS: "1762790000.000100", Root: root("processing", now.Unix()-1)}, ""},
			{"thread root without a session", ActivityItem{Type: "thread_v2", Channel: "C0PLAIN01", ThreadTS: "1762790000.000100", Root: root("", 0)}, ""},
			{"thread in a session channel", ActivityItem{Type: "thread_v2", Channel: "C0AGENT01", ThreadTS: "1762790000.000100", Root: root("", 0)}, ""},
		}
		for _, c := range cases {
			got, until := a.ActivityAgentStatus(&c.it, now)
			if got != c.want {
				t.Errorf("%s: %q, want %q", c.name, got, c.want)
			}
			if c.name == "processing until later" && !until.Equal(now.Add(60*time.Second)) {
				t.Errorf("%s: until %v", c.name, until)
			}
		}
		if AgentStatusLabel(AgentProcessing) != "Working" || AgentStatusLabel(AgentSuspended) != "Needs attention" {
			t.Error("UaSM labels")
		}
		a.SetExperimentGroup("agent_status_in_activity", "off")
		if got, _ := a.ActivityAgentStatus(&ActivityItem{Type: "channel", Channel: "C0AGENT01"}, now); got != "" {
			t.Errorf("agent_status_in_activity off: %q", got)
		}
		a.SetExperimentGroup("agent_status_in_activity", "")
		if got, _ := a.ActivityAgentStatus(&ActivityItem{Type: "channel", Channel: "C0AGENT01"}, now); got != "" {
			t.Errorf("agent_status_in_activity unassigned: %q", got)
		}
	})

	// A dragged tab is updateActivityViewsByApi {nextViewId}: the view's
	// sort and density with next_view_id, and the server numbers the views'
	// positions again.
	t.Run("MoveView", func(t *testing.T) {
		a, fs := actFake(t)
		ctx := context.Background()
		c, err := a.CreateActivityView(ctx, ActivityView{Name: "Synthetic moved", Density: "compact",
			Filters: ActivityViewFilters{EntryTypes: []string{"message_reaction"}}})
		if err != nil {
			t.Fatal(err)
		}
		st, err := a.ActivityViewsState(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var mentions ActivityView
		for _, v := range st.Views {
			if v.Type == "mentions" {
				mentions = v
			}
		}
		if _, err := a.MoveActivityView(ctx, ActivityView{ID: c.ID, Sort: "newest", Density: "dense"}, mentions.ID); err != nil {
			t.Fatal(err)
		}
		w := actLastWrite(t, fs, "activity.views.update")
		if w.Form.Get("view_id") != c.ID || w.Form.Get("next_view_id") != mentions.ID || w.Form.Get("sort") != "newest" ||
			w.Form.Get("density") != "dense" || w.Form.Get("reason") != "[Activity Views] Update views by API" || w.Form.Has("filters") || w.Form.Has("name") {
			t.Errorf("move form %v", w.Form)
		}
		st, _ = a.ActivityViewsState(ctx)
		var order []string
		pos := map[string]string{}
		for _, v := range st.Views {
			order = append(order, v.Type+":"+v.Name)
			pos[v.ID] = v.Position
		}
		if pos[c.ID] >= pos[mentions.ID] {
			t.Errorf("after the move: %v (positions %v)", order, pos)
		}
		// to the end: next_view_id ""
		if _, err := a.MoveActivityView(ctx, ActivityView{ID: mentions.ID}, ""); err != nil {
			t.Fatal(err)
		}
		if w := actLastWrite(t, fs, "activity.views.update"); !w.Form.Has("next_view_id") || w.Form.Get("next_view_id") != "" || w.Form.Get("sort") != "newest" || w.Form.Get("density") != "compact" {
			t.Errorf("move to the end: %v", w.Form)
		}
		st, _ = a.ActivityViewsState(ctx)
		if last := st.Views[len(st.Views)-1]; last.ID != mentions.ID {
			t.Errorf("last view %+v, want Mentions", last)
		}
	})

	// Every type the All badge counts is one the All feed asks for, or the
	// badge stays up with no row to read it from (Karim's "1" over an Unreads
	// list with nothing unread).
	t.Run("FeedAsksForBadgedTypes", func(t *testing.T) {
		a := New(slack.New(slack.Creds{}), store.New(""))
		for _, exp := range []string{"generic_system_user_alert", "code_review_requested_in_activity", "lists_monster_step", "approvals_in_todos"} {
			a.SetExperimentGroup(exp, "on")
		}
		asked := strings.Split(a.activityFeedTypes("all", ""), ",")
		for typ := range a.activityBadgeTypes() {
			// Slack's inbox feed request omits shared_workspace_invite and
			// generic_system_alert even when badged.
			if typ != "shared_workspace_invite" && typ != "generic_system_alert" && !slices.Contains(asked, typ) {
				t.Errorf("the All badge counts %q, which the All feed doesn't ask for", typ)
			}
		}
		mentions := strings.Split(a.activityFeedTypes("mentions", ""), ",")
		if !slices.Contains(mentions, "code_review_requested") || slices.Contains(mentions, "generic_system_alert") {
			t.Errorf("mentions feed types %v", mentions)
		}
		if got := a.activityFeedTypes("all", "thread_v2"); got != "thread_v2" {
			t.Errorf("a Threads filter asks for %q", got)
		}

		a.SetExperimentGroup("generic_system_user_alert", "off")
		a.SetExperimentGroup("code_review_requested_in_activity", "off")
		if got := a.activityFeedTypes("all", ""); got != activityTypes["all"] {
			t.Errorf("with the experiments off the All feed asks for %q", got)
		}
	})

	// activity.markRead names a ts for the types Slack's does
	// (getActivityMarkReadArgs), and only those.
	t.Run("MarkReadTS", func(t *testing.T) {
		a, fs := actFake(t)
		err := a.MarkActivityRead(context.Background(),
			ActivityItem{Key: "k-dm", Type: "dm", FeedTS: "1762700700.000100", Unread: true},
			ActivityItem{Key: "k-at", Type: "at_user", FeedTS: "1762700100.000100", Unread: true})
		if err != nil {
			t.Fatal(err)
		}
		ws := fs.ActivityWrites()
		if len(ws) != 2 || ws[0].Form.Get("ts") != "1762700700.000100" || ws[1].Form.Has("ts") {
			t.Errorf("activity.markRead writes %+v", ws)
		}
	})

	// Without the activity inbox, activity_updated goes through
	// activityUpdatedV1's list, which has no dm, channel or mpdm: a DM's
	// bundle is dropped, a mention isn't. With the inbox (V2) both reach the
	// stores.
	t.Run("V1AllowList", func(t *testing.T) {
		a, fs, l := rtApp(t)
		ch := fs.ChannelIDs()[1]
		now := time.Now().Unix()
		a.SetExperimentGroup("activity_inbox", "off")
		fs.Push(rsDMEntry(ch, fmtTS(now-60), false))
		fs.Push(rsMentionEntry(ch, fmtTS(now-50), false))
		l.wait(t, "the mention's entry", func(evs []Event) bool { return heard(evs, "at_user-"+ch+"-"+fmtTS(now-50)) })
		if heard(l.all(), "dm-"+ch) {
			t.Error("without the activity inbox a dm entry reached the stores (activityUpdatedV1's list has none)")
		}
		a.SetExperimentGroup("activity_inbox", "on")
		fs.Push(rsDMEntry(ch, fmtTS(now-40), false))
		l.wait(t, "the dm entry with the inbox", func(evs []Event) bool { return heard(evs, "dm-"+ch) })
	})

	// An entry with is_breakthrough tells the UI its conversation broke
	// focus mode (addDndOverrideChannel), one the allow-list drops too.
	t.Run("Breakthrough", func(t *testing.T) {
		a, fs, l := rtApp(t)
		ch := fs.ChannelIDs()[1]
		now := time.Now().Unix()
		broke := func(evs []Event) bool {
			for _, ev := range evs {
				if ev.Type == "activity_breakthrough" && ev.Channel == ch {
					return true
				}
			}
			return false
		}
		fs.Push(rsMentionEntry(ch, fmtTS(now-30), true))
		l.wait(t, "the mention's breakthrough", broke)
		// dropped by V1's list, its breakthrough still counts
		a.SetExperimentGroup("activity_inbox", "off")
		n := len(l.all())
		fs.Push(rsDMEntry(ch, fmtTS(now-20), true))
		l.wait(t, "the dropped dm entry's breakthrough", func(evs []Event) bool { return broke(evs[n:]) })
	})

	// The All badge's kinds (9OWn j): to-dos with lists_monster_step, the
	// approvals with approvals_in_todos, system alerts with
	// generic_system_user_alert; message reactions never.
	t.Run("BadgeKinds", func(t *testing.T) {
		a, _, _ := rtApp(t)
		a.SetExperimentGroup("activity_inbox", "on")
		a.mu.Lock()
		a.actBadges = map[string]int{"at_user": 1, "generic_system_alert": 2, "list_approval_request": 4, "list_approval_reviewed": 8,
			"list_todo_notification": 16, "message_reaction": 32}
		a.mu.Unlock()
		for _, tc := range []struct {
			name          string
			system, apprv string
			todo          string
			want          int
		}{
			{"none of the experiments", "off", "off", "off", 1},
			{"generic_system_user_alert", "on", "off", "off", 1 + 2},
			{"approvals_in_todos", "off", "on", "off", 1 + 4 + 8},
			{"lists_monster_step", "off", "off", "on", 1 + 16},
			{"all three", "on", "on", "on", 1 + 2 + 4 + 8 + 16},
		} {
			a.SetExperimentGroup("generic_system_user_alert", tc.system)
			a.SetExperimentGroup("approvals_in_todos", tc.apprv)
			a.SetExperimentGroup("lists_monster_step", tc.todo)
			c, ok := a.ActivityTabCounts()
			if !ok || c[0] != tc.want {
				t.Errorf("%s: the All badge counts %d, want %d", tc.name, c[0], tc.want)
			}
			if got := a.ActivityBadgeCount(); got != tc.want {
				t.Errorf("%s: the rail's badge is %d, want %d", tc.name, got, tc.want)
			}
		}
	})

	// The breakthrough's conversation is the formatter's channelId (YfTA W)
	// read off the entry: none for the types it formats without one or
	// doesn't format (mpdm, bot_dm, thread_reply, saved_reminder, unknown).
	t.Run("FormatChannel", func(t *testing.T) {
		entry := func(js string) activityRaw {
			var e activityRaw
			if err := json.Unmarshal([]byte(js), &e); err != nil {
				t.Fatal(err)
			}
			return e
		}
		for _, tc := range []struct{ js, want string }{
			{`{"item":{"type":"at_user","message":{"channel":"C1","ts":"1.0"}}}`, "C1"},
			{`{"item":{"type":"keyword","message":{"channel":"C2","ts":"1.0"}}}`, "C2"},
			{`{"item":{"type":"dm","bundle_info":{"payload":{"dm_entry":{"latest_message":{"channel":"D1"}}}}}}`, "D1"},
			{`{"item":{"type":"channel","bundle_info":{"payload":{"channel_entry":{"latest_message":{"channel":"C3"}}}}}}`, "C3"},
			{`{"item":{"type":"thread_v2","bundle_info":{"payload":{"thread_entry":{"channel_id":"C4"}}}}}`, "C4"},
			{`{"item":{"type":"bot_dm_bundle","bundle_info":{"payload":{"message":{"channel":"D2"}}}}}`, "D2"},
			{`{"item":{"type":"quietly_added_to_channel","quietly_added_to_channel_payload":{"channel_id":"C5"}}}`, "C5"},
			{`{"item":{"type":"prejoin_dm_welcome_party_alert","prejoin_dm_welcome_party_payload":{"channel_id":"D3"}}}`, "D3"},
			{`{"item":{"type":"mpdm","bundle_info":{"payload":{"dm_entry":{"latest_message":{"channel":"G1"}}}}}}`, ""},
			{`{"item":{"type":"bot_dm","message":{"channel":"D4"}}}`, ""},
			{`{"item":{"type":"thread_reply","message":{"channel":"C6"}}}`, ""},
			{`{"item":{"type":"saved_reminder","message":{"channel":"C7"}}}`, ""},
			{`{"item":{"type":"something_new","message":{"channel":"C8"}}}`, ""},
		} {
			e := entry(tc.js)
			if got := activityFormatChannel(&e); got != tc.want {
				t.Errorf("%s: channel %q, want %q", tc.js, got, tc.want)
			}
		}
	})

	// createActivityViewsByApi, updateActivityViewsByApi (rename, save the
	// filters), deleteActivityViewsByApi and hide / unhide round-trip through
	// activity.views like Slack's server, with its errors.
	t.Run("ViewsRoundTrip", func(t *testing.T) {
		a, fs := actFake(t)
		ctx := context.Background()
		st, err := a.ActivityViewsState(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(st.Views) != 4 || st.Views[0].Type != "all" || len(st.Hidden) != 0 || st.Sort != "newest" || st.Density != "compact" {
			t.Fatalf("first read %+v", st)
		}
		v, err := a.CreateActivityView(ctx, ActivityView{Name: "Synthetic reactions", Emoji: ":tada:", Density: "compact",
			Filters: ActivityViewFilters{EntryTypes: []string{"message_reaction"}, UnreadOnly: true}})
		if err != nil || v.ID == "" || v.Type != "custom" || v.Name != "Synthetic reactions" || v.Emoji != ":tada:" {
			t.Fatalf("create: %+v %v", v, err)
		}
		w := actLastWrite(t, fs, "activity.views.create")
		if w.Form.Get("sort") != "newest" || w.Form.Get("density") != "compact" || w.Form.Get("emoji") != ":tada:" ||
			w.Form.Get("filters") != `{"entry_types":["message_reaction"],"unread_only":true}` || w.Form.Get("reason") != "[Activity Views] Create views by API" {
			t.Errorf("create form %v", w.Form)
		}
		if !v.Filters.UnreadOnly || len(v.Filters.EntryTypes) != 1 {
			t.Errorf("created filters %+v", v.Filters)
		}
		if _, err := a.CreateActivityView(ctx, ActivityView{Name: "Synthetic reactions"}); err == nil || !strings.Contains(err.Error(), "duplicate_name") {
			t.Errorf("a taken name: %v, want duplicate_name", err)
		}
		if _, err := a.CreateActivityView(ctx, ActivityView{Name: "Mentions"}); err == nil || !strings.Contains(err.Error(), "cannot_use_default_view_name") {
			t.Errorf("a default name: %v", err)
		}
		r, err := a.RenameActivityView(ctx, v, "Synthetic party", "")
		if err != nil || r.Name != "Synthetic party" || r.Emoji != "" {
			t.Fatalf("rename: %+v %v", r, err)
		}
		if w := actLastWrite(t, fs, "activity.views.update"); w.Form.Get("view_id") != v.ID || w.Form.Get("name") != "Synthetic party" || !w.Form.Has("emoji") || w.Form.Has("filters") {
			t.Errorf("rename form %v", w.Form)
		}
		r.Filters = ActivityViewFilters{PriorityOnly: true}
		if _, err := a.SaveActivityViewFilters(ctx, r); err != nil {
			t.Fatal(err)
		}
		w = actLastWrite(t, fs, "activity.views.update")
		if got := w.Form.Get("filters"); got != `{"entry_types":null,"channel_section_ids":null,"channel_ids":null,"archive_only":false,"unread_only":false,"priority_only":true,"only_salesforce_channels":false,"exclude_automations":false,"automations_only":false}` {
			t.Errorf("save filters %s", got)
		}
		if err := a.HideActivityView(ctx, "threads"); err != nil {
			t.Fatal(err)
		}
		st, _ = a.ActivityViewsState(ctx)
		if len(st.Hidden) != 1 || st.Hidden[0] != "threads" || len(st.Views) != 4 || st.Views[3].ID != v.ID || !st.Views[3].Filters.PriorityOnly {
			t.Fatalf("after hide: %+v", st)
		}
		if err := a.UnhideActivityView(ctx, "threads"); err != nil {
			t.Fatal(err)
		}
		if err := a.DeleteActivityView(ctx, v.ID); err != nil {
			t.Fatal(err)
		}
		st, _ = a.ActivityViewsState(ctx)
		if len(st.Views) != 4 || len(st.Hidden) != 0 {
			t.Errorf("after unhide and delete: %+v", st)
		}
		if err := a.DeleteActivityView(ctx, st.Views[0].ID); err == nil {
			t.Error("deleting the All view worked")
		}
		if err := a.SetActivityPrefs(ctx, "vip_unreads_first", ""); err != nil {
			t.Fatal(err)
		}
		if w := actLastWrite(t, fs, "activity.prefs.update"); w.Form.Get("sort") != "vip_unreads_first" || w.Form.Has("density") {
			t.Errorf("prefs form %v", w.Form)
		}
		if st, _ := a.ActivityViewsState(ctx); st.Sort != "vip_unreads_first" {
			t.Errorf("sort after the write: %q", st.Sort)
		}
	})

	// activity_views_updated carries the views; one without any is ignored.
	t.Run("ViewsEvent", func(t *testing.T) {
		raw := json.RawMessage(`{"type":"activity_views_updated","views":[{"id":"V1","view_type":"all","position":"0"},
		{"id":"V2","view_type":"custom","name":"Synthetic","emoji":":tada:","position":3,"filters":{"entry_types":["thread_v2"]}}]}`)
		st, ok := ActivityViewsEvent(raw)
		if !ok || len(st.Views) != 2 || st.Views[1].Position != "3" || st.Views[1].Filters.EntryTypes[0] != "thread_v2" {
			t.Fatalf("%+v %v", st, ok)
		}
		if strings.Join(st.Hidden, ",") != "dms,mentions,threads" {
			t.Errorf("hidden %v", st.Hidden)
		}
		if _, ok := ActivityViewsEvent(json.RawMessage(`{"type":"activity_views_updated"}`)); ok {
			t.Error("an event without views was read")
		}
	})

	// The bulk buttons and keys send one write with every entry; Clear
	// everything sends the view's filters to activity.clearAll; the VIP
	// filter and a view's sections reach activity.feed.
	t.Run("BulkAndFilters", func(t *testing.T) {
		a, fs := actFake(t)
		ctx := context.Background()
		page, err := a.Activity(ctx, ActivityOpts{View: "all", Priority: true})
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, it := range page.Items {
			keys = append(keys, it.Key)
			if !it.Priority {
				t.Errorf("%s: not a priority entry", it.Key)
			}
		}
		if strings.Join(keys, ",") != "fa-dm,fa-at-user" {
			t.Fatalf("priority_only: %v", keys)
		}
		if err := a.MarkActivityReadBulk(ctx, page.Items...); err != nil {
			t.Fatal(err)
		}
		w := actLastWrite(t, fs, "activity.markRead")
		if w.Form.Get("reason") != "bulk_mark_read" || w.Form.Get("entries") != `[{"type":"dm","key":"fa-dm","feed_ts":"1762700700.000100"},{"type":"at_user","key":"fa-at-user","feed_ts":"1762700100.000100"}]` {
			t.Errorf("bulk read %v", w.Form)
		}
		if err := a.MarkActivityUnreadBulk(ctx, page.Items[0]); err != nil {
			t.Fatal(err)
		}
		if w := actLastWrite(t, fs, "activity.markUnread"); w.Form.Get("reason") != "bulk_mark_unread" ||
			w.Form.Get("entries") != `[{"type":"dm","key":"fa-dm","ts":"1762700700.000100","feed_ts":"1762700700.000100"}]` {
			t.Errorf("bulk unread %v", w.Form)
		}
		if err := a.ClearActivityBulk(ctx, page.Items[1]); err != nil {
			t.Fatal(err)
		}
		if w := actLastWrite(t, fs, "activity.archive"); w.Form.Get("reason") != "bulk_archive" || !strings.Contains(w.Form.Get("entries"), `"key":"fa-at-user"`) {
			t.Errorf("bulk clear %v", w.Form)
		}
		if got := fs.ActivityArchived(); strings.Join(got, ",") != "fa-at-user" {
			t.Errorf("archived %v", got)
		}
		err = a.ClearAllActivity(ctx, ActivityClearFilters{EntryTypes: []string{"at_user_group", "at_channel"}, ReadState: "reads_and_unreads"})
		if err != nil {
			t.Fatal(err)
		}
		if w := actLastWrite(t, fs, "activity.clearAll"); w.Form.Get("reason") != "server-side-select-all-clear" ||
			w.Form.Get("filters") != `{"entry_types":["at_user_group","at_channel"],"read_state":"reads_and_unreads"}` {
			t.Errorf("clear all %v", w.Form)
		}
		if got := fs.ActivityArchived(); strings.Join(got, ",") != "fa-at-channel,fa-at-group,fa-at-user" {
			t.Errorf("archived after clearAll %v", got)
		}
		got := make(chan string, 1)
		fs.SetHook(func(method string, f url.Values) (any, bool) {
			if method == "activity.feed" {
				select {
				case got <- strings.Join(f["channel_section_ids"], "") + "|" + strings.Join(f["mode"], ""):
				default:
				}
			}
			return nil, false
		})
		if _, err := a.Activity(ctx, ActivityOpts{View: "all", SectionIDs: []string{"L0FAKE00"}, Mode: "priority_unreads_first_v1"}); err != nil {
			t.Fatal(err)
		}
		if s := <-got; s != "L0FAKE00|priority_unreads_first_v1" {
			t.Errorf("feed sections and mode %q", s)
		}
	})
}

func TestActivityInviteActivity(t *testing.T) {
	// The feed's Slack Connect invites carry what v+N2 FI reads: a received DM
	// invite offers Ignore then Accept, a channel invite Ignore then Accept
	// (the channel accept modal is left out by the view).
	t.Run("InviteActionsLikeSlack", func(t *testing.T) {
		a, _ := actFake(t)
		items := actItems(t, a)
		now := time.Unix(1762702100, 0)
		dm := items["fa-ext-dm-invite"]
		if dm == nil || dm.Invite == nil {
			t.Fatal("fa-ext-dm-invite has no invite")
		}
		if dm.Invite.Kind != "im" || dm.Invite.Sig != fakeslack.ActivityInviteSig || dm.Invite.TeamVerified || dm.Invite.TeamIcon == "" || dm.Invite.InviterEmail != "pat@partner.example" {
			t.Errorf("dm invite %+v", *dm.Invite)
		}
		if got := dm.Invite.InviteActions(a.S.SelfID(), now); len(got) != 2 || got[0] != InviteActIgnore || got[1] != InviteActAcceptDM {
			t.Errorf("dm invite actions %v", got)
		}
		ch := items["fa-ext-invite"]
		if ch == nil || ch.Invite == nil || !ch.Invite.TeamVerified {
			t.Fatalf("fa-ext-invite %+v", ch)
		}
		if got := ch.Invite.InviteActions(a.S.SelfID(), now); len(got) != 2 || got[0] != InviteActIgnore || got[1] != InviteActAcceptChannel {
			t.Errorf("channel invite actions %v", got)
		}
		// a revoked or expired invite has nothing to act on
		rev := *ch.Invite
		rev.Status = "revoked"
		if got := rev.InviteActions(a.S.SelfID(), now); len(got) != 0 {
			t.Errorf("revoked invite actions %v", got)
		}
		exp := *dm.Invite
		exp.DateInvalid = now.Unix() - 1
		if got := exp.InviteActions(a.S.SelfID(), now); len(got) != 0 {
			t.Errorf("expired invite actions %v", got)
		}
		// an outgoing invite isn't the inbox's to answer
		out := *dm.Invite
		out.Direction = "outgoing"
		if got := out.InviteActions(a.S.SelfID(), now); len(got) != 0 {
			t.Errorf("outgoing invite actions %v", got)
		}
	})

	// Ignore: conversations.ignoreInvite for a channel invite,
	// sharedInvites.ignoreInvite for a DM; Block: *.ignoreUser; Accept on a
	// DM: sharedInvites.canAccept {sig} then sharedInvites.accept {sig,
	// invite}. An answered invite leaves the feed.
	t.Run("InviteWrites", func(t *testing.T) {
		a, fs := actFake(t)
		ctx := context.Background()
		if err := a.IgnoreConnectInvite(ctx, "I0FAKE1", true); err != nil {
			t.Fatal(err)
		}
		if w := actWrite(t, fs, "conversations.ignoreInvite"); w.Form.Get("invite") != "I0FAKE1" || w.Form.Get("reason") != "ignore_this_modal__ignore" {
			t.Errorf("conversations.ignoreInvite %v", w.Form)
		}
		if err := a.IgnoreConnectInvite(ctx, fakeslack.ActivityInviteDM, false); err != nil {
			t.Fatal(err)
		}
		actWrite(t, fs, "sharedInvites.ignoreInvite")
		if err := a.BlockConnectInvites(ctx, "I0FAKE1", true); err != nil {
			t.Fatal(err)
		}
		if w := actWrite(t, fs, "conversations.ignoreUser"); w.Form.Get("reason") != "ignore_all_modal__ignore" {
			t.Errorf("conversations.ignoreUser %v", w.Form)
		}
		if err := a.BlockConnectInvites(ctx, fakeslack.ActivityInviteDM, false); err != nil {
			t.Fatal(err)
		}
		actWrite(t, fs, "sharedInvites.ignoreUser")
		ok, err := a.ConnectDMInviteEligible(ctx, fakeslack.ActivityInviteSig)
		if err != nil || !ok {
			t.Fatalf("canAccept: %v %v", ok, err)
		}
		if w := actWrite(t, fs, "sharedInvites.canAccept"); w.Form.Get("sig") != fakeslack.ActivityInviteSig {
			t.Errorf("canAccept %v", w.Form)
		}
		if err := a.AcceptConnectDMInvite(ctx, fakeslack.ActivityInviteSig, fakeslack.ActivityInviteDM); err != nil {
			t.Fatal(err)
		}
		if w := actWrite(t, fs, "sharedInvites.accept"); w.Form.Get("sig") != fakeslack.ActivityInviteSig || w.Form.Get("invite") != fakeslack.ActivityInviteDM {
			t.Errorf("accept %v", w.Form)
		}
		items := actItems(t, a)
		if items["fa-ext-invite"] != nil || items["fa-ext-dm-invite"] != nil {
			t.Error("answered invites are still in the feed")
		}
	})
}
