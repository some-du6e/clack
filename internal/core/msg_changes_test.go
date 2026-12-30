package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// The message change table (msg_changes.go) keeps each message's latest
// "update" or "delete", stamps every event with its place in the order
// before any subscriber gets it, keeps a reactions update's rest from the
// change before, and says when a reader is further behind than it names.
func TestMessageChangeTable(t *testing.T) {
	a := New(slack.New(slack.Creds{Token: "xoxc-test"}), store.New(""))
	evs, stop := a.Subscribe()
	defer stop()
	const ch, ts = "C1", "1.000001"
	start := a.MessageChangeSeq()
	a.emit(Event{Type: "update", Channel: ch, TS: ts, Msg: &Message{TS: ts, Text: "a"}})
	a.emit(Event{Type: "message", Channel: ch, TS: "2.000001"}) // a new message isn't a change
	a.emit(Event{Type: "update", Name: UpdateReactions, Channel: ch, TS: ts,
		Msg: &Message{TS: ts, Text: "the channel's copy", Reactions: []Reaction{{Name: "tada", Count: 1}}}})
	for _, want := range []uint64{start + 1, 0, start + 2} {
		if ev := <-evs; ev.Seq != want {
			t.Errorf("%s event stamped %d, want %d", ev.Type, ev.Seq, want)
		}
	}
	c, ok := a.MessageChange(ch, ts)
	if !ok || c.Seq != start+2 || c.FullSeq != start+1 || c.Deleted || c.Msg == nil || c.Msg.Text != "a" || len(c.Msg.Reactions) != 1 {
		t.Fatalf("after an update and a reaction: %+v (%v)", c, ok)
	}
	// a copy from before both takes the whole message; one from between
	// them only the reactions
	if m, _ := a.ChangedMessage(ch, ts, &c, &Message{TS: ts, Text: "older"}, start); m.Text != "a" {
		t.Errorf("a copy older than the edit drew %q", m.Text)
	}
	if m, _ := a.ChangedMessage(ch, ts, &c, &Message{TS: ts, Text: "mine"}, start+1); m.Text != "mine" || len(m.Reactions) != 1 {
		t.Errorf("a copy with the edit drew %q %+v", m.Text, m.Reactions)
	}
	keys, now, ok := a.MessageChangedSince(start)
	if !ok || now != start+2 || len(keys) != 2 || keys[0] != (MsgKey{ch, ts}) || keys[1] != keys[0] {
		t.Errorf("MessageChangedSince(%d) = %v, %d, %v", start, keys, now, ok)
	}
	if keys, _, ok := a.MessageChangedSince(now); !ok || len(keys) != 0 {
		t.Errorf("nothing changed since %d: %v %v", now, keys, ok)
	}
	a.emit(Event{Type: "delete", Channel: ch, TS: ts})
	if c, _ := a.MessageChange(ch, ts); !c.Deleted || c.Msg != nil || c.RemoveSeq != c.Seq || c.Seq != start+3 {
		t.Errorf("after the delete: %+v", c)
	}
	// the latest maxChangeCopies changes keep their message, older ones
	// don't (the store has it)
	a.emit(Event{Type: "update", Channel: ch, TS: "3.000001", Msg: &Message{TS: "3.000001", Text: "kept"}})
	for i := 0; i < maxChangeCopies; i++ {
		a.emit(Event{Type: "update", Channel: "C2", TS: fmt.Sprintf("%d.000001", 10+i), Msg: &Message{Text: "other"}})
	}
	if c, ok := a.MessageChange(ch, "3.000001"); !ok || c.Msg != nil || c.Seq == 0 {
		t.Errorf("a change %d changes ago still keeps its copy: %+v", maxChangeCopies, c)
	}
	if _, _, ok := a.MessageChangedSince(start); !ok {
		t.Error("a reader fewer than maxRecentChanges behind was told to look everything up")
	}
	for i := 0; i < maxRecentChanges; i++ {
		a.emit(Event{Type: "update", Channel: "C3", TS: "1.000001", Msg: &Message{Text: "busy"}})
	}
	if _, _, ok := a.MessageChangedSince(start); ok {
		t.Error("a reader more than maxRecentChanges behind was named the changes")
	}
	if c, ok := a.MessageChange(ch, ts); !ok || !c.Deleted {
		t.Errorf("the table lost the delete under other changes: %+v %v", c, ok)
	}
}

// Past maxChangeKeys messages the table forgets the ones changed longest
// ago, and its floor says how far.
func TestMessageChangeTableForgets(t *testing.T) {
	a := New(slack.New(slack.Creds{Token: "xoxc-test"}), store.New(""))
	for i := 0; i <= maxChangeKeys; i++ {
		a.emit(Event{Type: "delete", Channel: "C1", TS: fmt.Sprintf("%d.000001", 100+i)})
	}
	f := a.MessageChangeFloor()
	if f == 0 {
		t.Fatal("no floor after more than maxChangeKeys messages")
	}
	if _, ok := a.MessageChange("C1", "100.000001"); ok {
		t.Error("the first message is still known")
	}
	if c, ok := a.MessageChange("C1", fmt.Sprintf("%d.000001", 100+maxChangeKeys)); !ok || c.Seq <= f {
		t.Errorf("the latest message: %+v %v, floor %d", c, ok, f)
	}
}

// A reaction to a message the store holds only as fetched by id (an
// Activity entry's, from a conversation nobody opened) changes that copy
// and goes out as an "update", as Slack's reactions reducer reaches every
// message of its store (store/fetched.go).
func TestReactionReachesFetchedMessage(t *testing.T) {
	a := New(slack.New(slack.Creds{Token: "xoxc-test"}), store.New(""))
	const ch, ts = "C0LIVE0001", "1762790200.000100"
	a.S.PutFetched(ch, []slack.Message{{Type: "message", TS: ts, User: "U2", Text: "a synthetic mention"}}, a.S.LiveSeq())
	start := a.MessageChangeSeq()
	raw, _ := json.Marshal(map[string]any{"type": "reaction_added", "user": "U1", "reaction": "tada",
		"item": map[string]any{"type": "message", "channel": ch, "ts": ts}})
	a.Inject(slack.Event{Type: "reaction_added", Raw: raw})
	c, ok := a.MessageChange(ch, ts)
	if !ok || c.Seq != start+1 || c.Msg == nil || len(c.Msg.Reactions) != 1 {
		t.Fatalf("the reaction left %+v (%v); want one reactions update", c, ok)
	}
	if m, ok := a.S.FindHeld(ch, ts); !ok || len(m.Reactions) != 1 || m.Reactions[0].Name != "tada" {
		t.Errorf("the fetched copy: %v %+v", ok, m.Reactions)
	}
}

