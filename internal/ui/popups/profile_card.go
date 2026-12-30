package popups

import (
	"context"
	"image"
	"image/color"
	"log"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/hovercard"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/openurl"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Measured from app.slack.com (2026-11, profile hover card): 340 wide,
// radius 8, popover shadow (ring 1px rgba(29,28,29,.13) + 0 4px 12px
// rgba(0,0,0,.12)). Primary block padding 16: avatar 72 (radius 12), 12px
// gap, then the text column (centred beside the avatar): name 15/900
// followed by the presence indicator, the title 15px content-sec
// (wraps), the pronouns 13px rgba(foreground_max,.7) on their own line
// below it (column order and styles: pfColumn's comment). Secondary block: border
// top 1px rgba(29,28,29,.13), padding 0 16 16; clock icon 20 + "12:39 PM
// local time" 15px (margin-top 16); buttons row (margin-top 12): [Message]
// [Huddle ▾] [VIP] ⋮, outline, 28 tall, radius 4, 13/700, 16px icons.

// OpenFullProfile opens userID's full profile in the secondary pane. The ui
// root sets it (popups cannot reach the pane itself); while it is nil the
// card and its menu toast instead.
var OpenFullProfile func(userID string)

// ProfileCard is the profile hover/click card.
type ProfileCard struct {
	base
	h      Host
	id     string
	anchor image.Point
	scrim  scrim
	block  blocker
	rect   image.Rectangle
	focus  bool

	// hover: the card opened by resting on a trigger (hovercard). It has no
	// scrim, never takes focus and sits above anchorR (hovercard.Place).
	hover   bool
	anchorR image.Rectangle
	keep    hovercard.Keep // a hover card's position (Popover contentBounds)
	sub     Overlay        // a menu the card opened (holds a hover card open)

	asked   bool // EnsureUsers started
	missing bool // EnsureUsers finished without the user

	bot string   // a bot with no user (a message's bot_id): AppHoverCard
	app appState // the app card (app_card.go)

	// Slack Connect: the external member's team (AppExternalTeamBanner)
	teamAsked          bool
	teamName, teamIcon string

	avatarBtn, nameBtn                 widget.Clickable
	msgBtn, huddleBtn, vipBtn, moreBtn widget.Clickable
	moreLocal                          image.Rectangle // kebab rect, card coords
	huddleLocal                        image.Rectangle // Huddle button rect, card coords
	// the header's name line and its presence dot as last drawn
	// unpatched, card coords (NameRect, PresenceRect: tests)
	nameLine, dotLine image.Rectangle
	key               string // slackc instance key
	// texty is the composer's slug card (NewTextyHoverCard): Texty's
	// Popover placement and hideButtons
	texty bool
}

// NewProfileCard opens the card with its top-left corner at anchor (window
// coords), flipping/clamping at the window edges.
func NewProfileCard(h Host, anchor image.Point, userID string) *ProfileCard {
	p := &ProfileCard{h: h, id: userID, anchor: anchor, key: nextKey("card")}
	pfSubscribe(h, userID)
	return p
}

// NewBotProfileCard is ProfileCardTrigger's click card for a bot with no
// member (serviceId): Slack's app card at anchor, as "Added by <app>"
// under a Block Kit attachment opens it.
func NewBotProfileCard(h Host, anchor image.Point, botID string) *ProfileCard {
	return &ProfileCard{h: h, bot: botID, anchor: anchor, key: nextKey("card")}
}

// NewHoverProfileCard is the card the ui root draws while the pointer
// rests on a profile trigger whose window bounds are anchor (Slack's
// ProfileHoverTrigger: the card's bottom-left corner 12px above the
// trigger's top-left, flipped below it when there's no room). The root
// draws it under the overlays and closes it through hovercard.
func NewHoverProfileCard(h Host, anchor image.Rectangle, userID string) *ProfileCard {
	return NewHoverCard(h, anchor, userID, "")
}

// NewHoverCard is NewHoverProfileCard for a trigger that names a user, a
// bot (botID: a message's bot_id with no user), or both: an app or bot
// gets Slack's AppHoverCard (app_card.go), a person the member card.
func NewHoverCard(h Host, anchor image.Rectangle, userID, botID string) *ProfileCard {
	p := &ProfileCard{h: h, id: userID, bot: botID, anchorR: anchor, anchor: anchor.Min, hover: true, key: nextKey("hovercard")}
	pfSubscribe(h, userID)
	return p
}

// IsApp reports whether the card shows Slack's AppHoverCard (after a
// Layout).
func (p *ProfileCard) IsApp() bool {
	u, ok := lookupUser(p.h, p.id)
	return p.isApp(u, ok)
}

// NewTextyHoverCard is the card over a person's slug in the composer
// (TextyTooltip's renderHoverCard → renderMemberProfileHoverCard,
// boot-shared build 32bb3cc8205b): MemberProfileHoverCard with
// hideButtons, in a Popover at "top" over the slug with offsetY -12 and
// allowance 0, no opposite position.
func NewTextyHoverCard(h Host, anchor image.Rectangle, userID string) *ProfileCard {
	p := NewHoverCard(h, anchor, userID, "")
	p.texty = true
	return p
}

// place is the card's top-left for a card of size sz: hover cards above
// the trigger (hovercard.Place), click cards at the click.
func (p *ProfileCard) place(gtx layout.Context, sz, win image.Point) image.Point {
	if p.texty {
		return p.keep.At(sz, func() image.Point {
			pt, _ := theme.KeepInBounds(p.anchorR, sz, image.Rectangle{Max: win}, theme.TipTop, 0, -dp(gtx, hovercard.OffsetY), 0, 0, false)
			return pt
		})
	}
	if p.hover {
		// placed once, again only when its size changes (hovercard.Keep)
		return p.keep.Place(p.anchorR, sz, win, dp(gtx, hovercard.OffsetY), dp(gtx, hovercard.AllowanceX), dp(gtx, hovercard.AllowanceY))
	}
	return place(pointRect(p.anchor), sz, win, dp(gtx, 8), Below)
}

// ensureTeam reads an external member's team once (team.info).
func (p *ProfileCard) ensureTeam(u core.User) {
	c := p.h.Core()
	if p.teamAsked || c == nil || !u.External || u.TeamID == "" {
		return
	}
	p.teamAsked = true
	team := u.TeamID
	if name, icon, ok := c.Team(team, 20); ok {
		p.teamName, p.teamIcon = name, icon
		return
	}
	type res struct{ name, icon string }
	run(p.h, func(ctx context.Context) (res, error) {
		c.EnsureTeam(ctx, team)
		name, icon, _ := c.Team(team, 20)
		return res{name, icon}, nil
	}, func(r res, _ error) { p.teamName, p.teamIcon = r.name, r.icon })
}

// Rect is the card's bounds in window coordinates (after a Layout).
func (p *ProfileCard) Rect() image.Rectangle { return p.rect }

// Placement is where the card sits (hovercard.Keep): its trigger's
// Popover side carries over (Request.Opposite).
func (p *ProfileCard) Placement() *hovercard.Keep { return &p.keep }

// NameRect is the header's name line (the name, then the presence dot) and
// PresenceRect the dot, in window px as last drawn, empty before the card
// is drawn or with no dot (tests; a plugin's header draws its own).
func (p *ProfileCard) NameRect() image.Rectangle { return p.inCard(p.nameLine) }

// PresenceRect: see NameRect.
func (p *ProfileCard) PresenceRect() image.Rectangle { return p.inCard(p.dotLine) }

func (p *ProfileCard) inCard(r image.Rectangle) image.Rectangle {
	if r.Empty() || p.rect.Empty() {
		return image.Rectangle{}
	}
	return r.Add(p.rect.Min)
}

// Holding reports whether a menu the card opened is still showing (a hover
// card stays open under it, like Slack's: the menu is inside the trigger).
func (p *ProfileCard) Holding() bool { return p.sub != nil && !p.sub.Dismissed() }

// UserID is the member the card shows.
func (p *ProfileCard) UserID() string { return p.id }

// Layout draws the card.
func (p *ProfileCard) Layout(gtx layout.Context) layout.Dimensions {
	drain()
	if p.done {
		return layout.Dimensions{}
	}
	th := p.h.Theme()
	cl := colorsOf(th)
	win := gtx.Constraints.Max
	if !p.hover {
		stacked(gtx, p)
		if !p.focus {
			gtx.Execute(key.FocusCmd{Tag: p})
			p.focus = true
		}
		if isTop(p) && escape(gtx, nil) {
			p.Dismiss()
			return layout.Dimensions{}
		}
		if p.scrim.Layout(gtx) {
			p.Dismiss()
			return layout.Dimensions{}
		}
	}
	u, ok := lookupUser(p.h, p.id)
	if ok && u.Deleted {
		dc := *cl
		dc.Bg = cl.BgAlt // .p-member_profile_hover_card__container_deleted: #f8f8f8
		dc.Fg = theme.WithAlpha(cl.Fg, 0xb3)
		cl = &dc
	}
	if !ok && !p.asked && p.h.Core() != nil && p.id != "" {
		p.asked = true
		pfEnsure(p.h, p.id, func(found bool) { p.missing = !found })
	}
	if p.isApp(u, ok) { // a click card too (ProfileCardContainer: the app card when !memberIsHuman)
		p.rect = p.layoutApp(gtx, th, cl, win)
		if !p.hover {
			keyTarget(gtx, p, p.rect)
		}
		return layout.Dimensions{Size: win}
	}
	if !ok && p.hover {
		// ProfileHoverCard (JM3T) renders nothing for a member the store
		// doesn't hold yet, or at all: isMemberHuman (Emf2) needs a loaded
		// member, and with no bot there's no app to show. A bot user's
		// card was the 340px member card's loading state first, then the
		// app card's 380px one, then the app.
		p.rect = image.Rectangle{}
		return layout.Dimensions{Size: win}
	}
	if ok {
		p.ensureTeam(u)
		p.clicks(gtx, u)
		if p.done {
			return layout.Dimensions{}
		}
		pfTick(gtx)
		// ConnectedPresence's isDnd reads the member's DND, which asks
		// dnd.teamInfo when it isn't fresh (core.ClaimMemberDND)
		pfWantDND(p.h, u, gtx.Now)
	}

	w := dp(gtx, 340)
	if mw := win.X - 2*dp(gtx, 8); w > mw {
		w = mw
	}
	// the inspect tool: the card's element recorded before its content is
	// laid out, so the content is inside it (slackc EndCardAt)
	cm := pfCardClass.Inspect(0)
	call, d := record(loose(gtx, image.Pt(w, win.Y)), func(gtx layout.Context) layout.Dimensions {
		if !ok {
			return p.content(gtx, th, cl, u, ok, w, nil)
		}
		hover := func() slackc.Props { return p.hoverProps(th, cl, u, w) }
		content := func(gtx layout.Context, pp slackc.Props) layout.Dimensions {
			return p.content(gtx, th, cl, u, ok, w, pp)
		}
		// Slack's ProfileHoverCard (the trigger's card) renders
		// MemberProfileHoverCard: the inner card is its children slot, so
		// context the outer one provides (LastSeen) reaches the rows.
		return slackc.RenderLazy(gtx, "ProfileHoverCard", func() slackc.Props {
			return slackc.Props{
				"$key":                     p.key + ":outer",
				"memberId":                 u.ID,
				"shouldStopPropagation":    false,
				"hideButtons":              p.texty,
				"disableMemberProfileLink": false,
				"children":                 slackc.Child("MemberProfileHoverCard", hover(), content),
			}
		}, func(gtx layout.Context, pp slackc.Props) layout.Dimensions {
			return childrenOr(gtx, pp, "MemberProfileHoverCard", hover, content)
		})
	})
	pos := p.place(gtx, d.Size, win)
	p.rect = image.Rectangle{Min: pos, Max: pos.Add(d.Size)}
	rad := dp(gtx, 8)
	st := pfCardClass.Enter(gtx, 0, 0)
	var box image.Rectangle
	if !st.Hidden() {
		styledCard(gtx, st, cl, pos, d.Size, rad, false, func(gtx layout.Context) {
			local := image.Rectangle{Max: d.Size}
			p.block.Layout(gtx, local)
			cs := clipRRect(gtx, local, rad)
			call.Add(gtx.Ops)
			cs.Pop()
		})
		box = p.rect
	}
	st.Leave()
	cm.EndCardAt(gtx, box) // the inspect tool: the card is the popup's box
	if !p.hover {
		keyTarget(gtx, p, p.rect)
	}
	return layout.Dimensions{Size: win}
}

func (p *ProfileCard) clicks(gtx layout.Context, u core.User) {
	h := p.h
	if p.avatarBtn.Clicked(gtx) || p.nameBtn.Clicked(gtx) {
		p.Dismiss()
		pfOpenFull(h, u.ID)
		return
	}
	if p.msgBtn.Clicked(gtx) {
		p.Dismiss()
		if pfIsSlackbot(u) {
			return
		}
		if pfIsSelf(h, u.ID) {
			pfSetStatus(h)
		} else {
			pfMessage(h, u.ID)
		}
		return
	}
	if p.huddleBtn.Clicked(gtx) && !p.huddleLocal.Empty() {
		if m := pfHuddleMenuAt(gtx, h, u.ID, p.huddleLocal.Add(p.rect.Min), p.Dismiss); m != nil {
			p.sub = m
			h.ShowOverlay(m)
		}
	}
	if p.vipBtn.Clicked(gtx) {
		pfToggleVIP(h, u)
	}
	if p.moreBtn.Clicked(gtx) {
		items := pfMoreItems(h, u, true, p.Dismiss)
		m := NewMenuOpts(h, items, pfMenuOpts(u.ID, MenuOpts{Anchor: p.moreLocal.Add(p.rect.Min), Side: Below}))
		p.sub = m
		h.ShowOverlay(m)
	}
}

// hoverProps are MemberProfileHoverCard's props: the primary block is the
// header slot, Slack's MemberProfileBaseEntity (ShinigamiEyes appends to
// the header, LocalTime appends the card's time line to the entity), and
// the clock line the LocalTime slot (LastSeen appends "Last seen" in the
// card's context).
func (p *ProfileCard) hoverProps(th *theme.Theme, cl *Colors, u core.User, w int) slackc.Props {
	return slackc.Props{
		"$key":                     p.key,
		"memberId":                 u.ID,
		"closeProfileCard":         p.Dismiss,
		"hideButtons":              p.texty,
		"disableMemberProfileLink": false,
		"shouldStopPropagation":    false,
		"header": slackc.Child("MemberProfileBaseEntity", p.entityProps(u), func(gtx layout.Context, _ slackc.Props) layout.Dimensions {
			return p.header(gtx, th, cl, u, true, w)
		}),
		"localTime": slackc.Child("LocalTime", pfLocalTimeProps(u), func(gtx layout.Context, _ slackc.Props) layout.Dimensions {
			return pfIconLine(gtx, th, cl, "clock", pfLocalTimeLabel(p.h, u, gtx.Now), 15, 22)
		}),
	}
}

// entityProps are MemberProfileBaseEntity's props (the card's primary
// block: avatar, name, presence, pronouns, title, status).
func (p *ProfileCard) entityProps(u core.User) slackc.Props {
	h := p.h
	return slackc.Props{
		"$key":                     p.key + ":entity",
		"memberId":                 u.ID,
		"channelId":                "",
		"deletedHoverCard":         u.Deleted,
		"disableMemberProfileLink": false,
		"onNavigate":               func() { p.Dismiss(); pfOpenFull(h, u.ID) },
	}
}

func pfLocalTimeProps(u core.User) slackc.Props {
	return slackc.Props{"member": slackMember(u), "$key": "localtime:" + u.ID}
}

// content draws the card body at the origin (card coords). pp holds the
// plugin's MemberProfileHoverCard props (nil when unpatched).
//
// Slack's MemberProfileHoverCard (client-boot-shared VoM7): the header
// slot, MemberProfileBaseEntity (banner, avatar, name, presence, title,
// pronouns), then .p-member_profile_hover_card__secondary (border-top,
// padding 0 16 16, a 16px ::before spacer): the custom status, then
// Slackbot's "Built by Slack" row or LocalTime (margin-top 4), then
// MemberProfileButtons (margin-top 12, hidden for Slackbot). The spacer's
// margin collapses with the first child's.
func (p *ProfileCard) content(gtx layout.Context, th *theme.Theme, cl *Colors, u core.User, ok bool, w int, pp slackc.Props) layout.Dimensions {
	pad := dp(gtx, 16)
	var hd layout.Dimensions
	if e, has := pp.Elem("header"); has {
		hd = slackc.LayoutElement(loose(gtx, image.Pt(w, 1<<20)), e)
	} else if ok {
		hd = slackc.RenderLazy(gtx, "MemberProfileBaseEntity", func() slackc.Props { return p.entityProps(u) },
			func(gtx layout.Context, _ slackc.Props) layout.Dimensions { return p.header(gtx, th, cl, u, ok, w) })
	} else {
		hd = p.header(gtx, th, cl, u, ok, w)
	}
	y := hd.Size.Y

	// secondary block
	fill(gtx, image.Rect(0, y, w, y+1), cl.Ring)
	y++
	y += pad // the ::before spacer
	inner := w - 2*pad
	first := true
	margin := func(m int) {
		if !first {
			y += m
		}
		first = false
	}
	if !ok {
		rrect(gtx, image.Rect(pad, y, pad+dp(gtx, 120), y+dp(gtx, 28)), dp(gtx, 4), cl.Selected)
		y += dp(gtx, 28) + pad
		return layout.Dimensions{Size: image.Pt(w, y)}
	}
	// BaseCustomStatus renders nothing without a status emoji (T1ap's
	// resolved emoji is falsy), whatever the text
	if su := pfCardStatusOf(p.h, u, gtx.Now); pfHasStatus(su, gtx.Now) && su.StatusEmoji != "" {
		margin(0)
		d := at(gtx, image.Pt(pad, y), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(inner, 1<<20)}
			return pfCardStatus(gtx, p.h, th, cl, su)
		})
		y += d.Size.Y
	}
	slackbot := pfIsSlackbot(u)
	switch {
	case slackbot:
		margin(0)
		d := at(gtx, image.Pt(pad, y), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(inner, 1<<20)}
			return pfIconLine(gtx, th, cl, "slack-logo", "Built by Slack", 15, 22)
		})
		y += d.Size.Y
	case pfHasClock(u):
		margin(dp(gtx, 4))
		d := at(gtx, image.Pt(pad, y), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(inner, 1<<20)}
			return slotOr(gtx, pp, "localTime", "LocalTime", func() slackc.Props { return pfLocalTimeProps(u) },
				func(gtx layout.Context, _ slackc.Props) layout.Dimensions {
					return pfIconLine(gtx, th, cl, "clock", pfLocalTimeLabel(p.h, u, gtx.Now), 15, 22)
				})
		})
		y += d.Size.Y
	}
	if !slackbot && !p.texty { // MemberProfileHoverCard: q = isSlackbot || hideButtons
		margin(dp(gtx, 12))
		d := at(gtx, image.Pt(pad, y), func(gtx layout.Context) layout.Dimensions {
			return p.buttons(gtx, th, u, inner)
		})
		if !p.moreLocal.Empty() {
			p.moreLocal = p.moreLocal.Add(image.Pt(pad, y))
		}
		if !p.huddleLocal.Empty() {
			p.huddleLocal = p.huddleLocal.Add(image.Pt(pad, y))
		}
		y += d.Size.Y
	}
	y += pad
	return layout.Dimensions{Size: image.Pt(w, y)}
}

