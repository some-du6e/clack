package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"github.com/some-du6e/clack/internal/slack"
)

func TestUnread(t *testing.T) {
	t.Run("ThreadStateNewerThanCountsAnswer", testThreadStateNewerThanCountsAnswer)
	t.Run("ExperimentGroupsPersist", testExperimentGroupsPersist)
	t.Run("ReactionGainsAURL", testReactionGainsAURL)
	t.Run("ShareContent", testShareContent)
	t.Run("LoadCacheBaseOnlyAndRestNoClobber", testLoadCacheBaseOnlyAndRestNoClobber)
	t.Run("TrimForBackgroundPreservesNotificationState", testTrimForBackgroundPreservesNotificationState)
}

// A copy only this client has (an optimistic send, a local ephemeral)
// carries the local clock's ts: the notifications' maxTs takes the
// server's alone (UpsertLocal, AddReplyLocal), and checks a ts as it is
// raised (NotificationAhead).
func TestLocalCopiesKeepMaxTS(t *testing.T) {
	s := New("")
	s.SetLatest("C1", []slack.Message{{TS: "1700000000.000100"}}, false)
	s.UpsertLocal("C1", slack.Message{TS: "1900000000.000100", Text: "a send's local copy"})
	s.AddReplyLocal("C1", slack.Message{TS: "1900000001.000100", ThreadTS: "1700000000.000100"})
	if got := s.NotificationsMaxTS(); got != "1700000000.000100" {
		t.Errorf("local copies raised maxTs to %q, want the server's 1700000000.000100", got)
	}
	s.Upsert("C1", slack.Message{TS: "1700000001.000100"})
	s.AddReply("C1", slack.Message{TS: "1700000002.000100", ThreadTS: "1700000000.000100"})
	if got := s.NotificationsMaxTS(); got != "1700000002.000100" {
		t.Errorf("the server's copies left maxTs at %q, want 1700000002.000100", got)
	}
	for ts, ahead := range map[string]bool{"1700000002.000100": false, "1700000001.999999": false, "1700000002.000101": true, "1800000000.000000": true} {
		if got := s.NotificationAhead(ts); got != ahead {
			t.Errorf("NotificationAhead(%s) = %v, want %v (maxTs 1700000002.000100)", ts, got, ahead)
		}
	}
	if !New("").NotificationAhead("1700000000.000100") {
		t.Error("a new store's maxTs (\"0\") isn't behind a real ts")
	}
}

// The Threads view's answer installs its state only when no
// update_thread_state came after the request went out.
func TestThreadsViewStateSince(t *testing.T) {
	s := New("")
	since := s.Seq() // getView goes out
	yes, one := true, 1
	s.SetThreadState(&yes, &one, map[string]int{"C1": 1})
	if s.SetThreadsStateSince(false, 0, since) || !s.ThreadsUnread || s.ThreadMentions != 1 {
		t.Errorf("an answer requested before the event put its state back: unread %v, mentions %d", s.ThreadsUnread, s.ThreadMentions)
	}
	if !s.SetThreadsStateSince(false, 0, s.Seq()) || s.ThreadsUnread {
		t.Error("an answer requested after the event didn't install")
	}
}

// Every store path that adds the server's messages raises the
// notifications' maxTs, as each of Slack's "Add messages" batches does:
// the newest page's read (SetLatestRead → SetLatestReadAt), a stale end's
// catch-up (CatchUp), a message_changed copy put in the window's range
// (UpsertInRange) and a thread's replies read (SetThreadSince). Without
// them a followed reply that came through one of them alone was dropped
// as 19.
func TestNotificationsMaxTSEveryAddPath(t *testing.T) {
	s := New("")
	step := func(what, want string) {
		t.Helper()
		if got := s.NotificationsMaxTS(); got != want {
			t.Errorf("after %s maxTs is %q, want %q", what, got, want)
		}
	}
	s.SetLatestRead("C1", []slack.Message{{TS: "1762520000.000100"}, {TS: "1762520001.000100"}}, true, s.LiveSeq())
	step("the newest page's read", "1762520001.000100")
	s.CatchUp("C1", "1762520001.000100", s.EndGen(), []slack.Message{{TS: "1762520002.000100"}}, false, s.LiveSeq())
	step("a catch-up from a stale end", "1762520002.000100")
	s.UpsertInRange("C1", slack.Message{TS: "1762520003.000100", Text: "an edit's copy"})
	step("a message_changed copy in the window's range", "1762520003.000100")
	s.SetThreadSince("C1", "1762520000.000100", []slack.Message{{TS: "1762520000.000100"}, {TS: "1762520004.000100", ThreadTS: "1762520000.000100"}}, s.LiveSeq())
	step("a thread's replies read", "1762520004.000100")
}

