package composer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
)

// The composer's paste hook into Slack's clipboard (hooks.go, taut.go),
// for the prepared-paste tests.

func setPreparePaste(f func(kind string, src *Doc, formats map[string]any) *Doc) (restore func()) {
	prev := PreparePaste
	PreparePaste = f
	return func() { PreparePaste = prev }
}

func pasteHookOn() bool { return PreparePaste != nil }

func setTautKind(ed *Editor, kind string) { ed.TautKind = func() string { return kind } }

func focusComposer(kind string, on bool) {
	if ComposerFocus != nil {
		ComposerFocus(kind, on)
	}
}

func throughDelta(src *Doc, prepare func(ops json.RawMessage) (json.RawMessage, bool)) *Doc {
	return pasteThroughDelta(src, prepare)
}

// A paste whose files go to the composer (filePaste) inserts none of its
// text, as Slack's useUploadPastedFiles preventDefaults it: Finder's ⌘C
// puts the files' names on the pasteboard as plain text. Without files,
// or when the probe answers too late, the text goes in as before.
func TestPasteTextWaitsForFiles(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	at := func(d time.Duration) layout.Context { return layout.Context{Now: t0.Add(d)} }
	names := "notes.txt\rphoto.png"

	// The probe took files: no text, whether it answered before the text
	// arrived or after.
	for _, early := range []bool{true, false} {
		e := NewEditor()
		e.richRead, e.filesRead = &clipRead{done: make(chan struct{})}, newFilePaste()
		close(e.richRead.done)
		if early {
			e.filesRead.decide(true)
		}
		e.receivePaste(at(0), names)
		if !early {
			if e.pendPaste == nil {
				t.Fatal("the text didn't wait for the file probe")
			}
			e.flushPaste(at(50 * time.Millisecond))
			e.filesRead.decide(true)
			e.flushPaste(at(60 * time.Millisecond))
		}
		if !e.doc.Empty() || e.pendPaste != nil || e.filesRead != nil {
			t.Errorf("early %v: files pasted text %q (pending %v)", early, e.doc.Text(), e.pendPaste != nil)
		}
	}

	// No files: the text, after the probe said so.
	e := NewEditor()
	e.filesRead = newFilePaste()
	e.receivePaste(at(0), "just text")
	if !e.doc.Empty() {
		t.Fatal("pasted before the file probe answered")
	}
	e.filesRead.decide(false)
	e.flushPaste(at(10 * time.Millisecond))
	phCheck(t, "no files", e.doc, "p just text")

	// A probe that never answers holds the text for clipFilesWait.
	e = NewEditor()
	e.filesRead = newFilePaste()
	e.receivePaste(at(0), "late")
	e.flushPaste(at(clipFilesWait - time.Millisecond))
	if !e.doc.Empty() {
		t.Fatal("pasted before clipFilesWait")
	}
	e.flushPaste(at(clipFilesWait))
	phCheck(t, "probe timed out", e.doc, "p late")

	// No probe (a field without files, or one already running): at once.
	e = NewEditor()
	e.receivePaste(at(0), "now")
	phCheck(t, "no probe", e.doc, "p now")

	// The first answer wins.
	f := newFilePaste()
	f.decide(true)
	f.decide(false)
	if took, done := f.result(); !took || !done {
		t.Errorf("result %v, %v after decide(true), decide(false)", took, done)
	}
}

// A cut, then a paste in the same frame (input sent at once: SendInput,
// AutoHotkey's Send ^x^v, a remote-control tool): the paste is the cut
// text. Gio writes the clipboard only after the frame, so a read started
// in it would take what the clipboard held before; Windows' one-session
// read (pasteSnap) did, and pasted the old clipboard (quote-paste-3's
// review). Here every press is one frame's (layout.Context{}), and the
// system clipboard isn't there at all, so only the editor's own copy can
// paste. Nor does a file probe start for it (EvPasted), which would read
// the old clipboard's files or picture.
func TestPasteInTheFrameOfACut(t *testing.T) {
	e := NewEditor()
	edType(e, "moved words")
	edPress(e, "A", key.ModShortcut)
	edPress(e, "X", key.ModShortcut)
	if got := e.doc.Text(); got != "" {
		t.Fatalf("after the cut the composer holds %q", got)
	}
	e.events = nil
	edPress(e, "V", key.ModShortcut)
	if got := e.doc.Text(); got != "moved words" {
		t.Errorf("a paste in the cut's frame pasted %q, want the cut %q", got, "moved words")
	}
	if edHas(e, EvPasted) {
		t.Error("a file probe started for the editor's own copy")
	}

	// into a quote started in that frame: the quote's line, as Slack's
	// own copy pastes
	e = NewEditor()
	edType(e, "quoted words")
	edPress(e, "A", key.ModShortcut)
	edPress(e, "C", key.ModShortcut)
	edPress(e, key.NameRightArrow, 0)
	e.newline()
	e.ToggleBlock(Quote)
	edPress(e, "V", key.ModShortcut)
	if got := e.doc.Text(); !strings.HasPrefix(got, "quoted words\nquoted words") || len(e.doc.Lines) < 2 || e.doc.Lines[1].Kind != Quote {
		t.Errorf("a copy pasted into a quote in its frame: %q, lines %+v; want the copy on the quote's line", got, e.doc.Lines)
	}
}

