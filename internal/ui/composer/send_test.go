package composer

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/jsrt"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// A message's send checks (composer.addSendCheck: OwlMode, on by default
// in the Library) run ahead of the JS work queued before them, as a
// browser runs input ahead of its queued tasks (jsrt.UserBlocking): the
// pending copy waits for the checks, not for the renders, invalidations
// and events the plugin runtime still has queued. With plugins patching
// every row on a busy workspace that backlog was seconds (the perf job's
// plugin passes), and every own message waited through it before it
// showed (Karim, α.102: "my messages are being delayed").
func TestSendCheckAheadOfJSBacklog(t *testing.T) {
	app, _ := syntheticApp(t)
	tt := sendCheckTaut(t, app)
	rt, err := tt.JS()
	if err != nil || rt == nil {
		t.Fatalf("no JS runtime: %v", err)
	}
	check := func() (time.Duration, bool) {
		t0 := time.Now()
		done := make(chan bool, 1)
		tautSendCheck(SendCheck{ChannelID: tChGen, Text: "hello"}, func(ok bool) { done <- ok })
		select {
		case ok := <-done:
			return time.Since(t0), ok
		case <-time.After(20 * time.Second):
			t.Fatal("the send check never answered")
			return 0, false
		}
	}
	if _, ok := check(); !ok { // warm: the check's first run
		t.Fatal("the send check held the message back")
	}
	// 400 ms of JS work queued, in 10 ms tasks: what a channel's patched
	// rows leave the runtime when messages and profile changes arrive
	const tasks, each = 40, 10 * time.Millisecond
	for i := 0; i < tasks; i++ {
		rt.Post(func(*jsrt.Ctx) { time.Sleep(each) })
	}
	d, ok := check()
	if !ok {
		t.Fatal("the send check held the message back")
	}
	t.Logf("the send check answered %v after the send, %v of JS work queued before it", d.Round(time.Millisecond), tasks*each)
	if d > 120*time.Millisecond {
		t.Errorf("the send check answered %v after the send: it waited for the %v of JS work queued before it", d.Round(time.Millisecond), tasks*each)
	}
	_ = rt.Do(func(*jsrt.Ctx) error { return nil }) // the backlog, before the runtime closes
}

// A message without files goes out from its send checks' answer, not from
// the composer's next frame: the pending copy showed a frame later with
// any plugin's send check than without one (Slack's prepareAndSendMessage
// sends when its checks resolve). Here nothing lays the composer out after
// Enter, so a send waiting for a frame never goes.
func TestSendCheckedMessageGoesOutWithoutAFrame(t *testing.T) {
	c, fs, _ := composerEnv(t, nil)
	sendCheckTaut(t, c.api.a)
	syncHooks() // what the composer's Layout does at its start
	if SendChecks == nil {
		t.Fatal("the plugin's send check isn't installed")
	}
	d := NewDoc()
	d.Insert(0, "checked and sent", Attr{})
	c.ed.SetDoc(d)
	c.submit()
	text, _ := lastPost(t, fs)
	if !strings.Contains(text, "checked and sent") {
		t.Errorf("posted %q", text)
	}
}

// A plugin that wraps the send (OwlMode patches prepareAndSendMessage)
// and transforms its blocks: the native JS calls back from the patched
// thunk runs its own JS work (the transform) ahead of the queued JS too,
// as the thunk's dispatch does. JS calls a native back with a context of
// its own, and the send waited for the whole backlog there.
func TestSendThunkWorkAheadOfJSBacklog(t *testing.T) {
	c, fs, _ := composerEnv(t, nil)
	tt := pluginTaut(t, c.api.a, `start() {
    this.offs = [this.api.redux.patchThunk('prepareAndSendMessage', (orig) => (...a) => orig(...a)), this.api.onMessageSendBlocks((b) => b)]
  }
  stop() { for (const off of this.offs ?? []) off() }`)
	waitFor(t, 10*time.Second, "the patched send thunk and the transform", func() bool {
		return tt.ThunkPatched("prepareAndSendMessage") && tt.HasSendTransforms()
	})
	rt, err := tt.JS()
	if err != nil || rt == nil {
		t.Fatalf("no JS runtime: %v", err)
	}
	send := func(text string) time.Duration {
		n := len(fs.called("chat.postMessage"))
		d := NewDoc()
		d.Insert(0, text, Attr{})
		c.ed.SetDoc(d)
		t0 := time.Now()
		c.submit()
		for dl := time.Now().Add(10 * time.Second); len(fs.called("chat.postMessage")) == n; time.Sleep(2 * time.Millisecond) {
			if time.Now().After(dl) {
				t.Fatalf("%q never went out", text)
			}
		}
		return time.Since(t0)
	}
	send("warm") // the thunk's and the transform's first runs
	const tasks, each = 40, 10 * time.Millisecond
	for i := 0; i < tasks; i++ {
		rt.Post(func(*jsrt.Ctx) { time.Sleep(each) })
	}
	d := send("through the wrapped send")
	t.Logf("the wrapped send went out %v after Enter, %v of JS work queued before it", d.Round(time.Millisecond), tasks*each)
	if d > 200*time.Millisecond {
		t.Errorf("the wrapped send went out %v after Enter: its native's JS work waited for the %v queued before it", d.Round(time.Millisecond), tasks*each)
	}
	_ = rt.Do(func(*jsrt.Ctx) error { return nil })
}

