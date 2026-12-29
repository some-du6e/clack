package ui

// The channel header's star and "Move channel": Slack 2026 turned the
// header star into ViewHeaderEntitySectionSelector (boot-shared, CDN
// build 4f8632cd9602d1fa): a section picker, not a toggle.
//
//   - Icon (JEcC $): the section's emoji when it has one; otherwise
//     "section" in a custom (standard) section, "star-filled" when
//     starred, "star" otherwise. Tooltip/aria: "Currently in Starred",
//     "Currently in <section>", or "Add to section".
//   - Click: ChannelSectionMoveToMenu, 280px, under the star: a "Move to…"
//     header, the Starred section (synthesized when the sidebar has none)
//     and every custom section as radios (checked: where the channel is),
//     a separator, then "Create your first section" (no custom sections
//     yet) or "Create new section" and, for a channel in a custom
//     section, "Remove from <section>". Choosing a section is
//     performBulkChannelMove: insert there, remove from where it was.
//   - The header ⋮ menu's "Move channel" opens the same choice; with no
//     custom section to offer, Slack goes straight to "Create a section"
//     (C0CFT52NEGM, 2026-11-08).
//   - None of this shows for a channel the viewer isn't in.

import (
	"image"
	"image/color"
	"math"

	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
)

type starTileKey struct {
	url  string
	dark bool
}

// chSectionState is where a conversation sits in the sidebar: the
// Starred section and/or the custom section that holds it.
type chSectionState struct {
	starred  bool
	stars    *sbSection // the Starred section (nil: the sidebar has none yet)
	custom   *sbSection // the custom (standard) section holding it
	sections []*sbSection
}

func secHas(s *sbSection, ch string) bool {
	for _, id := range s.All {
		if id == ch {
			return true
		}
	}
	for _, id := range s.Rows {
		if id == ch {
			return true
		}
	}
	return false
}

// channelSections reads the sidebar model for ch.
func (a *App) channelSections(ch string) chSectionState {
	m := a.model()
	var st chSectionState
	if c := m.conv(ch); c != nil {
		st.starred = c.Starred
	}
	for i := range m.Sections {
		s := &m.Sections[i]
		switch s.Type {
		case "stars":
			st.stars = s
			if secHas(s, ch) {
				st.starred = true
			}
			st.sections = append(st.sections, s)
		case "standard":
			if st.custom == nil && secHas(s, ch) {
				st.custom = s
			}
			st.sections = append(st.sections, s)
		}
	}
	return st
}

// headerStarIcon is Slack's JEcC $ choice (plus the section emoji).
func headerStarIcon(st chSectionState) (icon, emojiURL string) {
	cur := st.custom
	if st.starred {
		cur = st.stars
	}
	if cur != nil && cur.EmojiURL != "" {
		return "", cur.EmojiURL
	}
	switch {
	case st.custom != nil && !st.starred:
		// Slack's "section" glyph is the one its sidebar draws on custom
		// section headings; Clack draws those with sectionIcon's
		return sectionIcon("standard"), ""
	case st.starred:
		return "star-filled", ""
	}
	return "star", ""
}

