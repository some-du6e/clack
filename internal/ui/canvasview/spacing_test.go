package canvasview

import (
	"testing"

	"github.com/some-du6e/clack/internal/canvas"
)

// A divider's section has --horizontal-rule-margin-vertical, not the
// default section's 20px.
func TestDividerMargins(t *testing.T) {
	if top, bottom := margins(canvas.Divider); top != 8 || bottom != 8 {
		t.Errorf("divider margins %d/%d, want 8/8", top, bottom)
	}
}