// jsJSON re-encodes Go's JSON the way QuickJS's JSON.stringify writes it:
// & < > as they are, where Go escapes them (& < >).
func jsJSON(t *testing.T, ops json.RawMessage) json.RawMessage {
	t.Helper()
	var v any
	if err := json.Unmarshal(ops, &v); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return bytes.TrimSpace(b.Bytes())
}

// cleaned is what a plugin like Clear URLs answers for ops, written as
// QuickJS writes them: utm_source=x gone from every text and link, and
// whether that changed anything (Taut's JS answers null for the same ops).
func cleaned(t *testing.T, ops json.RawMessage) (json.RawMessage, bool) {
	in := jsJSON(t, ops)
	out := json.RawMessage(strings.ReplaceAll(string(in), "utm_source=x&", ""))
	return out, !bytes.Equal(out, in)
}

const partyParrot = "https://emoji.slack-edge.com/T0266FRGM/partyparrot/1.gif"

// pasteDoc is a paste with what a Quill delta doesn't carry or Go escapes:
// & < > in its text, a custom emoji with its image, an Unlink run, a link
// Clear URLs cleans, a list line, and the quoteTail of Slack's copy.
func pasteDoc() *Doc {
	d := NewDoc()
	end := d.Insert(0, "R&D <b> -> ", Attr{})
	end = d.InsertAtom(end, &Atom{Kind: AtomEmoji, ID: "partyparrot", Text: ":partyparrot:", URL: partyParrot})
	end = d.Insert(end, " ", Attr{})
	end = d.Insert(end, "https://example.com/?a=1&b=2", Attr{Style: Unlink})
	end = d.Insert(end, " see ", Attr{})
	start := end
	end = d.Insert(end, "https://example.com/?utm_source=x&id=7", Attr{})
	d.SetLink(start, end, "https://example.com/?utm_source=x&id=7")
	d.Insert(end, "\nsecond line && more", Attr{})
	d.Lines[1].Kind = Bullet
	d.quoteTail = true
	return d
}

// docIndex is where s starts in d's runes, or -1.
func docIndex(d *Doc, s string) int {
	want := []rune(s)
	for i := 0; i+len(want) <= len(d.Runes); i++ {
		if slices.Equal(d.Runes[i:i+len(want)], want) {
			return i
		}
	}
	return -1
}

// atomURLs is every emoji atom's image URL in d.
func atomURLs(d *Doc) []string {
	var out []string
	for _, a := range d.Attrs {
		if a.Atom != nil && a.Atom.Kind == AtomEmoji {
			out = append(out, a.Atom.URL)
		}
	}
	return out
}

// keptAndCleaned checks that got is pasteDoc's paste with its link
// cleaned, after prefix: its emoji's image, its Unlink run and the
// cleaned link kept, quoteTail as tail, and its lines when lines is set.
func keptAndCleaned(t *testing.T, what string, got *Doc, prefix string, tail, lines bool) {
	t.Helper()
	if got == nil {
		t.Errorf("%s: no Doc back", what)
		return
	}
	if want := prefix + strings.Replace(pasteDoc().Text(), "utm_source=x&", "", 1); got.Text() != want {
		t.Errorf("%s: text %q, want %q", what, got.Text(), want)
	}
	if u := atomURLs(got); len(u) != 1 || u[0] != partyParrot {
		t.Errorf("%s: the custom emoji's image: %q, want %s", what, u, partyParrot)
	}
	if i := docIndex(got, "https://example.com/?a=1&b=2"); i < 0 || got.Attrs[i].Style&Unlink == 0 || got.Attrs[i].Link != "" {
		t.Errorf("%s: the Unlink run lost its Unlink (at %d)", what, i)
	}
	if i := docIndex(got, "https://example.com/?id=7"); i < 0 || got.Attrs[i].Link != "https://example.com/?id=7" {
		t.Errorf("%s: the cleaned link isn't linked to itself (at %d)", what, i)
	}
	if got.quoteTail != tail {
		t.Errorf("%s: quoteTail %v, want %v", what, got.quoteTail, tail)
	}
	if lines && (len(got.Lines) != 2 || got.Lines[0].Kind != Para || got.Lines[1].Kind != Bullet) {
		t.Errorf("%s: lines %+v, want a paragraph and a bullet", what, got.Lines)
	}
}

