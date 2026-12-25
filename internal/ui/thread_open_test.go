package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"log"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/desktop"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/ui/huddleui"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/shortcut"
	"github.com/some-du6e/clack/internal/ui/views"
)

// A thread pane never shows a reply as its root (Karim, α.105, Windows:
// in a bot's digest of the most recently active threads, each entry a
// quote of a thread's latest reply with a link to it, a click on the
// link opened a thread pane whose first and only message was the reply;
// the real parent wasn't there). Slack's openPermalink is jumpToMessage
// ({channelId, ts, threadTs}) (boot-shared 0S61, wc0P): with the link's
// thread_ts the parent's thread opens at the reply, highlighted; without
// one the message is looked up first (the store, then messages.list) and
// a reply still opens in its parent's thread. Clack's link click made
// the link's message the thread's root. The same holds for the other
// ways in: a slack://channel deep link naming a message or a thread, a
// thread pane opened with a reply's ts, a followed thread's toast.
//
// Against fakeslack's thread header fixtures (synthetic; nothing talks to
// Slack): the digest, posted in another conversation by a bot, quotes the
// public fixture thread's replies.

const digestBotID = "B0DIGEST001"

// digestLink is Slack's permalink to message ts of ch (getPermalink), with
// the thread's ts when thread is set (?thread_ts=…&cid=…).
func digestLink(ch, ts, thread string) string {
	u := "https://fakeclub.slack.com/archives/" + ch + "/p" + strings.ReplaceAll(ts, ".", "")
	if thread != "" {
		u += "?thread_ts=" + thread + "&cid=" + ch
	}
	return u
}

// postDigest posts the digest bot's message in ch: a rich_text heading
// and one quote per link, each ending in a "Source" link to the message.
func postDigest(fs *fakeslack.Server, ch string, links ...string) string {
	els := []any{map[string]any{"type": "rich_text_section", "elements": []any{
		map[string]any{"type": "text", "text": "Top 10 most recently active threads", "style": map[string]any{"bold": true}}}}}
	for i, l := range links {
		els = append(els, map[string]any{"type": "rich_text_quote", "elements": []any{
			map[string]any{"type": "text", "text": fmt.Sprintf("synthetic digest entry %d (", i+1)},
			map[string]any{"type": "link", "url": l, "text": "Source"},
			map[string]any{"type": "text", "text": ")"}}})
	}
	b, _ := json.Marshal([]any{map[string]any{"type": "rich_text", "block_id": "digest", "elements": els}})
	return fs.PostBotBlocksQuiet(ch, digestBotID, "Thread digest", "Top 10 most recently active threads", b)
}

// linkPoint waits for the link to url among conversation ch's visible
// messages and returns the middle of its first line box.
func (e *perfEnv) linkPoint(t *testing.T, ch, url string) image.Point {
	t.Helper()
	return e.linkPointIn(t, "", ch, url)
}

// openState describes the route and the thread pane, for failures.
func (e *perfEnv) openState() string {
	s := e.a.secondary
	return fmt.Sprintf("route %q, secondary kind %d %s/%s at %q", e.a.router.Current(), s.kind, s.channel, s.ts, s.at)
}

// replyDrawnAsRoot reports a frame's violation: a thread pane with reply
// as its root that drew any of its rows (the reply, alone).
func (e *perfEnv) replyDrawnAsRoot(ch, reply string) string {
	if tv := e.threadView(ch, reply); tv != nil {
		if rows := tv.Senders(); len(rows) > 0 {
			return fmt.Sprintf("the thread pane with the reply %s as its root drew %d row(s), the first %s", reply, len(rows), rows[0].TS)
		}
	}
	return ""
}

// waitParentThread runs frames until the thread pane draws thread root
// of ch whole, from the root, with the reply highlighted, failing (with
// what's open and drawn) when it doesn't, or when any frame on the way
// draws reply as a thread's root.
func (e *perfEnv) waitParentThread(t *testing.T, what, ch, root, reply string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if bad := e.replyDrawnAsRoot(ch, reply); bad != "" {
			t.Fatalf("%s: %s (%s)", what, bad, e.openState())
		}
		rows := e.paneRows("", ch, root)
		if threadDrawn(rows, root) && lit(rows, reply) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: the thread %s/%s drew %s; %s; want it from its root, the reply %s highlighted",
				what, ch, root, drawnState(rows), e.openState(), reply)
		}
		e.frame()
		time.Sleep(time.Millisecond)
	}
	if r := e.a.router.Current(); r != Route("c/"+ch+"/t/"+root) {
		t.Errorf("%s: route %q, want the parent thread's c/%s/t/%s", what, r, ch, root)
	}
	if s := e.a.secondary; s.kind != secThread || s.channel != ch || s.ts != root || s.at != reply {
		t.Errorf("%s: %s; want the secondary pane at the reply (toThread's replyTs)", what, e.openState())
	}
}

// logLines records what the process logs while a test runs (the lines
// whose prefix is one of prefixes).
type logLines struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	lines []string
}

func (l *logLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// captureLog records the log from now on; the lines still go where they
// went (a failure's output keeps them).
func captureLog(t *testing.T) *logLines {
	l := &logLines{}
	prev, flags := log.Writer(), log.Flags()
	log.SetOutput(io.MultiWriter(prev, l))
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(prev)
		log.SetFlags(flags)
	})
	return l
}

