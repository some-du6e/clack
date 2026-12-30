package store

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/slack"
)

func membersStore(n int) *Store {
	s := New("")
	s.Self.ID = "USELF"
	us := []slack.User{{ID: "USELF", Name: "me"}}
	for i := range n - 1 {
		us = append(us, slack.User{ID: fmt.Sprintf("U%07d", i), Name: fmt.Sprintf("u%d", i)})
	}
	s.PutUsers(us)
	return s
}

// Slack's members CacheManager does nothing while the store holds fewer
// than cacheSizeMaximum (700) members.
func TestMembersUnderMaximum(t *testing.T) {
	s := membersStore(MembersMaximum - 1)
	if out := s.EvictMembers(); out != nil {
		t.Fatalf("evicted %d under the maximum", len(out))
	}
	if n, _ := s.MembersStats(); n != MembersMaximum-1 {
		t.Fatalf("%d members left", n)
	}
}

// At the maximum it keeps cacheSizeTarget (500): the viewer always
// (is_self sorts last), then whoever lookups found most recently;
// members never found since they were stored go first, the earliest
// stored first. An evicted member is asked for again at its next lookup.
func TestMembersEvictionOrder(t *testing.T) {
	s := membersStore(1000)
	// the store got them in order: never-found ones go oldest first
	s.mu.Lock()
	for i := range 999 {
		s.userSeen[fmt.Sprintf("U%07d", i)] = int64(1000 + i)
	}
	s.mu.Unlock()
	// 600 found, U0000000 first and U0000599 last
	for i := range 600 {
		id := fmt.Sprintf("U%07d", i)
		if _, ok := s.User(id); !ok {
			t.Fatalf("%s missing", id)
		}
		s.mu.RLock()
		s.members.access[id].Store(int64(5000 + i))
		s.mu.RUnlock()
	}
	s.TakeMissingUsers()
	out := s.EvictMembers()
	if len(out) != 500 {
		t.Fatalf("evicted %d, want 500", len(out))
	}
	if n, _ := s.MembersStats(); n != MembersTarget {
		t.Fatalf("%d left, want %d", n, MembersTarget)
	}
	if _, ok := s.RawUser("USELF"); !ok {
		t.Fatal("the viewer was evicted")
	}
	// kept: the 499 found last (U0000101..U0000599); gone: every
	// never-found one and the 101 found first
	for i := range 999 {
		id := fmt.Sprintf("U%07d", i)
		_, kept := s.RawUser(id)
		if want := i >= 101 && i < 600; kept != want {
			t.Fatalf("%s kept=%v, want %v", id, kept, want)
		}
	}
	if !slices.Contains(out, "U0000600") || !slices.Contains(out, "U0000100") {
		t.Errorf("evicted %v…", out[:5])
	}
	// forget: no lastAccess left for them, and a lookup asks again
	if !s.MemberAccessed("U0000100").IsZero() {
		t.Error("an evicted member's lastAccess stayed")
	}
	if _, ok := s.User("U0000100"); ok {
		t.Fatal("an evicted member was found")
	}
	if got := s.TakeMissingUsers(); !slices.Equal(got, []string{"U0000100"}) {
		t.Fatalf("missing after the lookup: %v", got)
	}
	// the meta.json save sees the kept ones only
	if s.UserCount() != MembersTarget {
		t.Errorf("UserCount %d", s.UserCount())
	}
}

