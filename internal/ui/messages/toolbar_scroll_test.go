package messages

import (
	"context"
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

// The wheel over the message actions (toolbar_scroll.go). Slack's hover
// toolbar sits in the message row, inside the list's scroller, so the
// wheel over its buttons scrolls the message pane as it does over the row
// (Karim: "i cant seem to scroll when hovering over any of those icons").
// The same goes for the simplified layout's "Message actions" button.

const tWheelCh = "C0WHEELS1"

// wheelEnv is a channel of 40 messages, three times as tall as the
// 900×700 view, at its newest message, over a real input.Router. It
// returns the messages' ts, oldest first.
func wheelEnv(t *testing.T) (*ctxEnv, []string) {
	t.Helper()
	app, _ := newTestApp(t)
	app.S.PutConv(slack.Conversation{ID: tWheelCh, Name: "wheel", IsChannel: true, IsMember: true, NumMembers: 3})
	var msgs []slack.Message
	var tss []string
	for i := 0; i < 40; i++ {
		ts := fmt.Sprintf("%d.000100", 1700000100+i*60)
		tss = append(tss, ts)
		msgs = append(msgs, slack.Message{Type: "message", TS: ts, User: []string{"UALICE", "UBOB"}[i%2],
			Text: fmt.Sprintf("message %d of the channel the wheel scrolls", i)})
	}
	app.S.SetLatest(tWheelCh, msgs, false)
	e := &ctxEnv{t: t, h: &ctxHost{coreHost: coreHost{app: app, th: theme.New(false)}}, now: time.Now()}
	e.v = NewChannelView(e.h, tWheelCh)
	e.v.Preview = true
	newest := tss[len(tss)-1]
	until(t, 5*time.Second, "the newest row", e.frame, func() bool { return e.row(newest) != nil })
	for k := 0; k < 3; k++ {
		e.frame()
	}
	if !e.v.s.laidOut || e.v.s.list.Position.BeforeEnd {
		t.Fatalf("the list didn't open at its newest message: %+v", e.v.s.list.Position)
	}
	if e.row(tss[0]) != nil {
		t.Fatal("every row fits: nothing to scroll")
	}
	return e, tss
}

// rowTop is the y of ts's row in the last frame, if it was on screen.
func rowTop(s *listState, ts string) (int, bool) {
	for i := s.visible[0]; i < s.visible[1] && i < len(s.items); i++ {
		if s.items[i].key == ts && s.heights[i] > 0 {
			return s.pos[i], true
		}
	}
	return 0, false
}

// wheel turns the wheel by dy at p (a notch's distance when notched,
// otherwise a precise one, a touchpad's) and lays the next frame out at
// now.
func (e *ctxEnv) wheel(p f32.Point, dy float32, notched bool, now time.Time) {
	e.clock += 10 * time.Millisecond
	e.r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: p, Scroll: f32.Pt(0, dy), Notched: notched, Time: e.clock})
	e.frameAt(now)
}

// hoverToolbar puts the pointer on row ts, then on its toolbar's button b,
// and returns that point.
func (e *ctxEnv) hoverToolbar(t *testing.T, ts string, b int) f32.Point {
	t.Helper()
	s := e.v.s
	now := e.now.Add(time.Second)
	e.moveTo(rowPoint(t, s, ts), now)
	e.frameAt(now.Add(20 * time.Millisecond))
	if s.tbFor < 0 {
		t.Fatalf("no toolbar over row %s", ts)
	}
	p := toolbarButtonAt(t, s, b)
	e.moveTo(p, e.now.Add(20*time.Millisecond))
	e.frameAt(e.now.Add(20 * time.Millisecond))
	if s.tbFor < 0 || !s.tb[b].Hovered() {
		t.Fatalf("the pointer isn't on toolbar button %d (toolbar %d)", b, s.tbFor)
	}
	return p
}

// toEnd puts the list back at its newest message.
func (e *ctxEnv) toEnd() {
	e.v.s.list.Position = layout.Position{}
	for k := 0; k < 3; k++ {
		e.frameAt(e.now.Add(20 * time.Millisecond))
	}
}

