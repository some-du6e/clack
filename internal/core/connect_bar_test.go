package core

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// connectFixture is a workspace (T1) with two partners' people, and shared
// and unshared conversations. Everything is synthetic.
func connectFixture(t *testing.T) *App {
	t.Helper()
	a, f := testApp(t)
	f.reply["conversations.listPrefs"] = `{"ok":true,"prefs":{}}`
	a.S.PutUsers([]slack.User{
		{ID: "USELF", TeamID: "T1", Name: "me"},
		{ID: "U1", TeamID: "T1", Name: "alice", Profile: slack.Profile{DisplayName: "Alice"}},
		{ID: "U0EXT1", TeamID: "T0PARTNER1", Name: "sam", RealName: "Sam Partner", Profile: slack.Profile{DisplayName: "sam"}},
		{ID: "U0EXT2", TeamID: "T0PARTNER2", Name: "kit", Profile: slack.Profile{DisplayName: "kit"}},
	})
	shared := []string{"T1", "T0PARTNER1"}
	for _, c := range []slack.Conversation{
		{ID: "C0SHARED1", Name: "partners", IsChannel: true, IsMember: true, IsExtShared: true, ConnectedTeamIDs: shared},
		{ID: "C0PLAIN01", Name: "plain", IsChannel: true, IsMember: true},
		{ID: "C0ARCHIV1", Name: "old", IsChannel: true, IsMember: true, IsExtShared: true, IsArchived: true, ConnectedTeamIDs: shared},
		{ID: "C0NOTEAM1", Name: "pending", IsChannel: true, IsMember: true, IsExtShared: true, ConnectedTeamIDs: []string{"T1"}},
		{ID: "D0EXTDM01", IsIM: true, User: "U0EXT1", IsExtShared: true},
		{ID: "D0PLAIN01", IsIM: true, User: "U1"},
		{ID: "G0EXTGRP1", IsMPIM: true, IsExtShared: true, Members: []string{"USELF", "U1", "U0EXT1", "U0EXT2"}},
	} {
		a.S.PutConv(c)
	}
	return a
}

func setCounts(a *App, ch string, byTeam map[string]int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.memberMC == nil {
		a.memberMC = map[string]MemberCounts{}
	}
	a.memberN[ch] = 1
	a.memberMC[ch] = MemberCounts{People: 1, ByTeam: byTeam}
}

// Where Slack has the Slack Connect bar and what it reads there.
func TestConnectBar(t *testing.T) {
	a := connectFixture(t)
	for _, ch := range []string{"C0SHARED1", "G0EXTGRP1"} {
		setCounts(a, ch, map[string]int{"T1": 4, "T0PARTNER1": 2, "T0PARTNER2": 1})
	}
	for _, c := range []struct {
		ch, kind string
		teams    []string
		external int
	}{
		{"C0SHARED1", "channel", []string{"T0PARTNER1"}, 3},
		{"G0EXTGRP1", "mpim", []string{"T0PARTNER1", "T0PARTNER2"}, 3},
		{"D0EXTDM01", "im", []string{"T0PARTNER1"}, 0},
	} {
		b, ok := a.ConnectBar(c.ch)
		if !ok || b.Kind != c.kind || !slices.Equal(b.Teams, c.teams) || b.External != c.external {
			t.Errorf("%s: %+v %v, want %s of %v with %d external", c.ch, b, ok, c.kind, c.teams, c.external)
		}
	}
	for _, ch := range []string{"C0PLAIN01", "D0PLAIN01", "C0ARCHIV1", "C0NOTEAM1", "C0UNKNOWN"} {
		if b, ok := a.ConnectBar(ch); ok {
			t.Errorf("%s has a Slack Connect bar: %+v", ch, b)
		}
	}
	// a shared channel the viewer only previews is resolved apart
	a.S.PutExtConv(slack.Conversation{ID: "C0PREVIEW", Name: "preview", IsChannel: true, IsExtShared: true, ConnectedTeamIDs: []string{"T1", "T0PARTNER1"}})
	if _, ok := a.ConnectBar("C0PREVIEW"); ok {
		t.Error("a previewed channel has a Slack Connect bar")
	}
}

// The people are unknown until users/counts answers, and by_team's viewer
// team doesn't count.
func TestConnectBarCounts(t *testing.T) {
	a := connectFixture(t)
	if b, ok := a.ConnectBar("C0SHARED1"); !ok || b.Counted {
		t.Errorf("before users/counts: %+v %v, want a bar that is still counting", b, ok)
	}
	setCounts(a, "C0SHARED1", map[string]int{"T1": 9})
	if b, _ := a.ConnectBar("C0SHARED1"); !b.Counted || b.External != 0 {
		t.Errorf("only the viewer's people: %+v, want 0 counted", b)
	}
}

// external_awareness_context_bar HIGH is the stronger colour.
func TestConnectBarHighViz(t *testing.T) {
	a := connectFixture(t)
	st := a.listPrefs()
	st.mu.Lock()
	st.slow = 1
	st.fresh["C0SHARED1"] = true
	st.prefs["C0SHARED1"] = map[string]json.RawMessage{"external_awareness_context_bar": json.RawMessage(`"HIGH"`)}
	st.mu.Unlock()
	if b, ok := a.ConnectBar("C0SHARED1"); !ok || !b.HighViz {
		t.Errorf("HIGH: %+v %v", b, ok)
	}
}

// The organization on a sender's avatar: an external member's, an external
// bot's (its org once known), nobody else's.
func TestSenderTeam(t *testing.T) {
	a := connectFixture(t)
	a.S.PutBot("B0OWN0001", store.BotInfo{Name: "Own Bot", TeamID: "T1"})
	a.S.PutBot("B0EXT0001", store.BotInfo{Name: "Partner Bot", TeamID: "T0PARTNER1"})
	a.S.PutBot("B0EXTORG1", store.BotInfo{Name: "Org Bot", TeamID: "T0PARTNER2"})
	a.setTeamRecord("T0PARTNER1", teamRecord{})
	a.setTeamRecord("T0PARTNER2", teamRecord{enterpriseID: "E0PARTNER2"})
	for _, c := range []struct{ user, bot, want string }{
		{"U0EXT1", "", "T0PARTNER1"},
		{"U1", "", ""},
		{"USELF", "", ""},
		{"U0NOBODY1", "", ""},
		{"", "B0OWN0001", ""},
		{"", "B0EXT0001", "T0PARTNER1"},
		{"", "B0EXTORG1", "E0PARTNER2"},
		{"", "", ""},
	} {
		if got := a.SenderTeam(c.user, c.bot, nil); got != c.want {
			t.Errorf("SenderTeam(%q, %q) = %q, want %q", c.user, c.bot, got, c.want)
		}
	}
	if got := a.SenderTeam("", "B0UNREAD1", &BotProfile{TeamID: "T0PARTNER1"}); got != "T0PARTNER1" {
		t.Errorf("a bot known by its bot_profile: %q", got)
	}
}
