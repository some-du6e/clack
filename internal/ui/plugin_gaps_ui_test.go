package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/jsrt"
	"github.com/some-du6e/clack/internal/media/mediatest"
	"github.com/some-du6e/clack/internal/pluginlib"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// TestPluginGapHideResolved: Slick's Hide Resolved Tickets from the
// Library, in the whole client, with #plugin-bench as its help channel
// (its Help channels setting). Three messages at the channel's end: an
// open ticket (🤔), a resolved one (✅) and a plain message.
//
//   - The resolved ticket's row isn't drawn: Slack's list draws
//     channelHistory as the plugin's patch leaves it. The other two are.
//   - The header's search button gets the plugin's toggle before it, as
//     Slack's header row lays it out: the search button's component is
//     wider by the toggle, as tall as the button, and ends where it ended.
//   - Clicking the toggle (the DOM click slackc sends for it) draws the
//     resolved row again ("Hide resolved messages"); clicking again hides
//     it.
func TestPluginGapHideResolved(t *testing.T) {
	var open, done, plain string
	e := gapStartWith(t, pluginlib.Slick, "Hide Resolved Tickets", map[string]any{"channels": "plugin-bench"}, func(fs *fakeslack.Server) {
		ch := fakeslack.BenchChannelID
		open, _ = fs.PostQuiet(ch, fakeslack.SelfID, "how do I submit my project?")
		fs.ReactQuiet(ch, open, "thinking_face", fakeslack.SelfID)
		done, _ = fs.PostQuiet(ch, fakeslack.SelfID, "my build fails on deploy")
		fs.ReactQuiet(ch, done, "white_check_mark", fakeslack.SelfID)
		plain, _ = fs.PostQuiet(ch, fakeslack.SelfID, "thanks, everyone")
	})
	var placed image.Rectangle
	var button image.Point
	hdrSearchTap = func(ch string, p image.Rectangle, b image.Point) {
		if ch == fakeslack.BenchChannelID {
			placed, button = p, b
		}
	}
	t.Cleanup(func() { hdrSearchTap = nil })
	rows := func() map[string]bool {
		out := map[string]bool{}
		if c := e.a.convos[fakeslack.BenchChannelID+"/"]; c != nil {
			if l, ok := c.list.(channelList); ok {
				for _, r := range l.VisibleRows() {
					out[r.Key] = true
				}
			}
		}
		return out
	}
	e.toBottom()
	ticketRows := func() bool {
		r := rows()
		return r[open] && r[plain] && !r[done]
	}
	for deadline := time.Now().Add(20 * time.Second); !ticketRows(); {
		if time.Now().After(deadline) {
			// what the list drew, what Taut was told, and what JS sees
			ch := fakeslack.BenchChannelID
			var drawn []string
			for k := range rows() {
				drawn = append(drawn, k)
			}
			slices.Sort(drawn)
			hid, ok := e.tt.HistoryHidden(ch)
			for _, p := range e.a.Slick().Settings().Plugins {
				if p.ID == e.entry.ID {
					t.Logf("%s: enabled %v, active %v, running %v, start error %q", p.ID, p.Enabled, p.Active, p.Running, p.StartError)
				}
			}
			t.Logf("rows drawn %v; open %s, done %s, plain %s", drawn, open, done, plain)
			t.Logf("Taut.HistoryHidden(%s): %d hidden, done %v, ok %v; channelHistory patched %v", ch, hid.Len(), hid.Has(done), ok, e.tt.SlicePatched("channelHistory"))
			t.Logf("JS: %s", e.js(`(() => {
  const ch = '`+ch+`', done = '`+done+`';
  const raw = __taut.getRawState(), st = __taut.getState();
  const ts = (h) => (h && Array.isArray(h.slices) ? h.slices.flatMap((s) => (s && s.timestamps) || []) : null);
  const m = raw.messages && raw.messages[ch] && raw.messages[ch][done];
  const key = (m && m._rxn_key) || ('message-' + done + '-' + ch);
  return JSON.stringify({
    name: raw.channels && raw.channels[ch] && raw.channels[ch].name,
    raw: (ts(raw.channelHistory && raw.channelHistory[ch]) || []).slice(-5),
    view: (ts(st.channelHistory && st.channelHistory[ch]) || []).slice(-5),
    same: (raw.channelHistory && raw.channelHistory[ch]) === (st.channelHistory && st.channelHistory[ch]),
    doneMsg: !!m, msgs: raw.messages && raw.messages[ch] ? Object.keys(raw.messages[ch]).length : -1,
    rxnKey: key, rxns: raw.reactions ? raw.reactions[key] : 'no slice', vui: raw.viewUiState,
  });
})()`))
			t.Fatal("timed out after 20s waiting for the open ticket and the plain message drawn, the resolved one not")
		}
		e.frame()
		time.Sleep(time.Millisecond)
	}
	// every tree with the class is searched: more than one root can name it,
	// and one picked in map order (treeWith) needn't be the one with the
	// button
	toggle := func() (k int64, tip string) {
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, root := range slices.Sorted(maps.Keys(e.trees)) {
			if !bytes.Contains(e.trees[root], []byte("slick-hide-resolved")) {
				continue
			}
			var nodes []any
			_ = json.Unmarshal(e.trees[root], &nodes)
			if k, tip = hideToggleNode(nodes, ""); k != 0 {
				return k, tip
			}
		}
		return 0, ""
	}
	e.until("the toggle before the search button", 15*time.Second, func() bool {
		k, tip := toggle()
		return k != 0 && strings.HasPrefix(tip, "Show ") && strings.HasSuffix(tip, " resolved") && button.X > 0 && placed.Dx() > button.X
	})
	hidden := placed
	t.Logf("the search button %v; its component with the toggle %v", button, hidden)
	// the toggle before the button: its 28px at least and the row's 6px gap
	if w := hidden.Dx() - button.X; w < 28+6 {
		t.Errorf("the search button's component is %dpx wider than the button: no room for the toggle", w)
	}
	if hidden.Dy() != button.Y {
		t.Errorf("the component is %dpx tall, the button %dpx: the toggle isn't centred beside it", hidden.Dy(), button.Y)
	}

	click := func() {
		t.Helper()
		k, _ := toggle()
		if k == 0 {
			t.Fatal("no toggle to click")
		}
		e.tt.Bridge().Dispatch(k, []byte(`{"type":"click","button":0,"buttons":0,"clientX":0,"clientY":0}`))
	}
	click()
	e.until("the resolved row drawn once they're shown", 15*time.Second, func() bool {
		_, tip := toggle()
		r := rows()
		return tip == "Hide resolved messages" && r[open] && r[done] && r[plain]
	})
	if placed.Max.X != hidden.Max.X {
		t.Errorf("revealed, the component ends at x=%d; with the count it ended at %d: the header moved the search button", placed.Max.X, hidden.Max.X)
	}
	click()
	e.until("the resolved row hidden again", 15*time.Second, func() bool {
		_, tip := toggle()
		r := rows()
		return strings.HasPrefix(tip, "Show ") && r[open] && r[plain] && !r[done]
	})
}

