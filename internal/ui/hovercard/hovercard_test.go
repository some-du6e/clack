package hovercard

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
)

func TestCardPopover(t *testing.T) {
	t.Run("ShowNeedsNoTrigger", testShowNeedsNoTrigger)
	t.Run("CanvasCardFollows", testCanvasCardFollows)
	t.Run("StickySideLastsWhileMounted", testStickySideLastsWhileMounted)
	t.Run("CanvasCardFollowsLayout", testCanvasCardFollowsLayout)
	t.Run("CanvasCardTakesWheel", testCanvasCardTakesWheel)
	t.Run("CanvasCardWheelLatch", testCanvasCardWheelLatch)
	t.Run("ShowDelay", testShowDelay)
	t.Run("LeaveBeforeDelayCancels", testLeaveBeforeDelayCancels)
	t.Run("HideGrace", testHideGrace)
	t.Run("PointerOnCardKeepsItOpen", testPointerOnCardKeepsItOpen)
	t.Run("BackOnTriggerCancelsHide", testBackOnTriggerCancelsHide)
	t.Run("SwitchTriggers", testSwitchTriggers)
	t.Run("BlockedAndHold", testBlockedAndHold)
	t.Run("PressClosesUntilLeft", testPressClosesUntilLeft)
	t.Run("FrameDeadlines", testFrameDeadlines)
	t.Run("Place", testPlace)
	t.Run("PlaceTop", testPlaceTop)
	t.Run("ChannelTrigger", testChannelTrigger)
	t.Run("TextyChannelTrigger", testTextyChannelTrigger)
	t.Run("LeavingTheCardCloses", testLeavingTheCardCloses)
}

// trigEnv lays a Trigger out at off (or not at all) over a window-wide
// background handler, as the ui root's tracker is, so the router keeps
// the mouse wherever it rests.
type trigEnv struct {
	t    *testing.T
	r    input.Router
	c    *Controller
	tr   Trigger
	ptr  image.Point
	off  image.Point
	size image.Point
	show bool // lay the trigger out this frame
	now  time.Time
	ops  op.Ops
	bg   int
}

func newTrigEnv(t *testing.T) *trigEnv {
	e := &trigEnv{t: t, c: &Controller{}, off: image.Pt(200, 300), size: image.Pt(80, 22), show: true, now: t0}
	SetDefault(e.c)
	t.Cleanup(func() { SetDefault(nil) })
	e.c.Pointer = func() image.Point { return e.ptr }
	return e
}

func (e *trigEnv) frame() {
	e.ops.Reset()
	gtx := layout.Context{Ops: &e.ops, Now: e.now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(1000, 800)), Source: e.r.Source()}
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: &e.bg, Kinds: pointer.Move | pointer.Enter | pointer.Leave}); !ok {
			break
		}
	}
	bg := clip.Rect{Max: image.Pt(1000, 800)}.Push(gtx.Ops)
	event.Op(gtx.Ops, &e.bg)
	bg.Pop()
	if e.show {
		st := op.Offset(e.off).Push(gtx.Ops)
		e.tr.Layout(gtx, "U42", e.size)
		st.Pop()
	}
	e.c.Frame(e.now, false, false)
	e.r.Frame(&e.ops)
}

func (e *trigEnv) move(p image.Point) {
	e.ptr = p
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(p.X), float32(p.Y))})
	e.frame()
}

func (e *trigEnv) wait(d time.Duration) {
	e.now = e.now.Add(d)
	e.frame()
}

func (e *trigEnv) rect() image.Rectangle { return image.Rectangle{Min: e.off, Max: e.off.Add(e.size)} }

// A trigger that isn't laid out for a frame never hears the Leave Gio
// owed it (Router.Frame drops the handler). Drawn again with the pointer
// elsewhere it must not report. Trigger also clears on the Cancel Gio
// gives the new handler, so this guards Missed rather than catching the
// old bug; richview's TestBodyMissedFrameForgetsHover is the body that
// opened Karim's card over the Activity filter chips.
func TestTriggerMissedFrameForgetsHover(t *testing.T) {
	e := newTrigEnv(t)
	e.frame()
	e.move(image.Pt(230, 310))
	if !e.tr.Hovered() {
		t.Fatal("trigger not hovered")
	}
	e.show = false // another tab: the row isn't drawn
	e.wait(10 * time.Millisecond)
	e.move(image.Pt(40, 150)) // the pointer goes to the filter chips
	e.wait(10 * time.Millisecond)
	e.show = true // back: the row is drawn again, away from the pointer
	e.wait(10 * time.Millisecond)
	if e.tr.Hovered() {
		t.Error("the trigger still thinks the pointer is on it")
	}
	e.wait(ShowDelay + 10*time.Millisecond)
	if req, _, open := e.c.Open(); open {
		t.Fatalf("a card opened with the pointer at %v, nowhere near the trigger %v: anchor %v", e.ptr, e.rect(), req.Anchor)
	}
	if p, ok := e.c.Pending(); ok {
		t.Fatalf("a card is pending: %+v", p)
	}
}

