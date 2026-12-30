package canvasview

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"net/url"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/canvas"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/composer"
	"github.com/some-du6e/clack/internal/ui/inspect"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
	"golang.org/x/net/html"
)

func TestCanvasInteraction(t *testing.T) {
	t.Run("TableOfContentsEntries", testTableOfContentsEntries)
	t.Run("TableOfContentsActive", testTableOfContentsActive)
	t.Run("InspectPicksCanvasTitle", testInspectPicksCanvasTitle)
	t.Run("LiveChannelCanvas", testLiveChannelCanvas)
}

// The cursor canvas: one block for each inline kind Quip gives its own
// cursor. Every block but the date's is one Clack's editor opens.
const (
	cursorCanvas   = "F0CURSOR001"
	cursorReadOnly = "F0CURSOR002"
	cursorTitleID  = "temp:C:CUR00001"
	cursorLinksID  = "temp:C:CUR00002" // a link, a person, a channel
	cursorFilesID  = "temp:C:CUR00003" // a file link and a canvas link
	cursorDateID   = "temp:C:CUR00004" // a date first, then text
	cursorCheckID  = "temp:C:CUR00005"
	cursorTableID  = "temp:C:CUR00006"
	cursorCellID   = "temp:C:CUR00007" // a table cell's date
)

func cursorBlocks() []canvas.Block {
	return []canvas.Block{
		{ID: cursorTitleID, Kind: canvas.Heading1, Spans: txt("Cursors")},
		{ID: cursorLinksID, Kind: canvas.Paragraph, Spans: []richtext.Span{
			{Kind: richtext.Text, Text: "Read "},
			{Kind: richtext.Link, Text: "the docs", URL: "https://example.com/docs"},
			{Kind: richtext.Text, Text: ", ask "},
			{Kind: richtext.User, ID: "U0FAKE00001"},
			{Kind: richtext.Text, Text: " in "},
			{Kind: richtext.Channel, ID: "C0FAKE00000"},
			{Kind: richtext.Text, Text: " today."},
		}},
		{ID: cursorFilesID, Kind: canvas.Paragraph, Spans: []richtext.Span{
			{Kind: richtext.Link, Text: "report.pdf", URL: "https://fake.slack.com/files/U0FAKE00001/" + fakeslack.CanvasFile + "/report.pdf"},
			{Kind: richtext.Text, Text: " and "},
			{Kind: richtext.Link, Text: "Weekly sync notes", URL: "https://fake.slack.com/docs/" + fakeslack.TeamID + "/" + fakeslack.CanvasShared},
		}},
		{ID: cursorDateID, Kind: canvas.Paragraph, Spans: []richtext.Span{
			{Kind: richtext.Date, Text: "August 11th"},
			{Kind: richtext.Text, Text: " is launch day"},
		}},
		{ID: cursorCheckID, Kind: canvas.Check, Spans: txt("Order stickers")},
		{ID: cursorTableID, Kind: canvas.Table, Rows: [][]canvas.Cell{{
			{Blocks: []canvas.Block{{ID: cursorCellID, Kind: canvas.Paragraph, Spans: []richtext.Span{{Kind: richtext.Date, Text: "August 12th"}}}}},
			{Blocks: []canvas.Block{{ID: "temp:C:CUR00008", Kind: canvas.Paragraph, Spans: txt("Stickers")}}},
		}}},
	}
}

// cursorRig opens canvas id in the channel tab with the pointer rig and
// waits for its mentions to have names (a mention is Quip's loading
// skeleton, no link, until then).
func cursorRig(t *testing.T, id, access string) *pointerRig {
	t.Helper()
	r, _, _ := cursorEnv(t, id, access)
	return r
}

// cursorEnv is cursorRig with its host and fake.
func cursorEnv(t *testing.T, id, access string) (*pointerRig, *testHost, *fakeslack.Server) {
	t.Helper()
	h, fs := newEnv(t, false)
	fs.AddCanvas(fakeslack.FakeCanvas{ID: id, Title: "Cursors", ViewerAccess: access, Doc: canvas.Doc{Blocks: cursorBlocks()}})
	v := New(h, id, Tab, Actions{})
	r := &pointerRig{t: t, v: v, sz: image.Pt(900, 700)}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if time.Now().After(deadline) {
			t.Fatal("the canvas and its mentions didn't load")
		}
		r.frame()
		if b := r.block(cursorLinksID); b != nil && hasRect(b.rv, richview.HitUser) && hasRect(b.rv, richview.HitChannel) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.frame()
	return r, h, fs
}

func (r *pointerRig) block(id string) *blk {
	var found *blk
	var walk func(bs []*blk)
	walk = func(bs []*blk) {
		for _, b := range bs {
			if found == nil && b.b != nil && b.b.ID == id && b.rv != nil {
				found = b
			}
			walk(b.kids)
			for _, row := range b.cells {
				for _, c := range row {
					walk(c.kids)
				}
			}
		}
	}
	walk(r.v.blocks)
	return found
}

func hasRect(rv *richview.View, k richview.HitKind) bool {
	if rv == nil {
		return false
	}
	for _, lr := range rv.LinkRects() {
		if lr.Kind == k {
			return true
		}
	}
	return false
}

// origin is where block id's read view sits in the window.
func (r *pointerRig) origin(id string) image.Point {
	r.t.Helper()
	b := r.block(id)
	if b == nil {
		r.t.Fatalf("no block %s", id)
	}
	full, _, ok := r.router.AreaBounds(b.rv)
	if !ok {
		r.t.Fatalf("block %s's text has no input area", id)
	}
	return full.Min
}

// linkPoints are the middles of block id's links of kind k, in the window.
func (r *pointerRig) linkPoints(id string, k richview.HitKind) []image.Point {
	r.t.Helper()
	at := r.origin(id)
	var out []image.Point
	for _, lr := range r.block(id).rv.LinkRects() {
		if lr.Kind == k {
			c := lr.R.Min.Add(lr.R.Max).Div(2)
			out = append(out, at.Add(c))
		}
	}
	if len(out) == 0 {
		r.t.Fatalf("block %s has no link of kind %v", id, k)
	}
	return out
}

