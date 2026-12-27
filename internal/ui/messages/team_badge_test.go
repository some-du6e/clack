package messages

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// An external sender's organization: its 16px icon on the avatar's corner,
// hanging 2px over it, with the name as its tooltip; in Compact before the
// sender's name instead, in the channel and its threads. A colleague has
// none, and a grouped row (no avatar) neither; a thread's first reply is
// never grouped with its root.
func TestExternalSenderBadge(t *testing.T) {
	const ch, team, root = "C0SHARED1", "T0PARTNER1", "1700000000.000100"
	const own, next, grouped = "1700007200.000100", "1700000010.000100", "1700000020.000100"
	for _, c := range []struct {
		name          string
		dense, thread bool
		icon          string
	}{
		{"clean", false, false, `{"image_34":"https://avatars.invalid/partner-34.png"}`},
		{"clean, initials", false, false, `{"image_default":true}`},
		{"clean thread", false, true, `{"image_default":true}`},
		{"compact", true, false, `{"image_default":true}`},
		{"compact thread", true, true, `{"image_default":true}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			setDense(t, c.dense)
			app, fs := newTestApp(t)
			fs.mu.Lock()
			fs.answer["team.info"] = `{"ok":true,"team":{"id":"` + team + `","name":"Partner Co","icon":` + c.icon + `}}`
			fs.mu.Unlock()
			app.S.PutUsers([]slack.User{
				{ID: "U0EXT1", TeamID: team, Name: "sam", RealName: "Sam Partner", Profile: slack.Profile{DisplayName: "sam"}},
				{ID: "U0OWN1", TeamID: "T0266FRGM", Name: "robin", RealName: "Robin Example", Profile: slack.Profile{DisplayName: "robin"}},
			})
			app.S.PutConv(slack.Conversation{ID: ch, Name: "partners", IsChannel: true, IsMember: true, IsExtShared: true})
			msg := func(ts, user, text string) slack.Message {
				m := slack.Message{Type: "message", TS: ts, User: user, Text: text}
				if c.thread {
					m.ThreadTS = root
				}
				return m
			}
			ms := []slack.Message{msg(root, "U0EXT1", "synthetic hello"), msg(next, "U0EXT1", "and more"), msg(grouped, "U0EXT1", "and more still"), msg(own, "U0OWN1", "synthetic answer")}
			h := coreHost{app: app, th: theme.New(false)}
			var v interface {
				Layout(layout.Context) layout.Dimensions
			}
			var rows func() map[string]*row
			if c.thread {
				ms[0].ReplyCount = 3
				app.S.SetLatest(ch, ms[:1], false)
				app.S.SetThread(ch, root, ms)
				tv := NewThreadView(h, ch, root)
				v, rows = tv, func() map[string]*row { return tv.s.rows }
			} else {
				app.S.SetLatest(ch, ms, false)
				cv := NewChannelView(h, ch)
				v, rows = cv, func() map[string]*row { return cv.s.rows }
			}
			var r input.Router
			ops := new(op.Ops)
			now := time.Now()
			frame := func() {
				ops.Reset()
				now = now.Add(20 * time.Millisecond)
				v.Layout(layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(900, 700)), Now: now, Source: r.Source()})
				r.Frame(ops)
			}
			until(t, 5*time.Second, "the organization's icon", frame, func() bool {
				x := rows()[root]
				if x == nil || rows()[own] == nil {
					return false
				}
				name, _, _ := app.Team(team, 16)
				got, _ := x.teamBadge.Drawn()
				return got == team && name == "Partner Co"
			})
			_, at := rows()[root].teamBadge.Drawn()
			want := image.Rect(22, 22, 38, 38)
			if c.dense {
				want = image.Rect(0, 3, 16, 19)
			}
			if at != want {
				t.Errorf("the icon is at %v, want %v", at, want)
			}
			if got, _ := rows()[own].teamBadge.Drawn(); got != "" {
				t.Errorf("a colleague has %s's icon", got)
			}
			if x := rows()[grouped]; x != nil && !c.dense {
				if got, _ := x.teamBadge.Drawn(); got != "" {
					t.Errorf("a grouped row has %s's icon", got)
				}
			}
			// the tooltip: sweep the row for the icon, then wait 150 ms
			b := &rows()[root].teamBadge
			shown := false
			var evT time.Duration
		sweep:
			for y := 2; y < 700; y += 6 {
				for x := 10; x < 130; x += 6 {
					evT += time.Millisecond
					r.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(float32(x), float32(y)), Source: pointer.Mouse, Time: evT})
					frame()
					if !b.Hovered() {
						continue
					}
					if b.Showing(now) {
						t.Error("the tooltip showed at once; Slack waits 150 ms")
					}
					for k := 0; k < 10; k++ {
						frame()
					}
					shown = b.Showing(now)
					break sweep
				}
			}
			if !shown {
				t.Error("no tooltip over the icon")
			}
		})
	}
}
