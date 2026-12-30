package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// The DM badges (rail.go), synthetic ids only. Karim, 2026-11-16: "i had
// two ghost pings in the dms tab/pill thingy ... it turns out it was a
// slack dm": the DMs tab counted the Slack system user's DM (USLACK,
// served is_bot false), which Slack's rHEx dmsBadgeCount skips as a bot
// DM (DUy0 G) and the DMs page never lists.

func TestDMBadgeSkips(t *testing.T) {
	for _, c := range []struct {
		name             string
		user             string
		member           *slack.User
		noBadge, noCount bool
	}{
		{"a person", "U1", &slack.User{ID: "U1"}, false, false},
		{"a person the store doesn't hold yet", "U1", nil, false, false},
		{"Slackbot's IM (s0AY D), which 6Z4k Sm still counts", "USLACKBOT", &slack.User{ID: "USLACKBOT"}, true, false},
		{"Slackbot's IM, member unknown", "USLACKBOT", nil, true, false},
		{"the Slack system user (DUy0 G's USLACK; o6sH _ for Sm)", "USLACK", &slack.User{ID: "USLACK", RealName: "Slack"}, true, true},
		{"the Slack system user, member unknown (Gx04's stub carries the id, o6sH _)", "USLACK", nil, true, true},
		{"an app's bot user (is_bot)", "UB", &slack.User{ID: "UB", IsBot: true}, true, true},
		{"an app's bot user the store doesn't hold yet", "UB", nil, false, false},
		{"is_slackbot (gmjA U)", "UX", &slack.User{ID: "UX", IsSlackbot: true}, true, true},
		{"is_app_user alone isn't a bot (nMbN po)", "UA", &slack.User{ID: "UA", IsAppUser: true}, false, false},
		{"the search user (Opi6 df)", "USEARCH", &slack.User{ID: "USEARCH"}, true, false},
		{"the security bot (Opi6 Cx; w7aZ C)", "USLACKSECURITY", &slack.User{ID: "USLACKSECURITY"}, true, true},
		{"the security bot, member unknown (w7aZ C on the stub's id)", "USLACKSECURITY", nil, true, true},
	} {
		noBadge, noCount := dmBadgeSkips(c.user, c.member)
		if noBadge != c.noBadge || noCount != c.noCount {
			t.Errorf("%s: noBadge %v noCount %v, want %v %v", c.name, noBadge, noCount, c.noBadge, c.noCount)
		}
	}
}

func TestDMsBadgeRule(t *testing.T) {
	inbox := RailState{ActivityInbox: true, DMsInRail: true}
	if n := inbox.DMsBadge(3, 2); n != 2 {
		t.Errorf("inbox, DMs tab in the rail: %d, want the 2 unread DMs (6Z4k Sm)", n)
	}
	// only DMs rHEx leaves out are unread: no badge, whatever Sm counts
	// (Slackbot's IM)
	if n := inbox.DMsBadge(0, 1); n != 0 {
		t.Errorf("no highlights: %d, want none", n)
	}
	underMore := RailState{ActivityInbox: true}
	if n := underMore.DMsBadge(3, 2); n != 3 {
		t.Errorf("inbox, DMs tab under More: %d, want the 3 highlights", n)
	}
	classic := RailState{DMsInRail: true}
	if n := classic.DMsBadge(3, 2); n != 3 {
		t.Errorf("no inbox: %d, want the 3 highlights (rHEx dmsBadgeCount)", n)
	}
	if n := classic.DMsBadge(0, 2); n != 0 {
		t.Errorf("no inbox, no highlights: %d", n)
	}
}

// The snapshot's IMs carry the skips from the members the store holds.
func TestSnapshotDMBadgeSkips(t *testing.T) {
	a, _ := testApp(t)
	a.S.PutUsers([]slack.User{{ID: "USLACK", Name: "slack", RealName: "Slack"}, {ID: "USLACKBOT", Name: "slackbot"}})
	for _, c := range []slack.Conversation{
		{ID: "DSLACK", IsIM: true, User: "USLACK"},
		{ID: "DSLACKBOT", IsIM: true, User: "USLACKBOT"},
		{ID: "DBOT", IsIM: true, User: "UB"},
		{ID: "GGROUP", IsMPIM: true, Members: []string{"USELF", "U1", "U2"}},
	} {
		a.S.PutConv(c)
	}
	close(a.ready)
	want := map[string][2]bool{"D1": {false, false}, "DSLACK": {true, true}, "DSLACKBOT": {true, false},
		"DBOT": {true, true}, "GGROUP": {false, false}}
	seen := 0
	for _, c := range a.Snapshot().Convs {
		w, ok := want[c.ID]
		if !ok {
			continue
		}
		seen++
		if c.NoDMsBadge != w[0] || c.NoDMsCount != w[1] {
			t.Errorf("%s: NoDMsBadge %v NoDMsCount %v, want %v %v", c.ID, c.NoDMsBadge, c.NoDMsCount, w[0], w[1])
		}
	}
	if seen != len(want) {
		t.Errorf("the snapshot has %d of the %d conversations", seen, len(want))
	}
}

