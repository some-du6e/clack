package composer

import (
	"encoding/json"
	"image"
	"image/color"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/emoji"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Unicode emoji typed (one input event, as the OS emoji picker and IMEs
// send them), committed or pasted become emoji atoms named after the
// standard emoji, the way Slack's composer swaps native emoji for its
// emoji blots (replaceNativeEmoji), and are sent as emoji elements.

// edInput is one input event of several runes at the caret.
func edInput(e *Editor, s string) { e.typeAt(e.caret, e.caret, s) }

func TestNativeEmojiTypedAndPasted(t *testing.T) {
	t.Run("NativeEmojiTyped", subNativeEmojiTyped)
	t.Run("NativeEmojiStaysText", subNativeEmojiStaysText)
	t.Run("NativeEmojiPasted", subNativeEmojiPasted)
	t.Run("NativeEmojiAfterComposition", subNativeEmojiAfterComposition)
	t.Run("NativeEmojiCaretSelectDelete", subNativeEmojiCaretSelectDelete)
	t.Run("NativeEmojiBlocks", subNativeEmojiBlocks)
}

func subNativeEmojiTyped(t *testing.T) {
	e := emojiEditor(nil)
	edType(e, "hi ")
	edInput(e, "😀")
	edType(e, " ")
	edInput(e, "👍🏽")
	edType(e, " ")
	edInput(e, "👨‍👩‍👧‍👦")
	edType(e, " ")
	edInput(e, "❤️")
	edType(e, " ok")
	d := e.Doc()
	wantRunes(t, d, "hi ￼ ￼ ￼ ￼ ok")
	got := strings.Join(atomsOf(d), ",")
	if want := "grinning,+1::skin-tone-4,man-woman-girl-boy,heart"; got != want {
		t.Fatalf("atoms = %s, want %s", got, want)
	}
	for _, i := range []int{3, 5, 7, 9} {
		if a := d.Attrs[i].Atom; a.URL == "" || a.Uni == "" {
			t.Errorf("atom %d = %+v, want Slack's image and the unicode", i, *a)
		}
	}
	if _, c := e.Selection(); c != d.Len() {
		t.Errorf("caret %d, want the end %d", c, d.Len())
	}
	// Undo brings the typed emoji text back first (its own step).
	e2 := emojiEditor(nil)
	edInput(e2, "😀")
	e2.Undo()
	wantRunes(t, e2.Doc(), "😀")
}

// Text-default characters stay text unless VS16 asks for the emoji, and
// code, code blocks and links keep emoji as typed (they draw as Slack's
// image over a blank slot, see TestComposerEmojiNoTofu).
func subNativeEmojiStaysText(t *testing.T) {
	for _, s := range []string{"© 2026", "a ™ b", "x ❤ y", "plain"} {
		e := emojiEditor(nil)
		edInput(e, s)
		wantRunes(t, e.Doc(), s)
	}
	e := emojiEditor(nil)
	e.ToggleStyle(Code) // the toolbar's code button: typing goes in as code
	edInput(e, "a 😀")
	if atoms := atomsOf(e.Doc()); len(atoms) != 0 {
		t.Errorf("inline code converted %v", atoms)
	}
	e = emojiEditor(nil)
	edType(e, "```")
	edInput(e, "x 😀")
	if atoms := atomsOf(e.Doc()); len(atoms) != 0 {
		t.Errorf("code block converted %v", atoms)
	}
	// no lookup (canvas and Block Kit editors): nothing converts
	e = NewEditor()
	edInput(e, "😀")
	wantRunes(t, e.Doc(), "😀")
}

func subNativeEmojiPasted(t *testing.T) {
	e := emojiEditor(map[string]string{"sho": shoURL})
	e.paste("ship it 🚀🚀 :sho: 🇺🇸\nnext 👍🏻")
	d := e.Doc()
	wantRunes(t, d, "ship it ￼￼ ￼ ￼\nnext ￼")
	if got, want := strings.Join(atomsOf(d), ","), "rocket,rocket,sho,us,+1::skin-tone-2"; got != want {
		t.Fatalf("atoms = %s, want %s", got, want)
	}
	if _, c := e.Selection(); c != d.Len() {
		t.Errorf("caret %d, want the end %d", c, d.Len())
	}
}

// An IME composition is left alone until it is committed, then its emoji
// convert (Slack's emoji module checks isInComposition).
func subNativeEmojiAfterComposition(t *testing.T) {
	e := emojiEditor(nil)
	e.ime.composition = key.Range{Start: 0, End: 1}
	e.typeAt(0, 0, "😀")
	wantRunes(t, e.Doc(), "😀")
	// the window ends the composition
	was := e.ime.composition
	e.ime.composition = key.Range{Start: -1, End: -1}
	if was.End > was.Start && !e.composing() {
		e.convertEmoji(was.Start, was.End)
	}
	wantRunes(t, e.Doc(), "￼")
}

// The caret steps over an emoji atom in one press, Shift+arrow selects
// it whole, and Backspace/Delete remove it whole.
func subNativeEmojiCaretSelectDelete(t *testing.T) {
	e := emojiEditor(nil)
	edType(e, "a")
	edInput(e, "👨‍👩‍👧‍👦")
	edType(e, "b")
	wantRunes(t, e.Doc(), "a￼b")
	e.SetSelection(1, 1)
	edPress(e, key.NameRightArrow, 0)
	if _, c := e.Selection(); c != 2 {
		t.Fatalf("→ from before the emoji: caret %d, want 2", c)
	}
	edPress(e, key.NameLeftArrow, key.ModShift)
	if a, c := e.Selection(); a != 2 || c != 1 {
		t.Fatalf("⇧← selection %d..%d, want 2..1", a, c)
	}
	if got := e.SelectedText(); got != "👨‍👩‍👧‍👦" {
		t.Errorf("selected text %q, want the family", got)
	}
	edPress(e, key.NameDeleteBackward, 0)
	wantRunes(t, e.Doc(), "ab")
	e.Undo()
	wantRunes(t, e.Doc(), "a￼b")
	e.SetSelection(1, 1)
	edPress(e, key.NameDeleteForward, 0)
	wantRunes(t, e.Doc(), "ab")
}

// What is sent: Slack's emoji elements (createEmojiChunkFromOp): a
// standard emoji is its base name plus its unicode (the tone lives in the
// unicode), the mrkdwn fallback its shortcode.
func subNativeEmojiBlocks(t *testing.T) {
	e := emojiEditor(nil)
	edType(e, "hi ")
	edInput(e, "😀 👍🏽 ❤️")
	var got []map[string]any
	if err := json.Unmarshal(e.Doc().RichTextBlocks(), &got); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got[0]["elements"])
	want := `[{"elements":[{"text":"hi ","type":"text"},` +
		`{"name":"grinning","type":"emoji","unicode":"1f600"},{"text":" ","type":"text"},` +
		`{"name":"+1","type":"emoji","unicode":"1f44d-1f3fd"},{"text":" ","type":"text"},` +
		`{"name":"heart","type":"emoji","unicode":"2764-fe0f"}],"type":"rich_text_section"}]`
	if string(b) != want {
		t.Errorf("blocks\n%s\nwant\n%s", b, want)
	}
	if m := e.Doc().Mrkdwn(); m != "hi :grinning: :+1::skin-tone-4: :heart:" {
		t.Errorf("mrkdwn %q", m)
	}
	// prepareSend converts emoji that arrived without a lookup pass
	d := NewDoc()
	d.Insert(0, "go 🚀", Attr{})
	look, _ := testEmoji(nil)
	convertNativeEmojiRange(d, 0, d.Len(), look)
	if got := strings.Join(atomsOf(d), ","); got != "rocket" {
		t.Errorf("send-time conversion: %s", got)
	}
}

