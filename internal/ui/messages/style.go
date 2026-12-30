package messages

import (
	"image"
	"image/color"
	"sync"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

func rgb(v uint32) color.NRGBA {
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 255}
}

func rgba(v uint32, a float32) color.NRGBA {
	c := rgb(v)
	c.A = uint8(a*255 + 0.5)
	return c
}

// colors are the message-pane colors measured from the 2026 client.
type colors struct {
	// raw is the see-through fills drawn inside a row (a reaction pill, a
	// badge) as their rgba, before flatten pre-blended them over the pane
	// (zero where one is opaque): a row over a fill of its own (the jump
	// highlight, the hover) blends that over it instead (row.seeFill), as
	// Slack's rgba fills do
	raw                                          rowSee
	Bg, Hover, Text, Text2, Text3                color.NRGBA
	Edited, PinIcon, Muted70, TimeSystem         color.NRGBA
	Pinned, PinnedHover, Highlight, ActiveThread color.NRGBA
	CustomTint                                   color.NRGBA // .c-message_kit__background--labels--custom_response
	Important                                    color.NRGBA // --dt_color-content-imp (the reply bar's Unread)
	BadgeBg, BadgeText                           color.NRGBA
	// the deleted message's square and its trash glyph
	// (.c-message_kit__tombstone__icon: rgba(fg_low,.13) under
	// rgba(fg_high,.5), the glyph blended over the square)
	TombBg, TombGlyph                  color.NRGBA
	ReactBg, ReactHoverBorder          color.NRGBA
	ReactSelfBg, ReactSelfHoverBg      color.NRGBA
	ReactSelfBorder, ReactSelfText     color.NRGBA
	Link, NewLine, DayLine, PillBorder color.NRGBA
	// .c-message_actions__button (client-boot-styles cf726c4f): the icon
	// rgba(var(--sk_foreground_max_solid)), and under the pointer
	// rgba(var(--sk_foreground_min), .04) behind
	// rgba(var(--sk_primary_foreground)); the theme's values (kit.css
	// .sk-client-theme--light / --dark): 97,96,97 · 29,28,29 · 29,28,29 and
	// 171,171,173 · 232,232,232 · 209,210,211 (flatten pre-blends the
	// background over the pane, as the toolbar's card is)
	Shadow, ToolbarIcon, ToolbarHoverBg, ToolbarHoverIcon color.NRGBA
	Tooltip, TooltipText, Skeleton                        color.NRGBA
	ThreadBorder, ThreadBg, JumpBg                        color.NRGBA
	JumpText, FailedText, BorderStrong                    color.NRGBA
	SystemText, HeaderBorder, CloseHover                  color.NRGBA
	Editing, ScrollThumb, ScrollThumbHover, Selection     color.NRGBA
	// huddle messages (huddle_msg.go): the live system icon
	// (content-hgl-2), Join Huddle (c-button--primary: base-inv-hgl-2 and
	// its -hover overlay), HuddleMsgAvatar's tile (rgba(fg_low,.13), live
	// jade-60), the LIVE badge (jade-90 / dark jade-80 under jade-0) and
	// the missed tile and badge (base-imp under content-imp)
	HuddleLive, HuddleJoin, HuddleJoinHover    color.NRGBA
	HuddleTile, HuddleTileLive, HuddleMissedBg color.NRGBA
	HuddleLiveBadge, HuddleLiveBadgeText       color.NRGBA
	// find in thread's bar (thread_find.go): its match count and the
	// input's placeholder (--dt_color-content-ter) and its border
	// (--dt_color-otl-ter)
	FindMuted, FindBorder color.NRGBA
	// MissingText's bar for a member core can't name (missing_member.go):
	// .c-missing_text--unknown's --dt_color-base-ter and --non-existent's
	// rgb(--sk_foreground_low_solid) border
	Missing, MissingLine color.NRGBA
	// .c-avatar--no_image: rgba(var(--sk_foreground_low_solid), 1), the
	// avatar of a member with no picture to draw yet (paintAvatar)
	NoImage color.NRGBA
}

