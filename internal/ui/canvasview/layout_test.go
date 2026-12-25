package canvasview

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/canvas"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/quip"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func TestCanvasLayout(t *testing.T) {
	t.Run("ShortCanvasClickUnderThenOnTitle", testShortCanvasClickUnderThenOnTitle)
	t.Run("TitleSectionDrawnOnce", testTitleSectionDrawnOnce)
	t.Run("LayoutPanicRecovered", testLayoutPanicRecovered)
	t.Run("CanvasLinkID", testCanvasLinkID)
}

// Quip's default content and the header's Add cover (docs/CANVASES.md),
// on synthetic canvases: the new canvas (an empty title, Quip's default
// line), the starter (a heading, the default line, a paragraph) and the
// one with headings.

// defaultLinePos is a point on headEmpty's default line: 20px under the
// 34px title, which sits 100px down.
func defaultLinePos(r *pointerRig) (x, y float32) {
	gtx := gtxFor(new(op.Ops), r.sz)
	x0, _ := r.v.column(gtx, r.sz.X)
	return float32(x0 + 40), float32(docTop + titleLine + 20 + bodyLine/2)
}

// A click on the new canvas's default line opens it empty, caret at 0,
// under Slack's placeholder: "Time to document your genius!" is never
// text you can select (Section.hideDefaultContent). Leaving it empty
// sends nothing and keeps the default line; typing replaces it with an
// ordinary section.
func TestDefaultLineOpensEmpty(t *testing.T) {
	// saving through edit-document (the default): leaving it empty sends
	// nothing either way
	_, qfs, qr := headRig(t, false, headEmpty)
	defaultLineLeftEmpty(t, qfs, qr)

	_, fs, r := headRigQuipOff(t, false, headEmpty) // checks the canvases.edit replace
	v := r.v
	defaultLineLeftEmpty(t, fs, r)

	v.edit.start(v, v.blocks[1])
	r.frame()
	s := v.edit.cur
	if s == nil || !s.def || s.ed.Doc().Len() != 0 {
		t.Fatal("the default line didn't open again, emptied")
	}
	s.ed.InsertText("Plan for Monday")
	r.frame()
	if !v.edit.finish(v) {
		t.Fatal("save refused")
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(fs.CanvasEdits()) == 0 && time.Now().Before(deadline) {
		r.frame()
		time.Sleep(10 * time.Millisecond)
	}
	ch := lastChange(t, fs)
	if ch["operation"] != "replace" || ch["section_id"] != "temp:C:HEAD00011" {
		t.Errorf("change %v, want a replace of the default line", ch)
	}
	if md := ch["document_content"].(map[string]any)["markdown"]; md != "Plan for Monday" {
		t.Errorf("markdown %q", md)
	}
	if b := findBlk(v, func(b *canvas.Block) bool { return b.ID == "temp:C:HEAD00011" }); b == nil || b.b.Default || b.b.Text() != "Plan for Monday" {
		t.Error("the default line wasn't replaced by an ordinary section")
	}
}

// defaultLineLeftEmpty clicks the new canvas's default line, checks it
// opens empty under the placeholder, and leaves it empty: nothing is sent
// (canvases.edit nor edit-document) and it keeps its default content.
func defaultLineLeftEmpty(t *testing.T, fs *fakeslack.Server, r *pointerRig) {
	t.Helper()
	v := r.v
	def := v.blocks[1]
	if !def.b.Default || v.placeholderRow() != def {
		t.Fatalf("the default line isn't the placeholder row (default %v)", def.b.Default)
	}
	r.click(defaultLinePos(r))
	s := v.edit.cur
	if s == nil || s.target != def || !s.def {
		t.Fatalf("the click didn't open the default line (session %+v)", s)
	}
	if n := s.ed.Doc().Len(); n != 0 {
		t.Fatalf("the editor holds %d runes (%q), want none", n, string(s.ed.Doc().Runes))
	}
	s.ed.SetSelection(0, 40)
	if a, b := s.ed.Selection(); a != 0 || b != 0 {
		t.Errorf("selection %d-%d in the emptied line, want nothing to select", a, b)
	}
	if v.placeholderRow() != def {
		t.Error("the placeholder left the focused, empty line")
	}
	if !v.edit.finish(v) || len(fs.CanvasEdits()) != 0 || fs.CallCount("canvas/edit-document") != 0 {
		t.Fatalf("leaving the empty default line sent %d canvases.edit and %d edit-document calls", len(fs.CanvasEdits()), fs.CallCount("canvas/edit-document"))
	}
	if !v.blocks[1].b.Default {
		t.Error("the default line lost its default content")
	}
}

// Typed over, the new canvas's default line can't save through
// edit-document yet (Quip's default content, quipRefuses): finishing it
// says so and keeps the text, and Escape then discards it, as the toast
// says, instead of refusing again. The block closes showing what is
// saved, and nothing is sent.
func TestDefaultLineTypedOverEscapeDiscards(t *testing.T) {
	h, fs, r := headRig(t, false, headEmpty)
	v := r.v
	deadline := time.Now().Add(20 * time.Second)
	loaded := false
	for !loaded {
		if time.Now().After(deadline) {
			t.Fatal("the canvas's model didn't load")
		}
		v.h.Core().CanvasModel(headEmpty, func(d *quip.Doc) { loaded = d != nil })
		r.frame()
		time.Sleep(10 * time.Millisecond)
	}
	r.frame()
	r.click(defaultLinePos(r))
	s := v.edit.cur
	if s == nil || !s.def {
		t.Fatalf("the click didn't open the default line (session %+v)", s)
	}
	s.ed.InsertText("Plan for Monday")
	r.frame()
	if v.edit.finish(v) || v.edit.cur == nil {
		t.Fatal("the typed-over default line saved (or closed)")
	}
	h.mu.Lock()
	toasts := append([]string(nil), h.toasts...)
	h.mu.Unlock()
	want := cantEdit + ". Remove it, or press Escape again to discard your changes"
	if len(toasts) != 1 || toasts[0] != want {
		t.Errorf("toasts %q, want [%q]", toasts, want)
	}
	if !v.edit.escape(v) || v.edit.cur != nil {
		t.Fatal("Escape after the refusal didn't close the block")
	}
	r.frame()
	h.mu.Lock()
	n := len(h.toasts)
	h.mu.Unlock()
	if n != 1 {
		t.Errorf("Escape refused again: %d toasts", n)
	}
	if b := v.blocks[1]; !b.b.Default || b.b.Text() == "Plan for Monday" {
		t.Errorf("the block shows %q (default %v), want what's saved: the default line", b.b.Text(), b.b.Default)
	}
	time.Sleep(200 * time.Millisecond)
	if c := fs.CallCount("canvas/edit-document"); c != 0 || len(fs.CanvasEdits()) != 0 {
		t.Errorf("%d edit-document and %d canvases.edit calls, want none", c, len(fs.CanvasEdits()))
	}
}

// In a canvas with other text the default line is drawn empty; opened,
// its saved default content is the editor's hint (the secondary overlay,
// slashShortcutCommandsNuxEnabled), not text.
func TestDefaultLineHintInCanvasWithText(t *testing.T) {
	h, fs := newEnv(t, false)
	addLookCanvases(fs)
	v := New(h, lookStarter, Tab, Actions{})
	s := newShooter(t, image.Pt(900, 700))
	settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil && v.shown != nil })
	frames(s, v, 3)
	if v.placeholderRow() != nil {
		t.Fatal("a canvas with text has the empty-canvas placeholder")
	}
	v.edit.start(v, v.blocks[1])
	frames(s, v, 3)
	cur := v.edit.cur
	if cur == nil || !cur.def || cur.defText != "Time to document your genius!" || cur.ed.Doc().Len() != 0 {
		t.Fatalf("session %+v", cur)
	}
}