// Slack's DM badges read the member of every unread, unmuted IM: rHEx's
// DUy0 G and 6Z4k Sm call gIKW getMemberById, which records a hit or has
// Gx04's UnknownFetchManager fetch a miss. Clack's snapshot read only the
// sidebar's DM people, so an unread IM nothing listed kept a person's badge
// skips while its member was unknown (members.go readBadgePeople).
// Synthetic ids; member-shaped ones are fetched, U1-style ones aren't.

// A system user's IM never has a sidebar row (systemDMUsers), but its
// unread messages are in the badges, so the snapshot asks for its member.
// A read DM nothing lists asks for nobody.
func TestBadgeReadersAskForUnreadIMMembers(t *testing.T) {
	a, _ := testApp(t)
	for _, c := range []slack.Conversation{
		{ID: "DEXPERT", IsIM: true, User: "UCHANNELEXPERT"},
		{ID: "DQUIET", IsIM: true, User: "U0QUIET0001"},
	} {
		a.S.PutConv(c)
	}
	a.S.SetCounts(&slack.Counts{IMs: []slack.CountEntry{
		{ID: "DEXPERT", HasUnreads: true, MentionCount: 1, LastRead: "1700000000.000100", Latest: "1700000001.000100"},
		{ID: "DQUIET", LastRead: "1700000001.000100", Latest: "1700000001.000100"},
	}})
	a.setSidebarDMs([]slack.SidebarDM{
		{ID: "D1", IsIM: true, User: "U1", IsOpen: true},
		{ID: "DEXPERT", IsIM: true, User: "UCHANNELEXPERT", IsOpen: true},
		{ID: "DQUIET", IsIM: true, User: "U0QUIET0001"},
	})
	close(a.ready)
	s := a.Snapshot()
	for _, sec := range s.Sections {
		if slices.Contains(sec.All, "DEXPERT") {
			t.Fatalf("section %s lists the system user's IM: the test wants one nothing lists", sec.Type)
		}
	}
	missing := a.S.TakeMissingUsers()
	if !slices.Contains(missing, "UCHANNELEXPERT") {
		t.Errorf("the snapshot asked for %v: not the unread IM's member UCHANNELEXPERT (DUy0 G, 6Z4k Sm getMemberById)", missing)
	}
	if slices.Contains(missing, "U0QUIET0001") {
		t.Errorf("the snapshot asked for U0QUIET0001, a read, closed DM's member nothing reads")
	}
}

// A closed DM is no sidebar row while it's read. A client.counts answer
// that makes it unread reaches the rail without a new snapshot, so the
// answer itself has the badges ask for the member.
func TestCountsAnswerAsksForUnreadIMMember(t *testing.T) {
	a, f := testApp(t)
	a.S.PutConv(slack.Conversation{ID: "DLATE", IsIM: true, User: "U0LATEBOT01"})
	a.S.SetCounts(&slack.Counts{IMs: []slack.CountEntry{{ID: "DLATE", LastRead: "1700000001.000100", Latest: "1700000001.000100"}}})
	a.setSidebarDMs([]slack.SidebarDM{{ID: "D1", IsIM: true, User: "U1", IsOpen: true}, {ID: "DLATE", IsIM: true, User: "U0LATEBOT01"}})
	close(a.ready)
	a.Snapshot()
	if missing := a.S.TakeMissingUsers(); slices.Contains(missing, "U0LATEBOT01") {
		t.Fatalf("the snapshot asked for the closed, read DM's member (%v): the test wants it unread first", missing)
	}
	f.reply["client.counts"] = `{"ok":true,"channels":[],"mpims":[],"ims":[` +
		`{"id":"DLATE","has_unreads":true,"mention_count":1,"last_read":"1700000001.000100","latest":"1700000002.000100"}]}`
	a.refreshCounts(context.Background())
	if e, _ := a.S.Count("DLATE"); !e.HasUnreads {
		t.Fatal("client.counts' answer didn't make DLATE unread")
	}
	if missing := a.S.TakeMissingUsers(); !slices.Contains(missing, "U0LATEBOT01") {
		t.Errorf("after the counts answer: asked for %v, not the unread IM's member U0LATEBOT01", missing)
	}
}

