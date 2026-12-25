package popups

import (
	"image"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"gioui.org/io/key"

	"github.com/some-du6e/clack/internal/core"
)

// The search box's completers (search_filter_ac.go, search_filter_menu.go):
// ltuT's getMatch over the text before the caret, Texty's @ and #
// triggers, getInsertData's tokens and their request forms, and the
// popover flow against internal/fakeslack.

// getMatch: a supported modifier at the start or after whitespace, its
// value the rest of the text (single spaces allowed, no double space, no
// space before #, @ or another modifier, at most four spaces in all);
// before:, after: and on: go to the date picker while
// omni_date_quick_filters is on.
func testSearchFilterMatch(t *testing.T) {
	type want struct {
		typ, mod, value string
		start, anchor   int
	}
	cases := []struct {
		text      string
		dateQuick bool
		ok        bool
		w         want
	}{
		{"from:", true, true, want{"from", "from:", "", 0, 5}},
		{"from:kar", true, true, want{"from", "from:", "kar", 0, 5}},
		{"FROM:Kar", true, true, want{"from", "FROM:", "Kar", 0, 5}},
		{"zephyr from:kar", true, true, want{"from", "from:", "kar", 7, 12}},
		{"-in:gen", true, true, want{"in", "-in:", "gen", 0, 4}},
		{"zephyr -with:ann b", true, true, want{"with", "-with:", "ann b", 7, 13}},
		{"from: kar", true, true, want{"from", "from:", "kar", 0, 5}},
		{"from:@kar", true, true, want{"from", "from:", "@kar", 0, 5}},
		{"from:kar in:", true, true, want{"in", "in:", "", 9, 12}},
		{"has::smi", true, true, want{"has", "has:", ":smi", 0, 4}},
		{"is:th", true, true, want{"is", "is:", "th", 0, 3}},
		{"during:", true, true, want{"during", "during:", "", 0, 7}},
		{"before:", false, true, want{"before", "before:", "", 0, 7}},
		{"before:", true, false, want{}},
		{"on:2026", true, false, want{}},
		{"xfrom:kar", true, false, want{}},
		{"from:  kar", true, false, want{}},
		{"from: #gen", true, false, want{}},
		{"from: @kar", true, false, want{}},
		{"from::kar", true, false, want{}},
		{"from:a b c d e", true, true, want{"from", "from:", "a b c d e", 0, 5}},
		{"from:a b c d e f", true, false, want{}},
		{"from:kar #gen", true, false, want{}},
		{"zephyr", true, false, want{}},
		{"from", true, false, want{}},
	}
	for _, c := range cases {
		m, ok := srFilterMatch([]rune(c.text), c.dateQuick)
		if ok != c.ok {
			t.Errorf("%q: match %v, want %v (%+v)", c.text, ok, c.ok, m)
			continue
		}
		if !ok {
			continue
		}
		got := want{m.typ, m.mod, m.value, m.start, m.anchor}
		if got != c.w || m.end != len([]rune(c.text)) || m.kind != srACFilter {
			t.Errorf("%q: %+v (end %d), want %+v", c.text, got, m.end, c.w)
		}
	}
	if q := srFilterQuery("-from: kar "); q != "kar" {
		t.Errorf("normalizeQuery: %q", q)
	}
}

// Texty's @ and # completers: the word before the caret, or an @ at a word
// boundary with single spaces after it.
func testSearchMentionMatch(t *testing.T) {
	cases := []struct {
		text  string
		kind  srACKind
		value string
		start int
	}{
		{"@kar", srACMember, "kar", 0},
		{"@", srACMember, "", 0},
		{"zephyr @kar", srACMember, "kar", 7},
		{"@karim h", srACMember, "karim h", 0},
		{"#gen", srACChannel, "gen", 0},
		{"in #gen-er", srACChannel, "gen-er", 3},
		{"a@kar", srACNone, "", 0},
		{"@kar!", srACNone, "", 0},
		{"zephyr", srACNone, "", 0},
	}
	for _, c := range cases {
		m, ok := srMentionMatch([]rune(c.text))
		if ok != (c.kind != srACNone) || ok && (m.kind != c.kind || m.value != c.value || m.start != c.start || m.anchor != c.start) {
			t.Errorf("%q: %v %+v, want kind %v value %q at %d", c.text, ok, m, c.kind, c.value, c.start)
		}
	}
}

