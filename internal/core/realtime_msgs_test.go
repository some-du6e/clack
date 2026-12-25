package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// Realtime message state through the fake's socket: sends and their
// echoes, edits, deleted replies, tombstones and broadcasts, in the shapes
// Slack's gateway sends them.

// rtApp boots a client with the realtime socket up; evs sees every event
// emitted after the connection.
func rtApp(t *testing.T) (*App, *fakeslack.Server, *eventLog) {
	t.Helper()
	return rtAppHeld(t, nil, nil)
}

// rtAppHeld is rtApp with the socket's hello held (fakeslack HoldHello)
// until ready reports true, polled for up to 10 s: what boot started
// meanwhile, its prefetch of the unread conversations among it, is in
// before the connect. wrap (nil: none) goes around the client's
// transport.
func rtAppHeld(t *testing.T, ready func(a *App, fs *fakeslack.Server) bool, wrap func(http.RoundTripper) http.RoundTripper) (*App, *fakeslack.Server, *eventLog) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	c := slack.New(fs.Creds())
	if wrap != nil {
		c.HTTP.Transport = wrap(c.HTTP.Transport)
	}
	a := New(c, store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	evs, stop := a.Subscribe()
	t.Cleanup(stop)
	release := func() {}
	if ready != nil {
		release = fs.HoldHello()
		t.Cleanup(release)
	}
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.SetRealtime(true)
	if ready != nil {
		for dl := time.Now().Add(10 * time.Second); !ready(a, fs); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(dl) {
				t.Fatal("rtAppHeld: not ready within 10 s of boot, the socket's hello held")
			}
		}
		release()
	}
	waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "connection" && ev.Connected })
	l := &eventLog{}
	go func() {
		for ev := range evs {
			l.add(ev)
		}
	}()
	return a, fs, l
}

type eventLog struct {
	mu  sync.Mutex
	evs []Event
}

func (l *eventLog) add(ev Event) {
	l.mu.Lock()
	l.evs = append(l.evs, ev)
	l.mu.Unlock()
}

func (l *eventLog) all() []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Event(nil), l.evs...)
}

