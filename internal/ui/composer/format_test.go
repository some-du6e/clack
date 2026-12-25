package composer

import (
	"fmt"
	"image"
	"reflect"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/paritytest"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

// fmtRig is a channel composer driven through a real input.Router at a
// given width, with the formatting toolbar on or off.
type fmtRig struct {
	t   *testing.T
	c   *Composer
	h   *ovHost
	r   input.Router
	ops op.Ops
	now time.Time
	w   int

	ptrT time.Duration // the last mouse event's time (the plugin format tests)
}

func newFmtRig(t *testing.T, w int, toolbar bool) *fmtRig {
	t.Helper()
	app, _ := syntheticApp(t, func(*store.Store) {})
	return newFmtRigOn(t, w, toolbar, &ovHost{slickHost: &slickHost{app: app, th: theme.New(false)}})
}

// newFmtRigOn is newFmtRig over host h (a plugin env's).
func newFmtRigOn(t *testing.T, w int, toolbar bool, h *ovHost) *fmtRig {
	t.Helper()
	stubTyping(t)
	old := showFormatting
	t.Cleanup(func() { showFormatting = old })
	formattingWrite.Lock()
	formattingWrite.pending, formattingWrite.on = 1, toolbar // stands in for the pref
	formattingWrite.Unlock()
	t.Cleanup(func() { formattingWrite.Lock(); formattingWrite.pending = 0; formattingWrite.Unlock() })
	showFormatting = toolbar
	g := &fmtRig{t: t, h: h, now: time.Now(), w: w}
	g.c = freshComposer(t, g.h)
	g.c.Focus()
	g.settle()
	if !g.c.ed.Focused(layout.Context{Source: g.r.Source()}) {
		t.Fatal("the editor didn't take the focus")
	}
	return g
}

func (g *fmtRig) frame() {
	g.ops.Reset()
	gtx := layout.Context{Ops: &g.ops, Source: g.r.Source(), Now: g.now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(g.w, 400)}}
	slackc.Frame(gtx)
	g.c.Layout(gtx)
	g.r.Frame(&g.ops)
	g.now = g.now.Add(16 * time.Millisecond)
}

func (g *fmtRig) settle() {
	for range 4 {
		g.frame()
	}
}

// draft puts text in the composer and selects [lo, hi).
func (g *fmtRig) draft(text string, lo, hi int) {
	d := NewDoc()
	d.Insert(0, text, Attr{})
	g.c.ed.SetDoc(d)
	g.c.ed.SetSelection(lo, hi)
	g.settle()
}

// click is a left click at p (composer coordinates).
func (g *fmtRig) click(p image.Point) {
	pos := f32.Pt(float32(p.X)+.5, float32(p.Y)+.5)
	g.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pos})
	g.frame()
	g.r.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pos},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pos},
	)
	g.settle()
}

// expect checks [lo, hi) has s (or not) and the rest of the draft never
// does, and that the selection is still [lo, hi) (Slack keeps it).
func (g *fmtRig) expect(how string, s Style, lo, hi int, on bool) {
	g.t.Helper()
	d := g.c.ed.Doc()
	if got := d.HasStyle(lo, hi, s); got != on {
		g.t.Errorf("%s: style %v on [%d,%d) is %v, want %v (styles %v)", how, s, lo, hi, got, on, edStyles(d))
	}
	if !on {
		for i := lo; i < hi; i++ {
			if d.Attrs[i].Style&s != 0 {
				g.t.Errorf("%s: rune %d keeps %v after the toggle off", how, i, s)
			}
		}
	}
	for i := 0; i < d.Len(); i++ {
		if (i < lo || i >= hi) && d.Attrs[i].Style&s != 0 {
			g.t.Errorf("%s: rune %d outside the selection got %v", how, i, s)
		}
	}
	if a, b := g.c.ed.Selection(); min(a, b) != lo || max(a, b) != hi {
		g.t.Errorf("%s: selection now [%d,%d), want [%d,%d) kept", how, a, b, lo, hi)
	}
}

var fmtKeys = []struct {
	name  string
	key   key.Name
	mods  key.Modifiers
	style Style
	btn   crBtn
}{
	// SlackKeyboard's bindings (applyFormattingFromShortcut)
	{"bold", "B", key.ModShortcut, Bold, crBold},
	{"italic", "I", key.ModShortcut, Italic, crItalic},
	{"strike", "X", key.ModShortcut | key.ModShift, Strike, crStrike},
	{"code", "C", key.ModShortcut | key.ModShift, Code, crCode},
}

func TestFormatSelection(t *testing.T) {
	t.Run("FormatKeysOnSelection", subFormatKeysOnSelection)
	t.Run("FormatButtonsOnSelection", subFormatButtonsOnSelection)
	t.Run("FormatMoreMenuCodeOnSelection", subFormatMoreMenuCodeOnSelection)
	t.Run("FloatBarCodeOnSelection", subFloatBarCodeOnSelection)
	t.Run("CodeOnMixedSelection", subCodeOnMixedSelection)
	t.Run("CodeOnSelectionWithEmojiAndLink", subCodeOnSelectionWithEmojiAndLink)
}

// The format shortcuts on a selection (SlackKeyboard → applyFormatting
// FromShortcut → applyFormattingToSelection): each puts its format on the
// selected text and nowhere else, keeps the selection, and a second press
// takes it off (getFormat(index, length)[format] is set only when all of
// it has it). Karim (α.85): ⌘⇧C didn't make a selection code while typed
// backticks did.
func subFormatKeysOnSelection(t *testing.T) {
	g := newFmtRig(t, 900, true)
	for _, k := range fmtKeys {
		g.draft("make this formatted", 5, 9)
		for _, on := range []bool{true, false} {
			g.r.Queue(key.Event{Name: k.key, Modifiers: k.mods, State: key.Press})
			g.settle()
			g.expect(k.name+" key", k.style, 5, 9, on)
		}
	}
}

