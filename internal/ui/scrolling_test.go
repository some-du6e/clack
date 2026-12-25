package ui

import (
	"encoding/json"
	"fmt"
	"image"
	"math"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/shortcut"
	"github.com/some-du6e/clack/internal/ui/views"
)

// Karim's α.108 reports (Windows, 1920x1080 at 1x, 2026-11-18):
//
//   - "clicking message links or stuff like this highlight the message and
//     sometimes its shit at scrolling to a message": the highlight ran and
//     the message wasn't where Slack puts it, or wasn't on screen at all;
//   - "i cant scroll up from this thread even tho theres other stuff": a
//     thread opened from an archived channel ("You are viewing a thread
//     from an archived channel"), its root deleted (a tombstone, 40
//     replies); the conversation beside it showed only the root, and
//     scrolling up loaded nothing.
//
// Slack's message list scrolls a jumped-to message to its anchor line,
// ANCHOR_OFFSET (64px; getMessageListLayout, boot-shared IY25) under the
// list's top: scrollToKey for a message it holds and the layout's anchor
// for one it loads (AnchorLayout.getOffsetForKey, client-boot 62rv), both
// within the content's ends (bracketScrollTop). AnchorLayout keeps the
// message there while rows above it change height, items come and go and
// the list resizes, until the reader scrolls (MessageList.onScroll drops
// the anchor; K+Na). Synthetic fakeslack history; nothing talks to Slack.

// anchorEnv is longEnv with the archived tombstone thread
// (fakeslack.TombstoneThread).
func anchorEnv(t *testing.T) *perfEnv {
	t.Helper()
	sz := fakeslack.Small
	sz.ThreadHeader, sz.ReadCursors, sz.TombstoneThread = true, true, true
	sz.LongChannels, sz.LongHistory = 3, 3000
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	return e
}

// anchorLine is ANCHOR_OFFSET in the env's px.
func (e *perfEnv) anchorLine() int {
	s := e.scale
	if s == 0 {
		s = 1
	}
	return int(math.Round(64 * float64(s)))
}

// topOf is row ts's top under its list's top, as the last frame drew it.
func topOf(rows []messages.SenderView, ts string) (int, bool) {
	for _, r := range rows {
		if r.TS == ts {
			return r.Top, true
		}
	}
	return 0, false
}

func bodyOf(rows []messages.SenderView, ts string) image.Rectangle {
	for _, r := range rows {
		if r.TS == ts {
			return r.Body
		}
	}
	return image.Rectangle{}
}

// holdsLine fails unless every frame for d draws ts (pane ch/thread) with
// its top on the anchor line.
func (e *perfEnv) holdsLine(t *testing.T, what, ch, thread, ts string, d time.Duration) {
	t.Helper()
	e.holdsAt(t, what, ch, thread, ts, e.anchorLine(), d)
}

// px is dp in the env's px.
func (e *perfEnv) px(dp float64) int {
	s := e.scale
	if s == 0 {
		s = 1
	}
	return int(math.Round(dp * float64(s)))
}

// holdsAt fails unless every frame for d draws ts (pane ch/thread) with
// its top want px under the list's top.
func (e *perfEnv) holdsAt(t *testing.T, what, ch, thread, ts string, want int, d time.Duration) {
	t.Helper()
	for dl := time.Now().Add(d); time.Now().Before(dl); {
		e.frame()
		rows := e.paneRows("", ch, thread)
		if y, ok := topOf(rows, ts); !ok || y != want {
			t.Fatalf("%s: %s drawn %v with its top %dpx under the list's top (list %dpx tall); want %dpx (rows %s)",
				what, ts, ok, y, viewHOf(rows), want, drawnState(rows))
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func viewHOf(rows []messages.SenderView) int {
	if len(rows) > 0 {
		return rows[0].ViewH
	}
	return 0
}

// growWithPicture has the message ts of ch gain a 360x240 picture
// (message_changed with an image attachment, as an unfurl lands after the
// message): its row grows by the picture. m is the message as the fake
// holds it.
func (e *perfEnv) growWithPicture(ch string, m slack.Message, seed string) {
	msg := map[string]any{"type": "message", "ts": m.TS, "user": m.User, "text": m.Text,
		"attachments": []any{map[string]any{"id": 1, "fallback": "a synthetic picture",
			"image_url": e.fs.URL + "img/360x240/" + seed + ".png", "image_width": 360, "image_height": 240, "image_bytes": 4000}}}
	if m.ThreadTS != "" {
		msg["thread_ts"] = m.ThreadTS
	}
	now := fmt.Sprintf("%d.%06d", time.Now().Unix(), time.Now().Nanosecond()/1000)
	raw, _ := json.Marshal(map[string]any{"type": "message", "subtype": "message_changed", "channel": ch, "hidden": true,
		"ts": now, "event_ts": now, "message": msg,
		"previous_message": map[string]any{"type": "message", "ts": m.TS, "user": m.User, "text": m.Text}})
	e.a.Core().Inject(slack.Event{Type: "message", Channel: json.RawMessage(strconv.Quote(ch)), Raw: raw})
}

// primaryPoint is a point in the conversation's message list, left of an
// open secondary pane.
func (e *perfEnv) primaryPoint() image.Point {
	o, right := e.a.primaryOrigin, e.size.X
	if e.a.secondary.open() && e.a.secondaryOrigin.X > o.X {
		right = e.a.secondaryOrigin.X
	}
	return image.Pt((o.X+right)/2, o.Y+(e.size.Y-o.Y)/3)
}

// secondaryPoint is a point in the secondary pane's message list.
func (e *perfEnv) secondaryPoint() image.Point {
	o := e.a.secondaryOrigin
	return image.Pt((o.X+e.size.X)/2, o.Y+(e.size.Y-o.Y)/2)
}

// TestJumpToLoadedMessageOnAnchorLine: a link to a message the
// conversation holds, a few screens up, scrolls it to the anchor line
// (scrollToKey) and keeps it there. Clack put the message two rows under
// the list's top, wherever those rows' heights left it.
func TestJumpToLoadedMessageOnAnchorLine(t *testing.T) {
	e := anchorEnv(t)
	ch := longRead
	newest, _ := e.fs.HistoryAt(ch, 0)
	target := plainAt(t, e.fs, ch, 30)
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.a.Navigate("c/" + ch + "/m/" + target)
	e.waitDrawn(t, "the message, highlighted", 15*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return lit(rows, target) })
	e.holdsLine(t, "after the jump", ch, "", target, 1500*time.Millisecond)
}

// TestJumpToLateMessageOnAnchorLine: a link to a message far back whose
// window answers late (both conversations.history calls held 1.5 s) lands
// with the message on the anchor line once it's in, and it stays there.
func TestJumpToLateMessageOnAnchorLine(t *testing.T) {
	e := anchorEnv(t)
	ch := longRead
	newest, _ := e.fs.HistoryAt(ch, 0)
	target := plainAt(t, e.fs, ch, 2500)
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method == "conversations.history" && f.Get("channel") == ch && (f.Get("latest") != "" || f.Get("oldest") != "") {
			time.Sleep(1500 * time.Millisecond) // the window, late
		}
		return nil, false
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
	e.a.Navigate("c/" + ch + "/m/" + target)
	e.waitDrawn(t, "the old message, highlighted", 30*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return lit(rows, target) })
	e.holdsLine(t, "after the late window", ch, "", target, 1500*time.Millisecond)
}

// TestJumpHoldsThroughRowsGrowingAbove: once the jump's message is on the
// anchor line, the rows above it gaining a picture (an unfurl landing)
// don't move it: AnchorLayout's setHeight keeps the anchor where it is.
// The reader's wheel then drops the anchor (onScroll): the list moves
// with the wheel and stays where it was scrolled to. Clack kept the first
// message on screen in place instead, so the pictures pushed the jump's
// message down the list, or off it.
func TestJumpHoldsThroughRowsGrowingAbove(t *testing.T) {
	e := anchorEnv(t)
	ch := longRead
	newest, _ := e.fs.HistoryAt(ch, 0)
	k := 30
	var target string
	for ; k < 130; k++ { // a message, and the three above it, no thread's parent
		ok := true
		for j := k; j <= k+3; j++ {
			if m, found := e.fs.HistoryAt(ch, j); !found || m.ThreadTS != "" {
				ok = false
			}
		}
		if ok {
			m, _ := e.fs.HistoryAt(ch, k)
			target = m.TS
			break
		}
	}
	if target == "" {
		t.Fatal("no run of four plain messages")
	}
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.a.Navigate("c/" + ch + "/m/" + target)
	e.waitDrawn(t, "the message, highlighted", 15*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return lit(rows, target) })
	e.holdsLine(t, "after the jump", ch, "", target, 500*time.Millisecond)
	above, _ := e.fs.HistoryAt(ch, k+1)
	before := bodyOf(e.paneRows("", ch, ""), above.TS).Dy()
	top0, _ := topOf(e.paneRows("", ch, ""), above.TS)
	for j := k + 1; j <= k+3; j++ {
		m, _ := e.fs.HistoryAt(ch, j)
		e.growWithPicture(ch, m, fmt.Sprintf("anchor-above-%d", j))
	}
	want := e.anchorLine()
	grew := false
	for dl := time.Now().Add(10 * time.Second); !grew; {
		if time.Now().After(dl) {
			t.Fatalf("the row above the message never drew its picture: body %dpx tall (%dpx before)", bodyOf(e.paneRows("", ch, ""), above.TS).Dy(), before)
		}
		e.frame()
		rows := e.paneRows("", ch, "")
		if y, ok := topOf(rows, target); !ok || y != want {
			t.Fatalf("while the rows above grew: %s drawn %v at %dpx under the list's top; want %dpx (rows %s)", target, ok, y, want, drawnState(rows))
		}
		// the picture is in: the row's body is taller, so its top is higher
		top, _ := topOf(rows, above.TS)
		grew = bodyOf(rows, above.TS).Dy() >= before+e.anchorLine()*3 || top <= top0-e.anchorLine()*3
		time.Sleep(2 * time.Millisecond)
	}
	e.holdsLine(t, "after the rows above grew", ch, "", target, time.Second)
	// the reader's wheel: the anchor goes, and the list stays scrolled
	e.scroll(e.listPoint(), -200)
	e.settle(300 * time.Millisecond)
	y0, ok := topOf(e.paneRows("", ch, ""), target)
	if !ok || y0 <= want+100 {
		t.Fatalf("after a 200px wheel up: %s drawn %v at %dpx; want it scrolled down from %dpx", target, ok, y0, want)
	}
	e.settle(time.Second)
	if y, ok := topOf(e.paneRows("", ch, ""), target); !ok || y != y0 {
		t.Errorf("after the wheel: %s moved from %dpx to %dpx (drawn %v); want it left where the reader scrolled it", target, y0, y, ok)
	}
}

