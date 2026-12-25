package composer

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// A URL pasted over selected text in the topic input replaces it as text:
// Texty's acceptSingleUrl needs useWysiwyg && !usePlainTextMode, and a
// plain Texty input has no link format (LPC/: slackemoji, unlink,
// slackmention). The URL is in the value, so Save sends it.
func TestTextyPasteURLOverSelection(t *testing.T) {
	in := newTestTexty("see docs")
	in.ed.SetSelection(4, 8)
	in.ed.paste("https://example.com/docs")
	if got := in.Text(); got != "see https://example.com/docs" {
		t.Errorf("after the paste the input shows %q", got)
	}
	for i, a := range in.ed.Doc().Attrs {
		if a.Link != "" {
			t.Fatalf("rune %d is a link to %q", i, a.Link)
		}
	}
	if !in.Changed() || in.Value() != "see https://example.com/docs" {
		t.Errorf("value %q (changed %v), want the pasted URL in it", in.Value(), in.Changed())
	}
	if got := in.Submit(); got != "see https://example.com/docs" {
		t.Errorf("Save sends %q", got)
	}
}

// Cmd/Ctrl+Z undoes in an input emptied by the user: useChannelTopicInput
// passes no onCmdZWhenEmpty, so LPC/ binds no empty-Z key and Quill's
// history undoes.
func TestTextyUndoWhenEmpty(t *testing.T) {
	in := newTestTexty("hello there")
	e := in.ed
	edPress(e, "A", key.ModShortcut)
	edPress(e, key.NameDeleteBackward, 0)
	if in.Text() != "" {
		t.Fatalf("select-all + Backspace left %q", in.Text())
	}
	edPress(e, "Z", key.ModShortcut)
	if got := in.Text(); got != "hello there" {
		t.Errorf("Mod+Z in the emptied input: %q, want the text back", got)
	}
	if edHas(e, EvUndoEmpty) {
		t.Error("the input asked to unsend a message")
	}
}

// The text-only keys: formatting keys do nothing, Enter adds a line for
// any modifiers (onTextyEnter returns true), and Tab and Escape are not
// the editor's (they go on to the dialog).
func TestTextyKeys(t *testing.T) {
	in := newTestTexty("ab")
	e := in.ed
	e.SetSelection(0, 2)
	for _, k := range []key.Name{"B", "I", "U"} {
		edPress(e, k, key.ModShortcut)
	}
	edPress(e, "X", key.ModShortcut|key.ModShift)
	edPress(e, "C", key.ModShortcut|key.ModShift)
	for i, a := range e.Doc().Attrs {
		if a.Style != 0 || a.Link != "" {
			t.Errorf("rune %d formatted: %+v", i, a)
		}
	}
	for _, l := range e.Doc().Lines {
		if l.Kind != Para {
			t.Errorf("line kind %v", l.Kind)
		}
	}
	e.SetSelection(2, 2)
	edPress(e, key.NameReturn, 0)
	edPress(e, key.NameReturn, key.ModShortcut)
	if got := in.Text(); got != "ab\n\n" || edHas(e, EvSubmit) {
		t.Errorf("Enter: %q (submit %v), want two new lines", got, edHas(e, EvSubmit))
	}
	for _, f := range e.keyFilters() {
		if kf, ok := f.(key.Filter); ok && (kf.Name == key.NameTab || kf.Name == key.NameEscape) {
			t.Errorf("the input takes %v", kf.Name)
		}
	}
}

// TextyLengthWarning past the input's maxLength (250): Texty counts the
// text as shown (pills by their labels) and only warns; nothing is cut.
func TestTextyOverLimit(t *testing.T) {
	in := newTestTexty(strings.Repeat("a", 249))
	if n := textyOver(in); n != 0 {
		t.Errorf("249 characters: %d over", n)
	}
	edType(in.ed, "bc")
	if n := textyOver(in); n != 1 || len(in.Text()) != 251 {
		t.Errorf("251 characters: %d over, text %d long", n, len(in.Text()))
	}
	// no names: the pill shows @U0FAKE00003 (12)
	in = newTestTexty(strings.Repeat("a", 240) + " <@U0FAKE00003>")
	if n := textyOver(in); n != 3 {
		t.Errorf("240 + space + a 12-character pill: %d over, want 3", n)
	}
}

// nilTextyHost has no core: mentions show their ids, no emoji resolve.
type nilTextyHost struct{}

func (nilTextyHost) Core() *core.App { return nil }

func (nilTextyHost) Images() *imgcache.Cache { return nil }

// newTestTexty is a topic input (maxLength 250) over text.
func newTestTexty(text string) *TextyInput { return NewTextyInput(nilTextyHost{}, text, "", 250) }

// textyOver is the input's TextyLengthWarning count.
func textyOver(t *TextyInput) int { return t.OverLimit() }

// Cutting a pill and pasting it back keeps the pill (Texty reads its own
// slack/texty clipboard first, with the input's formats: slackmention and
// slackemoji), so the saved topic keeps the mention.
func TestTextyPillCutPaste(t *testing.T) {
	in := newTestTexty("Ask <@U0FAKE00003> now")
	e := in.ed
	base := in.Value()
	// what copySel keeps for the editor's own paste
	sl := e.Doc().Slice(4, 5)
	e.clipText, e.clipDoc = sl.copyText(), sl
	e.SetSelection(4, 5)
	e.deleteSel()
	e.SetSelection(e.Doc().Len(), e.Doc().Len())
	e.paste(e.clipText)
	if a := e.Doc().Attrs[e.Doc().Len()-1].Atom; a == nil || a.Kind != AtomUser || a.ID != "U0FAKE00003" {
		t.Fatalf("the pasted pill is %+v (text %q)", a, in.Text())
	}
	if got := in.Value(); got != "Ask  now<@U0FAKE00003|@U0FAKE00003>" || got == base {
		t.Errorf("value %q", got)
	}
	if got := in.Submit(); got != "Ask  now<@U0FAKE00003>" {
		t.Errorf("Save sends %q", got)
	}
}

