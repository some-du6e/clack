package blockkit

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// A slim plan task's caret (TaskItem 3fJq): .taskHeaderSlim is a
// fit-content flex row (padding 4px 0, gap 4px) and .taskHeaderCaret sits
// align-self start with margin-top 6px, so its 13px box starts 10px into
// the header and centres on the title's x-height; a wrapped title takes
// the whole width, the caret after it (the header's box, and its hit
// area, is the full width).

// inkCenterY is the darkness-weighted row of the ink in r (on white).
func inkCenterY(img *image.RGBA, r image.Rectangle) (float64, bool) {
	var sum, wsum float64
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := img.RGBAAt(x, y)
			lum := (299*int(c.R) + 587*int(c.G) + 114*int(c.B)) / 1000
			if d := 255 - lum; d > 40 {
				sum += float64(d)
				wsum += float64(d) * float64(y)
			}
		}
	}
	if sum == 0 {
		return 0, false
	}
	return wsum / sum, true
}

func TestAgentTaskCaretPlace(t *testing.T) {
	h := &agentHost{th: theme.New(false)}
	now := time.Now().Add(time.Hour) // see TestAgentTaskShowMore
	shot := func(fx, block string) (*agentShot, *op.Ops) {
		m := agentMsg(t, fx)
		s := newAgentShot(h, m)
		st := s.rows[0].me.agentState()
		st.open["plan\x00"+block] = true
		st.open["task\x00"+block+"\x00t1"] = false // the header alone
		var ops *op.Ops
		for i := 0; i < 3; i++ {
			now = now.Add(100 * time.Millisecond)
			ops = s.frame(560, 300, now)
		}
		return s, ops
	}

	// wrapped: the header is the whole width (no GPU needed)
	s, _ := shot("plan-caret-wrap", "p9")
	sl := s.rows[0].v.ElementSlots()[0]
	cw := sl.Dx() - 20 // the step gutter (12px) and its 8px gap
	tp := s.rows[0].me.agentState().taps["task\x00p9\x00t1"]
	if tp == nil || tp.sz.X != cw {
		w := -1
		if tp != nil {
			w = tp.sz.X
		}
		t.Errorf("a wrapped title's header is %dpx wide, want the whole %dpx (the caret after the title's box)", w, cw)
	}

	// one line: the caret on the title's x-height (on a GPU)
	s, ops := shot("plan-caret", "p8")
	img := pixeltest.Render(t, 560, 300, ops)
	sl = s.rows[0].v.ElementSlots()[0].Add(s.rows[0].at)
	cx := sl.Min.X + 20
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	titleW := measure(gtx, h.th, 13, font.Normal, "run some scans")
	y0, y1 := sl.Min.Y+21, sl.Max.Y // under the plan's toggle line
	tc, ok1 := inkCenterY(img, image.Rect(cx, y0, cx+titleW, y1))
	cc, ok2 := inkCenterY(img, image.Rect(cx+titleW+3, y0, cx+titleW+4+13+2, y1))
	if !ok1 || !ok2 {
		t.Fatalf("no ink: title %v caret %v (slot %v)", ok1, ok2, sl)
	}
	if d := cc - tc; d < -2 || d > 2 {
		t.Errorf("caret centred at y %.1f, the title's x-height at %.1f (%+.1fpx): want the caret 10px into the header, on the title", cc, tc, d)
	}
}

// The slim toggle line's caret is an atomic inline (inline-flex): when the
// plan's title fits its line but the caret doesn't, the caret breaks onto
// a line of its own and the bar grows a line, instead of running past the
// block's edge where its clip hides it.

func TestAgentToggleCaretBreaks(t *testing.T) {
	h := &agentHost{th: theme.New(false)}
	gtx0 := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	titleW := measure(gtx0, h.th, 13, font.Normal, "Thinking completed") // plan-complete's title
	height := func(w int) int {
		m := agentMsg(t, "plan-complete")
		me := MessageElements(h, &m)
		v := richview.New(m.Doc, richview.Options{Elements: me})
		st := styleFor(h.th, nil)
		var r input.Router
		var hgt int
		for i := 0; i < 2; i++ {
			ops := new(op.Ops)
			gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Now: time.Now(),
				Constraints: layout.Constraints{Max: image.Pt(w, 400)}, Source: r.Source()}
			v.Layout(gtx, st, &surfHandler{h: h})
			r.Frame(ops)
			if sl := v.ElementSlots(); len(sl) > 0 {
				hgt = sl[0].Dy()
			}
		}
		return hgt
	}
	roomy := height(480)
	tight := height(20 + titleW + 8) // the title fits, the caret's 4+13px don't
	if tight <= roomy {
		t.Errorf("caret without room: the bar is %dpx, as tall as with room (%dpx): want the caret on a line of its own", tight, roomy)
	}
}

// captureTaskIcons records the task icons drawn (agentIconHook) until the
// test ends. The red-evidence commit replaces this file with a stub that
// records nothing.
func captureTaskIcons(t *testing.T) *[]string {
	got := &[]string{}
	agentIconHook = func(name string) { *got = append(*got, name) }
	t.Cleanup(func() { agentIconHook = nil })
	return got
}

// The slim ToggleBar's status icon sits as Slack's .toggleBarIconInline
// does (vertical-align middle, top -.5px): its middle half the title's
// x-height over the baseline. Clack centred it on the 19.5px line, about
// 2px too high (Karim, 2026-11-24: "this icon seems misaligned", a failed
// task's warning triangle above its title). Drawn, in each state, at zoom
// 0 and +1 (1.1x).

func TestAgentToggleIconAlignsWithTitle(t *testing.T) {
	for _, name := range []string{"plan-error", "plan-complete", "plan-in-progress"} {
		for _, scale := range []float32{1, 1.1} {
			t.Run(fmt.Sprintf("%s/%.1fx", name, scale), func(t *testing.T) {
				icon, text, ok := toggleLineInk(t, name, scale)
				if !ok {
					t.Fatal("no toggle line drawn")
				}
				// .toggleBarIconInline's top -.5px lifts the box over the
				// x-height middle; the glyphs' ink sits within a dp of
				// their box's middle (the triangle's about .75px over it)
				want := text - 0.5*float64(scale)
				if d := math.Abs(icon - want); d > float64(scale) {
					t.Errorf("the icon's middle is %.1fpx from where Slack puts it, half a dp over the title's x-height middle (icon %.1f, text %.1f), want within 1dp", d, icon, text)
				}
			})
		}
	}
}

