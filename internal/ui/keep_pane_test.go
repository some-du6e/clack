package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// hoverFrame draws e's next frame as the window's loop does, the pointer at
// p first.
func (e *perfEnv) hoverFrame(p image.Point) {
	at, asked := e.r.WakeupTime()
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(p.X), float32(p.Y)), Time: time.Since(e.start)})
	if t, ok := e.r.WakeupTime(); ok && (!asked || t.Before(at)) {
		at, asked = t, true
	}
	e.quietFrame(asked, at)
}

// The mouse crossing the messages shows the sidebar's last ops again, and a
// frame with it draws the very pixels that laying the whole window out does.
// Whatever changes the sidebar lays it out in that frame: the pointer coming
// in, new data, another conversation.
func TestSidebarKeptWhileMouseIsElsewhere(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.HackClub)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	if e.gpu == nil {
		w, err := pixeltest.NewWindow(e.size.X, e.size.Y)
		if err != nil {
			if os.Getenv("CLACK_PIXEL_TESTS") != "" {
				t.Fatalf("headless window: %v", err)
			}
			t.Logf("no headless GPU (%v): the pixels aren't compared; CI's pixel tests do", err)
		} else {
			e.gpu = w
		}
	}
	gpu := e.gpu
	e.gpu = nil // the frames in between are laid out only
	if gpu != nil {
		t.Cleanup(gpu.Release)
	}
	e.waitReady()
	ch := e.fs.ChannelIDs()[1]
	e.openChannel(ch)
	e.until("history", 10*time.Second, func() bool { return e.loadedMessages(ch) > 0 })
	e.settle(2 * time.Second)

	pane := &e.a.sidebar.pane
	shot := func() []byte {
		if gpu == nil {
			return nil
		}
		if err := gpu.Frame(&e.ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rectangle{Max: e.size})
		if err := gpu.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		return img.Pix
	}
	mid := e.a.primaryOrigin.X + (e.size.X-e.a.primaryOrigin.X)/2
	at := func(i int) image.Point {
		return image.Pt(mid, e.a.primaryOrigin.Y+140+(i*23)%(e.size.Y-e.a.primaryOrigin.Y-360))
	}

	const n = 60
	e.hoverFrame(at(0))
	again0, compared := pane.again, 0
	for i := 1; i <= n; i++ {
		was := pane.again
		e.hoverFrame(at(i))
		if gpu == nil || pane.again == was || i%6 != 0 {
			continue
		}
		kept := shot()
		e.a.Invalidate()
		laid := pane.again
		e.frame() // the same state, everything laid out
		if pane.again != laid {
			t.Fatal("a frame after an Invalidate kept the sidebar")
		}
		compared++
		if r := changedBox(kept, shot(), e.size.X); r.Dx() > 2 || r.Dy() > 40 { // the caret blinks
			t.Errorf("move %d: laying the window out draws %v anew over the frame that kept the sidebar", i, r)
		}
	}
	if kept := pane.again - again0; kept < n/2 {
		t.Errorf("%d of %d frames of the mouse crossing the messages kept the sidebar, want most", kept, n)
	}
	t.Logf("%d of %d frames kept the sidebar, %d compared", pane.again-again0, n, compared)
	if gpu != nil && compared == 0 {
		t.Error("no kept frame was compared")
	}

	// the pointer goes to a row of the sidebar: it is laid out and hovered
	e.settle(300 * time.Millisecond)
	was := pane.again
	in := e.a.sidebar.origin.Add(image.Pt(90, 200))
	e.hoverFrame(in)
	if pane.again != was || !e.a.sidebar.hover {
		t.Errorf("the pointer came into the sidebar: kept %v, hovered %v", pane.again != was, e.a.sidebar.hover)
	}
	e.hoverFrame(at(1)) // and out again
	if e.a.sidebar.hover {
		t.Error("the pointer left the sidebar and it is still hovered")
	}
	e.settle(300 * time.Millisecond)

	// new data: the next frame lays it out, mouse or no mouse
	e.hoverFrame(at(2))
	was = pane.again
	e.a.Invalidate()
	e.hoverFrame(at(3))
	if pane.again != was {
		t.Error("the sidebar was kept in a frame an Invalidate asked for too")
	}
	// another conversation: its row is the selected one
	e.hoverFrame(at(4))
	was = pane.again
	e.a.Navigate("c/" + e.fs.ChannelIDs()[2])
	e.hoverFrame(at(5))
	if pane.again != was {
		t.Error("the sidebar was kept over a navigation")
	}
}

