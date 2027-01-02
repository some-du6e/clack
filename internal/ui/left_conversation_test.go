package ui

import (
	"reflect"
	"testing"
	"time"

	"gioui.org/op"

	"github.com/some-du6e/clack/internal/fakeslack"
)

// recorded is how many things (pictures, glyph paths, handlers) ops holds.
func recorded(ops *op.Ops) int {
	return reflect.ValueOf(&ops.Internal).Elem().FieldByName("refs").Len()
}

// A conversation left lets go of the frame its list recorded, whether the
// route moved between two frames or in the middle of one, after the list had
// drawn (a link, the quick switcher). The list and its day pills keep calls
// into the recording, so a pane only forgotten stayed whole: a long session
// held a screen of plugin trees and pictures for each conversation visited.
// It draws again on the way back.
func TestLeftConversationLetsItsFrameGo(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	a, b := fs.ChannelIDs()[1], fs.ChannelIDs()[2]
	show := func(ch string) *keptPane[listKey] {
		t.Helper()
		e.openChannel(ch)
		e.until("history", 10*time.Second, func() bool { return e.loadedMessages(ch) > 0 })
		e.settle(200 * time.Millisecond)
		p := e.a.convos[ch+"/"].pane
		if p == nil || recorded(&p.ops) == 0 {
			t.Fatalf("%s is on screen and its pane has no recording", ch)
		}
		return p
	}
	for _, tc := range []struct {
		name  string
		leave func()
	}{
		{"between frames", func() { e.openChannel(b) }},
		{"in the middle of one", func() {
			e.a.ShowOverlay(&navOverlay{nav: func() { e.a.Navigate("c/" + b) }})
			e.frame()
		}},
	} {
		p := show(a)
		tc.leave()
		e.frame()
		e.frame()
		if got := string(e.a.router.Current()); got != "c/"+b {
			t.Fatalf("%s: at %s, want c/%s", tc.name, got, b)
		}
		if n := recorded(&p.ops); n != 0 {
			t.Errorf("left %s: the conversation's recording still holds %d things", tc.name, n)
		}
		show(a)
	}
}
