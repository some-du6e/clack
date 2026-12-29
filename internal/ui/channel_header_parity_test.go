package ui

import (
	"image"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// A channel tab is at most 200px wide (.channel_tab_label max-width), its
// label cut at a character with "…", and the next tab follows it 4px on; a
// short tab keeps its own width.
func TestChannelTabWidthCap(t *testing.T) {
	const long = "Synthetic planning canvas with a deliberately long title that keeps going"
	const short = "Synthetic list"
	sz := fakeslack.Small
	sz.Files = true // #files-gallery, whose tab bar the fake can set
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	ch := fakeslack.FilesChannelID
	fs.SetGalleryTabList(
		fakeslack.GalleryTab("CtSyntheticCanvas", "canvas", long, fakeslack.CanvasChannel, ""),
		fakeslack.GalleryTab("CtSyntheticList", "list", short, fakeslack.ListTodos, ""),
	)
	e := startEnv(t, fs, t.TempDir())
	e.size = image.Pt(1200, 800)
	e.waitReady()
	e.openChannel(ch)
	e.until("the tabs", 10*time.Second, func() bool { return e.a.data.tabsDone[ch] && len(e.a.channelTabs(ch)) == 3 })
	e.settle(300 * time.Millisecond)

	var drawn []theme.LabelOpts
	theme.DrawHookOpts = func(s string, o theme.LabelOpts) {
		if s == long {
			drawn = append(drawn, o)
		}
	}
	e.frame()
	theme.DrawHookOpts = nil
	if len(drawn) == 0 {
		t.Fatal("the long tab's label wasn't drawn")
	}
	if o := drawn[0]; o.MaxLines != 1 || o.Wrap != text.WrapGraphemes {
		t.Errorf("the long label is drawn with %d lines, wrap %v; want one, cut at a character", o.MaxLines, o.Wrap)
	}

	rects := e.a.tabDrag().rects
	if len(rects) != 3 {
		t.Fatalf("%d tabs in the bar, want Messages and two", len(rects))
	}
	if w := rects[1].r.Dx(); w != 200 {
		t.Errorf("the long tab is %dpx wide, want 200", w)
	}
	for _, i := range []int{0, 2} {
		if w := rects[i].r.Dx(); w >= 200 {
			t.Errorf("tab %d is %dpx wide, want its own width", i, w)
		}
	}
	for i := 1; i < len(rects); i++ {
		if got := rects[i].r.Min.X - rects[i-1].r.Max.X; got != 4 {
			t.Errorf("%dpx between tabs %d and %d, want 4", got, i-1, i)
		}
	}
}

// A label with emoji too wide for its tab ends in "…" wherever it runs out,
// an emoji included.
func TestChannelTabSpansEllipsis(t *testing.T) {
	e := newPerfEnv(t, false)
	e.waitReady()
	a := e.a
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(400, 38))}
	const es = 18
	txt := func(s string) richtext.Span {
		return richtext.Span{Kind: richtext.Text, Text: s, Style: richtext.Bold}
	}
	tile := richtext.Span{Kind: richtext.Emoji, Text: ":synthetic:", URL: "https://emoji.invalid/synthetic.png"}
	width := func(s ...richtext.Span) int { return a.spansWidthEmoji(gtx, s, 13, es) }
	head := txt("Synthetic notes ")

	whole := []richtext.Span{head, tile}
	if got := a.fitTabSpans(gtx, whole, es, width(whole...)); !slices.Equal(got, whole) {
		t.Errorf("a label that fits changed: %+v", got)
	}
	for _, c := range []struct {
		what  string
		spans []richtext.Span
		maxW  int
	}{
		{"an emoji crosses the edge", []richtext.Span{head, tile, txt(" more")}, width(head) + es/2},
		{"text fits with no room for the …", []richtext.Span{head, tile}, width(head) + 1},
		{"a run of emoji", []richtext.Span{tile, tile, tile, tile, tile, tile}, 4*es + 2},
	} {
		got := a.fitTabSpans(gtx, c.spans, es, c.maxW)
		if len(got) == 0 || !strings.HasSuffix(got[len(got)-1].Text, "…") {
			t.Errorf("%s: no … at the end: %+v", c.what, got)
		}
		if w := width(got...); w > c.maxW {
			t.Errorf("%s: %dpx in %d", c.what, w, c.maxW)
		}
	}
}

// The header's huddle button is the headphones and the caret at every
// width: Slack adds the word "Huddle" only for people new to huddles.
func TestChannelHeaderHuddleCompact(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	ch := fakeslackMemberChannel(e)
	e.openChannel(ch)
	e.settle(300 * time.Millisecond)
	for _, size := range []image.Point{{900, 800}, {1200, 800}, {1600, 900}} {
		e.size = size
		e.settle(200 * time.Millisecond)
		hdrHuddleRect = image.Rectangle{}
		var drawn []string
		theme.DrawHook = func(s string) { drawn = append(drawn, s) }
		e.frame()
		theme.DrawHook = nil
		if got := hdrHuddleRect.Size(); got != image.Pt(48, 28) {
			t.Errorf("%v: the huddle button is %v, want 48x28", size, got)
		}
		if len(drawn) == 0 {
			t.Fatalf("%v: no text drawn", size)
		}
		if slices.Contains(drawn, "Huddle") {
			t.Errorf("%v: the header drew the Huddle label", size)
		}
	}
}

