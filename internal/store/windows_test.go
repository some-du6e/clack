package store

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/some-du6e/clack/internal/slack"
)

func TestHistory(t *testing.T) {
	t.Run("FetchedIndexedByChannel", testFetchedIndexedByChannel)
	t.Run("ThreadReplayStartsAtLiveCopy", testThreadReplayStartsAtLiveCopy)
	t.Run("NewestPageKeepsSocketArrivals", testNewestPageKeepsSocketArrivals)
	t.Run("DelayedOwnEchoKeepsUnreadMentions", testDelayedOwnEchoKeepsUnreadMentions)
	t.Run("DuplicateThreadReplyDoesNotSurviveDelete", testDuplicateThreadReplyDoesNotSurviveDelete)
	t.Run("MessageSubscribedSet", testMessageSubscribedSet)
	t.Run("NamesBotsAndExtConvsCache", testNamesBotsAndExtConvsCache)
	t.Run("LoadCacheKeepsSessionBots", testLoadCacheKeepsSessionBots)
}

// Messages fetched by id stay where the socket's changes reach them
// (fetched.go): messages.list's answer keeps what the socket changed or
// deleted while the request was out, Mutate and Remove reach the kept
// copies, FindHeld reads them and Find doesn't (a hydrate asks Slack again).
func TestFetchedMessagesTakeSocketChanges(t *testing.T) {
	s := New("")
	const ch = "C0LIVE0001"
	msg := func(ts, text string) slack.Message { return slack.Message{Type: "message", TS: ts, Text: text} }
	since := s.LiveSeq()
	// while messages.list is out: an edit of one, a deletion of another
	edited := msg("200.000001", "b, edited")
	s.NoteLive(ch, edited.TS, &edited)
	s.NoteLive(ch, "300.000001", nil)
	got := s.PutFetched(ch, []slack.Message{msg("100.000001", "a"), msg("200.000001", "b"), msg("300.000001", "c")}, since)
	if len(got) != 2 || got[0].Text != "a" || got[1].Text != "b, edited" {
		t.Fatalf("PutFetched answered %+v; want a, then the socket's edit, and no deleted c", got)
	}
	if m, ok := s.FindHeld(ch, "200.000001"); !ok || m.Text != "b, edited" {
		t.Errorf("FindHeld 200: %v %q", ok, m.Text)
	}
	if _, ok := s.FindHeld(ch, "300.000001"); ok {
		t.Error("the deleted message was kept")
	}
	if _, ok := s.Find(ch, "100.000001"); ok {
		t.Error("Find reads messages fetched by id: a hydrate would never ask Slack again")
	}
	// a reaction reaches the kept copy, as Slack's reducer reaches its store
	m, ok := s.Mutate(ch, "100.000001", func(m *slack.Message) { ApplyReaction(m, "tada", "U1", true) })
	if !ok || len(m.Reactions) != 1 {
		t.Fatalf("Mutate of a fetched message: %v %+v", ok, m.Reactions)
	}
	if m, _ := s.FindHeld(ch, "100.000001"); len(m.Reactions) != 1 {
		t.Errorf("the kept copy has %d reactions after Mutate", len(m.Reactions))
	}
	s.Remove(ch, "100.000001")
	if _, ok := s.FindHeld(ch, "100.000001"); ok {
		t.Error("Remove left the fetched copy")
	}
	// a message a window holds keeps a fetched copy too: once core evicts
	// the window, the socket's changes still reach it
	s.SetLatest(ch, []slack.Message{msg("400.000001", "in the window")}, false)
	s.KeepFetched(ch, []string{"400.000001"})
	s.SetLatest(ch, []slack.Message{msg("500.000001", "the window moved on")}, false)
	if m, ok := s.FindHeld(ch, "400.000001"); !ok || m.Text != "in the window" {
		t.Fatalf("after the window let it go: %v %q", ok, m.Text)
	}
	if _, ok := s.Mutate(ch, "400.000001", func(m *slack.Message) { ApplyReaction(m, "eyes", "U2", true) }); !ok {
		t.Error("a reaction no longer reaches the message the window held")
	}
	// a socket edit while a fetch of a held message was out keeps the
	// copy the window has now (the edit and what came after it)
	s.SetLatest(ch, []slack.Message{msg("600.000001", "held")}, false)
	since = s.LiveSeq()
	held := msg("600.000001", "held, edited")
	s.NoteLive(ch, held.TS, &held)
	s.Mutate(ch, held.TS, func(m *slack.Message) { *m = held; ApplyReaction(m, "tada", "U3", true) })
	got = s.PutFetched(ch, []slack.Message{msg("600.000001", "messages.list's older copy")}, since)
	if len(got) != 1 || got[0].Text != "held, edited" || len(got[0].Reactions) != 1 {
		t.Errorf("PutFetched of a held message the socket changed answered %+v", got)
	}
}

// A reaction the socket brought while messages.list was out reaches the
// answer (reacts.go), whether or not the store held the message, and one
// the answer already counts isn't counted twice.
func TestFetchedMessagesKeepReactions(t *testing.T) {
	s := New("")
	const ch, ts = "C0LIVE0003", "700.000001"
	poll := func(users ...string) slack.Message {
		m := slack.Message{Type: "message", TS: ts, Text: "a synthetic poll"}
		if len(users) > 0 {
			m.Reactions = []slack.Reaction{{Name: "+1", Count: len(users), Users: users}}
		}
		return m
	}
	react := func(user string, add bool) {
		s.Mutate(ch, ts, func(m *slack.Message) { ApplyReaction(m, "+1", user, add) })
		s.NoteReaction(ch, ts, "+1", user, add)
	}
	plusOnes := func(m slack.Message) string {
		for _, r := range m.Reactions {
			if r.Name == "+1" {
				return strings.Join(r.Users, ",")
			}
		}
		return ""
	}
	// the first fetch: nothing held for the reaction to change
	since := s.LiveSeq()
	react("U2", true)
	if got := s.PutFetched(ch, []slack.Message{poll("U1")}, since); plusOnes(got[0]) != "U1,U2" {
		t.Errorf("first fetch: +1 by %q, want U1,U2", plusOnes(got[0]))
	}
	// held now: U1 takes theirs back while the next fetch is out
	since = s.LiveSeq()
	react("U1", false)
	if got := s.PutFetched(ch, []slack.Message{poll("U1", "U2")}, since); plusOnes(got[0]) != "U2" {
		t.Errorf("second fetch: +1 by %q, want U2", plusOnes(got[0]))
	}
	// the answer already has the reaction made meanwhile
	since = s.LiveSeq()
	react("U3", true)
	if got := s.PutFetched(ch, []slack.Message{poll("U2", "U3")}, since); plusOnes(got[0]) != "U2,U3" || got[0].Reactions[0].Count != 2 {
		t.Errorf("third fetch: +1 by %q x%d, want U2,U3 x2", plusOnes(got[0]), got[0].Reactions[0].Count)
	}
	// a reaction from before the request is the answer's to tell
	react("U4", true)
	since = s.LiveSeq()
	if got := s.PutFetched(ch, []slack.Message{poll("U2", "U3")}, since); plusOnes(got[0]) != "U2,U3" {
		t.Errorf("a fetch after U4's reaction: +1 by %q, want the answer's U2,U3", plusOnes(got[0]))
	}
}

// The fetched copies are bounded by count and by size, and the one used
// longest ago goes first: a message put again (another load drawing it)
// or kept (KeepFetched) moves to the back.
func TestFetchedMessagesBounded(t *testing.T) {
	s := New("")
	const ch = "C0LIVE0002"
	var msgs []slack.Message
	for i := 0; i < maxFetched+10; i++ {
		msgs = append(msgs, slack.Message{Type: "message", TS: "1700000000." + pad6(i)})
	}
	s.PutFetched(ch, msgs[:1], s.LiveSeq())
	s.PutFetched(ch, msgs[1:maxFetched], s.LiveSeq())
	s.PutFetched(ch, msgs[:1], s.LiveSeq()) // drawn again
	s.PutFetched(ch, msgs[maxFetched:], s.LiveSeq())
	if _, ok := s.FindHeld(ch, msgs[0].TS); !ok {
		t.Error("the message put again was evicted")
	}
	for _, i := range []int{1, 10} {
		if _, ok := s.FindHeld(ch, msgs[i].TS); ok {
			t.Errorf("message %d outlived the bound", i)
		}
	}
	if _, ok := s.FindHeld(ch, msgs[len(msgs)-1].TS); !ok {
		t.Error("the newest fetched message is gone")
	}
	s.mu.RLock()
	n, q := len(s.fetched), len(s.fetchedQ)
	s.mu.RUnlock()
	if n != maxFetched || q > 2*n+64 {
		t.Errorf("%d kept, %d queued; want %d, a queue at most twice that", n, q, maxFetched)
	}
	// by size: big messages push the oldest out
	s2 := New("")
	big := strings.Repeat("x", 512<<10)
	for i := 0; i < 12; i++ {
		s2.PutFetched(ch, []slack.Message{{Type: "message", TS: "1700000100." + pad6(i), Text: big}}, s2.LiveSeq())
	}
	s2.mu.RLock()
	size, n2 := s2.fetchedSize, len(s2.fetched)
	s2.mu.RUnlock()
	if size > maxFetchedSize || n2 >= 12 {
		t.Errorf("%d bytes in %d messages; want at most %d bytes", size, n2, maxFetchedSize)
	}
	if _, ok := s2.FindHeld(ch, "1700000100."+pad6(11)); !ok {
		t.Error("the newest big message is gone")
	}
}