var lightColors = colors{
	Bg: rgb(0xffffff), Hover: rgb(0xf8f8f8), Text: rgb(0x1d1c1d), Text2: rgb(0x616061), Text3: rgb(0x454447),
	Edited: rgb(0x868686), PinIcon: rgb(0xe8912d), Muted70: rgba(0x1d1c1d, 0.7), TimeSystem: rgb(0x5e5d60),
	Pinned: rgba(0xf2c744, 0.1), PinnedHover: rgba(0xf2c744, 0.14), Highlight: rgba(0xf2c744, 0.2),
	// CustomTint is #1d9bd11a in both modes
	CustomTint: rgba(0x1d9bd1, 0x1a/255.0), BadgeBg: rgba(0x1d1c1d, 0.06), BadgeText: rgb(0x454447), Important: rgb(0xc01343),
	TombBg: rgba(0x1d1c1d, 0.13), TombGlyph: rgba(0x1d1c1d, 0.5),
	ReactBg: rgba(0x1d1c1d, 0.06), ReactHoverBorder: rgb(0x7c7a7f),
	// .c-reaction--reacted(:hover): base-hgl-1, content-hgl-1 bold and a
	// 1px base-inv-hgl-1 ring; hover changes nothing
	ReactSelfBg: rgb(0xe3f8ff), ReactSelfHoverBg: rgb(0xe3f8ff),
	ReactSelfBorder: rgb(0x1264a3), ReactSelfText: rgb(0x1264a3),
	Link: rgb(0x1264a3), NewLine: rgb(0xe01e5a), DayLine: rgb(0xdddddd), PillBorder: rgba(0x1d1c1d, 0.13),
	Shadow: rgba(0x000000, 0.08), ToolbarIcon: rgb(0x616061), ToolbarHoverBg: rgba(0x1d1c1d, 0.04), ToolbarHoverIcon: rgb(0x1d1c1d),
	Tooltip: theme.LightPalette.Tooltip, TooltipText: theme.LightPalette.TooltipText, Skeleton: rgb(0xeaeaea), // theme/tooltip.go
	ThreadBorder: rgba(0x1d1c1d, 0.13), ThreadBg: rgb(0xffffff), JumpBg: rgb(0x1264a3),
	JumpText: rgb(0xffffff), FailedText: rgb(0xe01e5a), BorderStrong: rgba(0x1d1c1d, 0.3),
	// .c-scrollbar__bar: rgba(var(--sk_primary_foreground), .52), the same
	// under the pointer (hover only shows it)
	Editing: rgba(0xf2c744, 0.2), ScrollThumb: rgba(0x1d1c1d, 0.52), ScrollThumbHover: rgba(0x1d1c1d, 0.52), Selection: rgba(0x1d9bd1, 0.3),
	SystemText: rgb(0x454447), HeaderBorder: rgba(0x1d1c1d, 0.13), CloseHover: rgba(0x1d1c1d, 0.06),
	HuddleLive: rgb(0x007a5a), HuddleJoin: rgb(0x007a5a), HuddleJoinHover: rgba(0x0a4032, 0x21/255.0),
	HuddleTile: rgba(0x1d1c1d, 0.13), HuddleTileLive: rgb(0x178f65), HuddleMissedBg: rgb(0xffe8ef),
	HuddleLiveBadge: rgb(0x0c5340), HuddleLiveBadgeText: rgb(0xffffff),

	// --dt_color-base-hgl-3 (slack-kit-gantry-v2-styles): the selected thread root (active_thread.go)
	ActiveThread: rgb(0xfffae0),

	FindMuted: rgb(0x5e5d60), FindBorder: rgba(0x5e5d60, 0x21/255.0),

	Missing: rgb(0xeaeaea), MissingLine: rgb(0xdddddd), NoImage: rgb(0xdddddd),
}