// Hovering the band above the title, or the title itself, fades in Add
// cover; leaving fades it out; a key pressed over the title hides it
// until the pointer moves. The click says Clack can't save a cover and
// sends nothing. Viewers who can't edit get no button.
func TestAddCoverHover(t *testing.T) {
	for _, dark := range []bool{false, true} {
		h, fs, r := headRig(t, dark, headCanvas)
		v := r.v
		c := &v.cover
		settleCover := func() {
			for i := 0; i < 30; i++ {
				r.frame()
				time.Sleep(15 * time.Millisecond)
			}
		}
		r.queue(mouse(pointer.Move, 450, 50))
		settleCover()
		if !c.inBand || !c.shown {
			t.Fatalf("hovering the header band: inBand %v shown %v", c.inBand, c.shown)
		}
		if o, moving := c.opacity(time.Now()); o != 1 || moving {
			t.Errorf("opacity %v (moving %v) after the fade", o, moving)
		}
		if c.rect.Empty() || c.rect.Max.Y != coverStrip || c.rect.Min.X < 90 {
			t.Errorf("button at %v, want bottom-aligned at 80px on the text column", c.rect)
		}
		sh := newShooter(t, r.sz)
		sh.shot("cover-hover-"+mode(dark), frames(sh, v, 2))

		r.queue(mouse(pointer.Move, 450, 450))
		settleCover()
		if c.shown {
			t.Error("Add cover still shown with the pointer on the body")
		}
		ty := float32(docTop + 10)
		r.queue(mouse(pointer.Move, 450, ty))
		settleCover()
		if !c.inTitle || !c.shown {
			t.Errorf("hovering the title: inTitle %v shown %v", c.inTitle, c.shown)
		}
		c.typed()
		settleCover()
		if c.shown {
			t.Error("Add cover shown after a key over the title")
		}
		r.queue(mouse(pointer.Move, 452, ty))
		settleCover()
		if !c.shown {
			t.Error("Add cover didn't come back when the pointer moved")
		}

		p := c.rect.Min.Add(c.rect.Size().Div(2))
		r.click(float32(p.X), float32(p.Y))
		h.mu.Lock()
		got := strings.Join(h.toasts, "|")
		h.mu.Unlock()
		if !strings.Contains(got, cantCover) || len(fs.CanvasEdits()) != 0 || fs.CallCount("canvas/edit-document") != 0 {
			t.Errorf("click: toasts %q, %d canvases.edit and %d edit-document calls", got, len(fs.CanvasEdits()), fs.CallCount("canvas/edit-document"))
		}
	}

	// a viewer who can't edit
	h, fs := newEnv(t, false)
	fs.AddCanvas(fakeslack.FakeCanvas{ID: "F0CANVREAD1", Title: "Read only", ViewerAccess: "read", Doc: canvas.Doc{Blocks: []canvas.Block{
		{ID: "temp:C:READ00001", Kind: canvas.Heading1, Spans: txt("Read only")}}}})
	v := New(h, "F0CANVREAD1", Tab, Actions{})
	r := &pointerRig{t: t, v: v, sz: image.Pt(900, 700)}
	deadline := time.Now().Add(20 * time.Second)
	for v.Doc() == nil || v.shown == nil {
		if time.Now().After(deadline) {
			t.Fatal("canvas didn't load")
		}
		r.frame()
		time.Sleep(10 * time.Millisecond)
	}
	r.queue(mouse(pointer.Move, 450, 50))
	r.frame()
	if !v.cover.rect.Empty() || v.cover.shown {
		t.Error("Add cover for a viewer who can't edit")
	}
}

// alpha.24's crash (Karim, macOS: "I opened the clack testing canvas and
// stuff crashed") and the boundary that keeps a canvas panic inside the
// canvas. The fixture is made by hand with the structure of #clack's
// channel canvas: a title with an animated custom emoji, the same text as
// its opening H1, and one line of Quip's new-document default content.

const partyCatURL = "https://emoji.example/party-cat/0123456789abcdef.gif"

const shortCanvasHTML = `<div class="quip-canvas-content">` +
	`<h1 id="temp:C:CLT1h1">Testing things <control id="temp:C:CLT1e1" data-remapped="true"><img src='https://slack-imgs.com/?c=1&o1=gu&url=emoji/party-cat' alt="party-cat" data-is-slack style='width: 30px; height: 30px'></control></h1>` +
	`<p id="temp:C:CLT1p1" class="default-content line">Time to document your genius!</p></div>`

// animatedGIF is a 3-frame 64px GIF (the custom emoji).
func animatedGIF(t *testing.T) []byte {
	t.Helper()
	pal := color.Palette{color.Transparent, color.NRGBA{R: 0xe0, G: 0x1e, B: 0x5a, A: 0xff}, color.NRGBA{R: 0x36, G: 0xc5, B: 0xf0, A: 0xff}}
	g := &gif.GIF{}
	for i := 0; i < 3; i++ {
		im := image.NewPaletted(image.Rect(0, 0, 64, 64), pal)
		for y := 8 * i; y < 64; y++ {
			for x := 0; x < 64; x++ {
				im.SetColorIndex(x, y, uint8(1+(x/8+i)%2))
			}
		}
		g.Image = append(g.Image, im)
		g.Delay = append(g.Delay, 4)
		g.Disposal = append(g.Disposal, gif.DisposalBackground)
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// shortCanvas is the fixture as core.Canvas returns it (the emoji
// resolved to the workspace's animated image, title_blocks spans).
func shortCanvas(t *testing.T) *core.CanvasDoc {
	t.Helper()
	doc, err := canvas.Parse(shortCanvasHTML)
	if err != nil || len(doc.Blocks) != 2 || doc.Blocks[0].Kind != canvas.Heading1 {
		t.Fatalf("fixture: %v %+v", err, doc.Blocks)
	}
	doc.Walk(func(b *canvas.Block) bool {
		for i := range b.Spans {
			if b.Spans[i].Kind == richtext.Emoji {
				b.Spans[i].URL = partyCatURL
			}
		}
		return true
	})
	return &core.CanvasDoc{Doc: doc, Files: map[string]core.CanvasFile{}, At: time.Now(), Info: core.CanvasInfo{
		ID: "F0CLACKT001", Title: "Testing things :party-cat:", Creator: "U0FAKE00001", Editable: true, Updated: time.Now().Add(-18 * time.Hour).Unix(),
		TitleSpans: []richtext.Span{{Kind: richtext.Text, Text: "Testing things "}, {Kind: richtext.Emoji, ID: "party-cat", URL: partyCatURL}, {Kind: richtext.Text, Text: " "}},
	}}
}

type pointerRig struct {
	t      *testing.T
	v      *View
	router input.Router
	sz     image.Point
}

func (r *pointerRig) frame() {
	r.t.Helper()
	ops := new(op.Ops)
	gtx := gtxFor(ops, r.sz)
	gtx.Source = r.router.Source()
	r.v.Layout(gtx)
	r.router.Frame(ops)
}

func (r *pointerRig) click(x, y float32) {
	r.t.Helper()
	pt := f32.Pt(x, y)
	r.router.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt},
	)
	r.frame()
	r.frame()
}

// The crash: on a short canvas a click under the text starts a new block
// (an empty row appended to the blocks); a click on the title heading's
// line, beside its text, opens the heading instead, which first ends that
// empty session and so drops the row. That ran inside the list's layout,
// after layoutDoc had counted the rows, so the list read v.blocks past its
// end (index out of range in its row func; the deferred Pops then
// panicked with "stack push and pop must not cross macro boundary" and
// the app died).
func testShortCanvasClickUnderThenOnTitle(t *testing.T) {
	h, _ := newEnv(t, true)
	gifData := animatedGIF(t)
	h.img = imgcache.New(func(ctx context.Context, u string) ([]byte, error) {
		if strings.HasPrefix(u, "https://emoji.example/") {
			return gifData, nil
		}
		b, _, err := h.a.Fetch(ctx, u)
		return b, err
	}, "", nil)
	v := New(h, "F0CLACKT001", Tab, Actions{})
	v.live.Store(true) // no files.open for the hand-made canvas
	v.doc, v.gen = shortCanvas(t), 1
	r := &pointerRig{t: t, v: v, sz: image.Pt(900, 700)}
	for i := 0; i < 20; i++ { // the emoji decodes and animates
		r.frame()
		time.Sleep(10 * time.Millisecond)
	}
	if !animatedAny(h.img) {
		t.Error("the title's custom emoji isn't animating")
	}
	if len(v.blocks) != 2 {
		t.Fatalf("%d blocks", len(v.blocks))
	}
	// Quip's isEventBelowLastSection: a click under the unedited default
	// line focuses it, emptied (no new block)
	r.click(450, 330)
	if s := v.edit.cur; s == nil || s.target != v.blocks[1] || !s.def || len(v.blocks) != 2 {
		t.Fatalf("the click under the default line: blocks %d, session %+v", len(v.blocks), s)
	}
	v.edit.discard(v)
	r.frame()
	// the crash's path: a last line with text, where a click under it
	// starts a new block
	v.blocks[1].b.Default = false
	r.frame()
	for round, title := range []f32.Point{{X: 700, Y: 118}, {X: 600, Y: 110}} { // the title's line, under the 100px header band
		r.click(450, 330) // under the text: a new block
		if v.edit.cur == nil || v.edit.cur.place == nil || len(v.blocks) != 3 {
			t.Fatalf("round %d: the click under the text didn't start a new block (blocks %d, session %+v)", round, len(v.blocks), v.edit.cur)
		}
		r.click(title.X, title.Y) // the title's line: the empty new block goes away
		for i := 0; i < 3; i++ {
			r.frame()
		}
		if v.crashed != nil {
			t.Fatalf("round %d: the canvas crashed: %v", round, v.crashed)
		}
		if len(v.blocks) != 2 || v.edit.cur != nil && v.edit.cur.place != nil {
			t.Fatalf("round %d: %d blocks, session %+v after the click on the title; want 2, no new block", round, len(v.blocks), v.edit.cur)
		}
		v.edit.discard(v)
	}
}