// The formatting toolbar's buttons, clicked with the mouse on a selection,
// do what their shortcuts do: TextyFormattingBar's onClick runs
// applyFormattingToSelection on quill.getSelection().
func subFormatButtonsOnSelection(t *testing.T) {
	g := newFmtRig(t, 900, true)
	if g.c.ui.fmtHidden != 0 {
		t.Fatalf("%d buttons folded at 900px", g.c.ui.fmtHidden)
	}
	for _, k := range fmtKeys {
		g.draft("make this formatted", 5, 9)
		r := g.c.ui.rect[k.btn].Add(image.Pt(0, g.c.top))
		if r.Empty() {
			t.Fatalf("%s: no button rect", k.name)
		}
		for _, on := range []bool{true, false} {
			g.click(r.Min.Add(r.Size().Div(2)))
			g.expect(k.name+" button", k.style, 5, 9, on)
		}
	}
}

// A narrow composer folds the trailing buttons (Code among them) into the
// bar's ⋯ menu; its Code item formats the selection like the button.
func subFormatMoreMenuCodeOnSelection(t *testing.T) {
	g := newFmtRig(t, 300, true)
	folded := false
	for _, id := range crFmtOrder[len(crFmtOrder)-g.c.ui.fmtHidden:] {
		folded = folded || id == crCode
	}
	if !folded {
		t.Fatalf("Code isn't in the ⋯ menu at 300px (%d folded)", g.c.ui.fmtHidden)
	}
	g.draft("make this formatted", 5, 9)
	for _, on := range []bool{true, false} {
		r := g.c.ui.rect[crFmtMore].Add(image.Pt(0, g.c.top))
		n := len(g.h.overlays)
		g.click(r.Min.Add(r.Size().Div(2)))
		if len(g.h.overlays) == n {
			t.Fatal("⋯ opened no menu")
		}
		m, ok := g.h.last().(*popups.Menu)
		if !ok {
			t.Fatalf("⋯ opened %T", g.h.last())
		}
		var code *popups.MenuItem
		for i, it := range m.Items() {
			if it.Label == "Code" {
				code = &m.Items()[i]
			}
		}
		if code == nil || code.Do == nil || code.Disabled {
			t.Fatalf("no enabled Code item in %+v", m.Items())
		}
		code.Do()
		g.settle()
		g.expect("⋯ Code", Code, 5, 9, on)
	}
}

// With the toolbar off the floating bar's Code button formats the
// selection too.
func subFloatBarCodeOnSelection(t *testing.T) {
	g := newFmtRig(t, 900, false)
	g.draft("make this formatted", 5, 9)
	if !g.c.fbar.shown {
		t.Fatal("no floating bar")
	}
	bi := -1
	for i, id := range crFmtOrder {
		if id == crCode {
			bi = i
		}
	}
	for _, on := range []bool{true, false} {
		g.c.fbar.btns[bi].Click()
		g.settle()
		g.expect("floating Code", Code, 5, 9, on)
	}
}

// Code on a selection across a line break and over text that's already
// bold: every selected character takes the code format (the line break
// none), and the bold stays (Slack's formatText only sets code).
func subCodeOnMixedSelection(t *testing.T) {
	e := NewEditor()
	d := NewDoc()
	d.Insert(0, "ab cd\nef gh", Attr{})
	d.SetStyle(3, 5, Bold, true)
	e.SetDoc(d)
	e.SetSelection(1, 8)
	e.ToggleStyle(Code)
	for i := 1; i < 8; i++ {
		if d := e.Doc(); d.Runes[i] != '\n' && d.Attrs[i].Style&Code == 0 {
			t.Errorf("rune %d (%q) not code: %v", i, d.Runes[i], edStyles(d))
		}
	}
	if !e.Doc().HasStyle(3, 5, Bold) {
		t.Error("code dropped the bold")
	}
	e.ToggleStyle(Code)
	if !e.Doc().HasStyle(3, 5, Bold) || e.Doc().HasStyle(1, 8, Code) {
		t.Errorf("toggle off: %v", edStyles(e.Doc()))
	}
}

// TestComposerSelectionOverCode: selected text on a code block line and in
// an inline code chip shows the highlight (Slack's ::selection over the
// pre's and the code's backgrounds): under the selection's rects most
// pixels differ from the same draft unselected. Light and dark, with the
// colours Composer.editorStyle takes from the theme.
func TestComposerSelectionOverCode(t *testing.T) {
	sh := theme.NewShaper()
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			th := theme.Bare(dark)
			st := DefaultEditorStyle(sh)
			p := &th.C
			st.Color, st.CodeColor, st.CodeBg, st.CodeBorder = p.Fg, p.CodeFg, p.CodeBg, p.CodeBorder
			st.PreBg, st.PreBorder, st.Selection = p.PreBg, p.CodeBorder, p.Selection

			e := NewEditor()
			d := NewDoc()
			d.Insert(0, "plain\nselected code line\na chipword b", Attr{})
			d.Lines[1].Kind = CodeBlock
			chip0 := len([]rune("plain\nselected code line\na "))
			d.SetStyle(chip0, chip0+len("chipword"), Code, true)
			e.SetDoc(d)

			const w, h = 360, 160
			render := func(lo, hi int) *image.RGBA {
				e.SetSelection(lo, hi)
				var ops op.Ops
				paint.FillShape(&ops, p.Bg, clip.Rect{Max: image.Pt(w, h)}.Op())
				gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, h))}
				e.Layout(gtx, st)
				return pixeltest.Render(t, w, h, &ops)
			}
			plain := render(0, 0)
			sel := render(0, d.Len())
			for _, c := range []struct {
				what   string
				lo, hi int
			}{{"code block", 6, 6 + len("selected code line")}, {"inline code", chip0, chip0 + len("chipword")}} {
				changed, area := 0, 0
				e.lay.forRange(c.lo, c.hi, func(li, x0, x1 int, nl bool) {
					ln := &e.lay.lines[li]
					r := image.Rect(x0+1, ln.top+1, x1-1, ln.top+ln.h-1)
					for y := r.Min.Y; y < r.Max.Y; y++ {
						for x := r.Min.X; x < r.Max.X; x++ {
							area++
							a, b := plain.RGBAAt(x, y), sel.RGBAAt(x, y)
							if absDiff(a.R, b.R) > 8 || absDiff(a.G, b.G) > 8 || absDiff(a.B, b.B) > 8 {
								changed++
							}
						}
					}
				})
				if area == 0 {
					t.Fatalf("%s: no selection rects", c.what)
				}
				if changed < area*4/10 {
					t.Errorf("%s: %d of %d pixels under the selection changed: the highlight is hidden", c.what, changed, area)
				}
			}
		})
	}
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