// A touchpad's scroll over each toolbar button moves the list by its
// distance, as it does over the row; down at the end of the list it does
// nothing.
func TestToolbarWheelScrollsList(t *testing.T) {
	t.Cleanup(uipref.Reset)
	uipref.Reset()
	e, tss := wheelEnv(t)
	s := e.v.s
	row, ref := tss[len(tss)-2], tss[len(tss)-6]
	for _, b := range []int{tbAddReact, tbReply, tbMore} {
		p := e.hoverToolbar(t, row, b)
		y0, ok := rowTop(s, ref)
		if !ok {
			t.Fatalf("row %s isn't on screen", ref)
		}
		e.wheel(p, -100, false, e.now.Add(16*time.Millisecond))
		y1, _ := rowTop(s, ref)
		if y1-y0 != 100 || !s.list.Position.BeforeEnd {
			t.Errorf("a 100px scroll up over toolbar button %d moved the list %dpx (position %+v), want 100", b, y1-y0, s.list.Position)
		}
		e.toEnd()
	}

	// at the end, down over the toolbar: nothing to scroll, the list stays
	// at its end
	p := e.hoverToolbar(t, row, tbReply)
	y0, _ := rowTop(s, ref)
	e.wheel(p, 100, false, e.now.Add(16*time.Millisecond))
	if y1, _ := rowTop(s, ref); y1 != y0 || s.list.Position.BeforeEnd {
		t.Errorf("down at the end over the toolbar: moved %dpx, position %+v", y1-y0, s.list.Position)
	}
}

// A wheel notch over a toolbar button scrolls the list frame by frame
// exactly as the same notch over the row does: the same distance, on the
// same animated curve (Gio patch 9, Chromium's wheel animation).
func TestToolbarWheelNotchLikeRow(t *testing.T) {
	t.Cleanup(uipref.Reset)
	uipref.Reset()
	trace := func(overToolbar bool) []int {
		e, tss := wheelEnv(t)
		s := e.v.s
		row, ref := tss[len(tss)-2], tss[len(tss)-6]
		var p f32.Point
		if overToolbar {
			p = e.hoverToolbar(t, row, tbReply)
		} else {
			now := e.now.Add(time.Second)
			p = rowPoint(t, s, row)
			e.moveTo(p, now)
			e.frameAt(now.Add(20 * time.Millisecond))
			if s.tbFor < 0 || image.Pt(int(p.X), int(p.Y)).Sub(s.origin).In(s.tbRect) {
				t.Fatalf("the row's toolbar isn't up, or is under the pointer")
			}
		}
		y0, _ := rowTop(s, ref)
		t0 := e.now.Add(16 * time.Millisecond)
		e.wheel(p, -100, true, t0)
		var out []int
		for k := 0; k <= 24; k++ {
			if k > 0 {
				e.frameAt(t0.Add(time.Duration(k) * 16 * time.Millisecond))
			}
			y, ok := rowTop(s, ref)
			if !ok {
				t.Fatalf("row %s left the screen", ref)
			}
			out = append(out, y-y0)
		}
		return out
	}
	onRow, onBar := trace(false), trace(true)
	if last := onRow[len(onRow)-1]; last != 100 {
		t.Fatalf("a 100px notch over the row moved the list %dpx: %v", last, onRow)
	}
	animated := false
	for _, d := range onRow {
		if d > 0 && d < 100 {
			animated = true
		}
	}
	if !animated {
		t.Fatalf("the notch over the row didn't animate: %v", onRow)
	}
	if fmt.Sprint(onBar) != fmt.Sprint(onRow) {
		t.Errorf("a notch over the toolbar moved the list\n  %v\nover the row\n  %v", onBar, onRow)
	}
}