// The badges' people stay through the members pass, as the sidebar's do:
// Slack's lookups keep them among the members found last. Here the store
// holds more than 700 members, the unread system-user IM's member the one
// found longest ago, and a snapshot reads it before the pass.
func TestMembersPassKeepsBadgePeople(t *testing.T) {
	a, _ := testApp(t)
	a.S.PutUsers([]slack.User{{ID: "UCHANNELEXPERT", Name: "channel_agent", Profile: slack.Profile{DisplayName: "Channel Agent"}}})
	var us []slack.User
	for i := range 800 {
		uid := fmt.Sprintf("U0MBP%06d", i)
		us = append(us, slack.User{ID: uid, Name: strings.ToLower(uid)})
	}
	a.S.PutUsers(us)
	for _, u := range us { // found since: UCHANNELEXPERT is the one found longest ago
		a.S.TouchMember(u.ID)
	}
	a.S.PutConv(slack.Conversation{ID: "DEXPERT", IsIM: true, User: "UCHANNELEXPERT"})
	a.S.SetCounts(&slack.Counts{IMs: []slack.CountEntry{
		{ID: "DEXPERT", HasUnreads: true, MentionCount: 2, LastRead: "1700000000.000100", Latest: "1700000001.000100"},
	}})
	a.setSidebarDMs([]slack.SidebarDM{{ID: "D1", IsIM: true, User: "U1", IsOpen: true}, {ID: "DEXPERT", IsIM: true, User: "UCHANNELEXPERT", IsOpen: true}})
	close(a.ready)
	a.snapshotNow()
	a.S.TakeMissingUsers()
	gone := a.EvictMembers()
	if n, _ := a.S.MembersStats(); len(gone) == 0 || n > store.MembersTarget+2 {
		t.Fatalf("the pass let %d go, %d left: the test wants a pass that trims", len(gone), n)
	}
	if slices.Contains(gone, "UCHANNELEXPERT") {
		t.Error("the pass let UCHANNELEXPERT go, the member of an unread IM the DM badges read")
	}
	if _, ok := a.S.RawUser("UCHANNELEXPERT"); !ok {
		t.Error("UCHANNELEXPERT left the store")
	}
}

// A mark from another client can leave a DM unread (im_marked with an
// unread count) with no message and no new snapshot: the badges read its
// member then too.
func TestMarkedUnreadAsksForIMMember(t *testing.T) {
	a, _ := testApp(t)
	a.S.PutConv(slack.Conversation{ID: "DMARK", IsIM: true, User: "U0MARKBOT01"})
	a.S.SetCounts(&slack.Counts{IMs: []slack.CountEntry{{ID: "DMARK", LastRead: "1700000002.000100", Latest: "1700000002.000100"}}})
	a.setSidebarDMs([]slack.SidebarDM{{ID: "D1", IsIM: true, User: "U1", IsOpen: true}, {ID: "DMARK", IsIM: true, User: "U0MARKBOT01"}})
	close(a.ready)
	a.Snapshot()
	a.S.TakeMissingUsers()
	a.handle(rtm("im_marked", map[string]any{"channel": "DMARK", "ts": "1700000001.000100",
		"unread_count_display": 1, "mention_count_display": 1}))
	if e, _ := a.S.Count("DMARK"); !e.HasUnreads {
		t.Fatal("im_marked didn't leave DMARK unread")
	}
	if missing := a.S.TakeMissingUsers(); !slices.Contains(missing, "U0MARKBOT01") {
		t.Errorf("after im_marked: asked for %v, not the unread IM's member U0MARKBOT01", missing)
	}
}

// The badges without the activity inbox (classic_badges.go), against
// Slack's 3x6A getActivityBadgeCount, getAppBadgeCount and ZVw+
// getTotalUnreadHighlights. Synthetic counts only.

