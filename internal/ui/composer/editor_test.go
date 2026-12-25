package composer

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

// These tests drive the editor's logic without a window: a zero
// layout.Context has a disabled input source, so commands that talk to the
// system (clipboard, focus) are no-ops, and motions fall back to logical
// lines because no Layout has run.

func edType(e *Editor, s string) {
	for _, r := range s {
		e.typeAt(e.caret, e.caret, string(r))
	}
}

func edPress(e *Editor, name key.Name, mods key.Modifiers) {
	e.command(layout.Context{}, key.Event{Name: name, Modifiers: mods, State: key.Press})
}

func edHas(e *Editor, k EditorEventKind) bool {
	for _, ev := range e.events {
		if ev.Kind == k {
			return true
		}
	}
	return false
}

func edStyles(d *Doc) []Style {
	out := make([]Style, len(d.Attrs))
	for i, a := range d.Attrs {
		out[i] = a.Style
	}
	return out
}

func TestDocEditing(t *testing.T) {
	t.Run("DocInsertSplitsLines", subDocInsertSplitsLines)
	t.Run("DocSliceInsertDocRoundTrip", subDocSliceInsertDocRoundTrip)
}

func subDocInsertSplitsLines(t *testing.T) {
	d := NewDoc()
	d.Insert(0, "ab", Attr{})
	d.Lines[0] = Line{Kind: Bullet, Indent: 1}
	d.Insert(1, "\n", Attr{})
	if got := d.Text(); got != "a\nb" {
		t.Fatalf("text %q", got)
	}
	if len(d.Lines) != 2 || d.Lines[1] != (Line{Kind: Bullet, Indent: 1}) {
		t.Fatalf("lines %+v", d.Lines)
	}
	d.Lines[1].Kind = Quote
	d.Delete(1, 2) // join keeps the first line's format
	if len(d.Lines) != 1 || d.Lines[0].Kind != Bullet {
		t.Fatalf("after join %+v", d.Lines)
	}
}

func subDocSliceInsertDocRoundTrip(t *testing.T) {
	d := NewDoc()
	d.Insert(0, "one\ntwo", Attr{Style: Bold})
	d.Lines[1].Kind = Quote
	sl := d.Slice(2, 6) // "e\ntw"
	if len(sl.Lines) != 2 || sl.Lines[1].Kind != Quote {
		t.Fatalf("slice lines %+v", sl.Lines)
	}
	dst := NewDoc()
	dst.Insert(0, "xy", Attr{})
	end := dst.InsertDoc(1, sl)
	if end != 5 || dst.Text() != "xe\ntwy" {
		t.Fatalf("insertdoc end %d text %q", end, dst.Text())
	}
	if len(dst.Lines) != 2 || dst.Lines[1].Kind != Quote {
		t.Fatalf("lines %+v", dst.Lines)
	}
	if !dst.HasStyle(1, 5, Bold) || dst.HasStyle(0, 1, Bold) {
		t.Fatalf("styles %v", edStyles(dst))
	}
}

func TestAutoformat(t *testing.T) {
	t.Run("AutoformatInline", subAutoformatInline)
	t.Run("AutoformatBlock", subAutoformatBlock)
}

func subAutoformatInline(t *testing.T) {
	cases := []struct {
		in    string
		out   string
		style Style
		ok    bool
	}{
		{"*bold*", "bold", Bold, true},
		{"say _hi_", "say hi", Italic, true},
		{"~gone~", "gone", Strike, true},
		{"run `ls -l`", "run ls -l", Code, true},
		{"(*x*", "(x", Bold, true},
		{"snake_case_", "snake_case_", 0, false}, // opening marker inside a word
		{"* x*", "* x*", 0, false},               // inner starts with a space
		{"*x *", "*x *", 0, false},               // inner ends with a space
		{"**", "**", 0, false},                   // empty
		{"a*b*", "a*b*", 0, false},
	}
	for _, c := range cases {
		d := NewDoc()
		end := d.Insert(0, c.in, Attr{})
		nc, st, ok := autoformatInline(d, end)
		if ok != c.ok || d.Text() != c.out {
			t.Errorf("%q: ok=%v text=%q", c.in, ok, d.Text())
			continue
		}
		if !ok {
			continue
		}
		if st != c.style || nc != d.Len() {
			t.Errorf("%q: style %v caret %d", c.in, st, nc)
		}
	}
	// Styles land on the inner text only.
	d := NewDoc()
	end := d.Insert(0, "a *bc*", Attr{})
	if _, _, ok := autoformatInline(d, end); !ok {
		t.Fatal("no autoformat")
	}
	if d.HasStyle(0, 2, Bold) || !d.HasStyle(2, 4, Bold) {
		t.Fatalf("styles %v", edStyles(d))
	}
	// Not inside code blocks.
	d = NewDoc()
	end = d.Insert(0, "*x*", Attr{})
	d.Lines[0].Kind = CodeBlock
	if _, _, ok := autoformatInline(d, end); ok {
		t.Fatal("autoformat inside a code block")
	}
}

