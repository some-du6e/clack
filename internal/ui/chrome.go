package ui

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"gioui.org/f32"
	"gioui.org/gesture"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// gradient renders Slack's window background:
//
//	radial-gradient(circle, A 20%, transparent 80%),
//	conic-gradient(from 45deg, B 0%, A 25%, B 50%, A 75%, B 100%)
//
// into a small image (1/8 scale) that the GPU upsamples with linear
// filtering. Variants pre-composite translucent chrome overlays (sidebar
// tint, search pill, hover tiles) in sRGB, matching browser blending.
// Re-rendered only when the window size or palette changes.
type gradient struct {
	size image.Point
	pal  [2]color.NRGBA
	imgs map[[2]color.NRGBA]paint.ImageOp
}

const gradScale = 8

func (g *gradient) variant(sz image.Point, a, b color.NRGBA, over ...color.NRGBA) paint.ImageOp {
	if g.size != sz || g.pal != [2]color.NRGBA{a, b} || g.imgs == nil {
		g.size, g.pal = sz, [2]color.NRGBA{a, b}
		g.imgs = map[[2]color.NRGBA]paint.ImageOp{}
	}
	var k [2]color.NRGBA
	copy(k[:], over)
	if img, ok := g.imgs[k]; ok {
		return img
	}
	img := paint.NewImageOp(renderGradient(sz, a, b, k[0], k[1]))
	img.Filter = paint.FilterLinear
	g.imgs[k] = img
	return img
}

// draw paints the gradient (with overlays) clipped to clipR, both in window
// coordinates; origin is the current op offset in window coordinates.
func (g *gradient) draw(gtx layout.Context, win image.Point, origin image.Point, clipR clip.Op, a, b color.NRGBA, over ...color.NRGBA) {
	img := g.variant(win, a, b, over...)
	defer clipR.Push(gtx.Ops).Pop()
	// image pixel centers sit at the window positions they were sampled at
	aff := f32.Affine2D{}.Scale(f32.Point{}, f32.Pt(gradScale, gradScale)).
		Offset(f32.Pt(-float32(origin.X), -float32(origin.Y)))
	defer op.Affine(aff).Push(gtx.Ops).Pop()
	img.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
}

func (g *gradient) layout(gtx layout.Context, a, b color.NRGBA) {
	sz := gtx.Constraints.Max
	g.draw(gtx, sz, image.Point{}, clip.Rect{Max: sz}.Op(), a, b)
}

// gradientColor evaluates the background at window point (x, y).
func gradientColor(sz image.Point, x, y int, a, b color.NRGBA) color.NRGBA {
	cx, cy := float64(sz.X)/2, float64(sz.Y)/2
	return gradPixel(float64(x)-cx, float64(y)-cy, math.Hypot(cx, cy), a, b)
}

func gradPixel(dx, dy, far float64, a, b color.NRGBA) color.NRGBA {
	lerp := func(x, y uint8, t float64) float64 { return float64(x) + (float64(y)-float64(x))*t }
	// conic: CSS angle 0 = up, clockwise; "from 45deg".
	ang := math.Atan2(dx, -dy)*180/math.Pi - 45
	for ang < 0 {
		ang += 360
	}
	t := math.Mod(ang, 180) / 90 // 0..2: B→A→B
	if t > 1 {
		t = 2 - t
	}
	r, g, bb := lerp(b.R, a.R, t), lerp(b.G, a.G, t), lerp(b.B, a.B, t)
	// radial overlay: A at alpha 1 until 20%, fading to 0 at 80%.
	d := math.Hypot(dx, dy) / far
	al := 1.0
	if d > .2 {
		al = 1 - (d-.2)/.6
		if al < 0 {
			al = 0
		}
	}
	r += (float64(a.R) - r) * al
	g += (float64(a.G) - g) * al
	bb += (float64(a.B) - bb) * al
	return color.NRGBA{R: uint8(r + .5), G: uint8(g + .5), B: uint8(bb + .5), A: 0xff}
}

func renderGradient(sz image.Point, a, b, o1, o2 color.NRGBA) *image.RGBA {
	w, h := sz.X/gradScale+1, sz.Y/gradScale+1
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	cx, cy := float64(sz.X)/2, float64(sz.Y)/2
	far := math.Hypot(cx, cy)
	i := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := gradPixel(float64(x*gradScale)+gradScale/2-cx, float64(y*gradScale)+gradScale/2-cy, far, a, b)
			if o1.A > 0 {
				c = theme.Over(o1, c)
			}
			if o2.A > 0 {
				c = theme.Over(o2, c)
			}
			img.Pix[i+0], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, 0xff
			i += 4
		}
	}
	return img
}

// chrome paints a chrome surface with translucent overlays composited in
// sRGB. r is local (relative to origin, the current offset in window
// coordinates).
func (a *App) chrome(gtx layout.Context, origin image.Point, r image.Rectangle, radius int, over ...color.NRGBA) {
	cl := clip.UniformRRect(r, radius).Op(gtx.Ops)
	a.grad.draw(gtx, a.winSize, origin, cl, a.th.C.ChromeA, a.th.C.ChromeB, over...)
}

// sidebarBase is the sidebar's effective (opaque) color near its middle, for
// flattening translucent sidebar colors (text, hovers) in sRGB.
func (a *App) sidebarBase() color.NRGBA {
	g := gradientColor(a.winSize, a.px(70+a.sidebar.width/2), a.winSize.Y/2, a.th.C.ChromeA, a.th.C.ChromeB)
	return theme.Over(a.th.C.SidebarBg, g)
}

// sidebarPalette returns the palette with the translucent sidebar colors
// flattened over the sidebar's effective background (sRGB blending).
func (a *App) sidebarPalette() *theme.Palette {
	p := a.th.C
	base := a.sidebarBase()
	p.SidebarText = theme.Over(p.SidebarText, base)
	p.SidebarHover = theme.Over(p.SidebarHover, base)
	p.SidebarDivider = theme.Over(p.SidebarDivider, base)
	p.SidebarButton = theme.Over(p.SidebarButton, base)
	p.SidebarActive = theme.Over(p.SidebarActive, base)
	a.sbBase = base
	a.sbPal = p
	return &a.sbPal
}

// chromeBase is the effective chrome color at window point p.
func (a *App) chromeBase(p image.Point) color.NRGBA {
	return gradientColor(a.winSize, p.X, p.Y, a.th.C.ChromeA, a.th.C.ChromeB)
}

// ---- top nav (40px) ----

