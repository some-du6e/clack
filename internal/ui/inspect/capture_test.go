package inspect

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"weak"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/uiguard"
)

func TestInspectCapture(t *testing.T) {
	t.Run("ShiftClickSameAsReviewed", testShiftClickSameAsReviewed)
	t.Run("TreeBoxOver", testTreeBoxOver)
}

// Two captures on their way to the clipboard at once (review of a8fa243c):
// each one's delivery ran on a goroutine of its own, so a big capture's
// (0.4-0.7 s: its colours, image and PNG) could finish after a small one
// taken after it and put the older image on the clipboard last, and two
// captures in the same second wrote the same files.

// TestDeliveriesInOrder: a capture taken while an earlier one is still
// being copied reaches the clipboard after it, so the newest one is what
// the clipboard holds.
func TestDeliveriesInOrder(t *testing.T) {
	e := newDragEnv(t)
	var mu sync.Mutex
	var order []image.Point
	calls := 0
	hold := make(chan struct{})
	WriteImage = func(img image.Image) error {
		mu.Lock()
		calls++
		first := calls == 1
		mu.Unlock()
		if first {
			<-hold
		}
		mu.Lock()
		order = append(order, img.Bounds().Size())
		mu.Unlock()
		return nil
	}
	count := func() (int, int) {
		mu.Lock()
		defer mu.Unlock()
		return calls, len(order)
	}
	// the primary area, copied at once (Shift), held at the clipboard
	big := f32.Pt(400, 300)
	e.startAt(big, "primary")
	e.shiftClick(big, true, true)
	e.frame()
	for dl := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		if c, _ := count(); c == 1 {
			break
		}
		if time.Now().After(dl) {
			close(hold)
			t.Fatal("the first capture never reached the clipboard")
		}
	}
	// the sidebar, smaller, while the first is still being copied
	small := f32.Pt(100, 300)
	e.startAt(small, "sidebar")
	e.shiftClick(small, true, true)
	e.frame()
	time.Sleep(300 * time.Millisecond)
	if c, _ := count(); c != 1 {
		t.Errorf("the second capture reached the clipboard (%d writes) while the first was still being copied", c)
	}
	close(hold)
	for dl := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, n := count(); n == 2 {
			break
		}
		if time.Now().After(dl) {
			t.Fatal("both captures never reached the clipboard")
		}
	}
	e.tool.Wait()
	mu.Lock()
	defer mu.Unlock()
	a, b := order[0], order[1]
	if a.X*a.Y <= b.X*b.Y {
		t.Errorf("clipboard writes %v then %v: the smaller (newer) capture's image went first, the older one's last", a, b)
	}
}

// TestDeliveriesInOrderWithText: a capture whose image the clipboard
// refused (it falls back to text) and a newer one copied as an image reach
// the clipboard in the order they were taken (review of a614d3b3: the
// test before this saw the text first through timing alone). The older
// capture is held at the clipboard while the newer one, small, composes
// and waits for it; the clipboard then refuses the older image ("clipboard
// busy"), so its text goes to the window's clipboard, which takes it only
// in a frame. With no frame drawn (1.5 s: the text's handoff waits 3 s at
// most) the newer image waits; once frames come, the text lands, then the
// image.
func TestDeliveriesInOrderWithText(t *testing.T) {
	e := newDragEnv(t)
	e.content = drawPill
	var mu sync.Mutex
	var got []string
	calls := 0
	note := func(s string) {
		mu.Lock()
		got = append(got, s)
		mu.Unlock()
	}
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
	hold := make(chan error)
	e.onClip = func(string) { note("text") }
	WriteImage = func(image.Image) error {
		mu.Lock()
		calls++
		first := calls == 1
		mu.Unlock()
		if first {
			return <-hold // held, then refused
		}
		note("image")
		return nil
	}
	// the older: the primary area, copied at once (Shift)
	big := f32.Pt(700, 300)
	e.startAt(big, "primary")
	e.shiftClick(big, true, true)
	e.frame()
	for dl := time.Now().Add(10 * time.Second); count() < 1; time.Sleep(time.Millisecond) {
		if time.Now().After(dl) {
			t.Fatal("the older capture never reached the clipboard")
		}
	}
	// the newer: the pill, copied at once, while the older is held
	small := f32.Pt(400, 300)
	e.startAt(small, "Pill")
	e.shiftClick(small, true, true)
	e.frame()
	time.Sleep(300 * time.Millisecond) // the pill's shot (88x68 px at 4x) composes in milliseconds: it waits for the older
	hold <- errors.New("clipboard busy")
	early := 0 // no frame: the older's text can't reach the clipboard, so nor may the newer image
	for dl := time.Now().Add(1500 * time.Millisecond); early == 0 && time.Now().Before(dl); time.Sleep(5 * time.Millisecond) {
		if c := count(); c != 1 {
			early = c
		}
	}
	if early != 0 {
		t.Errorf("the newer capture's image reached the clipboard (%d writes) before a frame took the older one's text", early)
	}
	for dl := time.Now().Add(10 * time.Second); time.Now().Before(dl); {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= 2 {
			break
		}
		e.frame()
		time.Sleep(2 * time.Millisecond)
	}
	e.tool.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0] != "text" || got[1] != "image" {
		t.Errorf("the clipboard took %q, want the older capture's text, then the newer one's image", got)
	}
}

// TestNoShotLogsAtOnce: a pick whose shot failed goes out as text at
// once, and its stage-time line says so (review of a614d3b3: it logged an
// Enter nobody pressed, "before the review showed").
func TestNoShotLogsAtOnce(t *testing.T) {
	e := newDragEnv(t)
	e.content = drawPill
	Shoot = func(op.CallOp, image.Rectangle, float32) (*image.RGBA, error) {
		return nil, errors.New("no headless GPU")
	}
	var mu sync.Mutex
	texts := 0
	e.onClip = func(string) { mu.Lock(); texts++; mu.Unlock() }
	got := func() int { mu.Lock(); defer mu.Unlock(); return texts }
	p := f32.Pt(400, 300)
	e.startAt(p, "Pill")
	e.press(p)
	e.frame()
	e.releaseAt(p)
	for dl := time.Now().Add(10 * time.Second); got() == 0; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(dl) {
			t.Fatal("the pick with no shot never reached the clipboard as text")
		}
		e.frame()
	}
	e.frame()
	e.tool.Wait()
	if line := LastTimes(); !strings.Contains(line, "; no shot: copied as text at once:") || strings.Contains(line, "Enter") {
		t.Errorf("a pick with no shot logged %q, want it copied as text at once, with no Enter", line)
	}
}

// TestSaveUniqueStems: two reports saved in the same second keep a stem
// each, every image beside its own text, and their names sort in the
// order they were saved (what lists the folder by name, as the ui tests'
// readReport does, finds the newest last).
func TestSaveUniqueStems(t *testing.T) {
	dir := t.TempDir()
	when := time.Date(2026, 11, 19, 5, 14, 34, 120e6, time.UTC)
	a, err := save(dir, when, []byte("image a"), "text a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := save(dir, when.Add(300*time.Millisecond), []byte("image b"), "text b")
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatalf("two reports in one second saved as one stem %q", a)
	}
	if !(a+".txt" < b+".txt") || !(a+".png" < b+".png") {
		t.Errorf("the second report's files (%s) sort before the first's (%s)", b, a)
	}
	for _, c := range []struct{ stem, img, txt string }{{a, "image a", "text a"}, {b, "image b", "text b"}} {
		img, err1 := os.ReadFile(c.stem + ".png")
		txt, err2 := os.ReadFile(c.stem + ".txt")
		if err1 != nil || err2 != nil || !bytes.Equal(img, []byte(c.img)) || string(txt) != c.txt {
			t.Errorf("%s: image %q (%v), text %q (%v); want %q, %q", c.stem, img, err1, txt, err2, c.img, c.txt)
		}
	}
}

// The tool on its own, through a real Gio router: a plain click, or a
// drag past dragSlop (which grabs the region dragged out: the shot is
// that region, as it was, at ShotDensity), opens the review first; a
// Shift+click copies the element's report at once. A short drag is still a
// click that picks, the review marks rects in the shot's pixels, takes
// the last one back, and Enter copies an image with them blurred out;
// Esc drops the report.

type dragHost struct {
	mu     sync.Mutex
	posted []func()
	toasts []string
	size   image.Point
	frozen []bool // Frozen's calls
	reset  bool   // a freeze ended: the next frame resets the pointers
}

func (h *dragHost) Theme() *theme.Theme { return nil }
func (h *dragHost) Describer() func(*Report, *Redactor) {
	return func(r *Report, red *Redactor) { r.Page = red.Route("c/C0123456789") }
}
func (h *dragHost) ConvKind(string) string { return "" }
func (h *dragHost) Invalidate()            {}
func (h *dragHost) ConfigDir() string      { return "" }
func (h *dragHost) Toast(s string)         { h.toasts = append(h.toasts, s) }
func (h *dragHost) Frozen(on bool) {
	h.frozen = append(h.frozen, on)
	h.reset = h.reset || !on
}
func (h *dragHost) Regions() []Region {
	return []Region{{Name: "window", Rect: image.Rectangle{Max: h.size}}, {Name: "sidebar", Rect: image.Rect(0, 0, 200, h.size.Y)}, {Name: "primary", Rect: image.Rect(200, 0, h.size.X, h.size.Y)}}
}
func (h *dragHost) Post(f func()) {
	h.mu.Lock()
	h.posted = append(h.posted, f)
	h.mu.Unlock()
}

func (h *dragHost) drain() {
	h.mu.Lock()
	fs := h.posted
	h.posted = nil
	h.mu.Unlock()
	for _, f := range fs {
		f()
	}
}

// noiseShot is a shot whose every pixel differs from its neighbours
// (what a shot of text looks like at this scale, and worse).
func noiseShot(size image.Point, seed int) *image.RGBA {
	img := image.NewRGBA(image.Rectangle{Max: size})
	for y := 0; y < size.Y; y++ {
		for x := 0; x < size.X; x++ {
			v := uint8((x*37 + y*91 + seed*13 + (x*y)%7*29) % 256)
			img.SetRGBA(x, y, color.RGBA{v, 255 - v, v / 2, 0xff})
		}
	}
	return img
}

type dragEnv struct {
	t      *testing.T
	r      input.Router
	ops    op.Ops
	tool   *Tool
	host   *dragHost
	size   image.Point
	shots  []image.Rectangle
	ks     []float32
	copied image.Image
	// content draws the window under the tool (none: an empty window)
	content func(gtx layout.Context)
	// frozen: the last frame was drawn from the frozen frame (Frame)
	frozen bool
	// scale is the window's px per dp (0: 1)
	scale float32
	// onClip hears each text the window's clipboard took in a frame
	onClip func(text string)
	// skew puts the frames' clock ahead of time.Now (wait): the review
	// arms a region's copy keys by frame time
	skew time.Duration
}

func newDragEnv(t *testing.T) *dragEnv { return newDragEnvAt(t, image.Pt(900, 600), 1) }

// newDragEnvAt is newDragEnv for a window size px at scale px per dp.
func newDragEnvAt(t *testing.T, size image.Point, scale float32) *dragEnv {
	e := &dragEnv{t: t, size: size, scale: scale, content: func(layout.Context) {}}
	e.host = &dragHost{size: e.size}
	e.tool = New(e.host, key.Filter{Name: "D", Required: key.ModShortcut | key.ModAlt | key.ModShift})
	prevShoot, prevWrite := Shoot, WriteImage
	Shoot = func(_ op.CallOp, region image.Rectangle, k float32) (*image.RGBA, error) {
		e.shots, e.ks = append(e.shots, region), append(e.ks, k)
		return noiseShot(ShotSize(region, k), 1), nil
	}
	WriteImage = func(img image.Image) error { e.copied = img; return nil }
	t.Cleanup(func() { Shoot, WriteImage = prevShoot, prevWrite })
	for range 3 {
		e.frame()
	}
	return e
}