func subAutoformatBlock(t *testing.T) {
	cases := []struct {
		in   string
		kind BlockKind
		ok   bool
	}{
		// list autofill's prefix (Slack): 1. and 1) only, after any
		// spaces; ">" quotes as it is typed (autoformatQuote)
		{"> ", Para, false},
		{"- ", Bullet, true},
		{"* ", Bullet, true},
		{"• ", Bullet, true},
		{"  - ", Bullet, true},
		{"1. ", Ordered, true},
		{"1) ", Ordered, true},
		{"12. ", Para, false},
		{"2. ", Para, false},
		{"```", CodeBlock, true},
		{"x ", Para, false},
		{"1.", Para, false},
		{"a. ", Para, false},
	}
	for _, c := range cases {
		d := NewDoc()
		end := d.Insert(0, c.in, Attr{})
		nc, k, ok := autoformatBlock(d, end)
		if ok != c.ok || k != c.kind {
			t.Errorf("%q: ok=%v kind=%v", c.in, ok, k)
			continue
		}
		if ok && (nc != 0 || d.Len() != 0 || d.Lines[0].Kind != c.kind) {
			t.Errorf("%q: caret %d len %d lines %+v", c.in, nc, d.Len(), d.Lines)
		}
	}
	// Only on paragraphs, only at the line start.
	d := NewDoc()
	end := d.Insert(0, "a\n- ", Attr{})
	if _, k, ok := autoformatBlock(d, end); !ok || k != Bullet || d.Text() != "a\n" || d.Lines[1].Kind != Bullet || d.Lines[0].Kind != Para {
		t.Fatalf("second line: ok=%v text=%q lines=%+v", ok, d.Text(), d.Lines)
	}
	// On a quote line list autofill makes a list inside the quote
	// (border "1", gap-w10)
	d = NewDoc()
	end = d.Insert(0, "- ", Attr{})
	d.Lines[0].Kind = Quote
	if _, k, ok := autoformatBlock(d, end); !ok || k != Bullet || !d.Lines[0].Quoted {
		t.Fatalf("on a quote line: ok=%v kind=%v line %+v", ok, k, d.Lines[0])
	}
}

func TestTypingAutoformatAndUndo(t *testing.T) {
	e := NewEditor()
	edType(e, "*bold*")
	if e.doc.Text() != "bold" || !e.doc.HasStyle(0, 4, Bold) {
		t.Fatalf("text %q styles %v", e.doc.Text(), edStyles(e.doc))
	}
	if e.ActiveStyle()&Bold != 0 {
		t.Fatal("bold should not continue after the closing marker")
	}
	edType(e, "x")
	if e.doc.Attrs[4].Style&Bold != 0 {
		t.Fatal("text typed after autoformat is bold")
	}
	e.Undo() // the x
	if e.doc.Text() != "bold" {
		t.Fatalf("after undo x: %q", e.doc.Text())
	}
	e.Undo() // the autoformat: literal markers come back
	if e.doc.Text() != "*bold*" || e.doc.HasStyle(0, 6, Bold) {
		t.Fatalf("after undo autoformat: %q %v", e.doc.Text(), edStyles(e.doc))
	}
	e.Undo()
	if e.doc.Text() != "" {
		t.Fatalf("after undo typing: %q", e.doc.Text())
	}
	e.Redo()
	if e.doc.Text() != "*bold*" {
		t.Fatalf("redo: %q", e.doc.Text())
	}

	e = NewEditor()
	edType(e, "- item")
	if e.doc.Text() != "item" || e.doc.Lines[0].Kind != Bullet {
		t.Fatalf("bullet: %q %+v", e.doc.Text(), e.doc.Lines)
	}
	e = NewEditor()
	edType(e, "```")
	if e.doc.Len() != 0 || e.doc.Lines[0].Kind != CodeBlock {
		t.Fatalf("code block: %q %+v", e.doc.Text(), e.doc.Lines)
	}
	edType(e, "*x*")
	if e.doc.Text() != "*x*" {
		t.Fatalf("markdown applied in code block: %q", e.doc.Text())
	}
	e = NewEditor()
	edType(e, "snake_case_var")
	if e.doc.Text() != "snake_case_var" || e.doc.HasStyle(0, e.doc.Len(), Italic) {
		t.Fatalf("snake case: %q", e.doc.Text())
	}
}

func subUndoCoalescing(t *testing.T) {
	e := NewEditor()
	edType(e, "hello world")
	e.Undo()
	if got := e.doc.Text(); got != "hello " {
		t.Fatalf("first undo: %q", got)
	}
	e.Undo()
	if got := e.doc.Text(); got != "" {
		t.Fatalf("second undo: %q", got)
	}
	e.Redo()
	e.Redo()
	if got := e.doc.Text(); got != "hello world" {
		t.Fatalf("redo: %q", got)
	}

	// A caret jump breaks the group.
	e = NewEditor()
	edType(e, "ab")
	e.SetSelection(0, 0)
	edType(e, "x")
	e.Undo()
	if got := e.doc.Text(); got != "ab" {
		t.Fatalf("after jump undo: %q", got)
	}

	// Consecutive backspaces are one step.
	e = NewEditor()
	edType(e, "abc")
	for i := 0; i < 3; i++ {
		edPress(e, key.NameDeleteBackward, 0)
	}
	if e.doc.Len() != 0 {
		t.Fatalf("not deleted: %q", e.doc.Text())
	}
	e.Undo()
	if got := e.doc.Text(); got != "abc" {
		t.Fatalf("undo deletes: %q", got)
	}

	// The history is capped.
	e = NewEditor()
	for i := 0; i < edUndoCap+50; i++ {
		e.InsertText("x")
	}
	if len(e.undo) != edUndoCap {
		t.Fatalf("undo len %d", len(e.undo))
	}
}

func TestEnter(t *testing.T) {
	t.Run("EnterInLists", subEnterInLists)
	t.Run("EnterIsSpecialInCode", subEnterIsSpecialInCode)
}

