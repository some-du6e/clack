package canvasview

import (
	"context"
	"encoding/json"
	"image"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"github.com/some-du6e/clack/internal/canvas"
	"github.com/some-du6e/clack/internal/emoji"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/composer"
)

func TestCanvasEditing(t *testing.T) {
	t.Run("CanvasChecklistEnter", testCanvasChecklistEnter)
	t.Run("CanvasChecklistSplit", testCanvasChecklistSplit)
	t.Run("CanvasBackspaceAtStart", testCanvasBackspaceAtStart)
	t.Run("CanvasShortcutsAndTab", testCanvasShortcutsAndTab)
	t.Run("NotEditableBlockSendsNothing", testNotEditableBlockSendsNothing)
	t.Run("MentionResolvesAndRoundTrips", testMentionResolvesAndRoundTrips)
}

// press sends a bare or shifted key to the open editor's Intercept, where
// Enter and Tab arrive.
func press(t *testing.T, v *View, name key.Name, mods key.Modifiers) {
	t.Helper()
	if v.edit.cur == nil || v.edit.cur.ed.Intercept == nil {
		t.Fatal("no open editor")
	}
	if !v.edit.cur.ed.Intercept(name, mods) {
		t.Fatalf("%v wasn't taken", name)
	}
}

func openAtEnd(t *testing.T, v *View, id string, frame func()) {
	t.Helper()
	v.edit.start(v, findBlk(v, func(b *canvas.Block) bool { return b.ID == id }))
	frame()
	if v.edit.cur == nil {
		t.Fatalf("block %s didn't open", id)
	}
	ed := v.edit.cur.ed
	ed.SetSelection(ed.Doc().Len(), ed.Doc().Len())
}

// Enter in a checklist item opens a new item of its own, with its own
// unticked box; Enter on it while empty ends the list.
func testCanvasChecklistEnter(t *testing.T) {
	h, fs, v, s, frame := quipEnv(t)
	settle(t, s, v, "the canvas's model", func() bool { return h.a.NewCanvasSectionID(quipCanvasID) != "" })
	after := func(id string) *canvas.Block {
		fc, _ := fs.Canvas(quipCanvasID)
		bs := fc.Doc.Blocks
		for i := range bs {
			if bs[i].ID == id && i+1 < len(bs) {
				return &bs[i+1]
			}
		}
		return nil
	}

	openAtEnd(t, v, quipCheckID, frame)
	press(t, v, key.NameReturn, 0)
	n := v.edit.cur
	if n == nil || n.place == nil || n.kind != canvas.Check || n.checked || n.afterID != quipCheckID || n.ed.Doc().Len() != 0 {
		t.Fatalf("after Enter: %+v, want a new empty unticked item", n)
	}
	frame()
	n.ed.InsertText("Another item")
	frame()

	// Enter again saves it and opens the next one
	press(t, v, key.NameReturn, 0)
	settle(t, s, v, "the new item", func() bool {
		b := after(quipCheckID)
		return b != nil && b.Kind == canvas.Check && b.Text() == "Another item" && !b.Checked
	})
	if v.edit.cur == nil || v.edit.cur.place == nil || v.edit.cur.kind != canvas.Check {
		t.Fatalf("no third item: %+v", v.edit.cur)
	}
	frame()
	press(t, v, key.NameReturn, 0) // empty: the list ends
	frame()
	if v.edit.cur != nil {
		t.Errorf("still editing after Enter on an empty item: %+v", v.edit.cur)
	}
	if findBlk(v, func(b *canvas.Block) bool { return b.Kind == canvas.Check && b.Text() == "" }) != nil {
		t.Error("the empty item is still drawn")
	}
}

// Enter in the middle of an item splits it in two; the second opens.
func testCanvasChecklistSplit(t *testing.T) {
	h, fs, v, s, frame := quipEnv(t)
	settle(t, s, v, "the canvas's model", func() bool { return h.a.NewCanvasSectionID(quipCanvasID) != "" })
	openAtEnd(t, v, quipCheckID, frame)
	v.edit.cur.ed.SetSelection(5, 5) // "Order| stickers"
	press(t, v, key.NameReturn, 0)
	if c := v.edit.cur; c == nil || c.target == nil || c.kind != canvas.Check || c.ed.Doc().Len() != len(" stickers") || cursor(c.ed) != 0 {
		t.Fatalf("after a split: %+v", c)
	}
	settle(t, s, v, "the split", func() bool { b := quipBlock(fs, quipCheckID); return b != nil && b.Text() == "Order" })
}