// The mouse crossing the sidebar shows the message list's last ops again: the
// same pixels as laying it out, and it stays a list on screen. It is laid out
// a few times a second all the same (messages.KeepMax), and whenever something
// of its own changed or the pointer comes into it.
func TestListKeptWhileMouseIsInSidebar(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.HackClub)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	if e.gpu == nil {
		w, err := pixeltest.NewWindow(e.size.X, e.size.Y)
		if err != nil {
			if os.Getenv("CLACK_PIXEL_TESTS") != "" {
				t.Fatalf("headless window: %v", err)
			}
			t.Logf("no headless GPU (%v): the pixels aren't compared; CI's pixel tests do", err)
		} else {
			e.gpu = w
		}
	}
	gpu := e.gpu
	e.gpu = nil // the frames in between are laid out only
	if gpu != nil {
		t.Cleanup(gpu.Release)
	}
	e.waitReady()
	ch := e.fs.ChannelIDs()[1]
	e.openChannel(ch)
	e.until("history", 10*time.Second, func() bool { return e.loadedMessages(ch) > 0 })
	e.settle(2 * time.Second)

	c := e.a.convoFor(ch, "")
	pane := c.pane
	if pane == nil {
		t.Fatal("the list was drawn and nothing of it kept")
	}
	pane.max = time.Hour // the test's frames are slow ones; its own limit is tried below
	shot := func() []byte {
		if gpu == nil {
			return nil
		}
		if err := gpu.Frame(&e.ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rectangle{Max: e.size})
		if err := gpu.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		return img.Pix
	}
	side := func(i int) image.Point { // rows of the sidebar
		return e.a.sidebar.origin.Add(image.Pt(90, 160+(i*19)%(e.size.Y-360)))
	}

	const n = 60
	e.hoverFrame(side(0))
	e.settle(300 * time.Millisecond)
	again0, compared := pane.again, 0
	for i := 1; i <= n; i++ {
		was := pane.again
		e.hoverFrame(side(i))
		if gpu == nil || pane.again == was || i%6 != 0 {
			continue
		}
		kept := shot()
		e.a.Invalidate()
		laid := pane.again
		// the same state, everything laid out, at the same time: a row's
		// tooltip or card comes up a moment after the pointer does
		e.frameAt(e.now.Add(time.Microsecond))
		if pane.again != laid {
			t.Fatal("a frame after an Invalidate kept the list")
		}
		compared++
		if r := changedBox(kept, shot(), e.size.X); r.Dx() > 2 || r.Dy() > 40 { // the caret blinks
			t.Errorf("move %d: laying the window out draws %v anew over the frame that kept the list", i, r)
		}
	}
	if kept := pane.again - again0; kept < n/2 {
		t.Errorf("%d of %d frames of the mouse crossing the sidebar kept the list, want most", kept, n)
	}
	t.Logf("%d of %d frames kept the list, %d compared", pane.again-again0, n, compared)
	if gpu != nil && compared == 0 {
		t.Error("no kept frame was compared")
	}

	// past its limit it is laid out, mouse or no mouse
	e.hoverFrame(side(1))
	pane.max = time.Nanosecond
	was := pane.again
	e.hoverFrame(side(2))
	if pane.again != was {
		t.Error("the list was kept past its limit")
	}
	pane.max = time.Hour

	// a message that comes is drawn at once
	e.hoverFrame(side(3))
	list := c.list.(channelList)
	ts, ev := fs.PostQuiet(ch, fs.GroupDMUsers()[0].ID, "a synthetic message under a resting list")
	raw, _ := json.Marshal(ev)
	chJSON, _ := json.Marshal(ch)
	e.a.data.core.Inject(slack.Event{Type: "message", Channel: chJSON, Raw: raw}) // no socket in this window
	e.until("the new message's row", 10*time.Second, func() bool {
		for _, r := range list.VisibleRows() {
			if r.Key == ts {
				return true
			}
		}
		return false
	})

	// the pointer comes into it: a row is hovered in that frame
	e.settle(300 * time.Millisecond)
	e.hoverFrame(side(4))
	was = pane.again
	mid := e.a.primaryOrigin.Add(image.Pt((e.size.X-e.a.primaryOrigin.X)/2, 300))
	e.hoverFrame(mid)
	if pane.again != was {
		t.Error("the list was kept as the pointer came into it")
	}
	if _, ok := list.Keepable(e.a.frameNow); ok {
		t.Error("the pointer is in the list and it may be kept")
	}

	// off the screen, nothing of it is kept
	e.openChannel(e.fs.ChannelIDs()[2])
	e.settle(200 * time.Millisecond)
	if c.pane != nil {
		t.Error("another conversation is on screen and the list's drawing is still held")
	}
}