// frame is a window frame as internal/ui's: the tool's Frame first,
// before the ops are reset (a frozen frame is drawn from them), then the
// pointer reset a freeze's end asked for, then the layout.
func (e *dragEnv) frame() {
	e.host.drain()
	sc := e.scale
	if sc <= 0 {
		sc = 1
	}
	gtx := layout.Context{Metric: unit.Metric{PxPerDp: sc, PxPerSp: sc}, Constraints: layout.Exact(e.size), Now: time.Now().Add(e.skew), Source: e.r.Source(), Ops: &e.ops}
	ops := e.tool.Frame(gtx)
	if e.host.reset {
		e.host.reset = false
		gtx.Source.ResetPointers()
	}
	e.frozen = ops != nil
	if ops != nil {
		e.r.Frame(ops)
		e.clip()
		e.tool.AfterFrame(ops, e.size)
		return
	}
	e.ops.Reset()
	gtx.Ops = &e.ops
	g := e.tool.Begin(gtx)
	e.content(g)
	e.tool.End(gtx)
	e.r.Frame(&e.ops)
	e.clip()
	e.tool.AfterFrame(&e.ops, e.size)
}

// clip is the window's clipboard taking the frame's text write, if any.
func (e *dragEnv) clip() {
	if _, b, ok := e.r.WriteClipboard(); ok && e.onClip != nil {
		e.onClip(string(b))
	}
}

func (e *dragEnv) queue(evs ...pointer.Event) {
	for i := range evs {
		evs[i].Source = pointer.Mouse
	}
	for _, ev := range evs {
		e.r.Queue(ev)
	}
}

func (e *dragEnv) press(p f32.Point) {
	e.queue(pointer.Event{Kind: pointer.Move, Position: p}, pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Position: p})
}
func (e *dragEnv) dragTo(p f32.Point) {
	e.queue(pointer.Event{Kind: pointer.Move, Buttons: pointer.ButtonPrimary, Position: p})
}
func (e *dragEnv) releaseAt(p f32.Point) { e.queue(pointer.Event{Kind: pointer.Release, Position: p}) }

// shiftClick clicks p with Shift held at the press (pressShift) and at
// the release (releaseShift).
func (e *dragEnv) shiftClick(p f32.Point, pressShift, releaseShift bool) {
	mod := func(on bool) key.Modifiers {
		if on {
			return key.ModShift
		}
		return 0
	}
	e.queue(pointer.Event{Kind: pointer.Move, Position: p, Modifiers: mod(pressShift)},
		pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Position: p, Modifiers: mod(pressShift)},
		pointer.Event{Kind: pointer.Release, Position: p, Modifiers: mod(releaseShift)})
}

// startAt starts a session with the pointer at p and checks it outlines
// the host's area want there.
func (e *dragEnv) startAt(p f32.Point, want string) {
	e.t.Helper()
	e.tool.Toggle()
	e.frame()
	e.queue(pointer.Event{Kind: pointer.Move, Position: p})
	e.frame()
	e.frame()
	if label, _, ok := e.tool.Hovered(); !ok || label != want {
		e.t.Fatalf("hovering %q (%v), want the %s area", label, ok, want)
	}
}

func (e *dragEnv) key(name key.Name, mods key.Modifiers) {
	e.r.Queue(key.Event{Name: name, Modifiers: mods, State: key.Press}, key.Event{Name: name, Modifiers: mods, State: key.Release})
}

// pressKey is a key going down, or one of a held key's auto-repeats
// (Windows' and macOS' come as presses with no release between them);
// releaseKey is it coming up.
func (e *dragEnv) pressKey(name key.Name, mods key.Modifiers) {
	e.r.Queue(key.Event{Name: name, Modifiers: mods, State: key.Press})
}
func (e *dragEnv) releaseKey(name key.Name, mods key.Modifiers) {
	e.r.Queue(key.Event{Name: name, Modifiers: mods, State: key.Release})
}

// armDelayTest is more than a region's review waits on screen before its
// copy keys work (review.go armDelay).
const armDelayTest = 400 * time.Millisecond

// wait is d passing with no input: a frame now, as the window's next
// comes at once after one that drew a review (drawReview asks for it, and
// it finds the review on screen: shownAt), then the frames' clock d ahead
// and a frame.
func (e *dragEnv) wait(d time.Duration) {
	e.frame()
	e.skew += d
	e.frame()
}

// drawPill is a 40x20 px component at (380,290) for the content to draw (a
// pick there is an element's, its margin blurred)
func drawPill(gtx layout.Context) {
	defer op.Offset(image.Pt(380, 290)).Push(gtx.Ops).Pop()
	slackc.InspectAs("Pill").End(gtx, image.Pt(40, 20))
}

// untilReady runs frames until the review shows its shot.
func (e *dragEnv) untilReady() {
	e.t.Helper()
	dl := time.Now().Add(10 * time.Second)
	for e.tool.rev == nil || !e.tool.rev.ready || e.tool.rev.shownV != e.tool.rev.version {
		if time.Now().After(dl) {
			e.t.Fatal("the review's shot never got ready")
		}
		e.frame()
		time.Sleep(2 * time.Millisecond)
	}
	e.frame()
}

func TestDragGrabsRegion(t *testing.T) {
	e := newDragEnv(t)
	e.tool.Toggle()
	e.frame()
	e.frame()

	from, to := f32.Pt(150, 120), f32.Pt(450, 320)
	e.press(from)
	e.frame()
	e.dragTo(from.Add(f32.Pt(2, 2))) // inside the slop: still a click
	e.frame()
	if _, ok := e.tool.Dragging(); ok {
		t.Fatal("a 2 px move started a drag")
	}
	e.dragTo(f32.Pt(300, 200))
	e.frame()
	if r, ok := e.tool.Dragging(); !ok || r != image.Rect(150, 120, 300, 200) {
		t.Fatalf("mid-drag: region %v (%v), want 150,120-300,200", r, ok)
	}
	e.dragTo(to)
	e.releaseAt(to)
	e.frame()
	want := image.Rect(150, 120, 450, 320)
	if len(e.shots) != 1 || e.shots[0] != want || e.ks[0] != ShotDensity {
		t.Fatalf("shots %v at %v, want the region %v at %d px per px", e.shots, e.ks, want, ShotDensity)
	}
	if !e.tool.Reviewing() {
		t.Fatal("no review after the region was shot")
	}
	if e.copied != nil {
		t.Fatal("copied before the review finished")
	}
	e.untilReady()

	// the review: two rects, the last taken back, another one
	v := e.tool.ReviewView()
	if v.Empty() {
		t.Fatal("the review shows no shot")
	}
	shotSz := ShotSize(want, ShotDensity)
	mark := func(a, b f32.Point) {
		e.press(a)
		e.frame()
		e.dragTo(a.Add(b).Mul(.5))
		e.frame()
		e.dragTo(b)
		e.releaseAt(b)
		e.frame()
	}
	pt := func(fx, fy float32) f32.Point {
		return f32.Pt(float32(v.Min.X)+fx*float32(v.Dx()), float32(v.Min.Y)+fy*float32(v.Dy()))
	}
	a, b := pt(.1, .2), pt(.4, .6)
	mark(a, b)
	mark(pt(.6, .6), pt(.9, .9))
	marks, sz, _ := e.tool.Marks()
	if len(marks) != 2 || sz != shotSz {
		t.Fatalf("marks %v in a %v shot, want 2 in %v", marks, sz, shotSz)
	}
	if got, want := marks[0], markIn(v, image.Rectangle{Max: shotSz}, a, b); got != want {
		t.Errorf("the first rect is %v in the shot, want %v", got, want)
	}
	e.key(key.NameDeleteBackward, 0)
	e.frame()
	if marks, _, _ = e.tool.Marks(); len(marks) != 1 {
		t.Fatalf("after ⌫: %d marks, want 1", len(marks))
	}
	// a click is no rect
	e.press(pt(.5, .5))
	e.releaseAt(pt(.5, .5))
	e.frame()
	if marks, _, _ = e.tool.Marks(); len(marks) != 1 {
		t.Fatalf("a click in the review marked a rect: %v", marks)
	}
	e.untilReady()
	m := marks[0]
	e.wait(armDelayTest) // a region's copy keys arm once its review has been on screen a while
	e.key(key.NameReturn, 0)
	e.frame()
	e.tool.Wait()
	if e.tool.Active() {
		t.Error("the session is still running after Enter")
	}
	img, ok := e.copied.(*image.RGBA)
	if !ok {
		t.Fatalf("copied %T", e.copied)
	}
	// the shot is at its own size (wider than the panel's minimum), at
	// the top: outside the rect it's the shot as it was (a region: no
	// blur, no outline), inside it holds none of the shot's noise
	shot := noiseShot(shotSz, 1)
	at := image.Pt((img.Bounds().Dx()-shotSz.X)/2, 0)
	diff, sharp := 0, 0
	for y := 0; y < shotSz.Y; y += 3 {
		for x := 0; x < shotSz.X; x += 3 {
			p := image.Pt(x, y)
			got := img.RGBAAt(x+at.X, y+at.Y)
			switch {
			case p.In(m):
				if p.In(m.Inset(2)) && x+1 < m.Max.X {
					n := img.RGBAAt(x+1+at.X, y+at.Y)
					if absI(int(got.R)-int(n.R)) > 6 {
						sharp++
					}
				}
			case got != shot.RGBAAt(x, y):
				diff++
			}
		}
	}
	if diff > 0 {
		t.Errorf("%d px outside the rect differ from the region's shot", diff)
	}
	if sharp > 0 {
		t.Errorf("%d px inside the rect still differ from their neighbour: not blurred out", sharp)
	}
	txt := reportText(t, e)
	rows := map[string]string{}
	for _, l := range strings.Split(txt, "\n") {
		if k, v, ok := strings.Cut(l, "  "); ok {
			rows[k] = strings.TrimSpace(v)
		}
	}
	for k, want := range map[string]string{"capture": "dragged region", "blurred": "1 rect blurred out of the image by the reporter",
		"region": "sidebar, primary", "rect": "x 150 y 120 w 300 h 200 dp"} {
		if rows[k] != want {
			t.Errorf("report row %s = %q, want %q", k, rows[k], want)
		}
	}
	if _, ok := rows["component"]; ok || strings.Contains(txt, "C0123456789") {
		t.Errorf("the region's report names a component or holds the channel id:\n%s", txt)
	}
}

// reportText is the last report's text, composed again from what the
// tool kept (the env saves nothing).
func reportText(t *testing.T, e *dragEnv) string {
	t.Helper()
	if e.tool.lastRep == nil {
		t.Fatal("no report delivered")
	}
	return e.tool.lastRep.Text()
}

func absI(v int) int { return max(v, -v) }

// A press that moves less than dragSlop is still a click: it picks
// (here the primary area, the host's innermost area under the pointer)
// and opens the review, where Esc drops the report, nothing copied. A
// Shift+click copies at once instead, the session over, with no review.
// A drag too thin grabs nothing, and the session goes on.
func TestClickStillPicksAndEscDrops(t *testing.T) {
	e := newDragEnv(t)
	p := f32.Pt(400, 300)
	crop, _ := cropFor(image.Rect(200, 0, 900, 600), e.size, 1)
	e.startAt(p, "primary")
	e.press(p)
	e.dragTo(p.Add(f32.Pt(3, -2)))
	e.releaseAt(p.Add(f32.Pt(3, -2)))
	e.frame()
	if len(e.shots) != 1 {
		t.Fatalf("%d shots after the click", len(e.shots))
	}
	if e.shots[0] != crop {
		t.Errorf("the click shot %v, want the picked area's crop %v", e.shots[0], crop)
	}
	if !e.tool.Reviewing() {
		t.Fatal("no review after a plain click")
	}
	if e.copied != nil {
		t.Fatal("a plain click copied before its review")
	}
	e.key(key.NameEscape, 0)
	e.frame()
	if e.tool.Active() || e.copied != nil {
		t.Errorf("after Esc: active %v, copied %v", e.tool.Active(), e.copied != nil)
	}
	if n := len(e.host.toasts); n == 0 || !strings.Contains(e.host.toasts[n-1], "discarded") {
		t.Errorf("toasts %q", e.host.toasts)
	}

	// Shift+click: copied at once, the session over, no review
	e.startAt(p, "primary")
	e.shiftClick(p, true, true)
	e.frame()
	if len(e.shots) != 2 || e.shots[1] != crop {
		t.Fatalf("shots after the Shift+click %v, want a second %v", e.shots, crop)
	}
	if e.tool.Reviewing() || e.tool.Active() {
		t.Fatalf("after a Shift+click: reviewing %v, active %v; want the report copied at once, the session over", e.tool.Reviewing(), e.tool.Active())
	}
	e.tool.Wait()
	e.frame()
	if e.copied == nil {
		t.Fatal("a Shift+click copied nothing")
	}
	if n := len(e.host.toasts); n == 0 || !strings.Contains(e.host.toasts[n-1], "Copied the inspect report") {
		t.Errorf("toasts %q", e.host.toasts)
	}

	// a thin drag grabs nothing; Esc mid-drag drops only the drag
	e.tool.Toggle()
	e.frame()
	e.press(f32.Pt(100, 100))
	e.frame()
	e.dragTo(f32.Pt(300, 103))
	e.releaseAt(f32.Pt(300, 103))
	e.frame()
	if len(e.shots) != 2 || !e.tool.Active() || e.tool.Reviewing() {
		t.Errorf("a 3 px tall drag: %d shots, active %v, reviewing %v; want nothing grabbed, the session on", len(e.shots), e.tool.Active(), e.tool.Reviewing())
	}
	e.press(f32.Pt(100, 100))
	e.frame()
	e.dragTo(f32.Pt(300, 300))
	e.frame()
	e.key(key.NameEscape, 0)
	e.frame()
	if _, ok := e.tool.Dragging(); ok || !e.tool.Active() {
		t.Errorf("Esc mid-drag: dragging %v, active %v; want the drag gone, the session on", ok, e.tool.Active())
	}
	e.releaseAt(f32.Pt(300, 300))
	e.frame()
	if len(e.shots) != 2 || e.tool.Reviewing() {
		t.Errorf("the dropped drag's release grabbed something: %d shots", len(e.shots))
	}
}