func (r *pointerRig) cursorAt(p image.Point) pointer.Cursor {
	r.queue(mouse(pointer.Move, float32(p.X), float32(p.Y)))
	return r.router.Cursor()
}

// Over a canvas the pointer is Quip's (canvas-controller CSS): the hand
// on a link, a person or channel mention, a file or canvas link
// (.document a:not(.c-link):hover{cursor:pointer}: every one of them is
// an <a>), an editor's date (control.c68
// .slack-date-contents:not(.read-only){cursor:pointer}) and the
// checklist box (li.slackified-checkbox .checkbox{cursor:pointer}); the
// text cursor on plain text and on the title. Before, the editor's press
// area laid its text cursor over the whole block, links and mentions
// included (Karim, α.150: "hovering over a link/channel in a canvas does
// the text thing").
func TestCanvasCursors(t *testing.T) {
	r := cursorRig(t, cursorCanvas, "")
	if !r.v.edit.canEdit(r.v) {
		t.Fatal("the cursor canvas isn't editable")
	}
	for _, id := range []string{cursorLinksID, cursorFilesID, cursorCheckID} {
		if b := r.block(id); !b.edOK {
			t.Fatalf("block %s doesn't open in the editor (%s): the test is about editable blocks", id, b.edWhy)
		}
	}
	text := func(what string, p image.Point) {
		t.Helper()
		if c := r.cursorAt(p); c != pointer.CursorText {
			t.Errorf("%s at %v: cursor %v, want the text cursor", what, p, c)
		}
	}
	hand := func(what string, p image.Point) {
		t.Helper()
		if c := r.cursorAt(p); c != pointer.CursorPointer {
			t.Errorf("%s at %v: cursor %v, want the hand", what, p, c)
		}
	}
	line := gtxLine(r)

	// the control: plain text, at the start of each text block, and the title
	text("plain text", r.origin(cursorLinksID).Add(image.Pt(4, line/2)))
	text("the title", r.origin(cursorTitleID).Add(image.Pt(8, gtxFor(nil, r.sz).Dp(titleLine)/2)))

	for _, p := range r.linkPoints(cursorLinksID, richview.HitLink) {
		hand("a link", p)
	}
	for _, p := range r.linkPoints(cursorLinksID, richview.HitUser) {
		hand("a person", p)
	}
	for _, p := range r.linkPoints(cursorLinksID, richview.HitChannel) {
		hand("a channel", p)
	}
	for _, p := range r.linkPoints(cursorFilesID, richview.HitLink) { // report.pdf, Weekly sync notes
		hand("a file or canvas link", p)
	}
	hand("a date", r.origin(cursorDateID).Add(image.Pt(6, line/2)))
	for _, p := range r.linkPoints(cursorCellID, richview.HitDate) {
		hand("a date in a table cell", p) // cells have no press area: richview's own pass gave the text cursor
	}

	// the checklist box, in the gutter left of the item's text
	ck := r.block(cursorCheckID)
	gtx := gtxFor(nil, r.sz)
	box := r.v.checkRect(gtx, 0)
	tx := gtx.Dp(markerDp) // the marker container left of the text (drawMarker)
	at := r.origin(cursorCheckID).Sub(image.Pt(tx, 0))
	hand("the checklist box", at.Add(box.Min.Add(box.Max).Div(2)))
	if !ck.check.Hovered() {
		t.Error("the point tried isn't on the checklist box")
	}
	text("the checklist item's text", r.origin(cursorCheckID).Add(image.Pt(4, line/2)))
}

// For a viewer who can't edit, Quip's date is read-only and keeps the
// text cursor; links and mentions are still the hand.
func TestCanvasCursorsReadOnly(t *testing.T) {
	r := cursorRig(t, cursorReadOnly, "read")
	if r.v.edit.canEdit(r.v) {
		t.Fatal("the read-only canvas is editable")
	}
	line := gtxLine(r)
	if c := r.cursorAt(r.origin(cursorDateID).Add(image.Pt(6, line/2))); c != pointer.CursorText {
		t.Errorf("a viewer's date: cursor %v, want the text cursor", c)
	}
	for _, p := range r.linkPoints(cursorCellID, richview.HitDate) {
		if c := r.cursorAt(p); c != pointer.CursorText {
			t.Errorf("a viewer's date in a table cell: cursor %v, want the text cursor", c)
		}
	}
	for _, p := range r.linkPoints(cursorLinksID, richview.HitChannel) {
		if c := r.cursorAt(p); c != pointer.CursorPointer {
			t.Errorf("a viewer's channel at %v: cursor %v, want the hand", p, c)
		}
	}
	if c := r.cursorAt(r.origin(cursorLinksID).Add(image.Pt(4, line/2))); c != pointer.CursorText {
		t.Errorf("a viewer's plain text: cursor %v, want the text cursor", c)
	}
}

// gtxLine is the body's line height in the rig's pixels.
func gtxLine(r *pointerRig) int { return gtxFor(nil, r.sz).Dp(bodyLine) }

