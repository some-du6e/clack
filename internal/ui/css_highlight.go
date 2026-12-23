package ui

import (
	"fmt"
	"strings"
	"unicode"
)

// The Custom CSS editor's highlighter: a small, forgiving CSS lexer that
// colours what's typed, including half-typed CSS, and says what's wrong
// with it. slackc/css's tokenizer drops comments and keeps to the
// cascade, so it isn't used here.

type cssKind uint8

const (
	cssText cssKind = iota // punctuation and anything else
	cssComment
	cssSelector
	cssProperty
	cssValue
	cssString
	cssColor     // #rgb, #rrggbb, rgb(), hsl()
	cssAtRule    // @media, @keyframes …
	cssImportant // !important
)

// cssSpan is runes [start, end) of the text, one line's, without spaces.
type cssSpan struct {
	start, end int
	kind       cssKind
}

type cssDoc struct {
	lines  []int       // each line's first rune
	spans  [][]cssSpan // each line's spans
	rules  int         // style rules (at-rule blocks not counted)
	warn   string      // the first problem, "" if none
	warnAt int         // its line, from 0
}

func (d *cssDoc) status() string {
	if d.warn != "" {
		return fmt.Sprintf("Line %d: %s", d.warnAt+1, d.warn)
	}
	if d.rules == 1 {
		return "1 rule"
	}
	return fmt.Sprintf("%d rules", d.rules)
}

func parseCSSDoc(src string) *cssDoc {
	r := []rune(src)
	n := len(r)
	kinds := make([]cssKind, n)
	d := &cssDoc{lines: []int{0}}
	for i, c := range r {
		if c == '\n' {
			d.lines = append(d.lines, i+1)
		}
	}
	lineOf := func(i int) int {
		lo, hi := 0, len(d.lines)-1
		for lo < hi {
			m := (lo + hi + 1) / 2
			if d.lines[m] <= i {
				lo = m
			} else {
				hi = m - 1
			}
		}
		return lo
	}
	warnAt := -1
	warn := func(i int, s string) {
		if l := lineOf(i); warnAt < 0 || l < warnAt {
			warnAt, d.warn, d.warnAt = l, s, l
		}
	}
	set := func(a, b int, k cssKind) {
		for i := a; i < b && i < n; i++ {
			kinds[i] = k
		}
	}
	at := func(i int, s string) bool {
		for _, c := range s {
			if i >= n || r[i] != c {
				return false
			}
			i++
		}
		return true
	}
	comment := func(i int) int { // r[i:] starts "/*"
		for j := i + 2; j < n; j++ {
			if at(j, "*/") {
				set(i, j+2, cssComment)
				return j + 2
			}
		}
		set(i, n, cssComment)
		warn(i, "unclosed comment")
		return n
	}
	str := func(i int) int { // r[i] is a quote
		for j := i + 1; j < n && r[j] != '\n'; j++ {
			if r[j] == '\\' {
				j++
				continue
			}
			if r[j] == r[i] {
				set(i, j+1, cssString)
				return j + 1
			}
		}
		j := i + 1
		for j < n && r[j] != '\n' {
			j++
		}
		set(i, j, cssString)
		warn(i, "unclosed string")
		return j
	}
	// end is the first of { ; } from i outside comments, strings and
	// parentheses: it says whether what starts at i is a selector (or an
	// at-rule's prelude) or a declaration.
	end := func(i int) rune {
		depth := 0
		for i < n {
			switch c := r[i]; {
			case at(i, "/*"):
				for i += 2; i < n && !at(i, "*/"); i++ {
				}
				i += 2
				continue
			case c == '"' || c == '\'':
				for i++; i < n && r[i] != c && r[i] != '\n'; i++ {
					if r[i] == '\\' {
						i++
					}
				}
			case c == '(':
				depth++
			case c == ')':
				depth--
			case depth <= 0 && (c == '{' || c == ';' || c == '}'):
				return c
			}
			i++
		}
		return 0
	}
	name := func(c rune) bool {
		return c == '-' || c == '_' || unicode.IsLetter(c) || unicode.IsDigit(c)
	}

	const (
		start = iota // between statements
		prelude
		property
		value
	)
	state, parens := start, 0
	atPrelude := false
	var open []int // each open brace's position
	for i := 0; i < n; {
		c := r[i]
		switch {
		case at(i, "/*"):
			i = comment(i)
			continue
		case unicode.IsSpace(c):
			i++
			continue
		}
		if state == start && c != '{' && c != '}' && c != ';' {
			switch {
			case c == '@':
				state, atPrelude = prelude, true
				j := i + 1
				for j < n && name(r[j]) {
					j++
				}
				set(i, j, cssAtRule)
				i = j
				continue
			case end(i) == '{' || len(open) == 0:
				state = prelude
			default:
				state = property
			}
		}
		switch {
		case c == '"' || c == '\'':
			i = str(i)
			continue
		case c == '(':
			parens++
		case c == ')':
			parens--
		case c == '{':
			if !atPrelude {
				d.rules++
			}
			open = append(open, i)
			state, atPrelude, parens = start, false, 0
		case c == '}':
			if len(open) == 0 {
				warn(i, "unmatched }")
			} else {
				open = open[:len(open)-1]
			}
			state, atPrelude, parens = start, false, 0
		case c == ';' && parens <= 0:
			if state == property {
				warn(i, "expected : after the property name")
			}
			state, atPrelude = start, false
		case c == ':' && state == property:
			state = value
		case c == '!' && state == value:
			j := i + 1
			for j < n && (name(r[j]) || r[j] == ' ') {
				j++
			}
			if strings.EqualFold(strings.TrimSpace(string(r[i+1:j])), "important") {
				set(i, j, cssImportant)
				i = j
				continue
			}
		case state == value && c == '#':
			j := i + 1
			for j < n && name(r[j]) {
				j++
			}
			set(i, j, cssColor)
			i = j
			continue
		case state == value && name(c):
			j := i
			for j < n && (name(r[j]) || r[j] == '.' || r[j] == '%') {
				j++
			}
			k := cssValue
			if word := strings.ToLower(string(r[i:j])); j < n && r[j] == '(' && (word == "rgb" || word == "rgba" || word == "hsl" || word == "hsla") {
				k = cssColor
				for j < n && r[j] != ')' && r[j] != ';' && r[j] != '}' && r[j] != '\n' {
					j++
				}
				if j < n && r[j] == ')' {
					j++
				}
			}
			set(i, j, k)
			i = j
			continue
		case state == prelude:
			if atPrelude {
				kinds[i] = cssValue
			} else {
				kinds[i] = cssSelector
			}
		case state == property:
			kinds[i] = cssProperty
		}
		i++
	}
	if len(open) > 0 {
		warn(open[len(open)-1], "unclosed {")
	}

	d.spans = make([][]cssSpan, len(d.lines))
	line := 0
	for i := 0; i < n; {
		if r[i] == '\n' {
			line++
			i++
			continue
		}
		if unicode.IsSpace(r[i]) {
			i++
			continue
		}
		j := i + 1
		for j < n && kinds[j] == kinds[i] && !unicode.IsSpace(r[j]) {
			j++
		}
		d.spans[line] = append(d.spans[line], cssSpan{i, j, kinds[i]})
		i = j
	}
	return d
}

