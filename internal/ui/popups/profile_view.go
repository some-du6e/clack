package popups

import (
	"context"
	"image"
	"image/color"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/videoplayer"
)

// Measured from app.slack.com (2026-11, full profile in the secondary
// pane): header 49 tall, "Profile" 18/900, close 28x28 radius 8. Avatar
// 256x256 radius 8 centered 16px below the header; name 22/900 with an
// "Edit" link (15/700 #1264a3) on the right for yourself; title 18px;
// presence dot + "Active" and clock + local time rows;
// buttons 36 tall radius 8 15/700 sharing the row ([Message] [Huddle ▾]
// [VIP] [⋮], own: [Set a status] [View as ▾] [⋮]); then the profile
// sections (profile_sections.go).
//
// The bio follows Slack's RimetoProfileBio (module DqK0): Name is the
// member's real_name only (getMemberRealName: no display-name fallback and
// no presence dot, so a real name of a lone zero-width space draws an
// empty line with just Edit), Title (18px, line-height 1.5), pronouns ·
// name pronunciation, the add links for yourself, then presence, status
// and local time, then the action row.
//
// Its spacing is Slack's CSS: the name's line starts 12 under the avatar
// (the section's 16px padding, .p-r_member_profile__name margin-top -4);
// name (22/30), title (18/27) and pronouns (15/22) stack flush; the BioRows
// follow 12 below (margin_top_75), 22px lines each with 8 under it
// (margin_bottom_50; an empty row's margin collapses away); the action row
// is 12 under that, the last row's 8 collapsed into it (margin_top_75). An
// add link has 16 above and below (margin_top_100 margin_bottom_100),
// collapsed with its neighbours' margins.

// ProfileView is the full profile shown in the secondary pane.
type ProfileView struct {
	h    Host
	id   string
	list layout.List

	asked   bool
	missing bool

	closeBtn, backBtn            widget.Clickable // backBtn: FlexpaneBackButton (SecondaryBacker)
	btn1, btn2, btn3, moreBtn    widget.Clickable // Message|Set a status, Huddle|View as, VIP, ⋮
	editBtn, pronBtn, nameSndBtn widget.Clickable

	paneW   int             // last laid-out width (px)
	spans   pfBioSpans      // the header's rows as last laid out
	moreBox image.Rectangle // kebab rect in pane coords (last frame)
	hudBox  image.Rectangle // Huddle button rect in pane coords (last frame)

	status pfStatusText

	secs pfSecState // users.profile.getSections (profile_sections.go)

	// the name recording (Name's NamePronunciationAudioPlayer): its file
	// once files.info answered, and the button
	recID    string
	recFile  *slack.File
	recAsked bool
	recBtn   videoplayer.NameSoundButton

	// "View as" (profile_preview.go)
	preview             int           // pfPreviewNone | Internal | External
	dim                 *pfPreviewDim // the window's preview-mode overlay
	viewingBtn, exitBtn widget.Clickable
	viewingBox          image.Rectangle // the "Viewing As" button, pane coords
	shieldTag           int
	lastFrame           time.Time // gtx.Now of the last Layout (the overlay's liveness)
}

// pfBioSpans is where the header's rows were last laid out, in the body's
// y (px): top and bottom in X and Y, zero for a row not drawn.
type pfBioSpans struct {
	avatar, name, title, pronouns, presence, status, clock, buttons image.Point
}

// SecondaryBacker is a Host whose secondary pane has a back stack: the
// view a profile opened over (the ui root's App.SecondaryBack, Slack's
// view.prev). ProfileView draws Slack's FlexpaneBackButton while
// SecondaryBack reports true.
type SecondaryBacker interface {
	SecondaryBack() bool
	GoSecondaryBack()
}

// NewProfileView builds the full profile pane for userID.
func NewProfileView(h Host, userID string) *ProfileView {
	v := &ProfileView{h: h, id: userID}
	v.list.Axis = layout.Vertical
	pfSubscribe(h, userID)
	return v
}