// getInsertData: what a pick puts in the box and what the search gets.
func testSearchFilterPick(t *testing.T) {
	from, _ := srFilterMatch([]rune("from:kar"), true)
	notFrom, _ := srFilterMatch([]rune("-From:kar"), true)
	in, _ := srFilterMatch([]rune("in:gen"), true)
	is, _ := srFilterMatch([]rune("is:th"), true)
	typ, _ := srFilterMatch([]rune("type:can"), true)
	has, _ := srFilterMatch([]rune("has::smi"), true)
	at, _ := srMentionMatch([]rune("@kar"))
	hash, _ := srMentionMatch([]rune("#gen"))
	karim := srACItem{kind: srAIMember, id: "U1", label: "karim", mention: "Karim"}
	gen := srACItem{kind: srAIChannel, id: "C1", label: "general"}
	priv := srACItem{kind: srAIChannel, id: "C2", label: "secret", private: true}
	cases := []struct {
		m                srACMatch
		it               srACItem
		label, req, icon string
		mention          bool
	}{
		{from, karim, "from:@Karim", "from:<@U1>", "user", false},
		{notFrom, karim, "-From:@Karim", "-from:<@U1>", "user", false},
		{in, gen, "in:general", "in:<#C1|general>", "channel", false},
		{in, priv, "in:secret", "in:<#C2|secret>", "lock-filled", false},
		{in, karim, "in:@Karim", "in:<@U1>", "user", false},
		{in, srACStatic(srACValues("in", true, false), "in", "")[0], "in:activity", "in:activity", "notifications", false},
		{is, srACStatic(srACValues("is", true, false), "is", "th")[0], "is:thread", "is:thread", "threads", false},
		{typ, srACStatic(srACValues("type", true, false), "type", "can")[0], "type:canvases & posts", "type:canvases", "canvas", false},
		{has, srACItem{kind: srAIEmoji, id: "smile", label: "smile"}, "has::smile:", "has::smile:", "reaction", false},
		{at, karim, "@Karim", "<@U1>", "", true},
		{hash, gen, "#general", "<#C1|general>", "", true},
	}
	for _, c := range cases {
		tok := srACPick(c.m, c.it)
		if tok.label != c.label || tok.req != c.req || tok.icon != c.icon || tok.mention != c.mention {
			t.Errorf("%q + %s: %+v, want %q %q %q", c.m.match, c.it.label, tok, c.label, c.req, c.icon)
		}
	}
	// searchStaticValues: labels starting with the query, in Slack's order
	var labels []string
	for _, it := range srACStatic(srACValues("is", true, false), "is", "") {
		labels = append(labels, it.label)
	}
	if strings.Join(labels, ",") != "Saved,To-dos,Thread,DM" {
		t.Errorf("is: values %q", labels)
	}
	if v := srACStatic(srACValues("is", false, false), "is", "t"); len(v) != 1 || v[0].id != "thread" {
		t.Errorf("is:t (no to-dos) %+v", v)
	}
	if v := srACStatic(srACValues("during", true, false), "during", "this"); len(v) != 3 || v[0].text != "week" {
		t.Errorf("during:this %+v", v)
	}
}

// Tokens follow edits: kept before and after the change, unwrapped when it
// touches them; the request query swaps each label for its ref.
func testSearchTokens(t *testing.T) {
	tok := srToken{start: 7, label: "from:@Karim", req: "from:<@U1>"}
	text := "zephyr from:@Karim "
	toks := []srToken{tok}
	if q := srRequestQuery(text, toks); q != "zephyr from:<@U1> " {
		t.Errorf("request query %q", q)
	}
	if got := srShiftTokens(toks, text, text+"x"); len(got) != 1 || got[0].start != 7 {
		t.Errorf("typing after: %+v", got)
	}
	if got := srShiftTokens(toks, text, "a "+text); len(got) != 1 || got[0].start != 9 {
		t.Errorf("typing before: %+v", got)
	}
	if got := srShiftTokens(toks, text, "zephyr from:@Karm "); len(got) != 0 {
		t.Errorf("an edit inside kept the token: %+v", got)
	}
	if q := srRequestQuery("zephyr from:@Karm ", nil); q != "zephyr from:@Karm " {
		t.Errorf("plain text changed: %q", q)
	}
}

