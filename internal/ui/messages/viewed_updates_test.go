package messages

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/jsrt"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// A row that draws the plugins' view of its message (a messages-slice
// patch: Message Logger, ShowRealUser) takes every update to it, not only
// the fields a plugin's change shows in. A broadcast's "View newer
// replies" is worked out by core at each conversion, from its thread's
// newest reply, with no change to the plugins' JSON; a row that kept its
// view whenever text, blocks and a few other fields matched never showed
// it, and a row an update had made viewed (its first read adopted JS's copy
// from before the update) kept the revision before. Synthetic data on
// internal/fakeslack.

const viewedChan = "C0VIEWED01"

// viewedPatchJS adds a context line under every message of viewedChan in
// the messages slice, so every row there draws a view.
var viewedPatchJS = pluginJS(`
class LogEvery extends TautPlugin {
  static id = 'LogEvery'
  static pluginName = 'Log every message (test)'
  static description = 'test: a log line under every message of one channel'
  static authors = ['clack']
  static category = 'messages'
  static defaultConfig = { enabled: true }
  start() {
    const log = (ts, m) => (m ? { ...m, blocks: [...(m.blocks || []), { type: 'context', block_id: 'log', elements: [{ type: 'mrkdwn', text: '` + voteLog + `' }] }] } : m)
    const { patchSlice, mapEntries } = this.api.redux
    patchSlice('messages', (ch, bucket) => (ch === '` + viewedChan + `' && bucket && typeof bucket === 'object' ? mapEntries(bucket, log) : bucket))
  }
}
return LogEvery`)

func TestViewedRowTakesUpdates(t *testing.T) {
	app, _, _ := shotsApp(t)
	app.S.PutConv(slack.Conversation{ID: viewedChan, Name: "lunch", IsChannel: true, IsMember: true, NumMembers: 12})
	base := time.Now().Add(-time.Hour).Unix()
	rootTS, r1, bTS := fmt.Sprintf("%d.000100", base), fmt.Sprintf("%d.000200", base+60), fmt.Sprintf("%d.000300", base+120)
	r2 := fmt.Sprintf("%d.000400", base+180)
	root := slack.Message{Type: "message", TS: rootTS, User: "UANA00001", Text: "Lunch at noon?", Blocks: shotRich(shotSection("Lunch at noon?"))}
	root.ThreadTS, root.ReplyCount, root.ReplyUsers, root.LatestReply = rootTS, 2, []string{"UBEN00001"}, bTS
	reply := slack.Message{Type: "message", TS: r1, ThreadTS: rootTS, User: "UBEN00001", Text: "sure", Blocks: shotRich(shotSection("sure"))}
	// a reply also sent to the channel, the thread's newest
	bcast := slack.Message{Type: "message", Subtype: "thread_broadcast", TS: bTS, ThreadTS: rootTS, User: "UBEN00001",
		Text: "booked a table", Blocks: shotRich(shotSection("booked a table"))}
	rootCopy := root
	bcast.Root = &rootCopy
	app.S.SetLatest(viewedChan, []slack.Message{root, bcast}, false)
	app.S.SetThread(viewedChan, rootTS, []slack.Message{root, reply, bcast})

	patchedEnv(t, app, viewedPatchJS)
	until(t, 5*time.Second, "the messages slice patched", func() {}, func() bool { return tautOf().SlicePatched("messages") })
	h := coreHost{app: app, th: theme.New(false)}
	cv := NewChannelView(h, viewedChan)
	cv.Preview = true
	frame := frameFn(cv)
	row := func(ts string) *row { return cv.s.rows[ts] }
	viewed := func(ts string) bool {
		r := row(ts)
		return r != nil && r.viewed && strings.Contains(rowText(r), voteLog)
	}
	until(t, 10*time.Second, "both rows drawing the plugins' view", frame, func() bool { return viewed(rootTS) && viewed(bTS) })
	if r := row(bTS); r.m.NewerReplies {
		t.Fatal("the broadcast is the thread's newest reply and shows View newer replies")
	}
	h0 := itemHeight(cv.s, bTS)
	inject := func(typ, subtype string, body map[string]any) { injectEvent(app, viewedChan, typ, subtype, body) }
	// someone replies in the thread: the root's count and newest reply
	// move, and the broadcast is no longer the newest (View newer replies)
	inject("message", "", map[string]any{"user": "UCAR00001", "text": "count me in", "ts": r2, "thread_ts": rootTS})
	parent := map[string]any{"type": "message", "user": "UANA00001", "text": root.Text, "ts": rootTS, "thread_ts": rootTS,
		"reply_count": 3, "reply_users_count": 2, "latest_reply": r2, "reply_users": []string{"UBEN00001", "UCAR00001"}}
	inject("message", "message_replied", map[string]any{"message": parent, "ts": r2, "hidden": true})
	until(t, 10*time.Second, "the root's new reply count and the broadcast's View newer replies", frame, func() bool {
		rr, rb := row(rootTS), row(bTS)
		return rr != nil && rb != nil && rr.m.ReplyCount == 3 && rr.m.LatestReply == r2 && rb.m.NewerReplies
	})
	frame()
	if !viewed(rootTS) || !viewed(bTS) {
		t.Error("after the reply a row no longer draws the plugins' view")
	}
	if hb := itemHeight(cv.s, bTS); hb <= h0 {
		t.Errorf("the broadcast is %dpx tall with View newer replies, %dpx without", hb, h0)
	}
	// a reaction and a pin
	inject("reaction_added", "", map[string]any{"user": "UCAR00001", "reaction": "eyes", "item": map[string]any{"type": "message", "channel": viewedChan, "ts": bTS}})
	until(t, 10*time.Second, "the broadcast's reaction", frame, func() bool {
		r := row(bTS)
		return r != nil && len(r.m.Reactions) == 1 && r.m.Reactions[0].Name == "eyes"
	})
	inject("pin_added", "", map[string]any{"user": "UCAR00001", "channel_id": viewedChan,
		"item": map[string]any{"type": "message", "channel": viewedChan, "created_by": "UCAR00001", "created": time.Now().Unix(),
			"message": map[string]any{"type": "message", "user": "UANA00001", "text": root.Text, "ts": rootTS}}})
	until(t, 10*time.Second, "the root's pin", frame, func() bool {
		r := row(rootTS)
		return r != nil && r.m.Pinned
	})
	frame()
	if !viewed(rootTS) || !viewed(bTS) {
		t.Error("after the reaction and the pin a row no longer draws the plugins' view")
	}
}