// Layout fills the constraints with the profile.
func (v *ProfileView) Layout(gtx layout.Context) layout.Dimensions {
	drain()
	th := v.h.Theme()
	cl := colorsOf(th)
	sz := gtx.Constraints.Max
	v.paneW = sz.X
	v.lastFrame = gtx.Now
	u, ok := lookupUser(v.h, v.id)
	if !ok && !v.asked && v.h.Core() != nil && v.id != "" {
		v.asked = true
		pfEnsure(v.h, v.id, func(found bool) { v.missing = !found })
	}
	self := ok && pfIsSelf(v.h, u.ID)
	v.clicks(gtx, u, ok, self)
	if ok {
		pfTick(gtx)
		v.fetchSections()
	}

	// header
	hh := dp(gtx, 49)
	pad := dp(gtx, 16)
	tx := pad
	if b, ok := v.h.(SecondaryBacker); ok && b.SecondaryBack() {
		// FlexpaneBackButton (DG1E) while the pane has a back stack, as
		// in the thread header: 28px caret-left-full, margin-right 6 plus
		// the header's 6px gap before the title
		at(gtx, image.Pt(pad, (hh-dp(gtx, 28))/2), func(gtx layout.Context) layout.Dimensions {
			return iconButton(gtx, &v.backBtn, "caret-left-full", 28, 20, cl.Fg2, cl.BgHover, 8)
		})
		tx += dp(gtx, 28) + dp(gtx, 6) + dp(gtx, 6)
	}
	at(gtx, image.Pt(tx, 0), func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Constraints{Max: image.Pt(maxInt(1, sz.X-tx-dp(gtx, 52)), hh)}
		return vcenter(gtx, hh, func(gtx layout.Context) layout.Dimensions {
			return text(gtx, th, 18, theme.Black, cl.Fg, "Profile")
		})
	})
	at(gtx, image.Pt(sz.X-dp(gtx, 12)-dp(gtx, 28), (hh-dp(gtx, 28))/2), func(gtx layout.Context) layout.Dimensions {
		return iconButton(gtx, &v.closeBtn, "close", 28, 20, cl.Fg2, cl.BgHover, 8)
	})

	// body
	bodyH := maxInt(0, sz.Y-hh)
	at(gtx, image.Pt(0, hh), func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Exact(image.Pt(sz.X, bodyH))
		defer clipRRect(gtx, image.Rect(0, 0, sz.X, bodyH), 0).Pop()
		return v.list.Layout(gtx, 1, func(gtx layout.Context, _ int) layout.Dimensions {
			gtx.Constraints.Min = image.Point{}
			if !ok {
				return v.body(gtx, th, cl, u, ok, self, sz.X)
			}
			return v.content(gtx, th, cl, u, self, sz.X)
		})
	})
	return layout.Dimensions{Size: sz}
}

func (v *ProfileView) clicks(gtx layout.Context, u core.User, ok, self bool) {
	h := v.h
	if v.closeBtn.Clicked(gtx) {
		v.setPreview(pfPreviewNone)
		h.CloseSecondary()
	}
	if v.backBtn.Clicked(gtx) {
		if b, isB := h.(SecondaryBacker); isB && b.SecondaryBack() {
			v.setPreview(pfPreviewNone)
			b.GoSecondaryBack()
		}
	}
	if !ok {
		return
	}
	if v.preview != pfPreviewNone {
		// PreviewMenu's controls; the profile itself is interaction_disabled
		if v.viewingBtn.Clicked(gtx) {
			h.ShowOverlay(&pfPaneMenu{h: h, items: v.previewItems(), box: v.viewingBox, paneW: v.paneW, member: u.ID, width: 320, left: true, plain: true})
		}
		if v.exitBtn.Clicked(gtx) {
			v.setPreview(pfPreviewNone)
		}
		return
	}
	if v.btn1.Clicked(gtx) {
		if self {
			pfSetStatus(h)
		} else {
			pfMessage(h, u.ID)
		}
	}
	if v.btn2.Clicked(gtx) && !v.hudBox.Empty() {
		if self { // MemberProfilePreviewButton: ProfilePreviewMenu, bottom-right
			h.ShowOverlay(&pfPaneMenu{h: h, items: v.previewItems(), box: v.hudBox, paneW: v.paneW, member: u.ID, width: 320, plain: true})
		} else {
			h.ShowOverlay(&pfPaneMenu{h: h, box: v.hudBox, paneW: v.paneW, member: u.ID, call: true})
		}
	}
	if v.btn3.Clicked(gtx) {
		pfToggleVIP(h, u)
	}
	// the header's Edit, "Add pronouns" and "Add name pronunciation" open
	// the Edit profile modal on their field (DqK0 Name, PronounsAddLink,
	// the pronunciation row)
	for _, b := range []struct {
		c     *widget.Clickable
		focus string
	}{{&v.editBtn, "real_name"}, {&v.pronBtn, "pronouns"}, {&v.nameSndBtn, "name_pronunciation"}} {
		if b.c.Clicked(gtx) {
			pfEditProfile(h, EditProfileOpts{Focus: b.focus, Refetch: v.refetchSections})
		}
	}
	if v.moreBtn.Clicked(gtx) {
		items := pfMoreItemsFor(h, u, false, nil, v.preview != pfPreviewNone)
		h.ShowOverlay(&pfPaneMenu{h: h, items: items, box: v.moreBox, paneW: v.paneW, member: u.ID, app: pfAppID(h, u)})
	}
}