// The layout moving a trigger under a resting pointer: the probe's Leave
// gives the trigger the pointer's position in its coordinates now, so
// the card opens over where the trigger is (HoverCardTrigger measures it
// when the delay ends), not where it was when the pointer last moved.
func TestTriggerMovedUnderRestingPointer(t *testing.T) {
	e := newTrigEnv(t)
	e.frame()
	e.move(image.Pt(230, 310))
	e.wait(100 * time.Millisecond)
	e.off = e.off.Add(image.Pt(-20, 6)) // a re-layout: still under the pointer
	e.wait(10 * time.Millisecond)
	e.wait(10 * time.Millisecond)
	e.wait(ShowDelay)
	req, _, open := e.c.Open()
	if !open {
		t.Fatal("no card with the pointer resting on the trigger")
	}
	if req.Anchor != e.rect() {
		t.Errorf("anchor %v, want the trigger where it is now %v", req.Anchor, e.rect())
	}
	// moved out from under the pointer: its mouseleave, the 250ms close
	e.off = image.Pt(500, 500)
	e.wait(10 * time.Millisecond) // laid out away: Gio's hit test owes it a Leave
	e.wait(10 * time.Millisecond) // the Leave: the 250ms close starts
	if _, _, open := e.c.Open(); !open {
		t.Error("closed without the 250ms grace")
	}
	e.wait(HideDelay + 10*time.Millisecond)
	if _, _, open := e.c.Open(); open {
		t.Error("the card stayed open after the trigger moved out from under the pointer")
	}
}

// A trigger that unmounts takes its card down at once (the card is its
// child in Slack's React tree), not after the 250ms close.
func TestTriggerUnmountClosesAtOnce(t *testing.T) {
	e := newTrigEnv(t)
	e.frame()
	e.move(image.Pt(230, 310))
	e.wait(ShowDelay + 10*time.Millisecond)
	if _, _, open := e.c.Open(); !open {
		t.Fatal("no card")
	}
	e.wait(10 * time.Millisecond) // a frame with the card open: the trigger says it's there
	e.show = false
	e.wait(10 * time.Millisecond)
	if _, _, open := e.c.Open(); open {
		t.Error("the card outlived its trigger's unmount")
	}
	// mounted again under the pointer: the full delay again
	e.show = true
	e.wait(10 * time.Millisecond)
	e.wait(10 * time.Millisecond)
	if _, _, open := e.c.Open(); open {
		t.Error("the card came back without the show delay")
	}
	e.wait(ShowDelay + 10*time.Millisecond)
	if _, _, open := e.c.Open(); !open {
		t.Error("no card after the show delay over the remounted trigger")
	}
}

// Show's cards (tests and shots) have no trigger: they never count as
// unmounted.
func testShowNeedsNoTrigger(t *testing.T) {
	c := &Controller{}
	c.Show(Request{Key: "shot", UserID: "U1"}, t0)
	c.overCard = true
	c.Frame(t0.Add(time.Millisecond), false, false)
	c.Frame(t0.Add(2*time.Millisecond), false, false)
	if _, _, open := c.Open(); !open {
		t.Error("a shown card closed with no trigger reporting")
	}
}

// Popover keeps the card where it placed it: a window resize or the
// trigger moving doesn't move it; a new size (its content's
// ResizeObserver) places it again, from the side it's on (sticky).
func TestKeep(t *testing.T) {
	var k Keep
	anchor := image.Rect(400, 300, 460, 320)
	sz := image.Pt(340, 200)
	p := k.PlaceTop(anchor, sz, image.Pt(1440, 900), 12, 16, 10)
	if want := image.Pt(260, 88); p != want {
		t.Fatalf("placed at %v, want %v", p, want)
	}
	if q := k.PlaceTop(image.Rect(10, 600, 50, 620), sz, image.Pt(500, 400), 12, 16, 10); q != p {
		t.Errorf("a resize and a moved trigger moved the card to %v", q)
	}
	if q := k.PlaceTop(anchor, image.Pt(340, 220), image.Pt(1440, 900), 12, 16, 10); q != image.Pt(260, 68) {
		t.Errorf("a new size placed it at %v, want (260,68)", q)
	}
	// flipped below a trigger near the top; a smaller card stays below
	// (Slack starts from the opposite side), Place alone would go above
	var f Keep
	top := image.Rect(400, 150, 460, 170)
	if q := f.PlaceTop(top, sz, image.Pt(1440, 900), 12, 16, 10); q.Y != 182 {
		t.Fatalf("near the top: %v, want below at y 182", q)
	}
	if q := f.PlaceTop(top, image.Pt(340, 100), image.Pt(1440, 900), 12, 16, 10); q.Y != 182 {
		t.Errorf("the smaller card went to %v, want it to stay below (stickyPosition)", q)
	}
	if q := PlaceTop(top, image.Pt(340, 100), image.Pt(1440, 900), 12, 16, 10); q.Y != 38 {
		t.Errorf("PlaceTop from scratch: %v, want above at 38", q)
	}
}