// recImgs serves a 1x1 image for every URL and records the URLs.
type recImgs struct {
	mu   sync.Mutex
	urls []string
}

func (r *recImgs) get(url string, _ int) (paint.ImageOp, bool) {
	r.mu.Lock()
	r.urls = append(r.urls, url)
	r.mu.Unlock()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.White)
	return paint.NewImageOp(img), true
}

func (r *recImgs) asked(stem string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range r.urls {
		if strings.HasSuffix(u, "/"+stem+".png") {
			return true
		}
	}
	return false
}

// The composer draws no tofu: emoji atoms are images, and unicode emoji
// left as text (inline code, editors without a lookup) shape as blank
// slots with Slack's image drawn over them.
func TestComposerEmojiNoTofu(t *testing.T) {
	sh := theme.NewShaper()
	st := DefaultEditorStyle(sh)
	imgs := &recImgs{}
	st.Images = imgs.get
	layoutEd := func(e *Editor) {
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2}, Constraints: layout.Exact(image.Pt(1200, 200))}
		e.Layout(gtx, st)
	}

	// message composer: typed emoji are atoms
	e := emojiEditor(nil)
	edType(e, "hi ")
	edInput(e, "😱 🧑🏽‍💻 ok")
	stop := theme.StartTofuScan()
	layoutEd(e)
	s := stop()
	if s.Glyphs == 0 || s.Notdef > 0 || s.Fallback > 0 {
		t.Fatalf("composer tofu scan: %+v", s)
	}
	for _, stem := range []string{"1f631", "1f9d1-1f3fd-200d-1f4bb"} {
		if !imgs.asked(stem) {
			t.Errorf("image %s never drawn (%v)", stem, imgs.urls)
		}
	}

	// inline code keeps the emoji as text: a blank slot under the image.
	// (Code text itself is the system monospace off macOS, which the scan
	// counts as Fallback: only the emoji is checked here.)
	e = emojiEditor(nil)
	e.ToggleStyle(Code)
	edInput(e, "code 🚀")
	stop = theme.StartTofuScan()
	layoutEd(e)
	if s := stop(); s.Notdef > 0 || s.Slots != 1 {
		t.Fatalf("inline code scan: %+v, want the 🚀 as one blank slot", s)
	}
	if !imgs.asked("1f680") {
		t.Errorf("inline code 🚀 image never drawn (%v)", imgs.urls)
	}

	// an editor without a lookup (canvas, Block Kit rich_text_input)
	e = NewEditor()
	edInput(e, "plan 🇺🇸 ❤️ 👍🏿 done")
	imgs.urls = nil
	stop = theme.StartTofuScan()
	layoutEd(e)
	s = stop()
	if s.Notdef > 0 || s.Fallback > 0 || s.Slots != 3 {
		t.Fatalf("raw emoji scan: %+v, want 3 blank slots and no tofu", s)
	}
	for _, stem := range []string{"1f1fa-1f1f8", "2764-fe0f", "1f44d-1f3ff"} {
		if !imgs.asked(stem) {
			t.Errorf("raw emoji image %s never drawn (%v)", stem, imgs.urls)
		}
	}
	// one caret stop per emoji: → crosses the whole flag
	e.SetSelection(5, 5)
	edPress(e, key.NameRightArrow, 0)
	if _, c := e.Selection(); c != 7 {
		t.Errorf("→ over a raw flag: caret %d, want 7", c)
	}
}

