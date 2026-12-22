package views

import (
	"testing"
	"time"
	"unicode/utf8"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// A message converted before its custom emoji loaded draws it once it has,
// lays out again for it, and leaves core's document and typed text alone.
func TestLateEmoji(t *testing.T) {
	app, _, release := actNamesApp(t)
	release()
	b := newBase(&slickHost{app: app, th: theme.New(false)})
	text := func(s string) richtext.Span { return richtext.Span{Kind: richtext.Text, Text: s, Style: richtext.Bold} }
	m := &core.Message{Channel: "C1", TS: "1700000001.000100", Refs: core.MsgRefs{Emoji: []string{"late-one"}},
		Doc: richtext.Doc{Blocks: []richtext.Block{
			{Kind: richtext.Paragraph, Spans: []richtext.Span{text("a :late-one: b :typed:")}},
			{Kind: richtext.Preformatted, Spans: []richtext.Span{text(":late-one:")}},
		}}}
	got, sig := b.lateEmoji(m)
	if got != m {
		t.Fatal("an unknown emoji changed the message")
	}
	const url = "https://emoji.example/late.png"
	app.S.CustomEmoji.Put("late-one", url)
	app.S.CustomEmoji.Put("typed", url)
	got, sig2 := b.lateEmoji(m)
	ss := got.Doc.Blocks[0].Spans
	if len(ss) != 3 || ss[1].Kind != richtext.Emoji || ss[1].URL != url || ss[2].Text != " b :typed:" || ss[0].Style != richtext.Bold {
		t.Errorf("spans %+v", ss)
	}
	if got.Doc.Blocks[1].Spans[0].Kind != richtext.Text {
		t.Error("an emoji in a code block")
	}
	if sig == sig2 {
		t.Error("the layout's version didn't move")
	}
	if len(m.Doc.Blocks[0].Spans) != 1 {
		t.Error("core's document was written")
	}
	r := core.Reaction{Name: "late-one"}
	if u := b.reactionURL(&r); u != url {
		t.Errorf("reaction image %q", u)
	}
	p := richLineCache{}.get("x :late-one:", app.EmojiVersion(), app.Mrkdwn, time.Now())
	if len(p) != 2 || p[1].URL != url {
		t.Errorf("purpose %+v", p)
	}
}

// The search term's place in a title is a range of the title, whatever
// lower case does to the term's length (it panicked).
func TestFoldIndex(t *testing.T) {
	for _, c := range []struct {
		s, q     string
		from, to int
	}{{"Go back", "BACK", 3, 7}, {"Quick", "\u212a", 4, 5}, {"Go", "x", -1, -1}, {"Go", "", -1, -1}} {
		if f, to := foldIndex(c.s, c.q); f != c.from || to != c.to {
			t.Errorf("%q in %q: %d,%d", c.q, c.s, f, to)
		}
	}
}

func TestFriendlyErrCutsWholeCharacters(t *testing.T) {
	s := "x"
	for range 100 {
		s += "é"
	}
	if got := friendlyErr(errString(s)); !utf8.ValidString(got) {
		t.Errorf("%q", got)
	}
}
