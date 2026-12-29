package ui

import (
	"image"
	"os"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/some-du6e/clack/internal/fakeslack"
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
