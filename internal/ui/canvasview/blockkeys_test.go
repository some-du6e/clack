package canvasview

import (
	"testing"

	"gioui.org/io/key"

	"github.com/some-du6e/clack/internal/canvas"
)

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
func TestCanvasChecklistEnter(t *testing.T) {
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
func TestCanvasChecklistSplit(t *testing.T) {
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
func TestCanvasBackspaceAtStart(t *testing.T) {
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
func TestCanvasShortcutsAndTab(t *testing.T) {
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
