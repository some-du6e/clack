package messages

import (
	"image"
	"strings"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/ui/theme"
)

// Intro text wraps in whole CSS line boxes: n lines are n × line-height.
func TestWrapLabelIsWholeLineBoxes(t *testing.T) {
	th := theme.New(false)
	s := textStyle{size: 15, lineH: 22}
	for _, scale := range []float32{1, 1.25, 2} {
		height := func(txt string) int {
			gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
				Constraints: layout.Constraints{Max: image.Pt(2000, 1<<20)}}
			return wrapLabel(gtx, th, s, txt).Size.Y
		}
		lh := int(22*scale + 0.5)
		for n := 1; n <= 3; n++ {
			txt := strings.TrimSuffix(strings.Repeat("word\n", n), "\n")
			if got := height(txt); got < n*lh-n || got > n*lh+n {
				t.Errorf("%d lines at %gx: %dpx, want %d", n, scale, got, n*lh)
			}
		}
	}
}
