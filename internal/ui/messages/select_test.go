package messages

import (
	"encoding/json"
	"image"
	"runtime"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Clicks in message text select as Chromium's SelectionController does
// (third_party/blink/renderer/core/editing/selection_controller.cc,
// HandleMousePressEvent): the press's count is the platform's (Gio patch
// 48, the window's count), 2 is HandleDoubleClick's word, 3 and more
// HandleTripleClick's paragraph, its break included (selection_adjuster.cc
// kParagraph: "Include the paragraph break"). A drag after a double or
// triple press extends by that granule, keeping the first one
// (ExtendSelectionAsDirectional). A double click on whitespace selects the
// whitespace. Taps (touch, pen) take multi-click side effects only in
// editable text (mouse_down_allows_multi_click_), and message text isn't.
// On Windows a double click's word takes the whitespace after it
// (settings.json5 selectTrailingWhitespaceEnabled). Synthetic text only.

const tsSelClicks = "1700000400.000100"

const selClicksText = "hello brave world\nsecond line here"

func newSelClicksEnv(t *testing.T) *ctxEnv {
	t.Helper()
	m := slack.Message{Type: "message", TS: tsSelClicks, User: "UALICE", Text: selClicksText}
	return newCtxEnvIn(t, tGen, []slack.Message{m})
}

// selAt is the view point in the middle of the rune after offset off of
// sub's first rune in the message's plain text (sub must be there).
func (e *ctxEnv) selAt(sub string, off int) f32.Point {
	e.t.Helper()
	r := e.row(tsSelClicks)
	pl := r.rv.TextRange(0, r.rv.PlainLen())
	i := strings.Index(pl, sub)
	if i < 0 {
		e.t.Fatalf("%q not in %q", sub, pl)
	}
	a, b := e.at(tsSelClicks, int32(i+off)), e.at(tsSelClicks, int32(i+off+1))
	if b.Y != a.Y {
		return a.Add(f32.Pt(2, 0))
	}
	return a.Add(b).Mul(.5)
}

// selEvents queues evs, each at the env's clock plus its own Time, and
// lays out frames.
func (e *ctxEnv) selEvents(evs ...pointer.Event) {
	e.clock += time.Second
	q := make([]event.Event, 0, len(evs))
	for _, ev := range evs {
		ev.Time += e.clock
		q = append(q, ev)
	}
	e.r.Queue(q...)
	for k := 0; k < 3; k++ {
		e.frame()
	}
}

func selPress(p f32.Point, at time.Duration) pointer.Event {
	return pointer.Event{Kind: pointer.Press, Position: p, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Time: at}
}

func selRelease(p f32.Point, at time.Duration) pointer.Event {
	return pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Mouse, Time: at}
}

func selDrag(p f32.Point, at time.Duration) pointer.Event {
	return pointer.Event{Kind: pointer.Move, Position: p, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Time: at}
}

func selMove(p f32.Point, at time.Duration) pointer.Event {
	return pointer.Event{Kind: pointer.Move, Position: p, Source: pointer.Mouse, Time: at}
}

// clicks makes n clicks at p, gap apart, each held 30 ms.
func selClicks(p f32.Point, n int, gap time.Duration) []pointer.Event {
	evs := []pointer.Event{selMove(p, 0)}
	for i := range n {
		at := 10*time.Millisecond + time.Duration(i)*gap
		evs = append(evs, selPress(p, at), selRelease(p, at+30*time.Millisecond))
	}
	return evs
}

func (e *ctxEnv) selected() string { return e.v.s.selectedText(e.h) }

// Two clicks 450 ms apart are a double click by the platform's rule
// (Chromium's 500 ms on Linux, GetDoubleClickTime on Windows, AppKit's
// count on macOS), not two clicks by a fixed 400 ms.
func TestSelectionDoubleClickByPlatformTime(t *testing.T) {
	setTrailingSpace(t, false) // Linux's and macOS's word
	e := newSelClicksEnv(t)
	e.selEvents(selClicks(e.selAt("brave", 2), 2, 450*time.Millisecond)...)
	if got := e.selected(); got != "brave" {
		t.Errorf("two clicks 450 ms apart selected %q, want \"brave\"", got)
	}
	e.selEvents(selClicks(e.selAt("brave", 2), 2, 600*time.Millisecond)...)
	if got := e.selected(); got != "" {
		t.Errorf("two clicks 600 ms apart selected %q, want a caret", got)
	}
}