// ---- indentation ----

const cssIndent = "  "

// cssNewlineIndent is what follows a newline just typed at rune at-1: the
// previous line's indentation, one level more after "{". closing is the
// text to put after the caret when it sat between "{" and "}".
func cssNewlineIndent(r []rune, at int) (indent, closing string) {
	start := at - 1
	for start > 0 && r[start-1] != '\n' {
		start--
	}
	j := start
	for j < at-1 && (r[j] == ' ' || r[j] == '\t') {
		j++
	}
	indent = string(r[start:j])
	k := at - 2
	for k >= start && (r[k] == ' ' || r[k] == '\t') {
		k--
	}
	if k < start || r[k] != '{' {
		return indent, ""
	}
	if at < len(r) && r[at] == '}' {
		closing = "\n" + indent
	}
	return indent + cssIndent, closing
}

// cssTab is Tab (back: Shift+Tab) with the selection [lo, hi): runes
// [from, to) become repl, then the selection is [selLo, selHi).
func cssTab(r []rune, lo, hi int, back bool) (from, to int, repl string, selLo, selHi int) {
	multi := strings.ContainsRune(string(r[lo:hi]), '\n')
	if !back && !multi {
		return lo, hi, cssIndent, lo + len(cssIndent), lo + len(cssIndent)
	}
	from, to = lo, hi
	for from > 0 && r[from-1] != '\n' {
		from--
	}
	if to > lo && r[to-1] == '\n' { // the line after isn't selected
		to--
	}
	for to < len(r) && r[to] != '\n' {
		to++
	}
	lines := strings.Split(string(r[from:to]), "\n")
	first := 0
	for i, l := range lines {
		was := len(l)
		if back {
			for k := 0; k < len(cssIndent) && strings.HasPrefix(l, " "); k++ {
				l = l[1:]
			}
			l = strings.TrimPrefix(l, "\t")
		} else if l != "" {
			l = cssIndent + l
		}
		lines[i] = l
		if i == 0 {
			first = len(l) - was
		}
	}
	repl = strings.Join(lines, "\n")
	end := from + len([]rune(repl))
	if multi {
		return from, to, repl, from, end
	}
	caret := max(from, lo+first)
	return from, to, repl, caret, max(caret, min(end, hi+first))
}
