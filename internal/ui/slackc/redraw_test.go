package slackc

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/op"

	"github.com/some-du6e/clack/internal/ui/theme"
)

// Which frames a plugin's tree asks for. Every one lays the whole window
// out, so a tree asks only where the next frame would look different.

// redrawEnv draws one tree at an offset, as a list draws a patched row.
type redrawEnv struct {
	t     *testing.T
	v     *View
	nodes []*Node
	r     input.Router
	now   time.Time
	at    image.Point
	moves int
}

func newRedrawEnv(t *testing.T, tree string) *redrawEnv {
	t.Helper()
	e := &redrawEnv{t: t, v: NewView(9100), nodes: mustTree(t, tree), now: time.Unix(5000, 0)}
	t.Cleanup(e.v.Close)
	return e
}

// frame draws the window once, 16 ms on, and says whether that asked for
// another frame, and when (zero: at once).
func (e *redrawEnv) frame() (at time.Time, asked bool) {
	LockFrame()
	defer UnlockFrame()
	e.now = e.now.Add(16 * time.Millisecond)
	gtx := testGtx(400, 400)
	gtx.Now, gtx.Source = e.now, e.r.Source()
	Frame(gtx)
	off := op.Offset(e.at).Push(gtx.Ops)
	e.v.Layout(gtx, e.nodes, "", nil, nil)
	off.Pop()
	e.r.Frame(gtx.Ops)
	return e.r.WakeupTime()
}

// settle draws until no frame is asked for at once.
func (e *redrawEnv) settle() {
	e.t.Helper()
	for i := 0; i < 10; i++ {
		if at, asked := e.frame(); !asked || at.After(e.now) {
			return
		}
	}
	e.t.Fatal("the tree asks for a frame after every frame")
}

// move is the pointer at x, y, at a time of its own: a view takes two
// events of one time for the same one, heard by two of its scopes (dup).
func (e *redrawEnv) move(x, y float32) {
	e.moves++
	e.r.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(x, y), Source: pointer.Mouse, Time: time.Duration(e.moves) * time.Millisecond})
}

// hovers reports whether the pointer is on node k, or on something in it.
func (e *redrawEnv) hovers(k int64) bool {
	for _, b := range e.v.hover {
		if b.k() == k {
			return true
		}
	}
	return false
}

// Two boxes 100px tall under each other; the pointer goes from the first
// to the second. The tree is restyled, laid out again and the window drawn
// again only when something about those boxes shows a hover.
func TestHoverRedrawsOnlyWhatShowsIt(t *testing.T) {
	const box = "height:100px;"
	for _, c := range []struct {
		name, css, a, b string // the sheet, and the two boxes' props
		redraw          bool
	}{
		{"no rule about a hover", `.one{` + box + `color:red}`, `"className":"one"`, `"className":"one"`, false},
		{"a rule about another element's", `.one{` + box + `}.other:hover{color:red}`, `"className":"one"`, `"className":"one"`, false},
		{"the box entered", `.one,.two{` + box + `}.two:hover{color:red}`, `"className":"one"`, `"className":"two"`, true},
		{"the box left", `.one,.two{` + box + `}.one:hover{color:red}`, `"className":"one"`, `"className":"two"`, true},
		{"what is inside it", `.one,.two{` + box + `}.two:hover span{color:red}`, `"className":"one"`, `"className":"two"`, true},
		{"a scroll container's bar", `.one,.two{` + box + `}.two{overflow-y:auto}.two span{display:block;height:300px}`,
			`"className":"one"`, `"className":"two"`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			SetStyle("test:redraw", c.css)
			defer RemoveStyle("test:redraw")
			e := newRedrawEnv(t, `[{"t":"div","k":1,"p":{`+c.a+`},"c":[{"t":"span","k":2,"c":["a"]}]},
				{"t":"div","k":3,"p":{`+c.b+`},"c":[{"t":"span","k":4,"c":["b"]}]}]`)
			e.settle()
			e.move(300, 50)
			e.settle()
			if !e.hovers(1) {
				t.Fatalf("the pointer isn't on the first box: %v", e.v.hover)
			}
			e.move(300, 150)
			gen := e.v.styleGen
			at, asked := e.frame()
			if !e.hovers(3) {
				t.Fatalf("the pointer isn't on the second box: %v", e.v.hover)
			}
			if now := asked && !at.After(e.now); now != c.redraw {
				t.Errorf("the hover asked for a frame: %v, want %v", now, c.redraw)
			}
			e.settle()
			if c.name != "a scroll container's bar" && (e.v.styleGen != gen) != c.redraw {
				t.Errorf("the tree was styled again: %v, want %v", e.v.styleGen != gen, c.redraw)
			}
		})
	}
}