// A ":" pick from the picker's search carries the skin tone in use: the
// atom is the toned emoji and is sent as Slack sends it.
func TestEmojiMatchItemsTone(t *testing.T) {
	its := emojiMatchItems([]popups.EmojiMatch{
		{Name: "wave", Toned: "wave::skin-tone-3", URL: "https://x/1f44b-1f3fc.png"},
		{Name: "sho", Toned: "sho", URL: shoURL, Custom: true},
	})
	if len(its) != 2 {
		t.Fatalf("items %+v", its)
	}
	w := its[0].Atom
	if w.ID != "wave::skin-tone-3" || w.Text != ":wave::skin-tone-3:" || w.Uni != "👋🏼" || its[0].Name != "wave" {
		t.Errorf("toned atom %+v (item name %q)", *w, its[0].Name)
	}
	if s := its[1].Atom; s.ID != "sho" || s.Uni != "" || s.URL != shoURL {
		t.Errorf("custom atom %+v", *s)
	}
	e := NewEditor()
	edType(e, ":wav")
	applyPick(e, its[0], 0, 4)
	b, _ := json.Marshal(rtAtomOut(e.Doc().Attrs[0].Atom))
	if string(b) != `{"type":"emoji","name":"wave","unicode":"1f44b-1f3fc"}` {
		t.Errorf("sent as %s", b)
	}
}

// Typed ":name:" shortcodes become emoji atoms on the closing colon, with
// no autocomplete involved (the reported bug: ":sho:" typed quickly stayed
// text and was sent as text).

const shoURL = "https://emoji.example/sho.png"

// testEmoji is the composer's lookup over a synthetic custom set, resolved
// the way the store does (emoji.Custom: custom map, aliases, standard).
func testEmoji(custom map[string]string) (emojiLookup, *emoji.Custom) {
	c := new(emoji.Custom)
	c.Set(custom)
	return func(name string) (*Atom, bool) {
		url, txt, ok := c.Resolve(name, "")
		if !ok {
			return nil, false
		}
		return emojiAtomFrom(name, url, txt), true
	}, c
}

