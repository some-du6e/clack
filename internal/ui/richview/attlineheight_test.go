package richview

import (
	"testing"

	"github.com/some-du6e/clack/internal/slack"
)

// .c-message_attachment__body and __pretext are 15px/1.5, the footer
// 12px/1.25.
func TestAttachmentLineHeights(t *testing.T) {
	d := attDoc("x", slack.Attachment{ID: 1, Pretext: "Before", Title: "Heading", Text: "alpha\nbravo", Footer: "Footnote"})
	v := New(d, Options{})
	v.relayout(newTestStyle(), 600, 2, 2)
	for word, want := range map[string]int{"Before": 45, "Heading": 45, "alpha": 45, "bravo": 45, "Footnote": 30} {
		f := findFrag(t, &v.d, word)
		if got := f.bot - f.top; got != want {
			t.Errorf("%q line is %dpx at 2x, want %d", word, got, want)
		}
	}
}
