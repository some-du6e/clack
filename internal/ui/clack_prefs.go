package ui

import (
	"image"
	"time"

	"gioui.org/layout"

	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Preferences > Clack: Clack's own settings (updates, Replay
// introduction), out of Slack's Advanced page. The tab heads Clack's own
// tabs below the divider after Slack's tabs[] (Advanced stays last
// there), drawn with the same nav item (Slack's c-tabs__tab, a 15px
// Slack svgIcon at 9,7); Plugins and Themes follow it (Karim
// 2026-11-13: "clack should go down there with the custom" tabs).

const clackTabID = "clack"

// clackNav is the Clack tab's nav entry (extraNav puts it first, under
// the divider), drawn with Clack's own mark in the nav's icon colour
// (icons/clack.go's clack-logo, Karim 2026-11-15), not Slack's info.
var clackNav = navExtra{id: clackTabID, label: AppName, icon: "clack-logo"}

const clackRepo = "https://github.com/some-du6e/clack"

// clackPage is the Clack tab, in the cards Plugins and Themes have and as
// wide (515, so nothing moves between the tabs): what Clack is, updates
// with Replay introduction, and the Blood card (blood_engine_card.go).
// Live updates have no switch: they're always on, as in Slack
// (realtime.go). Troubleshooting (logs, Copy Diagnostics, freeze reports)
// is Help > Troubleshooting (appmenu.go).
func (p *prefsModal) clackPage(f *prefsForm) {
	f.w -= f.gtx.Dp(8)
	p.clackCard(f, "About "+AppName, p.aboutRow)
	update := func(f *prefsForm) cardRowFn { return p.updateRow(f, p.a.updateStatusAt(time.Now())) }
	if p.a.opts.CheckUpdate == nil { // dev builds: no checks, nothing to show
		p.clackCard(f, "Updates & setup", p.replayIntroRow)
	} else {
		p.clackCard(f, "Updates & setup", update, p.replayIntroRow)
	}
	p.bloodSection(f)
}

// clackCard is one of the page's cards.
func (p *prefsModal) clackCard(f *prefsForm, title string, rowsOf ...func(f *prefsForm) cardRowFn) {
	title = pt(title)
	f.record("legend", "", title, false, true)
	rows := make([]cardRowFn, len(rowsOf))
	for i, r := range rowsOf {
		rows[i] = r(f)
	}
	fl := &flow{gtx: f.gtx, w: f.w, y: f.y}
	p.cardParts().card(fl, title, "", nil, rows)
	f.y = fl.y
}

// cardParts draws cards for the pages that aren't a slickPage.
func (p *prefsModal) cardParts() *slickPage {
	if p.parts == nil {
		p.parts = newSlickPage(p.a)
	}
	return p.parts
}

// smallButton is a card's 28px button, recorded for tests; it reports a
// click.
func (p *prefsModal) smallButton(gtx layout.Context, key, label string, kind popups.BtnKind) (layout.Dimensions, bool) {
	b := p.btn(key)
	hit := b.Clicked(gtx) // popups.Button lays the clickable out: read it first
	return popups.Button(gtx, p.a.th, b, kind, popups.BtnSmall, label, "", 0), hit && kind != popups.BtnDisabled
}

func (p *prefsModal) aboutRow(f *prefsForm) cardRowFn {
	name := AppName + " " + versionOr()
	what := pt("A fast Slack client for the desktop, written in Go with a native, GPU-rendered window.")
	repo, issue := pt("GitHub"), pt("Open an issue")
	f.record("text", "about", name, false, true)
	f.record("text", "about", what, false, true)
	f.record("button", "about_repo", repo, false, true)
	f.record("button", "about_issue", issue, false, true)
	link := func(key, label, url string) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			d, hit := p.smallButton(gtx, key, label, popups.BtnOutline)
			if hit {
				prefsOpenURL(url)
			}
			return d
		}
	}
	return func(gtx layout.Context, w int) layout.Dimensions {
		return p.cardParts().field(gtx, w, name, what, "", false, func(gtx layout.Context, _ int) layout.Dimensions {
			return inRow(gtx, 8, link("about_repo", repo, clackRepo), link("about_issue", issue, clackRepo+"/issues"))
		})
	}
}

// replayIntroRow closes Preferences and plays the introduction over the
// app, ending on "You're all set" (intro.go).
func (p *prefsModal) replayIntroRow(f *prefsForm) cardRowFn {
	label, note, btn := pt("Replay introduction"), pt("Watch the welcome tour again."), pt("Replay")
	f.record("legend", "replay_intro", label, false, true)
	f.record("text", "replay_intro", note, false, true)
	f.record("button", "replay_intro", btn, false, true)
	return func(gtx layout.Context, w int) layout.Dimensions {
		return p.cardParts().field(gtx, w, label, note, "", false, func(gtx layout.Context, _ int) layout.Dimensions {
			d, hit := p.smallButton(gtx, "replay_intro", btn, popups.BtnOutline)
			if hit { // after this frame: Preferences closes, the introduction opens
				p.a.Post(p.a.replayIntro)
			}
			return d
		})
	}
}