// A triple click selects the paragraph and its break.
func TestSelectionTripleClickTakesParagraphBreak(t *testing.T) {
	e := newSelClicksEnv(t)
	e.selEvents(selClicks(e.selAt("brave", 2), 3, 100*time.Millisecond)...)
	if got := e.selected(); got != "hello brave world\n" {
		t.Errorf("triple click selected %q, want the paragraph with its break", got)
	}
	e.selEvents(selClicks(e.selAt("line", 1), 3, 100*time.Millisecond)...)
	if got := e.selected(); got != "second line here" {
		t.Errorf("triple click in the last paragraph selected %q, want it (no break after it)", got)
	}
}

// A drag after a double press extends by whole words, keeping the word
// it started on, either way.
func TestSelectionDoubleClickDragExtendsByWord(t *testing.T) {
	setTrailingSpace(t, false) // Linux's and macOS's word
	e := newSelClicksEnv(t)
	p := e.selAt("brave", 2)
	evs := []pointer.Event{selMove(p, 0), selPress(p, 10*time.Millisecond), selRelease(p, 40*time.Millisecond), selPress(p, 120*time.Millisecond)}
	e.selEvents(append(evs, selDrag(e.selAt("world", 1), 160*time.Millisecond), selDrag(e.selAt("world", 2), 180*time.Millisecond))...)
	if got := e.selected(); got != "brave world" {
		t.Errorf("a double press dragged into \"world\" selected %q, want \"brave world\"", got)
	}
	e.selEvents(selDrag(e.selAt("hello", 3), 0), selRelease(e.selAt("hello", 3), 20*time.Millisecond))
	if got := e.selected(); got != "hello brave" {
		t.Errorf("dragged back into \"hello\" selected %q, want \"hello brave\"", got)
	}
}

// A double click on the space between two words selects the space.
func TestSelectionDoubleClickOnSpaceSelectsIt(t *testing.T) {
	e := newSelClicksEnv(t)
	e.selEvents(selClicks(e.selAt("o brave", 1), 2, 100*time.Millisecond)...)
	if got := e.selected(); got != " " {
		t.Errorf("a double click on the space selected %q, want \" \"", got)
	}
}

// A double tap (a touch's, or a pen's) in message text selects no word:
// Chromium allows multi-click selection from touch only in editable text.
func TestSelectionTouchDoubleTapSelectsNoWord(t *testing.T) {
	e := newSelClicksEnv(t)
	p := e.selAt("brave", 2)
	var evs []pointer.Event
	for i := range 2 {
		at := 10*time.Millisecond + time.Duration(i)*150*time.Millisecond
		evs = append(evs,
			pointer.Event{Kind: pointer.Press, Position: p, Source: pointer.Touch, PointerID: 2, Buttons: pointer.ButtonPrimary, Time: at},
			pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Touch, PointerID: 2, Time: at + 40*time.Millisecond})
	}
	e.selEvents(evs...)
	if got := e.selected(); got != "" {
		t.Errorf("a double tap selected %q, want nothing (multi-click selection from touch is for editable text)", got)
	}
}

// Four quick clicks on Linux: Chromium's count goes 1, 2, 3 and round
// again, so the fourth is a single click (a caret); Windows counts on
// and AppKit too, and their fourth keeps the paragraph (3 and more).
func TestSelectionFourthClickIsSingleOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the fourth click is a single only by Linux's rule (ui::MouseEvent's cycle of 3)")
	}
	e := newSelClicksEnv(t)
	e.selEvents(selClicks(e.selAt("brave", 2), 4, 100*time.Millisecond)...)
	if got := e.selected(); got != "" {
		t.Errorf("four quick clicks selected %q, want a caret (the fourth is a single)", got)
	}
}