// Which capture opens the review: a plain click and a drag always do
// (a drag Shift or not), and a Shift+click never does, whether Shift was
// held at the press or only at the release: it copies at once.
func TestCaptureOpensReview(t *testing.T) {
	e := newDragEnv(t)
	p := f32.Pt(100, 300)
	for _, c := range []struct {
		name   string
		do     func()
		review bool
	}{
		{"a plain click", func() { e.shiftClick(p, false, false) }, true},
		{"a Shift+click", func() { e.shiftClick(p, true, true) }, false},
		{"Shift at the press only", func() { e.shiftClick(p, true, false) }, false},
		{"Shift at the release only", func() { e.shiftClick(p, false, true) }, false},
		{"a drag", func() {
			e.press(p)
			e.frame()
			e.dragTo(p.Add(f32.Pt(60, 40)))
			e.frame()
			e.releaseAt(p.Add(f32.Pt(60, 40)))
		}, true},
		{"a Shift+drag", func() { // Shift copies a pick at once, never a region
			to := p.Add(f32.Pt(60, 40))
			e.queue(pointer.Event{Kind: pointer.Move, Position: p, Modifiers: key.ModShift},
				pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Position: p, Modifiers: key.ModShift})
			e.frame()
			e.queue(pointer.Event{Kind: pointer.Move, Buttons: pointer.ButtonPrimary, Position: to, Modifiers: key.ModShift})
			e.frame()
			e.queue(pointer.Event{Kind: pointer.Release, Position: to, Modifiers: key.ModShift})
		}, true},
	} {
		n := len(e.shots)
		e.startAt(p, "sidebar")
		c.do()
		e.frame()
		if len(e.shots) != n+1 {
			t.Fatalf("%s: %d shots, want %d", c.name, len(e.shots), n+1)
		}
		if got := e.tool.Reviewing(); got != c.review {
			t.Errorf("%s: reviewing %v, want %v", c.name, got, c.review)
		}
		if got := e.tool.Active(); got != c.review {
			t.Errorf("%s: session running %v, want %v", c.name, got, c.review)
		}
		if e.tool.Reviewing() {
			e.key(key.NameEscape, 0)
			e.frame()
		}
		e.tool.Wait()
		e.frame()
	}
}

// A Shift+click delivers what a plain click's review copies when no rect
// is marked (Mod+C here): the same crop, the same shot in the image, the
// same report but for its time and its tags' hashes (salted per
// report); no capture or blurred row.
func testShiftClickSameAsReviewed(t *testing.T) {
	e := newDragEnv(t)
	p := f32.Pt(100, 300)
	e.startAt(p, "sidebar")
	e.shiftClick(p, true, true)
	e.frame()
	if e.tool.Reviewing() {
		t.Fatal("a Shift+click opened the review")
	}
	e.tool.Wait()
	e.frame()
	plain, ok := e.copied.(*image.RGBA)
	if !ok {
		t.Fatalf("a Shift+click copied %T", e.copied)
	}
	plainRep := e.tool.lastRep

	e.copied = nil
	e.startAt(p, "sidebar")
	e.shiftClick(p, false, false)
	e.frame()
	if !e.tool.Reviewing() {
		t.Fatal("no review after the plain click")
	}
	e.untilReady()
	e.wait(armDelayTest) // a region's copy keys arm once its review has been on screen a while
	e.key("C", key.ModShortcut)
	e.frame()
	e.tool.Wait()
	e.frame()
	reviewed, ok := e.copied.(*image.RGBA)
	if !ok {
		t.Fatalf("Mod+C in the review copied %T", e.copied)
	}
	if e.tool.Active() {
		t.Error("the session is still running after Mod+C")
	}

	if len(e.shots) != 2 || e.shots[0] != e.shots[1] || e.ks[0] != e.ks[1] {
		t.Fatalf("shots %v at %v, want the same crop twice", e.shots, e.ks)
	}
	if want, _ := cropFor(image.Rect(0, 0, 200, 600), e.size, 1); e.shots[0] != want {
		t.Errorf("the click shot %v, want the sidebar's crop %v", e.shots[0], want)
	}
	if plain.Bounds() != reviewed.Bounds() {
		t.Fatalf("the images are %v and %v", plain.Bounds(), reviewed.Bounds())
	}
	shotSz := ShotSize(e.shots[0], e.ks[0])
	at := image.Pt((plain.Bounds().Dx()-shotSz.X)/2, 0)
	diff := 0
	for y := 0; y < shotSz.Y; y += 2 {
		for x := 0; x < shotSz.X; x += 2 {
			if plain.RGBAAt(x+at.X, y+at.Y) != reviewed.RGBAAt(x+at.X, y+at.Y) {
				diff++
			}
		}
	}
	if diff > 0 {
		t.Errorf("%d px of the shot differ between the Shift+click's image and the reviewed one", diff)
	}
	rows := func(r *Report) map[string]string {
		m := map[string]string{}
		for _, l := range r.Lines() {
			m[l.Key] = tagHash.ReplaceAllString(l.Value, ":*")
		}
		delete(m, "clack") // the time
		return m
	}
	a, b := rows(plainRep), rows(e.tool.lastRep)
	if len(a) != len(b) {
		t.Errorf("the Shift+click's report has %d rows, the reviewed one %d:\n%s\n---\n%s", len(a), len(b), plainRep.Text(), e.tool.lastRep.Text())
	}
	for k, v := range a {
		if b[k] != v {
			t.Errorf("report row %s: Shift+click %q, reviewed %q", k, v, b[k])
		}
	}
	for _, k := range []string{"capture", "blurred"} {
		if _, ok := a[k]; ok {
			t.Errorf("a Shift+click's report has a %s row: %q", k, a[k])
		}
	}
	if a["region"] != "sidebar" || a["colors"] == "" {
		t.Errorf("the Shift+click's report: region %q, colors %q", a["region"], a["colors"])
	}
}

// tagHash is a tag's hash (ch:3fa2b1), which a report's salt makes its own.
var tagHash = regexp.MustCompile(`:[0-9a-f]{6}\b`)

// The pen (draw.go). penLine draws a line in the review from a to b
// (window px) in steps, Shift held at the press for a rectangle.
func (e *dragEnv) penLine(a, b f32.Point, shift bool) {
	var mod key.Modifiers
	if shift {
		mod = key.ModShift
	}
	e.queue(pointer.Event{Kind: pointer.Move, Position: a, Modifiers: mod},
		pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Position: a, Modifiers: mod})
	e.frame()
	for i := 1; i <= 10; i++ {
		q := a.Add(b.Sub(a).Mul(float32(i) / 10))
		e.queue(pointer.Event{Kind: pointer.Move, Buttons: pointer.ButtonPrimary, Position: q, Modifiers: mod})
		e.frame()
	}
	e.queue(pointer.Event{Kind: pointer.Release, Position: b, Modifiers: mod})
	e.frame()
}

// viewPt is the point at fx, fy across the review's view of the shot.
func (e *dragEnv) viewPt(fx, fy float32) f32.Point {
	v := e.tool.ReviewView()
	return f32.Pt(float32(v.Min.X)+fx*float32(v.Dx()), float32(v.Min.Y)+fy*float32(v.Dy()))
}

// copyRegion waits out a region's arming, copies with Enter and returns
// the image and where the shot sits in it.
func (e *dragEnv) copyRegion(shotSz image.Point) (*image.RGBA, image.Point) {
	e.t.Helper()
	e.wait(armDelayTest)
	e.key(key.NameReturn, 0)
	e.frame()
	e.tool.Wait()
	if e.tool.Active() {
		e.t.Fatal("the session is still running after Enter")
	}
	img, ok := e.copied.(*image.RGBA)
	if !ok {
		e.t.Fatalf("copied %T", e.copied)
	}
	return img, image.Pt((img.Bounds().Dx()-shotSz.X)/2, 0)
}

// checkHLine checks a horizontal line of colour col drawn across the shot
// at fy from fx0 to fx1 (fractions of the shot) landed in img (the shot's
// top-left at at) w px wide, and that the rows and columns just past it
// are the shot's own.
func checkHLine(t *testing.T, img *image.RGBA, at image.Point, shot *image.RGBA, fx0, fx1, fy float32, w float32, col color.NRGBA) {
	t.Helper()
	sz := shot.Bounds().Size()
	yc := fy * float32(sz.Y)
	x0, x1 := fx0*float32(sz.X), fx1*float32(sz.X)
	want := color.RGBA{col.R, col.G, col.B, 0xff}
	rad := w / 2
	for _, x := range []int{int(x0 + rad), int((x0 + x1) / 2), int(x1 - rad)} {
		solid := 0
		for y := int(yc - w - 3); y <= int(yc+w+3); y++ {
			d := abs32(float32(y) + .5 - yc)
			got := img.RGBAAt(x+at.X, y+at.Y)
			switch {
			case got == want:
				solid++
				if d > rad+.5 {
					t.Errorf("x %d y %d: the line's colour %.1f px from its middle (width %.1f)", x, y, d, w)
				}
			case d <= rad-1:
				t.Errorf("x %d y %d: %v inside the line (%.1f px from its middle, width %.1f), want %v", x, y, got, d, w, want)
			case d >= rad+1 && got != shot.RGBAAt(x, y):
				t.Errorf("x %d y %d: %v past the line's edge, want the shot's %v", x, y, got, shot.RGBAAt(x, y))
			}
		}
		if lo, hi := int(w)-2, int(w)+1; solid < lo || solid > hi {
			t.Errorf("x %d: the line is %d px solid, want %d to %d (%.1f px wide)", x, solid, lo, hi, w)
		}
	}
	for _, x := range []int{int(x0 - rad - 2), int(x1 + rad + 2)} {
		y := int(yc)
		if got := img.RGBAAt(x+at.X, y+at.Y); got != shot.RGBAAt(x, y) {
			t.Errorf("x %d y %d: %v past the line's end, want the shot's %v", x, y, got, shot.RGBAAt(x, y))
		}
	}
}

// P on a frozen frame grabs the whole window into a review drawing from
// the start; a line drawn there is in the copied image's px where it was
// drawn, penWidth dp wide (3 window px at 1x, 6 at 2x: penWidth*scale*k
// shot px), and the report is a region's, its rows untouched by it.
func TestPenStrokesInCopy(t *testing.T) {
	for _, scale := range []float32{1, 2} {
		t.Run(fmt.Sprintf("%vx", scale), func(t *testing.T) {
			e := newDragEnvAt(t, image.Pt(400, 300), scale)
			e.startAt(f32.Pt(300, 150), "primary")
			e.freeze()
			e.key(PenKey, 0)
			e.frame()
			win := image.Rect(0, 0, 400, 300)
			if len(e.shots) != 1 || e.shots[0] != win {
				t.Fatalf("P shot %v, want the whole window %v", e.shots, win)
			}
			if !e.tool.Reviewing() {
				t.Fatal("no review after P")
			}
			e.untilReady()
			if _, on, _ := e.tool.Strokes(); !on {
				t.Fatal("P's review doesn't start with the pen on")
			}
			k := e.ks[0]
			shotSz := ShotSize(win, k)
			e.penLine(e.viewPt(.2, .5), e.viewPt(.8, .5), false)
			strokes, _, _ := e.tool.Strokes()
			if len(strokes) != 1 {
				t.Fatalf("%d lines after a drag, want 1", len(strokes))
			}
			w := penWidth * scale * k
			if strokes[0].W != w || strokes[0].Col != penCols[0] {
				t.Fatalf("the line is %v wide in %v, want %v in red", strokes[0].W, strokes[0].Col, w)
			}
			img, at := e.copyRegion(shotSz)
			checkHLine(t, img, at, noiseShot(shotSz, 1), .2, .8, .5, w, penCols[0])
			rows := map[string]string{}
			for _, l := range e.tool.lastRep.Lines() {
				rows[l.Key] = l.Value
			}
			if rows["capture"] != "whole window" || rows["blurred"] != "" || rows["region"] != "sidebar, primary" {
				t.Errorf("report rows: capture %q, blurred %q, region %q", rows["capture"], rows["blurred"], rows["region"])
			}
		})
	}
}