// A paste a plugin hands back as it was goes in as it was, whatever JSON
// escaping its ops crossed: Go escapes & < > where QuickJS doesn't, and
// comparing bytes called it changed and rebuilt it from the ops, losing
// what they don't carry (the Unlink, the custom emoji's image, quoteTail).
// A plugin that changes one op gets only that op rebuilt; one that
// reshapes the delta gets it read back whole, still with those.
func TestPasteUnchangedOpsKeepTheirDoc(t *testing.T) {
	src := pasteDoc()
	if d := throughDelta(src.Clone(), func(ops json.RawMessage) (json.RawMessage, bool) {
		out := jsJSON(t, ops)
		return out, !bytes.Equal(out, ops) // its bytes differ: & < >
	}); d != nil {
		t.Errorf("an untouched paste with & < > came back rebuilt as %q (emoji %q): it must go in as it was", d.Text(), atomURLs(d))
	}

	got := throughDelta(src.Clone(), func(ops json.RawMessage) (json.RawMessage, bool) { return cleaned(t, ops) })
	keptAndCleaned(t, "a link cleaned", got, "", true, true)

	got = throughDelta(src.Clone(), func(ops json.RawMessage) (json.RawMessage, bool) {
		out, _ := cleaned(t, ops)
		return json.RawMessage(`[{"insert":"> "},` + string(out[1:])), true // an op more
	})
	keptAndCleaned(t, "the delta reshaped", got, "> ", true, true)
}

// A large paste a plugin changes is read back in linear time and memory,
// when it changed some of the ops and when it reshaped the delta (read
// back whole): Delta.push merging a run of plain lines one op at a time
// copied the whole run for each, GBs for a paste of 5,000 lines, all on
// the UI goroutine.
func TestPasteRebuildIsLinear(t *testing.T) {
	const lines = 5000
	var b strings.Builder
	for i := range lines {
		fmt.Fprintf(&b, "line %04d https://example.com/?utm_source=x&n=%04d tail\n", i, i)
	}
	src := NewDoc()
	src.Insert(0, b.String(), Attr{})
	runes := src.Len()
	for _, c := range []struct {
		name    string
		prepare func(ops json.RawMessage) (json.RawMessage, bool)
	}{
		{"some ops changed", func(ops json.RawMessage) (json.RawMessage, bool) { return cleaned(t, ops) }},
		{"the delta reshaped", func(ops json.RawMessage) (json.RawMessage, bool) {
			out, _ := cleaned(t, ops)
			return json.RawMessage(`[{"insert":"> "},` + string(out[1:])), true
		}},
	} {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		got := throughDelta(src, c.prepare)
		took := time.Since(start)
		runtime.ReadMemStats(&after)
		if got == nil || !strings.Contains(got.Text(), "line 4999 https://example.com/?n=4999 tail") || strings.Contains(got.Text(), "utm_") {
			t.Errorf("%s: the paste wasn't read back", c.name)
			continue
		}
		alloc := after.TotalAlloc - before.TotalAlloc
		t.Logf("%s: %d runes, %.1f MB allocated, %v", c.name, runes, float64(alloc)/(1<<20), took)
		// about 200 bytes a rune: the ops as JSON both ways (Go maps), the
		// Docs; a read quadratic in the lines took 4 GB here
		if limit := uint64(runes) * 600; alloc > limit {
			t.Errorf("%s: %.1f MB allocated for a %d-rune paste, past %.1f MB: its read back isn't linear", c.name, float64(alloc)/(1<<20), runes, float64(limit)/(1<<20))
		}
	}
}

// Only the editors that are Texty's Quill in Slack paste through a
// clipboard plugin, each with its kind: one that isn't (a canvas's or a
// list cell's, Quip's editor in Slack) pastes as it is, never as a
// channel composer's paste; the topic input's paste is "other".
func TestPasteHookOnlyInTextyInputs(t *testing.T) {
	var kinds []string
	t.Cleanup(setPreparePaste(func(kind string, src *Doc, formats map[string]any) *Doc {
		kinds = append(kinds, kind)
		return nil
	}))
	ed := NewEditor() // no TautKind: a canvas's or a list cell's
	ed.paste("https://example.com/?utm_source=x")
	if len(kinds) != 0 {
		t.Errorf("an editor that isn't a Texty input pasted through the clipboard as %q", kinds)
	}
	ed = NewEditor()
	setTautKind(ed, "thread")
	ed.paste("https://example.com/?utm_source=x")
	in := newTestTexty("")
	in.ed.paste("https://example.com/?utm_source=x")
	if strings.Join(kinds, ",") != "thread,other" {
		t.Errorf("a thread composer's paste and the topic input's reached the clipboard as %q, want thread, other", kinds)
	}
}

