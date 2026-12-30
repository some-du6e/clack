package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// Synthetic sender identities, one per case Slack's web client tells
// apart (sender.go, badge.go). Shapes follow real messages (2026-11-08):
// an agent app's reply carries its bot user plus bot_profile with Slack's
// generic plugin icons; an app posting with the user's token carries the
// user plus the app's bot_id, app_id and bot_profile.
func identityApp(t *testing.T) *App {
	a, _ := testApp(t)
	a.S.PutUsers([]slack.User{
		{ID: "UAGENT", Name: "agentbot", RealName: "Agent", IsBot: true, AgentStatus: "consistently_an_agent",
			Profile: slack.Profile{AvatarHash: "g0agent", BotID: "BAGENT", APIAppID: "AAGENT"}},
		{ID: "UWF", Name: "workflow", IsBot: true, IsWorkflowBot: true, Profile: slack.Profile{BotID: "BWF"}},
		{ID: "UAF", Name: "agentforce", IsBot: true, IsAgentforceBot: true},
		{ID: "UAPPU", Name: "appuser", IsAppUser: true},
		{ID: "USLACKBOT", Name: "slackbot", RealName: "Slackbot"},
		// users.info's shape for the Slack system user (is_bot and
		// is_app_user false)
		{ID: "USLACK", Name: "slack", RealName: "Slack", TeamID: "T0266FRGM", Color: "757575",
			Profile: slack.Profile{RealName: "Slack", DisplayName: "Slack", AvatarHash: "svb051040db2"}},
	})
	a.S.PutBot("BSTORE", store.BotInfo{Name: "Stored Bot", Icon: "https://img.example/store72.png", AppID: "ASTORE"})
	a.S.PutBot("BWFB", store.BotInfo{Name: "Workflow Builder", Icon: "https://img.example/wfb72.png", AppID: "A0112L5RZ5E", Workflow: true})
	return a
}

var genericIcons = slack.Icons{Image36: "https://a.slack-edge.com/80588/img/plugins/app/bot_36.png",
	Image48: "https://a.slack-edge.com/80588/img/plugins/app/bot_48.png",
	Image72: "https://a.slack-edge.com/80588/img/plugins/app/service_72.png"}

