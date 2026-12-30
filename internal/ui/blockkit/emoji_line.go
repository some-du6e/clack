package blockkit

import (
	"image"
	"image/color"
	"strings"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// hasEmojiImage reports whether spans contains at least one emoji with an image URL.
func hasEmojiImage(spans []richtext.Span) bool {
	for _, sp := range spans {
		if sp.Kind == richtext.Emoji && sp.URL != "" {
			return true
		}
	}
	return false
}

// emojiSpansOf returns EmojiText spans for s when custom emoji image rendering
// is needed, or nil to take the fast plain-label path.
func emojiSpansOf(h Host, s string, emojiOn bool) []richtext.Span {
	if !emojiOn || !strings.Contains(s, ":") || h == nil || h.Core() == nil {
		return nil
	}
	sp := richtext.EmojiText(h.Core().S, s)
	if !hasEmojiImage(sp) {
		return nil
	}
	return sp
}

// measureEmojiLine measures s on one line, accounting for inline custom emoji images.
func measureEmojiLine(gtx C, h Host, s string, size float32, w font.Weight, emojiOn bool) int {
	th := h.Theme()
	spans := emojiSpansOf(h, s, emojiOn)
	if spans == nil {
		return measure(gtx, th, size, w, s)
	}
	es := gtx.Sp(unit.Sp(size * 18 / 15))
	total := 0
	for _, sp := range spans {
		if sp.Kind == richtext.Emoji && sp.URL != "" {
			total += es + dp(gtx, 1)
			continue
		}
		if sp.Text != "" {
			total += measure(gtx, th, size, w, sp.Text)
		}
	}
	return total
}

// drawEmojiLine draws a single-line label, rendering any resolved custom
// workspace emoji shortcodes as inline images alongside the text.
func drawEmojiLine(gtx C, h Host, s string, size float32, w font.Weight, col color.NRGBA, emojiOn bool) D {
	th := h.Theme()
	spans := emojiSpansOf(h, s, emojiOn)
	if spans == nil {
		return label(gtx, th, size, w, col, s)
	}
	maxW := gtx.Constraints.Max.X
	es := gtx.Sp(unit.Sp(size * 18 / 15))
	lh := gtx.Sp(unit.Sp(size * 22 / 15))
	if lh < es {
		lh = es
	}
	ell := measure(gtx, th, size, w, "…")
	imgs := h.Images()
	x := 0
	for _, sp := range spans {
		if sp.Kind == richtext.Emoji && sp.URL != "" {
			if x+es > maxW {
				break
			}
			u := sp.URL
			at(gtx, image.Pt(x, (lh-es)/2), func(gtx C) D {
				if imgs != nil {
					if img, ok := imgs.Get(u, es); ok {
						return theme.Image(gtx, img, image.Pt(es, es), 0)
					}
				}
				return D{Size: image.Pt(es, es)}
			})
			x += es + dp(gtx, 1)
			continue
		}
		if sp.Text == "" {
			continue
		}
		tw := measure(gtx, th, size, w, sp.Text)
		if x+tw > maxW {
			rem := maxW - x
			if rem <= ell {
				break
			}
			t := op.Offset(image.Pt(x, 0)).Push(gtx.Ops)
			g := gtx
			g.Constraints = layout.Constraints{Max: image.Pt(rem, lh)}
			d := vcenter(g, lh, func(gtx C) D { return label(gtx, th, size, w, col, sp.Text) })
			t.Pop()
			x += d.Size.X
			break
		}
		t := op.Offset(image.Pt(x, 0)).Push(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(tw+dp(gtx, 2), lh)}
		vcenter(g, lh, func(gtx C) D { return label(gtx, th, size, w, col, sp.Text) })
		t.Pop()
		x += tw
	}
	return D{Size: image.Pt(min(x, maxW), lh)}
}