func animatedAny(c *imgcache.Cache) bool {
	for _, px := range []int{20, 22, 26, 32, 34, 40, 44, 52, 64} {
		if c.Animated(partyCatURL, px) {
			return true
		}
	}
	return false
}

// The title is drawn once: the canvas's opening heading is its title
// section (Quip's extractTitleMetadata), not a block under a separate
// title.
func testTitleSectionDrawnOnce(t *testing.T) {
	h, _ := newEnv(t, false)
	v := New(h, "F0CLACKT001", Tab, Actions{})
	v.live.Store(true)
	v.doc, v.gen = shortCanvas(t), 1
	r := &pointerRig{t: t, v: v, sz: image.Pt(900, 700)}
	r.frame()
	if !titleSection(v.blocks) {
		t.Fatal("the opening H1 isn't the title section")
	}
	if v.title != nil {
		t.Error("the file title was laid out as well as the title section")
	}
	// a canvas that opens with a paragraph keeps the file's title
	d := shortCanvas(t)
	d.Doc.Blocks = d.Doc.Blocks[1:]
	v2 := New(h, "F0CLACKT002", Tab, Actions{})
	v2.live.Store(true)
	v2.doc, v2.gen = d, 1
	(&pointerRig{t: t, v: v2, sz: image.Pt(900, 700)}).frame()
	if titleSection(v2.blocks) || v2.title == nil {
		t.Error("a canvas without an opening heading lost its title")
	}
	// a blank H1 is still the title section (Quip's isTitleSection; its
	// TitleSectionOverlay shows "Your canvas title"); a blank H2 isn't
	if !titleSection([]*blk{{b: &canvas.Block{Kind: canvas.Heading1, Spans: []richtext.Span{{Kind: richtext.Text, Text: "  "}}}}}) {
		t.Error("a blank opening H1 isn't the title section")
	}
	if titleSection([]*blk{{b: &canvas.Block{Kind: canvas.Heading2, Spans: []richtext.Span{{Kind: richtext.Text, Text: "  "}}}}}) {
		t.Error("a blank H2 counted as the title")
	}
}

// Any panic in a canvas's layout stays in the canvas: the frame's ops are
// rolled back (the caller's own pushes and macros pop cleanly), the panic
// and its stack are logged, the canvas shows its error state, and Try
// again reloads it.
func testLayoutPanicRecovered(t *testing.T) {
	h, _ := newEnv(t, false)
	v := New(h, fakeslack.CanvasChannel, Full, Actions{})
	s := newShooter(t, image.Pt(900, 700))
	settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil })
	s.frame(func(gtx layout.Context) { v.Layout(gtx) })
	if len(v.blocks) < 3 {
		t.Fatal("no blocks")
	}
	v.blocks = append(v.blocks[:1:1], &blk{}, v.blocks[1]) // a block with no content: nil dereference in layoutBlock

	var logBuf syncBuffer
	prev := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(prev)

	ops := new(op.Ops)
	gtx := gtxFor(ops, image.Pt(900, 700))
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("a canvas panic escaped View.Layout: %v", r)
			}
		}()
		// the caller's own state: a transform, a clip and a macro around the view
		outer := op.Offset(image.Pt(10, 20)).Push(ops)
		m := op.Record(ops)
		v.Layout(gtx)
		call := m.Stop()
		outer.Pop()
		call.Add(ops)
	}()
	if v.crashed == nil {
		t.Fatal("no error state after the panic")
	}
	out := logBuf.String()
	if !strings.Contains(out, "panic drawing canvas "+fakeslack.CanvasChannel) || !strings.Contains(out, "layoutBlock") {
		t.Errorf("log lacks the panic and its stack:\n%s", out)
	}
	if strings.Contains(out, "Launch plan") {
		t.Error("the log quotes the canvas")
	}
	// the error state draws on its own, frame after frame
	for i := 0; i < 3; i++ {
		s.frame(func(gtx layout.Context) { v.Layout(gtx) })
	}
	// Try again: reloaded and laid out afresh
	v.retry.Click()
	s.frame(func(gtx layout.Context) { v.Layout(gtx) })
	if v.crashed != nil {
		t.Fatal("Try again didn't leave the error state")
	}
	deadline := time.Now().Add(20 * time.Second)
	for !(v.Doc() != nil && len(v.blocks) > 3) {
		if time.Now().After(deadline) {
			v.mu.Lock()
			t.Fatalf("not reloaded: doc %v err %v loading %v gen %d blocks %d crashed %v", v.doc != nil, v.err, v.loading, v.gen, len(v.blocks), v.crashed)
		}
		s.frame(func(gtx layout.Context) { v.Layout(gtx) })
		time.Sleep(10 * time.Millisecond)
	}
	if v.crashed != nil {
		t.Fatalf("crashed again: %v", v.crashed)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// The header's title draws an emoji the emoji map learned after the
// canvas loaded (richtext.TitleBlocks keeps it for the view to resolve as
// it draws, as Slack's QuipTitleParsedId reads the emoji store on every
// render). Synthetic canvas.
func TestHeaderTitleEmojiLate(t *testing.T) {
	h, fs := newEnv(t, false)
	const id, name = "F0HDREMJ01", "late-header-fixture"
	fs.AddCanvas(fakeslack.FakeCanvas{ID: id, Title: "Header plan :" + name + ":",
		TitleBlocks: []any{map[string]any{"type": "rich_text", "elements": []any{map[string]any{"type": "rich_text_section",
			"elements": []any{map[string]any{"type": "text", "text": "Header plan "}, map[string]any{"type": "emoji", "name": name}}}}}},
		Doc: canvas.Doc{Blocks: []canvas.Block{{ID: "temp:C:HDRE000001", Kind: canvas.Paragraph,
			Spans: []richtext.Span{{Kind: richtext.Text, Text: "A synthetic body."}}}}}})
	v := New(h, id, Side, Actions{})
	s := newShooter(t, image.Pt(520, 400))
	settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil && v.shown != nil })
	emoji := func() *richtext.Span {
		d := v.Doc()
		for i := range d.Info.TitleSpans {
			if sp := &d.Info.TitleSpans[i]; sp.Kind == richtext.Emoji && sp.ID == name {
				return sp
			}
		}
		return nil
	}
	if sp := emoji(); sp == nil || sp.URL != "" {
		t.Fatalf("precondition: the title's emoji is %+v, want an Emoji span without an image", sp)
	}
	url := fs.URL + "img/64x64/" + fakeslack.TeamID + "/" + name + "/00000000000000f1.png"
	h.a.S.CustomEmoji.Put(name, url)
	settle(t, s, v, "the header's emoji as its image", func() bool { sp := emoji(); return sp != nil && sp.URL == url })
}

// A body paragraph's and a callout's emoji get their images too.
func TestBodyEmojiLate(t *testing.T) {
	h, fs := newEnv(t, false)
	const id, name = "F0BODYEMJ1", "late-body-fixture"
	fs.AddCanvas(fakeslack.FakeCanvas{ID: id, Title: "Body plan", Doc: canvas.Doc{Blocks: []canvas.Block{
		{ID: "temp:C:BODYE00001", Kind: canvas.Paragraph, Spans: []richtext.Span{{Kind: richtext.Text, Text: "go "}, {Kind: richtext.Emoji, ID: name}}}}}})
	v := New(h, id, Side, Actions{})
	s := newShooter(t, image.Pt(520, 400))
	settle(t, s, v, "the canvas", func() bool { return v.shown != nil && len(v.blocks) > 0 && v.blocks[0].rv != nil })
	url := fs.URL + "img/64x64/" + fakeslack.TeamID + "/" + name + "/00000000000000f1.png"
	h.a.S.CustomEmoji.Put(name, url)
	settle(t, s, v, "the paragraph's emoji as its image", func() bool {
		for _, b := range v.blocks {
			if b.rv == nil {
				continue
			}
			for _, rb := range b.rv.Doc().Blocks {
				for _, sp := range rb.Spans {
					if sp.Kind == richtext.Emoji && sp.URL == url {
						return true
					}
				}
			}
		}
		return false
	})
}