// A canvas mention's card follows its mention while it reports (Quip's
// positioners); a message's stays where it opened.
func testCanvasCardFollows(t *testing.T) {
	c := &Controller{}
	r1, r2 := image.Rect(100, 300, 160, 320), image.Rect(100, 260, 160, 280)
	rep := func(key any, r image.Rectangle, canvas bool) {
		if canvas {
			c.ReportCanvasChannel(key, "C1", r, f32.Point{})
		} else {
			c.ReportChannel(key, "C1", r, f32.Point{})
		}
	}
	for _, canvas := range []bool{true, false} {
		*c = Controller{}
		rep("k", r1, canvas)
		c.Frame(t0, false, false)
		rep("k", r1, canvas)
		c.Frame(t0.Add(time.Second), false, false)
		rep("k", r2, canvas)
		c.Frame(t0.Add(time.Second+10*time.Millisecond), false, false)
		req, _, open := c.Open()
		if !open {
			t.Fatalf("canvas %v: no card", canvas)
		}
		want := r1
		if canvas {
			want = r2
		}
		if req.Anchor != want {
			t.Errorf("canvas %v: anchor %v, want %v", canvas, req.Anchor, want)
		}
	}
}

// queue sends a Move to p without a frame.
func (e *trigEnv) queue(p image.Point) {
	e.ptr = p
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(p.X), float32(p.Y))})
}

// Two Moves over the trigger between frames: the probe hears only the
// first, the trigger both. Its position is the second's, so the anchor
// is the trigger's box (23c6d543 kept the first: the anchor was off by
// the second Move).
func TestTriggerTwoMovesBetweenFrames(t *testing.T) {
	e := newTrigEnv(t)
	e.frame()
	e.move(image.Pt(230, 310))
	e.queue(image.Pt(240, 312))
	e.queue(image.Pt(262, 317))
	e.wait(10 * time.Millisecond)
	e.wait(ShowDelay + 10*time.Millisecond)
	req, _, open := e.c.Open()
	if !open {
		t.Fatal("no card with the pointer resting on the trigger")
	}
	if req.Anchor != e.rect() {
		t.Errorf("anchor %v, want the trigger %v", req.Anchor, e.rect())
	}
}

// A layout move, then a Move, read in one frame: the Move wins.
func TestTriggerMoveAfterLayoutMoveWins(t *testing.T) {
	e := newTrigEnv(t)
	e.frame()
	e.move(image.Pt(230, 310))
	e.off = e.off.Add(image.Pt(-10, 4)) // still under the pointer
	e.wait(10 * time.Millisecond)
	e.queue(image.Pt(250, 318))
	e.wait(10 * time.Millisecond)
	e.wait(ShowDelay + 10*time.Millisecond)
	req, _, open := e.c.Open()
	if !open {
		t.Fatal("no card with the pointer resting on the trigger")
	}
	if req.Anchor != e.rect() {
		t.Errorf("anchor %v, want the trigger %v", req.Anchor, e.rect())
	}
}

// place is what the ui root does with an open card: placed through a
// Keep that starts from the trigger's side, then the side handed back.
func (e *trigEnv) place(k *Keep) image.Point {
	req, _, _ := e.c.Open()
	k.Start(req.Opposite)
	p := k.PlaceTop(req.Anchor, image.Pt(340, 200), image.Pt(1000, 800), OffsetY, AllowanceX, AllowanceY)
	e.c.SetPlaced(k.Opp())
	return p
}

// Slack's Popover is the trigger's child: its usingOppositePosition lasts
// while the trigger is mounted, open or closed, so a card flipped below
// its trigger starts below the next time (stickyPosition), even where it
// would fit above. A trigger that unmounts comes back with a new Popover.
func testStickySideLastsWhileMounted(t *testing.T) {
	e := newTrigEnv(t)
	e.off = image.Pt(200, 60) // no room above
	e.frame()
	open := func() {
		t.Helper()
		e.move(e.off.Add(image.Pt(30, 10)))
		e.wait(ShowDelay + 10*time.Millisecond)
		if _, _, ok := e.c.Open(); !ok {
			t.Fatal("no card")
		}
	}
	leave := func() {
		e.move(image.Pt(900, 700))
		e.wait(10 * time.Millisecond)
		e.wait(HideDelay + 10*time.Millisecond)
		if _, _, ok := e.c.Open(); ok {
			t.Fatal("the card didn't close")
		}
	}
	open()
	var k1 Keep
	if p := e.place(&k1); p.Y != e.rect().Max.Y+OffsetY {
		t.Fatalf("near the top: placed at %v, want below the trigger %v", p, e.rect())
	}
	e.wait(10 * time.Millisecond) // the trigger keeps the side
	leave()
	e.off = image.Pt(200, 400) // room above now
	e.wait(10 * time.Millisecond)
	open()
	if req, _, _ := e.c.Open(); !req.Opposite {
		t.Error("the reopened card doesn't start from the side its Popover was left on")
	}
	var k2 Keep
	if p := e.place(&k2); p.Y != e.rect().Max.Y+OffsetY {
		t.Errorf("reopened at %v, want below the trigger %v (stickyPosition: below fits)", p, e.rect())
	}
	e.wait(10 * time.Millisecond)
	leave()
	e.show = false // unmounted: a new Popover
	e.wait(10 * time.Millisecond)
	e.show = true
	e.wait(10 * time.Millisecond)
	open()
	if req, _, _ := e.c.Open(); req.Opposite {
		t.Error("a remounted trigger's card starts from the opposite side")
	}
}