// header is MemberProfileBaseEntity's primary block: Slack's
// MemberProfileHoverBanner (pfRoleBanner) across the top, then avatar,
// name, presence, title and pronouns, full card width, paddings
// included.
func (p *ProfileCard) header(gtx layout.Context, th *theme.Theme, cl *Colors, u core.User, ok bool, w int) layout.Dimensions {
	bh := 0
	if ok {
		// MemberProfileBaseEntity's banners: AppExternalTeamBanner for a
		// Slack Connect member, then MemberProfileHoverBanner
		if u.External {
			bh = pfExternalBanner(gtx, p.h, th, cl, p.teamName, p.teamIcon, w).Size.Y
		}
		if label, deact := pfRoleBanner(p.h, u); label != "" {
			func() {
				defer op.Offset(image.Pt(0, bh)).Push(gtx.Ops).Pop()
				bh += srBanner(gtx, th, label, deact, w, cl.Bg).Size.Y
			}()
		}
	}
	defer op.Offset(image.Pt(0, bh)).Push(gtx.Ops).Pop()
	pad := dp(gtx, 16)
	av := dp(gtx, 72)
	colX := pad + av + dp(gtx, 12)
	colW := w - colX - pad
	if colW < 1 {
		colW = 1
	}
	// primary block
	if ok {
		at(gtx, image.Pt(pad, pad), func(gtx layout.Context) layout.Dimensions {
			return clickBox(gtx, &p.avatarBtn, nil, func(gtx layout.Context) layout.Dimensions {
				return avatar(gtx, p.h, pfAvatarURL(u, false), 72)
			})
		})
	} else {
		rrect(gtx, image.Rect(pad, pad, pad+av, pad+av), dp(gtx, 12), cl.Selected)
	}
	// Slack's text column (.c-base_entity__text-contents) has margin:
	// -4px 0 and sits in .c-base_entity--has-avatar's flex row
	// (align-items: center; the avatar is align-self: flex-start): a
	// column shorter than the avatar is centred beside it, a taller one
	// starts 4px above the avatar and may hang 4px below it.
	m4 := dp(gtx, 4)
	m := op.Record(gtx.Ops)
	cd := func() layout.Dimensions {
		gtx := gtx
		gtx.Constraints = layout.Constraints{Max: image.Pt(colW, 1<<20)}
		if !ok {
			return pfSkeleton(gtx, th, cl, p.missing, p.id, colW)
		}
		return p.column(gtx, th, cl, u, colW)
	}()
	colCall := m.Stop()
	inner := cd.Size.Y - 2*m4 // the column's margin box
	top := pad - m4
	if ok && inner < av {
		top += (av - inner) / 2
	}
	func() {
		defer op.Offset(image.Pt(colX, top)).Push(gtx.Ops).Pop()
		colCall.Add(gtx.Ops)
	}()
	if ok {
		p.nameLine, p.dotLine = p.nameLine.Add(image.Pt(colX, bh+top)), p.dotLine.Add(image.Pt(colX, bh+top))
	}
	y := bh + pad + maxInt(av, inner) + pad
	return layout.Dimensions{Size: image.Pt(w, y)}
}

