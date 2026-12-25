package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// Broadcast keyword rules (broadcast.go), against Slack's selectors.
// Fixtures are the permissions/info answers a real account gets: a
// regular Hack Club member has neither CAN_AT_CHANNEL nor
// CAN_AT_EVERYONE anywhere (2026-11-08); a channel manager has the first.

var (
	cvPublic  = Conv{ID: "C1", Kind: "channel", NumMembers: 40}
	cvPrivate = Conv{ID: "G1", Kind: "private", NumMembers: 8}
	cvGeneral = Conv{ID: "C0", Kind: "channel", IsGeneral: true, NumMembers: 100000}
	cvMPIM    = Conv{ID: "G2", Kind: "mpim"}
	cvIM      = Conv{ID: "D1", Kind: "im"}

	permNone    = BroadcastPerms{Known: true}
	permChannel = BroadcastPerms{Known: true, AtChannel: true}
	permAll     = BroadcastPerms{Known: true, AtChannel: true, AtEveryone: true}
)

func TestProhibitedBroadcast(t *testing.T) {
	for _, tc := range []struct {
		name string
		s    BroadcastSend
		want string // "" = allowed
	}{
		{"no keyword", BroadcastSend{Conv: cvPublic, Perms: permNone}, ""},
		{"allowed @channel", BroadcastSend{Conv: cvPublic, Perms: permChannel, Used: []string{"channel"}}, ""},
		{"owner restricted @channel", BroadcastSend{Conv: cvPublic, Perms: permNone, Used: []string{"channel"}},
			"A Workspace Owner has restricted the use of *@channel* messages."},
		{"@here named over @channel", BroadcastSend{Conv: cvPublic, Perms: permNone, Used: []string{"channel", "here"}},
			"A Workspace Owner has restricted the use of *@here* messages."},
		{"unknown perms block", BroadcastSend{Conv: cvPublic, Used: []string{"here"}},
			"A Workspace Owner has restricted the use of *@here* messages."},
		{"in a thread, even when allowed", BroadcastSend{Conv: cvPublic, Perms: permChannel, ThreadTS: "1.2", Used: []string{"channel"}},
			"Usage of *@channel* is restricted in this large channel."},
		{"disabled in the channel", BroadcastSend{Conv: cvPublic, Perms: permChannel, Disabled: true, Used: []string{"here"}},
			"*@here* has been disabled in this channel, so your message cannot be sent."},
		{"allowed @everyone", BroadcastSend{Conv: cvGeneral, Perms: permAll, Used: []string{"everyone"}}, ""},
		{"@everyone outside general", BroadcastSend{Conv: cvPublic, Perms: permAll, Used: []string{"everyone"}},
			"Usage of *@everyone* is restricted in the large general channel."},
		{"@everyone, no permission", BroadcastSend{Conv: cvGeneral, Perms: permChannel, Used: []string{"everyone"}},
			"A Workspace Owner has restricted the use of *@everyone* messages."},
		{"@everyone as a guest", BroadcastSend{Conv: cvGeneral, Perms: permChannel, Restricted: true, Used: []string{"everyone"}},
			"Your account is restricted, and you cannot send *@everyone* messages."},
		{"@everyone, channel disabled", BroadcastSend{Conv: cvGeneral, Perms: permAll, Disabled: true, Used: []string{"everyone"}},
			"*@everyone* has been disabled in this channel, so your message cannot be sent."},
		{"@here checked before @everyone", BroadcastSend{Conv: cvGeneral, Perms: BroadcastPerms{Known: true, AtEveryone: true}, Used: []string{"everyone", "here"}},
			"A Workspace Owner has restricted the use of *@here* messages."},
	} {
		got, no := ProhibitedBroadcast(tc.s)
		if no != (tc.want != "") || got != tc.want {
			t.Errorf("%s: %q %v, want %q", tc.name, got, no, tc.want)
		}
	}
}

