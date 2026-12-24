package views

import (
	"fmt"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
)

// An entry that came while the socket was down shows in the open list once
// it reconnects, with no refresh: the badge counted it already.
func TestActivityRereadsAfterSocketGap(t *testing.T) {
	sz := fakeslack.Small
	sz.Views = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	v, e := actOrderView(actOrderBoot(t, fs, t.TempDir()))
	e.until(t, "the feed", func() bool { return len(actPage(v).Items) > 0 && !v.data.busy() })

	// nothing about this thread is pushed: the socket never tells of it
	ch := fakeslack.ViewsChannel
	at := func(ago time.Duration) string { return fmt.Sprintf("%d.000100", time.Now().Add(-ago).Unix()) }
	root, reply := at(time.Hour), at(time.Minute)
	fs.PostAtQuiet(ch, root, fakeslack.SelfID, "a synthetic question")
	fs.ReplyAtQuiet(ch, root, reply, "U0FAKE00001", "a synthetic answer")
	fs.UpsertActivity(fakeslack.ActivityThreadEntry(ch, root, reply, reply, 1))
	key := fakeslack.ActivityThreadKey(ch, root)
	fs.DropSockets()
	e.until(t, "the missed entry after the reconnect", func() bool {
		for _, it := range actPage(v).Items {
			if actKey(&it) == key {
				return true
			}
		}
		return false
	})
}

func TestActivityMissedEvents(t *testing.T) {
	for _, c := range []struct {
		ev   core.Event
		want bool
	}{
		{core.Event{Type: "connection", Connected: true}, true},
		{core.Event{Type: "connection", Connected: true, Fast: true}, false}, // replayed
		{core.Event{Type: "connection"}, false},
		{core.Event{Type: "poll"}, true},
		{core.Event{Type: "resync"}, true},
		{core.Event{Type: "counts"}, false},
	} {
		if got := actMissed(c.ev); got != c.want {
			t.Errorf("actMissed(%s connected=%v fast=%v) = %v, want %v", c.ev.Type, c.ev.Connected, c.ev.Fast, got, c.want)
		}
	}
}