// all is every logged line.
func (l *logLines) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, line := range strings.Split(l.buf.String(), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// matching is the logged lines starting with prefix.
func (l *logLines) matching(prefix string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, line := range strings.Split(l.buf.String(), "\n") {
		if strings.HasPrefix(line, prefix) {
			out = append(out, line)
		}
	}
	return out
}

// TestReplyPermalinkOpensParentThread: the digest's link to a reply
// carries the thread (Slack's getPermalink adds ?thread_ts=…&cid=… to a
// reply's link). The click opens the parent's thread at the reply,
// highlighted, with the root highlighted in the conversation beside it.
// Clack opened the parent's thread at its top, nothing highlighted.
func TestReplyPermalinkOpensParentThread(t *testing.T) {
	e := threadHeaderEnv(t, false)
	pub, root, reply := fakeslack.ThreadPublicID, fakeslack.ThreadRootTS, fakeslack.ThreadReplyTS(1)
	digest := fakeslack.ThreadPrivateID
	link := digestLink(pub, reply, root)
	postDigest(e.fs, digest, link)
	e.openChannel(digest)
	e.settle(800 * time.Millisecond)
	e.clickAt(e.linkPoint(t, digest, link), time.Second)
	e.waitParentThread(t, "a click on the reply's link (thread_ts)", pub, root, reply)
	e.waitDrawn(t, "the root highlighted in the conversation beside the thread (highlightRoot)", 10*time.Second, "", pub, "",
		func(rows []messages.SenderView) bool { return lit(rows, root) })
}

// TestReplyPermalinkWithoutThreadOpensParentThread is Karim's link: a
// bot built it by hand, with no thread_ts. The reply isn't in the
// session yet (nothing opened its thread), so jumpToMessage asks
// messages.list for it, learns its thread_ts and opens the parent's
// thread at it; no frame draws the reply as a thread's root. clack.log
// says where the open came from, the ids as tags and no message text.
// Clack opened c/<ch>/t/<the reply's ts>: the reply alone, as the root.
func TestReplyPermalinkWithoutThreadOpensParentThread(t *testing.T) {
	e := threadHeaderEnv(t, false)
	pub, root, reply := fakeslack.ThreadPublicID, fakeslack.ThreadRootTS, fakeslack.ThreadReplyTS(0)
	digest := fakeslack.ThreadPrivateID
	link := digestLink(pub, reply, "")
	postDigest(e.fs, digest, link)
	e.openChannel(digest)
	e.settle(800 * time.Millisecond)
	if _, found := e.a.Core().S.Find(pub, reply); found {
		t.Fatalf("the reply is in the session before the click: the lookup this test is about wouldn't run")
	}
	logs := captureLog(t)
	calls := e.recordCalls("messages.list")
	e.clickAt(e.linkPoint(t, digest, link), time.Second)
	e.waitParentThread(t, "a click on the reply's link (no thread_ts)", pub, root, reply)
	// jumpToMessage:resolveThreadTs: the reply, once
	asked := calls.of("messages.list", "", "message_ids")
	var ids []struct {
		Channel    string   `json:"channel"`
		Timestamps []string `json:"timestamps"`
	}
	if len(asked) == 1 {
		_ = json.Unmarshal([]byte(strings.TrimPrefix(asked[0], "message_ids=")), &ids)
	}
	if len(ids) != 1 || ids[0].Channel != pub || !slices.Equal(ids[0].Timestamps, []string{reply}) {
		t.Errorf("messages.list asked %q, want one request for the reply %s of %s (jumpToMessage:resolveThreadTs)", asked, reply, pub)
	}
	e.waitDrawn(t, "the root highlighted in the conversation beside the thread (highlightRoot)", 10*time.Second, "", pub, "",
		func(rows []messages.SenderView) bool { return lit(rows, root) })

	// clack.log: the jump and the open, from the link, with tags only
	jumps, opens := logs.matching("ui: jumpToMessage: "), logs.matching("ui: thread opened: ")
	want := logTag(pub) + " " + logTag(reply) + " thread " + logTag(root)
	if len(jumps) == 0 || !strings.Contains(strings.Join(jumps, "\n"), want) {
		t.Errorf("clack.log has no jumpToMessage line for the reply in its thread (%q): %q", want, jumps)
	}
	if len(opens) != 1 || !strings.Contains(opens[0], logTag(pub)+" "+logTag(root)) ||
		!strings.Contains(opens[0], "permalink from ui/messages.(*richHandler).open ") { // the link's click (a mrkdwn link's OpenMrkdwnLink)
		t.Errorf("clack.log's thread opens: %q, want one, of the parent thread, from the message's link", opens)
	}
	noRawIDs(t, logs, pub, root, reply, digest)
	for _, line := range logs.all() {
		for _, text := range []string{"synthetic", "Docs are ready", "Ship it"} {
			if strings.Contains(line, text) {
				t.Errorf("clack.log line %q has message text %q in it", line, text)
			}
		}
	}
}

// TestThreadPaneNeverShowsReplyAsRoot: whatever hands a thread pane a
// reply's ts, the pane shows the reply's thread at the reply. A
// slack://channel link naming the reply as its thread_ts, with the
// reply not in the session, opens a pane that learns from
// conversations.replies (which answers a reply's ts with its thread)
// that its root is a reply, draws nothing of it and hands on to the
// parent's thread. A reply the session holds never gets a pane of its
// own (OpenThread). Clack drew the reply as the thread's root, alone.
func TestThreadPaneNeverShowsReplyAsRoot(t *testing.T) {
	pub, root := fakeslack.ThreadPublicID, fakeslack.ThreadRootTS
	t.Run("a deep link's thread_ts", func(t *testing.T) {
		e := threadHeaderEnv(t, false)
		reply := fakeslack.ThreadReplyTS(1)
		e.openChannel(fakeslack.ThreadPrivateID)
		e.settle(300 * time.Millisecond)
		e.a.OpenURL("slack://channel?team=" + fakeslack.TeamID + "&id=" + pub + "&thread_ts=" + reply)
		e.waitParentThread(t, "slack://channel?thread_ts=<a reply>", pub, root, reply)
		// the conversation highlights the thread's root, not the reply it
		// was asked to (a message it never holds)
		e.waitDrawn(t, "the root highlighted in the conversation beside the thread", 10*time.Second, "", pub, "",
			func(rows []messages.SenderView) bool { return lit(rows, root) })
		if cv := e.channelView(pub); cv != nil && cv.JumpPending() != "" {
			t.Errorf("the conversation still waits to jump to %s", cv.JumpPending())
		}
	})
	t.Run("a deep link's thread_ts, the reply in the session", func(t *testing.T) {
		e := threadHeaderEnv(t, false)
		reply := fakeslack.ThreadReplyTS(1)
		e.openChannel(pub)
		e.a.OpenThread(pub, root)
		e.waitDrawn(t, "the thread", 15*time.Second, "", pub, root, func(rows []messages.SenderView) bool { return threadDrawn(rows, root) })
		e.a.CloseSecondary()
		e.openChannel(fakeslack.ThreadPrivateID)
		e.settle(300 * time.Millisecond)
		logs := captureLog(t)
		e.a.OpenURL("slack://channel?team=" + fakeslack.TeamID + "&id=" + pub + "&thread_ts=" + reply)
		e.waitParentThread(t, "slack://channel?thread_ts=<a reply core holds>", pub, root, reply)
		e.waitDrawn(t, "the root highlighted in the conversation beside the thread", 10*time.Second, "", pub, "",
			func(rows []messages.SenderView) bool { return lit(rows, root) })
		if cv := e.channelView(pub); cv != nil && cv.JumpPending() != "" {
			t.Errorf("the conversation still waits to jump to %s", cv.JumpPending())
		}
		if c := e.a.convos[pub+"/"+reply]; c != nil {
			t.Errorf("a thread pane was made for the reply %s", reply)
		}
		if got := logs.matching("ui: jumpToMessage: its thread_ts " + logTag(reply) + " is a reply in " + logTag(root)); len(got) != 1 {
			t.Errorf("clack.log's guard lines %q, want one for the reply", logs.matching("ui: "))
		}
	})
	t.Run("a reply the session holds", func(t *testing.T) {
		e := threadHeaderEnv(t, false)
		reply := fakeslack.ThreadReplyTS(0)
		e.openChannel(pub)
		e.a.OpenThread(pub, root)
		e.until("the thread loaded", 15*time.Second, func() bool {
			tv := e.threadView(pub, root)
			return tv != nil && len(tv.Senders()) == 3
		})
		e.a.CloseSecondary()
		e.frame()
		e.a.OpenThread(pub, reply) // a caller with only the reply
		if s := e.a.secondary; s.kind != secThread || s.ts != root || s.at != reply {
			t.Errorf("OpenThread with a reply's ts: %s; want its thread at it", e.openState())
		}
		e.frame() // a pane mounts as it's laid out
		if c := e.a.convos[pub+"/"+reply]; c != nil {
			t.Errorf("OpenThread made a thread pane for the reply %s", reply)
		}
		e.waitParentThread(t, "OpenThread(<a reply>)", pub, root, reply)
	})
}

// TestDeepLinkToReplyOpensParentThread: slack://channel?id=…&message=…
// is handleParsedDeepLink's jumpToMessage({channelId, ts: message}), so a
// reply's message opens its parent's thread at it (messages.list says
// which). Clack opened the conversation and ignored the message.
func TestDeepLinkToReplyOpensParentThread(t *testing.T) {
	e := threadHeaderEnv(t, false)
	pub, root, reply := fakeslack.ThreadPublicID, fakeslack.ThreadRootTS, fakeslack.ThreadReplyTS(1)
	e.openChannel(fakeslack.ThreadPrivateID)
	e.settle(300 * time.Millisecond)
	e.a.OpenURL("slack://channel?team=" + fakeslack.TeamID + "&id=" + pub + "&message=" + reply)
	e.waitParentThread(t, "slack://channel?message=<a reply>", pub, root, reply)
}

// TestFollowedThreadToastOpensParentThread: the server's
// desktop_notification for a reply in a followed thread, as the
// Windows toast's launch arguments carry it back (messageId the reply,
// threadTimestamp the root), opens the parent's thread at the reply,
// highlighted, and clack.log says a notification's click did it.
func TestFollowedThreadToastOpensParentThread(t *testing.T) {
	e := threadHeaderEnv(t, false)
	a := e.a
	pub, root, reply := fakeslack.ThreadPublicID, fakeslack.ThreadRootTS, fakeslack.ThreadReplyTS(1)
	a.Navigate("c/" + fakeslack.ThreadPrivateID)
	e.settle(300 * time.Millisecond)
	storeTeam(a.Core()) // the toast's teamId
	rec := &noteRec{}
	a.notify = rec
	huddleui.PlayHook = func(string) {} // the message sound: no audio device
	t.Cleanup(func() { huddleui.PlayHook = nil })
	logs := captureLog(t)
	// the server's event for the reply, as the socket sends it (msg, no ts),
	// after the reply's own message (the notifications' maxTs took it:
	// store/notifications_maxts.go, reason 19)
	a.Core().S.NoteAdded(reply)
	raw, _ := json.Marshal(map[string]any{"type": "desktop_notification", "channel": pub, "msg": reply, "thread_ts": root,
		"content": "Robin Example: synthetic", "title": "Thread in #th-launch-notes"})
	a.data.desktopNotification(a, core.Event{Type: "desktop_notification", Channel: pub, Raw: raw})
	n := rec.wait(t, a, 1)
	if n.Title != "New message in #th-launch-notes" {
		t.Errorf("the toast's title %q, want Slack's \"New message in #th-launch-notes\"", n.Title)
	}
	click(t, a, n, "toast", 0) // the toast's launch arguments, parsed back
	e.waitParentThread(t, "a click on a followed thread's toast", pub, root, reply)
	clicks := logs.matching("notify: clicked a notification: ")
	if len(clicks) != 1 || !strings.Contains(clicks[0], logTag(pub)+" "+logTag(reply)+" thread "+logTag(root)) {
		t.Errorf("clack.log's notification clicks: %q, want the reply in its thread", clicks)
	}
	if opens := logs.matching("ui: thread opened: "); len(opens) != 1 || !strings.Contains(opens[0], "a notification's click") {
		t.Errorf("clack.log's thread opens: %q, want one, from the notification's click", opens)
	}
}

// TestReplyPermalinkSplitClickOpensInSplit: the split modifier click
// (⌘⌥, Ctrl+Alt) on a reply's link without thread_ts opens the parent's
// thread in the split view once messages.list answered; the lookup
// doesn't lose the click's container. Clack's split view showed the
// reply as the thread's root.
func TestReplyPermalinkSplitClickOpensInSplit(t *testing.T) {
	e := threadHeaderEnv(t, false)
	pub, root, reply := fakeslack.ThreadPublicID, fakeslack.ThreadRootTS, fakeslack.ThreadReplyTS(1)
	digest := fakeslack.ThreadPrivateID
	link := digestLink(pub, reply, "")
	postDigest(e.fs, digest, link)
	e.openChannel(digest)
	e.settle(800 * time.Millisecond)
	p := e.linkPoint(t, digest, link)
	pt := f32.Pt(float32(p.X), float32(p.Y))
	mods := shortcut.Mod() | key.ModAlt
	e.r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt, Time: time.Second},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt, Modifiers: mods, Time: time.Second + time.Millisecond},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt, Modifiers: mods, Time: time.Second + 2*time.Millisecond},
	)
	want := Route("c/" + pub + "/t/" + root)
	deadline := time.Now().Add(20 * time.Second)
	for e.a.splitTop() != want {
		if r := e.a.splitTop(); r == Route("c/"+pub+"/t/"+reply) {
			t.Fatalf("the split view shows the reply as a thread's root (%q)", r)
		}
		if rows := e.paneRows(paneSplit, pub, reply); len(rows) > 0 {
			t.Fatalf("the split view drew the reply as a thread's root: %s", drawnState(rows))
		}
		if time.Now().After(deadline) {
			t.Fatalf("the split click on the reply's link: split view %q, %s; want the parent thread %q", e.a.splitTop(), e.openState(), want)
		}
		e.frame()
		time.Sleep(time.Millisecond)
	}
	if s := e.a.secondary; s.kind == secThread {
		t.Errorf("the split click opened a thread in the secondary pane too: %s", e.openState())
	}
	e.waitDrawn(t, "the split view's thread at the reply", 10*time.Second, paneSplit, pub, root, func(rows []messages.SenderView) bool {
		return threadDrawn(rows, root) && lit(rows, reply)
	})
	if rows := e.paneRows(paneSplit, pub, reply); len(rows) > 0 {
		t.Errorf("the split view drew the reply as a thread's root: %s", drawnState(rows))
	}
}