// TestLoadBroadcastPerms: permissions/info through the edge API, cached
// an hour, shared by concurrent callers; nothing allowed when the
// answer lists nothing.
func TestLoadBroadcastPerms(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	ids := fs.ChannelIDs()
	fs.Permissions = map[string][]string{ids[0]: {PermAtChannel}, ids[1]: {}}
	a := New(slack.New(fs.Creds()), store.New(""))
	ctx := context.Background()

	var wg sync.WaitGroup
	got := make([]BroadcastPerms, 4)
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], _ = a.LoadBroadcastPerms(ctx, ids[0])
		}()
	}
	wg.Wait()
	for _, p := range got {
		if p != permChannel {
			t.Fatalf("perms %+v, want %+v", p, permChannel)
		}
	}
	if n := fs.CallCount("edge/permissions/info"); n != 1 {
		t.Errorf("%d permissions/info calls for one channel, want 1 (shared, then cached)", n)
	}
	if p := a.BroadcastPerms(ids[0]); p != permChannel {
		t.Errorf("cached %+v", p)
	}
	if p, err := a.LoadBroadcastPerms(ctx, ids[1]); err != nil || p != permNone {
		t.Errorf("restricted channel: %+v %v", p, err)
	}
}

// TestLocalEphemeral: Slackbot's local message lands in the timeline (or
// thread), marked ephemeral, and is announced.
func TestLocalEphemeral(t *testing.T) {
	s := store.New("")
	s.PutConv(slack.Conversation{ID: "C1", Name: "pub", IsChannel: true, IsMember: true})
	s.PrependOlder("C1", []slack.Message{{Type: "message", TS: "1700000000.000100", User: "U2", Text: "synthetic"}}, false) // the open channel
	a := New(slack.New(slack.Creds{Token: "xoxc-test", UserID: "U1", Team: "T1"}), s)
	evs, stop := a.Subscribe()
	defer stop()
	ts := a.LocalEphemeral("C1", "", "A Workspace Owner has restricted the use of *@channel* messages.")
	m, ok := a.S.Find("C1", ts)
	if !ok || m.User != "USLACKBOT" {
		t.Fatalf("message %+v %v", m, ok)
	}
	if !a.Interactive().Ephemeral("C1", ts) {
		t.Error("not marked ephemeral")
	}
	for ev := range evs {
		if ev.Type == "message" && ev.TS == ts {
			break
		}
	}
	a.S.SetThread("C1", "1700000000.000100", []slack.Message{{Type: "message", TS: "1700000000.000100", ThreadTS: "1700000000.000100", User: "U2"}}) // the open thread
	rts := a.LocalEphemeral("C1", "1700000000.000100", "x")
	if th, _ := a.S.Thread("C1", "1700000000.000100"); len(th) == 0 || th[len(th)-1].TS != rts {
		t.Errorf("thread reply missing: %v", th)
	}
}

// broadcastEvent is a thread_broadcast's message event with its root (the
// parent, n replies, the latest at latest).
func broadcastEvent(ch, ts string, p slack.Message, n int, latest string) map[string]any {
	return map[string]any{"type": "message", "subtype": "thread_broadcast", "channel": ch, "ts": ts, "thread_ts": p.TS, "event_ts": ts,
		"user": "U0FAKE00003", "text": "also sent to the channel",
		"root": map[string]any{"type": "message", "ts": p.TS, "thread_ts": p.TS, "user": p.User, "text": p.Text,
			"reply_count": n, "reply_users": []string{"U0FAKE00002", "U0FAKE00003"}, "reply_users_count": 2, "latest_reply": latest}}
}

// newerOf is the broadcast's NewerReplies as core gives it to the UI now.
func newerOf(t *testing.T, a *App, ch, ts string) bool {
	t.Helper()
	for _, m := range timelineOf(a, ch) {
		if m.TS == ts {
			return a.message(ch, &m).NewerReplies
		}
	}
	t.Fatalf("broadcast %s not in the timeline", ts)
	return false
}

// waitNewer waits for an "update" of broadcast ts with NewerReplies want.
func waitNewer(t *testing.T, log *eventLog, ts string, want bool) {
	t.Helper()
	log.wait(t, "the broadcast's update", func(evs []Event) bool {
		for i := len(evs) - 1; i >= 0; i-- {
			if ev := evs[i]; ev.Type == "update" && ev.TS == ts && ev.Msg != nil {
				return ev.Msg.NewerReplies == want
			}
		}
		return false
	})
}