// Enter in lists, quotes and code, as Slack's composer takes it (Texty's
// keyboard module: Quill's "list empty enter" binding first, then Slack's
// enter bindings, on_enter_onEnter with shouldInsertNewline, xrjr, and
// MessageInput.onEnter): Enter in a list item with text sends, Enter on an
// empty item leaves the list without sending, Shift+Enter makes the next
// item and on an empty one leaves the list, indent and all. Enter on an
// empty quote line sends; Shift+Enter adds quote (or code) lines until
// the second empty one in a row, where the two become a plain line.
func subEnterInLists(t *testing.T) {
	e := NewEditor()
	edType(e, "- a")
	e.events = nil
	edPress(e, key.NameReturn, 0)
	if !edHas(e, EvSubmit) || e.doc.Text() != "a" || len(e.doc.Lines) != 1 {
		t.Fatalf("Enter in a list item: submit %v, %q %+v", edHas(e, EvSubmit), e.doc.Text(), e.doc.Lines)
	}
	e.events = nil
	edPress(e, key.NameReturn, key.ModShift)
	if edHas(e, EvSubmit) || e.doc.Text() != "a\n" || len(e.doc.Lines) != 2 || e.doc.Lines[1].Kind != Bullet {
		t.Fatalf("Shift+Enter, the next item: %q %+v", e.doc.Text(), e.doc.Lines)
	}
	edPress(e, key.NameReturn, 0) // empty item: leave the list, no send
	if edHas(e, EvSubmit) || e.doc.Text() != "a\n" || e.doc.Lines[1].Kind != Para || e.doc.Lines[0].Kind != Bullet {
		t.Fatalf("Enter on an empty item: %q %+v %v", e.doc.Text(), e.doc.Lines, e.events)
	}
	edType(e, "b")
	edPress(e, key.NameReturn, 0)
	if !edHas(e, EvSubmit) {
		t.Fatal("Enter in a paragraph did not submit")
	}

	// a nested empty item leaves the list at once: "list empty enter"
	// formats list and indent off, the newline branch formatLine({list:
	// false, indent: 0})
	for _, mods := range []key.Modifiers{0, key.ModShift} {
		e = NewEditor()
		edType(e, "- a")
		e.SetSelection(0, 0) // Slack's "indent" takes a collapsed caret at the item's start
		edPress(e, key.NameTab, 0)
		if e.doc.Lines[0].Indent != 1 {
			t.Fatalf("tab indent %+v", e.doc.Lines)
		}
		e.SetSelection(e.doc.Len(), e.doc.Len())
		edPress(e, key.NameReturn, key.ModShift)
		if l := e.doc.Lines[1]; l.Kind != Bullet || l.Indent != 1 {
			t.Fatalf("the next nested item %+v", e.doc.Lines)
		}
		e.events = nil
		edPress(e, key.NameReturn, mods)
		if l := e.doc.Lines[1]; l.Kind != Para || l.Indent != 0 || edHas(e, EvSubmit) {
			t.Fatalf("mods %v on the empty nested item: %+v %v", mods, e.doc.Lines, e.events)
		}
	}

	// Shift+Enter in a code block adds code lines and leaves on the second
	// empty one; Enter submits.
	e = NewEditor()
	edType(e, "```x")
	e.events = nil
	edPress(e, key.NameReturn, key.ModShift)
	if len(e.doc.Lines) != 2 || e.doc.Lines[1].Kind != CodeBlock {
		t.Fatalf("code line %+v", e.doc.Lines)
	}
	edPress(e, key.NameReturn, key.ModShift)
	if len(e.doc.Lines) != 3 || e.doc.Lines[2].Kind != CodeBlock {
		t.Fatalf("second empty code line %+v", e.doc.Lines)
	}
	edPress(e, key.NameReturn, key.ModShift)
	if e.doc.Text() != "x\n" || len(e.doc.Lines) != 2 || e.doc.Lines[0].Kind != CodeBlock || e.doc.Lines[1].Kind != Para {
		t.Fatalf("leaving the code block: %q %+v", e.doc.Text(), e.doc.Lines)
	}
	e = NewEditor()
	edType(e, "```x")
	edPress(e, key.NameReturn, 0)
	if !edHas(e, EvSubmit) {
		t.Fatal("Enter in a code block did not submit")
	}

	// quotes: Enter sends, an empty quote line included
	e = NewEditor()
	edType(e, ">q")
	edPress(e, key.NameReturn, key.ModShift)
	e.events = nil
	edPress(e, key.NameReturn, 0)
	if !edHas(e, EvSubmit) || len(e.doc.Lines) != 2 || e.doc.Lines[1].Kind != Quote {
		t.Fatalf("Enter on an empty quote line: %+v %v", e.doc.Lines, e.events)
	}
	edPress(e, key.NameReturn, key.ModShift) // a second empty quote line
	if len(e.doc.Lines) != 3 || e.doc.Lines[2].Kind != Quote {
		t.Fatalf("second empty quote line %+v", e.doc.Lines)
	}
	edPress(e, key.NameReturn, key.ModShift)
	if e.doc.Text() != "q\n" || len(e.doc.Lines) != 2 || e.doc.Lines[0].Kind != Quote || e.doc.Lines[1].Kind != Para {
		t.Fatalf("leaving the quote: %q %+v", e.doc.Text(), e.doc.Lines)
	}

	// Slack's shouldInsertNewline table (xrjr): meta never, Ctrl on macOS
	// always, Ctrl elsewhere unless Shift or "Start a new line"; with that
	// pref anything; in code under enter_is_special_in_tbt all but Shift;
	// else Shift or Alt
	cases := []struct {
		meta, ctrl, shift, alt, mac, pref, pre, in, want bool
	}{
		{want: false},
		{shift: true, want: true},
		{alt: true, want: true},
		{meta: true, shift: true, want: false},
		{ctrl: true, want: true},
		{ctrl: true, shift: true, want: false},
		{ctrl: true, pref: true, want: false},
		{ctrl: true, pref: true, mac: true, want: true},
		{pref: true, want: true},
		{pre: true, in: true, want: true},
		{pre: true, in: true, shift: true, want: false},
		{pre: true, want: false},
	}
	for _, c := range cases {
		if got := insertsNewline(c.meta, c.ctrl, c.shift, c.alt, c.mac, c.pref, c.pre, c.in); got != c.want {
			t.Errorf("insertsNewline%+v = %v", c, got)
		}
	}
}