// toggleLineInk draws fixture name's message on white at scale and returns
// the slim toggle bar's first line's icon middle (its ink's) and the
// title's x-height middle (the commonest top and bottom of its letters'
// ink: the x-height and the baseline), in px.
func toggleLineInk(t *testing.T, name string, scale float32) (icon, text float64, ok bool) {
	t.Helper()
	h := &agentHost{th: theme.New(false)} // no core: slim
	m := agentMsg(t, name)
	me := MessageElements(h, &m)
	v := richview.New(m.Doc, richview.Options{Elements: me})
	st := styleFor(h.th, nil)
	const w, hgt = 520, 300
	var r input.Router
	var ops *op.Ops
	var slot image.Rectangle
	now := time.Now().Add(time.Hour)
	for i := 0; i < 3; i++ {
		ops = new(op.Ops)
		paint.FillShape(ops, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}, clip.Rect{Max: image.Pt(w, hgt)}.Op())
		now = now.Add(100 * time.Millisecond)
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}, Now: now,
			Constraints: layout.Constraints{Max: image.Pt(w, hgt)}, Source: r.Source()}
		v.Layout(gtx, st, &surfHandler{h: h})
		r.Frame(ops)
		if sl := v.ElementSlots(); len(sl) > 0 {
			slot = sl[0]
		}
	}
	if slot.Empty() {
		return 0, 0, false
	}
	img := pixeltest.Render(t, w, hgt, ops)
	px := func(v float32) int { return int(v*scale + 0.5) }
	if dir := os.Getenv("BK_AGENT_SHOTS_DIR"); dir != "" { // the agents area's shot
		if f, err := os.Create(filepath.Join(dir, fmt.Sprintf("agent-toggle-icon-%s-%.1fx.png", name, scale))); err == nil {
			_ = png.Encode(f, img.SubImage(slot.Inset(-px(8))))
			_ = f.Close()
		}
	}
	y0, y1 := slot.Min.Y, slot.Min.Y+px(19.5)
	ink := func(x, y, min int) bool {
		c := img.RGBAAt(x, y)
		return int(255-c.R)+int(255-c.G)+int(255-c.B) > min
	}
	inked := func(x, y int) bool { return ink(x, y, 150) }
	lo, hi := -1, -1
	for y := y0; y < y1; y++ {
		for x := slot.Min.X; x < slot.Min.X+px(12); x++ {
			if ink(x, y, 60) { // the spinner's faint track too: its arcs alone turn
				if lo < 0 {
					lo = y
				}
				hi = y
			}
		}
	}
	if lo < 0 {
		return 0, 0, false
	}
	tops, bots := map[int]int{}, map[int]int{}
	for x := slot.Min.X + px(20); x < min(slot.Max.X, slot.Min.X+px(200)); x++ {
		t0, b0 := -1, -1
		for y := y0; y < y1; y++ {
			if inked(x, y) {
				if t0 < 0 {
					t0 = y
				}
				b0 = y
			}
		}
		if t0 >= 0 {
			tops[t0]++
			bots[b0]++
		}
	}
	mode := func(m map[int]int) int {
		best, n := -1, -1
		for k, c := range m {
			if c > n || c == n && k < best {
				best, n = k, c
			}
		}
		return best
	}
	if len(tops) == 0 {
		return 0, 0, false
	}
	return float64(lo+hi+1) / 2, float64(mode(tops)+mode(bots)+1) / 2, true
}

// A plan task's own icon (TaskItem's TaskIcon, IDPB): a Block Kit icon
// name Slack knows (Qw/u deriveIconName) draws instead of the task's
// status glyph, unless the task is running or failed; an unknown name or
// a stray shape keeps the glyph, and never costs the block. Both looks.

func TestAgentTaskIcons(t *testing.T) {
	want := "rocket bug emoji-objects" // t1, t2, t5: the running, failed, unknown and string ones draw their glyphs
	for _, look := range []struct {
		name string
		h    *agentHost
	}{{"slim", &agentHost{th: theme.New(false)}}, {"cards", cardHost(false, "off")}} {
		got := captureTaskIcons(t)
		m := agentMsg(t, "plan-icons")
		s := newAgentShot(look.h, m)
		st := s.rows[0].me.agentState()
		st.open["plan\x00p7"] = true
		now := time.Now().Add(time.Hour)
		s.frame(560, 900, now)
		*got = (*got)[:0] // the next frame only draws (the first one measured too)
		s.frame(560, 900, now.Add(100*time.Millisecond))
		if g := strings.Join(*got, " "); g != want {
			t.Errorf("%s: task icons drawn %q, want %q", look.name, g, want)
		}
		bt := agentButton(&s.rows[0].m, 0)
		b := s.rows[0].me.agentBlock(&bt)
		if b == nil || len(b.Tasks) != 7 {
			t.Errorf("%s: the plan with a string icon didn't parse whole: %+v", look.name, b)
		}
	}
}

// setIndicatorActive makes the window active or not for the spinners
// until the test ends. The red-evidence commit replaces this file with a
// stub that does nothing (a9cebac9's spinners always ask for frames).
func setIndicatorActive(t *testing.T, active bool) {
	prev := IndicatorActive
	IndicatorActive = func() bool { return active }
	t.Cleanup(func() { IndicatorActive = prev })
}

// A running plan's spinner asks for its next frame (33ms) only while the
// window is active, as ui's indicatorFrame does for every working agent's
// indicator: an inactive window's spinners hold still.

func TestAgentSpinnerInactiveWindow(t *testing.T) {
	h := &agentHost{th: theme.New(false)}
	s := newAgentShot(h, agentMsg(t, "plan-in-progress"))
	now := time.Now().Add(time.Hour)
	setIndicatorActive(t, false)
	s.frame(560, 300, now)
	s.r.WakeupTime() // read what the first frame asked for
	s.frame(560, 300, now.Add(100*time.Millisecond))
	if at, ok := s.r.WakeupTime(); ok {
		t.Errorf("an inactive window's spinner asked for a frame (+%v)", at.Sub(now))
	}
	setIndicatorActive(t, true)
	s.frame(560, 300, now.Add(200*time.Millisecond))
	if _, ok := s.r.WakeupTime(); !ok {
		t.Errorf("an active window's spinner asked for no frame")
	}
}

// A slim plan task's or task card's content as Slack's TaskItem draws it:
// details and output past 3 lines or 250 characters cut, with Show more
// (TruncatedBlocks), clicked through Gio's router; and the MCP task card
// that closes when its task is done
// (slackbot_mcp_tasks_card_auto_collapse_when_complete). Shots go to
// BK_AGENT_SHOTS_DIR (agent-slim-content-{light,dark}.png). Only helpers
// that predate the fix, so the file also runs against the old code.

// drawnLabels collects what theme.Text draws (labels, not message bodies).
type drawnLabels struct{ s []string }

func captureLabels(t *testing.T) *drawnLabels {
	d := &drawnLabels{}
	theme.DrawHook = func(s string) { d.s = append(d.s, s) }
	t.Cleanup(func() { theme.DrawHook = nil })
	return d
}

func (d *drawnLabels) count(s string) int {
	n := 0
	for _, x := range d.s {
		if x == s {
			n++
		}
	}
	return n
}

// viewTexts is the text of each of the message's rich text views that
// starts with prefix.
func viewTexts(st *agentState, prefix string) []string {
	var out []string
	for _, at := range st.views {
		if at == nil || at.view == nil || at.view.v == nil {
			continue
		}
		v := at.view.v
		if s := strings.TrimSpace(v.TextRange(0, v.PlainLen())); strings.HasPrefix(s, prefix) {
			out = append(out, s)
		}
	}
	return out
}

// hoverFind moves the pointer down the column at x, a frame a step, until
// the tap at key reports the hover: where the tap is drawn.
func (s *agentShot) hoverFind(st *agentState, key string, x, y0, y1, w, hgt int, now time.Time) (image.Point, bool) {
	for y := y0; y < y1; y += 2 {
		s.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(x), float32(y))})
		s.frame(w, hgt, now)
		if tp := st.taps[key]; tp != nil && tp.g.Hovered() {
			return image.Pt(x, y), true
		}
	}
	return image.Point{}, false
}

// slotH is the height of the row's first element slot as last drawn.
func slotH(t *testing.T, r *agentRow) int {
	t.Helper()
	sl := r.v.ElementSlots()
	if len(sl) == 0 {
		t.Fatal("no element slot")
	}
	return sl[0].Dy()
}