// Code on a selection with an emoji and a truncated link
// (maybeAdaptDeltaForCode): the emoji becomes its :name: text and the
// link's "[…]" text its URL, unformatted and then code like the rest; the
// selection covers the new text. Taking code off leaves the text.
func subCodeOnSelectionWithEmojiAndLink(t *testing.T) {
	const url = "https://example.com/a/long/path/z"
	e := NewEditor()
	d := NewDoc()
	pos := d.Insert(0, "see ", Attr{})
	pos = d.InsertAtom(pos, &Atom{Kind: AtomEmoji, ID: "smile", Text: ":smile:", Uni: "\U0001F604"})
	pos = d.Insert(pos, " at ", Attr{})
	pos = d.Insert(pos, "https://example.com/a[…]/z", Attr{Link: url, Style: Bold})
	d.Insert(pos, " ok", Attr{})
	e.SetDoc(d)
	e.SetSelection(0, e.Doc().Len()-3) // up to before " ok"
	e.ToggleStyle(Code)
	want := "see :smile: at " + url
	if got := e.Doc().String(0, e.Doc().Len()); got != want+" ok" {
		t.Fatalf("text %q, want %q", got, want+" ok")
	}
	n := len([]rune(want))
	if a, b := e.Selection(); a != 0 || b != n {
		t.Errorf("selection [%d,%d), want [0,%d) over the new text", a, b, n)
	}
	dd := e.Doc()
	for i := 0; i < n; i++ {
		if dd.Attrs[i].Atom != nil || dd.Attrs[i].Style&Code == 0 {
			t.Errorf("rune %d (%q) not code text: %+v", i, dd.Runes[i], dd.Attrs[i])
		}
		if i >= len([]rune("see :smile: at ")) && (dd.Attrs[i].Link != "" || dd.Attrs[i].Style&Bold != 0) {
			t.Errorf("rune %d of the URL keeps the link's formats: %+v", i, dd.Attrs[i])
		}
	}
	for i := n; i < dd.Len(); i++ {
		if dd.Attrs[i].Style&Code != 0 {
			t.Errorf("rune %d after the selection is code", i)
		}
	}
	e.ToggleStyle(Code)
	if got := e.Doc().String(0, e.Doc().Len()); got != want+" ok" || e.Doc().HasStyle(0, n, Code) {
		t.Errorf("toggle off: %q code %v", got, e.Doc().HasStyle(0, n, Code))
	}
}

func TestTruncatedLinkText(t *testing.T) {
	const url = "https://example.com/a/long/path/z"
	for _, c := range []struct {
		text string
		want bool
	}{
		{"https://example.com/a[…]/z", true},
		{"https://example.com/a[…]path/z", true},
		{"https://example.com/a[…]", false}, // at the end
		{"[…]/z", false},                    // at the start
		{"https://other.com/[…]/z", false},
		{"https://example.com/a[…]/q", false},
		{"https://example.com/a/long/path/z", false},
		{"a[…]b[…]z", false},
	} {
		if got := truncatedLinkText(c.text, url); got != c.want {
			t.Errorf("%q: %v, want %v", c.text, got, c.want)
		}
	}
}

// TestInlineCodeDraws: a draft with `sho` in inline code (the reported
// blank chip) shapes real outlines in the code font, and (with a GPU) the
// chip shows CodeColor glyphs over CodeBg. Light and dark, with the
// colours Composer.editorStyle takes from the theme.
func TestInlineCodeDraws(t *testing.T) {
	sh := theme.NewShaper()
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			th := theme.Bare(dark)
			st := DefaultEditorStyle(sh)
			p := &th.C
			st.Color, st.CodeColor, st.CodeBg, st.CodeBorder = p.Fg, p.CodeFg, p.CodeBg, p.CodeBorder

			e := NewEditor()
			d := NewDoc()
			d.Insert(0, "a sho b", Attr{})
			d.SetStyle(2, 5, Code, true)
			e.SetDoc(d)

			const w, h = 300, 40
			var ops op.Ops
			paint.FillShape(&ops, p.Bg, clip.Rect{Max: image.Pt(w, h)}.Op())
			gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, h))}
			e.Layout(gtx, st)

			var code *tlItem
			for pi := range e.lay.paras {
				for ii := range e.lay.paras[pi].items {
					if it := &e.lay.paras[pi].items[ii]; it.code {
						code = it
					}
				}
			}
			if code == nil || code.shape == nil || len(code.shape.glyphs) == 0 {
				t.Fatalf("no shaped inline-code item: %+v", e.lay.paras)
			}
			path := sh.Shape(code.shape.glyphs)
			if !reflect.ValueOf(path).FieldByName("hasSegments").Bool() {
				t.Fatal("inline code glyphs have no outline (drawn as nothing)")
			}

			img := pixeltest.Render(t, w, h, &ops)
			all := image.Rect(0, 0, w, h)
			if n := pixeltest.Ink(img, all, st.CodeColor, st.CodeBg); n < 8 {
				t.Errorf("%d CodeColor pixels, want ≥8 (blank code chip)", n)
			}
			if n := pixeltest.Count(img, all, st.CodeBg, 3); n < 40 {
				t.Errorf("%d CodeBg pixels: no code chip", n)
			}
		})
	}
}