func TestSenderIdentity(t *testing.T) {
	a := identityApp(t)
	for _, c := range []struct {
		name       string
		m          slack.Message
		wantName   string
		wantAvatar string // "" = the member's (the UI reads the user)
		wantBot    bool
	}{
		{"agent app reply (user + bot_profile with generic icons)", slack.Message{User: "UAGENT", BotID: "BAGENT",
			BotProfile: &slack.BotProfile{ID: "BAGENT", Name: "agent", AppID: "AAGENT", UserID: "UAGENT", Icons: genericIcons}}, "", "", false},
		{"app posting as the user (user + bot_id + bot_profile)", slack.Message{User: "U1", BotID: "BX",
			BotProfile: &slack.BotProfile{ID: "BX", Name: "Slack Extra", AppID: "AX", Icons: slack.Icons{Image72: "https://img.example/extra72.png"}}}, "", "", false},
		{"username and icons on a message with a user are ignored", slack.Message{User: "U1", BotID: "BX", Subtype: "bot_message",
			Username: "Override", Icons: &slack.Icons{Image48: "https://img.example/o48.png"}}, "", "", false},
		{"display_as_bot is ignored", slack.Message{User: "U1", DisplayAsBot: true}, "", "", false},
		{"user-less bot: bot_profile name and icons", slack.Message{BotID: "BNEW", Subtype: "bot_message",
			BotProfile: &slack.BotProfile{ID: "BNEW", Name: "Profiled", Icons: slack.Icons{Image36: "https://img.example/p36.png", Image72: "https://img.example/p72.png"}}},
			"Profiled", "https://img.example/p72.png", true},
		{"user-less bot: username + icon_url override the profile", slack.Message{BotID: "BNEW", Subtype: "bot_message", Username: "Custom Name",
			Icons:      &slack.Icons{Image48: "https://img.example/u48.png", Image72: "https://img.example/u72.png"},
			BotProfile: &slack.BotProfile{ID: "BNEW", Name: "Profiled", Icons: genericIcons}}, "Custom Name", "https://img.example/u72.png", true},
		{"user-less bot: icon_emoji", slack.Message{BotID: "BNEW", Username: "Party", Icons: &slack.Icons{Emoji: ":tada:"}}, "Party", "1f389", true},
		{"user-less bot: the store bot's icon", slack.Message{BotID: "BSTORE", Subtype: "bot_message"}, "Stored Bot", "https://img.example/store72.png", true},
		{"Workflow Builder prefers its own icon", slack.Message{BotID: "BWFB", Icons: &slack.Icons{Image72: "https://img.example/msg72.png"}},
			"Workflow Builder", "https://img.example/wfb72.png", true},
		// the Slack system user's DM (D… with USLACK): apps post Slack's
		// notices as user-less bot_messages with a username, one icons
		// image and a bot_profile of their own (clod's DM, 2026-11-21)
		{"system DM: username + icons.image_48 over the bot_profile", slack.Message{BotID: "B0SYSAPP001", AppID: "A0SYSAPP001", Subtype: "bot_message",
			Username: "Workspace notices", Icons: &slack.Icons{Image48: "https://img.example/notice48.png"},
			BotProfile: &slack.BotProfile{ID: "B0SYSAPP001", Name: "Notices app", AppID: "A0SYSAPP001", UserID: "U0SYSAPP001",
				Icons: slack.Icons{Image36: "https://img.example/bp36.png", Image48: "https://img.example/bp48.png", Image72: "https://img.example/bp72.png"}}},
			"Workspace notices", "https://img.example/notice48.png", true},
		{"user-less bot with no icons anywhere: Slack's ava_0002", slack.Message{BotID: "BNEW",
			BotProfile: &slack.BotProfile{ID: "BNEW", Name: "Plain"}}, "Plain", DefaultBotAvatar, true},
	} {
		c.m.TS, c.m.Text = "1700000000.000100", "synthetic"
		v := a.message("C1", &c.m)
		if v.Name != c.wantName {
			t.Errorf("%s: name %q, want %q", c.name, v.Name, c.wantName)
		}
		if c.wantAvatar == "" && v.Avatar != "" || c.wantAvatar != "" && !strings.Contains(v.Avatar, c.wantAvatar) {
			t.Errorf("%s: avatar %q, want %q", c.name, v.Avatar, c.wantAvatar)
		}
		if v.IsBot != c.wantBot {
			t.Errorf("%s: IsBot %v, want %v", c.name, v.IsBot, c.wantBot)
		}
	}
}

func TestSenderIconsPick(t *testing.T) {
	ic := &SenderIcons{Image36: "36", Image48: "48", Image72: "72"}
	for px, want := range map[int]string{24: "36", 36: "36", 40: "48", 72: "72", 192: "72"} {
		if got := ic.Pick(px); got != want {
			t.Errorf("Pick(%d) = %q, want %q", px, got, want)
		}
	}
	if (&SenderIcons{Emoji: ":x:"}).Pick(72) != "" || (*SenderIcons)(nil).Pick(72) != "" {
		t.Error("no images should pick nothing")
	}
}

func TestSenderBadge(t *testing.T) {
	a := identityApp(t)
	a.SetExperimentGroup("show_as_agent", "on")
	a.SetExperimentGroup("agent_badge", "on")
	cases := []struct{ user, bot, want string }{
		{"U1", "", ""},                 // a person
		{"U1", "BX", ""},               // an app posting as the person
		{"USLACKBOT", "", ""},          // Slackbot is served is_bot false
		{"USLACK", "", ""},             // the Slack system user: JA+h's memberIsHuman || isSlackSystemUser
		{"UAGENT", "BAGENT", BadgeApp}, // agent_status alone isn't read (support_lots_of_agents off)
		{"UWF", "", BadgeWorkflow},     // is_workflow_bot
		{"UAF", "", BadgeAgentforce},   // is_agentforce_bot
		{"UAPPU", "", BadgeApp},        // is_app_user
		{"", "BSTORE", BadgeApp},       // user-less bot
		{"", "BWFB", BadgeWorkflow},    // the bot's is_workflow_bot
		{"", "BUNKNOWN", BadgeApp},     // unknown bot: still APP
		{"UNOTLOADED", "", ""},         // not loaded yet: Slack's unknown placeholder
	}
	for _, c := range cases {
		if got := a.SenderBadge(c.user, c.bot); got != c.want {
			t.Errorf("SenderBadge(%q, %q) = %q, want %q", c.user, c.bot, got, c.want)
		}
	}
	// the app's full profile says is_shown_as_agent: AGENT
	putCard(a, "B:BAGENT", AppCard{AppID: "AAGENT", ShownAsAgent: true})
	if got := a.SenderBadge("UAGENT", "BAGENT"); got != BadgeAgent {
		t.Errorf("shown-as-agent app: %q, want AGENT", got)
	}
	a.SetExperimentGroup("agent_badge", "off")
	if got := a.SenderBadge("UAGENT", "BAGENT"); got != BadgeApp {
		t.Errorf("agent_badge off: %q, want APP", got)
	}
	// support_lots_of_agents: agent_status decides
	a.SetExperimentGroup("agent_badge", "on")
	a.SetExperimentGroup("support_lots_of_agents", "on")
	putCard(a, "B:BAGENT", AppCard{AppID: "AAGENT"})
	if got := a.SenderBadge("UAGENT", "BAGENT"); got != BadgeAgent {
		t.Errorf("support_lots_of_agents + consistently_an_agent: %q, want AGENT", got)
	}
}

