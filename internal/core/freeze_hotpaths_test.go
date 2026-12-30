package core

import (
	"encoding/json"
	"reflect"
	"sync"
	"testing"

	"github.com/some-du6e/clack/internal/slack"
)

// Synthetic fixtures only.

func TestSectionsNowMatchesSnapshotAndSkipsFullBuild(t *testing.T) {
	a, _ := testApp(t)
	a.S.Lock()
	a.S.Self = slack.User{ID: "U1", Name: "alice"}
	a.S.Unlock()
	a.S.PutUsers([]slack.User{
		{ID: "U1", Name: "alice", RealName: "Alice One"},
		{ID: "U2", Name: "bob2", RealName: "Bob 2"},
		{ID: "U3", Name: "bob10", RealName: "Bob 10"},
	})
	for _, c := range []slack.Conversation{
		{ID: "C1", Name: "general", IsChannel: true, IsMember: true},
		{ID: "C2", Name: "random", IsChannel: true, IsMember: true},
		{ID: "G1", Name: "mpdm-alice--bob2--bob10-1", IsMPIM: true, IsOpen: true, Members: []string{"U1", "U3", "U2"}},
	} {
		a.S.PutConv(c)
	}
	s1 := slack.Section{ID: "L1", Type: "standard", Name: "Channels"}
	s1.ChannelIDsPage.ChannelIDs = []string{"C1", "C2"}
	s2 := slack.Section{ID: "L2", Type: "direct_messages", Name: "Direct messages"}
	s2.ChannelIDsPage.ChannelIDs = []string{"G1"}
	a.S.SetSections([]slack.Section{s1, s2})

	buildsBefore := a.SnapshotBuilds()
	gotCold := a.SectionsNow()
	if a.SnapshotBuilds() != buildsBefore {
		t.Fatalf("cold SectionsNow() bumped SnapshotBuilds from %d to %d", buildsBefore, a.SnapshotBuilds())
	}

	snap := a.RecentSnapshot()
	if !reflect.DeepEqual(gotCold, snap.Sections) {
		t.Fatalf("cold SectionsNow() = %+v, want %+v", gotCold, snap.Sections)
	}

	buildsWarm := a.SnapshotBuilds()
	gotWarm := a.SectionsNow()
	if a.SnapshotBuilds() != buildsWarm {
		t.Fatalf("warm SectionsNow() bumped SnapshotBuilds from %d to %d", buildsWarm, a.SnapshotBuilds())
	}
	if !reflect.DeepEqual(gotWarm, snap.Sections) {
		t.Fatalf("warm SectionsNow() = %+v, want %+v", gotWarm, snap.Sections)
	}
}

func TestFilterNamesMPIMCollationAndConcurrentWriter(t *testing.T) {
	a, _ := testApp(t)
	a.S.Lock()
	a.S.Self = slack.User{ID: "U1", Name: "alice"}
	a.S.Unlock()
	a.S.PutUsers([]slack.User{
		{ID: "U1", Name: "alice", RealName: "Alice"},
		{ID: "U2", Name: "user2", RealName: "User 2"},
		{ID: "U3", Name: "user10", RealName: "User 10"},
		{ID: "U4", Name: "user1", RealName: "User 1"},
	})
	for _, c := range []slack.Conversation{
		{ID: "G1", Name: "mpdm-group-open", IsMPIM: true, IsOpen: true, Members: []string{"U1", "U3", "U2", "U4"}},
		{ID: "G2", Name: "mpdm-group-closed", IsMPIM: true, IsOpen: false, Members: []string{"U1", "U3", "U2"}},
	} {
		a.S.PutConv(c)
	}
	s1 := slack.Section{ID: "L1", Type: "direct_messages", Name: "Direct messages"}
	s1.ChannelIDsPage.ChannelIDs = []string{"G1"}
	a.S.SetSections([]slack.Section{s1})
	a.mu.Lock()
	a.dms.known = true
	a.dms.open = map[string]bool{"G1": true, "G2": false}
	a.mu.Unlock()

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
				a.S.NoteAdded("1700000000.000100")
			}
		}
	}()

	var snap Snapshot
	for range 8 {
		snap = a.SnapshotNow()
	}
	close(done)
	wg.Wait()

	wantOpen := []string{"User 1", "User 2", "User 10"}
	if got := snap.FilterNames.Members["G1"]; !reflect.DeepEqual(got, wantOpen) {
		t.Fatalf("open MPIM members = %v, want %v", got, wantOpen)
	}
	if got := snap.FilterNames.Names["G1"]; got != "User 1,User 2,User 10" {
		t.Fatalf("open MPIM name = %q, want %q", got, "User 1,User 2,User 10")
	}
	wantClosed := []string{"User 2", "User 10"}
	if got := snap.FilterNames.ClosedMembers["G2"]; !reflect.DeepEqual(got, wantClosed) {
		t.Fatalf("closed MPIM members = %v, want %v", got, wantClosed)
	}
	if got := snap.FilterNames.ClosedNames["G2"]; got != "User 2,User 10" {
		t.Fatalf("closed MPIM name = %q, want %q", got, "User 2,User 10")
	}
}