func (a *App) layoutTopNav(gtx layout.Context, width int) {
	c := &a.th.C
	h := gtx.Dp(theme.TopNavH)
	tn := clsTopNav.Enter(gtx, 0, a.scopeMod())
	defer tn.Leave()
	defer slackc.InspectArea(gtx, image.Rect(0, 0, width, h)) // over what it draws (the inspect tool)
	if tn.Hidden() {
		return
	}
	// Windows: the nav is the window's caption (titlebar.go): its drag
	// areas under every widget, and the caption buttons' 138px at the end
	// of the right container
	wco := a.wcoNavReserve(gtx)
	a.wcoNavAreas(gtx, width, h, wco, true)
	sx, sw, grown := a.topNavSearch(gtx, width, wco)
	left := clsTopNavLeft.Enter(gtx, 0, 0)
	a.appMenuButton(gtx, h) // appmenu.go: Linux and Windows
	// history buttons (CPmx's back and forward, then HistoryButtons'
	// clock): 26×26 (a 20px SvgIcon, padding 3), 6px apart, at the end of
	// .p-ia4_top_nav__left_container--end (justify-content flex-end, the
	// left container's flex basis), whose margin_right_25 (4px) and the
	// container's 8px :after come before the search. The :after shrinks
	// with the container's basis (to about 3.9px: the clock's box ends 9px
	// before the search) and keeps its 8px where the container grows
	// (13px).
	b := gtx.Dp(26)
	gap := gtx.Dp(6)
	y := (h - b) / 2
	x := sx - gtx.Dp(9) - b
	if grown {
		x = sx - gtx.Dp(13) - b
	}
	var histR image.Rectangle
	for i := 2; i >= 0; i-- {
		name := [...]string{"back", "forward", "history"}[i]
		icon := [...]string{"back", "forward", "clock"}[i] // arrow-left, arrow-right, clock
		btn := a.clicks.get("nav." + name)
		col := c.ChromeText
		disabled := (i == 0 && !a.router.CanBack()) || (i == 1 && !a.router.CanForward())
		org := image.Pt(x, y)
		if disabled {
			// [aria-disabled=true]: opacity .45 (composited in sRGB, as
			// Chrome does, over the chrome behind it), and no :hover tile
			col = theme.Over(theme.WithAlpha(col, 0x73), a.chromeBase(org.Add(image.Pt(b/2, b/2))))
		}
		a.navBtns[i] = image.Rectangle{Min: org, Max: org.Add(image.Pt(b, b))}
		if i == 2 {
			histR = a.navBtns[i]
		}
		at(gtx, org, image.Pt(b, b), func(gtx layout.Context) layout.Dimensions {
			if i == 2 {
				defer insNavHistory.Inspect(0).End(gtx, image.Pt(b, b))
			} else {
				defer insNavButton.Inspect(1<<i).End(gtx, image.Pt(b, b)) // -back, -forward
			}
			return a.chromeButtonHover(gtx, org, btn, icon, 26, 20, col, 4, !disabled)
		})
		x -= b + gap
	}
	if clicked(a.clicks.get("nav.back")) {
		a.Back()
	}
	if clicked(a.clicks.get("nav.forward")) {
		a.Forward()
	}
	// the left container: from the native UI spacer's end to the search
	slackc.InspectArea(gtx, image.Rect(a.topNavSpacer(gtx), 0, sx, h))
	left.Leave()
	if clicked(a.clicks.get("nav.history")) { // the rightmost of the three
		a.openHistoryMenu(histR)
	}

	// search pill (topNavSearch)
	sh := gtx.Dp(28)
	sorg := image.Pt(sx, (h-sh)/2)
	a.searchPill = image.Rectangle{Min: sorg, Max: sorg.Add(image.Pt(sw, sh))}
	at(gtx, sorg, image.Pt(sw, sh), func(gtx layout.Context) layout.Dimensions {
		defer insSearch.Inspect(0).End(gtx, image.Pt(sw, sh))
		d := clickArea(gtx, a.clicks.get("nav.search"), func(gtx layout.Context, sz image.Point, hovered bool) {
			// .p-top_nav__search__container: theme-surf-inv-pry under the
			// theme-surf-inv-pry-hover layer, blended (ChromeHoverTint); in
			// the ia4 top nav the pill's :hover changes nothing (its
			// box-shadow is none there)
			a.chrome(gtx, sorg, image.Rectangle{Max: sz}, gtx.Dp(4), c.SearchBg, c.ChromeHoverTint)
		}, func(gtx layout.Context) layout.Dimensions {
			sz := image.Pt(sw, sh)
			if a.searchBoxIcon() {
				// .p-top_nav__search: padding-left 12px
				pillBg := theme.Over(c.ChromeHoverTint, theme.Over(c.SearchBg, a.chromeBase(sorg.Add(image.Pt(gtx.Dp(20), sh/2)))))
				at(gtx, image.Pt(gtx.Dp(12), (sh-gtx.Dp(16))/2), sz, func(gtx layout.Context) layout.Dimensions {
					return icons.DrawOn("search", gtx, 16, c.SearchText, pillBg)
				})
			}
			tx, tw := a.searchBoxTextX(gtx), sw-gtx.Dp(44)
			if a.searchQuery != "" {
				tw = sw - gtx.Dp(26) - tx // the clear button's 26px
			}
			at(gtx, image.Pt(tx, 0), image.Pt(tw, sh), func(gtx layout.Context) layout.Dimensions {
				defer insSearchText.Inspect(0).End(gtx, image.Pt(tw, sh))
				return vcenter(gtx, sh, func(gtx layout.Context) layout.Dimensions {
					return a.th.Label(gtx, 13, theme.Regular, c.SearchText, a.searchBoxText())
				})
			})
			return layout.Dimensions{Size: sz}
		})
		a.searchBoxPress(gtx, d.Size) // BaseSearch onMouseDown
		a.searchBoxClear(gtx, sw, sh)
		return d
	})
	if clicked(a.clicks.get("nav.search")) {
		a.searchBoxClicked()
	}

	// help button at the right edge: Slack's HelpButton. Plugins add
	// buttons before it (StreamerMode, Taut's What's new), so lay it out
	// right-aligned in the space after the search pill.
	// The Windows controls (wco px) end the right container.
	horg := image.Pt(width-gtx.Dp(34)-wco, y)
	rs := clsTopNavRight.Enter(gtx, 0, 0)
	call, d := measured(gtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Constraints{Max: image.Pt(max(width-gtx.Dp(8)-wco-(sorg.X+sw+gtx.Dp(8)), b), h)}
		return slackc.Component(gtx, "HelpButton", navHelp{a: a, org: horg, b: b}, nil, navHelp.layout)
	})
	if a.navRightContent(gtx) != d.Size.X {
		gtx.Execute(op.InvalidateCmd{}) // the search was sized for the old width
	}
	a.navRightW = d.Size.X + 1
	slackc.InspectArea(gtx, image.Rect(width-gtx.Dp(8)-wco-d.Size.X, 0, width, h))
	rs.Leave()
	place(gtx, call, image.Pt(width-gtx.Dp(8)-wco-d.Size.X, (h-d.Size.Y)/2))
	if clicked(a.clicks.get("nav.help")) {
		a.helpClick() // update_ui.go: the Help flexpane while an update waits
	}
	a.layoutTopNavUpdate(gtx, sorg.X+sw+gtx.Dp(8), width-gtx.Dp(8)-wco-d.Size.X-gtx.Dp(6), h)
}

// layoutTopNavUpdate draws a compact circular update icon button (like T3's)
// in the top nav bar just left of the Help (?) button whenever an update is
// available, downloading, or ready, with a hover popover.
func (a *App) layoutTopNavUpdate(gtx layout.Context, minX, maxX, h int) {
	u := &a.update
	if u.info.Tag == "" {
		u.pop = updatePopover{}
		return
	}
	var title, sub string
	ring := color.NRGBA{R: 0x3b, G: 0x9e, B: 0xe8, A: 0xff}
	switch u.phase {
	case updDownloading:
		if frac := u.prog.frac(); frac > 0 {
			title = fmt.Sprintf("Downloading %s (%d%%)", u.info.Tag, int(frac*100+0.5))
		} else {
			title = "Downloading " + u.info.Tag + "…"
		}
		sub = "Click to view progress"
	case updReady:
		title = "Update ready · " + u.info.Tag
		sub = "Click to restart and install"
		ring = color.NRGBA{R: 0x2b, G: 0xac, B: 0x76, A: 0xff}
	case updInstalling:
		title = "Installing " + u.info.Tag + "…"
		sub = "Clack will restart shortly"
	case updAvailable:
		title = "Update available · " + u.info.Tag
		sub = "Click to download"
		if a.opts.DownloadUpdate == nil {
			sub = "Click to view update instructions"
		}
	case updFailed:
		title = "Update failed · " + u.info.Tag
		sub = "Click to retry"
		ring = color.NRGBA{R: 0xe0, G: 0x48, B: 0x62, A: 0xff}
	default:
		u.pop = updatePopover{}
		return
	}
	sz := gtx.Dp(26)
	if maxX-minX < sz {
		u.pop = updatePopover{}
		return
	}
	x := maxX - sz
	y := (h - sz) / 2
	btn := a.clicks.get("nav.update")
	rect := image.Rect(x, y, x+sz, y+sz)
	if btn.Hovered() {
		paint.FillShape(gtx.Ops, a.th.C.ChromeHoverTint, clip.UniformRRect(rect, gtx.Dp(4)).Op(gtx.Ops))
	}
	at(gtx, image.Pt(x, y), image.Pt(sz, sz), func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min = gtx.Constraints.Max
		return clickArea(gtx, btn, nil, func(gtx layout.Context) layout.Dimensions {
			return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layoutTopNavUpdateIcon(gtx, ring, u.phase, u.prog.frac())
			})
		})
	})
	if u.pop.update(gtx, btn.Hovered()) {
		a.layoutUpdatePopover(gtx, rect, h, title, sub)
	}
	if clicked(btn) {
		switch u.phase {
		case updReady, updFailed:
			a.updateRowClick(updRowRestart)
		case updAvailable:
			if a.opts.DownloadUpdate != nil {
				a.updateRowClick(updRowGet)
				return
			}
			a.openPrefsSection("clack")
		case updDownloading:
			a.openPrefsSection("clack")
		}
	}
}