// body is the scrolling content (one list item); w is the pane width.
func (v *ProfileView) body(gtx layout.Context, th *theme.Theme, cl *Colors, u core.User, ok, self bool, w int) layout.Dimensions {
	pad := dp(gtx, 16)
	inner := maxInt(1, w-2*pad)
	line := dp(gtx, 22)                       // a 15px text line
	rowGap, bioGap := dp(gtx, 8), dp(gtx, 12) // margin_bottom_50, margin_top_75
	v.spans = pfBioSpans{}
	y := 0
	if ok && v.preview != pfPreviewNone {
		y += v.previewBar(gtx, th, cl, w, y)
	}
	top := y
	y += pad
	// edit: your own profile outside a preview (useIsProfilePreview hides
	// every Edit and add link and gives you the buttons others see)
	edit := self && v.preview == pfPreviewNone

	// avatar
	avDp := float32(256)
	if lim := float32(inner) / gtx.Metric.PxPerDp; lim < avDp {
		avDp = lim
	}
	av := dp(gtx, avDp)
	at(gtx, image.Pt((w-av)/2, y), func(gtx layout.Context) layout.Dimensions {
		if !ok {
			rrect(gtx, image.Rect(0, 0, av, av), dp(gtx, 8), cl.Selected)
			return layout.Dimensions{Size: image.Pt(av, av)}
		}
		return pfImage(gtx, v.h, pfAvatarURL(u, true), avDp, 8)
	})
	v.spans.avatar = image.Pt(y, y+av)
	y += av + pad

	if !ok {
		d := at(gtx, image.Pt(pad, y), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(inner, 1<<20)}
			return pfSkeleton(gtx, th, cl, v.missing, v.id, inner)
		})
		y += d.Size.Y + pad
		return layout.Dimensions{Size: image.Pt(w, y)}
	}

	// the header section: the name recording's button after the name, the
	// pronunciation and the add links below
	hd, hdOK := v.secs.header()
	hdata := pfHeaderDataOf(hd)

	// name (real_name) and Edit for yourself
	y -= dp(gtx, 4)
	editW := 0
	if edit { // Name's Edit link: !preview && isSelf
		editW = textW(gtx, th, 15, theme.Bold, "Edit")
		at(gtx, image.Pt(w-pad-editW, y), func(gtx layout.Context) layout.Dimensions {
			return clickBox(gtx, &v.editBtn, nil, func(gtx layout.Context) layout.Dimensions {
				return vcenter(gtx, dp(gtx, 30), func(gtx layout.Context) layout.Dimensions {
					return text(gtx, th, 15, theme.Bold, cl.Link, "Edit")
				})
			})
		})
		editW += dp(gtx, 12)
	}
	// Name: the name, then (margin_left_25) the name recording's
	// NamePronunciationAudioPlayer, then Edit
	rec, ctl := v.recording(hdata.recordingFile)
	btnW := 0
	if rec != nil {
		btnW = dp(gtx, 4) + dp(gtx, 30)
	}
	nameMax := maxInt(1, inner-editW-btnW)
	at(gtx, image.Pt(pad, y), func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Constraints{Max: image.Pt(nameMax, dp(gtx, 30))}
		return para(gtx, th, 22, 30, theme.Black, cl.Fg, u.RealName, 1)
	})
	if rec != nil {
		nx := pad + minInt(textW(gtx, th, 22, theme.Black, u.RealName), nameMax) + dp(gtx, 4)
		at(gtx, image.Pt(nx, y), func(gtx layout.Context) layout.Dimensions {
			return ctl.LayoutNameSound(gtx, &v.recBtn, "profile", v.id, rec)
		})
	}
	v.spans.name = image.Pt(y, y+dp(gtx, 30))
	y += dp(gtx, 30)

	// title (.p-r_member_profile__subtitle: 18px, line-height 1.5)
	if !pfBlank(u.Title) {
		d := at(gtx, image.Pt(pad, y), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(inner, 1<<20)}
			return para(gtx, th, 18, 27, theme.Regular, cl.Fg, u.Title, 0)
		})
		v.spans.title = image.Pt(y, y+d.Size.Y)
		y += d.Size.Y
	}

	// pronouns · name pronunciation, then the add links (yourself). The
	// pronunciation link needs the workspace's Name Pronunciation (or
	// Name Recording) field, from the header section.
	var pron []string
	if !pfBlank(u.Pronouns) {
		pron = append(pron, u.Pronouns)
	}
	if !pfBlank(hdata.pronunciation) {
		pron = append(pron, hdata.pronunciation)
	}
	addSound := hdOK && (hdata.hasPronunciation && hdata.editable || hdata.recording) && hdata.recordingFile == "" && pfBlank(hdata.pronunciation)
	if v.secs.done && v.secs.err != nil {
		addSound = true // no sections (RimetoProfileLegacyData): offer it
	}
	if len(pron) > 0 { // .break_word: the body's 15/22 in the text colour
		d := at(gtx, image.Pt(pad, y), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(inner, 1<<20)}
			return para(gtx, th, 15, 22, theme.Regular, cl.Fg, strings.Join(pron, " · "), 0)
		})
		v.spans.pronouns = image.Pt(y, y+d.Size.Y)
		y += d.Size.Y
	}
	gap := 0 // the margin still owed below the last thing drawn
	addLink := func(c *widget.Clickable, label string) {
		y += pad
		at(gtx, image.Pt(pad, y), func(gtx layout.Context) layout.Dimensions {
			return pfLinkRow(gtx, th, cl, c, label, line)
		})
		y += line
		gap = pad
	}
	if edit && addSound { // NamePronunciationAddLink: the link alone (EditAudioButton is Edit profile's)
		addLink(&v.nameSndBtn, "Add name pronunciation")
	}
	if edit && pfBlank(u.Pronouns) {
		addLink(&v.pronBtn, "Add pronouns")
	}
	gap = maxInt(gap, bioGap)

	// presence, then status (RimetoProfileBio's BioRows)
	// unknown presence reads as Away, like Slack; RimetoProfileBio (boot-
	// shared oGjw) has no presence row for the Slack system user (iXFk)
	if !u.IsBot && u.ID != "USLACK" {
		pu := u
		if v.preview == pfPreviewExternal { // FakeExternalPreviewPresence: userType external
			pu.External = true
		}
		y += gap
		d := at(gtx, image.Pt(pad, y), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(inner, 1<<20)}
			return v.presence(gtx, th, pu, line)
		})
		h := maxInt(line, d.Size.Y)
		v.spans.presence = image.Pt(y, y+h)
		y += h
		gap = rowGap
	}

	// status
	if pfHasStatus(u, gtx.Now) {
		y += gap
		d := at(gtx, image.Pt(pad, y), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(inner, 1<<20)}
			return pfStatusLine(gtx, &v.status, v.h, th, cl, u, 15, 22, 20)
		})
		v.spans.status = image.Pt(y, y+d.Size.Y)
		y += d.Size.Y
		gap = rowGap
	}

	// local time
	if pfHasClock(u) {
		y += gap
		d := at(gtx, image.Pt(pad, y), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(inner, 1<<20)}
			return v.localTime(gtx, th, cl, u, line)
		})
		h := maxInt(line, d.Size.Y)
		v.spans.clock = image.Pt(y, y+h)
		y += h
		gap = rowGap
	}

	// buttons
	y += maxInt(gap, bioGap)
	var specs []pfBtnSpec
	if edit {
		specs = []pfBtnSpec{
			{c: &v.btn1, label: "Set a status"},
			{c: &v.btn2, label: "View as", caret: true, rect: &v.hudBox},
		}
	} else {
		specs = []pfBtnSpec{
			{c: &v.btn1, label: "Message", lead: "threads"},
			{c: &v.btn2, label: "Huddle", lead: "headphones", caret: true, rect: &v.hudBox},
		}
		if pfCanToggleVIP(v.h, u) { // renderVipButton: canToggleVip
			specs = append(specs, pfVipSpec(v.h, u, pfBtnSpec{c: &v.btn3}))
		}
	}
	by := y
	v.hudBox = image.Rectangle{}
	d := at(gtx, image.Pt(pad, y), func(gtx layout.Context) layout.Dimensions {
		rd, kr := pfBtnRow(gtx, th, BtnMedium, specs, &v.moreBtn, inner, true)
		v.moreBox = kr.Add(image.Pt(pad, by+dp(gtx, 49)-v.list.Position.Offset))
		if !v.hudBox.Empty() {
			v.hudBox = v.hudBox.Add(image.Pt(pad, by+dp(gtx, 49)-v.list.Position.Offset))
		}
		return rd
	})
	v.spans.buttons = image.Pt(by, by+d.Size.Y)
	y += d.Size.Y + pad

	// sections: Contact information, People, About me, …
	if !v.secs.done {
		y += pad
	}
	y = v.sections(gtx, th, cl, u, edit, y, w)
	if v.preview != pfPreviewNone {
		v.shield(gtx, image.Rect(0, top, w, y))
	}
	return layout.Dimensions{Size: image.Pt(w, y)}
}