// layoutHeaderStar draws the 28px star at pos (header coordinates) and
// opens the Move to… menu under it.
func (a *App) layoutHeaderStar(gtx layout.Context, ch string, conv *convInfo, pos image.Point) {
	c := &a.th.C
	st := a.channelSections(ch)
	if conv != nil && conv.Starred {
		st.starred = true
	}
	icon, emoji := headerStarIcon(st)
	org := a.starOrigin[ch]
	if org == nil {
		if a.starOrigin == nil {
			a.starOrigin = map[string]*originTracker{}
		}
		org = &originTracker{}
		a.starOrigin[ch] = org
	}
	box := gtx.Dp(28)
	at(gtx, pos, image.Pt(box, box), func(gtx layout.Context) layout.Dimensions {
		var d layout.Dimensions
		if emoji != "" {
			es := gtx.Dp(16)
			rad := gtx.Dp(8)
			d = clickArea(gtx, a.clicks.get("hdr.star"), func(gtx layout.Context, s image.Point, hov bool) {
				r := image.Rectangle{Max: s}
				// Slack's .p-view_header_star_action_button__emoji_wrapper:
				// a 28×28 8px-rounded bordered tile backed by a blurred,
				// saturated copy of the emoji under a translucent overlay.
				if tile, ok := a.headerEmojiTile(emoji, es); ok {
					theme.Image(gtx, tile, s, rad)
				} else {
					fallback := theme.Over(theme.WithAlpha(c.Fg, 0x0d), c.Bg)
					theme.RRect(gtx, r, rad, fallback)
				}
				if hov {
					al := uint8(0x0f) // opacity .06 in light
					if a.th.Dark {
						al = 0x1a // opacity .10 in dark
					}
					theme.RRect(gtx, r, rad, theme.WithAlpha(c.Fg, al))
				}
				theme.BorderRRect(gtx, clip.UniformRRect(r, rad), max(gtx.Dp(1), 1), c.Border)
			}, func(gtx layout.Context) layout.Dimensions {
				at(gtx, image.Pt((box-es)/2, (box-es)/2), image.Pt(es, es), func(gtx layout.Context) layout.Dimensions {
					if img, ok := a.images.Get(emoji, es); ok {
						return theme.Image(gtx, img, image.Pt(es, es), 0)
					}
					return layout.Dimensions{Size: image.Pt(es, es)}
				})
				return layout.Dimensions{Size: image.Pt(box, box)}
			})
		} else {
			col := c.Fg
			if icon == "star-filled" && st.starred {
				col = c.Warning
			}
			d = iconButton(gtx, a.clicks.get("hdr.star"), icon, 28, 20, col, c.BgHover, 8)
		}
		org.track(gtx, a)
		return d
	})
	if clicked(a.clicks.get("hdr.star")) {
		o := org.get(image.Pt(a.paneRight()-gtx.Constraints.Max.X+pos.X, gtx.Dp(theme.TopNavH)+pos.Y))
		a.openMoveToMenu(ch, image.Rectangle{Min: o, Max: o.Add(image.Pt(box, box))}, false)
	}
}

// headerEmojiTile returns the cached 28×28 blurred+tinted backdrop for a
// header section emoji button, matching Slack's .p-view_header_emoji_blurred
// (blur(10px) saturate(6) brightness(.6) contrast(4)) plus
// .p-view_header_emoji_overlay (opacity .2 light / .13 dark).
func (a *App) headerEmojiTile(url string, es int) (paint.ImageOp, bool) {
	k := starTileKey{url: url, dark: a.th.Dark}
	if op, ok := a.starTiles[k]; ok {
		return op, true
	}
	src, ok := a.images.Pixels(url, es)
	if !ok {
		return paint.ImageOp{}, false
	}
	img := renderHeaderEmojiTile(src, a.th.C.Bg, a.th.Dark)
	op := paint.NewImageOp(img)
	op.Filter = paint.FilterLinear
	if a.starTiles == nil {
		a.starTiles = map[starTileKey]paint.ImageOp{}
	}
	if len(a.starTiles) >= 64 {
		clear(a.starTiles)
	}
	a.starTiles[k] = op
	return op, true
}