func pad6(i int) string {
	b := []byte("000000")
	for j := 5; j >= 0 && i > 0; j-- {
		b[j] = byte('0' + i%10)
		i /= 10
	}
	return string(b)
}

// An answer whose reaction lists fewer people than it counts (a big
// reaction: Slack lists some of them) may already count a reaction made
// while it was out: the replay leaves the count alone for people the
// answer doesn't list, as Slack's reducer only changes the people a
// reaction lists.
func TestFetchedReplayTruncatedUsers(t *testing.T) {
	s := New("")
	const ch, ts = "C0LIVE0004", "710.000001"
	users := make([]string, 50)
	for i := range users {
		users[i] = "U" + pad6(i)
	}
	answer := slack.Message{Type: "message", TS: ts, Text: "a synthetic poll", Reactions: []slack.Reaction{{Name: "+1", Count: 60, Users: users}}}
	since := s.LiveSeq()
	s.NoteReaction(ch, ts, "+1", "U9NOTLISTED", true) // counted by the answer, or not: it doesn't say
	s.NoteReaction(ch, ts, "+1", "U9GONE", false)     // the same for a removal
	got := s.PutFetched(ch, []slack.Message{answer}, since)
	if n := got[0].Reactions[0].Count; n != 60 {
		t.Errorf("+1 x%d after the replay, want the answer's 60", n)
	}
	// a person it lists takes theirs back
	since = s.LiveSeq()
	s.NoteReaction(ch, ts, "+1", users[0], false)
	got = s.PutFetched(ch, []slack.Message{answer}, since)
	if n := got[0].Reactions[0].Count; n != 59 {
		t.Errorf("+1 x%d after a listed person's removal, want 59", n)
	}
}

// Slack's reducer drops a reaction once nobody it lists is left, whatever
// its count says (6Dm2: !users.length || count < 1).
func TestApplyReactionLastListed(t *testing.T) {
	m := slack.Message{TS: "1.000001", Reactions: []slack.Reaction{{Name: "eyes", Count: 3, Users: []string{"U1"}}}}
	if !ApplyReaction(&m, "eyes", "U1", false) || len(m.Reactions) != 0 {
		t.Fatalf("after the only listed person's removal: %+v", m.Reactions)
	}
}

// A copy the socket grows in place (an agent's answer streaming in,
// reactions) counts at its new size against the 4 MB bound.
func TestFetchedSizeAfterMutate(t *testing.T) {
	s := New("")
	const ch, ts = "C0LIVE0005", "720.000001"
	s.PutFetched(ch, []slack.Message{{Type: "message", TS: ts, Text: "working..."}}, s.LiveSeq())
	long := strings.Repeat("a synthetic answer ", 10000)
	s.Mutate(ch, ts, func(m *slack.Message) { m.Text = long })
	s.mu.RLock()
	size, want := s.fetchedSize, messageSize(s.fetched[ch+"/"+ts])
	s.mu.RUnlock()
	if size != want {
		t.Errorf("fetched size %d after the copy grew, want %d", size, want)
	}
}

// The messages fetched by id are indexed by channel (fetchedBy), so
// FetchedIn, FetchedChannels, and the plugins' injected checks (Held,
// MessageKeys) read a channel's own and never pass over every channel's:
// the index follows every put, every drop (a message the answer left
// out) and every eviction past maxFetched. Held and MessageKeys count the
// fetched copies as core's (taut's injected check: a channel's list never
// draws one as a plugin's), and the store queues the ones it held no copy
// of for core (TakeFetchedNew: the plugins' mirror marks them).
func testFetchedIndexedByChannel(t *testing.T) {
	s := New("")
	msg := func(ts string) slack.Message { return slack.Message{Type: "message", TS: ts, Text: "synthetic " + ts} }
	s.PutFetched("C0AAAA0001", []slack.Message{msg("100.000001"), msg("100.000002")}, s.LiveSeq())
	s.PutFetched("C0BBBB0001", []slack.Message{msg("200.000001")}, s.LiveSeq())
	if got := s.FetchedChannels(); strings.Join(got, ",") != "C0AAAA0001,C0BBBB0001" {
		t.Fatalf("FetchedChannels %v", got)
	}
	if got := s.FetchedIn("C0AAAA0001"); len(got) != 2 || got[0].TS != "100.000001" || got[1].TS != "100.000002" {
		t.Fatalf("FetchedIn A: %+v", got)
	}
	if got := s.TakeFetchedNew(); len(got) != 3 {
		t.Errorf("TakeFetchedNew %+v, want the three messages new to the store", got)
	}
	s.PutFetched("C0AAAA0001", []slack.Message{msg("100.000001")}, s.LiveSeq())
	if got := s.TakeFetchedNew(); len(got) != 0 {
		t.Errorf("TakeFetchedNew %+v after a message the store held again: none is new", got)
	}
	held := s.Held("C0AAAA0001", []MsgKey{{TS: "100.000002"}, {TS: "100.000009"}})
	if !held[0] || held[1] {
		t.Errorf("Held %v: a fetched copy is core's, an unknown ts isn't", held)
	}
	if ts, _ := s.MessageKeys("C0AAAA0001"); !ts["100.000001"] || !ts["100.000002"] || ts["200.000001"] {
		t.Errorf("MessageKeys %v: the channel's fetched copies alone", ts)
	}
	// the answer leaves one out: gone, from the index too
	s.PutFetchedAsked("C0AAAA0001", []string{"100.000001", "100.000002"}, []slack.Message{msg("100.000001")}, s.LiveSeq())
	if got := s.FetchedIn("C0AAAA0001"); len(got) != 1 || got[0].TS != "100.000001" {
		t.Errorf("FetchedIn A after a drop: %+v", got)
	}
	s.PutFetchedAsked("C0BBBB0001", []string{"200.000001"}, nil, s.LiveSeq())
	if got := s.FetchedChannels(); strings.Join(got, ",") != "C0AAAA0001" {
		t.Errorf("FetchedChannels %v after B's last went", got)
	}
	// past maxFetched the oldest go, and the index with them
	var many []slack.Message
	for i := 0; i < maxFetched; i++ {
		many = append(many, msg(fmt.Sprintf("300.%06d", i+1)))
	}
	s.PutFetched("C0CCCC0001", many, s.LiveSeq())
	if got := s.FetchedIn("C0AAAA0001"); len(got) != 0 {
		t.Errorf("FetchedIn A %d after its copy was evicted", len(got))
	}
	if got := len(s.FetchedIn("C0CCCC0001")); got != maxFetched {
		t.Errorf("FetchedIn C has %d, want %d", got, maxFetched)
	}
	if got := s.FetchedChannels(); strings.Join(got, ",") != "C0CCCC0001" {
		t.Errorf("FetchedChannels %v after the evictions", got)
	}
}

func testThreadReplayStartsAtLiveCopy(t *testing.T) {
	s := New("")
	m := slack.Message{TS: "100.000001"}
	since := s.LiveSeq()
	s.NoteReaction("C1", m.TS, "old", "U1", true)
	s.NoteLive("C1", m.TS, &m)
	s.NoteReaction("C1", m.TS, "new", "U2", true)
	s.SetThreadSince("C1", m.TS, []slack.Message{m}, since)
	got, _ := s.Thread("C1", m.TS)
	if len(got) != 1 || len(got[0].Reactions) != 1 || got[0].Reactions[0].Name != "new" {
		t.Fatalf("unexpected reactions after live replacement: %+v", got)
	}
}