// hideToggleNode is HideResolved's toggle in a tree (button
// .slick-hide-resolved): its node id, and the tip of the Tooltip round it.
func hideToggleNode(nodes []any, tip string) (int64, string) {
	for _, x := range nodes {
		m, ok := x.(map[string]any)
		if !ok {
			continue
		}
		p, _ := m["p"].(map[string]any)
		in := tip
		if m["t"] == "@" && m["n"] == "Tooltip" {
			in, _ = p["tip"].(string)
		}
		if c, _ := p["className"].(string); m["t"] == "button" && strings.Contains(" "+c+" ", " slick-hide-resolved ") {
			k, _ := m["k"].(float64)
			return int64(k), in
		}
		kids, _ := m["c"].([]any)
		if k, t := hideToggleNode(kids, in); k != 0 {
			return k, t
		}
	}
	return 0, ""
}

// TestPluginGapOneko: Slick's oneko from the Library, in the whole client.
// Its cat is a 32px div in document.body (position: fixed, pointer-events:
// none, image-rendering: pixelated) whose background-image is the sprite
// sheet, a data: GIF Slick's build inlined, a frame picked by
// background-position.
//
//   - The cat runs to the pointer: it comes to rest within 48px of it, as
//     oneko idles.
//   - It's drawn there: its box isn't what's under it (the frame with the
//     cat hidden), and it shows one of the sprite's 32px frames, pixel for
//     pixel where the frame is opaque. slackc decodes the sprite from the
//     URL's own text, as Chromium does.
func TestPluginGapOneko(t *testing.T) {
	e := gapStart(t, pluginlib.Slick, "oneko", nil)
	if s := e.scale; s != 0 && s != 1 {
		t.Fatalf("the bench runs at %v px per dp; this test reads the cat at 1", s)
	}
	type cat struct {
		Left, Top float64
		Bg        string
		In        bool
	}
	read := func() (c cat) {
		s := e.js(`(() => {
  const el = document.getElementById('oneko');
  if (!el) return '{}';
  return JSON.stringify({Left: parseFloat(el.style.left), Top: parseFloat(el.style.top), Bg: el.style.backgroundImage, In: document.body.contains(el)});
})()`)
		_ = json.Unmarshal([]byte(s), &c)
		return c
	}
	e.until("the cat in the document", 20*time.Second, func() bool { return read().In })

	// the pointer over the message list: the cat runs to it and rests
	p := e.listPoint()
	e.move(f32.Pt(float32(p.X), float32(p.Y)))
	near := func(c cat) bool { // its left and top are its centre less 16
		return math.Hypot(c.Left+16-float64(p.X), c.Top+16-float64(p.Y)) < 48
	}
	var c cat
	t.Logf("the pointer at %v; the cat at %.1f,%.1f", p, read().Left, read().Top)
	e.until("the cat at rest by the pointer", 30*time.Second, func() bool {
		c = read()
		if !near(c) {
			return false
		}
		e.settle(300 * time.Millisecond)
		c2 := read()
		return c2.Left == c.Left && c2.Top == c.Top
	})

	sprite := onekoSprite(t, c.Bg)
	// the frame with the cat, then with it hidden; the cat stays put
	var with, without *image.RGBA
	for try := 0; ; try++ {
		before := read()
		e.settle(300 * time.Millisecond)
		with = pixeltest.Render(t, e.size.X, e.size.Y, &e.ops)
		if after := read(); after.Left == before.Left && after.Top == before.Top {
			c = after
			break
		}
		if try == 5 {
			t.Fatal("the cat kept moving while it was drawn")
		}
	}
	e.js(`document.getElementById('oneko').style.display = 'none'; 0`)
	e.settle(500 * time.Millisecond)
	without = pixeltest.Render(t, e.size.X, e.size.Y, &e.ops)
	e.js(`document.getElementById('oneko').style.display = ''; 0`)

	// in the frame's px: its CSS px (1 a px here), under Gio's own title
	// bar when there is one
	at := image.Pt(int(math.Floor(c.Left)), int(math.Floor(c.Top))).Add(e.deco)
	box := image.Rectangle{Min: at, Max: at.Add(image.Pt(32, 32))}
	changed := 0
	for y := box.Min.Y; y < box.Max.Y; y++ {
		for x := box.Min.X; x < box.Max.X; x++ {
			if with.RGBAAt(x, y) != without.RGBAAt(x, y) {
				changed++
			}
		}
	}
	if changed == 0 {
		t.Fatalf("the cat's box %v is the same with the cat hidden: the cat isn't drawn (its background-image %.40s…)", box, c.Bg)
	}
	best, bestAt := 0.0, image.Point{}
	for fy := 0; fy+32 <= sprite.Bounds().Dy(); fy += 32 {
		for fx := 0; fx+32 <= sprite.Bounds().Dx(); fx += 32 {
			for oy := -1; oy <= 1; oy++ { // its left and top aren't whole px
				for ox := -1; ox <= 1; ox++ {
					if r := frameMatch(with, box.Min.Add(image.Pt(ox, oy)), sprite, image.Pt(fx, fy)); r > best {
						best, bestAt = r, image.Pt(fx, fy)
					}
				}
			}
		}
	}
	t.Logf("the cat's box %v: %d px differ from the frame without it; best match the sprite's frame at %v (%.0f%% of its opaque px)", box, changed, bestAt, best*100)
	if best < 0.9 {
		t.Errorf("the cat's box shows none of the sprite's frames: at best %.0f%% of a frame's opaque px", best*100)
	}
}

