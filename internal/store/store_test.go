package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/emoji"
	"github.com/some-du6e/clack/internal/slack"
)

func TestStore(t *testing.T) {
	t.Run("TSLessAndSort", testTSLessAndSort)
	t.Run("Timeline", testTimeline)
	t.Run("TimelineBound", testTimelineBound)
	t.Run("ThreadsAndMutate", testThreadsAndMutate)
	t.Run("Users", testUsers)
	t.Run("Counts", testCounts)
	t.Run("CacheRoundTripMetadataOnly", testCacheRoundTripMetadataOnly)
	t.Run("PrefsDialogKeys", testPrefsDialogKeys)
	t.Run("EmojiPackedRoundTripAndAge", testEmojiPackedRoundTripAndAge)
	t.Run("OldEmojiCacheStillLoads", testOldEmojiCacheStillLoads)
	t.Run("SaveCacheSkipsWhenUnchanged", testSaveCacheSkipsWhenUnchanged)
	t.Run("MetaCacheStreams", testMetaCacheStreams)
	t.Run("SaveCacheKeepsRecentUsers", testSaveCacheKeepsRecentUsers)
	t.Run("AccountDirAndDrop", testAccountDirAndDrop)
	t.Run("PurgeOldVersions", testPurgeOldVersions)
	t.Run("JournalKeepsNewerChanges", testJournalKeepsNewerChanges)
	t.Run("InstallBootDataMergesCounts", testInstallBootDataMergesCounts)
	t.Run("EvictUnderBudget", testEvictUnderBudget)
	t.Run("EvictToTarget", testEvictToTarget)
}

// Synthetic fixtures only.

func msg(ts string) slack.Message { return slack.Message{TS: ts, User: "U1", Text: "m" + ts} }

func tss(ms []slack.Message) string {
	var out []string
	for _, m := range ms {
		out = append(out, m.TS)
	}
	return strings.Join(out, ",")
}

func testTSLessAndSort(t *testing.T) {
	if !TSLess("999999999.000001", "1000000000.000000") {
		t.Error("shorter ts should sort first")
	}
	if !TSLess("1700000000.000001", "1700000000.000002") || TSLess("1700000000.000002", "1700000000.000002") {
		t.Error("TSLess wrong for same-length ts")
	}
	m := []slack.Message{msg("3.0"), msg("1.0"), msg("2.0")}
	SortAsc(m)
	if got := tss(m); got != "1.0,2.0,3.0" {
		t.Errorf("SortAsc = %s", got)
	}
}

func testTimeline(t *testing.T) {
	s := New("")
	if s.Timeline("C1") != nil {
		t.Fatal("unloaded timeline should be nil")
	}
	s.SetLatest("C1", []slack.Message{msg("5.0"), msg("4.0")}, true)
	tl := s.Timeline("C1")
	if tl == nil || !tl.Loaded || !tl.HasMore || tss(tl.Msgs) != "4.0,5.0" {
		t.Fatalf("SetLatest: %+v", tl)
	}
	// The returned copy must not alias store memory.
	tl.Msgs[0].Text = "mutated"
	if s.Timeline("C1").Msgs[0].Text == "mutated" {
		t.Error("Timeline returned an aliased slice")
	}
	s.PrependOlder("C1", []slack.Message{msg("3.0"), msg("4.0")}, false)
	tl = s.Timeline("C1")
	if tss(tl.Msgs) != "3.0,4.0,5.0" || tl.HasMore {
		t.Errorf("PrependOlder = %s hasMore=%v", tss(tl.Msgs), tl.HasMore)
	}
	s.Upsert("C1", msg("6.0"))
	s.Upsert("C1", slack.Message{TS: "4.0", Text: "edited"})
	tl = s.Timeline("C1")
	if tss(tl.Msgs) != "3.0,4.0,5.0,6.0" || tl.Msgs[1].Text != "edited" {
		t.Errorf("Upsert = %s %q", tss(tl.Msgs), tl.Msgs[1].Text)
	}
	s.Upsert("C9", msg("1.0")) // not loaded: ignored
	if s.Timeline("C9") != nil {
		t.Error("Upsert should not create unloaded timelines")
	}
	s.Remove("C1", "5.0")
	if got := tss(s.Timeline("C1").Msgs); got != "3.0,4.0,6.0" {
		t.Errorf("Remove = %s", got)
	}
}

func testTimelineBound(t *testing.T) {
	s := New("")
	s.SetLatest("C1", []slack.Message{msg("9999999999.000000")}, true)
	var older []slack.Message
	for i := 0; i < 6000; i++ {
		older = append(older, msg("1000000000."+leftPad(i)))
	}
	s.PrependOlder("C1", older, true)
	tl := s.Timeline("C1")
	if len(tl.Msgs) != 5000 || tl.Msgs[len(tl.Msgs)-1].TS != "9999999999.000000" {
		t.Errorf("bound: len=%d last=%s", len(tl.Msgs), tl.Msgs[len(tl.Msgs)-1].TS)
	}
}

func leftPad(i int) string { return fmt.Sprintf("%06d", i) }

