package messages

import (
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

// The day pill from the newest messages ("The very beginning" opens the
// window around the channel's start: jumpToTime) and
// back with "Latest messages": the channel stays unread and an open
// inline edit keeps its text, as for a permalink's window
// (window_test.go).

// dayGuardEnv is TestVeryBeginningFromNewest's channel (2100 messages a
// minute apart, only what the test posts), message i by self when
// self(i); setup runs before the view opens.
func dayGuardEnv(t *testing.T, self func(i int) bool, setup func(app *core.App, tss []string)) (*winEnv, *fakeslack.Server, int64) {
	t.Helper()
	sz := fakeslack.Small
	sz.History = 0
	app, fs, _ := shotsAppSize(t, sz)
	base := time.Now().Add(-36 * time.Hour).Unix()
	created := base - 60
	app.S.PutConv(slack.Conversation{ID: dayJumpChan, Name: "day-jump", IsChannel: true, IsMember: true, NumMembers: 12, Created: created})
	e := &winEnv{h: &ctxHost{coreHost: coreHost{app: app, th: theme.New(false)}}}
	for i := 0; i < 2100; i++ {
		ts := fmt.Sprintf("%d.000100", base+int64(i)*60)
		user, text := "UBEN00001", fmt.Sprintf("message %d", i)
		if self != nil && self(i) {
			user, text = fakeslack.SelfID, fmt.Sprintf("my draft note %d", i)
		}
		fs.PostQuietAt(dayJumpChan, user, text, ts)
		e.tss = append(e.tss, ts)
	}
	if setup != nil {
		setup(app, e.tss)
	}
	e.v = NewChannelView(e.h, dayJumpChan)
	e.rt = newRouted(e.v, 900, 700)
	e.await(t, "the newest messages", func() bool { return e.drawn(e.newest()) && e.v.AtBottom() })
	return e, fs, created
}

// beginningAndBack is "The very beginning" and "Latest messages" back.
func (e *winEnv) beginningAndBack(t *testing.T, created int64) {
	t.Helper()
	e.v.s.jumpToTime(e.h, time.Unix(created, 0)) // the menu item's Do
	e.await(t, "the channel's beginning", func() bool {
		return e.v.InWindow() && e.v.s.snap.loaded && !e.v.s.snap.hasMore &&
			e.v.s.pendingDate.IsZero() && e.drawn(e.tss[0])
	})
	e.frames(300 * time.Millisecond)
	e.await(t, `the "Latest messages" pill`, func() bool { return !e.v.LatestMessagesRect().Empty() })
	e.rt.press(centre(e.v.LatestMessagesRect()), true)
	e.await(t, `"Latest messages": the newest messages`, func() bool {
		return !e.v.InWindow() && e.drawn(e.newest()) && e.v.AtBottom()
	})
}

// "The very beginning" and back again loses nothing.
func TestVeryBeginningKeepsState(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"unread", testVeryBeginningFromNewestKeepsUnread},
		{"inline edit", testVeryBeginningKeepsTheInlineEdit},
	} {
		t.Run(c.name, c.run)
	}
}

// testVeryBeginningFromNewestKeepsUnread: the channel unread, its "New"
// line above the view; the beginning and back don't mark it read.
func testVeryBeginningFromNewestKeepsUnread(t *testing.T) {
	e, fs, created := dayGuardEnv(t, nil, func(app *core.App, tss []string) {
		app.S.SetCounts(&slack.Counts{Channels: []slack.CountEntry{{ID: dayJumpChan, LastRead: tss[2052], Latest: tss[2099], HasUnreads: true}}})
	})
	if e.v.s.unreadIndex() < 0 || e.v.s.unreadSeen {
		t.Fatalf("control: the newest messages' \"New\" line: index %d, seen %v: %s", e.v.s.unreadIndex(), e.v.s.unreadSeen, e.state())
	}
	e.beginningAndBack(t, created)
	e.frames(2 * time.Second)
	if n := fs.CallCount("conversations.mark"); n != 0 {
		t.Errorf("\"The very beginning\" and \"Latest messages\" back marked the channel read (%d conversations.mark): %s", n, e.state())
	}
}