// layoutTopNavUpdateIcon draws a 20dp circular update icon matching the
// neighbouring Help (?) button's 16.5dp circle and 1.5dp stroke. While
// downloading, the ring tracks progress (or spins while indeterminate).
func layoutTopNavUpdateIcon(gtx layout.Context, col color.NRGBA, phase updatePhase, frac float32) layout.Dimensions {
	d := gtx.Dp(20)
	sc := float32(d) / 20
	ctr := f32.Pt(float32(d)/2, float32(d)/2)
	r := 8.25 * sc
	sw := 1.5 * sc

	if phase == updDownloading {
		paint.FillShape(gtx.Ops, theme.WithAlpha(col, 0x48), clip.Stroke{Path: theme.RingPath(gtx.Ops, ctr, r), Width: sw}.Op())
		if frac >= 0.995 {
			paint.FillShape(gtx.Ops, col, clip.Stroke{Path: theme.RingPath(gtx.Ops, ctr, r), Width: sw}.Op())
		} else {
			a0 := float32(-math.Pi / 2)
			var sweep float32
			if frac < 0 {
				const period = 1200 // ms
				t := float64(gtx.Now.UnixMilli()%period) / period
				a0 = float32(t*2*math.Pi - math.Pi/2)
				sweep = float32(0.65 * math.Pi)
				gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(33 * time.Millisecond)})
			} else if frac > 0 {
				sweep = max(float32(0.15), float32(2*math.Pi)*frac)
			}
			if sweep > 0 {
				var ap clip.Path
				ap.Begin(gtx.Ops)
				ap.MoveTo(f32.Pt(ctr.X+r*float32(math.Cos(float64(a0))), ctr.Y+r*float32(math.Sin(float64(a0)))))
				ap.ArcTo(ctr, ctr, sweep)
				paint.FillShape(gtx.Ops, col, clip.Stroke{Path: ap.End(), Width: sw}.Op())
			}
		}
	} else {
		paint.FillShape(gtx.Ops, col, clip.Stroke{Path: theme.RingPath(gtx.Ops, ctr, r), Width: sw}.Op())
	}

	// Centered downward arrow inside the circle.
	pt := func(x, y float32) f32.Point { return f32.Pt(x*sc, y*sc) }
	aw := 1.6 * sc
	var stem clip.Path
	stem.Begin(gtx.Ops)
	stem.MoveTo(pt(10, 5.75))
	stem.LineTo(pt(10, 13.4))
	paint.FillShape(gtx.Ops, col, clip.Stroke{Path: stem.End(), Width: aw}.Op())

	var head clip.Path
	head.Begin(gtx.Ops)
	head.MoveTo(pt(6.75, 10.45))
	head.LineTo(pt(10, 13.7))
	head.LineTo(pt(13.25, 10.45))
	paint.FillShape(gtx.Ops, col, clip.Stroke{Path: head.End(), Width: aw}.Op())

	return layout.Dimensions{Size: image.Pt(d, d)}
}

// updatePopoverGrace is how long the update popover outlives the pointer,
// so a diagonal move from the button to the card doesn't close it.
const updatePopoverGrace = 120 * time.Millisecond

// updatePopover is the update button's hover popover: open while the
// pointer is on the button, the card, or the gap between them.
type updatePopover struct {
	open         bool
	left         time.Time // when the pointer left; zero while it's on
	card, bridge gesture.Hover
	list         widget.List // the release notes
}

// update reports whether the popover shows this frame.
func (p *updatePopover) update(gtx layout.Context, onButton bool) bool {
	// read both every frame, so neither drops an event
	onCard := p.card.Update(gtx.Source)
	onBridge := p.bridge.Update(gtx.Source)
	switch {
	case onButton || p.open && (onCard || onBridge || p.list.Scrollbar.Dragging()):
		p.open, p.left = true, time.Time{}
	case !p.open:
	default:
		if p.left.IsZero() {
			p.left = gtx.Now
		}
		if end := p.left.Add(updatePopoverGrace); gtx.Now.Before(end) {
			gtx.Execute(op.InvalidateCmd{At: end})
		} else {
			*p = updatePopover{} // reopens at the top of the notes
		}
	}
	return p.open
}

