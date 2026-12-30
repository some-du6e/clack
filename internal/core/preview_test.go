package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/slack"
)

// previewApp has C1 (member) plus C9, a channel the viewer isn't in, known
// from ResolveConv, and C8, an archived non-member channel.
func previewApp(t *testing.T) (*App, *fakeSlack) {
	a, f := testApp(t)
	a.S.PutExtConv(slack.Conversation{ID: "C9", Name: "lounge", IsChannel: true, NumMembers: 40,
		Purpose: &slack.Purpose{Value: "hang out"}})
	a.S.PutExtConv(slack.Conversation{ID: "C8", Name: "old", IsChannel: true, IsArchived: true})
	close(a.ready)
	return a, f
}

func TestJoinForSendsExpirationAndFilesTemporary(t *testing.T) {
	a, f := previewApp(t)
	a.S.Sections = []slack.Section{{ID: "LCH", Type: "channels"}, {ID: "LTMP", Type: "temporary_channels"}}
	f.reply["conversations.join"] = `{"ok":true,"channel":{"id":"C9","name":"lounge","is_channel":true,"is_member":true}}`
	f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"C9","name":"lounge","is_channel":true,"is_member":true}}`
	before := time.Now()
	if _, err := a.JoinFor(context.Background(), "C9", TempTwoDays); err != nil {
		t.Fatal(err)
	}
	form := f.last("conversations.join")
	if form.Get("channel") != "C9" || form.Get("expiration_ts") == "" {
		t.Fatalf("join form %v", form)
	}
	if exp := a.TempExpiry("C9"); exp < before.Add(47*time.Hour).Unix() || exp > time.Now().Add(49*time.Hour).Unix() {
		t.Errorf("expiry %d not ~48h out", exp)
	}
	got := sectionsByType(a)
	if !strings.Contains(got["temporary_channels"], "C9") || strings.Contains(got["channels"], "C9") {
		t.Errorf("temporary join not in Temporary channels: %v", got)
	}
	if c, _ := a.Conv("C9"); c.Preview || c.TempUntil == 0 {
		t.Errorf("after join: %+v", c)
	}
	// a plain Join carries no expiration_ts and is permanent
	if _, err := a.Join(context.Background(), "C9"); err != nil {
		t.Fatal(err)
	}
	if f.last("conversations.join").Has("expiration_ts") {
		t.Error("plain join sent expiration_ts")
	}
	if a.TempExpiry("C9") != 0 || strings.Contains(sectionsByType(a)["temporary_channels"], "C9") {
		t.Error("plain join kept the temporary membership")
	}
}

func TestTempSectionHiddenWithoutTempChannels(t *testing.T) {
	a, _ := previewApp(t)
	a.S.Sections = []slack.Section{{ID: "LCH", Type: "channels"}, {ID: "LTMP", Type: "temporary_channels"}}
	if _, ok := sectionsByType(a)["temporary_channels"]; ok {
		t.Error("empty Temporary channels section shown")
	}
	// temp_join_channel is gone from Slack's client (build 274f7c7f1b69):
	// forcing it off no longer turns a temporary membership into an
	// ordinary channel
	a.SetExperimentGroup("temp_join_channel", "control")
	a.setTemp("C1", time.Now().Add(time.Hour).Unix())
	if got := sectionsByType(a); !strings.Contains(got["temporary_channels"], "C1") || strings.Contains(got["channels"], "C1") {
		t.Errorf("temporary membership with temp_join_channel forced off: %v", got)
	}
}

// CanTempJoin is OtvL Y: public channels only, never shared, archived or
// #general.
func TestCanTempJoin(t *testing.T) {
	a, _ := previewApp(t)
	cases := []struct {
		c    slack.Conversation
		want bool
	}{
		{slack.Conversation{ID: "CPUB", Name: "pub", IsChannel: true}, true},
		{slack.Conversation{ID: "CPRV", Name: "prv", IsChannel: true, IsPrivate: true}, false},
		{slack.Conversation{ID: "CEXT", Name: "ext", IsChannel: true, IsExtShared: true}, false},
		{slack.Conversation{ID: "CARC", Name: "arc", IsChannel: true, IsArchived: true}, false},
		{slack.Conversation{ID: "CGEN", Name: "gen", IsChannel: true, IsGeneral: true}, false},
	}
	for _, tc := range cases {
		a.S.PutConv(tc.c)
		if got := a.CanTempJoin(tc.c.ID); got != tc.want {
			t.Errorf("%s: CanTempJoin %v, want %v", tc.c.Name, got, tc.want)
		}
	}
}

// ---- posting permissions (core/posting.go) ----

func postingConv(props string) *slack.Conversation {
	return &slack.Conversation{ID: "CANN", Name: "ann", IsChannel: true, Properties: json.RawMessage(props)}
}

// MembersSeenActive is +z2S getMembersSeenActiveInChannel: authors,
// thread repliers and mentions in the last 28 messages, newest first;
// automated subtypes and ephemeral messages don't count, and without
// history it says so.
func TestMembersSeenActive(t *testing.T) {
	a, _ := previewApp(t)
	ids := []string{"UAGENT", "UAPP", "UOLD", "UMENT", "UJOIN"}
	if got, loaded := a.MembersSeenActive("C9", ids); loaded || got != nil {
		t.Errorf("no history: %v %v", got, loaded)
	}
	var msgs []slack.Message
	for i := 0; i < 40; i++ { // oldest first
		m := slack.Message{TS: fmt.Sprintf("17000000%02d.000000", i), User: "UPERSON", Text: "hi"}
		switch i {
		case 5:
			m.User = "UOLD" // outside the last 28
		case 30:
			m.Text = "ping <@UMENT>"
		case 34:
			m.User, m.Subtype = "UJOIN", "channel_join"
		case 36:
			m.ReplyUsers = []string{"UAPP"}
		case 38:
			m.User = "UAGENT"
		case 39:
			m.User, m.IsEphemeral = "UAPP", true
		}
		msgs = append(msgs, m)
	}
	a.S.SetLatest("C9", msgs, false)
	got, loaded := a.MembersSeenActive("C9", ids)
	if want := []string{"UAGENT", "UAPP", "UMENT"}; !loaded || !slices.Equal(got, want) {
		t.Errorf("seen active %v (loaded %v), want %v", got, loaded, want)
	}
}

// infoCalls counts the conversations.info calls f has seen.
func (f *fakeSlack) infoCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, m := range f.calls {
		if m == "conversations.info" {
			n++
		}
	}
	return n
}

func TestPreview(t *testing.T) {
	t.Run("IsSlacksIsPreview", func(t *testing.T) {
		a, _ := previewApp(t)
		for id, want := range map[string]bool{"C1": false, "C9": true, "C8": false, "D1": false} {
			c, ok := a.Conv(id)
			if !ok {
				t.Fatalf("%s unknown", id)
			}
			if c.Preview != want {
				t.Errorf("%s Preview = %v, want %v", id, c.Preview, want)
			}
		}
		// conversations.info saying is_member (e.g. just joined elsewhere) wins
		a.S.PutExtConv(slack.Conversation{ID: "C7", Name: "joined", IsChannel: true, IsMember: true})
		if c, _ := a.Conv("C7"); c.Preview {
			t.Error("is_member channel shown as a preview")
		}
	})

	t.Run("SelectedPreviewGetsASidebarRow", func(t *testing.T) {
		a, _ := previewApp(t)
		evs, stop := a.Subscribe()
		defer stop()
		if strings.Contains(sectionsByType(a)["channels"], "C9") {
			t.Fatal("unselected preview in the sidebar")
		}
		a.SetSelected("C9")
		next(t, evs, "sidebar_changed")
		if got := sectionsByType(a)["channels"]; !strings.Contains(got, "C9") || !strings.Contains(got, "C1") {
			t.Errorf("selected preview missing from Channels: %q", got)
		}
		var found bool
		for _, c := range a.Snapshot().Convs {
			if c.ID == "C9" {
				found = c.Preview
			}
		}
		if !found {
			t.Error("snapshot lacks the previewed conv (or it isn't marked Preview)")
		}
		a.SetSelected("C1")
		next(t, evs, "sidebar_changed")
		if strings.Contains(sectionsByType(a)["channels"], "C9") {
			t.Error("preview row stayed after leaving it")
		}
	})

	t.Run("SelectedRowSurvivesHideRead", func(t *testing.T) {
		a, _ := previewApp(t)
		p := a.S.Prefs
		p.SidebarBehavior = "hide_read_channels"
		a.S.SetPrefs(p, nil)
		a.S.PutConv(slack.Conversation{ID: "C2", Name: "quiet", IsChannel: true})
		if strings.Contains(sectionsByType(a)["channels"], "C2") {
			t.Skip("hide_read did not hide a read row in this fixture")
		}
		a.SetSelected("C2")
		if !strings.Contains(sectionsByType(a)["channels"], "C2") {
			t.Error("the open conversation's row was filtered out (lJBI keeps it)")
		}
	})

	t.Run("ChannelJoinedTempExpiry", func(t *testing.T) {
		a, f := previewApp(t)
		f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"C9","name":"lounge","is_channel":true,"is_member":true}}`
		exp := time.Now().Add(24 * time.Hour).Unix()
		a.handleNow(t, rtm("channel_joined", map[string]any{"channel": map[string]any{"id": "C9", "name": "lounge"}, "temp_membership_expiration_ts": exp}))
		if a.TempExpiry("C9") != exp {
			t.Errorf("temp expiry %d, want %d", a.TempExpiry("C9"), exp)
		}
		a.handleNow(t, rtm("channel_joined", map[string]any{"channel": map[string]any{"id": "C9"}, "temp_membership_expiration_ts": 0}))
		if a.TempExpiry("C9") != 0 {
			t.Error("expiration 0 kept the temporary membership")
		}
	})

	t.Run("LeaveTurnsTheOpenChannelIntoAPreview", func(t *testing.T) {
		a, f := previewApp(t)
		f.reply["conversations.leave"] = `{"ok":true}`
		a.SetSelected("C1")
		if err := a.Leave(context.Background(), "C1"); err != nil {
			t.Fatal(err)
		}
		c, ok := a.Conv("C1")
		if !ok || !c.Preview {
			t.Fatalf("left channel: ok=%v %+v", ok, c)
		}
		if !strings.Contains(sectionsByType(a)["channels"], "C1") {
			t.Error("the open, just-left channel lost its row")
		}
	})

	t.Run("TempJoinExpiry", func(t *testing.T) {
		loc := time.FixedZone("x", -5*3600)
		now := time.Date(2026, 11, 8, 10, 30, 0, 0, loc)
		if got := TempJoinExpiry(TempToday, now); got != time.Date(2026, 11, 8, 23, 59, 59, 0, loc).Unix() {
			t.Errorf("today = %d", got)
		}
		if got := TempJoinExpiry(TempTwoDays, now); got != now.Add(48*time.Hour).Unix() {
			t.Errorf("two_days = %d", got)
		}
		if got := TempJoinExpiry(TempWeek, now); got != now.AddDate(0, 0, 7).Unix() {
			t.Errorf("one_week = %d", got)
		}
		if TempJoinExpiry("", now) != 0 {
			t.Error("no duration should be permanent")
		}
	})

	// A channel someone else made or renamed reaches every member of the
	// team (channel_created, channel_rename), and refreshConv looks it up.
	// conversations.info's is_member:false keeps it out of the member set:
	// a preview (Opi6 isPreview), no sidebar row, not a channel the composer
	// posts in (Karim, α.90: #僕のゴミ showed the composer and no Join).
	t.Run("RefreshedNonMemberChannelStaysAPreview", func(t *testing.T) {
		a, f := previewApp(t)
		f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"C5","name":"僕のゴミ","is_channel":true,"is_member":false,"creator":"U2"}}`
		a.handleNow(t, rtm("channel_created", map[string]any{"channel": map[string]any{"id": "C5", "name": "僕のゴミ", "creator": "U2"}}))
		if _, member := a.S.Conv("C5"); member {
			t.Fatal("channel_created by someone else put the channel in the member set")
		}
		c, ok := a.Conv("C5")
		if !ok || !c.Preview || c.Member || c.Name != "僕のゴミ" {
			t.Fatalf("created channel: ok=%v %+v", ok, c)
		}
		if strings.Contains(sectionsByType(a)["channels"], "C5") {
			t.Error("a channel the viewer isn't in got a sidebar row")
		}
		a.handleNow(t, rtm("channel_rename", map[string]any{"channel": map[string]any{"id": "C5", "name": "gomi"}}))
		if _, member := a.S.Conv("C5"); member {
			t.Fatal("channel_rename put the channel in the member set")
		}
		if c, _ := a.Conv("C5"); !c.Preview {
			t.Errorf("renamed channel not a preview: %+v", c)
		}

		// its messages (a previewed channel's) don't look it up again each
		n := f.infoCalls()
		a.handleNow(t, rtm("message", map[string]any{"channel": "C5", "ts": "1762516900.000100", "user": "U2", "text": "hi"}))
		a.handleNow(t, rtm("message", map[string]any{"channel": "C5", "ts": "1762516901.000100", "user": "U2", "text": "again"}))
		if got := f.infoCalls(); got != n {
			t.Errorf("messages in a known non-member channel made %d conversations.info calls", got-n)
		}
		if _, member := a.S.Conv("C5"); member {
			t.Fatal("a message put the channel in the member set")
		}

		// joining (from any client) makes it a member's
		f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"C5","name":"gomi","is_channel":true,"is_member":true}}`
		a.handleNow(t, rtm("channel_joined", map[string]any{"channel": map[string]any{"id": "C5", "name": "gomi"}}))
		if _, member := a.S.Conv("C5"); !member {
			t.Fatal("channel_joined didn't make the channel a member's")
		}
		if c, _ := a.Conv("C5"); c.Preview {
			t.Errorf("joined channel still a preview: %+v", c)
		}
	})

	// A message in a channel outside the member set that conversations.info
	// says the viewer is in (joined elsewhere, before channel_joined) is a
	// member's; one it says they aren't in stays a preview.
	t.Run("MessageInUnknownChannelUsesIsMember", func(t *testing.T) {
		a, f := previewApp(t)
		f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"C6","name":"elsewhere","is_channel":true,"is_member":true}}`
		a.handleNow(t, rtm("message", map[string]any{"channel": "C6", "ts": "1762516900.000100", "user": "U2", "text": "hi"}))
		if _, member := a.S.Conv("C6"); !member {
			t.Error("is_member:true channel left out of the member set")
		}
		f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"C4","name":"public","is_channel":true,"is_member":false}}`
		a.handleNow(t, rtm("message", map[string]any{"channel": "C4", "ts": "1762516900.000200", "user": "U2", "text": "hi"}))
		if _, member := a.S.Conv("C4"); member {
			t.Error("is_member:false channel put in the member set")
		}
		if c, ok := a.Conv("C4"); !ok || !c.Preview {
			t.Errorf("C4: ok=%v %+v", ok, c)
		}
		// a member channel's own refresh (a payload without is_member) keeps it
		f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"C1","name":"general","is_channel":true}}`
		a.handleNow(t, rtm("channel_unarchive", map[string]any{"channel": "C1"}))
		if _, member := a.S.Conv("C1"); !member {
			t.Error("a member channel's refresh dropped it from the member set")
		}
	})

	// canUserUnarchiveChannel: an archived channel with UNARCHIVE_CHANNEL
	// (permissions/info, loaded in the background); never a DM or a channel
	// that isn't archived.
	t.Run("CanUnarchive", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["info"] = `{"ok":true,"allowed":["UNARCHIVE_CHANNEL"]}` // the edge path permissions/info
		a.S.PutConv(slack.Conversation{ID: "C9", Name: "old", IsChannel: true, IsArchived: true})
		if a.CanUnarchive("C9") {
			t.Fatal("true before the permission loaded")
		}
		deadline := time.Now().Add(5 * time.Second)
		for !a.CanUnarchive("C9") {
			if time.Now().After(deadline) {
				t.Fatal("the permission never loaded")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if a.CanUnarchive("C1") || a.CanUnarchive("D1") {
			t.Error("an unarchived channel or a DM can be unarchived")
		}
		// an archived channel the viewer isn't in (the store's ext list)
		a.S.PutExtConv(slack.Conversation{ID: "C8", Name: "older", IsChannel: true, IsArchived: true})
		deadline = time.Now().Add(5 * time.Second)
		for !a.CanUnarchive("C8") {
			if time.Now().After(deadline) {
				t.Fatal("an ext archived channel never became unarchivable")
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
}

func TestPostingFollowsComputeChannelPostingPermissions(t *testing.T) {
	bt := func(b bool) *bool { return &b }
	cases := []struct {
		name string
		self slack.User
		conv *slack.Conversation
		want Posting
	}{
		{"no prefs", slack.User{}, postingConv(``), Posting{}},
		{"admin-only posting, member", slack.User{}, postingConv(`{"posting_restricted_to":{"type":["admin"]}}`), Posting{ThreadOnly: true}},
		{"admin-only posting, admin", slack.User{IsAdmin: true}, postingConv(`{"posting_restricted_to":{"type":["admin"]}}`), Posting{}},
		{"org admin counts as admin", slack.User{EnterpriseUser: &slack.EnterpriseUser{IsAdmin: true}}, postingConv(`{"posting_restricted_to":{"type":["admin"]}}`), Posting{}},
		{"admin posts and replies: read-only", slack.User{}, postingConv(`{"posting_restricted_to":{"type":["admin"]},"threads_restricted_to":{"type":["admin"]}}`), Posting{ReadOnly: true}},
		{"admin posts, everyone replies", slack.User{}, postingConv(`{"posting_restricted_to":{"type":["admin"]},"threads_restricted_to":{"type":["ra"]}}`), Posting{ThreadOnly: true}},
		{"listed user may post", slack.User{}, postingConv(`{"posting_restricted_to":{"type":["admin"],"user":["USELF"]}}`), Posting{}},
		{"regular: members yes", slack.User{}, postingConv(`{"posting_restricted_to":{"type":["regular"]}}`), Posting{}},
		{"regular: guests no", slack.User{IsRestricted: true}, postingConv(`{"posting_restricted_to":{"type":["regular"]}}`), Posting{ThreadOnly: true}},
		{"org_admin: workspace admin no", slack.User{IsAdmin: true}, postingConv(`{"posting_restricted_to":{"type":["org_admin"]}}`), Posting{ThreadOnly: true}},
		{"empty pref blocks (isEmpty)", slack.User{}, postingConv(`{"posting_restricted_to":{}}`), Posting{ThreadOnly: true}},
		{"type list without a type: everyone", slack.User{}, postingConv(`{"posting_restricted_to":{"type":[],"user":[]}}`), Posting{}},
		{"role wins over type", slack.User{}, postingConv(`{"posting_restricted_to":{"role":"ra","type":["admin"]}}`), Posting{}},
		{"server flag wins", slack.User{}, &slack.Conversation{ID: "CANN", IsChannel: true, IsThreadOnly: bt(true),
			Properties: json.RawMessage(`{"posting_restricted_to":{"type":["admin"]}}`)}, Posting{ThreadOnly: true}},
		{"non-threadable", slack.User{}, &slack.Conversation{ID: "CANN", IsChannel: true, IsNonThreadable: true}, Posting{NoThreads: true}},
		{"shared channel hosted elsewhere: admin no", slack.User{IsAdmin: true}, &slack.Conversation{ID: "CANN", IsChannel: true,
			IsExtShared: true, ConversationHostID: "TOTHER", Properties: json.RawMessage(`{"posting_restricted_to":{"type":["admin"]}}`)}, Posting{ThreadOnly: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := testApp(t)
			u := tc.self
			u.ID, u.Name = "USELF", "me"
			a.S.PutUsers([]slack.User{u})
			if got := a.PostingFor(tc.conv); got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
	if (Posting{ThreadOnly: true}).CanPost() || !(Posting{ThreadOnly: true}).CanReply() || (Posting{ReadOnly: true}).CanReply() {
		t.Error("CanPost/CanReply")
	}
}
