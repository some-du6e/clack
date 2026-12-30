package ui

import (
	"image"
	"image/color"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/ui/theme"
)

const (
	bloodSection  = "Experimental"
	bloodTitle    = "Blood"
	bloodUnstable = "Highly unstable"
	bloodWarning  = "Closes Clack and opens Blood. Expect bugs and missing pieces. Your sign-in carries over, and you can switch back from inside Blood."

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

// bloodVessel is whether this machine has a clack-blood to open.
type bloodVessel int

const (
	vesselUnknown bloodVessel = iota // not looked for yet
	vesselSeeking
	vesselNone
	vesselFound
)

// seekVessel finds out, once per dialog and off the UI goroutine: a build
// is published for this platform, or one is on this machine.
func (p *prefsModal) seekVessel() {
	if p.vessel != vesselUnknown {
		return
	}
	if bloodAssets[bloodGOOS+"/"+bloodGOARCH] != "" {
		p.vessel = vesselFound
		return
	}
	p.vessel = vesselSeeking
	a, dir := p.a, p.a.opts.ConfigDir
	go func() {
		_, ok := findBlood(dir)
		a.Post(func() {
			p.vessel = vesselNone
			if ok {
				p.vessel = vesselFound
			}
			a.Invalidate()
		})
	}()
}

// bloodSection is the last thing on Preferences > Clack.
func (p *prefsModal) bloodSection(f *prefsForm) {
	title := pt(bloodSection)
	f.record("legend", "", title, false, true)
	fl := &flow{gtx: f.gtx, w: f.w, y: f.y}
	fl.put(0, func(gtx layout.Context) layout.Dimensions { return p.cardParts().cardTitle(gtx, fl.w, title, "", nil) })
	fl.gap(8)
	f.y = fl.y
	p.bloodCard(f)
}

// bloodCard is the crimson card: the title and its switch, the warning,
// and, while it checks or downloads or after a failed launch, what is
// happening. Where there is no Blood to open the switch is off for good and
// the card says so.
func (p *prefsModal) bloodCard(f *prefsForm) {
	gtx, a := f.gtx, p.a
	b := p.btn("blood_engine")
	p.seekVessel()

	pad := gtx.Dp(16)
	border := max(gtx.Dp(1), 1)
	swW, swH := gtx.Dp(40), gtx.Dp(22)
	textW := max(1, f.w-2*pad)
	text := func(s string, w int, st theme.TextStyle) (op.CallOp, layout.Dimensions) {
		return measured(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(w, 1<<20)}
			return a.th.Layout(gtx, st, s)
		})
	}
	title, td := text(pt(bloodTitle), max(1, textW-swW-pad), theme.TextStyle{Size: 18, LineHeight: 24, Weight: theme.Black, Color: bloodBone})
	warn, wd := text(pt(bloodWarning), textW, theme.TextStyle{Size: 14, LineHeight: 20, Color: bloodAsh})

	// the click before the drawing, so this frame shows its outcome
	enabled := p.vessel == vesselFound
	if b.Clicked(gtx) && enabled {
		a.wakeBlood(func(error) {}) // the outcome lands in a.bloodOmen
		a.Invalidate()
	}
	on := enabled && (a.bloodWaking || a.bloodAwake) // flipped while it launches
	hover := enabled && b.Hovered()
	says := a.bloodOmen
	if p.vessel == vesselNone {
		says = bloodOutcome(errNoVessel)
	}
	f.record("toggle", "blood_engine", pt(bloodTitle), on, enabled)
	f.record("text", "blood_engine", pt(bloodUnstable), false, true)
	f.record("text", "blood_engine", pt(bloodWarning), false, true)
	var omen op.CallOp
	omenH := 0
	if says != "" {
		f.record("text", "blood_engine_status", pt(says), false, true)
		var od layout.Dimensions
		omen, od = text(pt(says), textW, theme.TextStyle{Size: 14, LineHeight: 20, Weight: theme.Bold, Color: bloodOmen})
		omenH = od.Size.Y
	}

	headH := max(td.Size.Y, swH)
	h := pad + headH + gtx.Dp(8) + wd.Size.Y + pad
	if omenH > 0 {
		h += gtx.Dp(10) + omenH
	}

	card := image.Rect(0, f.y, f.w, f.y+h)
	rad := gtx.Dp(12)
	edge := bloodEdge
	if on || hover {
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
	place(gtx, title, image.Pt(pad, y+(headH-td.Size.Y)/2))
	bloodBadge(gtx, a.th, image.Pt(pad+td.Size.X+gtx.Dp(8), y+(headH-gtx.Dp(18))/2), pt(bloodUnstable), bg)
	at(gtx, image.Pt(f.w-pad-swW, y+(headH-swH)/2), image.Pt(swW, swH), func(gtx layout.Context) layout.Dimensions {
		draw := func(gtx layout.Context) layout.Dimensions {
			if !enabled {
				defer paint.PushOpacity(gtx.Ops, .5).Pop()
			}
			return bloodSwitch(gtx, image.Pt(swW, swH), on, hover)
		}
		if !enabled { // no pointer cursor, no click
			return draw(gtx)
		}
		return clickArea(gtx, b, nil, draw)
	})
	y += headH + gtx.Dp(8)
	place(gtx, warn, image.Pt(pad, y))
	if omenH > 0 {
		place(gtx, omen, image.Pt(pad, y+wd.Size.Y+gtx.Dp(10)))
	}
	f.y += h + gtx.Dp(4)
}

// bloodBadge is the title's pill, 18 tall.
func bloodBadge(gtx layout.Context, th *theme.Theme, p image.Point, label string, card color.NRGBA) {
	h := gtx.Dp(18)
	tw := th.Measure(gtx, 11, theme.Bold, label)
	at(gtx, p, image.Pt(tw+gtx.Dp(20), h), func(gtx layout.Context) layout.Dimensions {
		r := image.Rect(0, 0, tw+gtx.Dp(16), h)
		border := max(gtx.Dp(1), 1)
		theme.RRect(gtx, r, h/2, theme.Over(theme.WithAlpha(bloodBright, 0x66), card))
		theme.RRect(gtx, r.Inset(border), h/2-border, theme.Over(theme.WithAlpha(bloodBright, 0x33), card))
		at(gtx, image.Pt(gtx.Dp(8), 0), image.Pt(tw+2, h), func(gtx layout.Context) layout.Dimensions {
			return vcenter(gtx, h, func(gtx layout.Context) layout.Dimensions {
				return th.Label(gtx, 11, theme.Bold, hex8(0xff8a98ff), label)
			})
		})
		return layout.Dimensions{Size: r.Max}
	})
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
