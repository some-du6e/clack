package kit

import (
	"fmt"
	"image"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/ui/composer"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
)

func TestKitPopoversAndMenus(t *testing.T) {
	t.Run("MenuItems", testMenuItems)
	t.Run("AsList", testAsList)
	t.Run("MenuWidth", testMenuWidth)
	t.Run("Position", testPosition)
	t.Run("Place", testPlace)
	t.Run("ParseLen", testParseLen)
	t.Run("NodesText", testNodesText)
	t.Run("DomRect", testDomRect)
	t.Run("RegisterNames", testRegisterNames)
	t.Run("PopoverDatePickerPick", testPopoverDatePickerPick)
	t.Run("PopoverDatePickerCloses", testPopoverDatePickerCloses)
	t.Run("PopoverPlacesThreadJumpPanel", testPopoverPlacesThreadJumpPanel)
}

// callLog is a bridge that records which JS functions Go called.
type callLog struct {
	mu    sync.Mutex
	calls []int64
}

func (c *callLog) Render(uint64, string, []byte)                  {}
func (c *callLog) RenderFn(uint64, int64, []byte)                 {}
func (c *callLog) Unmount(uint64)                                 {}
func (c *callLog) Dispatch(int64, []byte)                         {}
func (c *callLog) SetRects(map[int64][4]float32)                  {}
func (c *callLog) SetViewport(w, h, dpr float32, dark bool)       {}
func (c *callLog) Call(fn int64, _ []byte, _ func([]byte, error)) { c.add(fn) }

func (c *callLog) add(fn int64) {
	c.mu.Lock()
	c.calls = append(c.calls, fn)
	c.mu.Unlock()
}

// take returns the calls so far and forgets them.
func (c *callLog) take() []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.calls
	c.calls = nil
	return out
}

// A FormTextInput in a plugin's tree is a native slackc also lays out in
// measure passes (gtx.Disabled()), where Gio reports nothing focused and
// drops FocusCmds. Its autoFocus waits for a live pass (it was spent in
// the measure pass, and the field never got the caret), and a focused
// field sends JS no onBlur, onFocus pair on each relayout. Buttons
// (ctlPress) and TimePicker read focus the same way (liveFocus).
func TestFormTextInputFocusThroughMeasurePasses(t *testing.T) {
	Register()
	const onFocus, onBlur = 11, 12
	log := &callLog{}
	slackc.SetBridge(log)
	t.Cleanup(func() { slackc.SetBridge(nil) })
	tree := func(text string) []*slackc.Node {
		nodes, err := slackc.ParseTree([]byte(`{"t":"div","k":1,"c":[{"t":"@","n":"FormTextInput","k":2,"p":{"autoFocus":true,"value":"",` +
			`"onFocus":{"$fn":11},"onBlur":{"$fn":12}}},{"t":"span","k":3,"c":["` + text + `"]}]}`))
		if err != nil {
			t.Fatal(err)
		}
		return nodes
	}
	v := slackc.NewView(902)
	t.Cleanup(v.Close)
	var r input.Router
	ops := new(op.Ops)
	now := time.Unix(1000, 0)
	frame := func(nodes []*slackc.Node) {
		ops.Reset()
		now = now.Add(20 * time.Millisecond)
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(600, 400)},
			Now: now, Source: r.Source()}
		v.Layout(gtx, nodes, "PluginPanel", nil, nil)
		r.Frame(ops)
	}
	n := tree("a")
	for i := 0; i < 4; i++ {
		frame(n)
	}
	got := log.take()
	focused := false
	for _, c := range got {
		focused = focused || c == onFocus
		if c == onBlur {
			t.Errorf("onBlur before the field was ever left (calls %v)", got)
		}
	}
	if !focused {
		t.Fatalf("the autoFocus field never got the focus: no onFocus (calls %v)", got)
	}
	for _, s := range []string{"b", "c", "d"} {
		frame(tree(s)) // a re-render: the tree laid out (and measured) again
		frame(tree(s))
	}
	for _, c := range log.take() {
		if c == onFocus || c == onBlur {
			t.Fatalf("re-renders of a focused field called onFocus/onBlur (fn %d); want neither", c)
		}
	}
}