// typingShaped is shaped like Better Typing Indicator, the plugin Karim's
// composer runs under (α.89): MessagePaneInput and ThreadTypingIndicator
// wrapped in a conversation context, a TypingNames patch that reads it,
// and a stylesheet (api.setStyle) for its typing line. With it the whole
// composer is drawn from the plugin's tree (MessagePaneInput's root), its
// parts as natives in that tree's slots.
const typingShaped = `(() => {
const TautPlugin = globalThis.TautPlugin
class TypingShaped extends TautPlugin {
  static id = 'TypingShaped'
  static pluginName = 'Typing Shaped'
  static description = 'a Better Typing Indicator shaped plugin (test)'
  static authors = ['test']
  static defaultConfig = { enabled: true }
  start() {
    const R = globalThis.React
    const Conv = R.createContext(null)
    this.api.setStyle('.taut-typing-indicator { display: block; flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; } .taut-typing-indicator__member { color: inherit; }')
    const wrap = (Original) => (props) => {
      const v = R.useMemo(() => ({ channelId: props.channelId, threadTs: props.threadTs }), [props.channelId, props.threadTs])
      return R.createElement(Conv.Provider, { value: v }, R.createElement(Original, { ...props }))
    }
    this.api.patchComponent('MessagePaneInput', wrap)
    this.api.patchComponent('ThreadTypingIndicator', wrap)
    this.api.patchComponent('TypingNames', (Original) => (props) => {
      const conv = R.useContext(Conv)
      if (!conv) return R.createElement(Original, props)
      return R.createElement('span', { className: 'taut-typing-indicator' }, R.createElement(Original, props))
    })
  }
  stop() {}
}
return TypingShaped
})()`

// plugRig is fmtRig over a composer drawn from typingShaped's tree.
func plugRig(t *testing.T) (*fmtRig, *slickEnv) {
	t.Helper()
	e := startTautCode(t, []byte(typingShaped), nil, nil)
	e.until(10*time.Second, "the plugin's patches", nil, func() bool {
		return slackc.Patched("MessagePaneInput") && slackc.Patched("TypingNames")
	})
	g := newFmtRigOn(t, 900, true, &ovHost{slickHost: e.h})
	e.why = func() string { return g.state(crStrike) }
	e.until(10*time.Second, "the composer through the plugin's tree", g.frame, func() bool {
		_, ok := e.treeWith(`"n":"MessageInputRoadblock"`)
		return ok && g.c.ui.f.boxOK
	})
	g.settle()
	if g.c.BoxVanished() {
		t.Fatal("the composer vanished under the plugin")
	}
	if !g.c.ed.Focused(layout.Context{Source: g.r.Source()}) {
		g.c.Focus()
		g.settle()
	}
	return g, e
}

// state is what a failure logs: the button, the selection and the box.
func (g *fmtRig) state(id crBtn) string {
	a, b := g.c.ed.Selection()
	return fmt.Sprintf("btn %v rect %v (top %d) pressed %v hovered %v shown %b; sel [%d,%d); focused %v; box %v ok %v; styles %v",
		id, g.c.ui.rect[id], g.c.top, g.c.ui.btn[id].Pressed(), g.c.ui.btn[id].Hovered(), g.c.ui.shown,
		a, b, g.c.ed.Focused(layout.Context{Source: g.r.Source()}), g.c.ui.f.box, g.c.ui.f.boxOK, edStyles(g.c.ed.Doc()))
}

var fmtPlugButtons = append(fmtKeys[:len(fmtKeys):len(fmtKeys)], struct {
	name  string
	key   key.Name
	mods  key.Modifiers
	style Style
	btn   crBtn
}{"underline", "U", key.ModShortcut, Underline, crUnderline})

func TestPluginComposerFormat(t *testing.T) {
	t.Run("PluginComposerFormatButtonsOnSelection", subPluginComposerFormatButtonsOnSelection)
	t.Run("PluginComposerFormatButtonsWhileTyping", subPluginComposerFormatButtonsWhileTyping)
	t.Run("PluginComposerFormatButtonsAfterDragSelect", subPluginComposerFormatButtonsAfterDragSelect)
	t.Run("FormatButtonsMouseOnSelection", subFormatButtonsMouseOnSelection)
	t.Run("FormatButtonHoverResetWhenUndrawn", subFormatButtonHoverResetWhenUndrawn)
	t.Run("PluginComposerFormatKeysOnSelection", subPluginComposerFormatKeysOnSelection)
	t.Run("PluginComposerTypedTildesStrike", subPluginComposerTypedTildesStrike)
}

// Karim (α.89, macOS, under Better Typing Indicator): "I can't click the
// freaking strikethrough button while selecting". With a plugin patching
// MessagePaneInput the composer is drawn from the plugin's tree, and a
// hover or a press makes slackc lay it out again, measuring the chrome
// with the box's draw reused; the chrome reset the buttons that measure
// pass hadn't laid out, the hovered and pressed one among them, so the
// release came to a button that was never pressed. A mouse click on each
// formatting button (press and release in frames of their own) formats
// the selected word, keeps it selected, and a second click takes the
// format off, as without plugins and in Slack.
func subPluginComposerFormatButtonsOnSelection(t *testing.T) {
	g, _ := plugRig(t)
	mouseFormatButtons(t, g, false)
}

