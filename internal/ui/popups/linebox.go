package popups

import (
	"image"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/ui/theme"
)

// LineBox draws w, a label whose baselines are lh apart, in CSS line
// boxes: every line, the first and last too, is lh tall, the glyphs half
// the leading down in it. Gio's own box stops at the first line's ascent
// and the last one's descent (18px for one 15px line on Slack's 22px),
// which pulls whatever follows a paragraph up by the leading.
// lh 0 leaves w's box alone.
func LineBox(gtx layout.Context, lh unit.Sp, w layout.Widget) layout.Dimensions {
	pitch := gtx.Sp(lh)
	if pitch <= 0 {
		return w(gtx)
	}
	// a forced minimum is the caller's box, not the glyphs': w draws at
	// its own height and the minimum applies to the line boxes
	minY := gtx.Constraints.Min.Y
	gtx.Constraints.Min.Y = 0
	m := op.Record(gtx.Ops)
	d := w(gtx)
	call := m.Stop()
	if d.Size.Y <= 0 {
		call.Add(gtx.Ops)
		return d
	}
	// d is one glyph box (about 1.2em, under lh) plus n-1 pitches
	h := max(1, (d.Size.Y+pitch/2)/pitch) * pitch
	top := (h - d.Size.Y) / 2
	st := op.Offset(image.Pt(0, top)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	st.Pop()
	d.Baseline += h - d.Size.Y - top
	d.Size.Y = max(h, minY)
	return d
}

// TextBox is th.Layout for a paragraph: in CSS line boxes (LineBox)
// unless s is a one-line label (MaxLines 1), whose natural box the rows
// around it are measured against.
func TextBox(gtx layout.Context, th *theme.Theme, s theme.TextStyle, txt string) layout.Dimensions {
	if s.MaxLines == 1 {
		return th.Layout(gtx, s, txt)
	}
	return LineBox(gtx, s.LineHeight, func(gtx layout.Context) layout.Dimensions { return th.Layout(gtx, s, txt) })
}

// textareaLine is .c-input_textarea's line-height (15px on 1.46667).
const textareaLine = 22

// Textarea lays out a multi-line field's editor as Slack's textarea: 22px
// line boxes (Gio's own pitch is 1.2 times the font size, 18px for 15px
// text), the first line's half-leading above it. A single-line editor is
// an input, laid out as it is.
func Textarea(gtx layout.Context, ed *widget.Editor, editor layout.Widget) layout.Dimensions {
	if ed.SingleLine {
		return editor(gtx)
	}
	ed.LineHeight, ed.LineHeightScale = textareaLine, 1
	// whole lines only: an overflowing editor reports its maximum height,
	// which LineBox must be able to count in lines
	if pitch, m := gtx.Sp(textareaLine), gtx.Constraints.Max.Y; pitch > 0 && m >= pitch {
		gtx.Constraints.Max.Y = m - m%pitch
		gtx.Constraints.Min.Y = min(gtx.Constraints.Min.Y, gtx.Constraints.Max.Y)
	}
	return LineBox(gtx, textareaLine, editor)
}

// TextareaHint draws a Textarea's one-line placeholder in its line box.
func TextareaHint(gtx layout.Context, ed *widget.Editor, label layout.Widget) layout.Dimensions {
	if ed.SingleLine {
		return label(gtx)
	}
	return LineBox(gtx, textareaLine, label)
}
