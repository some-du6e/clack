package ui

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/slackc"
)

// Karim, 2026-12-19 (alpha.186): the reply bar ("2 replies") took two
// clicks to open its thread. Their inspect report has ShowSendingBot on,
// whose ProgressiveDisclosureSuccessCoachmarkWrapper context wrap sits
// around the bar (MessageKitGutter < ProgressiveDisclosure… < Message).
// One click, the pointer moved onto the bar over a few frames, must open
// the thread with the plugin on, a thread already open in the pane or not.
func TestSlickViewReplyBarOneClickShowSendingBot(t *testing.T) {
	const rootA, rootB = "1700000000.000100", "1700000060.000200"
	e := newSV(t)
	e.ca.S.SetLatest(ttGen, []slack.Message{
		{Type: "message", TS: rootA, ThreadTS: rootA, User: svAlice, Text: "synthetic root one", ReplyCount: 2,
			ReplyUsers: []string{svBob}, LatestReply: "1700000300.000100"},
		{Type: "message", TS: rootB, ThreadTS: rootB, User: svBob, Text: "synthetic root two", ReplyCount: 2,
			ReplyUsers: []string{svAlice}, LatestReply: "1700000400.000100"},
	}, false)
	for _, r := range []string{rootA, rootB} {
		e.ca.S.SetThread(ttGen, r, []slack.Message{
			{Type: "message", TS: r, ThreadTS: r, User: svAlice, Text: "root", ReplyCount: 1},
			{Type: "message", TS: r[:10] + ".900000", ThreadTS: r, User: svBob, Text: "a reply"},
		})
	}
	e.install("ShowSendingBot", nil)
	e.until(5*time.Second, "the coachmark point patched", func() bool {
		return slackc.Patched("ProgressiveDisclosureSuccessCoachmarkWrapper")
	})
	e.a.Navigate("c/" + ttGen)
	cv := func() *messages.ChannelView {
		if c := e.a.convos[ttGen+"/"]; c != nil {
			if l, ok := c.list.(channelList); ok {
				return l.ChannelView
			}
		}
		return nil
	}
	rowOf := func(ts string) (image.Rectangle, bool) {
		v := cv()
		if v == nil {
			return image.Rectangle{}, false
		}
		for _, r := range v.RowRects() {
			if r.TS == ts {
				return r.R, true
			}
		}
		return image.Rectangle{}, false
	}
	e.until(10*time.Second, "both roots drawn with their reply bars", func() bool {
		_, a := rowOf(rootA)
		_, b := rowOf(rootB)
		return a && b && e.tree(`"n":"ProgressiveDisclosureSuccessCoachmarkWrapper"`) != ""
	})
	for i := 0; i < 5; i++ {
		e.frame()
	}
	clickBar := func(ts string) {
		t.Helper()
		r, _ := rowOf(ts)
		// the bar: the row's bottom 34 px, 4 px over its padding
		p := image.Pt(r.Min.X+120, r.Max.Y-25)
		from := image.Pt(p.X, r.Min.Y+8)
		for i := 0; i <= 4; i++ {
			q := from.Add(p.Sub(from).Mul(i).Div(4))
			e.clock += 30 * time.Millisecond
			e.rt.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(q.X), float32(q.Y)), Time: e.clock})
			e.frame()
		}
		for i := 0; i < 5; i++ {
			e.frame()
		}
		pt := f32.Pt(float32(p.X), float32(p.Y))
		e.clock += time.Second
		e.rt.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt, Time: e.clock})
		e.frame()
		e.rt.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt, Time: e.clock + 90*time.Millisecond})
		e.frame()
	}
	opened := func(ts string) bool {
		s := e.a.secondary
		return s.kind == secThread && !s.hidden && s.channel == ttGen && s.ts == ts
	}
	clickBar(rootA)
	if !e.wait(3*time.Second, func() bool { return opened(rootA) }) {
		t.Fatalf("one click on the reply bar with ShowSendingBot on didn't open the thread (secondary %+v)", e.a.secondary.kind)
	}
	for i := 0; i < 10; i++ {
		e.frame()
	}
	clickBar(rootB)
	if !e.wait(3*time.Second, func() bool { return opened(rootB) }) {
		t.Fatalf("with a thread open, one click on another reply bar didn't switch to it (pane on %s)", e.a.secondary.ts)
	}
}
