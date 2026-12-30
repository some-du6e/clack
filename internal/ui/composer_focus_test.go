package ui

import (
	"context"
	"fmt"
	"image"
	"log"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"
	"weak"

	"gioui.org/f32"
	"gioui.org/gesture"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/ui/composer"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// "my composer went byebye" (Karim, 2026-11-15, α.85 on macOS): in a
// channel he can post in, the composer was gone from under the message
// list until Clack restarted; the inspect report listed MessagePaneInput
// among the patched components. A plugin root that an uncaught JS error
// emptied sent the tree "[]", the box laid out to nothing and the list
// took its place. These drive the whole client into that, and into a
// composer that lays out to nothing on its own, and check the box stays
// under the list.

// guardBridge is the plugin side: it records renders, nothing else.
type guardBridge struct {
	mu      sync.Mutex
	renders map[string]uint64 // component → its latest root
}

func (b *guardBridge) Render(root uint64, name string, props []byte) {
	b.mu.Lock()
	b.renders[name] = root
	b.mu.Unlock()
}
func (b *guardBridge) RenderFn(root uint64, fn int64, args []byte)          {}
func (b *guardBridge) Unmount(root uint64)                                  {}
func (b *guardBridge) Dispatch(target int64, event []byte)                  {}
func (b *guardBridge) Call(fn int64, args []byte, done func([]byte, error)) {}
func (b *guardBridge) SetRects(rects map[int64][4]float32)                  {}
func (b *guardBridge) SetViewport(w, h, dpr float32, dark bool)             {}

func (b *guardBridge) root(name string) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.renders[name]
}

// zeroComposer is a composer whose state went bad: it lays out to nothing.
type zeroComposer struct{}

func (zeroComposer) Layout(gtx layout.Context) layout.Dimensions { return layout.Dimensions{} }
func (zeroComposer) SetOrigin(image.Point)                       {}
func (zeroComposer) SetOnEditLast(func())                        {}
func (zeroComposer) Done() bool                                  { return false }
func (zeroComposer) Focus()                                      {}
func (zeroComposer) Close()                                      {}

func TestComposerFocus(t *testing.T) {
	t.Run("ComposerStaysInChannel", testComposerStaysInChannel)
	t.Run("ResizersHoldThePointer", testResizersHoldThePointer)
}

func testComposerStaysInChannel(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	pe := startEnv(t, fs, t.TempDir())
	pe.waitReady()
	ch := fs.ChannelIDs()[1]
	pe.openChannel(ch)
	pe.until("history", 10*time.Second, func() bool { return pe.loadedMessages(ch) > 0 })
	pe.settle(300 * time.Millisecond)

	var mu sync.Mutex
	var vanish, shell []string
	composer.OnVanish = func(l string) { mu.Lock(); vanish = append(vanish, l); mu.Unlock() }
	guardLogf = func(f string, args ...any) { mu.Lock(); shell = append(shell, fmt.Sprintf(f, args...)); mu.Unlock() }
	t.Cleanup(func() { composer.OnVanish, guardLogf = nil, log.Printf })
	logged := func(lines *[]string, s string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, l := range *lines {
			if strings.Contains(l, s) {
				return true
			}
		}
		return false
	}

	cv := pe.a.convos[ch+"/"]
	if cv == nil || cv.comp == nil {
		t.Fatal("no conversation for the channel")
	}
	// the composer sits at the bottom of the panel, under the list
	atBottom := func(what string) {
		t.Helper()
		r := cv.compRect
		if r.Dy() < 60 {
			t.Fatalf("%s: the composer is %v tall (rect %v): gone from the channel", what, r.Dy(), r)
		}
		if r.Max.Y < pe.size.Y-16 || r.Max.Y > pe.size.Y { // the panel's bottom inset
			t.Errorf("%s: the composer ends at y %d, the window at %d", what, r.Max.Y, pe.size.Y)
		}
	}
	atBottom("unpatched")
	h0 := cv.compRect.Dy()

	t.Run("a plugin root that comes back empty", func(t *testing.T) {
		fb := &guardBridge{renders: map[string]uint64{}}
		slackc.SetBridge(fb)
		slackc.SetPatched([]string{"MessagePaneInput"})
		defer func() { slackc.Reset(); slackc.SetBridge(nil) }()
		pe.until("the composer's plugin root", 5*time.Second, func() bool { return fb.root("MessagePaneInput") != 0 })
		root := fb.root("MessagePaneInput")
		if err := slackc.Deliver(root, []byte("[]")); err != nil {
			t.Fatal(err)
		}
		pe.settle(200 * time.Millisecond)
		atBottom("the plugin's tree empty")
		if d := cv.compRect.Dy(); d < h0-2 || d > h0+2 {
			t.Errorf("the composer drawn without plugins is %dpx tall, %dpx before", d, h0)
		}
		if !logged(&vanish, "drew no message box") || !logged(&vanish, "MessagePaneInput: an empty tree") {
			t.Errorf("no guard line: %q", vanish)
		}
	})
	pe.settle(100 * time.Millisecond)
	atBottom("no plugin again")

	t.Run("a composer that lays out to nothing", func(t *testing.T) {
		cv.comp.Close()
		cv.comp = zeroComposer{}
		pe.frame()
		if _, ok := cv.comp.(composerBox); !ok {
			t.Fatalf("the composer is still a %T", cv.comp)
		}
		atBottom("after the zero-height frame")
		pe.settle(100 * time.Millisecond)
		atBottom("frames later")
		if !logged(&shell, "laid out to no height") || !logged(&shell, "putting a new one in its place") {
			t.Errorf("no shell line: %q", shell)
		}
	})
}