// The notifications store's maxTs as Slack's client keeps it: "0" at
// first, then the newest ts of every message batch any path adds (a
// history page, a thread, a reply, messages fetched by id, a socket
// message), never lowered by an older batch, and kept across launches
// (persistenceEnabled). shouldShowNotificationForDesktopNotification
// drops a followed thread's reply newer than it (19).
func TestNotificationsMaxTSLikeSlack(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	if got := s.NotificationsMaxTS(); got != "0" {
		t.Fatalf("a new store's maxTs is %q, want Slack's \"0\"", got)
	}
	step := func(what, want string) {
		t.Helper()
		if got := s.NotificationsMaxTS(); got != want {
			t.Errorf("after %s maxTs is %q, want %q", what, got, want)
		}
	}
	s.SetLatest("C1", []slack.Message{{TS: "1762520000.000300"}, {TS: "1762520000.000100"}}, true)
	step("a history page", "1762520000.000300")
	s.PrependOlderSince("C1", []slack.Message{{TS: "1762510000.000100"}}, false, s.Seq())
	step("an older page", "1762520000.000300")
	s.SetThread("C1", "1762520000.000100", []slack.Message{{TS: "1762520000.000100"}, {TS: "1762520001.000100", ThreadTS: "1762520000.000100"}})
	step("a thread", "1762520001.000100")
	s.AddReply("C1", slack.Message{TS: "1762520002.000100", ThreadTS: "1762520000.000100"})
	step("a reply", "1762520002.000100")
	s.PutFetched("C2", []slack.Message{{TS: "1762520003.000100"}}, s.Seq())
	step("a message fetched by id", "1762520003.000100")
	s.NoteAdded("1762520004.000100")
	step("a socket message", "1762520004.000100")
	s.NoteAdded("1762500000.000100")
	step("an older socket message", "1762520004.000100")

	if err := s.SaveCache(); err != nil {
		t.Fatal(err)
	}
	s2 := New(dir)
	if got := s2.NotificationsMaxTS(); got != "0" {
		t.Fatalf("maxTs before LoadCache is %q, want \"0\"", got)
	}
	s2.LoadCache()
	if got := s2.NotificationsMaxTS(); got != "1762520004.000100" {
		t.Errorf("the next launch's maxTs is %q, want the saved 1762520004.000100", got)
	}
	// a message the session took before the cache loaded stays
	s3 := New(dir)
	s3.NoteAdded("1762530000.000100")
	s3.LoadCache()
	if got := s3.NotificationsMaxTS(); got != "1762530000.000100" {
		t.Errorf("maxTs after a load older than the session's is %q, want the session's 1762530000.000100", got)
	}
}

// An update_thread_state takes the threads' state at once, and neither
// the boot data read from disk after it nor a client.counts answer
// requested before it puts back the older state they carry; an answer
// requested after it does. An event with no state changes nothing.
func testThreadStateNewerThanCountsAnswer(t *testing.T) {
	s := New("")
	yes, none := true, 0
	since := s.Seq() // a client.counts request goes out
	if !s.SetThreadState(&yes, &none, map[string]int{"C1": 1}) {
		t.Fatal("SetThreadState reported no change for new state")
	}
	s.InstallBootData(&BootData{}) // last session's: no unread threads
	if !s.ThreadsUnread || s.ThreadsUnreadByChannel["C1"] != 1 {
		t.Errorf("boot data installed after the event put back its state: unread %v, by channel %v", s.ThreadsUnread, s.ThreadsUnreadByChannel)
	}
	if s.SetThreadState(&yes, &none, map[string]int{"C1": 1}) {
		t.Error("SetThreadState reported a change for the same state")
	}
	var old slack.Counts // the answer: as the server was before the reply
	s.SetCountsSince(&old, since)
	if !s.ThreadsUnread || s.ThreadsUnreadByChannel["C1"] != 1 {
		t.Errorf("an answer requested before the event put back its state: unread %v, by channel %v", s.ThreadsUnread, s.ThreadsUnreadByChannel)
	}
	later := s.Seq() // requested after the event: newer than it
	var read slack.Counts
	s.SetCountsSince(&read, later)
	if s.ThreadsUnread || s.ThreadsUnreadByChannel["C1"] != 0 {
		t.Errorf("an answer requested after the event didn't install: unread %v, by channel %v", s.ThreadsUnread, s.ThreadsUnreadByChannel)
	}
	before := s.Seq()
	if s.SetThreadState(nil, nil, nil) || s.Seq() != before {
		t.Error("an update_thread_state with no state changed the store or its journal")
	}
}