// Clicks on block text, quotes, the title placeholder, tables, the
// side panel / full view headers and the insertion toolbar's inserts
// (docs/CANVASES.md). Synthetic canvases only, added to the fake server.

const (
	headCanvas  = "F0CANVHEAD1" // a title, headings, a list, a two-paragraph quote, a table
	headEmpty   = "F0CANVHEAD2" // a new canvas: an empty title section and an empty line
	headWide    = "F0CANVHEAD3" // a table whose stored column widths overflow the page
	headH2Text  = "Heading two"
	headQuote1  = "First quoted line"
	headQuote2  = "Second quoted line"
	headH2ID    = "temp:C:HEAD00002"
	headQ1ID    = "temp:C:HEAD00005"
	headQ2ID    = "temp:C:HEAD00006"
	headBodyTxt = "Body text under the heading."
)

func txt(s string) []richtext.Span { return []richtext.Span{{Kind: richtext.Text, Text: s}} }

func cells(rows ...[]string) [][]canvas.Cell {
	var out [][]canvas.Cell
	for _, r := range rows {
		var row []canvas.Cell
		for _, c := range r {
			row = append(row, canvas.Cell{Blocks: []canvas.Block{{Kind: canvas.Paragraph, Spans: txt(c)}}})
		}
		out = append(out, row)
	}
	return out
}

func addHeadCanvases(fs *fakeslack.Server) {
	now := time.Now().Unix()
	fs.AddCanvas(fakeslack.FakeCanvas{ID: headCanvas, Title: "Plan", Created: now - 3*86400, Updated: now - 5*60, Doc: canvas.Doc{Blocks: []canvas.Block{
		{ID: "temp:C:HEAD00001", Kind: canvas.Heading1, Spans: txt("Plan")},
		{ID: headH2ID, Kind: canvas.Heading2, Spans: txt(headH2Text)},
		{ID: "temp:C:HEAD00003", Kind: canvas.Paragraph, Spans: txt(headBodyTxt)},
		{ID: "temp:C:HEAD00004", Kind: canvas.Bullet, Spans: txt("A list item")},
		{Kind: canvas.Quote, Children: []canvas.Block{
			{ID: headQ1ID, Kind: canvas.Paragraph, Spans: txt(headQuote1)},
			{ID: headQ2ID, Kind: canvas.Paragraph, Spans: txt(headQuote2)},
		}},
		{ID: "temp:C:HEAD00007", Kind: canvas.Check, Spans: txt("Something to do")},
		{ID: "temp:C:HEAD00008", Kind: canvas.Table, Header: true, Rows: cells(
			[]string{"Name", "Role"}, []string{"Ada", "Lead"}, []string{"Grace", "A longer cell that wraps onto a second line in its column"})},
		{ID: "temp:C:HEAD00009", Kind: canvas.Paragraph, Spans: txt("The end.")},
	}}})
	fs.AddCanvas(fakeslack.FakeCanvas{ID: headEmpty, Title: "Untitled", Doc: canvas.Doc{Blocks: []canvas.Block{
		{ID: "temp:C:HEAD00010", Kind: canvas.Heading1},
		{ID: "temp:C:HEAD00011", Kind: canvas.Paragraph, Spans: txt("Time to document your genius!"), Default: true},
	}}})
	fs.AddCanvas(fakeslack.FakeCanvas{ID: headWide, Title: "Wide", Doc: canvas.Doc{Blocks: []canvas.Block{
		{ID: "temp:C:HEAD00012", Kind: canvas.Heading1, Spans: txt("Wide")},
		{ID: "temp:C:HEAD00013", Kind: canvas.Table, Header: true, ColWidths: []int{260, 260, 260, 260},
			Rows: cells([]string{"Q1", "Q2", "Q3", "Q4"}, []string{"Plan", "Build", "Ship", "Rest"})},
	}}})
}

// headRig is the pointer rig on a fake canvas in the channel tab (900 x
// 700: the 710px column starts 96px in, the title 100px down).
func headRig(t *testing.T, dark bool, id string) (*testHost, *fakeslack.Server, *pointerRig) {
	t.Helper()
	h, fs := newEnv(t, dark)
	return headRigOn(t, h, fs, id)
}

// headRigQuipOff is headRig with saving through edit-document off
// (quipOff), for a test of the canvases.edit calls.
func headRigQuipOff(t *testing.T, dark bool, id string) (*testHost, *fakeslack.Server, *pointerRig) {
	t.Helper()
	h, fs := newEnv(t, dark)
	quipOff(h)
	return headRigOn(t, h, fs, id)
}

func headRigOn(t *testing.T, h *testHost, fs *fakeslack.Server, id string) (*testHost, *fakeslack.Server, *pointerRig) {
	t.Helper()
	addHeadCanvases(fs)
	v := New(h, id, Tab, Actions{})
	r := &pointerRig{t: t, v: v, sz: image.Pt(900, 700)}
	deadline := time.Now().Add(20 * time.Second)
	for v.Doc() == nil || v.shown == nil {
		if time.Now().After(deadline) {
			t.Fatal("canvas didn't load")
		}
		r.frame()
		time.Sleep(10 * time.Millisecond)
	}
	r.frame()
	return h, fs, r
}

func (r *pointerRig) queue(evs ...pointer.Event) {
	for _, e := range evs {
		r.router.Queue(e)
	}
	r.frame()
}

func mouse(k pointer.Kind, x, y float32) pointer.Event {
	e := pointer.Event{Kind: k, Source: pointer.Mouse, Position: f32.Pt(x, y)}
	if k == pointer.Press || k == pointer.Drag {
		e.Buttons = pointer.ButtonPrimary
	}
	if k == pointer.Drag { // the router makes a Move with a button held a Drag
		e.Kind = pointer.Move
	}
	return e
}

// h2Pos is a point on the H2's text just after its first n runes: the
// H2 sits 24px (its margin, over the title's 20px) under the 34px title.
func h2Pos(r *pointerRig, n int) (x, y float32) {
	th := r.v.h.Theme()
	gtx := gtxFor(new(op.Ops), r.sz)
	w := th.Measure(gtx, h2Size, theme.Black, headH2Text[:n])
	return float32(96 + w), float32(docTop + titleLine + 24 + h2Line/2)
}

// A click on a heading's text (not beside it) opens it with the caret
// where the click landed; a drag selects from there; a double click
// selects the word. The read view keeps no selection behind.
func TestEditClickHeadingText(t *testing.T) {
	_, _, r := headRig(t, false, headCanvas)
	v := r.v
	x, y := h2Pos(r, 4) // "Head|ing two"
	r.click(x, y)
	s := v.edit.cur
	if s == nil || s.target == nil || s.target.b.ID != headH2ID {
		t.Fatalf("a click on the heading's text didn't open it (session %+v)", s)
	}
	if a, b := s.ed.Selection(); a != 4 || b != 4 {
		t.Errorf("caret at %d-%d, want 4 (where the click landed)", a, b)
	}
	if s.target.rv != nil && s.target.rv.HasSelection() {
		t.Error("the read view kept a selection")
	}
	v.edit.discard(v)
	r.frame()

	// drag from "He|" to past the end: the selection runs to the end
	x0, _ := h2Pos(r, 2)
	r.queue(mouse(pointer.Move, x0, y), mouse(pointer.Press, x0, y))
	for _, dx := range []float32{40, 120, 400} {
		r.queue(mouse(pointer.Drag, x0+dx, y))
	}
	r.queue(mouse(pointer.Release, x0+400, y))
	r.frame()
	s = v.edit.cur
	if s == nil || s.target == nil || s.target.b.ID != headH2ID {
		t.Fatal("the drag didn't open the heading")
	}
	if a, b := s.ed.Selection(); a != 2 || b != len(headH2Text) {
		t.Errorf("drag selected %d-%d, want 2-%d", a, b, len(headH2Text))
	}
	v.edit.discard(v)
	r.frame()

	// a double click on "two" selects it
	x2, _ := h2Pos(r, len("Heading t"))
	r.click(x2, y)
	r.click(x2, y)
	s = v.edit.cur
	if s == nil {
		t.Fatal("no session after the double click")
	}
	if a, b := s.ed.Selection(); min(a, b) != len("Heading ") || max(a, b) != len(headH2Text) {
		t.Errorf("double click selected %d-%d, want the word %q", a, b, "two")
	}
}