// With the pointer resting on the card, a canvas card follows its
// mention as the mention's layout puts it (Follow): a collaborator's
// block inserted above moves it with no pointer event. A report (the
// pointer back on the mention) wins; another trigger's Follow, and a
// message card's, move nothing.
func testCanvasCardFollowsLayout(t *testing.T) {
	r1, r2, r3 := image.Rect(100, 300, 160, 320), image.Rect(100, 340, 160, 360), image.Rect(100, 380, 160, 400)
	for _, canvas := range []bool{true, false} {
		c := &Controller{}
		now := t0
		rep := func(r image.Rectangle) {
			if canvas {
				c.ReportCanvasChannel("k", "C1", r, f32.Point{})
			} else {
				c.ReportChannel("k", "C1", r, f32.Point{})
			}
		}
		frame := func() {
			c.Mounted("k")
			c.Frame(now, false, false)
			now = now.Add(10 * time.Millisecond)
		}
		rep(r1)
		frame()
		now = now.Add(time.Second)
		rep(r1)
		frame()
		if _, _, open := c.Open(); !open {
			t.Fatalf("canvas %v: no card", canvas)
		}
		if c.Follows("k") != canvas {
			t.Errorf("canvas %v: Follows %v", canvas, c.Follows("k"))
		}
		c.overCard = true // the pointer rests on the card: no reports
		c.Follow("k", r2)
		c.Follow("other", r3)
		frame()
		req, _, open := c.Open()
		if !open {
			t.Fatalf("canvas %v: the card closed with the pointer on it", canvas)
		}
		want := r1
		if canvas {
			want = r2
		}
		if req.Anchor != want {
			t.Errorf("canvas %v: anchor %v after the mention moved to %v, want %v", canvas, req.Anchor, r2, want)
		}
		// no Follow this frame: the card stays where it was told last
		frame()
		if req, _, _ := c.Open(); req.Anchor != want {
			t.Errorf("canvas %v: anchor %v with no Follow, want %v", canvas, req.Anchor, want)
		}
		// the pointer back on the mention: its report wins
		c.overCard = false
		rep(r3)
		c.Follow("k", r2)
		frame()
		if req, _, _ := c.Open(); canvas && req.Anchor != r3 {
			t.Errorf("canvas: anchor %v with a report at %v and a Follow at %v, want the report", req.Anchor, r3, r2)
		}
	}
}

// A canvas card takes the wheel (Quip's bubble is outside the canvas's
// scroller); a message card's area passes it to the list under it.
func testCanvasCardTakesWheel(t *testing.T) {
	for _, canvas := range []bool{true, false} {
		var r input.Router
		var ops op.Ops
		var list int
		c := &Controller{}
		card := image.Rect(100, 100, 422, 260)
		c.Show(Request{Key: "k", ChannelID: "C1", Canvas: canvas}, t0)
		scrolled := 0
		frame := func() {
			ops.Reset()
			gtx := layout.Context{Ops: &ops, Now: t0, Constraints: layout.Exact(image.Pt(1000, 800)), Source: r.Source()}
			for {
				e, ok := gtx.Event(pointer.Filter{Target: &list, Kinds: pointer.Scroll, ScrollY: pointer.ScrollRange{Min: -1000, Max: 1000}})
				if !ok {
					break
				}
				if pe, ok := e.(pointer.Event); ok && pe.Kind == pointer.Scroll {
					scrolled++
				}
			}
			bg := clip.Rect{Max: image.Pt(1000, 800)}.Push(gtx.Ops)
			event.Op(gtx.Ops, &list)
			bg.Pop()
			c.CardArea(gtx, card)
			r.Frame(&ops)
		}
		frame()
		frame()
		at := f32.Pt(200, 180)
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: at},
			pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: at, Scroll: f32.Pt(0, 120)})
		frame()
		frame()
		if canvas && scrolled != 0 {
			t.Errorf("a wheel on the canvas card scrolled the list under it (%d events)", scrolled)
		}
		if !canvas && scrolled == 0 {
			t.Error("a wheel on a message card didn't reach the list under it")
		}
	}
}