func TestAgentTaskShowMore(t *testing.T) {
	drawn := captureLabels(t)
	h := &agentHost{th: theme.New(false)} // no core: slim, as the account
	m := agentMsg(t, "plan-long-details")
	s := newAgentShot(h, m)
	row := s.rows[0]
	st := row.me.agentState()
	st.open["plan\x00p5"] = true
	const w, hgt = 560, 900
	// Slot sizes are measured on the wall clock (Message.scratch) and drawn
	// on the frame's: frames an hour ahead end every height transition in
	// a few frames, however slow the runner.
	now := time.Now().Add(time.Hour)
	tick := func(n int) {
		for i := 0; i < n; i++ {
			now = now.Add(100 * time.Millisecond)
			if i == n-1 {
				drawn.s = nil // the labels of the last frame
			}
			s.frame(w, hgt, now)
		}
	}
	// two frames: the first also measures the slot, and theme.DrawHook
	// sees that pass's labels too
	tick(2)
	// the long details and the five-line ones are cut; "All green." isn't
	if n := drawn.count("Show more"); n != 2 {
		t.Errorf("Show more drawn %d times, want 2 (labels %q)", n, drawn.s)
	}
	long := fakeslack.AgentLongDetail
	cut := strings.TrimRight(long[:250], " ") + "\u2026"
	if got := viewTexts(st, long[:40]); len(got) != 1 || got[0] != cut {
		t.Errorf("long details drawn as %q, want the first 250 characters and an ellipsis %q", got, cut)
	}
	if got := viewTexts(st, "Opened the fixture."); len(got) != 1 || got[0] != "Opened the fixture.\nFound the start date.\nIt is a year early." {
		t.Errorf("five-line details drawn as %q, want their first three lines (no ellipsis)", got)
	}
	closedH := slotH(t, row)

	// Show more under the long details: the whole text and Show less
	sl := row.v.ElementSlots()[0].Add(row.at)
	moreKey := "task\x00p5\x00t1\x00d\x00more"
	p, ok := s.hoverFind(st, moreKey, sl.Min.X+20+12, sl.Min.Y, sl.Max.Y, w, hgt, now)
	if !ok {
		t.Fatalf("no Show more tap under the long details (slot %v)", sl)
	}
	s.click(p)
	tick(6) // the height transition, then a frame that measures and one that only draws
	if n, m := drawn.count("Show less"), drawn.count("Show more"); n != 1 || m != 1 {
		t.Errorf("after Show more: Show less %d, Show more %d, want 1 and 1 (the other task's)", n, m)
	}
	if got := viewTexts(st, long[:40]); !containsStr(got, long) {
		t.Errorf("after Show more the details are %q, want the whole text", got)
	}
	openH := slotH(t, row)
	if openH <= closedH {
		t.Errorf("Show more: slot %d, not taller than the cut %d", openH, closedH)
	}

	// Show less cuts it again
	sl2 := row.v.ElementSlots()[0].Add(row.at)
	p, ok = s.hoverFind(st, moreKey, sl2.Min.X+20+12, sl2.Min.Y, sl2.Max.Y, w, hgt, now)
	if !ok {
		t.Fatal("no Show less tap")
	}
	s.click(p)
	tick(6) // the height transition, then a frame that measures and one that only draws
	if n := drawn.count("Show more"); n != 2 {
		t.Errorf("after Show less: Show more drawn %d times, want 2", n)
	}
	if got := slotH(t, row); got != closedH {
		t.Errorf("after Show less: slot %d, want the cut %d", got, closedH)
	}

	// open it, close the plan and open it again: TaskItem remounts, cut
	p, _ = s.hoverFind(st, moreKey, sl.Min.X+20+12, sl.Min.Y, sl.Max.Y, w, hgt, now)
	s.click(p)
	tick(6) // the height transition, then a frame that measures and one that only draws
	toggle := image.Pt(sl.Min.X+24, sl.Min.Y+9)
	s.click(toggle)
	tick(6)
	s.click(toggle)
	tick(6)
	if n, l := drawn.count("Show more"), drawn.count("Show less"); n != 2 || l != 0 {
		t.Errorf("plan reopened: Show more %d, Show less %d, want 2 and 0 (TaskItem starts over)", n, l)
	}
	if got := slotH(t, row); got != closedH {
		t.Errorf("plan reopened: slot %d, want the cut %d", got, closedH)
	}
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// mcpHost is a slim host whose core has
// slackbot_mcp_tasks_card_auto_collapse_when_complete in group.
func mcpHost(dark bool, group string) *agentHost {
	app := core.New(slack.New(slack.Creds{Token: "xoxc-test", UserID: "U1", Team: "T1"}), store.New(""))
	app.SetExperimentGroup("agent_streaming_slimmer_task_cards", "on")
	app.SetExperimentGroup("slackbot_mcp_tasks_card_auto_collapse_when_complete", group)
	return &agentHost{app: app, th: theme.New(dark)}
}

// streamTo is m with fixture name's blocks: the stream's next update of
// the same message (same ts, so the same block state).
func streamTo(t *testing.T, m core.Message, name string) core.Message {
	t.Helper()
	n := agentMsg(t, name)
	n.TS = m.TS
	return n
}

func TestAgentMCPCardAutoCollapse(t *testing.T) {
	const w, hgt = 560, 400
	const closedMax = 30 // the 19.5px toggle line and its margin
	run := func(group string, toggles int, done string) (running, settled, mid int) {
		h := mcpHost(false, group)
		m := agentMsg(t, "task-card-mcp-running")
		s := newAgentShot(h, m)
		now := time.Now().Add(time.Hour) // see TestAgentTaskShowMore
		tick := func(n int) {
			for i := 0; i < n; i++ {
				now = now.Add(100 * time.Millisecond)
				s.frame(w, hgt, now)
			}
		}
		tick(2)
		running = slotH(t, s.rows[0])
		sl := s.rows[0].v.ElementSlots()[0].Add(s.rows[0].at)
		for i := 0; i < toggles; i++ {
			s.click(image.Pt(sl.Min.X+30, sl.Min.Y+9))
			tick(6)
		}
		// the stream's update: same message, the task done
		s.rows[0].m = streamTo(t, m, done)
		me := MessageElements(h, &s.rows[0].m)
		s.rows[0].me = me
		s.rows[0].v.Set(s.rows[0].m.Doc, richview.Options{Elements: me})
		now = now.Add(16 * time.Millisecond)
		s.frame(w, hgt, now)
		mid = slotH(t, s.rows[0])
		tick(6)
		settled = slotH(t, s.rows[0])
		return
	}
	running, settled, mid := run("on", 0, "task-card-mcp-done")
	if running < 40 {
		t.Errorf("running MCP card: slot %d, want it open", running)
	}
	if settled > closedMax {
		t.Errorf("MCP card done: slot %d, want it closed (at most %d)", settled, closedMax)
	}
	if mid <= settled {
		t.Errorf("MCP card done: the first frame is %d, want the .25s height transition from %d", mid, running)
	}
	// opened and closed by the viewer: left as they had it
	if r, sd, _ := run("on", 2, "task-card-mcp-done"); sd != r {
		t.Errorf("toggled MCP card done: slot %d, want it still open (%d)", sd, r)
	}
	// without the experiment it stays open
	if r, sd, _ := run("off", 0, "task-card-mcp-done"); sd != r {
		t.Errorf("experiment off, MCP card done: slot %d, want it still open (%d)", sd, r)
	}

	// already done when first drawn: closed; without the experiment open
	for _, c := range []struct {
		group string
		open  bool
	}{{"on", false}, {"off", true}, {"", true}} {
		h := mcpHost(false, c.group)
		m := agentMsg(t, "task-card-mcp-done")
		s := newAgentShot(h, m)
		s.frame(w, hgt, time.Now().Add(time.Hour))
		got := slotH(t, s.rows[0]) > closedMax
		if got != c.open {
			t.Errorf("group %q: a done MCP card starts open=%v, want %v", c.group, got, c.open)
		}
	}
}

// A plan the app updates (chat.update, the same block) while it is open
// grows to its new height with .block's .25s height transition from the
// height on screen, as Slack's ExpandableContent does, instead of jumping;
// collapsed, a title that wraps anew does the same. The toggle's own
// transition is the same rule.
func TestAgentPlanUpdateTransition(t *testing.T) {
	const w, hgt = 560, 600
	for _, c := range []struct {
		name     string
		open     bool
		from, to string
	}{
		{"open", true, "plan-grow-1", "plan-grow-2"},
		{"collapsed", false, "plan-grow-1", "plan-grow-title"},
	} {
		h := &agentHost{th: theme.New(false)}
		m := agentMsg(t, c.from)
		s := newAgentShot(h, m)
		if c.open {
			s.rows[0].me.agentState().open["plan\x00p6"] = true
		}
		now := time.Now().Add(time.Hour) // see TestAgentTaskShowMore
		tick := func(n int) {
			for i := 0; i < n; i++ {
				now = now.Add(100 * time.Millisecond)
				s.frame(w, hgt, now)
			}
		}
		tick(2)
		before := slotH(t, s.rows[0])
		r := s.rows[0]
		r.m = streamTo(t, m, c.to)
		r.me = MessageElements(h, &r.m)
		r.v.Set(r.m.Doc, richview.Options{Elements: r.me})
		now = now.Add(16 * time.Millisecond)
		s.frame(w, hgt, now)
		first := slotH(t, r)
		tick(6)
		after := slotH(t, r)
		if after <= before {
			t.Errorf("%s: the update left the plan %dpx tall, was %d: want it taller", c.name, after, before)
		}
		if first != before {
			t.Errorf("%s: the frame after the update is %dpx, want the %dpx on screen (the transition to %d starts there)", c.name, first, before, after)
		}
	}
}

// TestAgentSlimContentShots: a plan's cut details with Show more, the
// same plan with its long details shown in full (Show less), the running
// MCP card and the same card once done, and the plan the app updates
// (open, then grown; collapsed, then its title wrapped), settled.
func TestAgentSlimContentShots(t *testing.T) {
	for _, dark := range []bool{false, true} {
		h := mcpHost(dark, "on")
		cut, full := agentMsg(t, "plan-long-details"), agentMsg(t, "plan-long-details")
		running, done := agentMsg(t, "task-card-mcp-running"), agentMsg(t, "task-card-mcp-running")
		grow, wrap := agentMsg(t, "plan-grow-1"), agentMsg(t, "plan-grow-1")
		s := newAgentShot(h, cut, full, running, done, grow, wrap)
		for _, i := range []int{0, 1} {
			s.rows[i].me.agentState().open["plan\x00p5"] = true
		}
		s.rows[4].me.agentState().open["plan\x00p6"] = true
		s.rows[1].me.agentState().open["task\x00p5\x00t1\x00d\x00more"] = true
		const w, hgt = 560, 1400
		now := time.Now().Add(time.Hour) // see TestAgentTaskShowMore
		var ops *op.Ops
		for i := 0; i < 2; i++ {
			now = now.Add(100 * time.Millisecond)
			ops = s.frame(w, hgt, now)
		}
		for i, to := range map[int]string{3: "task-card-mcp-done", 4: "plan-grow-2", 5: "plan-grow-title"} {
			r := s.rows[i]
			r.m = streamTo(t, r.m, to)
			r.me = MessageElements(h, &r.m)
			r.v.Set(r.m.Doc, richview.Options{Elements: r.me})
		}
		for i := 0; i < 6; i++ {
			now = now.Add(100 * time.Millisecond)
			ops = s.frame(w, hgt, now)
		}
		img := pixeltest.Render(t, w, hgt, ops)
		if dir := os.Getenv("BK_AGENT_SHOTS_DIR"); dir != "" {
			name := "agent-slim-content-light.png"
			if dark {
				name = "agent-slim-content-dark.png"
			}
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			_ = png.Encode(f, img)
			_ = f.Close()
		}
	}
}

// taskStateKey is the open-state key of the plan block's task id at index
// i. The red-evidence commit replaces this file with a stub giving the
// old block/task_id/index key.
func taskStateKey(block, id string, i int) string { return "task\x00" + block + "\x00" + id }

// A plan task's state follows its task_id (Slack's PlanTaskList keys its
// items by task_id): a task the viewer closed stays closed when the app's
// update puts another task ahead of it.

func TestAgentTaskStateFollowsTaskID(t *testing.T) {
	h := &agentHost{th: theme.New(false)}
	now := time.Now().Add(time.Hour) // see TestAgentTaskShowMore
	tick := func(s *agentShot, n int) {
		for i := 0; i < n; i++ {
			now = now.Add(100 * time.Millisecond)
			s.frame(560, 600, now)
		}
	}
	// the reference: the updated plan with every task open
	ref := newAgentShot(h, agentMsg(t, "plan-follow-2"))
	ref.rows[0].me.agentState().open["plan\x00p10"] = true
	tick(ref, 3)
	allOpen := slotH(t, ref.rows[0])

	m := agentMsg(t, "plan-follow-1")
	s := newAgentShot(h, m)
	st := s.rows[0].me.agentState()
	st.open["plan\x00p10"] = true
	st.open[taskStateKey("p10", "t2", 1)] = false // the viewer closed "Ran the smoke tests"
	tick(s, 3)
	r := s.rows[0]
	r.m = streamTo(t, m, "plan-follow-2") // t0 goes in ahead of it
	r.me = MessageElements(h, &r.m)
	r.v.Set(r.m.Doc, richview.Options{Elements: r.me})
	tick(s, 6)
	if got := slotH(t, r); got >= allOpen {
		t.Errorf("after the update the plan is %dpx, as tall as with every task open (%dpx): the closed task opened again when it moved", got, allOpen)
	}
}

// Agent blocks (agent.go): parsing and Slack's status rules, the
// blocks.actions payloads, slot sizes for every state (collapsed, open,
// streaming), a real click through Gio's router to fakeslack's
// blocks.actions, and light/dark screenshots (BK_AGENT_SHOTS_DIR, the
// bk-agent-shots workflow). Synthetic fixtures only (fakeslack/agents.go).

type agentHost struct {
	app *core.App
	th  *theme.Theme
}

func (h *agentHost) Core() *core.App                           { return h.app }
func (h *agentHost) Theme() *theme.Theme                       { return h.th }
func (h *agentHost) Images() *imgcache.Cache                   { return nil }
func (h *agentHost) Invalidate()                               {}
func (h *agentHost) Navigate(string)                           {}
func (h *agentHost) OpenThread(string, string)                 {}
func (h *agentHost) CloseSecondary()                           {}
func (h *agentHost) ShowOverlay(popups.Overlay)                {}
func (h *agentHost) OpenEmojiPicker(image.Point, func(string)) {}
func (h *agentHost) OpenProfile(image.Point, string)           {}
func (h *agentHost) OpenMessageMenu(image.Point, core.Message) {}
func (h *agentHost) OpenLightbox(richtext.Image, core.Message) {}
func (h *agentHost) Toast(string)                              {}

var agentTS = 0

// agentMsg is fixture name as a core message with a fresh ts.
func agentMsg(t *testing.T, name string) core.Message {
	t.Helper()
	fx, ok := fakeslack.AgentFixtures()[name]
	if !ok {
		t.Fatalf("no fixture %q", name)
	}
	return agentMsgOf(t, fx, "completed")
}

func agentMsgOf(t *testing.T, blocks []any, streaming string) core.Message {
	t.Helper()
	agentTS++
	raw, _ := json.Marshal(blocks)
	ts := "1762520000." + strings.Repeat("0", 6-len(itoa(agentTS))) + itoa(agentTS)
	sm := slack.Message{TS: ts, User: fakeslack.AgentUserID, BotID: fakeslack.AgentBotID, Blocks: raw, ThreadTS: fakeslack.AgentThreadTS,
		StreamingState: streaming, BotProfile: &slack.BotProfile{ID: fakeslack.AgentBotID, AppID: fakeslack.AgentAppID, UserID: fakeslack.AgentUserID}}
	return core.Message{TS: ts, Channel: fakeslack.AgentChannelID, User: sm.User, BotID: sm.BotID, ThreadTS: sm.ThreadTS,
		Blocks: raw, StreamingState: streaming, Doc: richtext.FromMessage(nilResolver{}, &sm),
		BotProfile: &core.BotProfile{ID: fakeslack.AgentBotID, AppID: fakeslack.AgentAppID, UserID: fakeslack.AgentUserID}}
}

func TestAgentParseAndStatus(t *testing.T) {
	fx := fakeslack.AgentFixtures()
	cases := []struct {
		name, status, title string
	}{
		{"plan-complete", StatusComplete, "Thinking completed"},
		{"plan-in-progress", StatusInProgress, "Thinking…"},
		{"plan-error", StatusError, "Couldn't finish"},
		{"plan-untitled", StatusInProgress, "Summarise what I found"},
		{"task-card-pending", StatusComplete, "Queue the build"}, // Slack: neither in progress nor errored shows complete
		{"task-card-in-progress", StatusInProgress, "Running the tests"},
		{"task-card-complete", StatusComplete, "Searched the web"},
		{"task-card-error", StatusError, "Deploy failed"},
	}
	for _, c := range cases {
		raw, _ := json.Marshal(fx[c.name][0])
		b, ok := ParseAgentBlock(raw)
		if !ok {
			t.Fatalf("%s: not parsed", c.name)
		}
		var st, title string
		if b.Type == "plan" {
			st, title = PlanStatus(b.Tasks), PlanTitle(b)
		} else {
			st, title = CardStatus(b.Status), b.Title
		}
		if st != c.status || title != c.title {
			t.Errorf("%s: status %q title %q, want %q %q", c.name, st, title, c.status, c.title)
		}
	}
	raw, _ := json.Marshal(fx["task-card-complete"][0])
	b, _ := ParseAgentBlock(raw)
	if !b.hasContent() || len(b.Sources) != 2 || b.Sources[0].URL != "https://example.com/docs/plan" {
		t.Errorf("task card content: %+v", b.AgentTask)
	}
}

func TestAgentPayloads(t *testing.T) {
	raw, _ := json.Marshal(fakeslack.AgentFeedback()[1])
	b, ok := ParseAgentBlock(raw)
	if !ok || len(b.Elements) != 2 {
		t.Fatalf("context_actions: %+v", b)
	}
	got := string(FeedbackPayload("fb1", &b.Elements[0], true))
	want := `{"action_id":"feedback","block_id":"fb1","text":{"type":"plain_text","text":"Good response","emoji":true},"type":"feedback_buttons","value":"good-feedback"}`
	if got != want {
		t.Errorf("positive:\n got %s\nwant %s", got, want)
	}
	got = string(FeedbackPayload("fb1", &b.Elements[0], false))
	if !strings.Contains(got, `"value":"bad-feedback"`) || !strings.Contains(got, `"text":"Bad response"`) {
		t.Errorf("negative: %s", got)
	}
	got = string(IconButtonPayload("fb1", &b.Elements[1]))
	want = `{"action_id":"regenerate","block_id":"fb1","icon":"refresh","text":{"type":"plain_text","text":"Regenerate"},"type":"icon_button","value":"regen-1"}`
	if got != want {
		t.Errorf("icon_button:\n got %s\nwant %s", got, want)
	}
}

// slotSize is the agent slot's size for the message's first agent block,
// settled: a change of state the test made takes effect at once, with no
// height transition.
func slotSize(t *testing.T, me *Message, m *core.Message, w int) image.Point {
	t.Helper()
	st := me.agentState()
	clear(st.anim)
	clear(st.target)
	for _, b := range m.Doc.Blocks {
		if b.Kind == richtext.Agent {
			sz, _ := me.ElementsSize(b.Buttons, w, false, unit.Metric{PxPerDp: 1, PxPerSp: 1})
			return sz
		}
	}
	t.Fatal("no agent block")
	return image.Point{}
}

func agentButton(m *core.Message, i int) richtext.Button {
	n := 0
	for _, b := range m.Doc.Blocks {
		if b.Kind == richtext.Agent {
			if n == i {
				return b.Buttons[0]
			}
			n++
		}
	}
	return richtext.Button{}
}

func TestAgentSlotSizes(t *testing.T) {
	h := &agentHost{th: theme.New(false)}
	m := agentMsg(t, "plan-complete")
	me := MessageElements(h, &m)
	if me == nil {
		t.Fatal("plan message has no element host")
	}
	closed := slotSize(t, me, &m, 480)
	if closed.Y < 20 || closed.Y > 30 {
		t.Errorf("collapsed plan: %v (one 19.5px line + margin)", closed)
	}
	st := me.agentState()
	st.open["plan\x00p1"] = true
	open := slotSize(t, me, &m, 480)
	if open.Y < closed.Y+50 {
		t.Errorf("open plan %v not taller than collapsed %v by two tasks", open, closed)
	}
	// a plan task collapses on its own (tasks start open)
	st.open["task\x00p1\x00t1"] = false
	if fold := slotSize(t, me, &m, 480); fold.Y >= open.Y {
		t.Errorf("collapsing a task: %v, open %v", fold, open)
	}

	// task cards start collapsed, MCP ones open
	c := agentMsg(t, "task-card-complete")
	cme := MessageElements(h, &c)
	if sz := slotSize(t, cme, &c, 480); sz.Y > 30 {
		t.Errorf("task card should start collapsed: %v", sz)
	}
	mc := agentMsg(t, "task-card-mcp")
	mme := MessageElements(h, &mc)
	if sz := slotSize(t, mme, &mc, 480); sz.Y < 40 {
		t.Errorf("mcp task card should start open: %v", sz)
	}

	// the reply's feedback row: two 32px buttons and the icon button
	r := agentMsg(t, "reply-feedback")
	rme := MessageElements(h, &r)
	bt := agentButton(&r, 0)
	if bt.Kind != "context_actions" {
		t.Fatalf("reply agent block: %+v", bt)
	}
	sz, _ := rme.ElementsSize([]richtext.Button{bt}, 480, false, unit.Metric{PxPerDp: 1, PxPerSp: 1})
	if sz != image.Pt(96, 36) {
		t.Errorf("context_actions %v, want 96×36", sz)
	}
}

// The streamed reply's slot follows the stream: the in-progress plan,
// then the settled one (collapsed again: the user hadn't opened it).
func TestAgentStreamingStates(t *testing.T) {
	h := &agentHost{th: theme.New(true)}
	evs := fakeslack.AgentStream("1762520099.000100")
	var msgs []map[string]any
	for _, ev := range evs {
		if ev["type"] == "message" {
			if mm, ok := ev["message"].(map[string]any); ok {
				msgs = append(msgs, mm)
			} else {
				msgs = append(msgs, ev)
			}
		}
	}
	if len(msgs) != 4 {
		t.Fatalf("stream messages %d", len(msgs))
	}
	var states []string
	for _, mm := range msgs {
		bs, _ := json.Marshal(mm["blocks"])
		var blocks []any
		_ = json.Unmarshal(bs, &blocks)
		m := agentMsgOf(t, blocks, mm["streaming_state"].(string))
		raw, _ := json.Marshal(blocks[0])
		b, _ := ParseAgentBlock(raw)
		states = append(states, m.StreamingState+"/"+PlanStatus(b.Tasks))
		if MessageElements(h, &m) == nil {
			t.Fatal("no host")
		}
	}
	want := "in_progress/in_progress in_progress/in_progress in_progress/in_progress completed/complete"
	if got := strings.Join(states, " "); got != want {
		t.Errorf("states %q, want %q", got, want)
	}
}

// ---- rendering ----

type agentShot struct {
	h    *agentHost
	rows []*agentRow
	r    input.Router
	st   *richview.Style
}

type agentRow struct {
	m  core.Message
	v  *richview.View
	me *Message
	at image.Point
}

func newAgentShot(h *agentHost, msgs ...core.Message) *agentShot {
	s := &agentShot{h: h, st: styleFor(h.th, nil)}
	for i := range msgs {
		m := msgs[i]
		me := MessageElements(h, &m)
		s.rows = append(s.rows, &agentRow{m: m, me: me, v: richview.New(m.Doc, richview.Options{Elements: me})})
	}
	return s
}

// frame lays the rows out down a 480px column, Slack's message gutter.
func (s *agentShot) frame(w, hgt int, now time.Time) *op.Ops {
	ops := new(op.Ops)
	gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Now: now,
		Constraints: layout.Exact(image.Pt(w, hgt)), Source: s.r.Source()}
	bg := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	if s.h.th.Dark {
		bg = color.NRGBA{R: 0x1a, G: 0x1d, B: 0x21, A: 255}
	}
	paint.Fill(ops, bg)
	y := 12
	hand := &surfHandler{h: s.h}
	for _, r := range s.rows {
		r.at = image.Pt(20, y)
		off := op.Offset(r.at).Push(ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(480, hgt)}
		d := r.v.Layout(g, s.st, hand)
		off.Pop()
		y += d.Size.Y + 16
	}
	s.r.Frame(ops)
	return ops
}