func putCard(a *App, key string, card AppCard) {
	c := a.appCards()
	c.mu.Lock()
	c.m[key] = &appCardEntry{card: card}
	c.mu.Unlock()
}

func TestAdjacent(t *testing.T) {
	ic := func(u string) *SenderIcons { return &SenderIcons{Image72: u} }
	for _, c := range []struct {
		name       string
		prev, msg  Message
		wantAdjoin bool
	}{
		{"same user", Message{User: "U1"}, Message{User: "U1"}, true},
		{"different users", Message{User: "U1"}, Message{User: "U2"}, false},
		{"same user, one via an app (bot_id)", Message{User: "U1"}, Message{User: "U1", BotID: "BX"}, true},
		{"same bot user, different username/icons", Message{User: "UB", Username: "a"}, Message{User: "UB", Username: "b", Icons: ic("x")}, true},
		{"user-less bot, same bot", Message{BotID: "B1"}, Message{BotID: "B1"}, true},
		{"user-less bot, different bots", Message{BotID: "B1"}, Message{BotID: "B2"}, false},
		{"user-less bot, username changed", Message{BotID: "B1", Username: "a"}, Message{BotID: "B1", Username: "b"}, false},
		{"user-less bot, username dropped", Message{BotID: "B1", Username: "a"}, Message{BotID: "B1"}, true},
		{"user-less bot, icons changed", Message{BotID: "B1", Icons: ic("a")}, Message{BotID: "B1", Icons: ic("b")}, false},
		{"user-less bot after its bot user", Message{User: "UB", BotID: "B1"}, Message{BotID: "B1"}, true},
		{"username only", Message{Username: "rss"}, Message{Username: "rss"}, true},
		{"bot user then user-less same bot with username", Message{User: "UB", BotID: "B1"}, Message{BotID: "B1", Username: "x"}, false},
	} {
		if got := Adjacent(&c.prev, &c.msg); got != c.wantAdjoin {
			t.Errorf("%s: Adjacent = %v, want %v", c.name, got, c.wantAdjoin)
		}
	}
}

// pin_added records who pinned it (the label's "Pinned by …");
// pin_removed clears it.
func TestPinEventPinnedBy(t *testing.T) {
	a, _ := testApp(t)
	a.S.SetLatest("C1", []slack.Message{{Type: "message", TS: "1700000000.000100", User: "U1", Text: "synthetic"}}, false)
	a.Inject(rtm("pin_added", map[string]any{"user": "U2", "channel_id": "C1", "event_ts": "1700000100.000200",
		"item": map[string]any{"type": "message", "channel": "C1", "created_by": "U2", "created": 1700000100,
			"message": map[string]any{"ts": "1700000000.000100", "user": "U1", "text": "synthetic"}}}))
	got := func() Message {
		m, ok := a.S.Find("C1", "1700000000.000100")
		if !ok {
			t.Fatal("message gone")
		}
		return a.message("C1", &m)
	}
	if m := got(); !m.Pinned || m.PinnedBy != "U2" {
		t.Errorf("after pin_added: pinned %v by %q, want U2", m.Pinned, m.PinnedBy)
	}
	a.Inject(rtm("pin_removed", map[string]any{"user": "U2", "channel_id": "C1",
		"item": map[string]any{"type": "message", "channel": "C1", "message": map[string]any{"ts": "1700000000.000100"}}}))
	if m := got(); m.Pinned || m.PinnedBy != "" {
		t.Errorf("after pin_removed: pinned %v by %q", m.Pinned, m.PinnedBy)
	}
}

