package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// Synthetic fixtures only: the experiments the channel header and details
// follow (chperms.go, mpdm_name.go, enterprise_prefs.go), each in every
// group Slack's code tells apart.

// waitGrants waits for permissions/info's answer for ch to be cached.
func waitGrants(t *testing.T, a *App, ch string) {
	t.Helper()
	dl := time.Now().Add(5 * time.Second)
	for {
		pc := a.chPerms()
		pc.mu.Lock()
		_, ok := pc.m[ch]
		pc.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(dl) {
			t.Fatalf("no permissions/info answer for %s", ch)
		}
		a.ChannelGrant(ch, PermSetChannelTopic)
		time.Sleep(5 * time.Millisecond)
	}
}

// forgetGrants drops the cached grants (a new permissions/info answer).
func forgetGrants(a *App) {
	pc := a.chPerms()
	pc.mu.Lock()
	pc.m = map[string]chPermEntry{}
	pc.mu.Unlock()
}

// canUserSetTopicForChannelWithReasonById / canUserSetPurpose: only the
// SET_CHANNEL_TOPIC / SET_CHANNEL_PURPOSE grants edit topic and
// description, 1:1 DMs' topics aside, in every group. Slack dropped
// channel_topic_purpose_setting_restrict_to_channel_managers and kept its
// on path (boot-shared iJOl, GvU9; build 8f19be21ed7e, the 2026-11-21
// drift), so the old gate forced to any group changes nothing.
func TestTopicPurposeRestrictedToGrants(t *testing.T) {
	a, f := testApp(t)
	a.S.PutConv(slack.Conversation{ID: "C2", Name: "random", IsChannel: true, IsMember: true})
	a.S.PutConv(slack.Conversation{ID: "C3", Name: "elsewhere", IsChannel: true})
	a.S.PutConv(slack.Conversation{ID: "C4", Name: "old", IsChannel: true, IsMember: true, IsArchived: true})
	a.S.PutConv(slack.Conversation{ID: "G1", Name: "mpdm-me--alice--bob-1", IsMPIM: true, IsMember: true, Members: []string{"USELF", "U1", "U2"}})
	a.S.PutConv(slack.Conversation{ID: "G2", Name: "partners", IsMPIM: true, IsMember: true, IsExtShared: true})
	f.reply["info"] = `{"ok":true,"allowed":["CAN_AT_CHANNEL"]}`
	evs, stop := a.Subscribe()
	defer stop()
	for _, ch := range []string{"C2", "G1", "D1"} {
		waitGrants(t, a, ch)
	}
	next(t, evs, "permissions")

	const old = "channel_topic_purpose_setting_restrict_to_channel_managers"
	for _, group := range []string{"", "off", "control", "on"} {
		a.SetExperimentGroup(old, group)
		if a.CanSetTopic("C2") || a.CanSetPurpose("C2") || a.CanSetTopic("G1") {
			t.Errorf("%q: a member edits topic or description without the grants", group)
		}
		if !a.CanSetTopic("D1") {
			t.Errorf("%q: a 1:1 DM's topic needs no grant", group)
		}
		if a.CanSetTopic("C3") || a.CanSetPurpose("C3") {
			t.Errorf("%q: a non-member edits without the grants", group)
		}
		if a.CanSetTopic("C4") || a.CanSetPurpose("C4") || a.CanSetTopic("G2") || a.CanSetPurpose("G1") {
			t.Errorf("%q: archived channel, Slack Connect group DM or a group DM's purpose is editable", group)
		}
	}
	a.ClearExperimentGroup(old)

	forgetGrants(a)
	f.reply["info"] = `{"ok":true,"allowed":["SET_CHANNEL_TOPIC","SET_CHANNEL_PURPOSE"]}`
	waitGrants(t, a, "C2")
	waitGrants(t, a, "C3")
	if !a.CanSetTopic("C2") || !a.CanSetPurpose("C2") || !a.CanSetTopic("C3") || !a.CanSetPurpose("C3") {
		t.Error("the grants don't allow it")
	}
	if a.CanSetTopic("C4") || a.CanSetPurpose("C4") {
		t.Error("an archived channel's topic or description is editable with the grants")
	}

	// a guest gets only what the grants give, and a 1:1 DM's topic isn't
	// a guest's to set
	forgetGrants(a)
	f.reply["info"] = `{"ok":true,"allowed":[]}`
	waitGrants(t, a, "C2")
	waitGrants(t, a, "D1")
	a.S.Self.IsRestricted = true
	if u, ok := a.S.User("USELF"); ok {
		u.IsRestricted = true
	}
	if a.CanSetTopic("C2") || a.CanSetPurpose("C2") || a.CanSetTopic("D1") {
		t.Error("a guest edits the topic without a grant")
	}
}

