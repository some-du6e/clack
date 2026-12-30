package messages

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// The thread pane against Slack's ThreadsFlexpane (docs/THREADS-AUDIT.md)
// on internal/fakeslack's thread audit fixtures (#th-audit; synthetic,
// nothing talks to Slack): the "New" marker where getThreadRowsAndKeys
// puts it (before the first unread reply that isn't the viewer's, or on
// the "N replies" separator when every reply is unread), the separator
// counting the root's reply_count, marking read 350 ms after the pane
// opens with the user's attention (and never without it), the marker
// staying as the ghost, Esc marking read, the start position
// (getThreadStartPosition), a reopen deciding the marker afresh, and
// the "N new replies" banner.

// auditHost is a pane host whose user attention the test sets.
type auditHost struct {
	coreHost
	attention atomic.Bool
}

func (h *auditHost) UserAttention() bool { return h.attention.Load() }

func auditEnv(t *testing.T) (*core.App, *fakeslack.Server) {
	t.Helper()
	SetTaut(nil)
	sz := fakeslack.Small
	sz.ThreadsAudit = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	app := core.New(slack.New(fs.Creds()), store.New(""))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- app.Boot(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("boot: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("boot timed out")
	}
	return app, fs
}

// auditPane opens a fixture thread in a 480 x h pane and draws it until
// it has loaded.
func auditPane(t *testing.T, app *core.App, root string, attention bool, h int) (*ThreadView, *auditHost, func()) {
	t.Helper()
	host := &auditHost{coreHost: coreHost{app: app, th: theme.New(false)}}
	host.attention.Store(attention)
	tv := NewThreadView(host, fakeslack.ThreadsAuditChannel, root)
	var r input.Router
	ops := new(op.Ops)
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(480, h)),
			Now: time.Now(), Source: r.Source()}
		tv.Layout(gtx)
		r.Frame(ops)
	}
	until(t, 15*time.Second, "the thread loads", frame, func() bool { return tv.s.snap.loaded && len(tv.s.items) > 2 })
	frame()
	return tv, host, frame
}

// auditRows names the pane's rows: root, sep (the "N replies"
// separator), new (the "New" divider), +unread / +ghost for a marker, and
// the replies r0, r1… by index.
func auditRows(tv *ThreadView, root string) string {
	idx := map[string]int{}
	for i := 0; i < 50; i++ {
		idx[fakeslack.ThreadsAuditReply(root, i)] = i
	}
	mark := map[uint8]string{thrMarkNone: "", thrMarkUnread: "+unread", thrMarkGhost: "+ghost"}
	var out []string
	for _, it := range tv.s.items {
		switch it.kind {
		case itReplies:
			out = append(out, "sep"+mark[it.mark])
		case itUnread:
			out = append(out, "new"+mark[it.mark])
		case itMsg:
			if it.key == root {
				out = append(out, "root")
			} else {
				out = append(out, "r"+strconv.Itoa(idx[it.key]))
			}
		}
	}
	return strings.Join(out, " ")
}

// labels runs one frame and returns every label the pane drew.
func auditLabels(frame func()) []string {
	var mu sync.Mutex
	var got []string
	labelHook = func(txt string, _ textStyle) { mu.Lock(); got = append(got, txt); mu.Unlock() }
	frame()
	labelHook = nil
	return got
}

func drewLabel(ls []string, want string) bool {
	for _, l := range ls {
		if l == want {
			return true
		}
	}
	return false
}

// Thread pane markers, read state and start position.
func TestThreadsAuditList(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"Markers", testThreadsAuditMarkers},
		{"ReplyCount", testThreadsAuditReplyCount},
		{"MarksRead", testThreadsAuditMarksRead},
		{"Esc", testThreadsAuditEsc},
		{"StartPosition", testThreadsAuditStartPosition},
		{"Banner", testThreadsAuditBanner},
		{"RootChangedStaysRead", testThreadsAuditRootChangedStaysRead},
		{"ManualUnreadLikeSlack", testThreadsAuditManualUnreadLikeSlack},
	} {
		t.Run(c.name, c.run)
	}
}