// SenderBot against Slack's Emf2 maybeGetBotAndMemberByIds (MessageSender's
// botId, the one the sender's hover card and click both ask for): the
// message's bot when the store holds it; else the member's own bot
// (getBotIdFromMember) when it's another one the store holds; else the
// message's bot_profile; else the last tried. A message posted with a bot
// that's gone (an app reinstalled under a new bot) stands for the
// member's live bot.

func TestSenderBotLikeSlack(t *testing.T) {
	a := New(slack.New(slack.Creds{Token: "xoxc-test", Team: "T0VIEWER01", UserID: "USELF"}), store.New(""))
	a.S.PutUsers([]slack.User{
		{ID: "UBOT00001", IsBot: true, Profile: slack.Profile{BotID: "B0LIVE0001"}},
		{ID: "UBOT00002", IsBot: true, Profile: slack.Profile{BotID: "B0STALE001"}},
		{ID: "UHUMAN001", Profile: slack.Profile{BotID: "B0LIVE0001"}}, // a person's bot_id is no member bot
	})
	a.S.PutBot("B0LIVE0001", store.BotInfo{Name: "live"})
	a.S.PutBot("B0NEWER001", store.BotInfo{Name: "newer"})
	a.S.PutNonexistentBots([]string{"B0GONE0001", "B0STALE001"})
	bp := func(id string) *BotProfile { return &BotProfile{ID: id, AppID: "A1"} }
	for _, c := range []struct {
		name, user, bot string
		bp              *BotProfile
		want            string
	}{
		{"the message's bot, held", "UBOT00002", "B0NEWER001", bp("B0NEWER001"), "B0NEWER001"},
		{"the message's bot gone: the member's live bot", "UBOT00001", "B0GONE0001", bp("B0GONE0001"), "B0LIVE0001"},
		{"the message's bot gone, the member's stale too: the bot_profile", "UBOT00002", "B0GONE0001", bp("B0GONE0001"), "B0GONE0001"},
		{"a person posting through an app: the message's bot", "UHUMAN001", "B0GONE0001", bp("B0GONE0001"), "B0GONE0001"},
		{"no bot on the message: the member's", "UBOT00001", "", nil, "B0LIVE0001"},
		{"a bot with no member", "", "B0NEWER001", nil, "B0NEWER001"},
		{"nothing", "UHUMAN001", "", nil, ""},
	} {
		if got := senderBotFor(a, c.user, c.bot, c.bp); got != c.want {
			t.Errorf("%s: %q, want %q (Emf2 maybeGetBotAndMemberByIds)", c.name, got, c.want)
		}
	}
}

// senderBotFor is the bot a sender stands for.
func senderBotFor(a *App, user, bot string, bp *BotProfile) string {
	return a.SenderBot(&Message{User: user, BotID: bot, BotProfile: bp}, false)
}

// What SenderBot asks bots.info for (review of thread-header-hover-3):
// as getBotById, never Slack's own bots or ids that don't look like a
// bot's, with the message's app (getBotByMsg's app_id: the bot_profile's)
// for the message's bot and the member's api_app_id for the member's; only
// while the sender's trigger or click is in use (a row's draw asks
// nothing, as senderOf leaves senders with a user or a bot_profile alone);
// and only the bots whose answer can change the pick: the message's while
// the member's stands in for it.