// Karim (2026-11-10): "a quote overlaps with the thingy". Slack's composer
// quote: each quote line a blockquote with padding-left 16px and the 4px
// bar (radius clamped to 2) at its left, 4px margins around a quote run,
// consecutive lines joined (margin-top -3px collapsing to 1px, padding-top
// 3px, the bar carried over the gap), and no placeholder once the line
// has a block format (Quill's isBlank).
func TestQuoteLayoutLikeSlack(t *testing.T) {
	st := DefaultEditorStyle(theme.NewShaper())
	lay := func(d *Doc) *Editor {
		e := NewEditor()
		e.SetDoc(d)
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(400, 200))}
		e.Layout(gtx, st)
		return e
	}
	quote := func(lines ...string) *Doc {
		d := NewDoc()
		d.Insert(0, strings.Join(lines, "\n"), Attr{})
		d.SetLineKind(0, len(d.Lines)-1, Quote)
		return d
	}
	para := lay(NewDoc())
	if para.lay.height != 22 || !quillBlank(NewDoc()) {
		t.Fatalf("an empty paragraph: height %d, blank %v", para.lay.height, quillBlank(NewDoc()))
	}
	e := lay(quote(""))
	if quillBlank(quote("")) {
		t.Error("the placeholder shows on an empty quote line")
	}
	p := e.lay.paras[0]
	if p.top != 4 || p.bot != 26 || e.lay.height != 30 {
		t.Errorf("an empty quote line: top %d bot %d height %d, want 4 26 30", p.top, p.bot, e.lay.height)
	}
	if x, _, _, _, _ := e.lay.caretInfo(0); x != 16 {
		t.Errorf("the caret on an empty quote line at x %d, want 16 (padding-left)", x)
	}
	e = lay(quote("first", "second"))
	p0, p1 := e.lay.paras[0], e.lay.paras[1]
	if p0.top != 4 || p0.bot != 26 || p1.top != 30 || p1.bot != 52 || e.lay.height != 56 {
		t.Errorf("two quote lines: %d-%d, %d-%d, height %d; want 4-26, 30-52, 56", p0.top, p0.bot, p1.top, p1.bot, e.lay.height)
	}
	d := quote("q")
	d.Insert(d.Len(), "\nafter", Attr{})
	d.SetLineKind(1, 1, Para)
	e = lay(d)
	if q, a := e.lay.paras[0], e.lay.paras[1]; q.bot != 26 || a.top != 30 {
		t.Errorf("a paragraph after a quote: quote ends %d, paragraph starts %d; want 26, 30", q.bot, a.top)
	}
	for _, k := range []BlockKind{Bullet, Ordered, CodeBlock, Header1} {
		d := NewDoc()
		d.SetLineKind(0, 0, k)
		if quillBlank(d) {
			t.Errorf("the placeholder shows on an empty %v line", k)
		}
	}
}

func TestBackspaceRemovesBlockFirst(t *testing.T) {
	e := NewEditor()
	edType(e, "x\n>a")
	if e.doc.Lines[1].Kind != Quote {
		t.Fatalf("lines %+v", e.doc.Lines)
	}
	edPress(e, key.NameHome, 0)
	edPress(e, key.NameDeleteBackward, 0)
	if e.doc.Text() != "x\na" || e.doc.Lines[1].Kind != Para {
		t.Fatalf("first backspace: %q %+v", e.doc.Text(), e.doc.Lines)
	}
	edPress(e, key.NameDeleteBackward, 0)
	if e.doc.Text() != "xa" || len(e.doc.Lines) != 1 {
		t.Fatalf("second backspace: %q %+v", e.doc.Text(), e.doc.Lines)
	}
}

func TestEditorMotion(t *testing.T) {
	t.Run("AtomsDeleteAsUnit", subAtomsDeleteAsUnit)
	t.Run("WordMotion", subWordMotion)
	t.Run("GraphemeStops", subGraphemeStops)
	t.Run("ListNumbers", subListNumbers)
}