func (s *agentShot) click(p image.Point) {
	pt := f32.Pt(float32(p.X), float32(p.Y))
	s.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt})
}

// TestAgentFeedbackClick clicks 👍 through Gio's router: the button
// fills and fakeslack gets Slack's blocks.actions.
func TestAgentFeedbackClick(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	app := core.New(slack.New(fs.Creds()), store.New(t.TempDir()))
	defer app.Shutdown()
	if err := app.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	h := &agentHost{app: app, th: theme.New(false)}
	m := agentMsg(t, "reply-feedback")
	s := newAgentShot(h, m)
	now := time.Now()
	s.frame(600, 300, now)
	// the context_actions slot is the row's last 36px; 👍 is its first 32px
	row := s.rows[0]
	var slot image.Rectangle
	for _, b := range m.Doc.Blocks {
		if b.Kind == richtext.Agent {
			sz, _ := row.me.ElementsSize(b.Buttons, 480, false, unit.Metric{PxPerDp: 1, PxPerSp: 1})
			slot.Max = sz
		}
	}
	d := row.v.Layout(layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(480, 300)}, Now: now}, s.st, &surfHandler{h: h})
	thumb := row.at.Add(image.Pt(16, d.Size.Y-slot.Max.Y+4+16))
	s.click(thumb)
	for i := 0; i < 3; i++ {
		s.frame(600, 300, now.Add(time.Duration(i+1)*16*time.Millisecond))
	}
	st := row.me.agentState()
	if got := st.rating["fb1\x00feedback\x000"]; got != "positive" {
		t.Fatalf("rating after click = %q (clicked %v, row %v, doc %v)", got, thumb, row.at, d.Size)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(fs.BlockActions()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		s.frame(600, 300, time.Now())
	}
	calls := fs.BlockActions()
	if len(calls) != 1 {
		t.Fatalf("blocks.actions calls: %d", len(calls))
	}
	var acts []map[string]any
	if err := json.Unmarshal([]byte(calls[0].Get("actions")), &acts); err != nil || len(acts) != 1 {
		t.Fatalf("actions %q: %v", calls[0].Get("actions"), err)
	}
	a := acts[0]
	if a["type"] != "feedback_buttons" || a["action_id"] != "feedback" || a["block_id"] != "fb1" || a["value"] != "good-feedback" {
		t.Errorf("action %v", a)
	}
	if calls[0].Get("service_id") != fakeslack.AgentBotID {
		t.Errorf("service_id %q", calls[0].Get("service_id"))
	}
	var ctr map[string]any
	_ = json.Unmarshal([]byte(calls[0].Get("container")), &ctr)
	if ctr["type"] != "message" || ctr["channel_id"] != fakeslack.AgentChannelID || ctr["message_ts"] != m.TS {
		t.Errorf("container %v", ctr)
	}
}

