package views

import (
	"slices"
	"strconv"
	"strings"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
)

// Emoji that load after what uses them. Slack's Emoji component reads the
// emoji store on every render; the views draw messages converted when their
// page loaded, where a custom emoji the map didn't have yet is plain
// ":name:" text.

// emojiNow is emoji name's image now (":" around it is fine), else url,
// the image it had when its owner was read.
func (b *base) emojiNow(name, url string) string {
	if name = strings.Trim(name, ":"); name != "" {
		if c := b.h.Core(); c != nil {
			if u, _, ok := c.Emoji(name); ok && u != "" {
				return u
			}
		}
	}
	return url
}

// lateDoc is lateEmoji's last answer for a message.
type lateDoc struct {
	first *richtext.Block // the document it is for
	n     int
	emoji uint64 // the emoji map's version
	doc   []richtext.Block
	moved bool   // doc isn't the message's own
	sig   string // the emoji drawn, for the layout cache's version
}

// lateEmoji is m with the emoji it uses (Refs.Emoji) as the store has them
// now, and what to add to its layout's version: msgVer reads the message's
// text, which is the same before and after an emoji loads.
func (b *base) lateEmoji(m *core.Message) (*core.Message, string) {
	c := b.h.Core()
	if m == nil || c == nil || len(m.Refs.Emoji) == 0 || len(m.Doc.Blocks) == 0 {
		return m, ""
	}
	k, v := m.Channel+"/"+m.TS, c.EmojiVersion()
	e, ok := b.late[k]
	if !ok || e.first != &m.Doc.Blocks[0] || e.n != len(m.Doc.Blocks) || e.emoji != v {
		names := lateNames{c, m.Refs.Emoji}
		e = lateDoc{first: &m.Doc.Blocks[0], n: len(m.Doc.Blocks), emoji: v}
		var h uint32
		e.doc, e.moved = mapSpans(m.Doc.Blocks, func(ss []richtext.Span) ([]richtext.Span, bool) {
			out, moved := lateSpans(names, ss)
			for i := range out {
				if out[i].Kind == richtext.Emoji {
					h = h*16777619 ^ textHash(out[i].URL)
				}
			}
			return out, moved
		})
		e.sig = ":e" + strconv.FormatUint(uint64(h), 36)
		if b.late == nil || len(b.late) > 2000 {
			b.late = map[string]lateDoc{}
		}
		b.late[k] = e
	}
	if e.moved {
		cp := *m
		cp.Doc.Blocks = e.doc
		m = &cp
	}
	return m, e.sig
}

// lateNames resolves the emoji a message uses and no other: a ":name:" its
// author typed as text stays text.
type lateNames struct {
	c     *core.App
	names []string
}

func (r lateNames) Emoji(name string) (string, string, bool) {
	if !slices.Contains(r.names, name) {
		return "", "", false
	}
	return r.c.Emoji(name)
}

// lateSpans is ss with r's emoji as images, and whether it differs.
func lateSpans(r lateNames, ss []richtext.Span) ([]richtext.Span, bool) {
	var out []richtext.Span
	for i, s := range ss {
		var repl []richtext.Span
		switch {
		case s.Kind == richtext.Emoji && s.URL != "":
			if u, _, ok := r.Emoji(s.ID); ok && u != "" && u != s.URL {
				s.URL = u
				repl = []richtext.Span{s}
			}
		case s.Kind == richtext.Text && s.Style&richtext.Code == 0 && !richtext.IsRaw(&s) && strings.Contains(s.Text, ":"):
			repl = richtext.EmojiText(r, s.Text)
			for j := range repl {
				repl[j].Style = s.Style
			}
		}
		if repl != nil && out == nil {
			out = append(make([]richtext.Span, 0, len(ss)+len(repl)), ss[:i]...)
		}
		switch {
		case repl != nil:
			out = append(out, repl...)
		case out != nil:
			out = append(out, s)
		}
	}
	if out == nil {
		return ss, false
	}
	return out, true
}

// mapSpans is bs with f applied to every run of inline text outside code
// blocks; bs itself is never written (core shares it).
func mapSpans(bs []richtext.Block, f func([]richtext.Span) ([]richtext.Span, bool)) ([]richtext.Block, bool) {
	runs := func(in [][]richtext.Span) ([][]richtext.Span, bool) {
		out, moved := in, false
		for i := range in {
			if ss, ok := f(in[i]); ok {
				if !moved {
					out, moved = slices.Clone(in), true
				}
				out[i] = ss
			}
		}
		return out, moved
	}
	out, moved := bs, false
	for i := range bs {
		if bs[i].Kind == richtext.Preformatted {
			continue
		}
		b, ch := bs[i], false
		if ss, ok := f(b.Spans); ok {
			b.Spans, ch = ss, true
		}
		if x, ok := runs(b.Items); ok {
			b.Items, ch = x, true
		}
		if x, ok := runs(b.Fields); ok {
			b.Fields, ch = x, true
		}
		if x, ok := mapSpans(b.Children, f); ok {
			b.Children, ch = x, true
		}
		rows, rowsMoved := b.Rows, false
		for j := range b.Rows {
			if x, ok := runs(b.Rows[j]); ok {
				if !rowsMoved {
					rows, rowsMoved = slices.Clone(b.Rows), true
				}
				rows[j] = x
			}
		}
		if rowsMoved {
			b.Rows, ch = rows, true
		}
		if b.Att != nil {
			at, am := *b.Att, false
			for _, p := range []*[]richtext.Span{&at.Pretext, &at.Title, &at.Footer} {
				if ss, ok := f(*p); ok {
					*p, am = ss, true
				}
			}
			if x, ok := mapSpans(at.Text, f); ok {
				at.Text, am = x, true
			}
			if am {
				b.Att, ch = &at, true
			}
		}
		if ch {
			if !moved {
				out, moved = slices.Clone(bs), true
			}
			out[i] = b
		}
	}
	return out, moved
}