// A click on a quote's second paragraph, a list item's text and the
// body text each open that block; saving a quote's paragraph keeps it in
// the quote ("> …", one Quip section of style 16).
func TestEditClickQuoteAndListText(t *testing.T) {
	_, fs, r := headRigQuipOff(t, false, headCanvas) // checks the canvases.edit markdown
	v := r.v
	var q *blk
	for _, b := range v.blocks {
		if b.b.Kind == canvas.Quote {
			q = b
		}
	}
	if q == nil || len(q.kids) != 2 || q.kids[1].parent != q {
		t.Fatal("no two-paragraph quote")
	}
	v.edit.start(v, q.kids[1])
	r.frame()
	s := v.edit.cur
	if s == nil || !s.quoted {
		t.Fatal("the quote's paragraph didn't open as a quoted session")
	}
	s.ed.SetSelection(s.ed.Doc().Len(), s.ed.Doc().Len())
	s.ed.InsertText(" again")
	r.frame()
	if !v.edit.finish(v) {
		t.Fatal("save refused")
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(fs.CanvasEdits()) == 0 && time.Now().Before(deadline) {
		r.frame()
		time.Sleep(10 * time.Millisecond)
	}
	var cs []map[string]any
	es := fs.CanvasEdits()
	if len(es) != 1 || json.Unmarshal([]byte(es[0].Get("changes")), &cs) != nil || len(cs) != 1 {
		t.Fatalf("edits %v", es)
	}
	if md := cs[0]["document_content"].(map[string]any)["markdown"]; md != "> "+headQuote2+" again" || cs[0]["section_id"] != headQ2ID {
		t.Errorf("quote change %v", cs[0])
	}
	if len(q.kids) != 2 || q.kids[1].b.Text() != headQuote2+" again" || q.kids[1].parent != q {
		t.Error("the quote's paragraph wasn't replaced in place")
	}
	inQuote := func() (applied, nested bool) {
		fc, _ := fs.Canvas(headCanvas)
		if b := fc.Doc.Find(headQ2ID); b == nil || b.Text() != headQuote2+" again" {
			return false, false
		}
		for _, top := range fc.Doc.Blocks {
			if top.Kind == canvas.Quote && len(top.Children) == 2 && top.Children[1].ID == headQ2ID && top.Children[1].Kind == canvas.Paragraph {
				return true, false
			}
		}
		return true, true
	}
	for {
		applied, nested := inQuote()
		if nested {
			t.Fatal("the fake nested the quote instead of replacing its paragraph")
		}
		if applied {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the fake didn't apply the quote edit")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Slack draws one bar per quote paragraph (each is its own section):
// 3px padding above and below each paragraph, 12px between them, the
// bar 4px in from each paragraph's top and bottom.
func TestRenderQuoteBars(t *testing.T) {
	h, _ := newEnv(t, false)
	v := New(h, "F0QUOTE0001", Tab, Actions{})
	q := &blk{b: &canvas.Block{Kind: canvas.Quote}}
	for _, s := range []string{"one", "two"} {
		k := &blk{b: &canvas.Block{Kind: canvas.Paragraph, Spans: txt(s)}, parent: q}
		doc, _ := v.richDoc(nil, k.b)
		k.rv = richview.New(doc, richview.Options{})
		q.kids = append(q.kids, k)
	}
	v.styles.sync(h.th, h)
	ops := new(op.Ops)
	gtx := gtxFor(ops, image.Pt(700, 400))
	gtx.Constraints = layout.Constraints{Max: image.Pt(700, 400)}
	if got, want := v.layoutQuote(gtx, q, 700), 2*(bodyLine+6)+12; got != want {
		t.Errorf("quote height %d, want %d (two sections, 12px apart)", got, want)
	}
}

// An empty title section shows Slack's "Your canvas title" to editors,
// and the empty line under it the placeholder picked by file id.
func TestRenderTitlePlaceholder(t *testing.T) {
	for _, dark := range []bool{false, true} {
		h, fs := newEnv(t, dark)
		addHeadCanvases(fs)
		v := New(h, headEmpty, Tab, Actions{})
		s := newShooter(t, image.Pt(1038, 717))
		settle(t, s, v, "the empty canvas", func() bool { return v.Doc() != nil && v.shown != nil })
		ops := frames(s, v, 20)
		if !titleSection(v.blocks) || !emptyTitle(v.blocks[0]) {
			t.Fatal("the empty H1 isn't the title section")
		}
		if v.tphView == nil || !strings.Contains(v.tphView.Doc().Blocks[0].Spans[0].Text, titlePlaceholder) {
			t.Error("no title placeholder drawn")
		}
		if v.placeholderRow() != v.blocks[1] {
			t.Error("no text placeholder on the empty line")
		}
		s.shot("headings-title-placeholder-"+mode(dark), ops)
		// editing the empty title keeps the placeholder in the editor
		v.edit.start(v, v.blocks[0])
		frames(s, v, 3)
		if v.edit.cur == nil {
			t.Fatal("the empty title didn't open")
		}
		v.edit.discard(v)
	}
}

func mode(dark bool) string {
	if dark {
		return "dark"
	}
	return "light"
}

// Tables are drawn like Slack's canvas tables: even columns filling the
// column, 1px collapsed borders, 46px rows, a tinted header row; stored
// widths wider than the page scroll sideways.
func TestRenderTables(t *testing.T) {
	for _, dark := range []bool{false, true} {
		h, fs := newEnv(t, dark)
		addHeadCanvases(fs)
		v := New(h, headCanvas, Full, Actions{Share: func(string) {}, SideView: func() {}})
		s := newShooter(t, image.Pt(1200, 900))
		settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil && v.shown != nil })
		var tb *blk
		for _, b := range v.blocks {
			if b.b.Kind == canvas.Table {
				tb = b
			}
		}
		if tb == nil || len(tb.cells) != 3 || len(tb.cells[0]) != 2 {
			t.Fatal("table cells not built")
		}
		for _, row := range tb.cells {
			for _, c := range row {
				for _, k := range c.kids {
					if !k.inCell {
						t.Error("a table cell's block is editable")
					}
				}
			}
		}
		if sp := tb.cells[0][0].kids[0].b.Spans; len(sp) == 0 || sp[0].Style&richtext.Bold == 0 {
			t.Error("the header row isn't bold")
		}
		gtx := gtxFor(new(op.Ops), image.Pt(800, 600))
		ws := colWidths(gtx, tb.b, 2, 800)
		if ws[0]+ws[1] != 799 || ws[0] != 399 {
			t.Errorf("column widths %v, want the column split evenly", ws)
		}
		v.list.Position.First = 6 // scroll the table into view
		s.shot("headings-table-full-"+mode(dark), frames(s, v, 20))

		w := New(h, headWide, Tab, Actions{})
		ws2 := newShooter(t, image.Pt(900, 500))
		settle(t, ws2, w, "the wide table", func() bool { return w.Doc() != nil && w.shown != nil })
		ws2.shot("headings-table-wide-"+mode(dark), frames(ws2, w, 20))
		var wt *blk
		for _, b := range w.blocks {
			if b.b.Kind == canvas.Table {
				wt = b
			}
		}
		if wt == nil {
			t.Fatal("no wide table")
		}
		wt.tscr.x = 1 << 20 // scrolled all the way: clamped to the overflow
		frames(ws2, w, 2)
		if want := 4*260 + 1 - 710; wt.tscr.x != want {
			t.Errorf("wide table scroll %d, want %d", wt.tscr.x, want)
		}
		ws2.shot("headings-table-wide-scrolled-"+mode(dark), frames(ws2, w, 2))
	}
}

// The side panel and full view headers are Slack's canvas flexpane
// header: the title in 18px Black, Edited … / the facepile / Share / More
// actions in the full view, More actions and close in the side panel.
func TestRenderHeaders(t *testing.T) {
	for _, dark := range []bool{false, true} {
		h, fs := newEnv(t, dark)
		addHeadCanvases(fs)
		for _, m := range []struct {
			mode Mode
			name string
			sz   image.Point
		}{{Side, "side", image.Pt(480, 717)}, {Full, "full", image.Pt(1200, 800)}} {
			v := New(h, headCanvas, m.mode, Actions{Close: func() {}, FullView: func() {}, SideView: func() {}, Share: func(string) {}})
			s := newShooter(t, m.sz)
			settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil && v.shown != nil })
			s.shot("headings-header-"+m.name+"-"+mode(dark), frames(s, v, 20))
			_, hasShare := v.btns["bar.share"]
			_, hasSide := v.btns["bar.side"]
			_, hasClose := v.btns["bar.close"]
			if hasShare != (m.mode == Full) || hasSide || hasClose != (m.mode == Side) {
				t.Errorf("%s header buttons: share %v side %v close %v", m.name, hasShare, hasSide, hasClose)
			}
		}
	}
	for _, c := range []struct {
		d    time.Duration
		want string
	}{{10 * time.Second, "just now"}, {5 * time.Minute, "5 min ago"}, {time.Hour, "1 hour ago"}, {50 * time.Hour, "2 days ago"}} {
		if got := editedAgo(time.Now().Add(-c.d)); got != c.want {
			t.Errorf("editedAgo(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

// The toolbar's inserts go through canvases.edit: Insert table is Quip's
// new 3×2 table, Insert > Image uploads the picked file and places it by
// permalink, Insert file embeds a file; layouts stays disabled.
func TestEditInserts(t *testing.T) {
	h, fs := newEnv(t, false)
	quipOff(h) // the inserts' canvases.edit calls
	addHeadCanvases(fs)
	v := New(h, headCanvas, Full, Actions{})
	s := newShooter(t, image.Pt(1100, 900))
	settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil && v.shown != nil })
	e := v.edit
	if !e.insEnabled("table") || !e.insEnabled("file") || e.insEnabled("layouts") {
		t.Error("insertion toolbar: table and file should work, layouts stay disabled")
	}
	edits := func() int { return len(fs.CanvasEdits()) }

	// Insert table after the body paragraph being edited
	body := findBlk(v, func(b *canvas.Block) bool { return b.Text() == headBodyTxt })
	e.start(v, body)
	frames(s, v, 2)
	e.insertTable(v)
	settle(t, s, v, "the table insert", func() bool { return edits() == 1 })
	c := lastChange(t, fs)
	if c["operation"] != "insert_after" || c["section_id"] != body.b.ID {
		t.Errorf("table change %v", c)
	}
	settle(t, s, v, "the fake's table", func() bool {
		fc, _ := fs.Canvas(headCanvas)
		for i, b := range fc.Doc.Blocks {
			if b.ID == body.b.ID && i+1 < len(fc.Doc.Blocks) {
				n := fc.Doc.Blocks[i+1]
				return n.Kind == canvas.Table && !n.Header && len(n.Rows) == 3 && len(n.Rows[0]) == 2
			}
		}
		return false
	})

	// Insert > Image: a PNG the "chooser" returns
	var pngb bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 64, 40))
	for i := range img.Pix {
		img.Pix[i] = 0xc0
	}
	img.Set(3, 3, color.NRGBA{R: 0xff, A: 0xff})
	_ = png.Encode(&pngb, img)
	old := chooseFile
	t.Cleanup(func() { chooseFile = old })
	chooseFile = func(ctx context.Context) (string, []byte, error) { return "chart.png", pngb.Bytes(), nil }
	e.insertUpload(v, true)
	settle(t, s, v, "the image insert", func() bool { return edits() == 2 })
	md, _ := lastChange(t, fs)["document_content"].(map[string]any)["markdown"].(string)
	if !strings.HasPrefix(md, "![chart.png](") || !strings.Contains(md, "/files/") {
		t.Errorf("image markdown %q", md)
	}
	settle(t, s, v, "the image in the view", func() bool {
		b := findBlk(v, func(b *canvas.Block) bool { return b.Kind == canvas.Image && b.FileID != "" })
		return b != nil && b.rv != nil
	})

	// Insert file: a PDF embeds as a file
	chooseFile = func(ctx context.Context) (string, []byte, error) {
		return "notes.pdf", []byte("%PDF-1.4 synthetic"), nil
	}
	e.insertUpload(v, false)
	settle(t, s, v, "the file insert", func() bool { return edits() == 3 })
	if md, _ := lastChange(t, fs)["document_content"].(map[string]any)["markdown"].(string); !strings.HasPrefix(md, "![](") {
		t.Errorf("file markdown %q", md)
	}
	settle(t, s, v, "the file in the view", func() bool {
		return findBlk(v, func(b *canvas.Block) bool { return b.Kind == canvas.File && b.FileID != "" }) != nil
	})
	s.shot("headings-inserts", frames(s, v, 20))

	// Insert > Profile: a new line with the mention picker open
	e.insertProfile(v)
	frames(s, v, 3)
	if e.cur == nil || e.cur.place == nil || e.cur.ed.Doc().LineText(0) != "@" {
		t.Error("Profile didn't start a mention on a new line")
	}
	e.discard(v)
	_ = h
}