// TestAgentShots renders every fixture (collapsed and open), a frame of
// the stream and the feedback footer, light and dark. On a GPU it checks
// the toggle line has ink; BK_AGENT_SHOTS_DIR keeps the PNGs.
func TestAgentShots(t *testing.T) {
	for _, dark := range []bool{false, true} {
		h := &agentHost{th: theme.New(dark)}
		names := []string{"plan-complete", "plan-complete-open", "plan-in-progress", "plan-error", "plan-untitled",
			"task-card-pending", "task-card-in-progress", "task-card-complete", "task-card-error", "task-card-mcp", "reply-feedback"}
		var msgs []core.Message
		for _, n := range names {
			msgs = append(msgs, agentMsg(t, n))
		}
		s := newAgentShot(h, msgs...)
		// open the "-open" plan, the in-progress plan and the complete card
		for i, n := range names {
			me := s.rows[i].me
			switch n {
			case "plan-complete-open", "plan-in-progress", "plan-error":
				b := agentButton(&s.rows[i].m, 0)
				me.agentState().open[b.Kind+"\x00"+b.BlockID] = true
			case "task-card-complete", "task-card-error", "task-card-in-progress":
				b := agentButton(&s.rows[i].m, 0)
				me.agentState().open[b.Kind+"\x00"+b.BlockID] = true
			}
		}
		const w, hgt = 560, 1400
		now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
		var ops *op.Ops
		for i := 0; i < 3; i++ {
			ops = s.frame(w, hgt, now.Add(time.Duration(i)*300*time.Millisecond))
		}
		img := pixeltest.Render(t, w, hgt, ops)
		pal := agentColors(h.th)
		bg := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
		if dark {
			bg = color.NRGBA{R: 0x1a, G: 0x1d, B: 0x21, A: 255}
		}
		line := image.Rect(20+20, s.rows[0].at.Y, 20+200, s.rows[0].at.Y+20)
		if n := pixeltest.Ink(img, line, pal.ter, bg); n < 40 {
			t.Errorf("dark=%v: the plan's toggle line has %d px of text", dark, n)
		}
		if dir := os.Getenv("BK_AGENT_SHOTS_DIR"); dir != "" {
			name := "agent-blocks-light.png"
			if dark {
				name = "agent-blocks-dark.png"
			}
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			_ = png.Encode(f, img)
			_ = f.Close()
		}
	}
}