// Backspace at the start of an empty item removes it and puts the caret at
// the end of the block before; a heading becomes a paragraph.
func testCanvasBackspaceAtStart(t *testing.T) {
	h, _, v, s, frame := quipEnv(t)
	settle(t, s, v, "the canvas's model", func() bool { return h.a.NewCanvasSectionID(quipCanvasID) != "" })
	openAtEnd(t, v, quipCheckID, frame)
	press(t, v, key.NameReturn, 0)
	frame()
	if !v.edit.backspace(v) {
		t.Fatal("Backspace on an empty new item wasn't taken")
	}
	if c := v.edit.cur; c == nil || c.id != quipCheckID || cursor(c.ed) != c.ed.Doc().Len() {
		t.Fatalf("after Backspace: %+v", c)
	}
	v.edit.cur.kind = canvas.Heading2
	v.edit.cur.ed.SetSelection(0, 0)
	if !v.edit.backspace(v) || v.edit.cur.kind != canvas.Paragraph {
		t.Errorf("Backspace at a heading's start: kind %v", v.edit.cur.kind)
	}
}

// Markdown typed at a new block's start picks its kind, and Tab and
// Shift+Tab move a list item between levels.
func testCanvasShortcutsAndTab(t *testing.T) {
	_, _, v, _, frame := editEnv(t)
	for _, c := range []struct {
		typed   string
		kind    canvas.Kind
		checked bool
	}{
		{"[] ", canvas.Check, false}, {"[ ] ", canvas.Check, false}, {"[x] ", canvas.Check, true},
		{"# ", canvas.Heading1, false}, {"## ", canvas.Heading2, false}, {"### ", canvas.Heading3, false},
	} {
		v.StartNewBlock()
		frame()
		v.edit.cur.ed.InsertText(c.typed + "x")
		for i := 0; i < 3; i++ {
			frame()
		}
		if got := v.edit.cur; got.kind != c.kind || got.checked != c.checked || got.ed.Doc().LineText(0) != "x" {
			t.Errorf("%q: kind %v checked %v text %q", c.typed, got.kind, got.checked, got.ed.Doc().LineText(0))
		}
		v.edit.discard(v)
	}

	v.StartNewBlock()
	frame()
	v.edit.cur.kind = canvas.Check
	press(t, v, key.NameTab, 0)
	if v.edit.cur.level != 1 {
		t.Errorf("Tab: level %d", v.edit.cur.level)
	}
	press(t, v, key.NameTab, key.ModShift)
	press(t, v, key.NameTab, key.ModShift)
	if v.edit.cur.level != 0 {
		t.Errorf("Shift+Tab: level %d", v.edit.cur.level)
	}
	press(t, v, key.NameReturn, 0) // an empty item: a paragraph
	if v.edit.cur.kind != canvas.Paragraph {
		t.Errorf("Enter on an empty item: kind %v", v.edit.cur.kind)
	}
}

func findBlk(v *View, f func(b *canvas.Block) bool) *blk {
	for _, b := range v.blocks {
		if f(b.b) {
			return b
		}
	}
	return nil
}

func fakeBlock(t *testing.T, fs *fakeslack.Server, id string) *canvas.Block {
	t.Helper()
	fc, _ := fs.Canvas(fakeslack.CanvasChannel)
	return fc.Doc.Find(id)
}

func lastChange(t *testing.T, fs *fakeslack.Server) map[string]any {
	t.Helper()
	es := fs.CanvasEdits()
	if len(es) == 0 {
		t.Fatal("no canvases.edit call")
	}
	var cs []map[string]any
	if err := json.Unmarshal([]byte(es[len(es)-1].Get("changes")), &cs); err != nil || len(cs) != 1 {
		t.Fatalf("changes %s", es[len(es)-1].Get("changes"))
	}
	return cs[0]
}