// sendCheckTaut is a plugin system over app with one plugin installed and
// running whose send check lets every message through, made the
// composer's (withTaut).
func sendCheckTaut(t *testing.T, app *core.App) *taut.Taut {
	t.Helper()
	tt := pluginTaut(t, app, `start() { this.off = this.api.composer.addSendCheck(() => true) }
  stop() { this.off?.() }`)
	waitFor(t, 10*time.Second, "the plugin's send check", func() bool { return tt.HasSendChecks() })
	return tt
}

// pluginTaut is a plugin system over app, made the composer's (withTaut),
// with one synthetic plugin installed and running: body is its class
// body's methods (start, stop).
func pluginTaut(t *testing.T, app *core.App, body string) *taut.Taut {
	t.Helper()
	dir := t.TempDir()
	tt, err := taut.New(taut.Options{App: app, Dir: dir, CredsPath: dir + "/creds.json", CacheDir: t.TempDir(), NoAutoStart: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tt.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	id, err := tt.Import(ctx, []byte(`(() => {
const TautPlugin = globalThis.TautPlugin
class LatencySendCheck extends TautPlugin {
  static id = 'LatencySendCheck'
  static pluginName = 'Latency send check'
  static description = 'A send check that lets every message through'
  static category = 'messageBox'
  static authors = ['test']
  static defaultConfig = { enabled: false }
  `+body+`
}
return LatencySendCheck
})()`), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.SetEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	withTaut(t, tt)
	t.Cleanup(func() {
		SetTaut(nil)
		syncHooks()
	})
	return tt
}

// wrapPaneSend wraps the channel composer's prepareAndSendMessage
// (MessagePaneInput), as SlimMessageBox and bChannel do; __wrapMode
// decides what the wrapper does with a send: "pass" calls the composer
// back with the opts it got, "hold" throws (the message stays), and
// "sendThenThrow" calls back, then throws.
const wrapPaneSend = `(() => {
const TautPlugin = globalThis.TautPlugin
class WrapPaneSend extends TautPlugin {
  static id = 'WrapPaneSend'
  static pluginName = 'Wrap pane send (test)'
  static description = 'test: a send wrapper around the channel composer'
  static authors = ['test']
  static defaultConfig = { enabled: true }
  start() {
    const R = globalThis.React
    globalThis.__wrapMode = 'pass'
    globalThis.__setWrapMode = (m) => { globalThis.__wrapMode = m }
    this.api.patchComponent('MessagePaneInput', (Original) => (props) =>
      R.createElement(Original, { ...props, prepareAndSendMessage: (o) => {
        const m = globalThis.__wrapMode
        if (m === 'hold') throw new Error('held back')
        props.prepareAndSendMessage(o)
        if (m === 'sendThenThrow') throw new Error('after sending')
      } }))
  }
  stop() {}
}
return WrapPaneSend
})()`

// paneSend is the channel composer with wrapPaneSend's wrapper, drawn by
// frame, and the plugins' runtime.
type paneSend struct {
	e     *slickEnv
	c     *Composer
	frame func()
	rt    *jsrt.Runtime
}

func newPaneSend(t *testing.T) *paneSend {
	t.Helper()
	e := startTautCode(t, []byte(wrapPaneSend), nil, nil)
	e.patched("MessagePaneInput")
	clearDraft(tChGen, "")
	c := New(e.h, tChGen, "")
	t.Cleanup(func() { c.Close(); clearDraft(tChGen, "") })
	ops, r := new(op.Ops), new(input.Router)
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Min: image.Pt(600, 0), Max: image.Pt(600, 400)}, Now: time.Now(), Source: r.Source()}
		slackc.Frame(gtx)
		c.LayoutIn(gtx, tChGen)
		r.Frame(ops)
	}
	e.until(10*time.Second, "the plugin's prepareAndSendMessage", frame, func() bool { return c.sendJS.ID != 0 })
	rt, err := e.tt.JS()
	if err != nil || rt == nil {
		t.Fatalf("no JS runtime: %v", err)
	}
	t.Cleanup(func() { _ = rt.Do(func(*jsrt.Ctx) error { return nil }) })
	return &paneSend{e: e, c: c, frame: frame, rt: rt}
}

