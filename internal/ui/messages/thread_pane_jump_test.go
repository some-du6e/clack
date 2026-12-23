package messages

// api.threads.usePane() as Taut's ThreadJump calls it: jumpToReply loads a
// reply the pane doesn't hold (it answered false and nothing moved), puts
// it at the top even when it is on screen already, and topReply is the
// message at the top edge (it was the first loaded reply, so ±100 counted
// from the wrong place). Synthetic data only (the fake's huge thread).

import (
	"testing"

	"github.com/some-du6e/clack/internal/ui/theme"
)

func TestThreadPaneJumpToReply(t *testing.T) {
	app, fs := headerEnv(t)
	th := fs.AddHugeThread("pane-jump-fixture", 200000, 40)
	h := coreHost{app: app, th: theme.New(false)}
	tv := NewThreadView(h, th.Channel, th.Root)
	fh := newFindHarness(tv, h.th)
	fh.until(t, "the thread's first page", func() bool { return len(tv.s.snap.msgs) > 20 && !tv.s.snap.loading })
	reply := fs.HugeThreadReplyTS
	top := func() string {
		ts, _ := ThreadPane("topReply", th.Channel, th.Root, "").(string)
		return ts
	}
	jump := func(what, ts string) {
		t.Helper()
		if ok, _ := ThreadPane("jumpToReply", th.Channel, th.Root, ts).(bool); !ok {
			t.Fatalf("jumpToReply to %s answered false", what)
		}
		fh.until(t, what+" at the top of the pane", func() bool { return top() == ts && onScreen(tv, ts) })
	}
	jump("a reply far past the loaded ones", reply(150000))
	jump("a reply already on screen", reply(150003))
	if ok, _ := ThreadPane("jumpToReply", th.Channel, th.Root, th.Root).(bool); !ok {
		t.Fatal("jumpToReply to the root answered false")
	}
	fh.until(t, "the root on screen", func() bool { return onScreen(tv, th.Root) })
}