// onekoSprite decodes the sprite sheet from the cat's background-image,
// url("data:image/gif;base64,…").
func onekoSprite(t *testing.T, bg string) image.Image {
	t.Helper()
	u := strings.TrimSuffix(strings.TrimPrefix(bg, "url("), ")")
	u = strings.Trim(u, `"'`)
	_, b64, ok := strings.Cut(u, ";base64,")
	if !strings.HasPrefix(u, "data:image/gif") || !ok {
		t.Fatalf("the cat's background-image isn't a base64 data: GIF: %.60s", bg)
	}
	b, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	img, err := gif.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if sz := img.Bounds().Size(); sz.X%32 != 0 || sz.Y%32 != 0 {
		t.Fatalf("the sprite is %v, not whole 32px frames", sz)
	}
	return img
}

// frameMatch is the share of the sprite frame at f's opaque px that the
// frame drew at at, within a small difference per channel.
func frameMatch(drawn *image.RGBA, at image.Point, sprite image.Image, f image.Point) float64 {
	match, opaque := 0, 0
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			r, g, b, a := sprite.At(f.X+x, f.Y+y).RGBA()
			if a != 0xffff {
				continue
			}
			opaque++
			d := drawn.RGBAAt(at.X+x, at.Y+y)
			if near8(d.R, r) && near8(d.G, g) && near8(d.B, b) {
				match++
			}
		}
	}
	if opaque == 0 {
		return 0
	}
	return float64(match) / float64(opaque)
}