// Slack's canvas look (docs/CANVASES.md, "How it looks"): synthetic
// canvases only, added to the fake server by hand.

const (
	lookStarter = "F0CANVLOOK1" // a heading, Quip's default line, one paragraph
	lookEmpty   = "F0CANVLOOK2" // a new canvas: its title and the default line
)

func addLookCanvases(fs *fakeslack.Server) {
	txt := func(s string) []richtext.Span { return []richtext.Span{{Kind: richtext.Text, Text: s}} }
	def := canvas.Block{ID: "temp:C:LOOK00002", Kind: canvas.Paragraph, Spans: txt("Time to document your genius!"), Default: true}
	fs.AddCanvas(fakeslack.FakeCanvas{ID: lookStarter, Title: "Release notes", Doc: canvas.Doc{Blocks: []canvas.Block{
		{ID: "temp:C:LOOK00001", Kind: canvas.Heading1, Spans: append(txt("Release notes "), richtext.Span{Kind: richtext.Emoji, ID: "rocket", Text: "🚀"})},
		def,
		{ID: "temp:C:LOOK00003", Kind: canvas.Paragraph, Spans: txt("First draft of the notes.")},
	}}})
	def.ID = "temp:C:LOOK00005"
	fs.AddCanvas(fakeslack.FakeCanvas{ID: lookEmpty, Title: "Untitled", Doc: canvas.Doc{Blocks: []canvas.Block{
		{ID: "temp:C:LOOK00004", Kind: canvas.Heading1, Spans: txt("Untitled")},
		def,
	}}})
}

func frames(s *shooter, v *View, n int) *op.Ops {
	var ops *op.Ops
	for i := 0; i < n; i++ {
		ops = s.frame(func(gtx layout.Context) { v.Layout(gtx) })
		time.Sleep(15 * time.Millisecond)
	}
	return ops
}

// The page: the column, the title section, no byline, the default line
// kept but not drawn, the placeholder only on an empty canvas, and the
// bottom toolbar; then the floating bar over a selection.
func TestRenderLook(t *testing.T) {
	for _, dark := range []bool{false, true} {
		suffix := "light"
		if dark {
			suffix = "dark"
		}
		h, fs := newEnv(t, dark)
		addLookCanvases(fs)
		sz := image.Pt(1038, 717) // Slack's channel tab pane in the reference shots

		v := New(h, lookStarter, Tab, Actions{})
		s := newShooter(t, sz)
		settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil })
		s.shot("look-starter-tab-"+suffix, frames(s, v, 30))
		if !titleSection(v.blocks) || len(v.blocks) != 3 || !v.blocks[1].b.Default {
			t.Fatalf("blocks: %d, title %v", len(v.blocks), titleSection(v.blocks))
		}
		if ph := v.placeholder(v.blocks[1:]); ph != "" {
			t.Errorf("placeholder %q on a canvas with text", ph)
		}

		// geometry: an 800px column 96px into a centred 990px wrapper,
		// the title 100px down; 20px under the 34px title the first
		// block (the default line, 22px tall), 4px, the paragraph
		gtx := gtxFor(new(op.Ops), sz)
		if x, cw := v.column(gtx, sz.X); cw != 800 || x != (sz.X-990)/2+96 {
			t.Errorf("column x %d width %d", x, cw)
		}
		if g := gap(gtx, nil, v.blocks[1], true); g != 20 {
			t.Errorf("gap under the title %d", g)
		}
		if g := gap(gtx, v.blocks[1], v.blocks[2], false); g != 4 {
			t.Errorf("paragraph gap %d", g)
		}

		// a new canvas: the placeholder Slack picks from the file id
		e := New(h, lookEmpty, Tab, Actions{})
		settle(t, s, e, "the empty canvas", func() bool { return e.Doc() != nil })
		s.shot("look-empty-tab-"+suffix, frames(s, e, 20))
		if ph := e.placeholder(e.blocks[1:]); ph != placeholderFor(lookEmpty) || ph == "" {
			t.Errorf("placeholder %q", ph)
		}

		// editing: no bar until text is selected, then the floating bar
		v.edit.start(v, v.blocks[2])
		frames(s, v, 5)
		ed := v.edit.cur.ed
		ed.SetSelection(0, len("First draft"))
		s.shot("look-selection-tab-"+suffix, frames(s, v, 10))
		if v.edit.cur == nil {
			t.Fatal("the edit ended")
		}
		v.edit.discard(v)

		// the side panel and full view: the same page under their bars
		for _, m := range []struct {
			mode Mode
			name string
			sz   image.Point
		}{{Side, "side", image.Pt(480, 717)}, {Full, "full", image.Pt(1200, 800)}} {
			mv := New(h, lookStarter, m.mode, Actions{Close: func() {}, FullView: func() {}, SideView: func() {}})
			ms := newShooter(t, m.sz)
			settle(t, ms, mv, "the canvas", func() bool { return mv.Doc() != nil })
			ms.shot("look-starter-"+m.name+"-"+suffix, frames(ms, mv, 30))
		}
	}
}