func testNewestPageKeepsSocketArrivals(t *testing.T) {
	const ch = "C1"
	for _, firstOpen := range []bool{true, false} {
		s := New("")
		base := slack.Message{TS: "100.000001", Text: "before"}
		if !firstOpen {
			s.SetLatest(ch, []slack.Message{base}, false)
		}
		since := s.LiveSeq()
		m := slack.Message{TS: "101.000001", Text: "incoming"}
		s.UpsertHeard(ch, m)
		m.Text = "edited"
		s.NoteMutate(ch, m.TS, &m, func(x *slack.Message) { *x = m })
		s.UpsertHeard(ch, slack.Message{TS: "102.000001"})
		s.NoteRemove(ch, "102.000001")
		s.UpsertHeard("C2", slack.Message{TS: "103.000001"})
		s.AddReplyNoted(ch, slack.Message{TS: "104.000001", ThreadTS: base.TS})
		s.NoteLive(ch, "099.000001", &slack.Message{TS: "099.000001"})
		s.SetLatestRead(ch, []slack.Message{base}, false, since)
		got := s.Timeline(ch).Msgs
		if len(got) != 2 || got[1].TS != m.TS || got[1].Text != m.Text {
			t.Fatalf("first open %v: expected only base and edited arrival, got %+v", firstOpen, got)
		}
	}
}

func testDelayedOwnEchoKeepsUnreadMentions(t *testing.T) {
	s := New("")
	s.Self.ID = "U1"
	s.MarkRead("C1", "100.000001")
	s.NoteMessage("C1", &slack.Message{TS: "102.000001", User: "U2"}, true)
	for _, ts := range []string{"099.000001", "101.000001"} {
		got := s.NoteMessage("C1", &slack.Message{TS: ts, User: "U1"}, false)
		if !got.HasUnreads || got.MentionCount != 1 || got.LastRead != "100.000001" {
			t.Fatalf("echo at %s erased newer unread state: %+v", ts, got)
		}
	}
}

func testDuplicateThreadReplyDoesNotSurviveDelete(t *testing.T) {
	const ch, root = "C1", "100.000001"
	s := New("")
	reply := slack.Message{TS: "101.000001", ThreadTS: root}
	msgs := []slack.Message{{TS: root}, reply, reply}
	got := s.AddThreadPageSince(ch, root, msgs, []string{root, reply.TS, reply.TS}, ThreadPageBounds{}, s.LiveSeq())
	if len(got) != 2 {
		t.Fatalf("expected one root and one reply, got %+v", got)
	}
	s.NoteRemove(ch, reply.TS)
	if _, ok := s.FindHeld(ch, reply.TS); ok {
		t.Fatal("duplicate reply survived deletion")
	}
}

// RefreshRange (msg-latency's re-read of a window's scrollback) is a read
// like the others: a reaction the socket brought while it was out stays
// on the window's copy, and a revision the store held another of reaches
// every copy and waits for core (TakeReadRevisions). Its hooks run over
// what it keeps, never the raw page: a message the socket changed while
// it was out keeps the socket's copy, and nothing older is announced.
// RefreshRange lands with msg-latency; until then there's nothing to run.
func TestRefreshRangeRead(t *testing.T) {
	s := New("")
	fn := reflect.ValueOf(s).MethodByName("RefreshRange")
	if !fn.IsValid() {
		if reflect.ValueOf(s).MethodByName("SetLatestSince").IsValid() {
			t.Fatal("msg-latency's SetLatestSince is here and RefreshRange isn't: renamed in the merge? Bring this test up to date")
		}
		t.Skip("store.RefreshRange lands with msg-latency")
	}
	if fn.Type().NumIn() != 5 {
		t.Fatalf("RefreshRange's signature changed (%v): bring this test up to date", fn.Type())
	}
	const ch = "C1"
	const vote, edited, newest = "1762791500.000100", "1762791510.000100", "1762791520.000100"
	plus := func(users ...string) []slack.Reaction {
		return []slack.Reaction{{Name: "+1", Count: len(users), Users: users}}
	}
	s.SetLatest(ch, []slack.Message{
		{Type: "message", TS: vote, User: "U1", Text: "votes: 1", Reactions: plus("U1")},
		{Type: "message", TS: edited, User: "U2", Text: "a synthetic draft"},
		{Type: "message", TS: newest, User: "U1", Text: "the newest synthetic message"},
	}, true)
	s.TakeReadRevisions()
	since := s.LiveSeq()
	// while the re-read is out: a reaction to the vote, an edit of the draft
	s.ApplyReactionNoted(ch, vote, "+1", "U2", true)
	final := slack.Message{Type: "message", TS: edited, User: "U2", Text: "a synthetic plan, final"}
	s.NoteLive(ch, edited, &final)
	s.Mutate(ch, edited, func(x *slack.Message) { *x = final })
	page := []slack.Message{
		{Type: "message", TS: vote, User: "U1", Text: "votes: 2", Reactions: plus("U1")},
		{Type: "message", TS: edited, User: "U2", Text: "a synthetic draft"},
	}
	opts := reflect.New(fn.Type().In(4)).Elem()
	opts.FieldByName("Since").SetUint(since)
	fn.Call([]reflect.Value{reflect.ValueOf(ch), reflect.ValueOf(page), reflect.ValueOf(""), reflect.ValueOf(newest), opts})
	w := s.Timeline(ch)
	got := map[string]slack.Message{}
	for _, m := range w.Msgs {
		got[m.TS] = m
	}
	if m := got[vote]; m.Text != "votes: 2" || len(m.Reactions) != 1 || m.Reactions[0].Count != 2 {
		t.Errorf("the re-read vote: %q %+v, want votes: 2 with both +1s", m.Text, m.Reactions)
	}
	if m := got[edited]; m.Text != final.Text {
		t.Errorf("the message edited while the re-read was out: %q, want the socket's", m.Text)
	}
	var revs []string
	for _, r := range s.TakeReadRevisions() {
		revs = append(revs, r.Msg.TS+" "+r.Msg.Text)
		if r.Msg.TS == edited && r.Msg.Text != final.Text {
			t.Errorf("the re-read announces the draft's older revision %q", r.Msg.Text)
		}
	}
	found := false
	for _, r := range revs {
		found = found || r == vote+" votes: 2"
	}
	if !found {
		t.Errorf("the re-read's revisions %q lack the vote's votes: 2", revs)
	}
}

// A newest-page read whose request went out before a message_changed
// leaves every copy on the socket's revision, the copy fetched by id (an
// Activity row's) included, and announces nothing older. A read that noted
// its raw page, not what it kept, spread the older revision over the
// fetched copy while the window kept the socket's: every view drew the
// socket's until core let the window go, then the older one. Runs on
// SetLatestRead, and on msg-latency's SetLatestSince once merged.
func TestWindowReadKeepsFetchedRevision(t *testing.T) {
	const ch, ts = "C1", "1762791600.000100"
	vote := func(n int) slack.Message {
		return slack.Message{Type: "message", TS: ts, User: "U1", Text: fmt.Sprintf("votes: %d", n)}
	}
	for _, tc := range []struct {
		name string
		read func(s *Store, page []slack.Message, since uint64) bool
	}{
		{"SetLatestRead", func(s *Store, page []slack.Message, since uint64) bool {
			s.SetLatestRead(ch, page, false, since)
			return true
		}},
		{"SetLatestSince", func(s *Store, page []slack.Message, since uint64) bool {
			fn := reflect.ValueOf(s).MethodByName("SetLatestSince")
			if !fn.IsValid() {
				return false
			}
			opts := reflect.New(fn.Type().In(3)).Elem()
			opts.FieldByName("Since").SetUint(since)
			fn.Call([]reflect.Value{reflect.ValueOf(ch), reflect.ValueOf(page), reflect.ValueOf(false), opts})
			return true
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New("")
			s.PutFetched(ch, []slack.Message{vote(1)}, s.LiveSeq()) // Activity's copy
			s.TakeReadRevisions()
			since := s.LiveSeq()
			v2 := vote(2)
			s.NoteMutate(ch, ts, &v2, func(x *slack.Message) { *x = v2 }) // the socket's message_changed
			if !tc.read(s, []slack.Message{vote(1)}, since) {
				t.Skip("lands with msg-latency")
			}
			s.mu.RLock()
			f := s.fetched[ch+"/"+ts]
			s.mu.RUnlock()
			if f == nil || f.Text != "votes: 2" {
				t.Errorf("the fetched copy after the read: %+v, want the socket's votes: 2", f)
			}
			for _, r := range s.TakeReadRevisions() {
				if r.Msg.TS == ts && r.Msg.Text != "votes: 2" {
					t.Errorf("the read announces %q, older than the socket's", r.Msg.Text)
				}
			}
		})
	}
}

func msgTS(ms []slack.Message) string {
	var ts []string
	for i := range ms {
		ts = append(ts, ms[i].TS)
	}
	return strings.Join(ts, " ")
}

func page(ts ...string) []slack.Message {
	var out []slack.Message
	for _, x := range ts {
		out = append(out, slack.Message{Type: "message", TS: x, User: "U1", Text: "synthetic " + x})
	}
	return out
}

