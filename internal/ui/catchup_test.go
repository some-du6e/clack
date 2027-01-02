package ui

import (
	"testing"
	"time"

	"gioui.org/io/key"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
)

// The catch-up after a slow reconnect (core/catchup.go) brings the sidebar
// up to date and leaves what the viewer is at alone: the open channel, its
// messages, the text being typed and the selection in it.
func TestCatchUpKeepsWhatIsOpen(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	c := e.a.data.core
	ids := fs.ChannelIDs()
	ch, left := ids[2], ids[5]
	e.openChannel(ch)
	e.until("the channel's history", 20*time.Second, func() bool { return e.loadedMessages(ch) > 0 })
	c.SetRealtime(true)
	e.until("the socket", 20*time.Second, func() bool { return c.RTM.Connected() && fs.Sockets() > 0 })
	e.focusComposer(ch, "")
	const typed = "synthetic half a sentence"
	e.typeText(typed)
	e.frame()
	e.key("A", key.ModShortcut)
	e.frame()
	e.frame()
	comp, ok := e.a.convoFor(ch, "").comp.(interface{ DocText() string })
	if !ok || comp.DocText() != typed {
		t.Fatalf("the composer didn't take the text (%v)", ok)
	}
	sel := e.r.EditorState().Selection.Range
	if sel.Start == sel.End {
		t.Fatal("nothing is selected")
	}
	had := e.ownSendList(ch).LoadedTS()

	fs.JoinQuietly(slack.Conversation{ID: "C0SYNJOINED", Name: "synthetic-joined", IsChannel: true}, true)
	fs.LeaveQuietly(left)
	fs.EditQuietly(ch, func(c *slack.Conversation) { c.Name = "synthetic-renamed" })
	fs.DropSockets()
	m := &e.a.data.m
	e.until("the sidebar caught up", 30*time.Second, func() bool {
		open := m.Convs[ch]
		return m.Convs["C0SYNJOINED"] != nil && m.Convs[left] == nil && open != nil && open.Name == "synthetic-renamed"
	})
	e.settle(500 * time.Millisecond)
	if got := e.a.router.Current().Channel(); got != ch {
		t.Errorf("%s is open, want %s", got, ch)
	}
	if got := comp.DocText(); got != typed {
		t.Errorf("the composer holds %q", got)
	}
	if got := e.r.EditorState().Selection.Range; got != sel {
		t.Errorf("the selection is %+v, was %+v", got, sel)
	}
	holds := map[string]bool{}
	for _, ts := range e.ownSendList(ch).LoadedTS() {
		holds[ts] = true
	}
	for _, ts := range had {
		if !holds[ts] {
			t.Errorf("message %s left the list", ts)
		}
	}
}
