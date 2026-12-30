package popups

// Pure logic for search and the quick switcher: fuzzy ranking, query /
// modifier parsing, term highlighting and the in-memory MRU lists. Nothing
// here touches Gio, so it is covered by search_test.go.
//
// Scraping policy: recent queries and conversations live in memory only.

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/some-du6e/clack/internal/acrank"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
)

// ---- fuzzy matching ----

// Match tiers, best first.
const (
	srNone      = iota // no match
	srSubseq           // the query jumps between words ("dt" in "design-team")
	srSubstr           // contiguous match inside a word
	srWordStart        // a later word starts with the query
	srPrefix           // the name starts with the query
	srExact            // whole name equals the query
)

// srFold lower-cases s rune by rune (one rune in, one rune out, so rune
// indexes line up with the original string).
func srFold(s string) []rune {
	rs := []rune(s)
	for i, r := range rs {
		rs[i] = unicode.ToLower(r)
	}
	return rs
}

// srSep reports whether r separates words in names ("hack-club", "a_b",
// "Ann Joseph", "x.y").
func srSep(r rune) bool {
	return r == ' ' || r == '-' || r == '_' || r == '.' || r == '/' || r == ',' || r == '(' || r == ')' || r == '@' || r == '#'
}

// srMatcher matches one query against many names.
type srMatcher struct {
	m    []rune            // the query, folded
	fz   *acrank.Matcher   // Slack's FuzzyMatcher for the whole query
	subs []*acrank.Matcher // one per word of a several-word query (group DMs)
}

// srFuzzyLimit is the Searcher's fuzzyLimit: a match may jump to the start
// of another word three times.
const srFuzzyLimit = 3

func newSRMatcher(q string) *srMatcher {
	q = strings.TrimSpace(q)
	o := acrank.MatcherOpts{FuzzyLimit: srFuzzyLimit, FuzzyJumpLimit: 20, FuzzyCJK: true}
	x := &srMatcher{m: srFold(q), fz: acrank.NewMatcher(q, o)}
	if subs := srSubQueries(q); len(subs) > 1 {
		for _, s := range subs {
			x.subs = append(x.subs, acrank.NewMatcher(s, o))
		}
	}
	return x
}

// srMatch scores name against q (case-insensitive) and returns the tier
// and the matched byte range [start, end) in name for bolding (start ==
// end when the match is not contiguous).
func srMatch(name, q string) (tier, start, end int) { return newSRMatcher(q).match(name) }

// match is srMatch for x's query. What isn't contiguous matches only as
// Slack's Searcher has it (acrank's FuzzyMatcher: word by word, "dt" in
// "design-team"). Letters merely somewhere in order don't: a five-letter
// word is that in most long names.
func (x *srMatcher) match(name string) (tier, start, end int) {
	if tier, start, end = x.contiguous(name); tier != srNone {
		return tier, start, end
	}
	return x.fuzzy(name), 0, 0
}

// fuzzy is name's tier by Slack's matcher: a score of 0 is a prefix but
// for its separators and accents ("hack club" in "hack-club-ops").
func (x *srMatcher) fuzzy(name string) int {
	if len(x.m) == 0 || name == "" {
		return srNone
	}
	if x.lacks(name) {
		return srNone
	}
	switch s := x.fz.NormalizeAndScore(name); {
	case s == 0:
		return srPrefix
	case s <= srFuzzyLimit:
		return srSubseq
	}
	return srNone
}

// lacks is a cheap test ahead of the matcher (every cached person goes
// through it on each keystroke): name is ASCII and misses one of the
// query's letters.
func (x *srMatcher) lacks(name string) bool {
	var has [utf8.RuneSelf]bool
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= utf8.RuneSelf {
			return false
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		has[c] = true
	}
	for _, r := range x.m {
		if r < utf8.RuneSelf && (r >= 'a' && r <= 'z' || r >= '0' && r <= '9') && !has[r] {
			return true
		}
	}
	return false
}

// contiguous finds the query as it is in name.
func (x *srMatcher) contiguous(name string) (tier, start, end int) {
	m := x.m
	if len(m) == 0 || name == "" {
		return srNone, 0, 0
	}
	n := srFold(name)
	idx := srRuneIndex(n, m)
	if idx < 0 {
		return srNone, 0, 0
	}
	bs, be := srByteRange(name, idx, idx+len(m))
	switch {
	case idx == 0 && len(m) == len(n):
		return srExact, bs, be
	case idx == 0:
		return srPrefix, bs, be
	}
	// is there a word start match anywhere (not only the first hit)?
	for i := idx; i >= 0 && i <= len(n)-len(m); i = srRuneIndexFrom(n, m, i+1) {
		if srSep(n[i-1]) {
			bs, be := srByteRange(name, i, i+len(m))
			return srWordStart, bs, be
		}
	}
	return srSubstr, bs, be
}