// Edit a paragraph, type with markdown, tick a checklist item, add list
// items with Enter, insert a channel mention, rename: each is one
// canvases.edit the fake applies, and the view shows the result.
func TestEditRoundTrip(t *testing.T) {
	h, fs, v, s, frame := editEnv(t)
	edits := func() int { return len(fs.CanvasEdits()) }

	// 1. a paragraph: replace its text (bold via the toolbar's style)
	p := findBlk(v, func(b *canvas.Block) bool { return b.ID == "temp:C:KS1p3" }) // the empty line
	if p == nil {
		t.Fatal("no paragraph")
	}
	pid := p.b.ID
	v.edit.start(v, p)
	frame()
	ed := v.edit.cur.ed
	ed.SetSelection(0, ed.Doc().Len())
	ed.InsertText("Plain then ")
	ed.ToggleStyle(composer.Bold)
	ed.InsertText("bold")
	frame()
	s.shot("canvas-editing", s.frame(func(gtx layout.Context) { v.Layout(gtx) }))
	v.edit.finish(v)
	settle(t, s, v, "the paragraph edit", func() bool {
		return edits() == 1 && fakeBlock(t, fs, pid) != nil && fakeBlock(t, fs, pid).Text() == "Plain then bold"
	})
	if c := lastChange(t, fs); c["operation"] != "replace" || c["section_id"] != pid ||
		c["document_content"].(map[string]any)["markdown"] != "Plain then **bold**" {
		t.Errorf("change %v", c)
	}
	if b := findBlk(v, func(b *canvas.Block) bool { return b.ID == pid }); b == nil || b.b.Text() != "Plain then bold" {
		t.Error("view didn't update optimistically")
	}

	// 2. tick a checklist item
	ck := findBlk(v, func(b *canvas.Block) bool { return b.Kind == canvas.Check && !b.Checked })
	cid := ck.b.ID
	v.edit.toggleCheck(v, ck)
	settle(t, s, v, "the tick", func() bool { b := fakeBlock(t, fs, cid); return b != nil && b.Checked })

	// 3. a bullet: Enter adds a second item in the same edit
	bl := findBlk(v, func(b *canvas.Block) bool { return b.Kind == canvas.Bullet && b.Text() == "Back to top" })
	v.edit.start(v, bl)
	frame()
	ed = v.edit.cur.ed
	ed.SetSelection(ed.Doc().Len(), ed.Doc().Len())
	ed.InsertText("\nAnother item")
	frame()
	v.edit.finish(v)
	settle(t, s, v, "the new list item", func() bool { return edits() == 3 })
	if md := lastChange(t, fs)["document_content"].(map[string]any)["markdown"]; md != "- Back to top\n- Another item" {
		t.Errorf("two items: %q", md)
	}
	settle(t, s, v, "the fake's list", func() bool {
		fc, _ := fs.Canvas(fakeslack.CanvasChannel)
		for i, b := range fc.Doc.Blocks {
			if b.Text() == "Back to top" && i+1 < len(fc.Doc.Blocks) && fc.Doc.Blocks[i+1].Kind == canvas.Bullet && fc.Doc.Blocks[i+1].Text() == "Another item" {
				return true
			}
		}
		return false
	})

	// 4. markdown shortcut: a new block typed "## " becomes a heading
	v.StartNewBlock()
	frame()
	v.edit.cur.ed.InsertText("## Next steps")
	for i := 0; i < 3; i++ {
		frame()
	}
	if v.edit.cur.kind != canvas.Heading2 {
		t.Fatalf("shortcut kind %v", v.edit.cur.kind)
	}
	v.edit.finish(v)
	settle(t, s, v, "the heading insert", func() bool { return edits() == 4 })
	if c := lastChange(t, fs); c["operation"] != "insert_after" || c["document_content"].(map[string]any)["markdown"] != "## Next steps" {
		t.Errorf("heading change %v", c)
	}
	settle(t, s, v, "the fake's heading", func() bool {
		fc, _ := fs.Canvas(fakeslack.CanvasChannel)
		b := fc.Doc.Blocks[len(fc.Doc.Blocks)-1]
		return b.Kind == canvas.Heading2 && b.Text() == "Next steps"
	})

	// 5. "[] " makes a checklist; "#chan" picks a channel mention
	v.StartNewBlock()
	frame()
	ed = v.edit.cur.ed
	ed.InsertText("[] Ask ")
	frame()
	if v.edit.cur.kind != canvas.Check {
		t.Fatalf("checklist shortcut kind %v", v.edit.cur.kind)
	}
	snap := h.a.Snapshot()
	var chName, chID string
	for _, c := range snap.Convs {
		if c.Kind == "channel" {
			chName, chID = c.Name, c.ID
			break
		}
	}
	ed.InsertText("#" + chName[:3])
	settle(t, s, v, "channel suggestions", func() bool { return v.edit.pick.active() })
	var pickIt pickItem
	for _, it := range v.edit.pick.items {
		if it.id == chID {
			pickIt = it
		}
	}
	if pickIt.id == "" {
		pickIt = v.edit.pick.items[0]
		chID = pickIt.id
	}
	v.edit.pick.insert(v, v.edit.cur, pickIt)
	frame()
	v.edit.finish(v)
	settle(t, s, v, "the checklist insert", func() bool { return edits() == 5 })
	if md, _ := lastChange(t, fs)["document_content"].(map[string]any)["markdown"].(string); md != "- [ ] Ask ![](#"+chID+")" {
		t.Errorf("checklist + mention markdown %q", md)
	}

	// 6. emptying a block deletes it
	q := findBlk(v, func(b *canvas.Block) bool { return b.Kind == canvas.Heading3 })
	qid := q.b.ID
	v.edit.start(v, q)
	frame()
	ed = v.edit.cur.ed
	ed.SetSelection(0, ed.Doc().Len())
	ed.InsertText("")
	v.edit.finish(v)
	settle(t, s, v, "the delete", func() bool { return edits() == 6 && fakeBlock(t, fs, qid) == nil })

	// 7. rename from the title
	v.startRename()
	frame()
	v.edit.rename.SetText("Renamed plan")
	v.edit.commitRename(v)
	settle(t, s, v, "the rename", func() bool { fc, _ := fs.Canvas(fakeslack.CanvasChannel); return fc.Title == "Renamed plan" })
	if v.Title() != "Renamed plan" {
		t.Errorf("view title %q", v.Title())
	}
	// unchanged text sends nothing
	n := edits()
	v.edit.start(v, findBlk(v, func(b *canvas.Block) bool { return b.ID == pid }))
	frame()
	v.edit.finish(v)
	time.Sleep(100 * time.Millisecond)
	if edits() != n {
		t.Error("an unchanged block was saved")
	}
}

