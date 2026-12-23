package popups

import (
	"image"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/ui/theme"
)

func lineBoxGtx(scale float32) layout.Context {
	return layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
		Constraints: layout.Constraints{Max: image.Pt(2000, 2000)}}
}

// A paragraph is n CSS line boxes tall, so what follows it sits where
// Slack puts it; a one-line label keeps its own box. Synthetic text.
func TestParagraphIsWholeLineBoxes(t *testing.T) {
	th := theme.New(false)
	for _, scale := range []float32{1, 2} {
		s := int(scale)
		for _, c := range []struct{ size, lh float32 }{{13, 18}, {15, 22}, {22, 30}} {
			for n, txt := range []string{"one", "one\ntwo", "one\ntwo\nthree"} {
				got := para(lineBoxGtx(scale), th, c.size, c.lh, theme.Regular, th.C.Fg, txt, 0).Size.Y
				if want := (n + 1) * int(c.lh) * s; got != want {
					t.Errorf("%gpx/%gpx at %gx, %d lines: %dpx, want %d", c.size, c.lh, scale, n+1, got, want)
				}
			}
		}
		if got := para(lineBoxGtx(scale), th, 15, 22, theme.Regular, th.C.Fg, "one", 1).Size.Y; got >= 22*s {
			t.Errorf("a one-line label at %gx is %dpx, want its own box, under %d", scale, got, 22*s)
		}
		gtx := lineBoxGtx(scale)
		gtx.Constraints.Min.Y = 100 * s
		if got := TextBox(gtx, th, theme.TextStyle{Size: 15, LineHeight: 22, Color: th.C.Fg}, "one").Size.Y; got != 100*s {
			t.Errorf("a paragraph under a minimum height at %gx: %dpx, want %d", scale, got, 100*s)
		}
	}
}

// .c-input_textarea's line-height is 22px at 15px; an input's editor is
// left alone.
func TestTextareaLinePitch(t *testing.T) {
	th := theme.New(false)
	lay := func(ed *widget.Editor, maxY int) int {
		gtx := lineBoxGtx(1)
		gtx.Constraints.Max.Y = maxY
		return Textarea(gtx, ed, func(gtx layout.Context) layout.Dimensions {
			return th.Editor(gtx, ed, 15, th.C.Fg, th.C.Selection)
		}).Size.Y
	}
	var ed widget.Editor
	ed.SetText("one\ntwo\nthree")
	if got := lay(&ed, 2000); got != 66 {
		t.Errorf("three textarea lines: %dpx, want 66", got)
	}
	ed.SetText("1\n2\n3\n4\n5\n6\n7\n8")
	if got := lay(&ed, 92); got != 88 {
		t.Errorf("an overflowing textarea 92px at most: %dpx, want its 4 whole lines, 88", got)
	}
	in := widget.Editor{SingleLine: true}
	in.SetText("one")
	if got := lay(&in, 2000); got >= 22 || in.LineHeight != 0 {
		t.Errorf("a single-line input: %dpx, line height %v: want it untouched", got, in.LineHeight)
	}
}