// Z takes the last line back, and so does Mod+Z (a rectangle here, Shift
// at the press); the colour keys pick the next line's colour. The copy
// has the lines left, and nothing where the taken-back ones were.
func TestPenUndo(t *testing.T) {
	e := newDragEnv(t)
	e.tool.Toggle()
	e.frame()
	e.frame()
	from, to := f32.Pt(150, 120), f32.Pt(450, 320)
	e.press(from)
	e.frame()
	e.dragTo(to)
	e.frame()
	e.releaseAt(to)
	e.frame()
	e.untilReady()
	if _, on, ok := e.tool.Strokes(); !ok || on {
		t.Fatalf("a region's review: reviewing %v, pen on %v; want the pen off until P", ok, on)
	}
	e.key(PenKey, 0)
	e.frame()
	e.penLine(e.viewPt(.1, .3), e.viewPt(.9, .3), false)
	e.key("2", 0)
	e.frame()
	e.penLine(e.viewPt(.1, .7), e.viewPt(.9, .7), false)
	strokes, _, _ := e.tool.Strokes()
	if len(strokes) != 2 || strokes[1].Col != penCols[1] {
		t.Fatalf("lines %v, want 2, the second yellow", strokes)
	}
	e.key("Z", 0)
	e.frame()
	if strokes, _, _ = e.tool.Strokes(); len(strokes) != 1 || strokes[0].Col != penCols[0] {
		t.Fatalf("after Z: %d lines, want the first (red) alone", len(strokes))
	}
	e.penLine(e.viewPt(.3, .4), e.viewPt(.6, .6), true)
	if strokes, _, _ = e.tool.Strokes(); len(strokes) != 2 || len(strokes[1].Lines[0]) != 5 {
		t.Fatalf("a Shift-drag: %d lines, want a rectangle's closed one as the second", len(strokes))
	}
	e.key("Z", key.ModShortcut)
	e.frame()
	if strokes, _, _ = e.tool.Strokes(); len(strokes) != 1 {
		t.Fatalf("after Mod+Z: %d lines, want 1", len(strokes))
	}
	shotSz := ShotSize(image.Rect(150, 120, 450, 320), e.ks[0])
	img, at := e.copyRegion(shotSz)
	shot := noiseShot(shotSz, 1)
	checkHLine(t, img, at, shot, .1, .9, .3, strokes[0].W, penCols[0])
	diff := 0
	for y := int(.4*float32(shotSz.Y)) - 2; y < shotSz.Y; y++ {
		for x := 0; x < shotSz.X; x++ {
			if img.RGBAAt(x+at.X, y+at.Y) != shot.RGBAAt(x, y) {
				diff++
			}
		}
	}
	if diff > 0 {
		t.Errorf("%d px below the first line differ from the shot: a taken-back line was copied", diff)
	}
}

// Esc leaves the pen with its lines kept: the review blurs again (a drag
// marks a rect, ⌫ takes the rect back, not a line), Esc again would drop
// the review. Neither the pen's keys nor its drags reach the window, and
// once the copy ends the session the window gets its keys and clicks.
func TestPenEscBackToBlur(t *testing.T) {
	e := newDragEnv(t)
	keys, presses := 0, 0
	tag := new(int)
	e.content = func(gtx layout.Context) {
		for {
			ev, ok := gtx.Event(key.Filter{Name: PenKey}, key.Filter{Name: "Z"}, key.Filter{Name: "1"})
			if !ok {
				break
			}
			if ke, ok := ev.(key.Event); ok && ke.State == key.Press {
				keys++
			}
		}
		for {
			ev, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Press})
			if !ok {
				break
			}
			if pe, ok := ev.(pointer.Event); ok && pe.Kind == pointer.Press {
				presses++
			}
		}
		defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
		event.Op(gtx.Ops, tag)
	}
	for range 2 {
		e.frame()
	}
	e.startAt(f32.Pt(400, 300), "primary")
	e.key(PenKey, 0)
	e.frame()
	e.untilReady()
	e.penLine(e.viewPt(.2, .2), e.viewPt(.7, .3), false)
	e.key("1", 0)
	e.frame()
	e.key(key.NameEscape, 0)
	e.frame()
	strokes, on, ok := e.tool.Strokes()
	if !ok || on || len(strokes) != 1 {
		t.Fatalf("after Esc: reviewing %v, pen on %v, %d lines; want the review blurring, the line kept", ok, on, len(strokes))
	}
	a, b := e.viewPt(.5, .5), e.viewPt(.8, .8)
	e.press(a)
	e.frame()
	e.dragTo(b)
	e.frame()
	e.releaseAt(b)
	e.frame()
	if marks, _, _ := e.tool.Marks(); len(marks) != 1 {
		t.Fatalf("a drag after Esc marked %d rects, want 1", len(marks))
	}
	if strokes, _, _ = e.tool.Strokes(); len(strokes) != 1 {
		t.Fatalf("a drag after Esc: %d lines, want the one kept", len(strokes))
	}
	e.key(key.NameDeleteBackward, 0)
	e.frame()
	if marks, _, _ := e.tool.Marks(); len(marks) != 0 {
		t.Fatalf("⌫ after Esc left %d rects", len(marks))
	}
	if strokes, _, _ = e.tool.Strokes(); len(strokes) != 1 {
		t.Fatalf("⌫ after Esc took a line back: %d left", len(strokes))
	}
	if keys != 0 || presses != 0 {
		t.Fatalf("the window got %d keys and %d presses during the session", keys, presses)
	}
	e.copyRegion(ShotSize(image.Rect(0, 0, 900, 600), e.ks[0]))
	e.frame()
	e.key(PenKey, 0)
	e.key("Z", 0)
	p := f32.Pt(300, 200)
	e.press(p)
	e.releaseAt(p)
	e.frame()
	if keys != 2 || presses != 1 {
		t.Errorf("after the session the window got %d keys and %d presses, want 2 and 1", keys, presses)
	}
}

// With the tool off the pen has nothing in the window: no key filter
// takes its keys, no area its presses, no frame is asked for; before any
// session and after one that drew.
func TestPenOffAddsNothing(t *testing.T) {
	e := newDragEnv(t)
	check := func(when string) {
		t.Helper()
		// the router holds an InvalidateCmd until WakeupTime reads it (the
		// window reads it after every frame; the env doesn't): the
		// session's last review frame asked for one
		e.frame()
		e.r.WakeupTime()
		for range 2 {
			e.frame()
		}
		if at, ok := e.r.WakeupTime(); ok {
			t.Errorf("%s: a frame asked for at %v", when, at)
		}
		for _, n := range []key.Name{PenKey, "Z", "A", "1", "2", "3"} {
			e.key(n, 0)
		}
		e.press(f32.Pt(300, 200))
		e.releaseAt(f32.Pt(300, 200))
		src := e.r.Source()
		if ev, ok := src.Event(key.Filter{Name: PenKey}, key.Filter{Name: "Z"}, key.Filter{Name: "A"}, key.Filter{Name: "1"}, key.Filter{Name: "2"}, key.Filter{Name: "3"}); ok {
			t.Errorf("%s: a handler took %v", when, ev)
		}
		for {
			ev, ok := src.Event(pointer.Filter{Target: &e.tool.ptag, Kinds: pointerKinds})
			if !ok {
				break
			}
			if pe, ok := ev.(pointer.Event); !ok || pe.Kind != pointer.Cancel { // a new handler's reset
				t.Errorf("%s: the tool's area got %v", when, ev)
			}
		}
	}
	check("never on")
	e.tool.Toggle()
	e.frame()
	e.key(PenKey, 0)
	e.frame()
	e.untilReady()
	e.penLine(e.viewPt(.2, .2), e.viewPt(.7, .3), false)
	e.key(key.NameEscape, 0) // the pen off
	e.frame()
	e.key(key.NameEscape, 0) // the review dropped, the session over
	e.frame()
	if e.tool.Active() {
		t.Fatal("the session is still on after Esc, Esc")
	}
	check("after a session")
}

// The pick-to-review path (Karim, 2026-11-18, Windows at 1918x1080:
// "this shit takes to long between a selection and the blur page"): the
// review draws its shot in the frame after the pick's, whatever the size
// of the shot, and making that image takes a fraction of blurring the
// whole shot; nothing it doesn't need first (the image's PNG, the
// clipboard) holds it. Enter pressed in an element pick's own frame copies
// the exact image the review's Enter copies; a region still opens its
// review (the only place a region is blurred). Esc in the frame a press
// is let go of drops that press, as Esc while pressing always has: nothing
// shot, the session going on.

// shownWithin runs up to n frames after the pick's and reports how many it
// took the review to draw its shot (0: it never did).
func (e *dragEnv) shownWithin(n int) int {
	for i := 1; i <= n; i++ {
		e.frame()
		if e.tool.ShotDrawn() {
			return i
		}
	}
	return 0
}

// TestReviewShotNextFrame: in a 1918x1080 dp window at 1x and 2x, a plain
// click on the primary area (a crop as big as most of the window: a
// 3205x1987 px shot at 1x) and a region dragged over most of it are drawn
// for review in the frame after the pick's.
func TestReviewShotNextFrame(t *testing.T) {
	for _, sc := range []float32{1, 2} {
		size := image.Pt(int(1918*sc), int(1080*sc))
		e := newDragEnvAt(t, size, sc)
		p := f32.Pt(float32(size.X)/2, float32(size.Y)/2)

		e.startAt(p, "primary")
		e.shiftClick(p, false, false) // a plain click
		e.frame()                     // the pick's frame: shot in AfterFrame
		if len(e.shots) != 1 || !e.tool.Reviewing() {
			t.Fatalf("%gx: after the click: %d shots, reviewing %v", sc, len(e.shots), e.tool.Reviewing())
		}
		shot := ShotSize(e.shots[0], e.ks[0])
		if n := e.shownWithin(2); n == 0 {
			t.Errorf("%gx: a %v px click's shot isn't drawn for review within 2 frames of the pick (%s)", sc, shot, e.hintNow())
			e.untilShown() // how long it took after all: the line below
		}
		e.key(key.NameEscape, 0)
		e.frame()
		t.Logf("%gx: %s", sc, LastTimes())
		e.checkShownTime(sc, "a click's", shot, sc*e.ks[0])

		e.tool.Toggle()
		e.frame()
		from, to := f32.Pt(60*sc, 40*sc), f32.Pt(float32(size.X)-60*sc, float32(size.Y)-40*sc)
		e.press(from)
		e.frame()
		e.dragTo(to)
		e.frame()
		e.releaseAt(to)
		e.frame()
		if len(e.shots) != 2 || !e.tool.Reviewing() {
			t.Fatalf("%gx: after the drag: %d shots, reviewing %v", sc, len(e.shots), e.tool.Reviewing())
		}
		shot = ShotSize(e.shots[1], e.ks[1])
		if n := e.shownWithin(2); n == 0 {
			t.Errorf("%gx: a %v px region isn't drawn for review within 2 frames of the release (%s)", sc, shot, e.hintNow())
			e.untilShown()
		}
		e.key(key.NameEscape, 0)
		e.frame()
		t.Logf("%gx: %s", sc, LastTimes())
	}
}