// Slack's resetReachedEnd at a slow connect (client-boot 6Yed): every
// window's end goes stale at its newest message from Slack (not the
// viewer's unconfirmed send, not an ephemeral message); the socket's
// messages past it wait in Ahead and no window holds them; one at or
// before the end goes into the window as before. A second reset keeps the
// first's end, and moves the generation.
func TestResetReachedEndHoldsTheSocketsMessages(t *testing.T) {
	s := New("")
	const ch = "C1"
	s.SetLatest(ch, page("1700000001.000100", "1700000002.000100"), true)
	s.Upsert(ch, slack.Message{Type: "message", TS: "1700000003.000100", Text: "Only visible to you", IsEphemeral: true})
	s.Upsert(ch, slack.Message{Type: "message", TS: "1700000004.000100", Text: "a send on its way", ClientMsgID: "cid-1"})
	s.SetLatest("C2", page("1700000005.000100"), false)
	if n := s.ResetReachedEnd(map[string]bool{ch + "/1700000004.000100": true}); n != 2 {
		t.Fatalf("reset %d windows, want 2", n)
	}
	end, gen, stale := s.EndOf(ch)
	if !stale || end != "1700000002.000100" {
		t.Fatalf("end %q stale %v, want 1700000002.000100: the newest message from Slack", end, stale)
	}
	if s.UpsertHeard(ch, slack.Message{Type: "message", TS: "1700000002.000100", Text: "an edit of the end"}) {
		t.Error("a message the window holds went ahead")
	}
	if !s.UpsertHeard(ch, slack.Message{Type: "message", TS: "1700000009.000100", Text: "after the gap"}) {
		t.Error("a message past the stale end went into the window")
	}
	if got := msgTS(s.Timeline(ch).Msgs); strings.Contains(got, "1700000009.000100") {
		t.Errorf("the window holds the message past its end: %s", got)
	}
	if !s.IsAhead(ch, "1700000009.000100") || !s.Holds(ch, "1700000009.000100", "") {
		t.Error("the waiting message isn't found where it waits")
	}
	s.Mutate(ch, "1700000009.000100", func(m *slack.Message) { m.Text = "after the gap, edited" })
	if m, ok := s.Find(ch, "1700000009.000100"); !ok || m.Text != "after the gap, edited" {
		t.Errorf("an edit of the waiting message: %q %v", m.Text, ok)
	}
	s.ResetReachedEnd(nil)
	if end2, gen2, _ := s.EndOf(ch); end2 != end || gen2 == gen {
		t.Errorf("a second reset: end %q gen %d, want the first's end %q and a new gen (was %d)", end2, gen2, end, gen)
	}
}

// A page read forward from the end that leaves nothing newer joins the
// window, and what waited past the end joins it: newer than the page (it
// came after the read), or ephemeral. One the page covers and doesn't
// hold was deleted meanwhile. A page with more left leaves the window as
// it was (nothing the lists draw goes past the old end before the join);
// so does one read across another reset (what that gap missed is after
// the page). A page for a window that isn't stale any more is dropped (ok
// false).
func TestCatchUpJoinsTheWindow(t *testing.T) {
	s := New("")
	const ch = "C1"
	s.SetLatest(ch, page("1700000001.000100", "1700000002.000100"), true)
	s.ResetReachedEnd(nil)
	for _, m := range []slack.Message{
		{Type: "message", TS: "1700000004.000100", Text: "posted in the gap, then deleted"},
		{Type: "message", TS: "1700000006.000100", Text: "Only visible to you", IsEphemeral: true},
		{Type: "message", TS: "1700000009.000100", Text: "after the read"},
	} {
		if !s.UpsertHeard(ch, m) {
			t.Fatalf("%s didn't wait past the end", m.TS)
		}
	}
	end, gen, _ := s.EndOf(ch)
	joined, ok := s.CatchUp(ch, end, gen, page("1700000002.000100", "1700000003.000100"), true, s.LiveSeq())
	if joined || !ok {
		t.Fatalf("a page with more left: joined %v ok %v", joined, ok)
	}
	if end2, _, stale := s.EndOf(ch); !stale || end2 != end {
		t.Fatalf("after a page with more left: end %q stale %v, want %q and stale", end2, stale, end)
	}
	if got := msgTS(s.Timeline(ch).Msgs); got != "1700000001.000100 1700000002.000100" {
		t.Errorf("a page with more left changed the window: %s", got)
	}
	s.ResetReachedEnd(nil) // the socket went and came back while the next page was out
	joined, ok = s.CatchUp(ch, end, gen, page("1700000002.000100", "1700000003.000100", "1700000005.000100"), false, s.LiveSeq())
	if joined || !ok {
		t.Fatalf("a page read across another reset: joined %v ok %v, want the end left stale", joined, ok)
	}
	end, gen, _ = s.EndOf(ch)
	joined, ok = s.CatchUp(ch, end, gen, page("1700000002.000100", "1700000003.000100", "1700000005.000100", "1700000007.000100"), false, s.LiveSeq())
	if !joined || !ok {
		t.Fatalf("the last page: joined %v ok %v", joined, ok)
	}
	tl := s.Timeline(ch)
	if got, want := msgTS(tl.Msgs), "1700000001.000100 1700000002.000100 1700000003.000100 1700000005.000100 1700000006.000100 1700000007.000100 1700000009.000100"; got != want {
		t.Errorf("the caught-up window: %s, want %s", got, want)
	}
	if tl.EndStale || len(tl.Ahead) != 0 {
		t.Errorf("caught up but EndStale %v, %d waiting", tl.EndStale, len(tl.Ahead))
	}
	if _, ok := s.CatchUp(ch, "1700000007.000100", gen, page("1700000007.000100"), false, s.LiveSeq()); ok {
		t.Error("a page for a window that isn't stale any more was taken")
	}
}

// A forward page that holds the confirmed copy of the viewer's send (its
// client_msg_id) drops the local copy: one message, not two.
func TestCatchUpTakesTheConfirmedSend(t *testing.T) {
	s := New("")
	const ch = "C1"
	s.SetLatest(ch, page("1700000001.000100"), true)
	s.ResetReachedEnd(nil)
	s.Upsert(ch, slack.Message{Type: "message", TS: "1700000099.000100", Text: "mine", ClientMsgID: "cid-7"})
	end, gen, _ := s.EndOf(ch)
	p := page("1700000001.000100", "1700000002.000100")
	p[1].ClientMsgID, p[1].Text = "cid-7", "mine"
	if joined, _ := s.CatchUp(ch, end, gen, p, false, s.LiveSeq()); !joined {
		t.Fatal("not joined")
	}
	if got, want := msgTS(s.Timeline(ch).Msgs), "1700000001.000100 1700000002.000100"; got != want {
		t.Errorf("the window: %s, want %s (the confirmed copy alone)", got, want)
	}
}

// The newest page (a catch-up more than a page behind, a poll) is the
// end: what waited past the stale end joins it, and the end isn't stale.
func TestNewestPageJoinsTheWaitingMessages(t *testing.T) {
	s := New("")
	const ch = "C1"
	s.SetLatest(ch, page("1700000001.000100"), true)
	s.ResetReachedEnd(nil)
	s.UpsertHeard(ch, slack.Message{Type: "message", TS: "1700000080.000100", Text: "in the page too"})
	s.UpsertHeard(ch, slack.Message{Type: "message", TS: "1700000095.000100", Text: "after the read"})
	s.SetLatestRead(ch, page("1700000070.000100", "1700000080.000100", "1700000090.000100"), true, s.LiveSeq())
	tl := s.Timeline(ch)
	if got, want := msgTS(tl.Msgs), "1700000070.000100 1700000080.000100 1700000090.000100 1700000095.000100"; got != want {
		t.Errorf("the newest window: %s, want %s", got, want)
	}
	if tl.EndStale || len(tl.Ahead) != 0 {
		t.Errorf("the newest page left EndStale %v, %d waiting", tl.EndStale, len(tl.Ahead))
	}
}

// An older page goes in front of the window only where the window still
// starts at (or before) the message it was read before: in front of a
// window read again since, it left the messages between out. Nor does an
// older page make a window where none is.
func TestOlderPageJoinsOnlyWhereTheWindowStarts(t *testing.T) {
	s := New("")
	const ch = "C1"
	s.SetLatest(ch, page("1700000050.000100", "1700000051.000100"), true)
	kept := s.PrependOlderAt(ch, "1700000050.000100", page("1700000048.000100", "1700000049.000100"), true, s.LiveSeq())
	if len(kept) != 2 {
		t.Errorf("the read kept %d messages, want 2", len(kept))
	}
	if got, want := msgTS(s.Timeline(ch).Msgs), "1700000048.000100 1700000049.000100 1700000050.000100 1700000051.000100"; got != want {
		t.Errorf("a page before the window's start: %s, want %s", got, want)
	}
	// the window was read again (started over at a newer page)
	s.SetLatestRead(ch, page("1700000090.000100", "1700000091.000100"), true, s.LiveSeq())
	s.PrependOlderAt(ch, "1700000048.000100", page("1700000046.000100", "1700000047.000100"), true, s.LiveSeq())
	if got, want := msgTS(s.Timeline(ch).Msgs), "1700000090.000100 1700000091.000100"; got != want {
		t.Errorf("a page read for the old window: %s, want %s", got, want)
	}
	s.PrependOlderAt("C9", "1700000048.000100", page("1700000047.000100"), true, s.LiveSeq())
	if s.Timeline("C9") != nil {
		t.Error("an older page made a window")
	}
}