// The composer's own copy (Texty's slack/texty clipboard) and a rich HTML
// paste go through a clipboard plugin as Slack's pastes do, and keep what
// it left: the own copy its emoji's image and its Unlink, the HTML its
// formats, both the link it cleaned. An HTML paste it leaves goes in as
// it does without a plugin.
func TestPasteOwnCopyAndRichThroughClipboard(t *testing.T) {
	var asked, answer *Doc
	t.Cleanup(setPreparePaste(func(kind string, src *Doc, formats map[string]any) *Doc {
		asked = src
		answer = throughDelta(src, func(ops json.RawMessage) (json.RawMessage, bool) { return cleaned(t, ops) })
		return answer
	}))
	ed := NewEditor()
	setTautKind(ed, "channel")
	src := pasteDoc()
	sl := src.Slice(0, src.Len()) // what copySel keeps for the editor's own paste
	ed.clipText, ed.clipDoc = sl.copyText(), sl
	ed.paste(ed.clipText)
	if asked == nil || len(atomURLs(asked)) != 1 {
		t.Fatalf("the hook wasn't asked with the own copy (%v)", asked)
	}
	keptAndCleaned(t, "the own copy's answer", answer, "", false, false)
	keptAndCleaned(t, "the own copy pasted", ed.Doc(), "", false, false)

	// a link with its own text (one whose text is its URL pastes as text,
	// phDropAutoLinks)
	const html = `<b>R&amp;D &lt;b&gt;</b> see <a href="https://example.com/?utm_source=x&amp;id=7">the docs</a>`
	ed = NewEditor()
	setTautKind(ed, "channel")
	ed.pasteHTML("R&D <b> see the docs", html)
	rich := ed.Doc()
	if want := "R&D <b> see the docs"; rich.Text() != want {
		t.Errorf("rich paste: %q, want %q", rich.Text(), want)
	}
	if i := docIndex(rich, "R&D <b>"); i < 0 || rich.Attrs[i].Style&Bold == 0 || rich.Attrs[i+6].Style&Bold == 0 {
		t.Errorf("rich paste: the bold run lost its bold (at %d)", i)
	}
	if i := docIndex(rich, "the docs"); i < 0 || rich.Attrs[i].Link != "https://example.com/?id=7" || rich.Attrs[i+7].Link != "https://example.com/?id=7" {
		t.Errorf("rich paste: the link isn't the cleaned one (at %d)", i)
	}

	const left = `<b>a &amp; b</b> -&gt; <i>c &lt; d</i> <a href="https://example.com/?a=1&amp;b=2">x</a>`
	want := NewEditor() // not a composer's: no hook
	want.pasteHTML("a & b -> c < d x", left)
	ed = NewEditor()
	setTautKind(ed, "channel")
	ed.pasteHTML("a & b -> c < d x", left)
	if !docsEqual(ed.Doc(), want.Doc()) {
		t.Errorf("an HTML paste the plugin left went in as %q %+v, want %q %+v", ed.Doc().Text(), ed.Doc().Attrs, want.Doc().Text(), want.Doc().Attrs)
	}
}

// Every paste goes through Slack's clipboard's preparePastedDelta when a
// plugin patched it (PreparePaste) with the caret's formats, and what it
// returns is what goes in: rich text, a plain paste, and the composer's
// own copy. Into code its formats say so. A hook that leaves the paste
// (nil) leaves it as it was.
func TestPastePreparedByPlugin(t *testing.T) {
	const dirty, clean = "see https://example.com/?utm_source=x&id=7", "see https://example.com/?id=7"
	var calls []string
	t.Cleanup(setPreparePaste(func(kind string, src *Doc, formats map[string]any) *Doc {
		calls = append(calls, fmt.Sprintf("%s %v", kind, formats))
		if !strings.Contains(src.Text(), "utm_source") {
			return nil
		}
		d := NewDoc()
		d.Insert(0, strings.ReplaceAll(src.Text(), "utm_source=x&", ""), Attr{})
		return d
	}))
	ed := NewEditor()
	setTautKind(ed, "channel") // a composer's editor: only those paste through Slack's clipboard
	ed.paste(dirty)
	if got := ed.Doc().Text(); got != clean {
		t.Errorf("rich paste: %q, want %q", got, clean)
	}
	ed = NewEditor()
	setTautKind(ed, "thread")
	ed.plainPaste = true // Shift: paste and match style
	ed.paste(dirty)
	if got := ed.Doc().Text(); got != clean {
		t.Errorf("plain paste: %q, want %q", got, clean)
	}
	ed = NewEditor()
	setTautKind(ed, "channel")
	ed.Doc().Lines[0].Kind = CodeBlock
	ed.Touch()
	ed.paste("keep https://example.com/?id=7")
	if got := ed.Doc().Text(); got != "keep https://example.com/?id=7" {
		t.Errorf("a paste the hook left: %q", got)
	}
	want := []string{"channel map[]", "thread map[]", "channel map[code-block:true]"}
	if strings.Join(calls, "|") != strings.Join(want, "|") {
		t.Errorf("the hook was asked %q, want %q", calls, want)
	}
}