func emojiEditor(custom map[string]string) *Editor {
	e := NewEditor()
	e.emoji, _ = testEmoji(custom)
	return e
}

// atomsOf lists the emoji atom ids in d, in order.
func atomsOf(d *Doc) []string {
	var out []string
	for _, a := range d.Attrs {
		if a.Atom != nil && a.Atom.Kind == AtomEmoji {
			out = append(out, a.Atom.ID)
		}
	}
	return out
}

func wantRunes(t *testing.T, d *Doc, want string) {
	t.Helper()
	if got := string(d.Runes); got != want {
		t.Fatalf("runes = %q, want %q", got, want)
	}
}

func TestTypedAndPastedEmoji(t *testing.T) {
	t.Run("TypedCustomEmoji", subTypedCustomEmoji)
	t.Run("TypedStandardEmojiAndAliases", subTypedStandardEmojiAndAliases)
	t.Run("TypedSkinTones", subTypedSkinTones)
	t.Run("TypedUnknownStaysText", subTypedUnknownStaysText)
	t.Run("TypedEmojiNotInCode", subTypedEmojiNotInCode)
	t.Run("TypedFastBatch", subTypedFastBatch)
	t.Run("TypedWithAutocompleteOpen", subTypedWithAutocompleteOpen)
	t.Run("PastedEmoji", subPastedEmoji)
}

func subTypedCustomEmoji(t *testing.T) {
	e := emojiEditor(map[string]string{"sho": shoURL})
	edType(e, "hi :sho: there")
	d := e.Doc()
	wantRunes(t, d, "hi ￼ there")
	a := d.Attrs[3].Atom
	if a == nil || a.ID != "sho" || a.URL != shoURL || a.Text != ":sho:" || a.Uni != "" {
		t.Fatalf("atom = %+v", a)
	}
	if _, car := e.Selection(); car != d.Len() {
		t.Errorf("caret = %d, want the end %d", car, d.Len())
	}
	// Undo brings the literal shortcode back, like the other live formats.
	e2 := emojiEditor(map[string]string{"sho": shoURL})
	edType(e2, ":sho:")
	e2.Undo()
	wantRunes(t, e2.Doc(), ":sho:")
}

func subTypedStandardEmojiAndAliases(t *testing.T) {
	e := emojiEditor(map[string]string{
		"sho":  shoURL,
		"shoo": "alias:sho", // custom alias of a custom emoji
		"yes":  "alias:+1",  // custom alias of a standard emoji
	})
	edType(e, ":smile: :thumbsup: :+1: :shoo: :yes:")
	d := e.Doc()
	wantRunes(t, d, "￼ ￼ ￼ ￼ ￼")
	got := atomsOf(d)
	want := []string{"smile", "thumbsup", "+1", "shoo", "yes"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("atoms = %v, want %v", got, want)
	}
	if u := d.Attrs[0].Atom.Uni; u != "😄" {
		t.Errorf(":smile: unicode = %q", u)
	}
	if u := d.Attrs[2].Atom.Uni; u != "👍" {
		t.Errorf(":thumbsup: unicode = %q", u)
	}
	if a := d.Attrs[6].Atom; a.URL != shoURL {
		t.Errorf(":shoo: url = %q, want sho's", a.URL)
	}
	if a := d.Attrs[8].Atom; a.Uni != "👍" {
		t.Errorf(":yes: (alias:+1) = %+v", *a)
	}
}

func subTypedSkinTones(t *testing.T) {
	e := emojiEditor(nil)
	edType(e, ":thumbsup::skin-tone-3: :+1::skin-tone-2:")
	d := e.Doc()
	wantRunes(t, d, "￼ ￼")
	got := atomsOf(d)
	if strings.Join(got, ",") != "thumbsup::skin-tone-3,+1::skin-tone-2" {
		t.Fatalf("atoms = %v", got)
	}
	if u := d.Attrs[0].Atom.Uni; u != "👍🏼" {
		t.Errorf("skin-tone-3 unicode = %q", u)
	}
	if u := d.Attrs[2].Atom.Uni; u != "👍🏻" {
		t.Errorf("skin-tone-2 unicode = %q", u)
	}
	// A custom emoji has no tones: the tone has nothing to apply to and
	// stays text.
	e = emojiEditor(map[string]string{"sho": shoURL})
	edType(e, ":sho::skin-tone-4:")
	wantRunes(t, e.Doc(), "￼:skin-tone-4:")
	if got := atomsOf(e.Doc()); strings.Join(got, ",") != "sho" {
		t.Fatalf("custom + tone atoms = %v", got)
	}
}