// The popover: typing from: and a name opens the people menu under the
// box (the suggestions and the footer hide); Enter takes the person as a
// from:@Name token and a second Enter searches from:<@U…>; Escape closes
// the menu but not the popover; in: lists Activity first; @name picks a
// mention; a query that holds refs opens with its tokens.
func testSearchPopoverFilterCompleter(t *testing.T) {
	e := srNewEnv(t, false)
	who := srTestPerson(t, e)
	p := NewSearchPopover(e.h, "", image.Rectangle{})
	d := &srDrv{size: image.Pt(1280, 800), w: p}
	d.frame()
	d.frame()
	srType(d, p, "from:"+who.RealName)
	d.until(t, "the from: match", func() bool { return p.ac.m.kind == srACFilter && p.ac.m.typ == "from" })
	d.until(t, "the people menu", func() bool {
		return p.ac.open && slices.ContainsFunc(p.ac.items, func(it srACItem) bool { return it.id == who.ID })
	})
	if p.ac.m.value != who.RealName || !p.ac.pseudo || p.ac.sel != 0 {
		t.Fatalf("match %+v pseudo %v sel %d", p.ac.m, p.ac.pseudo, p.ac.sel)
	}
	x := d.scan()
	if srHas(x, "Show results for: ") || srHas(x, "Give feedback") {
		t.Errorf("the suggestion list or its footer shows under the menu: %q", x)
	}
	if !srHas(x, "to navigate") || !srHas(x, who.Name) {
		t.Errorf("no menu row or help: %q", x)
	}
	i := slices.IndexFunc(p.ac.items, func(it srACItem) bool { return it.id == who.ID })
	p.ac.sel, p.ac.pseudo = i, false
	d.press(key.NameReturn)
	want := "from:@" + who.DisplayName + " "
	if p.Dismissed() || p.ed.Text() != want || len(p.tokens) != 1 || p.tokens[0].req != "from:<@"+who.ID+">" {
		t.Fatalf("after Enter: dismissed %v text %q tokens %+v", p.Dismissed(), p.ed.Text(), p.tokens)
	}
	if p.ac.open || !slices.Contains(srTitles(p.rows, srRShow), strings.TrimSpace(want)) {
		t.Fatalf("menu open %v, Show results rows %q", p.ac.open, srTitles(p.rows, srRShow))
	}
	for i := range p.rows {
		if p.rows[i].kind == srRShow {
			p.setSel(i)
		}
	}
	d.press(key.NameReturn)
	if got := e.h.navs[len(e.h.navs)-1]; got != "search?q="+url.QueryEscape("from:<@"+who.ID+">") {
		t.Errorf("searched %q", got)
	}

	// Escape closes the menu, not the popover; in: lists Activity first
	p2 := NewSearchPopover(e.h, "", image.Rectangle{})
	d2 := &srDrv{size: image.Pt(1280, 800), w: p2}
	d2.frame()
	d2.frame()
	srType(d2, p2, "in:")
	d2.until(t, "the in: menu", func() bool { return p2.ac.open && len(p2.ac.items) > 1 })
	if it := p2.ac.items[0]; it.kind != srAIValue || it.label != "Activity" {
		t.Errorf("in: first row %+v", it)
	}
	d2.press(key.NameDownArrow)
	if p2.ac.pseudo || p2.ac.sel != 0 {
		t.Errorf("the first ↓: pseudo %v sel %d", p2.ac.pseudo, p2.ac.sel)
	}
	d2.press(key.NameEscape)
	if p2.Dismissed() || p2.ac.open {
		t.Fatalf("Escape: dismissed %v menu %v", p2.Dismissed(), p2.ac.open)
	}
	d2.frame()
	if p2.ac.open {
		t.Error("the menu came back without typing")
	}

	// @name: Tab takes the person as a mention
	p3 := NewSearchPopover(e.h, "", image.Rectangle{})
	d3 := &srDrv{size: image.Pt(1280, 800), w: p3}
	d3.frame()
	d3.frame()
	srType(d3, p3, "@"+who.RealName)
	d3.until(t, "the @ match", func() bool { return p3.ac.m.kind == srACMember && p3.ac.m.value == who.RealName })
	d3.until(t, "the @ menu", func() bool {
		return p3.ac.open && p3.ac.m.kind == srACMember && slices.ContainsFunc(p3.ac.items, func(it srACItem) bool { return it.id == who.ID })
	})
	p3.ac.sel = slices.IndexFunc(p3.ac.items, func(it srACItem) bool { return it.id == who.ID })
	p3.ac.pseudo = false
	d3.press(key.NameTab)
	if p3.ed.Text() != "@"+who.DisplayName+" " || len(p3.tokens) != 1 || !p3.tokens[0].mention || p3.reqQuery(p3.ed.Text()) != "<@"+who.ID+"> " {
		t.Errorf("after Tab: %q %+v", p3.ed.Text(), p3.tokens)
	}

	// a query with refs opens as its tokens, and the box's own query opens
	// no menu (Texty completes what the user types)
	p4 := NewSearchPopover(e.h, "from:<@"+who.ID+"> zephyr", image.Rectangle{})
	if p4.ed.Text() != "from:@"+who.DisplayName+" zephyr" || len(p4.tokens) != 1 || p4.reqQuery(p4.query) != "from:<@"+who.ID+"> zephyr" {
		t.Errorf("display query %q tokens %+v", p4.ed.Text(), p4.tokens)
	}
	if s := SearchDisplayText(e.h, "in:<#C0FAKE00001|general> <@"+who.ID+">"); s != "in:general @"+who.DisplayName {
		t.Errorf("SearchDisplayText %q", s)
	}
	p5 := NewSearchPopover(e.h, "zephyr from:", image.Rectangle{})
	d5 := &srDrv{size: image.Pt(1280, 800), w: p5}
	for i := 0; i < 5; i++ {
		d5.frame()
	}
	if p5.ac.open {
		t.Error("the query the box opened with opened the menu")
	}
}

// srTestPerson is the fake's first person (lowest id) with a display
// name and a two-word real name.
func srTestPerson(t *testing.T, e *srEnv) core.User {
	t.Helper()
	var who core.User
	for _, u := range e.h.a.Snapshot().Users {
		if u.ID != e.h.a.Self().ID && !u.IsBot && !u.Deleted && u.DisplayName != "" && strings.Contains(u.RealName, " ") &&
			(who.ID == "" || u.ID < who.ID) {
			who = u
		}
	}
	if who.ID == "" {
		t.Fatal("no person in the snapshot")
	}
	return who
}

// srType types s at the end of the popover's box: the edit, then the
// caret after it (the window's EditorInsert sends both).
func srType(d *srDrv, p *SearchPopover, s string) {
	n := p.ed.Len()
	c := n + utf8.RuneCountInString(s)
	d.r.Queue(key.EditEvent{Range: key.Range{Start: n, End: n}, Text: s}, key.SelectionEvent{Start: c, End: c})
	d.frame()
	d.frame()
}

// Synthetic data only.