// pasteThroughDelta hands the paste to the clipboard as its Quill ops
// and reads back what came: the text and the link a plugin cleaned; nil
// when it changed nothing.
func TestPasteThroughDelta(t *testing.T) {
	const dirty, clean = "https://example.com/?utm_source=x&id=7", "https://example.com/?id=7"
	src := NewDoc()
	end := src.Insert(0, "see ", Attr{})
	end = src.Insert(end, dirty, Attr{})
	src.SetLink(4, end, dirty)
	got := throughDelta(src, func(ops json.RawMessage) (json.RawMessage, bool) {
		var list []map[string]any
		if err := json.Unmarshal(ops, &list); err != nil {
			t.Fatal(err)
		}
		for _, op := range list {
			if s, ok := op["insert"].(string); ok {
				op["insert"] = strings.ReplaceAll(s, "utm_source=x&", "")
			}
			if at, ok := op["attributes"].(map[string]any); ok {
				if l, ok := at["link"].(string); ok {
					at["link"] = strings.ReplaceAll(l, "utm_source=x&", "")
				}
			}
		}
		out, _ := json.Marshal(list)
		return out, true
	})
	if got == nil {
		t.Fatal("no Doc from the plugin's ops")
	}
	if got.Text() != "see "+clean {
		t.Errorf("text %q, want %q", got.Text(), "see "+clean)
	}
	if _, _, u := got.LinkAt(6); u != clean {
		t.Errorf("link %q, want %q", u, clean)
	}
	if d := throughDelta(src, func(ops json.RawMessage) (json.RawMessage, bool) { return ops, false }); d != nil {
		t.Errorf("an unchanged paste came back as %q", d.Text())
	}
}

// cleanOnPaste patches Slack's composer clipboard as Slick's ClearURLs
// does: on a composer's focusin, through the clipboard module's prototype,
// taking utm_ parameters out of what's pasted.
const cleanOnPaste = `(() => {
const TautPlugin = globalThis.TautPlugin
class CleanOnPaste extends TautPlugin {
  static id = 'CleanOnPaste'
  static pluginName = 'Clean On Paste'
  static description = 'patches the composer clipboard on focusin, as ClearURLs does (test)'
  static authors = ['test']
  static defaultConfig = { enabled: true }
  start() {
    this.focus = (e) => {
      const c = e.target && e.target.closest && e.target.closest('.ql-container')
      const cb = c && c.__quill && c.__quill.getModule('clipboard')
      const proto = cb && Object.getPrototypeOf(cb)
      if (!proto || typeof proto.preparePastedDelta !== 'function' || this.restore) return
      const prepare = proto.preparePastedDelta
      const wrapped = function (args) {
        const ops = args.pastedDelta.ops.map((op) => typeof op.insert === 'string' ? { ...op, insert: op.insert.replace(/utm_[a-z]+=[^&\s]*&?/g, '') } : op)
        return prepare.call(this, { ...args, pastedDelta: new args.pastedDelta.constructor(ops) })
      }
      proto.preparePastedDelta = wrapped
      this.restore = () => { if (proto.preparePastedDelta === wrapped) proto.preparePastedDelta = prepare }
    }
    document.addEventListener('focusin', this.focus, true)
  }
  stop() {
    document.removeEventListener('focusin', this.focus, true)
    if (this.restore) this.restore()
    this.restore = undefined
  }
}
return CleanOnPaste
})()`

