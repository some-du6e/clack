package composer

import (
	"testing"

	"gioui.org/unit"
)

// Heading, divider and code boxes are .c-texty_input .ql-editor's.
func TestBlockLineBoxes(t *testing.T) {
	m := tlMakeMetrics(unit.Metric{PxPerDp: 2, PxPerSp: 2}, &EditorStyle{TextSize: 15, LineHeight: 22})
	for _, c := range []struct {
		name      string
		got, want int
	}{
		{"h1 line", m.h1LH, 45},
		{"h2 line", m.headLH, 45},
		{"h1 margin top", m.h1Top, 36},
		{"h2 margin top", m.headTop, 30},
		{"divider margin", m.dividerMargin, 16},
		{"code line", m.preLH, 36},
	} {
		if c.got != c.want {
			t.Errorf("%s: %d px, want %d", c.name, c.got, c.want)
		}
	}
}