func testThreadsAndMutate(t *testing.T) {
	s := New("")
	s.SetLatest("C1", []slack.Message{{TS: "1.0", ThreadTS: "1.0", ReplyCount: 1}}, false)
	if _, ok := s.Thread("C1", "1.0"); ok {
		t.Error("uncached thread reported as cached")
	}
	s.SetThread("C1", "1.0", []slack.Message{{TS: "1.1", ThreadTS: "1.0"}, {TS: "1.0", ThreadTS: "1.0"}})
	s.AddReply("C1", slack.Message{TS: "1.2", ThreadTS: "1.0"})
	s.AddReply("C1", slack.Message{TS: "1.1", ThreadTS: "1.0", Text: "edited"})
	s.AddReply("C1", slack.Message{TS: "2.1", ThreadTS: "2.0"}) // uncached thread: ignored
	th, ok := s.Thread("C1", "1.0")
	if !ok || tss(th) != "1.0,1.1,1.2" || th[1].Text != "edited" {
		t.Fatalf("thread = %s ok=%v", tss(th), ok)
	}
	if _, ok := s.Thread("C1", "2.0"); ok {
		t.Error("AddReply created an uncached thread")
	}
	// Mutate reaches both the timeline and the cached thread copy of the parent.
	m, ok := s.Mutate("C1", "1.0", func(m *slack.Message) { m.ReplyCount = 2 })
	if !ok || m.ReplyCount != 2 {
		t.Fatalf("Mutate = %+v %v", m, ok)
	}
	th, _ = s.Thread("C1", "1.0")
	if th[0].ReplyCount != 2 || s.Timeline("C1").Msgs[0].ReplyCount != 2 {
		t.Error("Mutate did not update every copy")
	}
	// A reply only lives in the thread cache.
	if f, ok := s.Find("C1", "1.2"); !ok || f.TS != "1.2" {
		t.Error("Find did not search threads")
	}
	s.Remove("C1", "1.2")
	if _, ok := s.Find("C1", "1.2"); ok {
		t.Error("Remove did not remove a reply")
	}
	if _, ok := s.Mutate("C2", "1.0", func(*slack.Message) {}); ok {
		t.Error("Mutate matched another channel")
	}
}

func testUsers(t *testing.T) {
	s := New("")
	s.PutUsers([]slack.User{{ID: "U1", Name: "al", Profile: slack.Profile{DisplayName: "Alice"}}})
	s.Presence["U1"] = "active"
	if got := s.MissingUsers([]string{"U1", "U2", "U2", "", "B1", "W3", "C1"}); strings.Join(got, ",") != "U2,W3" {
		t.Errorf("MissingUsers = %v", got)
	}
	for _, c := range []struct {
		u    slack.User
		want string
	}{
		{slack.User{Name: "h", Profile: slack.Profile{DisplayName: " D ", RealName: "R"}}, "D"},
		{slack.User{Name: "h", Profile: slack.Profile{RealName: "R"}}, "R"},
		{slack.User{Name: "h", RealName: "Top"}, "Top"},
		{slack.User{Name: "h", Profile: slack.Profile{RealName: "​"}}, "h"},
	} {
		if got := DisplayName(&c.u); got != c.want {
			t.Errorf("DisplayName(%+v) = %q, want %q", c.u, got, c.want)
		}
	}
	if DisplayName(nil) != "" || s.UserName("U1") != "Alice" || s.UserName("U404") != "" {
		t.Error("UserName wrong")
	}
	s.PutConv(slack.Conversation{ID: "D1", IsIM: true, User: "U1"})
	s.PutConv(slack.Conversation{ID: "C1", Name: "general", NumMembers: 10})
	s.PutConv(slack.Conversation{ID: "C1", Name: "general"}) // keeps num_members
	if s.ChannelName("D1") != "Alice" || s.ChannelName("C1") != "general" || s.ChannelName("C404") != "C404" {
		t.Error("ChannelName wrong")
	}
	if c, _ := s.Conv("C1"); c.NumMembers != 10 {
		t.Error("PutConv dropped num_members")
	}
	s.SetUsergroups([]slack.Usergroup{{ID: "S1", Handle: "design"}, {ID: "S2", Handle: "gone", DateDelete: 1}})
	if s.UsergroupName("S1") != "design" || s.UsergroupName("S2") != "S2" {
		t.Error("usergroups wrong")
	}
}

func testCounts(t *testing.T) {
	s := New("")
	s.Self = slack.User{ID: "USELF"}
	c := &slack.Counts{Channels: []slack.CountEntry{{ID: "C1", LastRead: "10.0", Latest: "10.0"}}, IMs: []slack.CountEntry{{ID: "D1", LastRead: "5.0", Latest: "5.0"}}}
	c.Threads.HasUnreads = true
	c.Threads.MentionCount = 2
	s.SetCounts(c)
	s.PutConv(slack.Conversation{ID: "D1", IsIM: true, User: "U1"})
	if !s.ThreadsUnread || s.ThreadMentions != 2 {
		t.Error("threads counts not stored")
	}
	e := s.NoteMessage("C1", &slack.Message{TS: "11.0", User: "U1"}, false)
	if !e.HasUnreads || e.MentionCount != 0 || e.Latest != "11.0" {
		t.Errorf("channel message: %+v", e)
	}
	e = s.NoteMessage("C1", &slack.Message{TS: "12.0", User: "U1"}, true)
	if e.MentionCount != 1 {
		t.Errorf("mention: %+v", e)
	}
	e = s.NoteMessage("D1", &slack.Message{TS: "6.0", User: "U1"}, false)
	if !e.HasUnreads || e.MentionCount != 1 {
		t.Errorf("DM should badge: %+v", e)
	}
	e = s.NoteMessage("D1", &slack.Message{TS: "7.0", User: "USELF"}, false)
	if e.HasUnreads || e.MentionCount != 0 || e.LastRead != "7.0" {
		t.Errorf("own message should read: %+v", e)
	}
	e = s.NoteMessage("C1", &slack.Message{TS: "9.0", User: "U1"}, true) // older than last_read 10.0? no: last_read is 10.0
	if e.MentionCount != 1 {
		t.Errorf("already-read message counted: %+v", e)
	}
	// Mark unread (earlier ts) keeps the channel unread; mark at latest clears it.
	e = s.MarkRead("C1", "10.5")
	if !e.HasUnreads || e.LastRead != "10.5" {
		t.Errorf("mark unread: %+v", e)
	}
	e = s.MarkRead("C1", "12.0")
	if e.HasUnreads || e.MentionCount != 0 {
		t.Errorf("mark read: %+v", e)
	}
	if got, ok := s.Count("C404"); ok || got.ID != "C404" {
		t.Error("Count of unknown channel")
	}
	e = s.MarkRead("C2", "1.0")
	if e.HasUnreads {
		t.Error("mark of unknown channel should be read")
	}
}