// TestAgentStreamShots renders the stream frame by frame (streaming
// plan with spinners, text growing, the settled reply with feedback).
func TestAgentStreamShots(t *testing.T) {
	dir := os.Getenv("BK_AGENT_SHOTS_DIR")
	for _, dark := range []bool{false, true} {
		h := &agentHost{th: theme.New(dark)}
		evs := fakeslack.AgentStream("1762520099.000100")
		k := 0
		for _, ev := range evs {
			if ev["type"] != "message" {
				continue
			}
			mm, ok := ev["message"].(map[string]any)
			if !ok {
				mm = ev
			}
			bs, _ := json.Marshal(mm["blocks"])
			var blocks []any
			_ = json.Unmarshal(bs, &blocks)
			m := agentMsgOf(t, blocks, mm["streaming_state"].(string))
			s := newAgentShot(h, m)
			b := agentButton(&m, 0)
			s.rows[0].me.agentState().open[b.Kind+"\x00"+b.BlockID] = true
			const w, hgt = 560, 260
			now := time.Date(2026, 11, 8, 12, 0, 0, int(k)*150e6, time.UTC)
			var ops *op.Ops
			for i := 0; i < 2; i++ {
				ops = s.frame(w, hgt, now)
			}
			img := pixeltest.Render(t, w, hgt, ops)
			if dir != "" {
				mode := "light"
				if dark {
					mode = "dark"
				}
				f, err := os.Create(filepath.Join(dir, "agent-stream-"+itoa(k)+"-"+mode+".png"))
				if err != nil {
					t.Fatal(err)
				}
				_ = png.Encode(f, img)
				_ = f.Close()
			}
			k++
		}
	}
}