// Under a plugin that patches the messages slice and leaves an ordinary
// message as it is (ShowRealUser, on by default), a row draws its source,
// not a view. When the message changes (a first reaction, a vote's
// chat.update, the viewer's own edit), the row draws the new source; JS's
// copy of the message is the revision before until JS answers for the new
// one. The row took that copy on its second read, so the update showed,
// went back, and came again: a first reaction appeared, vanished (the rows
// below jumping) and came back; a vote's count went N, N-1, N. Every flip
// rebuilt the Block Kit host too, the lost click. Synthetic data on
// internal/fakeslack.

// unchangedPatchJS patches the messages slice and changes nothing in it.
var unchangedPatchJS = pluginJS(`
class LeaveAlone extends TautPlugin {
  static id = 'LeaveAlone'
  static pluginName = 'Leave messages alone (test)'
  static description = 'test: patches the messages slice, changes no message'
  static authors = ['clack']
  static category = 'messages'
  static defaultConfig = { enabled: true }
  start() {
    const { patchSlice } = this.api.redux
    patchSlice('messages', (ch, bucket) => bucket)
  }
}
return LeaveAlone`)

func TestUnviewedRowTakesUpdatesOnce(t *testing.T) {
	// JS busy past the updates (a collection, a backlog): its copy stays
	// the revision before for every frame until it answers
	t.Run("JS held", func(t *testing.T) { checkUnviewedUpdates(t, true) })
	// free-running: the mirror marks the view stale again once it told JS,
	// so the next read comes before JS's answer
	t.Run("free-running", func(t *testing.T) { checkUnviewedUpdates(t, false) })
}