// On Windows a double click's word takes the whitespace after it.
func TestSelectionTrailingSpaceOnWindows(t *testing.T) {
	setTrailingSpace(t, true)
	e := newSelClicksEnv(t)
	e.selEvents(selClicks(e.selAt("brave", 2), 2, 100*time.Millisecond)...)
	if got := e.selected(); got != "brave " {
		t.Errorf("a double click with Windows' trailing whitespace selected %q, want \"brave \"", got)
	}
}

// setTrailingSpace turns Windows' trailing whitespace on a double click's
// word (richview.SelectTrailingSpace) on or off for the test.
func setTrailingSpace(t *testing.T, on bool) {
	t.Helper()
	old := richview.SelectTrailingSpace
	richview.SelectTrailingSpace = on
	t.Cleanup(func() { richview.SelectTrailingSpace = old })
}

// A message's double clicks take Chromium's words (richview's wordRange,
// Gio's ClackWordRange: ICU's word breaks with Chromium's rules): a period
// between letters and a colon end a word, a period between digits doesn't.
// They used to join, by UAX #29's defaults: "fmt.Println", "TODO:fix".
// Synthetic text only.
func TestSelectionWordsLikeChromium(t *testing.T) {
	setTrailingSpace(t, false) // Linux's and macOS's word
	m := slack.Message{Type: "message", TS: tsSelClicks, User: "UALICE", Text: "call fmt.Println then TODO:fix at 3.14 now"}
	e := newCtxEnvIn(t, tGen, []slack.Message{m})
	for _, c := range []struct {
		sub  string
		off  int
		want string
	}{{"Println", 2, "Println"}, {"fmt", 1, "fmt"}, {"fix", 2, "fix"} /* past the "fi" ligature, one glyph */, {"TODO", 1, "TODO"}, {"3.14", 0, "3.14"}} {
		e.selEvents(selClicks(e.selAt(c.sub, c.off), 2, 100*time.Millisecond)...)
		if got := e.selected(); got != c.want {
			t.Errorf("a double click in %q selected %q, want %q", c.sub, got, c.want)
		}
	}
}

// Drags past a line's end select as Chromium does (Karim, alpha.102: "it
// seems i cant drag to select the end of the line", a bot's multi-line
// rich_text under plugins that patch Blocks; backlog P54). Slack's
// rich_text sections are blocks across the message's text column, so a
// point right of a line hit-tests the block, and LayoutBlockFlow's
// PositionForPoint takes the nearest line by its block offset and the end
// of that line (InlineCursor::PositionForPointInInlineFormattingContext):
// a drag from mid-line to well past the right edge selects through the
// line's end, a drag below the last message to the end of the text, and
// a press past a line's end starts the selection at that end. Clack
// started no selection for a press right of the widest line in a row
// drawn natively (its body box was only as wide as its text), and the
// same in a plugin's tree that wraps the text in an inline element.
// Plain, patched (pass-through) and inline-wrapped, a one-block and a
// two-block message, the copied text checked. Synthetic text only.

const (
	sleOne = "1700000500.000100"
	sleTwo = "1700000501.000100"
)

// sleInlinePlugin wraps Blocks in a span, as a plugin that decorates the
// text inline would.
var sleInlinePlugin = pluginJS(`
class InlineBlocks extends TautPlugin {
  static id = 'InlineBlocks'
  static pluginName = 'Inline blocks (test)'
  static description = 'test: Blocks inside an inline element'
  static authors = ['clack']
  static category = 'messages'
  static defaultConfig = { enabled: true }
  start() {
    const R = React
    this.api.patchComponent('Blocks', (O) => (p) => R.createElement('span', { className: 'x-inline-blocks' }, R.createElement(O, p)))
  }
}
return InlineBlocks`)