// The same while someone types: the plugin's typing line (its own span
// around TypingNames) is in the composer's tree.
func subPluginComposerFormatButtonsWhileTyping(t *testing.T) {
	g, e := plugRig(t)
	hub := typingHub(e.app)
	hub.mu.Lock()
	hub.m[draftKey(tChGen, "")] = map[string]typer{"UALICE": {name: "alice", until: time.Now().Add(time.Hour)}}
	hub.mu.Unlock()
	e.until(10*time.Second, "the plugin's typing line", g.frame, func() bool {
		_, ok := e.treeWith(`taut-typing-indicator`)
		return ok
	})
	g.settle()
	mouseFormatButtons(t, g, false)
}

// The word selected with a mouse drag first, as Karim did.
func subPluginComposerFormatButtonsAfterDragSelect(t *testing.T) {
	g, _ := plugRig(t)
	mouseFormatButtons(t, g, true)
}

// The same mouse clicks without plugins.
func subFormatButtonsMouseOnSelection(t *testing.T) {
	g := newFmtRig(t, 900, true)
	mouseFormatButtons(t, g, false)
	mouseFormatButtons(t, g, true)
}

// A hovered button that isn't drawn for a frame (the toolbar hidden) loses
// its hover, so its tooltip doesn't pop when it comes back: the reset the
// chrome now makes once per frame (chrome.endFrame).
func subFormatButtonHoverResetWhenUndrawn(t *testing.T) {
	g := newFmtRig(t, 900, true)
	r := g.c.ui.rect[crBold].Add(image.Pt(0, g.c.top))
	g.mouseMove(r.Min.Add(r.Size().Div(2)))
	if !g.c.ui.btn[crBold].Hovered() {
		t.Fatalf("Bold isn't hovered (%s)", g.state(crBold))
	}
	formattingWrite.Lock()
	formattingWrite.on = false
	formattingWrite.Unlock()
	showFormatting = false
	g.frame()
	if g.c.ui.btn[crBold].Hovered() || !g.c.ui.rect[crBold].Empty() {
		t.Errorf("Bold kept its hover or rect with the toolbar hidden (%s)", g.state(crBold))
	}
}

// caretAt is where the caret at i is drawn, in composer coordinates.
func (g *fmtRig) caretAt(i int) image.Point {
	g.c.ed.SetSelection(i, i)
	g.settle()
	r := g.c.ed.CaretRect().Add(g.c.ui.InputOffset()).Add(image.Pt(0, g.c.top))
	return image.Pt(r.Min.X, (r.Min.Y+r.Max.Y)/2)
}

// dragSelect selects [lo, hi) with a mouse drag.
func (g *fmtRig) dragSelect(lo, hi int) {
	a, b := g.caretAt(lo), g.caretAt(hi)
	g.c.ed.SetSelection(0, 0)
	g.settle()
	g.mouseMove(a)
	g.mouseDown(a)
	for i := 1; i <= 4; i++ {
		g.mouse(pointer.Move, pointer.ButtonPrimary, a.Add(b.Sub(a).Mul(i).Div(4)))
		g.frame()
	}
	g.settle()
	g.mouseUp(b)
}

// mouseFormatButtons clicks each formatting button twice on "this" in
// "make this formatted" (selected with a drag when drag is set).
func mouseFormatButtons(t *testing.T, g *fmtRig, drag bool) {
	t.Helper()
	if g.c.ui.fmtHidden != 0 {
		t.Fatalf("%d buttons folded at 900px", g.c.ui.fmtHidden)
	}
	for _, k := range fmtPlugButtons {
		g.draft("make this formatted", 5, 9)
		if drag {
			g.dragSelect(5, 9)
			if a, b := g.c.ed.Selection(); min(a, b) != 5 || max(a, b) != 9 {
				t.Fatalf("%s: the drag selected [%d,%d), want [5,9)", k.name, a, b)
			}
		}
		for _, on := range []bool{true, false} {
			r := g.c.ui.rect[k.btn].Add(image.Pt(0, g.c.top))
			if r.Empty() {
				t.Fatalf("%s: no button rect (%s)", k.name, g.state(k.btn))
			}
			p := r.Min.Add(r.Size().Div(2))
			g.mouseMove(p)
			g.mouseDown(p)
			if !g.c.ui.btn[k.btn].Pressed() {
				t.Errorf("%s: the press on the button didn't hold (%s)", k.name, g.state(k.btn))
			}
			if a, b := g.c.ed.Selection(); min(a, b) != 5 || max(a, b) != 9 {
				t.Errorf("%s: the press moved the selection to [%d,%d)", k.name, a, b)
			}
			g.mouseUp(p)
			g.expect(fmt.Sprintf("%s button, drag %v (%s)", k.name, drag, g.state(k.btn)), k.style, 5, 9, on)
		}
	}
}

// The same with the shortcuts (⌘B, ⌘I, ⌘⇧X, ⌘⇧C) in the plugin's tree.
func subPluginComposerFormatKeysOnSelection(t *testing.T) {
	g, _ := plugRig(t)
	for _, k := range fmtKeys {
		g.draft("make this formatted", 5, 9)
		for _, on := range []bool{true, false} {
			g.r.Queue(key.Event{Name: k.key, Modifiers: k.mods, State: key.Press})
			g.settle()
			g.expect(k.name+" key", k.style, 5, 9, on)
		}
	}
}