// The simplified layout's persistent "Message actions" button: the wheel
// over it scrolls the list too.
func TestPersistActionsWheelScrollsList(t *testing.T) {
	t.Cleanup(uipref.Reset)
	uipref.Reset()
	setPersist(t, true)
	e, tss := wheelEnv(t)
	s := e.v.s
	row, ref := tss[len(tss)-2], tss[len(tss)-6]
	var p f32.Point
	found := false
	for i := s.visible[0]; i < s.visible[1] && i < len(s.items); i++ {
		if s.items[i].key == row && s.heights[i] > 0 {
			// persist.go's button: 28px, 16px from the right, top
			// min(50% - 14px, 12px)
			y := s.pos[i] + min(s.heights[i]/2-14, 12)
			p = f32.Pt(float32(900-16-28+14+s.origin.X), float32(y+14+s.origin.Y))
			found = s.pbtn[row] != nil
		}
	}
	if !found {
		t.Fatalf("no Message actions button on row %s", row)
	}
	now := e.now.Add(time.Second)
	e.moveTo(p, now)
	e.frameAt(now.Add(20 * time.Millisecond))
	if !s.pbtn[row].Hovered() {
		t.Fatal("the pointer isn't on the Message actions button")
	}
	y0, _ := rowTop(s, ref)
	e.wheel(p, -100, false, e.now.Add(16*time.Millisecond))
	if y1, _ := rowTop(s, ref); y1-y0 != 100 {
		t.Errorf("a 100px scroll up over the Message actions button moved the list %dpx, want 100", y1-y0)
	}
}

// The hover toolbar follows its message, not a row index (hover-toolbar-
// pos's hover by key): Slack's MessageActions is inside the message's row,
// so with the pointer resting on the toolbar, a message above it that goes
// (deleted) leaves the toolbar over the same message, now one row up, and
// a row the list didn't hover never takes it. Synthetic data.