func testThreadsAuditMarkers(t *testing.T) {
	app, fs := auditEnv(t)
	for _, c := range []struct{ name, root, want string }{
		{"read to the viewer's own reply", fakeslack.ThreadsAuditUnread, "root sep r0 r1 r2 new+unread r3 r4 r5"},
		{"every reply unread", fakeslack.ThreadsAuditAllUnread, "root sep+unread r0 r1"},
		{"the first unread reply is the viewer's", fakeslack.ThreadsAuditOwnFirst, "root sep r0 new+unread r1"},
		{"read", fakeslack.ThreadsAuditRead, "root sep r0 r1 r2"},
		{"not followed", fakeslack.ThreadsAuditHidden, "root sep r0 r1 r2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tv, _, frame := auditPane(t, app, c.root, false, 700)
			if got := auditRows(tv, c.root); got != c.want {
				t.Errorf("rows %q, want %q", got, c.want)
			}
			if strings.Contains(c.want, "+unread") && !drewLabel(auditLabels(frame), "New") {
				t.Error("the marker drew no \"New\"")
			}
		})
	}
	if m := fs.ThreadsAuditMarks(); len(m) != 0 {
		t.Errorf("without the user's attention the pane marked %v", m)
	}
}

// ThreadSeparatorRowGeneric counts the root's reply_count, not the
// replies loaded.
func testThreadsAuditReplyCount(t *testing.T) {
	app, _ := auditEnv(t)
	_, _, frame := auditPane(t, app, fakeslack.ThreadsAuditHidden, false, 700)
	if ls := auditLabels(frame); !drewLabel(ls, "7 replies") {
		t.Errorf("the separator didn't say \"7 replies\" (three loaded, reply_count 7): %q", ls)
	}
}

// checkUnreads: 350 ms after the pane opens with the user's attention the
// thread is marked read to its newest reply, once; the marker stays as
// the ghost.
func testThreadsAuditMarksRead(t *testing.T) {
	app, fs := auditEnv(t)
	root := fakeslack.ThreadsAuditUnread
	tv, host, frame := auditPane(t, app, root, false, 700)
	end := time.Now().Add(700 * time.Millisecond)
	for time.Now().Before(end) {
		frame()
		time.Sleep(20 * time.Millisecond)
	}
	if m := fs.ThreadsAuditMarks(); len(m) != 0 {
		t.Fatalf("marked without the user's attention: %v", m)
	}
	host.attention.Store(true)
	start := time.Now()
	until(t, 10*time.Second, "subscriptions.thread.mark", frame, func() bool { return len(fs.ThreadsAuditMarks()) > 0 })
	if d := time.Since(start); d < 300*time.Millisecond {
		t.Errorf("marked %v after the attention came back, Slack waits 350 ms", d)
	}
	want := fakeslack.ThreadMark{Channel: fakeslack.ThreadsAuditChannel, ThreadTS: root, TS: fakeslack.ThreadsAuditReply(root, 5)}
	if m := fs.ThreadsAuditMarks()[0]; m != want {
		t.Errorf("marked %+v, want %+v", m, want)
	}
	until(t, 10*time.Second, "the marker turns into the ghost", frame, func() bool { return strings.Contains(auditRows(tv, root), "new+ghost") })
	for i := 0; i < 20; i++ {
		frame()
		time.Sleep(20 * time.Millisecond)
	}
	if n := len(fs.ThreadsAuditMarks()); n != 1 {
		t.Errorf("marked %d times, want once", n)
	}
	// reopened (Slack mounts a new pane): read, so no marker at all
	tv.Reopen()
	until(t, 5*time.Second, "the reopened pane without a marker", frame, func() bool { return auditRows(tv, root) == "root sep r0 r1 r2 r3 r4 r5" })
}