// The newest page (a catch-up more than a page behind, a poll) keeps the
// viewer's sends the window held and it doesn't: one confirmed after the
// page was read, a pending copy, a failed one (mine). A local copy whose
// confirmed copy the page holds (its client_msg_id) is that copy. A
// message that isn't one of the viewer's sends goes, as it did.
func TestNewestPageKeepsTheViewersSends(t *testing.T) {
	s := New("")
	const ch = "C1"
	s.SetLatest(ch, page("1700000001.000100", "1700000002.000100"), true)
	for _, m := range []slack.Message{
		{Type: "message", TS: "1700000050.000100", Text: "sent and confirmed after the page was read", ClientMsgID: "cid-a"},
		{Type: "message", TS: "1700000051.000100", Text: "still pending", ClientMsgID: "cid-b"},
		{Type: "message", TS: "1700000052.000100", Text: "failed", ClientMsgID: "cid-c"},
		{Type: "message", TS: "1700000053.000100", Text: "pending, confirmed in the page", ClientMsgID: "cid-d"},
		{Type: "message", TS: "1700000003.000100", Text: "someone else's, deleted since"},
	} {
		s.Upsert(ch, m)
	}
	mine := map[string]bool{"1700000050.000100": true, "1700000051.000100": true, "1700000052.000100": true, "1700000053.000100": true}
	p := page("1700000002.000100", "1700000040.000100", "1700000041.000100")
	p[2].ClientMsgID = "cid-d"
	s.SetLatestReadAt(ch, p, true, s.LiveSeq(), s.EndGen(), mine)
	if got, want := msgTS(s.Timeline(ch).Msgs), "1700000002.000100 1700000040.000100 1700000041.000100 1700000050.000100 1700000051.000100 1700000052.000100"; got != want {
		t.Errorf("the newest window: %s, want %s", got, want)
	}
}

// A slow connect while the newest page was out: what that gap missed is
// after the page, so the window's end stays stale at the page's newest
// message, and a message heard past it still waits.
func TestNewestPageReadAcrossAResetStaysStale(t *testing.T) {
	s := New("")
	const ch = "C1"
	s.SetLatest(ch, page("1700000001.000100"), true)
	gen := s.EndGen()
	s.ResetReachedEnd(nil) // the hello lands while the page is out
	s.UpsertHeard(ch, slack.Message{Type: "message", TS: "1700000095.000100", Text: "after the reconnect"})
	s.SetLatestReadAt(ch, page("1700000070.000100", "1700000080.000100"), true, s.LiveSeq(), gen, nil)
	end, _, stale := s.EndOf(ch)
	if !stale || end != "1700000080.000100" {
		t.Fatalf("end %q stale %v, want 1700000080.000100 and stale", end, stale)
	}
	if !s.IsAhead(ch, "1700000095.000100") {
		t.Error("the message after the reconnect doesn't wait past the new end")
	}
	if got := msgTS(s.Timeline(ch).Msgs); got != "1700000070.000100 1700000080.000100" {
		t.Errorf("the window: %s", got)
	}
}

// A newest page that meets the window keeps its epoch; one with more
// history before it whose oldest message is newer than the window's
// newest from Slack (the viewer's sends aside, its stale End) starts a
// new window, which the lists take whole.
func TestNewestPageThatMissesStartsANewEpoch(t *testing.T) {
	s := New("")
	const ch = "C1"
	s.SetLatest(ch, page("1700000001.000100", "1700000002.000100"), true)
	e0 := s.Timeline(ch).Epoch
	s.SetLatestReadAt(ch, page("1700000002.000100", "1700000003.000100"), true, s.LiveSeq(), s.EndGen(), nil)
	if e := s.Timeline(ch).Epoch; e != e0 {
		t.Errorf("a page reaching the window moved the epoch %d → %d", e0, e)
	}
	s.Upsert(ch, slack.Message{Type: "message", TS: "1700000095.000100", Text: "mine, confirmed", ClientMsgID: "cid-x"})
	s.SetLatestReadAt(ch, page("1700000090.000100", "1700000091.000100"), true, s.LiveSeq(), s.EndGen(), map[string]bool{"1700000095.000100": true})
	e1 := s.Timeline(ch).Epoch
	if e1 == e0 {
		t.Error("a page past the window's end (the viewer's send aside) kept the epoch")
	}
	if !s.Holds(ch, "1700000095.000100", "") {
		t.Error("the viewer's send went with the old window")
	}
	s.ResetReachedEnd(nil)
	s.SetLatestReadAt(ch, page("1700000091.000100", "1700000099.000100"), true, s.LiveSeq(), s.EndGen(), nil)
	if e := s.Timeline(ch).Epoch; e != e1 {
		t.Errorf("a page reaching the stale end moved the epoch %d → %d", e1, e)
	}
}

// msgsAt is messages with ts "1700000<i>.000100" for i in [lo, hi), each
// i a second apart (synthetic).
func msgsAt(lo, hi int) []slack.Message {
	var out []slack.Message
	for i := lo; i < hi; i++ {
		out = append(out, slack.Message{TS: tsAt(i), User: "U1", Text: "synthetic"})
	}
	return out
}

func tsAt(i int) string { return fmt.Sprintf("17000%05d.000100", i) }

// TestWindowsAreSlices: a stretch of history apart from the newest
// messages is a window of its own (Slack's channelHistory slices, invH
// insert/union): the timeline doesn't take it, Find and Mutate reach its
// messages, pages that meet it join it, and it joins the timeline only
// once the two meet (a newer page reaching it, the timeline paging back to
// it, or a page that reaches the newest message).
func TestWindowsAreSlices(t *testing.T) {
	s := New("")
	s.SetLatest("C1", msgsAt(900, 950), true) // the newest 50
	// a jump far back: the window around 100
	if _, merged := s.AddWindow("C1", msgsAt(72, 128), tsAt(72), tsAt(127), true, true, 0); merged {
		t.Fatalf("a window far from the newest joined the timeline")
	}
	if tl := s.Timeline("C1"); len(tl.Msgs) != 50 || tl.Msgs[0].TS != tsAt(900) {
		t.Errorf("the timeline took the window: %d messages from %s", len(tl.Msgs), tl.Msgs[0].TS)
	}
	if _, ok := s.Find("C1", tsAt(100)); !ok {
		t.Errorf("Find doesn't reach a window's message")
	}
	if _, ok := s.Mutate("C1", tsAt(100), func(m *slack.Message) { m.Text = "edited" }); !ok {
		t.Errorf("Mutate doesn't reach a window's message")
	}
	if w, ok := s.WindowAt("C1", tsAt(100)); !ok || len(w.Msgs) != 56 || !w.HasOlder || w.Msgs[28].Text != "edited" {
		t.Errorf("WindowAt: %d messages, older %v, ok %v", len(w.Msgs), w.HasOlder, ok)
	}
	// the page before it (requestOlder: latest its start, inclusive) joins it
	w, merged := s.AddWindow("C1", msgsAt(44, 73), "", tsAt(72), true, true, 0)
	if merged || w.Start != tsAt(44) || w.End != tsAt(127) || len(w.Msgs) != 84 {
		t.Errorf("the older page: window %s…%s, %d messages, merged %v; want one window 44…127", w.Start, w.End, len(w.Msgs), merged)
	}
	if tl := s.Timeline("C1"); len(tl.Msgs) != 50 {
		t.Errorf("an older page of the window reached the timeline: %d messages", len(tl.Msgs))
	}
	// the timeline paging back to the window: they're one
	s.PrependOlder("C1", msgsAt(120, 900), true)
	if _, ok := s.WindowAt("C1", tsAt(100)); ok {
		t.Errorf("the window stayed apart from the timeline that grew back to it")
	}
	if tl := s.Timeline("C1"); tl.Msgs[0].TS != tsAt(44) || !tl.HasMore || len(tl.Msgs) != 906 {
		t.Errorf("the timeline after it met the window: %d messages from %s (more %v), want 906 from 44", len(tl.Msgs), tl.Msgs[0].TS, tl.HasMore)
	}
	// a window whose newer page reaches the newest messages joins them
	s2 := New("")
	s2.SetLatest("C2", msgsAt(500, 550), true)
	s2.AddWindow("C2", msgsAt(400, 456), "", "", true, true, 0)
	if _, merged := s2.AddWindow("C2", msgsAt(455, 510), tsAt(455), "", true, true, 0); !merged {
		t.Errorf("a newer page meeting the timeline didn't join it")
	}
	if tl := s2.Timeline("C2"); tl.Msgs[0].TS != tsAt(400) || len(tl.Msgs) != 150 {
		t.Errorf("the timeline after the window met it: %d messages from %s, want 150 from 400", len(tl.Msgs), tl.Msgs[0].TS)
	}
	// a page that reaches the newest message is the timeline's, with no
	// timeline yet too
	s3 := New("")
	if _, merged := s3.AddWindow("C3", msgsAt(10, 40), "", "", true, false, 0); !merged || s3.Timeline("C3") == nil {
		t.Errorf("a window reaching the newest message isn't the timeline")
	}
	s.Remove("C1", tsAt(60))
	if _, ok := s.Find("C1", tsAt(60)); ok {
		t.Errorf("Remove left the message")
	}
}