// Scrolling a list lays out that list: the sidebar, and the channel beside a
// thread that scrolls, show their last ops again, the same pixels as laying
// them out. The list under the pointer scrolls in every frame.
func TestPanesKeptWhileAListScrolls(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.HackClub)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	ch := fs.ChannelIDs()[1]
	users := fs.GroupDMUsers()
	root, _ := fs.PostQuiet(ch, users[0].ID, "a synthetic thread's root")
	for i := range 60 {
		fs.PostReplyQuiet(ch, root, users[i%len(users)].ID, strings.Repeat("words that wrap ", 1+i%9))
	}
	e := startEnv(t, fs, t.TempDir())
	if e.gpu == nil {
		w, err := pixeltest.NewWindow(e.size.X, e.size.Y)
		if err != nil {
			if os.Getenv("CLACK_PIXEL_TESTS") != "" {
				t.Fatalf("headless window: %v", err)
			}
			t.Logf("no headless GPU (%v): the pixels aren't compared; CI's pixel tests do", err)
		} else {
			e.gpu = w
		}
	}
	gpu := e.gpu
	e.gpu = nil // the frames in between are laid out only
	if gpu != nil {
		t.Cleanup(gpu.Release)
	}
	e.waitReady()
	e.openChannel(ch)
	e.until("history", 10*time.Second, func() bool { return e.loadedMessages(ch) > 0 })
	e.a.OpenThread(ch, root)
	tops := func(ts string) map[string]int {
		m := map[string]int{}
		if c := e.a.convos[ch+"/"+ts]; c != nil {
			if l, ok := c.list.(interface{ RowRects() []messages.RowRect }); ok {
				for _, r := range l.RowRects() {
					m[r.TS] = r.R.Min.Y
				}
			}
		}
		return m
	}
	e.until("the thread", 10*time.Second, func() bool { return len(tops(root)) > 3 })
	e.settle(2 * time.Second)
	shot := func() []byte {
		if gpu == nil {
			return nil
		}
		if err := gpu.Frame(&e.ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rectangle{Max: e.size})
		if err := gpu.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		return img.Pix
	}
	split := e.a.secondaryOrigin.X
	list := e.a.convoFor(ch, "").pane
	if list == nil {
		t.Fatal("the channel's list was drawn and nothing of it kept")
	}
	list.max = time.Hour // the test's frames are slow ones
	for _, c := range []struct {
		name, ts string
		at       image.Point
		dy       float32
		kept     []*uint64 // how often each pane that stays was shown again
		right    int       // and where the last of them ends
	}{
		{"the channel", "", image.Pt((e.a.primaryOrigin.X+split)/2, e.size.Y/3), -9, []*uint64{&e.a.sidebar.pane.again}, e.a.primaryOrigin.X},
		{"the thread", root, image.Pt((split+e.size.X)/2, e.size.Y/3), 9, []*uint64{&e.a.sidebar.pane.again, &list.again}, split},
	} {
		e.hoverFrame(c.at)
		// past the bar of the list scrolled before, which goes by itself
		// 1.2 s after: between the two shots, as it happened
		e.settle(1500 * time.Millisecond)
		var was []uint64
		for _, k := range c.kept {
			was = append(was, *k)
		}
		const n = 40
		moved, compared := 0, 0
		for i := range n {
			y0, again := tops(c.ts), *c.kept[len(c.kept)-1]
			e.r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(float32(c.at.X), float32(c.at.Y)), Scroll: f32.Pt(0, c.dy), Time: time.Since(e.start)})
			wake, asked := e.r.WakeupTime()
			e.quietFrame(asked, wake)
			for k, y := range tops(c.ts) {
				if y1, ok := y0[k]; ok && y1 != y {
					moved++
					break
				}
			}
			if gpu == nil || i%8 != 7 || *c.kept[len(c.kept)-1] == again {
				continue
			}
			kept := shot()
			e.a.Invalidate()
			e.frameAt(e.now.Add(time.Microsecond)) // the same state, everything laid out
			laid := shot()
			compared++
			// the panes kept, not the composer under the list: its box and
			// caret move on between two frames laid out whole too
			bottom := e.a.convoFor(ch, "").list.(interface{ ListRect() image.Rectangle }).ListRect().Max.Y
			if bottom <= 0 {
				t.Fatal("the channel's list is nowhere")
			}
			for p := 0; p < len(kept); p += 4 {
				at := image.Pt(p/4%e.size.X, p/4/e.size.X)
				if at.X < c.right && (at.X < e.a.primaryOrigin.X || at.Y < bottom) && !bytes.Equal(kept[p:p+4], laid[p:p+4]) {
					t.Errorf("%s, scroll %d: a kept pane differs from one laid out, at %v", c.name, i, at)
					break
				}
			}
		}
		if moved < n*3/4 {
			t.Errorf("%s: scrolled in %d of %d frames", c.name, moved, n)
		}
		for i, k := range c.kept {
			if got := *k - was[i]; got < n/2 {
				t.Errorf("%s scrolled: pane %d was kept in %d of %d frames, want most", c.name, i, got, n)
			}
		}
		if gpu != nil && compared == 0 {
			t.Errorf("%s: no kept frame was compared", c.name)
		}
		t.Logf("%s: moved in %d of %d frames, %d compared", c.name, moved, n, compared)
	}
}