// onEsc: with something to mark Esc marks the thread read and drops the
// marker; then it has nothing to mark (the pane's Escape closes it).
func testThreadsAuditEsc(t *testing.T) {
	app, fs := auditEnv(t)
	root := fakeslack.ThreadsAuditAllUnread
	tv, _, frame := auditPane(t, app, root, false, 700)
	if !tv.Esc() {
		t.Fatal("Esc on a thread with unread replies didn't mark it")
	}
	until(t, 10*time.Second, "subscriptions.thread.mark", frame, func() bool { return len(fs.ThreadsAuditMarks()) == 1 })
	if m := fs.ThreadsAuditMarks()[0]; m.TS != fakeslack.ThreadsAuditReply(root, 1) {
		t.Errorf("Esc marked to %s, want the newest reply", m.TS)
	}
	until(t, 5*time.Second, "no marker after Esc", frame, func() bool { return auditRows(tv, root) == "root sep r0 r1" })
	until(t, 5*time.Second, "the read state back from core", frame, func() bool { return !tv.s.shouldMarkThreadRead() })
	if tv.Esc() {
		t.Error("a second Esc marked again")
	}
}

// getThreadStartPosition: a thread not followed opens at the root; a
// followed one at its first unread reply, 100px below the top, or at
// the reply it was read to.
func testThreadsAuditStartPosition(t *testing.T) {
	app, _ := auditEnv(t)
	for _, c := range []struct {
		name, root, key string
		offset          bool
	}{
		{"not followed", fakeslack.ThreadsAuditLong, fakeslack.ThreadsAuditLong, false},
		{"the first unread reply", fakeslack.ThreadsAuditUnread, fakeslack.ThreadsAuditReply(fakeslack.ThreadsAuditUnread, 3), true},
		{"every reply unread", fakeslack.ThreadsAuditAllUnread, fakeslack.ThreadsAuditReply(fakeslack.ThreadsAuditAllUnread, 0), true},
		{"read", fakeslack.ThreadsAuditRead, fakeslack.ThreadsAuditReply(fakeslack.ThreadsAuditRead, 2), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			tv, _, frame := auditPane(t, app, c.root, false, 260)
			if key, off := tv.s.threadStart(""); key != c.key || off != c.offset {
				t.Errorf("starts at %s (offset %v), want %s (offset %v)", key, off, c.key, c.offset)
			}
			frame()
			if c.root == fakeslack.ThreadsAuditLong {
				if p := tv.s.list.Position; p.First != 0 || p.Offset != 0 {
					t.Errorf("40 replies, not followed: the pane opened at %+v, Slack at the root", p)
				}
			}
		})
	}
}

// ThreadUnreadBannerGeneric: with the marker scrolled above the rows, "N
// new replies"; it goes once the thread is marked read.
func testThreadsAuditBanner(t *testing.T) {
	app, fs := auditEnv(t)
	root := fakeslack.ThreadsAuditUnread
	tv, host, frame := auditPane(t, app, root, false, 120)
	tv.s.list.Position = layout.Position{} // the newest replies
	frame()
	frame()
	if ls := auditLabels(frame); !drewLabel(ls, "3 new replies") {
		t.Errorf("no \"3 new replies\" with the marker above the rows: %q (rows %d-%d)", ls, tv.s.visible[0], tv.s.visible[1])
	}
	host.attention.Store(true)
	until(t, 10*time.Second, "marked read", frame, func() bool { return len(fs.ThreadsAuditMarks()) > 0 })
	until(t, 5*time.Second, "the banner gone", frame, func() bool { return !drewLabel(auditLabels(frame), "3 new replies") })
}