// testVeryBeginningKeepsTheInlineEdit: an open edit with typed text; the
// beginning and back show it again with the text.
func testVeryBeginningKeepsTheInlineEdit(t *testing.T) {
	e, _, created := dayGuardEnv(t, func(i int) bool { return i == 2095 }, nil)
	mine := e.tss[2095]
	e.v.Edit(mine)
	e.await(t, "the editor", func() bool {
		ed := e.v.EditComposer()
		return ed != nil && strings.Contains(ed.DocText(), "note 2095")
	})
	ed := e.v.EditComposer()
	ed.InsertText(" and more")
	want := ed.DocText()
	e.beginningAndBack(t, created)
	e.frames(300 * time.Millisecond)
	got := e.v.EditComposer()
	if got == nil {
		t.Fatalf("after the beginning and back the inline edit is gone: %s", e.state())
	}
	if got.DocText() != want {
		t.Errorf("after the beginning and back the editor holds %q, want %q", got.DocText(), want)
	}
}

// The day pill's "The very beginning" in a channel whose newest page is
// far from it: jumpToDate is jumpToTimestamp at the channel's creation,
// which shows the slice holding that date (window_test.go's rule), so
// the list opens the window around the beginning and draws the channel's
// first message. It used to walk back from the newest page a page at a
// time and stop at the 20-page cap, landing on the oldest page it had
// loaded rather than the beginning. Synthetic history on the fake.

const dayJumpChan = "C0DAYJUMP01"

// A day pill takes input on its own 28px box only (Slack's label is
// pointer-events: none, the pill pointer-events: all; its ring and shadow
// aren't hit). In a narrow pane the hover toolbar of the first message
// under a divider reaches the pill's side: its buttons there, just past
// the pill, take the pointer. Clack's pill area reached 8dp past the
// pill, over the toolbar, and swallowed hover and clicks there. Synthetic
// data.

func TestDayPillInputIsItsOwnBoxLikeSlack(t *testing.T) {
	t.Cleanup(uipref.Reset)
	uipref.Reset()
	const ch, w, h = "C0PILLIN01", 600, 700
	day0 := time.Date(2026, 11, 10, 9, 0, 0, 0, time.Local)
	var msgs []slack.Message
	for d := 0; d < 2; d++ {
		for i := 0; i < 3; i++ {
			at := day0.AddDate(0, 0, d).Add(time.Duration(i) * 10 * time.Minute)
			msgs = append(msgs, slack.Message{Type: "message", TS: fmt.Sprintf("%d.000100", at.Unix()), User: []string{"UALICE", "UBOB"}[i%2],
				Text: fmt.Sprintf("synthetic message %d of day %d", i, d)})
		}
	}
	app, _ := newTestApp(t)
	app.S.PutConv(slack.Conversation{ID: ch, Name: "pills", IsChannel: true, IsMember: true, NumMembers: 3})
	app.S.SetLatest(ch, msgs, false)
	e := &ctxEnv{t: t, h: &ctxHost{coreHost: coreHost{app: app, th: theme.New(false)}}, now: time.Now()}
	e.v = NewChannelView(e.h, ch)
	e.v.Preview = true
	frameAt := func(now time.Time) {
		e.ops.Reset()
		e.now = now
		gtx := layout.Context{Ops: &e.ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, h)), Now: now, Source: e.r.Source()}
		e.v.Layout(gtx)
		e.r.Frame(&e.ops)
	}
	frame := func() { frameAt(e.now.Add(20 * time.Millisecond)) }
	move := func(p f32.Point) {
		e.clock += 10 * time.Millisecond
		e.r.Queue(pointer.Event{Kind: pointer.Move, Position: p, Source: pointer.Mouse, Time: e.clock})
		frameAt(e.now.Add(time.Second))
		frameAt(e.now.Add(20 * time.Millisecond))
	}
	first := msgs[3].TS // the second day's first message, under its divider
	until(t, 5*time.Second, "the rows", frame, func() bool { return e.row(first) != nil })
	for i := 0; i < 3; i++ {
		frame()
	}
	s := e.v.s
	k := s.sel.keyIdx[first]
	d := k - 1
	if d < 0 || s.items[d].kind != itDay {
		t.Fatalf("no day divider right over the second day's first message (item %d)", d)
	}
	var pill image.Rectangle
	for _, dc := range s.dayCalls {
		if dc.item == d {
			pill = dc.r.Add(image.Pt(0, s.pos[d]))
		}
	}
	if pill.Empty() {
		t.Fatal("the divider's pill wasn't drawn: the case tests nothing")
	}
	move(rowPoint(t, s, first))
	if s.tbFor != k {
		t.Fatalf("no toolbar over the hovered message (toolbar on %d, want %d)", s.tbFor, k)
	}
	// a point on the toolbar's buttons, past the pill's box but within
	// 8dp of it
	pad := int(mt.toolbarPad)
	btns := image.Rect(s.tbRect.Min.X+pad+2, s.tbRect.Min.Y+pad+2, s.tbRect.Max.X-pad-2, s.tbRect.Max.Y-pad-2)
	band := pill.Inset(-8).Intersect(btns)
	var p image.Point
	found := false
	for y := band.Min.Y; y < band.Max.Y && !found; y++ {
		for x := band.Min.X; x < band.Max.X && !found; x++ {
			if q := image.Pt(x, y); !q.In(pill) {
				p, found = q, true
			}
		}
	}
	if !found {
		t.Fatalf("the toolbar %v doesn't reach within 8dp of the pill %v: the case tests nothing", s.tbRect, pill)
	}
	move(f32.Pt(float32(p.X)+.5, float32(p.Y)+.5))
	if s.tbFor != k {
		t.Fatalf("the toolbar went (on %d) with the pointer on it", s.tbFor)
	}
	if s.tbHov < 0 && s.quick.hov < 0 {
		t.Errorf("the pointer at %v, on the toolbar %v and %dpx from the pill %v, hovers none of its buttons: the pill's area took it",
			p, s.tbRect, pillGap(p, pill), pill)
	}
}