// column is the text column beside the avatar, Slack's
// MemberProfileBaseEntity → BaseEntity (client-boot-shared Se3V and
// 0gdK, build 2c0d02ca130f): .c-base_entity__text-contents (flex
// column) holds text, subtext, metadata in that order:
//
//   - text: the name (.p-member_profile_base_entity__name strong 15px,
//     weight 900, 22px line) and the presence indicator after it;
//   - subtext: the title, a BaseEntitySubtext span. Its className is
//     clsx({baseEntitySubtextStyle: …__title | …__title_deleted}), which
//     only adds the literal class "baseEntitySubtextStyle", so neither
//     title rule applies: it is .c-base_entity__subtext (display:block,
//     color var(--dt_color-content-sec), the card's 15px/22px) with
//     .p-member_profile_base_entity__title--full (white-space: initial:
//     it wraps), in a deactivated member's card too;
//   - metadata: the pronouns, a BaseEntitySubtext span with
//     .p-member_profile_base_entity__pronouns, which comes after
//     .c-base_entity__subtext in client-boot-styles and wins: block,
//     nowrap + ellipsis, font-size 13px, line-height 1.46668 (19.07px),
//     font-weight initial, color rgba(var(--sk_foreground_max), .7). No
//     margin: the metadata is a fragment, not a .c-base_entity__metadata,
//     so `__subtext ~ __metadata {margin-top: 4px}` doesn't match.
//
// BaseEntitySubtext renders nothing for an empty string; any other text
// is a block line (one of only spaces collapses to no height).
func (p *ProfileCard) column(gtx layout.Context, th *theme.Theme, cl *Colors, u core.User, colW int) layout.Dimensions {
	lineH := dp(gtx, 22)
	y := 0
	// name + presence
	nd := at(gtx, image.Pt(0, y), func(gtx layout.Context) layout.Dimensions {
		return pfNameLine(gtx, p.h, th, &p.nameBtn, u, pfRealName(u), 15, 22, 10, colW)
	})
	p.nameLine, p.dotLine = image.Rect(0, 0, nd.Size.X, lineH), image.Rectangle{}
	if pfShowsPresence(u) { // the dot ends the line (pfNameLine), centred in it
		dot := dp(gtx, 10)
		p.dotLine = image.Rect(nd.Size.X-dot, (lineH-dot)/2, nd.Size.X, (lineH-dot)/2+dot)
	}
	y += lineH
	if pfSubtextShown(u.Title) {
		d := at(gtx, image.Pt(0, y), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(colW, 1<<20)}
			return para(gtx, th, 15, 22, theme.Regular, cl.Fg2, u.Title, 0)
		})
		y += maxInt(d.Size.Y, lineH)
	}
	if pfSubtextShown(u.Pronouns) {
		pronH := dp(gtx, pfPronounsLH)
		d := at(gtx, image.Pt(0, y), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(colW, 1<<20)}
			return para(gtx, th, pfPronounsSize, pfPronounsLH, theme.Regular, pfPronounsColor(th, cl), u.Pronouns, 1)
		})
		y += maxInt(d.Size.Y, pronH)
	}
	return layout.Dimensions{Size: image.Pt(colW, maxInt(y, lineH))}
}

// .p-member_profile_base_entity__pronouns: 13px, line-height 1.46668.
const (
	pfPronounsSize = 13
	pfPronounsLH   = 13 * 1.46668
)

// pfPronounsColor is the pronouns' rgba(var(--sk_foreground_max), .7)
// (sk_foreground_max 29,28,29 light, 232,232,232 dark, or a theme's),
// flattened over the card the way Chrome blends.
func pfPronounsColor(th *theme.Theme, cl *Colors) color.NRGBA {
	c := color.NRGBA{R: 0x1d, G: 0x1c, B: 0x1d, A: 0xb3}
	if th != nil && th.Dark {
		c = color.NRGBA{R: 0xe8, G: 0xe8, B: 0xe8, A: 0xb3}
	}
	if th != nil {
		theme.SetColor(th.Tokens, &c, "rgba(var(--sk_foreground_max),0.7)")
	}
	return theme.Over(c, cl.Bg)
}

// pfSubtextShown reports whether a BaseEntitySubtext line draws: it
// renders for any non-empty string, and a block of only collapsible
// white space has no line box. A lone zero-width space is text, so it
// keeps its (blank) line, as in Slack.
func pfSubtextShown(s string) bool {
	return strings.Trim(s, " \t\n\r\f") != ""
}