// Karim, 2026-11-13: "sometimes reactions make the entire thread
// flicker" (a thread with an agent app's replies and a 👍). Slack changes
// only the reacted message. Frame by frame, from the reaction to a settled
// pane: every row of the thread is there in every frame, and each row's
// y and height is either what it was or what it ends at (rows above the
// reacted one never move; rows below move once, by the pill row). Own
// reactions (the optimistic path, then the server's echo) and others'
// (reaction_added / reaction_removed), on the root and on a reply.
func TestThreadReactionChangesOnlyItsMessage(t *testing.T) {
	type tc struct {
		name   string
		reply  bool // on the second reply, else the root
		own    bool
		add    bool
		emoji  string
		reactr string
	}
	for _, c := range []tc{
		{"own add on the root", false, true, true, "+1", fakeslack.SelfID},
		{"own add on a reply", true, true, true, "+1", fakeslack.SelfID},
		{"own remove on a reply", true, true, false, "grin", fakeslack.SelfID},
		{"other add on the root", false, false, true, "tada", "UCARA0001"},
		{"other add on a reply", true, false, true, "tada", "UCARA0001"},
		{"other remove on a reply", true, false, false, "grin", "UANA00001"},
	} {
		t.Run(c.name, func(t *testing.T) {
			app, fs, ts := esApp(t)
			root := ts["status"]
			r1, r2, r3 := root[:len(root)-1]+"7", root[:len(root)-1]+"8", root[:len(root)-1]+"9"
			// the thread's copy of the root (conversations.replies) isn't the
			// channel timeline's (esApp's: other text, no reply_count), as a
			// pane's copy and a stale channel copy can differ; a reaction on
			// the root must not swap one for the other
			fs.SetHook(func(method string, form url.Values) (any, bool) {
				if method != "conversations.replies" {
					return nil, false
				}
				return map[string]any{"ok": true, "has_more": false, "messages": []any{
					map[string]any{"type": "message", "ts": root, "thread_ts": root, "user": "UCARA0001", "text": "Back Monday", "reply_count": 3},
					map[string]any{"type": "message", "ts": r1, "thread_ts": root, "bot_id": "B0GORKIE1", "username": "gorkie", "text": "an agent's synthetic answer"},
					map[string]any{"type": "message", "ts": r2, "thread_ts": root, "user": "UANA00001", "text": "see you", "reactions": []any{
						map[string]any{"name": "grin", "count": 2, "users": []any{"UANA00001", fakeslack.SelfID}},
					}},
					map[string]any{"type": "message", "ts": r3, "thread_ts": root, "bot_id": "B0GORKIE1", "username": "gorkie", "text": "a synthetic follow-up"},
				}}, true
			})
			t.Cleanup(func() { fs.SetHook(nil) })
			host := identityHost{coreHost: coreHost{app: app, th: theme.New(true)}, imgs: imgcache.New((&rpFetch{}).fetch, "", nil)}
			v := NewThreadView(host, esChan, root)
			s := v.s
			ops := new(op.Ops)
			frame := func() {
				ops.Reset()
				gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(600, 1400)), Now: time.Now()}
				v.Layout(gtx)
			}
			all := []string{root, r1, r2, r3}
			type geo struct{ y, h int }
			geom := func() (map[string]geo, bool) {
				out := map[string]geo{}
				for _, k := range all {
					found := false
					for i, it := range s.items {
						if it.key == k && i < len(s.heights) && i < len(s.pos) && s.heights[i] > 0 {
							out[k], found = geo{s.pos[i], s.heights[i]}, true
						}
					}
					if !found {
						return out, false
					}
				}
				return out, true
			}
			until(t, 5*time.Second, "the thread's rows", frame, func() bool {
				_, ok := geom()
				return ok && s.rows[r2] != nil && len(s.rows[r2].m.Reactions) == 1
			})
			for range 5 {
				frame()
			}
			before, _ := geom()
			target := root
			if c.reply {
				target = r2
			}
			rx := func() string { return fmt.Sprint(s.rows[target].m.Reactions) }
			beforeRx := rx()
			// the change
			if c.own {
				s.react(host, s.rows[target], c.emoji, c.add, fakeslack.SelfID)
			} else {
				typ := "reaction_removed"
				if c.add {
					typ = "reaction_added"
				}
				raw, _ := json.Marshal(map[string]any{"type": typ, "user": c.reactr, "reaction": c.emoji,
					"item": map[string]any{"type": "message", "channel": esChan, "ts": target}})
				app.Inject(slack.Event{Type: typ, Raw: raw})
			}
			var frames []map[string]geo
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				frame()
				g, ok := geom()
				if !ok {
					t.Fatalf("a frame without every row of the thread: %v (want %d rows)", g, len(all))
				}
				frames = append(frames, g)
				time.Sleep(15 * time.Millisecond)
			}
			after := frames[len(frames)-1]
			// a first pill grows the row; a second pill or a count doesn't
			if rx() == beforeRx {
				t.Fatalf("the reacted row's reactions didn't change (%s): the reaction never drew", beforeRx)
			}
			for i, g := range frames {
				for _, k := range all {
					b, a, x := before[k], after[k], g[k]
					if x != b && x != a {
						t.Errorf("frame %d: row %s at y %d h %d, neither before (%d, %d) nor after (%d, %d)", i, k, x.y, x.h, b.y, b.h, a.y, a.h)
					}
				}
			}
			// rows above the reacted one never move; only it changes height
			for _, k := range all {
				if tsLess(k, target) && after[k] != before[k] {
					t.Errorf("row %s above the reacted one moved: %v → %v", k, before[k], after[k])
				}
				if k != target && after[k].h != before[k].h {
					t.Errorf("row %s changed height: %d → %d", k, before[k].h, after[k].h)
				}
			}
		})
	}
}