// pillGap is how far p is from r's edge (0 inside).
func pillGap(p image.Point, r image.Rectangle) int {
	dx := max(r.Min.X-p.X, 0, p.X-r.Max.X+1)
	dy := max(r.Min.Y-p.Y, 0, p.Y-r.Max.Y+1)
	return max(dx, dy)
}

// A day divider halfway past the message list's top: Slack's label is
// position: sticky inside the divider (.c-message_list__day_divider__label),
// so its one pill stops 6px under the list's top and nothing of it shows
// above. Clack drew the divider's own pill where the row put it, partly
// over the top, and the sticky copy under it: two pills, the first one's
// edge over the second. Synthetic data, drawn headlessly (Mesa on CI).

func TestDayPillStraddlingTheTopLikeSlack(t *testing.T) {
	const ch = "C0DAYPILL1"
	app, _ := newTestApp(t)
	app.S.PutConv(slack.Conversation{ID: ch, Name: "days", IsChannel: true, IsMember: true, NumMembers: 4})
	day0 := time.Date(2026, 11, 10, 9, 0, 0, 0, time.Local)
	var msgs []slack.Message
	for d := 0; d < 2; d++ {
		for i := 0; i < 20; i++ {
			at := day0.AddDate(0, 0, d).Add(time.Duration(i) * 10 * time.Minute)
			msgs = append(msgs, slack.Message{Type: "message", TS: fmt.Sprintf("%d.000100", at.Unix()), User: []string{"UALICE", "UBOB"}[i%2],
				Text: fmt.Sprintf("synthetic message %d of day %d", i, d)})
		}
	}
	app.S.SetLatest(ch, msgs, false)
	th := theme.New(false)
	v := NewChannelView(coreHost{app: app, th: th}, ch)
	const w, h = 900, 700
	ops := new(op.Ops)
	frame := func() { shotFrame(v, th, w, h, ops) }
	until(t, 5*time.Second, "the newest message", frame, func() bool { return itemHeight(v.s, msgs[39].TS) > 0 })
	// the second day's divider
	d := -1
	for i, it := range v.s.items {
		if it.kind == itDay && sameDay(it.day, day0.AddDate(0, 0, 1)) {
			d = i
		}
	}
	if d < 0 {
		t.Fatal("no divider for the second day")
	}
	// 5px of it over the list's top: its pill would start at 1px, over
	// the sticky place (6px)
	v.s.list.Position = layout.Position{First: d, Offset: 5, BeforeEnd: true}
	for i := 0; i < 3; i++ {
		frame()
	}
	if v.s.visible[0] != d || v.s.pos[d] != -5 {
		t.Fatalf("the divider is at %d (first row %d), not -5 at the top: the case tests nothing", v.s.pos[d], v.s.visible[0])
	}
	img := pixeltest.Render(t, w, h, ops)
	top := v.s.origin.Y
	cx := v.s.origin.X + v.s.size.X/2
	diff := func(a, b [4]uint8) int {
		m := 0
		for k := 0; k < 3; k++ {
			m = max(m, absDiff(int(a[k]), int(b[k])))
		}
		return m
	}
	px := func(x, y int) [4]uint8 {
		o := img.PixOffset(x, y)
		return [4]uint8{img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3]}
	}
	// the rows over the sticky place, across the pill: the list's
	// background as at its left edge, no pill's edge
	for y := top; y < top+3; y++ {
		ref := px(v.s.origin.X+5, y)
		for x := cx - 30; x <= cx+30; x++ {
			if dd := diff(px(x, y), ref); dd > 12 {
				t.Errorf("at (%d,%d), %dpx under the list's top, a pill's edge (%v against the background's %v): two pills, one over the top",
					x, y, y-top, px(x, y), ref)
				return
			}
		}
	}
}