func TestSelectLineEnd(t *testing.T) {
	for _, mode := range []string{"plain", "patched", "inline"} {
		t.Run(mode, func(t *testing.T) {
			e := sleEnv(t, mode)
			for _, c := range []struct {
				ts, sub, next         string
				toEnd, below, fromEnd string
			}{
				{sleOne, "rows", "all done", "ws written: 120 (data/meta)", "ws written: 120 (data/meta)\nall done\n", "\nal"},
				{sleTwo, "first", "second block", "rst block line one", "rst block line one\nshort\nsecond block text", "\nshort\nse"},
			} {
				p := e.selAtIn(c.ts, c.sub, 1)
				far := f32.Pt(880, p.Y) // well past the line's right end, inside the view
				if got, _ := e.sleDrag(p, far); got != c.toEnd {
					t.Errorf("%s %s: mid-line → past its end selected %q, want %q", mode, c.ts, got, c.toEnd)
				}
				got, b := e.sleDrag(p, f32.Pt(p.X, 695)) // below the last message
				if !strings.HasPrefix(got, c.below) || !strings.HasSuffix(got, "second block text") {
					t.Errorf("%s %s: mid-line → below the list selected %q, want %q… through the last message's end", mode, c.ts, got, c.below)
				}
				if b.key != sleTwo || b.off != e.row(sleTwo).rv.PlainLen() {
					t.Errorf("%s %s: below the list ended at %v, want the last message's end", mode, c.ts, b)
				}
				if got, _ := e.sleDrag(far, e.selAtIn(c.ts, c.next, 1)); got != c.fromEnd {
					t.Errorf("%s %s: a press past the line's end dragged to the next line selected %q, want %q", mode, c.ts, got, c.fromEnd)
				}
			}
		})
	}
}

// sleDrag presses at from, drags to to, releases, and returns what's
// selected and where the selection ends; then a click elsewhere clears it.
func (e *ctxEnv) sleDrag(from, to f32.Point) (string, selPoint) {
	e.selEvents(selMove(from, 0), selPress(from, 10*time.Millisecond), selDrag(from.Add(f32.Pt(6, 0)), 30*time.Millisecond),
		selDrag(to, 60*time.Millisecond), selRelease(to, 90*time.Millisecond))
	got, b := e.selected(), e.v.s.sel.b
	e.selEvents(selClicks(f32.Pt(5, 5), 1, 0)...)
	return got, b
}

// sleEnv shows a bot's three-line rich_text and a two-block message in
// #general: drawn natively ("plain"), under a pass-through plugin on
// Blocks, MessageText and MessageWrapper ("patched"), or with Blocks
// wrapped in an inline span ("inline").
func sleEnv(t *testing.T, mode string) *ctxEnv {
	t.Helper()
	one := shotRich(shotSection("Export started\nrows written: 120 (data/meta)\nall done"))
	two, _ := json.Marshal([]any{
		map[string]any{"type": "rich_text", "block_id": "a", "elements": []any{shotSection("first block line one\nshort")}},
		map[string]any{"type": "rich_text", "block_id": "b", "elements": []any{shotSection("second block text")}},
	})
	msgs := []slack.Message{
		{Type: "message", TS: sleOne, User: "UALICE", Text: "Export started\nrows written: 120 (data/meta)\nall done", Blocks: one},
		{Type: "message", TS: sleTwo, User: "UBOB", Text: "first block line one\nshort\nsecond block text", Blocks: two},
	}
	if mode == "plain" {
		return newCtxEnvIn(t, tGen, msgs)
	}
	app, _, tt, u, ph := pluginEnv(t)
	if mode == "inline" {
		install(t, tt, sleInlinePlugin)
		until(t, 5*time.Second, "the patch", func() {}, func() bool { return slackc.Patched("Blocks") })
	} else {
		install(t, tt, pwPlugin)
		until(t, 5*time.Second, "the patches", func() {}, func() bool {
			return slackc.Patched("Blocks") && slackc.Patched("MessageText") && slackc.Patched("MessageWrapper")
		})
	}
	app.S.SetLatest(tGen, msgs, false)
	e := &ctxEnv{t: t, h: &ctxHost{coreHost: ph}, now: time.Now()}
	e.v = NewChannelView(e.h, tGen)
	e.v.Preview = true
	until(t, 10*time.Second, "the rows laid out", e.frame, func() bool { return e.row(sleOne) != nil && e.row(sleTwo) != nil })
	// the rows are drawn through the plugin's trees: wait for them, or the
	// patched modes would pass on the native path alone
	want := "" // a tree per patched component the rows drew
	if mode == "inline" {
		want = "x-inline-blocks" // the span around Blocks
	}
	until(t, 10*time.Second, "the plugin's trees ("+want+")", func() { e.frame(); time.Sleep(20 * time.Millisecond) }, func() bool {
		u.mu.Lock()
		defer u.mu.Unlock()
		n := 0
		for _, tr := range u.trees {
			if strings.Contains(string(tr), want) {
				n++
			}
		}
		return n >= 2 // both messages' rows
	})
	for k := 0; k < 5; k++ {
		e.frame()
	}
	return e
}