func (p *ProfileCard) buttons(gtx layout.Context, th *theme.Theme, u core.User, w int) layout.Dimensions {
	p.huddleLocal = image.Rectangle{}
	var specs []pfBtnSpec
	switch {
	case u.Deleted:
		// MemberProfileButtons for a deactivated member: the message button
		// reads "View Message History"; no huddle (renderSecondaryButton
		// returns null) and no VIP.
		specs = []pfBtnSpec{{c: &p.msgBtn, label: "View Message History", lead: "threads"}}
	case pfIsSelf(p.h, u.ID):
		specs = []pfBtnSpec{{c: &p.msgBtn, label: "Set a status", lead: "emoji"}}
	default:
		specs = []pfBtnSpec{
			{c: &p.msgBtn, label: "Message", lead: "threads"},
			{c: &p.huddleBtn, label: "Huddle", lead: "headphones", caret: true, rect: &p.huddleLocal},
		}
		if pfCanToggleVIP(p.h, u) {
			specs = append(specs, pfVipSpec(p.h, u, pfBtnSpec{c: &p.vipBtn}))
		}
	}
	kebab := &p.moreBtn
	if len(specs) > 1 || u.Deleted {
		kebab = nil // Slack's card shows only [Message] [Huddle ▾] [VIP]
	}
	d, kr := pfBtnRow(gtx, th, BtnSmall, specs, kebab, w, false)
	p.moreLocal = kr
	return d
}

// pfIsSlackbot reports whether u is Slackbot (Slack's isSlackbot by id:
// its card says "Built by Slack" and has no buttons).
func pfIsSlackbot(u core.User) bool { return u.ID == "USLACKBOT" }

// pfIsSystemUser is ConnectedPresence's isSystemUser (client-boot Bh6F):
// Slackbot or the Slack system user (USLACK). BasePresence (MSOq) draws
// either as status-slackbot-filled.
func pfIsSystemUser(u core.User) bool { return u.ID == "USLACKBOT" || u.ID == "USLACK" }

// pfRoleBanner is MemberProfileHoverBanner's text (client-boot-shared
// 1onU, build 35b42de8b870): "Workspace Owner" when isOwner, else
// "Workspace Admin" when isAdmin, else "Deactivated account" (deactivated
// true: the archive icon and the dimmed colours). MemberProfileBaseEntity
// (vCze) passes isAdmin = isWorkspaceAdmin and isOwner = ltQJ Jm, which
// read the member's is_admin / is_owner only without account types
// (HQMn hasAccountTypes: Sonic and an enterprise). On Enterprise Grid
// they read state.accountTypes[selfTeamIds.teamId] instead, and that key
// is the org: team.admins.list is never asked for an E… id (HQMn fetch
// skips looksLikeEnterpriseTeamId) and "Set role to match member" (boot-
// render KT) skips members with an enterprise_id, so nothing fills it and
// a Grid card never shows a role. No other role has a label: the
// primary owner is an owner (is_owner), and org admins and owners
// (enterprise_user), guests, external people and bots get none here.
func pfRoleBanner(h Host, u core.User) (label string, deactivated bool) {
	grid := h != nil && h.Core() != nil && h.Core().IsEnterprise()
	switch {
	case !grid && u.IsOwner:
		return i18n.T("team", "Workspace Owner"), false
	case !grid && u.IsAdmin:
		return i18n.T("team", "Workspace Admin"), false
	case u.Deleted:
		return i18n.T("team", "Deactivated account"), true
	}
	return "", false
}

// pfExternalBanner is AppExternalTeamBanner inside the member card
// (.p-member_profile_base_entity__primary .p-app_external_team_banner):
// in the flow, rgba(29,28,29,.04), padding 8, the 20px team icon (radius
// 3, 2px white ring, 8px each side), the team name 13px bold, one line.
// Slack renders it only once the team is known (externalTeam && name).
func pfExternalBanner(gtx layout.Context, h Host, th *theme.Theme, cl *Colors, name, iconURL string, w int) layout.Dimensions {
	if name == "" {
		return layout.Dimensions{}
	}
	pad, ic := dp(gtx, 8), dp(gtx, 20)
	hh := pad + ic + pad
	bg := rgba(0x1d1c1d, 0.04)
	if th != nil && th.Dark {
		bg = rgba(0xe8e8e8, 0.06)
	}
	fill(gtx, image.Rect(0, 0, w, hh), bg)
	x := pad + dp(gtx, 8)
	pfTeamIcon(gtx, h, th, name, iconURL, image.Pt(x, pad), 20, true)
	x += ic + dp(gtx, 8)
	at(gtx, image.Pt(x, pad), func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Constraints{Max: image.Pt(maxInt(1, w-x-pad), ic)}
		return vcenter(gtx, ic, func(gtx layout.Context) layout.Dimensions {
			return text(gtx, th, 13, theme.Bold, cl.Fg, name)
		})
	})
	return layout.Dimensions{Size: image.Pt(w, hh)}
}

// pfCardStatus is the card's custom status: MemberProfileHoverCard's
// BaseCustomStatus (tooltip off, insertTextSpacing; client-boot X/OW,
// build 35b42de8b870) as BaseCustomStatusTooltipContent in
// .p-member_profile_hover_card__status (one line, nowrap, cut with an
// ellipsis). The status emoji (BaseCustomStatusEmoji, 20px by the card's
// .c-emoji rule), then the text 8px after it (margin_left_50) with its own
// :codes: drawn as 20px emoji (BaseCustomStatusText → FormatTextWithEmoji,
// the text unescaped first), every code through the member's
// status_emoji_display_info (core.EmojiDisplayInfo). A code with no
// picture stays text.
func pfCardStatus(gtx layout.Context, h Host, th *theme.Theme, cl *Colors, u core.User) layout.Dimensions {
	maxW := gtx.Constraints.Max.X
	lineH := dp(gtx, 22)
	em := dp(gtx, 20)
	x := 0
	if u.StatusEmoji != "" {
		at(gtx, image.Pt(0, (lineH-em)/2), func(gtx layout.Context) layout.Dimensions {
			return pfStatusEmoji(gtx, h, u, 20)
		})
		x = em
	}
	if u.StatusText == "" {
		return layout.Dimensions{Size: image.Pt(maxW, lineH)}
	}
	x += dp(gtx, 8)
	textRun := func(s string) bool { // false once the line is full
		d := at(gtx, image.Pt(x, 0), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(maxInt(1, maxW-x), lineH)}
			return para(gtx, th, 15, 22, theme.Regular, cl.Fg, s, 1)
		})
		x += d.Size.X
		return x < maxW
	}
	for _, part := range core.StatusTextParts(pfUnescape(u.StatusText), u.StatusEmojiInfo) {
		if x >= maxW {
			break
		}
		if part.Code == "" {
			if !textRun(part.Text) {
				break
			}
			continue
		}
		url := part.URL
		if url == "" {
			url = emojiURL(h, part.Code)
		}
		if url == "" {
			if !textRun(part.Code) {
				break
			}
			continue
		}
		if x+em > maxW { // the emoji doesn't fit: the line ends in its ellipsis
			textRun("…")
			break
		}
		at(gtx, image.Pt(x, (lineH-em)/2), func(gtx layout.Context) layout.Dimensions {
			if img, ok := h.Images().Get(url, em); ok {
				return containImage(gtx, img, image.Pt(em, em))
			}
			return layout.Dimensions{Size: image.Pt(em, em)}
		})
		x += em
	}
	return layout.Dimensions{Size: image.Pt(maxW, lineH)}
}

// pfCardStatusOf is u with BaseCustomStatus's emoji (T1ap) and text
// (fWSH, client-boot build 35b42de8b870): without a preset
// (status_text_canonical), a member in a huddle with no status emoji
// (lxjN isCustomStatusAHuddlesStatus: huddle_state in_a_huddle, its
// expiration ahead, unless huddles_status_ultra is on) shows :headphones:
// and "In a huddle". Others' availability statuses (Xt: their
// dnd_profile_status) aren't loaded.
func pfCardStatusOf(h Host, u core.User, now time.Time) core.User {
	if u.StatusCanonical != "" || !u.Huddle || u.HuddleExpires <= now.Unix() || u.StatusEmoji != "" {
		return u
	}
	if c := h.Core(); c != nil && c.Experiment("huddles_status_ultra") == "on" {
		return u
	}
	u.StatusEmoji, u.StatusEmojiURL, u.StatusText, u.StatusExp = ":headphones:", "", i18n.T("members", "In a huddle"), 0
	u.StatusEmojiInfo = nil
	return u
}

// pfUnescape is lodash's unescape (FormatTextWithEmoji's inputIsEscaped):
// &amp; &lt; &gt; &quot; &#39; back to their characters.
var pfUnescapeR = strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", "\"", "&#39;", "'")

func pfUnescape(s string) string { return pfUnescapeR.Replace(s) }