// A reaction that lands while messages.list is out reaches the answer:
// the hydrate replays it on the copy it keeps (store/reacts.go), the
// first time a message is fetched (no copy for the reaction to change
// then) and after, and a reaction the answer already counts isn't counted
// twice.
func TestHydrateKeepsReactionsDuringFetch(t *testing.T) {
	a, f := testApp(t)
	const ch, ts = "C1", "1762790300.000100"
	react := func(typ, user string) {
		raw, _ := json.Marshal(map[string]any{"type": typ, "user": user, "reaction": "+1",
			"item": map[string]any{"type": "message", "channel": ch, "ts": ts}})
		a.Inject(slack.Event{Type: typ, Raw: raw})
	}
	answer := func(users ...string) string {
		us, _ := json.Marshal(users)
		return fmt.Sprintf(`{"ok":true,"messages":{"C1":[{"ts":%q,"user":"U1","text":"a synthetic poll",
			"reactions":[{"name":"+1","count":%d,"users":%s}]}]}}`, ts, len(users), us)
	}
	count := func(m slack.Message) (int, []string) {
		for _, r := range m.Reactions {
			if r.Name == "+1" {
				return r.Count, r.Users
			}
		}
		return 0, nil
	}
	want := map[string][]string{ch: {ts}}
	// the first fetch: U2 reacts while it's out, the answer predates it
	f.reply["messages.list"] = answer("U1")
	f.hooks["messages.list"] = func(url.Values) { react("reaction_added", "U2") }
	got := a.hydrate(context.Background(), want)
	if n, us := count(got[ch+"/"+ts]); n != 2 || len(us) != 2 {
		t.Fatalf("first fetch: +1 x%d %v, want U1 and U2's", n, us)
	}
	// again: U1 takes theirs back meanwhile; the answer still has it
	f.reply["messages.list"] = answer("U1", "U2")
	f.hooks["messages.list"] = func(url.Values) { react("reaction_removed", "U1") }
	got = a.hydrate(context.Background(), want)
	if n, us := count(got[ch+"/"+ts]); n != 1 || len(us) != 1 || us[0] != "U2" {
		t.Errorf("second fetch: +1 x%d %v, want U2's alone", n, us)
	}
	if m, _ := a.S.FindHeld(ch, ts); func() bool { n, _ := count(m); return n != 1 }() {
		t.Errorf("the store kept %+v", m.Reactions)
	}
	// an answer that already counts the reaction made meanwhile
	f.reply["messages.list"] = answer("U2", "U3")
	f.hooks["messages.list"] = func(url.Values) { react("reaction_added", "U3") }
	got = a.hydrate(context.Background(), want)
	if n, _ := count(got[ch+"/"+ts]); n != 2 {
		t.Errorf("third fetch: +1 x%d, want 2 (U3's once)", n)
	}
	// a thread's replies answer replays them too (SetThreadSince)
	const root, reply = "1762790290.000100", "1762790295.000100"
	f.reply["conversations.replies"] = fmt.Sprintf(`{"ok":true,"has_more":false,"messages":[
		{"ts":%q,"thread_ts":%q,"user":"U1","text":"a synthetic root","reply_count":1},
		{"ts":%q,"thread_ts":%q,"user":"U2","text":"a synthetic reply","reactions":[{"name":"+1","count":1,"users":["U1"]}]}]}`, root, root, reply, root)
	f.hooks["conversations.replies"] = func(url.Values) {
		raw, _ := json.Marshal(map[string]any{"type": "reaction_added", "user": "U3", "reaction": "+1",
			"item": map[string]any{"type": "message", "channel": ch, "ts": reply}})
		a.Inject(slack.Event{Type: "reaction_added", Raw: raw})
	}
	if _, err := a.RefreshReplies(context.Background(), ch, root); err != nil {
		t.Fatal(err)
	}
	th, _ := a.S.Thread(ch, root)
	if len(th) != 2 {
		t.Fatalf("the thread: %+v", th)
	}
	if n, us := count(th[1]); n != 2 || len(us) != 2 {
		t.Errorf("the thread's reply: +1 x%d %v, want U1 and U3's", n, us)
	}
}