// selAtIn is the view point in the middle of the rune after offset off
// of sub's first rune in message ts's plain text, found the way the list
// maps points (bodyRect, OffsetAt).
func (e *ctxEnv) selAtIn(ts, sub string, off int) f32.Point {
	e.t.Helper()
	s := e.v.s
	r := e.row(ts)
	top := s.pos[s.sel.keyIdx[ts]]
	pl := r.rv.TextRange(0, r.rv.PlainLen())
	i := strings.Index(pl, sub)
	if i < 0 {
		e.t.Fatalf("%q not in %q", sub, pl)
	}
	want := int32(i + off)
	for y := 1; y < r.bodyRect.Dy(); y += 2 {
		for x := 1; x < r.bodyRect.Dx(); x++ {
			p := f32.Pt(float32(x)+.5, float32(y)+.5)
			if r.rv.OffsetAt(p) == want+1 && r.rv.OffsetAt(p.Sub(f32.Pt(1, 0))) <= want {
				return p.Add(f32.Pt(float32(r.bodyRect.Min.X), float32(top+r.bodyRect.Min.Y)))
			}
		}
	}
	e.t.Fatalf("no point for %q+%d in %s (plain %q)", sub, off, ts, pl)
	return f32.Point{}
}

// Two things the text column's press band (a press right of a line
// starts a selection at its end) must leave alone (select-line-end's
// review, wf_89deec43-217).

// TestToolbarClickOverRowAbove: the hover toolbar of a grouped row, and
// of every row under Compact, sits 28px above its row, its buttons over
// the row above's last line. A click on Add reaction there is the
// button's: the picker opens and no selection starts (a drag would hide
// the toolbar before the click lands: Karim's α.136 "the buttons don't
// work").
func TestToolbarClickOverRowAbove(t *testing.T) {
	for _, mode := range []string{"grouped", "compact"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "compact" {
				setDense(t, true)
			}
			const ts1, ts2 = "1700000600.000100", "1700000630.000100"
			second := "UALICE" // the same sender half a minute later: a grouped row
			if mode == "compact" {
				second = "UBOB" // Compact: every row
			}
			e := newCtxEnvIn(t, tGen, []slack.Message{
				{Type: "message", TS: ts1, User: "UALICE", Text: "a line the toolbar of the next row covers"},
				{Type: "message", TS: ts2, User: second, Text: "the row whose toolbar is up"},
			})
			s := e.v.s
			p := e.hoverToolbar(t, ts2, tbAddReact)
			i, r, local := s.rowAt(p)
			if i < 0 || s.items[i].key != ts1 || r == nil || local.Y < 0 || int(local.Y) >= r.bodyRect.Dy() || local.X < 0 || int(local.X) > r.selW {
				t.Fatalf("Add reaction at %v isn't over the row above's text (row %d, local %v): the test proves nothing", p, i, local)
			}
			n := len(e.h.overlays)
			// a real click: the press in one frame, the release frames
			// later (a drag started by the press hides the toolbar between)
			e.clock += time.Second
			pr := selPress(p, 0)
			pr.Time += e.clock
			e.r.Queue(pr)
			for k := 0; k < 3; k++ {
				e.frame()
			}
			rl := selRelease(p, 0)
			rl.Time = pr.Time + 80*time.Millisecond
			e.r.Queue(rl)
			for k := 0; k < 3; k++ {
				e.frame()
			}
			if len(e.h.overlays) != n+1 {
				t.Errorf("a click on Add reaction opened %d overlays, want the reaction picker", len(e.h.overlays)-n)
			}
			if s.sel.active || s.sel.dragging {
				t.Errorf("the click on the toolbar started a selection (active %v, dragging %v)", s.sel.active, s.sel.dragging)
			}
		})
	}
}

