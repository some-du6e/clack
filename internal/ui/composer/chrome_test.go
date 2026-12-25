package composer

import (
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func TestChromeBarWidth(t *testing.T) {
	b := crBar{pad: 4, btn: 28, para: 44, m: 2, sepW: 1, sepM: 4, slot: 36}
	// Slack's full bar: last button (Divider) at 390 + 28, plus 4 padding.
	if got := b.width(0); got != 422 {
		t.Fatalf("full bar width = %d, want 422", got)
	}
	// Slack's slot rule (Composer.getAvailableButtonSlots): 12 buttons
	// need floor((inner-8)/36) >= 12, else the first slots-1 stay.
	cases := []struct{ avail, want int }{
		{996, 0},
		{440, 0}, // bar 432: 12 slots
		{439, 2}, // bar 431: 11 slots, 10 buttons + ⋯
		{422, 2},
		// a 392px thread composer (390 inner, bar 382): 10 slots, 9 + ⋯
		{390, 3},
		{44, 12}, // one slot: ⋯ alone
		{10, 12},
	}
	for _, c := range cases {
		if got := b.hidden(c.avail); got != c.want {
			t.Errorf("hidden(%d) = %d, want %d", c.avail, got, c.want)
		}
	}
}

// The link dialog's Link field as Slack's normalizeLinkUrl (MqLx) keeps
// it: http://, not https://, in front of a bare host; anything with a
// scheme as it is, "localhost:8080" included; a lone email a mailto: link.
// (Slack's own answers; TestLinkURLSlackOracle has the rest.)
func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		"":                        "",
		"  example.com ":          "http://example.com",
		"https://example.com":     "https://example.com",
		"http://x.y/z":            "http://x.y/z",
		"localhost:8080/a":        "localhost:8080/a",
		"//cdn.example.com":       "http://cdn.example.com",
		"mailto:a@b.c":            "mailto:a@b.c",
		"MAILTO:a@b.c":            "MAILTO:a@b.c",
		"ftp://files.example.com": "ftp://files.example.com",
		"karim@example.com":       "mailto:karim@example.com",
		"example.com/a b":         "http://example.com/a%20b",
	} {
		if got := normalizeLinkURL(in); got != want {
			t.Errorf("normalizeLinkURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// Block Kit's rich_text_input is the composer's WysiwygContainer
// (RichTextInputElement: enableEmojiButton, enableComposerButton,
// forcePlainTextModeDisabled, numMaxLines 8): the formatting bar's
// buttons, Aa and emoji in the footer and nothing else (no +, @, clips,
// shortcuts, send split), no hint bar, "Write something" without a
// placeholder, Enter for a new line (enterCreatesNewlineOverride), and no
// draft or typing (karim-1113c).
func TestFieldComposerChrome(t *testing.T) {
	app, _ := syntheticApp(t, erSeed)
	stubTyping(t)
	h := &keysHost{slickHost: &slickHost{app: app, th: theme.New(false)}}
	changes := 0
	c := NewField(h, FieldOpts{OnChange: func() { changes++ }})
	t.Cleanup(c.Close)
	ops := new(op.Ops)
	var dims layout.Dimensions
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(560, 600)}, Now: time.Now()}
		slackc.Frame(gtx)
		dims = c.Layout(gtx)
	}
	frame()
	if c.cs.Mode != modeField || c.cs.Placeholder != "Write something" {
		t.Fatalf("mode %v placeholder %q, want the field's \"Write something\"", c.cs.Mode, c.cs.Placeholder)
	}
	for id, want := range map[crBtn]bool{crBold: true, crStrike: true, crCode: true, crLink: true, crBullet: true,
		crQuote: true, crCodeBlock: true, crAa: true, crEmoji: true,
		crAttach: false, crMention: false, crVideo: false, crAudio: false, crShortcut: false, crFootMore: false} {
		if got := c.ui.itemVisible(id); got != want {
			t.Errorf("button %d visible %v, want %v", id, got, want)
		}
	}
	if c.ui.f.hintH != 0 {
		t.Errorf("the field has a %dpx hint bar", c.ui.f.hintH)
	}
	if c.ui.rect[crSend] != (image.Rectangle{}) || c.ui.rect[crSave] != (image.Rectangle{}) {
		t.Error("the field draws a send or Save button")
	}
	if dims.Size.X != 560 || dims.Size.Y == 0 {
		t.Errorf("field box %v, want the full 560 width", dims.Size)
	}
	if c.st.MaxHeight != 8*22 {
		t.Errorf("max editor height %v, want 8 lines of 22", c.st.MaxHeight)
	}

	// typing changes the value; Enter is a new line, not a send
	c.ed.InsertText("mango")
	frame()
	edPress(c.ed, key.NameReturn, 0)
	frame()
	if got := c.FieldDoc().Text(); got != "mango\n" {
		t.Errorf("after Enter the field holds %q, want a new line", got)
	}
	if changes == 0 {
		t.Error("no OnChange while typing")
	}
	if d := loadDraft("", ""); d != nil && d.Len() > 0 {
		t.Errorf("the field saved a draft %q", d.Text())
	}
}