func subAtomsDeleteAsUnit(t *testing.T) {
	e := NewEditor()
	edType(e, "hi @ka")
	e.InsertAtom(3, 6, &Atom{Kind: AtomUser, ID: "U1", Text: "@karim"})
	if e.doc.Text() != "hi @karim " || e.caret != 5 {
		t.Fatalf("insert atom: %q caret %d", e.doc.Text(), e.caret)
	}
	edPress(e, key.NameDeleteBackward, 0) // the trailing space
	edPress(e, key.NameDeleteBackward, 0) // the whole atom
	if e.doc.Text() != "hi " {
		t.Fatalf("after deletes: %q", e.doc.Text())
	}
	// Word motion treats an atom as one word.
	d := NewDoc()
	p := d.Insert(0, "a ", Attr{})
	p = d.InsertAtom(p, &Atom{Kind: AtomEmoji, ID: "smile", Text: ":smile:"})
	d.Insert(p, "b", Attr{})
	if got := edWordLeft(d, 3); got != 2 {
		t.Fatalf("word left over atom %d", got)
	}
	if got := edWordRight(d, 2); got != 3 {
		t.Fatalf("word right over atom %d", got)
	}
}

func subWordMotion(t *testing.T) {
	d := NewDoc()
	d.Insert(0, "foo bar.baz\nqux", Attr{})
	right := []int{3, 7, 8, 11, 12, 15}
	p := 0
	for _, want := range right {
		p = edWordRight(d, p)
		if p != want {
			t.Fatalf("word right: got %d want %d", p, want)
		}
	}
	left := []int{12, 11, 8, 7, 4, 0}
	for _, want := range left {
		p = edWordLeft(d, p)
		if p != want {
			t.Fatalf("word left: got %d want %d", p, want)
		}
	}
	if lo, hi := edWordAt(d, 5); lo != 4 || hi != 7 {
		t.Fatalf("word at: %d %d", lo, hi)
	}
	if lo, hi := edWordAt(d, 3); lo != 0 || hi != 3 {
		t.Fatalf("word at end of word: %d %d", lo, hi)
	}

	e := NewEditor()
	edType(e, "foo bar")
	edPress(e, key.NameDeleteBackward, key.ModShortcutAlt)
	if e.doc.Text() != "foo " {
		t.Fatalf("ctrl+backspace: %q", e.doc.Text())
	}
	edPress(e, key.NameLeftArrow, key.ModShortcutAlt)
	if e.caret != 0 {
		t.Fatalf("ctrl+left: %d", e.caret)
	}
	edPress(e, key.NameRightArrow, key.ModShortcutAlt|key.ModShift)
	if a, c := e.Selection(); a != 0 || c != 3 {
		t.Fatalf("ctrl+shift+right: %d %d", a, c)
	}
}

func subGraphemeStops(t *testing.T) {
	e := NewEditor()
	edType(e, "aé")
	edPress(e, key.NameLeftArrow, 0)
	if e.caret != 1 {
		t.Fatalf("left over combining mark: %d", e.caret)
	}
	edPress(e, key.NameRightArrow, 0)
	edPress(e, key.NameDeleteBackward, 0)
	if e.doc.Text() != "a" {
		t.Fatalf("backspace grapheme: %q", e.doc.Text())
	}
	d := NewDoc()
	d.Insert(0, "\U0001F1EB\U0001F1F7\U0001F1E9\U0001F1EA", Attr{}) // two flags
	if got := edNextStop(d, 0); got != 2 {
		t.Fatalf("flag stop %d", got)
	}
	if got := edPrevStop(d, 4); got != 2 {
		t.Fatalf("flag prev stop %d", got)
	}
}

func TestPendingStyleAndShortcuts(t *testing.T) {
	e := NewEditor()
	edPress(e, "B", key.ModShortcut)
	if e.ActiveStyle()&Bold == 0 {
		t.Fatal("pending bold not reported")
	}
	edType(e, "ab")
	if !e.doc.HasStyle(0, 2, Bold) {
		t.Fatalf("typed text not bold: %v", edStyles(e.doc))
	}
	edPress(e, "B", key.ModShortcut)
	edType(e, "c")
	if e.doc.Attrs[2].Style&Bold != 0 {
		t.Fatal("bold not toggled off")
	}
	// Moving the caret drops the pending style.
	edPress(e, "I", key.ModShortcut)
	edPress(e, key.NameLeftArrow, 0)
	edPress(e, key.NameRightArrow, 0)
	if e.ActiveStyle()&Italic != 0 {
		t.Fatal("pending style survived a caret move")
	}

	// With a selection, styles toggle on it.
	edPress(e, "A", key.ModShortcut)
	edPress(e, "X", key.ModShortcut|key.ModShift)
	if !e.doc.HasStyle(0, 3, Strike) || e.ActiveStyle()&Strike == 0 {
		t.Fatal("strike on selection")
	}
	edPress(e, "C", key.ModShortcut|key.ModShift)
	if !e.doc.HasStyle(0, 3, Code) {
		t.Fatal("code on selection")
	}

	// Block shortcuts: X11 names ("&") and others ("8"+Shift).
	edPress(e, "&", key.ModShortcut|key.ModShift)
	if e.ActiveBlock() != Ordered {
		t.Fatalf("ordered: %v", e.ActiveBlock())
	}
	edPress(e, "8", key.ModShortcut|key.ModShift)
	if e.ActiveBlock() != Bullet {
		t.Fatalf("bullet: %v", e.ActiveBlock())
	}
	// on a list line the quote is the list's border (setBlockQuoteOnLine:
	// formatLine "border" "1"); a second press takes it off
	edPress(e, "(", key.ModShortcut|key.ModShift)
	if l := e.doc.Lines[0]; e.ActiveBlock() != Bullet || !l.Quoted {
		t.Fatalf("quote on a list: %v %+v", e.ActiveBlock(), l)
	}
	edPress(e, "(", key.ModShortcut|key.ModShift)
	if e.doc.Lines[0].Quoted {
		t.Fatal("the second quote press left the border")
	}
	edPress(e, key.NameEscape, 0)
	e.SetBlock(Para)
	edPress(e, "(", key.ModShortcut|key.ModShift)
	if e.ActiveBlock() != Quote {
		t.Fatalf("quote: %v", e.ActiveBlock())
	}
	edPress(e, "C", key.ModShortcut|key.ModShift|key.ModAlt)
	if e.ActiveBlock() != CodeBlock || !e.doc.Lines[0].Quoted {
		t.Fatalf("code block on a quote: %v %+v, want a quoted code line", e.ActiveBlock(), e.doc.Lines[0])
	}
	e.events = nil
	edPress(e, "U", key.ModShortcut|key.ModShift)
	if !edHas(e, EvLinkDialog) {
		t.Fatal("link dialog")
	}
	edPress(e, "Z", key.ModShortcut)
	if e.ActiveBlock() != Quote {
		t.Fatalf("undo block: %v", e.ActiveBlock())
	}
	edPress(e, "Y", key.ModShortcut)
	if e.ActiveBlock() != CodeBlock {
		t.Fatalf("redo block: %v", e.ActiveBlock())
	}
}