// Ids users/info didn't return are non-existent members: lookups find
// nothing without asking again, ensureMembersArePresent counts them as
// known, and they count, sort and go like members.
func TestMembersNonexistent(t *testing.T) {
	s := membersStore(10)
	if _, ok := s.User("UGONE001"); ok {
		t.Fatal("found an unknown id")
	}
	if got := s.TakeMissingUsers(); !slices.Equal(got, []string{"UGONE001"}) {
		t.Fatalf("missing %v", got)
	}
	s.PutNonexistent([]string{"UGONE001", "U0000001"}) // a stored member stays one
	if !s.Nonexistent("UGONE001") || s.Nonexistent("U0000001") {
		t.Fatal("non-existent marks")
	}
	if _, ok := s.User("UGONE001"); ok {
		t.Fatal("a non-existent member was found")
	}
	s.ForgetMissing('u', "UGONE001") // even when asking is allowed again
	if _, ok := s.User("UGONE001"); ok {
		t.Fatal("found")
	}
	if got := s.TakeMissingUsers(); len(got) != 0 {
		t.Fatalf("a non-existent member was asked for again: %v", got)
	}
	if m := s.MissingUsers([]string{"UGONE001", "UNEW0001"}); !slices.Equal(m, []string{"UNEW0001"}) {
		t.Errorf("MissingUsers %v", m)
	}
	if _, gone := s.MembersStats(); gone != 1 {
		t.Errorf("%d non-existent", gone)
	}
	// stored after all: a member again
	s.PutUsers([]slack.User{{ID: "UGONE001", Name: "back"}})
	if s.Nonexistent("UGONE001") {
		t.Error("still non-existent once stored")
	}
	// evicted like the rest (the debug sizes: keep the viewer only)
	s.PutNonexistent([]string{"UGONE002"})
	s.SetMembersSizeForDebug(1, 1)
	out := s.EvictMembers()
	s.SetMembersSizeForDebug(-1, -1)
	if !slices.Contains(out, "UGONE002") || s.Nonexistent("UGONE002") {
		t.Errorf("non-existent id not evicted: %v", out)
	}
	if n, gone := s.MembersStats(); n != 1 || gone != 0 {
		t.Errorf("left %d members, %d non-existent", n, gone)
	}
	if _, ok := s.RawUser("USELF"); !ok {
		t.Error("the viewer was evicted")
	}
}

// maybeScheduleEviction: due once the jittered interval (an hour ±20%)
// has passed since the last check, and only while online; the pass sets
// the last check to now.
func TestMembersPassSchedule(t *testing.T) {
	old := membersJitter
	membersJitter = func() float64 { return 0.2 }
	t.Cleanup(func() { membersJitter = old })
	s := membersStore(800)
	due := s.MembersDue()
	if s.members.interval != int64(72*time.Minute/time.Millisecond) {
		t.Fatalf("interval %d ms, want 72 min", s.members.interval)
	}
	s.User("USELF")
	select {
	case <-due:
		t.Fatal("due at once")
	default:
	}
	online := false
	s.SetMembersOnline(func() bool { return online })
	s.members.lastCheck.Store(time.Now().Add(-73 * time.Minute).UnixMilli())
	s.User("USELF")
	select {
	case <-due:
		t.Fatal("scheduled while offline")
	default:
	}
	online = true
	s.User("U0000001")
	select {
	case <-due:
	default:
		t.Fatal("not scheduled once due")
	}
	s.User("U0000002") // one pass at a time
	select {
	case <-due:
		t.Fatal("scheduled twice")
	default:
	}
	now := time.Now()
	out := s.RunMembersPass(now)
	if len(out) != 300 {
		t.Fatalf("pass evicted %d, want 300", len(out))
	}
	if s.members.lastCheck.Load() != now.UnixMilli() || s.members.scheduled.Load() {
		t.Fatal("the pass didn't reset the schedule")
	}
	s.User("USELF")
	select {
	case <-due:
		t.Fatal("due again right after a pass")
	default:
	}
}

// TestMemberDeletedStates: MemberDeleted (richtext's MemberStater, a
// share_shortcut card's bot) tells the three states Slack's
// getMemberById gives a card apart: a member loaded (deleted or not), one
// users.info didn't find (the non-existent member: known, not deleted),
// and one still being fetched (unknown).
func TestMemberDeletedStates(t *testing.T) {
	s := New("")
	s.PutUsers([]slack.User{{ID: "U0BOT00001", Name: "bot"}, {ID: "U0BOTDELE1", Name: "gone", Deleted: true}})
	s.PutNonexistent([]string{"U0GONE0001"})
	for _, c := range []struct {
		id             string
		deleted, known bool
	}{
		{"U0BOT00001", false, true},
		{"U0BOTDELE1", true, true},
		{"U0GONE0001", false, true},
		{"U0BOT00009", false, false},
	} {
		if d, k := s.MemberDeleted(c.id); d != c.deleted || k != c.known {
			t.Errorf("%s: deleted %v known %v, want %v %v", c.id, d, k, c.deleted, c.known)
		}
	}
}