// ownBar is OwlMode in an owl thread: BaseContextBarV2 draws a bar of the
// plugin's own instead of its Original, under a patched InputContainer.
const ownBar = `(() => {
const TautPlugin = globalThis.TautPlugin
class OwnBar extends TautPlugin {
  static id = 'OwnBar'
  static pluginName = 'Own Bar'
  static description = 'replaces the context bar (test)'
  static authors = ['test']
  static defaultConfig = { enabled: true }
  start() {
    const R = globalThis.React
    this.api.patchComponent('InputContainer', (Original) => (props) => R.createElement(Original, { ...props }))
    this.api.patchComponent('BaseContextBarV2', () => () =>
      R.createElement('div', { className: 'p-context_bar_v2' }, 'synthetic bar'))
  }
  stop() {}
}
return OwnBar
})()`

// A plugin's own context bar leaves no BaseContextBarV2 slot in the pane's
// children. It is still the bar: inside the thread's 16px margins, right
// over the box.
func TestPluginContextBarOverThreadBox(t *testing.T) {
	g := newTBRig(t, tbCase{name: "own context bar", thread: true, plugins: []string{ownBar},
		patched: []string{"InputContainer"}}, 500)
	deadline := time.Now().Add(10 * time.Second)
	for !g.c.barDrawn || g.c.top <= 0 {
		if time.Now().After(deadline) {
			g.e.dumpTrees()
			t.Fatalf("no context bar over the box: drawn %v, top %d", g.c.barDrawn, g.c.top)
		}
		g.frame()
		time.Sleep(5 * time.Millisecond)
	}
	g.settle()
	if b := g.c.BoxRect().Sub(g.c.Origin); b.Min.X != 16 || b.Max.X != 500-16 || b.Min.Y != g.c.top {
		t.Errorf("box %v under a bar ending at %d, want x %v", b, g.c.top, image.Pt(16, 500-16))
	}
}

// slackInk is the composer text's colour in Slack: .ql-editor's
// rgb(var(--sk_primary_foreground)), 29,28,29 light and 209,210,211 dark.
func slackInk(t *testing.T, dark bool) color.NRGBA {
	t.Helper()
	c, ok := css.ParseColor("rgb(" + css.SlackVars(dark)["--sk_primary_foreground"] + ")")
	if !ok {
		t.Fatal("no --sk_primary_foreground")
	}
	return c
}