func absDiff(a, b int) int {
	if a < b {
		return b - a
	}
	return a - b
}

// Karim, 2026-11-16, scrolling up a busy channel: "why not prefetch".
// Slack's message list (BaseDynamicList, boot-shared akeQ) renders rows
// half a pane past the viewport (the virtual list's overscanRatio .5) and
// asks for the older page once the first of them starts within 400px of
// the list's top (loadMore's loadPre), counting a row it hasn't measured
// as 80px (getMessageListLayout's DEFAULT_HEIGHT for Clean; 60px for Compact). So
// the page loads while the reader has more than half a pane to scroll.
// Clack asked only with the third row on screen. Synthetic data.

func TestOlderPageAheadOfScrollLikeSlack(t *testing.T) {
	const ch = "C0AHEAD001"
	for _, c := range []struct {
		name  string
		first int  // the row at the viewport's top, none above it measured
		ask   bool // whether Slack's list asks for the older page
		dense bool // Compact: an unmeasured row is 60px
	}{
		// Compact: 11 rows of 60px, 660px over a 700px pane; at 80px
		// (Clean's) the overscan's first row would start past 400px
		{"eleven rows above, Compact", 11, true, true},
		// 6 rows of 80px over the viewport: the overscan reaches 480-h/2
		// (the pane's height h is over 160px), a row starting under 400px
		{"six rows above", 6, true, false},
		// 40 rows, 3200px: the overscan's first row is far past 400px
		{"forty rows above", 40, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			setDense(t, c.dense)
			app, _ := newTestApp(t)
			app.S.PutConv(slack.Conversation{ID: ch, Name: "busy", IsChannel: true, IsMember: true, NumMembers: 8})
			var msgs []slack.Message
			base := int64(1700300000)
			for i := 0; i < 120; i++ {
				user := []string{"UALICE", "UBOB"}[i%2]
				msgs = append(msgs, slack.Message{Type: "message", TS: fmt.Sprintf("%d.000100", base+int64(i)*3600), User: user,
					Text: fmt.Sprintf("synthetic message %d", i)})
			}
			app.S.SetLatest(ch, msgs, true) // more history before these
			v := NewChannelView(coreHost{app: app, th: theme.New(false)}, ch)
			f := frameFn(v)
			until(t, 5*time.Second, "the newest message", f, func() bool { return itemHeight(v.s, msgs[119].TS) > 0 })
			if !v.s.lastOlder.IsZero() || v.s.snap.older {
				t.Fatal("the older page was asked for at the newest messages: the case tests nothing")
			}
			// the reader scrolled up to row c.first (nothing above it laid out)
			v.s.list.Position = layout.Position{First: c.first, BeforeEnd: true}
			f()
			if got := v.s.list.Position.First; got != c.first {
				t.Fatalf("the list moved to row %d, not %d: the case tests nothing", got, c.first)
			}
			f()
			f()
			if asked := !v.s.lastOlder.IsZero() || v.s.snap.older; asked != c.ask {
				t.Errorf("with %d unmeasured rows over a %dpx pane the older page asked for: %v; Slack's list: %v",
					c.first, v.s.size.Y, asked, c.ask)
			}
		})
	}
}
