package messages

import (
	"encoding/json"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"gioui.org/op"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Karim, 2026-11-10: a huddle message drew as "Slackbot: A huddle
// started" over a legacy "Huddle / Huddle in progress / Nov 10th" card.
// Slack draws a huddle_thread message without its poster (Slackbot) or its
// text: with system_messages_redesign_m1 on (the account's group) a
// redesigned system row, the headphones in the avatar's place, "{status}.
// {sentence}" and the time, the small Join Huddle under it while you can
// join; with the experiment off the status is the sender's name (a span,
// no APP badge) with the LIVE or MISSED badge, by HuddleMsgAvatar's tile.
// Synthetic rooms only.
const (
	tHuddleCh                   = "C0HUDDLE1"
	tsLive, tsDone, tsMissed    = "1700000100.000100", "1700000900.000100", "1700001900.000100"
	tsHuddleNext, tsHuddleLater = "1700000160.000100", "1700001960.000100"
)

// huddleTestMsgs are a live huddle (bob in it, you not), one you were in
// with bob, one you missed, and ordinary messages after two of them.
func huddleTestMsgs() []slack.Message {
	ch := tHuddleCh
	room := func(v map[string]any) json.RawMessage {
		v["channels"] = []string{ch}
		b, _ := json.Marshal(v)
		return b
	}
	return []slack.Message{
		{Type: "message", Subtype: "huddle_thread", TS: tsLive, User: tBot, Text: "A huddle started",
			Room: room(map[string]any{"id": "R0LIVE", "date_start": 1700000100, "date_end": 0, "has_ended": false,
				"participants": []string{"UBOB"}, "participant_history": []string{"UBOB"}})},
		{Type: "message", Subtype: "huddle_thread", TS: tsDone, User: tBot, Text: "A huddle started",
			Room: room(map[string]any{"id": "R0DONE", "date_start": 1700000300, "date_end": 1700000900, "has_ended": true,
				"participants": []string{}, "participant_history": []string{"UBOB", tSelf}})},
		{Type: "message", Subtype: "huddle_thread", TS: tsMissed, User: tBot, Text: "A huddle started",
			Room: room(map[string]any{"id": "R0MISS", "date_start": 1700001600, "date_end": 1700001900, "has_ended": true,
				"participants": []string{}, "participant_history": []string{"UBOB"}, "missed_participants": map[string]any{tSelf: map[string]any{}}})},
		{Type: "message", TS: tsHuddleNext, User: "UALICE", Text: "joining in a sec"},
		{Type: "message", TS: tsHuddleLater, User: "UBOB", Text: "notes are in the canvas"},
	}
}

func TestHuddleMessageRowLikeSlack(t *testing.T) {
	ch := tHuddleCh
	msgs := huddleTestMsgs()
	docText := func(d richtext.Doc) string {
		var b strings.Builder
		for _, bl := range d.Blocks {
			b.WriteString(richtext.SpansText(bl.Spans))
		}
		return b.String()
	}
	for _, redesign := range []bool{true, false} {
		group := map[bool]string{true: "on", false: "off"}[redesign]
		e := newCtxEnvSetup(t, ch, msgs, func(app *core.App) {
			app.SetExperimentGroup("system_messages_redesign_m1", group)
			app.SetExperimentGroup("huddles_missed_notification", "on")
		})
		var drawn []string
		labelHook = func(txt string, _ textStyle) { drawn = append(drawn, txt) }
		e.frame()
		e.frame()
		labelHook = nil
		for _, l := range drawn {
			if l == "Slackbot" || l == "A huddle started" {
				t.Errorf("redesign %s: %q drawn (the poster or the message text)", group, l)
			}
		}
		has := func(s string) bool {
			for _, l := range drawn {
				if l == s {
					return true
				}
			}
			return false
		}
		for _, c := range []struct {
			ts, status, line, badge string
			join                    bool
		}{
			{tsLive, "A huddle is happening", "A huddle is happening. bob is already there.", "LIVE", true},
			{tsDone, "A huddle happened", "A huddle happened. You and bob were in the huddle for 10m.", "", false},
			{tsMissed, "You missed a huddle", "You missed a huddle. bob was in the huddle for 5m.", "MISSED", false},
		} {
			r := e.row(c.ts)
			if r == nil {
				t.Fatalf("redesign %s: no row %s", group, c.ts)
			}
			if !r.hmOK || r.hm.status != c.status {
				t.Errorf("redesign %s, %s: status %q (ok %v), want %q", group, c.ts, r.hm.status, r.hmOK, c.status)
			}
			if r.hm.room.Joinable != c.join {
				t.Errorf("redesign %s, %s: joinable %v, want %v", group, c.ts, r.hm.room.Joinable, c.join)
			}
			if redesign {
				if !r.m.System || r.hmName {
					t.Errorf("redesign on, %s: System %v, sender line %v; want the redesigned system row", c.ts, r.m.System, r.hmName)
				}
				if got := docText(r.m.Doc); got != c.line {
					t.Errorf("redesign on, %s: the row reads %q, want %q", c.ts, got, c.line)
				}
				continue
			}
			if r.m.System || !r.hmName || r.name != c.status || r.badge != "" {
				t.Errorf("redesign off, %s: System %v, status sender %v, name %q, app badge %q; want the status as the sender, no badge",
					c.ts, r.m.System, r.hmName, r.name, r.badge)
			}
			if c.badge != "" && !has(c.badge) {
				t.Errorf("redesign off, %s: no %s badge drawn (labels %q)", c.ts, c.badge, drawn)
			}
		}
		if redesign && !has("Join Huddle") {
			t.Errorf("redesign on: no Join Huddle under the live huddle (labels %q)", drawn)
		}
		if !redesign && (has("LIVE") && !has("A huddle is happening")) {
			t.Errorf("redesign off: the status isn't drawn as the sender (labels %q)", drawn)
		}
	}
}

// TestHuddleMessageShots (MESSAGES_AUDIT_SHOTS_DIR, the
// messages-audit-shots workflow) draws the rows above, light and dark,
// with system_messages_redesign_m1 on and off.
func TestHuddleMessageShots(t *testing.T) {
	dir := os.Getenv("MESSAGES_AUDIT_SHOTS_DIR")
	if dir == "" {
		t.Skip("MESSAGES_AUDIT_SHOTS_DIR not set (the messages-audit-shots workflow)")
	}
	for _, redesign := range []string{"on", "off"} {
		for _, dark := range []bool{false, true} {
			e := newCtxEnvSetup(t, tHuddleCh, huddleTestMsgs(), func(app *core.App) {
				app.SetExperimentGroup("system_messages_redesign_m1", redesign)
				app.SetExperimentGroup("huddles_missed_notification", "on")
			})
			th := theme.New(dark)
			e.h.th = th
			const w, h = 900, 700
			ops := new(op.Ops)
			f := func() { shotFrame(e.v, th, w, h, ops) }
			loadList(e.v, f)
			for i := 0; i < 30; i++ {
				f()
				time.Sleep(10 * time.Millisecond)
			}
			f()
			img := pixeltest.Render(t, w, h, ops)
			y0, y1 := rowsSpan(e.v.s)
			mode := map[bool]string{false: "light", true: "dark"}[dark]
			savePNG(t, filepath.Join(dir, "huddle-rows-m1-"+redesign+"-"+mode+".png"), crop(img, max(y0-8, 0), min(y1+8, h)))
		}
	}
}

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

// A huddle message said one person "is already there" while the header and
// the sidebar counted four: it kept the people of the moment it arrived.
// It follows the huddle's room events: the sentence, Join Huddle's faces,
// the LIVE badge and, once it ends, the past tense.
func TestHuddleMessageFollowsJoins(t *testing.T) {
	ch, m := tHuddleCh, huddleTestMsgs()[0]
	e := newCtxEnvSetup(t, ch, []slack.Message{m}, func(app *core.App) {
		app.SetExperimentGroup("system_messages_redesign_m1", "off")
		app.S.PutUsers([]slack.User{
			{ID: "UCARA", Name: "cara", Profile: slack.Profile{DisplayName: "cara", Image48: "https://avatars.invalid/cara-48.png"}},
			{ID: "UDAN", Name: "dan", Profile: slack.Profile{DisplayName: "dan", Image48: "https://avatars.invalid/dan-48.png"}}})
	})
	push := func(typ, user string, ended bool, in, history []string) {
		end := 0
		if ended {
			end = 1700000400
		}
		raw, _ := json.Marshal(map[string]any{"type": typ, "user": user, "channel_id": ch, "huddle": map[string]any{"channel_id": ch},
			"room": map[string]any{"id": "R0LIVE", "channels": []string{ch}, "date_start": 1700000100, "date_end": end,
				"has_ended": ended, "participants": in, "participant_history": history}})
		e.h.app.Inject(slack.Event{Type: typ, Raw: raw})
	}
	check := func(when, status, sentence, badge string, faces int, join bool) {
		t.Helper()
		var got string
		var h *richtext.HuddleRoom
		until(t, 5*time.Second, when+": "+sentence, e.frame, func() bool {
			r := e.row(tsLive)
			if r == nil || len(r.m.Doc.Blocks) == 0 || r.m.Doc.Blocks[0].Att == nil {
				return false
			}
			att := r.m.Doc.Blocks[0].Att
			got, h = "", att.Huddle
			if len(att.Text) > 0 {
				got = richtext.SpansText(att.Text[0].Spans)
			}
			return got == sentence && r.name == status
		})
		if len(h.Faces) != faces || h.Joinable != join {
			t.Errorf("%s: %d faces, joinable %v; want %d, %v", when, len(h.Faces), h.Joinable, faces, join)
		}
		live := false
		labelHook = func(txt string, _ textStyle) { live = live || txt == "LIVE" }
		e.frame()
		labelHook = nil
		if live != (badge == "LIVE") {
			t.Errorf("%s: LIVE drawn %v, want the badge %q", when, live, badge)
		}
	}
	all := []string{"UBOB", "UALICE", "UCARA", "UDAN"}
	check("as it arrived", "A huddle is happening", "bob is already there.", "LIVE", 0, true)
	for n := 2; n <= 4; n++ {
		push("sh_room_join", all[n-1], false, all[:n], all[:n])
	}
	check("four people", "A huddle is happening", "bob and 3 others are already there.", "LIVE", 3, true)
	push("sh_room_leave", "UBOB", false, all[1:3], all)
	check("two left", "A huddle is happening", "alice and cara are already there.", "LIVE", 2, true)
	push("sh_room_update", "", true, []string{}, all)
	check("ended", "A huddle happened", "bob and 3 others were in the huddle for 5m.", "", 0, false)
}