func editEnv(t *testing.T) (*testHost, *fakeslack.Server, *View, *shooter, func()) {
	t.Helper()
	h, fs := newEnv(t, false)
	quipOff(h) // these tests check the canvases.edit calls the switch-off path makes
	v := New(h, fakeslack.CanvasChannel, Full, Actions{})
	s := newShooter(t, image.Pt(1100, 900))
	frame := func() { s.frame(func(gtx layout.Context) { v.Layout(gtx) }) }
	settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil })
	frame()
	if !v.edit.canEdit(v) {
		t.Fatal("fixture canvas not editable")
	}
	return h, fs, v, s, frame
}

// A block holding what canvas markdown can't carry (a mention the export
// names but Clack can't match, underline, highlight) never opens in the
// editor: the click says so, and no canvases.edit goes out.
func testNotEditableBlockSendsNothing(t *testing.T) {
	h, fs, v, s, frame := editEnv(t)
	for _, id := range []string{"temp:C:KS1p7", "temp:C:KS1p1", "temp:C:KS1p6"} {
		b := findBlk(v, func(b *canvas.Block) bool { return b.ID == id })
		if b == nil {
			t.Fatalf("no block %s", id)
		}
		if b.edOK {
			t.Fatalf("%s marked editable", id)
		}
		v.edit.start(v, b)
		frame()
		if v.edit.cur != nil {
			t.Fatalf("%s opened in the editor", id)
		}
	}
	p7 := v.Doc().Doc.Find("temp:C:KS1p7")
	for _, sp := range p7.Spans {
		if sp.Kind == richtext.User && sp.ID != "" {
			t.Errorf("@nobody.anywhere resolved to %s", sp.ID)
		}
	}
	h.mu.Lock()
	n := 0
	for _, m := range h.toasts {
		if strings.HasPrefix(m, cantEdit) {
			n++
		}
	}
	h.mu.Unlock()
	if n != 3 {
		t.Errorf("%d \"can't be edited\" toasts, want 3", n)
	}
	v.edit.finish(v)
	for i := 0; i < 5; i++ {
		frame()
	}
	time.Sleep(200 * time.Millisecond)
	if es := fs.CanvasEdits(); len(es) != 0 {
		t.Fatalf("%d canvases.edit calls, want 0: %v", len(es), es)
	}
	s.shot("canvas-not-editable", s.frame(func(gtx layout.Context) { v.Layout(gtx) }))
	// an edit that adds underline (Ctrl+U) is refused, not saved without it
	e := findBlk(v, func(b *canvas.Block) bool { return b.ID == "temp:C:KS1p3" })
	v.edit.start(v, e)
	frame()
	ed := v.edit.cur.ed
	ed.ToggleStyle(composer.Underline)
	ed.InsertText("under")
	if v.edit.finish(v) || v.edit.cur == nil {
		t.Fatal("underlined text saved")
	}
	v.edit.discard(v)
	time.Sleep(100 * time.Millisecond)
	if len(fs.CanvasEdits()) != 0 {
		t.Fatal("a refused edit was sent")
	}
}