func (p *paneSend) mode(t *testing.T, m string) {
	t.Helper()
	if _, err := p.rt.Call(context.Background(), "__setWrapMode", m); err != nil {
		t.Fatal(err)
	}
}

// submit puts text in the composer and presses Enter.
func (p *paneSend) submit(text string) {
	d := NewDoc()
	d.Insert(0, text, Attr{})
	p.c.ed.SetDoc(d)
	p.c.submit()
}

func (p *paneSend) posted(text string) bool {
	for _, f := range p.e.slack.called("chat.postMessage") {
		if strings.Contains(f.Get("text"), text) || strings.Contains(f.Get("blocks"), text) {
			return true
		}
	}
	return false
}

func (p *paneSend) posts(text string) int {
	n := 0
	for _, f := range p.e.slack.called("chat.postMessage") {
		if strings.Contains(f.Get("text"), text) {
			n++
		}
	}
	return n
}

// Each message a wrapped send decides on waits in a slot of its own until
// the plugin's call comes back with it: two sends behind a JS backlog both
// go out, each with its own text. One slot for all gave the second send's
// call the first message and lost the first (SlimMessageBox's thread
// replies).
func TestSendViaJSKeepsEachMessage(t *testing.T) {
	p := newPaneSend(t)
	p.submit("warm")
	p.e.until(10*time.Second, "the warm send", p.frame, func() bool { return p.posted("warm") })
	jsBacklog(p.rt, 400*time.Millisecond)
	p.submit("the first of two")
	p.submit("the second of two")
	p.e.until(15*time.Second, "both messages posted", p.frame, func() bool {
		return p.posted("the first of two") && p.posted("the second of two")
	})
	if n := p.posts("the first of two"); n != 1 {
		t.Errorf("the first message went out %d times", n)
	}
}

// The wrapped send's JS call is the user's (taut's Bridge.Call): it runs
// ahead of the JS work queued before it, as a send's checks do.
func TestSendViaJSOnTheUserLane(t *testing.T) {
	p := newPaneSend(t)
	p.submit("warm")
	p.e.until(10*time.Second, "the warm send", p.frame, func() bool { return p.posted("warm") })
	const backlog = time.Second
	jsBacklog(p.rt, backlog)
	t0 := time.Now()
	p.submit("ahead of the backlog")
	p.e.until(15*time.Second, "the wrapped send", p.frame, func() bool { return p.posted("ahead of the backlog") })
	d := time.Since(t0)
	t.Logf("the wrapped send went out %v after Enter, %v of JS work queued before it", d.Round(time.Millisecond), backlog)
	if d > backlog/2 {
		t.Errorf("the wrapped send went out %v after Enter: it waited for the %v of JS work queued before it", d.Round(time.Millisecond), backlog)
	}
}

// A send the wrapper holds back puts the message back with its GIFs; when
// the user typed a new message meanwhile, neither goes back, so the GIFs
// don't go out with the new message.
func TestSendViaJSHeldBackPutsTheMessageBack(t *testing.T) {
	p := newPaneSend(t)
	p.mode(t, "hold")
	p.c.att.addGif(testGif("a").Selected(true))
	p.submit("held back")
	if n := p.c.att.gifCount(); n != 0 {
		t.Fatalf("%d GIFs in the composer after Enter, want 0", n)
	}
	p.e.until(10*time.Second, "the held-back message back in the composer", p.frame, func() bool {
		return strings.Contains(p.c.ed.Doc().Text(), "held back") && p.c.att.gifCount() == 1
	})

	// the user types a new message before the wrapper's answer comes
	p.c.ed.SetDoc(NewDoc())
	p.c.att.addGif(testGif("b").Selected(true))
	jsBacklog(p.rt, 400*time.Millisecond)
	p.submit("held back again")
	p.c.ed.InsertText("a new message")
	for dl := time.Now().Add(3 * time.Second); time.Now().Before(dl); time.Sleep(20 * time.Millisecond) {
		p.frame()
	}
	if text := p.c.ed.Doc().Text(); !strings.Contains(text, "a new message") || strings.Contains(text, "held back again") {
		t.Errorf("the composer reads %q, want the new message alone", text)
	}
	if n := p.c.att.gifCount(); n != 0 {
		t.Errorf("%d GIFs went back into the new message, want 0", n)
	}
}

// An error the wrapper throws after it passed the message on leaves the
// message sent: nothing goes back into the composer.
func TestSendViaJSErrorAfterSendKeepsItSent(t *testing.T) {
	p := newPaneSend(t)
	p.mode(t, "sendThenThrow")
	p.submit("sent, then the plugin threw")
	p.e.until(10*time.Second, "the message posted", p.frame, func() bool { return p.posted("sent, then the plugin threw") })
	for i := 0; i < 20; i++ {
		p.frame()
		time.Sleep(10 * time.Millisecond)
	}
	if text := strings.TrimSpace(p.c.ed.Doc().Text()); text != "" {
		t.Errorf("the composer reads %q after the message went out", text)
	}
	if n := p.posts("sent, then the plugin threw"); n != 1 {
		t.Errorf("the message went out %d times", n)
	}
}