// The grants are one edge permissions/info call per conversation:
// {user_id, permissions, channel_id}, no channel_id for a 1:1 DM.
func TestChannelGrantRequest(t *testing.T) {
	a, f := testApp(t)
	f.reply["info"] = `{"ok":true,"allowed":["SET_CHANNEL_TOPIC"]}`
	got, err := a.fetchChannelGrants(context.Background(), "C1")
	if err != nil || !got[PermSetChannelTopic] || got[PermSetChannelPurpose] {
		t.Fatalf("fetchChannelGrants = %v, %v", got, err)
	}
	if _, err := a.fetchChannelGrants(context.Background(), "D1"); err != nil {
		t.Fatal(err)
	}
}

// mpdm_naming (tpcx kH) offers naming a group DM, sc_mpdm_naming (QW) a
// Slack Connect one; a frontline worker can't (Fpkn q).
func TestCanNameMpdmFollowsExperiments(t *testing.T) {
	a, _ := testApp(t)
	a.S.PutConv(slack.Conversation{ID: "G1", Name: "mpdm-me--alice--bob-1", IsMPIM: true})
	a.S.PutConv(slack.Conversation{ID: "G2", Name: "Partners", IsMPIM: true, IsExtShared: true,
		Properties: json.RawMessage(`{"has_custom_mpdm_name":true}`)})
	cases := []struct {
		naming, sc string
		g1, g2     bool
	}{
		{"on", "on", true, true},
		{"on", "", true, false},
		{"", "on", false, false},
		{"off", "off", false, false},
	}
	for _, c := range cases {
		a.SetExperimentGroups(map[string]*string{"mpdm_naming": &c.naming, "sc_mpdm_naming": &c.sc})
		if a.CanNameMpdm("G1") != c.g1 || a.CanNameMpdm("G2") != c.g2 {
			t.Errorf("mpdm_naming %q sc %q: G1 %v G2 %v", c.naming, c.sc, a.CanNameMpdm("G1"), a.CanNameMpdm("G2"))
		}
	}
	if a.CanNameMpdm("C1") || a.CanNameMpdm("D1") {
		t.Error("a channel or a DM can be named")
	}
	on := "on"
	a.SetExperimentGroups(map[string]*string{"mpdm_naming": &on, "sc_mpdm_naming": &on})
	if u, ok := a.S.User("USELF"); ok {
		u.RestrictedUserType = "frontline_worker"
	}
	if a.CanNameMpdm("G1") {
		t.Error("a frontline worker can name a group DM")
	}
}