func checkUnviewedUpdates(t *testing.T, held bool) {
	app, _, _ := shotsApp(t)
	const ch = "C0UNVIEW01"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "lunch", IsChannel: true, IsMember: true, NumMembers: 12})
	base := time.Now().Add(-time.Hour).Unix()
	ts, ts2 := fmt.Sprintf("%d.000100", base), fmt.Sprintf("%d.000200", base+60)
	app.S.SetLatest(ch, []slack.Message{
		{Type: "message", TS: ts, User: "UANA00001", Text: "lunch at noon?", Blocks: shotRich(shotSection("lunch at noon?"))},
		{Type: "message", TS: ts2, User: "UBEN00001", Text: "sure", Blocks: shotRich(shotSection("sure"))},
	}, false)
	patchedEnv(t, app, unchangedPatchJS)
	until(t, 5*time.Second, "the messages slice patched", func() {}, func() bool { return tautOf().SlicePatched("messages") })
	v := NewChannelView(coreHost{app: app, th: theme.New(false)}, ch)
	v.Preview = true
	frame := frameFn(v)
	row := func() *row { return v.s.rows[ts] }
	until(t, 10*time.Second, "the row drawn", frame, func() bool { return row() != nil && itemHeight(v.s, ts) > 0 })
	for i := 0; i < 40; i++ { // the views fetched, and settled
		frame()
		time.Sleep(5 * time.Millisecond)
	}
	if r := row(); r.viewed {
		t.Fatal("the patch leaves the message as it is and the row draws a view")
	}
	h0 := itemHeight(v.s, ts)
	var release chan struct{}
	if held {
		rt, err := tautOf().JS()
		if err != nil {
			t.Fatal(err)
		}
		release = make(chan struct{})
		rt.Post(func(*jsrt.Ctx) { <-release })
		defer func() {
			if release != nil {
				close(release)
			}
		}()
	}
	var bad []string
	note := func(s string) {
		if len(bad) < 12 {
			bad = append(bad, s)
		}
	}
	// a first reaction: once its pill is drawn (the row taller by the
	// bar), no frame may draw the row without it
	injectEvent(app, ch, "reaction_added", "", map[string]any{"user": "UBEN00001", "reaction": "eyes",
		"item": map[string]any{"type": "message", "channel": ch, "ts": ts}})
	drawn := false
	for i := 0; i < 80; i++ {
		frame()
		if itemHeight(v.s, ts) > h0 {
			drawn = true
		} else if drawn {
			note(fmt.Sprintf("frame %d after the reaction: drawn without it again (%dpx, %dpx before it)", i, itemHeight(v.s, ts), h0))
		}
		time.Sleep(4 * time.Millisecond)
	}
	if !drawn {
		t.Errorf("the reaction never drawn (%dpx, %dpx before it)", itemHeight(v.s, ts), h0)
	}
	// an edit: once the new text is drawn, never the old one again
	evTS := fmt.Sprintf("%d.%06d", time.Now().Unix(), time.Now().Nanosecond()/1000)
	injectEvent(app, ch, "message", "message_changed", map[string]any{"hidden": true, "ts": evTS, "message": map[string]any{
		"type": "message", "user": "UANA00001", "ts": ts, "text": "lunch at one?", "edited": map[string]any{"user": "UANA00001", "ts": evTS},
		"blocks": []any{map[string]any{"type": "rich_text", "block_id": "e", "elements": []any{map[string]any{"type": "rich_text_section",
			"elements": []any{map[string]any{"type": "text", "text": "lunch at one?"}}}}}},
		"reactions": []any{map[string]any{"name": "eyes", "count": 1, "users": []string{"UBEN00001"}}}}})
	edited := false
	for i := 0; i < 80; i++ {
		frame()
		txt := rowText(row())
		switch {
		case strings.Contains(txt, "lunch at one?"):
			edited = true
		case edited && strings.Contains(txt, "lunch at noon?"):
			note(fmt.Sprintf("frame %d after the edit: drew the text before it again (%q)", i, txt))
		}
		time.Sleep(4 * time.Millisecond)
	}
	if !edited {
		t.Errorf("the edit never drawn: %q", rowText(row()))
	}
	if held {
		close(release)
		release = nil
	}
	until(t, 10*time.Second, "the edit and the reaction drawn once JS answered", frame, func() bool {
		return strings.Contains(rowText(row()), "lunch at one?") && itemHeight(v.s, ts) > h0
	})
	for _, b := range bad {
		t.Error(b)
	}
}