// A click on an editor's date, in a block Clack's editor can't open yet,
// gives the can't-edit toast as a click on the block's other text does,
// opens nothing and sends nothing. Before, the date's hand target made the
// block's press area take it for a link or mention, and the click did
// nothing at all under the hand (the canvas review of A, 11-23).
func TestCanvasDateClickRefuses(t *testing.T) {
	r, h, fs := cursorEnv(t, cursorCanvas, "")
	b := r.block(cursorDateID)
	if b.edOK {
		t.Fatal("the date's block opens in the editor: the test is about one that can't")
	}
	refusals := func() int {
		h.mu.Lock()
		defer h.mu.Unlock()
		n := 0
		for _, m := range h.toasts {
			if strings.HasPrefix(m, cantEdit) {
				n++
			}
		}
		return n
	}
	// clicks a second apart, past Gio's double-click window (a second
	// click within it would select a word, and a selection takes no toast)
	at := 10 * time.Second
	click := func(p image.Point) {
		t.Helper()
		pt := f32.Pt(float32(p.X), float32(p.Y))
		at += time.Second
		r.router.Queue(
			pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt, Time: at},
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt, Time: at},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt, Time: at + 50*time.Millisecond},
		)
		r.frame()
		r.frame()
	}
	date := r.linkPoints(cursorDateID, richview.HitDate)[0]
	if c := r.cursorAt(date); c != pointer.CursorPointer {
		t.Fatalf("the date at %v: cursor %v, want the hand", date, c)
	}
	click(date)
	if n := refusals(); n != 1 {
		h.mu.Lock()
		t.Errorf("a click on the date: %d can't-edit toasts, want 1 (%q)", n, h.toasts)
		h.mu.Unlock()
	}
	var dr image.Rectangle
	for _, lr := range b.rv.LinkRects() {
		if lr.Kind == richview.HitDate {
			dr = lr.R
		}
	}
	click(r.origin(cursorDateID).Add(image.Pt(dr.Max.X+24, (dr.Min.Y+dr.Max.Y)/2))) // " is launch day"
	if n := refusals(); n != 2 {
		t.Errorf("a click on the text after the date: %d can't-edit toasts in all, want 2", n)
	}
	if r.v.edit.cur != nil {
		t.Error("the date's block opened in the editor")
	}
	if b.rv.HasSelection() {
		t.Error("the clicks left a selection")
	}
	if es := fs.CanvasEdits(); len(es) != 0 {
		t.Errorf("%d canvases.edit calls, want 0: %v", len(es), es)
	}
	if n := fs.CallCount("canvas/edit-document"); n != 0 {
		t.Errorf("%d edit-document calls, want 0", n)
	}
}

// The canvas experiments (experiments.go): each test runs the account's
// group (the fake answers experiments.getByUser as the account does) and
// flips it the way the Experiments plugins do, through core's
// SetExperimentGroup.

const tocCanvas = "F0CANVTOC01" // a title, headings at two levels, a heading in a quote

func txtSpans(s string) []richtext.Span { return []richtext.Span{{Kind: richtext.Text, Text: s}} }

func addTOCCanvas(fs *fakeslack.Server) {
	para := func(id, s string) canvas.Block {
		return canvas.Block{ID: id, Kind: canvas.Paragraph, Spans: txtSpans(s)}
	}
	var bs []canvas.Block
	bs = append(bs, canvas.Block{ID: "temp:C:TOC00001", Kind: canvas.Heading1, Spans: txtSpans("Roadmap")})
	for _, sec := range []struct {
		id, title string
		kind      canvas.Kind
	}{{"temp:C:TOC00010", "Goals", canvas.Heading2}, {"temp:C:TOC00020", "This quarter", canvas.Heading3},
		{"temp:C:TOC00030", "Risks", canvas.Heading2}, {"temp:C:TOC00040", "Owners", canvas.Heading2}} {
		bs = append(bs, canvas.Block{ID: sec.id, Kind: sec.kind, Spans: txtSpans(sec.title)})
		for i := 0; i < 12; i++ {
			bs = append(bs, para(sec.id+"p"+string(rune('a'+i)), "A line of notes under "+sec.title+" that fills the page."))
		}
	}
	bs = append(bs, canvas.Block{ID: "temp:C:TOC00050", Kind: canvas.Heading2}) // empty: no entry
	fs.AddCanvas(fakeslack.FakeCanvas{ID: tocCanvas, Title: "Roadmap", Doc: canvas.Doc{Blocks: bs}})
}

func mkBlks(bs ...canvas.Block) []*blk {
	out := make([]*blk, len(bs))
	for i := range bs {
		b := bs[i]
		out[i] = &blk{b: &b}
	}
	return out
}

// computeTableOfContentsInfo's entries: the title and the headings with
// text, levels renumbered from the ones present.
func testTableOfContentsEntries(t *testing.T) {
	bs := mkBlks(
		canvas.Block{ID: "t", Kind: canvas.Heading1, Spans: txtSpans("Plan")},
		canvas.Block{ID: "p", Kind: canvas.Paragraph, Spans: txtSpans("intro")},
		canvas.Block{ID: "g", Kind: canvas.Heading2, Spans: txtSpans("  Goals")},
		canvas.Block{ID: "s", Kind: canvas.Heading3, Spans: txtSpans("Short term")},
		canvas.Block{ID: "e", Kind: canvas.Heading2, Spans: txtSpans("   ")},
		canvas.Block{ID: "r", Kind: canvas.Heading2, Spans: append(txtSpans("Risks "), richtext.Span{Kind: richtext.Emoji, ID: "fire", Text: "🔥"})},
	)
	q := &blk{b: &canvas.Block{ID: "q", Kind: canvas.Quote}, kids: mkBlks(canvas.Block{ID: "qh", Kind: canvas.Heading3, Spans: txtSpans("Quoted")})}
	bs = append(bs, q)
	got := buildTOC(bs)
	type e struct {
		row    int
		id     string
		indent int
		title  bool
		text   string
	}
	want := []e{{0, "t", 0, true, "Plan"}, {2, "g", 0, false, "Goals"}, {3, "s", 1, false, "Short term"},
		{5, "r", 0, false, "Risks 🔥"}, {6, "qh", 1, false, "Quoted"}}
	if len(got) != len(want) {
		t.Fatalf("entries %+v", got)
	}
	for i, w := range want {
		g := got[i]
		if g.row != w.row || g.id != w.id || g.indent != w.indent || g.title != w.title || g.text != w.text {
			t.Errorf("entry %d: %+v, want %+v", i, g, w)
		}
	}
	// a canvas of H2s and H3s, no title: the H2s are level 0
	got = buildTOC(mkBlks(
		canvas.Block{ID: "p", Kind: canvas.Paragraph, Spans: txtSpans("intro")},
		canvas.Block{ID: "a", Kind: canvas.Heading2, Spans: txtSpans("A")},
		canvas.Block{ID: "b", Kind: canvas.Heading3, Spans: txtSpans("B")},
	))
	if len(got) != 2 || got[0].indent != 0 || got[1].indent != 1 || got[0].row != 2 {
		t.Errorf("no title: %+v", got)
	}
}

