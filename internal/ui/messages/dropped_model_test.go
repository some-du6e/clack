package messages

import (
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/layout"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// A list keeps its model when the hub lets it go (40 newer
// conversations): out of the hub it takes none of core's events, its
// "evicted" ones among them. Core's message cache meanwhile resets a
// conversation left alone for an hour (store/evict.go): its window is the
// newest page again, the messages between it and what was there before
// only on the server. Taken back, the model merged that page into what it
// had: the list showed what Karim read an hour ago and then the newest
// page, the unread messages between them missing, and paging back
// started before the oldest of what he'd read, so they never loaded.
// Synthetic data on internal/fakeslack.

func TestDroppedModelTakesCoresWindow(t *testing.T) {
	app, fs, _ := shotsApp(t)
	h := coreHost{app: app, th: theme.New(false)}
	const ch = "C0GAPHIST1"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "busy", IsChannel: true, IsMember: true, NumMembers: 40})
	// the server's history: what Karim read, 20 he hasn't, the newest 10
	post := func(text string) slack.Message {
		ts, _ := fs.PostQuiet(ch, "UANA00001", text)
		return slack.Message{Type: "message", TS: ts, User: "UANA00001", Text: text}
	}
	var read, unread, newest []slack.Message
	for i := 0; i < 5; i++ {
		read = append(read, post(fmt.Sprintf("read %d", i)))
	}
	for i := 0; i < 20; i++ {
		unread = append(unread, post(fmt.Sprintf("unread %d", i)))
	}
	for i := 0; i < 10; i++ {
		newest = append(newest, post(fmt.Sprintf("newest %d", i)))
	}
	app.S.SetLatest(ch, read, false)
	v := NewChannelView(h, ch)
	frame := frameFn(v)
	until(t, 5*time.Second, "what Karim read", frame, func() bool { return itemHeight(v.s, read[4].TS) > 0 })

	// 40 other conversations: the hub lets the list's model go
	base := time.Now().Add(-time.Hour).Unix()
	for i := 0; i < maxModels; i++ {
		oc := fmt.Sprintf("C0GAPOTH%02d", i)
		ts := fmt.Sprintf("%d.000100", base+int64(i))
		app.S.PutConv(slack.Conversation{ID: oc, Name: fmt.Sprintf("other-%d", i), IsChannel: true, IsMember: true, NumMembers: 5})
		app.S.SetLatest(oc, []slack.Message{{Type: "message", TS: ts, User: "UANA00001", Text: "hello " + oc}}, false)
		ov := NewChannelView(h, oc)
		until(t, 5*time.Second, oc+" drawn", frameFn(ov), func() bool { return itemHeight(ov.s, ts) > 0 })
	}
	hb := v.s.hb
	hb.mu.Lock()
	held := hb.chans[ch] == v.s.m
	hb.mu.Unlock()
	if held {
		t.Fatal("the hub still keeps the list's model after 40 other conversations")
	}

	// core resets the conversation meanwhile: its window is the newest
	// page, the unread messages before it on the server only
	app.S.SetLatest(ch, newest, true)

	// Karim opens it again
	until(t, 5*time.Second, "the newest messages", frame, func() bool { return itemHeight(v.s, newest[9].TS) > 0 })
	for i := 0; i < 20; i++ {
		frame()
		time.Sleep(5 * time.Millisecond)
	}
	// it draws no gap: what Karim read only with the unread messages after
	// it (the list may have paged back on its own to fill the pane, from
	// the newest page down: what it pages in is whole)
	if r, u := listHas(v, read), listHas(v, unread); r > 0 && u < len(unread) {
		t.Errorf("the list draws %d of the messages Karim read and %d of the %d unread ones after them: a gap above the newest page", r, u, len(unread))
	}
	// scrolled up, it pages back and draws every unread message, in order
	after := append(append([]slack.Message(nil), unread...), newest...)
	scrollUp(v, frame, after, 5*time.Second)
	drawnInOrder(t, v, frame, after)
}

// A list keeps its model when the hub lets it go, and core's message
// cache resets a conversation nobody opened for an hour. Shown again, the
// list's model reloads core's window from the server; while that reload
// was out the list paged back from the window it held (infinite scroll,
// a jump), and the older page landed in front of the reloaded one: what
// was read this morning and every unread message up to the newest page
// were gone, and paging back went on before them. A message of the old
// window that an event changed during the reload was put back above the
// gap. Synthetic data on internal/fakeslack.