func TestSenderBotAsksLikeSlack(t *testing.T) {
	a := New(slack.New(slack.Creds{Token: "xoxc-test", Team: "T0VIEWER01", UserID: "USELF"}), store.New(""))
	a.S.PutUsers([]slack.User{
		{ID: "UBOT00001", IsBot: true, Profile: slack.Profile{BotID: "B0LIVE0001", APIAppID: "A0MEMBER01"}},
		{ID: "UBOT00002", IsBot: true, Profile: slack.Profile{BotID: "B0UNKNOWN2", APIAppID: "A0MEMBER02"}},
	})
	a.S.PutBot("B0LIVE0001", store.BotInfo{Name: "live"})
	a.S.TakeMissingNames() // start clean
	asked := func() []string {
		_, bots := a.S.TakeMissingNames()
		slices.Sort(bots)
		return bots
	}
	// a row's draw: nothing asked
	senderBotAsk(a, &Message{User: "UBOT00001", BotID: "B0NEWER001", BotProfile: &BotProfile{ID: "B0NEWER001", AppID: "A0MSGAPP01"}}, false)
	if got := asked(); len(got) != 0 {
		t.Errorf("a row's draw asked bots.info for %v; a sender asks only while its trigger is in use", got)
	}
	// the trigger in use: the message's bot, which the member's live bot
	// stands in for, with the message's app
	senderBotAsk(a, &Message{User: "UBOT00001", BotID: "B0NEWER001", BotProfile: &BotProfile{ID: "B0NEWER001", AppID: "A0MSGAPP01"}}, true)
	if got := asked(); !slices.Equal(got, []string{"B0NEWER001"}) || a.S.MissingBotApp("B0NEWER001") != "A0MSGAPP01" {
		t.Errorf("the hovered sender asked for %v (app %q); want B0NEWER001 with A0MSGAPP01", got, a.S.MissingBotApp("B0NEWER001"))
	}
	// the member's bot unknown too: both, each with its app
	senderBotAsk(a, &Message{User: "UBOT00002", BotID: "B0NEWER002", BotProfile: &BotProfile{ID: "B0NEWER002", AppID: "A0MSGAPP02"}}, true)
	if got := asked(); !slices.Equal(got, []string{"B0NEWER002", "B0UNKNOWN2"}) || a.S.MissingBotApp("B0UNKNOWN2") != "A0MEMBER02" {
		t.Errorf("asked for %v (the member's with app %q); want B0NEWER002 and B0UNKNOWN2 with A0MEMBER02", got, a.S.MissingBotApp("B0UNKNOWN2"))
	}
	// Slack's own bots, and a bot with no member: nothing to ask
	for _, m := range []*Message{
		{User: "UBOT00001", BotID: "B01", BotProfile: &BotProfile{ID: "B01"}},
		{User: "UBOT00001", BotID: "BSLACKBOT"},
		{BotID: "B0NOMEMBR1", BotProfile: &BotProfile{ID: "B0NOMEMBR1", AppID: "A1"}},
	} {
		senderBotAsk(a, m, true)
	}
	if got := asked(); len(got) != 0 {
		t.Errorf("asked bots.info for %v; Slack's own bots are never asked for, and a bot with no member is its bot_profile's", got)
	}
}

// senderBotAsk is SenderBot with ask.
func senderBotAsk(a *App, m *Message, ask bool) string { return a.SenderBot(m, ask) }

// A Workflow Builder post from a bot not yet cached badges WORKFLOW
// (review of thread-header-hover-4): a user-less sender's bot is the
// store's, else its bot_profile (Emf2: c = botProfile while getBotById
// hasn't it), whose is_workflow_bot the badge reads; since round 4 such
// bots aren't asked for (senderOf leaves bot_profile senders alone).

func TestWorkflowBadgeFromBotProfile(t *testing.T) {
	a := New(slack.New(slack.Creds{Token: "xoxc-test", Team: "T0VIEWER01", UserID: "USELF"}), store.New(""))
	if !convertedWorkflow(a, "C0WORKFLOW", slack.Message{TS: "1700000000.000100", BotID: "B0WORKFLOW1",
		BotProfile: &slack.BotProfile{ID: "B0WORKFLOW1", Name: "Standup", AppID: "A0WF", IsWorkflowBot: true}}) {
		t.Error("the message's bot_profile lost is_workflow_bot")
	}
	if got := senderBadgeOf(a, "", "B0WORKFLOW1", workflowProfile("B0WORKFLOW1")); got != BadgeWorkflow {
		t.Errorf("a Workflow Builder post from an uncached bot badges %q, want %q (its bot_profile's is_workflow_bot)", got, BadgeWorkflow)
	}
}

// senderBadgeOf and the workflow bot_profile.
func senderBadgeOf(a *App, user, bot string, bp *BotProfile) string {
	return a.SenderBadgeBP(user, bot, bp)
}
func workflowProfile(id string) *BotProfile { return &BotProfile{ID: id, Workflow: true} }
func convertedWorkflow(a *App, ch string, m slack.Message) bool {
	v := a.message(ch, &m)
	return v.BotProfile != nil && v.BotProfile.Workflow
}