// ThreadBroadcastFooter (KYIV k): "View newer replies" shows once the
// stored root's latest_reply is past the broadcast, and goes when the
// root's message_changed brings it back (the newer reply deleted).
func TestBroadcastNewerRepliesParentCached(t *testing.T) {
	a, fs, log := rtApp(t)
	ch := fixtureCh
	p, _, _ := threadFixture(a, ch)
	b := fmtTS(time.Now().Unix() - 30)
	fs.Push(broadcastEvent(ch, b, p, 3, b))
	flush(t, a, fs, log)
	if newerOf(t, a, ch, b) {
		t.Fatal("the thread's latest reply is the broadcast: no newer replies")
	}
	r := slack.Message{TS: fmtTS(time.Now().Unix() - 20), ThreadTS: p.TS, User: "U0FAKE00002", Text: "after"}
	fs.Push(replyEvent(ch, r))
	fs.Push(repliedEvent(ch, p, 4, []string{"U0FAKE00002", "U0FAKE00003"}, r.TS))
	waitNewer(t, log, b, true)
	if !newerOf(t, a, ch, b) {
		t.Error("a reply after the broadcast: no newer replies")
	}
	// the newer reply deleted: the parent's message_changed has the
	// broadcast as its latest reply again
	fs.Push(map[string]any{"type": "message", "subtype": "message_changed", "hidden": true, "channel": ch, "event_ts": r.TS,
		"message": map[string]any{"type": "message", "ts": p.TS, "thread_ts": p.TS, "user": p.User, "text": p.Text,
			"reply_count": 3, "reply_users": []string{"U0FAKE00002", "U0FAKE00003"}, "reply_users_count": 2, "latest_reply": b}})
	waitNewer(t, log, b, false)
	if newerOf(t, a, ch, b) {
		t.Error("newer replies after the newer reply went")
	}
}

// Without the parent cached, the broadcast's own root is Slack's stored
// root (makeBroadcastRootObject): it decides at load, and message_replied
// for the thread moves it on. A broadcast without a root object never
// shows the footer (KYIV reads msg.root.ts).
func TestBroadcastNewerRepliesRootOnly(t *testing.T) {
	a, fs, log := rtApp(t)
	ch := fixtureCh
	now := time.Now().Unix() - 60
	root := &slack.Message{Type: "message", TS: fmtTS(now - 100), ThreadTS: fmtTS(now - 100), User: "U0FAKE00001", Text: "root",
		ReplyCount: 2, LatestReply: fmtTS(now)}
	old := slack.Message{Type: "message", TS: fmtTS(now - 50), ThreadTS: root.TS, Subtype: "thread_broadcast", User: "U0FAKE00002", Text: "old", Root: root}
	cur := slack.Message{Type: "message", TS: fmtTS(now), ThreadTS: root.TS, Subtype: "thread_broadcast", User: "U0FAKE00002", Text: "cur", Root: root}
	bare := slack.Message{Type: "message", TS: fmtTS(now - 40), ThreadTS: root.TS, Subtype: "thread_broadcast", User: "U0FAKE00002", Text: "bare"}
	a.S.SetLatest(ch, []slack.Message{old, bare, cur}, false)
	if !newerOf(t, a, ch, old.TS) {
		t.Error("a broadcast older than its root's latest reply: no footer")
	}
	if newerOf(t, a, ch, cur.TS) {
		t.Error("the thread's latest reply shows the footer")
	}
	if newerOf(t, a, ch, bare.TS) {
		t.Error("a broadcast without a root object shows the footer")
	}
	p := slack.Message{TS: root.TS, User: root.User, Text: root.Text}
	latest := fmtTS(now + 10)
	fs.Push(repliedEvent(ch, p, 3, []string{"U0FAKE00002"}, latest))
	waitNewer(t, log, cur.TS, true)
	if !newerOf(t, a, ch, cur.TS) {
		t.Error("message_replied with a newer reply: no footer")
	}
	// an older message_replied than the root copy has is dropped
	fs.Push(repliedEvent(ch, p, 1, []string{"U0FAKE00002"}, fmtTS(now-50)))
	flush(t, a, fs, log)
	if !newerOf(t, a, ch, cur.TS) {
		t.Error("a stale message_replied took the footer away")
	}
}

