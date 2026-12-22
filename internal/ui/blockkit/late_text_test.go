package blockkit

import (
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"

	"github.com/some-du6e/clack/internal/richtext"
)

const lateEmojiURL = "https://emoji.example/late-fixture.png"

func hasLateEmoji(d richtext.Doc) bool {
	for _, b := range d.Blocks {
		for _, s := range b.Spans {
			if s.Kind == richtext.Emoji && s.URL == lateEmojiURL {
				return true
			}
		}
	}
	return false
}

// A modal opened before emoji.list landed draws its custom emoji once it
// has, in a section's text and in a block richview draws whole.
func TestSurfaceLateEmoji(t *testing.T) {
	h, app := visibleHost()
	s, _ := modalSurface(t, h,
		map[string]any{"type": "section", "block_id": "s", "text": map[string]any{"type": "mrkdwn", "text": "go :late-fixture:"}},
		map[string]any{"type": "context", "block_id": "c", "elements": []any{map[string]any{"type": "mrkdwn", "text": "x"}}},
	)
	tv := newTextView(h, Text{Type: "mrkdwn", Text: "go :late-fixture:"})
	app.S.CustomEmoji.Put("late-fixture", lateEmojiURL)
	s.Layout(visGtx(480))
	tv.height(visGtx(480), 400)
	found := false
	for _, v := range s.texts {
		found = found || hasLateEmoji(v.Doc())
	}
	if !found || !hasLateEmoji(tv.v.Doc()) {
		t.Errorf("late emoji: surface %v, text view %v", found, hasLateEmoji(tv.v.Doc()))
	}
}

// plain_text with a character mrkdwn reads ("Q&A") still draws its emoji,
// and emoji: false draws none.
func TestPlainTextEmoji(t *testing.T) {
	h, app := visibleHost()
	app.S.CustomEmoji.Put("late-fixture", lateEmojiURL)
	d := docOfText(h, Text{Type: "plain_text", Text: "Q&amp;A *now* :late-fixture:"})
	if !hasLateEmoji(d) || !strings.HasPrefix(richtext.PlainText(d), "Q&A *now*") {
		t.Errorf("%+v", d)
	}
	off := false
	if hasLateEmoji(docOfText(h, Text{Type: "plain_text", Text: "a :late-fixture:", Emoji: &off})) || textOf(&Text{Text: ":tada:", Emoji: &off}) != ":tada:" {
		t.Error("emoji: false drew an emoji")
	}
}

// A long input label and a long error take the lines they need instead of
// drawing over the control and the next block.
func TestInputBlockWraps(t *testing.T) {
	h, _ := visibleHost()
	input := func(label string) map[string]any {
		return map[string]any{"type": "input", "block_id": "i", "label": rhythmText(label),
			"element": map[string]any{"type": "plain_text_input", "action_id": "a"}}
	}
	s, short := modalSurface(t, h, input("Name"))
	if _, long := modalSurface(t, h, input(strings.Repeat("a long synthetic label ", 10))); long < short+22 {
		t.Errorf("a wrapping label's block is %d high, a short one's %d", long, short)
	}
	s.errs["i"] = "No."
	one := s.Layout(visGtx(480)).Size.Y
	s.errs["i"] = strings.Repeat("a long synthetic error ", 12)
	if two := s.Layout(visGtx(480)).Size.Y; two < one+18 {
		t.Errorf("a wrapping error's block is %d high, a one-line one's %d", two, one)
	}
}

// Picking a row of a multi external select clears the search, which
// empties the list: the frame of the click draws no row that is gone.
func TestMultiSelectPickClearsRows(t *testing.T) {
	h, _ := visibleHost()
	s, _ := modalSurface(t, h, map[string]any{"type": "input", "block_id": "i", "label": rhythmText("Pick"),
		"element": map[string]any{"type": "multi_external_select", "action_id": "a"}})
	b := &s.blocks[0]
	m := &selectMenu{w: s.widget(b, b.Element), query: "abc"}
	for _, v := range []string{"a", "b"} {
		m.items = append(m.items, item{opt: &Option{Text: Text{Type: "plain_text", Text: v}, Value: v}, label: v})
	}
	m.rows = make([]tap, 2)
	var r input.Router
	frame := func() {
		gtx := visGtx(480)
		gtx.Source = r.Source()
		m.Layout(gtx)
		r.Frame(gtx.Ops)
	}
	frame()
	pt := f32.Pt(100, 62) // the first row: a 28px field, 4 and 12px, half of 36
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt})
	frame()
	if got := m.w.value().SelectedOptions; len(got) != 1 || got[0].Value != "a" || len(m.items) != 0 {
		t.Errorf("picked %+v, %d rows left", got, len(m.items))
	}
}