// Karim's two reports of 2026-11-14, testing on the Slack Extra app's
// messages, on internal/fakeslack (synthetic, nothing talks to Slack):
//
//   - "latest read in thread doesnt seem like its working": Slack Extra's
//     anchor deletes the replies its message gets (Slack then sends the
//     root a message_changed, with no "subscribed") and posts an
//     ephemeral "please don't reply" in the thread. Clack kept the
//     thread's subscription on the root's copy, so the message_changed
//     made the pane take the followed thread for an unfollowed one: no
//     "New" marker, never marked read. And it took the ephemeral for the
//     thread's newest message, the read point it would mark. Slack keeps
//     the subscription apart (threadSub, store/thread_subs.go) and marks
//     to maxRealTs, which skips ephemerals (8GqV isRealMsg).
//   - "the pinned thing is not updating right": a pin from another client
//     (pin_added, pin_removed) changes the row live; the viewer's own pin
//     from the menu shows at once, before pins.add answers, as Slack's
//     pinMessage does (Clack used to wait for the socket's pin_added).

// liveCore turns app's realtime socket on (the booted envs start with it
// off) and waits until fakeslack holds the socket, so Push reaches core.
func liveCore(t *testing.T, app *core.App, fs *fakeslack.Server) {
	t.Helper()
	evs, stop := app.Subscribe()
	defer stop()
	app.SetRealtime(true)
	dl := time.After(15 * time.Second)
	for connected := false; !connected; {
		select {
		case ev := <-evs:
			connected = ev.Type == "connection" && ev.Connected
		case <-dl:
			t.Fatal("the realtime socket never connected")
		}
	}
	for d := time.Now().Add(5 * time.Second); fs.Sockets() == 0; {
		if time.Now().After(d) {
			t.Fatal("fakeslack holds no socket")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func testThreadsAuditRootChangedStaysRead(t *testing.T) {
	app, fs := auditEnv(t)
	liveCore(t, app, fs)
	root := fakeslack.ThreadsAuditUnread
	r2, r5 := fakeslack.ThreadsAuditReply(root, 2), fakeslack.ThreadsAuditReply(root, 5)
	tv, host, frame := auditPane(t, app, root, false, 700)
	const want = "root sep r0 r1 r2 new+unread r3 r4 r5"
	if got := auditRows(tv, root); got != want {
		t.Fatalf("rows %q, want %q", got, want)
	}
	rm, _ := tv.s.threadRoot()
	edited := rm.Text + " (edited)"
	// the root's message_changed, as Slack sends the parent's when a reply
	// under it is deleted (or the root is edited): no "subscribed" of its own
	fs.Push(map[string]any{"type": "message", "subtype": "message_changed", "hidden": true, "channel": fakeslack.ThreadsAuditChannel,
		"ts": "1762710000.000200", "event_ts": "1762710000.000200",
		"message": map[string]any{"type": "message", "ts": root, "thread_ts": root, "user": rm.User, "text": edited,
			"reply_count": rm.ReplyCount, "reply_users": rm.ReplyUsers, "reply_users_count": rm.ReplyUsersN, "latest_reply": rm.LatestReply,
			"edited": map[string]any{"user": rm.User, "ts": "1762710000.000200"}}})
	until(t, 10*time.Second, "the edited root in the pane", frame, func() bool { r, ok := tv.s.threadRoot(); return ok && r.Text == edited })
	if sub, lr := tv.s.threadSub(); !sub || lr != r2 {
		t.Fatalf("after the root's message_changed the pane reads followed %v, last read %q; Slack: followed, read to r2 %s", sub, lr, r2)
	}
	frame()
	if got := auditRows(tv, root); got != want {
		t.Errorf("after the root's message_changed: rows %q, want %q", got, want)
	}

	// an app's ephemeral in the thread: shown, never the read point
	eph := fmt.Sprintf("%d.000300", time.Now().Unix())
	fs.Push(map[string]any{"type": "message", "channel": fakeslack.ThreadsAuditChannel, "ts": eph, "thread_ts": root,
		"user": fakeslack.AppUserID, "bot_id": fakeslack.AppBotID, "is_ephemeral": true,
		"text": "Please start a new thread instead of replying to this one."})
	until(t, 10*time.Second, "the ephemeral reply in the pane", frame, func() bool {
		n := len(tv.s.snap.msgs)
		return n > 0 && tv.s.snap.msgs[n-1].m.TS == eph
	})
	if mx := tv.s.maxMarkable(); mx != r5 {
		t.Errorf("maxMarkable %q, want the newest real reply %q (maxRealTs skips ephemerals)", mx, r5)
	}

	// the user's attention: marked read to r5, once; the marker turns
	// into the ghost
	host.attention.Store(true)
	until(t, 10*time.Second, "subscriptions.thread.mark", frame, func() bool { return len(fs.ThreadsAuditMarks()) > 0 })
	if m := fs.ThreadsAuditMarks()[0]; m.TS != r5 || m.ThreadTS != root {
		t.Errorf("marked %+v, want the thread read to r5 %s", m, r5)
	}
	until(t, 10*time.Second, "the ghost", frame, func() bool { return strings.Contains(auditRows(tv, root), "new+ghost") })
	for i := 0; i < 25; i++ {
		frame()
		time.Sleep(20 * time.Millisecond)
	}
	if n := len(fs.ThreadsAuditMarks()); n != 1 {
		t.Errorf("marked %d times, want once: %+v", n, fs.ThreadsAuditMarks())
	}
}

// pinsCore is a booted core on fakeslack's #pins-gallery, realtime on or
// off.
func pinsCore(t *testing.T, live bool) (*core.App, *fakeslack.Server) {
	t.Helper()
	SetTaut(nil)
	sz := fakeslack.Small
	sz.PinsFolders = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	app := core.New(slack.New(fs.Creds()), store.New(""))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- app.Boot(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("boot: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("boot timed out")
	}
	if live {
		liveCore(t, app, fs)
	}
	return app, fs
}

// pinRow waits for ts's row in v and returns a reader of it.
func pinRow(t *testing.T, v *ChannelView, f func(), ts string) func() *row {
	t.Helper()
	get := func() *row { return v.s.rows[ts] }
	until(t, 15*time.Second, "the row of "+ts, f, func() bool { return get() != nil })
	return get
}

// "Pinned by you" follows pins and unpins without a reload.
func TestPins(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"pushed event", testPinsLiveInChannel},
		{"menu action", testPinShowsAtOnce},
	} {
		t.Run(c.name, c.run)
	}
}

func testPinsLiveInChannel(t *testing.T) {
	app, fs := pinsCore(t, true)
	v := NewChannelView(coreHost{app: app, th: theme.New(false)}, fakeslack.PinsChannelID)
	v.Preview = true // no conversations.mark
	f := frameFn(v)
	ts := fakeslack.PinsTS(1) // not pinned
	row := pinRow(t, v, f, ts)
	if r := row(); r.m.Pinned {
		t.Fatalf("%s starts pinned", ts)
	}
	ev, code := fs.Pin(fakeslack.SelfID, fakeslack.PinsChannelID, ts, true)
	if code != "" {
		t.Fatal(code)
	}
	fs.Push(ev)
	until(t, 10*time.Second, "pin_added on the row", f, func() bool {
		r := row()
		return r != nil && r.m.Pinned && r.m.PinnedBy == fakeslack.SelfID
	})
	if ls := paneLabels(f); !drewLabel(ls, "Pinned by you") {
		t.Errorf("the pinned row drew no \"Pinned by you\": %q", ls)
	}
	ev, _ = fs.Pin(fakeslack.SelfID, fakeslack.PinsChannelID, ts, false)
	fs.Push(ev)
	until(t, 10*time.Second, "pin_removed on the row", f, func() bool { r := row(); return r != nil && !r.m.Pinned })
	if ls := paneLabels(f); drewLabel(ls, "Pinned by you") {
		t.Error("the unpinned row still drew \"Pinned by you\"")
	}
}

// The menu's pin with no socket (so no pin_added comes) and pins.add slow
// to answer: the row shows "Pinned by you" first; the unpin likewise.
func testPinShowsAtOnce(t *testing.T) {
	app, fs := pinsCore(t, false)
	v := NewChannelView(coreHost{app: app, th: theme.New(false)}, fakeslack.PinsChannelID)
	v.Preview = true // no conversations.mark
	f := frameFn(v)
	ts := fakeslack.PinsTS(3) // not pinned
	row := pinRow(t, v, f, ts)
	for _, on := range []bool{true, false} {
		method := map[bool]string{true: "pins.add", false: "pins.remove"}[on]
		fs.SetFault(method, fakeslack.Fault{ReplyDelay: 4 * time.Second, Times: 1})
		start := time.Now()
		done := make(chan error, 1)
		go func() {
			if on {
				done <- app.Pin(context.Background(), fakeslack.PinsChannelID, ts)
			} else {
				done <- app.Unpin(context.Background(), fakeslack.PinsChannelID, ts)
			}
		}()
		until(t, 3*time.Second, method+"'s change before it answers", f, func() bool {
			r := row()
			return r != nil && r.m.Pinned == on && (!on || r.m.PinnedBy == fakeslack.SelfID)
		})
		if d := time.Since(start); d >= 4*time.Second {
			t.Errorf("%s: the row changed only after %v, when the answer came", method, d)
		}
		if on {
			if ls := paneLabels(f); !drewLabel(ls, "Pinned by you") {
				t.Errorf("the row pinned at once drew no \"Pinned by you\": %q", ls)
			}
		}
		if err := <-done; err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		f()
		if r := row(); r.m.Pinned != on {
			t.Errorf("after %s answered the row reads pinned %v", method, r.m.Pinned)
		}
	}
}