// classicApp is testApp without the activity inbox (core's default
// groups, defaultExperimentGroups, have it on, as the account does).
func classicApp(t *testing.T) *App {
	t.Helper()
	a, _ := testApp(t)
	a.SetExperimentGroup("activity_inbox", "off")
	if a.ActivityInbox() {
		t.Fatal("the activity inbox is still on")
	}
	return a
}

func TestClassicActivityBadgeLikeSlack(t *testing.T) {
	a := classicApp(t)
	a.SetExperimentGroup("lists_monster_step", "") // not assigned (the account's default is on): the to-dos come below
	a.mergeChannelBadges(map[string]int{"channels": 5, "thread_mentions": 1, "app_dms": 2, "thread_unreads": 4, "dms": 9})
	a.resetAlerts(map[string]int{"external_channel_invite": 1, "quietly_added_to_channel": 3, "lists_todo_notification": 2,
		"lists_approval_request": 1, "prejoin_dm_welcome_party_alert": 1, "not_an_alert_type": 7})
	check := func(name string, count int, dot bool) {
		t.Helper()
		if n := a.ActivityBadgeCount(); n != count {
			t.Errorf("%s: Activity badge %d, want %d", name, n, count)
		}
		if d := a.ActivityDot(); d != dot {
			t.Errorf("%s: Activity dot %v, want %v", name, d, dot)
		}
	}
	// thread_mentions + app_dms + channels, the listed alerts (not
	// quietly_added_to_channel; to-dos and approvals behind experiments);
	// not dms (activity_dms only with the inbox) or thread_unreads
	check("classic", 1+2+5+1+1, false)
	a.SetExperimentGroup("lists_monster_step", "on") // Hm0j Dq: the to-do alerts
	check("to-dos", 1+2+5+1+1+2, false)
	a.SetExperimentGroup("approvals_in_todos", "on") // Hm0j ci: the approvals'
	check("approvals", 1+2+5+1+1+2+1, false)
	a.SetExperimentGroup("thread_badging_home_sidebar", "on") // O2By Dn: thread_unreads count
	check("thread badging", 1+2+5+1+1+2+1+4, false)
	a.SetExperimentGroup("dual_badging_in_home_sidebar", "on") // Dn needs dual badging off
	check("dual badging", 1+2+5+1+1+2+1, false)
	a.SetExperimentGroup("dual_badging_in_home_sidebar", "off")
	a.SetExperimentGroup("sidebar_badging_variants_v1", "number_total_count") // isSidebarBadgingVariant: dual too
	check("badging variant", 1+2+5+1+1+2+1, false)
	a.SetExperimentGroup("thread_badging_home_sidebar", "off")
	a.SetExperimentGroup("sidebar_badging_variants_v1", "")
	a.installPrefs(map[string]json.RawMessage{"activity_include_threads_in_badge_count": json.RawMessage("true")})
	check("the pref", 1+2+5+1+1+2+1+4, false)

	// only thread unreads the badges don't count: InjD's dot
	a.installPrefs(map[string]json.RawMessage{})
	a.mergeChannelBadges(map[string]int{"channels": 0, "thread_mentions": 0, "app_dms": 0, "thread_unreads": 3})
	a.resetAlerts(nil) // an answer without alerts clears them (h1EQ `alerts || {}`)
	check("thread unreads only", 0, true)
	a.installPrefs(map[string]json.RawMessage{"activity_include_threads_in_badge_count": json.RawMessage("true")})
	check("thread unreads counted", 3, false)

	// the inbox reads activity_v2 instead, and draws no such dot
	a.installPrefs(map[string]json.RawMessage{})
	a.SetExperimentGroup("activity_inbox", "on")
	a.setActivityBadges(map[string]int{"at_user": 2})
	check("inbox", 2, false)
}