// Where an opened thread shows, as Slack's code puts it (Karim, #clack
// 2026-11-22, Windows α.140, against Taut: "opening a thread makes it
// appear at the top, intended? maybe not"). Three things could go to the
// top; Slack's rules (build 02bccc7a986523e4):
//
//   - The channel: the reply bar's openThread (client-boot-shared r0Yq)
//     is navigate(toThread({channelId, threadTs})) and setFocusInput, with
//     no highlightRoot, and the toolbar's Reply (0yz+, the comment thunk)
//     is the same: the conversation beside the pane isn't moved. Its list
//     narrows; AnchorLayout.setHeight (dxC+) keeps the row on its anchor
//     line where it was, and with one-line rows every row stays put.
//   - The Threads view: the threads keep the order their load gave them
//     (ThreadsView, client-threads-view 9Ra5); only a new reply or a
//     follow puts a thread on top, at the next refresh. Opening one, and
//     the pane marking it read, moves nothing.
//   - The thread pane: getThreadStartPosition (boot-shared 4M8N) over
//     getThreadStartTs (client-boot 7Kqu): a followed thread starts at
//     its first unread reply 100px under the list's top, or at the reply
//     it was read to (100px too, which for a thread read to its newest
//     reply is its end: bracketScrollTop); a thread the viewer doesn't
//     follow starts at its root, at the top. The thread list (Twp/)
//     anchors there as it mounts (FlexpaneLoading is an overlay over it),
//     so the first frame that draws the thread draws it there.
//
// A notification's click is jumpToMessage: toThread with replyTs and
// highlightRoot, which does move the conversation, to the root on its
// anchor line (64px), and starts the thread at the reply 100px down, both
// highlighted. Search results and links take the same jump; Activity opens
// the thread beside its own list.
//
// fakeslack's #open-top (Size.ThreadOpen): 160 one-line messages, threads
// of 80 one-line replies served a page of 28 at a time, followed and read,
// unread past the first page, unread on it, or not followed.

// openTopEnv opens #open-top at its newest messages in a focused window,
// with the inspect tool, which finds the reply bar and the toolbar's
// Reply where they are drawn.
func openTopEnv(t *testing.T) *rfEnv {
	t.Helper()
	t.Setenv("CLACK_INSPECT", "1")
	sz := fakeslack.Small
	sz.ThreadOpen = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	x := &rfEnv{t: t, ch: fakeslack.ThreadOpenChannel, clk: time.Second}
	x.perfEnv = startEnv(t, fs, t.TempDir())
	t.Cleanup(func() {
		if x.a.data != nil {
			x.a.data.stopTaut()
		}
	})
	if x.a.insp == nil {
		t.Fatal("CLACK_INSPECT=1 but the window has no inspect tool")
	}
	x.a.focused = true // App.Run: the first ConfigEvent of a shown window
	x.waitReady()
	x.openChannel(x.ch)
	x.until("the channel's newest message", 20*time.Second, func() bool {
		_, ok := x.row(fakeslack.ThreadOpenNewest)
		return ok
	})
	x.settle(500 * time.Millisecond)
	return x
}

// otLabel names a fixture message for a failure: root, r<n> for reply n
// of the open thread, m<n> for the channel's message n.
func (x *rfEnv) otLabel(ts string) string {
	if ts != "" && ts == x.root {
		return "root"
	}
	if x.root != "" {
		for i := 0; i < fakeslack.ThreadOpenReplies; i++ {
			if fakeslack.ThreadOpenReply(x.root, i) == ts {
				return fmt.Sprintf("r%d", i+1)
			}
		}
	}
	for i := 0; i < fakeslack.ThreadOpenMsgs; i++ {
		if fakeslack.ThreadOpenMsg(i) == ts {
			return fmt.Sprintf("m%d", i+1)
		}
	}
	return ts
}

// rowTops is where a list draws the message rows it shows: each row's
// top under the list's top.
func rowTops(rects []messages.RowRect, list image.Rectangle) map[string]int {
	out := map[string]int{}
	for _, r := range rects {
		if r.R.Overlaps(list) {
			out[r.TS] = r.R.Min.Y - list.Min.Y
		}
	}
	return out
}

func (x *rfEnv) channelTops() map[string]int {
	cv := x.cv()
	if cv == nil {
		return nil
	}
	return rowTops(cv.RowRects(), cv.ListRect())
}

func (x *rfEnv) paneTops() map[string]int {
	tv := x.threadView(x.ch, x.root)
	if tv == nil {
		return nil
	}
	return rowTops(tv.RowRects(), tv.ListRect())
}

// drawnTops lists tops for a failure, top first.
func (x *rfEnv) drawnTops(m map[string]int) string {
	type row struct {
		ts string
		y  int
	}
	var rs []row
	for ts, y := range m {
		rs = append(rs, row{ts, y})
	}
	slices.SortFunc(rs, func(a, b row) int { return a.y - b.y })
	var b strings.Builder
	for i, r := range rs {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%s@%d", x.otLabel(r.ts), r.y)
	}
	return b.String()
}

// wheelTo scrolls the channel with the wheel until row ts has its top in
// the upper middle of the list, and lets the list come to rest.
func (x *rfEnv) wheelTo(ts string) {
	x.t.Helper()
	dl := time.Now().Add(60 * time.Second)
	for {
		list := x.cv().ListRect()
		h := list.Dy()
		if r, ok := x.row(ts); ok {
			top := r.Min.Y - list.Min.Y
			if top >= h/4 && top <= h/2 {
				break
			}
			x.scroll(x.listPoint(), float32(top-h/3))
		} else {
			x.scroll(x.listPoint(), -float32(h/2))
		}
		if time.Now().After(dl) {
			x.t.Fatalf("the wheel never brought %s to the middle of the channel's list (%s)", x.otLabel(ts), x.drawnTops(x.channelTops()))
		}
		x.settle(400 * time.Millisecond)
	}
	x.settle(700 * time.Millisecond)
	if _, ok := x.row(ts); !ok {
		x.t.Fatalf("%s left the channel's list after the wheel stopped (%s)", x.otLabel(ts), x.drawnTops(x.channelTops()))
	}
}

// otStart is where Slack starts the pane: row key with its top y px under
// the list's top, or with end the list at its end, the newest reply on
// screen and the root not.
type otStart struct {
	key string
	y   int
	end bool
}

// startMiss says how a frame's rows miss want ("" when they don't).
func (x *rfEnv) startMiss(got map[string]int, want otStart) string {
	if want.end {
		if _, ok := got[fakeslack.ThreadOpenReply(x.root, fakeslack.ThreadOpenReplies-1)]; !ok {
			return "without its newest reply: Slack starts a thread read to its newest reply there, at its end"
		}
		if _, ok := got[x.root]; ok {
			return "with its root"
		}
		return ""
	}
	y, ok := got[want.key]
	if !ok {
		return fmt.Sprintf("without %s, where Slack starts it (%dpx under the top)", x.otLabel(want.key), want.y)
	}
	if y != want.y {
		return fmt.Sprintf("%s %dpx under the top; Slack starts it at %dpx", x.otLabel(want.key), y, want.y)
	}
	return ""
}