// MemberName is Slack's getPrefCompliantMemberName (client-boot vUCu):
// the display name, the real name under display_real_names or without a
// display name, never the username, nothing trimmed (a lone zero-width
// space real name stays one), and "Name hidden" for someone in
// hidden_users. Synthetic users.
func TestMemberName(t *testing.T) {
	const zwsp = "​"
	s := New("")
	s.PutUsers([]slack.User{
		{ID: "U1", Name: "handle1", RealName: zwsp, Profile: slack.Profile{DisplayName: "kay", RealName: zwsp, Image72: "https://avatars.test/U1-72.png"}},
		{ID: "U2", Name: "handle2", RealName: "Robin Example", Profile: slack.Profile{RealName: "Robin Example"}},
		{ID: "U3", Name: "handle3", RealName: "Sam Legacy"},
		{ID: "U4", Name: "handle4"},
	})
	want := func(id, name string) {
		t.Helper()
		got, ok := s.MemberName(id)
		if !ok || got != name {
			t.Errorf("%s: %q (known %v), want %q", id, got, ok, name)
		}
	}
	want("U1", "kay")
	want("U2", "Robin Example")
	want("U3", "Sam Legacy") // getMemberRealName falls back to the top-level real_name
	want("U4", "")           // no username fallback (DisplayName has one)
	if DisplayName(s.Users["U4"]) != "handle4" {
		t.Error("control: DisplayName falls back to the username")
	}
	if _, ok := s.MemberName("U404"); ok {
		t.Error("an unknown member reported as known")
	}

	s.SetPrefs(Prefs{DisplayRealNames: true}, nil)
	want("U1", zwsp)
	want("U2", "Robin Example")

	s.SetPrefs(Prefs{}, nil)
	s.SetRawPrefs(map[string]json.RawMessage{"hidden_users": json.RawMessage(`"U9,U2"`)})
	want("U2", "Name hidden")
	want("U1", "kay")

	if got := s.MemberAvatar("U1"); got != "https://avatars.test/U1-72.png" {
		t.Errorf("avatar %q, want the 72px picture message rows draw", got)
	}
	if got := s.MemberAvatar("U404"); got != "" {
		t.Errorf("unknown member's avatar %q", got)
	}
}

// Synthetic fixtures only.