// A row waiting for the plugins' view of its revision (taut's
// MessageViewState not ready: the mirror behind the event or load that
// wrote it, or a mark JS hasn't answered after) is read again only when
// taut's views change (ViewEpoch) or a frame comes 250 ms on. An idle
// window lays itself out only when something asks (Invalidate): no caret
// blinks in an unfocused window, and an animation's frames lay nothing
// out. When readiness turned true with nothing else changing (the mirror
// catching up, or JS's answer bringing back the bytes it had already
// sent), nothing asked, and the row stayed on what it drew: a word
// Censorship masks drawn in clear until a mouse move, a viewed row kept on
// the plugins' view after they stopped changing it, so its next update
// waited for JS too. These tests draw a frame only when the hub or taut
// asks for one. Synthetic data on internal/fakeslack.

// invHost is coreHost whose Invalidate asks inv for a frame.
type invHost struct {
	coreHost
	inv func()
}

func (h invHost) Invalidate() { h.inv() }

// invFrames draws frames only when asked, as an idle window does: the
// hub's Invalidate (through an invHost) and taut's (tautInvalidate).
type invFrames struct{ ch chan struct{} }

func newInvFrames(t *testing.T) *invFrames {
	f := &invFrames{ch: make(chan struct{}, 1)}
	inv := f.invalidate
	tautInvalidate.Store(&inv)
	t.Cleanup(func() { tautInvalidate.Store(nil) })
	return f
}

func (f *invFrames) invalidate() {
	select {
	case f.ch <- struct{}{}:
	default:
	}
}

// run draws one frame, then one each time a frame is asked for, until
// cond holds after one (true) or d passes (false).
func (f *invFrames) run(frame func(), d time.Duration, cond func() bool) bool {
	frame()
	if cond() {
		return true
	}
	return f.wait(frame, d, cond)
}

// wait is run without the first frame: only those asked for.
func (f *invFrames) wait(frame func(), d time.Duration, cond func() bool) bool {
	timeout := time.After(d)
	for {
		select {
		case <-f.ch:
			frame()
			if cond() {
				return true
			}
		case <-timeout:
			return false
		}
	}
}

// The mirror is behind (an event no view reads queued in it) when the
// channel opens: its load reads core's emit order past that event, so its
// rows wait for the mirror. JS answers with its masked copy meanwhile, and
// the row keeps its source. The mirror then catches up and marks nothing
// in this channel: the view is ready, and that alone has to ask for the
// frame that draws it.
func TestReadyViewDrawsWithOnlyInvalidateFrames(t *testing.T) {
	app, _, _ := shotsApp(t)
	const ch, other = "C0QUIETRD1", "C0QUIETOT1"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "fair", IsChannel: true, IsMember: true, NumMembers: 12})
	app.S.PutConv(slack.Conversation{ID: other, Name: "elsewhere", IsChannel: true, IsMember: true, NumMembers: 12})
	a := fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix())
	app.S.SetLatest(ch, []slack.Message{{Type: "message", TS: a, User: "UANA00001", Text: "the job fair is today",
		Blocks: shotRich(shotSection("the job fair is today"))}}, false)
	f := newInvFrames(t)
	patchedEnv(t, app, maskJS(ch, false))
	until(t, 5*time.Second, "the messages slice patched", func() {}, func() bool { return tautOf().SlicePatched("messages") })
	release := tautOf().HoldMirror()
	defer release()
	injectEvent(app, other, "user_typing", "", map[string]any{"user": "UBEN00001"}) // waits in the mirror
	v := NewChannelView(invHost{coreHost{app: app, th: theme.New(false)}, f.invalidate}, ch)
	frame := frameFn(v)
	row := func() *row { return v.s.rows[a] }
	if !f.run(frame, 5*time.Second, func() bool {
		_, ok := tautOf().MessageView(ch, a)
		return ok && row() != nil
	}) {
		t.Fatal("the row and JS's view of its message never came")
	}
	f.run(frame, 300*time.Millisecond, func() bool { return false }) // what the views' landing asks for
	if strings.Contains(rowText(row()), "***") {
		t.Fatalf("the row drew the plugins' view before the mirror handled what its load read: %q", rowText(row()))
	}
	release()
	if !f.run(frame, 2*time.Second, func() bool { return strings.Contains(rowText(row()), "the *** fair is today") }) {
		t.Errorf("the mirror caught up and the row's view is ready, but no frame came to draw it: %q", rowText(row()))
	}
}