// A mention the export names is matched back to its id from the caches,
// and saves as canvas markdown's ![](@U…) / ![](#C…) (docs.slack.dev,
// "Canvases": "![](@U123ABCDEFG)", "![](#C123ABC456)").
func testMentionResolvesAndRoundTrips(t *testing.T) {
	h, fs, v, s, frame := editEnv(t)
	h.a.EnsureUsers(context.Background(), []string{"U0FAKE00003"})
	fs.EditCanvasAsOther(fakeslack.CanvasChannel, "Thanks ![](@U0FAKE00003) for ![](#C0FAKE00002)")
	v.Reload()
	var b *blk
	settle(t, s, v, "the new paragraph", func() bool {
		b = findBlk(v, func(x *canvas.Block) bool { return strings.HasPrefix(x.Text(), "Thanks @") })
		return b != nil
	})
	var uid, cid string
	for _, sp := range b.b.Spans {
		switch sp.Kind {
		case richtext.User:
			uid = sp.ID
		case richtext.Channel:
			cid = sp.ID
		}
	}
	if uid != "U0FAKE00003" || cid != "C0FAKE00002" {
		t.Fatalf("resolved %q %q (spans %+v)", uid, cid, b.b.Spans)
	}
	if !b.edOK {
		t.Fatalf("resolved block not editable: %s", b.edWhy)
	}
	v.edit.start(v, b)
	frame()
	ed := v.edit.cur.ed
	ed.SetSelection(ed.Doc().Len(), ed.Doc().Len())
	ed.InsertText(" today")
	frame()
	if !v.edit.finish(v) {
		t.Fatal("save refused")
	}
	settle(t, s, v, "the save", func() bool { return len(fs.CanvasEdits()) == 1 })
	if md := lastChange(t, fs)["document_content"].(map[string]any)["markdown"]; md != "Thanks ![](@U0FAKE00003) for ![](#C0FAKE00002) today" {
		t.Errorf("markdown %q", md)
	}
}

// Block <-> editor conversions keep styles, links and mentions.
func TestEditorConversions(t *testing.T) {
	b := &canvas.Block{Kind: canvas.Paragraph, Spans: []richtext.Span{
		{Kind: richtext.Text, Text: "a "}, {Kind: richtext.Text, Text: "b", Style: richtext.Bold | richtext.Italic},
		{Kind: richtext.Link, Text: " link", URL: "https://example.com"}, {Kind: richtext.User, ID: "U1", Text: "@x"},
		{Kind: richtext.Emoji, ID: "tada"}}}
	d := toDoc(b)
	out := fromDoc(d, &session{kind: canvas.Paragraph})
	if len(out) != 1 || canvas.Markdown(out[0]) != canvas.Markdown(*b) {
		t.Fatalf("round trip %q vs %q", canvas.Markdown(out[0]), canvas.Markdown(*b))
	}
	h := &canvas.Block{Kind: canvas.Heading1, Spans: []richtext.Span{{Kind: richtext.Text, Text: "T", Style: richtext.Bold}}}
	if got := blocksMarkdown(fromDoc(toDoc(h), &session{kind: canvas.Heading1})); got != "# T" {
		t.Errorf("heading %q", got)
	}
	code := &canvas.Block{Kind: canvas.Code, Code: "a\n  b"}
	if got := blocksMarkdown(fromDoc(toDoc(code), &session{kind: canvas.Code})); got != "```\na\n  b\n```" {
		t.Errorf("code %q", got)
	}
}