// TestJumpToReplyOnAnchorLine is the thread list's start for a link to
// a reply deep in a thread with no unread replies: getThreadStartPosition's
// startOffset 100, the reply 100px under the pane's top (ThreadsFlexpane,
// boot-shared 4M8N), highlighted. Nothing holds it there after (the
// anchor drops at the scroll's echo, and the thread list's own line is
// its top): a reply between the top and it that gains a picture pushes it
// down. Clack put the reply 64px down and held it there.
func TestJumpToReplyOnAnchorLine(t *testing.T) {
	e := anchorEnv(t)
	ch, root := fakeslack.TombstoneChannelID, fakeslack.TombstoneRootTS
	reply := fakeslack.TombstoneReplyTS(19)
	e.a.OpenAtMessage(ch, reply, root, true)
	e.waitDrawn(t, "the thread at the reply, highlighted", 20*time.Second, "", ch, root, func(rows []messages.SenderView) bool { return lit(rows, reply) })
	want := e.px(100)
	e.holdsAt(t, "after the jump", ch, root, reply, want, time.Second)
	above := fakeslack.TombstoneReplyTS(18)
	if y, ok := topOf(e.paneRows("", ch, root), above); !ok || y < 0 {
		t.Fatalf("the reply above isn't wholly on screen under the pane's top: %d (%v)", y, ok)
	}
	e.growWithPicture(ch, slack.Message{TS: above, User: e.fs.UserIDs()[1+18%3], ThreadTS: root, Text: "Thread reply 19"}, "thread-reply-above")
	for dl := time.Now().Add(10 * time.Second); ; {
		y, ok := topOf(e.paneRows("", ch, root), reply)
		if ok && y >= want+e.px(150) {
			break // pushed down by the picture above it
		}
		if time.Now().After(dl) {
			t.Fatalf("the reply above gained a picture and the reply stayed at %d (%v): held, where Slack's anchor has dropped", y, ok)
		}
		e.frame()
		time.Sleep(2 * time.Millisecond)
	}
}

// TestThreadReHighlightScrollsLazilyToTop: in a pane already showing the
// thread, a link to a reply off screen scrolls its top to the pane's top
// (a new highlightKey: scrollToKey(startTs, {lazy: true}), the line at the
// top), and a link to a reply whose top is on screen doesn't scroll.
// Clack placed every re-highlight 64px down. (From the same conversation
// beside the pane, jumpToThreadReply doesn't flash the reply.)
func TestThreadReHighlightScrollsLazilyToTop(t *testing.T) {
	e := anchorEnv(t)
	ch, root := fakeslack.TombstoneChannelID, fakeslack.TombstoneRootTS
	e.a.OpenAtMessage(ch, fakeslack.TombstoneReplyTS(30), root, true)
	e.waitDrawn(t, "the thread at reply 31", 20*time.Second, "", ch, root, func(rows []messages.SenderView) bool {
		return lit(rows, fakeslack.TombstoneReplyTS(30))
	})
	e.settle(3500 * time.Millisecond) // the flash done
	off := fakeslack.TombstoneReplyTS(5)
	if _, ok := topOf(e.paneRows("", ch, root), off); ok {
		t.Fatalf("reply 6 is on screen already")
	}
	e.a.OpenAtMessage(ch, off, root, true)
	for dl := time.Now().Add(10 * time.Second); ; {
		y, ok := topOf(e.paneRows("", ch, root), off)
		if ok && y == 0 {
			break
		}
		if time.Now().After(dl) {
			t.Fatalf("a link to reply 6, off screen, left it at %d (%v); want its top at the pane's top", y, ok)
		}
		e.frame()
		time.Sleep(2 * time.Millisecond)
	}
	e.settle(500 * time.Millisecond)
	on := fakeslack.TombstoneReplyTS(7)
	y0, ok := topOf(e.paneRows("", ch, root), on)
	if !ok || y0 <= 0 {
		t.Fatalf("reply 8 isn't on screen under the top: %d (%v)", y0, ok)
	}
	e.a.OpenAtMessage(ch, on, root, true)
	e.settle(800 * time.Millisecond)
	if y, ok := topOf(e.paneRows("", ch, root), on); !ok || y != y0 {
		t.Errorf("a link to reply 8, on screen, scrolled it from %d to %d (%v); want it left where it was", y0, y, ok)
	}
}

// TestArchivedTombstoneWindowPagesOlder is Karim's capture: a link to a
// thread in an archived channel whose root is a tombstone. The
// conversation beside the thread shows the window around the root, and
// scrolling up from it loads the pages before it (requestOlder, latest
// the window's start) and draws them.
func TestArchivedTombstoneWindowPagesOlder(t *testing.T) {
	e := anchorEnv(t)
	ch, root := fakeslack.TombstoneChannelID, fakeslack.TombstoneRootTS
	calls := e.recordCalls("conversations.history")
	e.a.OpenAtMessage(ch, root, root, true)
	e.waitDrawn(t, "the tombstone root in the conversation", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, root) })
	e.waitDrawn(t, "the thread", 20*time.Second, "", ch, root, func(rows []messages.SenderView) bool { return drewRow(rows, fakeslack.TombstoneReplyTS(0)) })
	// two pages past the window's: a row at or before it drawn (a wheel
	// can carry the list past it between frames)
	far := fakeslack.TombstoneOlderTS(fakeslack.TombstoneOlder - 70)
	reached := func(rows []messages.SenderView) bool {
		for _, r := range rows {
			if r.TS == far || slackTSBefore(r.TS, far) {
				return true
			}
		}
		return false
	}
	for dl := time.Now().Add(40 * time.Second); !reached(e.paneRows("", ch, "")); {
		if time.Now().After(dl) {
			t.Fatalf("scrolling up from the root never drew %s, 70 messages before it, or anything older: drew %s; conversations.history %q",
				far, drawnState(e.paneRows("", ch, "")), calls.of("conversations.history", ch, "latest", "oldest", "limit"))
		}
		e.scroll(e.primaryPoint(), -600)
		e.frame()
		time.Sleep(20 * time.Millisecond)
	}
}

// TestArchivedTombstoneThreadScrollsUp: the tombstone's thread pane (the
// route of Karim's capture, c/<channel>/t/<root>), scrolled to its newest
// reply, scrolls up to its first reply and its root.
func TestArchivedTombstoneThreadScrollsUp(t *testing.T) {
	e := anchorEnv(t)
	ch, root := fakeslack.TombstoneChannelID, fakeslack.TombstoneRootTS
	first, last := fakeslack.TombstoneReplyTS(0), fakeslack.TombstoneReplyTS(fakeslack.TombstoneReplies-1)
	e.a.Navigate("c/" + ch + "/t/" + root)
	e.waitDrawn(t, "the thread", 20*time.Second, "", ch, root, func(rows []messages.SenderView) bool { return len(rows) > 3 })
	tv := e.threadView(ch, root)
	if tv == nil {
		t.Fatal("no thread pane")
	}
	tv.ScrollToBottom()
	e.waitDrawn(t, "the thread at its newest reply", 10*time.Second, "", ch, root, func(rows []messages.SenderView) bool {
		return drewRow(rows, last) && !drewRow(rows, first)
	})
	for dl := time.Now().Add(30 * time.Second); ; {
		rows := e.paneRows("", ch, root)
		if drewRow(rows, first) && drewRow(rows, root) {
			break
		}
		if time.Now().After(dl) {
			t.Fatalf("scrolling up the thread never reached its first reply %s and root: drew %s", first, drawnState(rows))
		}
		e.scroll(e.secondaryPoint(), -400)
		e.frame()
		time.Sleep(10 * time.Millisecond)
	}
}

// TestJumpWindowEndStaysPut: a jump window doesn't keep to its end
// (MessageList.setStickToBottom(reachedEnd || prevReachedEnd), and a
// window slice hasn't reachedEnd): wheeled to its end, the newer page that
// lands goes in under the reader, who stays where they were, and no more
// pages follow without input. Clack kept every list to its end, so each
// newer page pulled the reader to the new end, which asked for the next
// page a second later, until the window ran into the newest messages.
func TestJumpWindowEndStaysPut(t *testing.T) {
	e := anchorEnv(t)
	ch := longRead
	target := plainAt(t, e.fs, ch, 2500)
	newest, _ := e.fs.HistoryAt(ch, 0)
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.a.Navigate("c/" + ch + "/m/" + target)
	e.waitDrawn(t, "the old message, highlighted", 30*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return lit(rows, target) })
	var held atomic.Int32 // the newer pages the hook held (recordCalls replaced it once: none)
	calls := e.recordCallsThen(func(method string, f url.Values) (any, bool) {
		if method == "conversations.history" && f.Get("channel") == ch && f.Get("oldest") != "" && f.Get("latest") == "" {
			held.Add(1)
			time.Sleep(400 * time.Millisecond) // the newer page, a moment late
		}
		return nil, false
	}, "conversations.history")
	newer := func() int {
		k := 0
		for _, c := range calls.of("conversations.history", ch, "oldest", "latest") {
			if c != "oldest= latest=" && strings.HasSuffix(c, " latest=") {
				k++
			}
		}
		return k
	}
	for dl := time.Now().Add(15 * time.Second); newer() < 1; {
		if time.Now().After(dl) {
			t.Fatalf("wheeled to the window's end, no newer page was asked: %q", calls.of("conversations.history", ch, "latest", "oldest"))
		}
		e.scroll(e.listPoint(), 3000)
		e.frame()
		time.Sleep(10 * time.Millisecond)
	}
	e.frame()
	rows := e.paneRows("", ch, "")
	if len(rows) == 0 {
		t.Fatal("nothing drawn at the window's end")
	}
	last := rows[len(rows)-1]
	if held.Load() == 0 {
		t.Fatal("the newer page wasn't held: it may land before the reader's place is read")
	}
	e.settle(3 * time.Second) // the page lands; no input
	y, ok := topOf(e.paneRows("", ch, ""), last.TS)
	if !ok || y != last.Top {
		t.Errorf("the newer page moved the reader: %s, the last row in view, went from %d to %d (drawn %v)", last.TS, last.Top, y, ok)
	}
	if n := newer(); n > 1 {
		t.Errorf("%d newer pages in 3 s with no input; want the one the reader's scroll asked for", n)
	}
}