// A viewed row (its word masked) whose edit takes the word out goes back
// to its source, and one whose edit brings it in takes the masked view,
// with no frame but those the hub and taut ask for. JS is busy as each
// edit comes, and an invalidate task of an earlier change waits in its
// queue: the edit's own invalidate joins it, so the view fetched just
// after the edit runs after the change and brings back JS's new copy
// before the edit's last mark. Not ready then, it's asked again, and the
// answer brings back the same bytes: only the readiness changed.
func TestViewedRowGoesBackWithOnlyInvalidateFrames(t *testing.T) {
	app, _, _ := shotsApp(t)
	const ch, other = "C0QUIETBK1", "C0QUIETOT2"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "fair", IsChannel: true, IsMember: true, NumMembers: 12})
	app.S.PutConv(slack.Conversation{ID: other, Name: "elsewhere", IsChannel: true, IsMember: true, NumMembers: 12})
	a := fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix())
	app.S.SetLatest(ch, []slack.Message{{Type: "message", TS: a, User: "UANA00001", Text: "the job fair is today",
		Blocks: shotRich(shotSection("the job fair is today"))}}, false)
	f := newInvFrames(t)
	patchedEnv(t, app, maskJS(ch, false))
	until(t, 5*time.Second, "the messages slice patched", func() {}, func() bool { return tautOf().SlicePatched("messages") })
	v := NewChannelView(invHost{coreHost{app: app, th: theme.New(false)}, f.invalidate}, ch)
	frame := frameFn(v)
	row := func() *row { return v.s.rows[a] }
	draws := func(text string, viewed bool) func() bool {
		return func() bool {
			r := row()
			return r != nil && r.viewed == viewed && strings.Contains(rowText(r), text)
		}
	}
	if !f.run(frame, 10*time.Second, draws("the *** fair is today", true)) {
		t.Fatalf("the masked view never drew: %q", rowText(row()))
	}
	rt, err := tautOf().JS()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		masked := i%2 == 1
		text, want := fmt.Sprintf("the fair %d is today", i), fmt.Sprintf("the fair %d is today", i)
		if masked {
			text, want = fmt.Sprintf("the job fair %d is today", i), fmt.Sprintf("the *** fair %d is today", i)
		}
		hold := make(chan struct{})
		rt.Post(func(*jsrt.Ctx) { <-hold })
		// an earlier change's invalidate task, queued behind the busy JS
		injectEvent(app, other, "user_typing", "", map[string]any{"user": "UBEN00001"})
		time.Sleep(25 * time.Millisecond)
		ep := tautOf().ViewEpoch()
		editMsg(app, ch, a, "UANA00001", text)
		// the frame that reads the row as the mirror marks the edit: its
		// fetch goes in behind that task, which the edit's invalidate joins
		for dl := time.Now().Add(time.Second); time.Now().Before(dl) && tautOf().ViewEpoch() == ep; {
			runtime.Gosched()
		}
		frame()
		time.Sleep(15 * time.Millisecond)
		close(hold)
		if !f.run(frame, 3*time.Second, draws(want, masked)) {
			r := row()
			t.Errorf("edit %d (%q): the row draws %q (viewed %v) 3 s on, with only the frames asked for; want %q (viewed %v)",
				i, text, rowText(r), r != nil && r.viewed, want, masked)
			return
		}
	}
}

// A row's view of its message is ready (taut's MessageViewState) once JS
// answered after the change to that message. Round 5 judged it by the
// channel: any change in the channel within a JS round trip made every
// message's view not ready. In a busy channel (a bot posting, reactions
// coming in) an edit that brings in a word Censorship masks drew it
// unmasked until the channel had a quiet round trip, and a viewed row
// whose plugin stopped changing it never went back to its source, so its
// next update waited for JS too. Synthetic data on internal/fakeslack.