// Synthetic fixtures only (scraping policy): the canvases come from
// internal/fakeslack, made by hand.

type testHost struct {
	a      *core.App
	th     *theme.Theme
	img    *imgcache.Cache
	mu     sync.Mutex
	routes []string
	toasts []string
}

func (h *testHost) Core() *core.App                               { return h.a }
func (h *testHost) Theme() *theme.Theme                           { return h.th }
func (h *testHost) Images() *imgcache.Cache                       { return h.img }
func (h *testHost) Invalidate()                                   {}
func (h *testHost) OpenProfile(anchor image.Point, userID string) {}
func (h *testHost) OpenLightbox(img richtext.Image, m core.Message) {
}
func (h *testHost) Navigate(r string) { h.mu.Lock(); h.routes = append(h.routes, r); h.mu.Unlock() }
func (h *testHost) Toast(s string)    { h.mu.Lock(); h.toasts = append(h.toasts, s); h.mu.Unlock() }

func newEnv(t *testing.T, dark bool) (*testHost, *fakeslack.Server) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	a := core.New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	h := &testHost{a: a, th: theme.New(dark)}
	h.img = imgcache.New(func(ctx context.Context, u string) ([]byte, error) {
		b, _, err := a.Fetch(ctx, u)
		return b, err
	}, "", nil)
	return h, fs
}

// quipOff turns saving through edit-document off (ui.json's
// "canvas_quip_edit": false, or CLACK_CANVAS_QUIP_EDIT=0; on by default
// since alpha.164), for a test of the canvases.edit path that Clack then
// saves through. Call it before New, so the view doesn't load Quip's model.
func quipOff(h *testHost) { h.a.SetQuipEdit(false) }

func gtxFor(ops *op.Ops, sz image.Point) layout.Context {
	return layout.Context{Ops: ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(sz)}
}

type shooter struct {
	t   *testing.T
	dir string
	win *headless.Window
	sz  image.Point
}

func newShooter(t *testing.T, sz image.Point) *shooter {
	s := &shooter{t: t, dir: os.Getenv("CANVAS_SHOTS_DIR"), sz: sz}
	if s.dir != "" {
		w, err := pixeltest.NewWindow(sz.X, sz.Y)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		s.win = w
		t.Cleanup(w.Release)
	}
	return s
}

func (s *shooter) frame(w func(gtx layout.Context)) *op.Ops {
	ops := new(op.Ops)
	w(gtxFor(ops, s.sz))
	return ops
}

func (s *shooter) shot(name string, ops *op.Ops) {
	if s.win == nil {
		return
	}
	if err := s.win.Frame(ops); err != nil {
		s.t.Fatalf("frame: %v", err)
	}
	img := image.NewRGBA(image.Rectangle{Max: s.sz})
	if err := s.win.Screenshot(img); err != nil {
		s.t.Fatalf("screenshot: %v", err)
	}
	f, err := os.Create(filepath.Join(s.dir, name+".png"))
	if err != nil {
		s.t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		s.t.Fatal(err)
	}
}

// settle draws frames until cond holds.
func settle(t *testing.T, s *shooter, v *View, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		s.frame(func(gtx layout.Context) { v.Layout(gtx) })
		time.Sleep(10 * time.Millisecond)
	}
}

// Every block type of the kitchen-sink canvas lays out, headings are
// sized like Slack's, and the three modes draw.
func TestRenderKitchenSink(t *testing.T) {
	for _, dark := range []bool{false, true} {
		h, _ := newEnv(t, dark)
		suffix := "light"
		if dark {
			suffix = "dark"
		}
		for _, m := range []struct {
			mode Mode
			name string
			sz   image.Point
		}{{Full, "full", image.Pt(1100, 900)}, {Side, "side", image.Pt(560, 900)}, {Tab, "tab", image.Pt(900, 700)}} {
			var canvasOpened string
			act := Actions{Canvas: func(id string) { canvasOpened = id }, FullView: func() {}, SideView: func() {}, Close: func() {}}
			v := New(h, fakeslack.CanvasChannel, m.mode, act)
			s := newShooter(t, m.sz)
			settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil })
			d := v.Doc()
			if d.Info.Title != "Launch plan" {
				t.Fatalf("title %q", d.Info.Title)
			}
			// a few frames for images and emoji to decode
			for i := 0; i < 40; i++ {
				s.frame(func(gtx layout.Context) { v.Layout(gtx) })
				time.Sleep(15 * time.Millisecond)
			}
			if len(v.blocks) != len(d.Doc.Blocks) {
				t.Fatalf("%d blocks laid out for %d", len(v.blocks), len(d.Doc.Blocks))
			}
			s.shot("canvas-"+m.name+"-"+suffix, s.frame(func(gtx layout.Context) { v.Layout(gtx) }))

			// every block draws with a height; headings by size
			heights := map[canvas.Kind]int{}
			ops := new(op.Ops)
			gtx := gtxFor(ops, image.Pt(760, 4000))
			for i, b := range v.blocks {
				g := gtx
				g.Constraints = layout.Constraints{Min: image.Pt(700, 0), Max: image.Pt(700, 4000)}
				dim := v.layoutBlock(g, b, 0)
				if dim.Size.Y <= 0 && b.b.Kind != canvas.Paragraph {
					t.Errorf("block %d (kind %d) has no height", i, b.b.Kind)
				}
				if _, ok := heights[b.b.Kind]; !ok {
					heights[b.b.Kind] = dim.Size.Y
				}
			}
			// Quip's export holds a link card's placeholder only: no block
			// draws it (linkcard.go)
			for i, b := range v.blocks {
				if txt := drawnText(b); strings.HasPrefix(txt, "Link URL") {
					t.Errorf("block %d (kind %d) draws %q", i, b.b.Kind, txt)
				}
			}
			if !(heights[canvas.Heading1] > heights[canvas.Heading2] && heights[canvas.Heading2] > heights[canvas.Heading3]) {
				t.Errorf("heading heights %v", heights)
			}
			if heights[canvas.Table] < 3*bodyLine || heights[canvas.Code] < 3*codeLine {
				t.Errorf("table %d code %d", heights[canvas.Table], heights[canvas.Code])
			}
			// links: another canvas opens natively, messages route
			v.handler.OpenURL("https://fake.slack.com/docs/T0FAKE0001/F0CANVAS002")
			if canvasOpened != "F0CANVAS002" {
				t.Errorf("canvas link opened %q", canvasOpened)
			}
			// (a host without openPermalink: the conversation at the
			// message, a reply's link its thread, never the linked message
			// as a thread's root)
			v.handler.OpenURL("https://fake.slack.com/archives/C0FAKE00003/p1762500000000100")
			h.mu.Lock()
			if len(h.routes) == 0 || h.routes[len(h.routes)-1] != "c/C0FAKE00003/m/1762500000.000100" {
				t.Errorf("routes %v", h.routes)
			}
			h.mu.Unlock()
			v.handler.OpenURL("https://fake.slack.com/archives/C0FAKE00003/p1762500060000200?thread_ts=1762500000.000100&cid=C0FAKE00003")
			h.mu.Lock()
			if len(h.routes) == 0 || h.routes[len(h.routes)-1] != "c/C0FAKE00003/t/1762500000.000100" {
				t.Errorf("a reply's link: routes %v", h.routes)
			}
			h.mu.Unlock()
		}
	}
}