// checkShownTime fails unless the last capture's review image (its
// "review shot ready" stage: the shot copied, its margin blurred) took at
// most half of what the image cost before only the margin was blurred:
// the shot copied and blurred whole (a second and more for a 3200x2000 px
// shot on the old blur), timed here on as big a shot. Frames alone can't
// tell: the image is made before the review's first frame, however long
// it takes. (A dragged region's image is a copy, then and now: nothing
// to bound.)
func (e *dragEnv) checkShownTime(sc float32, what string, shot image.Point, scale float32) {
	e.t.Helper()
	line := LastTimes()
	shown, ok := stageTime(line, "review shot ready ")
	if !ok {
		e.t.Errorf("%gx: %s capture logged no review image time: %s", sc, what, line)
		return
	}
	src := noiseShot(shot, 2)
	rad := max(int(math.Round(float64(MarginBlur*scale))), 1)
	t0 := time.Now()
	img := image.NewRGBA(src.Bounds())
	draw.Draw(img, img.Bounds(), src, image.Point{}, draw.Src)
	blur(img, img.Bounds(), rad)
	whole := time.Since(t0)
	if shown > whole/2 {
		e.t.Errorf("%gx: %s %v px review image took %v, more than half of copying the shot and blurring it whole (%v): the margin alone is blurred (blurOutside)", sc, what, shot, shown, whole)
	}
}

// stageTime is the duration after prefix in a stage-time line (timing.go
// dur: "12.3ms", or a time.Duration from 10 s on).
func stageTime(line, prefix string) (time.Duration, bool) {
	i := strings.Index(line, prefix)
	if i < 0 {
		return 0, false
	}
	v := line[i+len(prefix):]
	if j := strings.IndexAny(v, ",;( "); j >= 0 {
		v = v[:j]
	}
	if ms, ok := strings.CutSuffix(v, "ms"); ok {
		f, err := strconv.ParseFloat(ms, 64)
		return time.Duration(f * float64(time.Millisecond)), err == nil
	}
	d, err := time.ParseDuration(v)
	return d, err == nil
}

// TestFreezeReviewShotNextFrame: a plain click on a frozen frame is drawn
// for review in the frame after the pick's.
func TestFreezeReviewShotNextFrame(t *testing.T) {
	e, _, at := freezeEnv(t)
	e.freeze()
	e.press(at)
	e.releaseAt(at)
	e.frame()
	if !e.tool.Reviewing() || !e.tool.Frozen() {
		t.Fatalf("after a plain click on the frozen frame: reviewing %v, frozen %v", e.tool.Reviewing(), e.tool.Frozen())
	}
	if n := e.shownWithin(2); n == 0 {
		t.Errorf("the frozen frame's shot isn't drawn for review within 2 frames of the pick (%s)", e.hintNow())
	}
}

// untilShown runs frames until the review draws its shot, 30 s at most.
func (e *dragEnv) untilShown() {
	for dl := time.Now().Add(30 * time.Second); !e.tool.ShotDrawn() && time.Now().Before(dl); {
		time.Sleep(2 * time.Millisecond)
		e.frame()
	}
}

// hintNow is the review's banner as it would draw now.
func (e *dragEnv) hintNow() string {
	if r := e.tool.rev; r != nil {
		return fmt.Sprintf("banner %q", reviewHint(e.tool.ShotDrawn(), len(r.marks)))
	}
	return "no review"
}

// TestEnterRightAfterPick: Enter in an element pick's own frame, and
// Enter in the frame after it, copy the image the review's Enter copies
// (the shot, its margin blurred, composed over the report the tool
// delivered), pixel for pixel, and end the session. A pick of no component
// and no element (the shell's area under the pointer: a whole column, and
// a whole-window layer: no margin to blur) is reviewed like a region
// instead (review of a614d3b3): Enter there copies nothing, and the review
// comes up.
func TestEnterRightAfterPick(t *testing.T) {
	e := newDragEnv(t)
	e.content = drawPill
	p := f32.Pt(400, 300) // on the pill
	for _, when := range []string{"in the pick's frame", "in the frame after it"} {
		e.copied = nil
		e.startAt(p, "Pill")
		n := len(e.shots)
		e.shiftClick(p, false, false)
		if when == "in the pick's frame" {
			e.key(key.NameReturn, 0)
		}
		e.frame()
		if when == "in the frame after it" {
			e.key(key.NameReturn, 0)
			e.frame()
		}
		e.tool.Wait()
		e.frame()
		img, ok := e.copied.(*image.RGBA)
		if !ok {
			t.Errorf("Enter %s: copied %T, want the report's image", when, e.copied)
			if e.tool.Reviewing() {
				e.key(key.NameEscape, 0)
				e.frame()
			}
			continue
		}
		if e.tool.Active() || e.tool.Reviewing() {
			t.Errorf("Enter %s: session %v, reviewing %v after the copy", when, e.tool.Active(), e.tool.Reviewing())
		}
		// the stage-time line says what happened: no review was shown (in
		// the frame after the pick, the review was started but never drawn)
		if line := LastTimes(); when == "in the pick's frame" && (!strings.Contains(line, "copied at once") || strings.Contains(line, "after the review showed")) {
			t.Errorf("Enter %s: logged %q, want the capture copied at once, no review", when, line)
		}
		if line := LastTimes(); when == "in the frame after it" && (!strings.Contains(line, "before the review showed") || strings.Contains(line, "after the review showed")) {
			t.Errorf("Enter %s: logged %q, want Enter before the review showed (it was never drawn)", when, line)
		}
		if len(e.shots) != n+1 {
			t.Fatalf("Enter %s: %d shots, want one", when, len(e.shots)-n)
		}
		crop, k := e.shots[n], e.ks[n]
		shot := noiseShot(ShotSize(crop, k), 1)
		elem := inShot(image.Rect(380, 290, 420, 310), crop, k) // the pill picked
		want, err := Compose(shot, elem, k, e.tool.lastRep.Lines())
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds() != want.Bounds() {
			t.Errorf("Enter %s: the copy is %v, want %v", when, img.Bounds(), want.Bounds())
			continue
		}
		if !bytes.Equal(img.Pix, want.Pix) {
			diff := 0
			for i := range img.Pix {
				if img.Pix[i] != want.Pix[i] {
					diff++
				}
			}
			t.Errorf("Enter %s: %d of %d bytes of the copy differ from the image the review copies", when, diff, len(img.Pix))
		}
	}

	// the primary area, no component: reviewed like a region
	area := f32.Pt(700, 300)
	for _, when := range []string{"in the pick's frame", "in the frame after it"} {
		e.copied = nil
		e.startAt(area, "primary")
		e.shiftClick(area, false, false)
		if when == "in the pick's frame" {
			e.key(key.NameReturn, 0)
		}
		e.frame()
		if when == "in the frame after it" {
			e.key(key.NameReturn, 0)
			e.frame()
		}
		e.tool.Wait()
		e.frame()
		if e.copied != nil || !e.tool.Reviewing() {
			t.Errorf("Enter %s on an area with no component: copied %v, reviewing %v; want its review, nothing copied", when, e.copied != nil, e.tool.Reviewing())
		}
		if e.tool.Active() {
			e.key(key.NameEscape, 0)
			e.frame()
		}
	}
}

// TestEscDuringPreparation: Esc in the frame a press is let go of drops
// that press, as Esc while pressing or dragging always has (review of
// a8fa243c: it ended the whole session, whether it did depending on
// whether Esc and the release fell in one frame): nothing is shot, saved
// or copied, no review comes in later frames, and the session goes on, its
// picker outlining again until a second Esc ends it. The same for a drag
// let go of in Esc's frame and for one too small to grab. The next pick is
// reviewed in the frame after it, and Esc in that review drops it.
func TestEscDuringPreparation(t *testing.T) {
	e := newDragEnv(t)
	p := f32.Pt(400, 300)
	for _, how := range []string{"a click", "a drag", "a drag too small to grab"} {
		e.startAt(p, "primary")
		n := len(e.shots)
		e.press(p)
		e.frame()
		end := p
		switch how {
		case "a drag":
			end = f32.Pt(700, 500)
		case "a drag too small to grab":
			end = p.Add(f32.Pt(20, 4)) // past the slop, under minRegion one way
		}
		if end != p {
			e.dragTo(end)
			e.frame()
		}
		e.releaseAt(end)
		e.key(key.NameEscape, 0)
		e.frame()
		if !e.tool.Active() || e.tool.Reviewing() || len(e.shots) != n {
			t.Fatalf("Esc in the frame %s was let go of: session %v, reviewing %v, %d shots; want only the press dropped, the session on", how, e.tool.Active(), e.tool.Reviewing(), len(e.shots)-n)
		}
		for range 3 {
			time.Sleep(20 * time.Millisecond)
			e.frame()
		}
		if e.tool.Reviewing() || e.copied != nil || e.tool.lastRep != nil || len(e.shots) != n {
			t.Fatalf("after Esc with %s: reviewing %v, copied %v, a report delivered %v, %d shots", how, e.tool.Reviewing(), e.copied != nil, e.tool.lastRep != nil, len(e.shots)-n)
		}
		e.queue(pointer.Event{Kind: pointer.Move, Position: p.Add(f32.Pt(3, 0))})
		e.frame()
		e.frame()
		if label, _, ok := e.tool.Hovered(); !ok || label != "primary" {
			t.Errorf("after Esc with %s: the picker outlines %q (%v), want it going on over the primary area", how, label, ok)
		}
		e.key(key.NameEscape, 0)
		e.frame()
		if e.tool.Active() {
			t.Fatalf("a second Esc after %s left the session on", how)
		}
	}

	// the next session: a pick, its review in the frame after
	n := len(e.shots)
	e.startAt(p, "primary")
	e.shiftClick(p, false, false)
	e.frame()
	if !e.tool.Reviewing() || len(e.shots) != n+1 {
		t.Fatalf("the next session's click: reviewing %v, %d shots", e.tool.Reviewing(), len(e.shots)-n)
	}
	if k := e.shownWithin(2); k == 0 {
		t.Errorf("the next session's review didn't draw its shot within 2 frames (%s)", e.hintNow())
	}
	// Esc in the frame after the pick: the review dropped
	e.key(key.NameEscape, 0)
	e.frame()
	if e.tool.Active() || e.copied != nil {
		t.Errorf("Esc in the review: session %v, copied %v", e.tool.Active(), e.copied != nil)
	}
	if k := len(e.host.toasts); k == 0 || !strings.Contains(e.host.toasts[k-1], "discarded") {
		t.Errorf("toasts after Esc in the review %q, want the review's discarded one", e.host.toasts)
	}
}

// TestRegionEnterOpensReview: Enter or Mod+C before a dragged region's
// review has been on screen a while doesn't copy the region (reviews of
// a8fa243c, 3a75558d and a614d3b3): the review is the only place a region
// can be blurred. In the release's own frame, in the frame after it (the
// review started, not drawn yet: where a quick Enter lands, and on a
// software GPU for the seconds the shot takes) and two frames after (its
// first frame drawn, maybe still on its way to the screen), the key is
// dropped and the review stays with nothing copied; once it has been on
// screen armDelay, Enter copies. An element's pick still copies at once
// (TestEnterRightAfterPick: its margin is blurred anyway).
func TestRegionEnterOpensReview(t *testing.T) {
	e := newDragEnv(t)
	for _, k := range []struct {
		name key.Name
		mods key.Modifiers
	}{{key.NameReturn, 0}, {"C", key.ModShortcut}} {
		for _, when := range []string{"in the release's frame", "in the frame after it", "two frames after it"} {
			e.copied = nil
			e.tool.Toggle()
			e.frame()
			from, to := f32.Pt(150, 120), f32.Pt(450, 320)
			e.press(from)
			e.frame()
			e.dragTo(to)
			e.frame()
			e.releaseAt(to)
			switch when {
			case "in the frame after it":
				e.frame() // the release's: shot, its review started
			case "two frames after it":
				e.frame()
				e.frame() // the review drawn
			}
			e.key(k.name, k.mods)
			e.frame()
			e.tool.Wait()
			e.frame()
			if e.copied != nil || !e.tool.Reviewing() {
				t.Fatalf("%v%v %s: copied %v, reviewing %v; want its review, nothing copied", k.mods, k.name, when, e.copied != nil, e.tool.Reviewing())
			}
			e.wait(armDelayTest)
			e.key(key.NameReturn, 0)
			e.frame()
			e.tool.Wait()
			e.frame()
			if e.copied == nil || e.tool.Active() {
				t.Errorf("Enter in the region's review, on screen a while (%v%v %s): copied %v, session %v", k.mods, k.name, when, e.copied != nil, e.tool.Active())
			}
		}
	}
}

