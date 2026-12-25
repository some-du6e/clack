package quip

import (
	"encoding/hex"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/some-du6e/clack/internal/paritytest"
)

func TestApply(t *testing.T) {
	t.Run("QuipRTMLPlain", testQuipRTMLPlain)
	t.Run("QuipApplyCarriesMarkup", testQuipApplyCarriesMarkup)
	t.Run("QuipApplySplit", testQuipApplySplit)
	t.Run("QuipApplyEditKeepsHidden", testQuipApplyEditKeepsHidden)
	t.Run("QuipTitleHolds", testQuipTitleHolds)
	t.Run("QuipApplyRunsUnfollowedAnchor", testQuipApplyRunsUnfollowedAnchor)
	t.Run("QuipSameRTML", testQuipSameRTML)
	t.Run("QuipApplyRunsTypedInLink", testQuipApplyRunsTypedInLink)
}

type applyIn struct {
	Base string `json:"base"`
	Runs []struct {
		Text      string `json:"text"`
		Break     bool   `json:"break"`
		Control   string `json:"control"`
		Bold      bool   `json:"bold"`
		Italic    bool   `json:"italic"`
		Underline bool   `json:"underline"`
		Strike    bool   `json:"strike"`
		Code      bool   `json:"code"`
		Href      string `json:"href"`
	} `json:"runs"`
	RTML string `json:"rtml"`
}

// TestQuipApplyRunsLikeSlack writes each case's edit onto its base and
// holds the RTML to Slack's save writer: CITi's DI over the DOM the RTML
// builds gives the same bytes back, so Slack's editor would save it as
// Clack wrote it. A refused edit compares as "(refused)".
func TestQuipApplyRunsLikeSlack(t *testing.T) {
	s := paritytest.Load[applyIn, string](t, "testdata/parity/quip-apply-runs.json")
	s.Run(t, paritytest.Check[applyIn, string]{Clack: func(t *testing.T, c applyIn) string {
		var runs []Run
		for _, r := range c.Runs {
			runs = append(runs, Run{Text: r.Text, Break: r.Break, Control: r.Control, Bold: r.Bold, Italic: r.Italic,
				Underline: r.Underline, Strike: r.Strike, Code: r.Code, Href: r.Href})
		}
		out, err := ApplyRuns(c.Base, runs)
		if errors.Is(err, ErrUnsupported) {
			return "(refused)"
		}
		if err != nil {
			t.Fatalf("ApplyRuns: %v", err)
		}
		if out != c.RTML {
			t.Errorf("wrote %q, the case says %q", out, c.RTML)
		}
		// no new mark is ever empty (getCompactRtml would lose the text after it)
		if _, marks, ok := ParseRTML(out); !ok {
			t.Errorf("Slack can't parse %q", out)
		} else {
			for _, m := range marks {
				if m.Start == m.End && m.Name != "annotation" {
					t.Errorf("an empty <%s> in %q", m.Name, out)
				}
			}
		}
		return out
	}})
}

// RTMLPlain and RTMLControls read a section as an editor shows it.
func testQuipRTMLPlain(t *testing.T) {
	rtml := `Ask <control id="temp:C:X1"></control> &amp; <b>go</b><br>now`
	if p, ok := RTMLPlain(rtml); !ok || p != "Ask \ufffc & go\nnow" {
		t.Errorf("RTMLPlain = %q, %v", p, ok)
	}
	if ids, ok := RTMLControls(rtml); !ok || len(ids) != 1 || ids[0] != "temp:C:X1" {
		t.Errorf("RTMLControls = %v, %v", ids, ok)
	}
}

// Markup Clack's editor doesn't hold (sub, sup, font) and empty comment
// anchors stay through an edit of the block's text.
func testQuipApplyCarriesMarkup(t *testing.T) {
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
func testQuipApplySplit(t *testing.T) {
	got, err := ApplySplit(`<b>ab<sub>cd</sub></b>ef`, []Run{{Text: "abcd", Bold: true}, {Text: "ef"}},
		[][]Run{{{Text: "abc", Bold: true}}, {{Text: "d", Bold: true}, {Text: "ef"}}})
	if want := []string{`<b>ab<sub>c</sub></b>`, `<b><sub>d</sub></b>ef`}; err != nil || len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("a split: %q, %v; want %q", got, err, want)
	}
	if _, err := ApplySplit(`a<a href="x:y"></a>`, nil, [][]Run{{{Text: "a", Href: "x:y"}}}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("an unsafe link: %v", err)
	}
}

// An editor seeded with less than the section holds (the HTML export drops
// some links, takes none around a mention) keeps the rest through an edit.
func testQuipApplyEditKeepsHidden(t *testing.T) {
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
}

// The document's copy of a title Clack can't build is sent back only while
// it still has the section's text.
func testQuipTitleHolds(t *testing.T) {
	const rtml = `Due <control id="c1"></control> sharp`
	for title, want := range map[string]bool{"Due Nov 7th sharp": true, "Ship Nov 7th sharp": false, "Due Nov 7th": false} {
		if got := titleHolds(title, rtml); got != want {
			t.Errorf("titleHolds(%q) = %v", title, got)
		}
	}
}