func testSearchMatchTiers(t *testing.T) {
	cases := []struct {
		name, q string
		tier    int
		bold    string
	}{
		{"general", "general", srExact, "general"},
		{"General", "gen", srPrefix, "Gen"},
		{"hack-club-ops", "club", srWordStart, "club"},
		{"Ann Joseph", "jos", srWordStart, "Jos"},
		{"random", "and", srSubstr, "and"},
		{"design-team", "dt", srSubseq, ""},
		{"design", "xyz", srNone, ""},
		{"ab", "abc", srNone, ""},
		{"x", "", srNone, ""},
		{"café-chat", "chat", srWordStart, "chat"},
		{"ÉCOLE", "éc", srPrefix, "ÉC"},
		// a later word start beats the earlier substring in "plan"
		{"plan-annex", "an", srWordStart, "an"},
	}
	for _, c := range cases {
		tier, s, e := srMatch(c.name, c.q)
		if tier != c.tier {
			t.Errorf("srMatch(%q, %q) tier = %d, want %d", c.name, c.q, tier, c.tier)
			continue
		}
		if got := c.name[s:e]; got != c.bold {
			t.Errorf("srMatch(%q, %q) bold = %q, want %q", c.name, c.q, got, c.bold)
		}
	}
}

func srTestNames(cs []srCand) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Name
	}
	return out
}

func testSearchRankOrder(t *testing.T) {
	cands := []srCand{
		{ID: "C1", Name: "random"},
		{ID: "C2", Name: "annoucements-old"},
		{ID: "C3", Name: "ann"},
		{ID: "C4", Name: "team-annual"},
		{ID: "C5", Name: "planning"},
		{ID: "C6", Name: "a-n-n"},
		{ID: "C7", Name: "annex"},
		{ID: "C8", Name: "zzz"},
	}
	got := srTestNames(srRank(cands, "ann", 0, false))
	want := []string{"ann", "annex", "annoucements-old", "team-annual", "planning", "a-n-n"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rank = %v, want %v", got, want)
	}
}

func testSearchRankBoostWithinTier(t *testing.T) {
	cands := []srCand{
		{ID: "C1", Name: "dev-a"},
		{ID: "C2", Name: "dev-b", Boost: 4},
		{ID: "C3", Name: "dev", Boost: 0},
	}
	got := srTestNames(srRank(cands, "dev", 0, false))
	// exact beats prefix even without boost; boost orders the prefix tier.
	want := []string{"dev", "dev-b", "dev-a"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rank = %v, want %v", got, want)
	}
}

func testSearchRankSecondaryKeys(t *testing.T) {
	cands := []srCand{
		{Kind: srKUser, ID: "U1", Name: "zed", Alt: "Ann Smith"},
		{Kind: srKUser, ID: "U2", Name: "annie"},
		{Kind: srKUser, ID: "U3", Name: "bo", Handle: "ann.b"},
	}
	r := srRank(cands, "ann", 0, false)
	if len(r) != 3 || r[0].ID != "U2" {
		t.Fatalf("got %v", srTestNames(r))
	}
	for _, c := range r[1:] {
		if c.Bold0 != c.Bold1 {
			t.Errorf("%s: secondary-key match should not bold the name", c.Name)
		}
	}
}

func testSearchRankGroupDMMembers(t *testing.T) {
	cands := []srCand{
		{Kind: srKConv, ID: "G1", ConvK: "mpim", Name: "ann, bo, cy", Members: []string{"U0", "U1", "U2", "U3"},
			Keys: []string{"Robert Stone", "bo.s"}},
		{Kind: srKConv, ID: "C1", ConvK: "channel", Name: "boats"},
		{Kind: srKUser, ID: "U2", Name: "bo"},
	}
	// a later member's name is a word start in the title, and bolds there
	r := srRank(cands, "bo", 0, false)
	if got := srTestNames(r); !reflect.DeepEqual(got, []string{"bo", "boats", "ann, bo, cy"}) {
		t.Fatalf("rank = %v", got)
	}
	if g := r[2]; g.Name[g.Bold0:g.Bold1] != "bo" {
		t.Fatalf("bold = %q", g.Name[g.Bold0:g.Bold1])
	}
	// members' real names and handles find the group DM, without bolding
	for _, q := range []string{"rob", "stone", "bo.s"} {
		r := srRank(cands, q, 0, false)
		if len(r) == 0 || r[0].ID != "G1" || r[0].Bold0 != r[0].Bold1 {
			t.Fatalf("%q: %v", q, srTestNames(r))
		}
	}
	// a name match beats the same match on a member key
	r = srRank([]srCand{
		{ID: "G1", ConvK: "mpim", Name: "ann, cy", Keys: []string{"dev"}},
		{ID: "C1", Name: "dev"},
	}, "dev", 0, false)
	if r[0].ID != "C1" || r[1].ID != "G1" {
		t.Fatalf("key tier: %v", srTestNames(r))
	}
}

func testSearchMpdmNames(t *testing.T) {
	cases := []struct {
		name, self string
		want       []string
	}{
		{"mpdm-ann--bo--cy-1", "bo", []string{"ann", "cy"}},
		{"mpdm-ann--bo-12", "", []string{"ann", "bo"}},
		{"mpdm-ann-lee--bo-1", "BO", []string{"ann-lee"}},
		{"mpdm-ann--bo", "", []string{"ann", "bo"}},
		{"general", "", nil},
		{"mpdm-", "", nil},
	}
	for _, c := range cases {
		if got := srMpdmNames(c.name, c.self); !reflect.DeepEqual(got, c.want) {
			t.Errorf("srMpdmNames(%q, %q) = %q, want %q", c.name, c.self, got, c.want)
		}
	}
}