// updateRow is st as a card row: Slack's checkbox, "Download updates
// automatically" (checks and downloads; off, only the button checks), the
// step in Slack desktop's words under it with the release notes link and
// the progress bar, and the step's one button.
func (p *prefsModal) updateRow(f *prefsForm, st updateStatus) cardRowFn {
	a := p.a
	pc := p.colors()
	label, hint, on := pt("Download updates automatically"), pt(st.hint()), a.autoUpdatesOn()
	f.record("check", "update_auto", label, on, true)
	f.record("text", "update_auto", st.hint(), false, true)
	if st.button != "" {
		f.record("button", "update_row", st.button, false, st.enabled)
	}
	return func(gtx layout.Context, w int) layout.Dimensions {
		cl := p.cardParts().colors()
		padX, padY := gtx.Dp(16), gtx.Dp(14)
		right := w - padX
		call, bd := measured(gtx, func(gtx layout.Context) layout.Dimensions {
			if st.button == "" {
				return layout.Dimensions{}
			}
			kind := popups.BtnOutline
			switch {
			case !st.enabled:
				kind = popups.BtnDisabled
			case st.primary:
				kind = popups.BtnPrimary
			}
			gtx.Constraints = layout.Constraints{Max: image.Pt(w/2, gtx.Dp(28))}
			d, hit := p.smallButton(gtx, "update_row", pt(st.button), kind)
			if hit {
				a.updateRowClick(st.button)
			}
			return d
		})
		if bd.Size.X > 0 {
			right -= bd.Size.X + gtx.Dp(16)
		}
		lx := padX + gtx.Dp(theme.NativeCheckSize+12)
		tw := right - lx
		lh := gtx.Dp(22)
		notes := &a.update.notesRow
		hcall, hd := measured(gtx, func(gtx layout.Context) layout.Dimensions {
			if st.notes {
				h := linkPara(gtx, a.th, tw, 13, 20, cl.sec, pc.link, hint, pt(updDialogLink), notes)
				return layout.Dimensions{Size: image.Pt(tw, h)}
			}
			gtx.Constraints = layout.Constraints{Max: image.Pt(tw, 1<<20)}
			return a.th.Layout(gtx, theme.TextStyle{Size: 13, LineHeight: 18, Color: cl.sec}, hint)
		})
		h := lh + gtx.Dp(2) + hd.Size.Y
		if st.bar {
			h += gtx.Dp(8 + 4)
		}
		h = max(h, bd.Size.Y)
		// the box's click area covers the label and the step under it, whose
		// link takes its own clicks above it
		box := p.btn("update_auto")
		at(gtx, image.Pt(padX, padY), image.Pt(right-padX, h), func(gtx layout.Context) layout.Dimensions {
			return clickArea(gtx, box, nil, func(gtx layout.Context) layout.Dimensions {
				s := gtx.Dp(theme.NativeCheckSize)
				at(gtx, image.Pt(0, (lh-s)/2), image.Pt(s, s), func(gtx layout.Context) layout.Dimensions {
					return theme.NativeCheck(gtx, pc.dark, theme.NativeCheckState{On: on, Hover: box.Hovered()})
				})
				at(gtx, image.Pt(lx-padX, 0), image.Pt(tw, lh), func(gtx layout.Context) layout.Dimensions {
					return vcenter(gtx, lh, func(gtx layout.Context) layout.Dimensions {
						return a.th.Label(gtx, 15, theme.Bold, cl.pry, label)
					})
				})
				return layout.Dimensions{Size: image.Pt(right-padX, h)}
			})
		})
		place(gtx, hcall, image.Pt(lx, padY+lh+gtx.Dp(2)))
		if st.bar {
			// the composer's upload bar: 4dp, the track the text colour at
			// 15%, the bar the link colour
			at(gtx, image.Pt(lx, padY+lh+gtx.Dp(2)+hd.Size.Y+gtx.Dp(8)), image.Pt(tw, gtx.Dp(4)), func(gtx layout.Context) layout.Dimensions {
				theme.ProgressBar(gtx, image.Rect(0, 0, tw, max(gtx.Dp(4), 2)), pc.text, pc.link, st.frac)
				return layout.Dimensions{}
			})
		}
		place(gtx, call, image.Pt(w-padX-bd.Size.X, padY+(h-bd.Size.Y)/2))
		if clicked(box) {
			a.toggleAutoUpdates()
			a.Invalidate()
		}
		if clicked(notes) {
			prefsOpenURL(orStr(a.update.info.URL, releasesPage))
		}
		return layout.Dimensions{Size: image.Pt(w, h+2*padY)}
	}
}