// Past maxDiff only the common start and end of an edit are followed: a
// comment anchor in the middle refuses the edit rather than go (the text
// around it was untouched, Slack's withRtml would keep it).
func testQuipApplyRunsUnfollowedAnchor(t *testing.T) {
	a, b := strings.Repeat("a", 2100), strings.Repeat("b", 2100)
	base := a + `<annotation id="z">mid</annotation>` + b
	edited := "Z" + a[1:] + "mid" + b[:len(b)-1] + "Y" // a typo fixed at each end
	_, err := ApplyRuns(base, []Run{{Text: edited}})
	if !errors.Is(err, ErrUnsupported) {
		t.Errorf("an anchor in a stretch too long to follow: %v", err)
	}
	// a short one is followed, and the anchor moves with its characters
	out, err := ApplyRuns(`aa<annotation id="z">mid</annotation>bb`, []Run{{Text: "Za" + "mid" + "bY"}})
	if err != nil || out != `Za<annotation id="z">mid</annotation>bY` {
		t.Errorf("a short edit around an anchor: %q, %v", out, err)
	}
}

// SameRTML holds two RTMLs to the same characters and marks, however the
// marks are cut up.
func testQuipSameRTML(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{`<b>ab</b>`, `<b>a</b><b>b</b>`, true},
		{`<b>Owner: </b><b><control id="x"></control></b>`, `<b>Owner: <control id="x"></control></b>`, true},
		{`ab`, `<b>a</b>b`, false},
		{`<a href="https://a.example">x</a>`, `<a href="https://b.example">x</a>`, false},
		{`ab<annotation id="z"></annotation>cd`, `abcd`, false},
		{`a&nbsp;b`, "a b", true},
		{`Notes<br>`, `Notes`, false},
	} {
		if got := SameRTML(c.a, c.b); got != c.same {
			t.Errorf("SameRTML(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// Typing inside a link keeps the link's own values (its nolink, its file
// id), as the editor's DOM extends the <a> typed in; text that was no link,
// made one with the same href, doesn't take them.
func testQuipApplyRunsTypedInLink(t *testing.T) {
	base := `see <a href="https://example.com/f" data-nolink="true" data-slack-file-id="F123">the file</a> now`
	out, err := ApplyRuns(base, []Run{{Text: "see "}, {Text: "the big file", Href: "https://example.com/f"}, {Text: " now"}})
	if want := `see <a href="https://example.com/f" data-nolink="true" data-slack-file-id="F123">the big file</a> now`; err != nil || out != want {
		t.Errorf("typing inside a link: %q, %v; want %q", out, err, want)
	}
	out, err = ApplyRuns(base, []Run{{Text: "see "}, {Text: "the file now", Href: "https://example.com/f"}})
	if want := `see <a href="https://example.com/f">the file now</a>`; err != nil || out != want {
		t.Errorf("a link over text that was no link: %q, %v; want %q", out, err, want)
	}
}

type newSectionIn struct {
	ID             string         `json:"id"`
	Style          int32          `json:"style"`
	Position       string         `json:"position"`
	RTML           string         `json:"rtml"`
	After          map[string]any `json:"after"`
	ParentStyle    *int32         `json:"parentStyle"`
	ParentPosition string         `json:"parentPosition"`
	Checked        bool           `json:"checked"`
	Session        string         `json:"session"`
	SaveSeq        int64          `json:"saveSeq"`
	Team           string         `json:"team"`
}

// TestQuipNewSectionLikeSlack builds each case's new section after the
// section it follows, against what Slack's own entity saved for one its
// editor made there (K2FO.createNewSection: setSectionAttribute,
// initSibling, then toUpdateBundle and the activity row).
func TestQuipNewSectionLikeSlack(t *testing.T) {
	s := paritytest.Load[newSectionIn, saveSectionOut](t, "testdata/parity/quip-save-new-section.json")
	s.Run(t, paritytest.Check[newSectionIn, saveSectionOut]{Clack: func(t *testing.T, c newSectionIn) saveSectionOut {
		var after Section
		build(t, reflect.ValueOf(&after).Elem(), c.After)
		var parent *Section
		if c.ParentStyle != nil {
			parent = &Section{Style: Ptr(*c.ParentStyle), Position: Ptr(c.ParentPosition)}
		}
		e := Edit{Kind: EditNew, SectionID: c.ID, RTML: c.RTML, Style: c.Style, Position: c.Position, Checked: c.Checked, After: str(after.ID)}
		u, err := NewSection(e, &after, parent, c.Session+"-"+strconv.FormatInt(c.SaveSeq, 10), 1)
		if err != nil {
			t.Fatalf("NewSection: %v", err)
		}
		return saveSectionOut{Hex: hex.EncodeToString(Marshal(u)), LocalSeq: 1}
	}})
}