// regionReview drags a region and runs frames until its review has been
// drawn and a frame has been read after that one (the review on screen).
func (e *dragEnv) regionReview(t *testing.T) {
	t.Helper()
	e.tool.Toggle()
	e.frame()
	from, to := f32.Pt(150, 120), f32.Pt(450, 320)
	e.press(from)
	e.frame()
	e.dragTo(to)
	e.frame()
	e.releaseAt(to)
	e.frame() // the release's: shot, its review started
	e.frame() // the review drawn
	e.frame() // the first frame read after it went to the screen
	if !e.tool.Reviewing() || !e.tool.ShotDrawn() {
		t.Fatalf("no region review drawn: reviewing %v, drawn %v", e.tool.Reviewing(), e.tool.ShotDrawn())
	}
}

// TestRegionCopyArms: a region's review takes its copy keys only once it
// has been on screen armDelay (review of a614d3b3: Enter was armed as soon
// as a frame had recorded the review, though that frame was still on its
// way to the screen, for a long while on a software GPU): Enter 200 ms
// after its first frame went out copies nothing, Enter after armDelay
// copies.
func TestRegionCopyArms(t *testing.T) {
	e := newDragEnv(t)
	e.regionReview(t)
	e.skew += 200 * time.Millisecond
	e.key(key.NameReturn, 0)
	e.frame()
	e.tool.Wait()
	e.frame()
	if e.copied != nil || !e.tool.Reviewing() {
		t.Fatalf("Enter 200 ms after the region's review showed: copied %v, reviewing %v; want it dropped, the review up", e.copied != nil, e.tool.Reviewing())
	}
	e.wait(armDelayTest - 200*time.Millisecond)
	e.key(key.NameReturn, 0)
	e.frame()
	e.tool.Wait()
	e.frame()
	if e.copied == nil || e.tool.Active() {
		t.Errorf("Enter after the review had been on screen %v: copied %v, session %v", armDelayTest, e.copied != nil, e.tool.Active())
	}
}

// TestHeldCopyKeyRepeats: a copy key that went down before the region's
// review armed and is held (its auto-repeats: presses with no release
// between them, as Windows and macOS send them) copies nothing however
// long it is held (review of a614d3b3: the first repeat after the review
// drew copied the region); once it has come up, a press copies.
func TestHeldCopyKeyRepeats(t *testing.T) {
	e := newDragEnv(t)
	e.tool.Toggle()
	e.frame()
	from, to := f32.Pt(150, 120), f32.Pt(450, 320)
	e.press(from)
	e.frame()
	e.dragTo(to)
	e.frame()
	e.releaseAt(to)
	e.pressKey(key.NameReturn, 0) // down with the release, and held
	e.frame()
	e.frame()
	e.frame()
	e.wait(armDelayTest)
	e.pressKey(key.NameReturn, 0) // auto-repeats
	e.frame()
	e.wait(100 * time.Millisecond)
	e.pressKey(key.NameReturn, 0)
	e.frame()
	e.wait(1800 * time.Millisecond) // macOS's slowest repeat
	e.pressKey(key.NameReturn, 0)
	e.frame()
	e.tool.Wait()
	e.frame()
	if e.copied != nil || !e.tool.Reviewing() {
		t.Fatalf("a held Enter's auto-repeats: copied %v, reviewing %v; want nothing copied, the review up", e.copied != nil, e.tool.Reviewing())
	}
	e.releaseKey(key.NameReturn, 0)
	e.frame()
	e.key(key.NameReturn, 0)
	e.frame()
	e.tool.Wait()
	e.frame()
	if e.copied == nil || e.tool.Active() {
		t.Errorf("Enter after the held one came up: copied %v, session %v", e.copied != nil, e.tool.Active())
	}
}

// TestEnterMidMarkKeepsIt: Enter while a rect is still being dragged out
// in the review copies the image with that rect blurred (review of
// a8fa243c: the rect joined the marks only when the button came up, so
// what was being blurred went out sharp): the copy is what the review's
// Enter copies with the rect marked.
func TestEnterMidMarkKeepsIt(t *testing.T) {
	e := newDragEnv(t)
	e.tool.Toggle()
	e.frame()
	from, to := f32.Pt(150, 120), f32.Pt(450, 320)
	e.press(from)
	e.frame()
	e.dragTo(to)
	e.frame()
	e.releaseAt(to)
	e.frame()
	if !e.tool.Reviewing() || len(e.shots) != 1 {
		t.Fatalf("after the region: reviewing %v, %d shots", e.tool.Reviewing(), len(e.shots))
	}
	e.untilReady()
	e.wait(armDelayTest) // a region's copy keys arm once its review has been on screen a while
	v := e.tool.ReviewView()
	a, b := v.Min.Add(v.Size().Div(3)), v.Min.Add(v.Size().Mul(2).Div(3))
	pa, pb := f32.Pt(float32(a.X), float32(a.Y)), f32.Pt(float32(b.X), float32(b.Y))
	e.press(pa)
	e.frame()
	e.dragTo(pb)
	e.frame()
	if marks, _, _ := e.tool.Marks(); len(marks) != 0 {
		t.Fatalf("marks %v before the button came up", marks)
	}
	m := e.tool.rev.markFor(pa, pb)
	if m.Empty() {
		t.Fatal("the drag covers no shot px")
	}
	e.key(key.NameReturn, 0)
	e.frame()
	e.tool.Wait()
	e.frame()
	img, ok := e.copied.(*image.RGBA)
	if !ok {
		t.Fatalf("Enter mid-drag copied %T", e.copied)
	}
	shot := noiseShot(ShotSize(e.shots[0], e.ks[0]), 1)
	want, err := Compose(shot, shot.Bounds(), e.ks[0], e.tool.lastRep.Lines(), m)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != want.Bounds() || !bytes.Equal(img.Pix, want.Pix) {
		t.Errorf("Enter mid-drag: the copy (%v) isn't the image with the rect being drawn (%v in the shot) blurred", img.Bounds(), m)
	}
}

// frameUnshot is a frame whose AfterFrame doesn't run (a frame under the
// boot placeholder).
func (e *dragEnv) frameUnshot() {
	e.host.drain()
	gtx := layout.Context{Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(e.size), Now: time.Now(), Source: e.r.Source(), Ops: &e.ops}
	if ops := e.tool.Frame(gtx); ops != nil {
		e.r.Frame(ops)
		return
	}
	e.ops.Reset()
	g := e.tool.Begin(gtx)
	e.content(g)
	e.tool.End(gtx)
	e.r.Frame(&e.ops)
}

// TestGiveUpDropsCapture: a pick whose frame is never shot ends the
// session at the next frame with a toast, and drops the capture with it:
// no later frame's AfterFrame shoots it or opens a review after the
// session ended (review of a8fa243c).
func TestGiveUpDropsCapture(t *testing.T) {
	e := newDragEnv(t)
	p := f32.Pt(400, 300)
	e.startAt(p, "primary")
	n := len(e.shots)
	e.shiftClick(p, false, false)
	e.frameUnshot() // the pick's
	e.frameUnshot() // the next: given up
	if e.tool.Active() {
		t.Fatal("the session went on after its pick's frame was never shot")
	}
	if k := len(e.host.toasts); k == 0 || !strings.Contains(e.host.toasts[k-1], "wasn't drawn") {
		t.Errorf("toasts %q, want the give-up's", e.host.toasts)
	}
	e.frame()
	e.frame()
	if len(e.shots) != n || e.tool.Reviewing() || e.tool.Active() {
		t.Errorf("after the give-up: %d shots, reviewing %v, session %v; want nothing", len(e.shots)-n, e.tool.Reviewing(), e.tool.Active())
	}
}

// TestCloseLogsCapture: the tool closed with a review up (sign-out, the
// tool turned off, hide to tray) logs the capture's stage-time line, as
// every capture does whatever ends it.
func TestCloseLogsCapture(t *testing.T) {
	e := newDragEnv(t)
	p := f32.Pt(400, 300)
	e.startAt(p, "primary")
	e.shiftClick(p, false, false)
	e.frame()
	if !e.tool.Reviewing() {
		t.Fatal("no review after the click")
	}
	e.frame()
	before := LastTimes()
	e.tool.Close()
	if got := LastTimes(); got == before || !strings.Contains(got, "closed") {
		t.Errorf("Close with a review up logged %q (before it %q), want the capture's line, closed", got, before)
	}
}

// The freeze (freeze.go) on the tool alone, through a real Gio router
// (dragEnv, whose frame runs Frame first as the window does): F holds the
// frame on screen, which the window then draws again with nothing laid
// out, and the picker goes on over it. Its captures are shot from that
// frame: a Shift+click copies at once, a plain click and a drag are
// reviewed over it. A drag too small to grab keeps the freeze and says so
// in the banner; Esc mid-drag drops the drag only. F again or Esc
// unfreezes, as does a new window size, the frozen ops go, and the next
// frame starts the pointer state over before it lays out.

// freezeEnv is a dragEnv whose window draws a widget's area and counts
// its layouts, with the session started and the pointer in the primary
// area. Each layout draws a different number of ops, so two frames' ops
// (End's call) never compare equal.
func freezeEnv(t *testing.T) (e *dragEnv, laid *int, at f32.Point) {
	e = newDragEnv(t)
	laid = new(int)
	widget := new(int)
	e.content = func(gtx layout.Context) {
		*laid++
		for range *laid % 4 {
			paint.ColorOp{Color: color.NRGBA{A: 0xff}}.Add(gtx.Ops)
		}
		defer clip.Rect(image.Rect(0, 0, 100, 100)).Push(gtx.Ops).Pop()
		event.Op(gtx.Ops, widget)
	}
	at = f32.Pt(300, 200)
	e.startAt(at, "primary")
	return e, laid, at
}

func (e *dragEnv) freeze() {
	e.t.Helper()
	e.key(FreezeKey, 0)
	e.frame()
	if !e.tool.Frozen() {
		e.t.Fatal("F didn't freeze")
	}
}

func pointerMove(p f32.Point) pointer.Event { return pointer.Event{Kind: pointer.Move, Position: p} }

// hint is the session's banner now.
func (e *dragEnv) hint() string {
	gtx := layout.Context{Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Now: time.Now(), Source: e.r.Source()}
	return e.tool.sessionHint(gtx)
}

func TestFreezeHoldsTheFrameOnScreen(t *testing.T) {
	e, laid, at := freezeEnv(t)
	if got := e.hint(); got != HintInspect || !strings.Contains(got, "F freezes") {
		t.Errorf("the banner %q, want %q", got, HintInspect)
	}
	onScreen := e.tool.content
	n := *laid
	e.freeze()
	if e.tool.fz.content != onScreen {
		t.Error("the freeze holds another frame than the one on screen")
	}
	if !e.frozen || *laid != n {
		t.Errorf("the F frame: drawn frozen %v, %d layouts; want it drawn from the frozen frame, none laid out", e.frozen, *laid-n)
	}
	if !slices.Equal(e.host.frozen, []bool{true}) {
		t.Errorf("the host heard %v, want a freeze", e.host.frozen)
	}
	if got := e.hint(); got != HintFrozen || !strings.Contains(got, "F or Esc unfreezes") {
		t.Errorf("frozen, the banner %q, want %q", got, HintFrozen)
	}
	for range 3 {
		e.frame()
	}
	if *laid != n || !e.frozen {
		t.Errorf("%d layouts while frozen (the last frame drawn frozen %v)", *laid-n, e.frozen)
	}
	// the picker goes on, over the frozen frame
	if label, _, ok := e.tool.Hovered(); !ok || label != "primary" {
		t.Errorf("frozen: outline %q (%v), want the primary area", label, ok)
	}
	e.queue(pointerMove(f32.Pt(100, 200)))
	e.frame()
	if label, _, ok := e.tool.Hovered(); !ok || label != "sidebar" {
		t.Errorf("frozen, the pointer in the sidebar: outline %q (%v), want the sidebar", label, ok)
	}
	e.queue(pointerMove(at))
	e.frame()

	// F again unfreezes: that frame lays out, the pointer state started
	// over first; the session goes on
	e.key(FreezeKey, 0)
	e.frame()
	if e.tool.Frozen() || !e.tool.Active() || *laid == n {
		t.Fatalf("after F again: frozen %v, session %v, laid out %v", e.tool.Frozen(), e.tool.Active(), *laid != n)
	}
	if !slices.Equal(e.host.frozen, []bool{true, false}) || e.host.reset {
		t.Errorf("the host heard %v (reset pending %v), want a freeze and its end, the reset done", e.host.frozen, e.host.reset)
	}
	// Esc unfreezes too, the session on; Esc again ends it
	e.frame()
	e.freeze()
	e.key(key.NameEscape, 0)
	e.frame()
	if e.tool.Frozen() || !e.tool.Active() {
		t.Fatalf("after Esc: frozen %v, session %v", e.tool.Frozen(), e.tool.Active())
	}
	e.key(key.NameEscape, 0)
	e.frame()
	if e.tool.Active() {
		t.Error("Esc again didn't end the session")
	}
}

