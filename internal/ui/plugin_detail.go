package ui

import (
	"context"
	"image"
	"slices"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/pluginlib"
	"github.com/some-du6e/clack/internal/slick"
	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// A plugin's own page (Preferences > Plugins, a row): the same page for
// Taut's plugins and Slick's, installed or not. Its settings' rows are each
// system's own (taut_prefs.go, slick_prefs.go), in the same cards.

// cardRowFn is a card's row, w wide.
type cardRowFn = func(gtx layout.Context, w int) layout.Dimensions

// detail draws the page of pp.open.
func (pp *pluginsPage) detail(f *flow) {
	p, tp := pp.s, pp.taut
	tp.remount()
	f.put(0, func(gtx layout.Context) layout.Dimensions {
		d, c := p.k.linkButtonW(gtx, "back", "Plugins", "back", theme.Bold, 6)
		if c {
			pp.showList()
		}
		return d
	})
	f.gap(16)
	system, id := pp.open.system, pp.open.id
	it := pp.item(system, id)
	if it == nil {
		p.empty(f, "This plugin isn’t available any more.")
		return
	}
	var e pluginlib.Entry
	for _, x := range it.group.Entries {
		if x.System == system && x.ID == id {
			e = x
		}
	}
	installed := slices.ContainsFunc(it.inst, func(x pluginlib.Entry) bool { return libKey(x) == libKey(e) })
	var tpl *taut.PluginInfo
	var spl *slick.PluginInfo
	var ss slick.Settings
	if installed {
		switch system {
		case pluginlib.Taut:
			if t := pp.a.Taut(); t != nil {
				if pl, ok := findTautPlugin(t.Settings(), id); ok {
					tpl = &pl
				}
			}
		case pluginlib.Slick:
			if s := pp.a.Slick(); s != nil {
				ss = s.Settings()
				if i := slices.IndexFunc(ss.Plugins, func(pl slick.PluginInfo) bool { return pl.ID == id }); i >= 0 {
					spl = &ss.Plugins[i]
				}
			}
		}
		installed = tpl != nil || spl != nil // else its system stopped in between
	}
	pp.detailHeader(f, it, e, tpl, spl)

	// what's wrong with it, or how it works in Clack
	limit := entryLimit(e, e.UpstreamDisabled)
	alert := func(s string) {
		f.put(0, func(gtx layout.Context) layout.Dimensions { return tp.alert(gtx, s) })
		f.gap(16)
	}
	if tpl != nil && tpl.Enabled {
		if s := tautProblem(*tpl); s != "" {
			alert(s)
		}
	}
	if spl != nil {
		if prob, isErr := slickProblem(*spl); prob != "" {
			if isErr {
				alert(prob + ". Turn this plugin off and on to retry.")
			} else {
				p.notice(f, prob, false)
			}
		}
		if spl.MainError != "" {
			p.notice(f, "Its privileged half didn't start, so what it does there doesn't happen: "+spl.MainError, true)
		}
	}
	if limit.Status != pluginlib.CompatOK {
		p.notice(f, limit.Line, limit.Status == pluginlib.CompatBroken)
	}
	if st := pp.lib.status[libKey(e)]; st != "" && pp.lib.failed[libKey(e)] {
		p.notice(f, st, true)
	}
	pp.versionCard(f, it, e)
	switch {
	case tpl != nil:
		tp.pluginCards(f, p, *tpl)
	case spl != nil:
		p.pluginCards(f, pp.a.Slick(), *spl, ss)
	}
	pp.sourceCard(f, e, limit, installed, spl)
}

// detailHeader is the plugin's name, what it does, its badges with who made
// it, and its switch.
func (pp *pluginsPage) detailHeader(f *flow, it *pluginItem, e pluginlib.Entry, tpl *taut.PluginInfo, spl *slick.PluginInfo) {
	p := pp.s
	cl := p.colors()
	name, desc := orStr(e.Name, e.ID), e.Description
	on, installed := false, true
	switch {
	case tpl != nil:
		name, desc, on = tpl.Name, tpl.Description, tpl.Enabled
	case spl != nil:
		name, desc, on = spl.Name, spl.Description, spl.Enabled
	default:
		installed = false
	}
	busy := pp.lib.busy[libKey(e)]
	broken := entryLimit(e, e.UpstreamDisabled).Status == pluginlib.CompatBroken && !installed
	f.put(0, func(gtx layout.Context) layout.Dimensions {
		call, cd := measured(gtx, func(gtx layout.Context) layout.Dimensions {
			switch {
			case busy && installed:
				return p.k.label(gtx, 12, theme.Bold, cl.ter, "Updating…")
			case busy:
				return p.k.label(gtx, 12, theme.Bold, cl.ter, "Installing…")
			case broken:
				d, c := p.btn(gtx, "anyway", "Install anyway", popups.BtnOutline, popups.BtnSmall, false)
				if c {
					pp.install(e, nil)
				}
				return d
			}
			d, c := p.sw(gtx, "den."+libKey(e), on, false)
			if c {
				pp.use(it, e, !on)
			}
			return d
		})
		place(gtx, call, image.Pt(f.w-cd.Size.X, gtx.Dp(6)))
		tw := f.w - cd.Size.X - gtx.Dp(20)
		y := at(gtx, image.Point{}, image.Pt(tw, 1<<20), func(gtx layout.Context) layout.Dimensions {
			return p.a.th.Layout(gtx, theme.TextStyle{Size: 22, LineHeight: 28, Weight: theme.Black, Color: cl.pry, Wrap: text.WrapWords}, name)
		}).Size.Y + gtx.Dp(4)
		if desc = plainMrkdwn(desc); desc != "" {
			y += at(gtx, image.Pt(0, y), image.Pt(tw, 1<<20), func(gtx layout.Context) layout.Dimensions {
				return p.k.para(gtx, 15, 22, cl.sec, desc)
			}).Size.Y
		}
		y += gtx.Dp(10)
		// the badges, then the credit: on the badges' line when it fits
		x, bh := 0, gtx.Dp(20)
		item := func(w layout.Widget) {
			c, d := measured(gtx, w)
			if x > 0 && x+d.Size.X > tw {
				x, y = 0, y+bh+gtx.Dp(8)
			}
			place(gtx, c, image.Pt(x, y))
			x += d.Size.X + gtx.Dp(8)
		}
		item(func(gtx layout.Context) layout.Dimensions { return p.badge(gtx, it.cat.Label, it.cat.Icon, false) })
		item(func(gtx layout.Context) layout.Dimensions { return p.badge(gtx, systemName(e.System), "", false) })
		if e.HackClubOnly || tpl != nil && tpl.HackClubOnly || spl != nil && hackClubOnly(spl.Workspaces) {
			item(func(gtx layout.Context) layout.Dimensions {
				return p.badgeWith(gtx, "Hack Club only", func(gtx layout.Context) layout.Dimensions { return hackClubLogo(gtx, 12) }, cl.sec)
			})
		}
		if e.UpstreamDisabled {
			item(func(gtx layout.Context) layout.Dimensions { return p.badge(gtx, "Off upstream", "", true) })
		}
		shown := *it
		shown.act, shown.taut, shown.slick = e, tpl, spl
		if who := p.a.credits().list(shown.people()); who != "" {
			line := "By " + who
			// it wraps by itself, so its own line once it doesn't fit whole
			g := gtx
			g.Constraints = layout.Constraints{Max: image.Pt(1<<14, 1<<20)}
			_, d := measured(g, func(gtx layout.Context) layout.Dimensions {
				return p.k.mrkdwn(gtx, "by.w."+libKey(e), line, true, cl.ter)
			})
			if x > 0 && x+d.Size.X > tw {
				x, y = 0, y+bh+gtx.Dp(8)
			}
			d = at(gtx, image.Pt(x, y+(bh-min(d.Size.Y, bh))/2), image.Pt(tw-x, 1<<20), func(gtx layout.Context) layout.Dimensions {
				return p.k.mrkdwn(gtx, "by."+libKey(e), line, true, cl.ter)
			})
			bh = max(bh, d.Size.Y)
		}
		return layout.Dimensions{Size: image.Pt(f.w, y+bh)}
	})
	f.gap(24)
}

// use turns version e of a plugin on, downloading it first if need be and
// turning the other version off after, or off.
func (pp *pluginsPage) use(it *pluginItem, e pluginlib.Entry, on bool) {
	pp.lib.setStatus(e, "", false)
	if !on {
		pp.setEnabled(e, false)
		return
	}
	others := func() {
		for _, x := range it.inst {
			if libKey(x) != libKey(e) {
				pp.setEnabled(x, false)
			}
		}
	}
	if slices.ContainsFunc(it.inst, func(x pluginlib.Entry) bool { return libKey(x) == libKey(e) }) {
		pp.setEnabled(e, true)
		others()
		return
	}
	pp.install(e, others)
}

// versionCard picks between Taut's and Slick's version of a plugin both
// have. The one switched away from is turned off and kept, settings and
// all, so switching back loses nothing.
func (pp *pluginsPage) versionCard(f *flow, it *pluginItem, cur pluginlib.Entry) {
	es := it.group.Entries
	if len(es) < 2 {
		return
	}
	p := pp.s
	pick, why := pp.lib.installPick(pp.lib.installChoices(it.group))
	note := "Available for both Taut and Slick."
	d, diff := libDiff(es)
	if diff {
		note = "Taut: " + lowerFirst(d.Taut) + ". Slick: " + lowerFirst(d.Slick) + "."
	} else if why != "" {
		note = AppName + " recommends " + systemName(pick.System) + "'s version (" + why + ")."
	}
	p.card(f, "Version", "", nil, []cardRowFn{func(gtx layout.Context, w int) layout.Dimensions {
		return p.field(gtx, w, "Plugin implementation", note, "", false, func(gtx layout.Context, _ int) layout.Dimensions {
			x := 0
			for _, e := range es {
				kind, icon := popups.BtnOutline, ""
				if libKey(e) == libKey(cur) {
					kind = popups.BtnPrimary
				}
				if !diff && why != "" && libKey(e) == libKey(pick) {
					icon = popups.IconEnd + "star-filled"
				}
				b := p.k.btn("version." + libKey(e))
				hit := b.Clicked(gtx)
				d := at(gtx, image.Pt(x, 0), image.Pt(gtx.Dp(200), gtx.Dp(28)), func(gtx layout.Context) layout.Dimensions {
					return popups.Button(gtx, p.a.th, b, kind, popups.BtnSmall, systemName(e.System), icon, 0)
				})
				x += d.Size.X + gtx.Dp(6)
				if hit && libKey(e) != libKey(cur) {
					pp.openPlugin(e.System, e.ID)
					if it.on {
						pp.use(it, e, true)
					}
				}
			}
			return layout.Dimensions{Size: image.Pt(x-gtx.Dp(6), gtx.Dp(28))}
		})
	}})
}

// sourceCard is where the plugin's code is from and, for an installed one,
// the way to replace or remove it.
func (pp *pluginsPage) sourceCard(f *flow, e pluginlib.Entry, limit pluginlib.Compat, installed bool, spl *slick.PluginInfo) {
	p, tp := pp.s, pp.taut
	if !installed {
		from := "From " + systemName(e.System)
		if pp.lib.ix != nil {
			if c := shortSHA(pp.lib.ix.Sources[e.System].Commit); c != "" {
				from += " " + c
			}
		}
		note := "Not downloaded yet. Flip the switch above to download and enable it."
		if limit.Status == pluginlib.CompatBroken {
			note = "Not installed — doesn't work in " + AppName + "."
		}
		p.card(f, "Source", "", nil, []cardRowFn{func(gtx layout.Context, w int) layout.Dimensions {
			return p.field(gtx, w, from, note, "", false, nil)
		}})
		return
	}
	label, desc := "Installed plugin", systemName(e.System)+" · ID "+e.ID
	if spl != nil && spl.Source != "" {
		label, desc = "Installed from a URL", spl.Source
	}
	rows := []cardRowFn{func(gtx layout.Context, w int) layout.Dimensions {
		return p.field(gtx, w, label, desc, "", false, func(gtx layout.Context, _ int) layout.Dimensions {
			x := 0
			if e.System == pluginlib.Taut {
				d, c := p.btn(gtx, "replace", "Update code", popups.BtnOutline, popups.BtnSmall, tp.busy != "")
				if c {
					tp.replace = !tp.replace
				}
				x = d.Size.X + gtx.Dp(8)
			}
			d := at(gtx, image.Pt(x, 0), image.Pt(gtx.Dp(200), gtx.Dp(28)), func(gtx layout.Context) layout.Dimensions {
				d, c := p.btn(gtx, "remove", "Remove plugin", popups.BtnDanger, popups.BtnSmall, false)
				if c {
					pp.confirmRemove(e)
				}
				return d
			})
			return layout.Dimensions{Size: image.Pt(x+d.Size.X, gtx.Dp(28))}
		})
	}}
	if spl != nil && spl.HasMain {
		rows = append(rows, func(gtx layout.Context, w int) layout.Dimensions {
			return p.field(gtx, w, "Main half", "Its privileged half "+slickCapabilities(spl.Capabilities)+".", "Privileged", false, nil)
		})
	}
	p.card(f, "Source", "", nil, rows)
	if tp.replace && e.System == pluginlib.Taut {
		p.hint(f, pluginTrust)
		f.gap(8)
		tp.importControls(f, e.ID)
		tp.importError(f)
	}
}

// pluginTrust is the warning over the install controls.
const pluginTrust = "Plugins get full access to your Slack. Only add code you trust."

// mkConfirm asks before a plugin is removed (tests answer it).
var mkConfirm = func(a *App, title, body, action string, danger bool, ok func()) {
	popups.Confirm(a, title, body, action, danger, nil, ok)
}

// confirmRemove asks, then removes a plugin of either system.
func (pp *pluginsPage) confirmRemove(e pluginlib.Entry) {
	mkConfirm(pp.a, "Remove "+orStr(e.Name, e.ID)+"?", "Its code, settings and data are removed from this device.", "Remove", true, func() {
		gone := func() {
			pp.lib.setStatus(e, "", false)
			if pp.open.system == e.System && pp.open.id == e.ID {
				pp.showList()
			}
		}
		if e.System == pluginlib.Taut {
			pp.taut.run("remove", func(ctx context.Context, t *taut.Taut) error { return t.Remove(ctx, e.ID) }, gone)
			return
		}
		pp.s.write(func(ctx context.Context, s *slick.Slick) error {
			err := s.Remove(ctx, e.ID)
			if err == nil {
				pp.a.Post(gone)
			}
			return err
		})
	})
}

// cardPad is a card row's padding with w inside it, for a row that is one
// block of its own.
func cardPad(gtx layout.Context, w int, body func(gtx layout.Context, w int) layout.Dimensions) layout.Dimensions {
	px, py := gtx.Dp(16), gtx.Dp(14)
	inner := max(1, w-2*px)
	d := at(gtx, image.Pt(px, py), image.Pt(inner, 1<<20), func(gtx layout.Context) layout.Dimensions { return body(gtx, inner) })
	return layout.Dimensions{Size: image.Pt(w, d.Size.Y+2*py)}
}

// inRow lays controls out left to right, 8dp apart, centred on each other.
func inRow(gtx layout.Context, gap unit.Dp, ws ...layout.Widget) layout.Dimensions {
	type item struct {
		call op.CallOp
		size image.Point
	}
	items := make([]item, 0, len(ws))
	h, w := 0, 0
	for i, x := range ws {
		c, d := measured(gtx, x)
		items = append(items, item{c, d.Size})
		h = max(h, d.Size.Y)
		if i > 0 {
			w += gtx.Dp(gap)
		}
		w += d.Size.X
	}
	x := 0
	for _, it := range items {
		place(gtx, it.call, image.Pt(x, (h-it.size.Y)/2))
		x += it.size.X + gtx.Dp(gap)
	}
	return layout.Dimensions{Size: image.Pt(w, h)}
}