// An edit's send transforms are the user's, as a send's are
// (taut.UserAction): they run ahead of the JS work queued before them,
// and the edit is saved without waiting for it.
func TestEditOnTheUserLane(t *testing.T) {
	app, fs := syntheticApp(t)
	stubTyping(t)
	tt := pluginTaut(t, app, `start() { this.off = this.api.onMessageSendBlocks((b) => b) }
  stop() { this.off?.() }`)
	waitFor(t, 10*time.Second, "the plugin's send transform", func() bool { return tt.HasSendTransforms() })
	rt, err := tt.JS()
	if err != nil || rt == nil {
		t.Fatalf("no JS runtime: %v", err)
	}
	t.Cleanup(func() { _ = rt.Do(func(*jsrt.Ctx) error { return nil }) })
	h := &slickHost{app: app, th: theme.New(false)}
	edit := func(ts, text string) time.Duration {
		c := NewEdit(h, core.Message{Channel: tChGen, TS: ts, Text: "before"}, nil)
		defer c.Close()
		d := NewDoc()
		d.Insert(0, text, Attr{})
		c.ed.SetDoc(d)
		n := len(fs.called("chat.update"))
		t0 := time.Now()
		c.submit()
		for dl := time.Now().Add(10 * time.Second); len(fs.called("chat.update")) == n; time.Sleep(2 * time.Millisecond) {
			if time.Now().After(dl) {
				t.Fatalf("the edit %q was never saved", text)
			}
		}
		return time.Since(t0)
	}
	edit("1700000000.000100", "warm")
	const backlog = time.Second
	jsBacklog(rt, backlog)
	d := edit("1700000000.000200", "saved ahead of the backlog")
	t.Logf("the edit was saved %v after Enter, %v of JS work queued before it", d.Round(time.Millisecond), backlog)
	if d > backlog/2 {
		t.Errorf("the edit was saved %v after Enter: its transforms waited for the %v of JS work queued before it", d.Round(time.Millisecond), backlog)
	}
}

// What the plugin runtime was handed before a send (a socket event for
// rtm.on, a store update) reaches the plugins before the send's checks
// run, however much rendering is queued: the send's call runs ahead of the
// renders, never ahead of the runtime's earlier events (runtime.post's
// in-order posts). A send check reading a message the socket just brought
// saw the store as it was before it.
func TestRuntimePostsStayAheadOfASend(t *testing.T) {
	c, fs, _ := composerEnv(t, nil)
	tt, _ := laneTaut(t, c.api.a, `start() {
    this.last = 'nothing'
    globalThis.__laneSeen = []
    globalThis.__laneSeenNow = () => globalThis.__laneSeen
    globalThis.__laneLastNow = () => this.last
    this.offs = [
      this.api.rtm.on('message', (ev) => { this.last = ev.text }),
      this.api.composer.addSendCheck(() => { globalThis.__laneSeen.push('check saw ' + this.last); return true }),
    ]
  }
  stop() { for (const off of this.offs ?? []) off() }`)
	waitFor(t, 10*time.Second, "the plugin's send check", func() bool { return tt.HasSendChecks() })
	syncHooks()
	rt, err := tt.JS()
	if err != nil || rt == nil {
		t.Fatalf("no JS runtime: %v", err)
	}
	seen := func() []string {
		t.Helper()
		raw, err := rt.Call(context.Background(), "__laneSeenNow")
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		_ = json.Unmarshal(raw, &out)
		return out
	}
	send := func(text string) {
		t.Helper()
		n := len(fs.called("chat.postMessage"))
		d := NewDoc()
		d.Insert(0, text, Attr{})
		c.ed.SetDoc(d)
		c.submit()
		waitFor(t, 15*time.Second, text+" posted", func() bool { return len(fs.called("chat.postMessage")) > n })
	}
	n := 0
	socket := func(text string) {
		n++
		raw, _ := json.Marshal(map[string]any{"type": "message", "channel": tChGen, "user": "U0FAKEOTHER", "text": text, "ts": fmt.Sprintf("1800000000.%06d", n)})
		chRaw, _ := json.Marshal(tChGen)
		c.api.a.Inject(slack.Event{Type: "message", Channel: chRaw, Raw: raw})
	}
	// the plugin hears the socket (its rtm.on reached Go)
	waitFor(t, 10*time.Second, "the plugin's rtm.on hearing a message", func() bool {
		ping := fmt.Sprintf("ping %d", n+1)
		socket(ping)
		raw, err := rt.Call(context.Background(), "__laneLastNow")
		var last string
		_ = json.Unmarshal(raw, &last)
		return err == nil && last == ping
	})
	send("warm")
	before := len(seen())
	// the JS thread busy (a render): the event is handed to the plugin
	// runtime, through Taut's raw reader, and waits behind it, then Enter
	release := make(chan struct{})
	rt.Post(func(*jsrt.Ctx) { <-release })
	jsBacklog(rt, 200*time.Millisecond)
	// core's raw tap reaches the runtime through the mirror's goroutine:
	// Enter comes once the event is queued
	queued := make(chan struct{}, 64)
	jsrt.SetQueueHook(func(q jsrt.QueuedTask) {
		if strings.HasPrefix(q.Name, "Post rtmEvent ") {
			queued <- struct{}{}
		}
	})
	t.Cleanup(func() { jsrt.SetQueueHook(nil) })
	socket("the message right before Enter")
	select {
	case <-queued:
	case <-time.After(10 * time.Second):
		t.Fatal("the socket's message never reached the runtime")
	}
	jsrt.SetQueueHook(nil)
	n0 := len(fs.called("chat.postMessage"))
	d := NewDoc()
	d.Insert(0, "ok", Attr{})
	c.ed.SetDoc(d)
	c.submit() // its checks' call is queued before submit returns
	close(release)
	waitFor(t, 15*time.Second, "ok posted", func() bool { return len(fs.called("chat.postMessage")) > n0 })
	got := strings.Join(seen()[before:], ", ")
	if want := "check saw the message right before Enter"; got != want {
		t.Errorf("the send check saw %q, want %q: the send went ahead of the event the runtime had before it", got, want)
	}
}