// A wheel gesture that began off the card (on its mention) stays on the
// list under it when the card, following the mention, slides under the
// pointer: Chromium latches a gesture to the scroller it began on. Once
// it has ended (500ms without an event), a gesture that begins on the
// card is the card's.
func testCanvasCardWheelLatch(t *testing.T) {
	var r input.Router
	var ops op.Ops
	var list int
	c := &Controller{}
	c.Show(Request{Key: "k", ChannelID: "C1", Canvas: true}, t0)
	now := t0
	card := image.Rect(100, 100, 422, 180) // flush under a mention at y 80-100
	scrolled := 0
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Now: now, Constraints: layout.Exact(image.Pt(1000, 800)), Source: r.Source()}
		for {
			e, ok := gtx.Event(pointer.Filter{Target: &list, Kinds: pointer.Scroll, ScrollY: pointer.ScrollRange{Min: -1000, Max: 1000}})
			if !ok {
				break
			}
			if pe, ok := e.(pointer.Event); ok && pe.Kind == pointer.Scroll {
				scrolled++
			}
		}
		bg := clip.Rect{Max: image.Pt(1000, 800)}.Push(gtx.Ops)
		event.Op(gtx.Ops, &list)
		bg.Pop()
		c.CardArea(gtx, card)
		r.Frame(&ops)
		now = now.Add(16 * time.Millisecond)
	}
	at := f32.Pt(200, 95) // on the mention
	wheel := func() {
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: at},
			pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: at, Scroll: f32.Pt(0, 4)})
		frame()
	}
	frame()
	frame()
	wheel()
	if scrolled != 1 {
		t.Fatalf("a wheel on the mention reached the list %d times, want 1", scrolled)
	}
	card = card.Sub(image.Pt(0, 10)) // the canvas scrolled: the card follows its mention under the pointer
	frame()
	wheel()
	wheel()
	if scrolled != 3 {
		t.Errorf("the gesture that began on the mention reached the list %d times of 3 once the card slid under the pointer", scrolled)
	}
	now = now.Add(600 * time.Millisecond) // the gesture ends
	frame()
	wheel()
	if scrolled != 3 {
		t.Errorf("a gesture that began on the card reached the list under it (%d)", scrolled)
	}
}

// layoutAsking is a sender's trigger as messages and search lay it out:
// bot(ask) works out the bot, ask true when the pointer is on the trigger
// (ask_timing_test.go).
func layoutAsking(t *Trigger, gtx layout.Context, user string, bot func(ask bool) string, size image.Point) {
	t.LayoutBotFn(gtx, user, func() string { return bot(true) }, size)
}

// A sender's trigger asks for its bot in the frame the pointer comes onto
// it (review of thread-header-hover-4): the row worked the bot out before
// the trigger read that frame's pointer events, so a pointer that came on
// in one move and rested asked only once the card opened, and the card
// always opened on the stand-in bot.

func TestTriggerAsksTheFramePointerArrives(t *testing.T) {
	c := &Controller{}
	prev := current
	current = c
	t.Cleanup(func() { current = prev })
	var tr Trigger
	var rt input.Router
	ops := new(op.Ops)
	asked := 0
	bot := func(ask bool) string {
		if ask {
			asked++
		}
		return "B0BOT00001"
	}
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(200, 100)), Now: time.Now(), Source: rt.Source()}
		layoutAsking(&tr, gtx, "U0BOT00001", bot, image.Pt(100, 20))
		rt.Frame(ops)
	}
	frame()
	if asked != 0 {
		t.Fatalf("asked %d times with the pointer elsewhere", asked)
	}
	rt.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(10, 10), Time: time.Second})
	frame()
	if asked == 0 {
		t.Error("the frame the pointer came onto the trigger asked nothing; a sender asks while its trigger is in use, from that frame")
	}
}

var t0 = time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)

// clock drives a controller with reports at given times.
type clock struct {
	t   *testing.T
	c   *Controller
	now time.Time
}

func newClock(t *testing.T) *clock { return &clock{t: t, c: &Controller{}} }

// at runs a frame d after t0, hovering key (nil: nothing), and checks
// whether a card is open.
func (k *clock) at(d time.Duration, key any, open bool) {
	k.t.Helper()
	k.now = t0.Add(d)
	if key != nil {
		k.c.Report(key, "U1", image.Rect(100, 300, 160, 320), f32.Point{})
	}
	k.c.Frame(k.now, false, false)
	if _, _, got := k.c.Open(); got != open {
		k.t.Fatalf("at %v (hovering %v): open = %v, want %v", d, key, got, open)
	}
}

func testShowDelay(t *testing.T) {
	k := newClock(t)
	a := "a"
	k.at(0, a, false)
	k.at(349*time.Millisecond, a, false)
	k.at(350*time.Millisecond, a, true)
	req, _, _ := k.c.Open()
	if req.UserID != "U1" || req.Anchor != image.Rect(100, 300, 160, 320) {
		t.Errorf("opened %+v", req)
	}
}

func testLeaveBeforeDelayCancels(t *testing.T) {
	k := newClock(t)
	k.at(0, "a", false)
	k.at(200*time.Millisecond, nil, false)
	k.at(400*time.Millisecond, nil, false)
	// coming back restarts the full delay
	k.at(500*time.Millisecond, "a", false)
	k.at(849*time.Millisecond, "a", false)
	k.at(850*time.Millisecond, "a", true)
}

func testHideGrace(t *testing.T) {
	k := newClock(t)
	k.at(0, "a", false)
	k.at(350*time.Millisecond, "a", true)
	k.at(1000*time.Millisecond, nil, true) // left: closes 250ms later
	k.at(1249*time.Millisecond, nil, true)
	k.at(1250*time.Millisecond, nil, false)
}