// mpim is a group DM's fuzzy tier (filterMpims): the query, or each of its
// words, must match one member, never letters gathered across several.
func (x *srMatcher) mpim(c *srCand) int {
	parts := append(strings.Split(c.Name, ", "), c.Keys...)
	best := srNone
	for _, s := range parts {
		best = max(best, min(x.fuzzy(s), srSubseq))
	}
	if best != srNone || len(x.subs) == 0 {
		return best
	}
	for _, sub := range x.subs {
		if !slices.ContainsFunc(parts, func(s string) bool { return sub.NormalizeAndScore(s) <= srFuzzyLimit }) {
			return srNone
		}
	}
	return srSubseq
}

// srBoldRanges are the byte ranges of title a file's or canvas's row
// bolds for q: every occurrence of the query, else of its words.
func srBoldRanges(title, q string) [][2]int {
	n := srFold(title)
	find := func(terms []string) [][2]int {
		hit := make([]bool, len(n)+1)
		for _, t := range terms {
			m := srFold(t)
			for i := srRuneIndex(n, m); i >= 0; i = srRuneIndexFrom(n, m, i+len(m)) {
				for k := range m {
					hit[i+k] = true
				}
			}
		}
		var out [][2]int
		for i := 0; i < len(n); i++ {
			if !hit[i] {
				continue
			}
			j := i
			for hit[j] {
				j++
			}
			s, e := srByteRange(title, i, j)
			out = append(out, [2]int{s, e})
			i = j
		}
		return out
	}
	q = strings.TrimSpace(strings.ReplaceAll(q, `"`, ""))
	if out := find([]string{q}); out != nil {
		return out
	}
	return find(strings.Fields(q))
}

func srRuneIndex(s, sub []rune) int { return srRuneIndexFrom(s, sub, 0) }

// srRuneIndexFrom finds sub in s at or after from (-1 if absent).
func srRuneIndexFrom(s, sub []rune, from int) int {
	if len(sub) == 0 {
		return -1
	}
outer:
	for i := from; i+len(sub) <= len(s); i++ {
		for k := range sub {
			if s[i+k] != sub[k] {
				continue outer
			}
		}
		return i
	}
	return -1
}

// srByteRange converts a rune range of s into a byte range.
func srByteRange(s string, rs, re int) (int, int) {
	bs, be := len(s), len(s)
	ri := 0
	for bi := range s {
		if ri == rs {
			bs = bi
		}
		if ri == re {
			be = bi
			break
		}
		ri++
	}
	return bs, be
}

// srKind is what a suggestion opens.
type srKind uint8

const (
	srKConv srKind = iota // a sidebar conversation (channel, private, mpim)
	srKUser               // a person (DM opened or created on Enter)
	srKChan               // a channel from the directory (maybe not a member)
	srKFile               // a file or canvas (search.autocomplete.files)
)

// srCand is a quick-switcher candidate.
type srCand struct {
	Kind   srKind
	ID     string // conv id (srKConv, srKChan) or user id (srKUser)
	Conv   string // srKUser: existing DM conversation id, if any
	Name   string // primary text (channel name, display name)
	Alt    string // secondary text (real name); also matched
	Handle string // extra match key (user handle)
	ConvK  string // conversation kind: channel | private | im | mpim
	Avatar string
	Boost  int        // unread / mention / recent bonus
	Note   string     // display-only secondary text (not matched)
	Remote bool       // came from a directory search
	File   *core.File // srKFile: its type picks the row's icon
	// group DMs: every member (the tile draws the first other one) and
	// extra match keys (members' real names and handles; their display
	// names are already in Name).
	Members []string
	Keys    []string

	// set by srRank
	Tier         int
	Bold0, Bold1 int      // bold byte range in Name
	Bolds        [][2]int // srKFile: every bold range (srBoldRanges)
}

// score matches c against the query over all its keys.
func (x *srMatcher) score(c *srCand) {
	if c.ConvK == "mpim" {
		c.Tier, c.Bold0, c.Bold1 = x.contiguous(c.Name)
		if c.Tier == srNone {
			c.Tier = x.mpim(c)
		}
	} else {
		c.Tier, c.Bold0, c.Bold1 = x.match(c.Name)
	}
	x.scoreKey(c, c.Alt)
	x.scoreKey(c, c.Handle)
	for _, k := range c.Keys {
		x.scoreKey(c, k)
	}
}

// scoreKey raises c's tier when the secondary key k matches better.
func (x *srMatcher) scoreKey(c *srCand, k string) {
	if k == "" {
		return
	}
	if t2, _, _ := x.match(k); t2 > c.Tier {
		// a match on a secondary key ranks a notch lower than the same
		// match on the name.
		if t2 > srSubseq {
			t2--
		}
		if t2 > c.Tier {
			c.Tier, c.Bold0, c.Bold1 = t2, 0, 0
		}
	}
}

