package views

// The Dense row's vertical alignment (α.193: with a plugin patching
// ActivityRowContentSenderAvatarLayout, the avatar sat 5px above the
// sender). Slack centres every part of the leading block, and the message,
// location and time share a baseline (activity_single_line_row_content*,
// align-items center and baseline). Synthetic content only.

import (
	"image"
	"image/color"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func TestActivityDenseRowAlignment(t *testing.T) {
	pixeltest.Need(t) // before the plugin starts
	v, _, _, _ := vaFakeActivity(t, false)
	v.dense = true
	it := core.ActivityItem{Type: "dm", Channel: "D0FAKE00000"}
	r := &actRow{v: v, it: &it, key: "align", nameW: wReg, nameCol: v.p.Text, bodyCol: v.p.Text}
	// "xxxx" has no ascenders or descenders: its lowest ink is the baseline
	r.cur = &actDesc{name: "xxxx", prev: "xxxx", invite: true, loc: "xxxx", locOn: true,
		typeIcon: "mentions", at: time.Now().Add(-48 * time.Hour), when: "xxxx", whenNarrow: "xxxx"}

	t.Run("native", func(t *testing.T) { actDenseAligned(t, v, r) })
	t.Run("patched avatar", func(t *testing.T) {
		const name = "ActivityRowContentSenderAvatarLayout"
		_, _, wait := lmPlugin(t, v.h.Core(), []string{name}, nil, false)
		// draw until the boundary's tree has arrived
		var ops op.Ops
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			ops.Reset()
			before := slackc.Awaiting()
			slackc.Pump()
			v.denseContent(actDenseAlignGtx(&ops), r)
			if slackc.Awaiting() == before {
				break
			}
			wait()
			if time.Now().After(deadline) {
				t.Fatalf("%s never drew its tree", name)
			}
		}
		actDenseAligned(t, v, r)
	})
}

func actDenseAlignGtx(ops *op.Ops) layout.Context {
	return layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Now: time.Now(),
		Constraints: layout.Constraints{Max: image.Pt(900, 50)}}
}

func actDenseAligned(t *testing.T, v *Activity, r *actRow) {
	t.Helper()
	var ops op.Ops
	gtx := actDenseAlignGtx(&ops)
	fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, v.p.Bg)
	v.denseContent(gtx, r)
	img := pixeltest.Render(t, 900, 50, &ops)
	bg := img.RGBAAt(2, 2)
	// ink is the first and last row with anything drawn between x0 and x1
	ink := func(part string, x0, x1 int) (int, int) {
		top, bottom := -1, -1
		for y := range 50 {
			for x := x0; x < x1; x++ {
				if actInk(img.RGBAAt(x, y), bg) {
					if top < 0 {
						top = y
					}
					bottom = y
				}
			}
		}
		if top < 0 {
			t.Fatalf("%s: nothing drawn at x %d–%d", part, x0, x1)
		}
		return top, bottom
	}
	near := func(a, b int) bool { return a-b <= 1 && b-a <= 1 }
	// 900px: 20px sides, a 200px leading block (avatar at 20, sender at
	// 48, type icon ending at 220), the message from 228, the 224px
	// location from 586, the time ending at 880
	for _, p := range []struct {
		part   string
		x0, x1 int
	}{{"avatar", 20, 40}, {"type icon", 200, 220}} {
		if top, bottom := ink(p.part, p.x0, p.x1); !near(top+bottom+1, 50) {
			t.Errorf("%s: drawn from y %d to %d, not centred in the 50px row", p.part, top, bottom)
		}
	}
	_, msg := ink("message", 228, 300)
	for _, p := range []struct {
		part   string
		x0, x1 int
	}{{"sender", 48, 120}, {"location", 586, 660}, {"time", 826, 880}} {
		if _, bottom := ink(p.part, p.x0, p.x1); !near(bottom, msg) {
			t.Errorf("%s: baseline at y %d, the message's at %d", p.part, bottom, msg)
		}
	}
}

// actInk reports a pixel visibly off the background.
func actInk(c, bg color.RGBA) bool {
	d := func(x, y uint8) int { return max(int(x)-int(y), int(y)-int(x)) }
	return d(c.R, bg.R)+d(c.G, bg.G)+d(c.B, bg.B) > 24
}