// The icon paths parse into closed subpaths and the evenodd rewinding
// leaves a nested hole opposite its outline.
func TestAgentIconPaths(t *testing.T) {
	for name, d := range agentIconPaths {
		subs := parseSVG(d)
		if len(subs) == 0 {
			t.Errorf("%s: no subpaths", name)
		}
		for _, s := range subs {
			if len(s.segs) == 0 {
				t.Errorf("%s: empty subpath", name)
			}
		}
	}
	subs := evenOdd(parseSVG(agentIconPaths["check-circle-filled"]))
	if len(subs) != 2 {
		t.Fatalf("check-circle-filled: %d subpaths", len(subs))
	}
	a0, a1 := area(flatten(subs[0])), area(flatten(subs[1]))
	if (a0 > 0) == (a1 > 0) {
		t.Errorf("circle and check wind the same way (%v, %v): the check would not cut out", a0, a1)
	}
}

// plan_block_coding_enhancements (FiNg.XI): a plan task with hide_title
// has no title line under the experiment (its content stays, with the
// no-title spacing); off, or not assigned, it keeps its title.
func TestAgentPlanHideTitle(t *testing.T) {
	app := core.New(slack.New(slack.Creds{Token: "xoxc-test", UserID: "U1", Team: "T1"}), store.New(""))
	h := &agentHost{app: app, th: theme.New(false)}
	rich := func(s string) map[string]any {
		return map[string]any{"type": "rich_text", "elements": []any{map[string]any{"type": "rich_text_section",
			"elements": []any{map[string]any{"type": "text", "text": s}}}}}
	}
	plan := []any{map[string]any{"type": "plan", "block_id": "ph", "title": "Coding", "tasks": []any{
		map[string]any{"task_id": "t1", "title": "Edit redirect.ts", "status": "complete", "hide_title": true, "details": rich("Changed two lines.")},
		map[string]any{"task_id": "t2", "title": "Run the tests", "status": "complete"},
	}}}
	app.SetExperimentGroup("agent_streaming_slimmer_task_cards", "on") // hide_title is a slim plan task's
	size := func(group string) int {
		app.SetExperimentGroup("plan_block_coding_enhancements", group)
		m := agentMsgOf(t, plan, "completed")
		me := MessageElements(h, &m)
		me.agentState().open["plan\x00ph"] = true
		return slotSize(t, me, &m, 480).Y
	}
	on, off, unassigned := size("on"), size("off"), size("")
	if off != unassigned {
		t.Errorf("off %d and unassigned %d should draw alike", off, unassigned)
	}
	// the title line (4+2+19.5+2+4) gives way to the no-title spacing (2+4 above, 2 below)
	if d := off - on; d < 15 || d > 30 {
		t.Errorf("hide_title saved %dpx (on %d, off %d), want the title line less the no-title spacing", d, on, off)
	}
	// without hide_title the experiment changes nothing
	plan[0].(map[string]any)["tasks"].([]any)[0].(map[string]any)["hide_title"] = false
	if a, b := size("on"), size("off"); a != b {
		t.Errorf("no hide_title: on %d, off %d", a, b)
	}
}

// cardHost is an agentHost whose core has agent_streaming_slimmer_task_cards
// in group: "on" draws the slim blocks, anything else Slack's cards.
func cardHost(dark bool, group string) *agentHost {
	app := core.New(slack.New(slack.Creds{Token: "xoxc-test", UserID: "U1", Team: "T1"}), store.New(""))
	app.SetExperimentGroup("agent_streaming_slimmer_task_cards", group)
	return &agentHost{app: app, th: theme.New(dark)}
}

// agent_streaming_slimmer_task_cards off (or not assigned): plans and task
// cards are cards (agent_card.go): a collapsed plan is 40px plus its
// border, a collapsed task card fits its 40px bar, both up to 480px wide
// with margin 8px; open, a plan shows every task's header and content.
func TestAgentCardSizes(t *testing.T) {
	for _, group := range []string{"off", ""} {
		h := cardHost(false, group)
		m := agentMsg(t, "plan-complete")
		me := MessageElements(h, &m)
		closed := slotSize(t, me, &m, 560)
		if closed.Y != 8+42+4 { // first block: margin 8 above, 40 + 2px border, 4 below (richview's gap is the rest)
			t.Errorf("group %q: collapsed plan card %v, want 54 tall", group, closed)
		}
		me.agentState().open["plan\x00p1"] = true
		open := slotSize(t, me, &m, 560)
		if open.Y < closed.Y+2*24 {
			t.Errorf("group %q: open plan card %v not taller than collapsed %v by two task headers", group, open, closed)
		}
		c := agentMsg(t, "task-card-complete")
		cme := MessageElements(h, &c)
		if sz := slotSize(t, cme, &c, 560); sz.Y != 8+42+4 {
			t.Errorf("group %q: collapsed task card %v, want its 40px bar", group, sz)
		}
	}
	// "on": the slim line (TestAgentSlotSizes)
	h := cardHost(false, "on")
	m := agentMsg(t, "plan-complete")
	me := MessageElements(h, &m)
	if sz := slotSize(t, me, &m, 560); sz.Y < 20 || sz.Y > 30 {
		t.Errorf("slim plan %v", sz)
	}
}

// TestAgentCardShots renders every fixture as cards (agent-cards-{light,dark}.png).
func TestAgentCardShots(t *testing.T) {
	for _, dark := range []bool{false, true} {
		h := cardHost(dark, "off")
		names := []string{"plan-complete", "plan-complete-open", "plan-in-progress", "plan-error", "plan-untitled",
			"task-card-pending", "task-card-in-progress", "task-card-complete", "task-card-error", "task-card-mcp"}
		var msgs []core.Message
		for _, n := range names {
			msgs = append(msgs, agentMsg(t, n))
		}
		s := newAgentShot(h, msgs...)
		for i, n := range names {
			switch n {
			case "plan-complete-open", "plan-in-progress", "plan-error", "task-card-complete", "task-card-error", "task-card-in-progress":
				b := agentButton(&s.rows[i].m, 0)
				s.rows[i].me.agentState().open[b.Kind+"\x00"+b.BlockID] = true
			}
		}
		const w, hgt = 620, 2200
		now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
		var ops *op.Ops
		for i := 0; i < 3; i++ {
			ops = s.frame(w, hgt, now.Add(time.Duration(i)*300*time.Millisecond))
		}
		img := pixeltest.Render(t, w, hgt, ops)
		if dir := os.Getenv("BK_AGENT_SHOTS_DIR"); dir != "" {
			name := "agent-cards-light.png"
			if dark {
				name = "agent-cards-dark.png"
			}
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			_ = png.Encode(f, img)
			_ = f.Close()
		}
	}
}