func TestPrefs(t *testing.T) {
	raw := map[string]json.RawMessage{
		"emoji_mode":                  json.RawMessage(`"android"`),
		"time24":                      json.RawMessage(`true`),
		"display_real_names_override": json.RawMessage(`1`),
		"jumbomoji":                   json.RawMessage(`false`),
		"sidebar_behavior":            json.RawMessage(`"hide_inactive_channels"`),
		"muted_channels":              json.RawMessage(`"C1,C2"`),
		"all_notifications_prefs":     json.RawMessage(`"{\"channels\":{\"C2\":{\"muted\":false},\"C3\":{\"muted\":true}}}"`),
		"emoji_use":                   json.RawMessage(`"{\"+1\":5,\"tada\":9,\"eyes\":5}"`),
	}
	p, muted := ParsePrefs(raw)
	if p.EmojiStyle != emoji.Style() || !p.Time24 || !p.DisplayRealNames || p.Jumbomoji || !p.HideInactiveConvs {
		t.Errorf("prefs = %+v", p)
	}
	if strings.Join(p.Muted, ",") != "C1,C3" || !muted["C1"] || muted["C2"] || !muted["C3"] {
		t.Errorf("muted = %v %v", p.Muted, muted)
	}
	if strings.Join(p.FrequentEmoji, ",") != "tada,+1,eyes" {
		t.Errorf("frequent = %v", p.FrequentEmoji)
	}
	d, _ := ParsePrefs(map[string]json.RawMessage{})
	if d.EmojiStyle != emoji.Style() || !d.Jumbomoji || d.Muted == nil {
		t.Errorf("default prefs = %+v", d)
	}
	s := New("")
	p.EmojiStyle = "apple" // a disk cache from a build that mapped emoji_mode
	s.SetPrefs(p, muted)
	if s.EmojiStyle != emoji.Style() {
		t.Errorf("emoji style = %q, want the platform's %q (Slack: apple on macOS, google elsewhere)", s.EmojiStyle, emoji.Style())
	}
}

// The disk cache must hold metadata only: never message contents.
func testCacheRoundTripMetadataOnly(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	s.PutUsers([]slack.User{{ID: "U1", Name: "al", Profile: slack.Profile{DisplayName: "Alice"}}})
	s.CustomEmoji.Set(map[string]string{"parrot": "https://emoji.example/p.gif"})
	s.SetUsergroups([]slack.Usergroup{{ID: "S1", Handle: "design"}})
	const secret = "SYNTHETIC-SECRET-MESSAGE-BODY"
	s.SetLatest("C1", []slack.Message{{TS: "1.0", User: "U1", Text: secret}}, false)
	s.SetThread("C1", "1.0", []slack.Message{{TS: "1.0", Text: secret}})
	if err := s.SaveCache(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), secret) {
		t.Fatal("message contents written to disk")
	}
	if fi, _ := os.Stat(filepath.Join(dir, "meta.json")); fi.Mode().Perm() != 0o600 {
		t.Errorf("cache mode = %v", fi.Mode().Perm())
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != "meta.json" && e.Name() != "meta.bin" && e.Name() != "history.json" {
			t.Errorf("unexpected file in cache dir: %s", e.Name())
		}
	}
	if fi, err := os.Stat(filepath.Join(dir, "history.json")); err == nil && fi.Mode().Perm() != 0o600 {
		t.Errorf("history.json mode = %v", fi.Mode().Perm())
	}
	if mb, err := os.ReadFile(filepath.Join(dir, "meta.bin")); err == nil {
		if strings.Contains(string(mb), secret) {
			t.Fatal("message contents written to meta.bin")
		}
		if fi, _ := os.Stat(filepath.Join(dir, "meta.bin")); fi.Mode().Perm() != 0o600 {
			t.Errorf("meta.bin mode = %v", fi.Mode().Perm())
		}
	}
	s2 := New(dir)
	s2.LoadCache()
	if s2.UserName("U1") != "Alice" || s2.CustomEmoji.Len() != 1 || s2.UsergroupName("S1") != "design" {
		t.Error("cache round trip lost metadata")
	}
	if tl := s2.Timeline("C1"); tl == nil || !tl.Stale || len(tl.Msgs) != 1 {
		t.Errorf("expected stale cached timeline for C1, got %+v", tl)
	}
}