// TestJumpWindowLastPageStaysPut: the newer page that meets the newest
// messages lands under the reader like the pages before it. The window
// around a message 90 back stops short of the newest page (the newest
// 50), and its first newer page reaches them: core joins the two, and
// the list keeps to its end from then on (reachedEnd). Clack turned that
// on before the stick test of the same sync, so a reader at the window's
// end was taken to the page's end, 27 messages on. Slack's setKeys reads
// stickToBottom from before: MessageList.componentDidUpdate sets it after
// the children's setKeys (AEjl:1163; dxC+ setKeys).
func TestJumpWindowLastPageStaysPut(t *testing.T) {
	e := anchorEnv(t)
	ch := longRead
	target := plainAt(t, e.fs, ch, 90)
	newest, _ := e.fs.HistoryAt(ch, 0)
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.a.Navigate("c/" + ch + "/m/" + target)
	e.waitDrawn(t, "the message 90 back, highlighted", 30*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return lit(rows, target) })
	if cv := e.channelView(ch); cv == nil || !cv.InWindow() {
		t.Fatal("the jump 90 back didn't show a window short of the newest messages")
	}
	var held atomic.Int32 // the newer pages the hook held (recordCalls replaced it once: none)
	calls := e.recordCallsThen(func(method string, f url.Values) (any, bool) {
		if method == "conversations.history" && f.Get("channel") == ch && f.Get("oldest") != "" && f.Get("latest") == "" {
			held.Add(1)
			time.Sleep(300 * time.Millisecond) // the newer page, a moment late
		}
		return nil, false
	}, "conversations.history")
	newer := func() int {
		k := 0
		for _, c := range calls.of("conversations.history", ch, "oldest", "latest") {
			if c != "oldest= latest=" && strings.HasSuffix(c, " latest=") {
				k++
			}
		}
		return k
	}
	for dl := time.Now().Add(15 * time.Second); newer() < 1; {
		if time.Now().After(dl) {
			t.Fatalf("wheeled to the window's end, no newer page was asked: %q", calls.of("conversations.history", ch, "latest", "oldest"))
		}
		e.scroll(e.listPoint(), 3000)
		e.frame()
		time.Sleep(10 * time.Millisecond)
	}
	e.frame()
	rows := e.paneRows("", ch, "")
	if len(rows) == 0 {
		t.Fatal("nothing drawn at the window's end")
	}
	last := rows[len(rows)-1]
	if held.Load() == 0 {
		t.Fatal("the newer page wasn't held: it may land before the reader's place is read")
	}
	e.settle(3 * time.Second) // the page lands and meets the newest messages; no input
	rows = e.paneRows("", ch, "")
	if y, ok := topOf(rows, last.TS); !ok || y != last.Top {
		t.Errorf("the page that met the newest messages moved the reader: %s, the last row in view, went from %d to %d (drawn %v; %s)",
			last.TS, last.Top, y, ok, drawnState(rows))
	}
	if drewRow(rows, newest.TS) {
		t.Errorf("the newest message is drawn after the last page landed: %s", drawnState(rows))
	}
}

// TestAnchorLineKeepsRowAfterScroll is AnchorLayout's setHeight once the
// reader has scrolled: a row ending above the anchor line (64px down) that
// grows moves the list by what it grew, so the row on the line stays where
// it is. Clack kept the first message wholly on screen in place instead,
// so a short row at the top gaining a picture pushed everything under it
// down.
func TestAnchorLineKeepsRowAfterScroll(t *testing.T) {
	e := anchorEnv(t)
	ch := longRead
	newest, _ := e.fs.HistoryAt(ch, 0)
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.settle(500 * time.Millisecond)
	e.scroll(e.listPoint(), -2000) // read back, with room under the screen
	e.settle(500 * time.Millisecond)
	if cv := e.channelView(ch); cv == nil || cv.AtBottom() {
		t.Fatalf("a 2000px wheel up left the list at its end")
	}
	line := e.anchorLine()
	// a short row on screen, then wheeled to the list's top: it ends above
	// the anchor line
	var short messages.SenderView
	rows := e.paneRows("", ch, "")
	for i := 0; i+1 < len(rows); i++ {
		if h := rows[i+1].Top - rows[i].Top; rows[i].Top > 0 && h > 0 && h < line-8 {
			short = rows[i]
			break
		}
	}
	if short.TS == "" {
		t.Fatalf("no row under %dpx tall on screen: %s", line-8, drawnState(rows))
	}
	e.scroll(e.listPoint(), float32(short.Top))
	e.settle(400 * time.Millisecond)
	rows = e.paneRows("", ch, "")
	if y, ok := topOf(rows, short.TS); !ok || y != 0 {
		t.Fatalf("the short row %s isn't at the list's top: %d (%v)", short.TS, y, ok)
	}
	var onLine messages.SenderView
	for _, r := range rows {
		if r.Top <= line && r.Top+1 > 0 && r.TS != short.TS && r.Top > 0 {
			onLine = r // the row across or at the line
		}
	}
	if onLine.TS == "" {
		t.Fatalf("no row on the anchor line: %s", drawnState(rows))
	}
	k := -1
	for i := 0; i < 3000; i++ {
		if m, ok := e.fs.HistoryAt(ch, i); ok && m.TS == short.TS {
			k = i
			break
		}
	}
	m, _ := e.fs.HistoryAt(ch, k)
	e.growWithPicture(ch, m, "anchor-short-row")
	for dl := time.Now().Add(10 * time.Second); ; {
		rows := e.paneRows("", ch, "")
		if y, ok := topOf(rows, short.TS); ok && y < -e.anchorLine() {
			break // it grew upward, past the list's top
		}
		if time.Now().After(dl) {
			y, ok := topOf(rows, onLine.TS)
			t.Fatalf("the short row's picture never pushed it up past the list's top; the row on the line %s went from %d to %d (%v)", onLine.TS, onLine.Top, y, ok)
		}
		e.frame()
		time.Sleep(2 * time.Millisecond)
	}
	if y, ok := topOf(e.paneRows("", ch, ""), onLine.TS); !ok || y != onLine.Top {
		t.Errorf("the row on the anchor line %s moved from %d to %d (%v) when a row above the line grew", onLine.TS, onLine.Top, y, ok)
	}
}

// TestNewMessageNearEndSticks is AnchorLayout's stick-to-bottom inside
// STICKY_EPSILON (getMessageListLayout: half the default row height, 40px
// in the light theme): read back 20px from the end, a new message arrives
// and the list keeps to its end, the new message on screen. Clack stuck
// only when the list was exactly at its end, so the message landed below
// the fold.
func TestNewMessageNearEndSticks(t *testing.T) {
	e := anchorEnv(t)
	ch := longRead
	newest, _ := e.fs.HistoryAt(ch, 0)
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.settle(500 * time.Millisecond)
	cv := e.channelView(ch)
	if cv == nil || !cv.AtBottom() {
		t.Fatal("the conversation didn't open at its end")
	}
	e.scroll(e.listPoint(), -20)
	e.settle(300 * time.Millisecond)
	if cv.AtBottom() {
		t.Fatal("a 20px wheel up left the list at its end")
	}
	ts := fmt.Sprintf("%d.000600", time.Now().Unix())
	raw, _ := json.Marshal(map[string]any{"type": "message", "channel": ch, "user": e.fs.UserIDs()[3], "text": "synthetic new message near the end", "ts": ts})
	e.a.Core().Inject(slack.Event{Type: "message", Channel: json.RawMessage(strconv.Quote(ch)), Raw: raw})
	e.waitDrawn(t, "the new message on screen", 10*time.Second, "", ch, "", func(rows []messages.SenderView) bool {
		y, ok := topOf(rows, ts)
		return ok && y < viewHOf(rows)
	})
	if !cv.AtBottom() {
		t.Errorf("20px from the end when a message arrived: the list didn't keep to its end")
	}
}

// TestNewMessageNearEndSticksDarkClean: STICKY_EPSILON is half the
// default row height of the messages theme, 40px Clean and 30px Compact
// (getMessageListLayout's "light" or "dense", MessagePane's xp33), not the
// color mode: in dark mode a Clean list 35px from its end keeps to it when
// a message arrives. Clack took 30px in dark mode.
func TestNewMessageNearEndSticksDarkClean(t *testing.T) {
	e := anchorEnv(t)
	e.a.th.SetDark(true)
	ch := longRead
	newest, _ := e.fs.HistoryAt(ch, 0)
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.settle(500 * time.Millisecond)
	cv := e.channelView(ch)
	if cv == nil || !cv.AtBottom() {
		t.Fatal("the conversation didn't open at its end")
	}
	e.scroll(e.listPoint(), -float32(e.px(35)))
	e.settle(300 * time.Millisecond)
	if cv.AtBottom() {
		t.Fatal("a 35px wheel up left the list at its end")
	}
	ts := fmt.Sprintf("%d.000700", time.Now().Unix())
	raw, _ := json.Marshal(map[string]any{"type": "message", "channel": ch, "user": e.fs.UserIDs()[3], "text": "synthetic new message 35px from the end", "ts": ts})
	e.a.Core().Inject(slack.Event{Type: "message", Channel: json.RawMessage(strconv.Quote(ch)), Raw: raw})
	e.waitDrawn(t, "the new message on screen", 10*time.Second, "", ch, "", func(rows []messages.SenderView) bool {
		y, ok := topOf(rows, ts)
		return ok && y < viewHOf(rows)
	})
	if !cv.AtBottom() {
		t.Errorf("dark mode, Clean, 35px from the end when a message arrived: the list didn't keep to its end")
	}
}

// TestEmptyComposerPageKeys: MessagePane's document keydown hands PageUp,
// PageDown, Home and End to the message list while the channel's input
// has the focus and is empty (AEjl's onKeyDown): PageUp from the empty
// composer pages the list up, End takes it back to its end. They moved
// the composer's caret, which had nowhere to go.
func TestEmptyComposerPageKeys(t *testing.T) {
	e := anchorEnv(t)
	ch := longRead
	newest, _ := e.fs.HistoryAt(ch, 0)
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.settle(500 * time.Millisecond)
	e.focusComposer(ch, "")
	e.settle(200 * time.Millisecond)
	if f, ok := e.a.convoFor(ch, "").comp.(interface{ Focused() bool }); !ok || !f.Focused() {
		t.Fatal("the composer didn't take the focus")
	}
	cv := e.channelView(ch)
	if cv == nil {
		t.Fatal("no channel view")
	}
	// the list's own PageUp, as the composer hands it over (PageKey)
	cv.PageKey("PageUp")
	e.settle(300 * time.Millisecond)
	if cv.AtBottom() || drewRow(e.paneRows("", ch, ""), newest.TS) {
		t.Fatalf("the list's PageUp (PageKey) didn't page it up: %s", drawnState(e.paneRows("", ch, "")))
	}
	e.key(key.NameEnd, 0)
	e.settle(300 * time.Millisecond)
	if !cv.AtBottom() || !drewRow(e.paneRows("", ch, ""), newest.TS) {
		t.Fatalf("End in the empty composer didn't take the list to its end: %s", drawnState(e.paneRows("", ch, "")))
	}
	e.key(key.NamePageUp, 0)
	e.settle(300 * time.Millisecond)
	if cv.AtBottom() || drewRow(e.paneRows("", ch, ""), newest.TS) {
		t.Errorf("PageUp in the empty composer didn't page the list up: %s", drawnState(e.paneRows("", ch, "")))
	}
}

// betweenTS is a ts between messages k and k+1 back in ch (no message
// has it: a message deleted since, a reply the history never holds), and
// the newer of the two, the message a jump to it lands on.
func (e *perfEnv) betweenTS(t *testing.T, ch string, k int) (missing, next string) {
	t.Helper()
	newer, ok1 := e.fs.HistoryAt(ch, k)
	older, ok2 := e.fs.HistoryAt(ch, k+1)
	if !ok1 || !ok2 {
		t.Fatalf("no messages %d and %d back in %s", k, k+1, ch)
	}
	a, _ := strconv.ParseFloat(older.TS, 64)
	b, _ := strconv.ParseFloat(newer.TS, 64)
	if b-a < 0.002 {
		t.Fatalf("messages %d and %d back in %s are too close for a ts between", k, k+1, ch)
	}
	return strconv.FormatFloat(a+0.001, 'f', 6, 64), newer.TS
}