// presence is the presence row: RimetoProfilePresence{member} around
// BasePresence{showText} (LastSeen's context reaches the BasePresence).
func (v *ProfileView) presence(gtx layout.Context, th *theme.Theme, u core.User, rowH int) layout.Dimensions {
	pp, native := pfPresenceParts(v.h, th, u, 8, true, rowH)
	return slackc.RenderLazy(gtx, "RimetoProfilePresence", func() slackc.Props {
		return slackc.Props{
			"$key":     "profile-presence:" + u.ID,
			"member":   slackMember(u),
			"children": slackc.Child("Presence", pp(), native),
		}
	}, func(gtx layout.Context, p slackc.Props) layout.Dimensions {
		return childrenOr(gtx, p, "Presence", pp, native)
	})
}

// localTime is the local time row: LocalTimeRow{member} around Slack's
// LocalTime (Slick's LocalTime draws its own row there and hides
// LocalTime; LastSeen's card line reads the same LocalTime).
func (v *ProfileView) localTime(gtx layout.Context, th *theme.Theme, cl *Colors, u core.User, rowH int) layout.Dimensions {
	lt := func() slackc.Props {
		return slackc.Props{"$key": "profile-localtime:" + u.ID, "member": slackMember(u)}
	}
	native := func(gtx layout.Context, _ slackc.Props) layout.Dimensions {
		return vcenter(gtx, rowH, func(gtx layout.Context) layout.Dimensions {
			return pfIconLine(gtx, th, cl, "clock", localTime(u, gtx.Now)+" local time", 15, 22)
		})
	}
	return slackc.RenderLazy(gtx, "LocalTimeRow", func() slackc.Props {
		return slackc.Props{
			"$key":     "profile-localtime-row:" + u.ID,
			"member":   slackMember(u),
			"children": slackc.Child("LocalTime", lt(), native),
		}
	}, func(gtx layout.Context, p slackc.Props) layout.Dimensions {
		return childrenOr(gtx, p, "LocalTime", lt, native)
	})
}

