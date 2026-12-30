package core

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// The megaphone boot load's spaces and the answers kept, as Slack's client
// asks for and files them (client-boot 17Qm, build 66e72b57ade1).
// Synthetic data on internal/fakeslack.

// Synthetic prefs and experiments only.

func railFor(p store.Prefs, groups map[string]string) RailState {
	return buildRail(railFacts{exp: func(n string) string { return groups[n] }, prefs: p})
}

var testGroups = map[string]string{"activity_inbox": "on", "agent_tasks": "on", "agents_landing_page": "on", "later_todos": "on"}

func roomy(string) int { return 68 }

func TestHomeBadgeRule(t *testing.T) {
	inbox := RailState{ActivityInbox: true, DMsInRail: true}
	if n, dot := inbox.HomeBadge(true, 3, 5); n != 0 || !dot {
		t.Errorf("inbox + DMs tab: count=%d dot=%v (want a dot only)", n, dot)
	}
	if n, dot := inbox.HomeBadge(false, 3, 5); n != 0 || dot {
		t.Errorf("no channel unreads: %d %v", n, dot)
	}
	// DMs opted out of the inbox and no DMs tab: Home shows the DMs while
	// dmsBadgeCount is above 0, numbered with activity_v2's dm (InjD R,
	// 3x6A wf), not the highlights
	optOut := RailState{ActivityInbox: true, DMsOptOut: true}
	if n, _ := optOut.HomeBadge(false, 2, 5); n != 5 {
		t.Errorf("DMs opted out and no DMs tab: Home's number %d, want activity_v2's dm 5", n)
	}
	if n, dot := optOut.HomeBadge(false, 0, 5); n != 0 || dot {
		t.Errorf("DMs opted out, no DM highlights: %d %v, want nothing (the badge needs dmsBadgeCount)", n, dot)
	}
	classic := RailState{}
	if n, _ := classic.HomeBadge(true, 4, 9); n != 4 {
		t.Errorf("no inbox, no DMs tab: count %d, want the 4 highlights", n)
	}
}

func icon(url88 string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"image_34": "https://img.example/34.png", "image_88": url88,
		"image_132": "https://img.example/132.png", "image_default": false})
	return b
}