// maskJS masks "job" in the text and rich text of every message of ch
// (the messages slice, as Censorship does). slow: each answer takes JS
// 15 ms (a busy runtime under Karim's plugins), so in a busy channel
// every answer lands after another change to the channel.
func maskJS(ch string, slow bool) []byte {
	wait := ""
	if slow {
		wait = "const t0 = Date.now(); while (Date.now() - t0 < 15) {}"
	}
	return pluginJS(`
class MaskJob extends TautPlugin {
  static id = 'MaskJob'
  static pluginName = 'Mask a word (test)'
  static description = 'test: masks a word in the messages slice'
  static authors = ['clack']
  static category = 'messages'
  static defaultConfig = { enabled: true }
  start() {
    const fix = (t) => (typeof t === 'string' ? t.replace(/job/g, '***') : t)
    const els = (list) => (Array.isArray(list) ? list.map((e) => (e && e.type === 'text' ? { ...e, text: fix(e.text) } : e && e.elements ? { ...e, elements: els(e.elements) } : e)) : list)
    const mask = (ts, m) => (m && typeof m.text === 'string' && m.text.includes('job') ? { ...m, text: fix(m.text), blocks: els(m.blocks) } : m)
    const { patchSlice, mapEntries } = this.api.redux
    patchSlice('messages', (ch, bucket) => {
      if (ch !== '` + ch + `' || !bucket || typeof bucket !== 'object') return bucket
      ` + wait + `
      return mapEntries(bucket, mask)
    })
  }
}
return MaskJob`)
}

// busy keeps ch busy until stop is called: a reaction on message ts
// added and taken away every few ms, as a busy channel's events come.
// do runs f between them, on the same goroutine (core takes its events
// from one, the socket's).
func busy(app *core.App, ch, ts string) (stop func(), do func(f func())) {
	quit := make(chan struct{})
	fns := make(chan func())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-quit:
				return
			case f := <-fns:
				f()
				continue
			case <-time.After(4 * time.Millisecond):
			}
			typ := "reaction_added"
			if i%2 == 1 {
				typ = "reaction_removed"
			}
			injectEvent(app, ch, typ, "", map[string]any{"user": "UBEN00001", "reaction": "eyes",
				"item": map[string]any{"type": "message", "channel": ch, "ts": ts}})
		}
	}()
	return func() {
			close(quit)
			wg.Wait()
		}, func(f func()) {
			done := make(chan struct{})
			fns <- func() { f(); close(done) }
			<-done
		}
}

// editMsg is message ts's edit to text, as the socket brings it.
func editMsg(app *core.App, ch, ts, user, text string) {
	evTS := fmt.Sprintf("%d.%06d", time.Now().Unix(), time.Now().Nanosecond()/1000)
	injectEvent(app, ch, "message", "message_changed", map[string]any{"hidden": true, "ts": evTS, "message": map[string]any{
		"type": "message", "user": user, "ts": ts, "text": text, "edited": map[string]any{"user": user, "ts": evTS},
		"blocks": []any{map[string]any{"type": "rich_text", "block_id": "e", "elements": []any{map[string]any{"type": "rich_text_section",
			"elements": []any{map[string]any{"type": "text", "text": text}}}}}}}})
}

func TestEditMaskedWhileTheChannelIsBusy(t *testing.T) {
	app, _, _ := shotsApp(t)
	const ch = "C0BUSYMSK1"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "lunch", IsChannel: true, IsMember: true, NumMembers: 12})
	base := time.Now().Add(-time.Hour).Unix()
	a, b := fmt.Sprintf("%d.000100", base), fmt.Sprintf("%d.000200", base+60)
	app.S.SetLatest(ch, []slack.Message{
		{Type: "message", TS: a, User: "UANA00001", Text: "lunch at noon?", Blocks: shotRich(shotSection("lunch at noon?"))},
		{Type: "message", TS: b, User: "UBEN00001", Text: "ok", Blocks: shotRich(shotSection("ok"))},
	}, false)
	patchedEnv(t, app, maskJS(ch, true))
	until(t, 5*time.Second, "the messages slice patched", func() {}, func() bool { return tautOf().SlicePatched("messages") })
	v := NewChannelView(coreHost{app: app, th: theme.New(false)}, ch)
	v.Preview = true
	frame := frameFn(v)
	row := func() *row { return v.s.rows[a] }
	until(t, 10*time.Second, "the rows drawn", frame, func() bool { return row() != nil && itemHeight(v.s, b) > 0 })
	until(t, 10*time.Second, "the message's view read", frame, func() bool {
		_, ok := tautOf().MessageView(ch, a)
		return ok
	})
	for i := 0; i < 20; i++ {
		frame()
		time.Sleep(5 * time.Millisecond)
	}
	stop, do := busy(app, ch, b)
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	time.Sleep(50 * time.Millisecond)
	do(func() { editMsg(app, ch, a, "UANA00001", "job fair at noon?") })
	// the edit's word is masked within a JS round trip or a few, however
	// busy the rest of the channel, and once masked stays masked
	masked, back := false, ""
	for dl := time.Now().Add(3 * time.Second); time.Now().Before(dl); {
		frame()
		txt := rowText(row())
		switch {
		case strings.Contains(txt, "*** fair at noon?"):
			masked = true
		case masked && strings.Contains(txt, "job") && back == "":
			back = txt
		}
		time.Sleep(4 * time.Millisecond)
	}
	stop()
	stop = nil
	if !masked {
		t.Errorf("the edit's masked word never drew masked in 3 s while another message of the channel changed every few ms: %q", rowText(row()))
	}
	if back != "" {
		t.Errorf("the edit drew unmasked again after its mask: %q", back)
	}
}

