package ui

import (
	"image"
	"image/color"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/ui/theme"
)

const (
	bloodSection = "Experimental · Blood Engine"
	bloodTitle   = "Blood Engine"
	bloodWarning = "Sever the Go runtime and wake the native Blood client. Your existing workspace credentials carry over; an escape hatch inside Blood brings you back."

	// the status line under the warning
	bloodChecking  = "Checking the vessel…"
	bloodSummoning = "Summoning the vessel…"
	bloodNoBuild   = "No vessel exists for %s/%s yet."
	bloodUnreached = "The summoning failed — the vessel could not be fetched."
	bloodTainted   = "The vessel was tainted — its checksum does not match. It has been destroyed."
	bloodFailed    = "The rite failed — clack-blood would not wake."
)

// The card keeps its own colours in both modes: it is meant to look
// wrong among the settings.
var (
	bloodBgDark  = hex8(0x16070aff)
	bloodBgLight = hex8(0x20080dff)
	bloodEdge    = hex8(0x8b0000ff)
	bloodBright  = hex8(0xdc143cff)
	bloodBone    = hex8(0xf6e9eaff)
	bloodAsh     = hex8(0xc9a3a9ff)
	bloodOmen    = hex8(0xff6b7aff)
	bloodTrack   = hex8(0x3a1a1fff)
)

// bloodEngineSection is the last thing on Preferences > Clack.
func (p *prefsModal) bloodEngineSection(f *prefsForm) {
	f.gap()
	f.heading(bloodSection)
	p.bloodCard(f)
}

// bloodCard is the crimson card: the title and its switch, the warning,
// and, while it checks or downloads or after a failed launch, what is happening.
func (p *prefsModal) bloodCard(f *prefsForm) {
	gtx, a := f.gtx, p.a
	b := p.btn("blood_engine")

	pad := gtx.Dp(16)
	border := max(gtx.Dp(1), 1)
	swW, swH := gtx.Dp(40), gtx.Dp(22)
	textW := max(1, f.w-2*pad)
	text := func(s string, w int, st theme.TextStyle) (op.CallOp, int) {
		call, d := measured(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(w, 1<<20)}
			return a.th.Layout(gtx, st, s)
		})
		return call, d.Size.Y
	}
	title, titleH := text(pt(bloodTitle), max(1, textW-swW-pad), theme.TextStyle{Size: 18, LineHeight: 24, Weight: theme.Black, Color: bloodBone})
	warn, warnH := text(pt(bloodWarning), textW, theme.TextStyle{Size: 14, LineHeight: 20, Color: bloodAsh})

	// the click before the drawing, so this frame shows its outcome
	if clickedNow := b.Clicked(gtx); clickedNow {
		a.wakeBlood(func(error) {}) // the outcome lands in a.bloodOmen
		a.Invalidate()
	}
	on := a.bloodWaking || a.bloodAwake // flipped while it launches
	f.record("toggle", "blood_engine", pt(bloodTitle), on, true)
	f.record("text", "blood_engine", pt(bloodWarning), false, true)

	var omen op.CallOp
	omenH := 0
	if a.bloodOmen != "" {
		f.record("text", "blood_engine_status", pt(a.bloodOmen), false, true)
		omen, omenH = text(pt(a.bloodOmen), textW, theme.TextStyle{Size: 14, LineHeight: 20, Weight: theme.Bold, Color: bloodOmen})
	}

	headH := max(titleH, swH)
	h := pad + headH + gtx.Dp(8) + warnH + pad
	if omenH > 0 {
		h += gtx.Dp(10) + omenH
	}

	card := image.Rect(0, f.y, f.w, f.y+h)
	rad := gtx.Dp(8)
	edge := bloodEdge
	if on || b.Hovered() {
		edge = bloodBright
	}
	bg := bloodBgLight
	if a.th.Dark {
		bg = bloodBgDark
	}
	theme.RRect(gtx, card, rad, edge)
	theme.RRect(gtx, card.Inset(border), rad-border, bg)
	bloodDrips(gtx, card, edge)

	y := f.y + pad
	place(gtx, title, image.Pt(pad, y+(headH-titleH)/2))
	at(gtx, image.Pt(f.w-pad-swW, y+(headH-swH)/2), image.Pt(swW, swH), func(gtx layout.Context) layout.Dimensions {
		return clickArea(gtx, b, nil, func(gtx layout.Context) layout.Dimensions {
			return bloodSwitch(gtx, image.Pt(swW, swH), on, b.Hovered())
		})
	})
	y += headH + gtx.Dp(8)
	place(gtx, warn, image.Pt(pad, y))
	if omenH > 0 {
		place(gtx, omen, image.Pt(pad, y+warnH+gtx.Dp(10)))
	}
	f.y += h + gtx.Dp(4)
}

// bloodDrips runs a few drops down from the card's top edge, inside its
// padding so they never touch the text.
func bloodDrips(gtx layout.Context, card image.Rectangle, c color.NRGBA) {
	w := max(gtx.Dp(4), 2)
	for _, d := range []struct{ at, len int }{{9, 9}, {13, 13}, {31, 6}, {68, 11}, {86, 7}} {
		x := card.Min.X + card.Dx()*d.at/100
		theme.RRect(gtx, image.Rect(x, card.Min.Y, x+w, card.Min.Y+gtx.Dp(unit.Dp(d.len))), w/2, c)
	}
}

// bloodSwitch is the card's switch: Slack's toggle, bled.
func bloodSwitch(gtx layout.Context, sz image.Point, on, hover bool) layout.Dimensions {
	track, knob := bloodTrack, bloodAsh
	if on {
		track, knob = bloodBright, bloodBone
	}
	ring := bloodEdge
	if on || hover {
		ring = bloodBright
	}
	border := max(gtx.Dp(1), 1)
	r := image.Rectangle{Max: sz}
	theme.RRect(gtx, r, sz.Y/2, ring)
	theme.RRect(gtx, r.Inset(border), sz.Y/2-border, track)
	k := sz.Y - gtx.Dp(8)
	x := gtx.Dp(4)
	if on {
		x = sz.X - k - gtx.Dp(4)
	}
	theme.Circle(gtx, image.Pt(x+k/2, sz.Y/2), k, knob)
	return layout.Dimensions{Size: sz}
}