// layoutUpdatePopover draws the card under the update button at btn, over
// everything: the status, then the release notes, scrolling past 360dp.
func (a *App) layoutUpdatePopover(gtx layout.Context, btn image.Rectangle, navH int, title, sub string) {
	pop := &a.update.pop
	m := op.Record(gtx.Ops)
	padX, padY := gtx.Dp(14), gtx.Dp(10)
	tw := max(a.th.Measure(gtx, 13, theme.Bold, title), a.th.Measure(gtx, 12, theme.Regular, sub))
	noteItems := parseUpdateNotes(a.update.info.Notes)
	if len(noteItems) > 0 {
		tw = max(tw, gtx.Dp(380))
	}
	cw := tw + padX*2
	lh1, lh2 := gtx.Sp(13)+gtx.Dp(5), gtx.Sp(12)+gtx.Dp(4)
	headerH := padY + lh1 + gtx.Dp(2) + lh2
	cx := max(gtx.Dp(8), btn.Max.X-cw)
	cy := navH + gtx.Dp(4)

	notesH, total := 0, 0
	var notes []updNoteRow
	var notesCall op.CallOp
	if len(noteItems) > 0 {
		notes = a.layoutUpdateNotes(gtx, tw, noteItems)
		for _, n := range notes {
			total += n.h
		}
		// shorter in a window too small for the full card
		room := gtx.Constraints.Max.Y - cy - headerH - gtx.Dp(12) - padY - gtx.Dp(8)
		maxH := max(min(gtx.Dp(360), room), gtx.Dp(60))
		l := &pop.list
		l.Axis = layout.Vertical
		if d := l.Scrollbar.ScrollDistance(); d != 0 { // the thumb, dragged
			l.Position.Offset += int(math.Round(float64(d * float32(total))))
			l.Position.BeforeEnd = true
		}
		nr := op.Record(gtx.Ops)
		ng := gtx
		ng.Constraints = layout.Constraints{Max: image.Pt(tw, maxH)}
		d := l.List.Layout(ng, len(notes), func(gtx layout.Context, i int) layout.Dimensions {
			notes[i].call.Add(gtx.Ops)
			return layout.Dimensions{Size: image.Pt(tw, notes[i].h)}
		})
		notesCall = nr.Stop()
		notesH = d.Size.Y
	}
	ch := headerH + padY
	if notesH > 0 {
		ch += gtx.Dp(12) + notesH
	}
	crect := image.Rect(cx, cy, cx+cw, cy+ch)
	cr := gtx.Dp(8)

	// the gap under the button keeps the popover open and blocks nothing
	func() {
		defer pointer.PassOp{}.Push(gtx.Ops).Pop()
		slop := gtx.Dp(8)
		defer clip.Rect(image.Rect(btn.Min.X-slop, btn.Max.Y, btn.Max.X+slop, cy)).Push(gtx.Ops).Pop()
		pop.bridge.Add(gtx.Ops)
	}()
	border := crect.Inset(-gtx.Dp(1))
	paint.FillShape(gtx.Ops, color.NRGBA{R: 0x38, G: 0x3a, B: 0x40, A: 0xff}, clip.UniformRRect(border, cr+gtx.Dp(1)).Op(gtx.Ops))
	paint.FillShape(gtx.Ops, color.NRGBA{R: 0x1a, G: 0x1d, B: 0x21, A: 0xff}, clip.UniformRRect(crect, cr).Op(gtx.Ops))
	// the card takes the pointer: nothing under it hovers, clicks or
	// scrolls, and the notes list inside it gets the wheel
	area := clip.Rect(border).Push(gtx.Ops)
	pop.card.Add(gtx.Ops)
	at(gtx, image.Pt(cx+padX, cy+padY), image.Pt(tw, lh1), func(gtx layout.Context) layout.Dimensions {
		return a.th.Label(gtx, 13, theme.Bold, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}, title)
	})
	at(gtx, image.Pt(cx+padX, cy+padY+lh1+gtx.Dp(2)), image.Pt(tw, lh2), func(gtx layout.Context) layout.Dimensions {
		return a.th.Label(gtx, 12, theme.Regular, color.NRGBA{R: 0xab, G: 0xab, B: 0xad, A: 0xff}, sub)
	})
	if notesH > 0 {
		dy := cy + headerH + gtx.Dp(6)
		paint.FillShape(gtx.Ops, color.NRGBA{R: 0x38, G: 0x3a, B: 0x40, A: 0xff}, clip.Rect{Min: image.Pt(cx+padX, dy), Max: image.Pt(cx+cw-padX, dy+max(1, gtx.Dp(1)))}.Op())
		top := cy + headerH + gtx.Dp(12)
		st := op.Offset(image.Pt(cx+padX, top)).Push(gtx.Ops)
		notesCall.Add(gtx.Ops)
		st.Pop()
		if total > notesH {
			first := min(pop.list.Position.First, len(notes))
			scrolled := pop.list.Position.Offset
			for _, n := range notes[:first] {
				scrolled += n.h
			}
			// in the card's right padding
			sw := gtx.Dp(6)
			sx := cx + cw - sw - gtx.Dp(3)
			layoutUpdateScrollbar(gtx, &pop.list, image.Rect(sx, top, sx+sw, top+notesH), scrolled, total)
		}
	}
	area.Pop()
	op.Defer(gtx.Ops, m.Stop())
}

// layoutUpdateScrollbar draws the notes' thumb in track: view px of total,
// scrolled px down.
func layoutUpdateScrollbar(gtx layout.Context, l *widget.List, track image.Rectangle, scrolled, total int) {
	view := track.Dy()
	start := min(max(float32(scrolled)/float32(total), 0), 1)
	end := min(float32(scrolled+view)/float32(total), 1)
	l.Scrollbar.Update(gtx, layout.Vertical, start, end)
	th := min(max(view*view/total, gtx.Dp(24)), view)
	y0 := track.Min.Y + (view-th)*min(max(scrolled, 0), total-view)/(total-view)
	thumb := image.Rect(track.Min.X, y0, track.Max.X, y0+th)
	func() {
		defer clip.Rect(track).Push(gtx.Ops).Pop()
		l.Scrollbar.AddTrack(gtx.Ops)
	}()
	func() {
		defer clip.Rect(thumb).Push(gtx.Ops).Pop()
		l.Scrollbar.AddIndicator(gtx.Ops)
		l.Scrollbar.AddDrag(gtx.Ops)
	}()
	col := color.NRGBA{R: 0x45, G: 0x48, B: 0x4f, A: 0xff}
	if l.Scrollbar.IndicatorHovered() || l.Scrollbar.Dragging() {
		col = color.NRGBA{R: 0x6b, G: 0x6f, B: 0x76, A: 0xff}
	}
	paint.FillShape(gtx.Ops, col, clip.UniformRRect(thumb, thumb.Dx()/2).Op(gtx.Ops))
}

// navRightContent is the width of the nav's right container: the help
// button and any a plugin put before it, as drawn last frame; the help
// button alone before the first.
func (a *App) navRightContent(gtx layout.Context) int {
	if a.navRightW > 0 {
		return a.navRightW - 1
	}
	return gtx.Dp(26)
}

// topNavSearch is the search box's x and width (px), and whether the
// left container grows. Slack's middle container is flex 2 1 0 (min 40px,
// max 1000px) beside a right container of flex 1 0 auto (its buttons, its
// 4px right margin, and on Windows the 138px windows controls, wco px): ⅔
// of what's left after the nav's 4px right padding, the left container and
// the right container's own width. In a 1200px window with the box at 340
// that is 550px beside the help button alone, and 528px with Taut's What's
// new button 8px before it. The left container (flex none,
// flexBasis leftContainerWidth: topNavLeftEnd) follows
// .p-ia4_top_nav__native_ui_spacer, except in a window narrower than
// 668px (668 + 138/zoom with the windows controls: TopNav's
// leftContainerInlineStyle) or wider than 2000px, where it grows too
// (flex 1 0 0, never under its min-content of 104px: the history
// buttons' 92, margin_right_25's 4 and the :after's 8).
func (a *App) topNavSearch(gtx layout.Context, width, wco int) (x, w int, grown bool) {
	right := gtx.Dp(4) + a.navRightContent(gtx) + wco
	css := float32(width) / gtx.Metric.PxPerDp
	narrowAt := float32(wcoNarrowW)
	if wco > 0 {
		narrowAt += wcoReserveW / a.zoomFactor()
	}
	if css < narrowAt || css > wcoWideW {
		spacer := a.topNavSpacer(gtx)
		free := max(width-gtx.Dp(4)-spacer-right, 0)
		left, mid := free/4, free/2 // grow 1 : 2 : 1
		if mid > gtx.Dp(1000) {
			mid = gtx.Dp(1000)
			left = (free - mid) / 2
		}
		if minLeft := gtx.Dp(104); left < minLeft { // the history buttons
			left = minLeft
			mid = min((free-left)*2/3, gtx.Dp(1000))
		}
		return spacer + left, max(mid, gtx.Dp(200)), true
	}
	x = a.topNavLeftEnd(gtx, width)
	w = min((width-gtx.Dp(4)-x-right)*2/3, gtx.Dp(1000))
	return x, max(w, gtx.Dp(200)), false
}

// topNavSpacer is .p-ia4_top_nav__native_ui_spacer's width (px): 2 ×
// 12px + 52px / zoom, on every platform (the macOS traffic lights sit in
// it; Windows and Linux put the app menu button there).
func (a *App) topNavSpacer(gtx layout.Context) int {
	return gtx.Dp(wcoNativeUIPad) + int(math.Round(float64(wcoNativeUIW*a.wcoScale(gtx))))
}