// botHomeTeam against Slack's rIIG getTeamIdFromBotOrUser (useProfileHoverApp's
// homeWorkspaceId, sent as apps.profile.get bot_home_team): the bot's
// team_id when it's a workspace's, then the message's bot_profile.team_id,
// then getTeamIdFromBotAppUser over the member (its workspace; its Grid
// workspaces, the viewer's when it's among them; the viewer's for none,
// Slackbot, the system user, a deactivated org member). An external Slack
// Connect bot posting with no user asked with the viewer's workspace.

func TestBotHomeTeamLikeSlack(t *testing.T) {
	const cur, ext, other = "T0VIEWER01", "T0PARTNER1", "T0OTHERWS1"
	a := New(slack.New(slack.Creds{Token: "xoxc-test", Team: cur, UserID: "USELF"}), store.New(""))
	a.S.PutUsers([]slack.User{
		{ID: "UWS000001", TeamID: other, IsBot: true},
		{ID: "UGRID0001", TeamID: "E0ORG00001", IsBot: true, EnterpriseUser: &slack.EnterpriseUser{Teams: []string{other, ext}}},
		{ID: "UGRID0002", TeamID: "E0ORG00001", IsBot: true, EnterpriseUser: &slack.EnterpriseUser{Teams: []string{other, cur}}},
		{ID: "UGONE0001", TeamID: "E0ORG00001", IsBot: true, Deleted: true, EnterpriseUser: &slack.EnterpriseUser{Teams: []string{other}}},
		{ID: "USLACKBOT", TeamID: other, IsSlackbot: true},
		{ID: "UNOTEAM01", IsBot: true},
	})
	botTeamFrom(a, "B0EXTINFO1", ext, true)
	botTeamFrom(a, "B0EXTPROF1", ext, false)
	botTeamFrom(a, "B0ORGTEAM1", "E0ORG00001", true) // an org's id: not a workspace's
	for _, c := range []struct {
		name, bot, user, want string
	}{
		{"an external bot by bots.info, no user", "B0EXTINFO1", "", ext},
		{"an external bot by its messages' bot_profile, no user", "B0EXTPROF1", "", ext},
		{"the bot's team over the member's", "B0EXTINFO1", "UWS000001", ext},
		{"a bot whose team is an org's: the member's", "B0ORGTEAM1", "UWS000001", other},
		{"the member's workspace", "", "UWS000001", other},
		{"a Grid member: its first workspace", "", "UGRID0001", other},
		{"a Grid member in the viewer's workspace: the viewer's", "", "UGRID0002", cur},
		{"a deactivated org member: the viewer's", "", "UGONE0001", cur},
		{"Slackbot: the viewer's", "", "USLACKBOT", cur},
		{"a member with no team: the viewer's", "", "UNOTEAM01", cur},
		{"no member, an unknown bot: the viewer's", "B0UNKNOWN1", "", cur},
	} {
		if got := a.botHomeTeam(c.bot, c.user); got != c.want {
			t.Errorf("%s: bot_home_team %q, want %q (rIIG getTeamIdFromBotOrUser)", c.name, got, c.want)
		}
	}
}

// botTeamFrom stores bot id's team where Slack's getTeamIdFromBotOrUser
// reads it: bots.info's team_id (fromBotsInfo), else a message's
// bot_profile.team_id.
func botTeamFrom(a *App, id, team string, fromBotsInfo bool) {
	if fromBotsInfo {
		a.S.PutBot(id, store.BotInfo{Name: "a bot", TeamID: team})
		return
	}
	a.noteBotProfileTeam(id, team)
}

// botHosts is a Grid workspace's three ways to a bot: the edge cache
// (users/info, which knows BEDGE…), the enterprise host's bots.info (org
// apps, BORG…) and the team host's (the workspace's own bots, BWS…).
// BNET… drops the request (a 502); BGONE… nobody knows.
type botHosts struct {
	mu   sync.Mutex
	reqs []string // "edge B1,B2", "ent B1,B2 app_ids=…", "team …"
}