// The whole path with Taut: the composer's focus reaches the stand-in
// Quill, the plugin patches its clipboard there, the paste hook comes on
// (syncHooks, every composer frame), and a pasted link goes in as the
// plugin made it.
func TestTautPasteClipboard(t *testing.T) {
	startTautCode(t, []byte(cleanOnPaste), nil, nil)
	const dirty, clean = "see https://example.com/?utm_source=x&id=7", "see https://example.com/?id=7"
	waitFor(t, 10*time.Second, "the clipboard patched on the composer's focus", func() bool {
		syncHooks() // what every composer frame does
		focusComposer("channel", true)
		return pasteHookOn()
	})
	ed := NewEditor()
	setTautKind(ed, "channel")
	ed.paste(dirty)
	if got := ed.Doc().Text(); got != clean {
		t.Errorf("pasted %q, want %q", got, clean)
	}
}

// Karim, 2026-11-21: a quote started in the composer (">" typed, or the
// formatting bar's Blockquote button), then a paste. Every paste into a
// quote goes in as Slack's composer puts it there (pasteQuoted: Texty's
// prepareDeltaForPaste with the caret's blockquote, then
// convertDeltaToBlockFormat with {blockquote: true}): each pasted line a
// quote line, a list item or code line one inside the quote, a pasted
// quote a quote line, and the caret after the paste.

// quoteDump is phDump with ">" before a line inside a quote (Line.Quoted).
func quoteDump(d *Doc) []string {
	out := phDump(d)
	for i := range out {
		if d.Lines[i].Quoted {
			out[i] = ">" + out[i]
		}
	}
	return out
}

func quoteCheck(t *testing.T, name string, e *Editor, want ...string) {
	t.Helper()
	if got := quoteDump(e.doc); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s:\n got %q\nwant %q", name, got, want)
	}
}

// quoted is an editor whose one line is a quote, started either way, with
// text typed into it.
func quoted(t *testing.T, way, text string) *Editor {
	t.Helper()
	e := NewEditor()
	switch way {
	case "typed":
		edType(e, ">")
	case "button":
		e.ToggleBlock(Quote)
	}
	edType(e, text)
	if len(e.doc.Lines) != 1 || e.doc.Lines[0].Kind != Quote {
		t.Fatalf("%s: the quote didn't start: %q", way, quoteDump(e.doc))
	}
	return e
}

// caretAt reports where the caret is: its line and offset in it.
func caretAt(e *Editor) string {
	l := e.doc.LineOf(e.caret)
	return fmt.Sprintf("line %d at %d", l, e.caret-e.doc.LineStart(l))
}

func TestPasteIntoQuote(t *testing.T) {
	var long, longText []string
	for i := 0; i < 400; i++ {
		l := fmt.Sprintf("line %03d of a long paste, with enough words in it to wrap the composer", i)
		long = append(long, "q "+l)
		longText = append(longText, l)
	}
	page := `<p style="margin:0">A paragraph with <b>bold</b> words</p><ul><li>item one</li><li>item two</li></ul>` +
		`<blockquote>an inner quote</blockquote><pre>code line</pre><p>the end</p>`
	texty := `{"ops":[{"insert":"quoted from slack"},{"attributes":{"blockquote":true},"insert":"\n"},{"insert":"and a ` +
		`line after it"},{"insert":"\n"}]}`
	for _, way := range []string{"typed", "button"} {
		for _, c := range []struct {
			name       string
			text, html string
			texty      string
			want       []string
			wantCaret  string
		}{
			{name: "one line", text: "quoted words", want: []string{"q quoted words"}, wantCaret: "line 0 at 12"},
			{name: "several lines", text: "first line\nsecond line\nthird line",
				want: []string{"q first line", "q second line", "q third line"}, wantCaret: "line 2 at 10"},
			{name: "CRLF line ends", text: "first line\r\nsecond line\r\nthird line",
				want: []string{"q first line", "q second line", "q third line"}, wantCaret: "line 2 at 10"},
			{name: "a trailing newline", text: "ends with a break\r\n",
				want: []string{"q ends with a break", "q "}, wantCaret: "line 1 at 0"},
			{name: "a long text", text: strings.Join(longText, "\r\n"), want: long, wantCaret: "line 399 at 70"},
			// Chromium's copy of a web page: a paragraph, a list, a quote,
			// code and a paragraph
			{name: "a web page (HTML)", text: "A paragraph with bold words\nitem one\nitem two\nan inner quote\ncode line\nthe end",
				html:      page,
				want:      []string{"q A paragraph with *bold* words", ">ul0 item one", ">ul0 item two", "q an inner quote", ">pre code line", "q the end"},
				wantCaret: "line 5 at 7"},
			// Slack's Copy message of a quote and a line after it: both quote
			// lines (a pasted quote in a quote is a quote line)
			{name: "Slack's Copy message (slack/texty)", text: "quoted from slack\nand a line after it", texty: texty,
				want: []string{"q quoted from slack", "q and a line after it"}, wantCaret: "line 1 at 19"},
		} {
			t.Run(way+", "+c.name, func(t *testing.T) {
				e := quoted(t, way, "")
				var td *Doc
				if c.texty != "" {
					if td = textyDoc(c.texty); td == nil {
						t.Fatal("textyDoc took nothing")
					}
				}
				e.pasteClip(c.text, c.html, td)
				quoteCheck(t, "the composer", e, c.want...)
				if got := caretAt(e); got != c.wantCaret {
					t.Errorf("caret %s, want %s", got, c.wantCaret)
				}
			})
		}
	}
}