// pfLocalTimeLabel is Slack's LocalTime text (useProfileMemberLocalTime
// with useAtlasI18nLocalTimeLabels): "3:42 PM local time", or "3:42 PM
// (tomorrow) local time" / "(yesterday)" when the member's date differs
// from the viewer's (the viewer's profile time zone, not the machine's).
func pfLocalTimeLabel(h Host, u core.User, now time.Time) string {
	t := pfInZone(u, now)
	s := clock(t)
	if h != nil && h.Core() != nil {
		me := h.Core().Self()
		if me.TZ != "" || me.TZOffset != 0 {
			mine := pfInZone(me, now)
			ty, tm, td := t.Date()
			my, mm, md := mine.Date()
			a := time.Date(ty, tm, td, 0, 0, 0, 0, time.UTC)
			b := time.Date(my, mm, md, 0, 0, 0, 0, time.UTC)
			switch {
			case a.After(b):
				return s + " (tomorrow) local time"
			case a.Before(b):
				return s + " (yesterday) local time"
			}
		}
	}
	return s + " local time"
}

// pfInZone is now in u's time zone (tz, else its offset).
func pfInZone(u core.User, now time.Time) time.Time {
	if u.TZ != "" {
		if loc, err := time.LoadLocation(u.TZ); err == nil {
			return now.In(loc)
		}
	}
	return now.UTC().Add(time.Duration(u.TZOffset) * time.Second)
}

// ---- Slack boundaries (BasePresence, overflow menu, classes) ----

var (
	pfCardClass     = slackc.Class("p-member_profile_hover_card", "role", "dialog")
	pfPresenceClass = slackc.Class("c-presence", "data-qa", "presence").Tag("span").
			Mods("c-presence--active", "c-presence--away")
	pfVipIconClass = slackc.Class("c-base_icon c-icon", "data-qa", "vip").Tag("svg")
)

// pfMenuOpts puts a member's ⋮ menu inside RimetoMemberProfileOverflowMenu
// (AdminBackend and Nicknames mark that subtree, then append items to its
// MenuFromTemplate).
func pfMenuOpts(memberID string, o MenuOpts) MenuOpts {
	o.Within = "RimetoMemberProfileOverflowMenu"
	o.WithinProps = slackc.Props{"memberId": memberID}
	return o
}

// pfPresenceProps are BasePresence's props for u.
func pfPresenceProps(h Host, u core.User, showText bool) slackc.Props {
	k := "presence:" + u.ID
	if showText {
		k += ":text"
	}
	presence := "away"
	if u.Presence == "active" {
		presence = "active"
	}
	return slackc.Props{
		"$key":      k,
		"userId":    u.ID,
		"presence":  presence,
		"isActive":  presence == "active",
		"isSelf":    pfIsSelf(h, u.ID),
		"showText":  showText,
		"className": "c-presence",
	}
}

// pfPresence draws u's presence (Slack's Presence around BasePresence):
// the dot, plus "Active"/"Away" when showText. rowH > 0 centers it in a
// 20dp column of that height, text 28dp in (the full profile's presence
// row).
func pfPresence(gtx layout.Context, h Host, th *theme.Theme, u core.User, dot float32, showText bool, rowH int) layout.Dimensions {
	props, native := pfPresenceParts(h, th, u, dot, showText, rowH)
	return slackc.RenderLazy(gtx, "Presence", props, native)
}

// pfPresenceParts are Presence's props and native: Presence{showText,
// isActive, isSelf, userId} whose children slot is BasePresence, so a
// context from an ancestor (RimetoProfilePresence) reaches both. Slick's
// LastSeen renders Presence with showText=false plus "Last seen …"; Taut's
// patches BasePresence the same way. Either override hides the text.
func pfPresenceParts(h Host, th *theme.Theme, u core.User, dot float32, showText bool, rowH int) (func() slackc.Props, slackc.Native) {
	show := showText // Presence's showText this frame, after its override
	bpNative := func(gtx layout.Context, p slackc.Props) layout.Dimensions {
		s := show
		if p.Has("showText") {
			s = s && p.Bool("showText")
		}
		return pfPresenceNative(gtx, th, u, dot, s, rowH, p)
	}
	bpProps := func() slackc.Props { return pfPresenceProps(h, u, show) }
	props := func() slackc.Props {
		p := pfPresenceProps(h, u, showText)
		p["$key"] = "presence-outer:" + p.StrOr("$key", "")
		p["children"] = slackc.Child("BasePresence", pfPresenceProps(h, u, showText), bpNative)
		return p
	}
	native := func(gtx layout.Context, p slackc.Props) layout.Dimensions {
		show = showText
		if p.Has("showText") {
			show = p.Bool("showText")
		}
		return childrenOr(gtx, p, "BasePresence", bpProps, bpNative)
	}
	return props, native
}

// pfPresenceNative draws the presence with showText already resolved, and
// honours the isActive override.
func pfPresenceNative(gtx layout.Context, th *theme.Theme, u core.User, dot float32, showText bool, rowH int, p slackc.Props) layout.Dimensions {
	active := u.Presence == "active"
	if p.Has("isActive") {
		active = p.Bool("isActive")
	}
	var mods uint64 = 2
	if active {
		mods = 1
	}
	st := pfPresenceClass.Enter(gtx, 0, mods)
	defer st.Leave()
	if st.Hidden() {
		return layout.Dimensions{}
	}
	return st.Wrap(gtx, func(gtx layout.Context) layout.Dimensions {
		if rowH <= 0 {
			if !showText {
				return pfPresenceGlyph(gtx, th, u, active, dot)
			}
			rowH = dp(gtx, 22)
		}
		cl := colorsOf(th)
		col := dp(gtx, 20)
		d := dp(gtx, dot)
		at(gtx, image.Pt((col-d)/2, (rowH-d)/2), func(gtx layout.Context) layout.Dimensions {
			return pfPresenceGlyph(gtx, th, u, active, dot)
		})
		if !showText {
			return layout.Dimensions{Size: image.Pt(col, rowH)}
		}
		label := "Away"
		if active || pfIsSystemUser(u) { // getPresenceText (MSOq): a system user is "Active"
			label = "Active"
		}
		x := dp(gtx, 28)
		td := at(gtx, image.Pt(x, 0), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(maxInt(1, gtx.Constraints.Max.X-x), rowH)}
			return vcenter(gtx, rowH, func(gtx layout.Context) layout.Dimensions {
				return text(gtx, th, 15, theme.Regular, st.Color(cl.Fg), label)
			})
		})
		return layout.Dimensions{Size: image.Pt(x+td.Size.X, rowH)}
	})
}

// MemberPresence draws u's presence glyph, about dot dp, as Slack's
// ConnectedPresence draws it through Presence and BasePresence (both
// patchable), with no text: the DM foreword's member entity
// (messages/foreword.go) puts it after the member's name.
func MemberPresence(gtx layout.Context, h Host, u core.User, dot float32) layout.Dimensions {
	return pfPresence(gtx, h, h.Theme(), u, dot, false, 0)
}

// pfShowsPresence is MemberProfileBaseEntity's presence rule: everyone
// but a deactivated member. Clack's member card also reaches bots (the
// click card); they have none, but Slackbot does: core marks it a bot,
// while Slack's ConnectedPresence draws it (isSystemUser for USLACKBOT:
// the status-slackbot-filled heart, colored by its presence).
func pfShowsPresence(u core.User) bool {
	return !u.Deleted && (!u.IsBot || pfIsSlackbot(u))
}

// pfPresenceGlyph is BasePresence's icon (getPresenceIconName) at about
// dot dp: the DND glyph when the member's notifications are paused
// (u.DND), Slackbot's and the Slack system user's heart (isSystemUser:
// status-slackbot-filled, drawn whatever its presence), the rounded
// square of an external member or
// guest (status-guest / -filled), else the member circle. Active is
// #2bac76 (c-presence--active), away the hollow gray.
func pfPresenceGlyph(gtx layout.Context, th *theme.Theme, u core.User, active bool, dot float32) layout.Dimensions {
	cl := colorsOf(th)
	col := cl.Away
	if active {
		col = cl.Presence
	}
	if n := pfPresenceIconName(u, active); n == "status-slackbot-filled" || strings.Contains(n, "-dnd") {
		return pfPresenceIcon(gtx, n, dot, col)
	}
	switch {
	case u.External || u.Guest:
		px := dp(gtx, dot*8/9) // an 8-unit square where the circle is 9
		off := (dp(gtx, dot) - px) / 2
		r := image.Rect(off, off, off+px, off+px)
		rad := maxInt(1, px*7/32) // 1.75 of 8
		if active {
			rrect(gtx, r, rad, col)
		} else {
			stroke(gtx, r, rad, maxInt(1, dp(gtx, dot)/6), col)
		}
		return layout.Dimensions{Size: image.Pt(dp(gtx, dot), dp(gtx, dot))}
	}
	return presenceDot(gtx, th, active, dot)
}