// The host's copy of the blocks isn't always the body's (a plugin's
// msg.blocks): a plan whose block_id the host doesn't hold is the
// host's first plan, and one the host doesn't hold at all draws its
// text fallback, never a blank body.
func TestAgentHostMisses(t *testing.T) {
	h := &agentHost{th: theme.New(false)}
	other := agentMsg(t, "plan-complete")
	if !strings.Contains(string(other.Blocks), `"block_id":"p1"`) {
		t.Fatalf("fixture blocks: %s", other.Blocks)
	}
	other.Blocks = json.RawMessage(strings.Replace(string(other.Blocks), `"block_id":"p1"`, `"block_id":"p9"`, 1))
	gone := agentMsg(t, "plan-complete")
	gone.Blocks = json.RawMessage(`[{"type":"context_actions","block_id":"x","elements":[]}]`)
	s := newAgentShot(h, other, gone)
	s.frame(600, 400, time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC))
	if sl := s.rows[0].v.ElementSlots(); len(sl) != 1 || sl[0].Dy() < 19 {
		t.Errorf("another block_id: slots %v, want the plan's", sl)
	}
	v := s.rows[1].v
	if sl := v.ElementSlots(); len(sl) != 0 {
		t.Errorf("no plan in the host's blocks: slots %v", sl)
	}
	if got := v.TextRange(0, v.PlainLen()); !strings.Contains(got, "Thinking completed") {
		t.Errorf("no plan in the host's blocks: text %q, want the plan's title", got)
	}
}

// TestAgentTaskTruncation: the Go port of Slack's BLFT
// truncateRichTextElements gives exactly what Slack's own module gives
// (testdata/agent_truncate.json: Slack's code run in node over these
// cases, maxChars 250, maxLines 3, block-level expand button).
func TestAgentTaskTruncation(t *testing.T) {
	b, err := os.ReadFile("testdata/agent_truncate.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Cases []struct {
			Name     string          `json:"name"`
			Elements []any           `json:"elements"`
			MaxChars int             `json:"maxChars"`
			MaxLines int             `json:"maxLines"`
			Expected json.RawMessage `json:"expected"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Cases) < 10 {
		t.Fatalf("%d cases", len(f.Cases))
	}
	for _, c := range f.Cases {
		got := truncateRichTextElements(c.Elements, c.MaxChars, c.MaxLines)
		gb, _ := json.Marshal(got)
		var g, w any
		_ = json.Unmarshal(gb, &g)
		_ = json.Unmarshal(c.Expected, &w)
		if !reflect.DeepEqual(g, w) {
			t.Errorf("%s:\n got  %s\n want %s", c.Name, gb, c.Expected)
		}
	}
}

// TestAgentTaskContentCut: what the slim task draws collapsed: the cut
// block, the truncation element as an ellipsis, no expand section (Show
// more is drawn under it).
func TestAgentTaskContentCut(t *testing.T) {
	long := `{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"` +
		`aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}]}`
	out, cut := truncateTaskContent(json.RawMessage(long))
	if !cut {
		t.Fatal("a 254-character detail isn't cut")
	}
	var blk struct {
		Elements []struct {
			Type     string `json:"type"`
			Elements []struct {
				Type, Text string
			} `json:"elements"`
		} `json:"elements"`
	}
	if err := json.Unmarshal(out, &blk); err != nil {
		t.Fatal(err)
	}
	if len(blk.Elements) != 1 || len(blk.Elements[0].Elements) != 2 {
		t.Fatalf("cut block %s", out)
	}
	if e := blk.Elements[0].Elements; len(e[0].Text) != 250 || e[1].Type != "text" || e[1].Text != "\u2026" {
		t.Errorf("cut block %s", out)
	}
	short := `{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"Read the logs."}]}]}`
	if out, cut := truncateTaskContent(json.RawMessage(short)); cut || string(out) != short {
		t.Errorf("a short detail was cut: %s", out)
	}
}

// twoDrawings is two drawings of me's elements (InView), and openIn opens
// a block in one of them. The red-evidence commit replaces this file with
// a stub drawing both through the shared host.
func twoDrawings(me *Message) (richview.Elements, richview.Elements) {
	return InView(me, NewViewID()), InView(me, NewViewID())
}

func openIn(el richview.Elements, key string) {
	v := el.(elemView)
	prev := v.me.inst
	v.me.inst = v.id
	v.me.agentState().open[key] = true
	v.me.inst = prev
}

// The same plan drawn in two places at once (a thread's root in the
// channel and in the thread pane): each drawing has its own toggle and
// its own height transition, as each of Slack's rendered PlanBlocks keeps
// its state. Opened in one, the other stays closed; open in both at
// different widths, each settles at its own height and the frames go
// quiet after the .25s transition (no relayout, no frame asked for).

func TestAgentPlanTwoViews(t *testing.T) {
	h := &agentHost{th: theme.New(false)}
	m := agentMsg(t, "plan-long-details")
	me := MessageElements(h, &m)
	a, b := twoDrawings(me)
	va := richview.New(m.Doc, richview.Options{Elements: a})
	vb := richview.New(m.Doc, richview.Options{Elements: b})
	st := styleFor(h.th, nil)
	hand := &surfHandler{h: h}
	var r input.Router
	now := time.Now().Add(time.Hour) // ahead of the measuring wall clock (TestAgentTaskShowMore)
	frame := func() {
		now = now.Add(100 * time.Millisecond)
		ops := new(op.Ops)
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Now: now,
			Constraints: layout.Exact(image.Pt(1000, 1400)), Source: r.Source()}
		for _, d := range []struct {
			v *richview.View
			x int
			w int
		}{{va, 20, 480}, {vb, 540, 300}} {
			off := op.Offset(image.Pt(d.x, 12)).Push(ops)
			g := gtx
			g.Constraints = layout.Constraints{Max: image.Pt(d.w, 1400)}
			d.v.Layout(g, st, hand)
			off.Pop()
		}
		r.Frame(ops)
	}
	slot := func(v *richview.View) int {
		sl := v.ElementSlots()
		if len(sl) == 0 {
			t.Fatal("no slot")
		}
		return sl[0].Dy()
	}
	frame()
	closed := slot(va)
	openIn(a, "plan\x00p5")
	for i := 0; i < 6; i++ {
		frame()
	}
	if ha, hb := slot(va), slot(vb); ha <= closed+40 || hb != closed {
		t.Errorf("opened in one view: %d there and %d in the other, want it open there and %d (closed) in the other", ha, hb, closed)
	}
	openIn(b, "plan\x00p5")
	for i := 0; i < 8; i++ {
		frame()
	}
	ha, hb := slot(va), slot(vb)
	if hb <= ha {
		t.Errorf("open in both: %d at 480px, %d at 300px, want the narrower one taller", ha, hb)
	}
	v0 := me.ElementsVersion()
	r.WakeupTime() // read (and clear) what the frames so far asked for
	frame()
	frame()
	if a2, b2 := slot(va), slot(vb); a2 != ha || b2 != hb {
		t.Errorf("settled heights moved: %d, %d then %d, %d", ha, hb, a2, b2)
	}
	if v := me.ElementsVersion(); v != v0 {
		t.Errorf("not quiet after the transition: the elements' version moved %d to %d (relayout every frame)", v0, v)
	}
	if at, ok := r.WakeupTime(); ok {
		t.Errorf("not quiet after the transition: a frame asked for another at %v", at.Sub(now))
	}
}