// A paste into a quote that has text on it, and the paste's lists, code
// and quotes (prepareDeltaForPaste's rules for a line with text, and
// convertDeltaToBlockFormat's final newline).
func TestPasteIntoQuoteLines(t *testing.T) {
	mid := func(t *testing.T) *Editor {
		e := quoted(t, "typed", "abcd") // ">" went: the quote line holds "abcd"
		e.anchor, e.caret = 2, 2        // "ab|cd"
		return e
	}
	t.Run("a list mid-line", func(t *testing.T) {
		e := mid(t)
		e.pasteHTML("x\ny\nz", `<ul><li>x</li><li>y</li><li>z</li></ul>`)
		// Quill's newline carries the list: "ab" joins the first item, and
		// "cd" stays a quote line after the list (its final newline kept)
		quoteCheck(t, "list", e, ">ul0 abx", ">ul0 y", ">ul0 z", "q cd")
		if got := caretAt(e); got != "line 3 at 0" {
			t.Errorf("caret %s, want line 3 at 0", got)
		}
	})
	t.Run("one list item on a line with text", func(t *testing.T) {
		e := mid(t)
		e.pasteHTML("x", `<ul><li>x</li></ul>`)
		quoteCheck(t, "one item", e, "q abxcd")
	})
	t.Run("one list item on an empty quote line", func(t *testing.T) {
		e := quoted(t, "button", "")
		e.pasteHTML("x", `<ul><li>x</li></ul>`)
		quoteCheck(t, "one item", e, ">ul0 x", "q ")
	})
	t.Run("two items: both at indent 0", func(t *testing.T) {
		e := quoted(t, "typed", "")
		e.pasteHTML("a\nb", `<ul><li>a<ul><li>b</li></ul></li></ul>`)
		quoteCheck(t, "two items", e, ">ul0 a", ">ul0 b", "q ")
	})
	t.Run("three items keep their indents", func(t *testing.T) {
		e := quoted(t, "typed", "")
		e.pasteHTML("a\nb\nc", `<ul><li>a<ul><li>b</li><li>c</li></ul></li></ul>`)
		quoteCheck(t, "three items", e, ">ul0 a", ">ul1 b", ">ul1 c", "q ")
	})
	t.Run("code after text: on a line of its own", func(t *testing.T) {
		e := quoted(t, "typed", "ab")
		e.pasteHTML("x\ny", `<pre>x
y</pre>`)
		quoteCheck(t, "code", e, "q ab", ">pre x", ">pre y", "q ")
	})
	t.Run("a lone code line after text: text", func(t *testing.T) {
		e := quoted(t, "typed", "ab")
		e.pasteHTML("x", `<pre>x</pre>`)
		quoteCheck(t, "lone code line", e, "q abx")
	})
	t.Run("a quote and a heading: quote lines", func(t *testing.T) {
		e := quoted(t, "button", "")
		e.pasteHTML("inner\ntitle", `<blockquote>inner</blockquote><h2>title</h2>`)
		quoteCheck(t, "quote and heading", e, "q inner", "q *title*")
	})
	t.Run("Slack's copy of a list and code", func(t *testing.T) {
		e := quoted(t, "typed", "")
		d := textyDoc(`{"ops":[{"insert":"item"},{"attributes":{"list":"bullet"},"insert":"\n"},` +
			`{"insert":"nested"},{"attributes":{"list":"bullet","indent":1},"insert":"\n"},` +
			`{"insert":"more"},{"attributes":{"list":"bullet"},"insert":"\n"},` +
			`{"insert":"code"},{"attributes":{"code-block":true},"insert":"\n"}]}`)
		e.pasteClip("item\nnested\nmore\ncode", "", d)
		quoteCheck(t, "texty", e, ">ul0 item", ">ul1 nested", ">ul0 more", ">pre code", "q ")
	})
	t.Run("the composer's own copy", func(t *testing.T) {
		src := NewEditor()
		src.pasteHTML("a\nb\nc", `<ul><li><b>a</b></li><li>b</li></ul><p>c</p>`)
		sl := src.doc.Slice(0, src.doc.Len())
		e := quoted(t, "button", "")
		e.clipText, e.clipDoc = sl.copyText(), sl
		e.pasteHTML(e.clipText, "")
		quoteCheck(t, "own copy", e, ">ul0 *a*", ">ul0 b", "q c")
	})
	t.Run("plain text (Shift): quote lines", func(t *testing.T) {
		e := quoted(t, "typed", "")
		e.plainPaste = true
		e.pasteHTML("- a\n- b", `<ul><li>a</li><li>b</li></ul>`)
		quoteCheck(t, "plain", e, "q - a", "q - b")
	})
}