// paneStart runs frames until the pane draws the open thread, and fails
// unless the first frame that draws it, and every frame for hold after,
// draws it where Slack starts it.
func (x *rfEnv) paneStart(what string, want otStart, hold time.Duration) {
	x.t.Helper()
	dl := time.Now().Add(20 * time.Second)
	var since time.Time
	for {
		x.frame()
		s := x.a.secondary
		got := x.paneTops()
		if s.kind == secThread && !s.hidden && s.channel == x.ch && s.ts == x.root && len(got) > 0 {
			if miss := x.startMiss(got, want); miss != "" {
				if since.IsZero() {
					x.t.Fatalf("%s: the first frame that drew the thread drew it %s (%s)", what, miss, x.drawnTops(got))
				}
				x.t.Fatalf("%s: %v after the pane drew its start it drew the thread %s (%s)", what, time.Since(since).Round(time.Millisecond), miss, x.drawnTops(got))
			}
			if since.IsZero() {
				since = time.Now()
			}
			if time.Since(since) >= hold {
				return
			}
		} else if !since.IsZero() {
			x.t.Fatalf("%s: the pane stopped drawing the thread (%s/%s, %d rows)", what, s.channel, s.ts, len(got))
		}
		if time.Now().After(dl) {
			x.t.Fatalf("%s: the pane never drew the thread (%s/%s)", what, s.channel, s.ts)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// sameChannel fails unless the channel draws every row it drew before
// (before: channelTops) where it drew it.
func (x *rfEnv) sameChannel(what string, before map[string]int) {
	x.t.Helper()
	after := x.channelTops()
	var moved []string
	for ts, y := range before {
		if ay, ok := after[ts]; !ok || ay != y {
			moved = append(moved, fmt.Sprintf("%s %d→%d (drawn %v)", x.otLabel(ts), y, ay, ok))
		}
	}
	if len(moved) > 0 {
		slices.Sort(moved)
		x.t.Errorf("%s: the channel moved as the thread opened (%s); Slack leaves it where it was. Before: %s; after: %s",
			what, strings.Join(moved, ", "), x.drawnTops(before), x.drawnTops(after))
	}
}

// atPaneEnd fails unless the pane's list is at its end: scrolling it to
// the bottom moves nothing.
func (x *rfEnv) atPaneEnd(what string) {
	x.t.Helper()
	tv := x.threadView(x.ch, x.root)
	b0, ok := tv.NewestRowBottom()
	if !ok {
		x.t.Fatalf("%s: the newest reply isn't on screen", what)
	}
	tv.ScrollToBottom()
	x.settle(300 * time.Millisecond)
	if b1, ok := tv.NewestRowBottom(); !ok || b1 != b0 {
		x.t.Errorf("%s: the pane wasn't at its end: scrolled to the bottom, the newest reply's bottom went from y %d to %d (%v)", what, b0, b1, ok)
	}
}

// TestThreadsAuditOpenLikeSlack opens each kind of thread the way the
// viewer does, from the channel scrolled to it: the pane starts where
// Slack's does and the channel stays where it was.
func TestThreadsAuditOpenLikeSlack(t *testing.T) {
	for _, tc := range []struct {
		name    string
		root    string
		toolbar bool // the toolbar's Reply, not the reply bar
		reply   int  // the reply Slack starts at, 100px under the top (0: the root at the top)
		end     bool // Slack starts at the newest reply, which shows the end
	}{
		{"followed and read: its end", fakeslack.ThreadOpenRead, false, 0, true},
		{"unread past the first page: reply 51", fakeslack.ThreadOpenUnread, false, 51, false},
		{"unread on the first page: reply 11", fakeslack.ThreadOpenEarly, false, 11, false},
		{"not followed: its root", fakeslack.ThreadOpenFresh, false, 0, false},
		{"toolbar Reply, unread: reply 51", fakeslack.ThreadOpenUnread, true, 51, false},
		{"the channel at its end, followed and read", fakeslack.ThreadOpenNewest, false, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := openTopEnv(t)
			x.root = tc.root
			want := otStart{key: tc.root}
			switch {
			case tc.end:
				want = otStart{end: true}
			case tc.reply > 0:
				want = otStart{key: fakeslack.ThreadOpenReply(tc.root, tc.reply-1), y: x.px(100)} // startOffset 100
			}
			if tc.root != fakeslack.ThreadOpenNewest {
				x.wheelTo(tc.root)
			}
			before := x.channelTops()
			if _, ok := before[tc.root]; !ok {
				t.Fatalf("the root isn't on screen (%s)", x.drawnTops(before))
			}
			if tc.toolbar {
				x.click(x.toolbarReply(tc.root))
			} else {
				x.click(x.replyBar())
			}
			x.paneStart("opened", want, 1500*time.Millisecond)
			x.sameChannel("opened", before)
			if want.end {
				x.atPaneEnd("opened")
			}
		})
	}
}

func TestThreadsAuditThreadOpen(t *testing.T) {
	t.Run("OpenKeepsThreadsOrder", testThreadsAuditOpenKeepsThreadsOrder)
	t.Run("OpenFromToast", testThreadsAuditOpenFromToast)
	t.Run("OpenAgainAfterAnother", testThreadsAuditOpenAgainAfterAnother)
	t.Run("OpenAgainAfterJump", testThreadsAuditOpenAgainAfterJump)
	t.Run("JumpFlashAfterSwitch", testThreadsAuditJumpFlashAfterSwitch)
}

// testThreadsAuditOpenKeepsThreadsOrder: the Threads view lists its
// threads as Slack's client sorts a load, whatever getView's order
// (processThreads, boot-shared zoZ+, and ThreadsView's sortThreads, 8orQ:
// unread threads first, then each group newest activity first), and a
// thread opened beside it, and marked read by the pane, keeps its place,
// the list scrolled where it was.
func testThreadsAuditOpenKeepsThreadsOrder(t *testing.T) {
	x := openTopEnv(t)
	x.root = fakeslack.ThreadOpenUnread
	view := func() *views.Threads {
		v, _ := x.a.views[Route("threads")].(*views.Threads)
		return v
	}
	key := func(root string) string { return x.ch + "/" + root }
	label := func(keys []string) string {
		var out []string
		for _, k := range keys {
			_, ts, _ := strings.Cut(k, "/")
			out = append(out, x.otLabel(ts))
		}
		return strings.Join(out, " ")
	}
	// getView answers newest reply first (Newest, Early, Unread, Read);
	// Early and Unread have unread replies
	want := []string{key(fakeslack.ThreadOpenEarly), key(fakeslack.ThreadOpenUnread), key(fakeslack.ThreadOpenNewest), key(fakeslack.ThreadOpenRead)}
	x.a.Navigate("threads")
	x.until("the Threads view's threads", 20*time.Second, func() bool {
		v := view()
		if v == nil || !v.Settled() {
			return false
		}
		keys, _, _ := v.Listed()
		return len(keys) == len(want)
	})
	x.settle(time.Second) // the view marks what it shows read 350 ms on (markVisible)
	keys, first, off := view().Listed()
	if !slices.Equal(keys, want) {
		t.Fatalf("the Threads view lists %s; Slack's sortThreads gives %s", label(keys), label(want))
	}
	// the view's Right arrow on the thread (onArrowKeyRight: openThread);
	// the view may have marked it read already, where it shows its newest
	// reply
	x.a.OpenThread(x.ch, x.root)
	x.until("the thread beside the Threads view", 20*time.Second, func() bool {
		s := x.a.secondary
		return s.kind == secThread && !s.hidden && s.ts == x.root && len(x.paneTops()) > 0
	})
	x.until("the thread marked read", 10*time.Second, func() bool {
		for _, m := range x.fs.ThreadOpenMarks() {
			if m.ThreadTS == x.root {
				return true
			}
		}
		return false
	})
	x.settle(2 * time.Second)
	keys2, first2, off2 := view().Listed()
	if !slices.Equal(keys2, keys) {
		t.Errorf("opening %s moved it in the Threads view: %s, before %s; Slack keeps the order", label([]string{key(x.root)}), label(keys2), label(keys))
	}
	if first2 != first || off2 != off {
		t.Errorf("opening a thread scrolled the Threads view from item %d +%dpx to item %d +%dpx; Slack leaves it", first, off, first2, off2)
	}
}

// testThreadsAuditOpenFromToast: a reply's notification clicked from
// another conversation (toThread with replyTs and highlightRoot): the
// conversation at the root on its anchor line, the thread at the reply
// 100px down (it is past the last read), both highlighted.
func testThreadsAuditOpenFromToast(t *testing.T) {
	x := openTopEnv(t)
	a := x.a
	x.root = fakeslack.ThreadOpenUnread
	reply := fakeslack.ThreadOpenReply(x.root, 59)
	other := x.fs.ChannelIDs()[1]
	a.Navigate("c/" + other)
	x.until("the other conversation", 10*time.Second, func() bool { return a.router.Current() == Route("c/"+other) })
	x.settle(300 * time.Millisecond)
	fc := newFakeCenter()
	a.notify = newMacNotifier(fc)
	n := a.messageNote(x.ch, reply, x.root)
	n.Title, n.Body = "New reply in #open-top", "Reply 60"
	_ = a.notify.(noteNotifier).NotifyNote(n)
	u := fc.waitShown(t, a, 1)
	fc.respond(a, desktop.UserNotificationEvent{ID: u.ID, Kind: "click", Index: -1})
	x.paneStart("the reply's notification", otStart{key: reply, y: x.px(100)}, 1500*time.Millisecond)
	x.until("the reply and the root placed and highlighted", 10*time.Second, func() bool {
		tv, cv := x.threadView(x.ch, x.root), x.channelView(x.ch)
		return tv != nil && cv != nil && tv.JumpPending() == "" && tv.Highlighted() == reply && cv.JumpPending() == "" && cv.Highlighted() == x.root
	})
	if y, ok := x.channelTops()[x.root]; !ok || y != x.anchorLine() {
		t.Errorf("the conversation drew the root %v at %dpx; Slack's highlightRoot puts it on the anchor line, %dpx (%s)", ok, y, x.anchorLine(), x.drawnTops(x.channelTops()))
	}
}

// testThreadsAuditOpenAgainAfterAnother: a thread opened, scrolled to its
// top, then another thread opened in the pane and the first opened again
// from its reply bar. Slack's thread list is keyed by its thread (the
// list's key in ThreadsFlexpane.renderMessageList), so the first thread's
// list mounts afresh and starts at getThreadStartPosition again: a thread
// switch saves no scrollmark (componentDidUpdate only clears the new
// thread's; maybeSaveThreadScrollmarks runs as the pane unmounts). The
// thread was marked read as it showed, to the newest reply it held, so the
// new list starts at that reply (bracketed at the end of what it holds):
// the first frame shows it, and no frame the root. Then the page past it
// lands with the thread's end, and the reply box's row comes below the
// replies, in the list: the reply stays drawn where it was (setKeys keeps
// the rows), never under the box.
func testThreadsAuditOpenAgainAfterAnother(t *testing.T) {
	x := openTopEnv(t)
	x.root = fakeslack.ThreadOpenUnread
	x.wheelTo(x.root)
	x.click(x.replyBar())
	x.paneStart("first open", otStart{key: fakeslack.ThreadOpenReply(x.root, 50), y: x.px(100)}, 500*time.Millisecond)
	x.until("the pane marking the thread read", 10*time.Second, func() bool {
		for _, m := range x.fs.ThreadOpenMarks() {
			if m.ThreadTS == x.root {
				return true
			}
		}
		return false
	})
	// the reader scrolls the pane up to the root
	tv := x.threadView(x.ch, x.root)
	pane := tv.ListRect()
	at := image.Pt((pane.Min.X+pane.Max.X)/2, (pane.Min.Y+pane.Max.Y)/2)
	x.until("the pane scrolled up to the root", 60*time.Second, func() bool {
		if y, ok := x.paneTops()[x.root]; ok && y >= 0 {
			return true
		}
		x.scroll(at, -float32(pane.Dy()))
		x.settle(300 * time.Millisecond)
		return false
	})
	x.settle(500 * time.Millisecond)
	first := x.root
	// another thread in the pane
	x.root = fakeslack.ThreadOpenEarly
	x.a.OpenThread(x.ch, x.root)
	x.paneStart("the other thread", otStart{key: fakeslack.ThreadOpenReply(x.root, 10), y: x.px(100)}, 500*time.Millisecond)
	// the first again, from its reply bar
	x.root = first
	read := ""
	for _, m := range x.fs.ThreadOpenMarks() {
		if m.ThreadTS == x.root {
			read = m.TS // the reply the pane marked it read to
		}
	}
	x.click(x.replyBar())
	dl := time.Now().Add(20 * time.Second)
	var since, ended time.Time // the first frame that drew the thread; the first with its end in
	for {
		x.frame()
		got := x.paneTops()
		if s := x.a.secondary; s.kind == secThread && s.ts == x.root && len(got) > 0 {
			if _, ok := got[x.root]; ok {
				t.Fatalf("opened again after another thread, the pane drew the thread from its root (%s); Slack's list mounts afresh at the reply it was read to", x.drawnTops(got))
			}
			if _, ok := got[read]; !ok {
				when := "the first frame that drew the thread"
				if !since.IsZero() {
					when = fmt.Sprintf("%v after the first frame, the end in %v", time.Since(since).Round(time.Millisecond), !ended.IsZero())
				}
				t.Fatalf("opened again after another thread, %s drew it without %s, the reply it was read to, where Slack's new list starts and keeps it (%s)", when, x.otLabel(read), x.drawnTops(got))
			}
			if since.IsZero() {
				since = time.Now()
			}
			if tv := x.threadView(x.ch, x.root); ended.IsZero() && tv != nil && !tv.HidesComposer() {
				ended = time.Now() // the page past the slice brought the thread's end, and its reply box
			}
			if !ended.IsZero() && time.Since(ended) >= time.Second {
				return
			}
		}
		if time.Now().After(dl) {
			t.Fatalf("opened again after another thread, the pane never drew the thread with its end in (%s)", x.drawnTops(got))
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// toastAt clicks a reply's notification for x.root's thread (a fake
// Notification Center, notify_mac.go) from another conversation:
// jumpToMessage, toThread with the reply and highlightRoot. From the
// thread's own conversation the nested secondary view's jump highlights
// nothing (openThreadAt's flash rule), so the click comes from another.
func (x *rfEnv) toastAt(reply string) {
	x.t.Helper()
	a := x.a
	other := x.fs.ChannelIDs()[1]
	a.Navigate("c/" + other)
	x.until("the other conversation", 10*time.Second, func() bool { return a.router.Current() == Route("c/"+other) })
	x.settle(300 * time.Millisecond)
	fc := newFakeCenter()
	a.notify = newMacNotifier(fc)
	n := a.messageNote(x.ch, reply, x.root)
	n.Title, n.Body = "New reply in #open-top", "A reply"
	_ = a.notify.(noteNotifier).NotifyNote(n)
	u := fc.waitShown(x.t, a, 1)
	fc.respond(a, desktop.UserNotificationEvent{ID: u.ID, Kind: "click", Index: -1})
}

// testThreadsAuditOpenAgainAfterJump: a reply's notification opens a
// followed thread at the reply (Slack's jumpToThreadReply sets the thread
// metadata's startTs and highlightTs to it), and the pane reads the thread
// to its end; another thread opens in the pane, then the first again from
// its reply bar (toThread with no highlightTs: jumpToThreadReply sets
// nothing). The metadata's startTs is still the reply, which only the
// pane's unmount clears (clearStartTs), so the new list starts at the
// reply, not at the read position. getThreadStartPosition gives it no
// offset: it isn't past pendingBoundaryLastRead (no initialLastRead now,
// the thread read), so it is at the top; its flash ended with the first
// list (MessageBackground's unmount clears the highlight).
func testThreadsAuditOpenAgainAfterJump(t *testing.T) {
	x := openTopEnv(t)
	x.root = fakeslack.ThreadOpenUnread
	reply := fakeslack.ThreadOpenReply(x.root, 59) // reply 60, past the last read (50)
	x.toastAt(reply)
	x.paneStart("the reply's notification", otStart{key: reply, y: x.px(100)}, 500*time.Millisecond)
	last := fakeslack.ThreadOpenReply(x.root, fakeslack.ThreadOpenReplies-1)
	x.until("the thread marked read to its end", 10*time.Second, func() bool {
		for _, m := range x.fs.ThreadOpenMarks() {
			if m.ThreadTS == x.root && m.TS == last {
				return true // the slice around the reply reaches the end
			}
		}
		return false
	})
	x.until("the reply's flash over", 10*time.Second, func() bool {
		tv := x.threadView(x.ch, x.root)
		return tv != nil && tv.Highlighted() == ""
	})
	first := x.root
	x.root = fakeslack.ThreadOpenEarly
	x.a.OpenThread(x.ch, x.root)
	x.paneStart("the other thread", otStart{key: fakeslack.ThreadOpenReply(x.root, 10), y: x.px(100)}, 500*time.Millisecond)
	x.root = first
	x.click(x.replyBar())
	x.paneStart("opened again from its reply bar", otStart{key: reply, y: 0}, 1500*time.Millisecond)
	if h := x.threadView(x.ch, x.root).Highlighted(); h != "" {
		t.Errorf("opened again, the pane flashes %s; the reply's flash ended with the first list", x.otLabel(h))
	}
}

// testThreadsAuditJumpFlashAfterSwitch: a reply's notification opens a
// thread at the reply, and another thread opens in the pane before the
// reply could be placed (its replies' reads held); then the first again
// from its reply bar. No row drew the reply, so nothing cleared the thread
// metadata's highlightTs, and the new list's row for it flashes from the
// start (MessageBackground's componentDidMount): the reply highlighted as
// the pane draws it, more than the flash's 3 s after the jump.
func testThreadsAuditJumpFlashAfterSwitch(t *testing.T) {
	x := openTopEnv(t)
	x.root = fakeslack.ThreadOpenUnread
	reply := fakeslack.ThreadOpenReply(x.root, 59)
	// the reads around the reply wait (a poll's read may come first: the
	// next three wait)
	x.fs.SetFault("conversations.replies", fakeslack.Fault{Delay: 4 * time.Second, Times: 3})
	t.Cleanup(func() { x.fs.SetFault("conversations.replies", fakeslack.Fault{}) })
	x.toastAt(reply)
	jumped := time.Now()
	x.until("the pane at the reply, loading", 10*time.Second, func() bool {
		s := x.a.secondary
		tv := x.threadView(x.ch, x.root)
		return s.kind == secThread && s.ts == x.root && tv != nil && tv.JumpPending() == reply
	})
	x.frame()
	if got := x.paneTops(); len(got) > 0 {
		t.Fatalf("the pane drew the thread while its reads were held (%s)", x.drawnTops(got))
	}
	first := x.root
	x.root = fakeslack.ThreadOpenEarly
	x.a.OpenThread(x.ch, x.root)
	x.paneStart("the other thread", otStart{key: fakeslack.ThreadOpenReply(x.root, 10), y: x.px(100)}, 500*time.Millisecond)
	// past the flash's 3 s and the held reads' 4 s
	for time.Since(jumped) < 5*time.Second {
		x.settle(200 * time.Millisecond)
	}
	x.root = first
	x.click(x.replyBar())
	x.paneStart("opened again from its reply bar", otStart{key: reply, y: x.px(100)}, 300*time.Millisecond)
	if h := x.threadView(x.ch, x.root).Highlighted(); h != reply {
		t.Fatalf("opened again, the reply no row drew before flashes %q, want %s from the start as the new list draws it", h, x.otLabel(reply))
	}
	x.settle(time.Second)
	if h := x.threadView(x.ch, x.root).Highlighted(); h != reply {
		t.Errorf("a second on, the reply's flash is over (%q): it ran from the jump, not from its row's mount", h)
	}
}

// The rest of Slack's jumpToMessage and openPermalink (boot-shared wc0P,
// 0S61, build 2c0d02ca130f) beyond a reply's link (thread_open_root_test.go):
//
//   - a link to a thread's parent opens its thread (BaseMrkdwnLink's
//     openThreadForRootMessage), but in a DM with a bot the conversation
//     at it; a message_mention pill opens the thread its thread_ts names;
//   - a link to an old message loads the window around it once (Slack's
//     message pane opened at startTs: two conversations.history calls),
//     never a walk back from the newest page;
//   - in the split view a link's jump goes on the view's back stack and
//     starts the thread at the reply, highlighted;
//   - a route naming a reply as its thread leaves no history entry, and a
//     pane opened with a reply's ts fetches the thread once;
//   - links with only a thread (and message=latest) take toThread, a
//     slack:// link in a message goes to handleDeepLink, a link into
//     another workspace opens in the browser;
//   - clack.log tags every id a navigation writes.
//
// The checks read what was drawn: the rows a pane laid out in the last
// frame and the jump highlight each painted (messages.SenderView), the
// split view's through its own pane. Synthetic fakeslack fixtures;
// nothing talks to Slack.

// paneRows is what a pane drew in the last frame: the rows of thread
// ch/ts (ts "": of conversation ch), in the main window (pane "") or the
// split view (paneSplit).
func (e *perfEnv) paneRows(pane, ch, ts string) []messages.SenderView {
	var rows []messages.SenderView
	e.a.inPane(pane, func() {
		c := e.a.convos[ch+"/"+ts]
		if c == nil {
			return
		}
		if l, ok := c.list.(interface{ Senders() []messages.SenderView }); ok {
			rows = l.Senders()
		}
	})
	return rows
}

// drawnState lists rows for a failure, "*" after a row that drew the
// jump highlight.
func drawnState(rows []messages.SenderView) string {
	var b strings.Builder
	for i, r := range rows {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(r.TS)
		if r.Highlight > 0 {
			b.WriteByte('*')
		}
	}
	return "[" + b.String() + "]"
}

// lit reports that row ts drew the jump highlight
// (c-message_kit__background--highlight).
func lit(rows []messages.SenderView, ts string) bool {
	for _, r := range rows {
		if r.TS == ts && r.Highlight > 0 {
			return true
		}
	}
	return false
}

// threadDrawn reports a pane that drew a fixture thread whole, from its
// root: the root, then its two replies.
func threadDrawn(rows []messages.SenderView, root string) bool {
	return len(rows) == 3 && rows[0].TS == root
}

// waitDrawn runs frames until cond holds for what the pane drew, and
// fails with those rows, the route and the panes after d.
func (e *perfEnv) waitDrawn(t *testing.T, what string, d time.Duration, pane, ch, ts string, cond func([]messages.SenderView) bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		rows := e.paneRows(pane, ch, ts)
		if cond(rows) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %s/%s drew %s; %s, split view %q", what, ch, ts, drawnState(rows), e.openState(), e.a.splitTop())
		}
		e.frame()
		time.Sleep(time.Millisecond)
	}
}

// linkPointIn is linkPoint for a conversation in pane (paneSplit: the
// split view's).
func (e *perfEnv) linkPointIn(t *testing.T, pane, ch, url string) image.Point {
	t.Helper()
	var r image.Rectangle
	e.until("the link to "+url, 15*time.Second, func() bool {
		found := false
		e.a.inPane(pane, func() {
			for _, lr := range e.mcLinks(ch, "") {
				if lr.Kind == richview.HitLink && lr.URL == url {
					r, found = lr.R, true
					return
				}
			}
		})
		return found
	})
	return image.Pt(r.Min.X+r.Dx()/2, r.Min.Y+r.Dy()/2)
}

// apiCalls is what the fake was asked, per method (recordCalls).
type apiCalls struct {
	mu    sync.Mutex
	forms map[string][]url.Values
}

// recordCalls records the params of every call to methods from now on;
// the calls get the fake's answers as before.
func (e *perfEnv) recordCalls(methods ...string) *apiCalls { return e.recordCallsThen(nil, methods...) }

// recordCallsThen is recordCalls running next after it records (the
// fake has one hook: a test's own, set before recordCalls, was replaced,
// and the newer pages TestJumpWindowLastPageStaysPut held "a moment late"
// came back at once: they landed before the test read where the reader
// was, in flakes-1122d's push ci 45079268143, and the late names
// after them moved the reader).
func (e *perfEnv) recordCallsThen(next func(method string, f url.Values) (any, bool), methods ...string) *apiCalls {
	c := &apiCalls{forms: map[string][]url.Values{}}
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if slices.Contains(methods, method) {
			cp := url.Values{}
			for k, v := range f {
				cp[k] = append([]string(nil), v...)
			}
			c.mu.Lock()
			c.forms[method] = append(c.forms[method], cp)
			c.mu.Unlock()
		}
		if next != nil {
			return next(method, f)
		}
		return nil, false
	})
	e.tb.Cleanup(func() { e.fs.SetHook(nil) })
	return c
}

// of lists the calls to method (of channel ch, "" any) as "key=value"
// lines of keys.
func (c *apiCalls) of(method, ch string, keys ...string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, f := range c.forms[method] {
		if ch != "" && f.Get("channel") != ch {
			continue
		}
		kv := make([]string, 0, len(keys))
		for _, k := range keys {
			kv = append(kv, k+"="+f.Get(k))
		}
		out = append(out, strings.Join(kv, " "))
	}
	return out
}

// noRawIDs fails on every captured log line that names one of ids
// as is: ids go in as their tags (docs/INSPECT.md).
func noRawIDs(t *testing.T, l *logLines, ids ...string) {
	t.Helper()
	for _, line := range l.all() {
		for _, id := range ids {
			if id != "" && strings.Contains(line, id) {
				t.Errorf("clack.log line %q names %s: ids go in as tags", line, id)
			}
		}
	}
}

// TestParentLinkOpensItsThread: a mrkdwn or rich_text link renders
// through Slack's BaseMrkdwnLink, which passes openThreadForRootMessage,
// so a link to a thread's parent (Copy link on a parent carries no
// thread_ts) opens its thread: toThread({threadTs: root, replyTs: root,
// highlightRoot}), the root highlighted in the conversation beside it.
// In a DM with a bot (DUy0 G: isBotUser) the flag doesn't apply and the
// link opens the conversation at the message. Clack opened the
// conversation at the parent with no thread, wherever it was.
func TestParentLinkOpensItsThread(t *testing.T) {
	root, digest := fakeslack.ThreadRootTS, fakeslack.ThreadPrivateID
	t.Run("in a channel", func(t *testing.T) {
		e := threadHeaderEnv(t, false)
		pub := fakeslack.ThreadPublicID
		link := digestLink(pub, root, "")
		postDigest(e.fs, digest, link)
		e.openChannel(digest)
		e.settle(800 * time.Millisecond)
		e.clickAt(e.linkPoint(t, digest, link), time.Second)
		e.waitDrawn(t, "a click on a thread parent's link", 20*time.Second, "", pub, root, func(rows []messages.SenderView) bool {
			return threadDrawn(rows, root)
		})
		if r := e.a.router.Current(); r != Route("c/"+pub+"/t/"+root) {
			t.Errorf("route %q, want the thread's c/%s/t/%s (toThread)", r, pub, root)
		}
		e.waitDrawn(t, "the root highlighted in the conversation (highlightRoot)", 10*time.Second, "", pub, "",
			func(rows []messages.SenderView) bool { return lit(rows, root) })
	})
	t.Run("in a DM with a bot", func(t *testing.T) {
		e := threadHeaderEnv(t, false)
		dm := fakeslack.ThreadAppDMID
		e.openChannel(dm) // its header names the app: users.info has the bot user
		e.until("the app's bot user", 15*time.Second, func() bool {
			u, ok := e.a.Core().S.User(fakeslack.ThreadAppUserID)
			return ok && u != nil && u.IsBot
		})
		link := digestLink(dm, root, "")
		postDigest(e.fs, digest, link)
		e.openChannel(digest)
		e.settle(800 * time.Millisecond)
		e.clickAt(e.linkPoint(t, digest, link), time.Second)
		e.waitDrawn(t, "a click on the link to a parent in a bot's DM", 20*time.Second, "", dm, "",
			func(rows []messages.SenderView) bool { return lit(rows, root) })
		if r := e.a.router.Current(); r != Route("c/"+dm+"/m/"+root) {
			t.Errorf("route %q, want the DM at the message (c/%s/m/%s): a bot's DM opens no thread", r, dm, root)
		}
		if s := e.a.secondary; s.kind == secThread {
			t.Errorf("a thread opened beside the bot's DM: %s", e.openState())
		}
	})
}

// TestMessageMentionPillOpensThread: a message_mention pill (a pasted
// permalink the composer made a slug of) carries the message's
// thread_ts, its own ts for a thread's parent (KwXc
// hydrateMessageSlugData), and its click is jumpToMessage({channelId,
// ts: message_ts, threadTs: thread_ts}) (p9lB MessageMention): a
// parent's pill opens its thread, a reply's the thread at the reply,
// highlighted, from the pill's own ids (its url, here another message's,
// is never followed) with no lookup, and with no suspicious-link check
// (the pill isn't a link the user typed). Clack treated the pill as a
// plain link: the label isn't the URL, so the click went no further than
// the link check (on 1c8ea7ba it navigated nowhere), and past it a
// parent's link opened the conversation, no thread.
func TestMessageMentionPillOpensThread(t *testing.T) {
	pub, root := fakeslack.ThreadPublicID, fakeslack.ThreadRootTS
	for _, c := range []struct{ name, ts, at string }{
		{"to a parent", root, root},
		{"to a reply", fakeslack.ThreadReplyTS(1), fakeslack.ThreadReplyTS(1)},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := threadHeaderEnv(t, false)
			digest := fakeslack.ThreadPrivateID
			// the pill's url names another message: only its ids are followed
			link := digestLink(fakeslack.ThreadDMID, root, "")
			b, _ := json.Marshal([]any{map[string]any{"type": "rich_text", "block_id": "pill", "elements": []any{
				map[string]any{"type": "rich_text_section", "elements": []any{
					map[string]any{"type": "text", "text": "synthetic: see "},
					map[string]any{"type": "message_mention", "channel_id": pub, "message_ts": c.ts, "thread_ts": root,
						"url": link, "author_id": e.fs.UserIDs()[2]}}}}}})
			e.fs.PostBlocksQuiet(digest, e.fs.UserIDs()[3], "synthetic: see "+link, b)
			e.openChannel(digest)
			e.settle(800 * time.Millisecond)
			calls := e.recordCalls("messages.list")
			e.clickAt(e.linkPoint(t, digest, link), time.Second)
			e.waitDrawn(t, "a click on the pill", 20*time.Second, "", pub, root, func(rows []messages.SenderView) bool {
				return threadDrawn(rows, root) && lit(rows, c.at)
			})
			if r := e.a.router.Current(); r != Route("c/"+pub+"/t/"+root) {
				t.Errorf("route %q, want the pill's thread c/%s/t/%s", r, pub, root)
			}
			if asked := calls.of("messages.list", "", "message_ids"); len(asked) > 0 {
				t.Errorf("the pill's message was looked up: %q (its thread_ts is given)", asked)
			}
		})
	}
}