// TestJumpToMissingMessageLandsOnNext: a link to a message no row holds
// (deleted since) far back in a conversation not loaded yet lands, once
// the window around it is in, on the first message after it, on the
// anchor line (Slack's findTimestampClosestToStartTs: find(timestamps,
// t => t >= startTs)), and nothing is left pending. Clack matched only
// the exact ts, gave the jump up and left the window drawn from its end.
func TestJumpToMissingMessageLandsOnNext(t *testing.T) {
	e := anchorEnv(t)
	ch := "C0FAKE00003" // read: not loaded
	missing, next := e.betweenTS(t, ch, 600)
	e.a.Navigate("c/" + ch + "/m/" + missing)
	e.waitDrawn(t, "the message after the missing one", 30*time.Second, "", ch, "", func(rows []messages.SenderView) bool {
		y, ok := topOf(rows, next)
		return ok && y == e.anchorLine()
	})
	if cv := e.channelView(ch); cv == nil || cv.JumpPending() != "" {
		t.Errorf("the jump is still pending after it landed")
	}
	e.holdsLine(t, "after the jump to a missing message", ch, "", next, time.Second)
}

// TestJumpToMissingInWindowDoesNotClimb: inside a window, a jump to a ts
// no row holds lands on the next message and is done: scroll anchoring
// is on again, so one older page landing above leaves the reader where
// they were, and no more pages follow without input. Clack left such a
// jump pending for good with the list's anchoring off, so each page that
// landed above pulled the view to its top, which asked for the next page,
// climbing to the conversation's first message.
func TestJumpToMissingInWindowDoesNotClimb(t *testing.T) {
	e := anchorEnv(t)
	ch := longRead
	target := plainAt(t, e.fs, ch, 2500)
	e.openAtOld(t, ch, target)
	missing, next := e.betweenTS(t, ch, 2492) // inside the window, newer than the target
	e.a.Navigate("c/" + ch + "/m/" + missing)
	e.waitDrawn(t, "the message after the missing one", 15*time.Second, "", ch, "", func(rows []messages.SenderView) bool {
		y, ok := topOf(rows, next)
		return ok && y == e.anchorLine()
	})
	if cv := e.channelView(ch); cv == nil || cv.JumpPending() != "" {
		t.Fatalf("the jump to a missing message is still pending")
	}
	calls := e.recordCalls("conversations.history")
	older := func() int {
		k := 0
		for _, c := range calls.of("conversations.history", ch, "latest") {
			if c != "latest=" {
				k++
			}
		}
		return k
	}
	for dl := time.Now().Add(15 * time.Second); older() < 1; {
		if time.Now().After(dl) {
			t.Fatalf("scrolling up the window asked for no older page")
		}
		e.scroll(e.listPoint(), -600)
		e.frame()
		time.Sleep(20 * time.Millisecond)
	}
	e.settle(4 * time.Second) // no input
	if n := older(); n > 1 {
		t.Errorf("%d older pages in 4 s after one scroll up: the list climbed by itself", n)
	}
}

// TestHighlightRootFromElsewhereAnchors: a thread opened from elsewhere
// (Activity's Open in home: toThread with highlightRoot) puts the
// conversation's root on the anchor line, wherever the conversation was
// left. MessageList's lazyScroll holds only when the primary was showing
// the same conversation with the root in the range it held (AEjl
// UNSAFE_componentWillReceiveProps: inRange and the same channelId).
// Clack applied the lazy rule from anywhere, against the layout the
// conversation was last drawn with: messages that arrived since had moved
// the root off screen, and the stale layout said it was on it.
func TestHighlightRootFromElsewhereAnchors(t *testing.T) {
	e := anchorEnv(t)
	ch, other := longRead, fakeslack.ThreadPrivateID
	users := e.fs.UserIDs()[1:4]
	root, _ := e.fs.PostQuiet(ch, users[0], "a synthetic thread root near the end")
	reply := e.fs.PostReplyQuiet(ch, root, users[1], "a synthetic reply")
	e.openChannel(ch)
	e.waitDrawn(t, "the root at the end", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, root) })
	e.settle(300 * time.Millisecond)
	e.openChannel(other)
	e.settle(300 * time.Millisecond)
	base := time.Now().Unix() + 5
	for n := 0; n < 15; n++ { // new messages in the conversation meanwhile
		ts := fmt.Sprintf("%d.%06d", base+int64(n), 700)
		raw, _ := json.Marshal(map[string]any{"type": "message", "channel": ch, "user": users[n%3], "text": "a synthetic newer message", "ts": ts})
		e.a.Core().Inject(slack.Event{Type: "message", Channel: json.RawMessage(strconv.Quote(ch)), Raw: raw})
	}
	e.settle(300 * time.Millisecond)
	e.a.OpenAtMessage(ch, reply, root, true) // Activity's Open in home
	e.waitDrawn(t, "the root on the anchor line, highlighted", 15*time.Second, "", ch, "", func(rows []messages.SenderView) bool {
		y, ok := topOf(rows, root)
		return ok && y == e.anchorLine() && lit(rows, root)
	})
}

// TestEnteringWithUnreadsShowsNewest: after a jump that stayed among the
// newest messages, entering the conversation again once it has unreads
// shows the newest messages at the end (determineTimestamps clears the
// scrollmark when it has unreads; no anchor survives a channel switch).
// Clack kept the old place, the jump's message still on the line and the
// new messages below the fold.
func TestEnteringWithUnreadsShowsNewest(t *testing.T) {
	e := anchorEnv(t)
	ch, other := longRead, fakeslack.ThreadPrivateID
	newest, _ := e.fs.HistoryAt(ch, 0)
	target := plainAt(t, e.fs, ch, 30)
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.a.Navigate("c/" + ch + "/m/" + target)
	e.waitDrawn(t, "the message on the anchor line", 15*time.Second, "", ch, "", func(rows []messages.SenderView) bool {
		y, ok := topOf(rows, target)
		return ok && y == e.anchorLine()
	})
	e.openChannel(other)
	e.settle(300 * time.Millisecond)
	ts := fmt.Sprintf("%d.000800", time.Now().Unix()+3)
	raw, _ := json.Marshal(map[string]any{"type": "message", "channel": ch, "user": e.fs.UserIDs()[3], "text": "a synthetic new message", "ts": ts})
	e.a.Core().Inject(slack.Event{Type: "message", Channel: json.RawMessage(strconv.Quote(ch)), Raw: raw})
	e.until("the conversation unread", 10*time.Second, func() bool { return e.a.Core().Count(ch).Unread })
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages, the new one in them", 10*time.Second, "", ch, "", func(rows []messages.SenderView) bool {
		y, ok := topOf(rows, ts)
		return ok && y < viewHOf(rows)
	})
	if cv := e.channelView(ch); cv == nil || !cv.AtBottom() {
		t.Errorf("entered with unreads: the list isn't at its end")
	}
}

// TestUnreadConversationOpensAtNewest: with Mark as read's default
// prefs ("Start me at the newest message, but leave unseen messages
// unread": mark_msgs_read_immediately and start_scroll_at_oldest off) a
// conversation with unread messages opens at its newest, however many
// are unread, and so does entering it again from elsewhere.
// determineTimestamps clears an unread conversation's scrollmark and adds
// no startTs (client-boot eCxs:1838-1863; dYJr gives one only with both
// prefs), and the pane anchors at the end (dxC+ getOffsetForKey(null));
// the unread banner jumps up to the "New" line. Clack opened at the "New"
// line once more than 12 items followed it (a rule from the first WIP).
func TestUnreadConversationOpensAtNewest(t *testing.T) {
	sz := fakeslack.Small
	sz.Unreads = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	ch := fakeslack.UnreadsLaunchID // 31 unread messages
	newest, _ := fs.HistoryAt(ch, 0)
	e.openChannel(ch)
	e.waitDrawn(t, "#unreads-launch", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return len(rows) > 0 })
	e.settle(800 * time.Millisecond)
	if cv := e.channelView(ch); cv == nil || !cv.AtBottom() || !drewRow(e.paneRows("", ch, ""), newest.TS) {
		t.Fatalf("#unreads-launch, 31 unread, didn't open at its newest message: %s", drawnState(e.paneRows("", ch, "")))
	}
	// read back a few screens, look elsewhere, come back: still unread
	for k := 0; k < 6; k++ {
		e.scroll(e.listPoint(), -400)
		e.frame()
	}
	e.settle(300 * time.Millisecond)
	if cv := e.channelView(ch); cv == nil || cv.AtBottom() {
		t.Fatal("wheeling up left the list at its newest")
	}
	e.openChannel(fakeslack.ThreadPrivateID)
	e.settle(300 * time.Millisecond)
	// 15 new messages while the reader is away
	last := ""
	for k := 0; k < 15; k++ {
		last = fmt.Sprintf("%d.%06d", time.Now().Unix()+5, 100+k)
		raw, _ := json.Marshal(map[string]any{"type": "message", "channel": ch, "user": e.fs.UserIDs()[3], "text": fmt.Sprintf("a synthetic new message %d", k), "ts": last})
		e.a.Core().Inject(slack.Event{Type: "message", Channel: json.RawMessage(strconv.Quote(ch)), Raw: raw})
	}
	e.until("#unreads-launch unread", 10*time.Second, func() bool { return e.a.Core().Count(ch).Unread })
	e.openChannel(ch)
	e.waitDrawn(t, "#unreads-launch's newest message", 10*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, last) })
	e.settle(500 * time.Millisecond)
	if cv := e.channelView(ch); cv == nil || !cv.AtBottom() || !drewRow(e.paneRows("", ch, ""), last) {
		t.Errorf("entered #unreads-launch again with its unreads: not at its newest message: %s", drawnState(e.paneRows("", ch, "")))
	}
}

// TestHighlightRootRouteKeepsWindow: a highlightRoot jump (toThread from
// elsewhere) into a conversation showing a window, with unreads, isn't an
// entry without a start: the primary gets the root as its startTs, so the
// window isn't left for the newest messages first (determineTimestamps
// clears the scrollmark only with no startTs). Clack entered the
// conversation as from the sidebar, drew its newest messages, then opened
// the window again.
func TestHighlightRootRouteKeepsWindow(t *testing.T) {
	e := anchorEnv(t)
	ch, other := longRead, fakeslack.ThreadPrivateID
	target := plainAt(t, e.fs, ch, 2500)
	newest, _ := e.fs.HistoryAt(ch, 0)
	e.openAtOld(t, ch, target)
	e.openChannel(other)
	e.settle(300 * time.Millisecond)
	ts := fmt.Sprintf("%d.000900", time.Now().Unix()+3)
	raw, _ := json.Marshal(map[string]any{"type": "message", "channel": ch, "user": e.fs.UserIDs()[3], "text": "a synthetic new message", "ts": ts})
	e.a.Core().Inject(slack.Event{Type: "message", Channel: json.RawMessage(strconv.Quote(ch)), Raw: raw})
	e.until("the conversation unread", 10*time.Second, func() bool { return e.a.Core().Count(ch).Unread })
	e.a.OpenAtMessage(ch, target, target, true) // the message as a thread's root, highlightRoot
	for dl := time.Now().Add(15 * time.Second); ; {
		rows := e.paneRows("", ch, "")
		if drewRow(rows, newest.TS) || drewRow(rows, ts) {
			t.Fatalf("the highlightRoot jump drew the newest messages first: %s", drawnState(rows))
		}
		if lit(rows, target) {
			break
		}
		if time.Now().After(dl) {
			t.Fatalf("the root never drew highlighted: %s", drawnState(rows))
		}
		e.frame()
		time.Sleep(time.Millisecond)
	}
	if cv := e.channelView(ch); cv == nil || !cv.InWindow() {
		t.Errorf("after the highlightRoot jump the list left the window")
	}
}