// computeActiveSectionId: the entry in the top half of the view, else the
// last one above it.
func testTableOfContentsActive(t *testing.T) {
	gtx := gtxFor(new(op.Ops), image.Pt(800, 600))
	entries := []tocEntry{{row: 0, id: "t", title: true}, {row: 2, id: "g"}, {row: 3, id: "s"}, {row: 5, id: "r"}}
	ts := newTOC()
	// the top of the page: the title (100px down) is current
	ts.rowTop = map[int]int{0: 0, 1: 300, 2: 350}
	ts.rowGap = map[int]int{2: 24}
	ts.first, ts.last = 0, 2
	if a := ts.active(gtx, entries, 600); a != "t" {
		t.Errorf("top of the page: %q", a)
	}
	// "g" scrolled past the top, "s" starts in the top half
	ts.rowTop = map[int]int{2: -50, 3: 200, 4: 500}
	ts.rowGap = map[int]int{2: 24, 3: 20}
	ts.first, ts.last = 2, 4
	if a := ts.active(gtx, entries, 600); a != "s" {
		t.Errorf("s in the top half: %q", a)
	}
	// "s" in the lower half: "g" stays current
	ts.rowTop = map[int]int{2: -50, 3: 400}
	if a := ts.active(gtx, entries, 600); a != "g" {
		t.Errorf("s in the lower half: %q", a)
	}
}

// The drawer and Quip's gutter follow canvas_table_of_contents.
func TestRenderTableOfContents(t *testing.T) {
	for _, dark := range []bool{false, true} {
		suffix := "light"
		if dark {
			suffix = "dark"
		}
		h, fs := newEnv(t, dark)
		addTOCCanvas(fs)
		sz := image.Pt(1038, 717)
		v := New(h, tocCanvas, Tab, Actions{})
		s := newShooter(t, sz)
		settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil })
		frames(s, v, 10)
		if !v.tocOn() {
			t.Fatal("canvas_table_of_contents isn't on for the account")
		}
		es := v.tocEntries()
		if len(es) != 5 || !es[0].title || es[2].indent != 1 {
			t.Fatalf("entries %+v", es)
		}
		gtx := gtxFor(new(op.Ops), sz)
		if x, cw := v.column(gtx, sz.X); cw != 800 || x != (sz.X-990)/2+96 {
			t.Errorf("with the outline: column x %d width %d", x, cw)
		}
		if x, cw := columnFor(gtx, 450, true); x != 96 || cw != 450-96-51 {
			t.Errorf("narrow, with the outline: x %d width %d", x, cw)
		}
		s.shot("toc-collapsed-tab-"+suffix, frames(s, v, 10))

		// hovering opens the panel; a click jumps to the section
		v.toc.expanded, v.toc.latchTop = true, gtx.Dp(100)
		s.shot("toc-expanded-tab-"+suffix, frames(s, v, 5))
		v.tocJump(gtx, es[3])
		if v.list.Position.First != es[3].row || v.toc.jumped != es[3].id {
			t.Errorf("jump to %+v: list at %d, current %q", es[3], v.list.Position.First, v.toc.jumped)
		}
		frames(s, v, 5)
		if a := v.toc.active(gtx, es, sz.Y); a != es[3].id {
			t.Errorf("after the jump the current entry is %q", a)
		}
		s.shot("toc-jumped-tab-"+suffix, frames(s, v, 5))

		// off: no drawer, and no gutter (94px both sides)
		h.a.SetExperimentGroup("canvas_table_of_contents", "off")
		frames(s, v, 5)
		if v.tocOn() {
			t.Error("still on after the override")
		}
		if x, cw := v.column(gtx, sz.X); cw != 800 || x != (sz.X-988)/2+94 {
			t.Errorf("without the outline: column x %d width %d", x, cw)
		}
		if x, cw := columnFor(gtx, 450, false); x != 51 || cw != 450-102 {
			t.Errorf("narrow, without the outline: x %d width %d", x, cw)
		}
		s.shot("toc-off-tab-"+suffix, frames(s, v, 5))
		h.a.ClearExperimentGroup("canvas_table_of_contents")
		frames(s, v, 2)
		if !v.tocOn() {
			t.Error("not back on after clearing the override")
		}
	}
}

func formatKeys(fs []blockFormat) string {
	var ks []string
	for _, f := range fs {
		ks = append(ks, f.key)
	}
	return strings.Join(ks, ",")
}

func menuLabels(m []MenuItem) string {
	var ls []string
	for _, it := range m {
		if it.Divider {
			ls = append(ls, "─")
			continue
		}
		ls = append(ls, it.Label)
	}
	return strings.Join(ls, ",")
}