var darkColors = colors{
	Bg: rgb(0x1a1d21), Hover: rgb(0x222529), Text: rgb(0xf8f8f8), // --dt_color-content-pry (sender names)
	Text2: rgb(0xababad), Text3: rgb(0xd1d2d3),
	Edited: rgb(0x868686), PinIcon: rgb(0xe8912d), Muted70: rgba(0xe8e8e8, 0.7), TimeSystem: rgb(0xababad),
	Pinned: rgba(0xf2c744, 0.1), PinnedHover: rgba(0xf2c744, 0.14), Highlight: rgba(0xf2c744, 0.2), // no dark override of #f2c74433
	CustomTint: rgba(0x1d9bd1, 0x1a/255.0), BadgeBg: rgba(0xe8e8e8, 0.13), BadgeText: rgba(0xe8e8e8, 0.7), Important: rgb(0xde678a),
	TombBg: rgba(0xe8e8e8, 0.13), TombGlyph: rgba(0xe8e8e8, 0.5),
	ReactBg: rgba(0xe8e8e8, 0.06), ReactHoverBorder: rgba(0xe8e8e8, 0.3),
	// .sk-client-theme--dark .c-reaction--reacted: a solid base-inv-hgl-1
	// pill, no ring, content-pry text (bold), the same under the pointer
	ReactSelfBg: rgb(0x0a77a7), ReactSelfHoverBg: rgb(0x0a77a7),
	ReactSelfBorder: color.NRGBA{}, ReactSelfText: rgb(0xf8f8f8),
	Link: rgb(0x1d9bd1), NewLine: rgb(0xe01e5a), DayLine: rgba(0xe8e8e8, 0.13), PillBorder: rgba(0xe8e8e8, 0.13),
	Shadow: rgba(0x000000, 0.3), ToolbarIcon: rgb(0xababad), ToolbarHoverBg: rgba(0xe8e8e8, 0.04), ToolbarHoverIcon: rgb(0xd1d2d3),
	Tooltip: theme.DarkPalette.Tooltip, TooltipText: theme.DarkPalette.TooltipText, Skeleton: rgb(0x2c2d30), // theme/tooltip.go
	ThreadBorder: rgba(0xe8e8e8, 0.13), ThreadBg: rgb(0x1a1d21), JumpBg: rgb(0x1d9bd1),
	JumpText: rgb(0xffffff), FailedText: rgb(0xe01e5a), BorderStrong: rgba(0xe8e8e8, 0.3),
	// .c-scrollbar__bar over the dark theme's sk_primary_foreground
	// (209, 210, 211)
	Editing: rgba(0xf2c744, 0.14), ScrollThumb: rgba(0xd1d2d3, 0.52), ScrollThumbHover: rgba(0xd1d2d3, 0.52), Selection: rgba(0x1d9bd1, 0.4),
	SystemText: rgb(0xababad), HeaderBorder: rgba(0xe8e8e8, 0.13), CloseHover: rgba(0xe8e8e8, 0.06),
	HuddleLive: rgb(0x3daa7c), HuddleJoin: rgb(0x177e56), HuddleJoinHover: rgba(0xd8f5e9, 0x14/255.0),
	HuddleTile: rgba(0xe8e8e8, 0.13), HuddleTileLive: rgb(0x3daa7c), HuddleMissedBg: rgb(0x300005),
	HuddleLiveBadge: rgb(0x8dd2b5), HuddleLiveBadgeText: rgb(0x05241b),

	// --dt_color-base-hgl-3, dark
	ActiveThread: rgb(0x2f1e00),

	FindMuted: rgb(0x9a9b9e), FindBorder: rgba(0x797c81, 0x4d/255.0),

	Missing: rgb(0x212428), MissingLine: rgb(0x35373b), NoImage: rgb(0x35373b),
}

func colorsFor(th *theme.Theme) *colors {
	flatOnce.Do(func() {
		lightFlat, darkFlat = flatten(lightColors), flatten(darkColors)
	})
	if c := themedColors(th); c != nil {
		return c
	}
	if th.Dark {
		return &darkFlat
	}
	return &lightFlat
}

var (
	flatOnce            sync.Once
	lightFlat, darkFlat colors
)

// rowSee is colors' see-through fills before flatten (colors.raw).
type rowSee struct {
	BadgeBg, ReactBg, ReactSelfBg, ReactSelfHoverBg, TombBg, HuddleTile color.NRGBA
}

