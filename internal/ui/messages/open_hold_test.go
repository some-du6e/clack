package messages

// Opening a channel went skeleton, messages without plugins, messages with
// them: rows draw natively until JS's first answer. The open hold keeps the
// skeleton until then, openHoldMax at most. Synthetic data on
// internal/fakeslack.

import (
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// openHoldJS masks a word (a messages-slice view) and puts pronouns after
// the sender inside a wrapped Message (a tree inside another's).
const openHoldJS = `
const React = globalThis.React
class OpenHold extends TautPlugin {
  static id = 'OpenHold'
  static pluginName = 'Pronouns and a mask (test)'
  static description = 'test: changes what a row draws, by component and by slice'
  static authors = ['clack']
  static category = 'messages'
  static defaultConfig = { enabled: true }
  start() {
    this.api.patchComponent('Message', (O) => (p) => React.createElement(O, p))
    this.api.patchComponent('MessageSender', (O) => (p) => React.createElement(React.Fragment, null,
      React.createElement(O, p), React.createElement('span', null, 'they/them')))
    const fix = (v) => JSON.parse(JSON.stringify(v).replace(/job/g, '***'))
    const { patchSlice, mapEntries } = this.api.redux
    patchSlice('messages', (ch, bucket) => (bucket && typeof bucket === 'object'
      ? mapEntries(bucket, (ts, m) => (m && typeof m.text === 'string' && m.text.includes('job') ? fix(m) : m)) : bucket))
  }
}
return OpenHold`

func openHoldEnv(t *testing.T, ch string) (app *core.App, v *ChannelView, frame func(), ts string) {
	t.Helper()
	app, _, _ = shotsApp(t)
	app.S.PutConv(slack.Conversation{ID: ch, Name: "lunch", IsChannel: true, IsMember: true, NumMembers: 12})
	msg := lunchMsg()
	msg.Text, msg.Blocks = "the job fair", shotRich(shotSection("the job fair"))
	app.S.SetLatest(ch, []slack.Message{msg}, false)
	patchedEnv(t, app, pluginJS(openHoldJS), "Message", "MessageSender")
	until(t, 5*time.Second, "the messages slice patched", func() {}, func() bool { return tautOf().SlicePatched("messages") })
	v = NewChannelView(coreHost{app: app, th: theme.New(false)}, ch)
	return app, v, frameFn(v), msg.TS
}

func setOpenHoldMax(t *testing.T, d time.Duration) {
	old := openHoldMax
	openHoldMax = d
	t.Cleanup(func() { openHoldMax = old })
}

// A newly opened channel is held until plugins have drawn it.
func TestOpenHold(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"no unpatched rows", testOpenedChannelNeverShowsUnpatchedRows},
		{"stalled JS", testOpenHoldEndsWithJSStalled},
	} {
		t.Run(c.name, c.run)
	}
}

func testOpenedChannelNeverShowsUnpatchedRows(t *testing.T) {
	setOpenHoldMax(t, time.Minute) // a slow runner must not reach the fallback
	_, v, frame, ts := openHoldEnv(t, "C0OPENHLD1")
	held := 0
	for dl := time.Now().Add(20 * time.Second); ; {
		if time.Now().After(dl) {
			t.Fatal("the channel's messages never showed")
		}
		before := slackc.Awaiting()
		frame()
		if v.s.held {
			held++
			if got := v.RowRects(); len(got) != 0 {
				t.Errorf("RowRects reported %d rows while under the open hold", len(got))
			}
		}
		if n, shown, _ := v.LayoutSig(); shown && n > 0 {
			if slackc.Awaiting() != before {
				t.Error("the first frame showing the messages drew a patched component without its plugin's tree")
			}
			if got := rowText(v.s.rows[ts]); !strings.Contains(got, "***") {
				t.Errorf("the first frame showing the messages drew %q, want the plugin's masked text", got)
			}
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if held == 0 {
		t.Error("no frame held the rows: JS answered nothing in the first one")
	}
}

// deafBridge is a runtime that never answers a render.
type deafBridge struct{ *taut.Bridge }

func (deafBridge) Render(uint64, string, []byte)                  {}
func (deafBridge) RenderIn(uint64, uint64, int64, string, []byte) {}

func testOpenHoldEndsWithJSStalled(t *testing.T) {
	const ch = "C0OPENHLD2"
	app, v, frame, ts := openHoldEnv(t, ch)
	slackc.SetBridge(deafBridge{tautOf().Bridge()})
	setOpenHoldMax(t, 100*time.Millisecond)
	until(t, 10*time.Second, "the rows held", frame, func() bool { return v.s.held })
	until(t, 10*time.Second, "the rows shown with no answer", frame, func() bool {
		_, shown, _ := v.LayoutSig()
		return shown && v.s.rows[ts] != nil
	})
	// a message after the open never brings the skeleton back
	newer := lunchMsg()
	newer.TS = strings.Replace(newer.TS, ".000100", ".000200", 1)
	injectEvent(app, ch, "message", "", map[string]any{"ts": newer.TS, "user": "UBEN00001", "text": "me too"})
	until(t, 10*time.Second, "the new message's row", func() {
		frame()
		if v.s.held {
			t.Fatal("a message that came after the open hid the list")
		}
	}, func() bool { return v.s.rows[newer.TS] != nil })
}