func TestEditorInput(t *testing.T) {
	t.Run("EventsAndIntercept", subEventsAndIntercept)
	t.Run("IMEEditsFollowRealSelection", subIMEEditsFollowRealSelection)
	t.Run("UndoCoalescing", subUndoCoalescing)
}

func subEventsAndIntercept(t *testing.T) {
	e := NewEditor()
	edPress(e, key.NameUpArrow, 0)
	if !edHas(e, EvEditLast) {
		t.Fatal("Up in an empty editor")
	}
	e.events = nil
	edPress(e, key.NameEscape, 0)
	if !edHas(e, EvCancel) {
		t.Fatal("Escape")
	}
	var got []key.Name
	e.Intercept = func(n key.Name, m key.Modifiers) bool { got = append(got, n); return n == key.NameReturn }
	e.events = nil
	edPress(e, key.NameReturn, 0)
	edPress(e, "B", key.ModShortcut)
	if edHas(e, EvSubmit) || len(got) != 1 {
		t.Fatalf("intercept: %v %v", e.events, got)
	}
	edType(e, "ab")
	if n := len(e.events); n != 1 || e.events[0].Kind != EvChange {
		t.Fatalf("EvChange not coalesced: %v", e.events)
	}
	v := e.Version()
	e.ToggleStyle(Italic) // pending only: no content change
	if e.Version() != v {
		t.Fatal("pending toggle changed the version")
	}
	if ev, ok := e.pop(); !ok || ev.Kind != EvChange {
		t.Fatal("pop")
	}
}

func TestCopyPasteKeepsFormatting(t *testing.T) {
	gtx := layout.Context{}
	e := NewEditor()
	edType(e, "hi")
	e.SetSelection(0, 2)
	e.ToggleStyle(Bold)
	if !e.copySel(gtx) || e.clipText != "hi" {
		t.Fatal("copy")
	}
	e.SetSelection(0, 0)
	e.paste("hi")
	if e.doc.Text() != "hihi" || !e.doc.HasStyle(0, 4, Bold) {
		t.Fatalf("rich paste: %q %v", e.doc.Text(), edStyles(e.doc))
	}
	e.SetSelection(0, 0)
	e.paste("zz") // foreign text: plain
	if e.doc.Text() != "zzhihi" || e.doc.HasStyle(0, 2, Bold) {
		t.Fatalf("plain paste: %q %v", e.doc.Text(), edStyles(e.doc))
	}

	// A URL pasted over a selection links it.
	e.SetSelection(2, 4)
	e.paste("https://example.com/x")
	if e.doc.Text() != "zzhihi" {
		t.Fatalf("url paste replaced text: %q", e.doc.Text())
	}
	if s, en, u := e.doc.LinkAt(3); s != 2 || en != 4 || u != "https://example.com/x" {
		t.Fatalf("link %d %d %q", s, en, u)
	}

	// Cut.
	e.SetSelection(0, 2)
	edPress(e, "X", key.ModShortcut)
	if e.doc.Text() != "hihi" || e.clipText != "zz" {
		t.Fatalf("cut: %q clip %q", e.doc.Text(), e.clipText)
	}
}

func TestSetLink(t *testing.T) {
	e := NewEditor()
	edType(e, "hello there")
	e.SetSelection(0, 5)
	e.SetLink("hello", "https://a.example")
	if _, _, u := e.doc.LinkAt(2); u != "https://a.example" || e.doc.Text() != "hello there" {
		t.Fatalf("link selection: %q %q", u, e.doc.Text())
	}
	if !e.ActiveLink() {
		t.Fatal("active link")
	}
	// Collapsed caret inside the link edits it.
	e.SetSelection(2, 2)
	e.SetLink("hey", "https://b.example")
	if e.doc.Text() != "hey there" {
		t.Fatalf("edit link: %q", e.doc.Text())
	}
	if s, en, u := e.doc.LinkAt(1); s != 0 || en != 3 || u != "https://b.example" {
		t.Fatalf("edited link %d %d %q", s, en, u)
	}
	// Typing right after a link doesn't extend it.
	edType(e, "!")
	if e.doc.Attrs[3].Link != "" {
		t.Fatal("link extended")
	}
}

