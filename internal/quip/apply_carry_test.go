package quip

import (
	"errors"
	"strings"
	"testing"
)

// Markup Clack's editor doesn't hold (sub, sup, font) and empty comment
// anchors stay through an edit of the block's text.
func TestQuipApplyCarriesMarkup(t *testing.T) {
	const empty = `<annotation id="z"></annotation>`
	p := func(s string) []Run { return []Run{{Text: s}} }
	for _, c := range []struct{ name, base, was, now, want string }{
		{"sub", `H<sub>2</sub>O`, "H2O", "H2O!", `H<sub>2</sub>O!`},
		{"sup typed in", `x<sup>ab</sup>`, "xab", "xaZb", `x<sup>aZb</sup>`},
		{"font", `a <f textcolor="#ff0000">red</f> word`, "a red word", "one red word", `one <f textcolor="#ff0000">red</f> word`},
		{"highlight", `a <f bgcolor="#ffee00">mark</f>`, "a mark", "a mark here", `a <f bgcolor="#ffee00">mark</f> here`},
		{"sub gone with its text", `H<sub>2</sub>O`, "H2O", "HO", `HO`},
		{"empty anchor", "ab" + empty + "cd", "abcd", "abce", "ab" + empty + "ce"},
		{"empty anchor first", empty + "ab", "ab", "Zab", "Z" + empty + "ab"},
		{"empty anchor last", "ab" + empty, "ab", "ab!", "ab" + empty + "!"},
		{"empty anchor after a break", "a<br>" + empty + "b", "a\nb", "a\nbc", "a<br>" + empty + "bc"},
	} {
		runs := func(s string) []Run {
			var out []Run
			for i, l := range strings.Split(s, "\n") {
				if i > 0 {
					out = append(out, Run{Break: true})
				}
				out = append(out, p(l)...)
			}
			return out
		}
		got, err := ApplyEdit(c.base, runs(c.was), runs(c.now))
		if err != nil || got != c.want {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
		if same, err := ApplyEdit(c.base, runs(c.was), runs(c.was)); err != nil || !SameRTML(same, c.base) {
			t.Errorf("%s, unchanged: %q, %v", c.name, same, err)
		}
	}
}

// A split puts each mark on the side its characters went.
func TestQuipApplySplit(t *testing.T) {
	got, err := ApplySplit(`<b>ab<sub>cd</sub></b>ef`, []Run{{Text: "abcd", Bold: true}, {Text: "ef"}},
		[][]Run{{{Text: "abc", Bold: true}}, {{Text: "d", Bold: true}, {Text: "ef"}}})
	if want := []string{`<b>ab<sub>c</sub></b>`, `<b><sub>d</sub></b>ef`}; err != nil || len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("a split: %q, %v; want %q", got, err, want)
	}
	if _, err := ApplySplit(`a<a href="x:y"></a>`, nil, [][]Run{{{Text: "a", Href: "x:y"}}}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("an unsafe link: %v", err)
	}
}