// Slack's messageChanged takes an entry out of Activity for a tombstone,
// a moderated or a thread_hidden copy, and for an edit that took the
// viewer's mention out (c+16 of previous_message, and not of the new
// copy): the "update" says so (Event.Removes). Other edits, and copies
// without previous_message, don't.
func TestMessageChangedRemoves(t *testing.T) {
	a, _ := testApp(t)
	a.S.SetMyUsergroup("SMINE0001", true)
	a.S.Lock()
	a.S.Prefs.Keywords = []string{"deploy"}
	a.S.Unlock()
	const ch = "C1"
	rich := func(els string) json.RawMessage {
		return json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[` + els + `]}]}]`)
	}
	evs, stop := a.Subscribe()
	defer stop()
	n := 0
	changed := func(prev, now *slack.Message) Event {
		t.Helper()
		n++
		ts := fmt.Sprintf("17627904%02d.000100", n)
		now.TS, now.Type = ts, "message"
		e := map[string]any{"subtype": "message_changed", "hidden": true, "channel": ch, "ts": ts, "message": now}
		if prev != nil {
			prev.TS, prev.Type = ts, "message"
			e["previous_message"] = prev
		}
		a.handle(rtm("message", e))
		ev := next(t, evs, "update")
		if ev.TS != ts {
			t.Fatalf("the update is of %s, want %s", ev.TS, ts)
		}
		return ev
	}
	for _, c := range []struct {
		name      string
		prev, now slack.Message
		want      bool
	}{
		{"tombstone", slack.Message{Text: "<@USELF> hi"}, slack.Message{Subtype: "tombstone", Text: "This message was deleted."}, true},
		{"moderated", slack.Message{Text: "hi"}, slack.Message{Subtype: "moderated"}, true},
		{"thread_hidden", slack.Message{Text: "hi"}, slack.Message{Subtype: "thread_hidden"}, true},
		{"mention edited out", slack.Message{Text: "<@USELF> look"}, slack.Message{Text: "look"}, true},
		{"mention kept", slack.Message{Text: "<@USELF> look"}, slack.Message{Text: "<@USELF> look again"}, false},
		{"never mentioned", slack.Message{Text: "look"}, slack.Message{Text: "look again"}, false},
		{"mention added", slack.Message{Text: "look"}, slack.Message{Text: "<@USELF> look"}, false},
		{"@here edited out", slack.Message{Text: "<!here> look"}, slack.Message{Text: "look"}, true},
		{"@channel edited out of a root", slack.Message{Text: "<!channel> look"}, slack.Message{Text: "look"}, true},
		{"@channel edited out of a reply", slack.Message{Text: "<!channel> look", ThreadTS: "1762780000.000100"},
			slack.Message{Text: "look", ThreadTS: "1762780000.000100"}, false},
		{"@everyone edited out of a root", slack.Message{Text: "<!everyone> look"}, slack.Message{Text: "look"}, true},
		{"my group edited out", slack.Message{Text: "<!subteam^SMINE0001|@devs> look"}, slack.Message{Text: "look"}, true},
		{"another group edited out", slack.Message{Text: "<!subteam^SOTHER001|@ops> look"}, slack.Message{Text: "look"}, false},
		{"keyword edited out", slack.Message{Text: "time to deploy"}, slack.Message{Text: "time to ship"}, true},
		{"keyword in rich text runs split mid-word", slack.Message{Blocks: rich(`{"type":"text","text":"time to dep"},{"type":"text","text":"loy","style":{"bold":true}}`)},
			slack.Message{Blocks: rich(`{"type":"text","text":"time to ship"}`)}, true},
		{"rich mention edited out", slack.Message{Blocks: rich(`{"type":"user","user_id":"USELF"}`)}, slack.Message{Blocks: rich(`{"type":"text","text":"hi"}`)}, true},
		{"blocks emptied: the text isn't read", slack.Message{Text: "<@USELF>", Blocks: json.RawMessage(`[]`)},
			slack.Message{Text: "<@USELF>", Blocks: json.RawMessage(`[]`)}, false},
	} {
		prev, now := c.prev, c.now
		if ev := changed(&prev, &now); ev.Removes != c.want {
			t.Errorf("%s: Removes %v, want %v", c.name, ev.Removes, c.want)
		}
	}
	if ev := changed(nil, &slack.Message{Text: "look"}); ev.Removes {
		t.Error("an edit without previous_message removed the entry")
	}
}

// checkForMentionInMessage with its default options (MentionsViewer) over
// rich text's highlight words: processChunk joins a section's runs into
// one text, so a word split across runs counts, and a color or an emoji
// that is one of the words matches.
func TestMentionsViewerRichKeywords(t *testing.T) {
	a, _ := testApp(t)
	a.S.Lock()
	a.S.Prefs.Keywords = []string{"deploy", "#ff0000", ":fire:", ":wave::skin-tone-3:"}
	a.S.Unlock()
	rich := func(els string) json.RawMessage {
		return json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[` + els + `]}]}]`)
	}
	for _, c := range []struct {
		name string
		m    Message
		want bool
	}{
		{"a word split across runs", Message{Blocks: rich(`{"type":"text","text":"de"},{"type":"text","text":"ploy now"}`)}, true},
		{"a word inside another", Message{Blocks: rich(`{"type":"text","text":"redeployment"}`)}, false},
		{"a link's text", Message{Blocks: rich(`{"type":"link","url":"https://example.com","text":"deploy notes"}`)}, true},
		{"a link's url", Message{Blocks: rich(`{"type":"link","url":"https://deploy.example.com"}`)}, true},
		{"a user element breaks the word", Message{Blocks: rich(`{"type":"text","text":"dep"},{"type":"user","user_id":"U1"},{"type":"text","text":"loy"}`)}, false},
		{"a color", Message{Blocks: rich(`{"type":"color","value":"#FF0000"}`)}, true},
		{"an emoji", Message{Blocks: rich(`{"type":"emoji","name":"fire"}`)}, true},
		{"an emoji with its skin tone", Message{Blocks: rich(`{"type":"emoji","name":"wave","skin_tone":3}`)}, true},
		{"another skin tone", Message{Blocks: rich(`{"type":"emoji","name":"wave","skin_tone":2}`)}, false},
		{"two sections are two lines", Message{Blocks: json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"dep"}]},{"type":"rich_text_section","elements":[{"type":"text","text":"loy"}]}]}]`)}, false},
		{"a list item", Message{Blocks: json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_list","style":"bullet","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"deploy"}]}]}]}]`)}, true},
	} {
		if got := a.MentionsViewer(&c.m); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// A thread root the store holds only as a copy fetched by id (an Activity
// entry's, from a conversation nobody opened) is one core announces and
// reads like any other: thread_subscribed's update goes out for it, and
// its replies turned off show (isThreadLocked).
func TestFetchedRootAnnounced(t *testing.T) {
	a, _ := testApp(t)
	const ch, root = "C1", "1762790400.000100"
	a.S.PutFetched(ch, []slack.Message{{Type: "message", TS: root, ThreadTS: root, User: "U1", Text: "a synthetic root",
		ReplyCount: 2, IsLocked: true}}, a.S.LiveSeq())
	evs, stop := a.Subscribe()
	defer stop()
	a.handle(rtm("thread_subscribed", map[string]any{"subscription": map[string]any{"type": "thread", "channel": ch, "thread_ts": root, "last_read": root}}))
	if e := next(t, evs, "update"); e.TS != root || !e.Msg.FollowingThread {
		t.Errorf("thread_subscribed: update of %s, following %v", e.TS, e.Msg.FollowingThread)
	}
	if !a.ThreadLocked(ch, root) {
		t.Error("the fetched root's replies turned off don't show")
	}
}

// A read that brings a revision of a message the store held another of
// (after a socket gap: a thread read for the first time, its root in a
// window read before the gap) reaches every copy and goes out as a change,
// as Slack's one store takes a replies answer: the window's copy is the
// new one, and an "update" carries it to the views.
func TestReadRevisionAnnounced(t *testing.T) {
	a, f := testApp(t)
	const ch, root, reply = "C1", "1762790600.000100", "1762790610.000100"
	rootAt := func(text string) map[string]any {
		return map[string]any{"type": "message", "ts": root, "thread_ts": root, "user": "U1", "text": text, "reply_count": 1, "latest_reply": reply}
	}
	a.S.SetLatest(ch, []slack.Message{{Type: "message", TS: root, ThreadTS: root, User: "U1", Text: "votes: 5", ReplyCount: 1, LatestReply: reply}}, false)
	b, _ := json.Marshal(map[string]any{"ok": true, "has_more": false, "messages": []any{rootAt("votes: 9"),
		map[string]any{"type": "message", "ts": reply, "thread_ts": root, "user": "U2", "text": "a synthetic reply"}}})
	f.reply["conversations.replies"] = string(b)
	evs, stop := a.Subscribe()
	defer stop()
	start := a.MessageChangeSeq()
	if _, err := a.Replies(context.Background(), ch, root); err != nil { // never cached: read now
		t.Fatal(err)
	}
	if m, ok := a.S.FindHeld(ch, root); !ok || m.Text != "votes: 9" {
		t.Errorf("the store's copy of the root after the read: %q (%v)", m.Text, ok)
	}
	if w := a.S.Timeline(ch); w == nil || len(w.Msgs) != 1 || w.Msgs[0].Text != "votes: 9" {
		t.Errorf("the window's copy of the root after the read: %+v", w)
	}
	c, ok := a.MessageChange(ch, root)
	if !ok || c.Seq <= start || c.Msg == nil || c.Msg.Text != "votes: 9" {
		t.Fatalf("the read left the change table with %+v (%v)", c, ok)
	}
	for {
		if e := next(t, evs, "update"); e.TS == root {
			if e.Msg.Text != "votes: 9" {
				t.Errorf("the root's update carries %q", e.Msg.Text)
			}
			break
		}
	}
	// read again, nothing new: nothing goes out
	now := a.MessageChangeSeq()
	if _, err := a.RefreshReplies(context.Background(), ch, root); err != nil {
		t.Fatal(err)
	}
	if a.MessageChangeSeq() != now {
		t.Errorf("a read with no new revision made %d changes", a.MessageChangeSeq()-now)
	}
}

// A reaction that lands while a window's newest page is out reaches the
// window (the page predates it), as it reaches the copies fetched by id.
func TestWindowReadKeepsReactions(t *testing.T) {
	a, f := testApp(t)
	const ch, ts = "C1", "1762790700.000100"
	f.reply["conversations.history"] = fmt.Sprintf(`{"ok":true,"has_more":false,"messages":[{"type":"message","ts":%q,"user":"U1","text":"a synthetic poll",
		"reactions":[{"name":"+1","count":1,"users":["U1"]}]}]}`, ts)
	f.hooks["conversations.history"] = func(url.Values) {
		raw, _ := json.Marshal(map[string]any{"type": "reaction_added", "user": "U2", "reaction": "+1",
			"item": map[string]any{"type": "message", "channel": ch, "ts": ts}})
		a.Inject(slack.Event{Type: "reaction_added", Raw: raw})
	}
	if _, err := a.History(context.Background(), ch, ""); err != nil {
		t.Fatal(err)
	}
	w := a.S.Timeline(ch)
	if w == nil || len(w.Msgs) != 1 || len(w.Msgs[0].Reactions) != 1 || w.Msgs[0].Reactions[0].Count != 2 {
		t.Fatalf("the window after a reaction during its read: %+v", w)
	}
}

// The replies the Threads view loads into a card ("Show N more replies")
// are kept where the socket's changes reach them: a reaction to one goes
// out as a change.
func TestOlderRepliesStored(t *testing.T) {
	a, f := testApp(t)
	const ch, root, old = "C1", "1762790800.000100", "1762790810.000100"
	f.reply["conversations.replies"] = fmt.Sprintf(`{"ok":true,"has_more":false,"messages":[
		{"type":"message","ts":%q,"thread_ts":%q,"user":"U1","text":"a synthetic root","reply_count":2},
		{"type":"message","ts":%q,"thread_ts":%q,"user":"U2","text":"an older synthetic reply"}]}`, root, root, old, root)
	if _, _, err := a.OlderReplies(context.Background(), ch, root, "1762790820.000100", 100); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"type": "reaction_added", "user": "U2", "reaction": "tada",
		"item": map[string]any{"type": "message", "channel": ch, "ts": old}})
	a.Inject(slack.Event{Type: "reaction_added", Raw: raw})
	if c, ok := a.MessageChange(ch, old); !ok || c.Msg == nil || len(c.Msg.Reactions) != 1 {
		t.Fatalf("a reaction to an older reply the card loaded: %+v (%v)", c, ok)
	}
}