// What a contact card reads about its member: their name and the
// viewer's team for a member of it, the loading bar's team for an
// external one; canInteract from is_stranger; canUserShareContactById's
// rules (not the viewer, an active member, a viewer who isn't a guest,
// and the member's who_can_share_contact_card); unknown and non-existent
// members not at all.
func TestContactMember(t *testing.T) {
	s := New("")
	s.Self = slack.User{ID: "U0SELF", TeamID: "T1"}
	s.TeamID, s.TeamName = "T1", "Fake Club"
	s.PutUsers([]slack.User{
		{ID: "U0SELF", TeamID: "T1", Name: "me"},
		{ID: "U0MEMBER", TeamID: "T1", Name: "robin", RealName: "Robin Example"},
		{ID: "U0XEVERY", TeamID: "T2", Name: "sam", IsStranger: true, WhoCanShareContactCard: "EVERYONE"},
		{ID: "U0XTEAM", TeamID: "T2", Name: "kim", WhoCanShareContactCard: "TEAM_MEMBERS"},
		{ID: "U0NOONE", TeamID: "T1", Name: "lee", WhoCanShareContactCard: "NO_ONE"},
		{ID: "U0BOT", TeamID: "T1", Name: "bot", IsBot: true},
		{ID: "U0GUEST", TeamID: "T1", Name: "guest", IsRestricted: true},
		{ID: "U0PROF", TeamID: "T1", Name: "prof", IsProfileOnlyUser: true},
		{ID: "U0GONE", TeamID: "T1", Name: "gone", Deleted: true},
	})
	s.PutNonexistent([]string{"U0NOSUCH"})
	for _, c := range []struct {
		id                           string
		team                         string
		teamUnknown, interact, share bool
		profileOnly, deleted         bool
	}{
		{"U0SELF", "Fake Club", false, true, false, false, false},
		{"U0MEMBER", "Fake Club", false, true, true, false, false},
		{"U0XEVERY", "", true, false, true, false, false},
		{"U0XTEAM", "", true, true, false, false, false},
		{"U0NOONE", "Fake Club", false, true, false, false, false},
		{"U0BOT", "Fake Club", false, true, false, false, false},
		{"U0GUEST", "Fake Club", false, true, false, false, false},
		{"U0PROF", "Fake Club", false, true, true, true, false},
		{"U0GONE", "Fake Club", false, true, false, false, true},
	} {
		m, ok := s.ContactMember(c.id)
		if !ok {
			t.Errorf("%s: unknown", c.id)
			continue
		}
		if m.Team != c.team || m.TeamUnknown != c.teamUnknown || m.CanInteract != c.interact || m.CanShare != c.share || m.ProfileOnly != c.profileOnly || m.Deleted != c.deleted {
			t.Errorf("%s: %+v, want team %q (unknown %v), interact %v, share %v, profile only %v, deleted %v", c.id, m, c.team, c.teamUnknown, c.interact, c.share, c.profileOnly, c.deleted)
		}
	}
	if m, _ := s.ContactMember("U0MEMBER"); m.Name == "" || m.Avatar == "" {
		t.Errorf("the member's name %q and avatar %q", m.Name, m.Avatar)
	}
	// a guest viewer shares nobody's contact
	s.Self.IsRestricted = true
	if m, _ := s.ContactMember("U0MEMBER"); m.CanShare {
		t.Errorf("a guest viewer may share contacts")
	}
	for _, id := range []string{"U0NOSUCH", "U0NEVERSEEN"} {
		if _, ok := s.ContactMember(id); ok {
			t.Errorf("%s: known", id)
		}
	}
}

// MergeUsergroup is upsertEntity: the answer's fields over the stored
// group, the rest kept.
func TestMergeUsergroupKeepsMissing(t *testing.T) {
	s := New("")
	s.PutUsergroup(slack.Usergroup{ID: "S1", Handle: "admins", Name: "Admins", TeamID: "T1", AutoType: "admin", IsSection: true, DateUpdate: 7})
	g := s.MergeUsergroup("S1", func(g *slack.Usergroup) { g.Name, g.UserCount = "Team admins", 3 })
	if g.TeamID != "T1" || g.AutoType != "admin" || !g.IsSection || g.DateUpdate != 7 || g.Name != "Team admins" || g.Handle != "admins" {
		t.Errorf("merged %+v", g)
	}
	if s.Groups[0] != g {
		t.Errorf("stored %+v, want %+v", s.Groups[0], g)
	}
	n := s.MergeUsergroup("S2", func(g *slack.Usergroup) { g.Handle = "new" })
	if n.ID != "S2" || len(s.Groups) != 2 || s.UsergroupName("S2") != "new" {
		t.Errorf("a new group: %+v, %d stored", n, len(s.Groups))
	}
}

// The feature answer survives a restart (meta.json "features").
func TestFeatureAccessRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	if _, ok := s.CachedFeatureAccess("user_groups__manage"); ok {
		t.Fatal("a new store has a feature answer")
	}
	s.SetFeatureAccess(map[string]bool{"user_groups__manage": true, "huddle__start": false})
	if err := s.SaveCache(); err != nil {
		t.Fatal(err)
	}
	s2 := New(dir)
	rest := s2.LoadCacheBase() // read before the first frame
	if on, ok := s2.CachedFeatureAccess("user_groups__manage"); !ok || !on {
		t.Errorf("after a restart: %v %v", on, ok)
	}
	rest()
	if on, ok := s2.CachedFeatureAccess("huddle__start"); !ok || on {
		t.Errorf("huddle__start: %v %v", on, ok)
	}
}