// The blockquote is a button of its own and an Insert menu item, out of
// the block-style menus, for everyone: Slack dropped
// canvas_blockquote_layout and kept that layout (build 8f19be21ed7e, the
// 2026-11-21 drift), so forcing the old gate off changes nothing.
func TestEditBlockquoteLayoutToolbars(t *testing.T) {
	if got := formatKeys(selectionMenu); got != "para,h1,h2,h3,,check,numbered,bullet,,codeblock" {
		t.Errorf("block-style menu: %s", got)
	}
	if got := formatKeys(formattingMenu); got != "codeblock,bullet,numbered,check,,h3,h2,h1,para" {
		t.Errorf("formatting menu: %s", got)
	}
	groups := func(gs [][]selButton) string {
		var out []string
		for _, g := range gs {
			var ks []string
			for _, b := range g {
				ks = append(ks, b.key)
			}
			out = append(out, strings.Join(ks, " "))
		}
		return strings.Join(out, " | ")
	}
	if got := groups(selGroups); got != "menu | bold italic underline strike | bqlayout | code | link callout" {
		t.Errorf("floating bar: %s", got)
	}

	h, fs := newEnv(t, false)
	quipOff(h) // the toggles' canvases.edit markdown
	addLookCanvases(fs)
	var menu []MenuItem
	v := New(h, lookStarter, Tab, Actions{Menu: func(m []MenuItem) { menu = m }})
	s := newShooter(t, image.Pt(1038, 717))
	settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil })
	frames(s, v, 5)
	v.edit.openInsertMenu(v)
	if got := menuLabels(menu); got != "Divider,─,Date,Profile,Callout,Blockquote,Canvas,Image,File" {
		t.Errorf("insert menu: %s", got)
	}

	// the floating bar's button quotes the block, and unquotes it
	v.edit.start(v, v.blocks[2])
	frames(s, v, 3)
	ed := v.edit.cur.ed
	ed.SetSelection(0, len("First draft"))
	s.shot("bqlayout-selection-tab-light", frames(s, v, 5))
	v.edit.apply(v, "bqlayout", image.Point{})
	if ed.ActiveBlock() != composer.Quote {
		t.Error("the blockquote button didn't quote the block")
	}
	v.edit.apply(v, "bqlayout", image.Point{})
	if ed.ActiveBlock() == composer.Quote {
		t.Error("the blockquote button didn't unquote the block")
	}
	// quoted from the bar, the block saves as a quote section ("> ")
	v.edit.apply(v, "bqlayout", image.Point{})
	n := len(fs.CanvasEdits())
	if !v.edit.finish(v) {
		t.Fatal("the quoted block's save was refused")
	}
	waitFor(t, s, v, "canvases.edit", func() bool { return len(fs.CanvasEdits()) > n })
	if md := editMarkdown(t, fs.CanvasEdits()[n]); md != "> First draft of the notes." {
		t.Errorf("quoted block saved as %q", md)
	}

	// Insert > Blockquote: a quote line after the insert point, saved as "> "
	v.edit.insertQuote(v)
	if v.edit.cur == nil || v.edit.cur.ed.ActiveBlock() != composer.Quote {
		t.Fatal("Insert > Blockquote didn't open a quote line")
	}
	v.edit.cur.ed.InsertText("Keep it short")
	n = len(fs.CanvasEdits())
	if !v.edit.finish(v) {
		t.Fatal("the quote wasn't saved")
	}
	waitFor(t, s, v, "canvases.edit", func() bool { return len(fs.CanvasEdits()) > n })
	if md := editMarkdown(t, fs.CanvasEdits()[n]); md != "> Keep it short" {
		t.Errorf("saved %q", md)
	}

	// the dropped gate forced off: the same insert menu
	h.a.SetExperimentGroup("canvas_blockquote_layout", "off")
	frames(s, v, 2)
	v.edit.openInsertMenu(v)
	if got := menuLabels(menu); got != "Divider,─,Date,Profile,Callout,Blockquote,Canvas,Image,File" {
		t.Errorf("insert menu, canvas_blockquote_layout forced off: %s", got)
	}
}

// waitFor draws frames until cond holds.
func waitFor(t *testing.T, s *shooter, v *View, what string, cond func() bool) {
	t.Helper()
	settle(t, s, v, what, cond)
}

// editMarkdown is a canvases.edit call's first change's markdown.
func editMarkdown(t *testing.T, call url.Values) string {
	t.Helper()
	var cs []struct {
		Content struct {
			Markdown string `json:"markdown"`
		} `json:"document_content"`
	}
	if err := json.Unmarshal([]byte(call.Get("changes")), &cs); err != nil || len(cs) == 0 {
		t.Fatalf("changes %q: %v", call.Get("changes"), err)
	}
	return cs[0].Content.Markdown
}

// slackified_checkbox: Slack's label, or the browser's own checkbox.
func TestRenderSlackifiedCheckbox(t *testing.T) {
	for _, dark := range []bool{false, true} {
		suffix := "light"
		if dark {
			suffix = "dark"
		}
		h, fs := newEnv(t, dark)
		quipOff(h) // the tick's canvases.edit markdown
		v := New(h, fakeslack.CanvasShared, Tab, Actions{})
		s := newShooter(t, image.Pt(900, 600))
		settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil })
		frames(s, v, 10)
		gtx := gtxFor(new(op.Ops), image.Pt(900, 600))
		if !v.exp("slackified_checkbox") {
			t.Fatal("slackified_checkbox isn't on for the account")
		}
		if r := v.checkRect(gtx, 0); r != image.Rect(5, 5, 19, 19) {
			t.Errorf("Slack's label at %v", r)
		}
		s.shot("checkbox-slackified-tab-"+suffix, frames(s, v, 5))
		h.a.SetExperimentGroup("slackified_checkbox", "")
		frames(s, v, 2)
		if r := v.checkRect(gtx, 0); r.Dx() != 13 || r.Dy() != 13 || r.Min.Y != 2 {
			t.Errorf("the browser's checkbox at %v", r)
		}
		s.shot("checkbox-native-tab-"+suffix, frames(s, v, 5))
		// a check still toggles through canvases.edit either way
		var item *blk
		for _, b := range v.blocks {
			if b.b.Kind == canvas.Check && !b.b.Checked {
				item = b
				break
			}
		}
		if item == nil {
			t.Fatal("no unchecked item")
		}
		n := len(fs.CanvasEdits())
		v.edit.toggleCheck(v, item)
		waitFor(t, s, v, "the tick's save", func() bool { return len(fs.CanvasEdits()) > n })
		if md := editMarkdown(t, fs.CanvasEdits()[n]); !strings.HasPrefix(md, "- [x] ") {
			t.Errorf("ticked %q", md)
		}
	}
}

const (
	readCanvas    = "F0CANVREAD1" // the viewer can only read it
	commentCanvas = "F0CANVCMNT1" // the viewer can comment
	askedCanvas   = "F0CANVASKD1" // read only, access already requested
)

func addAccessCanvases(fs *fakeslack.Server) {
	doc := canvas.Doc{Blocks: []canvas.Block{
		{ID: "temp:C:ACC00001", Kind: canvas.Heading1, Spans: txtSpans("Team handbook")},
		{ID: "temp:C:ACC00002", Kind: canvas.Paragraph, Spans: txtSpans("How we work.")},
	}}
	fs.AddCanvas(fakeslack.FakeCanvas{ID: readCanvas, Title: "Team handbook", Doc: doc, ViewerAccess: "read"})
	fs.AddCanvas(fakeslack.FakeCanvas{ID: commentCanvas, Title: "Team handbook", Doc: doc, ViewerAccess: "comment"})
	fs.AddCanvas(fakeslack.FakeCanvas{ID: askedCanvas, Title: "Team handbook", Doc: doc, ViewerAccess: "read", AccessRequested: true})
}