func testPointerOnCardKeepsItOpen(t *testing.T) {
	k := newClock(t)
	k.at(0, "a", false)
	k.at(350*time.Millisecond, "a", true)
	k.at(400*time.Millisecond, nil, true) // crossing the 12px gap
	k.c.overCard = true                   // reached the card within 250ms
	k.at(600*time.Millisecond, nil, true)
	k.at(5*time.Second, nil, true)
	k.c.overCard = false // left the card
	k.at(6*time.Second, nil, true)
	k.at(6*time.Second+249*time.Millisecond, nil, true)
	k.at(6*time.Second+250*time.Millisecond, nil, false)
}

func testBackOnTriggerCancelsHide(t *testing.T) {
	k := newClock(t)
	k.at(0, "a", false)
	k.at(350*time.Millisecond, "a", true)
	k.at(400*time.Millisecond, nil, true)
	k.at(600*time.Millisecond, "a", true) // back within the grace
	k.at(2*time.Second, "a", true)
}

func testSwitchTriggers(t *testing.T) {
	k := newClock(t)
	k.at(0, "a", false)
	k.at(350*time.Millisecond, "a", true)
	k.at(1000*time.Millisecond, "b", true) // a closes at +250, b opens at +350
	k.at(1249*time.Millisecond, "b", true)
	k.at(1250*time.Millisecond, "b", false)
	k.at(1349*time.Millisecond, "b", false)
	k.at(1350*time.Millisecond, "b", true)
	if req, _, _ := k.c.Open(); req.Key != "b" {
		t.Errorf("open card is %v, want b", req.Key)
	}
}

func testBlockedAndHold(t *testing.T) {
	k := newClock(t)
	k.at(0, "a", false)
	k.at(350*time.Millisecond, "a", true)
	// the card's own menu: held open with the pointer away from both
	k.now = t0.Add(time.Second)
	k.c.Frame(k.now, true, true)
	k.c.Frame(k.now.Add(time.Second), true, true)
	if _, _, open := k.c.Open(); !open {
		t.Fatal("a held card closed")
	}
	// any other overlay: closed, and nothing opens under it
	k.c.Report("a", "U1", image.Rect(0, 0, 1, 1), f32.Point{})
	k.c.Frame(k.now.Add(2*time.Second), true, false)
	if _, _, open := k.c.Open(); open {
		t.Fatal("a card stayed open under a menu")
	}
	for i := 0; i < 5; i++ {
		k.c.Report("a", "U1", image.Rect(0, 0, 1, 1), f32.Point{})
		k.c.Frame(k.now.Add(3*time.Second+time.Duration(i)*200*time.Millisecond), true, false)
	}
	if _, _, open := k.c.Open(); open {
		t.Fatal("a card opened under a menu")
	}
}

func testPressClosesUntilLeft(t *testing.T) {
	k := newClock(t)
	k.at(0, "a", false)
	k.at(350*time.Millisecond, "a", true)
	k.c.Pressed("a")
	k.at(400*time.Millisecond, "a", false)
	k.at(2*time.Second, "a", false) // still resting on it: stays closed
	k.c.Left("a")
	k.at(3*time.Second, "a", false)
	k.at(3*time.Second+350*time.Millisecond, "a", true)
}

func testFrameDeadlines(t *testing.T) {
	c := &Controller{}
	c.Report("a", "U1", image.Rect(0, 0, 1, 1), f32.Point{})
	if next := c.Frame(t0, false, false); !next.Equal(t0.Add(ShowDelay)) {
		t.Errorf("next = %v, want the show deadline", next.Sub(t0))
	}
	c.Report("a", "U1", image.Rect(0, 0, 1, 1), f32.Point{})
	if next := c.Frame(t0.Add(ShowDelay), false, false); !next.Equal(t0.Add(ShowDelay + Fade)) {
		t.Errorf("next = %v, want the end of the fade", next.Sub(t0))
	}
	if o := c.Opacity(t0.Add(ShowDelay + Fade/2)); o < .45 || o > .55 {
		t.Errorf("opacity mid-fade = %v", o)
	}
	if next := c.Frame(t0.Add(time.Second), false, false); !next.Equal(t0.Add(time.Second + HideDelay)) {
		t.Errorf("next = %v, want the hide deadline", next.Sub(t0))
	}
}

