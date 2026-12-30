package canvasview

// The keys that act on blocks. Every block of a Quip canvas is a section of
// its own, with its own box and margins, so Enter leaves the editor on one
// block: the text after the caret becomes the next one, which opens. One
// editor holding both lines drew one checkbox for them and no list gap.
//
// Through canvases.edit a new block has no section id to follow, so Enter
// there still adds a line to the open editor.

import (
	"context"
	"image"
	"strings"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/some-du6e/clack/internal/canvas"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/quip"
	"github.com/some-du6e/clack/internal/ui/composer"
)

// What edit-document can't save yet, said as the key is pressed.
const (
	cantLeaveList = "Clack can't save a change between a list and a paragraph yet"
	cantIndentNew = "Clack can't indent a new list item yet. Save it first, then click it and press Tab"
)

// oneLine reports whether the session's editor holds one plain line of a
// text block: what the block keys act on. Quote and code lines are the
// composer's own.
func (s *session) oneLine() bool {
	d := s.ed.Doc()
	return !s.quoted && len(d.Lines) == 1 && d.Lines[0].Kind == composer.Para && quipTextKind(s.kind)
}

// ownBlocks reports whether the session's block can be left for a new one:
// saved through edit-document, at the top level of the document, and
// neither the title nor Quip's default content.
func (e *editState) ownBlocks(v *View, s *session) bool {
	if !s.quip || s.def || !s.oneLine() {
		return false
	}
	if s.target == nil {
		return true
	}
	i := indexOf(v.blocks, s.target)
	return i > 0 || i == 0 && !titleSection(v.blocks)
}

// enter is a bare Enter in the open block. It reports whether it took the
// key; else the editor gets a new line.
func (e *editState) enter(v *View) bool {
	s := e.cur
	if s == nil || s.def || !s.oneLine() {
		return false
	}
	d := s.ed.Doc()
	if s.kind.IsList() && strings.TrimSpace(d.LineText(0)) == "" {
		e.exitList(v)
		return true
	}
	if !e.ownBlocks(v, s) {
		return false
	}
	if a, b := s.ed.Selection(); a != b {
		s.ed.InsertText("")
		d = s.ed.Doc()
	}
	kind, level := s.kind, s.level
	if !kind.IsList() {
		kind, level = canvas.Paragraph, 0
	}
	pos := cursor(s.ed)
	if strings.TrimSpace(d.String(pos, d.Len())) == "" {
		// at the end: the block as it is, and an empty one after it
		if s.target == nil && strings.TrimSpace(d.LineText(0)) == "" {
			return true // an empty new line: nothing to follow yet
		}
		id, prev := s.id, ""
		if s.target != nil {
			prev = blockBefore(v, s.target)
		}
		if !e.finish(v) {
			return true
		}
		if s.target == nil {
			id = e.lastNew()
		} else if topBlock(v, id) == nil {
			id = prev // the block was cleared, so its section went
		}
		e.openAfter(v, id, kind, level)
		return true
	}
	s.ed.InsertText("\n")
	if !e.finish(v) {
		return true // the text stays, with the toast saying why
	}
	if b := topBlock(v, e.lastNew()); b != nil {
		e.start(v, b)
		if n := e.cur; n != nil && n.target == b {
			n.ed.SetSelection(0, 0)
		}
	}
	return true
}

// exitList is Enter on an empty list item: a nested one goes out a level,
// else the list ends there. Through canvases.edit the line becomes a
// paragraph; edit-document can't save one right after a list yet, so the
// empty item just goes.
func (e *editState) exitList(v *View) {
	s := e.cur
	switch {
	case s.level > 0 && !(s.quip && s.target == nil):
		s.level--
	case !s.quip:
		s.kind, s.checked = canvas.Paragraph, false
	default:
		if e.finish(v) {
			v.h.Toast(cantLeaveList)
		}
	}
	v.h.Invalidate()
}

// backspace is Backspace with the caret at the start of the block: a nested
// item goes out a level, a list item or heading becomes a paragraph, and
// an empty line goes, the caret moving to the end of the block before. It
// reports whether it took the key.
func (e *editState) backspace(v *View) bool {
	s := e.cur
	if s == nil || !s.oneLine() || s.def {
		return false
	}
	if a, b := s.ed.Selection(); a != 0 || b != 0 {
		return false
	}
	empty := s.ed.Doc().Len() == 0
	switch {
	case s.kind.IsList() && s.quip && (s.target == nil || s.level == 0):
		// a new item can't change level, and no item can leave its list
		if !empty {
			v.h.Toast(cantLeaveList)
			return true
		}
		e.removeLine(v)
		return true
	case s.kind.IsList() && s.level > 0:
		s.level--
	case s.kind.IsList():
		s.kind, s.checked = canvas.Paragraph, false
	case s.kind != canvas.Paragraph:
		s.kind = canvas.Paragraph
	case empty && e.ownBlocks(v, s):
		e.removeLine(v)
		return true
	default:
		return false
	}
	v.h.Invalidate()
	return true
}