// pfPresenceIconName is getPresenceIconName (client-boot MSOq, build
// 35b42de8b870) for u: an external member or a guest (getMemberType "ra"
// / "external") gets status-guest, paused notifications (isDnd) the -dnd
// glyph, which for a member wins over the system users' heart
// (isSystemUser: Slackbot and USLACK, neither of which core ever asks
// dnd.teamInfo about),
// and an active one the -filled glyph. Clack draws a Single-Channel
// Guest ("ura": status-single-channel-guest) as a guest.
func pfPresenceIconName(u core.User, active bool) string {
	name := "status-member"
	switch {
	case u.External || u.Guest:
		name = "status-guest"
	case !u.DND && pfIsSystemUser(u):
		return "status-slackbot-filled"
	}
	if u.DND {
		name += "-dnd"
	}
	if active {
		name += "-filled"
	}
	return name
}

// pfPresenceIcon draws a presence SvgIcon (Slackbot's
// status-slackbot-filled, the DND glyphs) in the dot×dot box the member
// circle fills: BasePresence draws every presence glyph in the same
// 20-unit box, and the circle (status-member-filled) is 9 units across,
// so the icon is dot·20/9 with its centre on the box's.
func pfPresenceIcon(gtx layout.Context, name string, dot float32, col color.NRGBA) layout.Dimensions {
	s := dot * 20 / 9
	d := dp(gtx, dot)
	off := (dp(gtx, s) - d) / 2
	t := op.Offset(image.Pt(-off, -off)).Push(gtx.Ops)
	icons.Get(name)(gtx, unit.Dp(s), col)
	t.Pop()
	return layout.Dimensions{Size: image.Pt(d, d)}
}

// ---- shared profile helpers (card + full profile) ----

// pfBlankCut is spaces plus zero-width characters (ZWSP, ZWNJ, ZWJ, word
// joiner, BOM).
const pfBlankCut = " \t\n\u200b\u200c\u200d\u2060\ufeff"

// pfBlank reports whether s is empty once spaces and zero-width characters
// are trimmed (Hack Club users may have a display name of a lone zero-width space).
func pfBlank(s string) bool {
	return strings.Trim(s, pfBlankCut) == ""
}

// pfRealName is the name MemberProfileBaseEntity shows (vCze: hWCs wg
// getMemberRealName, profile.real_name else the member's real_name, else
// nothing): the hover card and the search people cards print the real
// name whatever the display-name preferences, and a blank one leaves the
// name empty (Karim's U+200B real name: core keeps it "").
func pfRealName(u core.User) string { return u.RealName }

// pfName is the name Slack shows for u, skipping blank display names.
func pfName(u core.User) string {
	switch {
	case !pfBlank(u.Name):
		return u.Name
	case !pfBlank(u.RealName):
		return u.RealName
	case !pfBlank(u.Handle):
		return u.Handle
	}
	return u.ID
}

func pfAvatarURL(u core.User, big bool) string {
	if big && u.Avatar512 != "" {
		return u.Avatar512
	}
	if u.Avatar192 != "" {
		return u.Avatar192
	}
	if u.Avatar512 != "" {
		return u.Avatar512
	}
	return u.Avatar
}

func pfIsSelf(h Host, id string) bool {
	return h.Core() != nil && id != "" && h.Core().Self().ID == id
}

// pfHasClock is LocalTime's (A05L) condition: useProfileMemberLocalTime
// (dD/2) leaves the label empty, and LocalTime renders null, unless the
// member has a tz (getMemberTimezone: not "" or "undefined") or a
// non-zero tz_offset. No is_bot rule: a bot never reaches the member card
// (isApp), and a person with neither field gets no row.
func pfHasClock(u core.User) bool {
	return (u.TZ != "" && u.TZ != "undefined") || u.TZOffset != 0
}

func pfHasStatus(u core.User, now time.Time) bool {
	if pfBlank(u.StatusText) && u.StatusEmoji == "" && u.StatusEmojiURL == "" {
		return false
	}
	return u.StatusExp <= 0 || now.Unix() < u.StatusExp
}

// pfTick repaints at the next minute so local times stay current.
func pfTick(gtx layout.Context) {
	gtx.Execute(op.InvalidateCmd{At: gtx.Now.Truncate(time.Minute).Add(time.Minute)})
}

// pfSubscribe asks core for realtime presence of id (off the UI goroutine;
// it may write to the websocket).
func pfSubscribe(h Host, id string) {
	c := h.Core()
	if c == nil || id == "" {
		return
	}
	run(h, func(context.Context) (struct{}, error) {
		c.SubscribePresence([]string{id})
		return struct{}{}, nil
	}, nil)
}

// pfDNDQueue is each core's members whose DND a presence read claimed
// and no request has taken yet.
var pfDNDQueue struct {
	mu  sync.Mutex
	ids map[*core.App][]string
}

// pfWantDND is a presence read of u's DND (ConnectedPresence's isDnd:
// the hover card, the search people cards, a user group's rows): a stale
// one is claimed (core.ClaimMemberDND) and asked for together with the
// others read meanwhile, one dnd.teamInfo request for the lot
// (fetchAndUpsertDndForUsers batches); the screen repaints when it
// answers.
func pfWantDND(h Host, u core.User, now time.Time) {
	c := h.Core()
	if c == nil || !pfShowsPresence(u) || !c.ClaimMemberDND(u.ID, now) {
		return
	}
	pfDNDQueue.mu.Lock()
	if pfDNDQueue.ids == nil {
		pfDNDQueue.ids = map[*core.App][]string{}
	}
	first := len(pfDNDQueue.ids[c]) == 0
	pfDNDQueue.ids[c] = append(pfDNDQueue.ids[c], u.ID)
	pfDNDQueue.mu.Unlock()
	if !first {
		return // the queued request takes it
	}
	run(h, func(ctx context.Context) (struct{}, error) {
		pfDNDQueue.mu.Lock()
		ids := pfDNDQueue.ids[c]
		delete(pfDNDQueue.ids, c)
		pfDNDQueue.mu.Unlock()
		return struct{}{}, c.LoadMemberDND(ctx, ids)
	}, func(struct{}, error) { h.Invalidate() })
}

// pfEnsure fetches an unknown user and reports whether it arrived.
func pfEnsure(h Host, id string, done func(found bool)) {
	c := h.Core()
	if c == nil {
		return
	}
	run(h, func(ctx context.Context) (struct{}, error) {
		c.EnsureUsers(ctx, []string{id})
		return struct{}{}, nil
	}, func(struct{}, error) {
		_, ok := lookupUser(h, id)
		if done != nil {
			done(ok)
		}
		h.Invalidate()
	})
}

// pfOpenFull opens the full profile pane: Slack's showMemberProfile opens
// RimetoMemberProfileFlexpane (client-profile-view mE6l ProfileView →
// boot-shared 9xzW) in the secondary pane. The ui root sets
// OpenFullProfile; a host without it that has the pane itself (the ui
// root's App.OpenUserProfile) opens it there.
func pfOpenFull(h Host, id string) {
	if id == "" {
		return
	}
	if OpenFullProfile != nil {
		OpenFullProfile(id)
		return
	}
	if o, ok := h.(interface{ OpenUserProfile(userID string) }); ok {
		o.OpenUserProfile(id)
	}
}

// pfViewFiles is the ⋮ menu's "View files" / "View your files":
// navigateToCleanFileBrowser({filters: {from: [id]}}) (boot-shared F50I →
// YLFj), the files browser filtered to what id shared. Clack's files
// browser has no From filter, so this is its search's Files tab with the
// same filter (from:<@id>, search.modules files).
func pfViewFiles(h Host, id string) {
	h.Navigate("search?q=" + url.QueryEscape("from:<@"+id+">") + "&module=" + core.ModFiles)
}

// pfMessage opens (or creates) the DM with id and navigates to it.
func pfMessage(h Host, id string) {
	c := h.Core()
	if c == nil {
		return
	}
	run(h, func(ctx context.Context) (core.Conv, error) {
		return c.OpenDM(ctx, id)
	}, func(cv core.Conv, err error) {
		if err != nil {
			log.Printf("popups: conversations.open: %v", err) // openConversation logs "failed to open conversation" and rethrows: nothing on screen
			return
		}
		if cv.ID != "" {
			h.Navigate("c/" + cv.ID)
		}
	})
}

// pfSetStatus is the self "Set a status" action.
func pfSetStatus(h Host) {
	h.ShowOverlay(NewSetStatusModal(h))
}

// pfMoreItems is the ⋮ menu of the card (withFull adds "View full
// profile") and of the full profile: Slack's RimetoMemberProfileOverflowMenu
// template (gantry-v2-async-client-boot-shared module DqK0, 2026-11-08).
//
//	Copy display name: @<display or real name>      (not for apps)
//	yourself: — View preferences, Account settings ↗ — View your files,
//	          Set yourself away | Set yourself active
//	others:   — View files                          (not for bots)
//	— Copy member ID, Copy link to profile          (clipboard available)
//
// Share contact, Report to Slack, Hide <name>, the passkey item and Sign
// out sit behind workspace settings and experiments Clack doesn't have.
func pfMoreItems(h Host, u core.User, withFull bool, closeCard func()) []MenuItem {
	return pfMoreItemsFor(h, u, withFull, closeCard, false)
}

