package theme

import (
	"strings"
	"testing"

	"gioui.org/unit"
)

// Slack's line-height is the baseline pitch: .c-message_kit__text's 22px at
// 15px (1.46668), 18px at 13px. A wrapped label's extra lines must each add
// exactly that, not Gio's 1.2 times it.
func TestWrappedLineHeightIsCSSPitch(t *testing.T) {
	th := New(false)
	for _, c := range []struct {
		scale    float32
		size, lh int
	}{{1, 15, 22}, {1, 13, 18}, {2, 15, 22}, {2, 13, 18}, {1, 15, 0}, {2, 13, 0}} {
		height := func(txt string) int {
			gtx := testGtx(int(c.scale * 2000))
			gtx.Metric.PxPerDp, gtx.Metric.PxPerSp = c.scale, c.scale
			return th.Para(gtx, unit.Sp(c.size), unit.Sp(c.lh), Regular, th.C.Fg, txt).Size.Y
		}
		one := height("word")
		three := height(strings.TrimSuffix(strings.Repeat("word\n", 3), "\n"))
		pitch := c.lh
		if pitch == 0 {
			pitch = int(SlackLineHeight(unit.Sp(c.size)))
		}
		if got, want := three-one, 2*pitch*int(c.scale); got != want {
			t.Errorf("%dpx/%dpx at %gx: two more lines add %dpx, want %d", c.size, c.lh, c.scale, got, want)
		}
	}
}
