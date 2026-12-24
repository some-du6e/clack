package messages

import (
	"encoding/json"
	"image"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/slack"
)

// The reply bar sat 4px up over a compact huddle message's Join Huddle.
// Slack's gaps: 4px above the button (.contentWithHugAttachment__sm2TO);
// under it the container's 4px and the body's 4px :after, less the reply
// bar's -4px margin, or the reaction bar's (--system_message).
func TestHuddleJoinSpacingLikeSlack(t *testing.T) {
	const ts = "1700000100.000100"
	room, _ := json.Marshal(map[string]any{"id": "R0LIVE", "channels": []string{tHuddleCh}, "date_start": 1700000100,
		"date_end": 0, "has_ended": false, "participants": []string{"UBOB"}, "participant_history": []string{"UBOB"}})
	for _, reacted := range []bool{false, true} {
		m := slack.Message{Type: "message", Subtype: "huddle_thread", TS: ts, ThreadTS: ts, User: tBot,
			Text: "A huddle started", Room: room, ReplyCount: 2, ReplyUsers: []string{"UALICE", "UBOB"},
			ReplyUsersN: 2, LatestReply: "1700000200.000100"}
		if reacted {
			m.Reactions = []slack.Reaction{{Name: "tada", Count: 1, Users: []string{"UBOB"}}}
		}
		e := newCtxEnvSetup(t, tHuddleCh, []slack.Message{m}, func(app *core.App) {
			app.SetExperimentGroup("system_messages_redesign_m1", "on")
		})
		r := e.row(ts)
		if r == nil {
			t.Fatal("no huddle row")
		}
		// the buttons' vertical extents, row-local, found by hovering down
		// a column inside both
		top := e.v.s.pos[e.v.s.sel.keyIdx[ts]]
		x := float32(r.bodyRect.Min.X + 10)
		var join, bar image.Rectangle
		grow := func(span *image.Rectangle, y int) {
			*span = span.Union(image.Rect(0, y, 1, y+1))
		}
		for y := 0; y < r.height; y++ {
			e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(x, float32(top+y)+.5)})
			e.frame()
			if r.hmJoin.Hovered() {
				grow(&join, y)
			}
			if r.threadBtn.Hovered() {
				grow(&bar, y)
			}
		}
		if join.Dy() != 28 || bar.Dy() != 34 {
			t.Fatalf("reacted %v: Join Huddle %v, reply bar %v; want 28px and 34px tall", reacted, join, bar)
		}
		textBottom := max(r.bodyRect.Max.Y, r.bodyRect.Min.Y+20) // the 19.5px line
		if got := join.Min.Y - textBottom; got != 4 {
			t.Errorf("reacted %v: %dpx between the status text and Join Huddle, want 4", reacted, got)
		}
		above := join.Max.Y
		if reacted {
			if len(r.reactRects) == 0 {
				t.Fatal("no reaction pill")
			}
			if got := r.reactRects[0].Min.Y - join.Max.Y; got != 4 {
				t.Errorf("%dpx between Join Huddle and the reaction, want 4", got)
			}
			above = r.reactRects[0].Max.Y
		}
		if got := bar.Min.Y - above; got != 4 {
			t.Errorf("reacted %v: %dpx above the reply bar, want 4", reacted, got)
		}
		if got := r.height - bar.Max.Y; got != 4 {
			t.Errorf("reacted %v: %dpx under the reply bar, want 4", reacted, got)
		}
	}
}