func TestClassicAppBadgeLikeSlack(t *testing.T) {
	a := classicApp(t)
	// before client.counts: the DMs' own highlights only
	if n := a.AppBadgeCount(3); n != 3 {
		t.Errorf("no channel_badges yet: app badge %d, want the DMs' 3", n)
	}
	a.mergeChannelBadges(map[string]int{"channels": 5, "thread_mentions": 1, "app_dms": 2, "thread_unreads": 4, "dms": 9})
	// ZVw+: the DMs' highlights (the caller's, bot DMs left out) plus
	// channels + thread_mentions + app_dms; not channel_badges' dms (the
	// client sums those) or thread_unreads
	if n := a.AppBadgeCount(3); n != 3+5+1+2 {
		t.Errorf("classic app badge %d, want %d", n, 3+5+1+2)
	}
	if n := a.ChannelBadgeHighlights(); n != 5+1+2 {
		t.Errorf("ChannelBadgeHighlights %d, want %d", n, 5+1+2)
	}
	a.installPrefs(map[string]json.RawMessage{"activity_include_threads_in_badge_count": json.RawMessage("true")})
	if n := a.AppBadgeCount(3); n != 3+5+1+2+4 {
		t.Errorf("threads counted: app badge %d, want %d (totalUnreadHighlightsWithoutDms)", n, 3+5+1+2+4)
	}
	// the inbox's app badge is the Activity badge's: channel_badges aren't in it
	a.SetExperimentGroup("activity_inbox", "on")
	a.setActivityBadges(map[string]int{"at_user": 2})
	if n := a.AppBadgeCount(3); n != 2 {
		t.Errorf("inbox: app badge %d, want the Activity badge's 2", n)
	}
	if n := a.ChannelBadgeHighlights(); n != 0 {
		t.Errorf("inbox: ChannelBadgeHighlights %d, want 0", n)
	}
}

// client.counts' channel_badges merge over what's held; its alerts replace
// them (only known types). Without the inbox badge_counts_updated brings
// both, the way handleBadgeCountsUpdatedRTMEvent applies them, and not
// its activity_v2; under the inbox only its activity_v2.
func TestClassicBadgesUpdatesLikeSlack(t *testing.T) {
	a := classicApp(t)
	a.installCounts(&slack.Counts{ChannelBadges: map[string]int{"channels": 2, "app_dms": 1},
		Alerts: map[string]int{"external_dm_invite": 1, "not_an_alert_type": 4}}, 0)
	if n := a.ActivityBadgeCount(); n != 2+1+1 {
		t.Fatalf("after client.counts: Activity badge %d, want %d", n, 2+1+1)
	}
	ev, _ := json.Marshal(map[string]any{"type": "badge_counts_updated", "counts": map[string]int{"channels": 4},
		"alerts": map[string]int{"external_dm_invite": 0, "unjoined_channel_mention": 2}, "activity_v2": map[string]int{"at_user": 9}})
	a.onActivityBadges(ev)
	// channels 4 over app_dms 1 kept; external_dm_invite 0, unjoined 2
	if n := a.ActivityBadgeCount(); n != 4+1+2 {
		t.Errorf("after badge_counts_updated: Activity badge %d, want %d", n, 4+1+2)
	}
	if c, ok := a.ActivityTabCounts(); ok {
		t.Errorf("classic badge_counts_updated applied activity_v2 %v: Slack reads it only under the inbox", c)
	}
	// an answer without alerts clears them; channel_badges merge again
	a.installCounts(&slack.Counts{ChannelBadges: map[string]int{"app_dms": 0}}, 0)
	if n := a.ActivityBadgeCount(); n != 4 {
		t.Errorf("after an answer without alerts: Activity badge %d, want channels' 4", n)
	}
	// under the inbox the event's counts and alerts aren't read
	a.SetExperimentGroup("activity_inbox", "on")
	ev, _ = json.Marshal(map[string]any{"type": "badge_counts_updated", "counts": map[string]int{"channels": 40},
		"activity_v2": map[string]int{"at_user": 3}})
	a.onActivityBadges(ev)
	if n := a.ActivityBadgeCount(); n != 3 {
		t.Errorf("inbox: Activity badge %d, want activity_v2's 3", n)
	}
	a.SetExperimentGroup("activity_inbox", "off")
	if n := a.ActivityBadgeCount(); n != 4 {
		t.Errorf("the inbox's event changed channel_badges: classic badge %d, want 4", n)
	}
}