func TestFreezeCapturesTheFrozenFrame(t *testing.T) {
	e, _, at := freezeEnv(t)
	var shotFrom []op.CallOp
	fake := Shoot
	Shoot = func(f op.CallOp, region image.Rectangle, k float32) (*image.RGBA, error) {
		shotFrom = append(shotFrom, f)
		return fake(f, region, k)
	}
	t.Cleanup(func() { Shoot = fake })

	// Shift+click: the frozen frame shot and copied at once, the session
	// and the freeze over
	e.freeze()
	frozen := e.tool.fz.content
	e.shiftClick(at, true, true)
	e.frame()
	e.tool.Wait()
	if e.tool.Active() || e.tool.Frozen() || e.tool.Reviewing() {
		t.Fatalf("after a Shift+click: session %v, frozen %v, reviewing %v", e.tool.Active(), e.tool.Frozen(), e.tool.Reviewing())
	}
	if len(shotFrom) != 1 || shotFrom[0] != frozen || e.copied == nil {
		t.Fatalf("after a Shift+click: %d shots (of the frozen frame %v), copied %v", len(shotFrom), len(shotFrom) > 0 && shotFrom[0] == frozen, e.copied != nil)
	}

	// a plain click: the review, over the frozen frame, of its shot;
	// Enter copies, the session and the freeze over
	e.copied = nil
	e.startAt(at, "primary")
	e.freeze()
	frozen = e.tool.fz.content
	e.press(at)
	e.releaseAt(at)
	e.frame()
	if !e.tool.Reviewing() || !e.tool.Frozen() || len(shotFrom) != 2 || shotFrom[1] != frozen {
		t.Fatalf("after a plain click: reviewing %v, frozen %v, the frozen frame shot %v", e.tool.Reviewing(), e.tool.Frozen(), len(shotFrom) == 2 && shotFrom[1] == frozen)
	}
	e.untilReady()
	e.wait(armDelayTest) // a pick with no component arms its copy keys once it has been on screen a while
	e.key(key.NameReturn, 0)
	e.frame()
	e.tool.Wait()
	if e.tool.Active() || e.tool.Frozen() || e.copied == nil {
		t.Fatalf("after Enter: session %v, frozen %v, copied %v", e.tool.Active(), e.tool.Frozen(), e.copied != nil)
	}

	// a drag: its region of the frozen frame, reviewed
	e.startAt(at, "primary")
	e.freeze()
	frozen = e.tool.fz.content
	from, to := f32.Pt(150, 120), f32.Pt(450, 320)
	e.press(from)
	e.frame()
	e.dragTo(to)
	e.frame()
	e.releaseAt(to)
	e.frame()
	if !e.tool.Reviewing() || !e.tool.Frozen() || len(shotFrom) != 3 || shotFrom[2] != frozen || e.shots[2] != image.Rect(150, 120, 450, 320) {
		t.Fatalf("after a drag: reviewing %v, frozen %v, shots %v (of the frozen frame %v)", e.tool.Reviewing(), e.tool.Frozen(), e.shots, len(shotFrom) == 3 && shotFrom[2] == frozen)
	}
	e.key(key.NameEscape, 0)
	e.frame()
	if e.tool.Active() || e.tool.Frozen() {
		t.Errorf("Esc in the review: session %v, frozen %v", e.tool.Active(), e.tool.Frozen())
	}
}

func TestFreezeDragsAndEnds(t *testing.T) {
	e, _, at := freezeEnv(t)
	e.freeze()
	toasts := len(e.host.toasts)

	// a drag too small to grab: frozen still, the banner says why (the
	// window draws no toast while frozen), and the picker goes on
	e.press(at)
	e.frame()
	e.dragTo(at.Add(f32.Pt(30, 3)))
	e.frame()
	e.releaseAt(at.Add(f32.Pt(30, 3)))
	e.frame()
	if !e.tool.Frozen() || !e.tool.Active() {
		t.Fatalf("after a thin drag: frozen %v, session %v", e.tool.Frozen(), e.tool.Active())
	}
	if hint := e.hint(); !strings.Contains(hint, "drag a bigger region") || len(e.host.toasts) != toasts {
		t.Errorf("after a thin drag: the banner %q, toasts %v; want the banner to say it", hint, e.host.toasts[toasts:])
	}
	e.frame()
	if label, _, ok := e.tool.Hovered(); !ok || label != "primary" {
		t.Errorf("after a thin drag: outline %q (%v), want the primary area", label, ok)
	}
	// Esc mid-drag drops the drag, frozen still
	e.press(at)
	e.frame()
	e.dragTo(at.Add(f32.Pt(80, 60)))
	e.frame()
	e.key(key.NameEscape, 0)
	e.frame()
	if _, ok := e.tool.Dragging(); ok || !e.tool.Frozen() {
		t.Fatalf("Esc mid-drag: dragging %v, frozen %v", ok, e.tool.Frozen())
	}
	e.releaseAt(at.Add(f32.Pt(80, 60)))
	e.frame()
	if len(e.shots) != 0 {
		t.Fatalf("%d shots without a capture", len(e.shots))
	}

	// what the freeze held goes when it ends (its frames are drawn in the
	// window's own ops)
	frozen := weak.Make(e.tool.fz)
	if e.tool.FrozenOps() != &e.ops {
		t.Error("the frozen frames aren't drawn in the window's ops")
	}
	e.key(FreezeKey, 0)
	e.frame()
	e.frame()
	if e.tool.Frozen() || e.tool.FrozenOps() != nil {
		t.Fatal("F didn't unfreeze")
	}
	runtime.GC()
	runtime.GC()
	if frozen.Value() != nil {
		t.Error("the freeze outlived itself")
	}

	// a new window size unfreezes
	e.freeze()
	e.size, e.host.size = image.Pt(800, 600), image.Pt(800, 600)
	e.frame()
	if e.tool.Frozen() || !e.tool.Active() {
		t.Errorf("a new window size: frozen %v, session %v; want unfrozen, the session on", e.tool.Frozen(), e.tool.Active())
	}
	if n := len(e.host.toasts); n == 0 || !strings.Contains(e.host.toasts[n-1], "unfrozen") {
		t.Errorf("a new window size: toasts %v, want one saying it unfroze", e.host.toasts)
	}
	// and a session's end does
	e.frame()
	e.freeze()
	e.key("D", key.ModShortcut|key.ModAlt|key.ModShift) // the tool's shortcut
	e.frame()
	if e.tool.Active() || e.tool.Frozen() {
		t.Errorf("the shortcut while frozen: session %v, frozen %v", e.tool.Active(), e.tool.Frozen())
	}
}

// hold is a key's press alone, as a held key repeats it.
func (e *dragEnv) hold(name key.Name) {
	e.r.Queue(key.Event{Name: name, State: key.Press})
}

// A held F or Esc repeats its press: only the first counts, until the key
// comes up. F held freezes once; Esc held while frozen unfreezes and
// doesn't then end the session.
func TestFreezeKeysIgnoreRepeats(t *testing.T) {
	e, _, _ := freezeEnv(t)
	e.hold(FreezeKey)
	e.frame()
	if !e.tool.Frozen() {
		t.Fatal("F didn't freeze")
	}
	for range 3 { // the key held
		e.hold(FreezeKey)
		e.frame()
	}
	if !e.tool.Frozen() {
		t.Fatal("F held: its repeats unfroze the window")
	}
	e.r.Queue(key.Event{Name: FreezeKey, State: key.Release})
	e.key(FreezeKey, 0)
	e.frame()
	if e.tool.Frozen() {
		t.Fatal("F pressed again after its release didn't unfreeze")
	}
	e.frame()
	e.freeze()
	e.hold(key.NameEscape)
	e.frame()
	if e.tool.Frozen() || !e.tool.Active() {
		t.Fatalf("Esc: frozen %v, session %v", e.tool.Frozen(), e.tool.Active())
	}
	for range 3 {
		e.hold(key.NameEscape)
		e.frame()
	}
	if !e.tool.Active() {
		t.Fatal("Esc held: its repeats ended the session after the unfreeze")
	}
	e.r.Queue(key.Event{Name: key.NameEscape, State: key.Release})
	e.key(key.NameEscape, 0)
	e.frame()
	if e.tool.Active() {
		t.Error("Esc pressed again after its release didn't end the session")
	}
}

// Esc with the button down over the frozen frame (a press not yet a
// drag) drops only the press, as it does a drag: frozen still, the
// session on. The release that follows picks nothing.
func TestFreezeEscWhilePressing(t *testing.T) {
	e, _, at := freezeEnv(t)
	e.freeze()
	e.press(at)
	e.frame()
	e.key(key.NameEscape, 0)
	e.frame()
	if !e.tool.Frozen() || !e.tool.Active() {
		t.Fatalf("Esc with the button down: frozen %v, session %v; want the press dropped only", e.tool.Frozen(), e.tool.Active())
	}
	e.releaseAt(at)
	e.frame()
	e.frame()
	if len(e.shots) != 0 || e.tool.Reviewing() {
		t.Errorf("the release after Esc picked: %d shots, reviewing %v", len(e.shots), e.tool.Reviewing())
	}
	if label, _, ok := e.tool.Hovered(); !ok || label != "primary" {
		t.Errorf("after the dropped press: outline %q (%v), want the primary area again", label, ok)
	}
}

// The window losing the focus while frozen (Gio sends a pointer Cancel at
// 0,0) doesn't move the outline to the window's corner: the pointer is
// where it was, the tool just doesn't see it until it moves.
func TestFreezeWindowBlur(t *testing.T) {
	e, _, at := freezeEnv(t)
	e.freeze()
	e.queue(pointer.Event{Kind: pointer.Cancel})
	e.frame()
	e.frame()
	if label, _, ok := e.tool.Hovered(); ok && label != "primary" {
		t.Errorf("after a blur: outline %q, want none or the primary area under the pointer", label)
	}
	e.queue(pointerMove(at))
	e.frame()
	if label, _, ok := e.tool.Hovered(); !ok || label != "primary" {
		t.Errorf("the pointer back: outline %q (%v), want the primary area", label, ok)
	}
}

// While frozen every key press is the tool's, so none goes unhandled
// (macOS beeps for an unhandled key: ← → Home End and the like, which the
// frozen frame's composer would have taken).
func TestFreezeTakesEveryKey(t *testing.T) {
	e, _, _ := freezeEnv(t)
	e.freeze()
	e.frame()
	for _, n := range []key.Name{key.NameLeftArrow, key.NameRightArrow, key.NameHome, "X"} {
		e.r.Queue(key.Event{Name: n, State: key.Press})
		if _, ok := e.r.Source().Event(key.Filter{Name: n}); !ok {
			t.Errorf("frozen, %s went unhandled", n)
		}
	}
	if !e.tool.Frozen() || !e.tool.Active() {
		t.Errorf("after the keys: frozen %v, session %v", e.tool.Frozen(), e.tool.Active())
	}
}

// A frozen session that ends lets its frozen record's held state go with
// it, not only its nodes.
func TestFreezeEndReleasesHold(t *testing.T) {
	e, _, _ := freezeEnv(t)
	e.freeze()
	e.frame()
	held := false
	for i := range e.tool.frames {
		held = held || e.tool.frames[i].Held()
	}
	if !held {
		t.Fatal("frozen, no record is held")
	}
	e.key(key.NameEscape, 0)
	e.frame()
	e.key(key.NameEscape, 0)
	e.frame()
	if e.tool.Active() {
		t.Fatal("Esc twice didn't end the session")
	}
	for i := range e.tool.frames {
		if e.tool.frames[i].Held() {
			t.Errorf("after the session record %d is still held", i)
		}
	}
}