// The rest of Slack's broadcast rules (broadcast.go, teamprefs.go): the
// large-channel stop, the channel's enable_at_channel pref and the
// "Notify N people?" warning. Prefs are fixtures shaped like Hack Club's
// real answers (2026-11-08, read-only): team.prefs.get has
// loud_channel_mentions_limit 10000 and warn_before_at_channel "always";
// channels.prefs.get enable_at_channel answers pref_value {}; users.prefs
// has last_seen_at_channel_warning as a millisecond number.

func TestStopChannelMentions(t *testing.T) {
	grid := MentionLimit{Grid: true, Limit: 10000}
	for _, tc := range []struct {
		name string
		c    Conv
		l    MentionLimit
		want bool
	}{
		{"big channel on Grid", cvPublic, MentionLimit{Grid: true, Limit: 10000, Members: 10000}, true},
		{"just under the limit", cvPublic, MentionLimit{Grid: true, Limit: 10000, Members: 9999}, false},
		{"admins are exempt", cvPublic, MentionLimit{Grid: true, Limit: 10000, Members: 50000, Admin: true}, false},
		{"not Grid", cvPublic, MentionLimit{Limit: 10000, Members: 50000}, false},
		{"no limit pref", cvPublic, MentionLimit{Grid: true, Members: 50000}, false},
		{"group DM counts", cvMPIM, MentionLimit{Grid: true, Limit: 3, Members: 4}, true},
		{"never a DM", cvIM, MentionLimit{Grid: true, Limit: 1, Members: 2}, false},
		{"unknown channel", Conv{}, grid, false},
	} {
		if got := StopChannelMentions(tc.c, tc.l); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	stopped := BroadcastPerms{Known: true, AtChannel: true, AtEveryone: true, Stopped: true}
	if got := BroadcastKeywords(cvGeneral, stopped); len(got) != 0 {
		t.Errorf("stopped #general offers %v", got)
	}
	msg, no := ProhibitedBroadcast(BroadcastSend{Conv: cvPublic, Perms: stopped, Used: []string{KeywordChannel}})
	if !no || msg != "Usage of *@channel* is restricted in this large channel." {
		t.Errorf("stopped @channel: %q %v", msg, no)
	}
	msg, _ = ProhibitedBroadcast(BroadcastSend{Conv: cvGeneral, Perms: stopped, Used: []string{KeywordEveryone}})
	if msg != "Usage of *@everyone* is restricted in the large general channel." {
		t.Errorf("stopped @everyone: %q", msg)
	}
}

func TestShouldWarnBroadcast(t *testing.T) {
	now := time.Date(2026, 11, 8, 15, 0, 0, 0, time.Local)
	today := time.Date(2026, 11, 8, 9, 0, 0, 0, time.Local).UnixMilli()
	yesterday := time.Date(2026, 11, 7, 23, 0, 0, 0, time.Local).UnixMilli()
	base := BroadcastWarn{Conv: cvPublic, Used: []string{KeywordChannel}, CanAtChannel: true, Enabled: true,
		Pref: "always", Members: 40, Now: now}
	with := func(f func(w *BroadcastWarn)) BroadcastWarn {
		w := base
		f(&w)
		return w
	}
	for _, tc := range []struct {
		name string
		w    BroadcastWarn
		want bool
	}{
		{"always", base, true},
		{"no keyword", with(func(w *BroadcastWarn) { w.Used = nil }), false},
		{"never", with(func(w *BroadcastWarn) { w.Pref = "never" }), false},
		{"pref missing", with(func(w *BroadcastWarn) { w.Pref = "" }), false},
		{"once, never seen", with(func(w *BroadcastWarn) { w.Pref = "once" }), true},
		{"once, seen", with(func(w *BroadcastWarn) { w.Pref = "once"; w.LastSeen = yesterday }), false},
		{"daily, seen yesterday", with(func(w *BroadcastWarn) { w.Pref = "daily"; w.LastSeen = yesterday }), true},
		{"daily, seen today", with(func(w *BroadcastWarn) { w.Pref = "daily"; w.LastSeen = today }), false},
		{"always, seen today", with(func(w *BroadcastWarn) { w.LastSeen = today }), true},
		{"5 members", with(func(w *BroadcastWarn) { w.Members = 5 }), false},
		{"6 members", with(func(w *BroadcastWarn) { w.Members = 6 }), true},
		{"count unknown", with(func(w *BroadcastWarn) { w.Members = 0 }), false},
		{"@here not allowed", with(func(w *BroadcastWarn) { w.Used = []string{KeywordHere}; w.CanAtChannel = false }), false},
		{"disabled in the channel", with(func(w *BroadcastWarn) { w.Enabled = false }), false},
		{"DM", with(func(w *BroadcastWarn) { w.Conv = cvIM }), false},
		{"group DM", with(func(w *BroadcastWarn) { w.Conv = cvMPIM }), true},
		{"@everyone in #general", with(func(w *BroadcastWarn) {
			w.Conv, w.Used, w.CanAtChannel, w.CanAtEveryone = cvGeneral, []string{KeywordEveryone}, false, true
		}), true},
		{"@everyone in #general, not allowed", with(func(w *BroadcastWarn) {
			w.Conv, w.Used, w.CanAtEveryone = cvGeneral, []string{KeywordEveryone}, false
		}), false},
		// Slack doesn't check @everyone outside #general here: it warns,
		// and hasProhibitedKeywords refuses after Send
		{"@everyone elsewhere", with(func(w *BroadcastWarn) { w.Used = []string{KeywordEveryone}; w.CanAtChannel = false }), true},
	} {
		if got := ShouldWarnBroadcast(tc.w); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestWarnKeyword(t *testing.T) {
	for _, tc := range []struct {
		used []string
		want string
	}{
		{[]string{"here"}, "here"},
		{[]string{"here", "channel"}, "channel"},
		{[]string{"channel", "everyone", "here"}, "everyone"},
		{nil, ""},
	} {
		if got := WarnKeyword(tc.used); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.used, got, tc.want)
		}
	}
}

// fakeBroadcastApp is an App against fakeslack with its first channel in
// the store.
func fakeBroadcastApp(t *testing.T, fs *fakeslack.Server, self slack.User) (*App, string) {
	t.Helper()
	ch := fs.ChannelIDs()[0]
	s := store.New("")
	s.PutConv(slack.Conversation{ID: ch, Name: "big", IsChannel: true, IsMember: true, NumMembers: 1100})
	self.ID = fakeslack.SelfID
	s.PutUsers([]slack.User{self})
	s.Self = self
	return New(slack.New(fs.Creds()), s), ch
}

func TestBroadcast(t *testing.T) {
	t.Run("Keywords", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			c    Conv
			p    BroadcastPerms
			want []string
		}{
			{"member, public", cvPublic, permNone, nil},
			{"unknown perms", cvPublic, BroadcastPerms{}, nil},
			{"manager, public", cvPublic, permChannel, []string{"channel", "here"}},
			{"manager, private", cvPrivate, permChannel, []string{"channel", "here"}},
			{"group DM", cvMPIM, permChannel, []string{"channel", "here"}},
			{"DM", cvIM, permAll, nil},
			{"everyone only in general", cvPublic, permAll, []string{"channel", "here"}},
			{"admin, general", cvGeneral, permAll, []string{"everyone", "channel", "here"}},
			{"general without CAN_AT_EVERYONE", cvGeneral, permChannel, []string{"channel", "here"}},
			{"CAN_AT_EVERYONE alone", cvGeneral, BroadcastPerms{Known: true, AtEveryone: true}, []string{"everyone"}},
		} {
			if got := BroadcastKeywords(tc.c, tc.p); !slices.Equal(got, tc.want) {
				t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
			}
		}
	})

	// TestBroadcastPermsRequest: the request is Slack's fetchPermissions:
	// channel_id for channels; team_ids (read from allowed_per_team) for a
	// group DM on Grid; nothing asked for a DM.
	t.Run("PermsRequest", func(t *testing.T) {
		var mu sync.Mutex
		var bodies []map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			mu.Lock()
			bodies = append(bodies, m)
			mu.Unlock()
			if r.URL.Path != "/E1/permissions/info" {
				http.NotFound(w, r)
				return
			}
			ans := map[string]any{"ok": true, "allowed": []string{"CAN_AT_CHANNEL"}, "allowed_per_team": map[string]any{}}
			if _, ok := m["team_ids"]; ok {
				ans = map[string]any{"ok": true, "allowed": []string{}, "allowed_per_team": map[string]any{"T1": []string{"CAN_AT_CHANNEL"}}}
			}
			_ = json.NewEncoder(w).Encode(ans)
		}))
		defer srv.Close()
		c := slack.New(slack.Creds{Token: "xoxc-test", Cookie: "xoxd-test", UserID: "U1", Team: "T1", EnterpriseID: "E1",
			TeamURL: srv.URL + "/", EnterpriseURL: srv.URL + "/"})
		c.EdgeURL = srv.URL + "/"
		s := store.New("")
		s.PutConv(slack.Conversation{ID: "C1", Name: "pub", IsChannel: true, IsMember: true})
		s.PutConv(slack.Conversation{ID: "G2", Name: "mpdm-a--b-1", IsMPIM: true, IsMember: true})
		s.PutConv(slack.Conversation{ID: "D1", IsIM: true, User: "U2", IsMember: true})
		s.Self = slack.User{ID: "U1"}
		a := New(c, s)
		ctx := context.Background()
		for _, ch := range []string{"C1", "G2", "D1"} {
			p, err := a.LoadBroadcastPerms(ctx, ch)
			if err != nil {
				t.Fatalf("%s: %v", ch, err)
			}
			if want := ch != "D1"; p.AtChannel != want || !p.Known {
				t.Errorf("%s: %+v", ch, p)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if len(bodies) != 2 {
			t.Fatalf("%d requests, want 2 (none for the DM)", len(bodies))
		}
		if bodies[0]["channel_id"] != "C1" || bodies[0]["user_id"] != "U1" {
			t.Errorf("channel request %v", bodies[0])
		}
		perms, _ := bodies[0]["permissions"].([]any)
		if len(perms) != 2 || perms[0] != PermAtChannel || perms[1] != PermAtEveryone {
			t.Errorf("permissions %v", bodies[0]["permissions"])
		}
		if teams, _ := bodies[1]["team_ids"].([]any); len(teams) != 1 || teams[0] != "T1" || bodies[1]["channel_id"] != nil {
			t.Errorf("group DM request %v", bodies[1])
		}
	})

	t.Run("PrefEnabled", func(t *testing.T) {
		for v, want := range map[string]bool{
			`{}`: true, `{"enabled":true}`: true, `{"enabled":false}`: false, `{"other":1}`: false,
			`null`: true, ``: true, `true`: true, `false`: true, `0`: true, `""`: true, `"false"`: false, `[]`: true,
		} {
			if got := BroadcastPrefEnabled(json.RawMessage(v)); got != want {
				t.Errorf("%s: %v, want %v", v, got, want)
			}
		}
	})

	t.Run("TeamPrefsAndStop", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		fs.TeamPrefs = map[string]any{"loud_channel_mentions_limit": 1000, "warn_before_at_channel": "always"}
		a, ch := fakeBroadcastApp(t, fs, slack.User{})
		ctx := context.Background()
		if err := a.LoadTeamPrefs(ctx); err != nil {
			t.Fatal(err)
		}
		if n, ok := a.TeamPrefInt("loud_channel_mentions_limit"); !ok || n != 1000 {
			t.Errorf("limit %d %v", n, ok)
		}
		if got := a.TeamPrefString("warn_before_at_channel"); got != "always" {
			t.Errorf("warn pref %q", got)
		}
		// fakeslack's users/counts: 1100 people ≥ 1000
		p, err := a.LoadBroadcastPerms(ctx, ch)
		if err != nil || !p.AtChannel || !p.Stopped {
			t.Fatalf("perms %+v %v, want CAN_AT_CHANNEL and stopped", p, err)
		}
		if got := a.BroadcastKeywordsFor(ch); len(got) != 0 {
			t.Errorf("keywords in a stopped channel: %v", got)
		}
		if a.BroadcastWarning(ctx, ch, []string{KeywordChannel}, true) {
			t.Error("warning for a keyword the stop takes away")
		}

		// team_pref_change lifts the limit
		a.onTeamPrefChange(json.RawMessage(`{"type":"team_pref_change","name":"loud_channel_mentions_limit","value":0,"team_id":"` + fakeslack.TeamID + `"}`))
		if p := a.BroadcastPerms(ch); p.Stopped {
			t.Errorf("still stopped after the pref changed: %+v", p)
		}

		// admins are exempt
		fs2, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		defer fs2.Close()
		fs2.TeamPrefs = fs.TeamPrefs
		admin, ch2 := fakeBroadcastApp(t, fs2, slack.User{IsAdmin: true})
		_ = admin.LoadTeamPrefs(ctx)
		if p, _ := admin.LoadBroadcastPerms(ctx, ch2); p.Stopped {
			t.Errorf("admin stopped: %+v", p)
		}
	})

	t.Run("TeamPrefChangeOtherTeam", func(t *testing.T) {
		a := New(slack.New(slack.Creds{Token: "xoxc-test", UserID: "U1", Team: "T1"}), store.New(""))
		a.onTeamPrefChange(json.RawMessage(`{"name":"warn_before_at_channel","value":"daily","team_id":"T2"}`))
		if got := a.TeamPrefString("warn_before_at_channel"); got != "" {
			t.Errorf("another team's change applied off Grid: %q", got)
		}
		a.onTeamPrefChange(json.RawMessage(`{"name":"warn_before_at_channel","value":"daily","team_id":"T1"}`))
		if got := a.TeamPrefString("warn_before_at_channel"); got != "daily" {
			t.Errorf("own change: %q", got)
		}
	})

	t.Run("EnabledAndWarning", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		fs.TeamPrefs = map[string]any{"warn_before_at_channel": "once"}
		a, ch := fakeBroadcastApp(t, fs, slack.User{IsAdmin: true})
		ctx := context.Background()
		_ = a.LoadTeamPrefs(ctx)

		if !a.LoadBroadcastEnabled(ctx, ch) {
			t.Error("pref_value {} read as disabled")
		}
		fs.ChannelPrefs = map[string]map[string]any{ch: {"enable_at_channel": map[string]any{"enabled": false}}}
		if a.LoadBroadcastEnabled(ctx, ch) {
			t.Error("enabled false read as enabled")
		}
		fs.ChannelPrefs = nil

		if !a.BroadcastWarning(ctx, ch, []string{KeywordHere}, true) {
			t.Fatal("no warning with warn_before_at_channel once, never seen")
		}
		if a.BroadcastWarning(ctx, ch, []string{KeywordHere}, false) {
			t.Error("warning in a channel with keywords disabled")
		}
		members, tz, err := a.BroadcastAudience(ctx, ch)
		if err != nil || members < 10 || tz < 1 { // fakeslack's channel: its num_members, 1–12 zones
			t.Errorf("audience %d people, %d time zones, %v", members, tz, err)
		}
		if err := a.MarkBroadcastWarningSeen(ctx); err != nil {
			t.Fatal(err)
		}
		if v, ok := fs.Pref("last_seen_at_channel_warning"); !ok || v == "" {
			t.Errorf("last_seen_at_channel_warning not written: %v %v", v, ok)
		}
		if a.PrefInt("last_seen_at_channel_warning", 0) == 0 {
			t.Error("last seen not kept locally")
		}
		if a.BroadcastWarning(ctx, ch, []string{KeywordHere}, true) {
			t.Error("\"once\" warned again")
		}
		admin, url := a.BroadcastWarningAdmin()
		if !admin || url == "" || url[len(url)-len("admin/settings#permissions"):] != "admin/settings#permissions" {
			t.Errorf("admin %v %q", admin, url)
		}
	})
}