func near8(v uint8, c uint32) bool {
	d := int(v) - int(c>>8)
	return d >= -8 && d <= 8
}

// Plugin markup with Slack's class names, drawn with Slack's rules (the
// CSS engine's host base sheet) through the whole window: CopyReacted's
// copy chip (button.c-button-unstyled.c-reaction_add) after the
// add-reaction button, and ThreadJump's Jump in thread button
// (c-icon_button c-icon_button--size_medium c-icon_button--default
// p-flexpane_header__control) in the thread header. Screenshots go to
// SLICK_SHOTS_DIR / TAUT_SHOTS_DIR. Synthetic data only.

const pmRootTS = "1700000000.000100"

// pmEnv is newSV with a reacted message in #general and a 60-reply thread
// root after it.
func pmEnv(t *testing.T) *svEnv {
	return newSV(t, func(home string, a *App, ca *core.App) {
		root := slack.Message{Type: "message", TS: "1700000100.000100", User: svAlice, Text: "a synthetic thread with many replies",
			ReplyCount: 60, LatestReply: "1700006000.000100", ReplyUsers: []string{svBob}}
		root.ThreadTS = root.TS
		ca.S.SetLatest(ttGen, []slack.Message{
			{Type: "message", TS: pmRootTS, User: svBob, Text: "a synthetic message people reacted to",
				Reactions: []slack.Reaction{{Name: "tada", Count: 2, Users: []string{svAlice, ttSelf}}, {Name: "eyes", Count: 1, Users: []string{svBob}}}},
			root,
		}, false)
		var replies []slack.Message
		for i := 1; i <= 3; i++ {
			r := slack.Message{Type: "message", TS: fmt.Sprintf("17000%02d000.000100", i+10), User: svBob, Text: fmt.Sprintf("synthetic reply %d", i), ThreadTS: root.TS}
			replies = append(replies, r)
		}
		ca.S.SetThread(ttGen, root.TS, append([]slack.Message{root}, replies...))
	})
}

// pmShot saves the window and its primary view, and returns the window.
func pmShot(t *testing.T, e *svEnv, dir, name string) *image.RGBA {
	sh := newSVShooter(t, e)
	sh.dir = dir
	for i := 0; i < 5; i++ {
		e.frame()
	}
	img := sh.shot()
	sh.save(name, img)
	if sh.dir != "" {
		x := int(theme.RailW) + e.a.sidebar.width
		sh.save(name+"-pane", img.SubImage(image.Rect(x, int(theme.TopNavH), e.sz.X, e.sz.Y)).(*image.RGBA))
	}
	return img
}

// tautInstall imports and enables a Taut plugin from TAUT_PLUGINS_DIR.
func (e *svEnv) tautInstall(name string) {
	e.t.Helper()
	dir := os.Getenv("TAUT_PLUGINS_DIR")
	if dir == "" {
		e.t.Skip("TAUT_PLUGINS_DIR not set: the ui-taut workflow builds Taut's plugins and runs this")
	}
	tt := e.a.Taut()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	code, err := os.ReadFile(filepath.Join(dir, name+".js"))
	if err != nil {
		e.t.Fatal(err)
	}
	id, err := tt.Import(ctx, code, "")
	if err != nil {
		e.t.Fatal(err)
	}
	if err := tt.SetEnabled(ctx, id, true); err != nil {
		e.t.Fatal(err)
	}
}

func TestSlickViewCopyReactedChip(t *testing.T) {
	e := pmEnv(t)
	e.install("CopyReacted", nil)
	e.until(15*time.Second, "the copy chip after the add-reaction button", func() bool {
		return e.tree("slick-cr__btn", "c-reaction_add") != ""
	})
	pmShot(t, e, os.Getenv("SLICK_SHOTS_DIR"), "copy-reacted-chip-slick")
}