func TestDroppedModelPagesBackAfterItsReload(t *testing.T) {
	app, fs, _ := shotsApp(t)
	h := coreHost{app: app, th: theme.New(false)}
	const ch = "C0GAPPAGE1"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "busy", IsChannel: true, IsMember: true, NumMembers: 40})
	// the server's history: what Karim read, 70 he hasn't (more than a
	// page past it), the newest 10
	post := func(text string) slack.Message {
		ts, _ := fs.PostQuiet(ch, "UANA00001", text)
		return slack.Message{Type: "message", TS: ts, User: "UANA00001", Text: text}
	}
	var read, unread, newest []slack.Message
	for i := 0; i < 40; i++ {
		read = append(read, post(fmt.Sprintf("read %d", i)))
	}
	for i := 0; i < 70; i++ {
		unread = append(unread, post(fmt.Sprintf("unread %d", i)))
	}
	for i := 0; i < 10; i++ {
		newest = append(newest, post(fmt.Sprintf("newest %d", i)))
	}
	app.S.SetLatest(ch, read, true) // this morning's window, with more before it
	v := NewChannelView(h, ch)
	frame := frameFn(v)
	until(t, 5*time.Second, "what Karim read", frame, func() bool { return itemHeight(v.s, read[39].TS) > 0 })

	// 40 other conversations: the hub lets the list's model go
	base := time.Now().Add(-time.Hour).Unix()
	for i := 0; i < maxModels; i++ {
		oc := fmt.Sprintf("C0GAPPOT%02d", i)
		ts := fmt.Sprintf("%d.000100", base+int64(i))
		app.S.PutConv(slack.Conversation{ID: oc, Name: fmt.Sprintf("other-%d", i), IsChannel: true, IsMember: true, NumMembers: 5})
		app.S.SetLatest(oc, []slack.Message{{Type: "message", TS: ts, User: "UANA00001", Text: "hello " + oc}}, false)
		ov := NewChannelView(h, oc)
		until(t, 5*time.Second, oc+" drawn", frameFn(ov), func() bool { return itemHeight(ov.s, ts) > 0 })
	}
	hb := v.s.hb
	hb.mu.Lock()
	held := hb.chans[ch] == v.s.m
	hb.mu.Unlock()
	if held {
		t.Fatal("the hub still keeps the list's model after 40 other conversations")
	}

	// core's cache resets the conversation whole (its 3000-message budget:
	// a busy channel's newer messages push it out)
	const filler = "C0GAPFILL1"
	app.S.PutConv(slack.Conversation{ID: filler, Name: "firehose", IsChannel: true, IsMember: true, NumMembers: 900})
	future := time.Now().Add(3 * time.Hour).Unix()
	var flood []slack.Message
	for i := 0; i < store.EvictMaximum; i++ {
		flood = append(flood, slack.Message{Type: "message", TS: fmt.Sprintf("%d.%06d", future+int64(i/1000), i%1000), User: "UBEN00001", Text: "flood"})
	}
	app.S.SetLatest(filler, flood, false)
	app.S.EvictMessages(store.EvictInput{Now: time.Now(), Accessed: map[string]time.Time{}, Keep: map[string]bool{}, Pending: map[string]bool{},
		Conv: func(string) (bool, bool) { return true, true }, WholeOK: func(string) bool { return true }, LastRead: func(string) string { return "" }})
	if app.S.Timeline(ch) != nil {
		t.Fatal("core's cache kept the conversation: the reload wouldn't go to the server")
	}

	// the server holds the reload, and any older page, until the test lets them go
	var once1, once2 sync.Once
	newestGate, olderGate := make(chan struct{}), make(chan struct{})
	openNewest := func() { once1.Do(func() { close(newestGate) }) }
	openOlder := func() { once2.Do(func() { close(olderGate) }) }
	defer openNewest()
	defer openOlder()
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		if method == "conversations.history" && form.Get("channel") == ch {
			if form.Get("latest") == "" {
				<-newestGate
			} else {
				<-olderGate
			}
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetHook(nil) })

	// Karim opens it again and scrolls up while the reload is out; a
	// message of the old window changes meanwhile
	frame()
	for dl := time.Now().Add(1300 * time.Millisecond); time.Now().Before(dl); {
		v.s.list.Position = layout.Position{BeforeEnd: true}
		frame()
		time.Sleep(10 * time.Millisecond)
	}
	editMsg(app, ch, read[2].TS, "UANA00001", "read 2, edited")
	for i := 0; i < 10; i++ {
		frame()
		time.Sleep(5 * time.Millisecond)
	}
	openNewest()
	until(t, 5*time.Second, "the reloaded newest page", frame, func() bool {
		m := v.s.m
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.find(newest[9].TS) >= 0 && m.find(unread[69].TS) >= 0
	})
	openOlder() // an older page asked from the old window lands now, after the reload
	for dl := time.Now().Add(600 * time.Millisecond); time.Now().Before(dl); {
		frame()
		time.Sleep(10 * time.Millisecond)
	}

	// what the list holds now has no gap: nothing of what was read
	// without every unread message after it
	if r, u := listHas(v, read), listHas(v, unread); r > 0 && u < len(unread) {
		t.Errorf("the list draws %d of the messages Karim read above the reloaded page, and %d of the %d unread ones between: a gap", r, u, len(unread))
	}
	// scrolled up, every message comes, in order, and each draws
	all := append(append(append([]slack.Message(nil), read...), unread...), newest...)
	scrollUp(v, frame, all, 8*time.Second)
	drawnInOrder(t, v, frame, all)
}

