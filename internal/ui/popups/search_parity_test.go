package popups

// The search popover against Slack's client (CDN build gantry-1797917259,
// 2026-12-22, and a 1200x800 window). Run from the list in search_dates_test.go.
// Every name here is synthetic.

import (
	"image"
	"reflect"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Letters scattered over a name, or over a group DM's members, are no
// match; the start of a word still is.
func testSearchNoScatteredMatches(t *testing.T) {
	cands := []srCand{
		{Kind: srKUser, ID: "U1", Name: "Mango Printer Relay"},
		{Kind: srKConv, ID: "G1", ConvK: "mpim", Name: "maria, anton, noel, gina, omar"},
		{Kind: srKConv, ID: "C1", ConvK: "channel", Name: "mango"},
		{Kind: srKConv, ID: "C2", ConvK: "channel", Name: "summit-canning-log"},
	}
	if got := srTestNames(srRank(cands[1:], "mango", 0, false)); !reflect.DeepEqual(got, []string{"mango"}) {
		t.Errorf("mango finds %q", got)
	}
	if got := srRank(cands[:1], "mnry", 0, false); len(got) != 0 {
		t.Errorf("scattered letters matched %q", srTestNames(got))
	}
	if got := srRank(cands[:1], "mpr", 0, false); len(got) != 1 || got[0].Tier != srSubseq {
		t.Errorf("word starts: %+v", got)
	}
	// several words, each a member's
	if got := srRank(cands[1:2], "noel omar", 0, false); len(got) != 1 || got[0].ID != "G1" {
		t.Errorf("two members: %+v", got)
	}
	if got := srRank(cands[1:2], "noel zed", 0, false); len(got) != 0 {
		t.Errorf("a stranger's name matched: %+v", got)
	}
}

// Better matches come first wherever they come from: weak local ones don't
// crowd files out, nor files a better local one.
func testSearchMergeTiers(t *testing.T) {
	ids := func(cs []srCand) (out []string) {
		for _, c := range cs {
			out = append(out, c.ID)
		}
		return out
	}
	local := []srCand{{ID: "C1", Tier: srExact}, {ID: "C2", Tier: srSubseq}, {ID: "C3", Tier: srSubseq}, {ID: "C4", Tier: srSubseq}}
	files := []srCand{{ID: "F1", Tier: srPrefix}, {ID: "F2", Tier: srPrefix}, {ID: "F3", Tier: srWordStart}, {ID: "F4", Tier: srSubstr}}
	if got := ids(srMerge(local, files, 5, 2)); !reflect.DeepEqual(got, []string{"C1", "F1", "F2", "F3", "F4"}) {
		t.Errorf("merge = %v", got)
	}
	strong := []srCand{{ID: "C1", Tier: srPrefix}, {ID: "C2", Tier: srPrefix}, {ID: "C3", Tier: srPrefix}}
	if got := ids(srMerge(strong, []srCand{{ID: "U1", Tier: srSubseq}}, 3, 2)); !reflect.DeepEqual(got, []string{"C1", "C2", "C3"}) {
		t.Errorf("a weak remote hit took a place: %v", got)
	}
}

func testSearchBoldRanges(t *testing.T) {
	for _, c := range []struct {
		title, q string
		want     []string
	}{
		{"Mango plan for the mango team", "mango", []string{"Mango", "mango"}},
		{"Été mango", "MANGO", []string{"mango"}},
		{"Launch notes, launch list", "list launch", []string{"Launch", "launch", "list"}},
		{"Roadmap", "zzz", nil},
	} {
		var got []string
		for _, b := range srBoldRanges(c.title, c.q) {
			got = append(got, c.title[b[0]:b[1]])
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q in %q bolds %q, want %q", c.q, c.title, got, c.want)
		}
	}
}

func testSearchFileRowIcon(t *testing.T) {
	for _, c := range []struct {
		f          core.File
		glyph, art string
	}{
		{core.File{IsCanvas: true, Filetype: "quip"}, "canvas-content", ""},
		{core.File{IsList: true, Mode: "list"}, "lists", ""},
		{core.File{Filetype: "mp4", Mime: "video/mp4", IsVideo: true}, "", "fileicon-file-video"},
		{core.File{Filetype: "png", Mime: "image/png", IsImage: true}, "", "fileicon-file-image"},
		{core.File{Filetype: "xlsx"}, "", "fileicon-file-excel"},
		{core.File{Filetype: "zzz"}, "", "fileicon-generic"},
	} {
		if g, a := srFileRowIcon(&c.f); g != c.glyph || a != c.art {
			t.Errorf("%+v: glyph %q art %q", c.f, g, a)
		}
	}
}

func testSearchPopoverBox(t *testing.T) {
	gtx := layout.Context{Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	for _, c := range []struct {
		win     image.Point
		pill    image.Rectangle
		x, y, w int
	}{
		{image.Pt(1200, 800), image.Rect(292, 6, 916, 34), 284, 4, 640},
		{image.Pt(1200, 800), image.Rect(404, 6, 804, 34), 284, 4, 640},   // a narrow pill
		{image.Pt(1800, 900), image.Rect(400, 6, 1400, 34), 392, 4, 1016}, // a wide one
		{image.Pt(1280, 800), image.Rectangle{}, 320, 4, 640},
		{image.Pt(500, 800), image.Rect(200, 6, 300, 34), 4, 4, 492},
		{image.Pt(900, 800), image.Rect(700, 6, 890, 34), 256, 4, 640}, // kept in the window
	} {
		if x, y, w := srPopoverBox(gtx, c.win, c.pill); x != c.x || y != c.y || w != c.w {
			t.Errorf("win %v pill %v: %d,%d %d wide, want %d,%d %d", c.win, c.pill, x, y, w, c.x, c.y, c.w)
		}
	}
}

func testSearchPopColors(t *testing.T) {
	cl := srPopColors(theme.New(true))
	if cl.Bg != rgb(0x1a1d21) || cl.Selected != rgb(0x212428) || cl.Placeholder != rgb(0x9a9b9e) || cl.Fg3 != rgb(0x9a9b9e) {
		t.Errorf("dark: bg %v selected %v placeholder %v fg3 %v", cl.Bg, cl.Selected, cl.Placeholder, cl.Fg3)
	}
	if got := srMatchOver(theme.New(false), cl, rgb(0xffffff)).MatchBg; got != rgb(0xfff5d1) {
		t.Errorf("light highlight %v", got)
	}
	if got := srMatchOver(theme.New(true), cl, cl.Bg).MatchBg; got != rgb(0x322d1b) { // the client's own pixel
		t.Errorf("dark highlight %v", got)
	}
	if cl == colorsOf(theme.New(true)) || darkColors.Bg == cl.Bg {
		t.Error("the popover's surface leaked into the shared palette")
	}
}

// Bold and italic runs keep their style through the highlighter and the
// wrap, and italic text is measured in its own font.
func testSearchRunStyles(t *testing.T) {
	w := &srRunWriter{}
	runs := w.spans([]richtext.Span{{Text: "pushed mango to "}, {Text: "mango", Style: richtext.Italic},
		{Text: " by "}, {Text: "robin", Style: richtext.Bold | richtext.Code}})
	segs := srRunSegs(runs, []string{"mango"}, true)
	want := []srSeg{{Text: "pushed "}, {Text: "mango", Hit: true}, {Text: " to "}, {Text: "mango", Hit: true, Style: richtext.Italic},
		{Text: " by "}, {Text: "robin", Style: richtext.Bold}}
	if !reflect.DeepEqual(segs, want) {
		t.Fatalf("segs %+v, want %+v", segs, want)
	}
	th := theme.New(false)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(800, 100))}
	toks, _, _ := srWrap(gtx, th, segs, 800, 1, 0)
	n := 0
	for _, k := range toks {
		if k.style&richtext.Italic != 0 {
			n++
			if k.s != "mango" || k.w != th.MeasureFont(gtx, 15, theme.ItalicFont(theme.Regular), "mango") {
				t.Errorf("italic token %+v", k)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d italic tokens, want 1", n)
	}
	srDrawToks(gtx, th, srPopColors(th), toks, 22, rgb(0))
}

func testSearchMsgBadge(t *testing.T) {
	e := srNewEnv(t, false)
	if got := srMsgBadge(e.h, &core.Message{User: srTestPerson(t, e).ID}, nil); got != "" {
		t.Errorf("a person's badge %q", got)
	}
	if got := srMsgBadge(e.h, &core.Message{BotID: "BSYNTHETIC"}, nil); got != core.BadgeApp {
		t.Errorf("a bot's badge %q", got)
	}
}