// Slack's Copy message keeps its line formats in a plain line too: a
// quote stays a quote, a list a list (textyDoc, where textyHTML dropped
// them), and its mentions stay mentions.
func TestTextyDocLines(t *testing.T) {
	d := textyDoc(`{"ops":[{"insert":"quoted from slack"},{"attributes":{"blockquote":true},"insert":"\n"},` +
		`{"insert":"cc "},{"insert":"@karim","attributes":{"slackmention":{"id":"U0FAKE00001","label":"@karim"}}},` +
		`{"insert":" now","attributes":{"bold":true}},{"insert":"\n"},` +
		`{"insert":"a"},{"attributes":{"list":"ordered","indent":2},"insert":"\n"},` +
		`{"insert":"in a quote"},{"attributes":{"list":"bullet","border":1},"insert":"\n"},` +
		`{"insert":{"slackhorizontalrule":true}},{"insert":{"slackemoji":{"name":"wave","text":":wave:"}}},{"insert":"\n"}]}`)
	got := quoteDump(d)
	want := []string{"q quoted from slack", "p cc " + string(ObjRune) + "* now*", "ol2 a", ">ul0 in a quote", "p ", "p :wave:"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("textyDoc:\n got %q\nwant %q", got, want)
	}
	if a := pasteAtoms(d); len(a) != 1 || a[0] != fmt.Sprintf("%d:U0FAKE00001:@karim", AtomUser) {
		t.Errorf("atoms %q", a)
	}
	e := NewEditor()
	e.pasteClip("quoted from slack\nand a line after it", "", textyDoc(`{"ops":[{"insert":"quoted from slack"},`+
		`{"attributes":{"blockquote":true},"insert":"\n"},{"insert":"and a line after it"},{"insert":"\n"}]}`))
	quoteCheck(t, "into an empty composer", e, "q quoted from slack", "p and a line after it")
	for _, junk := range []string{"", "not json", `{"ops":[]}`, `{"ops":[{"insert":"\n"}]}`} {
		if textyDoc(junk) != nil {
			t.Errorf("textyDoc took %q", junk)
		}
	}
}

// Slack's copy (slack/texty) into an empty quote line: a delta whose last
// op isn't a bare "\n" ("hello\n" in one op) gets the closing quote line
// prepareDeltaForPaste (+hBz) pushes, {insert: "\n", blockquote: true};
// one ending in a bare "\n" op gets none. And its links go through
// phSafeURL as the HTML path's do: a javascript: link pastes as text.
func TestPasteTextyIntoQuoteTail(t *testing.T) {
	lines := func(e *Editor) []string {
		var out []string
		for i, l := range e.doc.Lines {
			k := "p"
			if l.Kind == Quote {
				k = "q"
			}
			out = append(out, k+" "+string(e.doc.Runes[e.doc.LineStart(i):e.doc.LineEnd(i)]))
		}
		return out
	}
	for _, c := range []struct {
		name, delta string
		want        []string
	}{
		{"one op ending in a newline", `{"ops":[{"insert":"hello\n"}]}`, []string{"q hello", "q "}},
		{"a bare newline op last", `{"ops":[{"insert":"hello"},{"insert":"\n"}]}`, []string{"q hello"}},
	} {
		e := quoted(t, "button", "")
		td := textyDoc(c.delta)
		if td == nil {
			t.Fatalf("%s: textyDoc took nothing", c.name)
		}
		e.pasteClip("hello\n", "", td)
		if got := lines(e); strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	td := textyDoc(`{"ops":[{"insert":"click","attributes":{"link":"javascript:alert(1)"}},{"insert":" and "},{"insert":"here","attributes":{"link":"https://example.com/"}},{"insert":"\n"}]}`)
	if td == nil {
		t.Fatal("textyDoc took nothing")
	}
	var links []string
	for _, a := range td.Attrs {
		if a.Link != "" && (len(links) == 0 || links[len(links)-1] != a.Link) {
			links = append(links, a.Link)
		}
	}
	if strings.Join(links, " ") != "https://example.com/" {
		t.Errorf("the texty paste's links: %q, want only https://example.com/", links)
	}
}