// treesBridge stands in for a plugin runtime that wraps each component it
// patches in a box: answer delivers the trees asked for since the last call.
type treesBridge struct {
	slotBridge
	k    int
	asks []treeAsk
}

type treeAsk struct {
	root uint64
	name string
}

func (b *treesBridge) Render(root uint64, name string, _ []byte) {
	b.asks = append(b.asks, treeAsk{root, name})
}

func (b *treesBridge) deliver(t *testing.T, a treeAsk) {
	t.Helper()
	b.k += 2
	if err := slackc.Deliver(a.root, []byte(fmt.Sprintf(`[{"t":"div","k":%d,"c":[{"t":"@","n":%q,"k":%d}]}]`, b.k, a.name, b.k+1))); err != nil {
		t.Fatal(err)
	}
}

// A plugin's new tree for a message lays out the messages and keeps the
// sidebar, whose rows have trees of their own: the same pixels as laying it
// out. A sidebar row's new tree lays the sidebar out.
func TestPaneKeptUnderAnotherPanesTree(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.HackClub)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	gpu := e.gpu
	if gpu == nil {
		if gpu, err = pixeltest.NewWindow(e.size.X, e.size.Y); err != nil {
			if os.Getenv("CLACK_PIXEL_TESTS") != "" {
				t.Fatalf("headless window: %v", err)
			}
			t.Logf("no headless GPU (%v): the pixels aren't compared; CI's pixel tests do", err)
			gpu = nil
		}
	}
	e.gpu = nil // the frames in between are laid out only
	if gpu != nil {
		t.Cleanup(gpu.Release)
	}
	e.waitReady()
	ch := e.fs.ChannelIDs()[1]
	e.openChannel(ch)
	e.until("history", 10*time.Second, func() bool { return e.loadedMessages(ch) > 0 })
	e.settle(time.Second)

	b := &treesBridge{k: 1 << 30}
	slackc.SetBridge(b)
	slackc.SetPatched([]string{"ConnectedChannel", "MessageText"})
	t.Cleanup(func() { slackc.Reset(); slackc.SetBridge(nil) })
	last := map[string]treeAsk{}
	for i := 0; i < 50; i++ {
		e.settle(50 * time.Millisecond)
		if len(b.asks) == 0 && len(last) == 2 {
			break
		}
		for _, a := range b.asks {
			b.deliver(t, a)
			last[a.name] = a
		}
		b.asks = nil
	}
	if len(last) != 2 || len(b.asks) != 0 {
		t.Fatalf("the patched rows never settled: %v, %d still asked", last, len(b.asks))
	}
	mid := e.a.primaryOrigin.Add(image.Pt((e.size.X-e.a.primaryOrigin.X)/2, 300))
	e.hoverFrame(mid)
	e.settle(300 * time.Millisecond)

	shot := func() []byte {
		if err := gpu.Frame(&e.ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rectangle{Max: e.size})
		if err := gpu.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		return img.Pix
	}
	pane := &e.a.sidebar.pane
	const n = 12
	kept := func(name string) (kept int) {
		for range n {
			was := pane.again
			b.deliver(t, last[name])
			at, asked := e.r.WakeupTime()
			e.quietFrame(asked, at)
			if pane.again == was {
				continue
			}
			kept++
			if gpu == nil || kept%4 != 1 {
				continue
			}
			again := shot()
			e.a.Invalidate()
			e.frameAt(e.now.Add(time.Microsecond)) // the same state, everything laid out
			laid := shot()
			for p := 0; p < len(again); p += 4 {
				if at := image.Pt(p/4%e.size.X, p/4/e.size.X); at.X < e.a.primaryOrigin.X && !bytes.Equal(again[p:p+4], laid[p:p+4]) {
					t.Errorf("%s: the kept sidebar differs from one laid out, at %v", name, at)
					break
				}
			}
		}
		return kept
	}
	if got := kept("MessageText"); got < n/2 {
		t.Errorf("a message's new tree kept the sidebar in %d of %d frames, want most", got, n)
	}
	if got := kept("ConnectedChannel"); got != 0 {
		t.Errorf("the sidebar's own row had a new tree and it was kept in %d of %d frames", got, n)
	}
}