// TestFreezeDeferredTooltip: a tooltip the window draws deferred, under a
// transform (as the message list's reaction tooltip is), is outlined where
// it is drawn, live and frozen. The frozen frames were drawn in ops of the
// tool's own calling the window's, and Gio numbers a Defer's saved state
// per op.Ops: the tooltip's state and the tool's deferred drawing's were
// both 1, so the frozen tooltip was drawn, and hit, at the tool's origin
// instead of its own (2026-11-18).
func TestFreezeDeferredTooltip(t *testing.T) {
	e := newDragEnv(t)
	e.content = func(gtx layout.Context) {
		defer op.Offset(image.Pt(300, 200)).Push(gtx.Ops).Pop()
		m := op.Record(gtx.Ops)
		theme.TooltipShape(gtx, image.Rect(10, 10, 170, 70), 8, theme.TooltipArrow{}, color.NRGBA{A: 0xff}, color.NRGBA{})
		op.Defer(gtx.Ops, m.Stop())
	}
	tip := f32.Pt(390, 240) // the tooltip's middle in the window
	e.startAt(f32.Pt(600, 400), "primary")
	outlined := func(when string) {
		t.Helper()
		e.queue(pointerMove(f32.Pt(600, 400)))
		e.frame()
		e.queue(pointerMove(tip))
		e.frame()
		e.frame()
		label, r, ok := e.tool.Hovered()
		if !ok || !strings.Contains(label, "c-tooltip__tip") || r != image.Rect(310, 210, 470, 270) {
			t.Errorf("%s, over the tooltip: outline %q %v (%v), want its c-tooltip__tip at (310,210)-(470,270)", when, label, r, ok)
		}
	}
	outlined("live")
	e.freeze()
	outlined("frozen")
}

// The shots' GPU (shooter.go) with a stand-in for Gio's headless window. A
// session's window is made as the session starts, off the UI goroutine,
// and nothing on the UI goroutine waits for that (review of a8fa243c:
// setWanted took the lock reconcile held while it made or let go of the
// window, so ending a session could freeze the window on a slow driver
// and hang it on a stuck one). A session takes one shot, and its window
// is let go of once the shot is read back, not kept through the review
// (~31 MB of framebuffer and caches for a full-window shot).

type fakeShotWin struct {
	mu        sync.Mutex
	size      image.Point
	frames    int
	released  int
	failFrame bool
}

func (w *fakeShotWin) SetSize(x, y int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.size = image.Pt(x, y)
	return nil
}

func (w *fakeShotWin) Frame(*op.Ops) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.frames++
	if w.failFrame {
		return errors.New("device lost")
	}
	return nil
}

func (w *fakeShotWin) Screenshot(img *image.RGBA) error {
	copy(img.Pix, noiseShot(img.Bounds().Size(), 3).Pix)
	return nil
}

func (w *fakeShotWin) Release() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.released++
}

func (w *fakeShotWin) counts() (frames, released int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.frames, w.released
}

// fakeWindows makes the shots' windows fakes; before each one is made
// hook runs with its number (from 0) and can hold it up or fail it.
type fakeWindows struct {
	mu    sync.Mutex
	asked int
	wins  []*fakeShotWin
}

func useFakeWindows(t *testing.T, hook func(n int) error) *fakeWindows {
	t.Helper()
	shots.settle()
	f := &fakeWindows{}
	prev := newShotWindow
	newShotWindow = func(x, y int) (shotWindow, error) {
		f.mu.Lock()
		n := f.asked
		f.asked++
		f.mu.Unlock()
		if hook != nil {
			if err := hook(n); err != nil {
				return nil, err
			}
		}
		w := &fakeShotWin{size: image.Pt(x, y)}
		f.mu.Lock()
		f.wins = append(f.wins, w)
		f.mu.Unlock()
		return w, nil
	}
	t.Cleanup(func() {
		shots.wantMu.Lock()
		shots.wanters = nil
		shots.wantMu.Unlock()
		shots.setWanted(false)
		shots.settle()
		newShotWindow = prev
	})
	return f
}

func (f *fakeWindows) made() []*fakeShotWin {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*fakeShotWin(nil), f.wins...)
}

// live is how many of the windows made weren't let go of.
func (f *fakeWindows) live() int {
	n := 0
	for _, w := range f.made() {
		if _, r := w.counts(); r == 0 {
			n++
		}
	}
	return n
}

// TestShooterSetWantedNeverWaits: a session ending while its window is
// still being made (or let go of) doesn't wait for that: setWanted
// returns at once, and the window, once made, is let go of.
func TestShooterSetWantedNeverWaits(t *testing.T) {
	hold := make(chan struct{})
	making := make(chan struct{}, 1)
	f := useFakeWindows(t, func(n int) error {
		if n == 0 {
			making <- struct{}{}
			<-hold
		}
		return nil
	})
	shots.setWanted(true)
	select {
	case <-making:
	case <-time.After(10 * time.Second):
		t.Fatal("the session's window was never asked for")
	}
	done := make(chan struct{})
	t0 := time.Now()
	go func() {
		shots.setWanted(false) // the session's end, on the UI goroutine
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Errorf("ending the session waited for the window being made (still waiting after %v)", time.Since(t0).Round(time.Millisecond))
	}
	close(hold)
	<-done
	shots.settle()
	if n := f.live(); n != 0 || len(f.made()) != 1 {
		t.Errorf("after the session ended: %d of %d windows made are live, want none", n, len(f.made()))
	}
}

// TestShooterStartStopStart: sessions started and ended in quick
// succession end as the last one asked: one window, live while a session
// runs, none after.
func TestShooterStartStopStart(t *testing.T) {
	f := useFakeWindows(t, func(int) error { time.Sleep(15 * time.Millisecond); return nil })
	for range 3 {
		shots.setWanted(true)
		shots.setWanted(false)
	}
	shots.setWanted(true)
	shots.settle()
	if n := f.live(); n != 1 {
		t.Errorf("a session running after start, stop, start…: %d live windows (%d made), want 1", n, len(f.made()))
	}
	shots.setWanted(false)
	shots.settle()
	if n := f.live(); n != 0 {
		t.Errorf("no session: %d live windows, want none", n)
	}
}

// TestShooterReleasesAfterShot: a session's pick is shot through the
// window made as it started, and that window is let go of once the shot
// is read back, while the review is still up (a session never shoots
// twice).
func TestShooterReleasesAfterShot(t *testing.T) {
	f := useFakeWindows(t, nil)
	e := newDragEnv(t)
	Shoot = shootHeadless // newDragEnv's cleanup puts its own back
	p := f32.Pt(400, 300)
	e.startAt(p, "primary")
	shots.settle()
	if n := len(f.made()); n != 1 {
		t.Fatalf("a session start made %d windows, want 1", n)
	}
	e.shiftClick(p, false, false)
	e.frame()
	if !e.tool.Reviewing() {
		t.Fatal("no review after the click")
	}
	w := f.made()[0]
	shots.settle()
	frames, released := w.counts()
	if frames != 1 || released != 1 || !e.tool.Reviewing() {
		t.Errorf("the review up after the shot: the session's window drew %d frames, let go of %d times (reviewing %v); want one frame, let go of once", frames, released, e.tool.Reviewing())
	}
	e.key(key.NameEscape, 0)
	e.frame()
	shots.settle()
	if _, released := w.counts(); released != 1 || len(f.made()) != 1 {
		t.Errorf("after the review: let go of %d times, %d windows made; want once, one", released, len(f.made()))
	}
}

// TestShooterTwoSessions: two windows' sessions at once (each of Clack's
// windows runs a tool of its own: the main window's, the huddle
// window's): the first one's shot keeps the window the other's session
// wants, the other's shot goes through it, and after both none is live.
func TestShooterTwoSessions(t *testing.T) {
	f := useFakeWindows(t, nil)
	a, b := newDragEnv(t), newDragEnv(t)
	Shoot = shootHeadless // the envs' cleanups put their own back
	p := f32.Pt(400, 300)
	a.startAt(p, "primary")
	b.startAt(p, "primary")
	shots.settle()
	if n := len(f.made()); n != 1 {
		t.Fatalf("two sessions made %d windows, want one", n)
	}
	a.shiftClick(p, false, false)
	a.frame()
	shots.settle()
	if !a.tool.Reviewing() || f.live() != 1 {
		t.Fatalf("after one session's shot: reviewing %v, %d live windows; want the review, the other session's window kept", a.tool.Reviewing(), f.live())
	}
	b.shiftClick(p, false, false)
	b.frame()
	shots.settle()
	if !b.tool.Reviewing() || len(f.made()) != 1 || f.live() != 0 {
		t.Errorf("after the other's shot: reviewing %v, %d windows made, %d live; want one made, through which it shot, none live", b.tool.Reviewing(), len(f.made()), f.live())
	}
	for _, e := range []*dragEnv{a, b} {
		e.key(key.NameEscape, 0)
		e.frame()
	}
}

// TestShooterFailedWindows: a session whose window couldn't be made shoots
// through one made for the shot; a session window that fails its frame is
// replaced once, and the shot comes from the new one.
func TestShooterFailedWindows(t *testing.T) {
	f := useFakeWindows(t, func(n int) error {
		if n == 0 {
			return errors.New("no GPU yet")
		}
		return nil
	})
	shots.setWanted(true)
	shots.settle()
	var o op.Ops
	frame := op.Record(&o).Stop()
	img, err := shots.shoot(frame, image.Rect(0, 0, 40, 30), 2)
	if err != nil || img.Bounds().Size() != image.Pt(80, 60) {
		t.Fatalf("a shot with no session window: %v, %v", img, err)
	}
	shots.setWanted(false)
	shots.settle()
	if n := f.live(); n != 0 {
		t.Errorf("%d windows live after the session, want none", n)
	}

	// a session window that fails its frame
	shots.setWanted(true)
	shots.settle()
	ws := f.made()
	bad := ws[len(ws)-1]
	bad.mu.Lock()
	bad.failFrame = true
	bad.mu.Unlock()
	img, err = shots.shoot(frame, image.Rect(0, 0, 40, 30), 2)
	if err != nil || img == nil {
		t.Fatalf("a shot whose session window failed: %v", err)
	}
	if _, r := bad.counts(); r != 1 {
		t.Errorf("the failed window let go of %d times, want once", r)
	}
	shots.setWanted(false)
	shots.settle()
	if n := f.live(); n != 0 {
		t.Errorf("%d windows live after the session, want none", n)
	}
}

// Of two plugin trees under the pointer, the one with its own element
// there wins over one whose box there is a native's "@" box (the tree a
// native lays its children out in, inside the patched component's tree),
// then the smaller box, then the tree drawn later.
func testTreeBoxOver(t *testing.T) {
	outer := treeBox{node: 9, native: true, area: 400 * 22} // <Original>: BaseBroadcastPreamble's "@" box
	span := treeBox{node: 5, area: 50 * 16}                 // the pronouns, in the children's tree
	if !span.over(outer) || outer.over(span) {
		t.Error("a tree's own element must win over a native's box in another tree")
	}
	big := treeBox{node: 7, area: 400 * 22}
	if !span.over(big) || big.over(span) {
		t.Error("the smaller box must win")
	}
	later := treeBox{node: 8, area: 50 * 16}
	if !later.over(span) || span.over(later) {
		t.Error("between equal boxes the tree drawn later must win")
	}
}

// TestExperimentNotesFromTheRecorder: each of Clack's windows records its
// frames on its own goroutine (huddleui's windows run tools of their own,
// 2026-11-20). An experiment read on the main window's goroutine while
// another window's frame is being recorded goes to no node of that frame
// (it would race the recording, and isn't that frame's), and one read on
// the recording goroutine goes to the node drawing.
func TestExperimentNotesFromTheRecorder(t *testing.T) {
	uiguard.MarkUI() // this goroutine: the main window's
	t.Cleanup(uiguard.Unmark)
	e := newDragEnv(t)
	drawing, goOn := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.content = func(gtx layout.Context) {
		defer op.Offset(image.Pt(380, 290)).Push(gtx.Ops).Pop()
		m := slackc.InspectAs("Pill")
		if slackc.Inspecting() {
			observeExperiment("read_where_it_draws", "on")
			once.Do(func() {
				close(drawing)
				<-goOn
			})
		}
		m.End(gtx, image.Pt(40, 20))
	}
	e.tool.Toggle()
	done := make(chan struct{})
	go func() { // the other window's frame, on its goroutine
		defer close(done)
		e.frame()
	}()
	<-drawing
	observeExperiment("read_on_the_main_goroutine", "on")
	close(goOn)
	<-done
	var exps []string
	found := false
	for _, n := range e.tool.frames[e.tool.cur].Nodes {
		if n.Name == "Pill" {
			found, exps = true, n.Exps
		}
	}
	if !found {
		t.Fatal("the frame recorded no Pill")
	}
	if !slices.Contains(exps, "read_where_it_draws=on") || slices.Contains(exps, "read_on_the_main_goroutine=on") {
		t.Errorf("the Pill's experiments %q: want the one read where it drew, not the one read on another goroutine meanwhile", exps)
	}
}