// TestWindowReadsMergeLive: a window's answers are a read like the
// timeline's (SetLatestRead, PrependOlderSince): a message deleted while
// the calls were out stays out (Slack's addMessagesFromHistory drops what
// was deleted locally), and a read's newer revision of a message reaches
// a window's copy (spreadLocked). Synthetic messages.
func TestWindowReadsMergeLive(t *testing.T) {
	s := New("")
	s.SetLatest("C1", msgsAt(900, 950), true)
	since := s.LiveSeq()
	s.NoteRemove("C1", tsAt(100)) // deleted while the window's calls were out
	s.AddWindow("C1", msgsAt(72, 128), tsAt(72), tsAt(127), true, true, since)
	w, ok := s.WindowAt("C1", tsAt(100))
	if !ok {
		t.Fatalf("no window around %s", tsAt(100))
	}
	for _, m := range w.Msgs {
		if m.TS == tsAt(100) {
			t.Errorf("the window took back %s, deleted while its calls were out", m.TS)
		}
	}
	if len(w.Msgs) != 55 || w.Start != tsAt(72) || w.End != tsAt(127) {
		t.Errorf("window %s…%s with %d messages; want 72…127 and 55 messages", w.Start, w.End, len(w.Msgs))
	}
	// a newer revision a read brings (the newest page re-read with an edit
	// of a message a window also holds) reaches the window's copy
	edited := msgsAt(110, 111)
	edited[0].Text = "synthetic, edited"
	edited[0].Edited = &slack.Edited{User: "U1", TS: tsAt(111)}
	s.PutFetched("C1", edited, s.LiveSeq())
	w, _ = s.WindowAt("C1", tsAt(110))
	for _, m := range w.Msgs {
		if m.TS == tsAt(110) && m.Text != "synthetic, edited" {
			t.Errorf("the window's copy of %s after a read brought its edit: %q", m.TS, m.Text)
		}
	}
}

// TestHeldWindowsStay: a window a list shows (HoldWindow) is never
// dropped by the cap on windows, nor by an eviction of its conversation's
// whole history; released, it's an ordinary window again. Slack's slices
// stay until their own channel's truncateChannelHistory. Synthetic.
func TestHeldWindowsStay(t *testing.T) {
	s := New("")
	release := s.HoldWindow("C0", tsAt(100))
	s.AddWindow("C0", msgsAt(72, 128), tsAt(72), tsAt(127), true, true, 0)
	for i := 1; i <= maxWindows+2; i++ { // jumps in other conversations
		ch := fmt.Sprintf("C%d", i)
		s.AddWindow(ch, msgsAt(72, 128), tsAt(72), tsAt(127), true, true, 0)
	}
	if _, ok := s.WindowAt("C0", tsAt(100)); !ok {
		t.Fatalf("the cap dropped a window a list holds")
	}
	if _, ok := s.WindowAt("C1", tsAt(100)); ok {
		t.Errorf("the cap kept the least recently used window too")
	}
	release()
	release() // twice is fine
	// windows newer than C0's last use (the WindowAt above)
	for i := 0; i < maxWindows; i++ {
		s.AddWindow(fmt.Sprintf("D%d", i), msgsAt(72, 128), tsAt(72), tsAt(127), true, true, 0)
	}
	if _, ok := s.WindowAt("C0", tsAt(100)); ok {
		t.Errorf("a released window outlived the cap")
	}
}

// TestWindowReachingNewestIsAnEpoch: a jump window that reaches the
// newest messages with no timeline loaded becomes the timeline, a window
// of its own as a newest page's read makes one (SetLatestReadAt): a new
// Epoch, its end as of the resets so far (EndGen). It came with neither,
// so a list holding another window's messages kept them in front of it
// (takeNewest merges a page of its own epoch), and a catch-up took its end
// for one read before the last reset.
func TestWindowReachingNewestIsAnEpoch(t *testing.T) {
	s := New("")
	s.SetLatest("C2", msgsAt(1, 3), false) // another channel's window: epochs count from it
	s.ResetReachedEnd(nil)
	if _, merged := s.AddWindow("C1", msgsAt(100, 140), tsAt(100), tsAt(139), true, false, 0); !merged {
		t.Fatal("a window reaching the newest messages stayed a window")
	}
	tl, other := s.Timeline("C1"), s.Timeline("C2")
	if tl == nil || other == nil {
		t.Fatalf("timelines: C1 %v, C2 %v", tl != nil, other != nil)
	}
	if tl.Epoch == 0 || tl.Epoch == other.Epoch {
		t.Errorf("the timeline the window made has epoch %d (another channel's %d): not a window of its own", tl.Epoch, other.Epoch)
	}
	if tl.EndGen != s.EndGen() {
		t.Errorf("its EndGen is %d after %d resets", tl.EndGen, s.EndGen())
	}
}