func renderHeaderEmojiTile(src *image.RGBA, bg color.NRGBA, dark bool) *image.RGBA {
	const N = 28
	const pad = 6 // 16×16 emoji centered inside 28×28
	const em = 16
	var buf [N][N][4]float64
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw > 0 && sh > 0 {
		for y := 0; y < em; y++ {
			sy := sb.Min.Y + y*sh/em
			for x := 0; x < em; x++ {
				sx := sb.Min.X + x*sw/em
				i := src.PixOffset(sx, sy)
				// image.RGBA is already premultiplied in [0, 255]
				buf[pad+y][pad+x] = [4]float64{
					float64(src.Pix[i+0]) / 255,
					float64(src.Pix[i+1]) / 255,
					float64(src.Pix[i+2]) / 255,
					float64(src.Pix[i+3]) / 255,
				}
			}
		}
	}
	// Separable Gaussian blur (sigma = 8 over 28×28 approximates CSS blur(10px)).
	const rad = 14
	const sigma = 8.0
	var kern [2*rad + 1]float64
	var ksum float64
	for d := -rad; d <= rad; d++ {
		w := math.Exp(-float64(d*d) / (2 * sigma * sigma))
		kern[d+rad] = w
		ksum += w
	}
	for i := range kern {
		kern[i] /= ksum
	}
	var tmp [N][N][4]float64
	for y := 0; y < N; y++ {
		for x := 0; x < N; x++ {
			var acc [4]float64
			for d := -rad; d <= rad; d++ {
				xx := x + d
				if xx >= 0 && xx < N {
					w := kern[d+rad]
					p := buf[y][xx]
					acc[0] += p[0] * w
					acc[1] += p[1] * w
					acc[2] += p[2] * w
					acc[3] += p[3] * w
				}
			}
			tmp[y][x] = acc
		}
	}
	clamp01 := func(v float64) float64 {
		if v < 0 {
			return 0
		}
		if v > 1 {
			return 1
		}
		return v
	}
	br, bgc, bb := float64(bg.R)/255, float64(bg.G)/255, float64(bg.B)/255
	ovVal, ovAlpha := 1.0, 0.20
	if dark {
		ovVal, ovAlpha = 248.0/255.0, 0.13
	}
	out := image.NewRGBA(image.Rect(0, 0, N, N))
	for y := 0; y < N; y++ {
		for x := 0; x < N; x++ {
			var acc [4]float64
			for d := -rad; d <= rad; d++ {
				yy := y + d
				if yy >= 0 && yy < N {
					w := kern[d+rad]
					p := tmp[yy][x]
					acc[0] += p[0] * w
					acc[1] += p[1] * w
					acc[2] += p[2] * w
					acc[3] += p[3] * w
				}
			}
			a := clamp01(acc[3])
			r, g, b := br, bgc, bb
			if a > 1e-4 {
				// Unpremultiply, then CSS saturate(6) brightness(0.6) contrast(4).
				fr, fg, fb := clamp01(acc[0]/a), clamp01(acc[1]/a), clamp01(acc[2]/a)
				lum := 0.2126*fr + 0.7152*fg + 0.0722*fb
				fr = clamp01(lum + 6*(fr-lum))
				fg = clamp01(lum + 6*(fg-lum))
				fb = clamp01(lum + 6*(fb-lum))
				fr, fg, fb = clamp01(fr*0.6), clamp01(fg*0.6), clamp01(fb*0.6)
				fr = clamp01((fr-0.5)*4 + 0.5)
				fg = clamp01((fg-0.5)*4 + 0.5)
				fb = clamp01((fb-0.5)*4 + 0.5)
				// Composite blurred emoji over surface bg in sRGB.
				r = fr*a + br*(1-a)
				g = fg*a + bgc*(1-a)
				b = fb*a + bb*(1-a)
			}
			// Composite .p-view_header_emoji_overlay on top.
			r = ovVal*ovAlpha + r*(1-ovAlpha)
			g = ovVal*ovAlpha + g*(1-ovAlpha)
			b = ovVal*ovAlpha + b*(1-ovAlpha)
			i := out.PixOffset(x, y)
			out.Pix[i+0] = uint8(clamp01(r)*255 + 0.5)
			out.Pix[i+1] = uint8(clamp01(g)*255 + 0.5)
			out.Pix[i+2] = uint8(clamp01(b)*255 + 0.5)
			out.Pix[i+3] = 0xff
		}
	}
	return out
}