// Typed ~burned~ turns into struck-through "burned" as it is typed
// (SlackMarkdown's strike rule), in the plugin's tree too: both in one go
// and with the tildes typed around a word already there, which is how
// Karim's draft had them.
func subPluginComposerTypedTildesStrike(t *testing.T) {
	g, _ := plugRig(t)
	for _, c := range []struct {
		name  string
		start string
		at    []int // where each tilde is typed, in order
		typed string
	}{
		{"typed in order", "", nil, "~burned~ slack"},
		{"tildes around a word", "burned slack", []int{0, 7}, ""},
	} {
		g.draft(c.start, len([]rune(c.start)), len([]rune(c.start)))
		for _, r := range c.typed {
			g.typeRune(string(r))
		}
		for _, at := range c.at {
			g.c.ed.SetSelection(at, at)
			g.settle()
			g.typeRune("~")
		}
		d := g.c.ed.Doc()
		if got := d.Text(); got != "burned slack" {
			t.Errorf("%s: text %q, want the tildes gone (styles %v)", c.name, got, edStyles(d))
			continue
		}
		if !d.HasStyle(0, 6, Strike) || d.HasStyle(6, d.Len(), Strike) {
			t.Errorf("%s: strike on %v, want on \"burned\" only", c.name, edStyles(d))
		}
	}
}

// mouseMove, mouseDown and mouseUp are a mouse click's events, each in
// frames of its own as from a real mouse (a queued press and release are
// handled in one Clickable update and never see a frame between them).
func (g *fmtRig) mouseMove(p image.Point) {
	g.mouse(pointer.Move, 0, p)
	g.settle()
}

func (g *fmtRig) mouseDown(p image.Point) {
	g.mouse(pointer.Press, pointer.ButtonPrimary, p)
	g.settle()
}

func (g *fmtRig) mouseUp(p image.Point) {
	g.mouse(pointer.Release, 0, p)
	g.settle()
}

// mouse queues one mouse event, a second after the last one (events at
// one time count as a double click).
func (g *fmtRig) mouse(k pointer.Kind, b pointer.Buttons, p image.Point) {
	g.ptrT += time.Second
	g.r.Queue(pointer.Event{Kind: k, Source: pointer.Mouse, Buttons: b, Position: ptrAt(p), Time: g.ptrT})
}

func ptrAt(p image.Point) f32.Point { return f32.Pt(float32(p.X)+.5, float32(p.Y)+.5) }

// typeRune types s at the caret the way the window does: an EditEvent,
// then the selection after it.
func (g *fmtRig) typeRune(s string) {
	a, b := g.c.ed.Selection()
	lo, hi := min(a, b), max(a, b)
	n := lo + len([]rune(s))
	g.r.Queue(key.EditEvent{Range: key.Range{Start: lo, End: hi}, Text: s}, key.SelectionEvent{Start: n, End: n})
	g.settle()
}

// mdDescribe draws a Doc the way the expected values (below, and in
// testdata/parity/md-convert.json) were written down from Slack's own
// code (nTS+, Yu2X, 4NfZ run on quill-delta in node): one "kind|runs"
// per line, a run's formats as {b,i,u,s,c,a=URL}.
func mdDescribe(d *Doc) string {
	var b strings.Builder
	for li := range d.Lines {
		if li > 0 {
			b.WriteByte('\n')
		}
		l := d.Lines[li]
		switch l.Kind {
		case Bullet:
			b.WriteString("bullet" + itoa(l.Indent))
		case Ordered:
			b.WriteString("ordered" + itoa(l.Indent))
		case Quote:
			b.WriteString("quote")
		case CodeBlock:
			b.WriteString("code")
		case Header1, Header2, Header3:
			b.WriteString("h" + itoa(int(l.Kind-Header1)+1))
		default:
			b.WriteString("para")
		}
		b.WriteByte('|')
		if l.Kind == Divider {
			b.WriteString("<hr>")
		}
		ls, le := d.LineStart(li), d.LineEnd(li)
		for i := ls; i < le; {
			a := d.Attrs[i]
			if at := a.Atom; at != nil {
				if at.Kind == AtomEmoji {
					b.WriteString("<emoji " + at.Text + ">")
				} else {
					b.WriteString("<@" + at.Text + ">")
				}
				i++
				continue
			}
			j := i
			for j < le && d.Attrs[j].Atom == nil && d.Attrs[j] == a {
				j++
			}
			var tags []string
			for _, s := range [...]struct {
				st Style
				t  string
			}{{Bold, "b"}, {Italic, "i"}, {Underline, "u"}, {Strike, "s"}, {Code, "c"}} {
				if a.Style&s.st != 0 {
					tags = append(tags, s.t)
				}
			}
			if a.Link != "" {
				tags = append(tags, "a="+a.Link)
			}
			txt := string(d.Runes[i:j])
			if len(tags) > 0 {
				b.WriteString("{" + strings.Join(tags, ",") + "}" + txt + "{/}")
			} else {
				b.WriteString(txt)
			}
			i = j
		}
	}
	return b.String()
}

// mdIn is a case's input in testdata/parity/md-convert.json: typed
// markdown and the selection (anchor, caret) when Mod+Shift+F is pressed.
type mdIn struct {
	Text   string `json:"text"`
	Anchor int    `json:"anchor"`
	Caret  int    `json:"caret"`
}

// mdOut is what comes of it: the document as mdDescribe draws it and the
// selection.
type mdOut struct {
	Doc string `json:"doc"`
	Lo  int    `json:"lo"`
	Hi  int    `json:"hi"`
}