// Preferences dialog keys: display_real_names_override is 1/-1/0 against
// the team default, and the render prefs default to Slack's.
func testPrefsDialogKeys(t *testing.T) {
	names := func(override, team string) bool {
		raw := map[string]json.RawMessage{"display_real_names_override": json.RawMessage(override)}
		if team != "" {
			raw["display_real_names"] = json.RawMessage(team)
		}
		p, _ := ParsePrefs(raw)
		return p.DisplayRealNames
	}
	if !names(`1`, "") || names(`-1`, `true`) || names(`0`, "") || !names(`0`, `true`) || names(`-1`, "") {
		t.Error("display_real_names_override")
	}
	d, _ := ParsePrefs(map[string]json.RawMessage{})
	if d.UnderlineLinks || d.NoAnimations || d.HideHexSwatch || d.NoInternalImgs || d.NoInlineImgs || d.NoTextPreviews ||
		d.MarkReadImmediately || d.StartAtOldest || d.NoTextInNotifications {
		t.Errorf("defaults %+v", d)
	}
	p, _ := ParsePrefs(map[string]json.RawMessage{
		"underline_links": json.RawMessage(`true`), "a11y_animations": json.RawMessage(`false`),
		"hide_hex_swatch": json.RawMessage(`true`), "expand_internal_inline_imgs": json.RawMessage(`false`),
		"expand_inline_imgs": json.RawMessage(`false`), "expand_non_media_attachments": json.RawMessage(`false`),
		"mark_msgs_read_immediately": json.RawMessage(`true`), "start_scroll_at_oldest": json.RawMessage(`true`),
		"all_notifications_prefs": json.RawMessage(`"{\"global\":{\"no_text_in_notifications\":true}}"`),
	})
	if !p.UnderlineLinks || !p.NoAnimations || !p.HideHexSwatch || !p.NoInternalImgs || !p.NoInlineImgs || !p.NoTextPreviews ||
		!p.MarkReadImmediately || !p.StartAtOldest || !p.NoTextInNotifications {
		t.Errorf("set %+v", p)
	}
}

func testEmojiPackedRoundTripAndAge(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	if s.EmojiAge() < 24*time.Hour {
		t.Error("unknown emoji age should read as stale")
	}
	s.SetEmojiList(map[string]string{"parrot": "https://emoji.example/p.gif", "pp": "alias:parrot", "bad\nname": "x"})
	if s.EmojiAge() > time.Minute {
		t.Error("fresh emoji list has an old age")
	}
	if err := s.SaveCache(); err != nil {
		t.Fatal(err)
	}
	s2 := New(dir)
	s2.LoadCache()
	m := s2.CustomEmoji.Snapshot()
	if len(m) != 2 || m["parrot"] != "https://emoji.example/p.gif" || m["pp"] != "alias:parrot" {
		t.Fatalf("round trip: %v", m)
	}
	if s2.EmojiAge() > time.Minute {
		t.Error("emoji age not restored")
	}
}