// TestComposerFollowsLiveThemeSwitch: typed text follows a live Light/Dark
// switch on the next frame (Karim, 2026-11-12: "white text in the
// composer on white bg" after switching to light on Windows). The two
// modes share one shaper here, as they can on Windows, so only the
// theme's Gen says the colours changed. The drawn text colour (the
// editor's recorded macro, and the pixels under a GPU) is checked against
// Slack's tokens: dark → light → dark, in a channel and an edit composer.
func TestComposerFollowsLiveThemeSwitch(t *testing.T) {
	app, _ := fakeslackApp(t)
	th := theme.New(true)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	h := &ovHost{slickHost: &slickHost{app: app, th: th}}
	ch := "C0THEMESW"
	forgetDraft(ch)
	t.Cleanup(func() { forgetDraft(ch) })
	c := New(h, ch, "")
	t.Cleanup(c.Close)
	c.InsertText("typed after the switch")

	var r input.Router
	ops := new(op.Ops)
	now := time.Now()
	const w, hh = 700, 160
	frame := func() {
		ops.Reset()
		paint.FillShape(ops, th.C.Bg, clip.Rect{Max: image.Pt(w, hh)}.Op())
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Source: r.Source(), Now: now,
			Constraints: layout.Constraints{Max: image.Pt(w, hh)}}
		slackc.Frame(gtx)
		c.Layout(gtx)
		r.Frame(ops)
		now = now.Add(16 * time.Millisecond)
	}
	for i, dark := range []bool{true, false, true} {
		if th.Dark != dark {
			th.SetDark(dark)
		}
		frame() // the next frame after the switch
		want := slackInk(t, dark)
		if got := c.st.Color; got != want {
			t.Errorf("step %d (dark %v): the editor style's text %v, want Slack's %v", i, dark, got, want)
		}
		if got := c.ed.lay.paintCol.text; got != want {
			t.Errorf("step %d (dark %v): the text was drawn in %v, want %v", i, dark, got, want)
		}
	}

	// an edit composer opened in dark, then switched
	ec := NewEdit(h, core.Message{Channel: ch, TS: "1700000000.000200", Text: "edit me"}, nil)
	t.Cleanup(ec.Close)
	gtxFor := func() layout.Context {
		return layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Now: time.Now(),
			Constraints: layout.Constraints{Max: image.Pt(w, hh)}}
	}
	ec.Layout(gtxFor())
	th.SetDark(false)
	ec.Layout(gtxFor())
	if got, want := ec.st.Color, slackInk(t, false); got != want {
		t.Errorf("edit composer after the switch: %v, want %v", got, want)
	}

	t.Run("pixels", func(t *testing.T) {
		for _, dark := range []bool{false, true} {
			th.SetDark(dark)
			frame()
			frame()
			img := pixeltest.Render(t, w, hh, ops)
			want := slackInk(t, dark)
			// the most inked pixel inside the editor: the darkest in
			// light, the lightest in dark
			box := image.Rectangle{Min: c.ui.InputOffset(), Max: c.ui.InputOffset().Add(image.Pt(300, 22))}
			best, bestL := color.RGBA{}, -1
			for y := box.Min.Y; y < box.Max.Y; y++ {
				for x := box.Min.X; x < box.Max.X; x++ {
					p := img.RGBAAt(x, y)
					l := int(p.R) + int(p.G) + int(p.B)
					if !dark {
						l = 765 - l
					}
					if l > bestL {
						best, bestL = p, l
					}
				}
			}
			d := func(a, b uint8) int {
				if a > b {
					return int(a - b)
				}
				return int(b - a)
			}
			if d(best.R, want.R) > 24 || d(best.G, want.G) > 24 || d(best.B, want.B) > 24 {
				t.Errorf("dark %v: the text's ink is %v, want about Slack's %v", dark, best, want)
			}
		}
	})
}

// A composer drawn with Layout inside a list's pane (an edit composer in
// its row, a Block Kit field in a message) keys its plugin roots in that
// pane, and its vanish guard remounts them there. Only LayoutIn recorded a
// pane, so the guard looked in pane "" and found none of its roots: a
// patched input that came back without the box was never mounted again
// while the composer was open. The guard's empty-tree case
// (subComposerBoxSurvivesEmptyPluginTree), drawn inside a pane.
// Synthetic data.
func TestComposerVanishRemountsInItsPane(t *testing.T) {
	e := newVanishEnv(t, []string{"MessagePaneInput"})
	const pane = "C0LISTPANE"
	frame := func(dt time.Duration) layout.Dimensions {
		e.now = e.now.Add(dt)
		e.ops.Reset()
		gtx := layout.Context{Ops: e.ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Min: image.Pt(900, 0), Max: image.Pt(900, 500)}, Now: e.now, Source: e.r.Source()}
		slackc.Frame(gtx)
		defer slackc.EndPane(slackc.Pane(pane)) // the list's, as its row draws an edit composer
		d := e.c.Layout(gtx)
		e.r.Frame(e.ops)
		return d
	}
	e.boxDrawn("before the plugin's tree (its native draws)", frame(0))
	first := e.render("MessagePaneInput")
	if got := slackc.KeyedPanes("MessagePaneInput", e.c.key()); len(got) != 1 || got[0] != pane {
		t.Fatalf("the composer's root is keyed in panes %q; want the list's %q", got, pane)
	}
	e.deliver(first.root, []byte("[]")) // the plugin's tree comes back empty
	e.boxDrawn("the plugin's tree empty", frame(16*time.Millisecond))
	if !e.b.wasUnmounted(first.root) {
		t.Errorf("the guard's remount didn't reach the root keyed in the list's pane (lines %q)", e.lines)
	}
	if len(e.lines) == 0 || !strings.Contains(e.lines[0], "remounted 1 plugin root") {
		t.Errorf("log lines %q; want the one root remounted", e.lines)
	}
	e.boxDrawn("the frame after", frame(16*time.Millisecond))
	if fresh := e.render("MessagePaneInput"); fresh.root == first.root {
		t.Error("no fresh root mounted in the pane")
	}
}