// TestPageKeysScrollTheList is BaseKeyboardNavigableList's PageUp and End
// (client-boot FOmE) with the message list focused: PageUp scrolls a page
// up and selects the first message in view, End goes back to the end and
// selects the last. Clack's list took only the arrows.
func TestPageKeysScrollTheList(t *testing.T) {
	e := anchorEnv(t)
	ch := longRead
	newest, _ := e.fs.HistoryAt(ch, 0)
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.a.FocusMessage(ch, newest.TS)
	sel := func() string {
		if l, ok := e.a.convoFor(ch, "").list.(interface{ KeyboardSelected() string }); ok {
			return l.KeyboardSelected()
		}
		return ""
	}
	e.until("the list focused at the newest message", 10*time.Second, func() bool { return sel() == newest.TS })
	e.key(key.NamePageUp, 0)
	e.settle(300 * time.Millisecond)
	rows := e.paneRows("", ch, "")
	if drewRow(rows, newest.TS) {
		t.Fatalf("PageUp left the newest message on screen: %s", drawnState(rows))
	}
	if s := sel(); s == newest.TS || !drewRow(rows, s) {
		t.Errorf("after PageUp the selection is %s; want the first message in view (%s)", s, drawnState(rows))
	}
	e.key(key.NameEnd, 0)
	e.settle(300 * time.Millisecond)
	if cv := e.channelView(ch); cv == nil || !cv.AtBottom() || !drewRow(e.paneRows("", ch, ""), newest.TS) {
		t.Errorf("End didn't take the list back to its end")
	}
	if s := sel(); s != newest.TS {
		t.Errorf("after End the selection is %s; want the last message, %s", s, newest.TS)
	}
}

// TestArchivedTombstoneJumpScrollsBothWays is the test Karim's capture
// needed ("i cant scroll up from this thread even tho theres other
// stuff"): a link into an archived channel's thread whose root was
// deleted (a tombstone with 40 replies), the thread being the channel's
// last discussion, so the window around the root reaches the newest
// message and joins the conversation's newest messages. From the root on
// the anchor line, scrolling up loads and draws the pages before it, and
// scrolling back down reaches the channel's last message, its archive, at
// the list's end.
func TestArchivedTombstoneJumpScrollsBothWays(t *testing.T) {
	e := anchorEnv(t)
	ch, root := fakeslack.TombstoneNearID, fakeslack.TombstoneNearRootTS
	e.a.OpenAtMessage(ch, root, root, true)
	e.waitDrawn(t, "the tombstone root on the anchor line", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool {
		y, ok := topOf(rows, root)
		return ok && y == e.anchorLine()
	})
	far := fakeslack.TombstoneNearOlderTS(fakeslack.TombstoneOlder - 70) // two pages past the window's
	reached := func(rows []messages.SenderView) bool {
		for _, r := range rows {
			if r.TS == far || slackTSBefore(r.TS, far) {
				return true
			}
		}
		return false
	}
	calls := e.recordCalls("conversations.history")
	for dl := time.Now().Add(40 * time.Second); !reached(e.paneRows("", ch, "")); {
		if time.Now().After(dl) {
			t.Fatalf("scrolling up from the root never drew %s or anything older: drew %s; conversations.history %q",
				far, drawnState(e.paneRows("", ch, "")), calls.of("conversations.history", ch, "latest", "oldest", "limit"))
		}
		e.scroll(e.primaryPoint(), -600)
		e.frame()
		time.Sleep(20 * time.Millisecond)
	}
	archive := fakeslack.TombstoneNearArchiveTS()
	for dl := time.Now().Add(40 * time.Second); ; {
		rows := e.paneRows("", ch, "")
		if cv := e.channelView(ch); cv != nil && cv.AtBottom() && drewRow(rows, archive) {
			break
		}
		if time.Now().After(dl) {
			t.Fatalf("scrolling down never reached the channel's last message %s at the end: drew %s", archive, drawnState(rows))
		}
		e.scroll(e.primaryPoint(), 600)
		e.frame()
		time.Sleep(20 * time.Millisecond)
	}
}

// TestFlashEndsWhenRowLeaves: a jumped-to message scrolled out of the list
// while it flashes ends its flash for good (its MessageBackground unmounts:
// componentWillUnmount, rFp4), so scrolling straight back finds it plain.
// Clack's flash ran on the clock wherever the row went.
func TestFlashEndsWhenRowLeaves(t *testing.T) {
	e := anchorEnv(t)
	ch := longRead
	newest, _ := e.fs.HistoryAt(ch, 0)
	target := plainAt(t, e.fs, ch, 40)
	e.openChannel(ch)
	e.waitDrawn(t, "the newest messages", 20*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return drewRow(rows, newest.TS) })
	e.a.Navigate("c/" + ch + "/m/" + target)
	e.waitDrawn(t, "the message, highlighted", 15*time.Second, "", ch, "", func(rows []messages.SenderView) bool { return lit(rows, target) })
	e.scroll(e.listPoint(), 4000) // away: the row leaves the list
	e.settle(150 * time.Millisecond)
	if drewRow(e.paneRows("", ch, ""), target) {
		t.Fatalf("a 4000px wheel down left the message on screen")
	}
	for dl := time.Now().Add(2 * time.Second); !drewRow(e.paneRows("", ch, ""), target); { // straight back, inside the 3 s
		if time.Now().After(dl) {
			t.Fatalf("scrolling back up never brought the message back on screen")
		}
		e.scroll(e.listPoint(), -300)
		e.frame()
		e.frame()
	}
	if rows := e.paneRows("", ch, ""); lit(rows, target) {
		t.Errorf("back on screen within 3 s, the message still flashes: its row left the list, which ends the flash")
	}
}

// Your own new message through the window (W43): Enter in a channel's
// composer, with the list at its unread line or read back in its
// history, brings the list to the sent message, its row right over the
// composer (Slack's sendMessage jumpToTimestamp, messages.placeSendJump);
// Enter in a long thread's reply box brings the pane to its end, the
// reply 12px over the box (ThreadView.JumpToOwnSend). Someone else's
// message while you read back leaves the list where it is.

// ownSendList is ch's message list.
func (e *perfEnv) ownSendList(ch string) *messages.ChannelView {
	e.tb.Helper()
	if c := e.a.convos[ch+"/"]; c != nil {
		if l, ok := c.list.(channelList); ok {
			return l.ChannelView
		}
	}
	e.tb.Fatalf("no message list for %s", ch)
	return nil
}

// sentTS is the ts core holds for the newest message with text in ch.
func (e *perfEnv) sentTS(ch, text string) string {
	if tl := e.a.data.core.S.Timeline(ch); tl != nil {
		for i := len(tl.Msgs) - 1; i >= 0; i-- {
			if tl.Msgs[i].Text == text {
				return tl.Msgs[i].TS
			}
		}
	}
	return ""
}

// newestShown is the newest message row on screen (the bottom spacer
// isn't one).
func newestShown(rows []messages.RowY) (messages.RowY, bool) {
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].Key != "bottomSpacer" {
			return rows[i], true
		}
	}
	return messages.RowY{}, false
}

// sendOwn types text into ch's composer and presses Enter, then waits for
// the list to settle on the confirmed message and checks it is the newest
// row, slackGap over the composer.
func (e *perfEnv) sendOwn(t *testing.T, ch, text string) {
	t.Helper()
	e.channelComposer(ch) // clicked: the focus
	e.typeText(text)
	e.frame()
	e.key(key.NameReturn, 0)
	e.frame()
	v := e.ownSendList(ch)
	e.until("the list at the sent message", 15*time.Second, func() bool {
		r, ok := newestShown(v.VisibleRows())
		ts := e.sentTS(ch, text)
		return ok && ts != "" && r.Key == ts && v.AtBottom()
	})
	e.settle(300 * time.Millisecond)
	if !v.AtBottom() {
		t.Errorf("the list left the sent message")
	}
	bottom, ok := v.NewestRowBottom()
	if c := e.a.convos[ch+"/"]; !ok || c.compRect.Min.Y-bottom != slackGap {
		t.Errorf("the sent message ends at %d (on screen %v), %d px over the composer, want %d", bottom, ok, c.compRect.Min.Y-bottom, slackGap)
	}
}

func TestOwnSendJumpsToNewest(t *testing.T) {
	t.Run("history read back", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { fs.Close() })
		e := startEnv(t, fs, t.TempDir())
		e.waitReady()
		ch := fs.ChannelIDs()[2]
		e.openChannel(ch)
		e.until("the channel's history", 20*time.Second, func() bool { return e.loadedMessages(ch) > 0 })
		e.settle(800 * time.Millisecond)
		e.toLatest()
		for i := 0; i < 6; i++ {
			e.scroll(e.listPoint(), -400)
			e.frame()
		}
		e.settle(500 * time.Millisecond)
		v := e.ownSendList(ch)
		if v.AtBottom() {
			t.Fatal("the wheel didn't scroll the list up")
		}

		// someone else's message: the list stays where you read (its ts
		// is now, as the fake's chat.postMessage stamps the next one)
		first := v.VisibleRows()[0]
		now := time.Now()
		ts := fmt.Sprintf("%d.%06d", now.Unix(), now.Nanosecond()/1000)
		raw, _ := json.Marshal(map[string]any{"type": "message", "channel": ch, "user": "U0FAKE00009", "text": "meanwhile", "ts": ts, "event_ts": ts})
		e.a.data.core.Inject(slack.Event{Type: "message", Raw: raw, Channel: json.RawMessage(strconv.Quote(ch))})
		e.until("their message", 10*time.Second, func() bool { return e.sentTS(ch, "meanwhile") == ts })
		e.settle(300 * time.Millisecond)
		if got := v.VisibleRows()[0]; got != first {
			t.Errorf("their message moved the list: %+v, before %+v", got, first)
		}
		if v.AtBottom() {
			t.Errorf("their message took the list to its newest")
		}

		e.sendOwn(t, ch, "sent while reading history")
	})

	t.Run("the unread line", func(t *testing.T) {
		sz := fakeslack.Small
		sz.Unreads = true
		fs, err := fakeslack.Start(sz)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { fs.Close() })
		e := startEnv(t, fs, t.TempDir())
		e.waitReady()
		ch := fakeslack.UnreadsLaunchID // 31 unread messages
		e.openChannel(ch)
		e.until("the channel's history", 20*time.Second, func() bool { return e.loadedMessages(ch) > 0 })
		e.settle(800 * time.Millisecond)
		v := e.ownSendList(ch)
		if !v.AtBottom() {
			t.Fatal("#unreads-launch didn't open at its newest message (Mark as read's default prefs)")
		}
		// the reader goes up to the unread line
		line := func() bool {
			for _, r := range v.VisibleRows() {
				if r.Key == "unread" {
					return true
				}
			}
			return false
		}
		for dl := time.Now().Add(10 * time.Second); !line(); {
			if time.Now().After(dl) {
				t.Fatal("wheeling up never brought #unreads-launch's unread line into view")
			}
			e.scroll(e.listPoint(), -300)
			e.frame()
			time.Sleep(10 * time.Millisecond)
		}
		e.settle(300 * time.Millisecond)
		if v.AtBottom() {
			t.Fatal("the unread line in view, and the list at its newest")
		}
		e.sendOwn(t, ch, "sent from the unread line")
	})
}