func testSearchRankLimitAndKeepAll(t *testing.T) {
	cands := []srCand{{ID: "1", Name: "alpha"}, {ID: "2", Name: "beta"}, {ID: "3", Name: "alpine"}}
	if r := srRank(cands, "al", 1, false); len(r) != 1 || r[0].Name != "alpha" {
		t.Fatalf("limit: %v", srTestNames(r))
	}
	if r := srRank(cands, "al", 0, true); len(r) != 3 || r[2].Name != "beta" {
		t.Fatalf("keepAll: %v", srTestNames(r))
	}
}

func testSearchMerge(t *testing.T) {
	local := []srCand{
		{Kind: srKUser, ID: "U1", Conv: "D1", Name: "ann"},
		{Kind: srKConv, ID: "C1", Name: "ann-club"},
		{Kind: srKConv, ID: "C2", Name: "annex"},
		{Kind: srKConv, ID: "C3", Name: "annals"},
	}
	remote := []srCand{
		{Kind: srKUser, ID: "U1", Name: "ann"},      // dup by user id
		{Kind: srKChan, ID: "C1", Name: "ann-club"}, // dup by channel
		{Kind: srKUser, ID: "U9", Name: "anna"},
		{Kind: srKChan, ID: "C9", Name: "ann-public"},
	}
	got := srMerge(local, remote, 5, 3)
	var ids []string
	for _, c := range got {
		ids = append(ids, c.ID)
	}
	want := []string{"U1", "C1", "C2", "U9", "C9"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("merge = %v, want %v", ids, want)
	}
	// no remote: local fills everything
	if got := srMerge(local, nil, 3, 3); len(got) != 3 {
		t.Fatalf("local only: %d", len(got))
	}
}

func testSearchParse(t *testing.T) {
	q := srParse(`deploy  "build failed" in:<#C123|eng> from:@ann has:link IS:thread http://x.y foo:bar`)
	wantTerms := []string{"deploy", "build failed", "http://x.y", "foo:bar"}
	if !reflect.DeepEqual(q.Terms, wantTerms) || !reflect.DeepEqual(q.Quoted, []bool{false, true, false, false}) {
		t.Fatalf("terms = %q %v", q.Terms, q.Quoted)
	}
	wantMods := []srMod{{Key: "in", Val: "<#C123|eng>"}, {Key: "from", Val: "@ann"}, {Key: "has", Val: "link"}, {Key: "is", Val: "thread"}}
	if !reflect.DeepEqual(q.Mods, wantMods) {
		t.Fatalf("mods = %v", q.Mods)
	}
	if got := q.Text(); got != "deploy build failed http://x.y foo:bar" {
		t.Errorf("Text = %q", got)
	}
	if got := q.String(); got != `deploy "build failed" http://x.y foo:bar in:<#C123|eng> from:@ann has:link is:thread` {
		t.Errorf("String = %q", got)
	}
	if q.Get("in") != "<#C123|eng>" || q.Get("before") != "" {
		t.Error("Get")
	}
	if !q.Has("has", "LINK") || q.Has("has", "pin") {
		t.Error("Has")
	}
}

func testSearchParseEdgeCases(t *testing.T) {
	q := srParse("from: in:general  ")
	if len(q.Mods) != 1 || q.Mods[0] != (srMod{Key: "in", Val: "general"}) {
		t.Fatalf("mods = %v", q.Mods)
	}
	if !reflect.DeepEqual(q.Terms, []string{"from:"}) {
		t.Fatalf("terms = %q", q.Terms)
	}
	if got := srParse("").String(); got != "" {
		t.Fatalf("empty = %q", got)
	}
	if got := srParse(`in:"my channel" x`); got.Get("in") != "my channel" || got.Text() != "x" ||
		got.String() != `x in:"my channel"` {
		t.Fatalf("quoted mod = %+v %q", got, got.String())
	}
}

func testSearchSetToggle(t *testing.T) {
	q := srParse("hello from:<@U1> has:link")
	q2 := q.Set("from", "<@U2>")
	if got := q2.String(); got != "hello from:<@U2> has:link" {
		t.Fatalf("Set replace = %q", got)
	}
	if got := q.Set("from", "").String(); got != "hello has:link" {
		t.Fatalf("Set remove = %q", got)
	}
	if got := q.Set("in", "<#C1>").String(); got != "hello from:<@U1> has:link in:<#C1>" {
		t.Fatalf("Set add = %q", got)
	}
	if got := q.Toggle("has", "pin").String(); got != "hello from:<@U1> has:link has:pin" {
		t.Fatalf("Toggle add = %q", got)
	}
	if got := q.Toggle("has", "link").String(); got != "hello from:<@U1>" {
		t.Fatalf("Toggle remove = %q", got)
	}
	if got := q.ClearMods().String(); got != "hello" {
		t.Fatalf("ClearMods = %q", got)
	}
	// the original is not modified
	if got := q.String(); got != "hello from:<@U1> has:link" {
		t.Fatalf("original changed: %q", got)
	}
}

func testSearchRefID(t *testing.T) {
	for in, want := range map[string]string{
		"<#C123|general>": "C123",
		"<#C123>":         "C123",
		"<@U42>":          "U42",
		"@ann":            "",
		"general":         "",
		"<!here>":         "",
		"<>":              "",
	} {
		if got := srRefID(in); got != want {
			t.Errorf("srRefID(%q) = %q, want %q", in, got, want)
		}
	}
}