// pfMoreItemsFor is pfMoreItems; preview is the full profile's "View as"
// (RimetoMemberProfileOverflowMenu: isProfilePreview drops your own
// items, so your profile gets the menu others see).
func pfMoreItemsFor(h Host, u core.User, withFull bool, closeCard func(), preview bool) []MenuItem {
	id := u.ID
	var items []MenuItem
	if withFull {
		items = append(items, MenuItem{Label: "View full profile", Do: func() {
			if closeCard != nil {
				closeCard()
			}
			pfOpenFull(h, id)
		}}.In(nsProfile), Sep())
	}
	sep := func() {
		if n := len(items); n > 0 && !items[n-1].Separator {
			items = append(items, Sep())
		}
	}
	if mention := pfMentionName(u); mention != "" && !u.IsBot {
		items = append(items, MenuItem{Key: "copy_display_name", Label: nsProfile.T("Copy display name: @{displayName}", "displayName", mention), DoCtx: func(gtx layout.Context) {
			copyText(gtx, mention)
			h.Toast("Display name copied")
		}})
	}
	files := func(label string) MenuItem {
		return MenuItem{Label: label, Do: func() {
			if closeCard != nil {
				closeCard()
			}
			pfViewFiles(h, id)
		}}.In(nsProfile)
	}
	if pfIsSelf(h, id) && !preview {
		sep()
		items = append(items,
			MenuItem{Label: "View preferences", Do: actPreferences(h)}.In(nsProfile),
			MenuItem{Label: "Account settings", External: true, Do: func() {
				openurl.OpenExternal("https://" + teamDomain(h) + ".slack.com/account/settings")
			}}.In(nsProfile),
			Sep(),
			files("View your files"),
		)
		if u.Presence == "away" {
			items = append(items, MenuItem{Label: "Set yourself active", Do: func() {
				actDo(h, "You're set to active", func(ctx context.Context, a *core.App) error { return a.SetPresence(ctx, "auto") })
			}})
		} else {
			items = append(items, MenuItem{Label: "Set yourself away", Do: func() {
				actDo(h, "You're set to away", func(ctx context.Context, a *core.App) error { return a.SetPresence(ctx, "away") })
			}}.In(nsProfile))
		}
	} else if (!u.IsBot || pfIsSlackbot(u)) && u.ID != "USLACK" { // oGjw: none for isProfileOnlyUser or iXFk
		sep()
		items = append(items, files("View files"))
	}
	sep()
	items = append(items,
		MenuItem{Label: "Copy member ID", DoCtx: func(gtx layout.Context) {
			copyText(gtx, id)
			h.Toast("Member ID copied")
		}}.In(nsProfile),
		MenuItem{Label: "Copy link to profile", DoCtx: func(gtx layout.Context) {
			copyText(gtx, "https://"+teamDomain(h)+".slack.com/team/"+id)
			h.Toast("Link copied")
		}}.In(nsProfile),
	)
	return items
}

// pfMentionName is getMemberMentionName: the display name, else the real
// name ("" when both are blank).
func pfMentionName(u core.User) string {
	switch {
	case !pfBlank(u.Name):
		return u.Name
	case !pfBlank(u.RealName):
		return u.RealName
	}
	return ""
}

// pfImage draws url as a size-dp square with corner radius rad dp.
func pfImage(gtx layout.Context, h Host, url string, size, rad float32) layout.Dimensions {
	px := dp(gtx, size)
	sz := image.Pt(px, px)
	r := dp(gtx, rad)
	if url != "" {
		if img, ok := h.Images().Get(url, px); ok {
			return theme.Image(gtx, img, sz, r)
		}
	}
	rrect(gtx, image.Rectangle{Max: sz}, r, colorsOf(h.Theme()).Selected)
	return layout.Dimensions{Size: sz}
}

// pfNameLine draws the bold name (clickable via c) and the presence
// indicator after it, within maxW. MemberProfileBaseEntity's name link
// holds the name, a no-break space and the presence, so a blank name
// (an empty real name) still leaves the space and the indicator, and the
// link over them. The indicator reads the member's DND as it is now (the
// lists hold users read before dnd.teamInfo answered).
func pfNameLine(gtx layout.Context, h Host, th *theme.Theme, c *widget.Clickable, u core.User, name string, size, lh, dot float32, maxW int) layout.Dimensions {
	cl := colorsOf(th)
	lineH := dp(gtx, lh)
	// unknown presence draws the hollow ring, like Slack; a deactivated
	// member has none (MemberProfileBaseEntity: !isDeactivated)
	hasDot := pfShowsPresence(u)
	reserve, gap := 0, dp(gtx, 6)
	if hasDot {
		reserve = dp(gtx, dot) + gap
		if a := h.Core(); a != nil {
			u.DND = a.MemberInDND(u.ID, gtx.Now)
		}
	}
	nameMax := maxInt(1, maxW-reserve)
	blank := pfBlank(name)
	var nd layout.Dimensions
	switch {
	case blank && c != nil && hasDot: // the link is the space and the indicator
		nd = clickBox(gtx, c, nil, func(gtx layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(reserve, lineH)}
		})
		nd.Size.X = 0
	case blank: // nothing to draw
	case c != nil:
		nd = clickBox(gtx, c, nil, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(nameMax, lineH)}
			return para(gtx, th, size, lh, theme.Black, cl.Fg, name, 1)
		})
	default:
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(nameMax, lineH)}
		nd = para(g, th, size, lh, theme.Black, cl.Fg, name, 1)
	}
	x := nd.Size.X
	if hasDot {
		x += gap // the no-break space, after an empty name too
		d := at(gtx, image.Pt(x, (lineH-dp(gtx, dot))/2), func(gtx layout.Context) layout.Dimensions {
			return pfPresence(gtx, h, th, u, dot, false, 0)
		})
		x += maxInt(d.Size.X, dp(gtx, dot))
	}
	return layout.Dimensions{Size: image.Pt(x, lineH)}
}

// pfStatusEmoji draws u's status emoji (custom URL first) at size dp.
func pfStatusEmoji(gtx layout.Context, h Host, u core.User, size float32) layout.Dimensions {
	if u.StatusEmojiURL != "" {
		px := dp(gtx, size)
		sz := image.Pt(px, px)
		if img, ok := h.Images().Get(u.StatusEmojiURL, px); ok {
			return containImage(gtx, img, sz)
		}
		return layout.Dimensions{Size: sz}
	}
	return emojiImage(gtx, h, u.StatusEmoji, size)
}

// pfStatusText is a status text drawn wrapped: its :codes: as emoji.
type pfStatusText struct {
	doc richtext.Doc
	v   *richview.View
}

// pfStatusDoc is a status text through BaseCustomStatusText's
// FormatTextWithEmoji, as pfCardStatus draws it.
func pfStatusDoc(h Host, u core.User) richtext.Doc {
	var sp []richtext.Span
	for _, part := range core.StatusTextParts(pfUnescape(u.StatusText), u.StatusEmojiInfo) {
		url := part.URL
		if part.Code != "" && url == "" {
			url = emojiURL(h, part.Code)
		}
		if part.Code != "" && url != "" {
			sp = append(sp, richtext.Span{Kind: richtext.Emoji, ID: strings.Trim(part.Code, ":"), URL: url})
			continue
		}
		sp = append(sp, richtext.Span{Kind: richtext.Text, Text: part.Text + part.Code})
	}
	return richtext.Doc{Blocks: []richtext.Block{{Kind: richtext.Paragraph, Spans: sp}}}
}

func (s *pfStatusText) layout(gtx layout.Context, h Host, th *theme.Theme, cl *Colors, u core.User, size, lh float32) layout.Dimensions {
	var st *richview.Style
	if RichStyle != nil {
		st = RichStyle(h)
	}
	if st == nil {
		return para(gtx, th, size, lh, theme.Regular, cl.Fg, pfUnescape(u.StatusText), 0)
	}
	if d := pfStatusDoc(h, u); s.v == nil || !reflect.DeepEqual(d, s.doc) {
		s.doc, s.v = d, richview.New(d, richview.Options{NoHoverCards: true})
	}
	return s.v.Layout(gtx, st, topicHandler{h})
}

// pfStatusLine draws status emoji + wrapping status text.
func pfStatusLine(gtx layout.Context, s *pfStatusText, h Host, th *theme.Theme, cl *Colors, u core.User, size, lh, emoji float32) layout.Dimensions {
	maxW := gtx.Constraints.Max.X
	lineH := dp(gtx, lh)
	x := 0
	if u.StatusEmoji != "" || u.StatusEmojiURL != "" {
		at(gtx, image.Pt(0, (lineH-dp(gtx, emoji))/2), func(gtx layout.Context) layout.Dimensions {
			return pfStatusEmoji(gtx, h, u, emoji)
		})
		x = dp(gtx, emoji) + dp(gtx, 6)
	}
	hgt := lineH
	if !pfBlank(u.StatusText) {
		d := at(gtx, image.Pt(x, 0), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(maxInt(1, maxW-x), 1<<20)}
			return s.layout(gtx, h, th, cl, u, size, lh)
		})
		hgt = maxInt(hgt, d.Size.Y)
	}
	return layout.Dimensions{Size: image.Pt(maxW, hgt)}
}

