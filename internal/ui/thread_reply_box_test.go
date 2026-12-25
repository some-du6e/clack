package ui

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/io/key"
	"gioui.org/io/transfer"
	"gioui.org/layout"
	"gioui.org/op"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/ui/idleprobe"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/shortcut"
)

// A thread's reply box is the thread list's last row, as Slack's is:
// getThreadRowsAndKeys (boot-shared eTbq) ends the rows with "input" once
// the slice reaches the thread's end ("loading" before), renderRow draws
// the reply input there, and getPersistentKeys keeps that row mounted
// when it scrolls out of view. So the box scrolls with the replies, sits
// right under the last one at the thread's end, and takes room no reply
// needs: as the end loads the rows above stay where they were (AnchorLayout
// setKeys keeps the row on its line), and a box that grows at the end
// keeps the list there (setHeight sticks to the bottom within 2px). Clack
// drew the box under the list instead: when the end loaded the box came
// and covered the rows at the bottom (the gap thread-open-top found,
// 2026-11-22). Typing into the box while it is scrolled away brings it
// back, as Chromium scrolls a focused editor's caret into view after an
// edit (its own focus doesn't: Slack's texty focuses with preventScroll).
//
// Through the real pane on fakeslack's #open-top (Size.ThreadOpen): 80
// one-line replies served a page of 28 at a time.

// boxUnderNewest says how the last frame misses Slack's thread end ("" when
// it doesn't): the thread's last reply drawn whole, the reply box 12px
// under it (.p-threads_footer__input_container's margin-top), the box
// inside the window.
func (x *rfEnv) boxUnderNewest() string {
	return x.boxUnderNewestIn(x.threadView(x.ch, x.root), x.a.convos[x.ch+"/"+x.root])
}

// boxUnderNewestIn is boxUnderNewest for thread list tv and its
// conversation c (the split view's, which keeps conversations of its own).
func (x *rfEnv) boxUnderNewestIn(tv *messages.ThreadView, c *convo) string {
	if tv == nil || c == nil {
		return "no thread pane"
	}
	last := fakeslack.ThreadOpenReply(x.root, fakeslack.ThreadOpenReplies-1)
	if _, ok := rowTops(tv.RowRects(), tv.ListRect())[last]; !ok {
		return "the thread's last reply isn't drawn"
	}
	bottom, ok := tv.NewestRowBottom()
	if !ok {
		return "the newest reply isn't drawn"
	}
	box := replyBoxRect(c)
	if box.Empty() {
		return "no reply box"
	}
	if gap := box.Min.Y - bottom; gap != x.px(slackThreadGap) {
		return fmt.Sprintf("the box's top is %d px under the last reply's bottom (y %d), Slack's %d", gap, bottom, x.px(slackThreadGap))
	}
	if box.Max.Y > x.size.Y {
		return fmt.Sprintf("the box ends at y %d, past the window's %d", box.Max.Y, x.size.Y)
	}
	return ""
}

// holdBox runs frames until the thread's end shows as Slack's does
// (boxUnderNewest), then fails unless every frame for d does.
func (x *rfEnv) holdBox(t *testing.T, what string, d time.Duration) {
	t.Helper()
	x.holdBoxBy(t, what, d, x.boxUnderNewest, x.paneTops)
}