// The update that removes the Activity entries about its message
// carries that itself (Event.Removes, message_changed's): a reactions
// update emitted before it (the viewer's own reaction, from another
// goroutine) takes none of it, and one after it doesn't undo it.
func TestRemovesNotTakenByReactions(t *testing.T) {
	a := New(slack.New(slack.Creds{Token: "xoxc-test"}), store.New(""))
	const ch, ts = "C1", "1762790900.000100"
	react := func() {
		a.emit(Event{Type: "update", Name: UpdateReactions, Channel: ch, TS: ts, Msg: &Message{TS: ts, Reactions: []Reaction{{Name: "tada", Count: 1}}}})
	}
	react()
	if c, _ := a.MessageChange(ch, ts); c.RemoveSeq != 0 {
		t.Fatalf("a reactions update removed the entries: %+v", c)
	}
	a.emit(Event{Type: "update", Channel: ch, TS: ts, Msg: &Message{TS: ts, Text: "the mention edited out"}, Removes: true})
	c, _ := a.MessageChange(ch, ts)
	if c.RemoveSeq == 0 || c.RemoveSeq != c.Seq {
		t.Fatalf("after the edit: %+v; its update removes the entries", c)
	}
	react()
	if d, _ := a.MessageChange(ch, ts); d.RemoveSeq != c.RemoveSeq {
		t.Fatalf("a reactions update after the edit moved its removal: %+v, was %+v", d, c)
	}
}

// refsMsg is Ana's message: a file Cara owns, a slug to a canvas tab of
// #ops that its canvas file titles, a slug to a message in Self's DM with
// Bob ("… with bob"), a channel mention of #ops and a mention of Dan.
func refsMsg(a *App) slack.Message {
	a.S.PutUsers([]slack.User{
		{ID: "U0CARA001", Name: "cara", Profile: slack.Profile{DisplayName: "cara"}},
		{ID: "U0BOB0001", Name: "bob", Profile: slack.Profile{DisplayName: "bob"}},
		{ID: "U0DAN0001", Name: "dan", Profile: slack.Profile{DisplayName: "dan"}},
	})
	props, _ := json.Marshal(map[string]any{"tabz": []any{map[string]any{"id": "Ct0OPS001", "type": "canvas", "data": map[string]any{"file_id": "F0RUNBOOK"}}}})
	a.S.PutConv(slack.Conversation{ID: "C0OPS0001", Name: "ops", IsChannel: true, IsMember: true, Properties: props})
	a.S.PutConv(slack.Conversation{ID: "D0BOB0001", IsIM: true, User: "U0BOB0001", IsMember: true})
	a.S.PutCanvasRef("F0RUNBOOK", richtext.CanvasRef{Title: "Runbook", Status: "normal"})
	// the message the slug links to, held (fetched by id): its label reads
	// it, and the DM it's in
	a.S.PutFetched("D0BOB0001", []slack.Message{{Type: "message", TS: "1700000000.000050", User: "USELF", Text: "an earlier line"}}, 0)
	el := func(m map[string]any) map[string]any { return m }
	blocks, _ := json.Marshal([]any{map[string]any{"type": "rich_text", "block_id": "r", "elements": []any{map[string]any{"type": "rich_text_section",
		"elements": []any{
			el(map[string]any{"type": "text", "text": "see "}),
			el(map[string]any{"type": "channel", "channel_id": "C0OPS0001", "tab_id": "Ct0OPS001"}),
			el(map[string]any{"type": "message_mention", "message_ts": "1700000000.000050", "channel_id": "D0BOB0001", "author_id": "USELF",
				"text": "https://x.slack.com/archives/D0BOB0001/p1700000000000050", "url": "https://x.slack.com/archives/D0BOB0001/p1700000000000050"}),
			el(map[string]any{"type": "channel", "channel_id": "C0OPS0001"}),
			el(map[string]any{"type": "user", "user_id": "U0DAN0001"}),
		}}}}})
	return slack.Message{Type: "message", TS: "1700000000.000100", User: "U0ANA0001", Text: "see <#C0OPS0001>", Blocks: blocks,
		Files: []slack.File{{ID: "F0PLAN001", Name: "plan.pdf", Title: "Plan", Mimetype: "application/pdf", Filetype: "pdf", PrettyType: "PDF", Mode: "hosted", User: "U0CARA001"}}}
}

// A mention of a member the store doesn't hold is converted again once
// users/info names them: until then the Doc's text has the raw id, which
// Copy message copies. Known by then, it's recorded no more.
func TestUnknownMentionIsConvertedAgain(t *testing.T) {
	a, _ := testApp(t)
	m := slack.Message{Type: "message", TS: "1700000000.000200", User: "USELF", Text: "ask <@U0LATE001> today"}
	v := a.MessageFromSlack("C0GEN0001", &m)
	if got := richtext.PlainText(v.Doc); got != "ask @U0LATE001 today" {
		t.Fatalf("control: the unknown mention reads %q", got)
	}
	if !v.Refs.Reads(RefsChanged(Event{Type: "names", Users: []string{"U0LATE001"}})) {
		t.Errorf("members read %v; the fetch of U0LATE001 converts nothing", v.Refs.Members)
	}
	a.S.PutUsers([]slack.User{{ID: "U0LATE001", Name: "late", Profile: slack.Profile{DisplayName: "late"}}})
	v = a.MessageFromSlack("C0GEN0001", &m)
	if got := richtext.PlainText(v.Doc); got != "ask @late today" {
		t.Errorf("named, the mention reads %q", got)
	}
	if slices.Contains(v.Refs.Members, "U0LATE001") {
		t.Errorf("members read %v; a known mention is read as it draws", v.Refs.Members)
	}
}

// A conversion records the members, conversations and files its Doc read
// (a file's owner, a DM's partner, a tab slug's channel and the canvas
// that titles it, a channel mention), not the sender or a user mention
// (rows read those as they draw).
func TestMessageRefs(t *testing.T) {
	a, _ := testApp(t)
	m := refsMsg(a)
	v := a.MessageFromSlack("C0GEN0001", &m)
	for _, id := range []string{"U0CARA001", "U0BOB0001"} {
		if !slices.Contains(v.Refs.Members, id) {
			t.Errorf("members read %v; want %s", v.Refs.Members, id)
		}
	}
	for _, id := range []string{"U0ANA0001", "U0DAN0001"} {
		if slices.Contains(v.Refs.Members, id) {
			t.Errorf("members read %v; %s is the sender or a mention, which rows read as they draw", v.Refs.Members, id)
		}
	}
	for _, id := range []string{"C0OPS0001", "D0BOB0001"} {
		if !slices.Contains(v.Refs.Channels, id) {
			t.Errorf("conversations read %v; want %s", v.Refs.Channels, id)
		}
	}
	if !slices.Contains(v.Refs.Files, "F0RUNBOOK") {
		t.Errorf("files read %v; want the canvas that titles the tab", v.Refs.Files)
	}
	if !slices.Contains(v.Refs.Messages, "D0BOB0001/1700000000.000050") || !v.Refs.Reads(RefChange{Messages: []string{"D0BOB0001/1700000000.000050"}}) {
		t.Errorf("messages read %v; want the one the slug links to", v.Refs.Messages)
	}
	if !v.Refs.Reads(RefChange{Members: []string{"U0CARA001"}}) || !v.Refs.Reads(RefChange{Channels: []string{"C0OPS0001"}}) ||
		!v.Refs.Reads(RefChange{Files: []string{"F0RUNBOOK"}}) || !v.Refs.Reads(RefChange{AnyMember: true}) ||
		v.Refs.Reads(RefChange{Members: []string{"U0DAN0001"}, Channels: []string{"C0GEN0001"}}) {
		t.Errorf("Reads disagrees with %+v", v.Refs)
	}

	for _, c := range []struct {
		ev   Event
		want RefChange
	}{
		{Event{Type: "user", UserID: "U0CARA001"}, RefChange{Members: []string{"U0CARA001"}}},
		{Event{Type: "user", User: &User{ID: "U0CARA001"}}, RefChange{Members: []string{"U0CARA001"}}},
		{Event{Type: "user", UserID: "U0CARA001", SameNames: true}, RefChange{}},
		{Event{Type: "conv", Channel: "C0OPS0001"}, RefChange{Channels: []string{"C0OPS0001"}}},
		{Event{Type: "conv", Conv: &Conv{ID: "C0OPS0001"}}, RefChange{Channels: []string{"C0OPS0001"}}},
		{Event{Type: "tabs", Channel: "C0OPS0001"}, RefChange{Channels: []string{"C0OPS0001"}}},
		{Event{Type: "tabs", Channel: "C0OPS0001", SameNames: true}, RefChange{}},
		{Event{Type: "names", Users: []string{"U0CARA001", "F0RUNBOOK"}}, RefChange{Members: []string{"U0CARA001", "F0RUNBOOK"},
			Channels: []string{"U0CARA001", "F0RUNBOOK"}, Files: []string{"U0CARA001", "F0RUNBOOK"}, Bots: []string{"U0CARA001", "F0RUNBOOK"},
			Messages: []string{"U0CARA001", "F0RUNBOOK"}}},
		// a message slug's message answered (msg_slug.go), and one deleted
		{Event{Type: "names", Users: []string{"D0BOB0001/1700000000.000050"}}, RefChange{Members: []string{"D0BOB0001/1700000000.000050"},
			Channels: []string{"D0BOB0001/1700000000.000050"}, Files: []string{"D0BOB0001/1700000000.000050"},
			Bots: []string{"D0BOB0001/1700000000.000050"}, Messages: []string{"D0BOB0001/1700000000.000050"}}},
		{Event{Type: "delete", Channel: "D0BOB0001", TS: "1700000000.000050"}, RefChange{Messages: []string{"D0BOB0001/1700000000.000050"}}},
		{Event{Type: "names"}, RefChange{All: true}}, // the viewer's user groups
		{Event{Type: "emoji_changed", Name: "partyparrot"}, RefChange{Emoji: []string{"partyparrot"}}},
		{Event{Type: "emoji_changed"}, RefChange{All: true}},
		// a removal names what it removed (Slack's names): the messages
		// that drew those, not every loaded one
		{Event{Type: "emoji_changed", Users: []string{"partyparrot", "blobdance"}}, RefChange{Emoji: []string{"partyparrot", "blobdance"}}},
		{Event{Type: "canvas", ID: "F0RUNBOOK"}, RefChange{Files: []string{"F0RUNBOOK"}}},
		{Event{Type: "list", ID: "F0TODO001"}, RefChange{Files: []string{"F0TODO001"}}},
		{Event{Type: "experiments"}, RefChange{All: true}},
		{Event{Type: "prefs", NamePrefs: true}, RefChange{AnyMember: true}},
		{Event{Type: "prefs", DocPrefs: true}, RefChange{All: true}},
		{Event{Type: "prefs", NamePrefs: true, DocPrefs: true}, RefChange{All: true}},
		{Event{Type: "prefs"}, RefChange{}},
		{Event{Type: "message", Channel: "C0OPS0001"}, RefChange{}},
		{Event{Type: "badge_counts_updated"}, RefChange{}},
	} {
		got := RefsChanged(c.ev)
		if !slices.Equal(got.Members, c.want.Members) || !slices.Equal(got.Channels, c.want.Channels) ||
			!slices.Equal(got.Files, c.want.Files) || !slices.Equal(got.Bots, c.want.Bots) || !slices.Equal(got.Emoji, c.want.Emoji) ||
			!slices.Equal(got.Messages, c.want.Messages) || got.AnyMember != c.want.AnyMember || got.All != c.want.All {
			t.Errorf("RefsChanged(%+v) = %+v; want %+v", c.ev, got, c.want)
		}
	}
}