// client.counts can answer an IM unread with no mentions (has_unreads
// true, mention_count 0; Karim's 2026-11-21 report was about an app's
// posts in the Slack system user's DM). Slack's applyCountsToChannels
// (client-boot mtwS) makes an IM's or group DM's unread count
// mention_count || has_unreads, which is an unmuted one's badge (fgSa
// shouldUseUnreadCountAsMentionCount). A channel keeps the answer's
// mention count, and so does a muted DM or group DM.
func TestCountsDMUnreadWithoutMentionsIsOne(t *testing.T) {
	s := New("")
	s.Muted = map[string]bool{"DMUTED": true, "GMUTED": true}
	s.SetCounts(&slack.Counts{
		Channels: []slack.CountEntry{{ID: "C1", LastRead: "1.0", Latest: "5.0", HasUnreads: true}},
		IMs: []slack.CountEntry{
			{ID: "DSYS", LastRead: "1.0", Latest: "5.0", HasUnreads: true},
			{ID: "DTWO", LastRead: "1.0", Latest: "5.0", HasUnreads: true, MentionCount: 2},
			{ID: "DREAD", LastRead: "5.0", Latest: "5.0"},
			{ID: "DMUTED", LastRead: "1.0", Latest: "5.0", HasUnreads: true},
		},
		MPIMs: []slack.CountEntry{
			{ID: "GGROUP", LastRead: "1.0", Latest: "5.0", HasUnreads: true},
			{ID: "GMUTED", LastRead: "1.0", Latest: "5.0", HasUnreads: true},
		},
	})
	for id, want := range map[string]int{"C1": 0, "DSYS": 1, "DTWO": 2, "DREAD": 0, "DMUTED": 0, "GGROUP": 1, "GMUTED": 0} {
		if e, _ := s.Count(id); e.MentionCount != want {
			t.Errorf("%s: mention count %d, want %d (%+v)", id, e.MentionCount, want, e)
		}
	}
	// a post with no user on the socket counts one more from there
	// (NoteMessage: every message in a DM is one)
	s.NoteMessage("DSYS", &slack.Message{Type: "message", Subtype: "bot_message", TS: "6.0", BotID: "B1"}, false)
	if e, _ := s.Count("DSYS"); !e.HasUnreads || e.MentionCount != 2 {
		t.Errorf("after a post: %+v, want unread with a count of 2", e)
	}
}

// testExperimentGroupsPersist: experiments.getByUser's groups go to
// meta.json and come back on the next start, as Slack persists its
// experiments store.
func testExperimentGroupsPersist(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	s.SetExperimentGroups(map[string]string{"temp_mute": "on", "inviter_joiner_first_dm_v2": "control"})
	if err := s.SaveCache(); err != nil {
		t.Fatal(err)
	}
	s2 := New(dir)
	if s2.CachedExperimentGroups() != nil {
		t.Fatal("experiment groups before LoadCache")
	}
	s2.LoadCache()
	got := s2.CachedExperimentGroups()
	if len(got) != 2 || got["temp_mute"] != "on" || got["inviter_joiner_first_dm_v2"] != "control" {
		t.Errorf("restored groups %v", got)
	}
	got["temp_mute"] = "off"
	if s2.CachedExperimentGroups()["temp_mute"] != "on" {
		t.Error("CachedExperimentGroups handed out the store's map")
	}
}