// wrapSend wraps the thread composer's prepareAndSendMessage, as a send
// check does (NativeAtChannel, Message Logger's): the wrapper calls back
// the props it was rendered with.
const wrapSend = `(() => {
const TautPlugin = globalThis.TautPlugin
class WrapSend extends TautPlugin {
  static id = 'WrapSend'
  static pluginName = 'Wrap send (test)'
  static description = 'test: a send check around the thread composer'
  static authors = ['test']
  static defaultConfig = { enabled: true }
  start() {
    const R = globalThis.React
    this.api.patchComponent('InputContainer', (Original) => (props) =>
      R.createElement(Original, { ...props, prepareAndSendMessage: (o) => props.prepareAndSendMessage(o) }))
  }
  stop() {}
}
return WrapSend
})()`

// A thread can have two composers on screen: the thread pane's and its
// card's in the Threads view (or the pane's in the main and the split
// view). Both keyed their InputContainer by the thread, so they shared
// one plugin root: its tree was the one rendered last, with the other
// composer's prepareAndSendMessage, and a reply sent from the first went
// to the second, which had nothing to send. Each is drawn in a pane of its
// own (LayoutIn: its conversation list's, "threads:…" for a card) and
// sends its own reply.
func TestComposersForOneThreadSendTheirOwn(t *testing.T) {
	e := startTautCode(t, []byte(wrapSend), nil, nil)
	e.patched("InputContainer")
	const thread = "1700000000.000100"
	clearDraft(tChGen, thread)
	pane, card := New(e.h, tChGen, thread), New(e.h, tChGen, thread)
	t.Cleanup(func() { pane.Close(); card.Close(); clearDraft(tChGen, thread) })
	ops, r := new(op.Ops), new(input.Router)
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Min: image.Pt(600, 0), Max: image.Pt(600, 400)}, Now: time.Now(), Source: r.Source()}
		slackc.Frame(gtx)
		pane.LayoutIn(gtx, tChGen+"/"+thread)
		card.LayoutIn(gtx, "threads:"+tChGen+"/"+thread)
		r.Frame(ops)
	}
	e.until(10*time.Second, "the plugin's prepareAndSendMessage in both composers", frame, func() bool {
		return pane.sendJS.ID != 0 && card.sendJS.ID != 0
	})
	for i := 0; i < 5; i++ {
		frame()
	}
	if pane.sendJS.ID == card.sendJS.ID {
		t.Errorf("both composers send through one wrapper (JS function %d): one root for both", pane.sendJS.ID)
	}
	posted := func(text string) func() bool {
		return func() bool {
			for _, f := range e.slack.called("chat.postMessage") {
				if f.Get("thread_ts") == thread && (strings.Contains(f.Get("text"), text) || strings.Contains(f.Get("blocks"), text)) {
					return true
				}
			}
			return false
		}
	}
	e.why = func() string {
		var out []string
		for _, f := range e.slack.called("chat.postMessage") {
			out = append(out, f.Get("thread_ts")+" "+f.Get("text"))
		}
		return "posts: " + strings.Join(out, "; ") + "; trees: " + slackc.KeyedTrees(pane.key())
	}
	pane.ed.InsertText("sent from the thread pane")
	pane.submit()
	e.until(10*time.Second, "the thread pane's reply sent", frame, posted("sent from the thread pane"))
	card.ed.InsertText("sent from the Threads view")
	card.submit()
	e.until(10*time.Second, "the Threads view's reply sent", frame, posted("sent from the Threads view"))
}