func TestOwnReplyJumpsToTheEnd(t *testing.T) {
	e := threadsAuditEnv(t, false)
	ch, root := fakeslack.ThreadsAuditChannel, fakeslack.ThreadsAuditLong
	e.openChannel(ch)
	e.a.OpenThread(ch, root)
	var tv *messages.ThreadView
	e.until("the thread's replies", 15*time.Second, func() bool {
		tv = e.threadView(ch, root)
		rs, _ := e.a.data.core.S.Thread(ch, root)
		return tv != nil && len(rs) >= 40 && !replyBoxRect(e.a.convoFor(ch, root)).Empty()
	})
	e.settle(800 * time.Millisecond)
	if _, ok := tv.NewestRowBottom(); ok {
		t.Fatal("the 40-reply thread you don't follow opened with its newest reply on screen")
	}
	c := e.a.convoFor(ch, root)
	// the reply box is the thread list's last row, out of view with the
	// thread at its root: it takes the focus as the reply bar's open gives
	// it (focusInput), and typing brings it into view
	c.comp.Focus()
	e.frame()
	e.frame()
	const text = "a reply from the reply box"
	e.typeText(text)
	e.frame()
	e.key(key.NameReturn, 0)
	e.frame()
	sent := func() bool {
		rs, _ := e.a.data.core.S.Thread(ch, root)
		return len(rs) > 0 && rs[len(rs)-1].Text == text
	}
	e.until("the reply at the end", 15*time.Second, func() bool {
		_, ok := tv.NewestRowBottom()
		return ok && sent()
	})
	e.settle(300 * time.Millisecond)
	bottom, ok := tv.NewestRowBottom()
	box := replyBoxRect(c)
	if !ok || box.Min.Y-bottom != slackThreadGap {
		t.Errorf("the reply ends at %d (on screen %v), %d px over the reply box, want %d", bottom, ok, box.Min.Y-bottom, slackThreadGap)
	}
}

// desktop_history_recents_read (Fpm/ Q, on for the account): the history
// menu and the History dialog read the client's recents merged with
// visits.list (qsEE B7). A visit newer than a place's newest recent moves
// the place up; one older changes nothing; a known conversation the
// recents lack is added; an unknown one, a file and anything before Clear
// history are left out. Opening the menu refreshes visits.list unless its
// last answer is under a minute old. Off, the recents alone, as before.
func TestHistoryMenuMergesVisits(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	ca := core.New(slack.New(fs.Creds()), store.New(""))
	a := &App{}
	a.data = &backend{core: ca, app: a}
	a.data.m.Convs = map[string]*convInfo{
		"C1": {ID: "C1", Name: "general", Kind: "channel"},
		"G1": {ID: "G1", Name: "secret", Kind: "private"},
		"D1": {ID: "D1", Name: "Ada Example", Kind: "im", User: "U1"},
		"C2": {ID: "C2", Name: "random", Kind: "channel"},
	}
	now := time.Now()
	ms := func(d time.Duration) int64 { return now.Add(d).UnixMilli() }
	a.router.recents = []visit{
		{Route: "c/C1", At: now.Add(-time.Minute)},
		{Route: "activity", At: now.Add(-2 * time.Minute)},
		{Route: "c/G1", At: now.Add(-3 * time.Minute)},
		{Route: "c/D1", At: now.Add(-4 * time.Minute)},
	}
	fs.SetVisits(
		fakeslack.Visit{EntityID: "D1", EntityType: "dm", LastMS: ms(-10 * time.Second)},                     // newer than its recent: first
		fakeslack.Visit{EntityID: "C2", EntityType: "channel", LastMS: ms(-90 * time.Second)},                // not in the recents, known: added
		fakeslack.Visit{EntityID: "C1", EntityType: "channel", LastMS: ms(-10 * time.Minute)},                // older than its recent: no change
		fakeslack.Visit{EntityID: "C9", EntityType: "channel", LastMS: ms(-20 * time.Second)},                // unknown: left out
		fakeslack.Visit{EntityID: "F0FILE0001", EntityType: "file", LastMS: ms(-30 * time.Second)},           // a file: left out
		fakeslack.Visit{EntityID: "G1", EntityType: "thread", ThreadTS: "1.2", LastMS: ms(-5 * time.Second)}, // a thread: its channel
	)
	labels := func() string {
		var out []string
		for _, it := range a.historyItems()[1:] {
			out = append(out, it.Label)
		}
		return strings.Join(out, "|")
	}

	ca.SetExperimentGroup("desktop_history_recents_read", "on")
	if !ca.RefreshHistoryVisits(t.Context()) {
		t.Fatal("RefreshHistoryVisits didn't call visits.list with the experiment on")
	}
	if got, want := labels(), "#secret|Ada Example|#general|#random|Activity"; got != want {
		t.Errorf("merged history %q, want %q", got, want)
	}
	n := len(fs.VisitForms("visits.list"))
	if ca.RefreshHistoryVisits(t.Context()) || len(fs.VisitForms("visits.list")) != n {
		t.Error("a refresh under a minute after the last answer called visits.list again")
	}
	// the dialog reads the same merge
	var rows []string
	for _, r := range a.historyDialogRows(a.historyPlaces(0)) {
		if r.entry != nil {
			rows = append(rows, r.entry.label)
		}
	}
	if got := strings.Join(rows, "|"); got != "#secret|Ada Example|#general|#random|Activity" {
		t.Errorf("History dialog %q", got)
	}
	// Clear history: visits from before it no longer count
	a.router.ClearRecents()
	if got := labels(); got != "" {
		t.Errorf("after Clear history %q, want nothing", got)
	}

	// off: the recents alone
	a.router.recents = []visit{{Route: "c/C1", At: now.Add(-time.Minute)}, {Route: "c/D1", At: now.Add(-4 * time.Minute)}}
	a.router.cleared = time.Time{}
	ca.SetExperimentGroup("desktop_history_recents_read", "off")
	if got := labels(); got != "#general|Ada Example" {
		t.Errorf("off: %q, want the recents alone", got)
	}
	if ca.RefreshHistoryVisits(t.Context()) {
		t.Error("off: RefreshHistoryVisits called visits.list")
	}
}

// The views and navigation experiments in the shell (docs/EXPERIMENTS.md):
// the secondary column's width (secondary_width.go) and the history menu
// (history_menu.go), in every group Slack's code tells apart.

func expNavApp(t *testing.T, groups map[string]string) (*App, *core.App) {
	t.Helper()
	ca := core.New(slack.New(slack.Creds{Token: "xoxc-test"}), store.New(""))
	for k, v := range groups {
		ca.SetExperimentGroup(k, v)
	}
	a := &App{}
	a.data = &backend{core: ca, app: a}
	a.data.m.Convs = map[string]*convInfo{
		"C1": {ID: "C1", Name: "general", Kind: "channel"},
		"G1": {ID: "G1", Name: "secret", Kind: "private"},
		"D1": {ID: "D1", Name: "Ada Example", Kind: "im", User: "U1"},
	}
	return a, ca
}

func TestScrolling(t *testing.T) {
	t.Run("SecondaryColumnGroups", testSecondaryColumnGroups)
	t.Run("HistoryMenuGroups", testHistoryMenuGroups)
	t.Run("HistoryDialogRows", testHistoryDialogRows)
	t.Run("HistoryOSLabels", testHistoryOSLabels)
	t.Run("KeyboardShortcutsPane", testKeyboardShortcutsPane)
	t.Run("ThreadsEnterFocusesChannelRoot", testThreadsEnterFocusesChannelRoot)
}

// aTtQ hW and the squish (xeD9) in secondaryWidth, at 1px per dp: an
// 1100px panel beside a 260px sidebar.
func testSecondaryColumnGroups(t *testing.T) {
	gtx := layout.Context{}
	gtx.Metric.PxPerDp = 1
	cases := []struct {
		name   string
		groups map[string]string
		route  Route
		panel  int
		manual int
		want   int
	}{
		// nested + secondary_view_default_width: 40% of the region
		{"default width", map[string]string{"nested_secondary_view": "on", "secondary_view_default_width": "on"}, "c/C1", 1100, 0, 440},
		// nested alone: 30% of the space beside the rail (1360)
		{"nested", map[string]string{"nested_secondary_view": "on", "secondary_view_default_width": ""}, "c/C1", 1100, 0, 408},
		// k5 needs the nested view
		{"width without nested", map[string]string{"nested_secondary_view": "control", "secondary_view_default_width": "on"}, "c/C1", 1100, 0, 408},
		// neither: still 30%, and at least 300
		{"neither", map[string]string{"nested_secondary_view": "", "secondary_view_default_width": ""}, "c/C1", 700, 0, 300},
		// agentic_ia turns the nested view off (kl02 W7)
		{"agentic", map[string]string{"nested_secondary_view": "on", "secondary_view_default_width": "on", "agentic_ia": "on"}, "c/C1", 1100, 0, 408},
		// the squish: a nested column gives way down to 260 beside a 300 primary
		{"nested squish", map[string]string{"nested_secondary_view": "on", "secondary_view_default_width": "on"}, "c/C1", 560, 0, 260},
		// a plain one takes what is left beside 300
		{"plain squish", map[string]string{"nested_secondary_view": ""}, "c/C1", 580, 0, 280},
		// the Activity tab: half the region (Activity has no sidebar)
		{"activity", map[string]string{"nested_secondary_view": "on", "secondary_view_default_width": "on"}, "activity", 1100, 0, 550},
		// a dragged width past the region: nested, the region less the primary's 300
		{"manual nested", map[string]string{"nested_secondary_view": "on"}, "c/C1", 1100, 1400, 800},
		// plain: at most 1000, then the squish
		{"manual plain", map[string]string{"nested_secondary_view": ""}, "c/C1", 1500, 1400, 1000},
	}
	for _, c := range cases {
		a, _ := expNavApp(t, c.groups)
		a.sidebar.width = 260
		a.router.Push(c.route)
		a.secondary.width = c.manual
		if got := a.secondaryWidth(gtx, c.panel); got != c.want {
			t.Errorf("%s: width %d, want %d", c.name, got, c.want)
		}
	}
}