// topNavLeftEnd is where the top nav's left container ends (px), in a
// window between the narrow and wide breakpoints: the native UI spacer,
// then the container's flex basis, useCalculateMainWindowClientLayout's
// topNavLeftContainer.width = ef + eb + ex - 76 (boot-render 3/9m): the
// workspace switcher (none in Clack), the tab rail, and ex, the
// sidebar's automatic width, clamp(.24 × (max(window, minWindowWidth) -
// switcher - rail - 4), 180, 450). It reads neither the sidebar's
// collapsed state nor its dragged width, so hiding the sidebar
// (Cmd+Shift+D) or dragging it leaves the history buttons and the search
// where they are; at zoom 1 it is the default sidebar's edge. The -76 is
// the spacer at zoom 1, not rescaled: zoom moves the nav by 52/zoom - 52.
func (a *App) topNavLeftEnd(gtx layout.Context, width int) int {
	css := float32(width) / gtx.Metric.PxPerDp
	minW := float32(theme.RailW) + 320 + splitMinW + sbRightPad // minWindowWidth: rail + 320 + 300 (+ 300 with the split view) + 4
	if a.splitOpen() {
		minW += splitMinW
	}
	ex := clampF(sbWidthFrac*(max(css, minW)-theme.RailW-sbRightPad), sbWidthMin, sbWidthMax)
	return a.topNavSpacer(gtx) + gtx.Dp(unit.Dp(float32(theme.RailW)+ex-(wcoNativeUIPad+wcoNativeUIW)))
}

// ---- tab rail (70px) ----

type railTab struct {
	key, label, icon, sub string
	id                    string // Slack's tab id (core.Tab*)
}

// railKey maps Slack's tab ids to Clack's rail keys (routes).
func railKey(id string) string {
	switch id {
	case core.TabActivity, core.TabActivityInbox, core.TabActivityProto:
		return "activity"
	case core.TabFiles:
		return "files"
	}
	return id // home, dms, later, platform, browse
}

// railTabFor is a tab's label and icon (q0zJ icons, mBDz labels).
func (a *App) railTabFor(id string) railTab {
	t := a.model().Rail.Tabs[id]
	rt := railTab{key: railKey(id), id: id, label: t.Label, sub: t.Subtitle}
	switch id {
	case core.TabHome:
		rt.icon = "home"
	case core.TabDMs:
		rt.icon = "dms"
	case core.TabActivity, core.TabActivityInbox, core.TabActivityProto:
		rt.icon = "activity"
	case core.TabFiles:
		rt.icon = "files"
	case core.TabLater:
		rt.icon = "bookmark"
		if t.Label == "To-dos" {
			rt.icon = "todos"
		}
	case core.TabPlatform, core.TabAgents:
		rt.icon = "agents"
	case core.TabBrowse:
		rt.icon = "more"
	}
	if rt.label == "" { // before the first snapshot
		rt.label = map[string]string{core.TabHome: "Home", core.TabDMs: "DMs", core.TabActivity: "Activity",
			core.TabActivityInbox: "Activity", core.TabFiles: "Files", core.TabLater: "Later",
			core.TabPlatform: "Tools", core.TabBrowse: "More"}[id]
	}
	rt.label = railNS.T(rt.label)
	return rt
}

// railNS: the rail's tab names are the client's ("Home", "DMs",
// "Activity", "Files"), More and Later the view's.
var railNS = i18n.NewChain("client", "view", "saved_for_later")

// railTall is useTabRailOrganizer's (4v2a) per-locale table of the tabs
// whose label wraps onto two lines: each costs 80 of the rail's budget
// instead of 68.
var railTall = map[string][]string{
	"de-DE": {core.TabPlatform},
	"es-ES": {core.TabDMs, core.TabPlatform},
	"es-LA": {core.TabDMs, core.TabPlatform},
	"fr-FR": {core.TabDMs, core.TabPlatform},
	"it-IT": {core.TabPlatform},
	"pt-BR": {core.TabPlatform},
	"ja-JP": {core.TabActivity, core.TabActivityInbox},
	"zh-CN": {core.TabLater},
}

// railTabH is a tab's height (dp) with n label lines: 8px padding, the
// 36px tile, a 4px gap, the 12px lines and 8px padding
// (.p-tab_rail__button .c-tabs__tab_content).
func railTabH(n int) int { return 56 + 12*max(n, 1) }

// railLabelLines is a tab's label as Slack's rail wraps it: the tab
// content is 52px of 11px bold text with white-space normal
// (.p-tab_rail__button .c-tabs__tab_content), so a label breaks at its
// spaces and between CJK characters (i18n.LineChunks): "Mensajes
// directos" (es-ES DMs) and アクティビティ (ja-JP Activity) take two lines.
// Agents & tools is balanced (.p-tab_rail__button__label--agents-tools:
// text-wrap balance). The label is hyphens:auto too, which Blink applies
// only with a hyphenation dictionary for the locale; Clack has none, so a
// word wider than the tab keeps its line and overflows (layoutRail). Only
// en-US and en-GB's Agents & tools label ellipsizes
// (.p-tab_rail__button__label--en), and its words fit.
func (a *App) railLabelLines(gtx layout.Context, t railTab) []string {
	w := gtx.Dp(52)
	lines := a.railWrap(gtx, t.label, w)
	if t.id == core.TabPlatform && len(lines) > 1 {
		lo, hi := 1, w // the narrowest width that keeps the line count
		for lo < hi {
			if mid := (lo + hi) / 2; len(a.railWrap(gtx, t.label, mid)) <= len(lines) {
				hi = mid
			} else {
				lo = mid + 1
			}
		}
		lines = a.railWrap(gtx, t.label, hi)
	}
	return lines
}