// The whole document in one tall shot (CI artifact for review).
func TestRenderTallShot(t *testing.T) {
	if os.Getenv("CANVAS_SHOTS_DIR") == "" {
		t.Skip("CANVAS_SHOTS_DIR not set")
	}
	for _, dark := range []bool{false, true} {
		h, _ := newEnv(t, dark)
		v := New(h, fakeslack.CanvasChannel, Full, Actions{})
		s := newShooter(t, image.Pt(900, 2600))
		settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil })
		for i := 0; i < 60; i++ {
			s.frame(func(gtx layout.Context) { v.Layout(gtx) })
			time.Sleep(15 * time.Millisecond)
		}
		name := "canvas-tall-light"
		if dark {
			name = "canvas-tall-dark"
		}
		s.shot(name, s.frame(func(gtx layout.Context) { v.Layout(gtx) }))
	}
}

// Live: another user's edit (document_update over the socket) shows up
// without a reload; files.open was sent for the viewer.
func TestLiveUpdate(t *testing.T) {
	h, fs := newEnv(t, false)
	evs, stop := h.a.Subscribe()
	defer stop()
	h.a.SetRealtime(true)
	deadline := time.After(5 * time.Second)
	for up := false; !up; {
		select {
		case ev := <-evs:
			up = ev.Type == "connection" && ev.Connected
		case <-deadline:
			t.Fatal("no socket")
		}
	}
	v := New(h, fakeslack.CanvasChannel, Tab, Actions{})
	s := newShooter(t, image.Pt(900, 700))
	settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil })
	settle(t, s, v, "files.open", func() bool { fc, _ := fs.Canvas(fakeslack.CanvasChannel); return fc.Opened == 1 })
	fs.EditCanvasAsOther(fakeslack.CanvasChannel, "## Added live")
	settle(t, s, v, "the live edit", func() bool {
		d := v.Doc()
		return d != nil && len(d.Doc.Blocks) > 0 && d.Doc.Blocks[len(d.Doc.Blocks)-1].Text() == "Added live"
	})
	settle(t, s, v, "the rebuilt blocks", func() bool {
		return len(v.blocks) > 0 && v.blocks[len(v.blocks)-1].b.Kind == canvas.Heading2
	})
	// someone else opens it: their face joins the header
	fs.ViewCanvasAsOther(fakeslack.CanvasChannel, "U0FAKE00002", true)
	settle(t, s, v, "the viewer facepile", func() bool { return len(h.a.CanvasViewers(fakeslack.CanvasChannel)) == 1 })
	for i := 0; i < 20; i++ {
		s.frame(func(gtx layout.Context) { v.Layout(gtx) })
		time.Sleep(15 * time.Millisecond)
	}
	s.shot("canvas-live-update", s.frame(func(gtx layout.Context) { v.Layout(gtx) }))
	fs.ViewCanvasAsOther(fakeslack.CanvasChannel, "U0FAKE00002", false)
	settle(t, s, v, "the viewer leaving", func() bool { return len(h.a.CanvasViewers(fakeslack.CanvasChannel)) == 0 })
}

func testCanvasLinkID(t *testing.T) {
	for in, want := range map[string]string{
		"https://hackclub.slack.com/docs/T0266FRGM/F0ABCDEF12":     "F0ABCDEF12",
		"https://app.slack.com/docs/T0266FRGM/F0ABCDEF12?x=1":      "F0ABCDEF12",
		"https://hackclub.slack.com/canvas/F0ABCDEF12":             "F0ABCDEF12",
		"https://hackclub.slack.com/archives/C1/p1700000000000100": "",
		"https://evil.example/docs/T1/F0ABCDEF12":                  "",
		"http://hackclub.slack.com/docs/T1/F0ABCDEF12":             "",
		"https://hackclub.slack.com/docs/T1/../F0ABCDEF12":         "",
	} {
		if got := CanvasLinkID(in); got != want {
			t.Errorf("CanvasLinkID(%s) = %q, want %q", in, got, want)
		}
	}
	if ordinal(2, 0) != "2" || ordinal(2, 1) != "b" || ordinal(4, 2) != "iv" || ordinal(27, 1) != "aa" {
		t.Error("ordinal")
	}
	if !strings.Contains(ago(time.Now().Add(-3*time.Hour)), "3 hours") {
		t.Error("ago")
	}
}

// File sections in the canvas header (section_button.go):
// FileSectionDropdownButton before the title in the side panel and the
// full view (not in a channel tab), a click opens its menu, in every
// group: Slack dropped custom_file_sections and kept its on path (the
// 2026-11-21 drift), so the old gate forced off changes nothing. Light and
// dark shots with the canvas in the starred collection
// and in an emoji section (canvas-section-button-*.png).

// sectionLook is the shell's face choice (views.SectionButtonFor).
func sectionLook(h *testHost, id string) (int, string, bool) {
	a := h.a
	if !a.FileSectionsOn() {
		return 0, "", false
	}
	c, in := a.FileCollectionOf(id)
	switch {
	case !in:
		return SectionStar, "", true
	case c.Starred():
		return SectionStarred, "", true
	case c.Emoji != "":
		u, _, _ := a.Emoji(strings.Trim(c.Emoji, ":"))
		return SectionEmoji, u, true
	}
	return SectionIcon, "", true
}

func TestSectionButton(t *testing.T) {
	h, _ := newEnv(t, false)
	a := h.a
	a.SetExperimentGroup("custom_file_sections", "off")
	var menus []image.Rectangle
	act := Actions{Close: func() {}, FullView: func() {},
		SectionButton: func() (int, string, bool) { return sectionLook(h, fakeslack.CanvasShared) },
		SectionMenu:   func(b image.Rectangle) { menus = append(menus, b) },
	}
	v := New(h, fakeslack.CanvasShared, Side, act)
	r := new(input.Router)
	sz := image.Pt(520, 700)
	frame := func() {
		ops := new(op.Ops)
		gtx := layout.Context{Ops: ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(sz), Source: r.Source()}
		v.Layout(gtx)
		r.Frame(ops)
	}
	deadline := time.Now().Add(20 * time.Second)
	for v.Doc() == nil {
		if time.Now().After(deadline) {
			t.Fatal("the canvas didn't load")
		}
		frame()
		time.Sleep(10 * time.Millisecond)
	}
	frame()
	// the button: 18px in (the header's padding), centred in the 49px bar
	btn := f32.Pt(18+14, 24)
	click := func() {
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: btn},
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: btn},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: btn})
		frame()
		frame()
	}
	if !v.sectionButtonShown() {
		t.Fatal("on: no section button")
	}
	click()
	if len(menus) != 1 {
		t.Fatalf("on: %d section menus after the click", len(menus))
	}
	if New(h, fakeslack.CanvasShared, Tab, act).sectionButtonShown() {
		t.Error("a channel tab draws the header's section button")
	}

	ctx := context.Background()
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		hh, fs2 := newEnv(t, dark)
		launch := fs2.AddFileCollection("Launch", ":rocket:")
		if err := hh.a.ForceFetchFileCollections(ctx); err != nil {
			t.Fatal(err)
		}
		sact := act
		sact.SectionButton = func() (int, string, bool) { return sectionLook(hh, fakeslack.CanvasShared) }
		sv := New(hh, fakeslack.CanvasShared, Side, sact)
		s := newShooter(t, image.Pt(520, 240))
		w := func(gtx layout.Context) { sv.Layout(gtx) }
		settle(t, s, sv, "the canvas", func() bool { return sv.Doc() != nil })
		for _, to := range []string{fakeslack.StarredCollectionID, launch} {
			if _, err := hh.a.MoveFileToCollection(ctx, fakeslack.CanvasShared, to); err != nil {
				t.Fatal(err)
			}
			look, _, _ := sact.SectionButton()
			face := map[int]string{SectionStarred: "starred", SectionEmoji: "emoji"}[look]
			if face == "" {
				t.Fatalf("in %s: face %d", to, look)
			}
			for i := 0; i < 6; i++ { // the emoji's image arrives asynchronously
				s.frame(w)
				time.Sleep(30 * time.Millisecond)
			}
			s.shot("canvas-section-button-"+face+"-"+mode, s.frame(w))
		}
	}
}