// moveToItems is ChannelSectionMoveToMenu for ch (the header's star,
// the ⋮ menu's Move channel).
func (a *App) moveToItems(ch string, _ chSectionState) []MenuItem {
	return a.moveToMenuItems([]string{ch}, moveMenuOpts{})
}

// moveMenuOpts are what ChannelSectionMoveToMenu's callers set.
type moveMenuOpts struct {
	// edit is showEditButton (a sidebar row's menu: onEnterEditModeClick
	// was passed): "Edit all sections" ends the menu and enters organize
	// mode at section, the row's.
	edit    bool
	section string
}

// moveToMenuItems is ChannelSectionMoveToMenu (boot-shared EaYn, build
// 4d0c78085232) for the conversations ids (a row's one, or organize
// mode's picks: getChannels):
//
//   - "Move to…", then Starred (a stand-in first when the sidebar has
//     none) and the custom sections in sidebar order as radios: checked
//     when any of ids is there (Starred: starred), indeterminate when not
//     all are; the section's emoji, else its type's glyph (star /
//     star-filled when checked, section for a custom one). Picking a
//     section that has all of them takes them out of it
//     (performBulkChannelMove remove); any other moves them there
//     (performMoveManyChannelsToSection).
//   - a separator, then "Create your first section" without a custom
//     section, else "Create new section" (Create a section with ids
//     picked), "Remove from {section}" / "Remove from all sections" while
//     they are in a custom section or Starred, and for a sidebar row a
//     separator and "Edit all sections".
func (a *App) moveToMenuItems(ids []string, o moveMenuOpts) []MenuItem {
	ns := i18n.NS("menu")
	m := a.model()
	var list []*sbSection
	var stars *sbSection
	custom := false
	for i := range m.Sections {
		s := &m.Sections[i]
		switch s.Type {
		case "stars":
			stars = s
			list = append(list, s)
		case "standard":
			custom = true
			list = append(list, s)
		}
	}
	starred := func(id string) bool { return a.channelSections(id).starred }
	in := func(s *sbSection, id string) bool {
		if s == nil || s.Type == "stars" {
			return starred(id) || s != nil && secHas(s, id)
		}
		return secHas(s, id)
	}
	item := func(s *sbSection) MenuItem {
		has, all := false, len(ids) > 0
		for _, id := range ids {
			h := in(s, id)
			has, all = has || h, all && h
		}
		label, key, icon, url := ns.T("Starred"), "section-stars", "star", ""
		if s != nil {
			label, key = sectionLabel(s), "section-"+s.ID
			icon = sectionIcon("standard") // Slack's "section" glyph
			if s.Type == "stars" {
				icon = "star"
			}
			if s.EmojiURL != "" {
				icon, url = "", s.EmojiURL
			}
		}
		if icon == "star" && has {
			icon = "star-filled"
		}
		to := s
		return MenuItem{Key: key, Label: label, Icon: icon, IconURL: url, Radio: true, Checked: has, Indeterminate: has && !all,
			Do: func() {
				if !all {
					a.moveManyTo(ids, to)
					return
				}
				if to != nil { // all of them there: out of it (…-deselect)
					a.moveMany(ids, nil, []core.SectionItems{{Section: to.ID, Channels: ids}}, nil)
				}
			}}
	}
	items := []MenuItem{{Header: true, Label: ns.T("Move to…")}}
	if stars == nil {
		items = append(items, item(nil))
	}
	for _, s := range list {
		items = append(items, item(s))
	}
	items = append(items, MenuItem{Divider: true})
	if !custom {
		return append(items, MenuItem{Key: "channel_section_select_menu_create_new_section", Label: ns.T("Create your first section"),
			Icon: "plus", Do: func() { a.openCreateSectionWithIDs(ids) }})
	}
	items = append(items, MenuItem{Key: "channel_section_select_menu_new_section", Label: ns.T("Create new section"),
		Icon: "plus", Do: func() { a.openCreateSectionWithIDs(ids) }})
	if rm, ok := a.removeFromSectionItem(ids, stars); ok {
		items = append(items, rm)
	}
	if o.edit {
		sec := o.section
		items = append(items, MenuItem{Divider: true},
			MenuItem{Key: "edit_mode_enter", Label: ns.T("Edit all sections"), Do: func() { a.sbEnterEditMode(sec) }})
	}
	return items
}