func subTypedUnknownStaysText(t *testing.T) {
	e := emojiEditor(map[string]string{"sho": shoURL})
	for _, s := range []string{":nope:", "at 12:30: ok", "a:sho: b", ":sh o:", "::", ":sho"} {
		e.SetDoc(nil)
		edType(e, s)
		wantRunes(t, e.Doc(), s)
	}
}

func subTypedEmojiNotInCode(t *testing.T) {
	e := emojiEditor(nil)
	// inline code: the shortcode is typed inside a code span
	d := NewDoc()
	d.Insert(0, "x :smile", Attr{Style: Code})
	e.SetDoc(d)
	edType(e, ":")
	wantRunes(t, e.Doc(), "x :smile:")
	// a code block
	e.SetDoc(nil)
	e.Doc().Lines[0] = Line{Kind: CodeBlock}
	edType(e, ":smile:")
	wantRunes(t, e.Doc(), ":smile:")
	// pasted into a code block
	e.paste(" :+1:")
	wantRunes(t, e.Doc(), ":smile: :+1:")
}

// subTypedFastBatch: the IME delivers ":sho: ok" as edits whose ranges
// are the window's model, which runs ahead of ours after a conversion; and
// as one multi-rune edit. Neither loses the emoji or reorders text.
func subTypedFastBatch(t *testing.T) {
	e := emojiEditor(map[string]string{"sho": shoURL})
	for i, r := range []rune(":sho: ok") {
		e.onEdit(key.EditEvent{Range: key.Range{Start: i, End: i}, Text: string(r)})
	}
	wantRunes(t, e.Doc(), "￼ ok")

	e = emojiEditor(map[string]string{"sho": shoURL})
	e.onEdit(key.EditEvent{Text: "hey :sho: and :smile:"})
	wantRunes(t, e.Doc(), "hey ￼ and ￼")
	if _, car := e.Selection(); car != e.Doc().Len() {
		t.Errorf("caret = %d, want the end", car)
	}
}

// subTypedWithAutocompleteOpen: the colon converts while the popup shows
// the query, and the popup closes.
func subTypedWithAutocompleteOpen(t *testing.T) {
	e, ac := acBound(t)
	e.emoji, _ = testEmoji(map[string]string{"smile": "https://emoji.example/smile.png"})
	edType(e, "ok :smi")
	acFrame(e, ac)
	if !ac.Open() {
		t.Fatal("popup should be open")
	}
	edType(e, "le:")
	edType(e, " x")
	acFrame(e, ac)
	wantRunes(t, e.Doc(), "ok ￼ x")
	if ac.Open() {
		t.Error("popup still open")
	}
}

func subPastedEmoji(t *testing.T) {
	e := emojiEditor(map[string]string{"sho": shoURL})
	e.paste("see :sho: and :nope: :+1::skin-tone-5:")
	wantRunes(t, e.Doc(), "see ￼ and :nope: ￼")
	if got := atomsOf(e.Doc()); strings.Join(got, ",") != "sho,+1::skin-tone-5" {
		t.Fatalf("atoms = %v", got)
	}
}

func TestEmojiLateSetAndSend(t *testing.T) {
	t.Run("LateCustomSet", subLateCustomSet)
	t.Run("SendConvertsShortcodes", subSendConvertsShortcodes)
	t.Run("ComposerLateEmojiSet", subComposerLateEmojiSet)
	t.Run("LateAtoms", subLateAtoms)
}

// subLateCustomSet: ":sho:" typed before the custom set loaded stays text,
// then converts once the set has it, with the caret kept in place.
func subLateCustomSet(t *testing.T) {
	e := NewEditor()
	look, set := testEmoji(nil)
	e.emoji = look
	edType(e, "a :sho: b :nope:")
	wantRunes(t, e.Doc(), "a :sho: b :nope:")
	e.SetSelection(9, 9) // after "b"
	set.Set(map[string]string{"sho": shoURL})
	if !e.ConvertEmoji() {
		t.Fatal("nothing converted")
	}
	wantRunes(t, e.Doc(), "a ￼ b :nope:")
	if _, car := e.Selection(); car != 5 {
		t.Errorf("caret = %d, want 5 (still after b)", car)
	}
	if e.ConvertEmoji() {
		t.Error("second scan changed something")
	}
}