// wait polls until cond holds over the log (or fails after 5s).
func (l *eventLog) wait(t *testing.T, what string, cond func([]Event) bool) {
	t.Helper()
	dl := time.Now().Add(5 * time.Second)
	for !cond(l.all()) {
		if time.Now().After(dl) {
			t.Fatalf("timed out waiting for %s; events: %s", what, evTypes(l.all()))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func evTypes(evs []Event) string {
	s := ""
	for _, ev := range evs {
		s += ev.Type + "(" + ev.TS + ") "
	}
	return s
}

func countWhere(msgs []slack.Message, f func(*slack.Message) bool) int {
	n := 0
	for i := range msgs {
		if f(&msgs[i]) {
			n++
		}
	}
	return n
}

func timelineOf(a *App, ch string) []slack.Message {
	if tl := a.S.Timeline(ch); tl != nil {
		return tl.Msgs
	}
	return nil
}

// send → echo → exactly one message, whichever of the echo and the
// chat.postMessage reply lands first, in a channel and in a thread.
func TestRealtimeSendEchoOneMessage(t *testing.T) {
	for _, tc := range []struct {
		name       string
		echoFirst  bool
		threadRoot bool
	}{
		{"echo after reply", false, false},
		{"echo before reply", true, false},
		{"thread reply, echo after", false, true},
		{"thread reply, echo before", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, fs, log := rtApp(t)
			ch := fs.ChannelIDs()[1]
			if _, err := a.History(context.Background(), ch, ""); err != nil {
				t.Fatal(err)
			}
			parent := ""
			if tc.threadRoot {
				parent = timelineOf(a, ch)[len(timelineOf(a, ch))-1].TS
				a.S.SetThread(ch, parent, []slack.Message{{Type: "message", TS: parent, ThreadTS: parent, User: "U0FAKE00001", Text: "root"}})
			}
			echo := func(msg map[string]any) {
				ev := map[string]any{"type": "message", "channel": ch, "event_ts": msg["ts"]}
				for k, v := range msg {
					ev[k] = v
				}
				fs.Push(ev)
				if tc.threadRoot { // Slack's gateway follows a reply with its parent's message_replied
					fs.Push(map[string]any{"type": "message", "subtype": "message_replied", "hidden": true, "channel": ch,
						"event_ts": msg["ts"], "message": map[string]any{"type": "message", "ts": parent, "thread_ts": parent,
							"user": "U0FAKE00001", "reply_count": 1, "reply_users": []string{fakeslack.SelfID}, "reply_users_count": 1,
							"latest_reply": msg["ts"]}})
				}
			}
			var mu sync.Mutex
			var posted map[string]any
			fs.OnPost = func(_ url.Values, msg map[string]any) {
				mu.Lock()
				posted = msg
				mu.Unlock()
				if tc.echoFirst {
					echo(msg)
					time.Sleep(50 * time.Millisecond) // let the echo be applied before the reply
				}
			}
			text := "hello from " + tc.name
			got, err := a.Send(context.Background(), SendOpts{Channel: ch, ThreadTS: parent, Text: text})
			if err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			msg := posted
			mu.Unlock()
			if !tc.echoFirst {
				echo(msg)
			}
			// the echo is applied once an update (late echo) or the sent event for its ts arrived
			log.wait(t, "echo applied", func(evs []Event) bool {
				n := 0
				for _, ev := range evs {
					if ev.TS == got.TS && (ev.Type == "sent" || ev.Type == "update") {
						n++
					}
				}
				return n >= 2 || tc.echoFirst && n >= 1
			})
			time.Sleep(50 * time.Millisecond)
			list := timelineOf(a, ch)
			if tc.threadRoot {
				list, _ = a.S.Thread(ch, parent)
			}
			if n := countWhere(list, func(m *slack.Message) bool { return m.Text == text }); n != 1 {
				t.Fatalf("%d copies of the sent message, want 1: %+v", n, list)
			}
			if tc.threadRoot {
				if n := countWhere(timelineOf(a, ch), func(m *slack.Message) bool { return m.Text == text }); n != 0 {
					t.Errorf("the thread reply also shows in the channel (%d)", n)
				}
				log.wait(t, "message_replied", func([]Event) bool { p, _ := a.S.Find(ch, parent); return p.LatestReply == got.TS })
				if p, _ := a.S.Find(ch, parent); p.ReplyCount != 1 {
					t.Errorf("parent reply_count %d, want 1", p.ReplyCount)
				}
			}
			msgs, sent := 0, 0
			for _, ev := range log.all() {
				if ev.Msg != nil && ev.Msg.Text == text {
					switch ev.Type {
					case "message":
						msgs++
						if !ev.Msg.Pending {
							t.Errorf("a second, non-pending message event for the send (ts %s)", ev.TS)
						}
					case "sent":
						sent++
					}
				}
			}
			// one "message" (the pending copy), one "sent" (the swap), however the echo raced
			if msgs != 1 || sent != 1 {
				t.Errorf("events: %d message, %d sent; want 1 and 1 (%s)", msgs, sent, evTypes(log.all()))
			}
			if _, local := a.LocalTS(got.TS); local {
				t.Error("the confirmed ts counts as a local one")
			}
		})
	}
}

// fixtureCh is a channel the fake doesn't know, so no prefetch or
// history load replaces the fixture's cached timeline.
const fixtureCh = "C0TESTFIX01"

// threadFixture caches a parent with two replies in ch's timeline and its thread.
func threadFixture(a *App, ch string) (parent, r1, r2 slack.Message) {
	now := time.Now().Unix() - 60
	ts := func(d int64) string { return fmtTS(now + d) }
	parent = slack.Message{Type: "message", TS: ts(0), ThreadTS: ts(0), User: "U0FAKE00001", Text: "root",
		ReplyCount: 2, ReplyUsers: []string{"U0FAKE00002"}, LatestReply: ts(2)}
	r1 = slack.Message{Type: "message", TS: ts(1), ThreadTS: ts(0), User: "U0FAKE00002", Text: "one"}
	r2 = slack.Message{Type: "message", TS: ts(2), ThreadTS: ts(0), User: "U0FAKE00002", Text: "two"}
	a.S.SetLatest(ch, []slack.Message{parent}, false)
	a.S.SetThread(ch, parent.TS, []slack.Message{parent, r1, r2})
	return
}

func fmtTS(sec int64) string { return strconv.FormatInt(sec, 10) + ".000100" }

// Slack's gateway for a deleted reply: message_deleted for the reply (with
// its previous_message), then message_changed for the parent with the new
// reply metadata; after the last reply the parent has none at all.
func pushDeleteReply(fs *fakeslack.Server, ch string, reply slack.Message, parent map[string]any) {
	fs.Push(map[string]any{"type": "message", "subtype": "message_deleted", "hidden": true, "channel": ch,
		"deleted_ts": reply.TS, "event_ts": reply.TS,
		"previous_message": map[string]any{"type": "message", "ts": reply.TS, "thread_ts": reply.ThreadTS, "user": reply.User, "text": reply.Text}})
	fs.Push(map[string]any{"type": "message", "subtype": "message_changed", "hidden": true, "channel": ch, "event_ts": reply.TS,
		"message": parent})
}

// waitEvent reads evs until want arrives (or fails after d).
func waitEvent(t *testing.T, evs <-chan Event, d time.Duration, want func(Event) bool) {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case ev := <-evs:
			if want(ev) {
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for event")
		}
	}
}

// Pins arriving in any order against the message they pin (Karim, α.43,
// 2026-11-12: a message posted and pinned within the same second showed
// no pin). Slack's pinAdded upserts the pin into its messages store
// whether or not the message is loaded, and a later socket copy merges
// into it (store/pins.go); every path here ends pinned (or not) as
// Slack's own copy is.

const pinAuthor = "U0FAKE00001"

// pinnedIn reports the cached copy's pin state and pinner.
func pinnedIn(a *App, ch, ts string) (pinned bool, by string, found bool) {
	m, ok := a.S.Find(ch, ts)
	if !ok {
		return false, "", false
	}
	v := a.message(ch, &m)
	return v.Pinned, v.PinnedBy, true
}

// waitPinned waits for the cached copy of ts to reach want.
func waitPinned(t *testing.T, a *App, ch, ts string, want bool) {
	t.Helper()
	dl := time.Now().Add(5 * time.Second)
	for {
		p, by, ok := pinnedIn(a, ch, ts)
		if ok && p == want && (!want || by == fakeslack.SelfID) {
			return
		}
		if time.Now().After(dl) {
			t.Fatalf("%s/%s: cached %v, pinned %v by %q; want pinned %v by you", ch, ts, ok, p, by, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// messageEvent is the "message" event core emitted for ts, once it came.
func messageEvent(t *testing.T, log *eventLog, ts string) Event {
	t.Helper()
	var got Event
	log.wait(t, "message "+ts, func(evs []Event) bool {
		for _, ev := range evs {
			if ev.Type == "message" && ev.TS == ts && ev.Msg != nil {
				got = ev
				return true
			}
		}
		return false
	})
	return got
}

func mustPin(t *testing.T, fs *fakeslack.Server, ch, ts string, on bool) map[string]any {
	t.Helper()
	ev, code := fs.Pin(fakeslack.SelfID, ch, ts, on)
	if code != "" {
		t.Fatalf("Pin(%s, %v): %s", ts, on, code)
	}
	return ev
}

// A live reaction_added keeps the event's url: an emoji the workspace
// hasn't got, a Slack Connect partner's custom one, which the pill draws
// from it (boot-render REACTIONS-SHARED-RTM passes the event's url to
// boot-shared cBAo addReaction, which sets m&&(h.url=m)). And a malformed
// add, by nobody, changes nothing, as cBAo refuses an empty userId.
// Synthetic data only.

const reactURLChan, reactURLTS = "C0FAKE00001", "1762701000.000100"

func reactURLApp(t *testing.T) *App {
	t.Helper()
	a, _ := actFake(t)
	a.S.SetLatest(reactURLChan, []slack.Message{{Type: "message", TS: reactURLTS, User: "U0FAKE00002", Text: "a synthetic message"}}, false)
	return a
}

func reactionAdded(user, name, url string) slack.Event {
	ev := map[string]any{"type": "reaction_added", "user": user, "reaction": name, "event_ts": "1762701001.000100",
		"item": map[string]any{"type": "message", "channel": reactURLChan, "ts": reactURLTS}}
	if url != "" {
		ev["url"] = url
	}
	raw, _ := json.Marshal(ev)
	return slack.Event{Type: "reaction_added", Raw: raw}
}

func TestReactionAddedKeepsItsURL(t *testing.T) {
	a := reactURLApp(t)
	evs, stop := a.Subscribe()
	defer stop()
	const url = "https://emoji.slack-edge.com/T0PARTNER/partner-wave/0123abcd.png"
	a.handle(reactionAdded("U0PARTNER1", "partner-wave", url))
	m, ok := a.S.Find(reactURLChan, reactURLTS)
	if !ok || len(m.Reactions) != 1 || m.Reactions[0].URL != url {
		t.Fatalf("the stored reactions %+v, want partner-wave with the event's url", m.Reactions)
	}
	for dl := time.After(5 * time.Second); ; {
		select {
		case ev := <-evs:
			if ev.Type != "update" || ev.Msg == nil || ev.TS != reactURLTS {
				continue
			}
			if len(ev.Msg.Reactions) != 1 || ev.Msg.Reactions[0].URL != url {
				t.Fatalf("the update the rows draw has %+v, want the event's url", ev.Msg.Reactions)
			}
			// someone else's, with none: the url stays
			a.handle(reactionAdded("U0PARTNER2", "partner-wave", ""))
			m, _ = a.S.Find(reactURLChan, reactURLTS)
			if len(m.Reactions) != 1 || m.Reactions[0].Count != 2 || m.Reactions[0].URL != url {
				t.Errorf("after a second person's: %+v", m.Reactions)
			}
			return
		case <-dl:
			t.Fatal("no update for the reaction")
		}
	}
}

func TestMalformedReactionChangesNothing(t *testing.T) {
	a := reactURLApp(t)
	a.handle(reactionAdded("", "tada", ""))
	a.handle(reactionAdded("U0FAKE00003", "", ""))
	m, _ := a.S.Find(reactURLChan, reactURLTS)
	if len(m.Reactions) != 0 {
		t.Errorf("an add by nobody, or of no reaction, made %+v", m.Reactions)
	}
}

// reactEnv boots core against a fake workspace whose reactions.add and
// reactions.remove wait for the test to answer them.
type reactEnv struct {
	a      *App
	fs     *fakeslack.Server
	ch, ts string
	calls  chan url.Values     // a reactions call arrived (its form)
	answer chan map[string]any // the test's reply to it
	events <-chan Event
}

func newReactEnv(t *testing.T) *reactEnv {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := &reactEnv{fs: fs, calls: make(chan url.Values, 4), answer: make(chan map[string]any)}
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		if method != "reactions.add" && method != "reactions.remove" {
			return nil, false
		}
		e.calls <- form
		return <-e.answer, true
	})
	e.a = New(slack.New(fs.Creds()), store.New(""))
	t.Cleanup(func() { shutdown(e.a) })
	ctx := context.Background()
	if err := e.a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	e.ch = fs.ChannelIDs()[0]
	p, err := e.a.History(ctx, e.ch, "")
	if err != nil || len(p.Messages) == 0 {
		t.Fatalf("history: %v (%d messages)", err, len(p.Messages))
	}
	for _, m := range p.Messages {
		if len(m.Reactions) == 0 {
			e.ts = m.TS
		}
	}
	if e.ts == "" {
		t.Fatal("no message without reactions in the fake history")
	}
	evs, unsub := e.a.Subscribe()
	t.Cleanup(unsub)
	e.events = evs
	return e
}

// react runs App.React in the background; the result comes on the channel.
func (e *reactEnv) react(name string, add bool) <-chan error {
	done := make(chan error, 1)
	go func() { done <- e.a.React(context.Background(), e.ch, e.ts, name, add) }()
	return done
}

// update waits for the next "update" of the test message.
func (e *reactEnv) update(t *testing.T) Message {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-e.events:
			if ev.Type == "update" && ev.TS == e.ts && ev.Msg != nil {
				return *ev.Msg
			}
		case <-deadline:
			t.Fatal("no update event for the message")
		}
	}
}

// noUpdate fails if the message gets an update within d.
func (e *reactEnv) noUpdate(t *testing.T, d time.Duration) {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case ev := <-e.events:
			if ev.Type == "update" && ev.TS == e.ts {
				t.Fatalf("unexpected update: %+v", ev.Msg.Reactions)
			}
		case <-deadline:
			return
		}
	}
}