func (h *botHosts) serve(t *testing.T) *httptest.Server {
	bot := func(id string) map[string]any {
		return map[string]any{"id": id, "name": "bot " + id, "app_id": "A" + id[1:], "icons": map[string]string{"image_72": "https://img.example/" + id + ".png"}}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/edge/") {
			b, _ := io.ReadAll(r.Body)
			var body struct {
				Updated map[string]int `json:"updated_ids"`
			}
			_ = json.Unmarshal(b, &body)
			var ids []string
			res := []map[string]any{}
			for id, v := range body.Updated {
				if v != 0 {
					t.Errorf("edge users/info updated_ids[%s] = %d, want 0", id, v)
				}
				ids = append(ids, id)
				if strings.HasPrefix(id, "BEDGE") {
					res = append(res, bot(id))
				}
			}
			sort.Strings(ids)
			h.add("edge " + strings.Join(ids, ","))
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "results": res, "failed_ids": []string{}})
			return
		}
		_ = r.ParseForm()
		host := "team"
		if strings.HasPrefix(r.URL.Path, "/ent/") {
			host = "ent"
		}
		if !strings.HasSuffix(r.URL.Path, "/bots.info") {
			_, _ = w.Write([]byte(`{"ok":false,"error":"not_in_test"}`))
			return
		}
		ids := strings.Split(r.PostForm.Get("bots"), ",")
		req := host + " " + strings.Join(ids, ",")
		if r.PostForm.Has("app_ids") {
			req += " app_ids=" + r.PostForm.Get("app_ids")
		}
		h.add(req)
		var found []map[string]any
		for _, id := range ids {
			switch {
			case strings.HasPrefix(id, "BNET"):
				w.WriteHeader(http.StatusBadGateway)
				return
			case host == "ent" && strings.HasPrefix(id, "BORG"), host == "team" && strings.HasPrefix(id, "BWS"):
				found = append(found, bot(id))
			}
		}
		if len(found) == 0 {
			_, _ = w.Write([]byte(`{"ok":false,"error":"bots_not_found"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "bots": found})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (h *botHosts) add(r string) {
	h.mu.Lock()
	h.reqs = append(h.reqs, r)
	h.mu.Unlock()
}

func (h *botHosts) take() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.reqs
	h.reqs = nil
	return out
}

func TestSender(t *testing.T) {
	// A bot replier's reply-bar picture (iR00 oV): reply_user_icons first;
	// under agent_identity_overrides the latest reply's icons when it's the
	// bot's; else the bot's own icon.
	t.Run("ReplyBarBotAvatar", func(t *testing.T) {
		a, _ := testApp(t)
		const bot = "B0EXPBOT01"
		a.S.PutBot(bot, store.BotInfo{Name: "Deploy Bot", Icon: "https://avatars.invalid/bot-72.png"})
		a.S.SetThread("C1", "1.000100", []slack.Message{
			{TS: "1.000100", User: "U1", Text: "a synthetic root", ThreadTS: "1.000100", ReplyCount: 1},
			{TS: "1.000200", BotID: bot, Text: "a synthetic agent reply", ThreadTS: "1.000100",
				Icons: &slack.Icons{Image48: "https://avatars.invalid/agent-48.png"}},
		})
		root := &Message{TS: "1.000100", Channel: "C1", ThreadTS: "1.000100", ReplyCount: 1, ReplyUsers: []string{bot}, LatestReply: "1.000200"}
		for group, want := range map[string]string{"on": "https://avatars.invalid/agent-48.png", "off": "https://avatars.invalid/bot-72.png"} {
			a.SetExperimentGroup("agent_identity_overrides", group)
			if got := a.ReplyBarBotAvatar(root, bot, 48); got != want {
				t.Errorf("%s: %q, want %q", group, got, want)
			}
		}
		root.ReplyUserIcons = []slack.ReplyUserIcon{{ID: bot, IconURL: "https://avatars.invalid/override.png"}}
		if got := a.ReplyBarBotAvatar(root, bot, 48); got != "https://avatars.invalid/override.png" {
			t.Errorf("reply_user_icons: %q", got)
		}
		for id, want := range map[string]bool{bot: true, "@B0EXPBOT01": true, "U0EXPUSER1": false, "B12": false, "Bxxxxxxxxx": false} {
			if LooksLikeBotID(id) != want {
				t.Errorf("LooksLikeBotID(%q) != %v", id, want)
			}
		}
	})

	// Karim's log: bots.info answered bots_not_found for bots the enterprise
	// host doesn't know, and a connection reset left a bot unnamed for the
	// rest of the session. Slack's fetchBotsById asks the edge cache's
	// users/info first and bots.info only for the rest, with the messages'
	// app ids; Clack asks the team host once more for what the enterprise
	// host doesn't know, forgets ids whose request failed on the way so the
	// next draw asks again, and keeps the ones nothing returned as
	// non-existent bots, as the UnknownFetchManager's upsertNonExistent does.
	t.Run("ResolveBotsLikeFetchBotsByID", func(t *testing.T) {
		h := &botHosts{}
		srv := h.serve(t)
		c := slack.New(slack.Creds{Token: "xoxc-team", EnterpriseToken: "xoxc-org", UserID: "USELF", Team: "T1", EnterpriseID: "E1",
			TeamURL: srv.URL + "/team/", EnterpriseURL: srv.URL + "/ent/"})
		c.EdgeURL = srv.URL + "/edge/"
		a := New(c, store.New(""))
		t.Cleanup(a.Shutdown)
		ctx := context.Background()

		ids := []string{"BEDGE01", "BORG01", "BWS01", "BGONE01"}
		for _, id := range ids {
			app := ""
			if id == "BWS01" {
				app = "AWS01" // its message said which app it came from
			}
			a.S.NoteMissingBotApp(id, app)
		}
		_, bots := a.S.TakeMissingNames()
		got := a.resolve(ctx, nil, nil, bots)
		sort.Strings(got)
		// BGONE01, which nothing returns, comes back as a non-existent bot (the
		// UnknownFetchManager's upsertNonExistent): "names" draws again what
		// drew it unknown
		if want := []string{"BEDGE01", "BGONE01", "BORG01", "BWS01"}; !slices.Equal(got, want) {
			t.Errorf("resolved %v, want %v", got, want)
		}
		if !a.S.BotNonexistent("BGONE01") {
			t.Error("BGONE01, which neither host returned, isn't a non-existent bot")
		}
		want := []string{
			"edge BEDGE01,BGONE01,BORG01,BWS01",        // the edge cache first, every id
			"ent BORG01,BWS01,BGONE01 app_ids=,AWS01,", // bots.info for the rest, app_ids lined up
			"team BWS01,BGONE01 app_ids=AWS01,",        // what the org host left out, once on the team host
		}
		if reqs := h.take(); !slices.Equal(reqs, want) {
			t.Errorf("requests\n%s\nwant\n%s", strings.Join(reqs, "\n"), strings.Join(want, "\n"))
		}
		for _, id := range []string{"BEDGE01", "BORG01", "BWS01"} {
			if b, ok := a.S.Bot(id); !ok || b.Name != "bot "+id || b.Icon == "" || a.S.BotNonexistent(id) {
				t.Errorf("%s stored as %+v %v", id, b, ok)
			}
		}

		// one bot the org host answers bots_not_found for (Karim's
		// "bots.info: slack bots.info: bots_not_found")
		a.S.NoteMissingBot("BWS02")
		_, bots = a.S.TakeMissingNames()
		if got := a.resolve(ctx, nil, nil, bots); !slices.Equal(got, []string{"BWS02"}) {
			t.Errorf("a workspace bot the org host doesn't know: resolved %v", got)
		}
		if reqs := h.take(); !slices.Equal(reqs, []string{"edge BWS02", "ent BWS02", "team BWS02"}) {
			t.Errorf("requests %v", reqs)
		}

		// a request that failed on the way (Karim's connection reset): asked
		// again at the next draw; one nobody knows is not
		a.S.NoteMissingBot("BNET01")
		_, bots = a.S.TakeMissingNames()
		if got := a.resolve(ctx, nil, nil, bots); len(got) != 0 {
			t.Errorf("resolved %v through a failed request", got)
		}
		if a.S.BotNonexistent("BNET01") {
			t.Error("a bot whose request failed is non-existent: it's asked again instead")
		}
		if reqs := h.take(); !slices.Equal(reqs, []string{"edge BNET01", "ent BNET01"}) {
			t.Errorf("requests %v (no team host retry after a failed request)", reqs)
		}
		for _, id := range []string{"BNET01", "BGONE01", "BEDGE01"} {
			a.S.NoteMissingBot(id) // the next draw
		}
		if _, bots := a.S.TakeMissingNames(); !slices.Equal(bots, []string{"BNET01"}) {
			t.Errorf("asked again: %v, want only the bot whose request failed", bots)
		}
	})
}