func TestTautViewCopyReactedChip(t *testing.T) {
	if os.Getenv("TAUT_PLUGINS_DIR") == "" {
		t.Skip("TAUT_PLUGINS_DIR not set: the ui-taut workflow builds Taut's plugins and runs this")
	}
	e := pmEnv(t)
	e.tautInstall("CopyReacted")
	e.until(15*time.Second, "the copy chip after the add-reaction button", func() bool {
		return e.tree("taut-copy-reacted", "c-reaction_add") != ""
	})
	pmShot(t, e, os.Getenv("TAUT_SHOTS_DIR"), "copy-reacted-chip-taut")
}

func TestTautViewThreadJumpButton(t *testing.T) {
	if os.Getenv("TAUT_PLUGINS_DIR") == "" {
		t.Skip("TAUT_PLUGINS_DIR not set: the ui-taut workflow builds Taut's plugins and runs this")
	}
	e := pmEnv(t)
	e.tautInstall("ThreadJump")
	e.a.OpenThread(ttGen, "1700000100.000100")
	e.until(15*time.Second, "Jump in thread in the thread header", func() bool {
		return e.tree("Jump in thread", "c-icon_button--size_medium") != ""
	})
	img := pmShot(t, e, os.Getenv("TAUT_SHOTS_DIR"), "thread-jump-button-taut")
	// its caret-up-down glyph sits in the header row, left of More actions
	// (the header's flex row: .p-flexpane_header__primary)
	r := image.Rect(e.sz.X-260, int(theme.TopNavH)+80, e.sz.X-84, int(theme.TopNavH)+140)
	if n := pmInk(img, r); n < 25 {
		t.Errorf("%d glyph pixels left of More actions in the thread header: Jump in thread isn't drawn there; ThreadSearchButton laid out as %s",
			n, slackc.LayoutShape("ThreadSearchButton"))
	}
	// its panel, opened by a click (shot: under the button, as a card)
	var glyph image.Rectangle
	for x := r.Min.X; x < r.Max.X; x++ {
		col := image.Rect(x, r.Min.Y, x+1, r.Max.Y)
		if pmInk(img, col) == 0 {
			if !glyph.Empty() {
				break
			}
			continue
		}
		for y := r.Min.Y; y < r.Max.Y; y++ {
			if pmInk(img, image.Rect(x, y, x+1, y+1)) > 0 {
				glyph = glyph.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	e.clickRect(glyph)
	e.until(10*time.Second, "Jump in thread's panel", func() bool { return e.tree("taut-jump-panel") != "" })
	for i := 0; i < 5; i++ {
		e.frame()
	}
	open := pmShot(t, e, os.Getenv("TAUT_SHOTS_DIR"), "thread-jump-panel-taut")
	// under the button, ending at its right edge: the panel's button borders
	// and labels
	mid := glyph.Min.Add(glyph.Max).Div(2)
	under := image.Rect(mid.X-270, mid.Y+30, mid.X+10, mid.Y+160)
	changed := 0
	for y := under.Min.Y; y < under.Max.Y; y++ {
		for x := under.Min.X; x < under.Max.X; x++ {
			if img.RGBAAt(x, y) != open.RGBAAt(x, y) {
				changed++
			}
		}
	}
	if changed < 1000 {
		t.Errorf("%d pixels changed under Jump in thread as its panel opened: it isn't drawn there", changed)
	}
	e.rt.Queue(key.Event{Name: key.NameEscape, State: key.Press}, key.Event{Name: key.NameEscape, State: key.Release})
	for i := 0; i < 5; i++ {
		e.frame()
	}
	// ThreadJump forces find_in_thread on (its findInThread option), so
	// Slack's own Search in thread is the patch's next flex item
	if sh := slackc.LayoutShape("ThreadSearchButton"); !regexp.MustCompile(`@ThreadSearchButton\([a-z-]+ \d+,\d+ 36x36\)`).MatchString(sh) {
		t.Errorf("Search in thread isn't drawn after Jump in thread: ThreadSearchButton laid out as %s", sh)
	}
	// Mod+F with the reply composer focused opens the thread's search bar
	var tv *messages.ThreadView
	if c := e.a.convos[ttGen+"/1700000100.000100"]; c != nil {
		if l, ok := c.list.(threadList); ok {
			tv = l.ThreadView
		}
	}
	if tv == nil {
		t.Fatal("no thread view")
	}
	e.a.FocusThreadComposer(ttGen, "1700000100.000100")
	for i := 0; i < 3; i++ {
		e.frame()
	}
	e.rt.Queue(key.Event{Name: "F", Modifiers: key.ModShortcut, State: key.Press}, key.Event{Name: "F", Modifiers: key.ModShortcut, State: key.Release})
	e.until(5*time.Second, "Mod+F opening the thread's search bar", func() bool { return !tv.FindBar().Empty() })
	pmShot(t, e, os.Getenv("TAUT_SHOTS_DIR"), "thread-find-bar-taut")
}

// pmInk counts the pixels in r darker than luma 160 (glyph strokes on the
// light pane).
func pmInk(img *image.RGBA, r image.Rectangle) int {
	r = r.Intersect(img.Bounds())
	n := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			p := img.RGBAAt(x, y)
			if svLuma(color.NRGBA{p.R, p.G, p.B, 0xff}) < 160 {
				n++
			}
		}
	}
	return n
}

// Taut's OwlMode itself (TAUT_PLUGINS_DIR: ui-taut and flake-check's
// owl-save job build it at TAUT_PIN), in the whole window, under (demo)
// Owl's confirmation in its DM: Karim's α.113 report ("pls fix, long
// button. fucked styling"). The plugin's MessageBlocks patch adds Save in
// Taut after the blocks: a Block Kit-style actions row around Slack's
// small outline Button (its glasses icon and label, display:flex with a
// 6px gap, in the demo Owl's red). In Slack the button is 28px tall and
// as wide as its content: a 1px border, 8px sides
// (.p-block_kit_button_element), the 16px icon, 6px, the label. α.113
// drew it across the message, its icon on a line above its label, in
// Clack's grey. Screenshots go to TAUT_SHOTS_DIR. Synthetic data only.

var owlSaveShape = regexp.MustCompile(`@Button\(([a-z-]+) (-?\d+),(-?\d+) (\d+)x(\d+)\)`)

// owlRed is .taut-owl-demo's --taut-owl in light mode
var owlRed = color.NRGBA{R: 214, G: 48, B: 49, A: 0xff}

func owlRedAt(c color.RGBA, tol int) bool {
	d := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	return d(c.R, owlRed.R) <= tol && d(c.G, owlRed.G) <= tol && d(c.B, owlRed.B) <= tol
}

func TestTautViewOwlSaveButton(t *testing.T) {
	if os.Getenv("TAUT_PLUGINS_DIR") == "" {
		t.Skip("TAUT_PLUGINS_DIR not set: the ui-taut workflow builds Taut's plugins and runs this")
	}
	const dm, ts, bot = "D0OWLDEMO1", "1700000200.000100", "B0OWLDEMO1"
	const text = "Confession #40459 submitted and awaiting review. Your Slack account will be recognized through its salted hash. No reply key is needed."
	e := newSVIn(t, "", func(home string, a *App, ca *core.App) {
		blocks, _ := json.Marshal([]any{map[string]any{"type": "section", "block_id": "owl1",
			"text": map[string]any{"type": "mrkdwn", "text": text}}})
		ca.S.PutConv(slack.Conversation{ID: dm, IsIM: true, User: "U0OWLDEMO1", IsMember: true})
		ca.S.SetLatest(dm, []slack.Message{{Type: "message", Subtype: "bot_message", TS: ts, BotID: bot, Username: "(demo) Owl",
			Text: text, Blocks: blocks, BotProfile: &slack.BotProfile{ID: bot, Name: "(demo) Owl", AppID: "A0CDBA8FXDL"}}}, false)
	})
	e.tautInstall("OwlMode")
	e.a.Navigate("c/" + dm)
	e.until(20*time.Second, "Save in Taut under owl's confirmation", func() bool { return e.tree("taut-owl-save__button") != "" })
	var m []string
	e.until(5*time.Second, "the button laid out", func() bool {
		m = owlSaveShape.FindStringSubmatch(slackc.LayoutShape("MessageBlocks"))
		return m != nil
	})
	bw, _ := strconv.Atoi(m[4])
	bh, _ := strconv.Atoi(m[5])
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: e.sz}}
	want := 1 + 8 + 16 + 6 + theme.New(false).Measure(gtx, unit.Sp(13), theme.Bold, "Save in Taut") + 8 + 1
	if bh != 28 || bw < want-2 || bw > want+2 {
		t.Errorf("Save in Taut %dx%d (%s), want %dx28: as wide as its icon, gap and label, Slack's small button's height (MessageBlocks: %s)",
			bw, bh, m[1], want, slackc.LayoutShape("MessageBlocks"))
	}
	// what the frame draws: the demo Owl's red border, 28 rows tall, and
	// inside it the icon, a clear 6px gap, the label (the message pane:
	// right of the rail and the sidebar, under the top nav)
	img := pmShot(t, e, os.Getenv("TAUT_SHOTS_DIR"), "owl-save-button-taut")
	pane := image.Rect(int(theme.RailW)+e.a.sidebar.width, int(theme.TopNavH), e.sz.X, e.sz.Y)
	n, b := 0, image.Rectangle{}
	for y := pane.Min.Y; y < pane.Max.Y; y++ {
		for x := pane.Min.X; x < pane.Max.X; x++ {
			if owlRedAt(img.RGBAAt(x, y), 24) {
				n++
				b = b.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	if n < 100 || b.Dy() < 27 || b.Dy() > 29 || b.Dx() < want-2 || b.Dx() > want+3 {
		t.Fatalf("owl-red pixels: %d in %v, want the %dx28 button's border (MessageBlocks: %s)", n, b, want, slackc.LayoutShape("MessageBlocks"))
	}
	colInk := func(x int) int {
		k := 0
		for y := b.Min.Y + 2; y < b.Max.Y-2; y++ {
			if owlRedAt(img.RGBAAt(x, y), 90) {
				k++
			}
		}
		return k
	}
	icon, gap, label := 0, 0, 0
	for x := b.Min.X + 9; x < b.Min.X+25; x++ {
		icon += colInk(x)
	}
	for x := b.Min.X + 26; x < b.Min.X+30; x++ {
		gap += colInk(x)
	}
	for x := b.Min.X + 31; x < b.Max.X-9; x++ {
		label += colInk(x)
	}
	if icon < 15 || gap > 0 || label < 40 {
		t.Errorf("red ink in the button: %d in the icon's columns, %d in the 6px gap, %d in the label's; want the icon, a clear gap, the label", icon, gap, label)
	}
}

// Taut's CustomNameRecording (taut plugins/CustomNameRecording.tsx) in Edit
// your profile: it patches EditAudioButton, which the Name recording field
// renders as Slack's BaseEditProfileField does, with Slack's props
// (popups/profile_name_rec.go), and its Upload audio button follows the
// field's own control (<Original/>). Synthetic data only.

func TestTautCustomNameRecordingUploadButton(t *testing.T) {
	dir := os.Getenv("TAUT_PLUGINS_DIR")
	if dir == "" {
		t.Skip("TAUT_PLUGINS_DIR not set: the ui-taut workflow builds Taut's plugins and runs this")
	}
	code, err := os.ReadFile(filepath.Join(dir, "CustomNameRecording.js"))
	if err != nil {
		t.Fatal(err)
	}
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	e := benchStart(t, fs)
	shots := os.Getenv("TAUT_SHOTS_DIR")
	if shots != "" {
		if w, err := pixeltest.NewWindow(e.size.X, e.size.Y); err == nil {
			e.gpu = w // perfEnv.shutdown releases it (a second Release crashes headless)
		} else {
			t.Logf("no GPU renderer (%v): no screenshot", err)
		}
	}
	e.waitReady()
	e.until("Taut", 60*time.Second, func() bool { return e.a.Taut() != nil })
	tt := e.a.Taut()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	id, err := tt.Import(ctx, code, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.SetEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	e.until("the plugin's patch", 30*time.Second, func() bool { return slackc.Patched("EditAudioButton") })

	popups.OpenEditProfile(e.a, popups.EditProfileOpts{})
	if !e.waitTree(30*time.Second, "Upload audio", "taut-name-recording__upload") {
		t.Fatal("no tree with CustomNameRecording's Upload audio: Edit profile renders no EditAudioButton")
	}
	var drawn map[string]bool
	e.until("the field's own control through <Original/>", 10*time.Second, func() bool {
		drawn = frameStrings(e.perfEnv)
		return drawn["Record Audio Clip"]
	})
	for i := 0; i < 5; i++ {
		e.frame()
	}
	e.shotTo(t, shots, "taut-customnamerecording-edit-profile")
}

// TestTautCustomNameRecordingConvertsAndUploads: Taut's CustomNameRecording
// uploads a name recording from a file, in the whole client. Its Upload
// audio button (in Edit profile's Name recording field, as above) opens a
// chooser for audio/*; a WAV isn't an MP3, so the plugin reads it with
// decodeAudioData and converts it with a MediaRecorder (audio/mp4: Opus in
// MP4), then uploads audio_name_pronunciation.m4a typed audio/mp4 with the
// name recording's subtype, slack_name_pronunciation, in files.getUploadURL
// and completeUpload's files entry, as Slack's UploadQueue sends a File's
// subtype. The field takes the new file (onChangeFile): it's the form's
// recording, and the field shows it, read from its files.info. Synthetic
// data only.
func TestTautCustomNameRecordingConvertsAndUploads(t *testing.T) {
	dir := os.Getenv("TAUT_PLUGINS_DIR")
	if dir == "" {
		t.Skip("TAUT_PLUGINS_DIR not set: the ui-taut workflow builds Taut's plugins and runs this")
	}
	code, err := os.ReadFile(filepath.Join(dir, "CustomNameRecording.js"))
	if err != nil {
		t.Fatal(err)
	}
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	var mu sync.Mutex
	var accepts []string
	pickFilesHook = func(accept string, multiple bool) ([]jsrt.PickedFile, error) {
		mu.Lock()
		accepts = append(accepts, accept)
		mu.Unlock()
		return []jsrt.PickedFile{{Name: "tones.wav", Type: "audio/wav", Data: mediatest.TonesWAV, LastModified: time.Unix(1700000000, 0)}}, nil
	}
	t.Cleanup(func() { pickFilesHook = nil })
	e := benchStart(t, fs)
	e.waitReady()
	e.until("Taut", 60*time.Second, func() bool { return e.a.Taut() != nil })
	tt := e.a.Taut()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	id, err := tt.Import(ctx, code, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.SetEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	e.until("the plugin's patch", 30*time.Second, func() bool { return slackc.Patched("EditAudioButton") })
	m := popups.OpenEditProfile(e.a, popups.EditProfileOpts{})
	if !e.waitTree(30*time.Second, "taut-name-recording__upload") {
		t.Fatal("no tree with CustomNameRecording's Upload audio")
	}
	click := onClickWithClass([]byte(e.treeWith("taut-name-recording__upload")), "taut-name-recording__upload")
	if click == 0 {
		t.Fatal("the Upload audio button has no onClick")
	}
	before := len(fs.Uploads())
	tt.Bridge().Call(click, []byte("[]"), nil)
	var up fakeslack.UploadedFile
	e.until("the converted recording uploaded", 60*time.Second, func() bool {
		all := fs.Uploads()
		if len(all) <= before || !all[len(all)-1].Completed {
			return false
		}
		up = all[len(all)-1]
		return true
	})
	mu.Lock()
	got := append([]string(nil), accepts...)
	mu.Unlock()
	if len(got) != 1 || got[0] != "audio/*" {
		t.Errorf("the choosers opened: %q, want one for audio/*", got)
	}
	if up.URLArgs.Get("filename") != "audio_name_pronunciation.m4a" || up.PartType != "audio/mp4" || up.Subtype != "slack_name_pronunciation" ||
		up.CompleteSubtype != "slack_name_pronunciation" || up.Bytes == 0 {
		t.Errorf("the upload: %s typed %q, subtype %q/%q, %d bytes; want audio_name_pronunciation.m4a, audio/mp4, slack_name_pronunciation in both",
			up.URLArgs.Get("filename"), up.PartType, up.Subtype, up.CompleteSubtype, up.Bytes)
	}
	// not the upload's own files.info: the form takes the file as its
	// recording and the field shows it
	e.until("Edit profile taking the new recording", 20*time.Second, func() bool {
		id, shown := m.NameRecording()
		return id == up.ID && shown
	})
}

// onClickWithClass is the onClick function id of the first node of a host
// tree (JSON) whose className has cls.
func onClickWithClass(tree []byte, cls string) int64 {
	var nodes []any
	if json.Unmarshal(tree, &nodes) != nil {
		return 0
	}
	var walk func([]any) int64
	walk = func(ns []any) int64 {
		for _, x := range ns {
			m, _ := x.(map[string]any)
			if m == nil {
				continue
			}
			p, _ := m["p"].(map[string]any)
			if c, _ := p["className"].(string); strings.Contains(" "+c+" ", " "+cls+" ") {
				if f, _ := p["onClick"].(map[string]any); f != nil {
					if id, ok := f["$fn"].(float64); ok {
						return int64(id)
					}
				}
			}
			if kids, _ := m["c"].([]any); kids != nil {
				if id := walk(kids); id != 0 {
					return id
				}
			}
		}
		return 0
	}
	return walk(nodes)
}
