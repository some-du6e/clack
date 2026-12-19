package store

import (
	"testing"

	"github.com/some-du6e/clack/internal/slack"
)

func TestThreadReplayStartsAtLiveCopy(t *testing.T) {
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

func TestNewestPageKeepsSocketArrivals(t *testing.T) {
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

func TestDelayedOwnEchoKeepsUnreadMentions(t *testing.T) {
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

func TestDuplicateThreadReplyDoesNotSurviveDelete(t *testing.T) {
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