func TestPrefHotpathsAndGlobalNotifyCache(t *testing.T) {
	a, _ := testApp(t)
	a.S.SetRawPrefs(map[string]json.RawMessage{
		"focus_mode_expiration_ts": json.RawMessage(`1700000123`),
		"neg_int":                  json.RawMessage(`-42`),
		"quoted_int":               json.RawMessage(`"9876"`),
		"float_int":                json.RawMessage(`12.9`),
		"bad_int":                  json.RawMessage(`"nope"`),
		"b_true":                   json.RawMessage(`true`),
		"b_false":                  json.RawMessage(`false`),
		"b_one":                    json.RawMessage(`1`),
		"b_zero":                   json.RawMessage(`0`),
		"b_str_true":               json.RawMessage(`"true"`),
		"b_str_false":              json.RawMessage(`"false"`),
		"b_str_empty":              json.RawMessage(`""`),
		"b_two":                    json.RawMessage(`2`),
		"s_plain":                  json.RawMessage(`"synthetic-value"`),
		"s_escaped":                json.RawMessage(`"line1\nline2"`),
		"s_obj":                    json.RawMessage(`{"k":"v"}`),
		"all_notifications_prefs":  json.RawMessage(`"{\"global\":{\"global_reminders_in_activity\":false,\"global_mpdm_desktop\":\"everything\"}}"`),
	})

	if got := a.PrefInt("focus_mode_expiration_ts", 0); got != 1700000123 {
		t.Fatalf("PrefInt = %d", got)
	}
	if got := a.PrefInt("neg_int", 0); got != -42 {
		t.Fatalf("PrefInt neg = %d", got)
	}
	if got := a.PrefInt("quoted_int", 0); got != 9876 {
		t.Fatalf("PrefInt quoted = %d", got)
	}
	if got := a.PrefInt("float_int", 0); got != 12 {
		t.Fatalf("PrefInt float = %d", got)
	}
	if got := a.PrefInt("bad_int", 7); got != 7 {
		t.Fatalf("PrefInt bad = %d", got)
	}
	if !a.PrefBool("b_true", false) || a.PrefBool("b_false", true) ||
		!a.PrefBool("b_one", false) || a.PrefBool("b_zero", true) ||
		!a.PrefBool("b_str_true", false) || a.PrefBool("b_str_false", true) ||
		a.PrefBool("b_str_empty", true) || !a.PrefBool("b_two", false) {
		t.Fatalf("PrefBool mismatch")
	}
	if got := a.PrefString("s_plain"); got != "synthetic-value" {
		t.Fatalf("PrefString plain = %q", got)
	}
	if got := a.PrefString("s_escaped"); got != "line1\nline2" {
		t.Fatalf("PrefString escaped = %q", got)
	}
	if got := a.PrefString("s_obj"); got != `{"k":"v"}` {
		t.Fatalf("PrefString obj = %q", got)
	}

	if a.GlobalNotifyBool("global_reminders_in_activity", true) {
		t.Fatalf("expected global_reminders_in_activity = false")
	}
	if got := a.GlobalNotifyString("global_mpdm_desktop"); got != "everything" {
		t.Fatalf("GlobalNotifyString = %q", got)
	}
	c1 := a.globalNotify.Load()
	if c1 == nil {
		t.Fatalf("expected globalNotify cache populated")
	}
	_ = a.GlobalNotifyBool("global_reminders_in_activity", true)
	if a.globalNotify.Load() != c1 {
		t.Fatalf("expected globalNotify cache hit to reuse parsed entry")
	}

	// Updating raw prefs must invalidate the cache automatically.
	a.S.SetRawPrefs(map[string]json.RawMessage{
		"all_notifications_prefs": json.RawMessage(`"{\"global\":{\"global_reminders_in_activity\":true}}"`),
	})
	if !a.GlobalNotifyBool("global_reminders_in_activity", false) {
		t.Fatalf("expected updated global_reminders_in_activity = true")
	}
	if a.globalNotify.Load() == c1 {
		t.Fatalf("expected globalNotify cache refreshed after SetRawPrefs")
	}

	// ParseCodeChannel fast-rejects ordinary channel properties without JSON decode.
	if cc := ParseCodeChannel(json.RawMessage(`{"posting_restricted_to":{"type":["admin"]}}`)); cc != nil {
		t.Fatalf("expected nil CodeChannel for regular properties, got %+v", cc)
	}
	if cc := ParseCodeChannel(json.RawMessage(`{"record_channel":{"record_id":"AC:123","record_type":"agent_channel"}}`)); cc == nil || cc.RecordID != "AC:123" {
		t.Fatalf("expected valid CodeChannel, got %+v", cc)
	}
}