// BotDM is DUy0 G isBotDm alone (ZVw+ leaves those out of the app
// badge); the search user's and the security bot's IMs are no bot DMs,
// though the DMs tab skips them.
func TestBotDMIsDUy0G(t *testing.T) {
	for _, c := range []struct {
		name   string
		user   string
		member *slack.User
		want   bool
	}{
		{"a person", "U1", &slack.User{ID: "U1"}, false},
		{"Slackbot's IM, member unknown", "USLACKBOT", nil, true},
		{"the Slack system user, member unknown", "USLACK", nil, true},
		{"an app's bot user", "UB", &slack.User{ID: "UB", IsBot: true}, true},
		{"an app's bot user the store doesn't hold", "UB", nil, false},
		{"is_slackbot", "UX", &slack.User{ID: "UX", IsSlackbot: true}, true},
		{"the search user", "USEARCH", &slack.User{ID: "USEARCH"}, false},
		{"the security bot", "USLACKSECURITY", &slack.User{ID: "USLACKSECURITY"}, false},
	} {
		if got := isBotDM(c.user, c.member); got != c.want {
			t.Errorf("%s: isBotDM %v, want %v", c.name, got, c.want)
		}
	}
	a, _ := testApp(t)
	a.S.PutUsers([]slack.User{{ID: "USLACK", Name: "slack"}, {ID: "USEARCH", Name: "search"}})
	for _, c := range []slack.Conversation{
		{ID: "DSLACK", IsIM: true, User: "USLACK"}, {ID: "DSEARCH", IsIM: true, User: "USEARCH"}, {ID: "DBOT", IsIM: true, User: "UB"},
	} {
		a.S.PutConv(c)
	}
	close(a.ready)
	want := map[string][3]bool{"D1": {false, false, false}, "DSLACK": {true, true, true}, "DSEARCH": {true, false, false},
		"DBOT": {true, true, true}}
	for _, c := range a.Snapshot().Convs {
		w, ok := want[c.ID]
		if !ok {
			continue
		}
		if got := [3]bool{c.NoDMsBadge, c.NoDMsCount, c.BotDM}; got != w {
			t.Errorf("%s: NoDMsBadge, NoDMsCount, BotDM %v, want %v", c.ID, got, w)
		}
	}
}