// itemIndex is ts's item in the list (-1: none).
func itemIndex(v *ChannelView, ts string) int {
	for i, it := range v.s.items {
		if it.key == ts {
			return i
		}
	}
	return -1
}

// listHas is how many of msgs the list holds.
func listHas(v *ChannelView, msgs []slack.Message) int {
	n := 0
	for _, x := range msgs {
		if itemIndex(v, x.TS) >= 0 {
			n++
		}
	}
	return n
}

// scrollUp draws frames scrolled to the list's top, where it pages back,
// until it holds every one of msgs or d passes.
func scrollUp(v *ChannelView, frame func(), msgs []slack.Message, d time.Duration) {
	for dl := time.Now().Add(d); time.Now().Before(dl) && listHas(v, msgs) < len(msgs); {
		v.s.list.Position = layout.Position{BeforeEnd: true}
		frame()
		time.Sleep(20 * time.Millisecond)
	}
}

// drawnInOrder fails t unless the list holds msgs in their order and
// draws each scrolled to it.
func drawnInOrder(t *testing.T, v *ChannelView, frame func(), msgs []slack.Message) {
	t.Helper()
	last := -1
	for _, x := range msgs {
		i := itemIndex(v, x.TS)
		if i < 0 {
			t.Errorf("%q isn't in the list scrolled up to it (%d of %d messages there)", x.Text, listHas(v, msgs), len(msgs))
			return
		}
		if i <= last {
			t.Errorf("%q is drawn out of order", x.Text)
			return
		}
		last = i
		v.s.list.Position = layout.Position{BeforeEnd: true, First: i}
		frame()
		if itemHeight(v.s, x.TS) <= 0 {
			t.Errorf("%q isn't drawn scrolled to it", x.Text)
			return
		}
	}
}

// A list keeps its model when the hub lets it go (40 newer
// conversations), and the model takes none of core's events while it's
// out: a thread root edited meanwhile, with a second reply, is older in
// it than in core. Shown again, the list takes the model back and
// reloads core's copy. A reaction to the root landing during the reload
// was applied to the model's old copy, and the load put that copy back
// whole over its answer (keepLive): the pre-edit text and reply count
// until the next refresh. A reaction change takes only the reactions over
// the answer's copy, as Slack's reactions reducer touches nothing else.
// Synthetic data on internal/fakeslack.

// dropOut draws a list of each of 40 other conversations, so the hub lets
// v's model go (the one drawn longest ago). It returns the last of them
// and its message, whose model the hub keeps.
func dropOut(t *testing.T, h Host, app *core.App, v *ChannelView, prefix string) (lastCh, lastTS string) {
	t.Helper()
	base := time.Now().Add(-2 * time.Hour).Unix()
	for i := 0; i < maxModels; i++ {
		oc := fmt.Sprintf("%s%02d", prefix, i)
		ts := fmt.Sprintf("%d.000100", base+int64(i))
		app.S.PutConv(slack.Conversation{ID: oc, Name: fmt.Sprintf("other-%d", i), IsChannel: true, IsMember: true, NumMembers: 5})
		app.S.SetLatest(oc, []slack.Message{{Type: "message", TS: ts, User: "UANA00001", Text: "hello " + oc}}, false)
		ov := NewChannelView(h, oc)
		until(t, 5*time.Second, oc+" drawn", frameFn(ov), func() bool { return itemHeight(ov.s, ts) > 0 })
		lastCh, lastTS = oc, ts
	}
	hb := v.s.hb
	hb.mu.Lock()
	held := hb.chans[v.ch] == v.s.m
	hb.mu.Unlock()
	if held {
		t.Fatal("the hub still keeps the list's model after 40 other conversations")
	}
	return lastCh, lastTS
}

