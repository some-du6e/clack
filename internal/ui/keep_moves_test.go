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
	// at rest: two frames in a row the same (a tooltip or a card came and
	// faded in, a picture loaded)
	rest := func() ([]byte, bool) {
		for i := 0; i < 12; i++ {
			e.settle(60 * time.Millisecond)
			a := shot()
			e.frame()
			if bytes.Equal(a, shot()) {
				return a, true
			}
		}
		return nil, false
	}
	rng := rand.New(rand.NewSource(1))
	visit := func(where string, area image.Rectangle, points int) (kept, moves int) {
		for i := 0; i < points; i++ {
			p := area.Min.Add(image.Pt(rng.Intn(area.Dx()), rng.Intn(area.Dy())))
			e.moveMouse(p)
			before, still := rest()
			if !still {
				continue // something plays here
			}
			n := 0
			for k := 0; k < 6; k++ {
				p = p.Add(image.Pt(rng.Intn(9)-4, rng.Intn(5)-2))
				moves++
				if e.moveMouse(p) {
					break // the window draws a frame for it: nothing to check
				}
				kept++
				n++
			}
			if n == 0 {
				continue
			}
			e.r.WakeupTime()
			e.frame() // with the kept moves (and the one that asked, if any)
			if n == 6 && !bytes.Equal(before, shot()) {
				// the time alone may have changed it (a minute, a fade)
				if again, still := rest(); still && !bytes.Equal(before, again) {
					t.Errorf("%s: %d moves to %v asked for no frame, and the frame with them draws something else", where, n, p)
				}
			}
		}
		t.Logf("%s: %d of %d moves asked for no frame", where, kept, moves)
		return kept, moves
	}

	window := image.Rectangle{Max: e.size}
	visit("the window", window, 60)
	list := image.Rectangle{Min: e.a.primaryOrigin.Add(image.Pt(0, 120)), Max: e.size.Sub(image.Pt(40, 200))}
	if kept, moves := visit("the messages", list, 40); kept*2 < moves {
		t.Errorf("over the messages %d of %d moves asked for no frame, want most", kept, moves)
	}
	e.a.Navigate("activity")
	e.settle(time.Second)
	visit("Activity", window, 30)
}