// QuipAccessIndicator: "View only" / "Comment only" (canvas_comment_only_mode)
// and its request popover.
func TestRenderAccessIndicator(t *testing.T) {
	h, fs := newEnv(t, false)
	addAccessCanvases(fs)
	sz := image.Pt(1038, 717)
	open := func(id string, m Mode) (*View, *shooter) {
		v := New(h, id, m, Actions{Close: func() {}, FullView: func() {}, SideView: func() {}})
		s := newShooter(t, sz)
		settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil })
		frames(s, v, 5)
		return v, s
	}

	// an editable canvas has none
	ed, _ := open(fakeslack.CanvasShared, Tab)
	if ed.showsAccess(ed.Doc()) {
		t.Error("an editable canvas shows the access indicator")
	}

	// read only: View only, Request Edit Access and (under the experiment)
	// Request Comment Access
	v, s := open(readCanvas, Tab)
	d := v.Doc()
	if !v.showsAccess(d) || v.accessLabel(d.Info) != "View only" {
		t.Fatalf("read only: shows %v, label %q", v.showsAccess(d), v.accessLabel(d.Info))
	}
	title, _, buttons := v.accessCopy(d.Info)
	if title != "You only have permission to view." || strings.Join(buttons, ",") != "Request Edit Access,Request Comment Access" {
		t.Errorf("read only, on: %q %v", title, buttons)
	}
	s.shot("access-view-only-tab-light", frames(s, v, 3))
	v.access.open = true
	s.shot("access-view-only-popover-tab-light", frames(s, v, 3))
	v.requestAccess("IndicatorRequestCommentAccessButton", "comment_upgrade")
	settle(t, s, v, "files.requestPermission", func() bool { return v.access.status == askSent })
	asks := fs.AccessRequests()
	if len(asks) != 1 || asks[0].Get("file_id") != readCanvas || asks[0].Get("request_type") != "comment_upgrade" ||
		asks[0].Get("reason") != "IndicatorRequestCommentAccessButton" {
		t.Errorf("requests %v", asks)
	}
	if title, _, buttons := v.accessCopy(d.Info); title != "Request sent" || len(buttons) != 0 {
		t.Errorf("after the request: %q %v", title, buttons)
	}
	h.a.SetExperimentGroup("canvas_comment_only_mode", "off")
	v.access.status = askNone
	if _, _, buttons := v.accessCopy(d.Info); strings.Join(buttons, ",") != "Request Edit Access" {
		t.Errorf("read only, off: %v", buttons)
	}
	h.a.ClearExperimentGroup("canvas_comment_only_mode")

	// comment access: Comment only under the experiment, View only without
	c, cs := open(commentCanvas, Side)
	cd := c.Doc()
	if c.accessLabel(cd.Info) != "Comment only" {
		t.Errorf("comment access, on: %q", c.accessLabel(cd.Info))
	}
	if title, _, buttons := c.accessCopy(cd.Info); title != "You only have permission to comment." || strings.Join(buttons, ",") != "Request Edit Access" {
		t.Errorf("comment access, on: %q %v", title, buttons)
	}
	cs.shot("access-comment-only-side-light", frames(cs, c, 3))
	h.a.SetExperimentGroup("canvas_comment_only_mode", "off")
	frames(cs, c, 2)
	if c.accessLabel(cd.Info) != "View only" {
		t.Errorf("comment access, off: %q", c.accessLabel(cd.Info))
	}
	if title, _, _ := c.accessCopy(cd.Info); title != "You only have permission to view." {
		t.Errorf("comment access, off: %q", title)
	}
	h.a.ClearExperimentGroup("canvas_comment_only_mode")

	// asked before: Remind The Owner
	a, as := open(askedCanvas, Full)
	as.shot("access-asked-full-light", frames(as, a, 3))
	if title, _, buttons := a.accessCopy(a.Doc().Info); title != "You’ve already asked for access" || strings.Join(buttons, ",") != "Remind The Owner" {
		t.Errorf("asked before: %q %v", title, buttons)
	}
}

// pickHost is the window as the inspect tool sees it, for the canvas on
// its own.
type pickHost struct{ th *theme.Theme }

func (h pickHost) Theme() *theme.Theme { return h.th }
func (h pickHost) Describer() func(*inspect.Report, *inspect.Redactor) {
	return func(*inspect.Report, *inspect.Redactor) {}
}
func (h pickHost) ConvKind(string) string    { return "" }
func (h pickHost) Regions() []inspect.Region { return nil }
func (h pickHost) Toast(string)              {}
func (h pickHost) Post(func())               {}
func (h pickHost) Invalidate()               {}
func (h pickHost) ConfigDir() string         { return "" }
func (h pickHost) Frozen(bool)               {}

// Karim's "i cant select the canvas title": the inspect picker reaches
// the title inside the canvas document, Quip's title section
// (div.section[data-section-style=48] > div.content), outlined as the
// column-wide title line, and not the header-image band above it. Both
// title draws: the document's opening heading (the kitchen sink) and the
// file's title over a document without one (the DM canvas).
func testInspectPicksCanvasTitle(t *testing.T) {
	for _, c := range []struct {
		id      string
		heading bool
	}{{fakeslack.CanvasChannel, true}, {fakeslack.CanvasDM, false}} {
		t.Run(c.id, func(t *testing.T) { inspectPicksTitle(t, c.id, c.heading) })
	}
}