// historyLabels renders HistoryButtons' template.
func historyLabels(items []popups.MenuItem) string {
	var out []string
	for _, it := range items {
		switch {
		case it.Header != "":
			out = append(out, "["+it.Header+"]")
		case it.Separator:
			out = append(out, "---")
		default:
			out = append(out, it.Label)
		}
	}
	return strings.Join(out, "|")
}

// HistoryButtons: "Recent", one row per place, newest first (the current
// one too), 15 places, or 25 with desktop_history_menu, then "Show more"
// when there are more; the empty Home view isn't a place.
func testHistoryMenuGroups(t *testing.T) {
	for _, g := range []string{"on", "", "control"} {
		a, _ := expNavApp(t, map[string]string{"desktop_history_menu": g})
		for _, r := range []Route{"home", "c/C1", "c/C1/t/1.2", "activity", "c/D1", "c/G1", "threads", "search?q=lunch", "c/C1", "c/UNKNOWN"} {
			a.router.Push(r)
		}
		want := "[Recent]|#general|lunch|All Threads|#secret|Ada Example|Activity"
		if got := historyLabels(a.historyItems()); got != want {
			t.Errorf("%q: %s, want %s", g, got, want)
		}
		for i := range 30 {
			a.router.Push(Route("search?q=s" + strconv.Itoa(i)))
		}
		max := 15
		if g == "on" {
			max = 25
		}
		items := a.historyItems()
		if n := len(items) - 3; n != max || items[len(items)-1].Label != "Show more" || !items[len(items)-2].Separator {
			t.Errorf("%q: %d places (%s), want %d and Show more", g, n, historyLabels(items), max)
		}
		if items[1].Label != "s29" {
			t.Errorf("%q: first place %q", g, items[1].Label)
		}
	}
}

// ModalMoreHistory: every place under its day's {date_pretty} header, a
// separator between days; Clear history empties the recents.
func testHistoryDialogRows(t *testing.T) {
	a, _ := expNavApp(t, nil)
	t0 := time.Now()
	now := time.Date(t0.Year(), t0.Month(), t0.Day(), 12, 0, 0, 0, t0.Location()) // today, whatever the hour
	day := 24 * time.Hour
	a.router.recents = []visit{
		{Route: "c/C1", At: now},
		{Route: "activity", At: now.Add(-time.Minute)},
		{Route: "c/D1", At: now.Add(-day)},
		{Route: "c/C1/t/1.2", At: now.Add(-day)}, // the same place as c/C1: not again
		{Route: "drafts", At: now.Add(-3 * day)},
	}
	var got []string
	for _, r := range a.historyDialogRows(a.historyPlaces(0)) {
		switch {
		case r.sep:
			got = append(got, "---")
		case r.header != "":
			got = append(got, "["+r.header+"]")
		default:
			got = append(got, r.entry.label)
		}
	}
	old := now.Add(-3 * day)
	want := "[Today]|#general|Activity|---|[Yesterday]|Ada Example|---|[" + old.Format("January ") + strconv.Itoa(old.Day())
	if j := strings.Join(got, "|"); !strings.HasPrefix(j, want) || !strings.HasSuffix(j, "]|Drafts & sent") {
		t.Errorf("rows %s", j)
	}
	a.router.ClearRecents()
	if len(a.historyPlaces(0)) != 0 {
		t.Error("Clear history left places")
	}
}

// The desktop History menu's labels: past 70 characters, the first 70 and
// "...".
func testHistoryOSLabels(t *testing.T) {
	long := strings.Repeat("é", 71)
	if got := historyOSLabelText(long); got != strings.Repeat("é", 70)+"..." {
		t.Errorf("label %q", got)
	}
	if got := historyOSLabelText("short"); got != "short" {
		t.Errorf("label %q", got)
	}
}

// ⌘/ (Ctrl+/) toggles Slack's Keyboard Shortcuts pane in the secondary
// column; a row with an id runs its shortcut (executeKeyboardShortcut).
func testKeyboardShortcutsPane(t *testing.T) {
	a, _ := expNavApp(t, nil)
	bound := false
	for _, b := range a.defaultShortcuts().list {
		if b.name == "/" && b.mods == shortcut.Mod() && b.desc == "Keyboard shortcuts" {
			bound = true
		}
	}
	if !bound {
		t.Error("no Mod+/ binding")
	}
	a.showShortcutsHelp() // Help > Keyboard Shortcuts
	if a.secondary.kind != secShortcuts || a.secondary.view == nil {
		t.Fatalf("secondary %v after Keyboard Shortcuts", a.secondary.kind)
	}
	if _, ok := a.secondary.view.(*views.KeyboardShortcuts); !ok {
		t.Errorf("view %T", a.secondary.view)
	}
	a.toggleKeyboardShortcuts()
	if a.secondary.kind != secNone {
		t.Errorf("a second toggle left %v", a.secondary.kind)
	}
	o := a.shortcutListOpts()
	if o.ActivityTab == nil || !o.ActivityTab("activity-inbox") || o.UpToEdit {
		t.Errorf("list opts %+v", o)
	}
	a.RunShortcut("open_all_threads", "")
	if a.router.Current() != "threads" {
		t.Errorf("open_all_threads went to %q", a.router.Current())
	}
}

// gesture plays a trackpad gesture: steps of (dx, dy) finger travel in pt,
// each also delivered as Gio scroll with left of its horizontal part left
// over by the views (1 = nothing consumed). Natural scrolling (content
// follows the fingers): Gio's Scroll.X is minus the finger travel.
type swipeScript struct {
	steps   [][2]float32
	left    float32
	enabled bool
	noEnd   bool
	cancel  bool
}

func (g swipeScript) play(s *swiper, t0 time.Duration, wall time.Time) (time.Duration, time.Time) {
	t := t0
	for i, st := range g.steps {
		ph := swipeChanged
		if i == 0 {
			ph = swipeBegan
		}
		s.raw(swipeSample{t: t, phase: ph, dx: st[0], dy: st[1], inverted: true, enabled: g.enabled}, wall)
		if st[0] != 0 && g.left > 0 {
			s.leftover(t, -st[0]*g.left*2, 2) // 2 px per pt (Retina)
		}
		t += 8 * time.Millisecond
		wall = wall.Add(8 * time.Millisecond)
	}
	if !g.noEnd {
		ph := swipeEnded
		if g.cancel {
			ph = swipeCancelled
		}
		s.raw(swipeSample{t: t, phase: ph, inverted: true, enabled: g.enabled}, wall)
	}
	return t, wall
}

func repeat(n int, dx, dy float32) [][2]float32 {
	out := make([][2]float32, n)
	for i := range out {
		out[i] = [2]float32{dx, dy}
	}
	return out
}

// settle polls once the gesture has settled and returns the navigation.
func settle(s *swiper, wall time.Time) int {
	if st := s.poll(wall); st.nav != 0 {
		return st.nav
	}
	return s.poll(wall.Add(swipeSettle + time.Millisecond)).nav
}

func TestSwipeCases(t *testing.T) {
	t.Run("Threshold", testSwipeThreshold)
	t.Run("WaitsForFingersAndSettle", testSwipeWaitsForFingersAndSettle)
	t.Run("IgnoresMomentumAndWheels", testSwipeIgnoresMomentumAndWheels)
}

func testSwipeThreshold(t *testing.T) {
	cases := []struct {
		name string
		g    swipeScript
		want int
	}{
		{"fingers right over-scroll goes back", swipeScript{steps: repeat(15, 10, 0.5), left: 1, enabled: true}, -1},
		{"fingers left goes forward", swipeScript{steps: repeat(15, -10, 0), left: 1, enabled: true}, 1},
		{"short swipe", swipeScript{steps: repeat(8, 10, 0), left: 1, enabled: true}, 0},
		{"vertical scroll with sideways drift", swipeScript{steps: repeat(30, 4.5, 10), left: 1, enabled: true}, 0},
		{"diagonal", swipeScript{steps: repeat(20, 10, 6), left: 1, enabled: true}, 0},
		{"starts vertical, then sideways", swipeScript{steps: append(repeat(2, 0, 6), repeat(20, 10, 0)...), left: 1, enabled: true}, 0},
		{"a sideways scroller took it", swipeScript{steps: repeat(20, 10, 0), left: 0, enabled: true}, 0},
		{"a sideways scroller took half", swipeScript{steps: repeat(20, 10, 0), left: 0.5, enabled: true}, 0},
		{"swipe between pages is off", swipeScript{steps: repeat(20, 10, 0), left: 1, enabled: false}, 0},
		{"cancelled", swipeScript{steps: repeat(20, 10, 0), left: 1, enabled: true, cancel: true}, 0},
		{"there and back again", swipeScript{steps: append(repeat(15, 10, 0), repeat(12, -10, 0)...), left: 1, enabled: true}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var s swiper
			_, wall := c.g.play(&s, time.Second, time.Unix(100, 0))
			if got := settle(&s, wall); got != c.want {
				t.Fatalf("nav %d, want %d", got, c.want)
			}
			if again := s.poll(wall.Add(time.Second)).nav; again != 0 {
				t.Fatalf("navigated twice (%d)", again)
			}
		})
	}
}

func testSwipeWaitsForFingersAndSettle(t *testing.T) {
	var s swiper
	g := swipeScript{steps: repeat(15, 10, 0), left: 1, enabled: true, noEnd: true}
	tEnd, wall := g.play(&s, time.Second, time.Unix(100, 0))
	st := s.poll(wall)
	if st.nav != 0 {
		t.Fatal("navigated before the fingers lifted")
	}
	if st.dir != -1 || st.progress < 1 {
		t.Fatalf("overlay %+v, want back at full progress", st)
	}
	s.raw(swipeSample{t: tEnd, phase: swipeEnded, inverted: true, enabled: true}, wall)
	if st := s.poll(wall); st.nav != 0 || st.wake.IsZero() {
		t.Fatalf("settling: %+v (want no nav yet and a wake-up)", st)
	}
	if st := s.poll(wall.Add(swipeSettle)); st.nav != -1 {
		t.Fatalf("after settling: %+v", st)
	}
}

// Momentum scroll after the fingers lift isn't part of the gesture, and a
// mouse wheel (no raw samples at all) never swipes.
func testSwipeIgnoresMomentumAndWheels(t *testing.T) {
	var s swiper
	g := swipeScript{steps: repeat(8, 10, 0), left: 1, enabled: true}
	tEnd, wall := g.play(&s, time.Second, time.Unix(100, 0))
	for i := 1; i <= 30; i++ { // momentum: left over, after the end
		s.leftover(tEnd+time.Duration(i)*8*time.Millisecond, -40, 2)
	}
	if got := settle(&s, wall); got != 0 {
		t.Fatalf("momentum completed a short swipe: %d", got)
	}
	var w swiper
	for i := 0; i < 50; i++ {
		w.leftover(time.Duration(i)*time.Millisecond, -100, 1)
	}
	if got := settle(&w, time.Unix(100, 0)); got != 0 {
		t.Fatalf("wheel navigated: %d", got)
	}
}