func TestViewedRowGoesBackToItsSource(t *testing.T) {
	app, _, _ := shotsApp(t)
	const ch = "C0BACKSRC1"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "fair", IsChannel: true, IsMember: true, NumMembers: 12})
	base := time.Now().Add(-time.Hour).Unix()
	a, b := fmt.Sprintf("%d.000100", base), fmt.Sprintf("%d.000200", base+60)
	app.S.SetLatest(ch, []slack.Message{
		{Type: "message", TS: a, User: "UANA00001", Text: "the job fair is today", Blocks: shotRich(shotSection("the job fair is today"))},
		{Type: "message", TS: b, User: "UBEN00001", Text: "ok", Blocks: shotRich(shotSection("ok"))},
	}, false)
	patchedEnv(t, app, maskJS(ch, true))
	until(t, 5*time.Second, "the messages slice patched", func() {}, func() bool { return tautOf().SlicePatched("messages") })
	v := NewChannelView(coreHost{app: app, th: theme.New(false)}, ch)
	v.Preview = true
	frame := frameFn(v)
	row := func() *row { return v.s.rows[a] }
	until(t, 10*time.Second, "the masked view drawn", frame, func() bool {
		r := row()
		return r != nil && r.viewed && strings.Contains(rowText(r), "the *** fair is today")
	})
	// the edit takes the word out: the plugin leaves the message as it is
	// now, and JS's answer comes while the channel is busy
	stop, do := busy(app, ch, b)
	do(func() { editMsg(app, ch, a, "UANA00001", "the fair is today") })
	for dl := time.Now().Add(700 * time.Millisecond); time.Now().Before(dl); {
		frame()
		time.Sleep(4 * time.Millisecond)
	}
	stop()
	// quiet again: the row draws its source
	back := false
	for dl := time.Now().Add(3 * time.Second); time.Now().Before(dl) && !back; {
		frame()
		r := row()
		back = r != nil && !r.viewed && strings.Contains(rowText(r), "the fair is today")
		time.Sleep(10 * time.Millisecond)
	}
	if !back {
		r := row()
		t.Fatalf("the row whose plugin no longer changes it still draws the plugins' view 3 s on (viewed %v, %q)", r != nil && r.viewed, rowText(r))
	}
	// so its next update draws at once, with JS busy
	h0 := itemHeight(v.s, a)
	rt, err := tautOf().JS()
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	rt.Post(func(*jsrt.Ctx) { <-release })
	defer close(release)
	injectEvent(app, ch, "reaction_added", "", map[string]any{"user": "UBEN00001", "reaction": "tada",
		"item": map[string]any{"type": "message", "channel": ch, "ts": a}})
	drawn := false
	for i := 0; i < 30 && !drawn; i++ {
		frame()
		drawn = itemHeight(v.s, a) > h0
		time.Sleep(5 * time.Millisecond)
	}
	if !drawn {
		t.Errorf("a reaction to the row, back on its source, isn't drawn while JS is busy (%dpx, %dpx before)", itemHeight(v.s, a), h0)
	}
}