func testSearchDates(t *testing.T) {
	now := time.Date(2026, 11, 6, 15, 0, 0, 0, time.UTC)
	if got := srLast7(now); got != "2026-10-30" {
		t.Errorf("srLast7 = %q", got)
	}
	cases := map[time.Time]string{
		now.Add(-2 * time.Hour):                       "Today",
		now.AddDate(0, 0, -1):                         "Yesterday",
		time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC):   "Mar 2nd",
		time.Date(2024, 12, 23, 9, 0, 0, 0, time.UTC): "Dec 23rd, 2024",
		time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC):  "Nov 1st",
		time.Date(2026, 1, 11, 0, 0, 0, 0, time.UTC):  "Jan 11th",
	}
	for in, want := range cases {
		if got := srShortDay(in, now); got != want {
			t.Errorf("srShortDay(%v) = %q, want %q", in, got, want)
		}
	}
}

func srTestHits(segs []srSeg) []string {
	var out []string
	for _, s := range segs {
		if s.Hit {
			out = append(out, s.Text)
		}
	}
	return out
}

func srTestJoined(segs []srSeg) string {
	var b strings.Builder
	for _, s := range segs {
		b.WriteString(s.Text)
	}
	return b.String()
}

func testSearchHighlight(t *testing.T) {
	s := "[Widget backend] the widgets are annoying; Ann said WIDGET-ish"
	segs := srHighlight(s, []string{"widget", "ann"})
	if srTestJoined(segs) != s {
		t.Fatalf("segments lose text: %q", srTestJoined(segs))
	}
	want := []string{"Widget", "widgets", "annoying", "Ann", "WIDGET"}
	if got := srTestHits(segs); !reflect.DeepEqual(got, want) {
		t.Fatalf("hits = %q, want %q", got, want)
	}
	// phrases and punctuation terms match as substrings
	segs = srHighlight("see foo-bar and Foo-Bar2", []string{"foo-bar"})
	if got := srTestHits(segs); !reflect.DeepEqual(got, []string{"foo-bar", "Foo-Bar"}) {
		t.Fatalf("phrase hits = %q", got)
	}
	segs = srHighlight("the build failed twice", []string{"build failed"})
	if got := srTestHits(segs); !reflect.DeepEqual(got, []string{"build failed"}) {
		t.Fatalf("quoted phrase hits = %q", got)
	}
	// unicode case folding keeps rune alignment
	segs = srHighlight("Ünïcode ünï", []string{"ÜNÏ"})
	if got := srTestHits(segs); !reflect.DeepEqual(got, []string{"Ünïcode", "ünï"}) {
		t.Fatalf("unicode hits = %q", got)
	}
	if segs := srHighlight("plain", nil); len(segs) != 1 || segs[0].Hit {
		t.Fatalf("no terms: %+v", segs)
	}
	if segs := srHighlight("", []string{"x"}); segs != nil {
		t.Fatalf("empty: %+v", segs)
	}
	// a term in the middle of a word does not highlight
	if got := srTestHits(srHighlight("banner", []string{"ann"})); got != nil {
		t.Fatalf("mid-word: %q", got)
	}
}

func testSearchFlatten(t *testing.T) {
	if got := srFlatten("first line\n\n  second \nthird"); got != "first line … second … third" {
		t.Fatalf("flatten = %q", got)
	}
	if got := srFlatten("one"); got != "one" {
		t.Fatalf("flatten one = %q", got)
	}
}

func testSearchSplitWords(t *testing.T) {
	got := srSplitWords("ab  cd\nef \n", nil)
	want := []string{"ab", "  ", "cd", "\n", "ef", " ", "\n"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("split = %q, want %q", got, want)
	}
}

func testSearchPushMRU(t *testing.T) {
	var l []string
	l = srPush(l, "a", 3, false)
	l = srPush(l, "b", 3, false)
	l = srPush(l, "c", 3, false)
	l = srPush(l, "a", 3, false)
	if !reflect.DeepEqual(l, []string{"a", "c", "b"}) {
		t.Fatalf("mru = %v", l)
	}
	l = srPush(l, "d", 3, false)
	if !reflect.DeepEqual(l, []string{"d", "a", "c"}) {
		t.Fatalf("cap = %v", l)
	}
	q := srPush([]string{"Deploy", "x"}, "deploy", 5, true)
	if !reflect.DeepEqual(q, []string{"deploy", "x"}) {
		t.Fatalf("fold = %v", q)
	}
}

func testSearchRecents(t *testing.T) {
	srMu.Lock()
	oldC, oldQ := srRecentConvs, srRecentQs
	srRecentConvs, srRecentQs = nil, nil
	srMu.Unlock()
	defer func() {
		srMu.Lock()
		srRecentConvs, srRecentQs = oldC, oldQ
		srMu.Unlock()
	}()
	RecordRecentConversation("C1")
	RecordRecentConversation("")
	RecordRecentConversation("C2")
	srRecordQuery("  hello ")
	srRecordQuery("")
	convs, qs := srRecents()
	if !reflect.DeepEqual(convs, []string{"C2", "C1"}) || !reflect.DeepEqual(qs, []string{"hello"}) {
		t.Fatalf("recents = %v %v", convs, qs)
	}
}