// Mod+Shift+F on typed markdown: the results and selections Slack's
// convertMarkdown gives for the same text (its modules run in node on
// quill-delta 5.1.0; a collapsed caret converts the whole message, a
// selection only itself), in testdata/parity/md-convert.json
// (docs/PARITY.md).
func TestConvertMarkdownLikeSlack(t *testing.T) {
	s := paritytest.Load[mdIn, mdOut](t, "testdata/parity/md-convert.json")
	s.Run(t, paritytest.Check[mdIn, mdOut]{Clack: func(t *testing.T, in mdIn) mdOut {
		d := NewDoc()
		d.Insert(0, in.Text, Attr{})
		nd, a, k, _ := mdConvert(d, in.Anchor, in.Caret)
		// a selection made backwards stays backwards (Quill's has no
		// direction, so this one is Clack's rule)
		if in.Anchor > in.Caret && a < k {
			t.Errorf("anchor %d caret %d, want the anchor after the caret", a, k)
		}
		if len(nd.Lines) != strings.Count(string(nd.Runes), "\n")+1 {
			t.Errorf("%d lines for %q", len(nd.Lines), string(nd.Runes))
		}
		return mdOut{Doc: mdDescribe(nd), Lo: min(a, k), Hi: max(a, k)}
	}})
}

// Text that already has formats, mentions, emoji or block formats, the
// same cases run through Slack's code.
func TestConvertMarkdownKeepsWhatIsThere(t *testing.T) {
	karim := &Atom{Kind: AtomUser, ID: "U1", Text: "@karim"}
	smile := &Atom{Kind: AtomEmoji, ID: "smile", Text: ":smile:"}
	tada := &Atom{Kind: AtomEmoji, ID: "tada", Text: ":tada:"}
	type run struct {
		s    string
		a    Attr
		atom *Atom
	}
	build := func(lines []Line, runs ...run) *Doc {
		d := NewDoc()
		for _, r := range runs {
			if r.atom != nil {
				d.InsertAtom(d.Len(), r.atom)
				continue
			}
			d.Insert(d.Len(), r.s, r.a)
		}
		for i, l := range lines {
			d.Lines[i] = l
		}
		return d
	}
	cases := []struct {
		name string
		d    *Doc
		want string
	}{
		{"existing bold kept", build(nil, run{s: "pre "}, run{s: "bold", a: Attr{Style: Bold}}, run{s: " *new*"}), "para|pre {b}bold{/} {b}new{/}"},
		{"existing code masked", build(nil, run{s: "x "}, run{s: "*a*", a: Attr{Style: Code}}, run{s: " y"}), "para|x {c}*a*{/} y"},
		{"existing link masked", build(nil, run{s: "go "}, run{s: "*l*", a: Attr{Link: "https://l.com"}}, run{s: " *b*"}), "para|go {a=https://l.com}*l*{/} {b}b{/}"},
		{"mention in bold", build(nil, run{s: "*hi "}, run{atom: karim}, run{s: "*"}), "para|{b}hi {/}<@@karim>"},
		{"emoji in fence", build(nil, run{s: "```a "}, run{atom: smile}, run{s: " b```"}), "code|a :smile: b"},
		{"mention in fence", build(nil, run{s: "```hi "}, run{atom: karim}, run{s: "```"}), "code|hi @karim"},
		{"emoji in code", build(nil, run{s: "`x "}, run{atom: tada}, run{s: " y`"}), "para|{c}x :tada: y{/}"},
		{"already a list", build([]Line{{Kind: Bullet}}, run{s: "*b*\n- x"}), "bullet0|{b}b{/}\nbullet0|x"},
		{"already quote", build([]Line{{Kind: Quote}}, run{s: "> a"}), "quote|> a"},
		{"in code block", build([]Line{{Kind: CodeBlock}}, run{s: "*b*"}), "code|*b*"},
		{"header line", build([]Line{{Kind: Header1}}, run{s: "*b* - x"}), "h1|{b}b{/} - x"},
		{"hr", build([]Line{{Kind: Divider}}, run{s: "\n*b*"}), "para|<hr>\npara|{b}b{/}"},
	}
	// one subtest per case: tools/parity.py counts them (docs/PARITY.md)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			nd, _, _, _ := mdConvert(c.d, c.d.Len(), c.d.Len())
			if got := mdDescribe(nd); got != c.want {
				t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
			}
		})
	}
}

// The binding: Mod+Shift+F converts as one undo step; markup mode has no
// such binding; Mod+F alone isn't it.
func TestConvertMarkdownKey(t *testing.T) {
	e := NewEditor()
	d := NewDoc()
	d.Insert(0, "make *this* bold", Attr{}) // as pasted: typing would format it live
	e.SetDoc(d)
	edPress(e, "F", key.ModShortcut)
	if e.Doc().Text() != "make *this* bold" {
		t.Fatal("Mod+F converted")
	}
	edPress(e, "F", key.ModShortcut|key.ModShift)
	if got := mdDescribe(e.Doc()); got != "para|make {b}this{/} bold" {
		t.Fatalf("after Mod+Shift+F %q", got)
	}
	if _, c := e.Selection(); c != 14 {
		t.Errorf("caret %d, want 14 (still at the end)", c)
	}
	e.Undo()
	if e.Doc().Text() != "make *this* bold" {
		t.Fatalf("undo gave %q", e.Doc().Text())
	}
	e.plainText = true
	edPress(e, "F", key.ModShortcut|key.ModShift)
	if e.Doc().Text() != "make *this* bold" {
		t.Error("converted in markup mode")
	}
}