// A Popover's modal layer takes the focus as it opens (for its Escape),
// but a field in it with autoFocus (a menu's search) gets the caret, as a
// browser's autofocus inside a popover does. The layer took the focus
// after its content had laid out, and Gio's last FocusCmd wins: the field
// got the focus and lost it in the same frame (onFocus, then onBlur), drew
// no caret, and typing went nowhere until it was clicked.
func TestPopoverAutoFocusFieldKeepsCaret(t *testing.T) {
	Register()
	const onFocus, onBlur, onChange = 21, 22, 23
	log := &callLog{}
	slackc.SetBridge(log)
	t.Cleanup(func() { slackc.SetBridge(nil) })
	nodes, err := slackc.ParseTree([]byte(`{"t":"@","n":"Popover","k":1,"p":{"isOpen":true,"targetBounds":{"x":40,"y":40,"width":120,"height":28},` +
		`"onClose":{"$fn":24}},"c":[{"t":"div","k":2,"c":[{"t":"@","n":"FormTextInput","k":3,"p":{"autoFocus":true,"value":"",` +
		`"onFocus":{"$fn":21},"onBlur":{"$fn":22},"onChange":{"$fn":23}}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	v := slackc.NewView(903)
	t.Cleanup(v.Close)
	var r input.Router
	ops := new(op.Ops)
	now := time.Unix(1000, 0)
	frame := func() {
		ops.Reset()
		now = now.Add(20 * time.Millisecond)
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(600, 400)},
			Now: now, Source: r.Source()}
		v.Layout(gtx, nodes, "PluginPanel", nil, nil)
		r.Frame(ops)
	}
	for i := 0; i < 4; i++ {
		frame()
	}
	got := log.take()
	focused := false
	for _, c := range got {
		focused = focused || c == onFocus
		if c == onBlur {
			t.Errorf("the autoFocus field in the Popover was blurred (calls %v): the layer took the focus from it", got)
		}
	}
	if !focused {
		t.Fatalf("the autoFocus field in the Popover never got the focus: no onFocus (calls %v)", got)
	}
	// typing goes into the field
	r.Queue(key.EditEvent{Text: "x"}, key.SelectionEvent{Start: 1, End: 1})
	for i := 0; i < 3; i++ {
		frame()
	}
	changed := false
	for _, c := range log.take() {
		changed = changed || c == onChange
	}
	if !changed {
		t.Error("typing with the Popover open changed nothing (no onChange): the field doesn't have the caret")
	}
}

func testMenuItems(t *testing.T) {
	var fired []any
	fire := func(_ layout.Context, fn any) { fired = append(fired, fn) }
	tpl := []any{
		slackc.Props{"key": "sep0", "type": "separator"}, // leading: dropped
		slackc.Props{"key": "h", "type": "header", "label": "Options"},
		slackc.Props{"key": "a", "label": "Copy", "icon": "copy", "click": slackc.JSFunc{ID: 7}},
		map[string]any{"key": "b", "label": "Delete", "danger": true, "icon": "trash-filled"},
		slackc.Props{"key": "s1", "type": "separator"},
		slackc.Props{"key": "s2", "type": "separator"}, // doubled: dropped
		slackc.Props{"key": "r", "type": "radio", "label": "Compact", "checked": true},
		slackc.Props{"key": "c", "type": "checkbox", "label": "Wide", "checked": false, "disabled": true},
		slackc.Props{"key": "sub", "type": "submenu", "label": "More", "template": []any{
			slackc.Props{"key": "x", "label": "Inner", "click": slackc.JSFunc{ID: 9}},
		}},
		slackc.Props{"key": "d", "label": slackc.Element{Nodes: []*slackc.Node{{T: "#", V: "Rich "}, {T: "b", C: []*slackc.Node{{T: "#", V: "label"}}}}},
			"description": "Shown under the label"},
		slackc.Props{"key": "end", "type": "separator"}, // trailing: dropped
		"junk",
	}
	items := menuItems(tpl, fire)
	if len(items) != 8 {
		t.Fatalf("got %d items: %+v", len(items), items)
	}
	if items[0].Header != "Options" {
		t.Errorf("header = %q", items[0].Header)
	}
	if items[1].Label != "Copy" || items[1].Icon != "copy" || items[1].DoCtx == nil {
		t.Errorf("copy item = %+v", items[1])
	}
	if !items[2].Danger || items[2].Icon != "trash-filled" || items[2].DoCtx != nil {
		t.Errorf("delete item = %+v", items[2])
	}
	if !items[3].Separator {
		t.Errorf("want one separator, got %+v", items[3])
	}
	if !items[4].Checked || items[4].Label != "Compact" {
		t.Errorf("radio = %+v", items[4])
	}
	if items[5].Checked || !items[5].Disabled {
		t.Errorf("checkbox = %+v", items[5])
	}
	if len(items[6].Sub) != 1 || items[6].Sub[0].Label != "Inner" {
		t.Errorf("submenu = %+v", items[6])
	}
	if items[7].Label != "Rich label" || items[7].Widget == nil {
		t.Errorf("described = %+v", items[7])
	}
	items[1].DoCtx(layout.Context{})
	items[6].Sub[0].DoCtx(layout.Context{})
	if len(fired) != 2 || fired[0] != (slackc.JSFunc{ID: 7}) || fired[1] != (slackc.JSFunc{ID: 9}) {
		t.Errorf("fired = %v", fired)
	}

	// the description row keeps the element's text as its label.
	d := menuItems([]any{tpl[9]}, fire)
	if len(d) != 1 || d[0].Label != "Rich label" || d[0].Widget == nil {
		t.Errorf("described = %+v", d)
	}
}

func testAsList(t *testing.T) {
	if n := len(asList([]slackc.Props{{}, {}})); n != 2 {
		t.Errorf("[]Props: %d", n)
	}
	if asList("x") != nil {
		t.Error("string should not be a list")
	}
}

func testMenuWidth(t *testing.T) {
	for in, want := range map[any]float32{"240px": 240, float64(300): 300, "50%": 0, "auto": 0, nil: 0} {
		if got := menuWidth(in); got != want {
			t.Errorf("menuWidth(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestClackIcon(t *testing.T) {
	cases := map[string]string{
		"close":                    "close",
		"info":                     "info",
		"warning":                  "warning",
		"emoji":                    "emoji",
		"ellipsis-vertical-filled": "kebab",
		"lock":                     "lock",
		"hash":                     "hash",
		"edit":                     "edit",
		"trash":                    "trash",
		"trash-filled":             "trash-filled",
		"copy":                     "copy",
		"link":                     "link",
		"check":                    "check",
		"check-filled":             "check-filled",
		"chevron-down":             "chevron-down",
		"search":                   "search",
		"plus":                     "plus",
		"gear":                     "settings",
		"settings":                 "settings",
		"bell":                     "bell",
		"bookmark":                 "bookmark",
		"thread":                   "threads",
		"send":                     "send",
		"undo":                     "undo",
		"arrow-left":               "back",
		"caret-right":              "caret-right",
		"caret-up-down":            "caret-up-down",
		"user-add":                 "user-add", // Slack's own glyph now (icons)
		"file-upload":              "file-upload",
		"glasses-filled":           "glasses-filled",
		"eye-open":                 "eye", // StreamerMode's toggle, through icons' Slack table
		"eye-closed":               "eye-closed",
		"Close":                    "close",
		"":                         fallbackIcon,
		"no-such-icon-anywhere":    fallbackIcon,
	}
	for in, want := range cases {
		if got := clackIcon(in); got != want {
			t.Errorf("clackIcon(%q) = %q, want %q", in, got, want)
		}
	}
	// every alias must point at a real icon.
	for k, v := range slackIcons {
		if !icons.Has(v) {
			t.Errorf("alias %q → %q: no such Clack icon", k, v)
		}
	}
	if !icons.Has(fallbackIcon) {
		t.Errorf("fallback %q missing", fallbackIcon)
	}
}

func testPosition(t *testing.T) {
	type want struct {
		side  popups.Side
		align int
	}
	cases := map[string]want{
		"top":          {popups.Above, 1},
		"bottom":       {popups.Below, 1},
		"bottom-left":  {popups.Below, 0},
		"bottom-right": {popups.Below, 2},
		"top-right":    {popups.Above, 2},
		"left":         {popups.Left, 1},
		"right":        {popups.Right, 1},
		"":             {popups.Below, 0},
	}
	for in, w := range cases {
		s, a := position(in, popups.Below)
		if s != w.side || a != w.align {
			t.Errorf("position(%q) = %v,%d want %v,%d", in, s, a, w.side, w.align)
		}
	}
}

func testPlace(t *testing.T) {
	win := image.Pt(1000, 800)
	a := image.Rect(100, 100, 200, 130)
	if p := place(a, image.Pt(50, 40), win, 8, popups.Below, 0); p != image.Pt(100, 130) {
		t.Errorf("below = %v", p)
	}
	if p := place(a, image.Pt(50, 40), win, 8, popups.Below, 2); p != image.Pt(150, 130) {
		t.Errorf("below-right = %v", p)
	}
	if p := place(a, image.Pt(50, 40), win, 8, popups.Above, 1); p != image.Pt(125, 60) {
		t.Errorf("above-center = %v", p)
	}
	// flips above when there is no room below.
	low := image.Rect(100, 760, 200, 790)
	if p := place(low, image.Pt(50, 40), win, 8, popups.Below, 0); p.Y != 720 {
		t.Errorf("flip = %v", p)
	}
	// unknown window: no flipping, only the margin clamp.
	if p := place(image.Rect(0, 0, 10, 10), image.Pt(50, 40), image.Point{}, 8, popups.Below, 0); p != image.Pt(8, 10) {
		t.Errorf("no window = %v", p)
	}
}

func testParseLen(t *testing.T) {
	type res struct {
		v      float32
		pct, o bool
	}
	cases := map[any]res{
		float64(12): {12, false, true},
		"20px":      {20, false, true},
		"50%":       {50, true, true},
		"1.5rem":    {24, false, true},
		"auto":      {0, false, false},
		nil:         {0, false, false},
	}
	for in, w := range cases {
		v, pct, ok := parseLen(in)
		if v != w.v || pct != w.pct || ok != w.o {
			t.Errorf("parseLen(%v) = %v,%v,%v", in, v, pct, ok)
		}
	}
}

func testNodesText(t *testing.T) {
	ns := []*slackc.Node{
		{T: "#", V: "a "},
		{T: "@", N: "MrkdwnElement", P: slackc.Props{"text": "*b*"}},
		{T: "br"},
		{T: "span", C: []*slackc.Node{{T: "#", V: "c"}}},
	}
	if got := nodesText(ns); got != "a *b*\nc" {
		t.Errorf("nodesText = %q", got)
	}
	if got := valueText(float64(3)); got != "3" {
		t.Errorf("valueText(3) = %q", got)
	}
}

func testDomRect(t *testing.T) {
	gtx := layout.Context{}
	gtx.Metric.PxPerDp = 2
	r, ok := domRect(gtx, slackc.Props{"x": 10.0, "y": 20.0, "width": 30.0, "height": 5.0})
	if !ok || r != image.Rect(20, 40, 80, 50) {
		t.Errorf("domRect = %v %v", r, ok)
	}
	r, ok = domRect(gtx, slackc.Props{"left": 1.0, "top": 2.0, "right": 4.0, "bottom": 6.0})
	if !ok || r != image.Rect(2, 4, 8, 12) {
		t.Errorf("domRect ltrb = %v %v", r, ok)
	}
	if _, ok := domRect(gtx, nil); ok {
		t.Error("nil rect")
	}
}

func testRegisterNames(t *testing.T) {
	want := []string{
		"ConnectedBaseAvatar", "Avatar", "ProfileHoverTrigger", "MrkdwnElement", "Button", "Tooltip",
		"IconButtonBase", "ConfirmationModal", "InlineAlert", "Label", "FormTextInput", "Checkbox",
		"FilterPill", "Tag", "DateRangePicker", "DatePickerTrigger", "FieldSet", "Legend", "Hint",
		"BasicSelect", "Blocks", "MenuTrigger", "MenuFromTemplate",
		"withKeyboardFocusContext(ContextMenuTrigger)", "ContextMenuTrigger", "TimePicker",
		"Connect(EmojiMenuTrigger)", "EmojiMenuTrigger", "Popover", "SvgIcon", "RichTextInput",
	}
	have := map[string]bool{}
	for _, n := range Names() {
		if have[n] {
			t.Errorf("%q registered twice", n)
		}
		have[n] = true
	}
	for _, n := range want {
		if !have[n] {
			t.Errorf("%q not registered", n)
		}
	}
	Register()
	Register() // idempotent
	for _, n := range want {
		if _, ok := slackc.LookupHost(n); !ok {
			t.Errorf("LookupHost(%q) failed after Register", n)
		}
	}
}

// An overlay opened from inside a plugin Popover is over it: ThreadJump's
// "Jump to date" calendar was drawn with the app's overlays, under the
// Popover's deferred layer, whose outside-click catcher took the press on
// a day and closed the panel before onDateChange. Synthetic data only.

const (
	hostedClose = 51
	hostedDate  = 52
)

func (e *popEnv) click(x, y float32) {
	p := f32.Pt(x, y)
	at := time.Duration(e.now.UnixNano())
	e.r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: at},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p, Time: at + time.Millisecond},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p, Time: at + 2*time.Millisecond},
	)
	e.frames(4)
}

// openCalendar draws a Popover holding a DatePickerTrigger, clicks its
// button, and returns the env and where 10 March 2026 is in the calendar
// (under the button: 24px padding, 48px title, 30px weekdays, 43×41 cells).
func openCalendar(t *testing.T) (*popEnv, float32, float32) {
	t.Helper()
	e := newPopEnv(t)
	log := &popRects{callLog: e.log, rects: map[int64][4]float32{}}
	slackc.SetBridge(log)
	e.tree(`[{"t":"@","n":"Popover","k":2,"p":{"isOpen":true,"position":"bottom-left",` +
		`"targetBounds":{"x":40,"y":20,"width":36,"height":36},"onClose":{"$fn":51}},"c":[` +
		`{"t":"@","n":"DatePickerTrigger","k":7,"p":{"selectedDate":"2026-03-15","onDateChange":{"$fn":52}},"c":[` +
		`{"t":"@","n":"Button","k":8,"p":{"type":"outline","size":"small"},"c":[{"t":"#","v":"Jump to date"}]}]}]}]`)
	e.frames(5)
	b := log.rects[8]
	if b[2] == 0 {
		t.Fatalf("no button rect: %v", log.rects)
	}
	e.click(b[0]+b[2]/2, b[1]+b[3]/2)
	if calls := e.log.take(); len(calls) != 0 {
		t.Fatalf("opening the calendar called %v", calls)
	}
	return e, b[0] + 24 + 2*43 + 21, b[1] + b[3] + 4 + 102 + 41 + 20
}

func testPopoverDatePickerPick(t *testing.T) {
	e, x, y := openCalendar(t)
	e.click(x, y)
	calls := e.log.take()
	picked, closed := false, false
	for _, fn := range calls {
		picked = picked || fn == hostedDate
		closed = closed || fn == hostedClose
	}
	if !picked || closed {
		t.Errorf("a click on a day called %v, want onDateChange and no onClose", calls)
	}
}

// A press outside the calendar, or Escape, closes the calendar alone: the
// next one is the Popover's.
func testPopoverDatePickerCloses(t *testing.T) {
	for name, dismiss := range map[string]func(*popEnv){
		"outside click": func(e *popEnv) { e.click(780, 580) },
		"Escape":        func(e *popEnv) { e.key(key.NameEscape, 0) },
	} {
		t.Run(name, func(t *testing.T) {
			e, x, y := openCalendar(t)
			dismiss(e)
			if calls := e.log.take(); len(calls) != 0 {
				t.Fatalf("closing the calendar called %v", calls)
			}
			e.click(x, y) // where the day was: outside the Popover's content now
			if !e.called(hostedClose) {
				t.Error("the click after it didn't reach the Popover")
			}
		})
	}
}

// A kit Popover is Slack's react-modal (shouldCloseOnEsc,
// shouldReturnFocusAfterClose, onFocusedElementRemoved), one layer of its
// window's overlay stack (slackc layers.go): an Escape from anything in it
// closes it and goes no further, the innermost first (a confirm or a
// popover inside it closes before it), the focused element's listeners
// first; the focus goes back to what had it when it opened; and when the
// field that had the focus goes, the popover takes it back.

// popEnv lays out a plugin tree as a window's frame does (the frame lock,
// slackc.Frame, the page, slackc.RouteEscape, then composer.KeepFocus),
// beside a focusable stand-in for the composer.
type popEnv struct {
	t     *testing.T
	log   *callLog
	v     *slackc.View
	r     input.Router
	ops   op.Ops
	now   time.Time
	nodes []*slackc.Node
	comp  int // the stand-in's tag
}

func newPopEnv(t *testing.T) *popEnv {
	t.Helper()
	Register()
	e := &popEnv{t: t, log: &callLog{}, v: slackc.NewView(904), now: time.Unix(2000, 0)}
	slackc.SetBridge(e.log)
	t.Cleanup(func() { e.v.Close(); slackc.SetBridge(nil) })
	e.frames(3) // the window's first frames: layers an earlier test left close
	return e
}

// tree sets the plugin's tree.
func (e *popEnv) tree(js string) {
	e.t.Helper()
	nodes, err := slackc.ParseTree([]byte(js))
	if err != nil {
		e.t.Fatal(err)
	}
	e.nodes = nodes
}

func (e *popEnv) frame() {
	slackc.LockFrame()
	defer slackc.UnlockFrame()
	e.ops.Reset()
	e.now = e.now.Add(20 * time.Millisecond)
	gtx := layout.Context{Ops: &e.ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(800, 600)),
		Now: e.now, Source: e.r.Source()}
	slackc.Frame(gtx)
	for {
		if _, ok := gtx.Event(key.FocusFilter{Target: &e.comp}); !ok {
			break
		}
	}
	area := clip.Rect{Min: image.Pt(0, 560), Max: image.Pt(800, 600)}.Push(gtx.Ops)
	event.Op(gtx.Ops, &e.comp)
	area.Pop()
	if e.nodes != nil {
		e.v.Layout(gtx, e.nodes, "PluginPanel", nil, nil)
	}
	slackc.RouteEscape(gtx)
	composer.KeepFocus(gtx)
	e.r.Frame(&e.ops)
}

func (e *popEnv) frames(n int) {
	for i := 0; i < n; i++ {
		e.frame()
	}
}

// key presses and releases name (with mods), then lays out frames.
func (e *popEnv) key(name key.Name, mods key.Modifiers) {
	e.r.Queue(key.Event{Name: name, Modifiers: mods, State: key.Press}, key.Event{Name: name, Modifiers: mods, State: key.Release})
	e.frames(3)
}

// called reports whether JS function fn was called since the last take.
func (e *popEnv) called(fn int64) bool { return slices.Contains(e.log.take(), fn) }

// popoverJS is an open (or closed) Popover whose onClose is fn, around kids.
func popoverJS(k int, open bool, fn int64, kids string) string {
	return `{"t":"@","n":"Popover","k":` + strconv.Itoa(k) + `,"p":{"isOpen":` + strconv.FormatBool(open) +
		`,"targetBounds":{"x":40,"y":40,"width":120,"height":28},"onClose":{"$fn":` + strconv.FormatInt(fn, 10) + `}},"c":[` + kids + `]}`
}

// popField is a FormTextInput (k) whose onFocus is fn, taking the focus as
// it mounts with autoFocus.
func popField(k int, autoFocus bool, fn int64) string {
	return `{"t":"@","n":"FormTextInput","k":` + strconv.Itoa(k) + `,"p":{"autoFocus":` + strconv.FormatBool(autoFocus) +
		`,"value":"","onFocus":{"$fn":` + strconv.FormatInt(fn, 10) + `}}}`
}

func popText(k int, s string) string {
	return `{"t":"div","k":` + strconv.Itoa(k) + `,"c":["` + s + `"]}`
}

// Escape closes an open Popover: with the popover focused (it took the
// focus as it opened), with Shift held (react-modal checks the key code
// alone), and with the autoFocus field in it focused: the field's keydown
// goes to JS first, and no listener stopping it, on to the popover.
func TestPopoverEscapeCloses(t *testing.T) {
	const onClose = 31
	e := newPopEnv(t)
	e.tree(popoverJS(1, true, onClose, popText(2, "menu")))
	e.frames(4)
	if e.called(onClose) {
		t.Fatal("the popover closed before any key")
	}
	e.key(key.NameEscape, 0)
	if !e.called(onClose) {
		t.Error("Escape with the popover focused didn't close it (no onClose)")
	}
	// the plugin kept it open: past the time JS has to close it, the next
	// Escape is its own again
	e.now = e.now.Add(time.Second)
	e.key(key.NameEscape, key.ModShift)
	if !e.called(onClose) {
		t.Error("Shift+Escape didn't close the popover (no onClose)")
	}

	e2 := newPopEnv(t)
	e2.tree(popoverJS(1, true, onClose, `{"t":"div","k":2,"c":[`+popField(3, true, 41)+`]}`))
	e2.frames(4)
	if !e2.called(41) {
		t.Fatal("the autoFocus field never got the focus (no onFocus)")
	}
	e2.key(key.NameEscape, 0)
	if !e2.called(onClose) {
		t.Error("Escape with the autoFocus field focused didn't close the popover (no onClose)")
	}
}

// With a popover open inside another, Escape closes the inner one first,
// and only it. Once it's closed the outer one has the focus back (it had
// it when the inner one opened) and the next Escape closes the outer one.
func TestNestedPopoversCloseTopFirst(t *testing.T) {
	const outer, inner = 31, 32
	e := newPopEnv(t)
	e.tree(popoverJS(1, true, outer, popText(2, "outer")+","+popoverJS(3, true, inner, popText(4, "inner"))))
	e.frames(4)
	e.key(key.NameEscape, 0)
	got := e.log.take()
	if !slices.Contains(got, inner) || slices.Contains(got, outer) {
		t.Fatalf("Escape with both open called %v; want the inner popover's onClose (%d) alone", got, inner)
	}
	e.tree(popoverJS(1, true, outer, popText(2, "outer")+","+popoverJS(3, false, inner, popText(4, "inner"))))
	e.frames(4)
	if e.r.Source().Focused(nil) {
		t.Error("the inner popover closed and the focus went nowhere; want the outer popover to have it back")
	}
	e.key(key.NameEscape, 0)
	if got := e.log.take(); !slices.Contains(got, outer) || slices.Contains(got, inner) {
		t.Errorf("Escape after the inner popover closed called %v; want the outer popover's onClose (%d)", got, outer)
	}
}

// A ConfirmationModal in a Popover's content is a layer over it: Escape
// closes the confirm (its onClose), the popover stays; the next one, with
// the confirm gone and the focus back on the popover, closes the popover.
func TestConfirmInsidePopoverClosesFirst(t *testing.T) {
	const onPopClose, onConfirmClose = 31, 51
	confirm := `{"t":"@","n":"ConfirmationModal","k":5,"p":{"title":"Delete it?","onClose":{"$fn":51},"onSubmit":{"$fn":52},"onCancel":{"$fn":53}},"c":["Sure?"]}`
	e := newPopEnv(t)
	e.tree(popoverJS(1, true, onPopClose, popText(2, "menu")+","+confirm))
	e.frames(5)
	e.key(key.NameEscape, 0)
	got := e.log.take()
	if !slices.Contains(got, onConfirmClose) || slices.Contains(got, onPopClose) {
		t.Fatalf("Escape with a confirm in the popover called %v; want the confirm's onClose (%d) alone", got, onConfirmClose)
	}
	e.tree(popoverJS(1, true, onPopClose, popText(2, "menu")))
	e.frames(4)
	e.key(key.NameEscape, 0)
	if got := e.log.take(); !slices.Contains(got, onPopClose) {
		t.Errorf("Escape after the confirm went called %v; want the popover's onClose (%d)", got, onPopClose)
	}
}

// The focus goes back to what had it when the popover opened, once it
// closes or leaves the tree: here the composer, then a plugin's own field.
func TestPopoverGivesFocusBack(t *testing.T) {
	e := newPopEnv(t)
	e.frames(1)
	e.r.Source().Execute(key.FocusCmd{Tag: &e.comp})
	e.frames(3)
	if !e.r.Source().Focused(&e.comp) {
		t.Fatal("the composer stand-in didn't take the focus")
	}
	open := popoverJS(1, true, 31, popText(2, "menu"))
	for _, c := range []struct{ what, closed string }{
		{"closed (isOpen false)", popoverJS(1, false, 31, popText(2, "menu"))},
		{"gone from the tree", popText(5, "no popover")},
	} {
		e.tree(open)
		e.frames(3)
		if e.r.Source().Focused(&e.comp) {
			t.Fatalf("%s: the open popover didn't take the focus from the composer", c.what)
		}
		e.tree(c.closed)
		e.frames(4)
		if !e.r.Source().Focused(&e.comp) {
			t.Errorf("popover %s: the focus is on %v; want the composer, which had it when it opened", c.what, e.r.Source().FocusTag())
		}
	}

	// a plugin field opens the popover: it gets the focus back (its onFocus)
	const onFieldFocus = 61
	field := popField(9, true, onFieldFocus)
	e.tree(`[` + field + `]`)
	e.frames(4)
	if !e.called(onFieldFocus) {
		t.Fatal("the plugin field didn't take the focus")
	}
	e.tree(`[` + field + `,` + open + `]`)
	e.frames(4)
	e.log.take()
	e.tree(`[` + field + `,` + popoverJS(1, false, 31, popText(2, "menu")) + `]`)
	e.frames(4)
	if !e.called(onFieldFocus) {
		t.Errorf("the popover the plugin field opened closed: the focus is on %v; want the field (its onFocus)", e.r.Source().FocusTag())
	}
}

// When the field that had the focus goes (a search swapped for results),
// the popover takes the focus back instead of leaving it nowhere.
func TestPopoverTakesFocusBackFromRemovedField(t *testing.T) {
	e := newPopEnv(t)
	e.tree(popoverJS(1, true, 31, `{"t":"div","k":2,"c":[`+popField(3, true, 41)+`]}`))
	e.frames(4)
	if !e.called(41) || e.r.Source().Focused(nil) {
		t.Fatal("the autoFocus field never got the focus")
	}
	e.tree(popoverJS(1, true, 31, popText(2, "results")))
	e.frames(4)
	if e.r.Source().Focused(nil) {
		t.Error("the focused field went and the focus is nowhere; want the popover to take it back")
	}
}

// resultLog is a bridge that answers DispatchResult with stop and
// records the Escape keydowns dispatched.
type resultLog struct {
	callLog
	mu       sync.Mutex
	stop     bool
	keydowns []int64
}

func (b *resultLog) DispatchResult(target int64, ev []byte, done func(bool)) {
	b.mu.Lock()
	if strings.Contains(string(ev), `"key":"Escape"`) && strings.Contains(string(ev), `"type":"keydown"`) {
		b.keydowns = append(b.keydowns, target)
	}
	stop := b.stop
	b.mu.Unlock()
	done(stop)
}

// A plugin's <input> in a Popover gets the Escape keydown first: a
// listener that stops it keeps the popover open (a filter cleared
// instead); with none stopping it, the popover closes.
func TestPopoverInputCanStopEscape(t *testing.T) {
	const onClose = 31
	e := newPopEnv(t)
	rl := &resultLog{stop: true}
	slackc.SetBridge(rl)
	e.log = &rl.callLog
	e.tree(popoverJS(1, true, onClose, `{"t":"input","k":7,"p":{"autoFocus":true}}`))
	e.frames(4)
	e.key(key.NameEscape, 0)
	rl.mu.Lock()
	kd := slices.Clone(rl.keydowns)
	rl.mu.Unlock()
	if len(kd) != 1 || kd[0] != 7 {
		t.Fatalf("Escape keydowns dispatched at %v; want one, at the focused input (7)", kd)
	}
	if e.called(onClose) {
		t.Error("the input's listener stopped the Escape and the popover closed anyway")
	}
	rl.mu.Lock()
	rl.stop = false
	rl.mu.Unlock()
	e.key(key.NameEscape, 0)
	if !e.called(onClose) {
		t.Error("no listener stopped the input's Escape and the popover didn't close")
	}
}

// eventLog is a bridge whose function calls with a DOM event answer
// stop (slackc.EventBridge) and record what the event was.
type eventLog struct {
	callLog
	mu     sync.Mutex
	stop   bool
	events []string // "<fn>:<args>"
}

func (b *eventLog) CallEvent(fn int64, args []byte, done func(bool)) {
	b.add(fn)
	b.mu.Lock()
	b.events = append(b.events, strconv.FormatInt(fn, 10)+":"+string(args))
	stop := b.stop
	b.mu.Unlock()
	done(stop)
}

// A FormTextInput's onKeyDown gets React's synthetic event (it can call
// stopPropagation and preventDefault): one that stops an Escape (a search
// field clearing its query) keeps the Popover around it open; one that
// doesn't, and no DOM listener stopping it either, closes it.
func TestFormTextInputOnKeyDownCanStopEscape(t *testing.T) {
	const onClose, onKeyDown = 31, 71
	e := newPopEnv(t)
	el := &eventLog{stop: true}
	slackc.SetBridge(el)
	e.log = &el.callLog
	field := `{"t":"@","n":"FormTextInput","k":3,"p":{"autoFocus":true,"value":"","onKeyDown":{"$fn":71}}}`
	e.tree(popoverJS(1, true, onClose, `{"t":"div","k":2,"c":[`+field+`]}`))
	e.frames(4)
	e.key(key.NameEscape, 0)
	got := e.log.take()
	if !slices.Contains(got, onKeyDown) {
		t.Fatalf("Escape in the field called %v; want its onKeyDown (%d)", got, onKeyDown)
	}
	if slices.Contains(got, onClose) {
		t.Error("onKeyDown stopped the Escape and the popover closed anyway")
	}
	el.mu.Lock()
	ev := el.events[len(el.events)-1]
	el.mu.Unlock()
	if !strings.Contains(ev, `"$event"`) || !strings.Contains(ev, `"key":"Escape"`) {
		t.Errorf("onKeyDown's argument %s; want an Escape keydown marked as a DOM event ($event)", ev)
	}
	el.mu.Lock()
	el.stop = false
	el.mu.Unlock()
	e.key(key.NameEscape, 0)
	if got := e.log.take(); !slices.Contains(got, onClose) {
		t.Errorf("onKeyDown let the Escape go: calls %v; want the popover's onClose (%d)", got, onClose)
	}
}

// focusedRich is a RichTextInput whose editor takes the focus as it
// mounts (as a click into it does): a composer.Editor, which
// composer.KeepFocus holds when it misses a frame.
func init() {
	slackc.RegisterHost(func(gtx layout.Context, h *slackc.Host) layout.Dimensions {
		d := richTextInput(gtx, h)
		if st := stateOf[richInputState](h); st.ed != nil && !st.focused && gtx.Source.Enabled() && !gtx.Focused(st.ed) {
			gtx.Execute(key.FocusCmd{Tag: st.ed})
		}
		return d
	}, "TestFocusedRichTextInput")
}

// Escape in a Popover's RichTextInput with nothing to cancel closes the
// Popover (the editor passes it on), and when the plugin closes it the
// focus goes back to the composer, which had it when the popover opened:
// the hidden editor doesn't keep it (KeepFocus held it, typing went into
// the hidden box, then the focus went nowhere for good).
func TestRichTextInputPopoverGivesFocusBack(t *testing.T) {
	const onClose = 31
	e := newPopEnv(t)
	e.frames(1)
	e.r.Source().Execute(key.FocusCmd{Tag: &e.comp})
	e.frames(2)
	rich := `{"t":"@","n":"TestFocusedRichTextInput","k":3,"p":{"value":null}}`
	e.tree(popoverJS(1, true, onClose, `{"t":"div","k":2,"c":[`+rich+`]}`))
	e.frames(4)
	if e.r.Source().Focused(&e.comp) || e.r.Source().Focused(nil) {
		t.Fatalf("the popover's editor didn't take the focus (on %v)", e.r.Source().FocusTag())
	}
	e.key(key.NameEscape, 0)
	if !e.called(onClose) {
		t.Fatal("Escape in the popover's RichTextInput didn't close the popover (no onClose)")
	}
	e.tree(popoverJS(1, false, onClose, `{"t":"div","k":2,"c":[`+rich+`]}`))
	e.frames(1)
	if !e.r.Source().Focused(&e.comp) {
		t.Errorf("the popover closed: the focus is on %v; want the composer back, in that frame", e.r.Source().FocusTag())
	}
	e.frames(8)
	if !e.r.Source().Focused(&e.comp) {
		t.Errorf("frames after the popover closed the focus is on %v; want the composer", e.r.Source().FocusTag())
	}
}

// Taut's ThreadJump panel in a kit Popover: under its button from the first
// frames with the pointer never moved, inside the window, as Slack's date
// picker card with the plugin's grid.

type popRects struct {
	*callLog
	rects map[int64][4]float32
}

func (r *popRects) SetRects(m map[int64][4]float32) {
	for k, v := range m {
		r.rects[k] = v
	}
}

func jumpPanel(anchorY int) string {
	btn := func(k int, label string) string {
		return fmt.Sprintf(`{"t":"@","n":"Button","k":%d,"p":{"type":"outline","size":"small"},"c":[{"t":"#","v":%q}]}`, k, label)
	}
	dateLabel := func(k int, class string) string {
		return fmt.Sprintf(`{"t":"@","n":"Button","k":%d,"p":{"type":"outline","size":"small"},"c":[`+
			`{"t":"span","k":%d,"p":{%s},"c":[{"t":"@","n":"SvgIcon","k":%d,"p":{"name":"calendar","size":20}}]},{"t":"#","v":"Jump to date"}]}`,
			k, k+1, class, k+2)
	}
	return `[{"t":"style","k":90,"c":[{"t":"#","v":".pane{margin-left:300px;padding-top:200px}` +
		`.taut-jump-panel{display:grid;grid-template-columns:1fr 1fr;gap:8px;width:300px}` +
		`.taut-jump-panel__date{grid-column:1 / -1}.taut-jump-panel__date > .c-button{width:100%}"}]},` +
		`{"t":"div","k":1,"p":{"className":"pane"},"c":[` +
		fmt.Sprintf(`{"t":"@","n":"Popover","k":2,"p":{"isOpen":true,"position":"bottom-right","offsetY":4,`+
			`"targetBounds":{"x":700,"y":%d,"width":36,"height":36}},"c":[`, anchorY) +
		`{"t":"div","k":3,"p":{"className":"c-date_picker__dropdown taut-jump-panel"},"c":[` +
		btn(4, "Top") + `,` + btn(5, "Bottom") + `,` +
		`{"t":"div","k":6,"p":{"className":"taut-jump-panel__date"},"c":[{"t":"@","n":"DatePickerTrigger","k":7,"p":{},"c":[` +
		dateLabel(8, `"className":"margin_right_50"`) + `]}]}]}]},` +
		// the same label twice with nothing stretching it: the class is 8px
		dateLabel(20, `"className":"margin_right_50"`) + `,` + dateLabel(30, ``) + `]}]`
}

func testPopoverPlacesThreadJumpPanel(t *testing.T) {
	for _, anchorY := range []int{40, 540} {
		e := newPopEnv(t)
		log := &popRects{callLog: e.log, rects: map[int64][4]float32{}}
		slackc.SetBridge(log)
		e.tree(jumpPanel(anchorY))
		e.frames(5)
		near := func(what string, got, want float32) {
			t.Helper()
			if math.Abs(float64(got-want)) > 1 {
				t.Errorf("anchor y %d: %s = %v, want %v (rects %v)", anchorY, what, got, want, log.rects)
			}
		}
		panel, top, date := log.rects[3], log.rects[4], log.rects[8]
		near("panel width", panel[2], 300)
		near("panel right edge, the button's", panel[0]+panel[2], 736)
		if anchorY == 40 {
			near("panel top, 4px under the button", panel[1], 80)
		} else {
			near("panel bottom, flipped above the button", panel[1]+panel[3], 540)
		}
		near("card padding, left", top[0]-panel[0], 16)
		near("card padding, top", top[1]-panel[1], 16)
		near("Top's grid column", top[2], 130)
		near("Jump to date spans the card", date[2], 268)
		near("margin_right_50", log.rects[20][2]-log.rects[30][2], 8)
	}
}
