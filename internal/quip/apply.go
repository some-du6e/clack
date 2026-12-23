package quip

import (
	"html"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A Run is a piece of a text section's new content as an editor holds it:
// text with its formatting and link, a line break, or one of the
// section's controls (a mention, emoji or date: atomic, so an editor can
// keep, move or delete one but never change it).
type Run struct {
	Text    string // plain text, unescaped ("" for a break or a control)
	Break   bool   // a line break (<br>)
	Control string // the id of one of the base section's controls
	// formatting (b, i, u, del, code) and a link around the text
	Bold, Italic, Underline, Strike, Code bool
	Href                                  string
}

// unit is one character of a section's text as ParseRTML gives it: a
// character (its escaped form), a line break or a control.
type unit struct {
	s          string // as written in the text: "a", "&amp;", "<br>", `<control id="…"></control>`
	ctl        string // a control's id
	br         bool
	start, end int // its bytes in the text it came from
}

func (u unit) key() string {
	switch {
	case u.ctl != "":
		return "\x00c" + u.ctl
	case u.br:
		return "\x00b"
	}
	k := html.UnescapeString(u.s)
	if k == "\u00a0" { // an editor shows a no-break space as a space
		return " "
	}
	return k
}

// units splits ParseRTML's text into characters, line breaks and controls.
func units(text string) []unit {
	var out []unit
	for i := 0; i < len(text); {
		switch {
		case strings.HasPrefix(text[i:], "<br>"):
			out = append(out, unit{s: "<br>", br: true, start: i, end: i + 4})
			i += 4
			continue
		case strings.HasPrefix(text[i:], `<control id="`):
			if j := strings.Index(text[i:], `"></control>`); j > 0 {
				id := text[i+len(`<control id="`) : i+j]
				n := j + len(`"></control>`)
				out = append(out, unit{s: text[i : i+n], ctl: id, start: i, end: i + n})
				i += n
				continue
			}
		case text[i] == '&':
			if j := strings.IndexByte(text[i:], ';'); j > 0 && j < 12 {
				out = append(out, unit{s: text[i : i+j+1], start: i, end: i + j + 1})
				i += j + 1
				continue
			}
		}
		_, n := utf8.DecodeRuneInString(text[i:])
		out = append(out, unit{s: text[i : i+n], start: i, end: i + n})
		i += n
	}
	return out
}

// RTMLControls are the ids of the controls in a section's text, in order.
func RTMLControls(rtml string) ([]string, bool) {
	text, _, ok := ParseRTML(rtml)
	if !ok {
		return nil, false
	}
	var ids []string
	for _, u := range units(text) {
		if u.ctl != "" {
			ids = append(ids, u.ctl)
		}
	}
	return ids, true
}

// RTMLPlain is a section's text as plain text, each control as
// ControlMark and each line break as "\n": what an editor showing it
// holds, for telling whether the section is still what an edit began from.
func RTMLPlain(rtml string) (string, bool) {
	text, _, ok := ParseRTML(rtml)
	if !ok {
		return "", false
	}
	var b strings.Builder
	for _, u := range units(text) {
		switch {
		case u.ctl != "":
			b.WriteRune(ControlMark)
		case u.br:
			b.WriteByte('\n')
		default:
			b.WriteString(html.UnescapeString(u.s))
		}
	}
	return b.String(), true
}

// SameRTML reports whether two RTMLs of a text section hold the same:
// the same characters (as ParseRTML writes them), line breaks and
// controls, the same marks (name and value) over each of them, and the
// same empty marks where they are, however the marks are cut up
// (<b>ab</b> and <b>a</b><b>b</b> are the same). Zero-width spaces, byte
// order marks and attributes on b, i, u, del, code, sub and sup don't
// count: Slack's save writer drops them.
func SameRTML(a, b string) bool {
	if a == b {
		return true
	}
	at, am, ok1 := ParseRTML(a)
	bt, bm, ok2 := ParseRTML(b)
	if !ok1 || !ok2 {
		return false
	}
	au, bu := written(units(at)), written(units(bt))
	if len(au) != len(bu) {
		return false
	}
	over := func(ms []Mark, u unit) string {
		var keys []string
		for _, m := range ms {
			if m.Start < m.End && m.Start <= u.start && u.end <= m.End {
				v := m.Value
				switch m.Name {
				case "b", "i", "u", "del", "code", "sub", "sup":
					v = ""
				}
				keys = append(keys, m.Name+"\x00"+v)
			}
		}
		slices.Sort(keys)
		return strings.Join(slices.Compact(keys), "\x01")
	}
	for i := range au {
		if au[i].s != bu[i].s || over(am, au[i]) != over(bm, bu[i]) {
			return false
		}
	}
	empty := func(ms []Mark, us []unit) []string {
		var out []string
		for _, m := range ms {
			if m.Start == m.End && !droppedEmpty(m) {
				at := len(us) // its place: the units before it
				for i, u := range us {
					if u.start >= m.Start {
						at = i
						break
					}
				}
				out = append(out, m.Name+"\x00"+m.Value+"\x00"+strconv.Itoa(at))
			}
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(empty(am, au), empty(bm, bu))
}

// droppedEmpty reports an empty mark Slack's save writer (CITi's DI)
// leaves out.
func droppedEmpty(m Mark) bool {
	switch m.Name {
	case "b", "i", "u", "del", "code", "a":
		return m.Start == m.End
	}
	return false
}

// written are the units Slack's save writer keeps.
func written(us []unit) []unit {
	return slices.DeleteFunc(us, func(u unit) bool { return u.s == "\u200b" || u.s == "\ufeff" })
}

// ControlMark stands for a control in RTMLPlain (U+FFFC, the object
// replacement character).
const ControlMark = '\ufffc'

// maxDiff bounds the diff that carries marks Clack's editor doesn't hold
// (comment anchors, a link's own values) through an edit: past it, only
// the common start and end of the text are followed, and an edit that
// would lose such a mark in the rest is refused.
const maxDiff = 4_000_000

// ApplyRuns is a text section's RTML after an edit: the base section's
// text replaced by runs, written as the editor's getCompactRtml writes
// text and marks. Formatting and links are the runs'. What the editor
// doesn't hold of the base keeps covering the characters it covered, as
// Slack's withRtml moves marks with their characters: comment anchors
// (annotation), subscript, superscript and font markup (sub, sup, f; with
// text typed between two of its characters), and a link's nolink and
// slackFileId when the run keeps its href over its characters, with text
// typed in it or not. A mark whose characters are all gone goes away. A
// comment anchor that was empty already stays where it was between its
// neighbours.
// Slack's canvas writer drops sub, sup and f (its disallowedFormattingTags);
// Clack keeps them, so an edit beside them doesn't take them off.
// It refuses a run naming a control the base doesn't have, or one used
// twice.
func ApplyRuns(base string, runs []Run) (string, error) {
	return ApplyEdit(base, nil, runs)
}

// ApplyEdit is ApplyRuns for an editor that was seeded with orig, which
// needn't show all the base holds (the HTML export drops a tel: link,
// wraps one around a link's control, or spells an href its own way).
// A character whose formatting or link the edit left as orig had it keeps
// the base's, as Slack's editor, which holds the section itself, would;
// text typed inside a link orig didn't show as the base has it joins it.
// What the edit changed is the runs'. With orig nil the runs are all
// there is.
func ApplyEdit(base string, orig, runs []Run) (string, error) {
	out, err := ApplySplit(base, orig, [][]Run{runs})
	if err != nil {
		return "", err
	}
	return out[0], nil
}

// ApplySplit is ApplyEdit for an edit that left the section as several
// blocks (Enter): parts are the runs of each, the section's own first, and
// each one's RTML comes back. What the base holds goes with its characters,
// whichever block they are in now; a mark or a link over the place of a
// split is on both sides of it, as Slack's splitSection leaves the elements
// its range extraction cuts in two.
func ApplySplit(base string, orig []Run, parts [][]Run) ([]string, error) {
	bt, bm, ok := ParseRTML(base)
	if !ok {
		return nil, unsupported("RTML Slack can't parse")
	}
	// Slack's save writer drops an empty b, i, u, del, code or a; any other
	// empty mark (a comment anchor with no text) it keeps
	bm = slices.DeleteFunc(bm, droppedEmpty)
	var empty []Mark
	bm = slices.DeleteFunc(bm, func(m Mark) bool {
		if m.Start != m.End {
			return false
		}
		empty = append(empty, m)
		return true
	})
	var runs []Run
	var firstRun []int // each part's first run
	for _, p := range parts {
		firstRun = append(firstRun, len(runs))
		runs = append(runs, p...)
	}
	bu := units(bt)
	have := map[string]bool{}
	for _, u := range bu {
		if u.ctl != "" {
			have[u.ctl] = true
		}
	}
	// the new units, each with the run it came from
	var nu []unit
	var from []int
	used := map[string]bool{}
	var cuts []int // each part's first unit
	for ri, r := range runs {
		for len(cuts) < len(firstRun) && firstRun[len(cuts)] <= ri {
			cuts = append(cuts, len(nu))
		}
		switch {
		case r.Control != "":
			if !have[r.Control] || used[r.Control] {
				return nil, unsupported("a control the section doesn't hold (%s)", r.Control)
			}
			used[r.Control] = true
			nu = append(nu, unit{s: `<control id="` + r.Control + `"></control>`, ctl: r.Control})
			from = append(from, ri)
		case r.Break:
			nu = append(nu, unit{s: "<br>", br: true})
			from = append(from, ri)
		default:
			for _, c := range r.Text {
				e := EscapeText(string(c), false)
				if e == "" { // a control character: escapeText drops it
					continue
				}
				nu = append(nu, unit{s: e})
				from = append(from, ri)
			}
		}
	}
	for len(cuts) < len(firstRun) {
		cuts = append(cuts, len(nu))
	}
	match, partial := matchUnits(bu, nu) // base unit -> new unit, -1 when gone
	if partial {
		// past maxDiff only the common start and end are followed: a
		// comment anchor, or a link's own values (nolink, a file id), over
		// the rest would go, so the edit is refused rather than lose them
		for _, m := range bm {
			keep := m.Name == "annotation" || carried(m.Name)
			if m.Name == "a" {
				l, ok := parseLinkValue(m.Value)
				keep = !ok || orig != nil || m.Value != linkValue(l.href, false, "")
			}
			if !keep {
				continue
			}
			for bi, u := range bu {
				if match[bi] < 0 && m.Start <= u.start && u.end <= m.End {
					return nil, unsupported("a comment anchor or link in a stretch too long to follow")
				}
			}
		}
	}
	for bi, ni := range match {
		if ni >= 0 {
			// the base's form: ParseRTML writes text as escapeText of the
			// DOM's characters, as Slack's save writer (CITi's DI) does, so
			// an entity the RTML spelled otherwise (&nbsp;, &quot;) is
			// written as DI writes it
			nu[ni].s = bu[bi].s
		}
	}
	// the new text, and where each unit sits in it (DI's text() drops
	// zero-width spaces and byte order marks)
	var b strings.Builder
	for i := range nu {
		if !nu[i].br && nu[i].ctl == "" && (nu[i].s == "\u200b" || nu[i].s == "\ufeff") {
			nu[i].s = ""
		}
		nu[i].start = b.Len()
		b.WriteString(nu[i].s)
		nu[i].end = b.Len()
	}
	text := b.String()

	var marks []Mark
	// a control the edit kept keeps the formatting around it in the base
	// (an editor holds a mention or emoji as an atom it doesn't format),
	// with what its run adds
	keptCtl := map[int]int{} // new unit -> its base unit
	for bi, ni := range match {
		if ni >= 0 && nu[ni].ctl != "" {
			keptCtl[ni] = bi
		}
	}
	baseHas := func(name string, bi int) bool {
		for _, m := range bm {
			if m.Name == name && m.Start <= bu[bi].start && bu[bi].end <= m.End {
				return true
			}
		}
		return false
	}
	inv := make([]int, len(nu)) // new unit -> its base unit, -1 when typed
	for k := range inv {
		inv[k] = -1
	}
	for bi, ni := range match {
		if ni >= 0 {
			inv[ni] = bi
		}
	}
	was := origRuns(bu, orig) // base unit -> the orig run that showed it
	// formatting: a mark over each stretch of units whose runs share it
	style := func(name string, flag func(Run) bool) {
		on := func(i int) bool {
			if bi, ok := keptCtl[i]; ok && baseHas(name, bi) {
				return true
			}
			now := flag(runs[from[i]])
			if bi := inv[i]; bi >= 0 && was != nil && was[bi] != nil && flag(*was[bi]) == now {
				return baseHas(name, bi) // left as it was: the base's
			}
			return now
		}
		for i := 0; i < len(nu); {
			if !on(i) {
				i++
				continue
			}
			j := i
			for j < len(nu) && on(j) {
				j++
			}
			if nu[i].start < nu[j-1].end { // never an empty mark (a stretch of dropped characters)
				marks = append(marks, Mark{Name: name, Flag: true, Start: nu[i].start, End: nu[j-1].end})
			}
			i = j
		}
	}
	style("b", func(r Run) bool { return r.Bold })
	style("i", func(r Run) bool { return r.Italic })
	style("u", func(r Run) bool { return r.Underline })
	style("del", func(r Run) bool { return r.Strike })
	style("code", func(r Run) bool { return r.Code })
	// sub, sup and font markup: over the base characters it was over, and
	// text typed between two of them
	for _, m := range bm {
		if !carried(m.Name) {
			continue
		}
		on := make([]bool, len(nu))
		for i := range nu {
			bi := inv[i]
			on[i] = bi >= 0 && m.Start <= bu[bi].start && bu[bi].end <= m.End
		}
		for i := 0; i < len(nu); {
			j := i + 1
			if inv[i] < 0 {
				for j < len(nu) && inv[j] < 0 {
					j++
				}
				if i > 0 && j < len(nu) && on[i-1] && on[j] {
					for k := i; k < j; k++ {
						on[k] = true
					}
				}
			}
			i = j
		}
		for i := 0; i < len(nu); {
			if !on[i] {
				i++
				continue
			}
			j := i
			for j < len(nu) && on[j] {
				j++
			}
			if nu[i].start < nu[j-1].end {
				marks = append(marks, Mark{Name: m.Name, Value: m.Value, Flag: m.Flag, Start: nu[i].start, End: nu[j-1].end})
			}
			i = j
		}
	}
	// links: one mark per stretch with the same href; the base link's
	// value (nolink, a file id) when every character the stretch kept was
	// under it, whatever was typed among them: typing inside a link
	// extends it, as the editor's DOM extends the <a> typed in
	baseLink := func(i int) (Mark, bool) { // the base link over new unit i's base character
		if bi := inv[i]; bi >= 0 {
			for _, m := range bm {
				if m.Name == "a" && m.Start <= bu[bi].start && bu[bi].end <= m.End {
					return m, true
				}
			}
		}
		return Mark{}, false
	}
	// held: the new units whose link is the base's, which orig didn't
	// show as it is and the edit left alone (the zero Mark: no link)
	held := map[int]Mark{}
	for i := range nu {
		bi := inv[i]
		if bi < 0 || was == nil || was[bi] == nil || was[bi].Href != runs[from[i]].Href {
			continue
		}
		m, ok := baseLink(i)
		href := ""
		if ok {
			l, lok := parseLinkValue(m.Value)
			if !lok {
				return nil, unsupported("a link Clack can't read")
			}
			href = l.href
		}
		if was[bi].Href != href || ok && !IsSafeURI(href, false) {
			held[i] = m
		}
	}
	// typed between two characters of one such link: inside it, as the
	// DOM's <a> is extended
	for i := 0; i < len(nu); {
		if inv[i] >= 0 {
			i++
			continue
		}
		j := i
		for j < len(nu) && inv[j] < 0 {
			j++
		}
		if i > 0 && j < len(nu) {
			a, aok := held[i-1]
			b, bok := held[j]
			if aok && bok && a == b && a.Name == "a" {
				for k := i; k < j; k++ {
					if h := runs[from[k]].Href; h == "" || h == was[inv[i-1]].Href {
						held[k] = a
					}
				}
			}
		}
		i = j
	}
	// a mention or emoji inside a link (the editor's atom takes none):
	// part of the stretch around it when that keeps the link, plain when
	// the edit took the link off the text around it
	joined := map[int]string{}
	for i := range nu {
		m, ok := held[i]
		if !ok || nu[i].ctl == "" || m.Name != "a" {
			continue
		}
		l, _ := parseLinkValue(m.Value)
		for _, k := range []int{i - 1, i + 1} {
			if k < 0 || k >= len(nu) || nu[k].ctl != "" {
				continue
			}
			if n, ok := baseLink(k); !ok || n != m {
				continue
			}
			switch now := runs[from[k]].Href; {
			case now == l.href:
				joined[i] = l.href
				delete(held, i)
			case now == "" && was[inv[k]] != nil && was[inv[k]].Href == l.href:
				delete(held, i)
			}
		}
	}
	for i := 0; i < len(nu); {
		m, ok := held[i]
		if !ok || m.Name != "a" {
			i++
			continue
		}
		j := i + 1
		for j < len(nu) {
			if n, ok := held[j]; !ok || n != m {
				break
			}
			j++
		}
		if nu[i].start < nu[j-1].end {
			marks = append(marks, Mark{Name: "a", Value: m.Value, Start: nu[i].start, End: nu[j-1].end})
		}
		i = j
	}
	href := func(i int) string {
		if h, ok := joined[i]; ok {
			return h
		}
		if _, ok := held[i]; ok {
			return ""
		}
		return runs[from[i]].Href
	}
	for i := 0; i < len(nu); {
		h := href(i)
		if h == "" {
			i++
			continue
		}
		// two links side by side with one href and their own values
		// (nolink, a file id) stay two
		j := i
		first, seen := Mark{}, false
		for j < len(nu) && href(j) == h {
			if m, ok := baseLink(j); ok {
				if l, ok := parseLinkValue(m.Value); ok && l.href == h {
					if seen && m.Value != first.Value {
						break
					}
					first, seen = m, true
				}
			}
			j++
		}
		val := linkValue(h, false, "")
		var link Mark
		kept, same := false, true
		for k := i; k < j && same; k++ {
			if inv[k] < 0 {
				continue // typed inside the stretch
			}
			m, ok := baseLink(k)
			switch {
			case !ok || kept && m != link: // text that was no link, or another one
				same = false
			default:
				link, kept = m, true
			}
		}
		if kept && same {
			if l, ok := parseLinkValue(link.Value); ok && l.href == h {
				val = link.Value
			}
		}
		had := func(m Mark) bool { // a link the section holds already
			l, ok := parseLinkValue(m.Value)
			return m.Name == "a" && ok && l.href == h
		}
		if !IsSafeURI(h, false) && !slices.ContainsFunc(bm, had) {
			return nil, unsupported("a link Slack wouldn't keep")
		}
		if nu[i].start < nu[j-1].end {
			marks = append(marks, Mark{Name: "a", Value: val, Start: nu[i].start, End: nu[j-1].end})
		}
		i = j
	}
	// comment anchors: over the first to the last of their characters
	// that are still there
	for _, m := range bm {
		if m.Name != "annotation" {
			continue
		}
		lo, hi := -1, -1
		for bi, u := range bu {
			if u.start >= m.Start && u.end <= m.End && match[bi] >= 0 {
				if lo < 0 || match[bi] < lo {
					lo = match[bi]
				}
				if match[bi] > hi {
					hi = match[bi]
				}
			}
		}
		if lo < 0 || nu[lo].start == nu[hi].end {
			continue // all its characters gone: the anchor goes with them
		}
		marks = append(marks, Mark{Name: "annotation", Value: m.Value, Start: nu[lo].start, End: nu[hi].end})
	}
	// an empty anchor: after the character it followed, else before the one
	// it preceded
	var at []int // each one's offset in text
	for _, m := range empty {
		p := 0
		for p < len(bu) && bu[p].start < m.Start {
			p++
		}
		u := 0
		switch {
		case p > 0 && match[p-1] >= 0:
			u = match[p-1] + 1
		case p < len(bu) && match[p] >= 0:
			u = match[p]
		default:
			for k := p - 1; k >= 0; k-- {
				if match[k] >= 0 {
					u = match[k] + 1
					break
				}
			}
		}
		at = append(at, offset(nu, u, len(text)))
	}
	out := make([]string, len(parts))
	lo := 0
	for k := range parts {
		hi := len(text)
		if k+1 < len(parts) {
			hi = offset(nu, cuts[k+1], len(text))
		}
		var in []Mark
		for _, m := range marks {
			s, e := max(m.Start, lo), min(m.End, hi)
			if s < e {
				m.Start, m.End = s-lo, e-lo
				in = append(in, m)
			}
		}
		rtml, ok := CompactRTML(text[lo:hi], in)
		if !ok {
			return nil, unsupported("marks getCompactRtml can't write")
		}
		// back to front, so anchors at one place keep their order
		for i := len(empty) - 1; i >= 0; i-- {
			// one at a split goes with the text before it
			if p := at[i]; p <= hi && (p > lo || k == 0) {
				rtml = insertEmpty(rtml, p-lo, empty[i])
			}
		}
		if _, _, ok := ParseRTML(rtml); !ok {
			return nil, unsupported("markup the edit would nest in itself")
		}
		out[k], lo = rtml, hi
	}
	return out, nil
}

// carried reports the formatting Clack's editor doesn't hold, which an edit
// keeps on the characters it was on.
func carried(name string) bool { return name == "sub" || name == "sup" || name == "f" }

// offset is where unit u begins in a text of n bytes.
func offset(nu []unit, u, n int) int {
	if u < len(nu) {
		return nu[u].start
	}
	return n
}

// insertEmpty writes the empty mark m into rtml after at bytes of its text
// (as ParseRTML counts them: tags don't count, <br> and controls do):
// after the tags that close there and before those that open.
func insertEmpty(rtml string, at int, m Mark) string {
	tag := "<" + m.Name
	if attrs, ok := markAttributes(m); ok {
		tag += " " + attrs
	}
	tag += "></" + m.Name + ">"
	i, n := 0, 0
	for i < len(rtml) {
		if strings.HasPrefix(rtml[i:], "<br>") {
			if n >= at {
				break
			}
			i, n = i+4, n+4
			continue
		}
		if strings.HasPrefix(rtml[i:], `<control id="`) {
			if j := strings.Index(rtml[i:], "</control>"); j > 0 {
				if n >= at {
					break
				}
				i, n = i+j+len("</control>"), n+j+len("</control>")
				continue
			}
		}
		if rtml[i] == '<' {
			if n >= at && !strings.HasPrefix(rtml[i:], "</") {
				break
			}
			j := tagEnd(rtml[i:])
			i += j
			continue
		}
		if n >= at {
			break
		}
		i, n = i+1, n+1
	}
	return rtml[:i] + tag + rtml[i:]
}

// tagEnd is the length of the tag s begins with (a > inside a quoted
// attribute is the attribute's).
func tagEnd(s string) int {
	quoted := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			quoted = !quoted
		case '>':
			if !quoted {
				return i + 1
			}
		}
	}
	return len(s)
}

// origRuns is, for each base unit, the run of orig that showed it (nil:
// none did). nil when there's no orig.
func origRuns(bu []unit, orig []Run) []*Run {
	if orig == nil {
		return nil
	}
	var ou []unit
	var from []int
	for ri, r := range orig {
		switch {
		case r.Control != "":
			ou = append(ou, unit{s: `<control id="` + r.Control + `"></control>`, ctl: r.Control})
			from = append(from, ri)
		case r.Break:
			ou = append(ou, unit{s: "<br>", br: true})
			from = append(from, ri)
		default:
			for _, c := range r.Text {
				if e := EscapeText(string(c), false); e != "" {
					ou = append(ou, unit{s: e})
					from = append(from, ri)
				}
			}
		}
	}
	match, _ := matchUnits(bu, ou)
	out := make([]*Run, len(bu))
	for bi, oi := range match {
		if oi >= 0 {
			out[bi] = &orig[from[oi]]
		}
	}
	return out
}

// matchUnits pairs base units with the new units that are the same
// characters, as a diff does: the common start and end, then the longest
// common subsequence of the rest when it's small enough to work out.
func matchUnits(bu, nu []unit) (match []int, partial bool) {
	match = make([]int, len(bu))
	for i := range match {
		match[i] = -1
	}
	p := 0
	for p < len(bu) && p < len(nu) && bu[p].key() == nu[p].key() {
		match[p] = p
		p++
	}
	s := 0
	for s < len(bu)-p && s < len(nu)-p && bu[len(bu)-1-s].key() == nu[len(nu)-1-s].key() {
		match[len(bu)-1-s] = len(nu) - 1 - s
		s++
	}
	b, n := bu[p:len(bu)-s], nu[p:len(nu)-s]
	if len(b) == 0 || len(n) == 0 {
		return match, false
	}
	if len(b)*len(n) > maxDiff {
		return match, true
	}
	// LCS over the middle
	w := len(n) + 1
	t := make([]int32, (len(b)+1)*w)
	for i := len(b) - 1; i >= 0; i-- {
		for j := len(n) - 1; j >= 0; j-- {
			if b[i].key() == n[j].key() {
				t[i*w+j] = t[(i+1)*w+j+1] + 1
			} else {
				t[i*w+j] = max(t[(i+1)*w+j], t[i*w+j+1])
			}
		}
	}
	for i, j := 0, 0; i < len(b) && j < len(n); {
		switch {
		case b[i].key() == n[j].key():
			match[p+i] = p + j
			i++
			j++
		case t[(i+1)*w+j] >= t[i*w+j+1]:
			i++
		default:
			j++
		}
	}
	return match, false
}