// RenameMpdm is renameChannelApi: conversations.rename {channel, name,
// validate}; under mpdm_naming the answer gets has_custom_mpdm_name (an
// empty name clears it), without it the answer is stored as it came.
func TestRenameMpdm(t *testing.T) {
	a, f := testApp(t)
	a.S.PutConv(slack.Conversation{ID: "G1", Name: "mpdm-me--alice--bob-1", IsMPIM: true, Members: []string{"USELF", "U1", "U2"}})
	a.SetExperimentGroup("mpdm_naming", "on")
	f.reply["conversations.rename"] = `{"ok":true,"channel":{"id":"G1","name":"Design crew","is_mpim":true,"members":["USELF","U1","U2"]}}`
	if err := a.RenameMpdm(context.Background(), "G1", "Design crew"); err != nil {
		t.Fatal(err)
	}
	if p := f.last("conversations.rename"); p.Get("channel") != "G1" || p.Get("name") != "Design crew" || p.Get("validate") != "true" {
		t.Errorf("conversations.rename params %v", p)
	}
	if n, ok := a.MpdmCustomName("G1"); !ok || n != "Design crew" || !a.MpdmHasCustomName("G1") {
		t.Errorf("after the rename: %q %v", n, ok)
	}
	f.reply["conversations.rename"] = `{"ok":true,"channel":{"id":"G1","name":"mpdm-me--alice--bob-1","is_mpim":true,"properties":{"has_custom_mpdm_name":true}}}`
	if err := a.RenameMpdm(context.Background(), "G1", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.MpdmCustomName("G1"); ok || a.MpdmHasCustomName("G1") {
		t.Error("an empty name kept the custom name")
	}
	// without mpdm_naming Slack leaves the answer's properties alone
	a.SetExperimentGroup("mpdm_naming", "")
	f.reply["conversations.rename"] = `{"ok":true,"channel":{"id":"G1","name":"Crew","is_mpim":true}}`
	if err := a.RenameMpdm(context.Background(), "G1", "Crew"); err != nil {
		t.Fatal(err)
	}
	if a.MpdmHasCustomName("G1") {
		t.Error("has_custom_mpdm_name set without mpdm_naming")
	}
	f.reply["conversations.rename"] = `{"ok":false,"error":"invalid_name_specials"}`
	var se *slack.Error
	if err := a.RenameMpdm(context.Background(), "G1", "a/b"); !errors.As(err, &se) || se.Code != "invalid_name_specials" {
		t.Errorf("a refusal: %v", err)
	}
}

// LHz7 hasMpdmWithDuplicateName: another named group DM with the name,
// trimmed and case-folded, under mpdm_naming only.
func TestHasMpdmWithDuplicateName(t *testing.T) {
	a, _ := testApp(t)
	named := json.RawMessage(`{"has_custom_mpdm_name":true}`)
	a.S.PutConv(slack.Conversation{ID: "G1", Name: "Design crew", IsMPIM: true, Properties: named})
	a.S.PutConv(slack.Conversation{ID: "G2", Name: "mpdm-me--alice-1", IsMPIM: true})
	a.SetExperimentGroup("mpdm_naming", "on")
	if !a.HasMpdmWithDuplicateName("  design CREW ", "G2") {
		t.Error("the duplicate isn't found")
	}
	if a.HasMpdmWithDuplicateName("Design crew", "G1") || a.HasMpdmWithDuplicateName("mpdm-me--alice-1", "G1") || a.HasMpdmWithDuplicateName(" ", "G2") {
		t.Error("the group DM itself, an unnamed one or a blank name counts")
	}
	a.SetExperimentGroup("mpdm_naming", "off")
	if a.HasMpdmWithDuplicateName("Design crew", "G2") {
		t.Error("duplicates without mpdm_naming")
	}
}

// enterprise.prefs.get fills getOrgPref / getLockedOrgPref, at the top
// level or under prefs.
func TestEnterprisePrefs(t *testing.T) {
	a, f := testApp(t)
	if a.EnterpriseOrgPrefTrue("mpdm_add_people_default_exclude_history") {
		t.Error("an org pref before enterprise.prefs.get")
	}
	f.reply["enterprise.prefs.get"] = `{"ok":true,"org_prefs":{"mpdm_add_people_default_exclude_history":true},"locked_prefs":{"content_review_enabled":true}}`
	if err := a.LoadEnterprisePrefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !a.EnterpriseOrgPrefTrue("mpdm_add_people_default_exclude_history") || string(a.EnterpriseLockedPref("content_review_enabled")) != "true" {
		t.Error("the org prefs aren't read")
	}
	f.reply["enterprise.prefs.get"] = `{"ok":true,"prefs":{"org_prefs":{"mpdm_add_people_default_exclude_history":false}}}`
	if err := a.LoadEnterprisePrefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a.EnterpriseOrgPrefTrue("mpdm_add_people_default_exclude_history") {
		t.Error("prefs nested under prefs aren't read")
	}
}

func TestExperiments(t *testing.T) {
	// bD9l canInviteAppToChannel over the viewer's conversations: public and
	// private channels they're in and can post in, by name; not archived,
	// read-only or thread-only ones, DMs or group DMs; a Slack Connect
	// channel only for a bot that's neither Agentforce nor Sidekick.
	t.Run("AppInvitableChannels", func(t *testing.T) {
		a := New(slack.New(slack.Creds{}), store.New(""))
		yes, no := true, false
		a.S.PutUsers([]slack.User{
			{ID: "UAPP", Name: "deploybot", IsBot: true},
			{ID: "UAF", Name: "agentforce", IsBot: true, IsAgentforceBot: true},
			{ID: "USK", Name: "sidekick", IsBot: true, IsSidekickBot: true},
		})
		for _, c := range []slack.Conversation{
			{ID: "C0ZED", Name: "zed", IsChannel: true, IsMember: true},
			{ID: "C0ALPHA", Name: "Alpha", IsChannel: true, IsMember: true},
			{ID: "G0PRIV", Name: "plans", IsGroup: true, IsPrivate: true, IsMember: true},
			{ID: "C0ARCH", Name: "old", IsChannel: true, IsMember: true, IsArchived: true},
			{ID: "C0RO", Name: "announce", IsChannel: true, IsMember: true, IsReadOnly: &yes, IsThreadOnly: &no},
			{ID: "C0TO", Name: "threads", IsChannel: true, IsMember: true, IsThreadOnly: &yes},
			{ID: "C0EXT", Name: "partners", IsChannel: true, IsMember: true, IsExtShared: true},
			{ID: "D0APP", IsIM: true, User: "UAPP"},
			{ID: "G0MPIM", Name: "mpdm-a--b-1", IsMPIM: true, IsMember: true},
		} {
			a.S.PutConv(c)
		}
		ids := func(cs []Conv) []string {
			var out []string
			for _, c := range cs {
				out = append(out, c.ID)
			}
			return out
		}
		if got, want := ids(a.AppInvitableChannels("UAPP")), []string{"C0ALPHA", "C0EXT", "G0PRIV", "C0ZED"}; !slices.Equal(got, want) {
			t.Errorf("app: %v, want %v", got, want)
		}
		for _, bot := range []string{"UAF", "USK"} {
			if got, want := ids(a.AppInvitableChannels(bot)), []string{"C0ALPHA", "G0PRIV", "C0ZED"}; !slices.Equal(got, want) {
				t.Errorf("%s: %v, want %v (no Slack Connect channel)", bot, got, want)
			}
		}
		if !a.HasAppInvitableChannel("UAPP") || !a.CanInviteAppTo("C0ZED", "UAPP") {
			t.Error("U3 / Vg false for a channel the app can join")
		}
		for _, ch := range []string{"C0ARCH", "C0RO", "C0TO", "D0APP", "G0MPIM", "C0NOWHERE"} {
			if a.CanInviteAppTo(ch, "UAPP") {
				t.Errorf("Vg true for %s", ch)
			}
		}
		b := New(slack.New(slack.Creds{}), store.New(""))
		b.S.PutConv(slack.Conversation{ID: "C0ARCH", Name: "old", IsChannel: true, IsMember: true, IsArchived: true})
		if b.HasAppInvitableChannel("UAPP") {
			t.Error("U3 true with only an archived channel")
		}
	})

	// AddAgentToChannelsModal's submit on the fake: one conversations.invite
	// per channel (users = the bot user), then aggregateInviteResults: added,
	// already a member (already_in_channel, cant_invite_self, read from
	// errors[0].error first), failures by gWR0 E's reasons and "other".
	t.Run("AddMemberToChannels", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		var mu sync.Mutex
		var invites []url.Values
		fail := map[string]string{
			"C0ALREADY": "already_in_channel",
			"C0SELF":    "cant_invite_self",
			"C0NOTWS":   "org_user_not_in_team",
			"C0APP":     "cant_invite_app_user",
			"C0MANAGED": "cant_invite_to_managed_channel",
			"C0WEIRD":   "channel_not_found",
		}
		fs.SetHook(func(method string, f url.Values) (any, bool) {
			if method != "conversations.invite" {
				return nil, false
			}
			mu.Lock()
			invites = append(invites, f)
			mu.Unlock()
			ch := f.Get("channel")
			if code, ok := fail[ch]; ok {
				if ch == "C0APP" { // the per-user error wins over the top-level one
					return map[string]any{"ok": false, "error": "cant_invite", "errors": []map[string]any{{"user": f.Get("users"), "ok": false, "error": code}}}, true
				}
				return map[string]any{"ok": false, "error": code}, true
			}
			return map[string]any{"ok": true, "channel": map[string]any{"id": ch}}, true
		})
		a := New(slack.New(fs.Creds()), store.New(""))
		chans := []string{"C0NEW1", "C0ALREADY", "C0NOTWS", "C0SELF", "C0APP", "C0NEW2", "C0MANAGED", "C0WEIRD"}
		r := a.AddMemberToChannels(context.Background(), fakeslack.AppUserID, chans)
		if !slices.Equal(r.NewlyAdded, []string{"C0NEW1", "C0NEW2"}) {
			t.Errorf("newly added %v", r.NewlyAdded)
		}
		if !slices.Equal(r.AlreadyMember, []string{"C0ALREADY", "C0SELF"}) {
			t.Errorf("already %v", r.AlreadyMember)
		}
		want := []AddToChannelFailure{
			{"C0NOTWS", AddToChannelNotInWorkspace}, {"C0APP", AddToChannelNotAllowed},
			{"C0MANAGED", AddToChannelNoPermission}, {"C0WEIRD", AddToChannelOther},
		}
		if !slices.Equal(r.Failed, want) {
			t.Errorf("failed %v, want %v", r.Failed, want)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(invites) != len(chans) {
			t.Fatalf("%d invites for %d channels", len(invites), len(chans))
		}
		for _, f := range invites {
			if f.Get("users") != fakeslack.AppUserID {
				t.Errorf("invite users %q", f.Get("users"))
			}
		}
	})

	// The roster's canRemoveMember (+VDd tu) under agent_channel_header:
	// on, an app or bot is canUserRemoveAppFromChannel (QvQO I: the viewer
	// can post there, then canUserKickFromChannel); off (and for people in
	// both groups) canUserKickMemberFromChannel (8ZZ9 R6). Both need the
	// REMOVE_FROM_CHANNEL grant (REMOVE_FROM_PRIVATE_CHANNEL in a private
	// channel), never take Slackbot, and the kick check never takes the
	// viewer.
	t.Run("CanRemoveMemberFromChannel", func(t *testing.T) {
		a, f := testApp(t)
		ro := true
		a.S.PutConv(slack.Conversation{ID: "C2", Name: "lab", IsChannel: true, IsMember: true})
		a.S.PutConv(slack.Conversation{ID: "C3", Name: "secret", IsChannel: true, IsPrivate: true, IsMember: true})
		a.S.PutConv(slack.Conversation{ID: "C4", Name: "announce", IsChannel: true, IsMember: true, IsReadOnly: &ro})
		a.S.PutConv(slack.Conversation{ID: "C5", Name: "old", IsChannel: true, IsMember: true, IsArchived: true})
		a.S.PutConv(slack.Conversation{ID: "C6", Name: "general", IsChannel: true, IsMember: true, IsGeneral: true})
		a.S.PutUsers([]slack.User{{ID: SlackbotUserID, Name: "slackbot", IsBot: true}})
		f.reply["info"] = `{"ok":true,"allowed":[]}`
		for _, ch := range []string{"C2", "C3", "C4", "C5", "C6"} {
			waitGrants(t, a, ch)
		}

		for _, g := range []string{"on", "off", ""} {
			a.setExperiments(map[string]string{ExpAgentChannelHeader: g})
			if a.CanRemoveMemberFromChannel("C2", "UB") || a.CanRemoveMemberFromChannel("C2", "U1") {
				t.Errorf("%q: removable without REMOVE_FROM_CHANNEL", g)
			}
		}

		forgetGrants(a)
		f.reply["info"] = `{"ok":true,"allowed":["REMOVE_FROM_CHANNEL"]}`
		for _, ch := range []string{"C2", "C3", "C4", "C5", "C6"} {
			waitGrants(t, a, ch)
		}
		for _, tc := range []struct {
			group, ch, member string
			want              bool
		}{
			{"on", "C2", "UB", true},
			{"on", "C2", "U1", true},             // a person: the kick check
			{"on", "C2", "USELF", false},         // never the viewer
			{"on", "C2", SlackbotUserID, false},  // never Slackbot
			{"on", "C4", "UB", false},            // canUserRemoveAppFromChannel: the viewer can't post
			{"on", "C4", "U1", true},             // a person in a read-only channel: the kick check
			{"on", "C3", "UB", false},            // private: REMOVE_FROM_PRIVATE_CHANNEL
			{"on", "C5", "UB", false},            // archived
			{"on", "C6", "UB", false},            // #general (isChannelKickable)
			{"off", "C2", "UB", true},            // off: the kick check for the bot too
			{"off", "C4", "UB", true},            // which doesn't ask whether the viewer can post
			{"off", "C2", SlackbotUserID, false}, // Slackbot in both
			{"", "C4", "UB", true},               // unassigned is off
		} {
			a.setExperiments(map[string]string{ExpAgentChannelHeader: tc.group})
			if got := a.CanRemoveMemberFromChannel(tc.ch, tc.member); got != tc.want {
				t.Errorf("%q %s %s: removable %v, want %v", tc.group, tc.ch, tc.member, got, tc.want)
			}
		}

		forgetGrants(a)
		f.reply["info"] = `{"ok":true,"allowed":["REMOVE_FROM_PRIVATE_CHANNEL"]}`
		waitGrants(t, a, "C3")
		a.setExperiments(map[string]string{ExpAgentChannelHeader: "on"})
		if !a.CanRemoveMemberFromChannel("C3", "UB") {
			t.Error("REMOVE_FROM_PRIVATE_CHANNEL doesn't remove from a private channel")
		}

		// a guest removes no one
		u := *mustUser(a.S, "USELF")
		u.IsRestricted = true
		a.S.PutUsers([]slack.User{u})
		if a.CanRemoveMemberFromChannel("C3", "UB") || a.CanRemoveMemberFromChannel("C3", "U1") {
			t.Error("a guest may remove members")
		}
	})

	// Enterprise Grid: the org's MANAGE_PUBLIC_CHANNELS grant (getCanManage,
	// 9WQJ LI) removes from a public channel without the channel's grant.
	t.Run("CanRemoveMemberGridManager", func(t *testing.T) {
		a, f := testApp(t)
		a.setTeamPlan("enterprise", "E1")
		a.S.PutConv(slack.Conversation{ID: "C2", Name: "lab", IsChannel: true, IsMember: true})
		f.reply["info"] = `{"ok":true,"allowed":["MANAGE_PUBLIC_CHANNELS"]}`
		dl := time.Now().Add(5 * time.Second)
		for !a.TeamGrant(PermManagePublicChannels) { // the team's grants (permissions/info without a channel)
			if time.Now().After(dl) {
				t.Fatal("no team permissions/info answer")
			}
			time.Sleep(5 * time.Millisecond)
		}
		waitGrants(t, a, "C2")
		a.setExperiments(map[string]string{ExpAgentChannelHeader: "on"})
		if !a.CanRemoveMemberFromChannel("C2", "UB") {
			t.Error("MANAGE_PUBLIC_CHANNELS doesn't remove from a public channel")
		}
	})

	// RemoveMemberDialog's facts: the channel's privacy and record channel,
	// the member's externality and the two experiments.
	t.Run("RemoveMemberFacts", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.PutConv(slack.Conversation{ID: "C3", Name: "secret", IsChannel: true, IsPrivate: true, IsMember: true})
		a.setExperiments(map[string]string{ExpAgentChannelHeader: "on", "sc_remove_full_access_user": "on"})
		f := a.RemoveMemberFacts("C3", "UB")
		if !f.Private || f.SfChannel || f.External || !f.AgentHeader || !f.ScRemoveFull {
			t.Errorf("private channel facts %+v", f)
		}
		a.setExperiments(map[string]string{})
		if f := a.RemoveMemberFacts("C1", "UB"); f.Private || f.AgentHeader || f.ScRemoveFull {
			t.Errorf("public channel, experiments unassigned: %+v", f)
		}
	})
}