// A conversion records the bot that sent the message (senderOf's name and
// picture), a bot an attachment names, and every emoji it used, a
// reaction's too, known or not: an emoji added later draws in them.
func TestMessageRefsBotsAndEmoji(t *testing.T) {
	a, _ := testApp(t)
	a.S.PutBot("B0HELPER1", store.BotInfo{Name: "Helper"})
	m := slack.Message{Type: "message", TS: "1700000000.000200", BotID: "B0HELPER1", Subtype: "bot_message", Text: "deploy :rocket: done :notyet:",
		Reactions: []slack.Reaction{{Name: "tada", Count: 1, Users: []string{"U1"}}}}
	v := a.MessageFromSlack("C1", &m)
	if !slices.Contains(v.Refs.Bots, "B0HELPER1") {
		t.Errorf("bots read %v; want the sender", v.Refs.Bots)
	}
	for _, name := range []string{"rocket", "notyet", "tada"} {
		if !slices.Contains(v.Refs.Emoji, name) {
			t.Errorf("emoji read %v; want %s", v.Refs.Emoji, name)
		}
	}
	if !v.Refs.Reads(RefChange{Emoji: []string{"notyet"}}) || !v.Refs.Reads(RefChange{Bots: []string{"B0HELPER1"}}) ||
		v.Refs.Reads(RefChange{Emoji: []string{"partyparrot"}}) || !v.Refs.Reads(RefChange{All: true}) {
		t.Errorf("Reads disagrees with %+v", v.Refs)
	}
	if ids := v.Refs.RefIDs(); !slices.Contains(ids, ":tada") || !slices.Contains(ids, "B0HELPER1") {
		t.Errorf("RefIDs %v: an emoji goes as :name, a bot as its id", ids)
	}
}

// What a conversion reads of a member and a conversation, field by field:
// each changes the fingerprint; a status, a topic, a purpose don't.
func TestDocFingerprints(t *testing.T) {
	base := slack.User{ID: "U0CARA001", Name: "cara", RealName: "Cara Lindqvist", TeamID: "T1", Profile: slack.Profile{DisplayName: "cara",
		RealName: "Cara Lindqvist", Image48: "i48", Image72: "i72", Image192: "i192", Image512: "i512", AvatarHash: "h1", StatusText: "here"}}
	fp := userDocFP(&base)
	for name, edit := range map[string]func(u *slack.User){
		"name": func(u *slack.User) { u.Name = "kit" }, "real name": func(u *slack.User) { u.RealName = "Kit L" },
		"display name": func(u *slack.User) { u.Profile.DisplayName = "kit" }, "profile real name": func(u *slack.User) { u.Profile.RealName = "Kit L" },
		"image_48": func(u *slack.User) { u.Profile.Image48 = "x" }, "image_72": func(u *slack.User) { u.Profile.Image72 = "x" },
		"image_192": func(u *slack.User) { u.Profile.Image192 = "x" }, "image_512": func(u *slack.User) { u.Profile.Image512 = "x" },
		"avatar hash": func(u *slack.User) { u.Profile.AvatarHash = "h2" }, "team": func(u *slack.User) { u.TeamID = "T2" },
	} {
		u := base
		edit(&u)
		if userDocFP(&u) == fp {
			t.Errorf("a member's %s changed and the fingerprint didn't", name)
		}
	}
	for name, edit := range map[string]func(u *slack.User){
		"status": func(u *slack.User) { u.Profile.StatusText = "away" }, "status emoji": func(u *slack.User) { u.Profile.StatusEmoji = ":palm_tree:" },
		"huddle": func(u *slack.User) { u.Profile.HuddleState = "in_a_huddle" },
	} {
		u := base
		edit(&u)
		if userDocFP(&u) != fp {
			t.Errorf("a member's %s changed the fingerprint", name)
		}
	}

	a, _ := testApp(t)
	props, _ := json.Marshal(map[string]any{"tabz": []any{map[string]any{"id": "Ct1", "type": "canvas"}}})
	conv := slack.Conversation{ID: "C0OPS0001", Name: "ops", IsChannel: true, IsMember: true, Properties: props,
		Topic: &slack.Purpose{Value: "on call"}, Purpose: &slack.Purpose{Value: "ops things"}}
	a.S.PutConv(conv)
	cfp := a.convDocFP(conv.ID)
	props2, _ := json.Marshal(map[string]any{"tabz": []any{map[string]any{"id": "Ct2", "type": "canvas"}}})
	for name, edit := range map[string]func(c *slack.Conversation){
		"name": func(c *slack.Conversation) { c.Name = "ops-2" }, "private": func(c *slack.Conversation) { c.IsPrivate = true },
		"archived": func(c *slack.Conversation) { c.IsArchived = true }, "properties": func(c *slack.Conversation) { c.Properties = props2 },
		"kind": func(c *slack.Conversation) { c.IsChannel, c.IsGroup = false, true },
	} {
		c := conv
		edit(&c)
		a.S.PutConv(c)
		if a.convDocFP(conv.ID) == cfp {
			t.Errorf("a conversation's %s changed and the fingerprint didn't", name)
		}
		a.S.PutConv(conv)
	}
	for name, edit := range map[string]func(c *slack.Conversation){
		"topic":   func(c *slack.Conversation) { c.Topic = &slack.Purpose{Value: "off call"} },
		"purpose": func(c *slack.Conversation) { c.Purpose = &slack.Purpose{Value: "other things"} },
	} {
		c := conv
		edit(&c)
		a.S.PutConv(c)
		if a.convDocFP(conv.ID) != cfp {
			t.Errorf("a conversation's %s changed the fingerprint", name)
		}
		a.S.PutConv(conv)
	}
}