// The pointer moving over the box it is on asks for no frame at all, unless
// JS listens for the moves; the box's edge does (Gio patch 70, keepmove).
func TestMoveOverHoveredBoxAsksForNoFrame(t *testing.T) {
	SetStyle("test:redraw", `.one{height:100px}`)
	defer RemoveStyle("test:redraw")
	for _, on := range []string{"", `,"on":{"click":1}`, `,"on":{"mousemove":1}`} {
		listens := strings.Contains(on, "mousemove")
		e := newRedrawEnv(t, `[{"t":"div","k":1,"p":{"className":"one"}`+on+`},{"t":"div","k":2,"p":{"className":"one"}}]`)
		e.settle()
		e.move(300, 50)
		e.settle()
		e.r.WakeupTime()
		e.move(310, 60)
		if _, asked := e.r.WakeupTime(); asked != listens {
			t.Errorf("%q: a move over the hovered box asked for a frame: %v, want %v", on, asked, listens)
		}
		e.settle()
		e.move(310, 150)
		if _, asked := e.r.WakeupTime(); !asked {
			t.Errorf("%q: a move onto the next box asked for no frame", on)
		}
	}
}

// A title's tooltip still comes: the hover asks for the frame it is due in,
// not for one before.
func TestTitleTipAsksForItsFrame(t *testing.T) {
	prev := CurrentEnv()
	Init(Env{Theme: theme.New(false)})
	t.Cleanup(func() { Init(prev) })
	SetStyle("test:redraw", `.one{height:100px}`)
	defer RemoveStyle("test:redraw")
	e := newRedrawEnv(t, `[{"t":"div","k":1,"p":{"className":"one"}},{"t":"div","k":2,"p":{"className":"one","title":"what it does"}}]`)
	e.settle()
	e.move(300, 50)
	e.settle()
	e.move(300, 150)
	at, asked := e.frame()
	if want := e.now.Add(500 * time.Millisecond); !asked || !at.Equal(want) {
		t.Errorf("the title asked for a frame %v at %v, want one at %v", asked, at, want)
	}
}

// rectsBridge keeps the last rect JS was told for each node.
type rectsBridge struct {
	recBridge
	rects map[int64][4]float32
}

func (b *rectsBridge) SetRects(m map[int64][4]float32) {
	for k, r := range m {
		b.rects[k] = r
	}
}

// A list that scrolls moves a patched row in every frame. Those frames ask
// for no other of their own, and once the row stops JS is told where it is.
func TestScrolledTreeAsksForNoFrameOfItsOwn(t *testing.T) {
	b := &rectsBridge{rects: map[int64][4]float32{}}
	SetBridge(b)
	t.Cleanup(func() { SetBridge(nil) })
	e := newRedrawEnv(t, `[{"t":"div","k":1,"p":{"style":{"height":"100px"}}}]`)
	// its first frame, as a row a scroll brings in
	if at, asked := e.frame(); !asked || !at.After(e.now) {
		t.Errorf("a new tree asked for a frame %v at %v, want one later: nothing of it is drawn by where it is", asked, at)
	}
	e.settle()
	for i := 1; i <= 8; i++ {
		e.at.Y = i * 10
		at, asked := e.frame()
		if asked && !at.After(e.now) {
			t.Fatalf("scrolled frame %d asked for another at once", i)
		}
		if !asked {
			t.Fatalf("scrolled frame %d asked for no frame to tell JS where the row went", i)
		}
	}
	// at rest: the frame it asked for sees where it is, the next one tells JS
	for i := 0; i < 3; i++ {
		e.frame()
	}
	if at, asked := e.frame(); asked {
		t.Errorf("at rest it still asks for a frame at %v", at)
	}
	if r := b.rects[1]; r[1] != 80 {
		t.Errorf("JS has the row at y %v, want 80", r[1])
	}
}