// drain drops the events so far (the refresh's own updates).
func (e *reactEnv) drain() {
	for {
		select {
		case <-e.events:
		case <-time.After(100 * time.Millisecond):
			return
		}
	}
}

func (e *reactEnv) call(t *testing.T) url.Values {
	t.Helper()
	select {
	case f := <-e.calls:
		return f
	case <-time.After(3 * time.Second):
		t.Fatal("reactions call never reached the fake")
		return nil
	}
}

func reaction(m Message, name string) (Reaction, bool) {
	for _, r := range m.Reactions {
		if r.Name == name {
			return r, true
		}
	}
	return Reaction{}, false
}

func (e *reactEnv) stored(t *testing.T) Message {
	t.Helper()
	tl := e.a.S.Timeline(e.ch)
	for i := range tl.Msgs {
		if tl.Msgs[i].TS == e.ts {
			return e.a.message(e.ch, &tl.Msgs[i])
		}
	}
	t.Fatal("message gone from the store")
	return Message{}
}

func TestRealtime(t *testing.T) {
	// Deleting thread replies: the parent's count drops (to no reply bar after
	// the last one) and nothing shows up in the channel.
	t.Run("DeleteThreadReply", func(t *testing.T) {
		a, fs, log := rtApp(t)
		ch := fixtureCh // the fake serves no history for it: nothing refetches over the fixture
		p, r1, r2 := threadFixture(a, ch)

		pushDeleteReply(fs, ch, r2, map[string]any{"type": "message", "ts": p.TS, "thread_ts": p.TS, "user": p.User, "text": p.Text,
			"reply_count": 1, "reply_users": []string{r1.User}, "reply_users_count": 1, "latest_reply": r1.TS})
		log.wait(t, "parent at 1 reply", func([]Event) bool { m, _ := a.S.Find(ch, p.TS); return m.ReplyCount == 1 })
		pushDeleteReply(fs, ch, r1, map[string]any{"type": "message", "ts": p.TS, "user": p.User, "text": p.Text})
		log.wait(t, "parent without replies", func([]Event) bool {
			m, _ := a.S.Find(ch, p.TS)
			return m.ReplyCount == 0 && m.LatestReply == ""
		})
		// the parent can show 0 replies before the second delete event is
		// logged (the parent's message_changed and the reply's delete are
		// separate events): wait for both deletes before counting them
		log.wait(t, "both delete events", func(evs []Event) bool {
			n := 0
			for _, ev := range evs {
				if ev.Type == "delete" {
					n++
				}
			}
			return n >= 2
		})
		if tl := timelineOf(a, ch); len(tl) != 1 || tl[0].TS != p.TS {
			t.Errorf("channel timeline %+v, want only the parent", tl)
		}
		th, _ := a.S.Thread(ch, p.TS)
		for _, m := range th {
			if m.TS == r1.TS || m.TS == r2.TS {
				t.Errorf("deleted reply %s still in the thread", m.TS)
			}
		}
		dels := 0
		for _, ev := range log.all() {
			if ev.Type == "delete" {
				dels++
				if ev.ThreadTS != p.TS {
					t.Errorf("delete of %s has ThreadTS %q, want the parent's", ev.TS, ev.ThreadTS)
				}
			}
			if ev.Type == "message" && ev.Msg != nil && (ev.TS == r1.TS || ev.TS == r2.TS) {
				t.Errorf("a deleted reply was announced as a new message")
			}
		}
		if dels != 2 {
			t.Errorf("%d delete events, want 2", dels)
		}
		if v := a.message(ch, &timelineOf(a, ch)[0]); v.ReplyCount != 0 {
			t.Errorf("UI parent reply count %d", v.ReplyCount)
		}
	})

	// An edited reply whose thread isn't cached stays out of the channel.
	t.Run("EditReplyUncachedThread", func(t *testing.T) {
		a, fs, log := rtApp(t)
		ch := fixtureCh // the fake serves no history for it: nothing refetches over the fixture
		p, _, r2 := threadFixture(a, ch)
		a.S.SetThread(ch, p.TS, nil) // the thread's replies aren't cached
		fs.Push(map[string]any{"type": "message", "subtype": "message_changed", "hidden": true, "channel": ch, "event_ts": r2.TS,
			"message": map[string]any{"type": "message", "ts": r2.TS, "thread_ts": p.TS, "user": r2.User, "text": "two (edited)",
				"edited": map[string]any{"user": r2.User, "ts": r2.TS}}})
		log.wait(t, "update", func(evs []Event) bool {
			for _, ev := range evs {
				if ev.Type == "update" && ev.TS == r2.TS {
					return true
				}
			}
			return false
		})
		if tl := timelineOf(a, ch); len(tl) != 1 {
			t.Errorf("channel timeline has %d messages after a reply edit, want 1: %+v", len(tl), tl)
		}
		// a top-level edit replaces in place
		fs.Push(map[string]any{"type": "message", "subtype": "message_changed", "hidden": true, "channel": ch, "event_ts": p.TS,
			"message": map[string]any{"type": "message", "ts": p.TS, "thread_ts": p.TS, "user": p.User, "text": "root (edited)",
				"reply_count": 2, "reply_users": []string{r2.User}, "latest_reply": r2.TS, "edited": map[string]any{"user": p.User, "ts": p.TS}}})
		log.wait(t, "parent edited", func([]Event) bool { m, _ := a.S.Find(ch, p.TS); return m.Text == "root (edited)" })
		if tl := timelineOf(a, ch); len(tl) != 1 || tl[0].ReplyCount != 2 {
			t.Errorf("timeline after edit %+v", tl)
		}
	})

	// A deleted parent with replies becomes Slack's tombstone (message_changed
	// to subtype "tombstone", user USLACKBOT, hidden): one row, flagged
	// Tombstone for the UI, with its replies; deleting the last reply then
	// removes it (message_deleted).
	t.Run("Tombstone", func(t *testing.T) {
		a, fs, log := rtApp(t)
		ch := fixtureCh // the fake serves no history for it: nothing refetches over the fixture
		p, r1, r2 := threadFixture(a, ch)
		fs.Push(map[string]any{"type": "message", "subtype": "message_changed", "hidden": true, "channel": ch, "event_ts": p.TS,
			"message": map[string]any{"type": "message", "subtype": "tombstone", "hidden": true, "ts": p.TS, "thread_ts": p.TS,
				"user": "USLACKBOT", "text": "This message was deleted.", "reply_count": 2, "reply_users": []string{r1.User}, "latest_reply": r2.TS},
			"previous_message": map[string]any{"type": "message", "ts": p.TS, "thread_ts": p.TS, "user": p.User, "text": p.Text}})
		log.wait(t, "tombstone", func([]Event) bool { m, _ := a.S.Find(ch, p.TS); return m.Subtype == "tombstone" })
		tl := timelineOf(a, ch)
		if len(tl) != 1 {
			t.Fatalf("timeline %+v", tl)
		}
		v := a.message(ch, &tl[0])
		if !v.Tombstone || v.ReplyCount != 2 {
			t.Errorf("tombstone message %+v", v)
		}
		pushDeleteReply(fs, ch, r2, map[string]any{"type": "message", "subtype": "tombstone", "hidden": true, "ts": p.TS, "thread_ts": p.TS,
			"user": "USLACKBOT", "text": "This message was deleted.", "reply_count": 1, "reply_users": []string{r1.User}, "latest_reply": r1.TS})
		log.wait(t, "tombstone at 1 reply", func([]Event) bool { m, _ := a.S.Find(ch, p.TS); return m.ReplyCount == 1 })
		// last reply: Slack deletes the tombstone itself
		fs.Push(map[string]any{"type": "message", "subtype": "message_deleted", "hidden": true, "channel": ch, "deleted_ts": r1.TS,
			"previous_message": map[string]any{"type": "message", "ts": r1.TS, "thread_ts": p.TS, "user": r1.User}})
		fs.Push(map[string]any{"type": "message", "subtype": "message_deleted", "hidden": true, "channel": ch, "deleted_ts": p.TS,
			"previous_message": map[string]any{"type": "message", "subtype": "tombstone", "ts": p.TS, "thread_ts": p.TS, "user": "USLACKBOT"}})
		log.wait(t, "tombstone removed", func([]Event) bool { return len(timelineOf(a, ch)) == 0 })
	})

	// A thread_broadcast is in the channel and in its thread, once each.
	t.Run("BroadcastReply", func(t *testing.T) {
		a, fs, log := rtApp(t)
		ch := fixtureCh // the fake serves no history for it: nothing refetches over the fixture
		p, _, r2 := threadFixture(a, ch)
		ts := fmtTS(time.Now().Unix())
		fs.Push(map[string]any{"type": "message", "subtype": "thread_broadcast", "channel": ch, "ts": ts, "thread_ts": p.TS,
			"user": "U0FAKE00003", "text": "also sent to the channel", "event_ts": ts})
		log.wait(t, "broadcast", func([]Event) bool { _, ok := a.S.Find(ch, ts); return ok })
		if n := countWhere(timelineOf(a, ch), func(m *slack.Message) bool { return m.TS == ts }); n != 1 {
			t.Errorf("broadcast in the channel %d times", n)
		}
		th, _ := a.S.Thread(ch, p.TS)
		if n := countWhere(th, func(m *slack.Message) bool { return m.TS == ts }); n != 1 {
			t.Errorf("broadcast in the thread %d times", n)
		}
		// a plain reply stays in the thread only
		ts2 := fmtTS(time.Now().Unix() + 1)
		fs.Push(map[string]any{"type": "message", "channel": ch, "ts": ts2, "thread_ts": p.TS, "user": r2.User, "text": "thread only", "event_ts": ts2})
		log.wait(t, "reply", func([]Event) bool {
			th, _ := a.S.Thread(ch, p.TS)
			return countWhere(th, func(m *slack.Message) bool { return m.TS == ts2 }) == 1
		})
		if n := countWhere(timelineOf(a, ch), func(m *slack.Message) bool { return m.TS == ts2 }); n != 0 {
			t.Errorf("a plain reply shows in the channel")
		}
	})

	// The realtime socket is opt-in: Boot alone never asks for a gateway URL
	// or dials it, and polling keeps counts fresh instead. SetRealtime(true)
	// connects; SetRealtime(false) closes it again.
	t.Run("OptIn", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
		a.pollEvery = 30 * time.Millisecond
		defer a.Shutdown()
		evs, stop := a.Subscribe()
		defer stop()
		if err := a.Boot(context.Background()); err != nil {
			t.Fatal(err)
		}
		counts := fs.CallCount("client.counts")
		for i := 0; i < 2; i++ {
			waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "poll" })
		}
		if n := fs.CallCount("ws") + fs.CallCount("client.getWebSocketURL"); n != 0 {
			t.Fatalf("realtime off, but the gateway was contacted %d times", n)
		}
		if fs.CallCount("client.counts") <= counts {
			t.Error("polling didn't refresh client.counts")
		}
		if a.Realtime() {
			t.Error("Realtime() true by default")
		}

		a.SetRealtime(true)
		waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "connection" && ev.Connected })
		if fs.CallCount("ws") != 1 {
			t.Errorf("ws dials = %d, want 1", fs.CallCount("ws"))
		}
		a.SetRealtime(true) // already on: no second socket
		a.SetRealtime(false)
		if a.RTM.Connected() {
			t.Error("socket still up after SetRealtime(false)")
		}
		if fs.CallCount("ws") != 1 {
			t.Errorf("ws dials = %d after off, want 1", fs.CallCount("ws"))
		}
	})

	// SetRealtime(true) before Boot waits for Boot; Shutdown closes the socket.
	t.Run("BeforeBootAndShutdown", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
		evs, stop := a.Subscribe()
		defer stop()
		a.SetRealtime(true)
		if fs.CallCount("ws") != 0 {
			t.Fatal("dialled before Boot")
		}
		if err := a.Boot(context.Background()); err != nil {
			t.Fatal(err)
		}
		waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "connection" && ev.Connected })
		a.Shutdown()
		deadline := time.Now().Add(5 * time.Second)
		for a.RTM.Connected() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if a.RTM.Connected() {
			t.Error("socket still up after Shutdown")
		}
	})

	// The pin event before the message event: the message arrives pinned,
	// in the store and in the event the UI gets.
	t.Run("PinBeforeMessage", func(t *testing.T) {
		a, fs, log := rtApp(t)
		ch := fs.ChannelIDs()[1]
		if _, err := a.History(context.Background(), ch, ""); err != nil {
			t.Fatal(err)
		}
		ts, msg := fs.PostQuiet(ch, pinAuthor, "anchored synthetic")
		fs.Push(mustPin(t, fs, ch, ts, true))
		fs.Push(msg)
		if ev := messageEvent(t, log, ts); !ev.Msg.Pinned || ev.Msg.PinnedBy != fakeslack.SelfID {
			t.Errorf("message event: pinned %v by %q, want by you", ev.Msg.Pinned, ev.Msg.PinnedBy)
		}
		waitPinned(t, a, ch, ts, true)
	})

	// The pin event after the message: an update for it, pinned.
	t.Run("PinAfterMessage", func(t *testing.T) {
		a, fs, log := rtApp(t)
		ch := fs.ChannelIDs()[1]
		if _, err := a.History(context.Background(), ch, ""); err != nil {
			t.Fatal(err)
		}
		ts, msg := fs.PostQuiet(ch, pinAuthor, "anchored synthetic")
		fs.Push(msg)
		messageEvent(t, log, ts)
		fs.Push(mustPin(t, fs, ch, ts, true))
		log.wait(t, "pinned update", func(evs []Event) bool {
			for _, ev := range evs {
				if ev.Type == "update" && ev.TS == ts && ev.Msg != nil && ev.Msg.Pinned {
					return true
				}
			}
			return false
		})
		waitPinned(t, a, ch, ts, true)
	})

	// Pinned and unpinned before the message came: it arrives unpinned, and
	// stays so through a refetch.
	t.Run("UnpinBeforeMessage", func(t *testing.T) {
		a, fs, log := rtApp(t)
		ch := fs.ChannelIDs()[1]
		if _, err := a.History(context.Background(), ch, ""); err != nil {
			t.Fatal(err)
		}
		ts, msg := fs.PostQuiet(ch, pinAuthor, "anchored synthetic")
		fs.Push(mustPin(t, fs, ch, ts, true))
		fs.Push(mustPin(t, fs, ch, ts, false))
		fs.Push(msg)
		if ev := messageEvent(t, log, ts); ev.Msg.Pinned {
			t.Error("message event pinned after pin_removed")
		}
		waitPinned(t, a, ch, ts, false)
		if _, err := a.Refresh(context.Background(), ch); err != nil {
			t.Fatal(err)
		}
		waitPinned(t, a, ch, ts, false)
	})

	// Pinned in a conversation nothing loaded yet: opening it shows the pin
	// (Slack's history carries it), also when the pin event lands while that
	// history read is out and its answer predates the pin.
	t.Run("PinUnloadedChannelThenOpen", func(t *testing.T) {
		t.Run("pinned before open", func(t *testing.T) {
			a, fs, _ := rtApp(t)
			ch := fs.ChannelIDs()[2]
			if a.S.Timeline(ch) != nil {
				t.Log("prefetch loaded the channel already") // the next subtest forces the read
			}
			ts, msg := fs.PostQuiet(ch, pinAuthor, "anchored synthetic")
			fs.Push(msg)
			fs.Push(mustPin(t, fs, ch, ts, true))
			dl := time.Now().Add(5 * time.Second)
			for a.S.PinSeq() == 0 && time.Now().Before(dl) {
				time.Sleep(5 * time.Millisecond)
			}
			if _, err := a.History(context.Background(), ch, ""); err != nil {
				t.Fatal(err)
			}
			waitPinned(t, a, ch, ts, true)
		})
		t.Run("pin during the history read", func(t *testing.T) {
			a, fs, _ := rtApp(t)
			ch := fs.ChannelIDs()[3]
			ts, msg := fs.PostQuiet(ch, pinAuthor, "anchored synthetic")
			fs.Push(msg)
			before := fs.CallCount("conversations.history")
			fs.SetFault("conversations.history", fakeslack.Fault{ReplyDelay: 600 * time.Millisecond, Times: 1})
			done := make(chan error, 1)
			go func() { done <- a.loadLatest(context.Background(), ch) }()
			dl := time.Now().Add(5 * time.Second)
			for fs.CallCount("conversations.history") == before && time.Now().Before(dl) {
				time.Sleep(2 * time.Millisecond)
			}
			time.Sleep(100 * time.Millisecond) // the answer is made (unpinned) and held
			seq := a.S.PinSeq()
			fs.Push(mustPin(t, fs, ch, ts, true))
			for a.S.PinSeq() == seq && time.Now().Before(dl) {
				time.Sleep(2 * time.Millisecond)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			waitPinned(t, a, ch, ts, true)
		})
	})

	// A thread reply pinned before it arrives keeps the pin in the open
	// thread.
	t.Run("PinThreadReplyBeforeReply", func(t *testing.T) {
		a, fs, log := rtApp(t)
		ch := fs.ChannelIDs()[1]
		if _, err := a.History(context.Background(), ch, ""); err != nil {
			t.Fatal(err)
		}
		tl := timelineOf(a, ch)
		parent := tl[len(tl)-1].TS
		a.S.SetThread(ch, parent, []slack.Message{{Type: "message", TS: parent, ThreadTS: parent, User: pinAuthor, Text: "root"}})
		now := time.Now()
		reply := fmt.Sprintf("%d.%06d", now.Unix(), now.Nanosecond()/1000)
		item := map[string]any{"type": "message", "ts": reply, "thread_ts": parent, "user": pinAuthor, "text": "pinned reply"}
		fs.Push(map[string]any{"type": "pin_added", "user": fakeslack.SelfID, "channel_id": ch, "event_ts": reply, "pin_count": 1,
			"pinned_info": map[string]any{"channel": ch, "pinned_by": fakeslack.SelfID, "pinned_ts": now.Unix()},
			"item":        map[string]any{"type": "message", "channel": ch, "created": now.Unix(), "created_by": fakeslack.SelfID, "message": item}})
		fs.Push(map[string]any{"type": "message", "channel": ch, "user": pinAuthor, "text": "pinned reply", "ts": reply,
			"thread_ts": parent, "event_ts": reply})
		if ev := messageEvent(t, log, reply); !ev.Msg.Pinned {
			t.Error("reply's message event isn't pinned")
		}
		th, _ := a.S.Thread(ch, parent)
		got := false
		for i := range th {
			if th[i].TS == reply {
				got = a.message(ch, &th[i]).Pinned
			}
		}
		if !got {
			t.Errorf("thread copy of the reply isn't pinned: %+v", th)
		}
	})

	// The viewer's own send, pinned right away: whichever of the reply, the
	// pin and the echo comes first, it ends pinned (a late echo used to
	// replace the pinned row with an unpinned copy).
	t.Run("PinOwnSend", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			pinPrereply bool // pin_added before chat.postMessage answers
		}{
			{"pin after the reply, echo last", false},
			{"pin before the reply, echo last", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				a, fs, log := rtApp(t)
				ch := fs.ChannelIDs()[1]
				if _, err := a.History(context.Background(), ch, ""); err != nil {
					t.Fatal(err)
				}
				var mu sync.Mutex
				var posted map[string]any
				pin := func(msg map[string]any) {
					ts, _ := msg["ts"].(string)
					fs.Push(map[string]any{"type": "pin_added", "user": fakeslack.SelfID, "channel_id": ch, "event_ts": ts, "pin_count": 1,
						"pinned_info": map[string]any{"channel": ch, "pinned_by": fakeslack.SelfID, "pinned_ts": time.Now().Unix()},
						"item":        map[string]any{"type": "message", "channel": ch, "created_by": fakeslack.SelfID, "message": msg}})
				}
				seq := a.S.PinSeq()
				fs.OnPost = func(_ url.Values, msg map[string]any) {
					mu.Lock()
					posted = msg
					mu.Unlock()
					if tc.pinPrereply {
						pin(msg)
						dl := time.Now().Add(5 * time.Second)
						for a.S.PinSeq() == seq && time.Now().Before(dl) { // applied before the reply
							time.Sleep(2 * time.Millisecond)
						}
					}
				}
				got, err := a.Send(context.Background(), SendOpts{Channel: ch, Text: "anchored own"})
				if err != nil {
					t.Fatal(err)
				}
				mu.Lock()
				msg := posted
				mu.Unlock()
				if !tc.pinPrereply {
					pin(msg)
					waitPinned(t, a, ch, got.TS, true)
				}
				if tc.pinPrereply && !got.Pinned {
					t.Error("Send's message isn't pinned")
				}
				ev := map[string]any{"type": "message", "channel": ch, "event_ts": msg["ts"]}
				for k, v := range msg {
					ev[k] = v
				}
				n := len(log.all())
				fs.Push(ev) // the late echo
				var echo Event
				log.wait(t, "echo applied", func(evs []Event) bool {
					for _, e := range evs[n:] {
						if e.Type == "update" && e.TS == got.TS && e.Msg != nil {
							echo = e
							return true
						}
					}
					return false
				})
				if !echo.Msg.Pinned || echo.Msg.PinnedBy != fakeslack.SelfID {
					t.Errorf("after the echo: pinned %v by %q, want by you", echo.Msg.Pinned, echo.Msg.PinnedBy)
				}
				waitPinned(t, a, ch, got.TS, true)
			})
		}
	})

	// With realtime off the 20 s poll refetches the open conversation, whose
	// page carries pinned_to: a pin made elsewhere shows, and so does its
	// removal.
	t.Run("PinThroughPolling", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { fs.Close() })
		a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
		a.pollEvery = 30 * time.Millisecond
		t.Cleanup(a.Shutdown)
		if err := a.Boot(context.Background()); err != nil {
			t.Fatal(err)
		}
		ch := fs.ChannelIDs()[1]
		if _, err := a.History(context.Background(), ch, ""); err != nil {
			t.Fatal(err)
		}
		tl := timelineOf(a, ch)
		ts := tl[len(tl)-1].TS
		mustPin(t, fs, ch, ts, true) // nobody hears the event
		waitPinned(t, a, ch, ts, true)
		mustPin(t, fs, ch, ts, false)
		waitPinned(t, a, ch, ts, false)
	})

	t.Run("ReactOptimisticBeforeAPI", func(t *testing.T) {
		e := newReactEnv(t)
		done := e.react(":tada:", true)
		f := e.call(t) // reactions.add is in flight, unanswered
		if f.Get("name") != "tada" || f.Get("timestamp") != e.ts || f.Get("channel") != e.ch {
			t.Fatalf("reactions.add form %v", f)
		}
		m := e.update(t) // ...and the reaction is already there
		r, ok := reaction(m, "tada")
		if !ok || !r.Self || r.Count != 1 || len(r.Users) != 1 || r.Users[0] != fakeslack.SelfID {
			t.Fatalf("optimistic reaction %+v (ok %v)", r, ok)
		}
		select {
		case err := <-done:
			t.Fatalf("React returned (%v) before the API answered", err)
		default:
		}

		// a poll/refresh that raced the call returns the message without the
		// reaction (the fake never stores reactions): the overlay keeps it
		p, err := e.a.Refresh(context.Background(), e.ch)
		if err != nil {
			t.Fatal(err)
		}
		for _, pm := range p.Messages {
			if pm.TS == e.ts {
				if r, ok := reaction(pm, "tada"); !ok || !r.Self || r.Count != 1 {
					t.Fatalf("refresh dropped the pending reaction: %+v", pm.Reactions)
				}
			}
		}

		e.answer <- map[string]any{"ok": true}
		if err := <-done; err != nil {
			t.Fatal(err)
		}

		// the realtime echo of our own reaction never counts twice. (The stale
		// refresh above replaced the stored copy, so this first echo puts the
		// reaction back in the store: one update, count 1.)
		echo := rtm("reaction_added", map[string]any{"user": fakeslack.SelfID, "reaction": "tada",
			"item": map[string]any{"type": "message", "channel": e.ch, "ts": e.ts}})
		e.a.handle(echo)
		if r, _ := reaction(e.stored(t), "tada"); r.Count != 1 || len(r.Users) != 1 || !r.Self {
			t.Fatalf("after the echo: %+v", r)
		}
		e.drain()
		e.a.handle(echo) // with the store up to date: a no-op, no event
		e.noUpdate(t, 300*time.Millisecond)
		if r, _ := reaction(e.stored(t), "tada"); r.Count != 1 || len(r.Users) != 1 {
			t.Fatalf("after a second echo: %+v", r)
		}

		// someone else reacting the same still counts
		e.a.handle(rtm("reaction_added", map[string]any{"user": "U0OTHER001", "reaction": "tada",
			"item": map[string]any{"type": "message", "channel": e.ch, "ts": e.ts}}))
		if r, _ := reaction(e.update(t), "tada"); r.Count != 2 || !r.Self {
			t.Fatalf("other user's reaction: %+v", r)
		}
	})

	t.Run("ReactRollbackOnError", func(t *testing.T) {
		e := newReactEnv(t)
		done := e.react("tada", true)
		e.call(t)
		if _, ok := reaction(e.update(t), "tada"); !ok {
			t.Fatal("no optimistic reaction")
		}
		e.answer <- map[string]any{"ok": false, "error": "invalid_name"}
		if err := <-done; !isCode(err, "invalid_name") {
			t.Fatalf("React error %v, want invalid_name", err)
		}
		if m := e.update(t); len(m.Reactions) != 0 {
			t.Fatalf("not rolled back: %+v", m.Reactions)
		}
		if m := e.stored(t); len(m.Reactions) != 0 {
			t.Fatalf("store not rolled back: %+v", m.Reactions)
		}
	})

	t.Run("ReactRemoveOptimisticAndRollback", func(t *testing.T) {
		e := newReactEnv(t)
		// a reaction from the viewer and one other person
		e.a.S.Mutate(e.ch, e.ts, func(m *slack.Message) {
			m.Reactions = []slack.Reaction{{Name: "eyes", Count: 2, Users: []string{"U0OTHER001", fakeslack.SelfID}},
				{Name: "wave", Count: 2, Users: []string{fakeslack.SelfID, "U0OTHER001"}}}
		})
		before := e.stored(t)

		done := e.react("eyes", false)
		e.call(t)
		r, ok := reaction(e.update(t), "eyes")
		if !ok || r.Self || r.Count != 1 {
			t.Fatalf("optimistic remove: %+v", r)
		}
		// the copy handed out before wasn't changed underneath its holder
		if br, _ := reaction(before, "eyes"); br.Count != 2 || len(br.Users) != 2 || br.Users[1] != fakeslack.SelfID {
			t.Fatalf("an earlier copy changed: %+v", br)
		}
		e.answer <- map[string]any{"ok": false, "error": "invalid_name"}
		if err := <-done; err == nil {
			t.Fatal("no error")
		}
		if r, _ := reaction(e.update(t), "eyes"); !r.Self || r.Count != 2 {
			t.Fatalf("remove not rolled back: %+v", r)
		}

		// and a successful remove, then its echo (another reaction: the client
		// backs off repeating a request that just failed)
		done = e.react("wave", false)
		e.call(t)
		e.update(t)
		e.answer <- map[string]any{"ok": true}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		e.a.handle(rtm("reaction_removed", map[string]any{"user": fakeslack.SelfID, "reaction": "wave",
			"item": map[string]any{"type": "message", "channel": e.ch, "ts": e.ts}}))
		e.noUpdate(t, 300*time.Millisecond)
		if r, _ := reaction(e.stored(t), "wave"); r.Count != 1 || r.Self || len(r.Users) != 1 {
			t.Fatalf("after remove + echo: %+v", r)
		}
	})

	// already_reacted means the server agrees: keep it, no rollback.
	t.Run("ReactAlreadyReacted", func(t *testing.T) {
		e := newReactEnv(t)
		done := e.react("tada", true)
		e.call(t)
		e.update(t)
		e.answer <- map[string]any{"ok": false, "error": "already_reacted"}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		e.noUpdate(t, 200*time.Millisecond)
		if r, _ := reaction(e.stored(t), "tada"); !r.Self || r.Count != 1 {
			t.Fatalf("%+v", r)
		}
	})

	// TestReactBeginEchoBeforeReply: ReactBegin is the optimistic half alone
	// (popups.React shows its update in the frame of the pick): a custom
	// emoji on a thread reply changes the stored reply at once, with the
	// emoji's URL; the realtime echo of the viewer's own reaction landing
	// before reactions.add answers counts once, and so does the reply after it.
	t.Run("ReactBeginEchoBeforeReply", func(t *testing.T) {
		e := newReactEnv(t)
		const pic = "https://emoji.slack-edge.com/T0FAKE/verity/0a1b2c.png"
		e.a.S.CustomEmoji.Set(map[string]string{"verity": pic})
		root, reply := e.ts, "9999999998.000002"
		e.a.S.SetThread(e.ch, root, []slack.Message{
			{Type: "message", TS: root, ThreadTS: root, User: "U0OTHER001", Text: "root", ReplyCount: 1},
			{Type: "message", TS: reply, ThreadTS: root, User: "U0OTHER001", Text: "a reply"},
		})
		storedReply := func() slack.Message {
			th, _ := e.a.S.Thread(e.ch, root)
			for _, m := range th {
				if m.TS == reply {
					return m
				}
			}
			t.Fatal("the reply left the store")
			return slack.Message{}
		}
		count := func() (int, bool) {
			for _, r := range storedReply().Reactions {
				if r.Name == "verity" {
					return r.Count, len(r.Users) == 1 && r.Users[0] == fakeslack.SelfID
				}
			}
			return 0, false
		}
		ev, call := e.a.ReactBegin(e.ch, reply, ":verity:", true)
		if ev == nil || ev.Msg == nil || ev.TS != reply || ev.ThreadTS != root {
			t.Fatalf("ReactBegin's update %+v", ev)
		}
		if r, ok := reaction(*ev.Msg, "verity"); !ok || !r.Self || r.Count != 1 || r.URL != pic {
			t.Fatalf("the update's pill %+v (ok %v), want the viewer's with %s", r, ok, pic)
		}
		done := make(chan error, 1)
		go func() { done <- call(context.Background()) }()
		if f := e.call(t); f.Get("name") != "verity" || f.Get("timestamp") != reply {
			t.Fatalf("reactions.add form %v", f)
		}
		// the echo first, while the call is out
		e.a.handle(rtm("reaction_added", map[string]any{"user": fakeslack.SelfID, "reaction": "verity",
			"item": map[string]any{"type": "message", "channel": e.ch, "ts": reply}}))
		if n, self := count(); n != 1 || !self {
			t.Fatalf("after the early echo: count %d, the viewer's %v", n, self)
		}
		e.answer <- map[string]any{"ok": true}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if n, self := count(); n != 1 || !self {
			t.Fatalf("after the reply: count %d, the viewer's %v", n, self)
		}
		// a second pick of the same: nothing changes, nothing to show
		if ev, call := e.a.ReactBegin(e.ch, reply, "verity", true); ev != nil {
			t.Errorf("already reacted, yet an update %+v", ev)
		} else {
			go func() { _ = call(context.Background()) }()
			e.call(t)
			e.answer <- map[string]any{"ok": false, "error": "already_reacted"}
		}
	})
}