// TestPermalinkLoadsAroundOldMessage: a link to a message far back in a
// conversation the session has open opens it at the message, loaded the
// way Slack's message pane opened at startTs loads it: the window around
// the message, two conversations.history calls (latest and oldest the
// message, inclusive, 28 each), once. The message is drawn highlighted
// and clack.log tags the conversation. Clack paged back from the newest
// page, up to 20 pages of history, and gave up 2,000 messages back.
func TestPermalinkLoadsAroundOldMessage(t *testing.T) {
	sz := fakeslack.Small
	sz.ThreadHeader = true
	sz.LongChannels, sz.LongHistory = 1, 3000
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	long, digest := fs.LongChannelIDs()[0], fakeslack.ThreadPrivateID
	target := ""
	for i := 2500; i < 2600 && target == ""; i++ { // a message that isn't a thread's parent
		if m, ok := fs.HistoryAt(long, i); ok && m.ThreadTS == "" {
			target = m.TS
		}
	}
	if target == "" {
		t.Fatalf("no plain message 2,500 back in %s", long)
	}
	link := digestLink(long, target, "")
	postDigest(fs, digest, link)
	e.openChannel(long) // seen this session: its newest page loaded
	e.waitDrawn(t, "the long conversation's newest messages", 20*time.Second, "", long, "",
		func(rows []messages.SenderView) bool { return len(rows) > 0 })
	e.openChannel(digest)
	e.settle(800 * time.Millisecond)
	logs := captureLog(t)
	calls := e.recordCalls("conversations.history")
	e.clickAt(e.linkPoint(t, digest, link), time.Second)
	e.waitDrawn(t, "the old message, highlighted", 30*time.Second, "", long, "",
		func(rows []messages.SenderView) bool { return lit(rows, target) })
	if r := e.a.router.Current(); r != Route("c/"+long+"/m/"+target) {
		t.Errorf("route %q, want the conversation at the message (c/%s/m/%s)", r, long, target)
	}
	var got []string
	for _, c := range calls.of("conversations.history", long, "latest", "oldest", "inclusive", "limit") {
		if strings.HasPrefix(c, "latest= ") && !strings.Contains(c, "oldest="+target+" ") {
			continue // core's poll of the newest page (no socket in tests), not the jump's
		}
		got = append(got, c)
	}
	slices.Sort(got)
	want := []string{
		"latest= oldest=" + target + " inclusive=true limit=28",
		"latest=" + target + " oldest= inclusive=true limit=28",
	}
	if !slices.Equal(got, want) {
		t.Errorf("conversations.history for the jump: %d calls %q\nwant the window around the message: %q", len(got), got, want)
	}
	noRawIDs(t, logs, long, target, digest)
}