// A member stored anew without an event (a search, the composer's @ list,
// channel details) and then changed only in status: the event compares
// with what the member's last event saw, so the silent rename shows now
// (SameNames false), and Docs converted before it name them anew. It was
// compared with the store's copy just before, which already had the new
// name.
func TestUserEventAfterSilentRename(t *testing.T) {
	a, _ := testApp(t)
	refsMsg(a)
	evs, stop := a.Subscribe()
	defer stop()
	userChange := func(display, status string) Event {
		t.Helper()
		u := map[string]any{"id": "U0CARA001", "name": "cara", "profile": map[string]any{"display_name": display, "status_text": status}}
		raw, _ := json.Marshal(map[string]any{"type": "user_change", "user": u})
		a.Inject(slack.Event{Type: "user_change", Raw: raw})
		for deadline := time.After(5 * time.Second); ; {
			select {
			case ev := <-evs:
				if ev.Type == "user" {
					return ev
				}
			case <-deadline:
				t.Fatal("no user event")
			}
		}
	}
	userChange("cara", "here") // the member's first event: the baseline
	a.S.PutUsers([]slack.User{{ID: "U0CARA001", Name: "cara", Profile: slack.Profile{DisplayName: "kit", StatusText: "here"}}})
	if ev := userChange("kit", "out to lunch"); ev.SameNames {
		t.Error("the status change after a silent rename was SameNames: Docs converted before keep the old name")
	}
	if ev := userChange("kit", "back"); !ev.SameNames {
		t.Error("a status change with names as the last event left them was not SameNames")
	}
	// the other order: an older answer (an autocomplete asked before the
	// rename) stored after the last event puts the old name back, and the
	// next event, with the new name the baseline has, isn't SameNames
	a.S.PutUsers([]slack.User{{ID: "U0CARA001", Name: "cara", Profile: slack.Profile{DisplayName: "cara", StatusText: "back"}}})
	if ev := userChange("kit", "in a meeting"); ev.SameNames {
		t.Error("the event after an older profile was stored silently was SameNames: Docs converted with the old name keep it")
	}
}

// Prefs installed without an event (users.prefs.get on a cold start, the
// cache) move the baseline; the next prefs event reports what they moved,
// and a change back to a default after them is a change. The baseline
// was New's, from before any prefs: turning full names off after a boot
// that installed them reported nothing.
func TestPrefsBaselineFollowsInstalls(t *testing.T) {
	a, f := testApp(t)
	f.mu.Lock()
	f.reply["users.prefs.set"] = `{"ok":true}`
	f.mu.Unlock()
	evs, stop := a.Subscribe()
	defer stop()
	next := func() Event {
		t.Helper()
		for deadline := time.After(5 * time.Second); ; {
			select {
			case ev := <-evs:
				if ev.Type == "prefs" {
					return ev
				}
			case <-deadline:
				t.Fatal("no prefs event")
			}
		}
	}
	a.installPrefs(map[string]json.RawMessage{"display_real_names": json.RawMessage("true")}) // a boot's, no event
	if !a.prefsMoved() {
		t.Error("an install that turned full names on moved nothing")
	}
	a.emit(Event{Type: "prefs"}) // the boot's event, whenever it comes
	if ev := next(); !ev.NamePrefs {
		t.Error("the prefs event after the install didn't report the names pref it moved")
	}
	if err := a.SetMultiplePrefs(context.Background(), map[string]any{"display_real_names": false}); err != nil {
		t.Fatal(err)
	}
	if ev := next(); !ev.NamePrefs {
		t.Error("full names turned off after the install (back to the default) reported no change")
	}
	if a.prefsMoved() {
		t.Error("the prefs event left the install's change pending")
	}
}

// A canvas that titles tab slugs is renamed: file_change refreshes its
// title (files.info) and names it (a "names" event), so the messages whose
// conversion read it convert again. Its first title stayed for the
// session.
func TestRenamedCanvasTitle(t *testing.T) {
	a, f := testApp(t)
	a.S.PutCanvasRef("F0RUNBOOK", richtext.CanvasRef{Title: "Runbook", Status: "normal", Kind: "canvas"})
	f.mu.Lock()
	f.reply["files.info"] = `{"ok":true,"file":{"id":"F0RUNBOOK","title":"Playbook","filetype":"quip","mode":"canvas","pretty_type":"Canvas"}}`
	f.mu.Unlock()
	evs, stop := a.Subscribe()
	defer stop()
	raw, _ := json.Marshal(map[string]any{"type": "file_change", "file_id": "F0RUNBOOK", "file": map[string]any{"id": "F0RUNBOOK"}})
	a.Inject(slack.Event{Type: "file_change", Raw: raw})
	for deadline := time.After(5 * time.Second); ; {
		select {
		case ev := <-evs:
			if ev.Type == "names" && slices.Contains(ev.Users, "F0RUNBOOK") {
				if r, _ := a.S.KnownCanvasRef("F0RUNBOOK"); r.Title != "Playbook" {
					t.Errorf("the canvas's title after file_change: %q", r.Title)
				}
				return
			}
		case <-deadline:
			r, _ := a.S.KnownCanvasRef("F0RUNBOOK")
			t.Fatalf("no names event for the renamed canvas (its title: %q)", r.Title)
		}
	}
}

// StoredMessage converts what the store holds again without its reads
// counting as a view's: the members it names keep their last hit, so
// their next profile change doesn't look drawn.
func TestStoredMessageReadsNoMember(t *testing.T) {
	a, _ := testApp(t)
	m := refsMsg(a)
	a.S.SetLatest("C0GEN0001", []slack.Message{m}, false)
	got, ok := a.StoredMessage("C0GEN0001", m.TS)
	if !ok || !slices.Contains(got.Refs.Members, "U0CARA001") {
		t.Fatalf("StoredMessage: %v, refs %+v", ok, got.Refs)
	}
	for _, id := range []string{"U0CARA001", "U0BOB0001"} {
		if at := a.S.MemberAccessed(id); !at.IsZero() {
			t.Errorf("StoredMessage counted a read of %s (%v)", id, at)
		}
	}
	if _, ok := a.StoredMessage("C0GEN0001", "1.0"); ok {
		t.Error("StoredMessage found a message the store doesn't hold")
	}
	a.MessageFromSlack("C0GEN0001", &m) // a view's conversion does count
	if a.S.MemberAccessed("U0CARA001").IsZero() {
		t.Error("a view's conversion didn't count its read of the file's owner")
	}
}