func textyFrame(in *TextyInput, maxH int) layout.Dimensions {
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Now: time.Now(),
		Constraints: layout.Constraints{Max: image.Pt(400, maxH)}}
	return in.Layout(gtx, theme.New(false), theme.New(false).C.Fg)
}

// BasicContainer's five lines (numMinLines = numMaxLines = 5): the box's
// text area is 110px tall whatever the text, and longer text scrolls.
func TestTextyFiveLines(t *testing.T) {
	for _, text := range []string{"one line", strings.Repeat("line\n", 20) + "end"} {
		in := newTestTexty(text)
		if d := textyFrame(in, 1000); d.Size.Y != 5*22 {
			t.Errorf("%q: %dpx tall, want %d", text[:8], d.Size.Y, 5*22)
		}
	}
}

// overlayHost records the overlays it is asked to show.
type overlayHost struct {
	*slickHost
	shown []popups.Overlay
}

func (h *overlayHost) ShowOverlay(o popups.Overlay) { h.shown = append(h.shown, o) }

// A paste over 50,000 characters is refused and PasteLimitDialog (Jv6G)
// opens: TextyInput's onPasteLimit without a host handler.
func TestTextyPasteLimitDialog(t *testing.T) {
	h := &overlayHost{slickHost: &slickHost{th: theme.New(false)}}
	in := NewTextyInput(h, "topic", "", 250)
	in.ed.paste(strings.Repeat("x", 50001))
	textyFrame(in, 1000)
	if in.Text() != "topic" {
		t.Errorf("the refused paste went in: %d characters", len(in.Text()))
	}
	if len(h.shown) != 1 {
		t.Fatalf("%d overlays, want the paste-limit dialog", len(h.shown))
	}
	if m, ok := h.shown[0].(*popups.Modal); !ok || m.Title() != "That’s a bit too long to paste" {
		t.Errorf("overlay %T, want PasteLimitDialog", h.shown[0])
	}
}

// emojiDoc is n custom emoji pills: n runes, 14 characters each as sent.
func emojiDoc(n int) *Doc {
	d := NewDoc()
	end := 0
	for range n {
		end = d.InsertAtom(end, &Atom{Kind: AtomEmoji, ID: "test_emoji", Text: ":test_emoji:"})
	}
	return d
}

func TestOverLimit(t *testing.T) {
	t.Run("OverLimitCustomEmoji", subOverLimitCustomEmoji)
	t.Run("OverLimitLongLinks", subOverLimitLongLinks)
	t.Run("TextyOverLimitEmoji", subTextyOverLimitEmoji)
}

// A message of emoji pills can be far past the limit while holding fewer
// than half as many runes as it: it is counted, the warning shows the
// excess, and neither Enter nor the button sends it.
func subOverLimitCustomEmoji(t *testing.T) {
	const size = len(":test_emoji:")
	fit := composerMaxLength / size
	over := (fit+1)*size - composerMaxLength
	if fit+2 >= composerMaxLength/2 {
		t.Fatal("the fixture must hold fewer runes than half the limit")
	}
	if got := charsOverLimit(emojiDoc(fit)); got != 0 {
		t.Fatalf("%d emoji: %d over, want 0", fit, got)
	}

	app, fs := syntheticApp(t)
	stubTyping(t)
	c := freshComposer(t, &slickHost{app: app, th: theme.New(false)})
	c.ed.SetDoc(emojiDoc(fit))
	if got := c.overLimit(); got != 0 {
		t.Fatalf("overLimit under the limit = %d", got)
	}
	c.ed.SetDoc(emojiDoc(fit + 1))
	if got := c.overLimit(); got != over {
		t.Fatalf("overLimit = %d, want %d", got, over)
	}
	if got, want := lengthWarningText(c.overLimit()), "-"+groupDigits(over); got != want {
		t.Fatalf("warning %q, want %q", got, want)
	}
	if st := (chromeState{CanSend: true, OverLimit: c.overLimit()}); !st.sendOff() {
		t.Fatal("send stays enabled over the limit")
	}
	c.submit()
	time.Sleep(150 * time.Millisecond)
	if n := len(fs.called("chat.postMessage")); n != 0 {
		t.Fatalf("%d chat.postMessage calls over the limit", n)
	}
	if got := c.ed.Doc().Len(); got != fit+1 {
		t.Fatalf("composer holds %d runes, want %d", got, fit+1)
	}
}

// A few long labelled links count in full too.
func subOverLimitLongLinks(t *testing.T) {
	d := NewDoc()
	d.Insert(0, "x", Attr{Link: "https://example.com/" + strings.Repeat("a", composerMaxLength)})
	if got, want := charsOverLimit(d), len("x")+len("https://example.com/"); got != want {
		t.Fatalf("%d over, want %d", got, want)
	}
}

// A plain Texty input counts emoji pills the same way.
func subTextyOverLimitEmoji(t *testing.T) {
	in := newTestTexty("")
	in.ed.SetDoc(emojiDoc(21))
	if got, want := in.OverLimit(), 21*len(":test_emoji:")-250; got != want {
		t.Fatalf("%d over, want %d", got, want)
	}
}