// pfNoNative draws nothing (boundaries Clack has no widget for).
func pfNoNative(layout.Context, slackc.Props) layout.Dimensions { return layout.Dimensions{} }

// pfFieldLabel is the profile field label color rgba(29,28,29,.7).
func pfFieldLabel(th *theme.Theme) color.NRGBA {
	return theme.WithAlpha(colorsOf(th).Fg, 178)
}

// pfLinkRow draws "+ label" in link color, vertically centered in h.
func pfLinkRow(gtx layout.Context, th *theme.Theme, cl *Colors, c *widget.Clickable, label string, h int) layout.Dimensions {
	return clickBox(gtx, c, nil, func(gtx layout.Context) layout.Dimensions {
		at(gtx, image.Pt(0, (h-dp(gtx, 18))/2), func(gtx layout.Context) layout.Dimensions {
			return icon(gtx, "plus", 18, cl.Link)
		})
		d := at(gtx, image.Pt(dp(gtx, 18)+dp(gtx, 4), 0), func(gtx layout.Context) layout.Dimensions {
			return vcenter(gtx, h, func(gtx layout.Context) layout.Dimensions {
				return text(gtx, th, 15, theme.Regular, cl.Link, label)
			})
		})
		return layout.Dimensions{Size: image.Pt(dp(gtx, 22)+d.Size.X, h)}
	})
}