// A canvas-section link (a canvas slug or a canvas-section card, both
// carrying focus_section_id) opens the canvas with that section at the
// top (openCanvas → focusSection); a link to a section of the canvas
// already open focuses it in place. Synthetic canvas in the shape of a
// real one (fakeslack canvas_section.go).
func TestFocusSectionFromLink(t *testing.T) {
	h, fs := newEnv(t, false)
	fs.AddSectionCanvas()
	link := fakeslack.CanvasSectionURL()
	if CanvasLinkID(link) != fakeslack.CanvasSection || CanvasLinkSection(link) != fakeslack.CanvasSectionID {
		t.Fatalf("link %q: id %q section %q", link, CanvasLinkID(link), CanvasLinkSection(link))
	}
	opened := ""
	v := New(h, fakeslack.CanvasSection, Side, Actions{Canvas: func(id string) { opened = id }})
	s := newShooter(t, image.Pt(520, 700))
	v.FocusSection(CanvasLinkSection(link))
	settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil && v.shown != nil })
	frames(s, v, 3)
	rows := v.blocks[1:] // the title section is the header row
	want := rowOf(rows, fakeslack.CanvasSectionID) + 1
	if want < 2 {
		t.Fatalf("the section isn't in the canvas (%d rows)", len(rows))
	}
	// at the top, or as far as the list scrolls (the section is near
	// the canvas's end): in view either way
	if pos := v.list.Position; pos.First > want || pos.First+pos.Count <= want || pos.First < want-30 {
		t.Errorf("rows %d..%d in view, want the section's row %d at the top or in view at the end", pos.First, pos.First+pos.Count, want)
	}
	if v.focus != "" {
		t.Error("the focus wasn't used up")
	}
	s.shot("canvas-section-focused", frames(s, v, 10))

	// back to the top, then the same link from inside the canvas: focusSection in place
	v.list.Position.First = 0
	v.handler.OpenURL(link)
	frames(s, v, 3)
	if opened != "" {
		t.Errorf("a link to this canvas's own section opened %q again", opened)
	}
	if pos := v.list.Position; pos.First > want || pos.First+pos.Count <= want || pos.First == 0 {
		t.Errorf("in-place focus: rows %d..%d in view, want row %d", pos.First, pos.First+pos.Count, want)
	}
}

// Karim (α.106, 2026-11-18): #ship's canvas heading read "#C0M8PUPU6
// Guidelines" for a channel he is in. Quip's export writes a mention as
// its id only (<control><a>#C…</a></control>, no name, no link), and
// Clack took that for a name. Slack's canvas names every mention from the
// channel's model, whether or not the viewer is in it. Synthetic
// fakeslack canvases in the export's markup.

const (
	mentionCanvas  = "F0CANVMENT1"
	mentionOther   = "C0CMNONMEM1" // a public channel the viewer isn't in
	mentionOtherNm = "ship-showcase"
)

// mentionExport is a canvas in Quip's export markup: a title heading that
// mentions member, a heading that mentions other, a paragraph.
func mentionExport(member, other string) string {
	ctl := func(n int, text string) string {
		return `<control id="temp:C:MNTc000` + string(rune('0'+n)) + `" data-remapped="true"><a>` + text + `</a></control>`
	}
	return `<div class="quip-canvas-content">` +
		`<h1 id="temp:C:MNT00001">` + ctl(1, "#"+member) + ` Guidelines</h1>` +
		`<h2 id="temp:C:MNT00002">` + ctl(2, "#"+other) + ` rules</h2>` +
		`<p id="temp:C:MNT00003" class="line">Post what you made.</p>` +
		`</div>`
}

// blockText is what block i of the shown canvas drew (its plain text).
func blockText(v *View, i int) string {
	if i >= len(v.blocks) || v.blocks[i].rv == nil {
		return "(no block)"
	}
	rv := v.blocks[i].rv
	return rv.TextRange(0, rv.PlainLen())
}