// The user's input reaches the plugins' JS in the order the user made it,
// a send included, however much rendering the runtime has queued: a
// browser handles input in order, and its user-blocking priority puts
// input ahead of rendering, never ahead of earlier input. A send
// overtook the click before it (OwlMode's "Reply anonymously" toggle: its
// send check and its prepareAndSendMessage patch read the mode the click
// sets, and a confession reply went out under the user's own name), and
// the typing report the keystrokes before it queued ("is typing…" under
// the sent message for 6 s). Synthetic plugins only.

// laneTaut is pluginTaut with the trees the plugins render kept.
func laneTaut(t *testing.T, app *core.App, body string) (*taut.Taut, func(root uint64) []byte) {
	t.Helper()
	var mu sync.Mutex
	trees := map[uint64][]byte{}
	dir := t.TempDir()
	tt, err := taut.New(taut.Options{App: app, Dir: dir, CredsPath: dir + "/creds.json", CacheDir: t.TempDir(), NoAutoStart: true,
		UI: taut.UIHooks{Deliver: func(root uint64, tree []byte) {
			mu.Lock()
			trees[root] = append([]byte(nil), tree...)
			mu.Unlock()
		}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tt.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	id, err := tt.Import(ctx, []byte(`(() => {
const TautPlugin = globalThis.TautPlugin
class LaneOrder extends TautPlugin {
  static id = 'LaneOrder'
  static pluginName = 'Lane order'
  static description = 'Records what its send check and send patch saw'
  static category = 'messageBox'
  static authors = ['test']
  static defaultConfig = { enabled: false }
  `+body+`
}
return LaneOrder
})()`), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.SetEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	withTaut(t, tt)
	t.Cleanup(func() {
		SetTaut(nil)
		syncHooks()
	})
	return tt, func(root uint64) []byte {
		mu.Lock()
		defer mu.Unlock()
		return trees[root]
	}
}

// jsBacklog queues d of JS work in 10 ms tasks: what a channel's patched
// rows leave the runtime when messages and profile changes arrive.
func jsBacklog(rt *jsrt.Runtime, d time.Duration) {
	for i := time.Duration(0); i < d; i += 10 * time.Millisecond {
		rt.Post(func(*jsrt.Ctx) { time.Sleep(10 * time.Millisecond) })
	}
}

func TestSendSeesTheClickBeforeIt(t *testing.T) {
	c, fs, _ := composerEnv(t, nil)
	tt, tree := laneTaut(t, c.api.a, `start() {
    this.mode = 'as yourself'
    globalThis.__laneSeen = []
    globalThis.__laneSeenNow = () => globalThis.__laneSeen
    this.offs = [
      this.api.composer.addButton({ id: 'lane-toggle', placement: 'end', render: () => ({ icon: 'eye', label: 'Reply anonymously', pressed: this.mode === 'anonymously', onClick: () => { this.mode = 'anonymously' } }) }),
      this.api.composer.addSendCheck(() => { globalThis.__laneSeen.push('check ' + this.mode); return true }),
      this.api.redux.patchThunk('prepareAndSendMessage', (orig) => (...a) => { globalThis.__laneSeen.push('send ' + this.mode); return orig(...a) }),
    ]
  }
  stop() { for (const off of this.offs ?? []) off() }`)
	waitFor(t, 10*time.Second, "the plugin's send check and send patch", func() bool {
		return tt.HasSendChecks() && tt.ThunkPatched("prepareAndSendMessage")
	})
	syncHooks()
	rt, err := tt.JS()
	if err != nil || rt == nil {
		t.Fatalf("no JS runtime: %v", err)
	}
	// the composer's toolbar, as the composer renders it, and its button's onClick
	props, _ := json.Marshal(map[string]any{"placement": "end", "context": map[string]any{"kind": "channel", "channelId": tChGen}})
	tt.Bridge().Render(9, "TautComposerButtons", props)
	var fn float64
	waitFor(t, 5*time.Second, "the plugin's composer button", func() bool {
		var nodes []any
		if json.Unmarshal(tree(9), &nodes) != nil {
			return false
		}
		btn := findNode(nodes, "ComposerButton")
		if btn == nil {
			return false
		}
		p, _ := btn["p"].(map[string]any)
		click, _ := p["onClick"].(map[string]any)
		fn, _ = click["$fn"].(float64)
		return fn != 0
	})
	send := func(text string) {
		t.Helper()
		n := len(fs.called("chat.postMessage"))
		d := NewDoc()
		d.Insert(0, text, Attr{})
		c.ed.SetDoc(d)
		c.submit()
		waitFor(t, 15*time.Second, text+" posted", func() bool { return len(fs.called("chat.postMessage")) > n })
	}
	seen := func() []string {
		t.Helper()
		raw, err := rt.Call(context.Background(), "__laneSeenNow")
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		_ = json.Unmarshal(raw, &out)
		return out
	}
	send("warm")
	before := len(seen())
	jsBacklog(rt, 400*time.Millisecond)
	tt.Bridge().Call(int64(fn), []byte("[]"), nil) // the click, queued behind the renders
	send("thanks all")                             // then Enter
	got := strings.Join(seen()[before:], ", ")
	if want := "check anonymously, send anonymously"; got != want {
		t.Errorf("the send's check and patch saw %q, want %q: the send overtook the click before it", got, want)
	}
	_ = rt.Do(func(*jsrt.Ctx) error { return nil })
}

func TestTypingGoesOutBeforeTheMessage(t *testing.T) {
	c, fs, _ := composerEnv(t, nil)
	tt := pluginTaut(t, c.api.a, `start() {
    this.offs = [
      this.api.composer.addSendCheck(() => true),
      this.api.redux.patchThunk('currentUserStartedTyping', (orig) => (...a) => orig(...a)),
    ]
  }
  stop() { for (const off of this.offs ?? []) off() }`)
	waitFor(t, 10*time.Second, "the plugin's typing patch", func() bool {
		return tt.HasSendChecks() && tt.ThunkPatched(thTyping)
	})
	syncHooks()
	rt, err := tt.JS()
	if err != nil || rt == nil {
		t.Fatalf("no JS runtime: %v", err)
	}
	var mu sync.Mutex
	var typed []string
	old := typingNative
	typingNative = func(coreAPI, string, string) error {
		mu.Lock()
		typed = append(typed, fmt.Sprint(len(fs.called("chat.postMessage"))))
		mu.Unlock()
		return nil
	}
	t.Cleanup(func() { typingNative = old })
	api := coreAPI{c.api.a}
	sendTyping(api, tChGen, "") // warm
	waitFor(t, 10*time.Second, "the warm typing report", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(typed) > 0
	})
	mu.Lock()
	typed = nil
	mu.Unlock()
	posts := len(fs.called("chat.postMessage"))
	jsBacklog(rt, 400*time.Millisecond)
	startTyping(api, tChGen, "") // the first keystroke, as composer.go starts it on the UI goroutine, then Enter at once
	d := NewDoc()
	d.Insert(0, "ok", Attr{})
	c.ed.SetDoc(d)
	c.submit() // Enter
	waitFor(t, 15*time.Second, "the message and its typing", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(typed) > 0 && len(fs.called("chat.postMessage")) > posts
	})
	mu.Lock()
	got := typed[0]
	mu.Unlock()
	if want := fmt.Sprint(posts); got != want {
		t.Errorf("the typing report went out after %s posts, want %s: after the message typed with it", got, want)
	}
	_ = rt.Do(func(*jsrt.Ctx) error { return nil })
}

// A dispatch the native UI makes (the emoji picker's pick, a reaction
// pill, a draft sync) stays ahead of the user's later input, as every
// action of the user's does in a browser: a plugin click after it can't
// overtake it. OwlMode decides a reaction's identity from its mode when
// the reaction's patch runs, and a pick queued from run's goroutine ran
// after a later toggle click: one meant for Owl went out under the user's
// own name. Driven through popups.React, the picker's own call, which
// queues its JS before it returns.
func TestNativeDispatchBeforeLaterClick(t *testing.T) {
	c, _, _ := composerEnv(t, nil)
	tt, tree := laneTaut(t, c.api.a, `start() {
    this.mode = 'as Owl'
    globalThis.__laneSeen = []
    globalThis.__laneSeenNow = () => globalThis.__laneSeen
    this.offs = [
      this.api.composer.addButton({ id: 'lane-toggle', placement: 'end', render: () => ({ icon: 'eye', label: 'Reply as yourself', pressed: this.mode === 'as yourself', onClick: () => { this.mode = 'as yourself' } }) }),
      this.api.redux.patchThunk('submitAddOrRemoveReaction', (orig) => (...a) => { globalThis.__laneSeen.push('reaction ' + this.mode); return orig(...a) }),
    ]
  }
  stop() { for (const off of this.offs ?? []) off() }`)
	waitFor(t, 10*time.Second, "the plugin's reaction patch", func() bool { return tt.ThunkPatched("submitAddOrRemoveReaction") })
	popups.SetTaut(tt)
	t.Cleanup(func() { popups.SetTaut(nil) })
	rt, err := tt.JS()
	if err != nil || rt == nil {
		t.Fatalf("no JS runtime: %v", err)
	}
	props, _ := json.Marshal(map[string]any{"placement": "end", "context": map[string]any{"kind": "channel", "channelId": tChGen}})
	tt.Bridge().Render(9, "TautComposerButtons", props)
	var fn float64
	waitFor(t, 5*time.Second, "the plugin's composer button", func() bool {
		var nodes []any
		if json.Unmarshal(tree(9), &nodes) != nil {
			return false
		}
		btn := findNode(nodes, "ComposerButton")
		if btn == nil {
			return false
		}
		p, _ := btn["p"].(map[string]any)
		click, _ := p["onClick"].(map[string]any)
		fn, _ = click["$fn"].(float64)
		return fn != 0
	})
	seen := func() []string {
		t.Helper()
		raw, err := rt.Call(context.Background(), "__laneSeenNow")
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		_ = json.Unmarshal(raw, &out)
		return out
	}
	h := &slickHost{app: c.api.a, th: theme.New(false)}
	// the picker's onPick, on the UI goroutine
	pick := func() { popups.React(h, tChGen, "1700000000.000100", "eyes", true) }
	pick() // warm
	waitFor(t, 10*time.Second, "the warm-up reaction's patch", func() bool { return len(seen()) > 0 })
	before := len(seen())
	jsBacklog(rt, 400*time.Millisecond)
	pick()                                         // the pick, behind the renders
	tt.Bridge().Call(int64(fn), []byte("[]"), nil) // then the toggle
	waitFor(t, 10*time.Second, "the reaction's patch", func() bool { return len(seen()) > before })
	got := strings.Join(seen()[before:], ", ")
	if want := "reaction as Owl"; got != want {
		t.Errorf("the reaction's patch saw %q, want %q: the click after it overtook it", got, want)
	}
	_ = rt.Do(func(*jsrt.Ctx) error { return nil })
}

// queuedFor counts restoreQ's entries for session a.
func queuedFor(a *core.App) (n int) {
	restoreQ.Lock()
	defer restoreQ.Unlock()
	for _, l := range restoreQ.fns {
		if l.a == a {
			n++
		}
	}
	return n
}

// TestFinishedSessionLeavesNothingQueued (internal/ui's
// TestFinishedSessionIsCollected, red on karim-1118's train): a heap dump
// found a finished session held by restoreQ, through a draft sync its
// composer queued for the UI after the process's last composer Layout.
// Once a session's core is released its composers queue nothing more,
// what they queued before neither stays (ForgetCore) nor runs, and
// another session's queued work still runs.
func TestFinishedSessionLeavesNothingQueued(t *testing.T) {
	open := func(ch string) (*core.App, *Composer) {
		app, _ := fakeslackApp(t)
		c := New(&slickHost{app: app, th: theme.New(false)}, ch, "")
		t.Cleanup(c.Close)
		return app, c
	}
	ended, ce := open("C0ENDEDSESS")   // ends: Release, then ForgetCore
	drained, cd := open("C0DRAINSESS") // ends: drained before its ForgetCore
	_, cg := open("C0GOINGSESS")       // goes on
	t.Cleanup(func() { ForgetCore(drained) })
	var ranEnded, ranDrained, ranGoing int
	ce.later(func() { ranEnded++ })
	cd.later(func() { ranDrained++ })
	cg.later(func() { ranGoing++ })
	ended.Release()
	drained.Release()
	n := queuedFor(ended) // ours, and whatever its composer's own work queued
	if n == 0 {
		t.Fatal("what the session queued before its Release isn't in restoreQ")
	}
	ce.later(func() { ranEnded++ })
	if m := queuedFor(ended); m != n {
		t.Errorf("after its session's Release a composer queued more: %d entries for it, then %d", n, m)
	}
	ForgetCore(ended)
	if n := queuedFor(ended); n != 0 {
		t.Errorf("ForgetCore left %d of the finished session's entries in restoreQ", n)
	}
	runRestores()
	if ranEnded != 0 || ranDrained != 0 {
		t.Errorf("finished sessions' queued work ran (%d, %d times), want none", ranEnded, ranDrained)
	}
	if ranGoing != 1 {
		t.Errorf("the session that goes on: its queued work ran %d times, want once", ranGoing)
	}
}

func statusEvent(status, statusType string) core.Event {
	raw, _ := json.Marshal(map[string]any{"channel_id": "C1", "thread_ts": "1.0", "bot_user_id": "UBOT", "status": status, "status_type": statusType})
	return core.Event{Type: "assistant_status", Channel: "C1", ThreadTS: "1.0", UserID: "UBOT", Name: "kyto", Raw: raw}
}

// An app's assistant.threads.setStatus is the thread's typing line,
// "<app> <status>" (Slack's AiAppStatusIndicator), until the app posts,
// clears it, or someone else types too.
func TestAssistantStatusLine(t *testing.T) {
	s := &typingState{m: map[string]map[string]typer{}}
	s.apply(statusEvent("is thinking…", "typing"))
	if name, st := s.assistantLine("C1", "1.0", "USELF"); name != "kyto" || st != "is thinking…" {
		t.Fatalf("line %q %q", name, st)
	}
	if _, st := s.assistantLine("C1", "", "USELF"); st != "" {
		t.Error("status leaked into the channel")
	}
	// someone else typing: the normal typing line
	s.apply(core.Event{Type: "typing", Channel: "C1", ThreadTS: "1.0", UserID: "U2", Name: "Ada"})
	if _, st := s.assistantLine("C1", "1.0", "USELF"); st != "" {
		t.Error("status shown with two typers")
	}
	if got := typingLine(s.names("C1", "1.0", "USELF")); got != "Ada and kyto are typing" {
		t.Errorf("two typers: %q", got)
	}
	s.apply(core.Event{Type: "message", Channel: "C1", ThreadTS: "1.0", UserID: "U2"})
	// the app's reply clears its status
	s.apply(core.Event{Type: "message", Channel: "C1", ThreadTS: "1.0", UserID: "UBOT"})
	if _, st := s.assistantLine("C1", "1.0", "USELF"); st != "" {
		t.Error("status kept after the app's message")
	}
	// an empty status clears it; a banner status isn't a typing line
	s.apply(statusEvent("is thinking…", "typing"))
	s.apply(statusEvent("", "typing"))
	if _, st := s.assistantLine("C1", "1.0", "USELF"); st != "" {
		t.Error("empty status didn't clear")
	}
	s.apply(statusEvent("Searching…", "banner"))
	if _, st := s.assistantLine("C1", "1.0", "USELF"); st != "" {
		t.Error("banner status drawn as the typing line")
	}
}

// checkTypingMap: a second's tick expires records 6 s after they
// started, a later typer included, and stops once nobody types.
func TestTypingExpiresOnTick(t *testing.T) {
	s := &typingState{m: map[string]map[string]typer{}}
	s.apply(core.Event{Type: "typing", Channel: "C1", UserID: "U1", Name: "Ada"})
	s.apply(core.Event{Type: "typing", Channel: "C1", UserID: "U2", Name: "Bo"})
	if got := typingLine(s.names("C1", "", "USELF")); got != "Ada and Bo are typing" {
		t.Fatalf("two typers: %q", got)
	}
	s.mu.Lock()
	u := s.m[draftKey("C1", "")]["U1"]
	u.until = time.Now().Add(-time.Millisecond)
	s.m[draftKey("C1", "")]["U1"] = u
	s.mu.Unlock()
	s.tick()
	if got := typingLine(s.names("C1", "", "USELF")); got != "Bo is typing" {
		t.Errorf("after Ada's 6 s: %q", got)
	}
	s.mu.Lock()
	running := s.timer != nil
	u = s.m[draftKey("C1", "")]["U2"]
	u.until = time.Now().Add(-time.Millisecond)
	s.m[draftKey("C1", "")]["U2"] = u
	s.mu.Unlock()
	if !running {
		t.Error("the tick stopped with Bo still typing")
	}
	s.tick()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.m) != 0 || s.timer != nil {
		t.Errorf("nobody typing: %d records, timer %v", len(s.m), s.timer != nil)
	}
}