// The DMs tab lists what Slack's does (gantry dms-list-view uV3r
// useChannelIds, upCu useSortedChannels): no bot or Slackbot DMs (Karim,
// 2026-11-10: "bots show up in the DM list when real Slack doesn't list
// them"), no deleted people, frozen IMs or system users, and no DM that
// never had a message except the self-DM.
func TestDMsTabFilters(t *testing.T) {
	a, f := testApp(t)
	a.SetExperimentGroup("agents_in_dm_sidebar", "off")
	a.S.PutUsers([]slack.User{{ID: "UDEL", Name: "gone", Deleted: true}, {ID: "UAPP", Name: "app", IsAppUser: true}})
	msg := func(ts, user string) string {
		return `{"type":"message","ts":"` + ts + `","user":"` + user + `","text":"synthetic"}`
	}
	im := func(id, user, ts string, extra string) string {
		m := ""
		if ts != "" {
			m = `"message":` + msg(ts, user) + `,`
		}
		return `{"id":"` + id + `",` + m + `"channel":{"id":"` + id + `","is_im":true,"user":"` + user + `"` + extra + `}}`
	}
	f.reply["client.dms"] = `{"ok":true,"ims":[` + strings.Join([]string{
		im("DALICE", "U1", "1700000005.000100", ""),
		im("DBOT", "UB", "1700000004.000100", ""),
		im("DSLACKBOT", "USLACKBOT", "1700000003.000100", ""),
		im("DGONE", "UDEL", "1700000002.000100", ""),
		im("DQUIET", "U2", "", ""),
		im("DSELF", "USELF", "", ""),
		im("DFROZEN", "U2", "1700000001.000100", `,"is_frozen":true`),
		im("DSEARCH", "USEARCH", "1700000001.000200", ""),
		im("DAPP", "UAPP", "1700000001.000300", ""), // is_app_user alone isn't a bot (isBotUser)
	}, ",") + `],"mpims":[{"id":"GGROUP","message":` + msg("1700000006.000100", "U2") +
		`,"channel":{"id":"GGROUP","is_mpim":true,"members":["USELF","U1","U2"]}}]}`
	p, err := a.DMs(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range p.DMs {
		got = append(got, d.Channel)
	}
	sort.Strings(got)
	if want := "DALICE,DAPP,DSELF,GGROUP"; strings.Join(got, ",") != want {
		t.Errorf("DMs tab: %s, want %s", strings.Join(got, ","), want)
	}
	q := f.last("client.dms")
	if q.Get("count") != "250" || q.Get("include_closed") != "true" || q.Get("include_channel") != "true" {
		t.Errorf("client.dms params %v", q)
	}
	if q.Get("exclude_bots") != "true" { // agents_in_dm_sidebar off
		t.Errorf("exclude_bots %q, want true without agents_in_dm_sidebar", q.Get("exclude_bots"))
	}
	// with agents in the DM sidebar Slack asks for the bots too (an agent
	// DM may show) and still drops the plain bot DMs client-side
	a.SetExperimentGroup("agents_in_dm_sidebar", "on")
	p, err = a.DMs(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if q := f.last("client.dms"); q.Get("exclude_bots") != "false" {
		t.Errorf("exclude_bots %q, want false with agents_in_dm_sidebar", q.Get("exclude_bots"))
	}
	for _, d := range p.DMs {
		if d.Channel == "DBOT" || d.Channel == "DSLACKBOT" {
			t.Errorf("%s listed with agents_in_dm_sidebar on (not an agent)", d.Channel)
		}
	}
}

// notify-relatives part 3: what a message the socket brings does to its
// conversation's sidebar row, as Slack's countUnreadMessages (EJMC)
// counts it (docs/NOTIFY-RULES.md §7): bold when
// canCountAsUnreadForCurrentUser (qxvW) says so, with the system
// messages of system_messages_redesign_m1, and a mention badge when
// shouldMessageBadgeChannel (eqVu) does. Synthetic people and text only.

// TestSidebarMarksLikeSlack pushes one message at a time into a
// conversation whose row starts read, and reads the row's unread state
// and mention count after it.
func TestSidebarMarksLikeSlack(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	chs := fs.ChannelIDs()
	ch, quiet, every, mutedEvery := chs[2], chs[4], chs[5], chs[6]
	prefs, _ := json.Marshal(map[string]any{
		"global": map[string]any{"global_desktop": "mentions_dms", "global_mpdm_desktop": "mentions_dms", "global_keywords": "synthkeyword"},
		"channels": map[string]any{
			quiet:      map[string]any{"suppress_at_channel": true},
			every:      map[string]any{"badge_all_unreads": true},
			mutedEvery: map[string]any{"badge_all_unreads": true, "muted": true},
		},
	})
	fs.SetPrefs(map[string]any{"all_notifications_prefs": string(prefs)})
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	evs, stop := a.Subscribe()
	t.Cleanup(stop)
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.SetRealtime(true)
	waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "connection" && ev.Connected })
	log := &eventLog{}
	go func() {
		for ev := range evs {
			log.add(ev)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := a.RefreshPrefs(ctx); err != nil {
		t.Fatal(err)
	}
	if !a.NotifyPrefs(quiet).SuppressAtChannel || !a.NotifyPrefs(every).BadgeAllUnreads || len(a.S.HighlightWords()) == 0 ||
		!a.NotifyPrefs(mutedEvery).BadgeAllUnreads || !a.S.IsMuted(mutedEvery) {
		t.Fatalf("setup: the prefs didn't take (suppress_at_channel %v, badge_all_unreads %v, keywords %q)",
			a.NotifyPrefs(quiet).SuppressAtChannel, a.NotifyPrefs(every).BadgeAllUnreads, a.S.HighlightWords())
	}
	fs.Push(map[string]any{"type": "subteam_self_added", "subteam_id": fakeslack.WorkspaceGroupID})
	until(t, "the viewer's user group", func() bool { return a.S.InUsergroup(fakeslack.WorkspaceGroupID) })
	presence := func(p string) {
		fs.Push(map[string]any{"type": "presence_change", "user": fakeslack.SelfID, "presence": p})
		until(t, "the viewer "+p, func() bool {
			a.S.RLock()
			defer a.S.RUnlock()
			return a.S.Presence[fakeslack.SelfID] == p
		})
	}
	sender := fs.UserIDs()[7]
	me := "<@" + fakeslack.SelfID + "> "
	group := "<!subteam^" + fakeslack.WorkspaceGroupID + "> "
	// a ts of the clock's: the session began before it (start_ms)
	stamp := func(at time.Time) string { return fmt.Sprintf("%d.%06d", at.Unix(), at.Nanosecond()/1000) }
	// row reads the conversation as read, pushes ev and returns its row
	// once the socket's events behind it are in
	row := func(c string, ev map[string]any) Count {
		t.Helper()
		a.S.Lock()
		a.S.Counts[c] = &slack.CountEntry{ID: c, LastRead: "1000000000.000100", Latest: "1000000000.000100"}
		a.S.Unlock()
		ev["type"], ev["channel"] = "message", c
		if _, ok := ev["ts"]; !ok {
			ev["ts"] = stamp(time.Now())
		}
		ev["event_ts"] = ev["ts"]
		if _, ok := ev["user"]; !ok && ev["subtype"] != "bot_message" {
			ev["user"] = sender
		}
		fs.Push(ev)
		flush(t, a, fs, log)
		return a.Count(c)
	}
	for _, tc := range []struct {
		name     string
		ch       string
		ev       map[string]any
		before   func()
		unread   bool
		mentions int
	}{
		{"a mention of the viewer's user group", ch, map[string]any{"text": group + "a synthetic heads-up for the crew"}, nil, true, 1},
		{"a mention of the viewer in an attachment", ch, map[string]any{"text": "", "attachments": []any{
			map[string]any{"fallback": "a synthetic request", "text": me + "a synthetic review request"}}}, nil, true, 1},
		{"@here while the viewer is away", ch, map[string]any{"text": "<!here> a synthetic ping"}, func() { presence("away") }, true, 0},
		{"@here while the viewer is active", ch, map[string]any{"text": "<!here> another synthetic ping"}, func() { presence("active") }, true, 1},
		{"@here older than the session", ch, map[string]any{"text": "<!here> a synthetic ping from before", "ts": stamp(time.Now().Add(-2 * time.Hour))}, nil, true, 0},
		{"a keyword in a bot's message", ch, map[string]any{"subtype": "bot_message", "bot_id": "B0SYNTHBOT1", "username": "synthbot",
			"text": "synthkeyword went up"}, nil, true, 0},
		{"a keyword in a workflow's message", ch, map[string]any{"subtype": "bot_message", "bot_id": "B0SYNTHWFB1",
			"bot_profile": map[string]any{"id": "B0SYNTHWFB1", "name": "synth workflow", "is_workflow_bot": true},
			"text":        "synthkeyword is due"}, nil, true, 1},
		{"a keyword in a person's message", ch, map[string]any{"text": "the synthkeyword report"}, nil, true, 1},
		{"a plain message", ch, map[string]any{"text": "a synthetic plain line"}, nil, true, 0},
		{"@channel where it's suppressed", quiet, map[string]any{"text": "<!channel> a synthetic announcement"}, nil, true, 0},
		{"a user group where @channel is suppressed", quiet, map[string]any{"text": group + "a synthetic call for the crew"}, nil, true, 1},
		{"someone's join", ch, map[string]any{"subtype": "channel_join", "text": "<@" + sender + "> has joined the channel"}, nil, false, 0},
		{"a topic change", ch, map[string]any{"subtype": "channel_topic", "topic": "a synthetic topic",
			"text": "set the channel topic: a synthetic topic"}, nil, false, 0},
		{"a huddle's thread", ch, map[string]any{"subtype": "huddle_thread", "text": ""}, nil, false, 0},
		{"a plain message where every message badges", every, map[string]any{"text": "a synthetic plain line"}, nil, true, 1},
		// getShouldBadgeAllUnreadsForChannelId is `n && !isMuted`
		{"a plain message where every message badges but the channel is muted", mutedEvery, map[string]any{"text": "a synthetic plain line"}, nil, true, 0},
		{"the viewer added by someone", ch, map[string]any{"subtype": "channel_join", "user": fakeslack.SelfID, "inviter": sender,
			"text": me + "has joined the channel"}, nil, true, 1},
	} {
		if tc.before != nil {
			tc.before()
		}
		if got := row(tc.ch, tc.ev); got.Unread != tc.unread || got.Mentions != tc.mentions {
			t.Errorf("%s: unread %v with %d mentions, want %v with %d", tc.name, got.Unread, got.Mentions, tc.unread, tc.mentions)
		}
	}
	// read anywhere: the server's channel_marked clears the row
	read := stamp(time.Now())
	row(ch, map[string]any{"text": me + "a synthetic question", "ts": read})
	fs.Push(map[string]any{"type": "channel_marked", "channel": ch, "ts": read, "unread_count_display": 0, "mention_count_display": 0})
	flush(t, a, fs, log)
	if c := a.Count(ch); c.Unread || c.Mentions != 0 {
		t.Errorf("read elsewhere (channel_marked): unread %v with %d mentions", c.Unread, c.Mentions)
	}
}

// until polls cond for up to 10 s.
func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for dl := time.Now().Add(10 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(dl) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}