// flatten pre-blends the translucent row/pill fills over the pane color in
// sRGB, the way browsers composite CSS rgba(). Gio blends in linear light,
// which makes e.g. rgba(242,199,68,.1) on the dark pane look far brighter
// than Slack's.
func flatten(c colors) colors {
	bg := c.Bg
	for _, p := range []struct{ fill, raw *color.NRGBA }{{&c.BadgeBg, &c.raw.BadgeBg}, {&c.ReactBg, &c.raw.ReactBg},
		{&c.ReactSelfBg, &c.raw.ReactSelfBg}, {&c.ReactSelfHoverBg, &c.raw.ReactSelfHoverBg}, {&c.TombBg, &c.raw.TombBg},
		{&c.HuddleTile, &c.raw.HuddleTile}} {
		*p.raw = color.NRGBA{}
		if p.fill.A > 0 && p.fill.A < 255 {
			*p.raw = *p.fill
		}
	}
	for _, p := range []*color.NRGBA{&c.Hover, &c.Pinned, &c.PinnedHover, &c.Highlight, &c.Editing, &c.CustomTint,
		&c.BadgeBg, &c.ReactBg, &c.ReactSelfBg, &c.ReactSelfHoverBg, &c.TombBg, &c.ToolbarHoverBg, &c.CloseHover,
		&c.DayLine, &c.PillBorder, &c.ThreadBorder, &c.HeaderBorder, &c.BorderStrong, &c.ReactHoverBorder, &c.Muted70, &c.HuddleTile,
		&c.FindBorder} {
		*p = richview.Over(*p, bg)
	}
	// the scrollbar's bar stays see-through (over rows, images, the
	// hover), its alpha such that over the pane it lands where Slack's
	// sRGB blend does
	c.ScrollThumb = theme.LinearAlpha(c.ScrollThumb, bg)
	c.ScrollThumbHover = theme.LinearAlpha(c.ScrollThumbHover, bg)
	return c
}

// metrics are the row geometry in dp, from Slack's CSS (bv1-13, 2026-11-08):
//
//   - channel rows: .p-message_pane_message__message .c-message_kit__gutter
//     { padding: 8px 20px } (chanPadX, content at 20+36+8 = 64)
//   - thread rows: .c-message_kit__thread_message .c-message_kit__gutter
//     { padding: 8px 24px 8px 16px }, root padding-top 20 (padX, contentX)
//   - .c-message_kit__gutter__right { margin: -12px -8px -16px -16px;
//     padding: 8px 8px 8px 16px }: the column starts 4px below the row top
//     and adds nothing below; .c-message_kit__blocks--rich_text
//     { margin-bottom: 4px } (bodyMarginBottom). A one-line continuation
//     row is 4 + 22 + 4 = 30, a header row max(4+22+22+4, 8+36+8) = 52.
var mt = struct {
	padX, avatar, gap, contentX   float32
	chanPadX, chanContentX        float32
	headPadTop, padTop, padBottom float32
	nameLine, bodyMarginBottom    float32
	tsGap, badgeGap               float32
	reactH, reactGap, reactTop    float32
	reactEmoji, reactBottom       float32
	threadH, threadAvatar         float32
	dayH, dayPillH, unreadH       float32
	toolbarBtn, toolbarPad        float32
	toolbarTop, toolbarRight      float32
	statusEmoji                   float32
	denseTS, indent, denseX       float32
}{
	padX: 16, avatar: 36, gap: 8, contentX: 60,
	chanPadX: 20, chanContentX: 64,
	headPadTop: 8, padTop: 8, padBottom: 8,
	nameLine: 22, bodyMarginBottom: 4,
	tsGap: 8, badgeGap: 4,
	reactH: 24, reactGap: 4, reactTop: 4, reactEmoji: 16, reactBottom: 4,
	threadH: 34, threadAvatar: 24,
	dayH: 40, dayPillH: 28, unreadH: 20,
	toolbarBtn: 32, toolbarPad: 4, toolbarTop: -16, toolbarRight: 17,
	statusEmoji: 16,
	// Compact (messages_theme dense): the gutter's left side is the
	// .p-message_pane_message__compact_timestamp box (width 56px, margin
	// -4px 0, text-align right) and its margin-right 8; the body sits in
	// .c-message_kit__indent (padding-left 8): 20+56+8+8 = 92, the sender
	// 8px before it (.p-message_pane_message__sender--compact).
	denseTS: 56, indent: 8, denseX: 92,
}