// Slack's modifiers: "-" excludes words and filters, "quotes" keep exact
// words and phrases, during:/on:/type:/creator:/with: are modifiers, and
// the query round-trips terms first then modifiers in their order.
func testSearchParseModifiers(t *testing.T) {
	q := srParse(`deploy -flaky "exact" -"build failed" -from:<@U1> with:<@U2> during:november on:2026-11-08 type:pdfs creator:<@U3> -in:#random`)
	if !reflect.DeepEqual(q.Terms, []string{"deploy", "-flaky", "exact", "-build failed"}) ||
		!reflect.DeepEqual(q.Quoted, []bool{false, false, true, true}) {
		t.Fatalf("terms %q quoted %v", q.Terms, q.Quoted)
	}
	want := []srMod{{Key: "from", Val: "<@U1>", Neg: true}, {Key: "with", Val: "<@U2>"}, {Key: "during", Val: "november"},
		{Key: "on", Val: "2026-11-08"}, {Key: "type", Val: "pdfs"}, {Key: "creator", Val: "<@U3>"}, {Key: "in", Val: "#random", Neg: true}}
	if !reflect.DeepEqual(q.Mods, want) {
		t.Fatalf("mods %+v", q.Mods)
	}
	if got := q.String(); got != `deploy -flaky "exact" -"build failed" -from:<@U1> with:<@U2> during:november on:2026-11-08 type:pdfs creator:<@U3> -in:#random` {
		t.Errorf("String = %q", got)
	}
	// exclusions are neither searched as text nor highlighted, and an
	// excluded filter isn't the filter
	if q.Text() != "deploy exact" || !reflect.DeepEqual(q.Highlights(), []string{"deploy", "exact"}) {
		t.Errorf("Text %q Highlights %q", q.Text(), q.Highlights())
	}
	if q.Get("from") != "" || q.Get("in") != "" || q.Has("in", "#random") {
		t.Error("an excluded from:/in: reads as the filter")
	}
	// setting a filter keeps its exclusion and the quotes
	q2 := q.Set("from", "<@U9>")
	if got := q2.String(); !strings.Contains(got, "-from:<@U1>") || !strings.Contains(got, "from:<@U9>") || !strings.Contains(got, `"exact"`) {
		t.Errorf("Set = %q", got)
	}
	if got := srParse(`“curly quotes”`); !reflect.DeepEqual(got.Terms, []string{"curly quotes"}) {
		t.Errorf("curly quotes: %q", got.Terms)
	}
}

// The More menu's Date presets are app.slack.com's after:/before: pairs
// (captured on 2026-11-08), and the source menu's counts read like
// Slack's.
func testSearchDatePresetsAndCounts(t *testing.T) {
	now := time.Date(2026, 11, 8, 15, 0, 0, 0, time.UTC)
	want := map[string][2]string{
		"Today": {"2026-11-07", "2026-11-09"}, "Yesterday": {"2026-11-06", "2026-11-08"},
		"Last 7 days": {"2026-11-01", "2026-11-09"}, "Last 30 days": {"2026-10-09", "2026-11-09"},
		"Last 12 months": {"2025-11-08", "2026-11-09"}, "Last 3 years": {"2023-11-08", "2026-11-09"},
	}
	for _, d := range srDateRanges {
		w := want[d.label]
		if got := [2]string{srDate(d.from(now)), srDate(d.end(now))}; got != w {
			t.Errorf("%s: after/before %v, want %v", d.label, got, w)
		}
	}
	if got := srWithRange(srParse("x on:2026-01-01"), "2026-11-01", "2026-11-09").String(); got != "x before:2026-11-09 after:2026-11-01" {
		t.Errorf("srWithRange = %q", got)
	}
	for n, w := range map[int]string{0: "0", 660: "660", 850: "850", 1234: "1.2k", 17040: "17k", 291727: "292k", 1260000: "1.3M"} {
		if got := srCountShort(n); got != w {
			t.Errorf("srCountShort(%d) = %q, want %q", n, got, w)
		}
	}
	for n, w := range map[int]string{1: "1 result", 20: "20 results", 291727: "291,727 results", 1000: "1,000 results"} {
		if got := srResultsLabel(n); got != w {
			t.Errorf("srResultsLabel(%d) = %q, want %q", n, got, w)
		}
	}
	for _, c := range []struct {
		page, pages int
		want        []int
	}{
		{1, 15000, []int{1, 2, 3, 4, 5}}, {2, 2, []int{1, 2}}, {7, 9, []int{5, 6, 7, 8, 9}}, {4, 10, []int{2, 3, 4, 5, 6}},
	} {
		if got := srPageRange(c.page, c.pages); !reflect.DeepEqual(got, c.want) {
			t.Errorf("srPageRange(%d, %d) = %v, want %v", c.page, c.pages, got, c.want)
		}
	}
}