// The search box sits where Slack's does in a 1200px window, and narrows by
// what a plugin adds to the right of the nav: 550px beside the help button
// alone, 528px with a second 26px button 8px before it.
func TestTopNavSearchPillGeometry(t *testing.T) {
	e := newPerfEnv(t, false)
	e.size = image.Pt(1200, 800)
	e.waitReady()
	e.settle(200 * time.Millisecond)
	if got, want := e.a.searchPill, image.Rect(340, 6, 890, 34); got != want {
		t.Errorf("the search box at %v, want %v", got, want)
	}
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	e.a.navRightW = 26 + 8 + 26 + 1
	if x, w, _ := e.a.topNavSearch(gtx, 1200, 0); x != 340 || w != 528 {
		t.Errorf("with a second button the search box is %dpx at %d, want 528 at 340", w, x)
	}
}

// Channel headers draw bold channel-filled ("hash-filled") for public
// channels and "lock-filled" for private channels, matching Slack's
// InlineChannelIcon.
func TestChannelHeaderFilledIcon(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.size = image.Pt(1200, 800)
	e.waitReady()

	var pub, priv string
	for _, s := range e.a.model().Sections {
		for _, id := range s.Rows {
			c := e.a.model().conv(id)
			if c == nil || c.Preview {
				continue
			}
			if c.Kind == "channel" && pub == "" {
				pub = id
			}
			if c.Kind == "private" && priv == "" {
				priv = id
			}
		}
	}
	if pub == "" {
		t.Fatal("no public channel in synthetic workspace")
	}
	checkIcon := func(ch, want string) {
		e.openChannel(ch)
		e.settle(200 * time.Millisecond)
		var drawn []string
		icons.DrawHook = func(name string) { drawn = append(drawn, name) }
		e.frame()
		icons.DrawHook = nil
		if !slices.Contains(drawn, want) {
			t.Errorf("channel %s drew icons %v, want %q in header", ch, drawn, want)
		}
	}
	checkIcon(pub, "hash-filled")
	if priv != "" {
		checkIcon(priv, "lock-filled")
	}
}

// A regular channel with no canvas tab synthesizes the default "Add canvas"
// tab right after Messages (matching Slack's makeChannelTabsSelector), and
// hides it once a canvas tab exists.
func TestChannelAddCanvasTab(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.size = image.Pt(1200, 800)
	e.waitReady()

	var withCanvas, withoutCanvas string
	for _, s := range e.a.model().Sections {
		for _, id := range s.Rows {
			c := e.a.model().conv(id)
			if c == nil || c.Kind != "channel" || c.Preview {
				continue
			}
			e.openChannel(id)
			e.until("tabs loaded", 10*time.Second, func() bool { return e.a.data.tabsDone[id] })
			hasCanvas := false
			for _, tab := range e.a.Core().ChannelTabs(id) {
				if tab.Type == "canvas" || tab.Type == "channel_canvas" {
					hasCanvas = true
					break
				}
			}
			if hasCanvas && withCanvas == "" {
				withCanvas = id
			}
			if !hasCanvas && withoutCanvas == "" {
				withoutCanvas = id
			}
			if withCanvas != "" && withoutCanvas != "" {
				break
			}
		}
		if withCanvas != "" && withoutCanvas != "" {
			break
		}
	}
	if withoutCanvas == "" {
		t.Fatal("no member channel without a canvas tab in synthetic workspace")
	}
	tabs := e.a.channelTabs(withoutCanvas)
	if len(tabs) < 2 || tabs[1].typ != "channel_canvas" || tabs[1].label != "Add canvas" {
		t.Fatalf("channel %s tabs = %+v, want Add canvas right after Messages", withoutCanvas, tabs)
	}
	if withCanvas != "" {
		for _, tab := range e.a.channelTabs(withCanvas) {
			if tab.typ == "channel_canvas" {
				t.Fatalf("channel %s already has a canvas tab, should not synthesize Add canvas: %+v", withCanvas, e.a.channelTabs(withCanvas))
			}
		}
	}
}

// renderHeaderEmojiTile produces a 28×28 tinted/blurred backdrop from an
// emoji's pixels in both light and dark modes (matching Slack's
// .p-view_header_emoji_blurred + .p-view_header_emoji_overlay).
func TestHeaderEmojiTileBlur(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 2; y < 14; y++ {
		for x := 2; x < 14; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 0x50, G: 0x70, B: 0xd0, A: 0xff})
		}
	}
	light := renderHeaderEmojiTile(src, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}, false)
	dark := renderHeaderEmojiTile(src, color.NRGBA{R: 0x1a, G: 0x1d, B: 0x21, A: 0xff}, true)
	if light.Bounds() != image.Rect(0, 0, 28, 28) || dark.Bounds() != image.Rect(0, 0, 28, 28) {
		t.Fatalf("unexpected bounds %v / %v", light.Bounds(), dark.Bounds())
	}
	lc := light.RGBAAt(14, 14)
	if lc.B <= lc.R || lc.A != 0xff {
		t.Errorf("light center pixel %+v, want opaque blue-tinted backdrop", lc)
	}
	dc := dark.RGBAAt(14, 14)
	if dc.B <= dc.R || dc.A != 0xff {
		t.Errorf("dark center pixel %+v, want opaque blue-tinted backdrop", dc)
	}
}