func TestToolbarFollowsItsMessageLikeSlack(t *testing.T) {
	t.Cleanup(uipref.Reset)
	uipref.Reset()
	e := newCtxEnv(t)
	s := e.v.s
	now := e.now.Add(time.Second)
	e.moveTo(rowPoint(t, s, tsCtxFile), now)
	e.frameAt(now.Add(20 * time.Millisecond))
	if s.tbKey != tsCtxFile {
		t.Fatalf("the toolbar is over %q, not the hovered %q", s.tbKey, tsCtxFile)
	}
	b := toolbarButtonAt(t, s, tbAddReact)
	now = e.now.Add(time.Second)
	e.moveTo(b, now) // resting on its button
	e.frameAt(now.Add(20 * time.Millisecond))
	before := s.sel.keyIdx[tsCtxFile]
	injectEvent(e.h.app, tGen, "message", "message_deleted", map[string]any{"deleted_ts": tsCtxLink, "hidden": true})
	moved := false
	for i := 0; i < 50 && !moved; i++ {
		now = now.Add(20 * time.Millisecond)
		e.frameAt(now)
		idx, ok := s.sel.keyIdx[tsCtxFile]
		moved = ok && idx != before
		if !moved {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if !moved {
		t.Fatal("the message above was never taken out: the case tests nothing")
	}
	if s.tbFor < 0 {
		t.Fatalf("after the row above went, no toolbar is drawn; Slack's stays in %q's row, the pointer on it", tsCtxFile)
	}
	if s.tbFor >= 0 && s.tbKey != tsCtxFile {
		t.Errorf("after the row above went, the toolbar is over %q (row %d); Slack's stays in %q's row", s.tbKey, s.tbFor, tsCtxFile)
	}
	if s.tbFor >= 0 && s.tbFor != s.sel.keyIdx[tsCtxFile] {
		t.Errorf("the toolbar is drawn for row %d, %q is row %d now", s.tbFor, tsCtxFile, s.sel.keyIdx[tsCtxFile])
	}
}

// The hover toolbar's tooltips are Slack's BaseTooltip, a popover in the
// body (a portal): over a row at the top of the message list the tip
// above a button shows over the header, outside the list. Clack drew the
// toolbar's tips inside the list's clip, so one over the top row was cut
// off at the list's top (the reaction and status tips were already drawn
// on top of everything). Synthetic data, drawn headlessly (Mesa on CI).

func TestToolbarTipOverTheListTopLikeSlack(t *testing.T) {
	t.Cleanup(uipref.Reset)
	uipref.Reset()
	const ch = "C0TIPTOP01"
	var msgs []slack.Message
	for i := 0; i < 30; i++ {
		msgs = append(msgs, slack.Message{Type: "message", TS: fmt.Sprintf("%d.000100", 1700400000+i*600), User: []string{"UALICE", "UBOB"}[i%2],
			Text: fmt.Sprintf("synthetic message %d", i)})
	}
	// newCtxEnvIn waits for every row on screen: 30 don't fit, so the
	// same env, waiting for the newest
	app, _ := newTestApp(t)
	app.S.PutConv(slack.Conversation{ID: ch, Name: "ctx", IsChannel: true, IsMember: true, NumMembers: 3})
	app.S.SetLatest(ch, msgs, false)
	e := &ctxEnv{t: t, h: &ctxHost{coreHost: coreHost{app: app, th: theme.New(false)}}, now: time.Now()}
	e.v = NewChannelView(e.h, ch)
	e.v.Preview = true
	until(t, 5*time.Second, "the newest row", e.frame, func() bool { return e.row(msgs[len(msgs)-1].TS) != nil })
	// the list sits 150px down a 900px window (the header and tabs above)
	const off, winW, winH = 150, 900, 900
	prev := theme.WindowSize
	theme.WindowSize = func() image.Point { return image.Pt(winW, winH) }
	t.Cleanup(func() { theme.WindowSize = prev })
	e.v.Origin = image.Pt(0, off)
	th := e.h.Theme()
	frameAt := func(now time.Time) {
		e.ops.Reset()
		e.now = now
		paint.FillShape(&e.ops, th.C.Bg, clip.Rect{Max: image.Pt(winW, winH)}.Op())
		tr := op.Offset(image.Pt(0, off)).Push(&e.ops)
		gtx := layout.Context{Ops: &e.ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(winW, 700)), Now: now, Source: e.r.Source()}
		e.v.Layout(gtx)
		tr.Pop()
		e.r.Frame(&e.ops)
	}
	move := func(x, y float32, now time.Time) {
		e.clock += 10 * time.Millisecond
		e.r.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(x, y), Source: pointer.Mouse, Time: e.clock})
		frameAt(now)
	}
	s := e.v.s
	// message 10's row at the list's top
	k := -1
	for i, it := range s.items {
		if it.kind == itMsg && it.key == msgs[10].TS {
			k = i
		}
	}
	if k < 0 {
		t.Fatal("no row for message 10")
	}
	s.list.Position = layout.Position{First: k, BeforeEnd: true}
	now := e.now
	for i := 0; i < 3; i++ {
		now = now.Add(20 * time.Millisecond)
		frameAt(now)
	}
	if s.visible[0] != k || s.pos[k] != 0 {
		t.Fatalf("message 10's row is at %d (first row %d), not at the list's top: the case tests nothing", s.pos[k], s.visible[0])
	}
	p := rowPoint(t, s, msgs[10].TS)
	now = now.Add(time.Second)
	move(p.X, p.Y, now)
	now = now.Add(20 * time.Millisecond)
	frameAt(now)
	if s.tbFor != k {
		t.Fatal("no toolbar over the top row")
	}
	b := toolbarButtonAt(t, s, tbAddReact)
	now = now.Add(time.Second)
	move(b.X, b.Y, now)
	for i := 0; i < 15; i++ { // the tip's 60 ms delay and 80 ms fade
		now = now.Add(20 * time.Millisecond)
		frameAt(now)
	}
	if a := s.tilt.tipAlpha(layout.Context{Now: now}, s.tbTipKey); a < 1 || s.tbTipKey == "" {
		t.Fatalf("the button's tooltip isn't up (key %q, alpha %v): the case tests nothing", s.tbTipKey, a)
	}
	img := pixeltest.Render(t, winW, winH, &e.ops)
	bg := img.RGBAAt(5, off-20)
	inked := 0
	for y := off - 40; y < off; y++ {
		for x := int(b.X) - 20; x <= int(b.X)+20; x++ {
			c := img.RGBAAt(x, y)
			if max(absDiff(int(c.R), int(bg.R)), absDiff(int(c.G), int(bg.G)), absDiff(int(c.B), int(bg.B))) > 60 {
				inked++
			}
		}
	}
	if inked < 100 {
		t.Errorf("over the list's top, above the hovered button, %d pixels of tooltip: it's cut off at the list's top, where Slack's shows over the header", inked)
	}
}