func TestEmojiBlocks(t *testing.T) {
	e := emojiEditor(map[string]string{"sho": shoURL})
	edType(e, "hi :sho: :smile: :thumbsup::skin-tone-3:")
	var got []map[string]any
	if err := json.Unmarshal(e.Doc().RichTextBlocks(), &got); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got[0]["elements"])
	s := string(b)
	for _, want := range []string{
		`{"name":"sho","type":"emoji"}`,
		`{"name":"smile","type":"emoji","unicode":"1f604"}`,
		`{"name":"thumbsup","type":"emoji","unicode":"1f44d-1f3fc"}`, // Slack: no skin_tone on standard emoji
	} {
		if !strings.Contains(s, want) {
			t.Errorf("blocks %s\nmissing %s", s, want)
		}
	}
	if m := e.Doc().Mrkdwn(); m != "hi :sho: :smile: :thumbsup::skin-tone-3:" {
		t.Errorf("text = %q", m)
	}
}

// composerEnv is a channel composer over the synthetic core.
func composerEnv(t *testing.T, custom map[string]string) (*Composer, *fakeSlack, *store.Store) {
	t.Helper()
	app, fs := syntheticApp(t, func(s *store.Store) { s.CustomEmoji.Set(custom) })
	stubTyping(t)
	c := New(&slickHost{app: app, th: theme.New(false)}, tChGen, "")
	t.Cleanup(c.Close)
	return c, fs, app.S
}

// lastPost waits for a chat.postMessage and returns its blocks' elements.
func lastPost(t *testing.T, fs *fakeSlack) (text, blocks string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(fs.called("chat.postMessage")) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no chat.postMessage")
		}
		time.Sleep(10 * time.Millisecond)
	}
	p := fs.called("chat.postMessage")
	f := p[len(p)-1]
	return f.Get("text"), f.Get("blocks")
}

// subSendConvertsShortcodes: text that reached the composer without
// conversion (inserted, or undone) is converted on send, and the sent
// rich_text carries Slack's emoji elements.
func subSendConvertsShortcodes(t *testing.T) {
	c, fs, _ := composerEnv(t, map[string]string{"sho": shoURL})
	d := NewDoc()
	end := d.Insert(0, "ship it :sho: :nope: ", Attr{})
	d.Insert(end, ":smile:", Attr{Style: Code})
	c.ed.SetDoc(d)
	c.submit()
	text, blocks := lastPost(t, fs)
	if !strings.Contains(blocks, `{"type":"emoji","name":"sho"}`) {
		t.Errorf("blocks %s: no sho emoji element", blocks)
	}
	if !strings.Contains(blocks, ` :nope: `) {
		t.Errorf("blocks %s: unknown name should stay text", blocks)
	}
	if !strings.Contains(blocks, `"text":":smile:","style":{"code":true}`) {
		t.Errorf("blocks %s: inline code should stay text", blocks)
	}
	if !strings.Contains(text, ":sho:") {
		t.Errorf("text = %q", text)
	}
}

// subComposerLateEmojiSet: the composer rescans when the store's custom
// set changes (emoji.list landed after the user typed).
func subComposerLateEmojiSet(t *testing.T) {
	c, _, s := composerEnv(t, nil)
	edType(c.ed, "late :sho:")
	wantRunes(t, c.ed.Doc(), "late :sho:")
	c.syncEmojiSet()
	wantRunes(t, c.ed.Doc(), "late :sho:")
	s.CustomEmoji.Set(map[string]string{"sho": shoURL})
	c.syncEmojiSet()
	wantRunes(t, c.ed.Doc(), "late ￼")
	// typing now converts at once
	edType(c.ed, " :sho:")
	if got := atomsOf(c.ed.Doc()); len(got) != 2 {
		t.Fatalf("atoms = %v", got)
	}
}