// ---- drawing helpers ----

func dp(gtx layout.Context, v float32) int { return gtx.Dp(unit.Dp(v)) }

func fill(ops *op.Ops, r image.Rectangle, c color.NRGBA) {
	if c.A == 0 || r.Empty() {
		return
	}
	paint.FillShape(ops, c, clip.Rect(r).Op())
}

// rrectHook sees every rounded fill rrect paints (tests).
var rrectHook func(r image.Rectangle, c color.NRGBA)

func rrect(ops *op.Ops, r image.Rectangle, radius int, c color.NRGBA) {
	if c.A == 0 || r.Empty() {
		return
	}
	if rrectHook != nil {
		rrectHook(r, c)
	}
	paint.FillShape(ops, c, clip.UniformRRect(r, radius).Op(ops))
}

func border(ops *op.Ops, r image.Rectangle, radius, w int, c color.NRGBA) {
	richview.StrokeRRect(ops, r, radius, w, c)
}

// shadowCard draws Slack's floating shadow (1px ring + soft drop) and a fill.
func shadowCard(ops *op.Ops, r image.Rectangle, radius, px int, bg, ring, shadow color.NRGBA) {
	// soft drop shadow: a few expanding translucent rounded rects
	for i := 3; i >= 1; i-- {
		s := shadow
		s.A = uint8(int(shadow.A) / (i + 1))
		rr := r.Add(image.Pt(0, px)).Inset(-i * px / 2)
		rrect(ops, rr, radius+i*px/2, s)
	}
	rrect(ops, r, radius, bg)
	border(ops, r, radius, px, ring)
}

// textStyle is a label style.
type textStyle struct {
	size     float32 // sp
	weight   font.Weight
	italic   bool
	col      color.NRGBA
	lineH    float32 // sp, 0 = font default
	maxLines int
}

// labelHook, when set (tests), sees every label drawn: the native parts'
// text and the style CSS left them.
var labelHook func(txt string, s textStyle)

// label draws txt; returns dims with Baseline set.
func label(gtx layout.Context, th *theme.Theme, s textStyle, txt string) layout.Dimensions {
	if labelHook != nil {
		labelHook(txt, s)
	}
	f := font.Font{Typeface: theme.Typeface, Weight: s.weight}
	if s.italic {
		f.Style = font.Italic
	}
	n := s.maxLines
	if n == 0 {
		n = 1
	}
	// shared renderer: Embolden, emoji images, ignorable-codepoint cleanup
	return th.Text(gtx, theme.LabelOpts{Font: f, Size: unit.Sp(s.size), LineHeight: unit.Sp(s.lineH), MaxLines: n, Color: s.col}, txt)
}

// cssBaseline is where Chrome puts a size/lineH line's baseline from the
// line box top: half the leading above the glyphs ((lineH - content)/2,
// content = the UI font's hhea ascent + descent, Lato's 0.987 + 0.213),
// then the ascent.
func cssBaseline(gtx layout.Context, size, lineH float32) int {
	sp := gtx.Metric.PxPerSp
	asc, desc := uiExt.Ascent, uiExt.Descent
	return int((lineH*sp-(asc+desc)*size*sp)/2 + asc*size*sp + 0.5)
}

// uiExt is the UI font's extents for cssBaseline, taken from the host's
// shaper each frame (styleForTheme): Lato's until a font is chosen.
var uiExt = theme.LatoExtents