// A reaction's url (reaction_added's: a Slack Connect partner's custom
// emoji) survives a fetch that was out when it came: the replay puts it
// back with the reaction. Synthetic data only.
func TestReactionURLSurvivesAFetch(t *testing.T) {
	s := New("")
	const ch, ts = "C0LIVE0009", "900.000001"
	const url = "https://emoji.slack-edge.com/T0PARTNER/partner-dance/4567ef.png"
	since := s.LiveSeq()
	if _, found, _ := s.ApplyReactionNotedURL(ch, ts, "partner-dance", "U0PARTNER1", url, true); found {
		t.Fatal("the store held the message before its fetch")
	}
	got := s.PutFetched(ch, []slack.Message{{Type: "message", TS: ts, Text: "a synthetic message"}}, since)
	if len(got) != 1 || len(got[0].Reactions) != 1 || got[0].Reactions[0].URL != url || got[0].Reactions[0].Name != "partner-dance" {
		t.Fatalf("the fetched copy's reactions %+v, want partner-dance with its url", got[0].Reactions)
	}
	// malformed: nothing noted, nothing changed
	if _, found, changed := s.ApplyReactionNotedURL(ch, ts, "tada", "", "", true); found || changed {
		t.Errorf("an add by nobody: found %v, changed %v", found, changed)
	}
}

// An existing reaction gains a url the way cBAo sets h.url before its
// isEqual: an add by someone listed bringing one changes only the url, an
// add by someone else counts them and takes theirs, and the same url
// again changes nothing.
func testReactionGainsAURL(t *testing.T) {
	const x, y = "https://emoji.slack-edge.com/T0PARTNER/partner-wave/x.png", "https://emoji.slack-edge.com/T0PARTNER/partner-wave/y.png"
	m := slack.Message{TS: "900.000002", Reactions: []slack.Reaction{{Name: "partner-wave", Count: 1, Users: []string{"U0A"}}}}
	if !ApplyReactionURL(&m, "partner-wave", "U0A", x, true) || m.Reactions[0].URL != x || m.Reactions[0].Count != 1 {
		t.Fatalf("a listed person's add with a url: %+v", m.Reactions)
	}
	if !ApplyReactionURL(&m, "partner-wave", "U0B", y, true) || m.Reactions[0].URL != y || m.Reactions[0].Count != 2 {
		t.Fatalf("another person's add with a url: %+v", m.Reactions)
	}
	if ApplyReactionURL(&m, "partner-wave", "U0A", y, true) || m.Reactions[0].Count != 2 {
		t.Fatalf("the same url again changed %+v", m.Reactions)
	}
}