// subLateAtoms: a restored draft's mention and emoji, made before the
// store knew them, get their name and image when it does, and that is no
// edit of the user's.
func subLateAtoms(t *testing.T) {
	c, _, s := composerEnv(t, nil)
	d := NewDoc()
	end := d.InsertAtom(0, &Atom{Kind: AtomUser, ID: "U0LATEFIX1", Text: "@U0LATEFIX1"})
	d.InsertAtom(end, &Atom{Kind: AtomEmoji, ID: "sho", Text: ":sho:"})
	c.ed.SetDoc(d)
	c.lastVer = c.ed.Version()
	c.syncAtoms()
	if !c.atomWait {
		t.Fatal("nothing waits for the member")
	}
	s.PutUsers([]slack.User{{ID: "U0LATEFIX1", Name: "late", Profile: slack.Profile{DisplayName: "late"}}})
	s.CustomEmoji.Set(map[string]string{"sho": shoURL})
	c.syncAtoms()
	var user, emo *Atom
	for _, a := range c.ed.Doc().Attrs {
		if a.Atom != nil && a.Atom.Kind == AtomUser {
			user = a.Atom
		} else if a.Atom != nil {
			emo = a.Atom
		}
	}
	if user == nil || user.Text != "@late" || emo == nil || emo.URL != shoURL {
		t.Errorf("user %+v, emoji %+v", user, emo)
	}
	if c.atomWait || c.lastVer != c.ed.Version() {
		t.Errorf("waiting %v; version %d counted as an edit after %d", c.atomWait, c.ed.Version(), c.lastVer)
	}
}

// Consecutive emoji in the composer touch, as Slack's texty draws them:
// .c-texty_input .ql-editor img.emoji is 22px with no margin, and Quill's
// guards around an embed are zero-width. The composer gave each emoji a
// pixel on either side, so stretchy custom emoji tiles drew with seams
// (Karim, #clack 2026-11-22). Synthetic.

// TestComposerEmojiTouch: four emoji in a row are drawn edge to edge, each
// box starting where the one before it ends, at 100% and 125%.
func TestComposerEmojiTouch(t *testing.T) {
	st := DefaultEditorStyle(theme.NewShaper())
	for _, scale := range []float32{1, 1.25} {
		ed := NewEditor()
		d := NewDoc()
		for i := 0; i < 4; i++ {
			d.InsertAtom(i, &Atom{Kind: AtomEmoji, ID: "large_green_circle", Text: ":large_green_circle:", Uni: "🟢"})
		}
		ed.SetDoc(d)
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
			Constraints: layout.Exact(image.Pt(600, 60))}
		ed.Layout(gtx, st)
		es := ed.lay.emojis
		if len(es) != 4 {
			t.Fatalf("at %v: %d emoji drawn, want 4", scale, len(es))
		}
		for i := 1; i < len(es); i++ {
			if prev, cur := es[i-1].rect, es[i].rect; cur.Min.X != prev.Max.X {
				t.Errorf("at %v: emoji %d at %v, emoji %d at %v: want them touching", scale, i-1, prev, i, cur)
			}
		}
	}
}

// A canvas edits in the composer's editor, which draws a standard emoji
// with the space richview's canvas text has after it (EditorStyle's
// NativeEmojiGap, the native glyph span's margin-right on a 1x Mac), so
// the text stays put when a canvas block opens for editing. At 2x there's
// none. Synthetic.

func TestComposerNativeEmojiGap(t *testing.T) {
	st := DefaultEditorStyle(theme.NewShaper())
	st.NativeEmojiGap = 4
	for _, c := range []struct {
		scale float32
		gap   int
	}{{1, 4}, {2, 0}} {
		ed := NewEditor()
		d := NewDoc()
		for i := 0; i < 3; i++ {
			d.InsertAtom(i, &Atom{Kind: AtomEmoji, ID: "large_green_circle", Text: ":large_green_circle:", Uni: "🟢"})
		}
		ed.SetDoc(d)
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: c.scale, PxPerSp: c.scale},
			Constraints: layout.Exact(image.Pt(600, 80))}
		ed.Layout(gtx, st)
		es := ed.lay.emojis
		if len(es) != 3 {
			t.Fatalf("at %v: %d emoji drawn, want 3", c.scale, len(es))
		}
		for i := 1; i < len(es); i++ {
			if got := es[i].rect.Min.X - es[i-1].rect.Max.X; got != c.gap {
				t.Errorf("at %v: %dpx after emoji %d, want %d", c.scale, got, i-1, c.gap)
			}
		}
	}
}