// lineBox draws a one-line label (w, in style s) as a CSS line box lineH
// tall. Gio starts the first line at the font's ascent and puts all of
// LineHeight's leading below it; Chrome splits it above and below, which
// for 15px/22px Lato is 2px lower. Returns the box with its baseline.
func lineBox(gtx layout.Context, s textStyle, w layout.Widget) layout.Dimensions {
	if s.lineH <= 0 {
		return w(gtx)
	}
	m := op.Record(gtx.Ops)
	d := w(gtx)
	call := m.Stop()
	if d.Size.Y == 0 {
		call.Add(gtx.Ops)
		return d
	}
	bl := cssBaseline(gtx, s.size, s.lineH)
	t := op.Offset(image.Pt(0, bl-(d.Size.Y-d.Baseline))).Push(gtx.Ops)
	call.Add(gtx.Ops)
	t.Pop()
	h := max(gtx.Sp(unit.Sp(s.lineH)), bl)
	// a wrapped label: Gio's baselines are lineH apart, so each line past
	// the first adds a whole line box (d is the first ascent, those
	// pitches and the last descent)
	if lh := gtx.Sp(unit.Sp(s.lineH)); lh > 0 {
		content := int((uiExt.Ascent + uiExt.Descent) * s.size * gtx.Metric.PxPerSp)
		h += max(0, (d.Size.Y-content+lh/2)/lh) * lh
	}
	return layout.Dimensions{Size: image.Pt(d.Size.X, h), Baseline: h - bl}
}

// wrapLabel draws txt wrapped at the constraints' width in CSS line boxes:
// Slack's foreword and intro text wraps (text-wrap: wrap), where label
// alone cuts it to one line.
func wrapLabel(gtx layout.Context, th *theme.Theme, s textStyle, txt string) layout.Dimensions {
	s.maxLines = 1 << 10
	return lineBox(gtx, s, func(gtx layout.Context) layout.Dimensions { return label(gtx, th, s, txt) })
}

// measure returns the width of single-line text.
func measure(gtx layout.Context, th *theme.Theme, s textStyle, txt string) image.Point {
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(1<<20, 1<<20)}
	d := label(g, th, s, txt)
	m.Stop()
	return d.Size
}

// pointerCursor sets the hand cursor over r, a hand-drawn button's area.
// Call it inside the button's Clickable.Layout, so the area exists only
// while the button is drawn.
func pointerCursor(gtx layout.Context, r image.Rectangle) {
	t := clip.Rect(r).Push(gtx.Ops)
	pointer.CursorPointer.Add(gtx.Ops)
	t.Pop()
}

// at runs w at offset (x, y) and returns its dims.
func at(gtx layout.Context, x, y int, w layout.Widget) layout.Dimensions {
	t := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	gtx.Constraints.Min = image.Point{}
	d := w(gtx)
	t.Pop()
	return d
}

// drawAvatar paints an avatar (or a placeholder while it loads).
func drawAvatar(gtx layout.Context, h Host, url string, r image.Rectangle, c *colors) {
	paintAvatar(gtx, h.Images(), avatarFor(h, url, r.Dx()), r, c)
}

// avatarFor is the picture to paint for a member's avatar url in a box px
// device pixels across (core.AvatarAt: a larger image past 72px, not the
// 72px one scaled up), the one asked for drawn while the larger one loads.
func avatarFor(h Host, url string, px int) string {
	a := h.Core()
	if a == nil {
		return url
	}
	big := a.AvatarAt(url, px)
	if big == url || h.Images() == nil {
		return url
	}
	if _, ok := h.Images().Get(big, px); ok {
		return big
	}
	// the larger one isn't there: the one asked for while it loads, and
	// for good if it failed (never an empty box where a picture loads)
	if h.Images().Failed(big, px) || h.Images().Loaded(url) {
		return url
	}
	return big
}

// paintAvatar is BaseAvatar (client-boot xc3R) in r: the picture, or
// .c-base_icon's --dt_color-base-ter behind it while it loads. Without
// one (url ""), ConnectedBaseAvatar (ztjr) had no imageUrl to give: a
// member getMemberById hands back as the unknown stub (isUnknown: a
// sender only a plugin named, users/info not answered yet) or as
// non-existent (no avatar_hash). BaseAvatar draws that as
// .c-avatar--no_image, rgba(var(--sk_foreground_low_solid)) in the
// avatar's rounded square, until "names" resolves the row again.
func paintAvatar(gtx layout.Context, imgs *imgcache.Cache, url string, r image.Rectangle, c *colors) {
	paintAvatarRadius(gtx, imgs, url, r, c, avatarRadius(r.Dx()))
}