// TestSplitViewLinkKeepsBackStack: a click on a reply's link (no
// thread_ts) in the split view, looked up with messages.list, goes on
// the view's back stack (OpenSplit from inside it), and the split view's
// thread starts at the reply, highlighted (toThread's replyTs in the
// Split container); the main window stays as it was. Clack ran the
// lookup's navigation outside the split view: the main window navigated
// and the split view's thread opened at its top.
func TestSplitViewLinkKeepsBackStack(t *testing.T) {
	e := threadHeaderEnv(t, false)
	pub, root, reply := fakeslack.ThreadPublicID, fakeslack.ThreadRootTS, fakeslack.ThreadReplyTS(1)
	digest, main := fakeslack.ThreadPrivateID, fakeslack.ThreadDMID
	link := digestLink(pub, reply, "")
	postDigest(e.fs, digest, link)
	e.openChannel(main)
	e.settle(300 * time.Millisecond)
	e.a.OpenSplit("c/" + digest)
	e.settle(800 * time.Millisecond)
	e.clickAt(e.linkPointIn(t, paneSplit, digest, link), time.Second)
	want := []Route{Route("c/" + digest), Route("c/" + pub + "/t/" + root)}
	deadline := time.Now().Add(20 * time.Second)
	for !slices.Equal(e.a.split.stack, want) {
		if time.Now().After(deadline) {
			t.Fatalf("the split view's stack %q, want %q (the link's thread on its back stack); %s", e.a.split.stack, want, e.openState())
		}
		e.frame()
		time.Sleep(time.Millisecond)
	}
	e.waitDrawn(t, "the split view's thread at the reply", 10*time.Second, paneSplit, pub, root, func(rows []messages.SenderView) bool {
		return threadDrawn(rows, root) && lit(rows, reply)
	})
	if rows := e.paneRows(paneSplit, pub, reply); len(rows) > 0 {
		t.Errorf("the split view drew the reply as a thread's root: %s", drawnState(rows))
	}
	if r := e.a.router.Current(); r != Route("c/"+main) {
		t.Errorf("the main window navigated to %q, want it left at c/%s", r, main)
	}
	if s := e.a.secondary; s.kind == secThread {
		t.Errorf("the thread opened in the main window's pane too: %s", e.openState())
	}
}

