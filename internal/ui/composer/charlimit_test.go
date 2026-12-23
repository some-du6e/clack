package composer

import (
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/ui/theme"
)

// emojiDoc is n custom emoji pills: n runes, 14 characters each as sent.
func emojiDoc(n int) *Doc {
	d := NewDoc()
	end := 0
	for range n {
		end = d.InsertAtom(end, &Atom{Kind: AtomEmoji, ID: "test_emoji", Text: ":test_emoji:"})
	}
	return d
}

// A message of emoji pills can be far past the limit while holding fewer
// than half as many runes as it: it is counted, the warning shows the
// excess, and neither Enter nor the button sends it.
func TestOverLimitCustomEmoji(t *testing.T) {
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
func TestOverLimitLongLinks(t *testing.T) {
	d := NewDoc()
	d.Insert(0, "x", Attr{Link: "https://example.com/" + strings.Repeat("a", composerMaxLength)})
	if got, want := charsOverLimit(d), len("x")+len("https://example.com/"); got != want {
		t.Fatalf("%d over, want %d", got, want)
	}
}

// A plain Texty input counts emoji pills the same way.
func TestTextyOverLimitEmoji(t *testing.T) {
	in := newTestTexty("")
	in.ed.SetDoc(emojiDoc(21))
	if got, want := in.OverLimit(), 21*len(":test_emoji:")-250; got != want {
		t.Fatalf("%d over, want %d", got, want)
	}
}