// paintAvatarRadius is paintAvatar with the corners a class gives the
// avatar (the DM foreword's .p-new_im_foreword-entity__avatar: 9px).
func paintAvatarRadius(gtx layout.Context, imgs *imgcache.Cache, url string, r image.Rectangle, c *colors, radius int) {
	if isDefaultBotAvatar(url) {
		if img, ok := defaultBotAvatarImage(); ok {
			richview.DrawImage(gtx.Ops, img, r, radius, true)
			return
		}
	}
	if url != "" && imgs != nil {
		if img, ok := imgs.Get(url, r.Dx()); ok {
			richview.DrawImage(gtx.Ops, img, r, radius, true)
			return
		}
	}
	rrect(gtx.Ops, r, radius, avatarFill(url, c))
}

// avatarFill is what an avatar without its picture shows: the no-image
// square when there is no picture to load, the loading tile otherwise.
func avatarFill(url string, c *colors) color.NRGBA {
	if url == "" {
		return c.NoImage
	}
	return c.Skeleton
}

// drawEmoji paints an emoji image contained in r.
func drawEmoji(gtx layout.Context, h TipHost, url string, r image.Rectangle) bool {
	if url == "" || h.Images() == nil {
		return false
	}
	if img, ok := h.Images().Get(url, r.Dx()); ok {
		richview.DrawImage(gtx.Ops, img, r, 0, false)
		return true
	}
	return false
}

// drawEmojiAt is drawEmoji with the picture decoded at px (sharper under
// a transform that grows it), else at r's size while that loads.
func drawEmojiAt(gtx layout.Context, h TipHost, url string, r image.Rectangle, px int) bool {
	if url != "" && h.Images() != nil && px != r.Dx() {
		if img, ok := h.Images().Get(url, px); ok {
			richview.DrawImage(gtx.Ops, img, r, 0, false)
			return true
		}
	}
	return drawEmoji(gtx, h, url, r)
}

func shaperOf(h Host) *text.Shaper { return h.Theme().Shaper }

func f32pt(p image.Point) f32.Point { return f32.Pt(float32(p.X), float32(p.Y)) }

// cssText is s under a native's CSS: color, font-weight and font-style
// where a rule wins over the native's own (slackc's base sheet decides).
func cssText(st slackc.Styled, s textStyle) textStyle {
	if st.Style() == nil {
		return s
	}
	s.col = st.Color(s.col)
	if st.Has("font-weight") {
		s.weight = font.Weight(st.FontWeight(400) - 400)
	}
	s.italic = st.Italic(s.italic)
	return s
}

// decoLabel is label in cssText(st, s), with the text-decoration CSS
// gives the text (its own or propagated from the row).
func decoLabel(gtx layout.Context, th *theme.Theme, st slackc.Styled, s textStyle, txt string) layout.Dimensions {
	if st.Style() == nil {
		return label(gtx, th, s, txt)
	}
	s = cssText(st, s)
	d := label(gtx, th, s, txt)
	if lines, dc := st.Deco(); lines.Lines() != 0 && d.Size.X > 0 {
		if dc.A == 0 {
			dc = s.col
		}
		slackc.DrawDecoration(gtx.Ops, lines, dc, 0, float32(d.Size.Y-d.Baseline), float32(d.Size.X), s.size*gtx.Metric.PxPerSp)
	}
	return d
}

// styledLabel is decoLabel inside the native's box effects (st.Wrap:
// opacity, background, margins…). The zero Styled is label.
func styledLabel(gtx layout.Context, th *theme.Theme, st slackc.Styled, s textStyle, txt string) layout.Dimensions {
	if !st.Active() {
		return decoLabel(gtx, th, st, s, txt)
	}
	return st.Wrap(gtx, func(gtx layout.Context) layout.Dimensions { return decoLabel(gtx, th, st, s, txt) })
}