// TestReplyRouteLeavesNoHistory: a route naming a reply as its thread
// (a slack://…thread_ts=<reply> link, Back to one) while its parent's
// thread is open shows the thread at the reply, highlighted, and the
// route becomes the thread's: no history entry names the reply as a
// thread. Clack's pane stayed as it was and kept c/<ch>/t/<reply> as the
// route.
func TestReplyRouteLeavesNoHistory(t *testing.T) {
	e := threadHeaderEnv(t, false)
	pub, root, reply := fakeslack.ThreadPublicID, fakeslack.ThreadRootTS, fakeslack.ThreadReplyTS(1)
	e.openChannel(pub)
	e.a.OpenThread(pub, root)
	e.waitDrawn(t, "the thread", 15*time.Second, "", pub, root, func(rows []messages.SenderView) bool { return threadDrawn(rows, root) })
	before := slices.Clone(e.a.router.stack)
	e.a.Navigate("c/" + pub + "/t/" + reply)
	e.frame()
	if r := e.a.router.Current(); r != Route("c/"+pub+"/t/"+root) {
		t.Errorf("route %q, want the reply's thread c/%s/t/%s", r, pub, root)
	}
	if !slices.Equal(e.a.router.stack, before) {
		t.Errorf("history %q, want it as it was (%q): the route naming the reply leaves no entry, and Back doesn't step onto the thread again",
			e.a.router.stack, before)
	}
	e.waitDrawn(t, "the reply highlighted in its thread", 10*time.Second, "", pub, root, func(rows []messages.SenderView) bool {
		return threadDrawn(rows, root) && lit(rows, reply)
	})
	if c := e.a.convos[pub+"/"+reply]; c != nil {
		t.Errorf("a thread pane was made for the reply %s", reply)
	}
}

// TestReplyRootedPaneFetchesThreadOnce: a pane opened with a reply's ts
// core doesn't hold (slack://channel?thread_ts=<reply>) asks
// conversations.replies for it once; the answer, its parent's thread from
// the reply on, goes under the parent's ts, so the parent's pane it hands
// on to starts at the reply with that page (threadStartAt) and reads it
// no more: what it reads after is a page before the reply (loadPre, the
// replies between the root and the reply, as a thread reads a page at a
// time), and nothing is kept under the reply's ts. Clack fetched the
// thread twice and kept a copy under the reply.
func TestReplyRootedPaneFetchesThreadOnce(t *testing.T) {
	e := threadHeaderEnv(t, false)
	pub, root, reply := fakeslack.ThreadPublicID, fakeslack.ThreadRootTS, fakeslack.ThreadReplyTS(1)
	e.openChannel(fakeslack.ThreadPrivateID)
	e.settle(300 * time.Millisecond)
	calls := e.recordCalls("conversations.replies", "client.counts")
	// start right after one of core's polls (no socket in tests: every
	// PollInterval it refetches the threads opened in the last 15
	// minutes), so the replies requests that follow are the panes'
	polls := len(calls.of("client.counts", ""))
	e.until("one of core's polls", core.PollInterval+10*time.Second, func() bool { return len(calls.of("client.counts", "")) > polls })
	e.settle(time.Second) // the rest of that poll
	e.a.OpenURL("slack://channel?team=" + fakeslack.TeamID + "&id=" + pub + "&thread_ts=" + reply)
	e.waitParentThread(t, "slack://channel?thread_ts=<a reply>", pub, root, reply)
	e.settle(500 * time.Millisecond)
	got := calls.of("conversations.replies", pub, "ts", "oldest", "latest")
	if len(got) == 0 || !strings.HasPrefix(got[0], "ts="+reply+" ") {
		t.Errorf("conversations.replies for %s: %q, want the first for the reply's ts (it answers its parent's thread)", pub, got)
	}
	for _, c := range got[min(1, len(got)):] {
		latest, ok := strings.CutPrefix(c, "ts="+root+" oldest= latest=")
		if !ok || latest == "" || tsBefore(reply, latest) {
			t.Errorf("conversations.replies for %s: %q; after the hand-on only a page before the reply (ts=%s, latest at or before %s)", pub, got, root, reply)
			break
		}
	}
	if th, ok := e.a.Core().S.Thread(pub, reply); ok {
		t.Errorf("core keeps %d messages under the reply's ts as a thread of its own", len(th))
	}
}