// A heading's channel mention reads #name for a channel the viewer is in
// (on the canvas's first frame) and for a public one they aren't in. The
// latter never shows its id while its lookup is out, and reads #name in
// the first frame drawn after the lookup answered.
func TestRenderMentionNames(t *testing.T) {
	h, fs := newEnv(t, false)
	var member string
	for _, c := range fs.ChannelLinkCases() {
		if c.Name == "member" {
			member = c.ID
		}
	}
	cv, ok := h.a.Conv(member)
	if member == "" || !ok || cv.Name == "" {
		t.Fatalf("no member channel (%q)", member)
	}
	fs.AddOtherChannel(slack.Conversation{ID: mentionOther, Name: mentionOtherNm, NumMembers: 900})
	// hold the non-member channel's lookup until released
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	var asked atomic.Bool
	fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
		if method == "edge/channels/info" && strings.Contains(string(body["updated_ids"]), mentionOther) {
			asked.Store(true)
			<-release
		}
		return nil, false
	})
	src := mentionExport(member, mentionOther)
	doc, err := canvas.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	fs.AddCanvas(fakeslack.FakeCanvas{ID: mentionCanvas, Title: "<#" + member + "> Guidelines", HTML: src, Doc: doc,
		Created: time.Now().Unix() - 86400, Updated: time.Now().Unix() - 600})
	v := New(h, mentionCanvas, Tab, Actions{})
	s := newShooter(t, image.Pt(900, 500))
	var ops *op.Ops
	frame := func() { ops = s.frame(func(gtx layout.Context) { v.Layout(gtx) }) }
	settle(t, s, v, "the canvas", func() bool { return v.shown != nil && len(v.blocks) == 3 })
	frame()
	if got, want := blockText(v, 0), "#"+cv.Name+" Guidelines"; got != want {
		t.Errorf("title heading (a member channel): %q, want %q", got, want)
	}
	deadline := time.Now().Add(15 * time.Second)
	for !asked.Load() {
		if time.Now().After(deadline) {
			t.Fatal("the non-member channel was never looked up")
		}
		frame()
		time.Sleep(10 * time.Millisecond)
	}
	frame()
	if got := blockText(v, 1); strings.Contains(got, mentionOther) {
		t.Errorf("heading drew the channel's id while its lookup was out: %q", got)
	}
	s.shot("mention-names-loading", ops)
	once.Do(func() { close(release) })
	// the answer lands with no frame drawn; the next one draws the name
	deadline = time.Now().Add(15 * time.Second)
	for h.a.S.ChannelName(mentionOther) != mentionOtherNm {
		if time.Now().After(deadline) {
			t.Fatal("the lookup never named the channel")
		}
		time.Sleep(10 * time.Millisecond)
	}
	frame()
	if got, want := blockText(v, 1), "#"+mentionOtherNm+" rules"; got != want {
		t.Errorf("heading (a public channel the viewer isn't in), first frame after its name arrived: %q, want %q", got, want)
	}
	if got, want := blockText(v, 0), "#"+cv.Name+" Guidelines"; got != want {
		t.Errorf("title heading after the lookup: %q, want %q", got, want)
	}
	s.shot("mention-names", ops)
}

// emojiHost is the test host with the shell's ":" typeahead (prefix
// matches over the standard set).
type emojiHost struct{ *testHost }

func (h emojiHost) CanvasEmoji(q string, limit int) []EmojiHit {
	var out []EmojiHit
	for _, e := range emoji.StandardList() {
		for _, n := range e.Names {
			if strings.HasPrefix(n, q) {
				u, _, _ := h.a.Emoji(n)
				out = append(out, EmojiHit{Name: n, URL: u})
				break
			}
		}
		if len(out) >= limit {
			break
		}
	}
	return out
}

// Quip's emoji rules in the canvas editor.
func TestEmojiTriggerRules(t *testing.T) {
	for _, c := range []struct {
		text string
		q    string
		ok   bool
	}{
		{"hi :ta", "ta", true},
		{":ta", "ta", true},
		{"hi :t", "", false}, // one character: no typeahead
		{"a:ta", "", false},  // a word before the colon
		{"(:ta", "ta", true}, // allowed punctuation before it
		{"hi :t.a", "", false},
		{"hi ：ta", "ta", true}, // the full-width colon
	} {
		rs := []rune(c.text)
		_, q, ok := emojiTrigger(rs, len(rs))
		if ok != c.ok || q != c.q {
			t.Errorf("%q: %q %v, want %q %v", c.text, q, ok, c.q, c.ok)
		}
	}
	for _, c := range []struct {
		text, name string
		ok         bool
	}{
		{"go :tada:", "tada", true},
		{":tada:", "tada", true},
		{"x:tada:", "", false},
		{"12:30:", "", false},
		{"see https://e.example/a:b:", "", false},
		{"(:+1::skin-tone-3:", "+1::skin-tone-3", true},
	} {
		rs := []rune(c.text)
		_, name, ok := typedEmoji(rs, len(rs))
		if ok != c.ok || name != c.name {
			t.Errorf("typed %q: %q %v, want %q %v", c.text, name, ok, c.name, c.ok)
		}
	}
}