// Place is Slack's Popover.keepInBounds for "top-left", offsetY -12,
// tryOppositePosition, allowances 16/10.
func testPlace(t *testing.T) {
	win := image.Pt(1000, 800)
	sz := image.Pt(340, 250)
	for _, tc := range []struct {
		name   string
		anchor image.Rectangle
		want   image.Point
	}{
		{"above", image.Rect(100, 400, 180, 422), image.Pt(100, 400-12-250)},
		{"flips below near the top", image.Rect(100, 120, 180, 142), image.Pt(100, 142+12)},
		{"exactly fits above", image.Rect(100, 272, 180, 294), image.Pt(100, 10)},
		{"one px short flips", image.Rect(100, 271, 180, 293), image.Pt(100, 293+12)},
		{"clamped right", image.Rect(900, 500, 960, 522), image.Pt(1000-16-340, 500-12-250)},
		{"clamped left", image.Rect(4, 500, 40, 522), image.Pt(16, 500-12-250)},
	} {
		if got := Place(tc.anchor, sz, win, 12, 16, 10); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	// neither side fits: stays clamped to the top allowance
	small := image.Pt(1000, 300)
	if got := Place(image.Rect(100, 120, 180, 142), sz, small, 12, 16, 10); got != image.Pt(100, 10) {
		t.Errorf("no room: %v, want clamped (100,10)", got)
	}
}

// A Trigger under a real router: the pointer resting on it opens the card
// at the trigger's window bounds after 350ms, and a press closes it.
func TestTriggerRouter(t *testing.T) {
	var r input.Router
	c := &Controller{}
	SetDefault(c)
	defer SetDefault(nil)
	ptr := image.Point{}
	c.Pointer = func() image.Point { return ptr }
	var tr Trigger
	off := image.Pt(200, 300) // the trigger's window position
	size := image.Pt(80, 22)
	ops := new(op.Ops)
	now := t0
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1000, 800)), Source: r.Source()}
		st := op.Offset(off).Push(ops)
		tr.Layout(gtx, "U42", size)
		st.Pop()
		c.Frame(now, false, false)
		r.Frame(ops)
	}
	frame()
	ptr = image.Pt(230, 310)
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(230, 310)})
	frame()
	if !tr.Hovered() {
		t.Fatal("trigger not hovered")
	}
	now = now.Add(349 * time.Millisecond)
	frame()
	if _, _, open := c.Open(); open {
		t.Fatal("opened before 350ms")
	}
	now = now.Add(time.Millisecond)
	frame()
	req, _, open := c.Open()
	if !open {
		t.Fatal("not open after 350ms")
	}
	if want := (image.Rectangle{Min: off, Max: off.Add(size)}); req.Anchor != want || req.UserID != "U42" {
		t.Errorf("anchor %v user %s, want %v U42", req.Anchor, req.UserID, want)
	}
	r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Position: f32.Pt(230, 310), Buttons: pointer.ButtonPrimary})
	frame()
	frame()
	if _, _, open := c.Open(); open {
		t.Fatal("a click on the trigger left the card open")
	}
	// moving off and back: the full delay again
	r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(230, 310)})
	ptr = image.Pt(600, 600)
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(600, 600)})
	frame()
	if tr.Hovered() {
		t.Fatal("still hovered after leaving")
	}
	ptr = image.Pt(210, 305)
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(210, 305)})
	now = now.Add(time.Second)
	frame()
	now = now.Add(350 * time.Millisecond)
	frame()
	if _, _, open := c.Open(); !open {
		t.Fatal("no card after coming back")
	}
}

// PlaceTop is keepInBounds for "top" (a link preview's hover card),
// measured live (2026-11-09): a 716x114 wrapper at (458,361) puts the
// 340x299 card at (646,50), centered, 12px above. With no room above it
// flips below; it stays 16px from the window's sides.
func testPlaceTop(t *testing.T) {
	win := image.Pt(1440, 900)
	wrap := image.Rect(458, 361, 458+716, 361+114)
	if p := PlaceTop(wrap, image.Pt(340, 299), win, 12, 16, 10); p != image.Pt(646, 50) {
		t.Errorf("above: %v, want (646,50)", p)
	}
	low := image.Rect(458, 100, 458+716, 214)
	if p := PlaceTop(low, image.Pt(340, 299), win, 12, 16, 10); p != image.Pt(646, 214+12) {
		t.Errorf("no room above: %v, want below at y %d", p, 214+12)
	}
	edge := image.Rect(0, 500, 100, 614)
	if p := PlaceTop(edge, image.Pt(340, 299), win, 12, 16, 10); p.X != 16 {
		t.Errorf("at the left edge: x %d, want 16", p.X)
	}
}

// A message's #channel is BaseMrkdwnChannel's HoverCardTrigger: the
// defaults (350ms open, 250ms close) and the card with buttons; moving
// from a person to a channel swaps the cards on their own timers.
func testChannelTrigger(t *testing.T) {
	c := &Controller{}
	r := image.Rect(100, 300, 160, 320)
	ch := func(d time.Duration) {
		c.ReportChannel("ch", "C1", r, f32.Point{})
		c.Frame(t0.Add(d), false, false)
	}
	ch(0)
	if _, _, open := c.Open(); open {
		t.Fatal("open without the delay")
	}
	if p, ok := c.Pending(); !ok || p.ChannelID != "C1" || !p.Buttons || p.Texty || p.UserID != "" {
		t.Fatalf("pending %+v", p)
	}
	ch(349 * time.Millisecond)
	if _, _, open := c.Open(); open {
		t.Fatal("open before 350ms")
	}
	ch(350 * time.Millisecond)
	req, _, open := c.Open()
	if !open || req.ChannelID != "C1" || !req.Buttons || req.Anchor != r {
		t.Fatalf("at 350ms: open %v %+v", open, req)
	}
	// onto a person: the channel's card closes 250ms later, the person's
	// opens 350ms after the move
	for _, d := range []time.Duration{400, 600, 649} {
		c.Report("u", "U1", r, f32.Point{})
		c.Frame(t0.Add(d*time.Millisecond), false, false)
	}
	if req, _, open := c.Open(); !open || req.ChannelID != "C1" {
		t.Fatalf("at 649ms: %v %+v, want the channel's card still", open, req)
	}
	c.Report("u", "U1", r, f32.Point{})
	c.Frame(t0.Add(650*time.Millisecond), false, false)
	if _, _, open := c.Open(); open {
		t.Fatal("the channel's card outlived its 250ms close")
	}
	c.Report("u", "U1", r, f32.Point{})
	c.Frame(t0.Add(750*time.Millisecond), false, false)
	if req, _, open := c.Open(); !open || req.UserID != "U1" || req.ChannelID != "" {
		t.Fatalf("at 750ms: %v %+v, want the person's card", open, req)
	}
}