func TestPrefs(t *testing.T) {
	// SetChannelNotifyPref is Slack's setNotificationsChannelOverride: one
	// pref per call, {name, value, channel_id, global: false, sync: false};
	// the refreshed prefs carry badge_all_unreads and desktop_push_enabled.
	t.Run("SetChannelNotifyPref", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["users.prefs.setNotifications"] = `{"ok":true}`
		f.reply["users.prefs.get"] = `{"ok":true,"prefs":{"all_notifications_prefs":"{\"channels\":{\"C1\":{\"badge_all_unreads\":true,\"desktop_push_enabled\":false,\"mobile\":\"nothing\"},\"C2\":{\"desktop\":\"everything\"}},\"global\":{}}"}}`
		if err := a.SetChannelNotifyPref(context.Background(), "C1", "badge_all_unreads", "true"); err != nil {
			t.Fatal(err)
		}
		p := f.last("users.prefs.setNotifications")
		for k, want := range map[string]string{"name": "badge_all_unreads", "value": "true", "channel_id": "C1", "global": "false", "sync": "false", "prefs": "", "channel_ids": ""} {
			if p.Get(k) != want {
				t.Errorf("%s = %q, want %q", k, p.Get(k), want)
			}
		}
		n := a.NotifyPrefs("C1")
		if !n.BadgeAllUnreads || n.DesktopPush != "false" || n.Mobile != "nothing" {
			t.Errorf("C1 prefs %+v", n)
		}
		if n := a.NotifyPrefs("C2"); n.DesktopPush != "" || n.BadgeAllUnreads {
			t.Errorf("C2 prefs %+v (unset desktop_push_enabled must stay \"\")", n)
		}
	})

	// Channel keywords count as mentions (checkForMentionInMessage), but not
	// in link previews or inside an @mention.
	t.Run("KeywordMention", func(t *testing.T) {
		kw := []string{"deploy", "ship it"}
		for _, c := range []struct {
			m    slack.Message
			want bool
		}{
			{slack.Message{Text: "Time to DEPLOY"}, true},
			{slack.Message{Text: "we ship it today"}, true},
			{slack.Message{Text: "redeployed"}, false},
			{slack.Message{Text: "hey <@U1|deploy>"}, false},
			{slack.Message{Attachments: []slack.Attachment{{Text: "deploy notes"}}}, true},
			{slack.Message{Attachments: []slack.Attachment{{Text: "deploy notes", FromURL: "https://x"}}}, false},
		} {
			if got := keywordMention(&c.m, kw); got != c.want {
				t.Errorf("%+v: %v, want %v", c.m, got, c.want)
			}
		}
		if keywordMention(&slack.Message{Text: "deploy"}, nil) {
			t.Error("no keywords matched")
		}
	})

	// VIP unreads (priority_sidebar_section): a DM or group DM with a VIP that
	// has unread mentions moves to Slack's client-local section, first;
	// with vip_section_pref on it needs the pref.
	t.Run("PrioritySection", func(t *testing.T) {
		a, _ := testApp(t)
		a.SetExperimentGroup("vip_section_pref", "") // unassigned first (core's defaults hold the account's on)
		a.S.PutConv(slack.Conversation{ID: "D2", IsIM: true, User: "U2"})
		a.S.Sections = []slack.Section{{ID: "L1", Type: "channels", Next: "L3"}, {ID: "L3", Type: "direct_messages"}}
		a.S.SetCounts(&slack.Counts{IMs: []slack.CountEntry{{ID: "D1", Latest: "20.0", LastRead: "10.0", HasUnreads: true, MentionCount: 1},
			{ID: "D2", Latest: "20.0", LastRead: "10.0", HasUnreads: true, MentionCount: 2}}})
		close(a.ready)
		prefs := func(kv string) {
			raw := map[string]json.RawMessage{}
			_ = json.Unmarshal([]byte(kv), &raw)
			a.S.SetRawPrefs(raw)
		}
		layout := func() string {
			var out []string
			for _, s := range a.Snapshot().Sections {
				if s.Type == "coding_channels" {
					continue
				}
				out = append(out, s.Type+"="+strings.Join(s.Channels, ","))
			}
			return strings.Join(out, " ")
		}
		prefs(`{}`)
		if got := layout(); strings.Contains(got, "priority") {
			t.Fatalf("a VIP unreads section without VIPs: %s", got)
		}
		prefs(`{"vip_users":"U1"}`)
		if got := layout(); !strings.HasPrefix(got, "priority=D1 ") || strings.Contains(got, "direct_messages=D1") {
			t.Fatalf("VIP DM not in VIP unreads: %s", got)
		}
		a.SetExperimentGroup("vip_section_pref", "on")
		if got := layout(); strings.Contains(got, "priority") {
			t.Fatalf("vip_section_pref on and the pref off: %s", got)
		}
		prefs(`{"vip_users":"U1","priority_sidebar_section":true}`)
		if got := layout(); !strings.HasPrefix(got, "priority=D1 ") {
			t.Fatalf("the pref on: %s", got)
		}
	})

	// chunkedLoadMegaphoneNotificationBootData's two REQUEST_SPACES chunks, in
	// Slack's order (17Qm L, builds 66e72b57ade1 and 889ac449a32d): an edit to
	// Clack's lists fails here; a drift in Slack's is the drift rounds' to
	// catch (docs/EXPERIMENTS.md).
	t.Run("MegaphoneBootChunks", func(t *testing.T) {
		first := []string{"client_footer", "client_header_right", "message_pane", "sidebar_footer", "launch_modal",
			"in_product_coachmark", "in_product_glow", "education_user_group_sections_coachmark", "quick_reactions",
			"message_actions_labels", "welcome_space", "message_input", "activity_tab_sidebar", "activity_inbox_header",
			"tab_rail_home_tab", "admin_menu_bottom_banner", "sidebar_popout"}
		second := []string{"workspace_menu_primary_plan_info", "workspace_menu_secondary_plan_info", "workspace_menu_upsell",
			"emoji_drawer", "invite_modal_learn_more_about_guests_cta", "create_channel_make_shared_cta", "guests_modal_dropdown",
			"main_menu", "profile_menu", "sidebar_menu_header", "workflow_builder_header", "app_header", "all_workflows_header",
			"workflows_more_actions_menu", "more_peek_menu", "search_modal_footer", "huddle_invite_modal", "huddle_toolbar",
			"automations_tab_coachmarks", "search_modal_header", "workspace_add_menu", "workspace_team_switcher_menu",
			"canvas_create_menu", "generic_new_badge", "sidebar_menu_seasonal_link", "sidebar_menu_onboarding_tasks_link",
			"slackbot_ai_dm_thread_header", "slackbot_ai_dm", "tools_tab_rail", "tools_tab_sidebar_header",
			"tools_tab_coachmarks", "focus_mode_button", "message_composer"}
		if !slices.Equal(megaphoneBootSpaces, first) {
			t.Errorf("the first chunk is %v (%d), Slack's is %v (%d)", megaphoneBootSpaces, len(megaphoneBootSpaces), first, len(first))
		}
		if !slices.Equal(megaphoneBootSpaces2, second) {
			t.Errorf("the second chunk is %v (%d), Slack's is %v (%d)", megaphoneBootSpaces2, len(megaphoneBootSpaces2), second, len(second))
		}
		for _, sp := range append(slices.Clone(first), second...) {
			if !megaphoneKnownSpaces[sp] {
				t.Errorf("boot space %s isn't one of xu's", sp)
			}
		}
		for sp := range megaphoneAlwaysGlobal {
			if !megaphoneKnownSpaces[sp] {
				t.Errorf("always-global space %s isn't one of xu's", sp)
			}
		}
	})

	// loadMegaphoneNotificationData files only the answered spaces xu lists:
	// later_page_today (gone from xu) answered with a notification is
	// dropped, pricing_page_info_banner's is kept.
	t.Run("MegaphoneDropsUnknownSpaces", func(t *testing.T) {
		a, fs, _ := rtApp(t)
		fs.SetMegaphoneSpace("later_page_today", "synthetic_later_notice")
		fs.SetMegaphoneSpace("pricing_page_info_banner", "synthetic_pricing_notice")
		ev := map[string]any{"type": megaphoneRequestSpaces, "spaces": []string{"later_page_today", "pricing_page_info_banner"}, "ia_version": 4}
		out, err := a.loadMegaphone(context.Background(), ev, "", megaphoneReasonUser, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := a.MegaphoneNotification("pricing_page_info_banner", ""); got != "synthetic_pricing_notice" {
			t.Errorf("pricing_page_info_banner holds %q, want its notification", got)
		}
		if got := a.MegaphoneNotification("later_page_today", ""); got != "" {
			t.Errorf("later_page_today, a space Slack's client doesn't know, holds %q", got)
		}
		if _, ok := out["later_page_today"]; ok {
			t.Errorf("the load answered later_page_today as filed: %v", out)
		}
	})

	// A load made for a channel files its answers under the channel, except a
	// notification answered with no name: 17Qm's two ze names, which the
	// desktop build's ze (oCWb) lacks, compare with undefined, so that one is
	// filed globally. pricing_page_info_banner, global first, holds the
	// nameless answer's (none) afterwards; a named answer stays the channel's.
	t.Run("MegaphoneNamelessFiledGlobally", func(t *testing.T) {
		a, fs, _ := rtApp(t)
		ctx := context.Background()
		const sp = "pricing_page_info_banner"
		ev := map[string]any{"type": megaphoneRequestSpaces, "spaces": []string{sp}, "ia_version": 4}
		fs.SetMegaphoneSpace(sp, "synthetic_pricing_notice")
		if _, err := a.loadMegaphone(ctx, ev, "", megaphoneReasonUser, nil); err != nil {
			t.Fatal(err)
		}
		if got := a.MegaphoneNotification(sp, ""); got != "synthetic_pricing_notice" {
			t.Fatalf("control: the global load filed %q", got)
		}
		ch := fs.ChannelIDs()[1]
		if _, err := a.loadMegaphone(ctx, ev, ch, megaphoneReasonUser, nil); err != nil {
			t.Fatal(err)
		}
		if got := a.MegaphoneNotification(sp, ch); got != "synthetic_pricing_notice" {
			t.Errorf("control: a named answer to a channel load is the channel's: %q", got)
		}
		fs.SetMegaphoneNameless(sp)
		if _, err := a.loadMegaphone(ctx, ev, ch, megaphoneReasonUser, nil); err != nil {
			t.Fatal(err)
		}
		if got := a.MegaphoneNotification(sp, ""); got != "" {
			t.Errorf("a nameless answer to a channel load left the global space holding %q: Slack files it globally", got)
		}
		if got := a.MegaphoneNotification(sp, ch); got != "synthetic_pricing_notice" {
			t.Errorf("a nameless answer to a channel load changed the channel's space to %q", got)
		}
	})

	// megaphone_delayed_notification_ready files the pushed notification
	// globally only for a space xu lists, with its notification_data: a
	// generic_new_badge one turns its "New" badges on.
	t.Run("MegaphoneDelayedReadyLikeSlack", func(t *testing.T) {
		a, fs, l := rtApp(t)
		fs.Push(map[string]any{"type": "megaphone_delayed_notification_ready", "space": "later_page_today",
			"notification_name": "synthetic_later_notice"})
		fs.Push(map[string]any{"type": "megaphone_delayed_notification_ready", "space": SpaceGenericNewBadge,
			"notification_name": "new_badge_generic", "notification_data": map[string]any{"badges": []string{"synthetic_badge"}}})
		l.wait(t, "the generic_new_badge notification", func([]Event) bool { return a.MegaphoneNewBadge("synthetic_badge") })
		if got := a.MegaphoneNotification(SpaceGenericNewBadge, ""); got != "new_badge_generic" {
			t.Errorf("generic_new_badge holds %q", got)
		}
		if got := a.MegaphoneNotification("later_page_today", ""); got != "" {
			t.Errorf("a pushed notification for a space xu doesn't list was filed: %q", got)
		}
	})

	// In the simplified layout mode (BBM) every load asks for the critical
	// notifications only (critical_only); startBBM's clearAllMegaphoneSpaces
	// empties the global spaces and keeps the channels'.
	t.Run("MegaphoneBBMLikeSlack", func(t *testing.T) {
		a, fs, _ := rtApp(t)
		ctx := context.Background()
		const sp = "pricing_page_info_banner"
		ev := map[string]any{"type": megaphoneRequestSpaces, "spaces": []string{sp}, "ia_version": 4}
		fs.SetMegaphoneSpace(sp, "synthetic_pricing_notice")
		ch := fs.ChannelIDs()[1]
		for _, at := range []string{"", ch} {
			if _, err := a.loadMegaphone(ctx, ev, at, megaphoneReasonUser, nil); err != nil {
				t.Fatal(err)
			}
		}
		loads := fs.MegaphoneLoads()
		if len(loads) < 2 || loads[len(loads)-1].Get("critical_only") != "" {
			t.Fatalf("control: a load outside BBM sent critical_only (%d loads)", len(loads))
		}
		a.SetBBMMode(true)
		if _, err := a.loadMegaphone(ctx, ev, "", megaphoneReasonUser, nil); err != nil {
			t.Fatal(err)
		}
		loads = fs.MegaphoneLoads()
		if got := loads[len(loads)-1].Get("critical_only"); got != "true" {
			t.Errorf("a load in BBM sent critical_only %q, want true", got)
		}
		a.ClearAllMegaphoneSpaces()
		if got := a.MegaphoneNotification(sp, ""); got != "" {
			t.Errorf("clearAllMegaphoneSpaces left the global space holding %q", got)
		}
		if got := a.MegaphoneNotification(sp, ch); got != "synthetic_pricing_notice" {
			t.Errorf("clearAllMegaphoneSpaces cleared the channel's space too (%q)", got)
		}
	})

	// megaphone_notifications_user_refresh with spaces [] is one
	// REQUEST_SPACES with no spaces (a JS array is truthy), not the boot load.
	t.Run("MegaphoneUserRefreshEmptyList", func(t *testing.T) {
		_, fs, _ := rtApp(t)
		n := len(fs.MegaphoneLoads())
		fs.Push(map[string]any{"type": "megaphone_notifications_user_refresh", "spaces": []string{}})
		var loads []url.Values
		for dl := time.Now().Add(5 * time.Second); time.Now().Before(dl); time.Sleep(20 * time.Millisecond) {
			if loads = fs.MegaphoneLoads()[n:]; len(loads) > 0 {
				break
			}
		}
		time.Sleep(200 * time.Millisecond) // the boot load sends two
		loads = fs.MegaphoneLoads()[n:]
		if len(loads) != 1 {
			t.Fatalf("a user_refresh with an empty spaces list sent %d loads, want one", len(loads))
		}
		var e struct {
			Type   string   `json:"type"`
			Spaces []string `json:"spaces"`
		}
		if err := json.Unmarshal([]byte(loads[0].Get("event")), &e); err != nil || e.Type != megaphoneRequestSpaces || len(e.Spaces) != 0 {
			t.Errorf("the load's event is %q (%v), want request_spaces with no spaces", loads[0].Get("event"), err)
		}
	})

	t.Run("RailDefaults", func(t *testing.T) {
		r := railFor(store.Prefs{HasStarredItem: true}, testGroups)
		// pl6F Lk order, filtered by dk8L (no Slackbot/Today/Search/Agentforce here)
		if got := strings.Join(r.Rail, ","); got != "home,dms,activity-inbox,unified-files,later,platform" {
			t.Fatalf("default rail = %s", got)
		}
		show, over := OrganizeRail(r, 1000, roomy)
		if strings.Join(show, ",") != strings.Join(r.Rail, ",") || len(over) != 0 {
			t.Errorf("everything fits: show=%v over=%v", show, over)
		}
		if r.Tabs[TabLater].Label != "To-dos" || r.Tabs[TabPlatform].Label != "Agents & tools" {
			t.Errorf("labels: %+v %+v", r.Tabs[TabLater], r.Tabs[TabPlatform])
		}
		// without has_starred_item (or overdue to-dos) there is no Later tab
		if r := railFor(store.Prefs{}, testGroups); strings.Contains(strings.Join(r.Available, ","), "later") {
			t.Errorf("later without saved items: %v", r.Available)
		}
	})

	t.Run("RailUserPrefsAndMore", func(t *testing.T) {
		// the user's Navigation prefs: Activity before DMs, Files and To-dos off
		p := store.Prefs{HasStarredItem: true, TabRailOrderSet: true, TabRailOrder: []string{"activity-inbox", "dms", "bogus", "dms"},
			TabRailCustomization: map[string]bool{"unified-files": false, "later": false, "home": false}} // Home can't be turned off
		r := railFor(p, testGroups)
		if got := strings.Join(r.Available, ","); got != "home,activity-inbox,dms,unified-files,later,platform" {
			t.Fatalf("order (Ozeq splice) = %s", got)
		}
		show, over := OrganizeRail(r, 1000, roomy)
		if got := strings.Join(show, ","); got != "home,activity-inbox,dms,platform,browse" {
			t.Errorf("rail = %s", got)
		}
		if got := strings.Join(over, ","); got != "unified-files,later" {
			t.Errorf("More = %s", got)
		}
	})

	t.Run("RailOverflowsByHeight", func(t *testing.T) {
		r := railFor(store.Prefs{HasStarredItem: true}, testGroups)
		// room for 3 tabs and a sliver: More takes the third tab's place
		show, over := OrganizeRail(r, 3*68+10, roomy)
		if got := strings.Join(show, ","); got != "home,dms,browse" {
			t.Errorf("rail = %s", got)
		}
		if got := strings.Join(over, ","); got != "activity-inbox,unified-files,later,platform" {
			t.Errorf("More = %s", got)
		}
	})

	t.Run("RailLabelsAndActivityVariants", func(t *testing.T) {
		r := railFor(store.Prefs{}, map[string]string{})
		if got := strings.Join(r.Rail, ","); got != "home,dms,activity,unified-files" { // no agent_tasks: platform hidden
			t.Errorf("rail = %s", got)
		}
		if !strings.Contains(strings.Join(r.Available, ","), "platform") || r.Tabs[TabPlatform].Label != "Tools" || r.Tabs[TabLater].Label != "Later" {
			t.Errorf("available %v, labels %+v %+v", r.Available, r.Tabs[TabPlatform], r.Tabs[TabLater])
		}
		if r := railFor(store.Prefs{}, map[string]string{"unified_global_triage": "on"}); strings.Contains(strings.Join(r.Rail, ","), "activity") {
			t.Errorf("activity moved into Home still a tab: %v", r.Rail)
		}
	})

	t.Run("RailPrefsParsed", func(t *testing.T) {
		raw := map[string]json.RawMessage{
			"tab_rail_customization":       json.RawMessage(`"{\"later\":false}"`),
			"tab_rail_customization_order": json.RawMessage(`"[\"activity-inbox\",\"home\"]"`),
			"has_starred_item":             json.RawMessage(`true`),
		}
		p, _ := store.ParsePrefs(raw)
		if !p.TabRailOrderSet || strings.Join(p.TabRailOrder, ",") != "activity-inbox,home" || p.TabRailCustomization["later"] || !p.HasStarredItem {
			t.Errorf("parsed %+v", p)
		}
	})

	t.Run("PickTeamIcon", func(t *testing.T) {
		if u := pickTeamIcon(icon("https://img.example/88.png"), 36); u != "https://img.example/88.png" {
			t.Errorf("36px button: %s", u)
		}
		if u := pickTeamIcon(json.RawMessage(`{"image_88":"x","image_default":true}`), 36); u != "" {
			t.Errorf("default icon should draw initials: %q", u)
		}
		if u := pickTeamIcon(icon("y"), 100); u != "https://img.example/132.png" { // largest when none is big enough
			t.Errorf("200px: %s", u)
		}
	})

	t.Run("GridWorkspaceIconAndRotation", func(t *testing.T) {
		a, f := testApp(t)
		a.C.Creds.EnterpriseID, a.C.Creds.Team = "E1", "T1"
		a.S.PutUsers([]slack.User{{ID: "USELF", Name: "me", EnterpriseUser: &slack.EnterpriseUser{Teams: []string{"T1"}}}})
		f.reply["team.prefs.get"] = `{"ok":true,"prefs":{"use_workspace_icon_for_single_workspace_users":true}}`
		f.reply["team.info"] = `{"ok":true,"team":{"id":"T1","icon":{"image_88":"https://img.example/shrimp-1.png"}}}`
		close(a.ready)
		evs, cancel := a.Subscribe()
		defer cancel()
		a.refreshTeamIcon(context.Background())
		if got := f.last("team.info").Get("team"); got != "T1" {
			t.Errorf("single workspace + pref: asked team.info for %q, want the workspace", got)
		}
		if got := a.Snapshot().Team.Icon; got != "https://img.example/shrimp-1.png" {
			t.Fatalf("icon = %s", got)
		}
		// live: team_icon_change replaces it at once
		a.handle(rtm("team_icon_change", map[string]any{"team_id": "T1", "icon": map[string]any{"image_88": "https://img.example/shrimp-2.png"}}))
		next(t, evs, "team")
		if got := a.Snapshot().Team.Icon; got != "https://img.example/shrimp-2.png" {
			t.Errorf("after team_icon_change: %s", got)
		}
		// polling: the next team.info brings the third icon
		f.reply["team.info"] = `{"ok":true,"team":{"id":"T1","icon":{"image_88":"https://img.example/shrimp-3.png"}}}`
		a.refreshTeamIcon(context.Background())
		next(t, evs, "team")
		if got := a.Snapshot().Team.Icon; got != "https://img.example/shrimp-3.png" {
			t.Errorf("after a poll: %s", got)
		}
		// two workspaces: the org icon
		a.S.PutUsers([]slack.User{{ID: "USELF", Name: "me", EnterpriseUser: &slack.EnterpriseUser{Teams: []string{"T1", "T2"}}}})
		if got := a.iconTeam(); got != "E1" {
			t.Errorf("two workspaces: icon team %s, want the org", got)
		}
	})

	// A Slackbot custom response's sender, as Slack draws it: the org
	// on Enterprise Grid (selfTeamIds.enterpriseId || teamId), with its name and
	// the icon for a 36px avatar; the workspace's until the org has been read.
	t.Run("CustomResponseTeam", func(t *testing.T) {
		a, f := testApp(t)
		a.C.Creds.EnterpriseID, a.C.Creds.Team = "E1", "T1"
		a.S.Lock()
		a.S.TeamID, a.S.TeamName = "T1", "Synthetic Workspace"
		a.S.Unlock()
		a.setTeamIcon("T1", icon("https://img.example/ws-88.png"))
		if name, ic := a.CustomResponseTeam(36); name != "Synthetic Workspace" || ic != "https://img.example/ws-88.png" {
			t.Errorf("before the org is read: %q %q, want the workspace's", name, ic)
		}
		// two workspaces: the rail asks for the org, and so do custom responses
		a.S.PutUsers([]slack.User{{ID: "USELF", Name: "me", EnterpriseUser: &slack.EnterpriseUser{Teams: []string{"T1", "T2"}}}})
		f.reply["team.prefs.get"] = `{"ok":true,"prefs":{}}`
		f.reply["team.info"] = `{"ok":true,"team":{"id":"E1","name":"Synthetic Org","icon":{"image_88":"https://img.example/org-88.png"}}}`
		a.refreshTeamIcon(context.Background())
		if got := f.last("team.info").Get("team"); got != "E1" {
			t.Errorf("team.info for %q, want the org", got)
		}
		if name, ic := a.CustomResponseTeam(36); name != "Synthetic Org" || ic != "https://img.example/org-88.png" {
			t.Errorf("custom response sender %q %q, want the org's", name, ic)
		}
		// a forced group (Slack's overrides, BringBackSlackbot's patch) reads
		// back and keeps the other defaults; Slack's client no longer reads
		// reskin_custom_responses, so the sender above stays the team
		a.SetExperimentGroup("reskin_custom_responses", "off")
		if a.Experiment("reskin_custom_responses") != "off" || a.Experiment("filter_dormant_channels") != "on" {
			t.Error("SetExperimentGroup: the group didn't change, or the other defaults were lost")
		}
		if name, _ := a.CustomResponseTeam(36); name != "Synthetic Org" {
			t.Errorf("custom response sender %q after forcing the old experiment off, want the org's", name)
		}
		// isCustomResponse needs Slackbot as the author, not just the subtype
		if m := a.message("C1", &slack.Message{TS: "1.1", User: "USLACKBOT", Subtype: SubtypeSlackbotResponse}); !m.CustomResponse() {
			t.Error("Slackbot's slackbot_response isn't a custom response")
		}
		if m := a.message("C1", &slack.Message{TS: "1.2", User: "UOTHER", Subtype: SubtypeSlackbotResponse}); m.CustomResponse() {
			t.Error("a slackbot_response from someone else is drawn as the team")
		}
	})
}