// pfIconLine draws a 20px icon (#454447) and text 8px after it.
func pfIconLine(gtx layout.Context, th *theme.Theme, cl *Colors, name, s string, size, lh float32) layout.Dimensions {
	maxW := gtx.Constraints.Max.X
	lineH := dp(gtx, lh)
	at(gtx, image.Pt(0, (lineH-dp(gtx, 20))/2), func(gtx layout.Context) layout.Dimensions {
		return icon(gtx, name, 20, cl.Fg2)
	})
	x := dp(gtx, 28)
	d := at(gtx, image.Pt(x, 0), func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Constraints{Max: image.Pt(maxInt(1, maxW-x), lineH)}
		return para(gtx, th, size, lh, theme.Regular, cl.Fg, s, 1)
	})
	return layout.Dimensions{Size: image.Pt(x+d.Size.X, lineH)}
}

// pfSkeleton is the loading state of the text column.
func pfSkeleton(gtx layout.Context, th *theme.Theme, cl *Colors, missing bool, id string, w int) layout.Dimensions {
	if missing {
		para(gtx, th, 15, 22, theme.Black, cl.Fg, "Unknown user", 1)
		at(gtx, image.Pt(0, dp(gtx, 22)), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(w, dp(gtx, 22))}
			return para(gtx, th, 15, 22, theme.Regular, cl.Fg2, id, 1)
		})
		return layout.Dimensions{Size: image.Pt(w, dp(gtx, 44))}
	}
	r := dp(gtx, 4)
	rrect(gtx, image.Rect(0, dp(gtx, 4), w*3/5, dp(gtx, 18)), r, cl.Selected)
	rrect(gtx, image.Rect(0, dp(gtx, 30), w*9/10, dp(gtx, 42)), r, cl.Selected)
	rrect(gtx, image.Rect(0, dp(gtx, 50), w*2/3, dp(gtx, 62)), r, cl.Selected)
	return layout.Dimensions{Size: image.Pt(w, dp(gtx, 72))}
}

// ---- buttons with a trailing caret, laid out in rows ----

// pfBtnSpec is one labeled button of a row.
type pfBtnSpec struct {
	c     *widget.Clickable
	label string
	lead  string // icon before the label
	caret bool   // chevron-down after the label
	vip   bool   // the VIP button (its icon is svg[data-qa="vip"])
	// selected is the VIP button on a VIP
	// (.p-member_profile_buttons__button--vip_selected: --dt_color-ctr-sec)
	selected bool
	rect     *image.Rectangle // set to the button's rect in the row (pfBtnRow)
}

type pfBtnMetrics struct {
	h, fs, rad, isz, csz, pad float32
}

func pfMetrics(size BtnSize) pfBtnMetrics {
	if size == BtnMedium {
		return pfBtnMetrics{h: 36, fs: 15, rad: 8, isz: 18, csz: 14, pad: 12}
	}
	return pfBtnMetrics{h: 28, fs: 13, rad: 4, isz: 16, csz: 12, pad: 8}
}

// pfBtnParts returns content width (icon + label) and the caret reserve.
func pfBtnParts(gtx layout.Context, th *theme.Theme, m pfBtnMetrics, s pfBtnSpec) (iw, tw, cw int) {
	tw = textW(gtx, th, m.fs, theme.Bold, s.label)
	if s.lead != "" {
		iw = dp(gtx, m.isz) + dp(gtx, 4)
	}
	if s.caret {
		cw = dp(gtx, 6) + dp(gtx, m.csz)
	}
	return iw, tw, cw
}

func pfBtnNatural(gtx layout.Context, th *theme.Theme, m pfBtnMetrics, s pfBtnSpec) int {
	iw, tw, cw := pfBtnParts(gtx, th, m, s)
	return iw + tw + cw + 2*dp(gtx, m.pad)
}

// pfBtn draws an outline button of width w px: icon + label centered (in
// the space left of the caret when the button is at natural width), caret
// at the right edge.
func pfBtn(gtx layout.Context, th *theme.Theme, size BtnSize, s pfBtnSpec, w int) layout.Dimensions {
	cl := colorsOf(th)
	m := pfMetrics(size)
	iw, tw, cw := pfBtnParts(gtx, th, m, s)
	pad := dp(gtx, m.pad)
	hh := dp(gtx, m.h)
	sz := image.Pt(w, hh)
	return s.c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		r := image.Rectangle{Max: sz}
		rad := dp(gtx, m.rad)
		bg := cl.BtnBg
		if s.c.Hovered() {
			bg = cl.BtnHover
		}
		if s.selected {
			bg = rgb(0xf8f8f8) // --dt_color-ctr-sec
			if th != nil && th.Dark {
				bg = rgb(0x212428)
			}
		}
		rrect(gtx, r, rad, cl.BtnBorder)
		rrect(gtx, r.Inset(border1(gtx)), maxInt(0, rad-border1(gtx)), bg)
		nat := iw + tw + cw + 2*pad
		x := pad + (w-nat)/2 // natural: icon, label and caret centered as a group
		cx := x + iw + tw + dp(gtx, 6)
		if s.caret && w > nat {
			// stretched: label centered on the button, caret at the right
			x = (w - iw - tw) / 2
			cx = w - pad - dp(gtx, m.csz)
		}
		if x < pad {
			x = pad
		}
		if s.lead != "" {
			at(gtx, image.Pt(x, (hh-dp(gtx, m.isz))/2), func(gtx layout.Context) layout.Dimensions {
				if !s.vip {
					return icon(gtx, s.lead, m.isz, cl.Fg)
				}
				st := pfVipIconClass.Enter(gtx, 0, 0)
				defer st.Leave()
				if st.Hidden() {
					return layout.Dimensions{}
				}
				return st.Wrap(gtx, func(gtx layout.Context) layout.Dimensions {
					return icon(gtx, s.lead, m.isz, st.Color(cl.Fg))
				})
			})
			x += iw
		}
		lw := minInt(tw, maxInt(1, w-x-pad-cw))
		at(gtx, image.Pt(x, 0), func(gtx layout.Context) layout.Dimensions {
			return vcenter(exact(gtx, image.Pt(lw, hh)), hh, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min = image.Point{}
				return text(gtx, th, m.fs, theme.Bold, cl.Fg, s.label)
			})
		})
		if s.caret {
			at(gtx, image.Pt(cx, (hh-dp(gtx, m.csz))/2), func(gtx layout.Context) layout.Dimensions {
				return icon(gtx, "chevron-down", m.csz, cl.Fg)
			})
		}
		pointerCursor(gtx, sz)
		return layout.Dimensions{Size: sz}
	})
}

// pfBtnRow lays out specs then a square kebab button across width w (gap
// 8). equal gives every labeled button the same width (full profile);
// otherwise natural widths share the leftover space (card). It returns the
// row size and the kebab's rect in row coords.
func pfBtnRow(gtx layout.Context, th *theme.Theme, size BtnSize, specs []pfBtnSpec, kebab *widget.Clickable, w int, equal bool) (layout.Dimensions, image.Rectangle) {
	m := pfMetrics(size)
	hh := dp(gtx, m.h)
	gap := dp(gtx, 8)
	var widths [4]int
	n := minInt(len(specs), len(widths))
	avail := w - hh - gap*n
	if kebab == nil {
		avail = w - gap*(n-1)
	}
	sum := 0
	for i := 0; i < n; i++ {
		widths[i] = pfBtnNatural(gtx, th, m, specs[i])
		sum += widths[i]
	}
	if n > 0 {
		if equal {
			for i := 0; i < n; i++ {
				widths[i] = maxInt(hh, avail/n)
			}
		} else if sum > avail {
			// Shrink proportionally to natural width so narrow buttons (e.g.
			// "VIP") don't steal space from wider ones (e.g. "Huddle ▾").
			used := 0
			for i := 0; i < n; i++ {
				widths[i] = maxInt(hh, widths[i]*avail/sum)
				used += widths[i]
			}
			if rem := avail - used; rem > 0 {
				widths[0] += rem
			}
		} else {
			extra := (avail - sum) / n
			for i := 0; i < n; i++ {
				widths[i] += extra
			}
		}
	}
	x := 0
	for i := 0; i < n; i++ {
		s := specs[i]
		bw := widths[i]
		at(gtx, image.Pt(x, 0), func(gtx layout.Context) layout.Dimensions {
			return pfBtn(gtx, th, size, s, bw)
		})
		if s.rect != nil {
			*s.rect = image.Rect(x, 0, x+bw, hh)
		}
		x += bw + gap
	}
	if kebab == nil {
		return layout.Dimensions{Size: image.Pt(w, hh)}, image.Rectangle{}
	}
	kr := image.Rect(x, 0, x+hh, hh)
	at(gtx, kr.Min, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Constraints{Max: image.Pt(hh, hh)}
		return Button(gtx, th, kebab, BtnOutline, size, "", "kebab", 0)
	})
	return layout.Dimensions{Size: image.Pt(maxInt(w, kr.Max.X), hh)}, kr
}