// Slack's modifier vocabulary (fsda wd) includes hasmy:, threads: and dm:
// besides the ones the filters write; each parses as a modifier, negated
// ones too.
func testSearchParseSlackModifiers(t *testing.T) {
	q := srParse(`lunch hasmy::tada: threads:replies dm:<@U1> -dm:<@U2>`)
	want := []srMod{{Key: "hasmy", Val: ":tada:"}, {Key: "threads", Val: "replies"}, {Key: "dm", Val: "<@U1>"},
		{Key: "dm", Val: "<@U2>", Neg: true}}
	if !reflect.DeepEqual(q.Terms, []string{"lunch"}) || !reflect.DeepEqual(q.Mods, want) {
		t.Errorf("terms %q mods %+v", q.Terms, q.Mods)
	}
	if q.Text() != "lunch" {
		t.Errorf("Text %q", q.Text())
	}
}

// More > Date's description is Slack's /upd S label.
func testSearchDateLabel(t *testing.T) {
	now := time.Date(2026, 11, 10, 15, 0, 0, 0, time.UTC)
	for _, c := range []struct{ after, before, on, want string }{
		{"", "", "", ""},
		{"2026-11-03", "", "", "After Nov 3, 2026"},
		{"", "2026-11-05", "", "Before Nov 5, 2026"},
		{"", "2026-11-11", "", "Any time"},
		{"2026-11-09", "2026-11-11", "", "Today"},
		{"2026-11-08", "2026-11-10", "", "Yesterday"},
		{"2026-11-01", "2026-11-03", "", "On Nov 2, 2026"},
		{"", "", "2026-11-10", "Today"},
		{"", "", "2026-10-31", "On Oct 31, 2026"},
		{"2026-11-03", "2026-11-11", "", "Last 7 days"},
		{"2026-10-11", "2026-11-11", "", "Last 30 days"},
		{"2026-08-10", "2026-11-11", "", "Last 3 months"},
		{"2025-11-10", "2026-11-11", "", "Last 12 months"},
		{"2023-11-10", "2026-11-11", "", "Last 3 years"},
		{"2026-11-02", "2026-11-10", "", "Nov 3 - Nov 9"},
		{"2025-12-30", "2026-01-05", "", "Dec 31, 2025 - Jan 4"},
		{"2024-03-01", "2024-03-10", "", "Mar 2 - Mar 9, 2024"},
		{"bad", "2026-11-10", "", "Invalid date"},
	} {
		if got := srDateLabel(c.after, c.before, c.on, now); got != c.want {
			t.Errorf("srDateLabel(%q, %q, %q) = %q, want %q", c.after, c.before, c.on, got, c.want)
		}
	}
}

// search_autocomplete_promote_exact_name_matches' sort rules (J3WV):
// treatment_5 lifts up to two in-context exact name matches to the first
// people slots and other exact matches to people slot 4 (plus those);
// treatment_3 to slot 2; other groups keep the order. Only people move,
// within the slots people hold.
func testSearchExactNameRules(t *testing.T) {
	mk := func(spec string) []srCand {
		var out []srCand
		for _, id := range strings.Fields(spec) {
			k := srKUser
			if id[0] == 'C' {
				k = srKConv
			}
			out = append(out, srCand{Kind: k, ID: id})
		}
		return out
	}
	ids := func(cs []srCand) string {
		var b []string
		for _, c := range cs {
			b = append(b, c.ID)
		}
		return strings.Join(b, " ")
	}
	exact := map[string]bool{"U7": true, "U9": true, "U3": true}
	inCtx := map[string]bool{"U3": true}
	facts := func(c srCand) srExactFacts {
		if c.Kind != srKUser {
			return srExactFacts{}
		}
		return srExactFacts{user: true, eligible: exact[c.ID], inContext: inCtx[c.ID]}
	}
	list := mk("U1 C1 U2 U3 C2 U4 U5 U6 U7 U8 U9")
	for _, c := range []struct{ group, want string }{
		// people slots: U1 U2 U3 U4 U5 U6 U7 U8 U9; U3 in context goes
		// first (n=1), then up to one stranger lifted to people slot 5
		{"treatment_5", "U3 C1 U1 U2 C2 U4 U5 U7 U6 U8 U9"},
		{"treatment_3", "U3 C1 U1 U2 C2 U7 U4 U5 U6 U8 U9"},
		{"control", ids(list)},
		{"", ids(list)},
	} {
		if got := ids(srApplyExactNameRules(list, c.group, facts)); got != c.want {
			t.Errorf("%s: %s, want %s", c.group, got, c.want)
		}
	}
	// no in-context match: two strangers lifted to people slot 4
	inCtx = map[string]bool{}
	if got, want := ids(srApplyExactNameRules(list, "treatment_5", facts)), "U1 C1 U2 U3 C2 U4 U7 U9 U5 U6 U8"; got != want {
		t.Errorf("strangers: %s, want %s", got, want)
	}

	// retained past the cut: the first five exact matches in pool order
	// replace the last others
	kept := mk("U1 U2 C1 U4")
	pool := mk("U1 U2 C1 U4 U5 U6 U7 U8 U9")
	if got, want := ids(srRetainExactNames(kept, pool, "treatment_5", 4, facts)), "U1 U2 U9 U7"; got != want {
		t.Errorf("retained: %s, want %s", got, want)
	}
	if got := ids(srRetainExactNames(kept, pool, "control", 4, facts)); got != ids(kept) {
		t.Errorf("control retained %s", got)
	}
	if got, want := ids(srRetainExactNames(mk("U1"), pool, "treatment_3", 4, facts)), "U1 U7 U9"; got != want {
		t.Errorf("short list: %s, want %s", got, want)
	}
}
