package core

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"testing"

	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
)

// A huddle's message follows its huddle (huddle_rooms.go). Synthetic data.

const roomTS = "1700000100.000100"

func roomMsg(people ...string) slack.Message {
	l, _ := json.Marshal(people)
	return slack.Message{Type: "message", Subtype: "huddle_thread", TS: roomTS, User: "UB", Text: "A huddle started",
		Room: json.RawMessage(fmt.Sprintf(`{"id":"R0LIVE","name":"","channels":["C1"],"date_start":1700000100,"date_end":0,"has_ended":false,"participants":%s,"participant_history":%s}`, l, l))}
}

func roomOfMsg(t *testing.T, m *slack.Message) *richtext.HuddleRoom {
	t.Helper()
	r, ok := richtext.ParseHuddleRoom(m.Room)
	if !ok {
		t.Fatalf("no room on the message: %s", m.Room)
	}
	return r
}

func roomJoin(people ...string) slack.Event {
	return rtm("sh_room_join", map[string]any{"user": people[len(people)-1], "room": map[string]any{"id": "R0LIVE", "channels": []string{"C1"},
		"date_start": 1700000100, "date_end": 0, "has_ended": false, "participants": people, "participant_history": people}})
}

func TestHuddleMessageFollowsRoom(t *testing.T) {
	setup := func(t *testing.T) (*App, *fakeSlack, func(what string, want ...string)) {
		a, f := testApp(t)
		t.Cleanup(a.Shutdown)
		a.S.SetLatest("C1", []slack.Message{roomMsg("U1")}, false)
		return a, f, func(what string, want ...string) {
			t.Helper()
			m, _ := a.S.Find("C1", roomTS)
			if r := roomOfMsg(t, &m); !slices.Equal(r.Active, want) {
				t.Errorf("%s: %v in the message's huddle, want %v", what, r.Active, want)
			}
		}
	}

	t.Run("EveryCopy", func(t *testing.T) {
		a, _, _ := setup(t)
		a.S.SetThread("C1", roomTS, []slack.Message{roomMsg("U1")})
		a.S.PutFetched("C1", []slack.Message{roomMsg("U1")}, a.S.LiveSeq())
		evs, stop := a.Subscribe()
		defer stop()
		a.handle(roomJoin("U1", "U2"))
		if ev := next(t, evs, "update"); ev.TS != roomTS || ev.Msg == nil || !slices.Equal(ev.Msg.Doc.Blocks[0].Att.Huddle.Active, []string{"U1", "U2"}) {
			t.Errorf("the update: %+v", ev)
		}
		n := 0
		a.S.VisitMessages("C1", func(string) {}, func(m *slack.Message) {
			n++
			if r, _ := richtext.ParseHuddleRoom(m.Room); r == nil || len(r.Active) != 2 {
				t.Errorf("copy %d still has %s", n, m.Room)
			}
		})
		if n != 3 {
			t.Errorf("%d copies, want the timeline's, the thread's and the fetched one", n)
		}
	})

	t.Run("NoParticipants", func(t *testing.T) {
		a, _, people := setup(t)
		ev := func(typ, user string) {
			a.handle(rtm(typ, map[string]any{"user": user, "room": map[string]any{"id": "R0LIVE", "channels": []string{"C1"}}}))
		}
		ev("sh_room_join", "U2")
		ev("sh_room_join", "U2")
		people("after a join", "U1", "U2")
		ev("sh_room_leave", "U1")
		people("after a leave", "U2")
	})

	t.Run("OlderReadKeepsThem", func(t *testing.T) {
		a, _, people := setup(t)
		since := a.S.LiveSeq() // a history read goes out, then two people join
		a.handle(roomJoin("U1", "U2"))
		a.handle(roomJoin("U1", "U2", "U3"))
		a.S.SetLatestRead("C1", []slack.Message{roomMsg("U1")}, false, since)
		people("an older history answer", "U1", "U2", "U3")
		a.S.SetThreadSince("C1", roomTS, []slack.Message{roomMsg("U1")}, since)
		if th, _ := a.S.Thread("C1", roomTS); len(th) != 1 || len(roomOfMsg(t, &th[0]).Active) != 3 {
			t.Errorf("an older replies answer: %+v", th)
		}
		a.S.SetLatestRead("C1", []slack.Message{roomMsg("U2")}, false, a.S.LiveSeq())
		people("a newer history answer", "U2")
	})

	t.Run("ReadKeepsItsOwnNews", func(t *testing.T) {
		a, _, people := setup(t)
		since := a.S.LiveSeq()
		a.handle(roomJoin("U1", "U2"))
		m := roomMsg("U1")
		m.ThreadTS, m.ReplyCount = roomTS, 5 // replies made while the socket was down
		a.S.SetLatestRead("C1", []slack.Message{m}, false, since)
		people("the join", "U1", "U2")
		if got, _ := a.S.Find("C1", roomTS); got.ReplyCount != 5 {
			t.Errorf("%d replies after the read, want its 5", got.ReplyCount)
		}
	})

	t.Run("OlderReadOfAMessageNotHeld", func(t *testing.T) {
		a, _ := testApp(t)
		t.Cleanup(a.Shutdown)
		since := a.S.LiveSeq()
		a.handle(roomJoin("U1", "U2"))
		a.S.SetLatestRead("C1", []slack.Message{roomMsg("U1")}, false, since)
		if m, _ := a.S.Find("C1", roomTS); len(roomOfMsg(t, &m).Active) != 2 {
			t.Errorf("the first read put back %s", m.Room)
		}
	})

	t.Run("Ended", func(t *testing.T) {
		a, _, people := setup(t)
		a.handle(roomJoin("U1", "U2"))
		since := a.S.LiveSeq()
		a.handle(rtm("sh_room_update", map[string]any{"room": map[string]any{"id": "R0LIVE", "channels": []string{"C1"}, "date_start": 1700000100,
			"date_end": 1700000400, "has_ended": true, "participants": []string{}, "participant_history": []string{"U1", "U2"}}}))
		a.handle(roomJoin("U1", "U2")) // upsertCall: "trying to unend call"
		people("the end")
		a.S.SetLatestRead("C1", []slack.Message{roomMsg("U1", "U2")}, false, since)
		m, _ := a.S.Find("C1", roomTS)
		if r := roomOfMsg(t, &m); r.Live || !r.HasEnded || r.DateEnd != 1700000400 || len(r.All) != 2 {
			t.Errorf("an ended huddle started again: %+v", r)
		}
	})

	// after a launch or a slow reconnect the running huddles' list has who
	// is in them
	t.Run("RunningList", func(t *testing.T) {
		a, f, people := setup(t)
		list := func(hook func()) {
			f.mu.Lock()
			f.reply["list"] = `{"ok":true,"huddles":[{"call_id":"R0LIVE","channel_id":"C1","active_members":["U1","U2","UB"],"dropped_members":["UB"],"start_date":1700000100}]}`
			if hook != nil {
				f.hooks["list"] = func(url.Values) { hook() }
			}
			f.mu.Unlock()
			if _, err := a.ActiveHuddles(bgCtx()); err != nil {
				t.Fatal(err)
			}
		}
		list(nil)
		people("the list", "U1", "U2")
		list(func() { a.handle(roomJoin("U1", "U2", "U3")) })
		people("a join while the list was out", "U1", "U2", "U3")
	})
}