// srMpdmNames turns a group DM's internal name ("mpdm-ann--bo--cy-1") into
// its members' handles, the viewer's (self) left out. It is the fallback
// title for group DMs the sidebar doesn't know (search results).
func srMpdmNames(name, self string) []string {
	rest, ok := strings.CutPrefix(name, "mpdm-")
	if !ok || rest == "" {
		return nil
	}
	if i := strings.LastIndexByte(rest, '-'); i > 0 && i < len(rest)-1 {
		num := true
		for _, r := range rest[i+1:] {
			if r < '0' || r > '9' {
				num = false
				break
			}
		}
		if num {
			rest = rest[:i]
		}
	}
	var out []string
	for _, h := range strings.Split(rest, "--") {
		if h = strings.Trim(h, "-"); h != "" && !strings.EqualFold(h, self) {
			out = append(out, h)
		}
	}
	return out
}

// srRank returns the candidates matching q, best first: tier (exact >
// prefix > word prefix > substring > word by word), then boost, then
// shorter names, then alphabetical. keepAll keeps non-matching candidates
// (server-side directory hits) at the lowest tier. At most limit results
// (limit <= 0: all).
func srRank(cands []srCand, q string, limit int, keepAll bool) []srCand {
	out := make([]srCand, 0, minInt(len(cands), 64))
	x := newSRMatcher(q)
	for i := range cands {
		c := cands[i]
		x.score(&c)
		if c.Tier == srNone {
			if !keepAll {
				continue
			}
			c.Tier = srSubseq
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := &out[i], &out[j]
		if a.Tier != b.Tier {
			return a.Tier > b.Tier
		}
		if a.Boost != b.Boost {
			return a.Boost > b.Boost
		}
		if len(a.Name) != len(b.Name) {
			return len(a.Name) < len(b.Name)
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// srMerge joins the remote candidates (the directory's and the files) that
// aren't in local already (the same user, a DM with them, the same
// channel) with the local ones, the better match first, as the Searcher
// sorts them together; equal matches keep local before remote. At most
// total stay, reserve of them remote if they match as well as the local
// ones they replace.
func srMerge(local, remote []srCand, total, reserve int) []srCand {
	seen := make(map[string]bool, len(local)+len(remote))
	for _, c := range local {
		seen[c.ID] = true
		if c.Conv != "" {
			seen[c.Conv] = true
		}
	}
	type item struct {
		c      srCand
		remote bool
	}
	all := make([]item, 0, len(local)+len(remote))
	for _, c := range local {
		all = append(all, item{c: c})
	}
	for _, c := range remote {
		if seen[c.ID] || (c.Conv != "" && seen[c.Conv]) {
			continue
		}
		seen[c.ID] = true
		all = append(all, item{c, true})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].c.Tier > all[j].c.Tier })
	total = max(total, 0)
	if len(all) > total {
		kept, rest := all[:total:total], all[total:]
		n := 0
		for _, it := range kept {
			if it.remote {
				n++
			}
		}
		for _, it := range rest {
			if n >= reserve {
				break
			}
			if !it.remote {
				continue
			}
			// the last local one gives its place up
			i := len(kept) - 1
			for i >= 0 && kept[i].remote {
				i--
			}
			if i < 0 || kept[i].c.Tier > it.c.Tier {
				break
			}
			kept = append(append(kept[:i:i], kept[i+1:]...), it)
			n++
		}
		all = kept
	}
	out := make([]srCand, len(all))
	for i := range all {
		out[i] = all[i].c
	}
	return out
}

// ---- query parsing ----

// srModKeys are the modifiers Slack's search understands (fsda's wd: the
// filters menus write in:, from:, with:, has:, is:, type:, before:,
// after:, on:; people type to:, during:, creator:, hasmy: (a reaction of
// yours), threads: (all / replies) and dm: too, each also negated with -).
var srModKeys = map[string]bool{
	"in": true, "from": true, "to": true, "with": true, "before": true, "after": true,
	"on": true, "during": true, "has": true, "is": true, "type": true, "creator": true,
	"hasmy": true, "threads": true, "dm": true,
}

// srMod is one key:value modifier; Neg is the "-" exclusion
// (-from:@ann, -in:#random).
type srMod struct {
	Key, Val string
	Neg      bool
}

// srQuery is a parsed search query: free terms and modifiers, in order.
type srQuery struct {
	Terms  []string // words; quoted phrases keep their spaces (no quotes); "-word" excludes
	Quoted []bool   // Terms[i] was "quoted" (an exact phrase or word)
	Mods   []srMod
}

// srTokens splits q on spaces, keeping "quoted phrases" together (quotes
// kept in the token).
func srTokens(q string) []string {
	var out []string
	var b strings.Builder
	inQ := false
	for _, r := range q {
		switch {
		case r == '"' || r == '“' || r == '”':
			inQ = !inQ
			b.WriteRune('"')
		case unicode.IsSpace(r) && !inQ:
			if b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
			}
		default:
			b.WriteRune(r)
		}
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

// srParse parses a query string.
func srParse(q string) srQuery {
	var out srQuery
	for _, t := range srTokens(q) {
		neg := len(t) > 1 && t[0] == '-'
		body := t
		if neg {
			body = t[1:]
		}
		if k, v, ok := strings.Cut(body, ":"); ok && v != "" && srModKeys[strings.ToLower(k)] {
			out.Mods = append(out.Mods, srMod{Key: strings.ToLower(k), Val: strings.Trim(v, `"`), Neg: neg})
			continue
		}
		quoted := strings.Contains(t, `"`)
		t = strings.Trim(t, `"`)
		if neg && quoted {
			t = "-" + strings.Trim(t[1:], `"`)
		}
		if strings.TrimSpace(strings.TrimPrefix(t, "-")) != "" {
			out.Terms = append(out.Terms, t)
			out.Quoted = append(out.Quoted, quoted)
		}
	}
	return out
}

func (q srQuery) quoted(i int) bool { return i < len(q.Quoted) && q.Quoted[i] }

// String rebuilds the query: terms first, then modifiers.
func (q srQuery) String() string {
	parts := make([]string, 0, len(q.Terms)+len(q.Mods))
	for i, t := range q.Terms {
		if q.quoted(i) || strings.ContainsAny(t, " \t") {
			if strings.HasPrefix(t, "-") && q.quoted(i) {
				t = `-"` + t[1:] + `"`
			} else {
				t = `"` + t + `"`
			}
		}
		parts = append(parts, t)
	}
	for _, m := range q.Mods {
		v := m.Val
		if strings.ContainsAny(v, " \t") {
			v = `"` + v + `"`
		}
		k := m.Key
		if m.Neg {
			k = "-" + k
		}
		parts = append(parts, k+":"+v)
	}
	return strings.Join(parts, " ")
}

// Text is the free text part (terms joined by spaces), exclusions left
// out: what the Channels and People tabs search for.
func (q srQuery) Text() string {
	var parts []string
	for _, t := range q.Terms {
		if !strings.HasPrefix(t, "-") {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, " ")
}

// Highlights are the terms results highlight (not the exclusions).
func (q srQuery) Highlights() []string {
	var out []string
	for _, t := range q.Terms {
		if !strings.HasPrefix(t, "-") {
			out = append(out, t)
		}
	}
	return out
}

// withMods is q's terms with mods.
func (q srQuery) withMods(mods []srMod) srQuery {
	return srQuery{Terms: q.Terms, Quoted: q.Quoted, Mods: mods}
}

// Get returns the first (non-excluded) value of key ("" if absent).
func (q srQuery) Get(key string) string {
	for _, m := range q.Mods {
		if m.Key == key && !m.Neg {
			return m.Val
		}
	}
	return ""
}

// Has reports whether key:val is present (case-insensitive value).
func (q srQuery) Has(key, val string) bool {
	for _, m := range q.Mods {
		if m.Key == key && !m.Neg && strings.EqualFold(m.Val, val) {
			return true
		}
	}
	return false
}

// Set replaces every key modifier with key:val (val "" removes them).
func (q srQuery) Set(key, val string) srQuery {
	var mods []srMod
	added := false
	for _, m := range q.Mods {
		if m.Key == key && !m.Neg {
			if !added && val != "" {
				mods = append(mods, srMod{Key: key, Val: val})
				added = true
			}
			continue
		}
		mods = append(mods, m)
	}
	if !added && val != "" {
		mods = append(mods, srMod{Key: key, Val: val})
	}
	return q.withMods(mods)
}

// Toggle adds key:val, or removes it when present (other values of the
// same key are kept: has:link and has:pin can coexist).
func (q srQuery) Toggle(key, val string) srQuery {
	var mods []srMod
	found := false
	for _, m := range q.Mods {
		if m.Key == key && !m.Neg && strings.EqualFold(m.Val, val) {
			found = true
			continue
		}
		mods = append(mods, m)
	}
	if !found {
		mods = append(mods, srMod{Key: key, Val: val})
	}
	return q.withMods(mods)
}

// ClearMods drops every modifier.
func (q srQuery) ClearMods() srQuery { return q.withMods(nil) }

// srRefID extracts the id from Slack refs: "<#C123|name>" → "C123",
// "<@U1>" → "U1"; other values return "".
func srRefID(v string) string {
	if len(v) < 4 || v[0] != '<' || v[len(v)-1] != '>' {
		return ""
	}
	v = v[1 : len(v)-1]
	if v == "" || (v[0] != '#' && v[0] != '@') {
		return ""
	}
	v = v[1:]
	if i := strings.IndexByte(v, '|'); i >= 0 {
		v = v[:i]
	}
	return v
}

// srDate formats a search date modifier value.
func srDate(t time.Time) string { return t.Format("2006-01-02") }

// srLast7 is the after: value meaning "the last 7 days" (today and the six
// days before; after: is exclusive).
func srLast7(now time.Time) string { return srDate(now.AddDate(0, 0, -7)) }

// srDateLabel is More > Date's description (search-filters' /upd S):
// "After Nov 3, 2026", "Before Nov 10, 2026" ("Any time" when before is
// tomorrow), "Today", "Yesterday", "On Nov 5, 2026" for one day, a
// preset's name, else "Nov 3 - Nov 10" (the start's year when the years
// differ, the end's when it isn't this year). after: and before: are
// exclusive; on: is one day. "" when no date is set.
func srDateLabel(after, before, on string, now time.Time) string {
	day := func(s string) (time.Time, bool) {
		t, err := time.ParseInLocation("2006-01-02", s, now.Location())
		return t, err == nil
	}
	show := func(t time.Time, year bool) string {
		if year {
			return t.Format("Jan 2, 2006")
		}
		return t.Format("Jan 2")
	}
	one := func(d time.Time) string {
		switch srDate(d) {
		case srDate(now):
			return "Today"
		case srDate(now.AddDate(0, 0, -1)):
			return "Yesterday"
		}
		return "On " + show(d, true)
	}
	if on != "" {
		if d, ok := day(on); ok {
			return one(d)
		}
		return "Invalid date"
	}
	a, aok := day(after)
	b, bok := day(before)
	switch {
	case after == "" && before == "":
		return ""
	case before == "":
		if !aok {
			return "Invalid date"
		}
		return "After " + show(a, true)
	case after == "":
		if !bok {
			return "Invalid date"
		}
		if before == srDate(now.AddDate(0, 0, 1)) {
			return "Any time"
		}
		return "Before " + show(b, true)
	case !aok || !bok:
		return "Invalid date"
	}
	first, last := a.AddDate(0, 0, 1), b.AddDate(0, 0, -1)
	if srDate(first) == srDate(last) {
		return one(last)
	}
	if before == srDate(now.AddDate(0, 0, 1)) {
		switch after {
		case srDate(now.AddDate(0, 0, -7)):
			return "Last 7 days"
		case srDate(now.AddDate(0, 0, -30)):
			return "Last 30 days"
		case srDate(now.AddDate(0, -3, 0)):
			return "Last 3 months"
		case srDate(now.AddDate(-1, 0, 0)):
			return "Last 12 months"
		case srDate(now.AddDate(-3, 0, 0)):
			return "Last 3 years"
		}
	}
	return show(first, first.Year() != last.Year()) + " - " + show(last, last.Year() != now.Year())
}

// ---- highlighting ----

// srSeg is a run of text, highlighted or not.
type srSeg struct {
	Text string
	Hit  bool
	// Mention is a mention slug (srMentionOther / srMentionSelf), drawn
	// in Slack's mention colours and never split (search_popover.go)
	Mention uint8
	Style   richtext.Style // srRunStyles
}

func srWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '\''
}

// srHighlight splits s into segments, marking whole words that start with
// a term (Slack highlights "annoying" for "ann") and, for terms with
// punctuation or spaces, every case-insensitive occurrence.
func srHighlight(s string, terms []string) []srSeg {
	if s == "" {
		return nil
	}
	if len(terms) == 0 {
		return []srSeg{{Text: s}}
	}
	rs := []rune(s)
	low := make([]rune, len(rs))
	for i, r := range rs {
		low[i] = unicode.ToLower(r)
	}
	hit := make([]bool, len(rs))
	var words, phrases [][]rune
	for _, t := range terms {
		t = strings.Trim(t, `"*`)
		if t == "" {
			continue
		}
		ft := srFold(t)
		simple := true
		for _, r := range ft {
			if !srWordRune(r) {
				simple = false
				break
			}
		}
		if simple {
			words = append(words, ft)
		} else {
			phrases = append(phrases, ft)
		}
	}
	if len(words) > 0 {
		for i := 0; i < len(rs); {
			if !srWordRune(rs[i]) {
				i++
				continue
			}
			j := i
			for j < len(rs) && srWordRune(rs[j]) {
				j++
			}
			w := low[i:j]
			for _, t := range words {
				if len(t) <= len(w) && srRuneIndex(w[:len(t)], t) == 0 {
					for k := i; k < j; k++ {
						hit[k] = true
					}
					break
				}
			}
			i = j
		}
	}
	for _, p := range phrases {
		for i := srRuneIndex(low, p); i >= 0; i = srRuneIndexFrom(low, p, i+1) {
			for k := i; k < i+len(p); k++ {
				hit[k] = true
			}
		}
	}
	var out []srSeg
	start := 0
	for i := 1; i <= len(rs); i++ {
		if i == len(rs) || hit[i] != hit[start] {
			out = append(out, srSeg{Text: string(rs[start:i]), Hit: hit[start]})
			start = i
		}
	}
	return out
}

// srFlatten joins a multi-line message onto one line the way Slack's
// search previews do ("first line … second line").
func srFlatten(s string) string {
	lines := strings.Split(s, "\n")
	parts := lines[:0]
	for _, l := range lines {
		if l = strings.TrimSpace(l); l != "" {
			parts = append(parts, l)
		}
	}
	return strings.Join(parts, " … ")
}

// ---- recents (memory only) ----

var (
	srMu          sync.Mutex
	srRecentConvs []string // most recent first
	srRecentQs    []string
)

const (
	srMaxRecentConvs = 12
	srMaxRecentQs    = 8
)

// srPush moves v to the front of list, de-duplicated (case-insensitive for
// queries), capped at limit.
func srPush(list []string, v string, limit int, fold bool) []string {
	out := make([]string, 0, minInt(len(list)+1, limit))
	out = append(out, v)
	for _, x := range list {
		if x == v || (fold && strings.EqualFold(x, v)) {
			continue
		}
		if len(out) >= limit {
			break
		}
		out = append(out, x)
	}
	return out
}

// RecordRecentConversation feeds the quick switcher's "Recent places"
// (memory only). The ui root may call it whenever a conversation opens.
func RecordRecentConversation(id string) {
	if id == "" {
		return
	}
	srMu.Lock()
	srRecentConvs = srPush(srRecentConvs, id, srMaxRecentConvs, false)
	srMu.Unlock()
}

// srPlace is a page in Recent places (Slack's view-navigation rows).
type srPlace struct{ title, icon string }

var (
	srPlaces  = map[string]srPlace{} // "view:<page>" -> its row
	srCurrent string                 // the open place: Recent places leaves it out
)

// RecordRecentPlace is the ui root's navigation hook: id is a
// conversation id or "view:<page>" with the page's title and icon.
// Slack's Recent places is this history, newest first, without the
// place you are on.
func RecordRecentPlace(id, title, icon string) {
	if id == "" {
		return
	}
	srMu.Lock()
	if strings.HasPrefix(id, "view:") {
		srPlaces[id] = srPlace{title, icon}
	}
	srCurrent = id
	srRecentConvs = srPush(srRecentConvs, id, srMaxRecentConvs, false)
	srMu.Unlock()
}

// srPlaceOf returns a recorded page's row.
func srPlaceOf(id string) (srPlace, bool) {
	srMu.Lock()
	defer srMu.Unlock()
	p, ok := srPlaces[id]
	return p, ok
}

func srCurrentPlace() string {
	srMu.Lock()
	defer srMu.Unlock()
	return srCurrent
}

// srRecordQuery remembers a submitted search (memory only).
func srRecordQuery(q string) {
	q = strings.TrimSpace(q)
	if q == "" {
		return
	}
	srMu.Lock()
	srRecentQs = srPush(srRecentQs, q, srMaxRecentQs, true)
	srMu.Unlock()
}

func srRecents() (convs, queries []string) {
	srMu.Lock()
	defer srMu.Unlock()
	return append([]string(nil), srRecentConvs...), append([]string(nil), srRecentQs...)
}

// ResetSearchRecents forgets the in-memory recent conversations, queries and
// places lists so isolated sessions (such as demo tests) do not inherit IDs
// from an earlier workspace in the same process.
func ResetSearchRecents() {
	srMu.Lock()
	srRecentConvs, srRecentQs, srPlaces, srCurrent = nil, nil, map[string]srPlace{}, ""
	srMu.Unlock()
}

// srShortDay is the compact time on quick-switcher message cards
// ("Today", "Yesterday", "Nov 3rd", "Nov 3rd, 2024").
func srShortDay(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	switch {
	case y1 == y2 && m1 == m2 && d1 == d2:
		return "Today"
	case now.AddDate(0, 0, -1).Format("20060102") == t.Format("20060102"):
		return "Yesterday"
	case y1 == y2:
		return t.Format("Jan ") + ordinal(d1)
	}
	return t.Format("Jan ") + ordinal(d1) + t.Format(", 2006")
}

// ---- Slack's query tokens (d81O rawTokensFromOps) ----

// srQTokKind is a QuerySuggestionToken type.
type srQTokKind uint8

const (
	srQTWord   srQTokKind = iota // STRING: consecutive words merge into one
	srQTPhrase                   // "quoted" or “smart quoted”
	srQTFilter                   // modifier:value (filter_modifier_normalized)
	srQTMember                   // @name or <…>
)

// srQTok is one raw token.
type srQTok struct {
	kind     srQTokKind
	text     string // the string (words joined by spaces)
	mod, val string // filters: the normalized modifier ("in", "-from") and its value
}

// srTokenRe is getTokenRegex: a phrase, a smart-quoted phrase, a
// modifier:value filter, a member (@x or <…>), else a word; then the rest.
var srTokenRe = func() *regexp.Regexp {
	var mods []string
	for k := range srModKeys {
		mods = append(mods, "-"+k, k)
	}
	sort.Slice(mods, func(i, j int) bool { return len(mods[i]) > len(mods[j]) })
	f := `(` + strings.Join(mods, "|") + `):\s?((?:[^<>\s]+|<[^>]+>)?)`
	return regexp.MustCompile(`(?i)^\s*(("([^"]+)")|(“([^“”]+)”)|(` + f + `)|(@[^\s]+|<[^>]+>)|([^\s]+))(.*)$`)
}()

// srQueryTokens is rawTokensFromOps over the typed text (a plain-text
// input has no mention or filter pills, so every token comes from the
// text, as Slack parses pasted or typed text).
func srQueryTokens(s string) []srQTok {
	var out []srQTok
	rest := strings.TrimSpace(s)
	for rest != "" {
		m := srTokenRe.FindStringSubmatch(rest)
		if m == nil {
			break
		}
		switch {
		case m[3] != "":
			out = append(out, srQTok{kind: srQTPhrase, text: m[3]})
		case m[5] != "":
			out = append(out, srQTok{kind: srQTPhrase, text: m[5]})
		case m[6] != "":
			out = append(out, srQTok{kind: srQTFilter, text: m[6], mod: strings.ToLower(m[7]), val: m[8]})
		case m[9] != "":
			out = append(out, srQTok{kind: srQTMember, text: m[9]})
		case m[10] != "":
			if n := len(out); n > 0 && out[n-1].kind == srQTWord {
				out[n-1].text += " " + m[10]
			} else {
				out = append(out, srQTok{kind: srQTWord, text: m[10]})
			}
		}
		if len(m[11]) == len(rest) {
			break
		}
		rest = strings.TrimSpace(m[11])
	}
	return out
}

// ---- search_autocomplete_promote_exact_name_matches (J3WV, y+lP) ----

// The switcher's suggestions take Slack's exact name sort rules
// (internal/acrank/sortrules.go): in a treatment group exact name matches
// are kept past the candidate cut and lifted among the people.

// srExactFacts are the rules' predicates for one candidate.
type srExactFacts struct {
	user      bool // isUser: a member result
	eligible  bool // isEligibleExactMatch
	inContext bool // … and a member of the open channel
}

func (f srExactFacts) acrank() acrank.ExactFacts {
	return acrank.ExactFacts{User: f.user, Eligible: f.eligible, InContext: f.inContext}
}

// srApplyExactNameRules runs the group's rules over cands.
func srApplyExactNameRules(cands []srCand, group string, facts func(srCand) srExactFacts) []srCand {
	return acrank.ApplyExactNameRules(cands, group, func(c srCand) acrank.ExactFacts { return facts(c).acrank() })
}

// srRetainExactNames keeps the first five exact name matches of pool in
// kept (a DM's person is the same result as the person).
func srRetainExactNames(kept, pool []srCand, group string, limit int, facts func(srCand) srExactFacts) []srCand {
	return acrank.RetainExactNames(kept, pool, group, limit, func(c srCand) acrank.ExactFacts { return facts(c).acrank() },
		func(a, b srCand) bool { return a.ID == b.ID || (a.Conv != "" && a.Conv == b.Conv) })
}

// ---- the results page's title ----

// srTitleQuery is the title's query: Slack's SearchQuery (client-boot
// pYM5, CDN build a09b625d90aa) fromString(query).toDisplayString(),
// every token's display joined by spaces:
//
//   - a member (<@U…>) is MemberQuerySuggestionToken's "@" and the
//     mention name (getMentionPrefCompliantMemberNameById: the display
//     name, or the real name under the mention pref; the id while the
//     member is unknown), a user group (<!subteam^S…|@handle>) "@handle";
//   - a channel (<#C…|name>) is ChannelQuerySuggestionToken's channel
//     name with its "#" (getChannelName, privateChannelUseHashSign), a
//     DM's "@" and the partner's name;
//   - from:, to:, with:, creator: (MemberFilterQuerySuggestionToken) and
//     in: (InQuerySuggestionToken) show "modifier:" and their member's or
//     channel's display; the other modifiers (has:, is:, before:, …) and
//     words as typed;
//   - a "phrase" keeps its quotes, its <@U…> and <#C…> resolved
//     (_resolveDisplayPhrase).
//
// The search box shows a query through toTextyOps instead
// (srDisplayQuery: "in:general", no hash).
func srTitleQuery(h Host, q string) string {
	toks := srTokens(q)
	out := make([]string, 0, len(toks))
	for _, t := range toks {
		out = append(out, srDisplayToken(h, t))
	}
	return strings.Join(out, " ")
}

func srDisplayToken(h Host, t string) string {
	if strings.HasPrefix(t, `"`) || strings.HasPrefix(t, `-"`) {
		return srDisplayPhrase(h, t)
	}
	if d, ok := srDisplayRef(h, t); ok {
		return d
	}
	neg := len(t) > 1 && t[0] == '-'
	body := t
	if neg {
		body = t[1:]
	}
	k, val, ok := strings.Cut(body, ":")
	if !ok || val == "" || !srModKeys[strings.ToLower(k)] {
		return t
	}
	switch strings.ToLower(k) {
	case "in", "from", "to", "with", "creator":
		if d, ok := srDisplayRef(h, val); ok {
			return t[:len(t)-len(val)] + d
		}
	}
	return t
}

// srDisplayRef is a member, user group or channel token's display, ok
// false for anything else.
func srDisplayRef(h Host, v string) (string, bool) {
	if len(v) < 4 || v[0] != '<' || v[len(v)-1] != '>' {
		return "", false
	}
	in := v[1 : len(v)-1]
	label := ""
	if i := strings.IndexByte(in, '|'); i >= 0 {
		in, label = in[:i], in[i+1:]
	}
	switch {
	case strings.HasPrefix(in, "!subteam^"):
		if label != "" {
			return "@" + strings.TrimPrefix(label, "@"), true
		}
		return "@" + strings.TrimPrefix(in, "!subteam^"), true
	case strings.HasPrefix(in, "@"):
		return "@" + srMemberDisplay(h, in[1:]), true
	case strings.HasPrefix(in, "#"):
		return srChannelDisplay(h, in[1:], label), true
	}
	return "", false
}

// srMemberDisplay is getMentionPrefCompliantMemberNameById for id: the id
// itself while the member is unknown.
func srMemberDisplay(h Host, id string) string {
	u, ok := lookupUser(h, id)
	if !ok {
		return id
	}
	real := false
	if c := h.Core(); c != nil {
		real = c.RealNamesInMentions()
	}
	// getPrefCompliantMemberNamePure: the real name under the pref, else
	// the display name, else the real name
	if !real && u.DisplayName != "" {
		return u.DisplayName
	}
	if u.RealName != "" {
		return u.RealName
	}
	return userName(u)
}

// srChannelDisplay is ChannelQuerySuggestionToken's toDisplayString for
// channel id (label: the token's own name): getChannelName with the hash
// for public and private channels, a DM's partner, else "#" and the
// label.
func srChannelDisplay(h Host, id, label string) string {
	if c := h.Core(); c != nil {
		ref := c.ConvRef(id)
		switch {
		case ref.Kind == "im" && ref.User != "":
			return "@" + srMemberDisplay(h, ref.User)
		case ref.Name != "":
			return "#" + ref.Name
		}
	}
	return "#" + label
}

// srDisplayPhrase is PhraseQuerySuggestionToken's display: the phrase in
// its quotes, its member and channel references resolved (an unknown
// member stays as typed).
func srDisplayPhrase(h Host, t string) string {
	var b strings.Builder
	for len(t) > 0 {
		i := strings.IndexByte(t, '<')
		if i < 0 {
			b.WriteString(t)
			break
		}
		b.WriteString(t[:i])
		j := strings.IndexByte(t[i:], '>')
		if j < 0 {
			b.WriteString(t[i:])
			break
		}
		ref := t[i : i+j+1]
		inner := ref[1 : len(ref)-1]
		switch {
		case strings.HasPrefix(inner, "@U") || strings.HasPrefix(inner, "@W"):
			id := strings.SplitN(inner[1:], "|", 2)[0]
			if _, ok := lookupUser(h, id); ok {
				b.WriteString("@" + srMemberDisplay(h, id))
			} else {
				b.WriteString(ref)
			}
		case strings.HasPrefix(inner, "#"):
			id, label, _ := strings.Cut(inner[1:], "|")
			name := label
			if c := h.Core(); c != nil {
				if n := c.ConvRef(id).Name; n != "" {
					name = n
				}
			}
			if name != "" {
				b.WriteString("#" + name)
			} else {
				b.WriteString(ref)
			}
		default:
			b.WriteString(ref)
		}
		t = t[i+j+1:]
	}
	return b.String()
}