// hubPast waits for the hub to have handled every event core emitted so
// far: it applies them in order on its own goroutine, so once an edit of a
// conversation it holds (ch, ts) is in that model, the events before it
// are applied too.
func hubPast(t *testing.T, app *core.App, hb *hub, ch, ts string) {
	t.Helper()
	text := fmt.Sprintf("hello at %d", time.Now().UnixNano())
	editMsg(app, ch, ts, "UANA00001", text)
	until(t, 5*time.Second, "the hub past what core emitted", func() {}, func() bool {
		hb.mu.Lock()
		m := hb.chans[ch]
		hb.mu.Unlock()
		if m == nil {
			return false
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		i := m.find(ts)
		return i >= 0 && m.msgs[i].m.Text == text
	})
}

func TestDroppedModelKeepsItsEditUnderAReaction(t *testing.T) {
	app, _, _ := shotsApp(t)
	h := coreHost{app: app, th: theme.New(false)}
	const ch = "C0DROPRCT1"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "lunch", IsChannel: true, IsMember: true, NumMembers: 12})
	root := lunchMsg()
	r1 := fmt.Sprintf("%d.000200", time.Now().Add(-50*time.Minute).Unix())
	root.ThreadTS, root.ReplyCount, root.ReplyUsers, root.LatestReply = root.TS, 1, []string{"UBEN00001"}, r1
	app.S.SetLatest(ch, []slack.Message{root}, false)
	v := NewChannelView(h, ch)
	frame := frameFn(v)
	row := func() *row { return v.s.rows[root.TS] }
	until(t, 5*time.Second, "the root drawn", frame, func() bool { r := row(); return r != nil && r.m.ReplyCount == 1 })

	lastCh, lastTS := dropOut(t, h, app, v, "C0DROPRO")

	// while the model is out: the root edited, with a second reply
	r2 := fmt.Sprintf("%d.000300", time.Now().Add(-40*time.Minute).Unix())
	evTS := fmt.Sprintf("%d.%06d", time.Now().Unix(), time.Now().Nanosecond()/1000)
	injectEvent(app, ch, "message", "message_changed", map[string]any{"hidden": true, "ts": evTS, "message": map[string]any{
		"type": "message", "user": "UANA00001", "ts": root.TS, "text": "lunch at one?", "thread_ts": root.TS,
		"reply_count": 2, "reply_users_count": 2, "reply_users": []string{"UBEN00001", "UCARA0001"}, "latest_reply": r2,
		"edited": map[string]any{"user": "UANA00001", "ts": evTS},
		"blocks": []any{map[string]any{"type": "rich_text", "block_id": "e", "elements": []any{map[string]any{"type": "rich_text_section",
			"elements": []any{map[string]any{"type": "text", "text": "lunch at one?"}}}}}}}})
	if m, ok := app.S.Find(ch, root.TS); !ok || m.Text != "lunch at one?" || m.ReplyCount != 2 {
		t.Fatalf("core's copy of the root: %q, %d replies", m.Text, m.ReplyCount)
	}
	// the hub handled the edit while it held no model of ch: taken back
	// after it, the model holds the copy from before
	hubPast(t, app, v.s.hb, lastCh, lastTS)

	// shown again: the list takes the model back and reloads, and a
	// reaction to the root lands while the reload's answer waits
	reached, landing := holdFirstLoad(t, ch)
	frame()
	waitClosed(t, reached, 5*time.Second, "the reload's answer")
	injectEvent(app, ch, "reaction_added", "", map[string]any{"user": "UBEN00001", "reaction": "eyes",
		"item": map[string]any{"type": "message", "channel": ch, "ts": root.TS}})
	until(t, 5*time.Second, "the reaction in the model", func() {}, func() bool {
		return modelHas(v, root.TS, func(m *core.Message) bool { return len(m.Reactions) == 1 })
	})
	if modelHas(v, root.TS, func(m *core.Message) bool { return m.Text == "lunch at one?" }) {
		t.Fatal("the re-adopted model took the edit: nothing stale for its reload to put back")
	}
	landing()
	draws := func() bool {
		r := row()
		return r != nil && strings.Contains(rowText(r), "lunch at one?") && r.m.ReplyCount == 2 && len(r.m.Reactions) == 1
	}
	until(t, 5*time.Second, "the edited root, its two replies and the reaction", frame, func() bool {
		m := v.s.m
		m.mu.Lock()
		loading := m.loading
		m.mu.Unlock()
		return !loading && draws()
	})
	for i := 0; i < 20; i++ {
		frame()
		if !draws() {
			r := row()
			t.Fatalf("frame %d after the reload drew %q with %d replies and %d reactions: the copy from before the model was dropped", i, rowText(r), r.m.ReplyCount, len(r.m.Reactions))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The hub keeps 40 conversations' models (maxModels): the ones core's
// events, polls and resyncs change. Each list draws its own. Opening a
// conversation past 40 dropped the model it had just made (its last use
// was set after the eviction ran, so the new one read as the oldest):
// every channel and thread opened after the 40th took no new message,
// edit, reaction or typing until its own refresh 30 s on (the perf
// harness's bench channel, opened after 40 others, never took a live
// event). And a list whose model the eviction dropped while it was off
// screen took none when it showed again; one that another list's model
// replaced kept the rows of its old one wherever the two models numbered
// a message alike, and drew them stale. Synthetic data.

func TestListsPastTheModelLimitTakeLiveMessages(t *testing.T) {
	base := time.Now().Add(-time.Hour).Unix()
	// drawn reports whether the list draws a new message within 2 s of
	// its event (no refresh falls due meanwhile)
	drawn := func(t *testing.T, s *listState, frame func(), ts string) bool {
		t.Helper()
		for dl := time.Now().Add(2 * time.Second); time.Now().Before(dl); {
			frame()
			if itemHeight(s, ts) > 0 {
				return true
			}
			time.Sleep(15 * time.Millisecond)
		}
		return false
	}
	newTS := func() string {
		now := time.Now()
		return fmt.Sprintf("%d.%06d", now.Unix(), now.Nanosecond()/1000)
	}
	t.Run("channels", func(t *testing.T) {
		app, _, _ := shotsApp(t)
		h := coreHost{app: app, th: theme.New(false)}
		type opened struct {
			v     *ChannelView
			ch    string
			frame func()
		}
		open := func(i int) opened {
			ch := fmt.Sprintf("C0LIMIT%03d", i)
			ts := fmt.Sprintf("%d.000100", base+int64(i))
			app.S.PutConv(slack.Conversation{ID: ch, Name: fmt.Sprintf("limit-%d", i), IsChannel: true, IsMember: true, NumMembers: 5})
			app.S.SetLatest(ch, []slack.Message{{Type: "message", TS: ts, User: "UANA00001", Text: "hello " + ch}}, false)
			v := NewChannelView(h, ch)
			o := opened{v: v, ch: ch, frame: frameFn(v)}
			until(t, 5*time.Second, ch+" drawn", o.frame, func() bool { return itemHeight(v.s, ts) > 0 })
			return o
		}
		post := func(o opened, what string) {
			t.Helper()
			ts := newTS()
			injectEvent(app, o.ch, "message", "", map[string]any{"user": "UBEN00001", "text": "new in " + o.ch, "ts": ts})
			if !drawn(t, o.v.s, o.frame, ts) {
				t.Errorf("%s: a new message in %s not drawn in 2 s (%d messages in its list)", what, o.ch, len(o.v.s.snap.msgs))
			}
		}
		kept := func(o opened) bool {
			hb := o.v.s.hb
			hb.mu.Lock()
			defer hb.mu.Unlock()
			return hb.chans[o.ch] == o.v.s.m
		}
		first := open(0)
		for i := 1; i < maxModels; i++ {
			open(i)
		}
		post(open(maxModels), "the conversation opened past the limit")
		// the eviction took the first one's model (drawn longest ago)
		post(first, "the first conversation, shown again")
		// past the reload that showing it again forced: only core's event,
		// through the model the hub keeps, brings the next one
		post(first, "the first conversation, its next message")
		if !kept(first) {
			t.Error("the first conversation's list draws a model the hub doesn't keep: its events go nowhere")
		}
	})
	t.Run("switched", func(t *testing.T) {
		app, _, _ := shotsApp(t)
		h := coreHost{app: app, th: theme.New(false)}
		type opened struct {
			v      *ChannelView
			ch, ts string
			frame  func()
		}
		open := func(i int) opened {
			ch := fmt.Sprintf("C0LIMSW%03d", i)
			ts := fmt.Sprintf("%d.000100", base+int64(i))
			app.S.PutConv(slack.Conversation{ID: ch, Name: fmt.Sprintf("switch-%d", i), IsChannel: true, IsMember: true, NumMembers: 5})
			app.S.SetLatest(ch, []slack.Message{{Type: "message", TS: ts, User: "UANA00001", Text: "hello " + ch}}, false)
			v := NewChannelView(h, ch)
			o := opened{v: v, ch: ch, ts: ts, frame: frameFn(v)}
			until(t, 5*time.Second, ch+" drawn", o.frame, func() bool { return itemHeight(v.s, ts) > 0 })
			return o
		}
		first := open(0)
		for i := 1; i <= maxModels; i++ {
			open(i)
		}
		// a reaction while the main list's model is out: it reaches no model
		injectEvent(app, first.ch, "reaction_added", "", map[string]any{"user": "UBEN00001", "reaction": "eyes",
			"item": map[string]any{"type": "message", "channel": first.ch, "ts": first.ts}})
		reacted := func(s *listState) bool {
			r := s.rows[first.ts]
			return r != nil && len(r.m.Reactions) > 0 && itemHeight(s, first.ts) > 0
		}
		// the split view opens the conversation: its list makes the hub a
		// new model, loaded with the reaction
		sv := NewChannelViewIn(h, first.ch, "split")
		until(t, 5*time.Second, "the split view's row with the reaction", frameFn(sv), func() bool { return reacted(sv.s) })
		// the main pane shows it again, on the split view's model now
		ok := false
		for dl := time.Now().Add(3 * time.Second); time.Now().Before(dl) && !ok; {
			first.frame()
			ok = reacted(first.v.s)
			time.Sleep(15 * time.Millisecond)
		}
		if !ok {
			t.Errorf("the main pane, taking the split view's model, draws the message without the reaction it got while its own model was out (same model: %v)",
				first.v.s.m == sv.s.m)
		}
	})
	t.Run("threads", func(t *testing.T) {
		app, _, _ := shotsApp(t)
		h := coreHost{app: app, th: theme.New(false)}
		const ch = "C0LIMTHRD"
		app.S.PutConv(slack.Conversation{ID: ch, Name: "limit-threads", IsChannel: true, IsMember: true, NumMembers: 5})
		type opened struct {
			v     *ThreadView
			root  string
			frame func()
		}
		var roots []slack.Message
		for i := 0; i <= maxModels; i++ {
			ts := fmt.Sprintf("%d.000100", base+int64(i))
			roots = append(roots, slack.Message{Type: "message", TS: ts, ThreadTS: ts, User: "UANA00001", Text: fmt.Sprintf("thread %d", i), ReplyCount: 0})
		}
		app.S.SetLatest(ch, roots, false)
		open := func(i int) opened {
			root := roots[i]
			app.S.SetThread(ch, root.TS, []slack.Message{root})
			v := NewThreadView(h, ch, root.TS)
			o := opened{v: v, root: root.TS, frame: prepFrameFn(v)} // as the ui root draws a thread pane
			until(t, 5*time.Second, "thread "+root.TS+" drawn", o.frame, func() bool { return itemHeight(v.s, root.TS) > 0 })
			return o
		}
		reply := func(o opened, what string) {
			t.Helper()
			ts := newTS()
			injectEvent(app, ch, "message", "", map[string]any{"user": "UBEN00001", "text": "a reply", "ts": ts, "thread_ts": o.root})
			if !drawn(t, o.v.s, o.frame, ts) {
				t.Errorf("%s: a new reply in %s not drawn in 2 s (%d messages in its list)", what, o.root, len(o.v.s.snap.msgs))
			}
		}
		first := open(0)
		for i := 1; i < maxModels; i++ {
			open(i)
		}
		reply(open(maxModels), "the thread opened past the limit")
		reply(first, "the first thread, shown again")
		reply(first, "the first thread, its next reply")
		hb := first.v.s.hb
		hb.mu.Lock()
		kept := hb.thread[ch+"/"+first.root] == first.v.s.m
		hb.mu.Unlock()
		if !kept {
			t.Error("the first thread's list draws a model the hub doesn't keep: its events go nowhere")
		}
	})
}