// Smart quotes and symbols (Advanced > "Enable smart quotes and symbols"):
// Slack's TextSubstitutionsModule rules, each its own undo step, none in
// code; off, typing stays literal.
func TestSmartSymbols(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"a -- b", "a — b"},
		{"a --- b", "a --- b"},
		{"go -> here <- back <-> both", "go → here ← back ↔ both"},
		{"x --> y", "x --> y"},
		{"wait...", "wait…"},
		{"wait....", "wait…."},
		{`say "hi" it's 5'`, "say “hi” it’s 5'"},
		{`('quoted')`, "(‘quoted’)"},
	} {
		e := NewEditor()
		e.smart = true
		edType(e, c.in)
		if got := e.doc.Text(); got != c.want {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
	}
	e := NewEditor()
	e.smart = true
	edType(e, "a --")
	edType(e, " ")
	e.Undo()
	if got := e.doc.Text(); got != "a -- " {
		t.Fatalf("undo after the em dash: %q", got)
	}
	e = NewEditor()
	edType(e, `a -- "b"...`)
	if got := e.doc.Text(); got != `a -- "b"...` {
		t.Fatalf("smart symbols off: %q", got)
	}
	e = NewEditor()
	e.smart, e.plainText = true, true
	edType(e, "`a -- b` c -- d")
	if got := e.doc.Text(); got != "`a -- b` c — d" {
		t.Fatalf("markup kept: %q", got)
	}
}

func TestEmptyComposerShortcuts(t *testing.T) {
	t.Run("UpArrowShortcut", subUpArrowShortcut)
	t.Run("UndoEmptyUnsends", subUndoEmptyUnsends)
}

// Accessibility > "Press ↑ in the empty message field to:" (onUpArrow):
// LIST focuses the list at the start of the first line, LIST_IF_EMPTY only
// when empty, EDIT and unset edit when empty; Mod+↑ in an empty field
// always edits.
func subUpArrowShortcut(t *testing.T) {
	for _, c := range []struct {
		mode     int
		browse   bool
		text     string
		caret0   bool
		mods     key.Modifiers
		wantList bool
		wantEdit bool
	}{
		{mode: 0, text: "", wantEdit: true},
		{mode: 0, browse: true, text: "", wantList: true},
		{mode: 0, browse: true, text: "hi", caret0: true, wantList: true},
		{mode: 1, text: "hi", caret0: true, wantList: true},
		{mode: 1, text: "hi"},
		{mode: 1, text: "", wantList: true},
		{mode: 2, text: "hi", caret0: true},
		{mode: 2, text: "", wantList: true},
		{mode: 3, text: "", wantEdit: true},
		{mode: 3, text: "hi", caret0: true},
		{mode: 2, text: "", mods: key.ModShortcut, wantEdit: true},
	} {
		e := NewEditor()
		e.upMode, e.upBrowse = c.mode, c.browse
		edType(e, c.text)
		if c.caret0 {
			e.SetSelection(0, 0)
		}
		e.events = nil
		edPress(e, key.NameUpArrow, c.mods)
		if got := edHas(e, EvFocusList); got != c.wantList {
			t.Errorf("%+v: focus list %v", c, got)
		}
		if got := edHas(e, EvEditLast); got != c.wantEdit {
			t.Errorf("%+v: edit last %v", c, got)
		}
	}
}

// Mod+Z in an empty composer asks to unsend (onCmdZWhenEmpty); with text
// it undoes.
func subUndoEmptyUnsends(t *testing.T) {
	e := NewEditor()
	edPress(e, "Z", key.ModShortcut)
	if !edHas(e, EvUndoEmpty) {
		t.Fatal("no EvUndoEmpty in an empty editor")
	}
	e = NewEditor()
	edType(e, "ab")
	edPress(e, "Z", key.ModShortcut)
	if edHas(e, EvUndoEmpty) || e.doc.Text() == "ab" {
		t.Fatalf("Mod+Z with text: %q", e.doc.Text())
	}
}

func TestEmoticons(t *testing.T) {
	t.Run("LastEmoticon", subLastEmoticon)
	t.Run("EmoticonOnSpace", subEmoticonOnSpace)
}

func subLastEmoticon(t *testing.T) {
	for _, c := range []struct {
		in   string
		at   int
		want string
	}{
		{"hi :)", 3, ":)"}, {":D", 0, ":D"}, {"a:)", -1, ""}, {"so :/ ok :(", 9, ":("}, {"x :-) y", 2, ":-)"},
		{"8)", 0, "8)"}, {"<3", 0, "<3"}, {"see :)!", 4, ":)"}, {"url:/x", -1, ""},
	} {
		at, s := lastEmoticon([]rune(c.in))
		if at != c.at || s != c.want {
			t.Errorf("%q: %d %q, want %d %q", c.in, at, s, c.at, c.want)
		}
	}
}

// With convert_emoticons on, Space after ":D" turns it into :smile:; off,
// or with emoji shown as text, it stays.
func subEmoticonOnSpace(t *testing.T) {
	t.Cleanup(uipref.Reset)
	mk := func() *Editor {
		e := &Editor{}
		e.init()
		e.emoji = func(name string) (*Atom, bool) { return &Atom{Kind: AtomEmoji, ID: name}, true }
		return e
	}
	run := func(p store.Prefs) *Editor {
		uipref.Set(p)
		e := mk()
		for _, r := range "ok :D " {
			e.typeAt(e.caret, e.caret, string(r))
		}
		return e
	}
	e := run(store.Prefs{ConvertEmoticons: true})
	if a := e.doc.Attrs[3].Atom; a == nil || a.ID != "smile" || e.doc.Len() != 5 {
		t.Fatalf("not converted: %q %+v", string(e.doc.Runes), e.doc.Attrs[3].Atom)
	}
	if e.caret != 5 {
		t.Fatalf("caret %d", e.caret)
	}
	for _, p := range []store.Prefs{{}, {ConvertEmoticons: true, MorePrefs: store.MorePrefs{EmojiAsText: true}}} {
		if e := run(p); e.doc.Attrs[3].Atom != nil || string(e.doc.Runes) != "ok :D " {
			t.Fatalf("%+v converted: %q", p, string(e.doc.Runes))
		}
	}
}