// passComposer patches the composer's pane components and changes nothing.
const passComposer = `(() => {
const TautPlugin = globalThis.TautPlugin
class PassComposer extends TautPlugin {
  static id = 'PassComposer'
  static pluginName = 'Pass composer (test)'
  static description = 'test: patches the composer panes and changes nothing'
  static authors = ['test']
  static defaultConfig = { enabled: true }
  start() {
    const R = globalThis.React
    for (const n of ['MessagePaneInput', 'InputContainer'])
      this.api.patchComponent(n, (Original) => (props) => R.createElement(Original, props))
  }
  stop() {}
}
return PassComposer
})()`

// Each place the shell draws a conversation's composer draws its plugin
// components in that list's slackc pane (layoutConvo through the list's
// PaneID and the composer's LayoutIn, both promoted through mount's
// adapters): a channel open in the main and the split view has a
// MessagePaneInput root in each, and a thread in the side pane and the
// split view an InputContainer root in each. Sharing one, a plugin's
// wrapped prepareAndSendMessage called back the composer drawn last, and
// a message sent from the other was lost (composer's
// TestComposersForOneThreadSendTheirOwn). Synthetic data only.
func TestComposersDrawInTheirListsPanes(t *testing.T) {
	fs, err := fakeslack.Start(benchSize)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	e := benchStart(t, fs)
	e.waitReady()
	e.until("Taut", 60*time.Second, func() bool { return e.a.Taut() != nil })
	tt := e.a.Taut()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	id, err := tt.Import(ctx, []byte(passComposer), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.SetEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	e.until("the composer panes patched", 20*time.Second, func() bool {
		return slackc.Patched("MessagePaneInput") && slackc.Patched("InputContainer")
	})
	ch := fakeslack.BenchChannelID
	root, _ := fs.PostQuiet(ch, e.c.Authors[0], "a thread for both panes")
	fs.PostReplyQuiet(ch, root, e.c.Authors[1], "its reply")

	panes := func(name, key string, want ...string) {
		t.Helper()
		slices.Sort(want)
		var got []string
		for dl := time.Now().Add(15 * time.Second); time.Now().Before(dl); time.Sleep(10 * time.Millisecond) {
			e.frame()
			if got = slackc.KeyedPanes(name, key); slices.Equal(got, want) {
				return
			}
		}
		t.Errorf("%s %s is drawn in panes %q; want one in each list's: %q", name, key, got, want)
	}
	e.openChannel(ch)
	e.a.OpenSplit("c/" + ch)
	panes("MessagePaneInput", ch+"/", ch, "split:"+ch)

	e.a.OpenThread(ch, root)
	e.a.OpenSplit("c/" + ch + "/t/" + root)
	panes("InputContainer", ch+"/"+root, ch+"/"+root, "split:"+ch+"/"+root)
}

// A closed emoji picker can be collected a few frames after it closes: the
// full index it holds (10 MB at Hack Club scale) goes 5 minutes after its
// last use only if nothing still reaches the picker. The popups stacking
// order (popups.ForgetDismissed) and Gio's router (patch 18: a frame's
// buffers no longer keep an earlier frame's tags) both did.
func TestClosedEmojiPickerReleased(t *testing.T) {
	e := newActShell(t)
	e.frames(2)
	e.a.OpenEmojiPicker(image.Pt(700, 700), func(string) {})
	e.frames(3)
	var w weak.Pointer[popups.EmojiPicker]
	var lo, hi uintptr // where it is, for reachPath (not a reference)
	for _, o := range e.a.overlays {
		if p, ok := o.(*popups.EmojiPicker); ok {
			w = weak.Make(p)
			lo = uintptr(unsafe.Pointer(p))
			hi = lo + unsafe.Sizeof(*p)
		}
	}
	if w.Value() == nil {
		t.Fatal("the emoji picker didn't open")
	}
	if !e.a.dismissTop() {
		t.Fatal("dismissTop closed nothing")
	}
	e.frames(3)
	runtime.GC()
	if w.Value() != nil {
		t.Error("a closed emoji picker is still reachable three frames after it closed")
		for _, r := range []struct {
			name string
			v    any
		}{{"App", e.a}, {"router", &e.rt}, {"ops", &e.ops}, {"core", e.ca}} {
			if path := reachPath(r.v, lo, hi, "EmojiPicker"); path != "" {
				t.Errorf("held by %s%s", r.name, path)
			}
		}
		buf := make([]byte, 1<<20)
		buf = buf[:runtime.Stack(buf, true)]
		for _, g := range strings.Split(string(buf), "\n\n") {
			if strings.Contains(g, "popups.") || strings.Contains(g, "EmojiPicker") {
				t.Logf("goroutine in popups:\n%s", g)
			}
		}
	}
}

// The same for a picker opened from a message's hover toolbar (Add
// reaction…), whose list then isn't laid out again: a notification click
// takes the window to another channel while the picker is up, and the
// picker closes there. The toolbar's popover hold (messages
// toolbar_hold.go) kept the picker until that list laid out again.
func TestClosedEmojiPickerReleasedFromToolbar(t *testing.T) {
	x := newTCEnv(t, "native")
	p := x.hoverBar(func() toolbarLister { return x.cv() }, x.root, barReact)
	x.handClick(p)
	x.until("the emoji picker", 8*time.Second, func() bool {
		return x.openOverlay(func(o Overlay) bool { _, ok := o.(*popups.EmojiPicker); return ok })
	})
	var w weak.Pointer[popups.EmojiPicker]
	var lo, hi uintptr
	for _, o := range x.a.overlays {
		if pk, ok := o.(*popups.EmojiPicker); ok {
			w = weak.Make(pk)
			lo = uintptr(unsafe.Pointer(pk))
			hi = lo + unsafe.Sizeof(*pk)
		}
	}
	if w.Value() == nil {
		t.Fatal("the emoji picker didn't open")
	}
	// another channel: the first one's list isn't laid out again
	other := ""
	for _, id := range x.fs.ChannelIDs() {
		if id != x.ch {
			other = id
			break
		}
	}
	x.a.Navigate("c/" + other)
	x.settle(200 * time.Millisecond)
	if !x.a.dismissTop() {
		t.Fatal("dismissTop closed nothing")
	}
	for i := 0; i < 3; i++ {
		x.frame()
	}
	runtime.GC()
	if w.Value() != nil {
		t.Error("a closed emoji picker opened from the hover toolbar is still reachable three frames after it closed, its channel's list no longer laid out")
		if path := reachPath(x.a, lo, hi, "EmojiPicker"); path != "" {
			t.Errorf("held by App%s", path)
		}
	}
}

// rzPress presses the primary button at p (window px) and lays out a frame.
func (e *perfEnv) rzPress(p image.Point) {
	pt := f32.Pt(float32(p.X), float32(p.Y))
	e.r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt},
	)
	e.frame()
}

