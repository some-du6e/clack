package kit

// Taut's ThreadJump panel in a kit Popover: under its button from the first
// frames with the pointer never moved, inside the window, as Slack's date
// picker card with the plugin's grid.

import (
	"fmt"
	"math"
	"testing"

	"github.com/some-du6e/clack/internal/ui/slackc"
)

type popRects struct {
	*callLog
	rects map[int64][4]float32
}

func (r *popRects) SetRects(m map[int64][4]float32) {
	for k, v := range m {
		r.rects[k] = v
	}
}

func jumpPanel(anchorY int) string {
	btn := func(k int, label string) string {
		return fmt.Sprintf(`{"t":"@","n":"Button","k":%d,"p":{"type":"outline","size":"small"},"c":[{"t":"#","v":%q}]}`, k, label)
	}
	dateLabel := func(k int, class string) string {
		return fmt.Sprintf(`{"t":"@","n":"Button","k":%d,"p":{"type":"outline","size":"small"},"c":[`+
			`{"t":"span","k":%d,"p":{%s},"c":[{"t":"@","n":"SvgIcon","k":%d,"p":{"name":"calendar","size":20}}]},{"t":"#","v":"Jump to date"}]}`,
			k, k+1, class, k+2)
	}
	return `[{"t":"style","k":90,"c":[{"t":"#","v":".pane{margin-left:300px;padding-top:200px}` +
		`.taut-jump-panel{display:grid;grid-template-columns:1fr 1fr;gap:8px;width:300px}` +
		`.taut-jump-panel__date{grid-column:1 / -1}.taut-jump-panel__date > .c-button{width:100%}"}]},` +
		`{"t":"div","k":1,"p":{"className":"pane"},"c":[` +
		fmt.Sprintf(`{"t":"@","n":"Popover","k":2,"p":{"isOpen":true,"position":"bottom-right","offsetY":4,`+
			`"targetBounds":{"x":700,"y":%d,"width":36,"height":36}},"c":[`, anchorY) +
		`{"t":"div","k":3,"p":{"className":"c-date_picker__dropdown taut-jump-panel"},"c":[` +
		btn(4, "Top") + `,` + btn(5, "Bottom") + `,` +
		`{"t":"div","k":6,"p":{"className":"taut-jump-panel__date"},"c":[{"t":"@","n":"DatePickerTrigger","k":7,"p":{},"c":[` +
		dateLabel(8, `"className":"margin_right_50"`) + `]}]}]}]},` +
		// the same label twice with nothing stretching it: the class is 8px
		dateLabel(20, `"className":"margin_right_50"`) + `,` + dateLabel(30, ``) + `]}]`
}

func TestPopoverPlacesThreadJumpPanel(t *testing.T) {
	for _, anchorY := range []int{40, 540} {
		e := newPopEnv(t)
		log := &popRects{callLog: e.log, rects: map[int64][4]float32{}}
		slackc.SetBridge(log)
		e.tree(jumpPanel(anchorY))
		e.frames(5)
		near := func(what string, got, want float32) {
			t.Helper()
			if math.Abs(float64(got-want)) > 1 {
				t.Errorf("anchor y %d: %s = %v, want %v (rects %v)", anchorY, what, got, want, log.rects)
			}
		}
		panel, top, date := log.rects[3], log.rects[4], log.rects[8]
		near("panel width", panel[2], 300)
		near("panel right edge, the button's", panel[0]+panel[2], 736)
		if anchorY == 40 {
			near("panel top, 4px under the button", panel[1], 80)
		} else {
			near("panel bottom, flipped above the button", panel[1]+panel[3], 540)
		}
		near("card padding, left", top[0]-panel[0], 16)
		near("card padding, top", top[1]-panel[1], 16)
		near("Top's grid column", top[2], 130)
		near("Jump to date spans the card", date[2], 268)
		near("margin_right_50", log.rects[20][2]-log.rects[30][2], 8)
	}
}