// pfPaneMenu opens a Menu for a control inside the secondary pane. The pane
// only knows its own coordinates, so the window anchor is derived on the
// first frame from the window size, assuming the ui root's layout: the
// secondary pane is right-aligned in the workspace (theme.PanelInset from
// the window's right edge) and starts below the top nav (theme.TopNavH).
type pfPaneMenu struct {
	h      Host
	items  []MenuItem
	box    image.Rectangle // control rect in pane coords
	paneW  int             // pane width in px
	member string          // whose profile (RimetoMemberProfileOverflowMenu)
	app    string          // the app's id on an app's profile (AppDetailsOverflow)
	call   bool            // the Huddle button's call menu (pfHuddleMenu)
	width  float32         // dp; 0 is the menu's default
	left   bool            // opens bottom-left (PreviewMenu's select)
	plain  bool            // not RimetoMemberProfileOverflowMenu (ProfilePreviewMenu)
	menu   *Menu
	done   bool
}

func (p *pfPaneMenu) Layout(gtx layout.Context) layout.Dimensions {
	if p.done {
		return layout.Dimensions{}
	}
	if p.menu == nil {
		win := gtx.Constraints.Max
		right := win.X - dp(gtx, theme.PanelInset)
		if SecondaryRight != nil { // an open split view sits right of it (split.go)
			right = SecondaryRight()
		}
		off := image.Pt(right-p.paneW, dp(gtx, theme.TopNavH))
		a := p.box.Add(off)
		if p.call {
			if p.menu = pfHuddleMenuAt(gtx, p.h, p.member, a, nil); p.menu == nil {
				p.done = true
				return layout.Dimensions{}
			}
			return p.menu.Layout(gtx)
		}
		o := MenuOpts{Anchor: a, Side: Below, AlignRight: !p.left, Width: p.width}
		switch {
		case p.plain:
		case p.app != "":
			o = pfAppMenuOpts(p.app, p.member, o)
		default:
			o = pfMenuOpts(p.member, o)
		}
		p.menu = NewMenuOpts(p.h, p.items, o)
	}
	return p.menu.Layout(gtx)
}

func (p *pfPaneMenu) Dismissed() bool { return p.done || (p.menu != nil && p.menu.Dismissed()) }

// Dismiss closes the menu (idempotent).
func (p *pfPaneMenu) Dismiss() {
	p.done = true
	if p.menu != nil {
		p.menu.closeAll()
	}
}

// recording is the member's name recording as NamePronunciationAudioPlayer
// plays it (files.info's url_private, asked once per pane) and the
// window's players, nil until both are there.
func (v *ProfileView) recording(id string) (*richtext.File, *videoplayer.Controller) {
	if id == "" {
		return nil, nil
	}
	vh, ok := v.h.(interface {
		Videos() *videoplayer.Controller
	})
	if !ok {
		return nil, nil
	}
	ctl := vh.Videos()
	if ctl == nil || !ctl.AudioAvailable() {
		return nil, nil
	}
	if id != v.recID {
		v.recID, v.recFile, v.recAsked = id, nil, false
	}
	if !v.recAsked {
		v.recAsked = true
		if a := v.h.Core(); a != nil {
			run(v.h, func(ctx context.Context) (*slack.File, error) {
				return a.ProfileRecordingFile(ctx, id)
			}, func(f *slack.File, err error) {
				if err == nil && v.recID == id {
					v.recFile = f
					v.h.Invalidate()
				}
			})
		}
	}
	f := richtext.FileOf(v.recFile)
	if f == nil || f.URL == "" {
		return nil, nil
	}
	return f, ctl
}