// rzMove moves the pointer to p with the button held, in one event (a
// jerk: the pointer leaves the handle at once), and lays out one frame.
func (e *perfEnv) rzMove(p image.Point) {
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(float32(p.X), float32(p.Y))})
	e.frame()
}

// rzRelease lets go at p (outside the window is fine) and lays out a frame.
func (e *perfEnv) rzRelease(p image.Point) {
	e.r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(float32(p.X), float32(p.Y))})
	e.frame()
}

// Karim, 2026-11-12 (Windows): dragging the sidebar "is not instant", and
// "if I just do a quick jerk to the side … I am no longer selecting it,
// even though I have held down my mouse button". BaseResizer follows
// mousemove on the document until mouseup: every resizer here grabs the
// pointer on press, keeps following it however far and fast it goes
// (outside the window too), draws the new width in the frame the move
// arrives in, and stops at a release outside the window.
func testResizersHoldThePointer(t *testing.T) {
	e, _ := previewEnv(t)
	e.frame()
	a := e.a
	rail := int(theme.RailW)

	t.Run("sidebar", func(t *testing.T) {
		s := &a.sidebar
		w0 := s.width
		y := a.primaryOrigin.Y + 200
		edge := rail + w0
		drawn := func(want int, what string) {
			t.Helper()
			if s.width != want || a.primaryOrigin.X != rail+want {
				t.Errorf("%s: width %d, drawn edge at %d; want %d drawn at %d in the same frame", what, s.width, a.primaryOrigin.X, want, rail+want)
			}
		}
		e.rzPress(image.Pt(edge, y))
		if !s.rz.dragging() {
			t.Fatal("the press on the handle didn't start a drag")
		}
		e.rzMove(image.Pt(edge+40, y)) // past the ±15px snap to the default
		drawn(w0+40, "40px right")
		e.rzMove(image.Pt(edge-100, y+300)) // into the messages, down the window
		drawn(w0-100, "a jerk 100px left")
		e.rzMove(image.Pt(edge+60, y-150))
		drawn(w0+60, "back 160px right")
		e.rzMove(image.Pt(-400, y)) // out of the window
		drawn(sbWidthMin, "out of the window on the left")
		e.rzMove(image.Pt(e.size.X+400, y))
		drawn(sbWidthMax, "out of the window on the right")
		e.rzRelease(image.Pt(e.size.X+400, y+50))
		if s.rz.dragging() || s.mode != "manual" || s.intent != sbWidthMax {
			t.Errorf("released outside the window: dragging %v, %d %q; want a manual %d", s.rz.dragging(), s.intent, s.mode, sbWidthMax)
		}
		e.movePtr(image.Pt(rail+250, y)) // no button: nothing follows
		drawn(sbWidthMax, "a move after the release")
		s.intent, s.mode = 0, "auto"
		s.rz.click = gesture.ClickRun{}
		e.frame()
	})

	t.Run("secondary", func(t *testing.T) {
		ch, _ := splitChannels(t, e)
		e.openChannel(ch)
		a.openHelpPane() // a full-height pane (channel details is a modal here)
		e.settle(200 * time.Millisecond)
		s := &a.secondary
		if !s.open() || s.drawnW == 0 {
			t.Fatal("no Help pane")
		}
		panel := e.size.X - int(theme.PanelInset) - a.primaryOrigin.X
		edge := func() int { return a.secondaryOrigin.X - 1 } // the pane's left edge, window px
		w0 := s.drawnW
		y := a.primaryOrigin.Y + 300
		drawn := func(want int, what string) {
			t.Helper()
			if s.drawnW != want || edge() != a.primaryOrigin.X+panel-want {
				t.Errorf("%s: pane %dpx, edge at %d; want %d drawn at %d in the same frame", what, s.drawnW, edge(), want, a.primaryOrigin.X+panel-want)
			}
		}
		x := edge()
		e.rzPress(image.Pt(x, y))
		e.rzMove(image.Pt(x-40, y))
		drawn(w0+40, "40px left")
		e.rzMove(image.Pt(x+90, y-200)) // a jerk into the pane
		drawn(w0-90, "a jerk 90px right")
		e.rzMove(image.Pt(-300, y)) // past the sidebar, out of the window
		drawn(panel-300, "out of the window on the left (the primary keeps 300)")
		e.rzMove(image.Pt(x+30, e.size.Y+300)) // below the window
		drawn(w0-30, "below the window")
		e.rzRelease(image.Pt(x+30, e.size.Y+300))
		if s.rz.dragging() {
			t.Error("still dragging after a release below the window")
		}
		e.movePtr(image.Pt(x-200, y))
		drawn(w0-30, "a move after the release")
		a.CloseSecondary()
		e.frame()
	})

	t.Run("split", func(t *testing.T) {
		chA, chB := splitChannels(t, e)
		e.openChannel(chA)
		a.OpenSplit("c/" + chB)
		e.settle(300 * time.Millisecond)
		s := &a.split
		right := e.size.X - int(theme.PanelInset)
		w0 := s.col.Dx()
		y := s.card.Min.Y + s.card.Dy()/2
		drawn := func(want int, what string) {
			t.Helper()
			if s.col.Dx() != want || s.col.Min.X != right-want {
				t.Errorf("%s: column %dpx at %d; want %d at %d in the same frame", what, s.col.Dx(), s.col.Min.X, want, right-want)
			}
		}
		x := s.card.Min.X
		e.rzPress(image.Pt(x, y))
		e.rzMove(image.Pt(x-60, y))
		drawn(w0+60, "60px left")
		e.rzMove(image.Pt(x+250, y+200)) // a jerk deep into the card
		drawn(splitMinW, "a jerk 250px right (Slack's 300 minimum)")
		e.rzMove(image.Pt(x-120, -200)) // above the window
		drawn(w0+120, "above the window")
		e.rzRelease(image.Pt(e.size.X+300, -200))
		if s.rz.dragging() || s.mode != "manual" {
			t.Errorf("released outside the window: dragging %v, mode %q", s.rz.dragging(), s.mode)
		}
		e.movePtr(image.Pt(x+100, y))
		drawn(w0+120, "a move after the release")
	})
}