// removeLine takes away the open empty block and opens the one before it
// at its end.
func (e *editState) removeLine(v *View) {
	s := e.cur
	row := s.target
	if row == nil {
		row = s.place
	}
	prev := blockBefore(v, row)
	if prev == "" {
		return // the only block stays
	}
	if s.quip && s.target != nil && blankSpans(s.spans) {
		// it was empty when it opened, so finish would see no change
		e.cur, e.pick = nil, picker{}
		e.replaceLocal(v, s.target, nil)
		id, from := s.id, s.spans
		e.saveQuip(v, func(ctx context.Context, a *core.App) error { return a.SaveCanvasDelete(ctx, v.id, id, from) })
	} else if !e.finish(v) {
		return
	}
	if b := topBlock(v, prev); b != nil && b.edOK {
		e.start(v, b)
		if n := e.cur; n != nil && n.target == b {
			n.ed.SetSelection(n.ed.Doc().Len(), n.ed.Doc().Len())
		}
	}
	v.h.Invalidate()
}

// tab indents, or with shift outdents, the open list item. It reports
// whether it took the key.
func (e *editState) tab(v *View, shift bool) bool {
	s := e.cur
	if s == nil || !s.oneLine() || !s.kind.IsList() {
		return false
	}
	level := s.level + 1
	if shift {
		level = s.level - 1
	}
	level = min(max(level, 0), quip.MaxListLevel)
	switch {
	case level == s.level:
	case s.quip && s.target == nil:
		v.h.Toast(cantIndentNew)
	default:
		s.level = level
		v.h.Invalidate()
	}
	return true
}

// openAfter opens an empty new block of kind and level after section after.
func (e *editState) openAfter(v *View, after string, kind canvas.Kind, level int) {
	i := indexOf(v.blocks, topBlock(v, after))
	if i < 0 || !e.canEdit(v) {
		return
	}
	nb := &canvas.Block{Kind: kind, Level: level}
	if p := v.blocks[i].b; kind == canvas.Numbered {
		nb.Number = 1
		if p.Kind == canvas.Numbered && p.Level == level {
			nb.Number = p.Number + 1
		}
	}
	place := &blk{b: nb}
	out := append([]*blk(nil), v.blocks[:i+1]...)
	v.blocks = append(append(out, place), v.blocks[i+1:]...)
	s := &session{afterID: after, place: place, kind: kind, level: level, ed: newEditor(), focus: true, quip: quipOn(v)}
	s.ed.SetDoc(composer.NewDoc())
	e.cur = s
	// a row that isn't laid out can't take the focus (row 0 is the title)
	if p := v.list.Position; p.Count > 0 && i+2 >= p.First+p.Count-1 {
		v.list.ScrollBy(1)
	}
	v.h.Invalidate()
}

// lastNew is the section id of the last new block finish made.
func (e *editState) lastNew() string {
	if n := len(e.local); n > 0 {
		return e.local[n-1].b.ID
	}
	return ""
}

// topBlock is the document's own block with section id (nil: none).
func topBlock(v *View, id string) *blk {
	for _, b := range v.blocks {
		if id != "" && b.b != nil && b.b.ID == id {
			return b
		}
	}
	return nil
}

// blockBefore is the section id of the block above b ("": none).
func blockBefore(v *View, b *blk) string {
	if i := indexOf(v.blocks, b); i > 0 {
		return v.blocks[i-1].b.ID
	}
	return ""
}

// lineMarkers draws the markers of the lines after the first of a list
// editor holding several (a paste, or Enter through canvases.edit): each
// line saves as an item of its own. origin is the editor's.
func (v *View) lineMarkers(gtx layout.Context, s *session, x, lineH, first int) {
	d := s.ed.Doc()
	for i := 1; i < len(d.Lines); i++ {
		if d.Lines[i].Kind != composer.Para {
			continue // the composer draws its own
		}
		y := s.ed.PosRect(d.LineStart(i)).Min.Y
		func() {
			defer op.Offset(image.Pt(0, y)).Push(gtx.Ops).Pop()
			v.drawMarker(gtx.Disabled(), &blk{b: &canvas.Block{Kind: s.kind, Level: s.level, Number: first + i}}, x, lineH)
		}()
	}
}

// keys takes Backspace at the start of the block before the editor does:
// the editor doesn't offer it to Intercept.
func (e *editState) keys(gtx layout.Context, v *View) {
	s := e.cur
	if a, b := s.ed.Selection(); a != 0 || b != 0 || !s.oneLine() || s.def ||
		s.kind == canvas.Paragraph && s.ed.Doc().Len() > 0 {
		return
	}
	for e.cur == s {
		ev, ok := gtx.Event(key.Filter{Focus: s.ed, Name: key.NameDeleteBackward, Optional: key.ModShift | key.ModShortcut | key.ModShortcutAlt})
		if !ok {
			return
		}
		if k, ok := ev.(key.Event); ok && k.State == key.Press {
			e.backspace(v)
		}
	}
}
