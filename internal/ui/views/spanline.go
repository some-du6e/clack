package views

import (
	"image"
	"image/color"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// spanLine draws rich spans on one line, ellipsized at the max width:
// text in col, links in the link blue, member and channel mentions as
// Slack's mention pills (#1264a3 on #1d9bd1@0.1, radius 3), custom and
// standard emoji as images at 18/13 of the text size. The channel
// browser's purposes (Slack renders them through its rich text, so
// ":hackclub:", "<#C…>" and links show as emoji, "#name" and links).
func (b *base) spanLine(gtx C, spans []richtext.Span, size unit.Sp, col color.NRGBA) D {
	maxW := gtx.Constraints.Max.X
	h := gtx.Sp(size * 18 / 13)
	es := h
	ell := b.th.Measure(gtx, size, theme.Regular, "…")
	x := 0
	pill := argb(0x1a1d9bd1)
	spans = firstLineSpans(spans)
	for _, s := range spans {
		if s.Kind == richtext.Break {
			break
		}
		if s.Kind == richtext.Emoji {
			url := s.URL
			if s.KeptEmoji() { // else no URL means drawn as its characters
				url = b.emojiNow(s.ID, "")
			}
			if url != "" {
				if x+es > maxW {
					break
				}
				dirAt(gtx, image.Pt(x, 0), func(gtx C) D { return b.emojiImg(gtx, url, unit.Dp(float32(es)/gtx.Metric.PxPerDp)) })
				x += es + gtx.Dp(1)
				continue
			}
		}
		txt := strings.ReplaceAll(s.Text, "\n", " ")
		if txt == "" {
			continue
		}
		w := font.Weight(wReg)
		if s.Style&richtext.Bold != 0 {
			w = wBold
		}
		fg := col
		mention := false
		switch s.Kind {
		case richtext.Link:
			fg = b.p.Link
		case richtext.User, richtext.Channel, richtext.Usergroup:
			fg, mention = b.p.Link, true
		}
		tw := b.th.Measure(gtx, size, w, txt)
		trunc := x+tw > maxW
		if trunc {
			tw = maxW - x - ell
			if tw <= 0 {
				break
			}
		}
		if mention {
			rrect(gtx, image.Rect(x, 0, x+tw, h), gtx.Dp(3), pill)
		}
		t := op.Offset(image.Pt(x, 0)).Push(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(tw+ell, h)}
		popups.TextBox(g, b.th, theme.TextStyle{Size: size, Weight: w, Italic: s.Style&richtext.Italic != 0, Color: fg, MaxLines: 1, LineHeight: size * 18 / 13}, txt)
		t.Pop()
		x += tw
		if trunc {
			x += ell
			break
		}
	}
	return D{Size: image.Pt(min(x, maxW), h)}
}

// spanEntry caches a purpose's parse and its first line. unresolved: a
// mention still showed its id; parse again once core has had time to name
// it. emoji: the emoji map's version it was parsed with.
type spanEntry struct {
	blocks     []richtext.Block
	spans      []richtext.Span
	at         time.Time
	emoji      uint64
	unresolved bool
}

// richLineCache parses mrkdwn, by raw text.
type richLineCache map[string]*spanEntry

// get is raw's first line; emoji is the emoji map's version (a custom
// emoji that wasn't loaded parsed as text).
func (c richLineCache) get(raw string, emoji uint64, parse func(string) []richtext.Block, now time.Time) []richtext.Span {
	return c.entry(raw, emoji, parse, now).spans
}

func (c richLineCache) entry(raw string, emoji uint64, parse func(string) []richtext.Block, now time.Time) *spanEntry {
	if e, ok := c[raw]; ok && e.emoji == emoji && (!e.unresolved || now.Sub(e.at) < time.Second) {
		return e
	}
	e := &spanEntry{blocks: parse(raw), at: now, emoji: emoji}
	for _, bl := range e.blocks {
		if len(bl.Spans) > 0 {
			e.spans = bl.Spans
			break
		}
	}
	e.unresolved = unresolvedMention(e.blocks)
	c[raw] = e
	return e
}

// unresolvedMention reports whether a mention in bs still reads its id.
func unresolvedMention(bs []richtext.Block) bool {
	found := false
	mapSpans(bs, func(ss []richtext.Span) ([]richtext.Span, bool) {
		for i := range ss {
			s := &ss[i]
			found = found || (s.Kind == richtext.Channel || s.Kind == richtext.User) && s.ID != "" && strings.Contains(s.Text, s.ID)
		}
		return ss, false
	})
	return found
}

// firstLineSpans is spans up to the first line break, a raw span (a long
// rich_text element kept whole, richtext/rawtext.go) cut into the spans it
// stands for as far as that break: one line is all spanLine draws.
func firstLineSpans(spans []richtext.Span) []richtext.Span {
	raw := false
	for i := range spans {
		raw = raw || richtext.IsRaw(&spans[i])
	}
	if !raw {
		return spans
	}
	var out []richtext.Span
	for _, s := range spans {
		if !richtext.Pieces(s, func(p richtext.Span) bool { out = append(out, p); return p.Kind != richtext.Break }) {
			break
		}
	}
	return out
}