func TestNavBindingsCases(t *testing.T) {
	t.Run("Bindings", testNavBindings)
	t.Run("KeysAndMouseButtons", testNavKeysAndMouseButtons)
	t.Run("GesturesGetLeftoverScroll", testNavGesturesGetLeftoverScroll)
}

// testNavBindings: Slack's history keys per platform.
func testNavBindings(t *testing.T) {
	type k struct {
		n key.Name
		m key.Modifiers
	}
	want := map[string]map[k]int{
		"darwin":  {{"[", key.ModCommand}: -1, {"]", key.ModCommand}: 1},
		"linux":   {{"[", key.ModCtrl}: -1, {"]", key.ModCtrl}: 1, {key.NameLeftArrow, key.ModAlt}: -1, {key.NameRightArrow, key.ModAlt}: 1},
		"windows": {{"[", key.ModCtrl}: -1, {"]", key.ModCtrl}: 1, {key.NameLeftArrow, key.ModAlt}: -1, {key.NameRightArrow, key.ModAlt}: 1},
	}
	for goos, w := range want {
		got := map[k]int{}
		for _, b := range navBindings(goos) {
			got[k{b.name, b.mods}] = b.dir
		}
		if len(got) != len(w) {
			t.Errorf("%s: %v, want %v", goos, got, w)
		}
		for kk, d := range w {
			if got[kk] != d {
				t.Errorf("%s: %v+%q = %d, want %d", goos, kk.m, kk.n, got[kk], d)
			}
		}
	}
	// Option+←/→ edit text on macOS: not history keys there
	for _, b := range navBindings("darwin") {
		if b.mods&key.ModAlt != 0 {
			t.Errorf("darwin binds %v+%q", b.mods, b.name)
		}
	}
}

// navTestApp is an App with history and nothing else, for the input tests.
func navTestApp(t *testing.T) *App {
	a := New(Options{ConfigDir: t.TempDir()}, nil)
	for _, r := range []string{"c/C1", "c/C2", "c/C3"} {
		a.router.Push(Route(r))
	}
	return a
}

type navFrame struct {
	a   *App
	r   input.Router
	ops op.Ops
}

// frame runs the parts of App.frame that route history input: the swipe
// ancestor, the root pointer handler and the shortcuts.
func (f *navFrame) frame() {
	f.ops.Reset()
	gtx := layout.Context{Ops: &f.ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(800, 600)), Source: f.r.Source(), Now: time.Now()}
	area := f.a.navGestures(gtx)
	f.a.readRootPointer(gtx)
	f.a.keys.process(gtx, f.a)
	f.a.rootPointer(gtx)
	area.Pop()
	f.r.Frame(&f.ops)
}

// The keys and the mouse's back/forward buttons go through Gio's real
// routing to the history.
func testNavKeysAndMouseButtons(t *testing.T) {
	f := &navFrame{a: navTestApp(t)}
	f.frame()
	cur := func() Route { return f.a.router.Current() }
	press := func(n key.Name, m key.Modifiers) {
		f.r.Queue(key.Event{Name: n, Modifiers: m, State: key.Press}, key.Event{Name: n, Modifiers: m, State: key.Release})
		f.frame()
	}
	// every binding of this platform, through Gio's key routing
	for _, b := range navBindings(runtime.GOOS) {
		before := cur()
		want := Route("c/C2") // back from C3
		if b.dir > 0 {
			press(navBindings(runtime.GOOS)[0].name, navBindings(runtime.GOOS)[0].mods) // to C2 first
			before, want = cur(), "c/C3"
		}
		press(b.name, b.mods)
		if cur() != want {
			t.Fatalf("%v+%q from %q: %q, want %q", b.mods, b.name, before, cur(), want)
		}
		if b.dir < 0 {
			press(navBindings(runtime.GOOS)[1].name, navBindings(runtime.GOOS)[1].mods) // back to C3
		}
		if cur() != "c/C3" {
			t.Fatalf("reset: %q", cur())
		}
	}

	pt := f32.Pt(400, 300)
	btn := func(b pointer.Buttons) {
		f.r.Queue(
			pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt},
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: b, Position: pt},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt},
		)
		f.frame()
	}
	btn(pointer.ButtonQuaternary)
	if cur() != "c/C2" {
		t.Fatalf("after mouse back: %q", cur())
	}
	btn(pointer.ButtonQuinary)
	if cur() != "c/C3" {
		t.Fatalf("after mouse forward: %q", cur())
	}
	btn(pointer.ButtonPrimary)
	if cur() != "c/C3" {
		t.Fatalf("a left click navigated: %q", cur())
	}
}

// The window-wide handler gets the horizontal scroll that an inner
// scrollable leaves over, and none of what it takes.
func testNavGesturesGetLeftoverScroll(t *testing.T) {
	f := &navFrame{a: navTestApp(t)}
	var inner int
	innerX := pointer.ScrollRange{}
	frame := func() {
		f.ops.Reset()
		gtx := layout.Context{Ops: &f.ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(800, 600)), Source: f.r.Source(), Now: time.Now()}
		area := f.a.navGestures(gtx)
		for {
			if _, ok := gtx.Event(pointer.Filter{Target: &inner, Kinds: pointer.Scroll, ScrollX: innerX,
				ScrollY: pointer.ScrollRange{Min: -1000, Max: 1000}}); !ok {
				break
			}
		}
		st := clip.Rect(image.Rect(100, 100, 700, 500)).Push(gtx.Ops) // a list, inside the window
		event.Op(gtx.Ops, &inner)
		st.Pop()
		area.Pop()
		f.r.Frame(&f.ops)
	}
	frame()
	// a gesture the glue reported, over the list
	f.a.swipe.raw(swipeSample{t: time.Second, phase: swipeBegan, dx: 10, inverted: true, enabled: true}, time.Now())
	f.r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(400, 300), Scroll: f32.Pt(-10, 0), Time: time.Second})
	frame()
	frame()
	if g := f.a.swipe.gs[f.a.swipe.cur]; g.free != 10 {
		t.Fatalf("left over %v, want 10 (the list scrolls only vertically)", g.free)
	}
	innerX = pointer.ScrollRange{Min: -1000, Max: 1000} // now it scrolls sideways too
	frame()
	f.a.swipe.raw(swipeSample{t: 2 * time.Second, phase: swipeBegan, dx: 10, inverted: true, enabled: true}, time.Now())
	f.r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(400, 300), Scroll: f32.Pt(-10, 0), Time: 2 * time.Second})
	frame()
	frame()
	if g := f.a.swipe.gs[f.a.swipe.cur]; g.free != 0 {
		t.Fatalf("left over %v, want 0 (the list took it)", g.free)
	}
}

// Work package W26 (docs/GAPS-2026-11-12.md gap 15) in the whole window,
// on internal/fakeslack's thread header fixtures (synthetic; nothing
// talks to Slack): the Threads view's Enter hands the keyboard focus to
// the channel's message list at the root (FocusMessage, Slack's
// transitionFocusTo MESSAGE_PANE_MESSAGE_LIST with uiState.ts), and
// LaterLabel's "View to-dos" lands on To-dos with the message beside it.

func testThreadsEnterFocusesChannelRoot(t *testing.T) {
	e := threadHeaderEnv(t, false)
	c := e.fs.ThreadHeaderCases()[0]
	e.a.Navigate("c/" + c.Channel + "/m/" + fakeslack.ThreadRootTS)
	e.a.FocusMessage(c.Channel, fakeslack.ThreadRootTS)
	sel := func() string {
		if l, ok := e.a.convoFor(c.Channel, "").list.(interface{ KeyboardSelected() string }); ok {
			return l.KeyboardSelected()
		}
		return ""
	}
	e.until("the channel list focused at the root", 10*time.Second, func() bool { return sel() == fakeslack.ThreadRootTS })
}

func TestViewTodosOpensBeside(t *testing.T) {
	e := threadHeaderEnv(t, false)
	c := e.fs.ThreadHeaderCases()[0]
	e.a.ViewTodo(c.Channel, fakeslack.ThreadRootTS, "")
	e.frame()
	if r := e.a.router.Current(); r != "later" {
		t.Fatalf("View to-dos went to %q", r)
	}
	if s := e.a.secondary; s.kind != secChannel || s.channel != c.Channel {
		t.Fatalf("the message isn't beside To-dos: secondary %v %s", s.kind, s.channel)
	}
	if !e.a.SecondaryShows(c.Channel, "") {
		t.Error("SecondaryShows doesn't report the conversation")
	}
	// a reply: its thread
	e.a.ViewTodo(c.Channel, "1700000999.000100", fakeslack.ThreadRootTS)
	e.frame()
	if s := e.a.secondary; s.kind != secThread || s.channel != c.Channel || s.ts != fakeslack.ThreadRootTS {
		t.Fatalf("a reply's View to-dos: secondary %v %s/%s", s.kind, s.channel, s.ts)
	}
	if r := e.a.router.Current(); r != "later" {
		t.Fatalf("a reply's View to-dos left To-dos for %q", r)
	}
}

// TestW28NavigateFocusesComposer: Slack's TRANSITION_FOCUS_NAVIGATE_LISTENER
// (client-boot) moves the focus to a channel's message input when a
// navigation opens it (getFocusKeyForView: MESSAGE_PANE_MESSAGE_INPUT,
// forced where you can post), except under an open overlay (n7.ZV) and for
// a permalink (the message list's). gap-w28 (GAPS-2026-11-12 gap 17).
func TestW28NavigateFocusesComposer(t *testing.T) {
	e := newActShell(t)
	focused := func(ch string) bool {
		cv := e.a.convos[ch+"/"]
		if cv == nil || cv.comp == nil {
			return false
		}
		ft, ok := cv.comp.(interface{ FocusTag() any })
		return ok && e.rt.Source().Focused(ft.FocusTag())
	}
	e.a.Navigate("c/" + fakeslack.ViewsChannel)
	e.until("the channel's composer focused", func() bool { return focused(fakeslack.ViewsChannel) })

	e.a.Navigate("c/D0FAKE00000")
	e.until("the DM's composer focused", func() bool { return focused("D0FAKE00000") })
	if focused(fakeslack.ViewsChannel) {
		t.Error("the old channel's composer kept the focus")
	}

	// a view that isn't a conversation takes it away (nothing to focus
	// here), and coming back focuses the composer again
	e.a.Navigate("activity")
	e.frames(5)
	e.a.Navigate("c/" + fakeslack.ViewsChannel)
	e.until("the composer focused again", func() bool { return focused(fakeslack.ViewsChannel) })

	// under the jumper the navigation doesn't move the focus
	e.a.openSwitcher()
	e.frames(3)
	n := len(e.a.overlays)
	if n == 0 {
		t.Fatal("no jumper")
	}
	e.a.Navigate("c/D0FAKE00000")
	e.frames(5)
	if focused("D0FAKE00000") {
		t.Error("a navigation under the open jumper focused the composer")
	}
	e.a.dismissTop()
	e.frames(3)

	// a permalink is the list's
	e.a.Navigate("c/" + fakeslack.ViewsChannel + "/m/1700000000.000100")
	e.frames(5)
	if focused(fakeslack.ViewsChannel) {
		t.Error("a permalink focused the composer")
	}
}