// should_show_connect_section: externally shared conversations outside a
// custom section go to the slack_connect section (uSoP); off, there is no
// such section and they stay in Channels.
func TestConnectSectionPref(t *testing.T) {
	a, _ := testApp(t)
	a.S.PutConv(slack.Conversation{ID: "CX", Name: "partners", IsChannel: true, IsExtShared: true})
	a.S.Sections = []slack.Section{
		{ID: "L1", Type: "channels", Next: "L2"}, {ID: "L2", Type: "slack_connect", Next: "L3"}, {ID: "L3", Type: "direct_messages"},
	}
	close(a.ready)
	layout := func(on bool) string {
		a.S.SetRawPrefs(map[string]json.RawMessage{"should_show_connect_section": json.RawMessage(map[bool]string{true: "true", false: "false"}[on])})
		var out []string
		for _, s := range a.Snapshot().Sections {
			if s.Type == "coding_channels" {
				continue
			}
			out = append(out, s.Type+"="+strings.Join(s.Channels, ","))
		}
		return strings.Join(out, " ")
	}
	if got := layout(true); got != "channels=C1 slack_connect=CX direct_messages=D1" {
		t.Errorf("on: %s", got)
	}
	if got := layout(false); got != "channels=C1,CX direct_messages=D1" {
		t.Errorf("off: %s", got)
	}
}