// The canvas title takes emoji the way Slack's title section does: ":ta"
// opens the emoji typeahead, picking one inserts the emoji; typing a
// whole ":tada:" turns it into the emoji on the closing colon; the title
// is saved with the emoji (canvases.edit markdown ":tada:", which the
// canvas stores as an emoji control); title emoji draw at the title's
// 34px line (control.c54 img), body emoji at 22px. Light and dark shots.
func TestTitleEmoji(t *testing.T) {
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		th, fs := newEnv(t, dark)
		quipOff(th) // checks the title's canvases.edit markdown
		h := emojiHost{th}
		v := New(h, fakeslack.CanvasChannel, Full, Actions{})
		s := newShooter(t, image.Pt(1100, 700))
		frame := func() { s.frame(func(gtx layout.Context) { v.Layout(gtx) }) }
		settle(t, s, v, "the canvas", func() bool { return v.Doc() != nil })
		frame()
		if v.styles.title.EmojiSize != titleLine || v.styles.body.EmojiSize != bodyLine {
			t.Fatalf("emoji sizes title %v body %v, want the lines' %d and %d", v.styles.title.EmojiSize, v.styles.body.EmojiSize, titleLine, bodyLine)
		}
		if !titleSection(v.blocks) {
			t.Fatal("the fixture canvas has no title section")
		}
		tb := v.blocks[0]
		id := tb.b.ID
		v.edit.start(v, tb)
		frame()
		ed := v.edit.cur.ed
		if st := editorStyle(h.th, canvas.Heading1, h); st.EmojiSize != h1Line {
			t.Errorf("an H1's editor emoji %v, want %d", st.EmojiSize, h1Line)
		}
		typ := func(s string) {
			for _, r := range s {
				ed.InsertText(string(r))
				frame()
			}
		}
		end := ed.Doc().Len()
		ed.SetSelection(end, end)
		frame()
		// the typeahead
		typ(" :ta")
		if !v.edit.pick.active() || v.edit.pick.trig != ':' || v.edit.pick.items[0].kind != composer.AtomEmoji {
			t.Fatalf("no emoji typeahead after \":ta\": %+v", v.edit.pick)
		}
		s.shot("canvas-title-emoji-typeahead-"+mode, s.frame(func(gtx layout.Context) { v.Layout(gtx) }))
		pick := v.edit.pick.items[0].id
		v.edit.pick.accept, v.edit.pick.acceptSet = 0, true
		frame()
		// a typed shortcode (the picked emoji left a space after it)
		typ(":tada:")
		var atoms []string
		d := ed.Doc()
		for i := range d.Runes {
			if a := d.Attrs[i].Atom; a != nil && a.Kind == composer.AtomEmoji {
				atoms = append(atoms, a.ID)
			}
		}
		if len(atoms) < 3 || atoms[len(atoms)-2] != pick || atoms[len(atoms)-1] != "tada" {
			t.Fatalf("emoji atoms %q, want the title's own, %q, then tada", atoms, pick)
		}
		if strings.Contains(string(d.Runes), ":tada:") {
			t.Error(":tada: stayed text")
		}
		if c := cursor(ed); c != d.Len() || d.Runes[c-1] == ' ' {
			t.Errorf("caret %d of %d after the converted emoji (a space added?)", c, d.Len())
		}
		s.shot("canvas-title-emoji-editing-"+mode, s.frame(func(gtx layout.Context) { v.Layout(gtx) }))
		v.edit.finish(v)
		settle(t, s, v, "the saved title", func() bool {
			b := fakeBlock(t, fs, id)
			if b == nil {
				return false
			}
			n := 0
			for _, sp := range b.Spans {
				if sp.Kind == richtext.Emoji && (sp.ID == "tada" || sp.ID == pick) {
					n++
				}
			}
			return n >= 2
		})
		md := lastChange(t, fs)["document_content"].(map[string]any)["markdown"].(string)
		if !strings.HasPrefix(md, "# ") || !strings.HasSuffix(md, ":"+pick+": :tada:") {
			t.Errorf("saved title %q", md)
		}
		frame()
		s.shot("canvas-title-emoji-"+mode, s.frame(func(gtx layout.Context) { v.Layout(gtx) }))
	}
}