func inspectPicksTitle(t *testing.T, id string, heading bool) {
	h, _ := newEnv(t, false)
	v := New(h, id, Tab, Actions{}) // no view bar: the document starts at the top
	sz := image.Pt(1100, 700)
	var r input.Router
	ops := new(op.Ops)
	tool := inspect.New(pickHost{th: h.th}, key.Filter{Name: "D", Required: key.ModShortcut | key.ModAlt | key.ModShift})
	gtxNow := func() layout.Context {
		return layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(sz), Now: time.Now(), Source: r.Source()}
	}
	frame := func() {
		ops.Reset()
		gtx := gtxNow()
		g := tool.Begin(gtx)
		v.Layout(g)
		tool.End(gtx)
		r.Frame(ops)
	}
	deadline := time.Now().Add(20 * time.Second)
	for v.Doc() == nil {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the canvas")
		}
		frame()
		time.Sleep(10 * time.Millisecond)
	}
	for i := 0; i < 5; i++ {
		frame()
	}
	if titleSection(v.blocks) != heading {
		t.Fatalf("the fixture canvas opens with a title heading: %v, want %v", titleSection(v.blocks), heading)
	}

	// The record: the section, the content inside it, the column wide
	// and the title line tall, at the title's place.
	var f slackc.InspectFrame
	ops.Reset()
	gtx := gtxNow()
	slackc.InspectBegin(&f, r.Source())
	v.Layout(gtx)
	slackc.InspectEnd()
	r.Frame(ops)
	x0, cw := v.column(gtx, sz.X)
	sec, cnt := -1, -1
	for i := range f.Nodes {
		n := &f.Nodes[i]
		if n.Kind != slackc.InspectElement {
			continue
		}
		switch {
		case slices.Equal(n.Classes(), []string{"section"}) && slices.Equal(n.Attrs(), []string{"data-section-style", "48"}):
			sec = i
		case slices.Equal(n.Classes(), []string{"content"}) && sec >= 0 && n.Parent == sec:
			cnt = i
		}
	}
	if sec < 0 || cnt < 0 {
		t.Fatalf("no div.section[data-section-style=48] > div.content recorded (section %d, content %d)", sec, cnt)
	}
	for _, i := range []int{sec, cnt} {
		n := &f.Nodes[i]
		if n.Tag() != "div" || !n.Sized() || n.Size.X != cw || n.Size.Y < gtx.Dp(titleLine) {
			t.Errorf("%s %v sized %v (has an area: %v), want %d wide, at least %d tall", n.Tag(), n.Classes(), n.Size, n.Sized(), cw, gtx.Dp(titleLine))
		}
	}
	th := f.Nodes[sec].Size.Y

	// The picker: down the title's first characters.
	tool.Toggle()
	frame()
	frame()
	if !tool.Active() {
		t.Fatal("no inspect session")
	}
	top := gtx.Dp(docTop)
	x := x0 + 4
	var seen []string
	picked := false
	for y := top - 30; y < top+th; y += 2 {
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(x), float32(y))})
		frame()
		label, rect, ok := tool.Hovered()
		if ok && (len(seen) == 0 || seen[len(seen)-1] != label) {
			seen = append(seen, label)
		}
		title := ok && label == "div.content"
		switch {
		case y < top && title:
			t.Errorf("the header-image band (y %d) picks the title, outlined %v", y, rect)
		case y >= top+1 && y < top+th-1 && !title:
			t.Errorf("the title at %d,%d doesn't pick div.content: %q (%v)", x, y, label, ok)
		case title:
			picked = true
			if want := image.Rect(x0, top, x0+cw, top+th); rect != want {
				t.Errorf("the title outlined %v, want %v", rect, want)
			}
		}
	}
	if !picked {
		t.Errorf("the canvas title never picked; outlined: %q", seen)
	}
}

// A read-only repro against a real account (CLACK_LIVE_CANVAS=1, creds in
// CLACK_LIVE_CREDS, the channel in CLACK_LIVE_CHANNEL): the channel's
// canvas through Clack's own fetch (files.info + the url_private export via
// slack.DownloadCanvasHTML), parsed, laid out, rendered through a headless
// GPU with CLACK_LIVE_GPU=1, and swept with the pointer (clicks included).
// The export stays in memory; only element, tag and span kinds are logged.
// Never sends files.open (live is pre-set); readOnly refuses every method
// but four reads, so an edit can't leave the machine. It found alpha.24's
// crash (crash_test.go has the synthetic regression test).