// TestThreadHistoryLikeSlack replays page sequences through the thread
// history (thread_slices.go) and holds every state to what Slack's own
// reducer made of them: client-boot 6Yed (addTimestamps, removeTimestamp,
// resetReachedEnd, truncateChannelHistory) over om2Z's slices, and dTxY's
// getPotentiallyOutdatedTimestamps at a dozen start timestamps, run in
// node by tools/oracles/thread_history.cjs on build 35b42de8b870
// (2026-11-19). The cases are a pane opened at the root and paged to the
// end with live replies after it, one opened around a reply and paged
// back to the start with a live reply past its end, two jumps bridged by
// pages, the newest page alone (threads_perf_quality) with a disconnect,
// deletions, and a truncation past 1,050 timestamps.
func TestThreadHistoryLikeSlack(t *testing.T) {
	b, err := os.ReadFile("testdata/thread_history_slack.json")
	if err != nil {
		t.Fatal(err)
	}
	var snap struct {
		Select []string `json:"select"`
		Cases  []struct {
			Name   string              `json:"name"`
			Ops    [][]json.RawMessage `json:"ops"`
			States []struct {
				Slices [][]any `json:"slices"`
				RS     string  `json:"rs"`
				RE     string  `json:"re"`
				Pre    bool    `json:"pre"`
				Sel    [][]any `json:"sel"`
			} `json:"states"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(b, &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Cases) == 0 {
		t.Fatal("no cases")
	}
	ts := func(i int) string { return fmt.Sprintf("%d.000100", 1700000000+i) }
	const ch, root = "C1", "1700000000.000100"
	k := ch + "/" + root
	flag := func(v tbool) string {
		switch v {
		case tTrue:
			return "true"
		case tFalse:
			return "false"
		}
		return "unset" // Slack's undefined; resetReachedEnd's null reads the same to every check
	}
	for _, c := range snap.Cases {
		t.Run(c.Name, func(t *testing.T) {
			s := New(t.TempDir())
			for i, op := range c.Ops {
				var kind string
				if err := json.Unmarshal(op[0], &kind); err != nil {
					t.Fatal(err)
				}
				var idx []int
				var one int
				if len(op) > 1 {
					if json.Unmarshal(op[1], &idx) != nil {
						_ = json.Unmarshal(op[1], &one)
					}
				}
				tss := make([]string, len(idx))
				for j, x := range idx {
					tss[j] = ts(x)
				}
				var bounds struct {
					Oldest  *int            `json:"oldest"`
					Latest  *int            `json:"latest"`
					HasMore json.RawMessage `json:"hasMore"`
				}
				if len(op) > 2 {
					_ = json.Unmarshal(op[2], &bounds)
				}
				pb := ThreadPageBounds{}
				if bounds.Oldest != nil {
					pb.Oldest = ts(*bounds.Oldest)
				}
				if bounds.Latest != nil {
					pb.Latest = ts(*bounds.Latest)
				}
				var ends struct {
					Start *bool `json:"hasMoreStart"`
					End   *bool `json:"hasMoreEnd"`
				}
				if json.Unmarshal(bounds.HasMore, &pb.HasMore) != nil && json.Unmarshal(bounds.HasMore, &ends) == nil && ends.Start != nil {
					pb.Ends, pb.HasMoreStart, pb.HasMoreEnd = true, *ends.Start, ends.End != nil && *ends.End
				}
				s.mu.Lock()
				switch kind {
				case "add":
					s.addTimestampsLocked(k, tss, pb)
				case "live":
					s.addTimestampsLocked(k, tss, ThreadPageBounds{NoBounds: true})
				case "remove":
					s.removeTimestampLocked(k, ts(one))
				case "reset":
				case "truncate":
					// the messages store holds the listed replies, as reads left them
					var th []slack.Message
					for _, sl := range s.threadHist[k].slices {
						for _, x := range sl.tss {
							th = append(th, slack.Message{TS: x, ThreadTS: root})
						}
					}
					s.threads[k] = th
				default:
					t.Fatalf("op %d: unknown %q", i, kind)
				}
				s.mu.Unlock()
				switch kind {
				case "reset":
					s.ResetThreadReachedEnd(ch, root)
				case "truncate":
					s.TruncateThread(ch, root, false)
				}
				want := c.States[i]
				s.mu.RLock()
				a := s.threadHist[k]
				var got [][]any
				rs, re, pre := "unset", "unset", false
				if a != nil {
					for _, sl := range a.slices {
						first, last := "", ""
						if len(sl.tss) > 0 {
							first, last = sl.tss[0], sl.tss[len(sl.tss)-1]
						}
						got = append(got, []any{sl.start, sl.end, float64(len(sl.tss)), first, last})
					}
					rs, re, pre = flag(a.reachedStart), flag(a.reachedEnd), a.prevReachedEnd
				}
				s.mu.RUnlock()
				wantRE := want.RE
				if wantRE == "null" {
					wantRE = "unset"
				}
				if fmt.Sprint(got) != fmt.Sprint(want.Slices) || rs != want.RS || re != wantRE || pre != want.Pre {
					t.Fatalf("after op %d (%s): slices %v reachedStart %s reachedEnd %s prevReachedEnd %v;\nSlack's %v %s %s %v",
						i, kind, got, rs, re, pre, want.Slices, want.RS, want.RE, want.Pre)
				}
				for j, at := range snap.Select {
					sl, _ := s.ThreadSliceAt(ch, root, at)
					var g []any
					if !sl.Empty() || sl.ReachedStart || sl.ReachedEnd {
						first, last := "", ""
						if len(sl.TSs) > 0 {
							first, last = sl.TSs[0], sl.TSs[len(sl.TSs)-1]
						}
						g = []any{sl.Start, sl.End, float64(len(sl.TSs)), first, last, sl.ReachedStart, sl.ReachedEnd, sl.PrevReachedEnd}
					}
					w := want.Sel[j]
					if len(w) == 8 && w[0] == "" && w[1] == "" && w[2] == float64(0) && w[5] == false && w[6] == false && w[7] == false {
						w = nil // {...f, prevReachedEnd: false}: the empty slice still
					}
					if fmt.Sprint(g) != fmt.Sprint(w) {
						t.Errorf("after op %d (%s), the slice at %q: %v; Slack's %v", i, kind, at, g, w)
					}
				}
			}
		})
	}
}

// TestThreadPageKeepsRootOutOfSlice: a page short of the thread's start
// lists its replies but not the root (requestReplies drops it), while the
// messages store keeps the root's copy for the pane (rootMsg); a live
// reply past a slice that stops short of the end makes a slice of its
// own and leaves the pane's slice as it was.
func TestThreadPageKeepsRootOutOfSlice(t *testing.T) {
	s := New(t.TempDir())
	const ch, root = "C1", "1700000000.000100"
	ts := func(i int) string { return fmt.Sprintf("%d.000100", 1700000000+i) }
	msgs := []slack.Message{{TS: root, ThreadTS: root, ReplyCount: 999, Text: "root"}}
	var tss []string
	for i := 500; i <= 527; i++ {
		msgs = append(msgs, slack.Message{TS: ts(i), ThreadTS: root, Text: "r"})
		tss = append(tss, ts(i))
	}
	s.AddThreadPageSince(ch, root, msgs, tss, ThreadPageBounds{Oldest: ts(500), HasMore: true}, s.LiveSeq())
	sl, ok := s.ThreadSliceAt(ch, root, ts(510))
	if !ok || len(sl.TSs) != 28 || sl.TSs[0] != ts(500) || sl.ReachedStart || sl.ReachedEnd {
		t.Fatalf("the slice at reply 510: %d timestamps from %v, start %v end %v", len(sl.TSs), sl.TSs, sl.ReachedStart, sl.ReachedEnd)
	}
	th, _ := s.Thread(ch, root)
	if len(th) != 29 || th[0].TS != root {
		t.Fatalf("the messages store holds %d of the thread, first %q; want the root and 28 replies", len(th), th[0].TS)
	}
	s.AddReply(ch, slack.Message{TS: ts(1000), ThreadTS: root, Text: "live"})
	if got, _ := s.ThreadSliceAt(ch, root, ts(510)); len(got.TSs) != 28 {
		t.Errorf("a live reply past the slice's end changed it: %d timestamps", len(got.TSs))
	}
	if got, _ := s.ThreadSliceAt(ch, root, ts(1000)); len(got.TSs) != 1 || got.TSs[0] != ts(1000) {
		t.Errorf("the live reply's own slice: %v", got.TSs)
	}
	if msgs := s.ThreadSliceMsgs(ch, root, sl); len(msgs) != 28 || msgs[0].TS != ts(500) {
		t.Errorf("the slice's messages: %d, first %q", len(msgs), msgs[0].TS)
	}
	// closing it in a public channel the viewer isn't in drops it whole
	if !s.TruncateThread(ch, root, true) || s.ThreadHeld(ch, root) {
		t.Error("removeAllTimestamps kept the thread's history")
	}
	if _, ok := s.Thread(ch, root); ok {
		t.Error("removeAllTimestamps kept the thread's replies")
	}
}

// TestResetReachedEndCoversThreads: the slow connect's one reset
// (ResetReachedEnd, history-gap's) makes every thread history's end stale
// along with the channels' windows, as Slack's resetReachedEnd({}) covers
// every key: the pane keeps its slice (prevReachedEnd), a reply the socket
// brings after it makes a slice of its own, and the read past the old end
// that reaches the thread's end joins it.
func TestResetReachedEndCoversThreads(t *testing.T) {
	s := New(t.TempDir())
	const ch, root = "C1", "1700000000.000100"
	ts := func(i int) string { return fmt.Sprintf("%d.000100", 1700000000+i) }
	s.SetLatest(ch, []slack.Message{{TS: root, ThreadTS: root, ReplyCount: 3}}, false) // the channel's window
	msgs := []slack.Message{{TS: root, ThreadTS: root, ReplyCount: 3}}
	tss := []string{root}
	for i := 1; i <= 3; i++ {
		msgs = append(msgs, slack.Message{TS: ts(i), ThreadTS: root})
		tss = append(tss, ts(i))
	}
	s.AddThreadPageSince(ch, root, msgs, tss, ThreadPageBounds{Oldest: root, HasMore: false}, s.LiveSeq())
	s.AddThreadPageSince(ch, root, msgs[:1], []string{root}, ThreadPageBounds{Latest: root, HasMore: false}, s.LiveSeq())
	if sl, _ := s.ThreadSliceAt(ch, root, root); !sl.ReachedEnd || !sl.ReachedStart || len(sl.TSs) != 4 {
		t.Fatalf("before the gap: %d timestamps, reachedStart %v reachedEnd %v; want the whole thread", len(sl.TSs), sl.ReachedStart, sl.ReachedEnd)
	}
	if n := s.ResetReachedEnd(nil); n != 2 {
		t.Errorf("the reset covered %d, want the channel's window and the thread's history", n)
	}
	if _, _, stale := s.EndOf(ch); !stale {
		t.Error("the channel's window end isn't stale")
	}
	sl, _ := s.ThreadSliceAt(ch, root, root)
	if sl.ReachedEnd || !sl.PrevReachedEnd || len(sl.TSs) != 4 {
		t.Fatalf("after the reset: %d timestamps, reachedEnd %v prevReachedEnd %v; want the slice kept, its end stale", len(sl.TSs), sl.ReachedEnd, sl.PrevReachedEnd)
	}
	s.AddReply(ch, slack.Message{TS: ts(5), ThreadTS: root}) // the socket's reply after the connect
	if sl, _ := s.ThreadSliceAt(ch, root, root); len(sl.TSs) != 4 {
		t.Errorf("the socket's reply past the stale end joined the pane's slice: %v", sl.TSs)
	}
	// the pane's read past the old end reaches the thread's end
	page := []slack.Message{{TS: root, ThreadTS: root}, {TS: ts(3), ThreadTS: root}, {TS: ts(4), ThreadTS: root}, {TS: ts(5), ThreadTS: root}}
	s.AddThreadPageSince(ch, root, page, []string{ts(3), ts(4), ts(5)}, ThreadPageBounds{Oldest: ts(3), HasMore: false}, s.LiveSeq())
	sl, _ = s.ThreadSliceAt(ch, root, root)
	if !sl.ReachedEnd || sl.PrevReachedEnd || len(sl.TSs) != 6 {
		t.Errorf("after the read: %d timestamps, reachedEnd %v prevReachedEnd %v; want the gap's reply and the socket's joined, the end reached", len(sl.TSs), sl.ReachedEnd, sl.PrevReachedEnd)
	}
	if all, _, _, _, _ := s.ThreadHistory(ch, root); len(all) != 1 {
		t.Errorf("%d slices after the read, want one", len(all))
	}
}

func decodeMsg(t *testing.T, s string) slack.Message {
	t.Helper()
	var m slack.Message
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// A copy says whether it had a "subscribed" of its own: what Slack's
// slurpThreadSubscriptions (hasOwnProperty) goes by.
func testMessageSubscribedSet(t *testing.T) {
	for _, c := range []struct {
		json     string
		set, sub bool
	}{
		{`{"ts":"1.000001"}`, false, false},
		{`{"ts":"1.000001","subscribed":false}`, true, false},
		{`{"ts":"1.000001","subscribed":true,"last_read":"1.000002"}`, true, true},
		{`{"ts":"1.000001","subscribed":null}`, false, false},
	} {
		m := decodeMsg(t, c.json)
		if m.SubscribedSet != c.set || m.Subscribed != c.sub {
			t.Errorf("%s: set %v subscribed %v, want %v %v", c.json, m.SubscribedSet, m.Subscribed, c.set, c.sub)
		}
	}
}

// A thread's subscription, as Slack's threadSub store keeps it apart from
// the messages: a copy with its own "subscribed" sets it, a copy without
// one (the socket's message_changed) leaves it, every cached copy of the
// root reads it, and a fetch sent before a subscription event doesn't
// undo the event.
func TestThreadSubsLikeSlack(t *testing.T) {
	s := New("")
	const ch, root = "C1", "1700000000.000100"
	const r1, r2, r3 = "1700000060.000100", "1700000120.000100", "1700000180.000100"

	// nothing known: the copy's own fields
	own := slack.Message{TS: root, ThreadTS: root, Subscribed: true, LastRead: r1}
	if got := s.ThreadSubOf(ch, &own); !got.Subscribed || got.LastRead != r1 {
		t.Errorf("no subscription known: %+v, want the copy's own", got)
	}

	// the socket's message_changed for the root has no "subscribed"
	edited := decodeMsg(t, `{"type":"message","ts":"`+root+`","thread_ts":"`+root+`","text":"edited","reply_count":2}`)
	s.SlurpSub(ch, &edited)
	if sub, ok := s.ThreadSub(ch, root); ok {
		t.Errorf("a copy without subscribed set the subscription %+v", sub)
	}

	// a replies answer's root has one: the subscription
	since := s.SubSeq()
	fetched := []slack.Message{decodeMsg(t, `{"type":"message","ts":"`+root+`","thread_ts":"`+root+`","subscribed":true,"last_read":"`+r1+`"}`)}
	s.SyncSubs(ch, since, fetched)
	if sub, ok := s.ThreadSub(ch, root); !ok || !sub.Subscribed || sub.LastRead != r1 {
		t.Fatalf("after the replies answer: %+v %v, want followed, read to r1", sub, ok)
	}
	// and every copy reads it, the edited one included
	if got := s.ThreadSubOf(ch, &edited); !got.Subscribed || got.LastRead != r1 {
		t.Errorf("the edited copy reads %+v, want the thread's subscription", got)
	}
	s.SlurpSub(ch, &edited)
	if sub, _ := s.ThreadSub(ch, root); !sub.Subscribed || sub.LastRead != r1 {
		t.Errorf("a later message_changed without subscribed changed it to %+v", sub)
	}

	// thread_marked while a fetch is out: the answer, older, keeps the mark
	since = s.SubSeq()
	s.SetThreadSub(ch, root, func(x *ThreadSub) { x.LastRead = r2 })
	s.SyncSubs(ch, since, fetched) // answered read to r1
	if sub, _ := s.ThreadSub(ch, root); !sub.Subscribed || sub.LastRead != r2 {
		t.Errorf("a fetch sent before thread_marked undid it: %+v", sub)
	}
	// a fetch sent after it stands, unfollowed included
	s.SyncSubs(ch, s.SubSeq(), []slack.Message{decodeMsg(t, `{"ts":"`+root+`","subscribed":false}`)})
	if sub, _ := s.ThreadSub(ch, root); sub.Subscribed || sub.LastRead != "" {
		t.Errorf("after a later answer with subscribed false: %+v", sub)
	}

	// an event for a thread with no subscription yet starts from the
	// cached root (the thread's copy, from conversations.replies) and
	// writes every copy
	const other = "1700000300.000100"
	s.SetThread(ch, other, []slack.Message{{TS: other, ThreadTS: other, Subscribed: true, LastRead: r1}})
	s.SetLatest(ch, []slack.Message{{TS: other, ThreadTS: other}}, false)
	s.SetThreadSub(ch, other, func(x *ThreadSub) { x.LastRead = r3 })
	if sub, _ := s.ThreadSub(ch, other); !sub.Subscribed || sub.LastRead != r3 {
		t.Errorf("thread_marked on a thread nothing fetched yet: %+v, want followed, read to r3", sub)
	}
	if m, _ := s.Find(ch, other); !m.Subscribed || m.LastRead != r3 {
		t.Errorf("the channel's copy reads subscribed %v, last read %q", m.Subscribed, m.LastRead)
	}
}

func testNamesBotsAndExtConvsCache(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	s.PutName("C9", "elsewhere")
	s.PutBot("B1", BotInfo{Name: "bot", Icon: "https://img.example/b.png"})
	s.PutUsers([]slack.User{{ID: "U1", Name: "al", Profile: slack.Profile{DisplayName: "Alice"}}})
	s.PutExtConv(slack.Conversation{ID: "D9", IsIM: true, User: "U1"})
	if s.ChannelName("D9") != "Alice" {
		t.Error("ext IM name")
	}
	if _, ok := s.Conv("D9"); ok {
		t.Error("ext conv must not be a sidebar conv")
	}
	if err := s.SaveCache(); err != nil {
		t.Fatal(err)
	}
	s2 := New(dir)
	s2.LoadCache()
	if s2.ChannelName("C9") != "elsewhere" {
		t.Error("channel name not cached")
	}
	if b, ok := s2.Bot("B1"); !ok || b.Icon == "" {
		t.Error("bot not cached")
	}
	if s2.ChannelName("D9") != "D9" {
		t.Error("ext convs are memory-only")
	}
	chans, _, _ := s2.TakeMissing()
	if len(chans) != 1 || chans[0] != "D9" {
		t.Errorf("missing = %v", chans)
	}
}

// A bot this session stored, or found gone, before meta.json was read
// keeps that answer: LoadCache merges the disk's bots in under it (the
// session's is newer, and nothing asks for a bot twice in a session).
func testLoadCacheKeepsSessionBots(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	s.PutBot("B1", BotInfo{Name: "older"})
	s.PutBot("B2", BotInfo{Name: "cached"})
	s.PutBot("B3", BotInfo{Name: "gone since"})
	if err := s.SaveCache(); err != nil {
		t.Fatal(err)
	}
	s2 := New(dir)
	s2.PutBot("B1", BotInfo{Name: "newer"}) // answered while meta.json was decoding
	s2.PutBot("B4", BotInfo{Name: "fresh"}) // a bot meta.json doesn't hold
	s2.PutNonexistentBots([]string{"B3"})
	s2.LoadCache()
	for id, want := range map[string]string{"B1": "newer", "B2": "cached", "B4": "fresh"} {
		if b, ok := s2.Bot(id); !ok || b.Name != want {
			t.Errorf("%s = %+v %v, want %q", id, b, ok, want)
		}
	}
	if _, ok := s2.Bot("B3"); ok || !s2.BotNonexistent("B3") {
		t.Error("a bot this session found gone came back from the disk cache")
	}
}