func subIMEEditsFollowRealSelection(t *testing.T) {
	// The window computes edit ranges from its own model; after the
	// autoformat removes the markers our caret is two runes earlier.
	e := NewEditor()
	for i, r := range "*b*x" {
		e.onEdit(key.EditEvent{Range: key.Range{Start: i, End: i}, Text: string(r)})
	}
	if e.doc.Text() != "bx" || !e.doc.HasStyle(0, 1, Bold) || e.doc.HasStyle(1, 2, Bold) {
		t.Fatalf("text %q styles %v", e.doc.Text(), edStyles(e.doc))
	}
	// An explicit range (composition replacement) is honoured.
	e.onEdit(key.EditEvent{Range: key.Range{Start: 0, End: 1}, Text: "B"})
	if e.doc.Text() != "Bx" {
		t.Fatalf("replace: %q", e.doc.Text())
	}
}

func subListNumbers(t *testing.T) {
	cases := []struct {
		n, indent int
		want      string
	}{
		{1, 0, "1."}, {12, 0, "12."}, {2, 1, "b."}, {27, 1, "aa."}, {4, 2, "iv."}, {3, 3, "3."},
	}
	for _, c := range cases {
		if got := tlListNumber(c.n, c.indent); got != c.want {
			t.Errorf("%d/%d: %q", c.n, c.indent, got)
		}
	}
	l := &tlLayout{paras: []tlPara{
		{kind: Ordered}, {kind: Ordered}, {kind: Bullet, indent: 1}, {kind: Ordered}, {kind: Para}, {kind: Ordered},
	}}
	l.numberLists()
	want := []int{1, 2, 0, 3, 0, 1}
	for i, p := range l.paras {
		if p.num != want[i] {
			t.Fatalf("para %d num %d want %d", i, p.num, want[i])
		}
	}
}

// Advanced > "When typing code with ```, Enter should not send the
// message" (enter_is_special_in_tbt): Enter adds a line, Shift+Enter sends.
func subEnterIsSpecialInCode(t *testing.T) {
	t.Cleanup(uipref.Reset)
	uipref.Set(store.Prefs{EnterIsSpecial: true})
	e := NewEditor()
	edType(e, "```x")
	e.events = nil
	edPress(e, key.NameReturn, 0)
	if edHas(e, EvSubmit) || len(e.doc.Lines) != 2 || e.doc.Lines[1].Kind != CodeBlock {
		t.Fatalf("Enter in code: submit=%v lines %+v", edHas(e, EvSubmit), e.doc.Lines)
	}
	edPress(e, key.NameReturn, key.ModShift)
	if !edHas(e, EvSubmit) {
		t.Fatal("Shift+Enter in code didn't send")
	}
	// outside code Enter still sends
	e = NewEditor()
	edType(e, "hi")
	edPress(e, key.NameReturn, 0)
	if !edHas(e, EvSubmit) {
		t.Fatal("Enter in a paragraph didn't send")
	}
}

// Advanced > "When writing a message, press Enter to… Start a new line"
// (msg_input_send_btn): Enter adds a line, Mod+Enter sends.
func TestSendOnModEnter(t *testing.T) {
	t.Cleanup(uipref.Reset)
	uipref.Set(store.Prefs{SendOnModEnter: true})
	e := NewEditor()
	edType(e, "hi")
	e.events = nil
	edPress(e, key.NameReturn, 0)
	if edHas(e, EvSubmit) || len(e.doc.Lines) != 2 {
		t.Fatalf("Enter: submit=%v lines %d", edHas(e, EvSubmit), len(e.doc.Lines))
	}
	edPress(e, key.NameReturn, key.ModShortcut)
	if !edHas(e, EvSubmit) {
		t.Fatal("Mod+Enter didn't send")
	}
	uipref.Set(store.Prefs{})
	e = NewEditor()
	edType(e, "hi")
	edPress(e, key.NameReturn, 0)
	if !edHas(e, EvSubmit) {
		t.Fatal("Enter didn't send with the pref off")
	}
}

// setEditorTrailingSpace turns Windows' trailing whitespace on a double
// click's word (edSelectTrailingSpace) on or off for the test.
func setEditorTrailingSpace(t *testing.T, on bool) {
	t.Helper()
	old := edSelectTrailingSpace
	edSelectTrailingSpace = on
	t.Cleanup(func() { edSelectTrailingSpace = old })
}

// The composer is editable text in Slack (a contenteditable), so its
// clicks select as Blink's SelectionController does there: 2 a word (on
// Windows with the whitespace after it, settings.json5
// selectTrailingWhitespaceEnabled), 3 and more the paragraph with its
// break (selection_adjuster.cc kParagraph). Taps select words here too:
// multi-click selection from touch is allowed in editable text.

// edPoint is the window point in the middle of rune i of the composer's
// text.
func edPoint(c *Composer, i int) image.Point {
	a, b := c.ed.PosRect(i), c.ed.PosRect(i+1)
	org := c.Origin.Add(c.ui.InputOffset()).Add(image.Pt(0, c.top))
	return image.Pt((a.Min.X+b.Min.X)/2, (a.Min.Y+a.Max.Y)/2).Add(org)
}

func edClicksEnv(t *testing.T, text string) (*plusEnv, *Composer) {
	t.Helper()
	e := newPlusEnv(t)
	c := e.open(tChGen, "")
	d := NewDoc()
	d.Insert(0, text, Attr{})
	c.ed.SetDoc(d)
	e.frame()
	e.frame()
	return e, c
}