func testLiveChannelCanvas(t *testing.T) {
	if os.Getenv("CLACK_LIVE_CANVAS") != "1" {
		t.Skip("CLACK_LIVE_CANVAS not set")
	}
	b, err := os.ReadFile(os.Getenv("CLACK_LIVE_CREDS"))
	if err != nil {
		t.Fatal(err)
	}
	var cr slack.Creds
	if err := json.Unmarshal(b, &cr); err != nil {
		t.Fatal(err)
	}
	cl := slack.New(cr)
	cl.HTTP.Transport = readOnly{cl.HTTP.Transport}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var ci struct {
		Channel struct {
			Properties struct {
				Canvas struct {
					FileID string `json:"file_id"`
				} `json:"canvas"`
				Tabs []struct {
					Type string `json:"type"`
					Data struct {
						FileID string `json:"file_id"`
					} `json:"data"`
				} `json:"tabs"`
			} `json:"properties"`
		} `json:"channel"`
	}
	if err := cl.Call(ctx, "conversations.info", url.Values{"channel": {os.Getenv("CLACK_LIVE_CHANNEL")}}, &ci); err != nil {
		t.Fatal(err)
	}
	var ids []string
	if id := ci.Channel.Properties.Canvas.FileID; id != "" {
		ids = append(ids, id)
	}
	for _, tb := range ci.Channel.Properties.Tabs {
		t.Logf("tab type=%s file=%s", tb.Type, tb.Data.FileID)
		if tb.Data.FileID != "" && tb.Type == "canvas" {
			ids = append(ids, tb.Data.FileID)
		}
	}
	if len(ids) == 0 {
		t.Fatal("no canvas")
	}
	a := core.New(cl, store.New(t.TempDir()))
	// A read-only repro: a Full view would load Quip's model (load-data,
	// on by default since alpha.164), a canvas method this test never sends.
	a.SetQuipEdit(false)
	var el struct {
		Emoji map[string]string `json:"emoji"`
	}
	if err := cl.Call(ctx, "emoji.list", nil, &el); err != nil {
		t.Fatal(err)
	}
	a.S.SetEmojiList(el.Emoji)
	t.Logf("emoji: %d", len(el.Emoji))
	for _, id := range dedupe(ids) {
		d, err := a.Canvas(ctx, id)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if src, err := cl.DownloadCanvasHTML(ctx, d.Info.URL, canvas.MaxHTML); err == nil { // in memory; structure only
			if root, err := html.Parse(strings.NewReader(src)); err == nil {
				var walk func(n *html.Node, depth int)
				walk = func(n *html.Node, depth int) {
					if n.Type == html.ElementNode && depth <= 6 {
						var attrs []string
						for _, at := range n.Attr {
							if at.Key == "class" || at.Key == "data-section-style" {
								attrs = append(attrs, at.Key+"="+at.Val)
							} else {
								attrs = append(attrs, at.Key)
							}
						}
						t.Logf("  %*s<%s %s>", depth*2, "", n.Data, strings.Join(attrs, " "))
					}
					for c := n.FirstChild; c != nil; c = c.NextSibling {
						walk(c, depth+1)
					}
				}
				walk(root, 0)
			}
		}
		a.EnsureUsers(ctx, append([]string{d.Info.Creator}, d.Info.Editors...))
		t.Logf("%s: title spans=%s blocks=%d editable=%v", id, spanKinds(d.Info.TitleSpans), len(d.Doc.Blocks), d.Info.Editable)
		d.Doc.Walk(func(b *canvas.Block) bool {
			t.Logf("  block kind=%d level=%d spans=%s kids=%d cols=%d rows=%d", b.Kind, b.Level, spanKinds(b.Spans), len(b.Children), len(b.Columns), len(b.Rows))
			return true
		})
		for _, dark := range []bool{true, false} {
			for _, mode := range []Mode{Tab, Side, Full} {
				h := &testHost{a: a, th: theme.New(dark)}
				h.img = imgcache.New(func(ctx context.Context, u string) ([]byte, error) {
					b, _, err := a.Fetch(ctx, u)
					return b, err
				}, "", nil)
				v := New(h, id, mode, Actions{})
				v.live.Store(true) // no files.open
				v.doc, v.gen = d, 1

				var win *headless.Window
				if os.Getenv("CLACK_LIVE_GPU") == "1" { // run the ops through the GPU renderer (never read back)
					w, err := pixeltest.NewWindow(900, 700)
					if err != nil {
						t.Fatal(err)
					}
					win = w
					defer w.Release()
				}
				router := new(input.Router)
				step := 0
				frames := func(what string, n int) {
					for i := 0; i < n; i++ {
						func() {
							defer func() {
								if r := recover(); r != nil {
									t.Fatalf("panic (%s dark=%v mode=%d frame %d): %v\n%s", what, dark, mode, i, r, debug.Stack())
								}
							}()
							ops := new(op.Ops)
							gtx := gtxFor(ops, image.Pt(900, 700))
							gtx.Source = router.Source()
							v.Layout(gtx)
							router.Frame(ops)
							// sweep the pointer over the header and the first blocks; click now and then
							pt := f32.Pt(float32(30+(step*37)%700), float32(20+(step*53)%260))
							step++
							router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt})
							if step%9 == 0 {
								router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt},
									pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt})
							}
							if win != nil {
								if err := win.Frame(ops); err != nil {
									t.Fatalf("gpu frame: %v", err)
								}
							}
						}()
						time.Sleep(25 * time.Millisecond)
					}
				}
				frames("view", 160)
				for i, b := range v.blocks {
					t.Logf("  laid out block %d kind=%d rv=%v edOK=%v", i, b.b.Kind, b.rv != nil, b.edOK)
					if !b.edOK {
						continue
					}
					func() {
						defer func() {
							if r := recover(); r != nil {
								t.Fatalf("panic starting the editor on block %d: %v\n%s", i, r, debug.Stack())
							}
						}()
						v.edit.start(v, b)
					}()
					frames("editor", 20)
					v.edit.discard(v)
					frames("after editor", 5)
				}
				if d.Info.Editable {
					v.startRename()
					frames("rename", 20)
					v.edit.renaming, v.edit.renameOn = false, false
				}
				frames("again", 10)
				if v.crashed != nil {
					t.Fatalf("a panic was recovered (dark=%v mode=%d): %v", dark, mode, v.crashed)
				}
				u, uok := a.User(d.Info.Creator)
				t.Logf("  creator known=%v avatar=%v viewers=%d", uok, u.Avatar != "", len(a.CanvasViewers(id)))
			}
		}
	}
}

func dedupe(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range s {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func spanKinds(sp []richtext.Span) string {
	var k []string
	for _, s := range sp {
		e := fmt.Sprintf("%d", s.Kind)
		if s.URL != "" {
			e += "+url"
			if strings.HasSuffix(strings.SplitN(s.URL, "?", 2)[0], ".gif") {
				e += "(gif)"
			}
		}
		if s.Style != 0 {
			e += fmt.Sprintf("/st%d", s.Style)
		}
		k = append(k, e)
	}
	return "[" + strings.Join(k, " ") + "]"
}

// readOnly lets only the reads this test makes leave the machine.
type readOnly struct{ rt http.RoundTripper }

func (r readOnly) RoundTrip(req *http.Request) (*http.Response, error) {
	ok := req.Method == http.MethodGet && !strings.Contains(req.URL.Path, "/api/")
	for _, m := range []string{"conversations.info", "files.info", "emoji.list", "users.info"} {
		if strings.HasSuffix(req.URL.Path, "/api/"+m) {
			ok = true
		}
	}
	if strings.HasPrefix(req.URL.Host, "edgeapi.") && strings.HasSuffix(req.URL.Path, "/users/info") {
		ok = true // the edge cache's users/info read (a POST)
	}
	if !ok {
		return nil, fmt.Errorf("live test: refused %s %s", req.Method, req.URL.Path)
	}
	return r.rt.RoundTrip(req)
}