// agentConfigLocked is kzB8 r: a channel whose agent only its managers may
// manage locks Agentforce's removal for everyone else, under
// enable_native_channel_expert. Slack renamed the gate from
// ncea_allow_channel_managers_to_lock_configuration (build 8f19be21ed7e,
// the 2026-11-21 drift), so the old name turns nothing on.
func TestAgentConfigLockedFollowsNativeChannelExpert(t *testing.T) {
	a, _ := testApp(t)
	c := &slack.Conversation{ID: "C7", Name: "agents", IsChannel: true, IsMember: true,
		Properties: []byte(`{"who_can_manage_channel_agent":"channel_managers"}`)}
	a.SetExperimentGroup("ncea_allow_channel_managers_to_lock_configuration", "on")
	if a.agentConfigLocked(c) {
		t.Error("the old gate name locks the configuration")
	}
	a.SetExperimentGroup(ExpNativeChannelExpert, "on")
	if !a.agentConfigLocked(c) {
		t.Error("enable_native_channel_expert on: not locked for a viewer who isn't a manager")
	}
	everyone := &slack.Conversation{ID: "C8", Name: "open", IsChannel: true, IsMember: true,
		Properties: []byte(`{"who_can_manage_channel_agent":"everyone"}`)}
	if a.agentConfigLocked(everyone) {
		t.Error("a channel anyone may configure is locked")
	}
	a.SetExperimentGroup(ExpNativeChannelExpert, "")
	if a.agentConfigLocked(c) {
		t.Error("unassigned (Slack's null): locked")
	}
}
