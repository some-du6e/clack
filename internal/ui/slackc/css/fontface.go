package css

import (
	"strconv"
	"strings"
)

// FontSource is one entry of an @font-face src list.
type FontSource struct {
	URL    string // the url() value, unresolved
	Format string // format() hint, lowercased; "" when absent
}

// FontFace is a parsed @font-face rule. local() sources are dropped.
type FontFace struct {
	Family    string
	Sources   []FontSource
	WeightMin float32 // font-weight, or the two ends of its range
	WeightMax float32
	Italic    bool   // italic or oblique
	Range     string // unicode-range as written; "" is every code point
}

// ParseFontFaces returns the @font-face rules of a stylesheet, e.g. a web
// font service's CSS.
func ParseFontFaces(src string) []FontFace { return parseSheet(src).faces }

// FontFaces are the active sheets' @font-face rules, in cascade order.
// An @media around a rule doesn't gate it.
func (e *Engine) FontFaces() []FontFace {
	im := &e.impl
	im.mu.Lock()
	defer im.mu.Unlock()
	var out []FontFace
	for _, s := range im.sheets {
		out = append(out, s.sh.faces...)
	}
	return out
}

// FontImports are the https URLs the active sheets @import.
func (e *Engine) FontImports() []string {
	im := &e.impl
	im.mu.Lock()
	defer im.mu.Unlock()
	var out []string
	for _, s := range im.sheets {
		out = append(out, s.sh.imports...)
	}
	return out
}

// RootFontFamily is the font-family the sheets give the client's root
// (html > body > .p-client_container): what a theme's body or * rule
// sets for the whole UI.
func (e *Engine) RootFontFamily(env Env) string {
	mode := "sk-client-theme--light"
	if env.Dark {
		mode = "sk-client-theme--dark"
	}
	html := &rootEl{tag: "html"}
	body := &rootEl{tag: "body", classes: []string{mode}, parent: html}
	client := &rootEl{tag: "div", classes: []string{"p-client_container"}, parent: body}
	env.RootVars = SlackVars(env.Dark)
	var st Style
	var parent *Style
	for _, el := range []*rootEl{html, body, client} {
		c := e.Cascade(el, PseudoNone, nil, env)
		st = Compute(&c, parent, env)
		prev := st
		parent = &prev
	}
	if st.FontFamily == Initial(env.Fg).FontFamily {
		// no rule names one: Slack's body takes --font-family-default
		c := Cascaded{Decls: Decls{{Prop: "font-family", Value: "var(--font-family-default)"}}}
		st = Compute(&c, parent, env)
	}
	return st.FontFamily
}

func (p *sheetParser) fontImport(prelude []token) {
	if len(prelude) == 0 {
		return
	}
	var u string
	switch t := prelude[0]; {
	case t.k == tString || t.k == tURL:
		u = t.s
	case t.k == tFunction && strings.EqualFold(t.s, "url"):
		for _, a := range prelude[1:] {
			if a.k == tString {
				u = a.s
				break
			}
		}
	}
	if strings.HasPrefix(strings.ToLower(u), "https://") {
		p.sh.imports = append(p.sh.imports, u)
	}
}

func (p *sheetParser) fontFace(block []token) {
	f := FontFace{WeightMin: 400, WeightMax: 400}
	for i := 0; i < len(block); {
		if block[i].k == tWS || block[i].k == tSemicolon {
			i++
			continue
		}
		j := scanTo(block, i, tSemicolon)
		d := trimWS(block[i:j])
		i = j + 1
		if len(d) < 3 || d[0].k != tIdent {
			continue
		}
		k := 1
		for k < len(d) && d[k].k == tWS {
			k++
		}
		if k >= len(d) || d[k].k != tColon {
			continue
		}
		val := trimWS(d[k+1:])
		if len(val) == 0 {
			continue
		}
		switch strings.ToLower(d[0].s) {
		case "font-family":
			if name, ok := fontFamily(parseCVsTok(val), p.src); ok {
				f.Family = name
			}
		case "src":
			if s := fontSources(val); len(s) > 0 {
				f.Sources = s // a later valid src replaces an earlier one
			}
		case "font-weight":
			var w []float32
			for _, t := range val {
				switch {
				case t.k == tNumber && t.num >= 1 && t.num <= 1000:
					w = append(w, float32(t.num))
				case t.ident("normal"):
					w = append(w, 400)
				case t.ident("bold"):
					w = append(w, 700)
				}
			}
			if len(w) > 0 {
				f.WeightMin, f.WeightMax = min(w[0], w[len(w)-1]), max(w[0], w[len(w)-1])
			}
		case "font-style":
			f.Italic = val[0].ident("italic") || val[0].ident("oblique")
		case "unicode-range":
			f.Range = tokText(p.src, val)
		}
	}
	if f.Family != "" && len(f.Sources) > 0 {
		p.sh.faces = append(p.sh.faces, f)
	}
}

// fontSources reads "url(a) format('woff2'), url(b)".
func fontSources(val []token) []FontSource {
	var out []FontSource
	for len(val) > 0 {
		j := scanTo(val, 0, tComma)
		part := trimWS(val[:j])
		val = val[min(j+1, len(val)):]
		var s FontSource
		for i := 0; i < len(part); i = componentEnd(part, i) {
			t := part[i]
			arg := func() string {
				for _, a := range part[i+1 : componentEnd(part, i)] {
					if a.k == tString || a.k == tIdent {
						return a.s
					}
				}
				return ""
			}
			switch {
			case t.k == tURL:
				s.URL = t.s
			case t.k == tFunction && strings.EqualFold(t.s, "url"):
				s.URL = arg()
			case t.k == tFunction && strings.EqualFold(t.s, "format"):
				s.Format = strings.ToLower(arg())
			}
		}
		if s.URL != "" {
			out = append(out, s)
		}
	}
	return out
}

// CoversRune reports whether a unicode-range value includes r.
func CoversRune(unicodeRange string, r rune) bool {
	if strings.TrimSpace(unicodeRange) == "" {
		return true
	}
	for _, part := range strings.Split(unicodeRange, ",") {
		part = strings.TrimSpace(part)
		if len(part) < 3 || !strings.EqualFold(part[:2], "u+") {
			continue
		}
		lo, hi, isRange := strings.Cut(part[2:], "-")
		if !isRange {
			hi = lo
			hi = strings.ReplaceAll(hi, "?", "F")
			lo = strings.ReplaceAll(lo, "?", "0")
		}
		a, errA := strconv.ParseInt(lo, 16, 32)
		b, errB := strconv.ParseInt(hi, 16, 32)
		if errA == nil && errB == nil && int64(r) >= a && int64(r) <= b {
			return true
		}
	}
	return false
}