// testShareContent: a decoded copy of a message the store holds takes the
// store's text and blocks when they're the same bytes, wherever the store
// holds it (timeline, window, thread, fetched), and keeps its own when
// they differ or the store has no such message.
func testShareContent(t *testing.T) {
	s := New("")
	const ch = "C0SHARE001"
	long := strings.Repeat("synthetic line\n", 4000)
	blocks := json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"synthetic"}]}]}]`)
	msg := func(ts string) slack.Message {
		return slack.Message{Type: "message", TS: ts, Text: long + ts, Blocks: append(json.RawMessage(nil), blocks...)}
	}
	s.SetLatest(ch, []slack.Message{msg("300.000001")}, true)
	s.AddWindow(ch, []slack.Message{msg("100.000001")}, "100.000001", "100.000001", true, true, s.LiveSeq())
	s.SetThread(ch, "300.000001", []slack.Message{msg("300.000001"), msg("300.000002")})
	s.PutFetched(ch, []slack.Message{msg("200.000001")}, s.LiveSeq())

	held := map[string]*slack.Message{}
	s.VisitMessages(ch, func(string) {}, func(m *slack.Message) {
		if held[m.TS] == nil {
			held[m.TS] = m
		}
	})
	same := func(a, b string) bool { return unsafe.StringData(a) == unsafe.StringData(b) }
	for _, ts := range []string{"300.000001", "100.000001", "300.000002", "200.000001"} {
		h := held[ts]
		if h == nil {
			t.Fatalf("the store holds no %s", ts)
		}
		c := msg(ts) // a copy decoded afresh: equal, not the same bytes
		if same(c.Text, h.Text) {
			t.Fatalf("%s: the copy shares the store's text before ShareContent", ts)
		}
		s.ShareContent(ch, &c)
		if !same(c.Text, h.Text) || c.Text != long+ts {
			t.Errorf("%s: the copy's text isn't the store's", ts)
		}
		if len(c.Blocks) == 0 || &c.Blocks[0] != &h.Blocks[0] {
			t.Errorf("%s: the copy's blocks aren't the store's", ts)
		}
	}

	// a plugin's edit keeps its own text; blocks the same are still shared
	c := msg("300.000001")
	c.Text = "patched " + c.Text
	s.ShareContent(ch, &c)
	if !strings.HasPrefix(c.Text, "patched ") || same(c.Text, held["300.000001"].Text) {
		t.Errorf("an edited text was replaced")
	}
	if &c.Blocks[0] != &held["300.000001"].Blocks[0] {
		t.Errorf("unchanged blocks beside an edited text weren't shared")
	}
	c = msg("300.000001")
	c.Blocks = json.RawMessage(`[]`)
	s.ShareContent(ch, &c)
	if string(c.Blocks) != `[]` {
		t.Errorf("edited blocks were replaced: %s", c.Blocks)
	}
	// a message the store doesn't hold, another channel's, no ts
	for _, o := range []struct{ ch, ts string }{{ch, "999.000001"}, {"C0OTHER001", "300.000001"}, {ch, ""}} {
		c := msg(o.ts)
		c.TS = o.ts
		text := c.Text
		s.ShareContent(o.ch, &c)
		if !same(c.Text, text) {
			t.Errorf("%s/%q: took another message's text", o.ch, o.ts)
		}
	}
	s.ShareContent(ch, nil) // no panic
}

func testLoadCacheBaseOnlyAndRestNoClobber(t *testing.T) {
	dir := t.TempDir()

	// Seed a full layout-2 meta.json with users, prefs, emoji, and usergroups.
	s1 := New(dir)
	s1.PutUsers([]slack.User{{ID: "U1", Name: "alice"}})
	s1.PutName("C1", "general")
	s1.SetPrefs(Prefs{EmojiStyle: "apple", DisplayRealNames: true}, map[string]bool{"C2": true})
	s1.SetEmojiList(map[string]string{"party": "https://example.com/party.png", "shipit": "https://example.com/shipit.png"})
	s1.SetUsergroups([]slack.Usergroup{{ID: "S1", Handle: "eng", Name: "Engineering"}})
	if err := s1.SaveCache(); err != nil {
		t.Fatalf("SaveCache: %v", err)
	}

	// Background load: base only, skips emoji and usergroups.
	s2 := New(dir)
	if !s2.LoadCacheBaseOnly() {
		t.Fatal("LoadCacheBaseOnly returned false")
	}
	if _, ok := s2.RawUser("U1"); !ok {
		t.Fatal("expected cached user U1")
	}
	if s2.ChannelName("C1") != "general" {
		t.Fatalf("expected cached channel name general, got %q", s2.ChannelName("C1"))
	}
	if !s2.HasCachedPrefs() {
		t.Fatal("expected cached prefs")
	}
	if n := s2.CustomEmoji.Len(); n != 0 {
		t.Fatalf("expected 0 custom emoji after LoadCacheBaseOnly, got %d", n)
	}
	if len(s2.Groups) != 0 {
		t.Fatalf("expected 0 usergroups after LoadCacheBaseOnly, got %d", len(s2.Groups))
	}

	// Mutate store and call SaveCache: must NOT clobber emoji/usergroups on disk.
	s2.PutName("C3", "random")
	if err := s2.SaveCache(); err != nil {
		t.Fatalf("SaveCache while pending: %v", err)
	}

	// Promote: LoadCacheRest restores emoji and usergroups from disk and clears pending.
	if !s2.LoadCacheRest() {
		t.Fatal("LoadCacheRest returned false")
	}
	if n := s2.CustomEmoji.Len(); n != 2 {
		t.Fatalf("expected 2 custom emoji after LoadCacheRest, got %d", n)
	}
	if len(s2.Groups) != 1 || s2.Groups[0].Handle != "eng" {
		t.Fatalf("expected usergroup eng after LoadCacheRest, got %+v", s2.Groups)
	}

	// Now SaveCache writes the updated store including the restored emoji.
	if err := s2.SaveCache(); err != nil {
		t.Fatalf("SaveCache after LoadCacheRest: %v", err)
	}
	s3 := New(dir)
	s3.LoadCache()
	if s3.ChannelName("C3") != "random" {
		t.Fatalf("expected C3 persisted after SaveCache, got %q", s3.ChannelName("C3"))
	}
	if s3.CustomEmoji.Len() != 2 {
		t.Fatalf("expected 2 custom emoji persisted, got %d", s3.CustomEmoji.Len())
	}
}

func TestLoadCacheBaseOnlyLayout1(t *testing.T) {
	dir := t.TempDir()
	// Legacy layout-1 meta.json (no layout key, emoji appears before users).
	raw := `{"emoji":{"wave":"https://example.com/wave.png"},"usergroups":[{"id":"S1","handle":"ops"}],"users":[{"id":"U9","name":"zoe"}],"channel_names":{"C9":"alerts"}}`
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	s := New(dir)
	if !s.LoadCacheBaseOnly() {
		t.Fatal("LoadCacheBaseOnly failed on layout-1 meta.json")
	}
	if _, ok := s.RawUser("U9"); !ok {
		t.Fatal("expected user U9 from layout-1 base")
	}
	if s.ChannelName("C9") != "alerts" {
		t.Fatalf("expected channel name alerts, got %q", s.ChannelName("C9"))
	}
	if s.CustomEmoji.Len() != 0 {
		t.Fatalf("expected layout-1 emoji skipped in LoadCacheBaseOnly, got %d", s.CustomEmoji.Len())
	}
	// SaveCache must not overwrite disk while rest is skipped.
	s.PutName("C10", "new")
	if err := s.SaveCache(); err != nil {
		t.Fatal(err)
	}
	if !s.LoadCacheRest() {
		t.Fatal("LoadCacheRest failed on layout-1 meta.json")
	}
	if s.CustomEmoji.Len() != 1 {
		t.Fatalf("expected 1 emoji after LoadCacheRest, got %d", s.CustomEmoji.Len())
	}
	if len(s.Groups) != 1 || s.Groups[0].Handle != "ops" {
		t.Fatalf("expected usergroup ops after LoadCacheRest, got %+v", s.Groups)
	}
}

func testTrimForBackgroundPreservesNotificationState(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	s.Lock()
	s.Self = slack.User{ID: "U1", Name: "me"}
	s.TeamID = "T1"
	s.TeamName = "Acme"
	s.Unlock()
	s.PutUsers([]slack.User{{ID: "U2", Name: "bob"}})
	s.PutConv(slack.Conversation{ID: "C1", Name: "general", IsMember: true})
	s.SetCounts(&slack.Counts{
		Channels: []slack.CountEntry{{ID: "C1", HasUnreads: true, MentionCount: 2, Latest: "100.0"}},
	})
	s.SetEmojiList(map[string]string{"cat": "https://example.com/cat.png"})
	s.SetUsergroups([]slack.Usergroup{{ID: "S1", Handle: "devs"}})
	s.SetMyUsergroups([]string{"S1"})
	s.SetLatest("C1", []slack.Message{{TS: "100.0", Text: "hello"}}, false)
	s.SetThread("C1", "100.0", []slack.Message{{TS: "100.0", Text: "root"}, {TS: "101.0", Text: "reply"}})
	if err := s.SaveCache(); err != nil {
		t.Fatal(err)
	}

	s.TrimForBackground()

	// Heavy foreground-only state dropped.
	if len(s.TimelineIDs()) != 0 {
		t.Fatalf("expected timelines cleared, got %v", s.TimelineIDs())
	}
	if s.CustomEmoji.Len() != 0 {
		t.Fatalf("expected custom emoji cleared, got %d", s.CustomEmoji.Len())
	}
	if len(s.Groups) != 0 {
		t.Fatalf("expected full usergroup records cleared, got %d", len(s.Groups))
	}

	// Notification/badge/switcher state preserved.
	if s.SelfID() != "U1" || s.TeamName != "Acme" {
		t.Fatalf("expected Self/Team preserved, got self=%q team=%q", s.SelfID(), s.TeamName)
	}
	if _, ok := s.Conv("C1"); !ok {
		t.Fatal("expected conversation C1 preserved")
	}
	if cnt, ok := s.Count("C1"); !ok || cnt.MentionCount != 2 {
		t.Fatalf("expected count preserved, got ok=%v cnt=%+v", ok, cnt)
	}
	if _, ok := s.RawUser("U2"); !ok {
		t.Fatal("expected user U2 preserved")
	}
	if s.Usergroups["S1"] != "devs" || !s.MyGroups["S1"] {
		t.Fatalf("expected Usergroups handle & MyGroups preserved, got %v %v", s.Usergroups, s.MyGroups)
	}

	// Disk meta.json must survive SaveCache while trimmed.
	if err := s.SaveCache(); err != nil {
		t.Fatal(err)
	}
	if !s.LoadCacheRest() {
		t.Fatal("LoadCacheRest after trim failed")
	}
	if s.CustomEmoji.Len() != 1 {
		t.Fatalf("expected custom emoji restored from meta.json, got %d", s.CustomEmoji.Len())
	}
}