// Events say whether they changed what message Docs read: a status-only
// profile change, a topic, a bookmark don't; a name, a renamed channel,
// its tabs do; a names pref changes the Docs that name a member, and
// emoji_mode every Doc.
func TestEventsMarkDocChanges(t *testing.T) {
	a, f := testApp(t)
	f.mu.Lock()
	f.reply["users.prefs.set"] = `{"ok":true}`
	f.mu.Unlock()
	refsMsg(a)
	evs, stop := a.Subscribe()
	defer stop()
	next := func(typ string) Event {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case ev := <-evs:
				if ev.Type == typ {
					return ev
				}
			case <-deadline:
				t.Fatalf("no %s event", typ)
			}
		}
	}
	userChange := func(display, status string) Event {
		u := map[string]any{"id": "U0CARA001", "name": "cara", "profile": map[string]any{"display_name": display, "status_text": status}}
		raw, _ := json.Marshal(map[string]any{"type": "user_change", "user": u})
		a.Inject(slack.Event{Type: "user_change", Raw: raw})
		return next("user")
	}
	userChange("cara", "here") // the member's first event: the baseline
	if ev := userChange("cara", "out to lunch"); !ev.SameNames {
		t.Error("a status change marked the member's names changed")
	}
	if ev := userChange("kit", "out to lunch"); ev.SameNames {
		t.Error("a display name change marked the member's names the same")
	}
	// a picture or a real name alone: Docs read them too (huddle faces,
	// work objects' people)
	for name, extra := range map[string]map[string]any{"image_72": {"image_72": "https://avatars.invalid/kit-72.png"},
		"real_name": {"real_name": "Kit Lindqvist"}} {
		p := map[string]any{"display_name": "kit", "status_text": "out to lunch"}
		for k, v := range extra {
			p[k] = v
		}
		raw, _ := json.Marshal(map[string]any{"type": "user_change", "user": map[string]any{"id": "U0CARA001", "name": "cara", "profile": p}})
		a.Inject(slack.Event{Type: "user_change", Raw: raw})
		if ev := next("user"); ev.SameNames {
			t.Errorf("a change of the member's %s alone was SameNames", name)
		}
	}

	conv := func() Event { a.emit(Event{Type: "conv", Channel: "C0OPS0001"}); return next("conv") }
	conv() // the first one only learns the channel
	if ev := conv(); !ev.SameNames {
		t.Error("a conv event that changed nothing marked the channel changed")
	}
	c, _ := a.S.Conv("C0OPS0001")
	renamed := *c
	renamed.Name = "ops-2"
	a.S.PutConv(renamed)
	if ev := conv(); ev.SameNames {
		t.Error("a rename marked the channel the same")
	}
	a.emit(Event{Type: "tabs", Channel: "C0OPS0001", Name: "bookmark_added"})
	if ev := next("tabs"); !ev.SameNames {
		t.Error("a bookmark's tabs event marked the channel changed")
	}

	set := func(k string, v any) Event {
		t.Helper()
		if err := a.SetMultiplePrefs(context.Background(), map[string]any{k: v}); err != nil {
			t.Fatal(err)
		}
		return next("prefs")
	}
	if ev := set("color_names_in_list", false); ev.NamePrefs || ev.DocPrefs {
		t.Errorf("a pref no Doc reads marked NamePrefs %v, DocPrefs %v", ev.NamePrefs, ev.DocPrefs)
	}
	if ev := set("display_real_names", true); !ev.NamePrefs || ev.DocPrefs {
		t.Errorf("display_real_names marked NamePrefs %v, DocPrefs %v; want only NamePrefs", ev.NamePrefs, ev.DocPrefs)
	}
	if ev := set("emoji_mode", "as_text"); ev.NamePrefs || !ev.DocPrefs {
		t.Errorf("emoji_mode marked NamePrefs %v, DocPrefs %v; want only DocPrefs (every Doc's emoji)", ev.NamePrefs, ev.DocPrefs)
	}
	if ev := set("all_notifications_prefs", `{"global":{"global_keywords":"launch"}}`); ev.NamePrefs || !ev.DocPrefs {
		t.Errorf("a new highlight word marked NamePrefs %v, DocPrefs %v; want only DocPrefs (every Doc's highlights)", ev.NamePrefs, ev.DocPrefs)
	}
}

// A removal of custom emoji goes out with the names removed (Slack's
// names), so the messages that drew them convert again and no other; and
// a message drawing an alias reads its target too, so a change to the
// target converts it again.
func TestEmojiRemovalNamesAndAliases(t *testing.T) {
	a, _ := testApp(t)
	a.S.CustomEmoji.Put("partyparrot", "https://emoji.invalid/pp.gif")
	a.S.CustomEmoji.Put("pp", "alias:partyparrot")
	evs, stop := a.Subscribe()
	defer stop()
	raw, _ := json.Marshal(map[string]any{"type": "emoji_changed", "subtype": "remove", "names": []string{"partyparrot", "pp"}, "event_ts": "1700000000.000100"})
	a.Inject(slack.Event{Type: "emoji_changed", Raw: raw})
	for deadline := time.After(5 * time.Second); ; {
		select {
		case ev := <-evs:
			if ev.Type != "emoji_changed" {
				continue
			}
			if !slices.Equal(ev.Users, []string{"partyparrot", "pp"}) {
				t.Errorf("the removal's event names %v; want the names Slack removed", ev.Users)
			}
			if c := RefsChanged(ev); c.All || !slices.Equal(c.Emoji, []string{"partyparrot", "pp"}) {
				t.Errorf("RefsChanged(the removal) = %+v; want the two names, not every message", c)
			}
			goto aliases
		case <-deadline:
			t.Fatal("no emoji_changed event")
		}
	}
aliases:
	a.S.CustomEmoji.Put("partyparrot", "https://emoji.invalid/pp.gif")
	a.S.CustomEmoji.Put("pp", "alias:partyparrot")
	rn := refNames{msgNames: msgNames{a.S}, app: a}
	rn.Emoji("pp")
	if !slices.Contains(rn.refs.Emoji, "pp") || !slices.Contains(rn.refs.Emoji, "partyparrot") {
		t.Errorf("an alias's refs %v; want it and its target", rn.refs.Emoji)
	}
}

// TestCachedSlugKeepsParentThread: a message_mention pill's thread_ts is
// getMessageThreadTs (KwXc hydrateMessageSlugData): a reply's thread and
// a thread's parent's own ts, so the pill's click (p9lB MessageMention:
// jumpToMessage({channelId, ts, threadTs})) opens the thread for both; a
// message outside any thread has none. Clack left a parent's thread_ts
// out and its pill opened the conversation. Synthetic messages.
func TestCachedSlugKeepsParentThread(t *testing.T) {
	a, _ := testApp(t)
	const root, reply, plain = "1700000000.000100", "1700000060.000200", "1700000120.000300"
	a.S.SetLatest("C1", []slack.Message{
		{TS: root, ThreadTS: root, User: "U1", ReplyCount: 1},
		{TS: plain, User: "U2"},
	}, false)
	a.S.SetThread("C1", root, []slack.Message{
		{TS: root, ThreadTS: root, User: "U1", ReplyCount: 1},
		{TS: reply, ThreadTS: root, User: "U2"},
	})
	link := func(ts string) string { return "https://synthetic.slack.com/archives/C1/p" + ts[:10] + ts[11:] }
	for _, c := range []struct{ name, ts, want string }{
		{"a thread's parent", root, root},
		{"a reply", reply, root},
		{"a message outside a thread", plain, ""},
	} {
		s, ok := a.CachedSlug(link(c.ts))
		if !ok || s.ID != c.ts || s.ThreadTS != c.want {
			t.Errorf("%s: slug %+v (%v), want thread_ts %q", c.name, s, ok, c.want)
		}
	}
}

// chat.slugifyUrl answers any link that isn't a Slack object as a link
// slug with the server's short form of the URL (live shape 2026-11-14,
// enterprise host: {slug_type: "link", display_url}, for example.com URLs
// long and short); SlugifyURLs hands it on as a "link" Slug.
func TestSlugifyURLsLinkSlugs(t *testing.T) {
	a, f := testApp(t)
	const long = "https://example.com/docs/guides/abcdefghijabcdefghijabcdefghijabcdefghij"
	f.reply["chat.slugifyUrl"] = `{"ok":true,"slugs":{` +
		`"` + long + `":{"slug_type":"link","display_url":"example.com/docs/guides/abcdefghijab…"},` +
		`"https://example.com/short":{"slug_type":"link","display_url":"example.com/short"},` +
		`"https://example.com/nolabel":{"slug_type":"link"},` +
		`"https://example.com/odd":{"slug_type":"invalid"}}}`
	got, err := a.SlugifyURLs(context.Background(), []string{long, "https://example.com/short", "https://example.com/nolabel", "https://example.com/odd"}, "C1")
	if err != nil {
		t.Fatal(err)
	}
	if s := got[long]; s.Type != "link" || s.DisplayURL != "example.com/docs/guides/abcdefghijab…" {
		t.Errorf("long link: %+v", s)
	}
	if s := got["https://example.com/short"]; s.Type != "link" || s.DisplayURL != "example.com/short" {
		t.Errorf("short link: %+v", s)
	}
	if s, ok := got["https://example.com/nolabel"]; !ok || s.Type != "link" || s.DisplayURL != "" {
		t.Errorf("link without display_url: %+v (%v)", s, ok)
	}
	if s, ok := got["https://example.com/odd"]; ok {
		t.Errorf("an invalid answer resolved: %+v", s)
	}
	form := f.last("chat.slugifyUrl")
	if form.Get("reason") != "link-paste-slugify" || form.Get("channel") != "C1" {
		t.Errorf("form %v", form)
	}
}