func testOldEmojiCacheStillLoads(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(`{"users":[],"emoji":{"parrot":"https://emoji.example/p.gif"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(dir)
	s.LoadCache()
	if s.CustomEmoji.Len() != 1 {
		t.Fatal("pre-packed cache lost its emoji")
	}
}

func testSaveCacheSkipsWhenUnchanged(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	s.PutUsers([]slack.User{{ID: "U1", Name: "al"}})
	if err := s.SaveCache(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "meta.json")
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(path, old, old)
	stamp := func() time.Time { fi, _ := os.Stat(path); return fi.ModTime() }

	s2 := New(dir)
	s2.LoadCache()
	s2.SetUsergroups(nil) // empty refresh
	s2.SetPrefs(s2.Prefs, s2.Muted)
	if err := s2.SaveCache(); err != nil {
		t.Fatal(err)
	}
	if !stamp().Equal(old) {
		t.Error("unchanged cache was rewritten")
	}
	s2.CustomEmoji.Put("new", "https://emoji.example/n.png")
	if err := s2.SaveCache(); err != nil {
		t.Fatal(err)
	}
	if stamp().Equal(old) {
		t.Error("emoji change was not saved")
	}
}

// meta.json streams in and out one user at a time (metacache.go): every
// field comes back, the file is still one JSON object, and a file cut
// short loads nothing, as the whole-file unmarshal did.
func testMetaCacheStreams(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	var us []slack.User
	for i := 0; i < 500; i++ {
		us = append(us, slack.User{ID: fmt.Sprintf("U%04d", i), Name: fmt.Sprintf("user%d", i), Presence: "away",
			Profile: slack.Profile{DisplayName: "<b>&amp;</b>\n", Image48: "https://avatars.example/a_48.png"}})
	}
	s.PutUsers(us)
	s.SetEmojiList(map[string]string{"parrot": "https://emoji.example/p.gif", "pp": "alias:parrot"})
	s.SetUsergroups([]slack.Usergroup{{ID: "S1", Handle: "team"}})
	s.PutName("C0OTHER", "elsewhere")
	if err := s.SaveCache(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "meta.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var whole diskCache
	if err := json.Unmarshal(b, &whole); err != nil {
		t.Fatalf("meta.json isn't one JSON object: %v", err)
	}
	if len(whole.Users) != 500 || whole.EmojiPacked == "" || len(whole.Usergroups) != 1 || whole.Names["C0OTHER"] != "elsewhere" || whole.Prefs == nil {
		t.Fatalf("meta.json lost fields: %d users, groups %v, names %v", len(whole.Users), whole.Usergroups, whole.Names)
	}
	s2 := New(dir)
	s2.LoadCache()
	if len(s2.Users) != 500 {
		t.Fatalf("loaded %d users, want 500", len(s2.Users))
	}
	if u := s2.Users["U0042"]; u == nil || u.Name != "user42" || u.Presence != "away" || u.Profile.DisplayName != "<b>&amp;</b>\n" || u.Profile.Image48 != "https://avatars.example/a_48.png" {
		t.Fatalf("U0042 came back as %+v", s2.Users["U0042"])
	}
	if m := s2.CustomEmoji.Snapshot(); m["pp"] != "alias:parrot" || m["parrot"] != "https://emoji.example/p.gif" {
		t.Fatalf("emoji came back as %v", m)
	}
	if s2.Usergroups["S1"] != "team" || s2.names["C0OTHER"] != "elsewhere" || !s2.HasCachedPrefs() {
		t.Fatalf("groups %v, names %v, prefs cached %v", s2.Usergroups, s2.names, s2.HasCachedPrefs())
	}
	if err := os.WriteFile(path, b[:len(b)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	s3 := New(dir)
	s3.LoadCache()
	if len(s3.Users) != 0 || s3.CustomEmoji.Len() != 0 {
		t.Fatalf("a file cut short loaded %d users and %d emoji", len(s3.Users), s3.CustomEmoji.Len())
	}
}

// meta.json keeps the viewer and the MaxSavedUsers users fetched most
// recently, with when they were fetched (Slack keeps no directory between
// starts; anyone else is fetched again when needed).
func testSaveCacheKeepsRecentUsers(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	s.Self = slack.User{ID: "U0SELF"}
	var us []slack.User
	for i := 0; i < MaxSavedUsers+500; i++ {
		us = append(us, slack.User{ID: fmt.Sprintf("U%05d", i)})
	}
	us = append(us, slack.User{ID: "U0SELF"})
	s.PutUsers(us)
	s.mu.Lock()
	for i := 0; i < MaxSavedUsers+500; i++ {
		s.userSeen[fmt.Sprintf("U%05d", i)] = int64(1762000000 + i) // the higher, the more recent
	}
	s.userSeen["U0SELF"] = 1 // the viewer stays however old
	s.mu.Unlock()
	if err := s.SaveCache(); err != nil {
		t.Fatal(err)
	}
	s2 := New(dir)
	s2.LoadCache()
	if len(s2.Users) != MaxSavedUsers {
		t.Fatalf("restored %d users, want %d", len(s2.Users), MaxSavedUsers)
	}
	if s2.Users["U0SELF"] == nil {
		t.Error("the viewer wasn't saved")
	}
	newest := fmt.Sprintf("U%05d", MaxSavedUsers+499)
	if s2.Users[newest] == nil || s2.Users["U00000"] != nil {
		t.Errorf("kept the oldest instead of the newest: newest %v, oldest %v", s2.Users[newest] != nil, s2.Users["U00000"] != nil)
	}
	if s2.userSeen[newest] != int64(1762000000+MaxSavedUsers+499) {
		t.Errorf("the fetch time came back as %d", s2.userSeen[newest])
	}
}

func testAccountDirAndDrop(t *testing.T) {
	root := t.TempDir()
	dir := AccountDir(root, "T0FAKE", "U0SELF")
	if want := filepath.Join(root, "v1", "T0FAKE-U0SELF"); dir != want {
		t.Fatalf("AccountDir = %s, want %s", dir, want)
	}
	if d := AccountDir(root, "../../etc", ""); filepath.Dir(filepath.Dir(d)) != root {
		t.Fatalf("AccountDir left the root: %s", d)
	}
	s := New(dir)
	s.PutUsers([]slack.User{{ID: "U0SELF", Name: "me"}})
	if err := s.SaveCache(); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(filepath.Join(dir, "meta.json"))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("meta.json: %v mode %v, want 0600", err, fi)
		}
	}
	// alpha.28's boot snapshot goes
	for _, n := range []string{"boot.json", "history.json"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	RemoveBootFiles(dir)
	if _, err := os.Stat(filepath.Join(dir, "boot.json")); !os.IsNotExist(err) {
		t.Errorf("boot.json survived RemoveBootFiles: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "history.json")); err != nil {
		t.Errorf("history.json should survive RemoveBootFiles: %v", err)
	}
	// sign-out: everything goes and nothing comes back
	_ = os.MkdirAll(filepath.Join(dir, "img", "ab"), 0o700)
	_ = os.WriteFile(filepath.Join(dir, "img", "ab", "x"), []byte("png"), 0o600)
	s.DropDisk()
	s.PutUsers([]slack.User{{ID: "U2", Name: "later"}})
	_ = s.SaveCache()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		es, _ := os.ReadDir(dir)
		t.Fatalf("the account dir survived sign-out: %v %v", err, es)
	}
}

func testPurgeOldVersions(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"v0/T-U", "v1/T-U", "vX", "other"} {
		_ = os.MkdirAll(filepath.Join(root, d), 0o700)
	}
	PurgeOldVersions(root)
	for d, want := range map[string]bool{"v0": false, "v1": true, "vX": true, "other": true} {
		_, err := os.Stat(filepath.Join(root, d))
		if (err == nil) != want {
			t.Errorf("%s exists=%v, want %v", d, err == nil, want)
		}
	}
}

// The journal keeps what changed after a fetch went out: a mark survives
// an older counts answer, a channel left isn't put back by an older list
// (and one joined again isn't dropped), and a section list newer than an
// answer stays.
func testJournalKeepsNewerChanges(t *testing.T) {
	s := New("")
	s.SetCounts(&slack.Counts{Channels: []slack.CountEntry{
		{ID: "C1", LastRead: "1.0", Latest: "5.0", HasUnreads: true, MentionCount: 2},
		{ID: "C2", LastRead: "1.0", Latest: "5.0", HasUnreads: true},
	}})
	since := s.Seq()
	s.MarkRead("C1", "5.0") // while the answer below was out
	kept := s.SetCountsSince(&slack.Counts{Channels: []slack.CountEntry{
		{ID: "C1", LastRead: "1.0", Latest: "5.0", HasUnreads: true, MentionCount: 2},
		{ID: "C2", LastRead: "5.0", Latest: "5.0"},
	}}, since)
	if e, _ := s.Count("C1"); kept != 1 || e.HasUnreads || e.MentionCount != 0 {
		t.Errorf("the mark: kept %d, C1 %+v", kept, e)
	}
	if e, _ := s.Count("C2"); e.HasUnreads {
		t.Errorf("C2 should take the answer: %+v", e)
	}
	if !s.CountChangedSince("C1", since) || s.CountChangedSince("C1", s.Seq()) || s.CountChangedSince("C2", since) {
		t.Error("CountChangedSince")
	}

	// Only a new message while the answer was out: Slack's cursor and
	// mention count win (it counts mentions below a partial mark the
	// client can't), and the newer message stays unread.
	s.SetCounts(&slack.Counts{Channels: []slack.CountEntry{{ID: "C7", LastRead: "3.0", Latest: "5.0", HasUnreads: true}}})
	since = s.Seq()
	s.NoteMessage("C7", &slack.Message{TS: "6.0", User: "U2"}, false)
	if n := s.SetCountsSince(&slack.Counts{Channels: []slack.CountEntry{{ID: "C7", LastRead: "3.0", Latest: "5.0", HasUnreads: true, MentionCount: 2}}}, since); n != 1 {
		t.Errorf("merged %d, want 1", n)
	}
	if e, _ := s.Count("C7"); e.MentionCount != 2 || !e.HasUnreads || e.Latest != "6.0" || e.LastRead != "3.0" {
		t.Errorf("a message during the call: %+v, want Slack's 2 mentions, the newer latest, unread", e)
	}
	// a message the answer already counted: the answer whole
	since = s.Seq()
	s.NoteMessage("C7", &slack.Message{TS: "7.0", User: "U2"}, false)
	s.SetCountsSince(&slack.Counts{Channels: []slack.CountEntry{{ID: "C7", LastRead: "7.0", Latest: "7.0"}}}, since)
	if e, _ := s.Count("C7"); e.HasUnreads || e.MentionCount != 0 {
		t.Errorf("an answer that saw the message: %+v", e)
	}

	s.PutConv(slack.Conversation{ID: "C3", Name: "three", IsChannel: true})
	s.PutConv(slack.Conversation{ID: "C4", Name: "four", IsChannel: true})
	since = s.Seq()
	s.DropConv("C3")                                                               // left meanwhile
	s.PutConvLocal(slack.Conversation{ID: "C4", Name: "renamed", IsChannel: true}) // renamed meanwhile
	list := []slack.Conversation{{ID: "C3", Name: "three", IsChannel: true}, {ID: "C4", Name: "four", IsChannel: true}, {ID: "C5", IsChannel: true}}
	if n := s.PutConvsSince(list, since); n != 2 {
		t.Errorf("PutConvsSince skipped %d, want 2", n)
	}
	if _, ok := s.Conv("C3"); ok {
		t.Error("an older list put C3 back")
	}
	if c, _ := s.Conv("C4"); c.Name != "renamed" {
		t.Errorf("an older list undid C4's rename: %q", c.Name)
	}
	if _, ok := s.Conv("C5"); !ok {
		t.Error("C5 wasn't installed")
	}
	added := map[string]*slack.Conversation{"C4": nil, "C6": nil}
	s.PutConv(slack.Conversation{ID: "C6", IsChannel: true})
	if n := s.DropBootConvs(added, []slack.Conversation{{ID: "C5"}}, since); n != 1 {
		t.Errorf("DropBootConvs dropped %d, want 1 (C6; C4 changed here)", n)
	}

	s.SetSections([]slack.Section{{ID: "S1"}})
	since = s.Seq()
	s.SetSections([]slack.Section{{ID: "S1"}, {ID: "S2"}}) // a move's refresh, newer
	if s.SetSectionsSince([]slack.Section{{ID: "S1"}}, since) || len(s.Sections) != 2 {
		t.Errorf("an older section list replaced a newer one: %v", s.Sections)
	}
	if !s.SetSectionsSince([]slack.Section{{ID: "S3"}}, s.Seq()) || s.Sections[0].ID != "S3" {
		t.Error("a list newer than every change wasn't installed")
	}
}

// A mark made before the warm install (the restored channel, under the
// boot cover) keeps its own count, and every other cached count still
// installs: they used to be dropped whole.
func testInstallBootDataMergesCounts(t *testing.T) {
	s := New("")
	s.MarkRead("C1", "9.0")
	added := s.InstallBootData(&BootData{
		Convs:         []slack.Conversation{{ID: "C1", IsChannel: true}, {ID: "C2", IsChannel: true}},
		Counts:        []slack.CountEntry{{ID: "C1", LastRead: "1.0", Latest: "9.0", HasUnreads: true}, {ID: "C2", LastRead: "1.0", Latest: "9.0", HasUnreads: true, MentionCount: 3}},
		ThreadsUnread: true, ThreadMentions: 2,
	})
	if len(added) != 2 {
		t.Errorf("added %d conversations", len(added))
	}
	if e, _ := s.Count("C1"); e.HasUnreads || e.LastRead != "9.0" {
		t.Errorf("the mark lost to the boot data: %+v", e)
	}
	if e, _ := s.Count("C2"); !e.HasUnreads || e.MentionCount != 3 {
		t.Errorf("C2's cached count wasn't installed: %+v", e)
	}
	if !s.ThreadsUnread || s.ThreadMentions != 2 {
		t.Error("the cached thread state wasn't installed")
	}
	s.SetCounts(&slack.Counts{})
	s.InstallBootData(&BootData{ThreadsUnread: true, ThreadMentions: 5})
	if s.ThreadMentions == 5 {
		t.Error("the boot data's thread state replaced client.counts'")
	}
}

// Sign-out deletes the warm boot's files at once, before the rest, and
// leaves the signed-out mark until DropDisk finishes; a start finishes a
// sign-out the process didn't live through and drops other accounts' warm
// files (SweepAccounts).
func TestSignOutAndSweep(t *testing.T) {
	root := t.TempDir()
	acct := func(name string) string { return AccountDir(root, name, "U1") }
	write := func(dir string, names ...string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, "img"), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }

	a := acct("TA")
	write(a, "meta.json", BootDataFile, HeadersFile)
	s := New(a)
	s.SignOutNow()
	if exists(filepath.Join(a, BootDataFile)) || exists(filepath.Join(a, HeadersFile)) {
		t.Error("SignOutNow left a warm boot file")
	}
	if !exists(filepath.Join(a, SignedOutMark)) || !exists(filepath.Join(a, "meta.json")) {
		t.Error("SignOutNow should leave the mark and the rest (DropDisk's)")
	}
	if err := s.WriteFile(BootDataFile, []byte("{}")); err == nil || exists(filepath.Join(a, BootDataFile)) {
		t.Error("a write after sign-out")
	}
	s.DropDisk()
	if exists(a) {
		t.Error("DropDisk left the account directory")
	}

	keep, other, quit := acct("TK"), acct("TO"), acct("TQ")
	write(keep, "meta.json", BootDataFile, HeadersFile, SignedOutMark) // signed out, then the same account signed in again
	write(other, "meta.json", BootDataFile, HeadersFile)               // the account switcher's saved account
	write(quit, "meta.json", BootDataFile, SignedOutMark)              // signed out, then the process ended
	SweepAccounts(root, keep)
	if !exists(filepath.Join(keep, BootDataFile)) || !exists(filepath.Join(keep, HeadersFile)) || !exists(filepath.Join(keep, "meta.json")) {
		t.Error("the signed-in account's directory lost files")
	}
	if exists(filepath.Join(keep, SignedOutMark)) {
		t.Error("the signed-in account's stale mark stayed")
	}
	if !exists(filepath.Join(other, BootDataFile)) || !exists(filepath.Join(other, HeadersFile)) || !exists(filepath.Join(other, "meta.json")) {
		t.Error("another signed-in account lost its warm boot files")
	}
	if exists(filepath.Join(quit, "meta.json")) || exists(filepath.Join(quit, SignedOutMark)) {
		t.Error("an interrupted sign-out wasn't finished")
	}
	es, _ := os.ReadDir(filepath.Join(root, "v1"))
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	if !slices.Contains(names, filepath.Base(keep)) || slices.Contains(names, filepath.Base(quit)) {
		t.Errorf("v1 after the sweep: %v", names)
	}
}

// A session that ended deletes the warm boot's files, and a save already
// past its own checks doesn't write them again (the flag WriteFile reads
// under its lock); other cache files still save. ClearSignedOut takes a
// stale mark away.
func TestWarmFilesGoneForGood(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	for _, n := range []string{BootDataFile, HeadersFile} {
		if err := s.WriteFile(n, []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	s.RemoveWarmFiles()
	for _, n := range []string{BootDataFile, HeadersFile} {
		if _, err := os.Stat(filepath.Join(dir, n)); !os.IsNotExist(err) {
			t.Errorf("%s still there", n)
		}
		if err := s.WriteFile(n, []byte("{}")); err == nil {
			t.Errorf("%s written after RemoveWarmFiles", n)
		}
	}
	if err := s.WriteFile("channel_managers.json", []byte("{}")); err != nil {
		t.Errorf("another file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, SignedOutMark), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.ClearSignedOut()
	if _, err := os.Stat(filepath.Join(dir, SignedOutMark)); !os.IsNotExist(err) {
		t.Error("ClearSignedOut left the mark")
	}
}

// msgs are n synthetic messages of ch, one a minute up to base.
func evictMsgs(ch string, n int, base int64) []slack.Message {
	out := make([]slack.Message, n)
	for i := range out {
		out[i] = slack.Message{TS: fmt.Sprintf("%d.000100", base-int64(n-i)*60), User: "U1", Text: "synthetic text"}
	}
	return out
}

func evictInput(now time.Time, lastRead map[string]string) EvictInput {
	return EvictInput{Now: now, Accessed: map[string]time.Time{}, Keep: map[string]bool{}, Pending: map[string]bool{},
		Conv:     func(ch string) (bool, bool) { return ch != "Cunknown", ch != "Cpreview" },
		WholeOK:  func(ch string) bool { return ch != "Cmention" },
		LastRead: func(ch string) string { return lastRead[ch] },
	}
}

// Slack's message cache budget (evict.go): nothing goes while fewer than
// cacheSizeMaximum messages may be evicted.
func testEvictUnderBudget(t *testing.T) {
	s := New("")
	base := int64(1762500000)
	s.SetLatest("C1", evictMsgs("C1", EvictMaximum-1, base), true)
	in := evictInput(time.Now(), map[string]string{"C1": fmt.Sprintf("%d.000100", base)})
	if out := s.EvictMessages(in); out != nil {
		t.Fatalf("evicted %v under the budget", out)
	}
	if n := len(s.Timeline("C1").Msgs); n != EvictMaximum-1 {
		t.Fatalf("C1 has %d messages, want %d", n, EvictMaximum-1)
	}
}

// Over the budget the oldest read messages go first, down to
// cacheSizeTarget; unread, pending and on-screen messages stay, a channel
// the viewer isn't in loses everything first-in-order, and a quiet
// channel not read for an hour starts over whole.
func testEvictToTarget(t *testing.T) {
	s := New("")
	now := time.Unix(1762600000, 0)
	base := now.Unix() - 3600*24
	// C1: 2,500 messages, the newest 100 unread, read 30 min ago
	s.SetLatest("C1", evictMsgs("C1", 2500, base), true)
	// C2: 1,500 read messages, read 2 h ago, with a mention waiting
	// (not reset whole: Cmention is the one WholeOK refuses)
	s.SetLatest("Cmention", evictMsgs("Cmention", 1500, base-100000), true)
	// Cquiet: 400 read messages, not read for 3 h: reset whole
	s.SetLatest("Cquiet", evictMsgs("Cquiet", 400, base-200000), true)
	// a preview (not a member): everything may go
	s.SetLatest("Cpreview", evictMsgs("Cpreview", 300, base-300000), true)
	// on screen: untouched whatever its size
	s.SetLatest("Copen", evictMsgs("Copen", 1200, base-400000), true)
	// unknown conversation: Slack skips it
	s.SetLatest("Cunknown", evictMsgs("Cunknown", 50, base-500000), true)
	// a pending send in C1's read part never goes
	c1 := s.Timeline("C1").Msgs
	s.Mutate("C1", c1[5].TS, func(m *slack.Message) { m.ClientMsgID = "pend-1" })

	lastRead := map[string]string{"C1": c1[2399].TS, "Cmention": fmt.Sprintf("%d.000100", base), "Cquiet": fmt.Sprintf("%d.000100", base),
		"Copen": fmt.Sprintf("%d.000100", base)}
	in := evictInput(now, lastRead)
	in.Accessed["C1"] = now.Add(-30 * time.Minute)
	in.Accessed["Cmention"] = now.Add(-2 * time.Hour)
	in.Accessed["Cquiet"] = now.Add(-3 * time.Hour)
	in.Keep["Copen"] = true
	in.Pending["pend-1"] = true
	out := s.EvictMessages(in)
	got := map[string]Evicted{}
	for _, e := range out {
		got[e.Channel] = e
	}
	if !got["Cquiet"].Whole || s.Timeline("Cquiet") != nil {
		t.Errorf("Cquiet wasn't reset whole: %+v", got["Cquiet"])
	}
	if !got["Cpreview"].Whole || s.Timeline("Cpreview") != nil {
		t.Errorf("the preview kept messages: %+v", got["Cpreview"])
	}
	if _, ok := got["Copen"]; ok || len(s.Timeline("Copen").Msgs) != 1200 {
		t.Errorf("the open conversation lost messages")
	}
	if _, ok := got["Cunknown"]; ok || len(s.Timeline("Cunknown").Msgs) != 50 {
		t.Errorf("the unknown conversation lost messages")
	}
	// what's left that may be evicted is cacheSizeTarget messages at most
	kept := 0
	c1 = s.Timeline("C1").Msgs
	for _, m := range c1 {
		if !TSLess(lastRead["C1"], m.TS) && m.ClientMsgID != "pend-1" {
			kept++
		}
	}
	if cm := s.Timeline("Cmention"); cm != nil {
		kept += len(cm.Msgs)
	}
	if kept > EvictTarget {
		t.Errorf("%d evictable messages kept, target %d", kept, EvictTarget)
	}
	unread, pending := 0, false
	for _, m := range c1 {
		if TSLess(lastRead["C1"], m.TS) {
			unread++
		}
		pending = pending || m.ClientMsgID == "pend-1"
	}
	if unread != 100 {
		t.Errorf("C1 kept %d unread messages, want all 100", unread)
	}
	if !pending {
		t.Error("the pending send went")
	}
	// C1 was read 30 min ago: its messages sort by that access, after
	// Cmention's (ts order, older): Cmention goes before C1 does
	if cm := s.Timeline("Cmention"); cm != nil && len(cm.Msgs) > 0 && len(c1) < 2500-1 {
		t.Errorf("C1 lost messages while Cmention, older and unread for 2 h, kept %d", len(cm.Msgs))
	}
	if !s.Timeline("C1").HasMore {
		t.Error("a trimmed timeline must say older messages exist")
	}
}
