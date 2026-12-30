package ui

import (
	"bytes"
	"image"
	"math/rand"
	"os"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// moveMouse is the mouse at p, and says whether the window would draw a
// frame for it now (Gio patch 70, keepmove).
func (e *perfEnv) moveMouse(p image.Point) (asked bool) {
	e.r.WakeupTime() // what the last frame asked for
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(p.X), float32(p.Y)), Time: time.Since(e.start)})
	_, asked = e.r.WakeupTime()
	return asked
}

// A mouse move that asks for no frame changes nothing: laying the window out
// with it draws the very pixels that were there. Points all over a channel,
// a thread beside it and Activity, each with a few moves around it. And most
// moves inside a message are such moves: each was the whole window laid out.
func TestKeptMovesChangeNoPixel(t *testing.T) {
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
	// same: two screenshots alike, the composer's caret aside, which blinks
	// whatever the pointer does
	same := func(a, b []byte) bool {
		r := changedBox(a, b, e.size.X)
		return r.Dx() <= 2 && r.Dy() <= 40
	}
	// at rest: two frames in a row the same (a tooltip or a card came and
	// faded in, a picture loaded)
	rest := func() ([]byte, bool) {
		for i := 0; i < 12; i++ {
			e.settle(60 * time.Millisecond)
			a := shot()
			e.frame()
			if same(a, shot()) {
				return a, true
			}
		}
		return nil, false
	}
	rng := rand.New(rand.NewSource(1))
	visit := func(where string, area image.Rectangle, points int, step image.Point) (kept, moves int) {
		for i := 0; i < points; i++ {
			p := area.Min.Add(image.Pt(rng.Intn(area.Dx()), rng.Intn(area.Dy())))
			e.moveMouse(p)
			before, still := rest()
			if !still {
				continue // something plays here
			}
			at, path := p, make([]image.Point, 6)
			for k := range path {
				p = p.Add(image.Pt(rng.Intn(2*step.X+1)-step.X, rng.Intn(2*step.Y+1)-step.Y))
				path[k] = p
			}
			n := 0
			for _, p := range path {
				moves++
				if e.moveMouse(p) {
					break // the window draws a frame for it: nothing to check
				}
				kept++
				n++
			}
			e.frame() // with the kept moves (and the one that asked, if any)
			if n < len(path) || same(before, shot()) {
				continue
			}
			// Something else is drawn. A tooltip or a card may have come by
			// its own delay meanwhile: go there again, wait those out, and
			// see whether the moves alone change it.
			e.moveMouse(image.Pt(1, 1))
			e.settle(300 * time.Millisecond)
			e.moveMouse(at)
			e.settle(2 * time.Second)
			before, still = rest()
			if !still {
				continue
			}
			for _, p := range path {
				if e.moveMouse(p) {
					still = false
				}
			}
			e.frame()
			if after := shot(); still && !same(before, after) {
				t.Errorf("%s: the moves from %v to %v asked for no frame, and the frame with them draws %v anew", where, at, p, changedBox(before, after, e.size.X))
			}
		}
		t.Logf("%s: %d of %d moves asked for no frame", where, kept, moves)
		return kept, moves
	}

	window := image.Rectangle{Max: e.size}
	small, stride := image.Pt(4, 2), image.Pt(60, 14) // inside a thing, and from one to the next
	visit("the window", window, 60, small)
	visit("across the window", window, 60, stride)
	list := image.Rectangle{Min: e.a.primaryOrigin.Add(image.Pt(0, 120)), Max: e.size.Sub(image.Pt(40, 200))}
	if kept, moves := visit("the messages", list, 40, small); kept*2 < moves {
		t.Errorf("over the messages %d of %d moves asked for no frame, want most", kept, moves)
	}
	visit("across the messages", list, 40, stride)
	box := image.Rect(e.a.primaryOrigin.X, e.size.Y-150, e.size.X-40, e.size.Y-20)
	visit("across the composer", box, 30, stride)
	e.a.Navigate("activity")
	e.settle(time.Second)
	visit("Activity", window, 30, small)
	visit("across Activity", window, 30, stride)
}

// changedBox is the smallest box round the pixels two screenshots w wide
// differ in.
func changedBox(a, b []byte, w int) (r image.Rectangle) {
	if bytes.Equal(a, b) {
		return r
	}
	for i := 0; i < len(a); i += 4 {
		if !bytes.Equal(a[i:i+4], b[i:i+4]) {
			at := image.Pt(i/4%w, i/4/w)
			r = r.Union(image.Rectangle{Min: at, Max: at.Add(image.Pt(1, 1))})
		}
	}
	return r
}
