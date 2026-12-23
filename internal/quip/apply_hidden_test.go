package quip

import (
	"errors"
	"testing"
)

// An editor seeded with less than the section holds (the HTML export drops
// some links, takes none around a mention) keeps the rest through an edit.
func TestQuipApplyEditKeepsHidden(t *testing.T) {
	const ctl = `<control id="c1"></control>`
	plain := func(s string) Run { return Run{Text: s} }
	link := func(s, href string) Run { return Run{Text: s, Href: href} }
	for _, c := range []struct {
		name, base string
		orig, runs []Run
		want       string
	}{
		{"hidden link, text beside it edited", `Call <a href="tel:+15550100">us</a> now`,
			[]Run{plain("Call us now")}, []Run{plain("Ring us now")},
			`Ring <a href="tel:+15550100">us</a> now`},
		{"typed inside a hidden link", `<a href="tel:+15550100">ab</a>`,
			[]Run{plain("ab")}, []Run{plain("aXb")}, `<a href="tel:+15550100">aXb</a>`},
		{"a scheme the export drops", `<a href="smb://host/share">share</a> here`,
			[]Run{plain("share here")}, []Run{plain("share there")},
			`<a href="smb://host/share">share</a> there`},
		{"text made bold over a hidden link", `<a href="tel:+15550100">us</a>`,
			[]Run{plain("us")}, []Run{{Text: "us", Bold: true}}, `<a href="tel:+15550100"><b>us</b></a>`},
		{"a link around a mention", `<a href="https://example.com/x">see ` + ctl + ` now</a>`,
			[]Run{link("see ", "https://example.com/x"), {Control: "c1"}, link(" now", "https://example.com/x")},
			[]Run{link("see ", "https://example.com/x"), {Control: "c1"}, link(" soon", "https://example.com/x")},
			`<a href="https://example.com/x">see ` + ctl + ` soon</a>`},
		{"the link around a mention taken off", `<a href="https://example.com/x">see ` + ctl + `</a>`,
			[]Run{link("see ", "https://example.com/x"), {Control: "c1"}},
			[]Run{plain("see "), {Control: "c1"}}, `see ` + ctl},
		{"two links with one href", `<a href="https://example.com" data-nolink="true">a</a><a href="https://example.com">b</a> c`,
			[]Run{link("ab", "https://example.com"), plain(" c")},
			[]Run{link("ab", "https://example.com"), plain(" d")},
			`<a href="https://example.com" data-nolink="true">a</a><a href="https://example.com">b</a> d`},
		{"tag attributes and empty tags", `a<b></b> <b class="x">b</b>`,
			[]Run{plain("a "), {Text: "b", Bold: true}},
			[]Run{plain("z "), {Text: "b", Bold: true}}, `z <b>b</b>`},
		{"bold taken off stays off", `<b>ab</b>`,
			[]Run{{Text: "ab", Bold: true}}, []Run{plain("ab")}, `ab`},
	} {
		got, err := ApplyEdit(c.base, c.orig, c.runs)
		if err != nil || got != c.want {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
		// left as it was, the section is the same
		same, err := ApplyEdit(c.base, c.orig, c.orig)
		if err != nil || !SameRTML(same, c.base) {
			t.Errorf("%s, unchanged: %q, %v", c.name, same, err)
		}
	}
	if _, err := ApplyEdit(`ab<annotation id="z"></annotation>cd`, []Run{plain("abcd")}, []Run{plain("abce")}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("an empty comment anchor: %v", err)
	}
}

// The document's copy of a title Clack can't build is sent back only while
// it still has the section's text.
func TestQuipTitleHolds(t *testing.T) {
	const rtml = `Due <control id="c1"></control> sharp`
	for title, want := range map[string]bool{"Due Nov 7th sharp": true, "Ship Nov 7th sharp": false, "Due Nov 7th": false} {
		if got := titleHolds(title, rtml); got != want {
			t.Errorf("titleHolds(%q) = %v", title, got)
		}
	}
}