// A channel the viewer is in, known from boot (users.conversations, no
// is_member in its objects): the hover toolbar has Slack's full set,
// Reply in thread second (t8wB). Karim's toolbar lost it, 2026-11-13:
// every public channel read as a preview.
func TestToolbarReplyInBootedChannel(t *testing.T) {
	SetTaut(nil)
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	app := core.New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(app.Shutdown)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := app.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	ch := ""
	app.S.Lock()
	for id, c := range app.S.Convs {
		if c.IsChannel && !c.IsPrivate && !c.IsIM && !c.IsMPIM && !c.IsArchived && (ch == "" || id < ch) {
			ch = id
		}
	}
	app.S.Unlock()
	if ch == "" {
		t.Fatal("no public channel after boot")
	}
	ts := "1700000001.000100"
	app.S.SetLatest(ch, []slack.Message{{Type: "message", TS: ts, User: "U0FAKE00001", Text: "a synthetic hello"}}, false)
	h := coreHost{app: app, th: theme.New(false)}
	v := NewChannelView(h, ch)
	v.Preview = true
	f := expFrame(v, 900)
	until(t, 5*time.Second, "the row", f, func() bool { return v.s.rows[ts] != nil })
	got, qa := toolbarFor(t, v.s, app, ts)
	parts := strings.Split(got, "|")
	if len(parts) < 2 || parts[1] != "Reply in thread" || qa[tbReply] != "start_thread" {
		t.Errorf("toolbar %q, want Reply in thread second (start_thread)", got)
	}
}

// A scroll under a resting pointer leaves the hover, and its toolbar, on the
// row that had it until the scroll is over, as in Chromium; then the row
// under the pointer takes it, with no input. A move of the pointer takes it
// at once.
func TestHoverWaitsForScrollEnd(t *testing.T) {
	t.Cleanup(uipref.Reset)
	uipref.Reset()
	e, tss := wheelEnv(t)
	s := e.v.s
	row := tss[len(tss)-2]
	p := rowPoint(t, s, row)
	now := e.now.Add(time.Second)
	e.moveTo(p, now)
	e.frameAt(now.Add(20 * time.Millisecond))
	if s.tbKey != row {
		t.Fatalf("the toolbar is over %q, want %q", s.tbKey, row)
	}
	hovered := func() string {
		if s.hoverIdx < 0 {
			return ""
		}
		return s.items[s.hoverIdx].key
	}
	for i := 0; i < 5; i++ {
		e.wheel(p, -60, false, e.now.Add(16*time.Millisecond))
		e.frameAt(e.now.Add(16 * time.Millisecond))
		if got := hovered(); got != row {
			t.Fatalf("scroll step %d: %q is hovered, want %q until the scroll ends", i, got, row)
		}
	}
	if at, ok := e.r.WakeupTime(); !ok || at.After(e.now.Add(hoverScrollHold)) {
		t.Errorf("nothing asks for the frame that ends the hold (%v, %v)", at, ok)
	}
	e.frameAt(e.now.Add(hoverScrollHold))
	under := s.hoverKey(s.pointer)
	if under == row || under == "" {
		t.Fatalf("300px on, %q is under the pointer: the case tests nothing", under)
	}
	if got := hovered(); got != under || s.tbKey != under {
		t.Errorf("after the scroll %q is hovered (toolbar over %q), want %q", got, s.tbKey, under)
	}
	// a move during a scroll
	e.wheel(p, 60, false, e.now.Add(16*time.Millisecond))
	e.moveTo(p.Add(f32.Pt(3, 0)), e.now.Add(4*time.Millisecond))
	if got, want := hovered(), s.hoverKey(s.pointer); got != want && got != s.tbKey {
		t.Errorf("a move in a scroll left %q hovered, want %q", got, want)
	}
}