func TestEditorTripleClickTakesParagraphBreak(t *testing.T) {
	e, c := edClicksEnv(t, "hello brave world\nsecond line")
	p := edPoint(c, 7)
	t0 := e.ptr
	for i := range 3 {
		e.queueAt(p, t0+time.Duration(i)*100*time.Millisecond, 30*time.Millisecond)
		e.frame()
	}
	e.frame()
	e.ptr = t0 + time.Second
	if got := c.ed.SelectedText(); got != "hello brave world\n" {
		t.Errorf("triple click selected %q, want the paragraph with its break", got)
	}
}

func TestEditorTrailingSpaceOnWindows(t *testing.T) {
	setEditorTrailingSpace(t, true)
	e, c := edClicksEnv(t, "hello brave world")
	p := edPoint(c, 8)
	t0 := e.ptr
	for i := range 2 {
		e.queueAt(p, t0+time.Duration(i)*100*time.Millisecond, 30*time.Millisecond)
		e.frame()
	}
	e.frame()
	e.ptr = t0 + time.Second
	if got := c.ed.SelectedText(); got != "brave " {
		t.Errorf("a double click with Windows' trailing whitespace selected %q, want \"brave \"", got)
	}
}

// KeepFocus bridges a few frames without the editor (a plugin's tree
// skipping it once), not two seconds of it: an editor that stays off the
// screen for longer than keepFor and keepFrames frames lets go of the
// focus. Release (its conversation left the screen) lets go at the end of
// the next frame, unless that frame drew it anyway, and what is typed
// afterwards isn't kept for it.
func TestKeepFocusLetsGoOfUndrawnEditors(t *testing.T) {
	var r input.Router
	var ops op.Ops
	st := DefaultEditorStyle(theme.NewShaper())
	now := time.Now()
	ed := NewEditor()
	gtx := func() layout.Context {
		return layout.Context{Ops: &ops, Source: r.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(600, 120))}
	}
	frame := func(draw bool, step time.Duration) {
		now = now.Add(step)
		ops.Reset()
		g := gtx()
		if draw {
			ed.Layout(g, st)
		}
		KeepFocus(g)
		r.Frame(&ops)
	}
	focus := func() {
		t.Helper()
		frame(true, 16*time.Millisecond)
		ed.Focus(gtx())
		frame(true, 16*time.Millisecond)
		frame(true, 16*time.Millisecond)
		if !r.Source().Focused(ed) {
			t.Fatal("the editor didn't take the focus")
		}
	}
	text := func() string { return ed.Doc().Text() }

	focus()
	for range keepFrames {
		frame(false, 16*time.Millisecond) // a glitch: a few frames without it
	}
	if !r.Source().Focused(ed) {
		t.Fatal("the focus went over a few missed frames")
	}
	frame(true, 16*time.Millisecond)

	// off the screen for good, with no Release: gone well before 2 s
	for range keepFrames + 2 {
		frame(false, 100*time.Millisecond)
	}
	if r.Source().Focused(ed) {
		t.Fatal("an editor off the screen for 600 ms and 6 frames still has the focus (KeepFocus held it)")
	}

	// released: the next frame lets go, and typing then goes nowhere
	focus()
	Release(ed)
	frame(false, 16*time.Millisecond)
	if r.Source().Focused(ed) {
		t.Fatal("a released editor kept the focus")
	}
	r.Queue(key.EditEvent{Text: "typed-elsewhere"})
	frame(false, 16*time.Millisecond)
	frame(true, 16*time.Millisecond)
	frame(true, 16*time.Millisecond)
	if strings.Contains(text(), "typed-elsewhere") {
		t.Errorf("text typed after the release landed in the released editor: %q", text())
	}

	// released while it is still drawn (another pane shows it): it keeps
	// the focus
	focus()
	Release(ed)
	frame(true, 16*time.Millisecond)
	if !r.Source().Focused(ed) {
		t.Fatal("a released editor drawn in that frame lost the focus")
	}

	// slow frames: 4 missed frames 100 ms apart are past keepFor, but the
	// hold lasts keepFrames frames whatever the clock says
	frame(true, 16*time.Millisecond)
	for range keepFrames {
		frame(false, 100*time.Millisecond)
	}
	if !r.Source().Focused(ed) {
		t.Fatal("the focus went over 4 slow missed frames (keepFrames)")
	}
	frame(true, 16*time.Millisecond)

	// a glitch: what was typed while the editor missed a frame lands in it
	// when it's back
	r.Queue(key.EditEvent{Text: "glitch-typing"})
	frame(false, 16*time.Millisecond)
	frame(true, 16*time.Millisecond)
	frame(true, 16*time.Millisecond)
	if !strings.Contains(text(), "glitch-typing") {
		t.Errorf("text typed over a glitch frame didn't reach the editor: %q", text())
	}

	// a hold that ends without the editor back drops what it read: drawn
	// again later, it doesn't replay text typed while nobody saw it
	r.Queue(key.EditEvent{Text: "hidden-typing"})
	for range keepFrames + 2 {
		frame(false, 100*time.Millisecond)
	}
	if r.Source().Focused(ed) {
		t.Fatal("the hold didn't end")
	}
	frame(true, 16*time.Millisecond)
	frame(true, 16*time.Millisecond)
	if strings.Contains(text(), "hidden-typing") {
		t.Errorf("text typed during a hold that ended came back in the editor: %q", text())
	}
}