// TestThreadOnlyLinksOpenTheThread: a link naming only a thread is
// toThread: /archives/<C>?thread_ts= (openPermalink's `if (ed || !i)`
// branch) and slack://channel?thread_ts= open the thread with its root
// highlighted in the conversation (highlightRoot). message=latest (and
// /archives/<C>/latest?thread_ts=) is the thread's newest reply under
// thread_latest_reply_permalink (cdTA Mz: conversations.replies limit 1,
// the root's latest_reply), else the thread at its root; and a slack://
// link in a message goes to handleDeepLink (Link, jRB6). Clack opened
// /archives/<C>?thread_ts= as the conversation, the deep links without
// highlightRoot, message=latest not at all.
func TestThreadOnlyLinksOpenTheThread(t *testing.T) {
	pub, root, latest := fakeslack.ThreadPublicID, fakeslack.ThreadRootTS, fakeslack.ThreadReplyTS(1)
	deep := "slack://channel?team=" + fakeslack.TeamID + "&id=" + pub
	for _, c := range []struct {
		name, link string
		inMessage  bool   // clicked in a message (else the shell hands Clack the link)
		experiment bool   // thread_latest_reply_permalink on
		at         string // the reply the thread starts at, highlighted
	}{
		{name: "/archives/C?thread_ts=", link: "https://fakeclub.slack.com/archives/" + pub + "?thread_ts=" + root + "&cid=" + pub, inMessage: true},
		{name: "slack://channel?thread_ts=", link: deep + "&thread_ts=" + root},
		{name: "message=latest, experiment unassigned", link: deep + "&thread_ts=" + root + "&message=latest"},
		{name: "message=latest", link: deep + "&thread_ts=" + root + "&message=latest", experiment: true, at: latest},
		{name: "/archives/C/latest", link: "https://fakeclub.slack.com/archives/" + pub + "/latest?thread_ts=" + root, inMessage: true,
			experiment: true, at: latest},
		{name: "slack:// in a message", link: deep + "&message=" + latest, inMessage: true, at: latest},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := threadHeaderEnv(t, false)
			if c.experiment {
				e.a.Core().SetExperimentGroup("thread_latest_reply_permalink", "on")
			}
			digest := fakeslack.ThreadPrivateID
			if c.inMessage {
				postDigest(e.fs, digest, c.link)
			}
			e.openChannel(digest)
			e.settle(800 * time.Millisecond)
			if c.inMessage {
				e.clickAt(e.linkPoint(t, digest, c.link), time.Second)
			} else {
				e.a.OpenURL(c.link)
			}
			e.waitDrawn(t, c.name, 20*time.Second, "", pub, root, func(rows []messages.SenderView) bool {
				return threadDrawn(rows, root) && (c.at == "" || lit(rows, c.at))
			})
			if r := e.a.router.Current(); r != Route("c/"+pub+"/t/"+root) {
				t.Errorf("route %q, want the thread's c/%s/t/%s", r, pub, root)
			}
			e.waitDrawn(t, c.name+": the root highlighted in the conversation (highlightRoot)", 10*time.Second, "", pub, "",
				func(rows []messages.SenderView) bool { return lit(rows, root) })
		})
	}
}

// TestForeignWorkspaceLinkOpensBrowser: a permalink into another
// workspace is jumpToMessage's "Could not find suitable target
// workspace", which openPermalink opens in a browser tab, and the window
// stays. The fake is an Enterprise Grid workspace, where a link with
// another of the org's subdomains can name any of the org's conversations
// (wc0P finds the team by the channel): it's looked up first
// (conversations.info), and only one the lookup can't find goes to the
// browser; one it finds opens in the client, as does a conversation
// Clack knows whatever the subdomain (a Slack Connect channel's link from
// the partner's workspace). Clack asked messages.list for the foreign
// message and navigated to a conversation it didn't have (round 1), then
// sent every link with another subdomain to the browser (round 2).
func TestForeignWorkspaceLinkOpensBrowser(t *testing.T) {
	e := threadHeaderEnv(t, false)
	b := catchBrowser(t)
	digest, shared, root := fakeslack.ThreadPrivateID, fakeslack.ThreadSharedID, fakeslack.ThreadRootTS
	foreign := "https://otherco.slack.com/archives/C0FOREIGN01/p1762516060000100"
	known := "https://partnerco.slack.com/archives/" + shared + "/p" + strings.ReplaceAll(root, ".", "")
	org := "https://orgsibling.slack.com/archives/" + fakeslack.ThreadElsewhereID + "/p" + strings.ReplaceAll(root, ".", "")
	postDigest(e.fs, digest, foreign, known, org)
	e.openChannel(digest)
	e.settle(800 * time.Millisecond)
	calls := e.recordCalls("messages.list", "conversations.info")
	e.clickAt(e.linkPoint(t, digest, foreign), time.Second)
	e.until("the browser tab", 10*time.Second, func() bool { return len(b.got()) > 0 })
	e.settle(300 * time.Millisecond)
	if got := b.got(); !slices.Equal(got, []string{foreign}) {
		t.Errorf("opened in the browser: %q, want the foreign link", got)
	}
	if r := e.a.router.Current(); r != Route("c/"+digest) {
		t.Errorf("the foreign link navigated to %q", r)
	}
	if asked := calls.of("messages.list", "", "message_ids"); len(asked) > 0 {
		t.Errorf("the foreign message was looked up: %q", asked)
	}
	if asked := calls.of("conversations.info", "", "channel"); !slices.Contains(asked, "channel=C0FOREIGN01") {
		t.Errorf("conversations.info %q, want the foreign conversation looked up first (Grid)", asked)
	}
	// the shared channel's link from the partner's workspace: Clack's
	e.clickAt(e.linkPoint(t, digest, known), 2*time.Second)
	e.waitDrawn(t, "the Slack Connect channel's thread", 20*time.Second, "", shared, root, func(rows []messages.SenderView) bool {
		return threadDrawn(rows, root)
	})
	// a conversation of the org's another workspace has, found by the lookup
	e.openChannel(digest)
	e.settle(500 * time.Millisecond)
	e.clickAt(e.linkPoint(t, digest, org), 3*time.Second)
	e.waitDrawn(t, "the org's conversation's thread", 20*time.Second, "", fakeslack.ThreadElsewhereID, root, func(rows []messages.SenderView) bool {
		return threadDrawn(rows, root)
	})
	if got := b.got(); len(got) != 1 {
		t.Errorf("Clack's conversations' links opened in the browser too: %q", got)
	}
}

// TestNavigationLogsTagIDs: clack.log names no conversation or message
// as is (docs/INSPECT.md's tags). A reply's link whose lookup fails
// (messages.list errors: Slack navigates without a thread) logs the
// failure with tags, and the request's own line names its channels by
// tag; a deep link Clack doesn't handle logs its command only. Clack
// logged the request's raw channel ids next to the tagged jump line and
// the unhandled link's path.
func TestNavigationLogsTagIDs(t *testing.T) {
	e := threadHeaderEnv(t, false)
	pub, root, reply := fakeslack.ThreadPublicID, fakeslack.ThreadRootTS, fakeslack.ThreadReplyTS(0)
	digest := fakeslack.ThreadPrivateID
	link := digestLink(pub, reply, "")
	postDigest(e.fs, digest, link)
	e.openChannel(digest)
	e.settle(800 * time.Millisecond)
	logs := captureLog(t)
	e.fs.SetHook(func(method string, _ url.Values) (any, bool) {
		switch method {
		case "messages.list", "bookmarks.list", "pins.list": // the lookup's, the bookmark bar's, the pins tab's
			return map[string]any{"ok": false, "error": "fatal_error"}, true
		}
		return nil, false
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
	e.clickAt(e.linkPoint(t, digest, link), time.Second)
	e.until("the jump without its thread", 20*time.Second, func() bool {
		return e.a.router.Current() == Route("c/"+pub+"/m/"+reply)
	})
	if lines := logs.matching("ui: jumpToMessage: " + logTag(reply) + "'s thread_ts wasn't found"); len(lines) != 1 {
		t.Errorf("clack.log's lookup failures: %q, want one, tagged", logs.matching("ui: jumpToMessage: "))
	}
	if lines := logs.matching("messages.list: "); len(lines) == 0 || !strings.Contains(lines[0], logTag(pub)) {
		t.Errorf("clack.log's messages.list failure %q, want its channel's tag", lines)
	}
	e.a.OpenURL("slack://bogus/" + pub + "?id=" + pub + "&message=" + reply)
	e.until("the unhandled deep link's line", 10*time.Second, func() bool {
		return len(logs.matching("ui: deep link not handled: ")) > 0
	})
	if got := logs.matching("ui: deep link not handled: "); len(got) != 1 || got[0] != "ui: deep link not handled: slack://bogus" {
		t.Errorf("clack.log's unhandled deep link: %q, want its command only", got)
	}
	// a team-scoped link names the workspace in its host: by tag
	e.a.OpenURL("slack://" + fakeslack.TeamID + "/magic-login/synthetic")
	e.until("the team-scoped link's line", 10*time.Second, func() bool {
		return len(logs.matching("ui: deep link not handled: ")) > 1
	})
	if got := logs.matching("ui: deep link not handled: "); got[1] != "ui: deep link not handled: slack://"+logTag(fakeslack.TeamID) {
		t.Errorf("clack.log's team-scoped link: %q, want its workspace's tag", got[1])
	}
	noRawIDs(t, logs, pub, root, reply, digest, fakeslack.TeamID)
}