// TestClickRightOfTextKeepsTyping: a click in the blank right of a
// message's line, then typing: the text goes to the conversation's input
// (the list's hand-off, SetSteal), as Slack's document keydown steals a
// printable key into it. The press gave the list's selection the focus,
// whose keys dropped what was typed.
func TestClickRightOfTextKeepsTyping(t *testing.T) {
	const ts = "1700000700.000100"
	e := newCtxEnvIn(t, tGen, []slack.Message{{Type: "message", TS: ts, User: "UALICE", Text: "short line"}})
	var typed string
	e.v.SetSteal(func(gtx layout.Context, text string, keys []key.Event) event.Tag {
		typed += text
		return nil
	})
	r := e.row(ts)
	p := e.selAtIn(ts, "short", 1)
	far := f32.Pt(float32(r.bodyRect.Min.X+r.selW-10), p.Y)
	if int(far.X) <= r.bodyRect.Max.X+4 {
		t.Fatalf("the press at %v isn't right of the text (body %v): the test proves nothing", far, r.bodyRect)
	}
	e.selEvents(selClicks(far, 1, 0)...)
	for _, c := range "thanks" {
		e.r.Queue(key.EditEvent{Text: string(c)})
	}
	for k := 0; k < 3; k++ {
		e.frame()
	}
	if typed != "thanks" {
		t.Errorf("typing after the click gave the input %q, want %q", typed, "thanks")
	}
}

// Round 3's review, a MINOR: a press and a drag on a video player (its
// scrubber, its volume) also started the list's text selection, which
// then grew across rows and auto-scrolled at the list's edges. On the
// round-3 head (0cbe7e63) these run the same way.

// tileMedia takes a lone video's tile and draws nothing on it.
type tileMedia struct{}

func (tileMedia) MediaTile(f *richtext.File, files int, overflow bool) bool {
	return f != nil && f.IsVideo && files == 1 && !overflow
}

func (tileMedia) LayoutMedia(gtx layout.Context, s richview.MediaSlot) layout.Dimensions {
	return layout.Dimensions{Size: gtx.Constraints.Max}
}

// mediaClickHost is the click tests' host whose rows have players.
type mediaClickHost struct{ *fileClickHost }

func (mediaClickHost) MessageMedia(pane, ch, ts string, h MediaRowHost) richview.Media {
	return tileMedia{}
}

func TestVideoTilePressStartsNoSelection(t *testing.T) {
	fs := filesFake(t)
	app, _ := newTestApp(t)
	filesSeed(fs)(app.S)
	h := mediaClickHost{&fileClickHost{coreHost: coreHost{app: app, th: theme.New(false)}}}
	cv := NewChannelView(h, fakeslack.FilesChannelID)
	cv.Preview = true
	var r input.Router
	ops := new(op.Ops)
	now := time.Now()
	size := image.Pt(1600, 9000)
	frame := func() {
		ops.Reset()
		now = now.Add(20 * time.Millisecond)
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(size), Now: now, Source: r.Source()}
		cv.Layout(gtx)
		r.Frame(ops)
	}
	var tile image.Rectangle
	until(t, 8*time.Second, "the video's tile", frame, func() bool {
		for _, fr := range cv.FileRects() {
			if fr.File.IsVideo && fr.File.ID == fakeslack.FilesVideoID {
				// the lone video's message: its only file
				n := 0
				for _, o := range cv.FileRects() {
					if o.TS == fr.TS {
						n++
					}
				}
				if n == 1 {
					tile = fr.R
					return true
				}
			}
		}
		return false
	})
	for k := 0; k < 6; k++ {
		frame()
	}
	c := tile.Min.Add(tile.Max).Div(2)
	at := 2 * time.Second
	pt := func(p image.Point) f32.Point { return f32.Pt(float32(p.X), float32(p.Y)) }
	r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt(c), Time: at},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt(c), Time: at + time.Millisecond},
		// a move with the button held: the router makes it the drag
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt(c.Sub(image.Pt(0, 200))), Time: at + 50*time.Millisecond},
	)
	frame()
	frame()
	if cv.s.sel.dragging {
		t.Error("a press on the video's tile started the list's text selection")
	}
	r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt(c.Sub(image.Pt(0, 200))), Time: at + 80*time.Millisecond})
	frame()
}