// A double click on a column edge resets its width (BaseResizer's
// onReset, Chromium's dblclick), and a drag ends the click run: taking the
// edge again right after dragging it starts a new drag, however slow the
// platform's double-click time. In Chromium a double click can't follow a
// drag (Windows ends the run when the pointer leaves its box, Linux and
// AppKit count a press only near the last one), so Clack's handles count
// presses with gesture.ClickRun, the rule gesture.Click counts by, and end
// the run on a drag past its slop (Gio patch 48).
func TestResizerDragEndsDoubleClick(t *testing.T) {
	e, _ := previewEnv(t)
	e.frame()
	a := e.a
	s := &a.sidebar
	rail := int(theme.RailW)
	y := a.primaryOrigin.Y + 200
	w0 := s.width

	// a drag 100px right in one move, let go
	edge := rail + w0
	e.rzPress(image.Pt(edge, y))
	e.rzMove(image.Pt(edge+100, y))
	e.rzRelease(image.Pt(edge+100, y))
	if s.width != w0+100 || s.mode != "manual" {
		t.Fatalf("dragged 100px right: %d (%q), want %d manual", s.width, s.mode, w0+100)
	}

	// at once, the edge where it is now: a new drag, not a double click
	at := rail + s.width
	e.rzPress(image.Pt(at, y))
	if !s.rz.dragging() {
		t.Fatalf("the press right after a drag was a double click: the edge reset to %d (%q), no drag", s.width, s.mode)
	}
	e.rzMove(image.Pt(at-40, y))
	e.rzRelease(image.Pt(at-40, y))
	if s.width != w0+60 || s.mode != "manual" {
		t.Errorf("the second drag, 40px back: %d (%q), want %d manual", s.width, s.mode, w0+60)
	}

	// a double click where it stands still resets it
	at = rail + s.width
	for range 2 {
		e.rzPress(image.Pt(at, y))
		e.rzRelease(image.Pt(at, y))
	}
	e.frame()
	if s.width != w0 || s.mode != "auto" {
		t.Errorf("double click: %d (%q), want %d auto", s.width, s.mode, w0)
	}
}