// A composer slug's channel card is TextyTooltip's Popover: open at once,
// no buttons, closed 250ms after the pointer leaves.
func testTextyChannelTrigger(t *testing.T) {
	c := &Controller{}
	r := image.Rect(10, 10, 60, 30)
	c.ReportTextyChannel("slug", "C2", r, f32.Point{})
	c.Frame(t0, false, false)
	req, _, open := c.Open()
	if !open || req.ChannelID != "C2" || req.Buttons || !req.Texty {
		t.Fatalf("open %v %+v, want C2's card at once without buttons", open, req)
	}
	c.Frame(t0.Add(10*time.Millisecond), false, false)
	c.Frame(t0.Add(259*time.Millisecond), false, false)
	if _, _, open := c.Open(); !open {
		t.Fatal("closed before 250ms")
	}
	c.Frame(t0.Add(260*time.Millisecond), false, false)
	if _, _, open := c.Open(); open {
		t.Fatal("still open 250ms after leaving")
	}
	// a pressed slug stays quiet until left
	c.Pressed("slug")
	c.ReportTextyChannel("slug", "C2", r, f32.Point{})
	c.Frame(t0.Add(time.Second), false, false)
	if _, _, open := c.Open(); open {
		t.Fatal("a pressed trigger reopened")
	}
}

// Leaving the card for nothing starts the 250ms close in that frame, and
// asks for the frame that closes it: Frame runs before the frame's card
// events, so without it the card stayed open until the pointer moved
// again.
func testLeavingTheCardCloses(t *testing.T) {
	var r input.Router
	c := &Controller{}
	card := image.Rect(100, 100, 440, 300)
	ops := new(op.Ops)
	now := t0
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1000, 800)), Source: r.Source()}
		c.Frame(now, false, false)
		if _, _, open := c.Open(); open {
			c.CardArea(gtx, card)
		}
		r.Frame(ops)
	}
	c.Show(Request{Key: "k", ChannelID: "C1", Anchor: image.Rect(200, 320, 260, 340)}, now)
	frame()
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(200, 200)})
	now = now.Add(10 * time.Millisecond)
	frame()
	now = now.Add(time.Second)
	frame()
	if !c.OverCard() {
		t.Fatal("the pointer on the card isn't over it")
	}
	if _, _, open := c.Open(); !open {
		t.Fatal("closed with the pointer on the card")
	}
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(700, 600)})
	now = now.Add(10 * time.Millisecond)
	frame() // the Leave arrives after this frame's Frame
	left := now
	if _, _, open := c.Open(); !open {
		t.Fatal("closed at once")
	}
	if wake, ok := r.WakeupTime(); !ok || !wake.Equal(left.Add(HideDelay)) {
		t.Fatalf("wakeup %v %v, want the close at %v", wake, ok, left.Add(HideDelay))
	}
	now = left.Add(HideDelay)
	frame()
	if _, _, open := c.Open(); open {
		t.Fatal("still open 250ms after the pointer left the card")
	}
}

// The open card follows its trigger (review of thread-header-hover-3):
// when the bot a sender stands for changes while its card is open (the
// message's bot arrives from bots.info and takes over from the member's),
// Slack's ProfileHoverTrigger renders the card again with the new
// serviceId: the card is made again (a new generation) for the new bot.
func TestOpenCardFollowsItsTrigger(t *testing.T) {
	c := &Controller{}
	now := time.Now()
	key := new(int)
	c.Show(Request{Key: key, UserID: "U0BOT00001", BotID: "B0MEMBER01"}, now)
	_, gen, _ := c.Open()
	c.ReportBot(key, "U0BOT00001", "B0MESSAGE1", image.Rect(0, 0, 80, 20), f32.Pt(10, 10))
	c.Frame(now.Add(10*time.Millisecond), false, false)
	r, gen2, open := c.Open()
	if !open || r.BotID != "B0MESSAGE1" || gen2 == gen {
		t.Errorf("open %v with bot %q (generation %d, was %d); want the card made again for B0MESSAGE1", open, r.BotID, gen2, gen)
	}
	// the same names again: the card stays as it is
	c.ReportBot(key, "U0BOT00001", "B0MESSAGE1", image.Rect(0, 0, 80, 20), f32.Pt(10, 10))
	c.Frame(now.Add(20*time.Millisecond), false, false)
	if _, gen3, _ := c.Open(); gen3 != gen2 {
		t.Errorf("the same report made the card again (generation %d, was %d)", gen3, gen2)
	}
}