// removeFromSectionItem is renderRemoveFromSection: the custom sections
// and Starred holding ids, "Remove from {section}" for one, "Remove from
// all sections" for several.
func (a *App) removeFromSectionItem(ids []string, stars *sbSection) (MenuItem, bool) {
	m := a.model()
	var secs []*sbSection
	per := map[string][]string{}
	add := func(s *sbSection, id string) {
		if _, ok := per[s.ID]; !ok {
			secs = append(secs, s)
		}
		per[s.ID] = append(per[s.ID], id)
	}
	for _, id := range ids {
		if a.channelSections(id).starred {
			if stars != nil {
				add(stars, id)
			}
			continue
		}
		for i := range m.Sections {
			if s := &m.Sections[i]; s.Type == "standard" && secHas(s, id) {
				add(s, id)
			}
		}
	}
	if len(secs) == 0 {
		return MenuItem{}, false
	}
	ns := i18n.NS("menu")
	label := ns.T("Remove from all sections")
	if len(secs) == 1 {
		label = ns.T("Remove from {section}", "section", sectionLabel(secs[0]))
	}
	var rem []core.SectionItems
	for _, s := range secs {
		rem = append(rem, core.SectionItems{Section: s.ID, Channels: per[s.ID]})
	}
	return MenuItem{Key: "channel_section_select_menu_remove_from_section", Label: label, Do: func() {
		a.moveMany(ids, nil, rem, nil)
	}}, true
}

// openMoveToMenu shows the Move to… menu under anchor (window
// coordinates). fromKebab: the header ⋮ menu's "Move channel", which goes
// straight to "Create a section" when there is no custom section yet.
func (a *App) openMoveToMenu(ch string, anchor image.Rectangle, fromKebab bool) {
	st := a.channelSections(ch)
	if fromKebab {
		standard := false
		for _, s := range st.sections {
			standard = standard || s.Type == "standard"
		}
		if !standard {
			a.openCreateSectionWith(ch)
			return
		}
	}
	// Slack: the 280px menu's left edge 66px left of the star, 8px below
	// it (x 350 for the star at 416, y 87; C0CFT52NEGM at 1440×900).
	r := anchor
	if !fromKebab {
		// (live check against Slack: the menu sat 10px high otherwise)
		r.Min.X -= a.px(66)
		r = r.Add(image.Pt(0, a.px(10)))
	}
	a.menuAt(r, 0, 280, a.moveToItems(ch, st))
}

// moveChannelTo is ChannelSectionMoveToMenu's pick for one conversation:
// performMoveManyChannelsToSection into to (nil: the synthetic Starred).
func (a *App) moveChannelTo(ch string, to *sbSection, _ chSectionState) {
	a.moveManyTo([]string{ch}, to)
}

// openCreateSectionWith is openCreateChannelSectionModal({channelIds:
// [ch]}): "Create a section" with ch already picked on step 2.
func (a *App) openCreateSectionWith(ch string) { a.openCreateSectionWithIDs([]string{ch}) }

// openCreateSectionWithIDs is openCreateChannelSectionModal({channelIds}).
func (a *App) openCreateSectionWithIDs(ids []string) {
	if a.Core() == nil {
		a.Toast("Sign in first")
		return
	}
	o := popups.CreateSectionOpts{Candidates: a.sidebarConvs(), Preselect: append([]string(nil), ids...), Moved: a.bulkMoveToast}
	switch s := a.Core().Prefs().ChannelSort; s {
	case "recent", "priority":
		o.DefaultSort = s
	default:
		o.DefaultSort = "default"
	}
	a.ShowOverlay(popups.NewCreateSectionModal(a, o))
}