// railWrap breaks label into lines of at most w px, as many chunks to a
// line as fit (a chunk wider than w gets a line of its own).
func (a *App) railWrap(gtx layout.Context, label string, w int) []string {
	var lines []string
	cur := ""
	for _, word := range strings.Fields(label) {
		for i, c := range i18n.LineChunks(word) {
			next := cur + c
			if i == 0 && cur != "" {
				next = cur + " " + c
			}
			if cur != "" && a.th.Measure(gtx, 11, theme.Bold, next) > w {
				lines = append(lines, cur)
				next = c
			}
			cur = next
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

// railFit runs Slack's tab rail organizer for the space between the first
// tab and the control strip (px), returning the rail and More's tabs.
func (a *App) railFit(gtx layout.Context, space int) (show, overflow []string) {
	r := a.model().Rail
	if len(r.Rail) == 0 { // no snapshot yet: Slack's defaults
		r.Rail = []string{core.TabHome, core.TabDMs, core.TabActivityInbox}
		r.Available = r.Rail
	}
	h := func(id string) int {
		b := core.RailTabHeight(r.Compact)
		if !r.Compact && slices.Contains(railTall[i18n.Locale()], id) {
			b = 80
		}
		if n := len(a.railLabelLines(gtx, a.railTabFor(id))); n > 1 {
			// the lines Clack draws (Slack's table keeps 68 for en-US's
			// two-line Agents & tools; Clack budgets what it draws)
			b = max(b, railTabH(n))
		}
		return b
	}
	return core.OrganizeRail(r, int(float32(space)/gtx.Metric.PxPerDp), h)
}

func (a *App) layoutRail(gtx layout.Context, top, height int) {
	c := &a.th.C
	defer insRail.Inspect(0).EndAt(gtx, image.Rect(0, top, gtx.Dp(theme.RailW), top+height)) // the inspect tool's .p-tab_rail
	// workspace icon 36×36 at (17, top+8), radius 8.
	ws := gtx.Dp(36)
	x0 := gtx.Dp(17)
	teamOrg := image.Pt(x0, top+gtx.Dp(8))
	teamRect := image.Rectangle{Min: teamOrg, Max: teamOrg.Add(image.Pt(ws, ws))}
	a.ws.railRect = teamRect
	teamBtn := a.clicks.get("rail.team")
	if teamBtn.Hovered() || a.workspaceSwitcherOpen() {
		pad := gtx.Dp(3)
		ring := image.Rectangle{Min: teamRect.Min.Sub(image.Pt(pad, pad)), Max: teamRect.Max.Add(image.Pt(pad, pad))}
		a.chrome(gtx, image.Point{}, ring, gtx.Dp(10), c.ChromeActive)
	}
	at(gtx, teamOrg, image.Pt(ws, ws), func(gtx layout.Context) layout.Dimensions {
		return clickArea(gtx, teamBtn, nil, func(gtx layout.Context) layout.Dimensions {
			return a.teamIcon(gtx, ws)
		})
	})
	if bgMentions, bgUnread := a.backgroundUnreadTotals(a.currentWorkspaceID()); bgMentions > 0 {
		bw := a.railCountWidth(gtx, bgMentions)
		bh := gtx.Dp(16)
		bx := min(gtx.Dp(theme.RailW)-bw-gtx.Dp(2), teamRect.Max.X-bw/2)
		by := max(top+gtx.Dp(2), teamRect.Min.Y-bh/3)
		at(gtx, image.Pt(bx, by), image.Pt(bw, bh), func(gtx layout.Context) layout.Dimensions {
			return a.railCount(gtx, bgMentions)
		})
	} else if bgUnread {
		dot := gtx.Dp(8)
		ring := gtx.Dp(12)
		cx := teamRect.Max.X - gtx.Dp(1)
		cy := teamRect.Min.Y + gtx.Dp(1)
		theme.Circle(gtx, image.Pt(cx, cy), ring, c.ChromeB)
		theme.Circle(gtx, image.Pt(cx, cy), dot, c.ChromeText)
	}
	if clicked(teamBtn) {
		if a.canOpenWorkspaceSwitcher() {
			a.toggleWorkspaceSwitcher(teamRect)
		} else {
			a.Navigate("home")
		}
	}

	y := top + gtx.Dp(61)
	// the status tab over the avatar (rail_status.go) makes the user
	// button 24px taller as it comes in: the strip above it moves up
	te, tshow := a.railStatusFrame(gtx)
	lift := 0
	if tshow {
		lift = int(float64(gtx.Dp(24))*te + .5)
	}
	show, overflow := a.railFit(gtx, height-gtx.Dp(61)-gtx.Dp(164)-lift)
	a.railOverflow = overflow
	active := a.activeRail()
	for _, k := range overflow { // the active tab is under More: More is active (Zxh6)
		if railKey(k) == active {
			active = "browse"
		}
	}
	for _, id := range show {
		t := a.railTabFor(id)
		btn := a.clicks.get("rail." + t.key)
		lines := a.railLabelLines(gtx, t)
		th := gtx.Dp(unit.Dp(railTabH(len(lines))))
		org := image.Pt(gtx.Dp(9), y)
		if a.railRects != nil { // tests: each button's box, window px
			a.railRects[t.key] = image.Rectangle{Min: org, Max: org.Add(image.Pt(gtx.Dp(52), th))}
		}
		// More is a PeekTrigger: hovering opens its menu (rail_peek.go),
		// and it keeps the hover tile while the menu shows
		// (.p-peek_trigger--is-peek-visible)
		peek := false
		if t.key == "browse" {
			a.railMoreFrame(gtx, image.Rectangle{Min: org, Max: org.Add(image.Pt(gtx.Dp(52), th))}, btn.Hovered())
			peek = a.railPeekOpen()
		} else if a.hasTabPeek(t.key) { // a TabPeekTrigger (rail_tab_peek.go)
			a.tabPeekFrame(gtx, t.key, image.Rectangle{Min: org, Max: org.Add(image.Pt(gtx.Dp(52), th))}, btn.Hovered(), active == t.key)
			peek = a.tabPeekOpen(t.key)
		}
		// the inspect tool's button, its icon and its label (inside it in
		// Slack's DOM, drawn after it here)
		bm := insRailButtonFor(t.key).Inspect(insMod(active == t.key))
		at(gtx, org, image.Pt(gtx.Dp(52), th), func(gtx layout.Context) layout.Dimensions {
			return clickArea(gtx, btn, nil, func(gtx layout.Context) layout.Dimensions {
				sel := active == t.key
				tile := image.Rect(gtx.Dp(8), gtx.Dp(8), gtx.Dp(44), gtx.Dp(44))
				defer insRailIcon.Inspect(0).EndAt(gtx, tile)
				// .p-tab_rail__button__icon: hover, :active, --active and a
				// visible peek all fill it theme-surf-inv-pry
				if sel || btn.Hovered() || peek {
					a.chrome(gtx, org, tile, gtx.Dp(8), c.ChromeActive)
				}
				name := t.icon
				if sel && icons.Has(name+"-filled") {
					name += "-filled"
				}
				// .p-tab_rail__button:hover (and a visible peek) scales
				// __icon_inner to 1.15 about its centre: the 20px icon
				// draws at 23
				isz := unit.Dp(20)
				if btn.Hovered() || peek {
					isz = 23
				}
				io := (tile.Dx() - gtx.Dp(isz) + 1) / 2
				tileBg := a.chromeBase(org.Add(image.Pt(gtx.Dp(26), gtx.Dp(26))))
				if sel || btn.Hovered() || peek {
					tileBg = theme.Over(c.ChromeActive, tileBg)
				}
				at(gtx, tile.Min.Add(image.Pt(io, io)), image.Pt(gtx.Dp(isz), gtx.Dp(isz)), func(gtx layout.Context) layout.Dimensions {
					return icons.DrawOn(name, gtx, isz, c.ChromeText, tileBg)
				})
				// unread badge / dot on the tile's top-right corner. The
				// badge's right edge is fixed (.p-tab_rail__button .c-badge
				// {top:4px; right:2px}, absolute in the 52px tab), so 10
				// and 99+ grow left, inside the tab, not past its clip.
				if n, dot := a.railBadge(t.key); n > 0 {
					// .p-tab_rail__button .c-badge: top 4px, right 2px
					bw := a.railCountWidth(gtx, n)
					at(gtx, image.Pt(gtx.Dp(52)-gtx.Dp(2)-bw, gtx.Dp(4)), image.Pt(bw, gtx.Dp(16)), func(gtx layout.Context) layout.Dimensions {
						return a.railCount(gtx, n)
					})
				} else if dot {
					// .p-unread_dot: 6px, theme-base-imp; in the rail button
					// top 12px, right 12px (centre 37, 15 of the 52px box)
					theme.Circle(gtx, image.Pt(gtx.Dp(37), gtx.Dp(15)), gtx.Dp(6), c.RailBadge) // the rail's theme scope
				}
				return layout.Dimensions{Size: image.Pt(gtx.Dp(52), th)}
			})
		})
		// the label, 700 11px/12px under the tile, each line centered
		// (.p-tab_rail__tab_menu .c-tabs__tab: text-align center). A line
		// wider than the tab starts at its left edge and runs on to the
		// rail's (CSS start-aligns an overflowing line; .p-tab_rail is
		// overflow hidden), past the button's clip.
		lc := clip.Rect{Min: image.Pt(0, org.Y), Max: image.Pt(gtx.Dp(70), org.Y+th)}.Push(gtx.Ops)
		lm := insRailLabel.Inspect(0)
		for li, ln := range lines {
			lw := a.th.Measure(gtx, 11, theme.Bold, ln)
			lo := org.Add(image.Pt(max((gtx.Dp(52)-lw)/2, 0), gtx.Dp(48)+li*gtx.Dp(12)))
			at(gtx, lo, image.Pt(lw+2, gtx.Dp(14)), func(gtx layout.Context) layout.Dimensions {
				return a.th.Label(gtx, 11, theme.Bold, c.ChromeText, ln)
			})
		}
		lm.EndAt(gtx, image.Rect(org.X, org.Y+gtx.Dp(48), org.X+gtx.Dp(52), org.Y+th))
		lc.Pop()
		bm.EndAt(gtx, image.Rectangle{Min: org, Max: org.Add(image.Pt(gtx.Dp(52), th))})
		if clicked(btn) {
			if t.key == "browse" {
				a.railMoreClick() // forceOpenOnClick
			} else {
				a.railClick(t.key, org)
			}
		}
		y += th
	}
	a.tabPeekEndFrame()

	// control strip: + (new), Slack's focus mode button when the account
	// has it (SilentSidebarTrigger, focus_mode.go), avatar with presence.
	// .p-control_strip: 3×36px + 2×16px gap + 24px bottom padding = 164px.
	cs := gtx.Dp(36)
	by := top + height - gtx.Dp(164)
	if !a.focusModeOn() {
		by += gtx.Dp(52) // the strip keeps its bottom
	}
	newY := by - lift
	for _, k := range []string{"rail.new", "rail.focus"} {
		k := k
		if k == "rail.focus" {
			if a.focusModeOn() {
				a.focusButton(gtx, image.Pt(x0, by-lift), cs)
				by += gtx.Dp(52)
			}
			continue
		}
		org := image.Pt(x0, by-lift)
		at(gtx, org, image.Pt(cs, cs), func(gtx layout.Context) layout.Dimensions {
			return a.createButton(gtx, org, cs)
		})
		by += gtx.Dp(52)
	}
	if clicked(a.clicks.get("rail.new")) {
		org := image.Pt(x0, newY) // the + button (first in the strip)
		a.openCreateMenu(image.Rectangle{Min: org, Max: org.Add(image.Pt(cs, cs))})
		gtx.Execute(op.InvalidateCmd{}) // --active: the plus turns
	}
	if tshow { // under the avatar (.c-avatar is positioned and comes later)
		a.railStatusTabDraw(gtx, image.Pt(x0, by), cs, te)
	}
	// the user button: the tab's part above the avatar, then the avatar
	at(gtx, image.Pt(x0, by-lift), image.Pt(cs+gtx.Dp(8), cs+gtx.Dp(8)+lift), func(gtx layout.Context) layout.Dimensions {
		defer insRailMe.Inspect(0).End(gtx, image.Pt(cs, cs+lift))
		return clickArea(gtx, a.clicks.get("rail.me"), nil, func(gtx layout.Context) layout.Dimensions {
			defer op.Offset(image.Pt(0, lift)).Push(gtx.Ops).Pop()
			a.avatar(gtx, a.selfAvatar(), a.selfName(), cs, gtx.Dp(8))
			// presence ring: 20px circle at the bottom-right, chrome-colored ring.
			pc := image.Pt(cs-gtx.Dp(4), cs-gtx.Dp(4))
			theme.Circle(gtx, pc, gtx.Dp(14), c.ChromeB)
			// .p-control_strip .c-presence--active: theme-base-inv-hgl-2;
			// away is currentColor, .c-avatar__presence's
			// theme-content-inv-pry
			if a.selfActive() {
				theme.Circle(gtx, pc, gtx.Dp(10), c.Presence)
			} else {
				theme.Circle(gtx, pc, gtx.Dp(10), c.ChromeText)
				theme.Circle(gtx, pc, gtx.Dp(5), c.ChromeB)
			}
			return layout.Dimensions{Size: image.Pt(cs, cs+lift)}
		})
	})
	if clicked(a.clicks.get("rail.me")) {
		a.openSelfMenu(image.Pt(x0+cs, by))
	}
}

// chromeButton is an icon button on the chrome whose hover tile is
// composited in sRGB. org is the button's window position.
func (a *App) chromeButton(gtx layout.Context, org image.Point, c *widget.Clickable, name string, box, iconSz unit.Dp, col color.NRGBA, radius unit.Dp) layout.Dimensions {
	return a.chromeButtonHover(gtx, org, c, name, box, iconSz, col, radius, true)
}

// chromeButtonHover is chromeButton with its :hover tile (ChromeHover,
// theme-surf-inv-pry) and its :active one (ChromePressed,
// theme-surf-inv-sec) only when hoverable (.p-ia4_history_buttons__button
// [aria-disabled=false]).
func (a *App) chromeButtonHover(gtx layout.Context, org image.Point, c *widget.Clickable, name string, box, iconSz unit.Dp, col color.NRGBA, radius unit.Dp, hoverable bool) layout.Dimensions {
	return clickArea(gtx, c, func(gtx layout.Context, sz image.Point, hovered bool) {
		switch {
		case !hoverable:
		case c.Pressed():
			a.chrome(gtx, org, image.Rectangle{Max: sz}, gtx.Dp(radius), a.th.C.ChromePressed)
		case hovered:
			a.chrome(gtx, org, image.Rectangle{Max: sz}, gtx.Dp(radius), a.th.C.ChromeHover)
		}
	}, func(gtx layout.Context) layout.Dimensions {
		s := gtx.Dp(box)
		is := gtx.Dp(iconSz)
		off := (s - is) / 2
		bg := a.chromeBase(org.Add(image.Pt(s/2, s/2)))
		switch {
		case !hoverable:
		case c.Pressed():
			bg = theme.Over(a.th.C.ChromePressed, bg)
		case c.Hovered():
			bg = theme.Over(a.th.C.ChromeHover, bg)
		}
		t := op.Offset(image.Pt(off, off)).Push(gtx.Ops)
		icons.DrawOn(name, gtx, iconSz, col, bg)
		t.Pop()
		return layout.Dimensions{Size: image.Pt(s, s)}
	})
}

// railCount draws a rail tab's count: Slack's Badge (client-boot, Ex) as
// useGetMentions renders it on the rail, <span class="c-badge c-badge--circle
// c-badge--themed">, maxCount 99 ("99+", c-badge--max). .c-badge--circle is
// 16px tall, 10px bold text (line-height 1) with 5px side padding,
// --max 7px; .c-badge--themed fills it theme-base-imp under
// theme-content-imp. Nothing rings it: no border, outline or shadow (the
// 2px rail-coloured ring Clack drew read as a border over the hover and
// selected tiles). The caller places it (.p-tab_rail__button .c-badge:
// top 4px, right 2px of the 52px button).
func (a *App) railCount(gtx layout.Context, n int) layout.Dimensions {
	c := &a.th.C
	txt, pad := itoa(n), gtx.Dp(5)
	if n > 99 {
		txt, pad = "99+", gtx.Dp(7)
	}
	h := gtx.Dp(16)
	tw := a.th.Measure(gtx, 10, theme.Bold, txt)
	w := tw + 2*pad
	theme.RRect(gtx, image.Rect(0, 0, w, h), h/2, c.RailBadge) // the rail's theme scope
	at(gtx, image.Pt(pad, 0), image.Pt(tw+2, h), func(gtx layout.Context) layout.Dimensions {
		return vcenter(gtx, h, func(gtx layout.Context) layout.Dimensions {
			return a.th.Label(gtx, 10, theme.Bold, c.RailBadgeText, txt)
		})
	})
	return layout.Dimensions{Size: image.Pt(w, h)}
}

// railCountWidth is railCount's width for n (px).
func (a *App) railCountWidth(gtx layout.Context, n int) int {
	txt, pad := itoa(n), gtx.Dp(5)
	if n > 99 {
		txt, pad = "99+", gtx.Dp(7)
	}
	return a.th.Measure(gtx, 10, theme.Bold, txt) + 2*pad
}

// teamIcon draws the workspace icon (image, or initials on aubergine).
func (a *App) teamIcon(gtx layout.Context, s int) layout.Dimensions {
	r := s * 2 / 9
	if url := a.teamIconURL(); url != "" {
		if img, ok := a.images.Get(url, s*2); ok {
			a.teamIconShown = url
			return theme.Image(gtx, img, image.Pt(s, s), r)
		}
		// a rotated icon (team_icon_change) loads under a new URL: keep the
		// previous one until it is ready
		if prev := a.teamIconShown; prev != "" && prev != url {
			if img, ok := a.images.Get(prev, s*2); ok {
				return theme.Image(gtx, img, image.Pt(s, s), r)
			}
		}
	}
	theme.RRect(gtx, image.Rect(0, 0, s, s), r, theme.WithAlpha(a.th.C.ChromeText, 0x33))
	ini := teamInitials(a.teamName())
	tw := a.th.Measure(gtx, 20, theme.Black, ini)
	at(gtx, image.Pt((s-tw)/2, 0), image.Pt(s, s), func(gtx layout.Context) layout.Dimensions {
		return vcenter(gtx, s, func(gtx layout.Context) layout.Dimensions {
			return a.th.Label(gtx, 20, theme.Black, a.th.C.ChromeText, ini)
		})
	})
	return layout.Dimensions{Size: image.Pt(s, s)}
}

// avatar draws a user image (or a colored initial tile while loading).
func (a *App) avatar(gtx layout.Context, url, name string, s, radius int) layout.Dimensions {
	if url != "" {
		// a member's larger picture past 72 device pixels (core.AvatarAt),
		// the one asked for while it loads
		if c := a.Core(); c != nil {
			if big := c.AvatarAt(url, s); big != url {
				if img, ok := a.images.Get(big, s*2); ok {
					return theme.Image(gtx, img, image.Pt(s, s), radius)
				}
			}
		}
		if img, ok := a.images.Get(url, s*2); ok {
			return theme.Image(gtx, img, image.Pt(s, s), radius)
		}
	}
	theme.RRect(gtx, image.Rect(0, 0, s, s), radius, a.th.C.Skeleton)
	return layout.Dimensions{Size: image.Pt(s, s)}
}

// teamInitials is mAu1.getTeamInitials(name, {limit: 2}): the first letter
// of each word (split on spaces, "|" and "-"), uppercased.
func teamInitials(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r == ' ' || r == '-' || r == '|' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	var out []rune
	for _, w := range strings.FieldsFunc(b.String(), func(r rune) bool { return r == ' ' || r == '|' || r == '-' }) {
		if len(out) == 2 {
			break
		}
		out = append(out, []rune(w)[0])
	}
	if len(out) == 0 {
		rs := []rune(name)
		if len(rs) > 2 {
			rs = rs[:2]
		}
		return string(rs)
	}
	return strings.ToUpper(string(out))
}

// railCountText is the tabs' Badge text (InjD useGetMentions: S1+c Ex
// with maxCount 99): the count, or "99+" past it.
func railCountText(n int) string {
	if n > 99 {
		return "99+"
	}
	return itoa(n)
}

type updNoteKind uint8

const (
	updNoteH1 updNoteKind = iota // ## Heading
	updNoteH2                    // ### Subheading
	updNoteBullet
	updNotePara
)

type updNoteItem struct {
	kind updNoteKind
	lead string // bold lead-in from **...** on a bullet
	text string
}

// parseUpdateNotes turns a GitHub release markdown body into structured items
// with headings, bold bullet lead-ins, and body text for the update hover card.
func parseUpdateNotes(raw string) []updNoteItem {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if raw == "" {
		return nil
	}
	cleanInline := func(s string) string {
		s = strings.ReplaceAll(s, "**", "")
		s = strings.ReplaceAll(s, "`", "")
		return strings.TrimSpace(s)
	}
	var out []updNoteItem
	for _, ln := range strings.Split(raw, "\n") {
		s := strings.TrimSpace(ln)
		if s == "" {
			continue
		}
		if strings.HasPrefix(s, "###") {
			if t := cleanInline(strings.TrimLeft(s, "#")); t != "" {
				out = append(out, updNoteItem{kind: updNoteH2, text: t})
			}
			continue
		}
		if strings.HasPrefix(s, "#") {
			if t := cleanInline(strings.TrimLeft(s, "#")); t != "" {
				out = append(out, updNoteItem{kind: updNoteH1, text: t})
			}
			continue
		}
		if strings.HasPrefix(s, "- ") || strings.HasPrefix(s, "* ") {
			body := strings.TrimSpace(s[2:])
			var lead string
			if strings.HasPrefix(body, "**") {
				if end := strings.Index(body[2:], "**"); end > 0 {
					lead = strings.TrimRight(cleanInline(body[2:2+end]), ":.")
					body = strings.TrimSpace(strings.TrimLeft(body[2+end+2:], ":.–—- "))
				}
			}
			out = append(out, updNoteItem{kind: updNoteBullet, lead: lead, text: cleanInline(body)})
			continue
		}
		out = append(out, updNoteItem{kind: updNotePara, text: cleanInline(s)})
	}
	return out
}

// updNoteRow is one laid-out release note: its drawing and height, the gap
// above it included.
type updNoteRow struct {
	call op.CallOp
	h    int
}

// layoutUpdateNotes records each release note at width w, in full.
func (a *App) layoutUpdateNotes(gtx layout.Context, w int, items []updNoteItem) []updNoteRow {
	colH1 := color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	colH2 := color.NRGBA{R: 0x8e, G: 0x92, B: 0x99, A: 0xff}
	colLead := color.NRGBA{R: 0xf2, G: 0xf3, B: 0xf5, A: 0xff}
	colBody := color.NRGBA{R: 0xb5, G: 0xb7, B: 0xbc, A: 0xff}
	indent := gtx.Dp(12)
	const tall = 1 << 20

	rows := make([]updNoteRow, 0, len(items))
	for i, it := range items {
		gap := 0
		switch it.kind {
		case updNoteH1:
			if i > 0 {
				gap = gtx.Dp(10)
			}
		case updNoteH2:
			if i > 0 {
				gap = gtx.Dp(7)
			}
		case updNoteBullet, updNotePara:
			if i > 0 {
				gap = gtx.Dp(5)
			}
		}

		itemH := 0
		mr := op.Record(gtx.Ops)
		top := op.Offset(image.Pt(0, gap)).Push(gtx.Ops)
		switch it.kind {
		case updNoteH1:
			ng := gtx
			ng.Constraints = layout.Constraints{Max: image.Pt(w, tall)}
			d := a.th.Layout(ng, theme.TextStyle{Size: 12, Weight: theme.Bold, LineHeight: 16, Color: colH1}, it.text)
			itemH = d.Size.Y
		case updNoteH2:
			ng := gtx
			ng.Constraints = layout.Constraints{Max: image.Pt(w, tall)}
			d := a.th.Layout(ng, theme.TextStyle{Size: 11, Weight: theme.Bold, LineHeight: 15, Color: colH2}, it.text)
			itemH = d.Size.Y
		case updNoteBullet:
			bg := gtx
			bg.Constraints = layout.Constraints{Max: image.Pt(indent, gtx.Dp(20))}
			a.th.Layout(bg, theme.TextStyle{Size: 12, LineHeight: 16, Color: colH2}, "•")
			bw := max(w-indent, gtx.Dp(60))
			by := 0
			if it.lead != "" {
				lg := gtx
				lg.Constraints = layout.Constraints{Max: image.Pt(bw, tall)}
				st := op.Offset(image.Pt(indent, by)).Push(gtx.Ops)
				d := a.th.Layout(lg, theme.TextStyle{Size: 12, Weight: theme.Bold, LineHeight: 16, Color: colLead}, it.lead)
				st.Pop()
				by += d.Size.Y + gtx.Dp(1)
			}
			if it.text != "" {
				tg := gtx
				tg.Constraints = layout.Constraints{Max: image.Pt(bw, tall)}
				st := op.Offset(image.Pt(indent, by)).Push(gtx.Ops)
				d := a.th.Layout(tg, theme.TextStyle{Size: 12, LineHeight: 16, Color: colBody}, it.text)
				st.Pop()
				by += d.Size.Y
			}
			itemH = by
		case updNotePara:
			ng := gtx
			ng.Constraints = layout.Constraints{Max: image.Pt(w, tall)}
			d := a.th.Layout(ng, theme.TextStyle{Size: 12, LineHeight: 16, Color: colBody}, it.text)
			itemH = d.Size.Y
		}
		top.Pop()
		rows = append(rows, updNoteRow{call: mr.Stop(), h: gap + itemH})
	}
	return rows
}