// holdBoxBy is holdBox with the check (miss: boxUnderNewest's) and the
// tops a failure lists for a pane of the caller's.
func (x *rfEnv) holdBoxBy(t *testing.T, what string, d time.Duration, miss func() string, tops func() map[string]int) {
	t.Helper()
	x.until(what+": the last reply and the box under it", 20*time.Second, func() bool { return miss() == "" })
	for dl := time.Now().Add(d); time.Now().Before(dl); {
		x.frame()
		if m := miss(); m != "" {
			t.Fatalf("%s: %s (%s)", what, m, x.drawnTops(tops()))
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// paneWheelPoint is a point in the middle of the thread pane's list.
func (x *rfEnv) paneWheelPoint() image.Point {
	r := x.threadView(x.ch, x.root).ListRect()
	return image.Pt((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2)
}

// openAt opens root's thread from its reply bar (the channel wheeled to it)
// and waits for the pane to draw it.
func (x *rfEnv) openAt(root string) {
	x.t.Helper()
	x.root = root
	x.wheelTo(root)
	x.click(x.replyBar())
	x.until("the thread drawn", 20*time.Second, func() bool {
		s := x.a.secondary
		return s.kind == secThread && !s.hidden && s.ts == root && len(x.paneTops()) > 0
	})
}

// clearDraft deletes what a test typed into the open thread's box, so no
// later test in the process starts with it (composer drafts are
// process-wide).
func (x *rfEnv) clearDraft() {
	x.key("A", shortcut.Mod())
	x.key(key.NameDeleteBackward, 0)
	x.settle(200 * time.Millisecond)
}

func TestThreadsAuditReplyBox(t *testing.T) {
	t.Run("UnderTheLastReply", testThreadsAuditReplyBoxUnderTheLastReply)
	t.Run("ArrivesInPlace", testThreadsAuditReplyBoxArrivesInPlace)
}

// testThreadsAuditReplyBoxUnderTheLastReply: at the thread's end its last
// reply is drawn whole with the reply box right under it, never covered:
// a thread read to its end opens there, and an unread one scrolled down
// to it (the pages past its slice loading on the way) ends there too.
func testThreadsAuditReplyBoxUnderTheLastReply(t *testing.T) {
	t.Run("opened at its end", func(t *testing.T) {
		x := openTopEnv(t)
		x.openAt(fakeslack.ThreadOpenRead)
		x.holdBox(t, "opened at its end", 1500*time.Millisecond)
	})
	t.Run("scrolled down to its end", func(t *testing.T) {
		x := openTopEnv(t)
		x.openAt(fakeslack.ThreadOpenUnread)
		at := x.paneWheelPoint()
		x.until("the wheel at the thread's end", 60*time.Second, func() bool {
			if x.boxUnderNewest() == "" {
				return true
			}
			x.scroll(at, 400)
			x.settle(300 * time.Millisecond)
			return false
		})
		x.settle(500 * time.Millisecond)
		x.holdBox(t, "scrolled down to its end", 1500*time.Millisecond)
	})
}

// testThreadsAuditReplyBoxArrivesInPlace: the list at the end of a slice
// short of the thread's end, its "loading" row at the bottom; the page
// past it lands and the reply box's row takes the loading row's place at
// the end of what loaded. Every reply drawn before is drawn where it was,
// none covered: Slack's setKeys keeps the rows, and the box comes below
// them, in the list.
func testThreadsAuditReplyBoxArrivesInPlace(t *testing.T) {
	x := openTopEnv(t)
	x.openAt(fakeslack.ThreadOpenUnread)
	x.settle(500 * time.Millisecond)
	tv := x.threadView(x.ch, x.root)
	c := x.a.convos[x.ch+"/"+x.root]
	// the page past the slice (loadPost) waits while the list sits at the
	// slice's end (a poll's read may come first: the next three wait)
	x.fs.SetFault("conversations.replies", fakeslack.Fault{Delay: 4 * time.Second, Times: 3})
	t.Cleanup(func() { x.fs.SetFault("conversations.replies", fakeslack.Fault{}) })
	// CallCount counts a call as it comes in, before the fault's wait
	// (ThreadOpenRequests records it as it is answered)
	asked := x.fs.CallCount("conversations.replies")
	tv.ScrollToBottom() // the jump-to-bottom button: the slice's end, its "loading" row
	x.until("the page past the slice asked for", 10*time.Second, func() bool { return x.fs.CallCount("conversations.replies") > asked })
	x.settle(400 * time.Millisecond)
	before := x.paneTops()
	sliceEnd := fakeslack.ThreadOpenReply(x.root, 76) // reply 77: the around read's last
	if _, ok := before[sliceEnd]; !ok {
		t.Fatalf("at the slice's end the pane doesn't draw its last reply, %s (%s)", x.otLabel(sliceEnd), x.drawnTops(before))
	}
	if !tv.HidesComposer() || x.a.convos[x.ch+"/"+x.root].inputShown {
		t.Fatalf("the reply box shows before the slice reaches the thread's end")
	}
	x.until("the thread's end in, with its reply box", 20*time.Second, func() bool { return !tv.HidesComposer() && !replyBoxRect(c).Empty() })
	x.settle(600 * time.Millisecond)
	after := x.paneTops()
	var moved []string
	for ts, y := range before {
		if ay, ok := after[ts]; !ok || ay != y {
			moved = append(moved, fmt.Sprintf("%s %d→%d (drawn %v)", x.otLabel(ts), y, ay, ok))
		}
	}
	if len(moved) > 0 {
		t.Errorf("as the end loaded and the reply box came, replies moved or went under the box: %s; Slack's rows stay where they were and the box comes below them. Before: %s; after: %s",
			strings.Join(moved, ", "), x.drawnTops(before), x.drawnTops(after))
	}
	// the drawn replies' lowest visible edge (a row the list's view cuts
	// shows down to the view's bottom)
	low, list := 0, tv.ListRect()
	for _, r := range tv.RowRects() {
		if b := min(r.R.Max.Y, list.Max.Y); r.R.Overlaps(list) && b > low {
			low = b
		}
	}
	if box := replyBoxRect(c); box.Min.Y < low {
		t.Errorf("the reply box (y %d to %d) is over the replies drawn (down to y %d)", box.Min.Y, box.Max.Y, low)
	}
}

func TestThreadsAuditReplyBoxCases(t *testing.T) {
	t.Run("GrowsAtTheEnd", testThreadsAuditReplyBoxGrowsAtTheEnd)
	t.Run("TypingBringsItBack", testThreadsAuditReplyBoxTypingBringsItBack)
}

// testThreadsAuditReplyBoxGrowsAtTheEnd: at the thread's end a draft that
// grows a line at a time keeps the last reply drawn whole right above the
// box, the box inside the window (Slack's setHeight at the bottom sticks
// to it), and so does the box shrinking back.
func testThreadsAuditReplyBoxGrowsAtTheEnd(t *testing.T) {
	x := openTopEnv(t)
	x.openAt(fakeslack.ThreadOpenRead)
	x.holdBox(t, "opened at its end", 300*time.Millisecond)
	c := x.a.convos[x.ch+"/"+x.root]
	if !x.threadFocused() {
		t.Fatal("the reply bar's open left the reply box unfocused")
	}
	t.Cleanup(x.clearDraft)
	h0 := replyBoxRect(c).Dy()
	for i := 1; i <= 5; i++ {
		x.typeText(fmt.Sprintf("draft line %d", i))
		x.frame()
		x.key(key.NameReturn, key.ModShift)
		x.settle(200 * time.Millisecond)
		if miss := x.boxUnderNewest(); miss != "" {
			t.Fatalf("after %d lines of draft: %s (%s)", i, miss, x.drawnTops(x.paneTops()))
		}
	}
	if h := replyBoxRect(c).Dy(); h < h0+x.px(60) {
		t.Fatalf("five lines of draft grew the box from %d px to %d px", h0, h)
	}
	x.clearDraft()
	x.holdBox(t, "the draft emptied", 500*time.Millisecond)
	if h := replyBoxRect(c).Dy(); h != h0 {
		t.Errorf("the emptied box is %d px tall, %d px before the draft", h, h0)
	}
}

// testThreadsAuditReplyBoxTypingBringsItBack: the reader scrolls a thread
// up from its end and the reply box goes with the replies, out of view;
// typing into it (it kept the focus) brings the list back to its end, the
// box under the last reply.
func testThreadsAuditReplyBoxTypingBringsItBack(t *testing.T) {
	x := openTopEnv(t)
	x.openAt(fakeslack.ThreadOpenRead)
	x.holdBox(t, "opened at its end", 300*time.Millisecond)
	c := x.a.convos[x.ch+"/"+x.root]
	if !x.threadFocused() {
		t.Fatal("the reply bar's open left the reply box unfocused")
	}
	paneBottom := c.compRect.Max.Y // at the thread's end the box ends at the pane's bottom
	at := x.paneWheelPoint()
	x.until("the box scrolled away with the replies", 20*time.Second, func() bool {
		if c.compRect.Min.Y >= paneBottom {
			return true
		}
		x.scroll(at, -400)
		x.settle(300 * time.Millisecond)
		return false
	})
	x.settle(500 * time.Millisecond)
	if !x.threadFocused() {
		t.Fatal("scrolled away, the reply box lost the focus")
	}
	t.Cleanup(x.clearDraft)
	x.typeText("t")
	x.frame()
	x.holdBox(t, "typed into the box out of view", 500*time.Millisecond)
	if got := x.box(x.ch, x.root).DocText(); !strings.Contains(got, "t") {
		t.Errorf("the box holds %q after the key", got)
	}
}

// Keyboard focus into a thread's reply box scrolled out of view brings it
// back, each key as Slack's thread pane does it (ThreadsFlexpane,
// boot-shared 4M8N, over the keyboard list FOmE):
//   - End in the thread list is its onKeyDownEnd: focusInput, whose
//     focusOnKey("input") scrolls to the "input" row unless the row's top
//     is in the view (BaseList isItemInView) and focuses the box (texty's
//     focus doesn't scroll: preventScroll). A slice short of the thread's
//     end has no row: the pane jumps to the latest reply (jumpToReply,
//     highlighted) and focuses the box once its row is in.
//   - ↓ past the last reply makes the "input" row the active item
//     (focusNextItem: scrollToKey unless in view), and its focus is
//     onItemFocusEnter's focusInput.
//   - Tab is the browser's: the box's editor is the next tabbable, and
//     Chromium scrolls what it focuses into view.
//
// The reply bar, the menu's "Reply…", T and the toolbar's Reply focus the
// box as its row mounts (InputContainer.componentDidMount, texty's focus
// with preventScroll; the focus manager's THREAD_MESSAGE_INPUT transition,
// which would scroll, only runs for a thread view on the client's mount
// or with its input focused before), so a thread opened at its start
// stays there (TestThreadsAuditOpenLikeSlack).
//
// The pane's scrollbar is that one scroll container's: Slack's legacy
// Scrollbar over the virtual list, its track 8px wide and 4px in from the
// list's edges, so it runs down beside the box in the box's row, the
// content every row with the box's among them, and the bar shown while the
// pointer is anywhere in the pane, over the box too (.c-scrollbar:hover).

// listFocused gives the open thread's list the keyboard focus with its
// newest reply selected (Up in the empty box with Accessibility's "Move
// focus to the message list": focusList) and waits for it.
func (x *rfEnv) listFocused(c *convo, tv *messages.ThreadView) {
	x.t.Helper()
	x.a.focusList(c)
	x.until("the thread list's keyboard focus", 5*time.Second, func() bool { return tv.KeyboardSelected() != "" })
	x.settle(200 * time.Millisecond)
}

// boxFocused is whether c's reply box has the key focus.
func (x *rfEnv) boxFocused(c *convo) bool {
	if c == nil || c.comp == nil {
		return false
	}
	cb, ok := c.comp.(composerBox)
	return ok && x.r.Source().Focused(cb.FocusTag())
}

// focusWithin runs frames until c's reply box has the key focus, at most
// d, and says whether it got it.
func (x *rfEnv) focusWithin(c *convo, d time.Duration) bool {
	for dl := time.Now().Add(d); ; {
		x.frame()
		if x.boxFocused(c) {
			return true
		}
		if time.Now().After(dl) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// scrollAway takes the reply box out of view with the thread list keeping
// the keyboard focus: PageUp a page at a time (onKeyDownPageUp: the
// selection goes to the first message in view), or, keeping the newest
// reply selected, drags of the scrollbar's thumb. Slack's list keeps its
// focus through a scrollbar drag (onDragStart's preventDefault) but blurs
// an active row the wheel takes out of view (onScroll after onWheel,
// shouldBlurItemScrolledOutOfView), and so does Clack's (kbWheelBlur): the
// wheel here would leave nothing focused.
func (x *rfEnv) scrollAway(c *convo, tv *messages.ThreadView, drag bool) {
	x.t.Helper()
	paneBottom := c.compRect.Max.Y // at the thread's end the box ends at the pane's bottom
	r := tv.ListRect()
	at := image.Pt((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2)
	x.until("the box scrolled away with the replies", 20*time.Second, func() bool {
		if c.compRect.Min.Y >= paneBottom {
			return true
		}
		switch th := tv.ScrollThumb(); {
		case !drag:
			x.key(key.NamePageUp, 0)
		case th.Empty():
			x.movePtr(at) // the bar shows with the pointer over the pane
		default:
			// the thumb up a little: the replies down, the box out below
			g := image.Pt((th.Min.X+th.Max.X)/2, (th.Min.Y+th.Max.Y)/2)
			to := g.Sub(image.Pt(0, x.px(40)))
			x.rzPress(g)
			x.rzMove(to)
			x.rzRelease(to)
		}
		x.settle(300 * time.Millisecond)
		return false
	})
	x.settle(500 * time.Millisecond)
	if tv.KeyboardSelected() == "" || x.boxFocused(c) {
		x.t.Fatalf("scrolled away, the list has the keyboard focus %v and the box %v", tv.KeyboardSelected() != "", x.boxFocused(c))
	}
}

// boxAway opens the read thread at its end, gives its list the keyboard
// focus, and takes the reply box out of view (scrollAway).
func boxAway(t *testing.T, drag bool) (*rfEnv, *convo, *messages.ThreadView) {
	t.Helper()
	x := openTopEnv(t)
	x.openAt(fakeslack.ThreadOpenRead)
	x.holdBox(t, "opened at its end", 300*time.Millisecond)
	c := x.a.convos[x.ch+"/"+x.root]
	tv := x.threadView(x.ch, x.root)
	x.listFocused(c, tv)
	x.scrollAway(c, tv, drag)
	return x, c, tv
}

// TestThreadsAuditReplyBoxKeysBringItBack: with the reply box scrolled out
// of view and the thread list focused, End, ↓ past the last reply and Tab
// each give the box the focus and bring the list to the thread's end, the
// box right under the last reply.
func TestThreadsAuditReplyBoxKeysBringItBack(t *testing.T) {
	for _, k := range []struct {
		what string
		key  key.Name
		drag bool // the newest reply stays selected (↓ goes past it)
	}{{"End", key.NameEnd, false}, {"↓ past the last reply", key.NameDownArrow, true}, {"Tab", key.NameTab, false}} {
		t.Run(k.what, func(t *testing.T) {
			x, c, tv := boxAway(t, k.drag)
			x.key(k.key, 0)
			if !x.focusWithin(c, time.Second) {
				t.Fatalf("%s from the thread list left the reply box unfocused (the list's keyboard focus: %v)", k.what, tv.KeyboardSelected() != "")
			}
			x.holdBox(t, k.what+" into the box out of view", 500*time.Millisecond)
		})
	}
}

func TestThreadsAuditThreadReplyBox(t *testing.T) {
	t.Run("ThreadsAuditReplyBoxEndKeepsItsTop", testThreadsAuditReplyBoxEndKeepsItsTop)
	t.Run("ThreadsAuditReplyBoxEndJumpsToTheEnd", testThreadsAuditReplyBoxEndJumpsToTheEnd)
	t.Run("ThreadsAuditReplyBoxScrollbar", testThreadsAuditReplyBoxScrollbar)
}

// testThreadsAuditReplyBoxEndKeepsItsTop: End with the box's top in view
// and its bottom cut by the pane's focuses it where it is (isItemInView
// looks at the row's top, and texty's focus doesn't scroll), while Tab,
// Chromium's focus scroll, brings the rest of the box in.
func testThreadsAuditReplyBoxEndKeepsItsTop(t *testing.T) {
	x := openTopEnv(t)
	x.openAt(fakeslack.ThreadOpenRead)
	x.holdBox(t, "opened at its end", 300*time.Millisecond)
	c := x.a.convos[x.ch+"/"+x.root]
	tv := x.threadView(x.ch, x.root)
	paneBottom := c.compRect.Max.Y
	at := x.paneWheelPoint()
	cut := func(what string) image.Rectangle {
		x.t.Helper()
		x.listFocused(c, tv) // at the thread's end again
		// a notch of the wheel at a time: the newest reply, selected above
		// the box, stays in view, so the list keeps its focus (a wheel
		// drops it only with the selected row out of view: scrollAway)
		x.until(what+": the box cut at the pane's bottom", 20*time.Second, func() bool {
			if c.compRect.Max.Y > paneBottom+x.px(8) {
				return true
			}
			x.scroll(at, -12)
			x.settle(200 * time.Millisecond)
			return false
		})
		x.settle(400 * time.Millisecond)
		r := c.compRect
		if r.Min.Y >= paneBottom {
			t.Fatalf("%s: the wheel took the whole box out of view (%v, the pane ends at y %d)", what, r, paneBottom)
		}
		return r
	}

	r := cut("End")
	before := x.paneTops()
	x.key(key.NameEnd, 0)
	if !x.focusWithin(c, time.Second) {
		t.Fatal("End left the reply box unfocused")
	}
	x.settle(300 * time.Millisecond)
	if c.compRect.Min.Y != r.Min.Y {
		t.Errorf("End moved the box's top from y %d to %d; Slack's focusOnKey leaves a row whose top shows where it is", r.Min.Y, c.compRect.Min.Y)
	}
	after := x.paneTops()
	for ts, y := range before {
		if ay, ok := after[ts]; ok && ay != y {
			t.Errorf("End moved %s from y %d to %d", x.otLabel(ts), y, ay)
			break
		}
	}

	cut("Tab")
	x.key(key.NameTab, 0)
	if !x.focusWithin(c, time.Second) {
		t.Fatal("Tab left the reply box unfocused")
	}
	x.holdBox(t, "Tab into the box cut at the pane's bottom", 500*time.Millisecond)
}

// testThreadsAuditReplyBoxEndJumpsToTheEnd: End in a list whose slice
// stops short of the thread's end (its "loading" row in the box's place,
// the page past it held) jumps to the latest reply, highlighted, and the
// reply box takes the focus once its row is in, under the last reply.
func testThreadsAuditReplyBoxEndJumpsToTheEnd(t *testing.T) {
	x := openTopEnv(t)
	x.openAt(fakeslack.ThreadOpenUnread)
	x.settle(500 * time.Millisecond)
	c := x.a.convos[x.ch+"/"+x.root]
	tv := x.threadView(x.ch, x.root)
	// the page past the slice waits while the list sits at the slice's
	// end (a poll's read may come first: the next three wait)
	x.fs.SetFault("conversations.replies", fakeslack.Fault{Delay: 4 * time.Second, Times: 3})
	t.Cleanup(func() { x.fs.SetFault("conversations.replies", fakeslack.Fault{}) })
	asked := x.fs.CallCount("conversations.replies")
	x.listFocused(c, tv) // the slice's newest selected: its end, the "loading" row
	x.until("the page past the slice asked for", 10*time.Second, func() bool { return x.fs.CallCount("conversations.replies") > asked })
	if !tv.HidesComposer() {
		t.Fatal("the reply box shows before the slice reaches the thread's end")
	}
	latest := fakeslack.ThreadOpenReply(x.root, fakeslack.ThreadOpenReplies-1)
	x.key(key.NameEnd, 0)
	flashed := false
	x.until("the reply box focused at the thread's end", 30*time.Second, func() bool {
		if tv.Highlighted() == latest {
			flashed = true
		}
		return x.threadFocused()
	})
	x.holdBox(t, "End from a slice short of the end", 500*time.Millisecond)
	if !flashed {
		t.Errorf("End's jump to the latest reply (%s) didn't highlight it, as jumpToReply does by default", x.otLabel(latest))
	}
}

// testThreadsAuditReplyBoxScrollbar: the thread pane's scrollbar at its
// end runs down beside the reply box, in the box's row: the bar ends 4px
// above the pane's bottom, 8px wide 4px in from its right (Slack's track;
// the box keeps 16px from the pane's sides); it shows with the pointer
// over the box too; it is view²/content tall (at least 50px) for the
// content a drag moves (content/track px a px: onDragStart's speed), the
// box's row in it; and a drag from where the bar is level with the box
// scrolls the list, to its top and back to its end.
func testThreadsAuditReplyBoxScrollbar(t *testing.T) {
	x := openTopEnv(t)
	x.openAt(fakeslack.ThreadOpenRead)
	x.holdBox(t, "opened at its end", 300*time.Millisecond)
	c := x.a.convos[x.ch+"/"+x.root]
	tv := x.threadView(x.ch, x.root)
	list, box := tv.ListRect(), replyBoxRect(c)
	inset, w := x.px(4), x.px(8)

	// the pointer over the replies, past the 1.2 s a scroll shows it for
	x.movePtr(x.paneWheelPoint())
	x.settle(1400 * time.Millisecond)
	th := tv.ScrollThumb()
	if th.Empty() {
		t.Fatal("no scrollbar with the pointer over the thread")
	}
	if th.Max.X != list.Max.X-inset || th.Dx() != w {
		t.Errorf("the bar is x %d to %d; Slack's track is %d px wide, %d px in from the pane's right (x %d to %d)",
			th.Min.X, th.Max.X, w, inset, list.Max.X-inset-w, list.Max.X-inset)
	}
	if th.Max.Y != list.Max.Y-inset {
		t.Errorf("at the thread's end the bar ends at y %d; Slack's track ends %d px above the pane's bottom (y %d)", th.Max.Y, inset, list.Max.Y-inset)
	}
	if th.Min.Y >= box.Max.Y || th.Max.Y <= box.Min.Y {
		t.Fatalf("at the thread's end the bar (y %d to %d) isn't level with the reply box (y %d to %d): the track runs down the pane, the box's row included",
			th.Min.Y, th.Max.Y, box.Min.Y, box.Max.Y)
	}

	// the pointer over the box, clear of the bar: still shown
	x.movePtr(image.Pt(box.Min.X+box.Dx()/3, (box.Min.Y+box.Max.Y)/2))
	x.settle(1400 * time.Millisecond)
	if tv.ScrollThumb().Empty() {
		t.Error("the pointer over the reply box hides the bar; Slack's shows over the whole scroll container (.c-scrollbar:hover)")
	}

	// a drag from the bar where it is level with the box
	grab := image.Pt((th.Min.X+th.Max.X)/2, (max(th.Min.Y, box.Min.Y)+min(th.Max.Y, box.Max.Y))/2)
	before := x.paneTops()
	x.rzPress(grab)
	dy := x.px(100) // long enough that a px of rounding is a small part of it
	x.rzMove(grab.Sub(image.Pt(0, dy)))
	x.frame()
	after := x.paneTops()
	x.rzRelease(grab.Sub(image.Pt(0, dy)))
	shift, moved := 0, ""
	for ts, y := range before {
		if ay, ok := after[ts]; ok {
			shift, moved = ay-y, ts
			break
		}
	}
	if shift <= 0 {
		t.Fatalf("a %d px drag up from the bar beside the box moved the replies %d px (%s); it scrolls the list in Slack's (one scroll container)", dy, shift, x.otLabel(moved))
	}
	track := list.Dy() - 2*inset
	content := float64(shift) * float64(track) / float64(dy)
	want := max(float64(x.px(50)), float64(list.Dy()*list.Dy())/content)
	if d := float64(th.Dy()) - want; d < -2 || d > 2 {
		t.Errorf("the bar is %d px tall; Slack's view²/content (at least 50 px) is %.1f for the %.0f px of content a drag moves (%d px for %d)", th.Dy(), want, content, shift, dy)
	}

	// up past the track's top, again as the page above each slice's top
	// loads (the list holds a slice of the thread), until the root shows
	// at the top: the bar then starts 4px under the pane's top
	dragTo := func(y int) {
		th := tv.ScrollThumb()
		if th.Empty() {
			x.movePtr(x.paneWheelPoint())
			return
		}
		g := image.Pt((th.Min.X+th.Max.X)/2, (th.Min.Y+th.Max.Y)/2)
		x.rzPress(g)
		x.rzMove(image.Pt(g.X, y))
		x.frame()
		x.rzRelease(image.Pt(g.X, y))
		x.settle(500 * time.Millisecond)
	}
	x.until("the bar dragged up to the thread's root", 60*time.Second, func() bool {
		if _, ok := x.paneTops()[x.root]; ok && tv.ScrollThumb().Min.Y == list.Min.Y+inset {
			return true
		}
		dragTo(list.Min.Y - x.px(400))
		return false
	})
	// and down past the bottom, again as pages load, to the thread's end,
	// the box under the last reply
	x.until("the bar dragged down to the thread's end", 60*time.Second, func() bool {
		if x.boxUnderNewest() == "" {
			return true
		}
		dragTo(list.Max.Y + x.px(400))
		return false
	})
	x.holdBox(t, fmt.Sprintf("the bar dragged back past the bottom (y %d)", list.Max.Y), 500*time.Millisecond)
}

// splitThread is the split view's conversation for the thread and its
// list, nil until the split view has drawn it: the split view keeps
// conversations of its own (inPane), so the main window's lookups
// (threadView, a.convos) don't see it.
func (x *rfEnv) splitThread() (*convo, *messages.ThreadView) {
	var c *convo
	x.a.inPane(paneSplit, func() { c = x.a.convos[x.ch+"/"+x.root] })
	if c == nil {
		return nil, nil
	}
	if l, ok := c.list.(threadList); ok {
		return c, l.ThreadView
	}
	return c, nil
}

func TestThreadsAuditReplyBoxInSplitViewCases(t *testing.T) {
	t.Run("InSplitView", testThreadsAuditReplyBoxInSplitView)
	t.Run("FooterIdle", testThreadsAuditReplyBoxFooterIdle)
	t.Run("SlugKeepsPlace", testThreadsAuditReplyBoxSlugKeepsPlace)
}

// testThreadsAuditReplyBoxInSplitView: a thread in the split view is Slack's
// same ThreadsFlexpane (client-thread-view renders it in the split
// container), so its reply box is its list's last row there too: right
// under the last reply at the thread's end, scrolled away with the
// replies, and back with End from its list.
func testThreadsAuditReplyBoxInSplitView(t *testing.T) {
	x := openTopEnv(t)
	x.root = fakeslack.ThreadOpenRead
	x.wheelTo(x.root) // the root in the channel's history, its last read known, as a reply bar's open has it
	x.a.OpenSplit("c/" + x.ch + "/t/" + x.root)
	var c *convo
	var tv *messages.ThreadView
	x.until("the split view's thread drawn", 20*time.Second, func() bool {
		c, tv = x.splitThread()
		return x.a.splitOpen() && tv != nil && len(rowTops(tv.RowRects(), tv.ListRect())) > 0
	})
	miss := func() string { return x.boxUnderNewestIn(tv, c) }
	tops := func() map[string]int { return rowTops(tv.RowRects(), tv.ListRect()) }
	x.holdBoxBy(t, "the split view's thread at its end", 500*time.Millisecond, miss, tops)
	if l := tv.ListRect(); !l.In(x.a.split.card) {
		t.Fatalf("the thread's list (%v) isn't in the split view's card (%v)", l, x.a.split.card)
	}
	x.listFocused(c, tv)
	x.scrollAway(c, tv, false) // the box scrolls with the replies
	x.key(key.NameEnd, 0)
	if !x.focusWithin(c, time.Second) {
		t.Fatal("End from the split view's thread list left its reply box unfocused")
	}
	x.holdBoxBy(t, "End in the split view's thread", 500*time.Millisecond, miss, tops)
}

// The in-list reply box's review findings (thread-reply-box-in-list,
// 2026-11-22), each through the real pane:
//   - a short thread with a footer in its box's place (an archived
//     channel's bar, a non-member's join pane) sat in a frame loop: its
//     layout guessed the footer at the pane's bottom, drew it under the
//     thread and asked for another frame, every frame; the join pane's
//     menu anchors came from that guess;
//   - the composer's own changes to the text (a pasted link's slug landing
//     from chat.slugifyUrl, shortcodes converting once the emoji set is in)
//     counted as the reader's edits, and brought a scrolled-away box back
//     under the reader;
//   - the autocomplete stayed drawn over the replies after its box
//     scrolled away;
//   - one thread drawn by two containers in a frame (the side pane and
//     Activity's persistent detail panel) had each layout guess from the
//     other's and ask for frame after frame.

// convoAsks counts layoutConvo's own requests for a frame (App.Invalidate's
// callers), as replyBoxFirstFrame does.
func convoAsks(t *testing.T, a *App) *atomic.Int32 {
	t.Helper()
	var asked atomic.Int32
	invalidateHook = func(b *App) {
		if b == a && strings.Contains(idleprobe.Caller(1), "layoutConvo") {
			asked.Add(1)
		}
	}
	t.Cleanup(func() { invalidateHook = nil })
	return &asked
}

// testThreadsAuditReplyBoxFooterIdle: a short thread whose channel has a
// footer in the reply box's place (an archived channel's bar, the join
// pane of a public channel the viewer isn't in) draws the footer right
// under the thread and then sits idle: its layout asks for no frame once
// the footer is where the last frame put it. The join pane's buttons, the
// "Join" menu's anchors, are where the pane draws them, under the thread.
func testThreadsAuditReplyBoxFooterIdle(t *testing.T) {
	for _, tc := range []struct {
		what string
		ch   string
		foot footerKind
	}{
		{"archived", fakeslack.ArchivedChannelID, footArchived},
		{"not a member", fakeslack.PreviewChannelID, footPreview},
	} {
		t.Run(tc.what, func(t *testing.T) {
			fs, err := fakeslack.Start(fakeslack.Small)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { fs.Close() })
			ids := fs.UserIDs()
			root, _ := fs.PostQuiet(tc.ch, ids[2], "synthetic: a short thread")
			fs.PostReplyQuiet(tc.ch, root, ids[3], "synthetic: its first reply")
			fs.PostReplyQuiet(tc.ch, root, ids[2], "synthetic: its second reply")
			e := startEnv(t, fs, t.TempDir())
			t.Cleanup(func() {
				if e.a.data != nil {
					e.a.data.stopTaut()
				}
			})
			e.a.focused = true
			e.waitReady()
			e.a.OpenThread(tc.ch, root)
			var c *convo
			e.until("the short thread with its footer under it", 20*time.Second, func() bool {
				c = e.a.convos[tc.ch+"/"+root]
				tv := e.threadView(tc.ch, root)
				if c == nil || tv == nil || e.a.footerFor(c) != tc.foot || c.compH == 0 {
					return false
				}
				_, ok := tv.NewestRowBottom()
				return ok && len(tv.RowRects()) == 3
			})
			e.settle(800 * time.Millisecond)
			tv := e.threadView(tc.ch, root)
			bottom, _ := tv.NewestRowBottom()
			if pane := tv.ListRect(); bottom+c.compH >= pane.Max.Y {
				t.Fatalf("the thread (down to y %d) and its %d px footer don't fit the pane (y %d): not a short thread", bottom, c.compH, pane.Max.Y)
			}
			asked := convoAsks(t, e.a)
			for i := 0; i < 30; i++ {
				e.frame()
				time.Sleep(5 * time.Millisecond)
			}
			if n := asked.Load(); n > 0 {
				t.Errorf("idle, the pane's layout asked for %d frames in 30: it guessed its footer elsewhere than it drew it (frame after frame at vsync)", n)
			}
			if tc.foot != footPreview {
				return
			}
			jp := c.jp
			if jp == nil || jp.joinRect.Empty() {
				t.Fatal("the join pane has no Join button")
			}
			for _, r := range []struct {
				name string
				r    image.Rectangle
			}{{"Join", jp.joinRect}, {"the Join menu's caret", jp.caretRect}, {"Details", jp.detailsRect}} {
				if r.r.Empty() {
					continue
				}
				// the footer's top is the thread's end (any spacer after
				// its last reply included)
				if lo, hi := bottom, bottom+c.compH+e.px(40); r.r.Min.Y < lo || r.r.Max.Y > hi {
					t.Errorf("%s is at y %d to %d; the pane draws its %d px footer under the thread, which ends at y %d (the menu anchors there)",
						r.name, r.r.Min.Y, r.r.Max.Y, c.compH, bottom)
				}
			}
		})
	}
}

// testThreadsAuditReplyBoxSlugKeepsPlace: a link pasted into the reply box
// becomes a link slug once chat.slugifyUrl answers, which may take
// seconds; the reader scrolls up meanwhile, and the slug landing in the
// box out of view leaves the list where the reader put it. It's the
// composer's change (applySlugs), not the reader's edit, which alone
// brings a scrolled-away box back.
func testThreadsAuditReplyBoxSlugKeepsPlace(t *testing.T) {
	x := openTopEnv(t)
	x.openAt(fakeslack.ThreadOpenRead)
	x.holdBox(t, "opened at its end", 300*time.Millisecond)
	c := x.a.convos[x.ch+"/"+x.root]
	if !x.threadFocused() {
		t.Fatal("the reply bar's open left the reply box unfocused")
	}
	t.Cleanup(x.clearDraft)
	x.fs.SetFault("chat.slugifyUrl", fakeslack.Fault{Delay: 6 * time.Second, Times: 1})
	t.Cleanup(func() { x.fs.SetFault("chat.slugifyUrl", fakeslack.Fault{}) })
	asked := x.fs.CallCount("chat.slugifyUrl")
	x.key("V", key.ModShortcut)
	x.frame()
	x.frame()
	if !x.r.ClipboardRequested() {
		t.Fatal("Ctrl+V in the reply box didn't ask for the clipboard")
	}
	const link = "https://example.com/docs/synthetic-reply-box-slug"
	x.r.Queue(transfer.DataEvent{Type: "application/text", Open: func() io.ReadCloser { return io.NopCloser(strings.NewReader(link)) }})
	x.until("chat.slugifyUrl asked for the pasted link", 5*time.Second, func() bool { return x.fs.CallCount("chat.slugifyUrl") > asked })
	box := x.box(x.ch, x.root)
	pasted := box.DocText()
	if !strings.Contains(pasted, "example.com") {
		t.Fatalf("the box holds %q after the paste", pasted)
	}
	// up while the answer waits: the box goes with the replies
	paneBottom := c.compRect.Max.Y
	at := x.paneWheelPoint()
	x.until("the box scrolled away", 10*time.Second, func() bool {
		if c.compRect.Min.Y >= paneBottom {
			return true
		}
		x.scroll(at, -400)
		x.settle(300 * time.Millisecond)
		return false
	})
	x.settle(300 * time.Millisecond)
	if box.DocText() != pasted {
		t.Fatal("the slug landed before the list was scrolled up: hold chat.slugifyUrl longer")
	}
	before := x.paneTops()
	x.until("the pasted link became a slug", 15*time.Second, func() bool { return box.DocText() != pasted })
	x.settle(600 * time.Millisecond)
	after := x.paneTops()
	for ts, y := range before {
		if ay, ok := after[ts]; !ok || ay != y {
			t.Fatalf("the slug landing moved the list under the reader: %s from y %d to %d (drawn %v); before %s, after %s",
				x.otLabel(ts), y, ay, ok, x.drawnTops(before), x.drawnTops(after))
		}
	}
	if c.compRect.Min.Y < paneBottom {
		t.Errorf("the slug landing brought the box back (its top at y %d, the pane ends at %d)", c.compRect.Min.Y, paneBottom)
	}
}

func TestThreadsAuditReplyBoxAutocompleteGoesWithItCases(t *testing.T) {
	t.Run("AutocompleteGoesWithIt", testThreadsAuditReplyBoxAutocompleteGoesWithIt)
	t.Run("TwoContainers", testThreadsAuditReplyBoxTwoContainers)
}

// testThreadsAuditReplyBoxAutocompleteGoesWithIt: the emoji autocomplete
// open over the reply box closes as the box scrolls out of view, rather
// than float over the replies (its list is drawn deferred, unclipped);
// typing on brings the box back with the autocomplete open again.
func testThreadsAuditReplyBoxAutocompleteGoesWithIt(t *testing.T) {
	x := openTopEnv(t)
	x.openAt(fakeslack.ThreadOpenRead)
	x.holdBox(t, "opened at its end", 300*time.Millisecond)
	c := x.a.convos[x.ch+"/"+x.root]
	if !x.threadFocused() {
		t.Fatal("the reply bar's open left the reply box unfocused")
	}
	t.Cleanup(x.clearDraft)
	box := x.box(x.ch, x.root)
	x.typeText(":sm")
	x.until("the emoji autocomplete open", 5*time.Second, box.PopupOpen)
	paneBottom := c.compRect.Max.Y
	// the wheel near the pane's top, clear of the open list (above the box)
	l := x.threadView(x.ch, x.root).ListRect()
	at := image.Pt((l.Min.X+l.Max.X)/2, l.Min.Y+x.px(60))
	x.until("the box scrolled away", 10*time.Second, func() bool {
		if c.compRect.Min.Y >= paneBottom {
			return true
		}
		x.scroll(at, -400)
		x.settle(300 * time.Millisecond)
		return false
	})
	x.settle(300 * time.Millisecond)
	if box.PopupOpen() {
		t.Fatal("the autocomplete stays open with its box scrolled out of view: its list floats over the replies")
	}
	x.typeText("i")
	x.frame()
	x.holdBox(t, "typed on into the box out of view", 300*time.Millisecond)
	x.until("the autocomplete open again", 5*time.Second, box.PopupOpen)
}

// frameTwice is frame with c laid out a second time after the window, as
// another container drawing the same thread would (Activity's persistent
// detail panel: ThreadPane lays out the convo the side pane does), at org
// in a container of size sz.
func (x *rfEnv) frameTwice(c *convo, org, sz image.Point) {
	a := x.a
	a.drain()
	x.now = time.Now()
	gtx := x.context()
	a.beginFullFrame()
	a.frame(gtx)
	g := gtx
	g.Constraints = layout.Exact(sz)
	st := op.Offset(org).Push(gtx.Ops)
	a.layoutConvo(g, c, org)
	st.Pop()
	a.noteFullFrame(x.size, gtx.Metric, app.Insets{}, false)
	x.r.Frame(&x.ops)
}

// testThreadsAuditReplyBoxTwoContainers: one thread drawn in two
// containers in a frame (the side pane and, shorter, a second one, as
// Activity's persistent detail panel draws the thread the side pane
// shows) settles: each layout guesses its box's place from its own last
// frame, so neither asks for frame after frame.
func testThreadsAuditReplyBoxTwoContainers(t *testing.T) {
	x := openTopEnv(t)
	x.openAt(fakeslack.ThreadOpenRead)
	x.holdBox(t, "opened at its end", 300*time.Millisecond)
	c := x.a.convos[x.ch+"/"+x.root]
	pane := x.threadView(x.ch, x.root).ListRect()
	org, sz := image.Pt(pane.Min.X, 0), image.Pt(pane.Dx(), x.size.Y*2/3)
	for i := 0; i < 20; i++ { // both layouts' first frames
		x.frameTwice(c, org, sz)
		time.Sleep(5 * time.Millisecond)
	}
	asked := convoAsks(t, x.a)
	for i := 0; i < 30; i++ {
		x.frameTwice(c, org, sz)
		time.Sleep(5 * time.Millisecond)
	}
	if n := asked.Load(); n > 0 {
		t.Errorf("drawn in two containers a frame, the thread's layouts asked for %d frames in 30: each guessed its box where the other drew it", n)
	}
}

// The thread pane's reply box comes with the thread's first replies
// (dogfood, α.104: clicking "13 replies" opened the pane with the last
// reply on its bottom edge and no reply box, which came only with a
// scroll). Slack's reply input is the last row of the thread's list
// (getThreadRowsAndKeys' "input" row, boot-shared eTbq; renderRow's case
// "input"; .p-threads_footer__input_container{min-height:82px;margin:12px
// 16px 0}), so it draws with the rows, and a followed, read thread opens at
// its end with the input right under the last reply (getThreadStartPosition,
// AnchorLayout's bracketScrollTop). Clack's ui root decided on the box from
// the list as the last frame left it: in the frame the replies landed the
// list still had none (HidesComposer) and drew over the whole pane, and
// nothing asked for another frame, so an idle window kept that frame.
//
// Each case opens a #th-audit thread the way its reply bar does (OpenThread,
// FocusThreadComposer) and runs frames one at a time with no input: the
// first frame that draws the newest reply must draw the box right under it
// (the composer starting where the list ends, the box's border 12px down),
// with a thread that fits top-aligned under the header, and so must the
// frame after it. That first frame laid the composer out where it wasn't
// yet (the pane's bottom edge, its height unknown), so it must ask for
// the frame after it, which lays the composer out where it is: what it
// placed in window coordinates as it laid out (its popups, its plugin
// parts) is right then, and an idle window draws that frame only if asked.

func TestThreadReplyBoxWithFirstReplies(t *testing.T) {
	ch := fakeslack.ThreadsAuditChannel
	for _, tc := range []struct {
		name    string
		root    string
		loading bool // FlexpaneLoading draws before the replies land
	}{
		{"read thread", fakeslack.ThreadsAuditRead, false},
		{"read thread, loading first", fakeslack.ThreadsAuditRead, true},
		{"one reply", fakeslack.ThreadsAuditOne, false},
		{"one reply, loading first", fakeslack.ThreadsAuditOne, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := threadsAuditEnv(t, false)
			e.openChannel(ch)
			e.settle(500 * time.Millisecond)
			replyBoxFirstFrame(t, e, tc.root, tc.loading, true, 0)
		})
	}

	// The report's thread: followed and read, so it opens at its end, and
	// tall enough to fit the pane but not the pane less its box. The
	// pane is made that tall: h + half the composer.
	t.Run("fits the pane but not over the box", func(t *testing.T) {
		e := threadsAuditEnv(t, false)
		e.openChannel(ch)
		e.settle(500 * time.Millisecond)
		// the pane's bottom: where a thread taller than the pane ends its
		// box, scrolled to its end (the box is its list's last row)
		e.a.OpenThread(ch, fakeslack.ThreadsAuditLong)
		long := e.a.convoFor(ch, fakeslack.ThreadsAuditLong)
		e.until("the long thread's box", 15*time.Second, func() bool {
			tv := e.threadView(ch, fakeslack.ThreadsAuditLong)
			if tv == nil {
				return false
			}
			_, _, root := tv.RowText(fakeslack.ThreadsAuditLong)
			return root && tv.ContentHeight() == 0 && !replyBoxRect(long).Empty()
		})
		e.threadView(ch, fakeslack.ThreadsAuditLong).ScrollToBottom()
		e.settle(300 * time.Millisecond)
		bottom := long.compRect.Max.Y
		e.a.OpenThread(ch, fakeslack.ThreadsAuditRead)
		read := e.a.convoFor(ch, fakeslack.ThreadsAuditRead)
		var tv *messages.ThreadView
		e.until("the read thread under its header", 15*time.Second, func() bool {
			tv = e.threadView(ch, fakeslack.ThreadsAuditRead)
			return tv != nil && tv.ContentHeight() > 0 && !replyBoxRect(read).Empty()
		})
		e.settle(300 * time.Millisecond)
		pane, h, compH := bottom-tv.Origin.Y, tv.ContentHeight(), read.compH
		if compH <= 0 || h+compH/2 >= pane {
			t.Fatalf("pane %d px, thread %d px, composer %d px: can't make a smaller pane the thread fits only without its box", pane, h, compH)
		}
		less := pane - (h + compH/2)
		size := image.Pt(e.size.X, e.size.Y-less)
		t.Logf("pane %d px, thread %d px, composer %d px: a %v window", pane, h, compH, size)
		e.shutdown()

		e = threadsAuditEnv(t, false)
		e.size = size
		e.openChannel(ch)
		e.settle(500 * time.Millisecond)
		replyBoxFirstFrame(t, e, fakeslack.ThreadsAuditRead, true, false, bottom-less)
	})
}

// replyBoxFirstFrame opens root's thread as its reply bar does and runs
// frames, one at a time with no input, until one draws the newest reply,
// then checks the reply box in that frame and the next. loading holds the
// replies back so FlexpaneLoading draws first (no box with it); fits is
// whether the thread fits over its box, and paneBottom, when it doesn't,
// the window y of the pane's bottom edge (0: not checked).
func replyBoxFirstFrame(t *testing.T, e *perfEnv, root string, loading, fits bool, paneBottom int) {
	t.Helper()
	ch := fakeslack.ThreadsAuditChannel
	// layoutConvo's own requests for a frame (App.Invalidate's callers)
	var asked atomic.Int32
	app := e.a
	invalidateHook = func(b *App) {
		if b == app && strings.Contains(idleprobe.Caller(1), "layoutConvo") {
			asked.Add(1)
		}
	}
	t.Cleanup(func() { invalidateHook = nil })
	if loading {
		e.fs.SetFault("conversations.replies", fakeslack.Fault{Delay: 400 * time.Millisecond, Times: 1})
	}
	e.a.OpenThread(ch, root)
	e.a.FocusThreadComposer(ch, root)
	if !loading {
		time.Sleep(300 * time.Millisecond) // the replies are in before the pane's first frame
	}
	c := e.a.convos[ch+"/"+root]
	tv := e.threadView(ch, root)
	if c == nil || tv == nil {
		t.Fatal("the reply bar's click made no thread pane")
	}
	check := func(when string) {
		t.Helper()
		bottom, ok := tv.NewestRowBottom()
		if !ok {
			t.Fatalf("%s: the newest reply isn't on screen", when)
		}
		box := replyBoxRect(c)
		if box.Empty() {
			t.Fatalf("%s: no reply box", when)
		}
		if c.compRect.Min.Y != bottom {
			t.Errorf("%s: the composer starts at y=%d, the newest reply ends at y=%d", when, c.compRect.Min.Y, bottom)
		}
		if gap := box.Min.Y - bottom; gap != slackThreadGap {
			t.Errorf("%s: %d px between the newest reply and the reply box, Slack %d", when, gap, slackThreadGap)
		}
		// what layoutConvo decided: the box under the thread (fitH, the
		// pane's header and rows), or at the pane's bottom
		if (c.fitHeight() > 0) != fits {
			t.Errorf("%s: the box %d px down under the thread (0: at the pane's bottom), want a thread that fits over its box: %v", when, c.fitHeight(), fits)
		}
		if fits && bottom != tv.Origin.Y+c.fitHeight() {
			t.Errorf("%s: the newest reply ends at y=%d, top-aligned under the header it ends at %d", when, bottom, tv.Origin.Y+c.fitHeight())
		}
		if !fits && paneBottom > 0 && c.compRect.Max.Y != paneBottom {
			t.Errorf("%s: the composer ends at y=%d, want the pane's bottom, %d", when, c.compRect.Max.Y, paneBottom)
		}
	}
	spinner := 0
	for dl := time.Now().Add(15 * time.Second); ; {
		asked.Store(0)
		e.frame()
		if _, ok := tv.NewestRowBottom(); ok {
			break
		}
		if !replyBoxRect(c).Empty() {
			t.Fatal("the reply box drew while the thread loaded (Slack's list has no input row then)")
		}
		if time.Now().After(dl) {
			t.Fatalf("no reply drawn after %d frames", spinner)
		}
		spinner++
		time.Sleep(2 * time.Millisecond)
	}
	if loading && spinner == 0 {
		t.Error("the replies drew in the pane's first frame: FlexpaneLoading never did")
	}
	check("the frame that drew the replies")
	if asked.Load() == 0 {
		t.Error("the frame that drew the replies laid the composer out at the pane's bottom and asked for no frame to lay it out where it is")
	}
	e.frame()
	check("the frame after it")
	settled := false
	for i := 0; i < 5 && !settled; i++ {
		asked.Store(0)
		e.frame()
		settled = asked.Load() == 0
	}
	if !settled {
		t.Error("layoutConvo kept asking for frames")
	}
}

// The space between a thread's last reply and its reply box, Karim's
// 2026-11-12 report (Windows, dark: "holy shit the gap here is fucking
// crazy", ~30px under a one-reply thread). Slack's thread list ends with
// its "input" row (getThreadRowsAndKeys, boot-shared), the
// .p-threads_footer__input_container with margin 12px 16px 0: the box's
// top border is 12px under the last reply's row (whose gutter keeps its
// 8px bottom padding). Clack applied the 12px twice (the composer's pane
// body and the chrome), 24px in all.
//
// Checked on internal/fakeslack's #th-audit, light and dark: a short
// thread with one reply (the box placed under the content) and the
// 40-reply thread scrolled to its end (the box at the pane's bottom). With
// THREADS_AUDIT_SHOTS_DIR set (the threads-audit workflow) the bottom of
// the pane is saved and the gap is checked in pixels: pane background
// from the row's bottom edge to the box's focus shadow, then the border.

// slackThreadGap is .p-threads_footer__input_container's top margin, dp.
const slackThreadGap = 12

func TestThreadsAuditReplyGap(t *testing.T) {
	dir := os.Getenv("THREADS_AUDIT_SHOTS_DIR")
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		t.Run(mode, func(t *testing.T) {
			e := threadsAuditEnv(t, dark)
			ch := fakeslack.ThreadsAuditChannel
			e.openChannel(ch)
			for _, tc := range []struct {
				name string
				root string
				long bool
			}{
				{"one-reply", fakeslack.ThreadsAuditOne, false},
				{"many-replies", fakeslack.ThreadsAuditLong, true},
			} {
				e.a.OpenThread(ch, tc.root)
				var tv *messages.ThreadView
				e.until(tc.name+"'s last reply", 15*time.Second, func() bool {
					if tv = e.threadView(ch, tc.root); tv == nil {
						return false
					}
					if tc.long {
						tv.ScrollToBottom() // it opens at the root (not followed)
					}
					_, ok := tv.NewestRowBottom()
					return ok && (tc.long || tv.ContentHeight() > 0)
				})
				e.settle(800 * time.Millisecond)
				c := e.a.convoFor(ch, tc.root)
				box := replyBoxRect(c)
				if box.Empty() {
					t.Fatalf("%s: no reply box", tc.name)
				}
				bottom, ok := tv.NewestRowBottom()
				if !ok {
					t.Fatalf("%s: the last reply isn't on screen", tc.name)
				}
				if gap := box.Min.Y - bottom; gap != slackThreadGap {
					t.Errorf("%s %s: %d px between the last reply and the reply box, Slack %d", tc.name, mode, gap, slackThreadGap)
				}
				fit := tv.ContentHeight() > 0
				if fit == tc.long {
					t.Errorf("%s: content fits the pane: %v", tc.name, fit)
				}
				if e.gpu == nil || dir == "" {
					continue
				}
				img := image.NewRGBA(image.Rectangle{Max: e.size})
				if err := e.gpu.Screenshot(img); err != nil {
					t.Fatal(err)
				}
				pane := image.Rect(e.size.X-e.a.secondary.drawnW, 0, e.size.X, e.size.Y)
				crop := img.SubImage(image.Rect(pane.Min.X, max(0, bottom-140), pane.Max.X, min(e.size.Y, box.Max.Y+40)))
				f, err := os.Create(filepath.Join(dir, "thread-reply-gap-"+tc.name+"-"+mode+".png"))
				if err != nil {
					t.Fatal(err)
				}
				if err := png.Encode(f, crop); err != nil {
					t.Fatal(err)
				}
				f.Close()
				// short of the list's scrollbar: Slack's track is 8px wide and
				// 4px in from the list's right (it shows a moment after a scroll)
				threadGapPixels(t, tc.name+" "+mode, img, pane, box, bottom, tv.ListRect().Max.X-e.px(12))
			}
		})
	}
}

// replyBoxRect is a conversation's reply box in window coordinates.
func replyBoxRect(c *convo) image.Rectangle {
	if c == nil || c.comp == nil {
		return image.Rectangle{}
	}
	if b, ok := c.comp.(interface{ BoxRect() image.Rectangle }); ok {
		return b.BoxRect()
	}
	return image.Rectangle{}
}

// threadGapPixels: between the last reply's bottom edge and the box only
// pane background, except the focused box's shadow (crShadow: a few px
// around it); the box's top border is ink.
func threadGapPixels(t *testing.T, name string, img *image.RGBA, pane, box image.Rectangle, bottom, track int) {
	t.Helper()
	at := func(x, y int) color.NRGBA {
		c := img.RGBAAt(x, y)
		return color.NRGBA{c.R, c.G, c.B, c.A}
	}
	x0, x1 := pane.Min.X+2, min(pane.Max.X-14, track) // clear of the pane's edge and the scrollbar's track
	bg := at(x0, bottom)
	const shadow = 4
	for y := bottom; y < box.Min.Y-shadow; y++ {
		for x := x0; x < x1; x++ {
			if !near2(at(x, y), bg) {
				t.Errorf("%s: %v at (%d,%d) in the gap over the reply box (pane %v)", name, at(x, y), x, y, bg)
				return
			}
		}
	}
	if b := at((box.Min.X+box.Max.X)/2, box.Min.Y); near2(b, bg) {
		t.Errorf("%s: no border at the box's top (y=%d): %v, pane %v", name, box.Min.Y, b, bg)
	}
}
