package messages

import (
	"fmt"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// The pointer crossing rows renders none of their plugins again: no prop
// of a row's says it is hovered, as none does in Slack. MessageBackground's
// hovered class and the grouped row's time are the native's own, and a
// plugin's tree around them still gets both. Clack used to send JS new
// MessageBackground and MessageKitGutter props for each row entered and
// each row left.
func TestHoverRendersNoRowPlugin(t *testing.T) {
	const ch = "C0HOVERROW"
	names := []string{"MessageWrapper", "MessageBackground", "MessageKitGutter", "Timestamp"}
	app, _ := newTestApp(t)
	app.S.PutConv(slack.Conversation{ID: ch, Name: "hovers", IsChannel: true, IsMember: true, NumMembers: 3})
	var msgs []slack.Message
	var tss []string
	for i := 0; i < 5; i++ { // one sender within the minute: every row after the first is grouped
		ts := fmt.Sprintf("%d.000100", 1700000100+i*10)
		tss = append(tss, ts)
		msgs = append(msgs, slack.Message{Type: "message", TS: ts, User: "UALICE", Text: fmt.Sprintf("grouped message %d", i)})
	}
	app.S.SetLatest(ch, msgs, false)
	rc, step := patchedEnv(t, app, passThroughJS(names), names...)
	e := &ctxEnv{t: t, h: &ctxHost{coreHost: coreHost{app: app, th: theme.New(false)}}, now: time.Now()}
	e.v = NewChannelView(e.h, ch)
	e.v.Preview = true
	s := e.v.s
	settle := func() {
		before := slackc.Awaiting()
		var waited uint64
		var sent []string
		for i, end := 0, time.Now().Add(10*time.Second); time.Now().Before(end); i++ { // until a frame waits for no tree and sends no render
			n := rc.mark()
			before = slackc.Awaiting()
			e.frame()
			step()
			if i > 5 && slackc.Awaiting() == before && rc.mark() == n && e.row(tss[4]) != nil {
				return
			}
			if waited, sent = slackc.Awaiting()-before, nil; i > 40 {
				time.Sleep(time.Millisecond)
			}
			for _, r := range rc.since(n) {
				sent = append(sent, r.name+" "+r.ts)
			}
		}
		t.Fatalf("the rows never settled: the last frame waited for %d trees, sent %q, last row shown %v", waited, sent, e.row(tss[4]) != nil)
	}
	settle()

	from := rc.mark()
	for i, ts := range []string{tss[1], tss[2], tss[3], tss[1]} {
		now := e.now.Add(time.Second)
		for _, x := range tss {
			e.row(x).compactBL = 0
		}
		e.moveTo(rowPoint(t, s, ts), now)
		for k := 1; k <= 4; k++ {
			e.frameAt(now.Add(time.Duration(k) * 20 * time.Millisecond))
			step()
		}
		if s.hoverIdx < 0 || s.items[s.hoverIdx].key != ts {
			t.Fatalf("move %d: %s isn't the hovered row", i, ts)
		}
		for _, x := range tss[1:] { // compactBL is set where the time draws
			if shown := e.row(x).compactBL != 0; shown != (x == ts) {
				t.Errorf("move %d over %s: the gutter time of %s shows: %v", i, ts, x, shown)
			}
		}
	}
	for _, r := range rc.since(from) {
		for _, n := range names {
			if r.name == n {
				t.Errorf("the pointer crossing rows rendered %s of %s again", r.name, r.ts)
			}
		}
	}
	for _, r := range rc.since(0) {
		if r.name == "MessageBackground" && r.props["hover"] != true {
			t.Errorf("MessageBackground's hover prop is %v, want true (Slack's Message)", r.props["hover"])
		}
	}
}