// EditedLabel's "{dateTime} by {name}" needs edited.user apart from the
// author (getMessageLabelValues, XSZB: a workflow message's editor).
func TestMessageKeepsEditor(t *testing.T) {
	a := New(slack.New(slack.Creds{Cookie: "xoxd-test", UserID: "USELF"}), store.New(""))
	m := a.message("C1", &slack.Message{TS: "1700000000.000100", User: "U1", Text: "x", WorkflowID: "Wf1",
		Edited: &slack.Edited{User: "U2", TS: "1700000001.000000"}})
	if !m.Edited || m.EditedTS != "1700000001.000000" || m.EditedBy != "U2" || m.WorkflowID != "Wf1" {
		t.Errorf("edited %v at %q by %q (workflow %q), want by U2", m.Edited, m.EditedTS, m.EditedBy, m.WorkflowID)
	}
	if m := a.message("C1", &slack.Message{TS: "1700000000.000200", User: "U1", Text: "y"}); m.Edited || m.EditedBy != "" {
		t.Errorf("an unedited message: edited %v by %q", m.Edited, m.EditedBy)
	}
}

func TestMessageChanges(t *testing.T) {
	// A message slug's label is the linked message's (getMessageSlugAttributes,
	// client-boot N1tw): its sender as the store names them (a member, a bot
	// message's username, else the bot), "Unknown author" for a sender nothing
	// names, "Private message" while the store doesn't hold it. A draw's read
	// asks messages.list for a message the store doesn't hold, and the answer
	// is a "names" naming it ("channel/ts"); one Slack says doesn't exist
	// stays "Private message" and isn't asked for again.
	t.Run("MessageSlugLabelReadsTheLinkedMessage", func(t *testing.T) {
		a, f := testApp(t)
		const (
			alices, own, bobs = "1762795200.000100", "1762795201.000100", "1762795202.000100"
			botName, botOnly  = "1762795203.000100", "1762795204.000100"
			nobodys, far      = "1762795205.000100", "1762795206.000100"
			gone              = "1762795207.000100"
		)
		a.S.PutBot("B0SLUGBOT2", store.BotInfo{Name: "Helper"})
		a.S.PutFetched("D1", []slack.Message{
			{Type: "message", TS: alices, User: "U1", Text: "a synthetic line from alice"},
			{Type: "message", TS: own, User: "USELF", Text: "a synthetic line from the viewer"},
		}, a.S.LiveSeq())
		a.S.PutFetched("C1", []slack.Message{
			{Type: "message", TS: bobs, User: "U2", Text: "a synthetic line from bob"},
			{Type: "message", TS: botName, BotID: "B0SLUGBOT1", Username: "deploys", Subtype: "bot_message", Text: "a synthetic bot line"},
			{Type: "message", TS: botOnly, BotID: "B0SLUGBOT2", Subtype: "bot_message", Text: "another synthetic bot line"},
			{Type: "message", TS: nobodys, User: "U0NOBODY01", Text: "a synthetic line from someone nobody fetched"},
		}, a.S.LiveSeq())
		alice, _ := a.S.MemberNameHeld("U1")
		me, _ := a.S.MemberNameHeld("USELF")
		bob, _ := a.S.MemberNameHeld("U2")
		if alice == "" || me == "" || bob == "" {
			t.Fatalf("the fixture's names: %q %q %q", alice, me, bob)
		}
		for _, c := range []struct {
			ch, ts, want string
			off          bool
		}{
			{"D1", alices, alice, false},
			{"D1", own, me + " with " + strings.TrimPrefix(a.S.ChannelName("D1"), "#"), false},
			{"C1", bobs, bob + " in #general", false},
			{"C1", botName, "deploys in #general", false},
			{"C1", botOnly, "Helper in #general", false},
			{"C1", nobodys, "Unknown author in #general", false},
			{"C1", far, "Private message", true},
		} {
			if label, _, _, off := a.MessageSlugLabel(c.ch, c.ts, false); label != c.want || off != c.off {
				t.Errorf("%s/%s: %q off=%v, want %q off=%v", c.ch, c.ts, label, off, c.want, c.off)
			}
		}
		if n := f.count("messages.list"); n != 0 {
			t.Fatalf("a read without ask asked messages.list %d times", n)
		}

		// a draw's read: messages.list by id, then "names" naming the message
		f.mu.Lock()
		f.reply["messages.list"] = `{"ok":true,"messages":{"C1":[{"type":"message","ts":"` + far + `","user":"U2","text":"a synthetic line fetched by id"}]}}`
		f.mu.Unlock()
		evs, stop := a.Subscribe()
		defer stop()
		if label, _, _, off := a.MessageSlugLabel("C1", far, true); label != "Private message" || !off {
			t.Errorf("while messages.list is out: %q off=%v, want Slack's Private message", label, off)
		}
		namesFor(t, evs, "C1/"+far)
		if label, _, _, off := a.MessageSlugLabel("C1", far, false); label != bob+" in #general" || off {
			t.Errorf("once messages.list answered: %q off=%v, want %q", label, off, bob+" in #general")
		}

		// a message messages.list doesn't return: the non-existent stub, not
		// asked for again
		f.mu.Lock()
		f.reply["messages.list"] = `{"ok":true,"messages":{}}`
		f.mu.Unlock()
		a.MessageSlugLabel("C1", gone, true)
		namesFor(t, evs, "C1/"+gone)
		n := f.count("messages.list")
		for range 3 {
			if label, _, _, off := a.MessageSlugLabel("C1", gone, true); label != "Private message" || !off {
				t.Errorf("a message Slack doesn't have: %q off=%v, want Private message", label, off)
			}
		}
		time.Sleep(refetchGap + 100*time.Millisecond)
		if m := f.count("messages.list"); m != n {
			t.Errorf("a message Slack said doesn't exist was asked for again (%d more)", m-n)
		}
		if got := a.MessageSlugText("C1", gone, "https://x.slack.com/archives/C1/p1762795207000100"); got != "https://x.slack.com/archives/C1/p1762795207000100" {
			t.Errorf("a notification's text for it: %q, want the link (convertUnknownSlugToUrl)", got)
		}
		if got := a.MessageSlugText("C1", bobs, "https://x.slack.com/archives/C1/p1762795202000100"); got != bob+" in #general" {
			t.Errorf("a notification's text for bob's: %q", got)
		}
	})

	// A notification's message names its slugs' authors (getMessageMentions'
	// userIds), the elements' author_ids, nested anywhere in its blocks.
	t.Run("SlugAuthors", func(t *testing.T) {
		m := &Message{Blocks: []byte(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[
		{"type":"text","text":"see "},
		{"type":"message_mention","channel_id":"C1","message_ts":"1.000100","author_id":"U1"},
		{"type":"message_mention","channel_id":"C1","message_ts":"1.000200"},
		{"type":"message_mention","channel_id":"C1","message_ts":"1.000300","author_id":"U1"}]},
		{"type":"rich_text_quote","elements":[{"type":"message_mention","channel_id":"D1","message_ts":"1.000400","author_id":"U2"}]}]}]`)}
		got := SlugAuthors(m)
		slices.Sort(got)
		if !slices.Equal(got, []string{"U1", "U2"}) {
			t.Errorf("SlugAuthors = %v, want U1 and U2 once each", got)
		}
		if SlugAuthors(&Message{}) != nil || SlugAuthors(nil) != nil {
			t.Error("a message without blocks has no slug authors")
		}
	})
}
