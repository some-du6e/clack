// Package richview lays out and paints a richtext.Doc (a Slack message body)
// with Gio: styled, wrapped text runs, inline emoji images, mention pills,
// inline code, pre blocks, quotes, lists, Block Kit blocks, attachments,
// unfurl cards and file cards. It supports clickable links/mentions, hover
// underline and text selection with copy.
//
// Layout is cached per (doc, width, scale) and painting replays a recorded
// op list, so a scrolled message costs almost nothing per frame.
package richview

import (
	"image"
	"image/color"
	"sync/atomic"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Images is the subset of imgcache.Cache that richview needs. Get must not
// block; it returns ok=false until the image is decoded (and should
// invalidate the window when it arrives).
type Images interface {
	Get(url string, sizePx int) (paint.ImageOp, bool)
}

// Handler receives clicks on interactive content. Any method may be a no-op.
// Anchors are in the coordinates of the View that was clicked (see
// View.Origin for converting them).
type Handler interface {
	OpenURL(url string)
	OpenUser(id string, anchor image.Point)
	OpenChannel(id string)
	OpenUsergroup(id string, anchor image.Point)
	OpenImage(img richtext.Image)
	OpenFile(f *richtext.File)
	Button(b richtext.Button)
}

// EmailLinkHandler is a Handler that opens a link from an email's body
// as Slack's EmailIframe does: an http(s) link through the "Open Link"
// confirmation (openLinkRedirectModal), any other straight away.
type EmailLinkHandler interface {
	OpenEmailLink(url string)
}

// PlainClicker is optional on a Handler: a primary click on the view's
// text or empty space rather than on a link, mention, button or other
// target, released within 4px of the press (a longer drag selects text)
// and without Shift. A search result card opens its message for it, as
// SearchResult's onClick does for any click on the card that isn't on a
// mention, button or link, a drag ((dx²+dy²) > 16) or a Shift+click
// (boot-shared vVRo, CDN build 35b42de8b870).
type PlainClicker interface {
	PlainClick()
}

// AttachmentRemover is a Handler that can remove a message's link
// preview (the unfurl's remove button): Slack's "Remove preview?" dialog,
// then chat.deleteAttachment.
type AttachmentRemover interface {
	RemoveAttachment(id string)
}

// FileRemover is optional on a Handler: a file card's x (FileRemoveButton,
// Options.FileRemoves); deletion says it deletes the file rather than
// takes it out of the message.
type FileRemover interface {
	RemoveFile(f *richtext.File, deletion bool)
}

// BotOpener is a Handler that opens a bot's profile card: "Added by
// <app>" under a Block Kit attachment (renderAttributionMaybe wraps the
// name in ProfileCardTrigger with the bot as serviceId). anchor is the
// click, View coordinates plus Origin.
type BotOpener interface {
	OpenBot(botID string, anchor image.Point)
}

// LinkTextHandler is a Handler that also wants a link's text when it is
// clicked (Slack's suspicious-link check compares it with the URL).
type LinkTextHandler interface {
	OpenLink(url, text string)
}

// MrkdwnLinkHandler is a Handler that tells a mrkdwn or rich_text link's
// click (Slack's BaseMrkdwnLink, which opens a thread's parent in its
// thread: openThreadForRootMessage) from other links'.
type MrkdwnLinkHandler interface {
	OpenMrkdwnLink(url, text string)
}

// MessageMentionHandler is a Handler that opens a message_mention pill the
// way Slack's MessageMention does: jumpToMessage with the element's
// channel_id, message_ts and thread_ts (url is the pill's link).
type MessageMentionHandler interface {
	OpenMessageMention(ch, ts, thread, url string)
}

// Elements draws Block Kit interactive elements as live widgets
// (internal/ui/blockkit). With Options.Elements set, every run of
// elements (an actions block, a section accessory, an attachment's action
// buttons) gets a slot in the cached layout that the owner sizes and
// draws each frame. Without it richview draws them as static buttons that
// call Handler.Button.
type Elements interface {
	// ElementsSize is the run's size within maxW px. A section accessory
	// (accessory true) that sits under the section's text instead of at
	// its right (checkboxes, radio buttons, multi-selects) reports stack.
	ElementsSize(bs []richtext.Button, maxW int, accessory bool, m unit.Metric) (size image.Point, stack bool)
	// LayoutElements draws the run in gtx.Constraints (exactly the slot).
	LayoutElements(gtx layout.Context, bs []richtext.Button, accessory bool) layout.Dimensions
	// ElementsVersion changes whenever sizes may have changed (relayout).
	ElementsVersion() uint32
}

// Palette holds every color richview paints with. Defaults are Slack's
// 2026 light theme; use DarkPalette for dark mode.
type Palette struct {
	Text, Text2, Text3, Link       color.NRGBA
	Edited, CardText, CardFooter   color.NRGBA
	MentionText, MentionBg         color.NRGBA
	MentionHoverBg                 color.NRGBA
	SlugHoverText                  color.NRGBA // a hovered message_mention pill's text (0: unchanged)
	HexBorder                      color.NRGBA // a colour element's swatch border (.c-mrkdwn__hex)
	SelfMentionText, SelfMentionBg color.NRGBA
	// SelfLinkText is a mention of the viewer or of a group they're in
	// (c-member_slug--link / c-mrkdwn__user_group--link with --mention):
	// the link's content-hgl-1, content-hgl-3 in dark
	SelfLinkText                 color.NRGBA
	CodeText, CodeBg, CodeBorder color.NRGBA // inline code
	PreBg, PreBorder             color.NRGBA
	// MutedChipBg is the rgba(foreground_low, .13) behind a private
	// channel's and a hidden member's chip
	MutedChipBg         color.NRGBA
	QuoteBar            color.NRGBA
	Border, BorderHover color.NRGBA // cards
	Panel               color.NRGBA // card background
	Placeholder         color.NRGBA // image loading background
	Selection           color.NRGBA
	Highlight           color.NRGBA // Style Highlight
	// Style FindHighlight (.p-threads_flexpane
	// .c-mrkdwn__highlight--find-in-thread), and in the message of the
	// focused result (.c-message_kit__blocks--focused-result)
	FindHighlight, FindFocused  color.NRGBA
	Divider                     color.NRGBA
	ButtonBorder, ButtonHoverBg color.NRGBA
	Primary, PrimaryText        color.NRGBA
	Danger, DangerText          color.NRGBA
	FileIconBg, FileIconPDF     color.NRGBA
	FileIconZip, FileIconText   color.NRGBA
	PlayBg, PlayFg              color.NRGBA
	TooltipBg, TooltipText      color.NRGBA // emoji :name: tooltips (theme/tooltip.go)
	TooltipGlow                 color.NRGBA // the dark mode tooltip outline (none in light)
	FooterSep                   color.NRGBA // content-inv-sec: a v3 footer's own color (its " | ")
	HuddleJoinBorder            color.NRGBA // plt-jade-20: a huddle message's Join Huddle border (huddle.go)
	// Missing and MissingLine are MissingText's bar for a member the
	// store can't name (BaseMissingMember, msgcard.go missingMember):
	// .c-missing_text--unknown's --dt_color-base-ter fill and
	// --non-existent's rgb(--sk_foreground_low_solid) border
	Missing, MissingLine color.NRGBA
	// Dark is the dark theme: MemberSlug's c-member_slug--{clientTheme}
	// (light otherwise).
	Dark bool
	// raw holds the see-through fills (a mention's, code's, a pre
	// block's...) as their rgba, before flat composited them over the
	// panel; zero where one is opaque. The box or deco painting one carries
	// it (box.see), and a View over a fill of its own (SetUnder: a hovered
	// or flashing message row) composites that over it instead, as Slack's
	// fills blend over the row's background. Found by its flattened color,
	// an opaque fill of the same color blended too: dark mode's
	// Placeholder is a dark pre block's fill over the panel.
	raw seeRaw
}

// seeRaw is a palette's see-through fills before flat.
type seeRaw struct {
	MentionBg, MentionHoverBg, SelfMentionBg, CodeBg, PreBg, Highlight, FindHighlight, FindFocused, FileIconBg color.NRGBA
}

func rgb(r, g, b uint8) color.NRGBA { return color.NRGBA{R: r, G: g, B: b, A: 255} }
func rgba(r, g, b uint8, a float32) color.NRGBA {
	return color.NRGBA{R: r, G: g, B: b, A: uint8(a*255 + 0.5)}
}

// Over composites c onto bg in sRGB space like a browser does with CSS
// rgba(), returning an opaque color. Gio blends in linear light, so
// translucent fills look lighter (and much brighter on dark) than in Slack.
func Over(c, bg color.NRGBA) color.NRGBA {
	if c.A == 255 {
		return c
	}
	a := float32(c.A) / 255
	mix := func(x, y uint8) uint8 { return uint8(float32(x)*a + float32(y)*(1-a) + 0.5) }
	return color.NRGBA{R: mix(c.R, bg.R), G: mix(c.G, bg.G), B: mix(c.B, bg.B), A: 255}
}

// flat pre-composites the palette's translucent fills over the card/pane
// color (see Over), keeping the see-through ones' rgba (raw). It runs once,
// on a palette of rgba values (lightPalette, darkPalette).
func (p Palette) flat() Palette {
	r := &p.raw
	for _, c := range []struct{ fill, raw *color.NRGBA }{{&p.MentionBg, &r.MentionBg}, {&p.MentionHoverBg, &r.MentionHoverBg},
		{&p.SelfMentionBg, &r.SelfMentionBg}, {&p.CodeBg, &r.CodeBg}, {&p.PreBg, &r.PreBg}, {&p.Highlight, &r.Highlight},
		{&p.FindHighlight, &r.FindHighlight}, {&p.FindFocused, &r.FindFocused}, {&p.FileIconBg, &r.FileIconBg}} {
		*c.raw = color.NRGBA{}
		if c.fill.A > 0 && c.fill.A < 255 {
			*c.raw = *c.fill
		}
		*c.fill = Over(*c.fill, p.Panel)
	}
	for _, c := range []*color.NRGBA{&p.Border, &p.BorderHover, &p.QuoteBar, &p.Divider, &p.ButtonBorder,
		&p.PreBorder, &p.MutedChipBg} {
		*c = Over(*c, p.Panel)
	}
	p.CodeBorder = Over(p.CodeBorder, p.CodeBg) // over the chip's own fill
	return p
}

// LightPalette is Slack's light theme.
func LightPalette() Palette { return lightPalette().flat() }

// lightPalette is LightPalette's rgba values, before flat.
func lightPalette() Palette {
	return Palette{
		Text: rgb(29, 28, 29), Text2: rgb(97, 96, 97), Text3: rgb(69, 68, 71), Link: rgb(18, 100, 163),
		Edited: rgb(134, 134, 134), CardText: rgb(69, 68, 71), CardFooter: rgb(94, 93, 96),
		MentionText: rgb(18, 100, 163), MentionBg: rgba(54, 197, 240, 0.13), MentionHoverBg: rgba(29, 155, 209, 0.2),
		SlugHoverText:   rgb(0x0b, 0x4c, 0x8c), // .p-rich_text_slug:hover
		SelfMentionText: rgb(29, 28, 29), SelfMentionBg: rgba(255, 198, 0, 0.18), SelfLinkText: rgb(18, 100, 163),
		// code{background-color:base-sec;border:1px solid otl-ter}: an
		// opaque fill, which a hovered or pinned row doesn't show through
		CodeText: rgb(192, 19, 67), CodeBg: rgb(248, 248, 248), CodeBorder: rgba(94, 93, 96, 0x21/255.0),
		PreBg: rgba(29, 28, 29, 0.04), PreBorder: rgba(29, 28, 29, 0.13),
		MutedChipBg: rgba(29, 28, 29, 0.13),
		QuoteBar:    rgb(221, 221, 221),
		Border:      rgba(94, 93, 96, 0.13), BorderHover: rgba(94, 93, 96, 0.45),
		Panel: rgb(255, 255, 255), Placeholder: rgb(234, 234, 234),
		Selection: rgba(29, 155, 209, 0.3), Highlight: rgba(255, 198, 0, 0.18),
		FindHighlight: rgba(18, 100, 163, 0x59/255.0), FindFocused: rgba(18, 100, 163, 0x8c/255.0),
		Divider:      rgba(94, 93, 96, 0.45),
		ButtonBorder: rgba(94, 93, 96, 0.45), ButtonHoverBg: rgb(248, 248, 248),
		Primary: rgb(0, 122, 90), PrimaryText: rgb(255, 255, 255),
		Danger: rgb(224, 30, 90), DangerText: rgb(255, 255, 255),
		FileIconBg: rgba(29, 28, 29, 0.04), FileIconPDF: rgb(224, 30, 90), FileIconZip: rgb(97, 96, 97), FileIconText: rgb(97, 96, 97),
		PlayBg: rgba(0, 0, 0, 0.4), PlayFg: rgb(255, 255, 255),
		TooltipBg: theme.LightPalette.Tooltip, TooltipText: theme.LightPalette.TooltipText,
		FooterSep:        rgb(0xcb, 0xcc, 0xcf),
		HuddleJoinBorder: rgb(116, 219, 175),
		Missing:          rgb(234, 234, 234), MissingLine: rgb(221, 221, 221),
		HexBorder: rgb(97, 96, 97), // rgba(var(--sk_foreground_max_solid,97, 96, 97), 1)
	}
}

// DarkPalette is Slack's dark theme.
func DarkPalette() Palette { return darkPalette().flat() }

// darkPalette is DarkPalette's rgba values, before flat.
func darkPalette() Palette {
	p := lightPalette()
	p.Text, p.Text2, p.Text3, p.Link = rgb(185, 186, 189), rgb(171, 171, 173), rgb(209, 210, 211), rgb(29, 155, 209)
	p.Edited, p.CardText, p.CardFooter = rgb(134, 134, 134), rgb(209, 210, 211), rgb(154, 155, 158)
	p.FileIconBg, p.FileIconText = rgba(232, 232, 232, 0.06), rgb(171, 171, 173)
	// the 2026 dark tokens (slack-kit-gantry-v2-styles .sk-client-theme--dark):
	// content-hgl-1 #2ba5ce on surf-hgl-1 #03669640; a mention of you
	// content-hgl-3 #dea700 on surf-hgl-3 #a073002e
	p.MentionText, p.MentionBg, p.MentionHoverBg = rgb(43, 165, 206), rgba(3, 102, 150, 0x40/255.0), rgba(29, 155, 209, 0.2)
	p.SlugHoverText = color.NRGBA{}  // the dark theme's hover color isn't in the async CSS chunks: keep the pill's own
	p.HexBorder = rgb(171, 171, 173) // --sk_foreground_max_solid
	p.SelfMentionText, p.SelfMentionBg, p.SelfLinkText = rgb(222, 167, 0), rgba(160, 115, 0, 0x2e/255.0), rgb(222, 167, 0)
	p.CodeText, p.CodeBg, p.CodeBorder = rgb(232, 145, 45), rgb(26, 29, 33), rgba(121, 124, 129, 0x4d/255.0)
	p.PreBg, p.PreBorder = rgba(232, 232, 232, 0.04), rgba(232, 232, 232, 0.13)
	p.MutedChipBg = rgba(232, 232, 232, 0.13)
	p.QuoteBar = rgba(232, 232, 232, 0.2)
	p.Border, p.BorderHover = rgba(232, 232, 232, 0.13), rgba(232, 232, 232, 0.3)
	p.Panel, p.Placeholder = rgb(26, 29, 33), rgb(34, 37, 41)
	p.Divider = rgba(232, 232, 232, 0.13)
	p.ButtonBorder, p.ButtonHoverBg = rgba(232, 232, 232, 0.3), rgb(34, 37, 41)
	p.Primary = rgb(0, 122, 90)
	p.Highlight = rgba(242, 199, 68, 0.3)
	// .client_dark_theme: #2ba5ce73 / #2ba5ceb3 with mix-blend-mode
	// lighten, which over the dark pane (every channel below the
	// colour's) is the plain blend
	p.FindHighlight, p.FindFocused = rgba(43, 165, 206, 0x73/255.0), rgba(43, 165, 206, 0xb3/255.0)
	p.TooltipBg, p.TooltipText, p.TooltipGlow = theme.DarkPalette.Tooltip, theme.DarkPalette.TooltipText, theme.DarkPalette.TooltipGlow
	p.FooterSep = rgb(0xb9, 0xba, 0xbd)
	p.HuddleJoinBorder = rgb(0, 85, 61)
	p.Missing, p.MissingLine = rgb(33, 36, 40), rgb(53, 55, 59) // base-ter #212428, foreground_low_solid
	p.Dark = true
	return p
}

// Style is shared by every View of one window. It owns the word shaping
// cache, so it must only be used from the UI goroutine.
type Style struct {
	Shaper  *text.Shaper
	Images  Images
	Face    font.Typeface // body font, default "Lato"
	Mono    font.Typeface // code font
	Palette Palette

	// Body text size and line height in Sp/Dp (Slack: 15/22).
	TextSize, LineHeight float32
	// EmojiSize is the inline emoji's box in Dp, jumbomoji included (0:
	// Slack's message sizes, 22 and 32 jumbo). A canvas sets its
	// section's line height: control.c54 img is
	// var(--section-content-line-height) square at vertical-align top.
	EmojiSize float32
	// NativeEmojiGap is the space after a standard emoji, in Dp, drawn only
	// at 1x (0: none). A canvas draws a standard emoji as its native glyph
	// in a span (Quip's EmojiImpl without a customEmojiUrl), and on a 1x
	// Mac in Chrome that span has a 4px margin-right ([@media
	// (resolution<=1x)] body.mac.chrome span.emoji.emoji-in-canvas). A
	// custom emoji's <img> has none, nor has the span elsewhere or at 2x
	// (Quip's webkit body class isn't Chromium's).
	NativeEmojiGap float32
	// EmojiURL maps a standard emoji image stem to its URL (the theme's
	// emoji style); nil uses Slack's apple set.
	EmojiURL func(stem string) string

	// LightTextFade cancels the extra weight Gio's linear-light glyph
	// blending gives light text on dark backgrounds (luminance >= 0.6)
	// compared with Chrome: such glyphs are drawn with alpha
	// 1 - LightTextFade/pxPerDp. The excess is an edge effect, so it halves
	// at 2x. Measured on Lato 15px #d1d2d3 on #1a1d21 against Chrome: 0.235
	// matches ink within ±1% at 1x and 2x. 0 = off.
	LightTextFade float32
	// LightEmbolden grows light glyphs (light-on-dark bodies) by
	// LightEmbolden·(1 - 1/pxPerDp) px: nothing at 1x, where linear-light
	// blending already makes them heavy enough, and up to it at high scales,
	// where that excess fades and dark-mode bodies came out ~7% light at 2x.
	LightEmbolden float32

	// Embolden strokes glyph outlines with this width (in pixels, at any
	// scale) to match the
	// browser's heavier text rendering; 0 disables it.
	Embolden float32

	// BoldWeight is the weight of Bold text (0: font.Bold). Canvas headings
	// and titles are Black (--doc-theme-header-weight:900 under Slack's
	// use-slack-font).
	BoldWeight font.Weight
	// PreLine is a code block's line height in Dp (0: Slack's message
	// 18px; canvases use --text-code-line-height, 20px).
	PreLine float32

	// flatHeadings is Slack's p-header_block--flat_scale (SetFlatHeadings).
	flatHeadings bool
	// emailV1 is new_email_rendering off (SetNewEmailRendering): email
	// files draw as the legacy FileEmail.
	emailV1 bool
	// woFlags are the work object cards' experiments (SetWorkObjects);
	// WorkObjects, if set, is their live state (refreshes, comments).
	woFlags     WorkObjectFlags
	WorkObjects WorkObjectSource
	// PrivateForwarding is the team's private_message_forwarding pref
	// (Db0x; nil: off): a canvas-section card then hides its "View
	// section" permalink (AttachmentFooter).
	PrivateForwarding func() bool

	gen   uint32 // from styleGens on SetPalette/Invalidate; Views re-record when it changes
	words map[wordKey]*shaped
	prev  map[wordKey]*shaped // previous generation (see word)
	// wordBytes is roughly what the current generation's words hold
	wordBytes int
	space     map[faceKey]spaceMetrics
	// bound is each face's width bound for a printable ASCII rune
	// (advBound, giant.go)
	bound map[faceKey]float32
}

// NewStyle builds a Style with Slack's defaults.
func NewStyle(sh *text.Shaper, imgs Images, p Palette) *Style {
	return &Style{
		Shaper: sh, Images: imgs, Palette: p,
		Face:     theme.Typeface,
		Mono:     "Roboto Mono, " + theme.MonoTypeface + ", Monaco, Menlo, Consolas, \"Courier New\", monospace",
		TextSize: 15, LineHeight: 22, Embolden: 0.3,
		gen:   styleGens.Add(1),
		words: make(map[wordKey]*shaped, 4096),
		space: make(map[faceKey]spaceMetrics, 16),
	}
}

// SetPalette switches colors (e.g. dark mode) and makes every View re-record.
func (s *Style) SetPalette(p Palette) {
	s.Palette = p
	s.gen = styleGens.Add(1)
}

// SetNewEmailRendering is new_email_rendering (Slack's
// experimentNewEmailRenderingGroupOn): off, email files draw as the
// legacy FileEmail pillow (email.go). On unless set.
func (s *Style) SetNewEmailRendering(on bool) {
	if s.emailV1 != !on {
		s.emailV1 = !on
		s.gen = styleGens.Add(1)
	}
}

// SetFlatHeadings switches header blocks to Slack's flat heading scale
// (Header, boot-shared /WQN: p-header_block--flat_scale under cQrd WZ,
// flat_message_heading_scale on or portable_content_composer treatment);
// a change re-lays every View out.
func (s *Style) SetFlatHeadings(on bool) {
	if s.flatHeadings != on {
		s.flatHeadings = on
		s.gen = styleGens.Add(1)
	}
}

// styleGens numbers style generations across every Style: Views compare
// only the generation, and a View drawn with the dark style after the
// light one (one Style per shaper) must not see an equal number.
var styleGens atomic.Uint32

// Invalidate forces every View to re-layout (e.g. after the font changed).
func (s *Style) Invalidate() {
	s.gen = styleGens.Add(1)
	s.prev = nil
	for k := range s.words {
		delete(s.words, k)
	}
	s.wordBytes = 0
	for k := range s.space {
		delete(s.space, k)
	}
}

// Options are per-message rendering flags.
type Options struct {
	Edited bool // append "(edited)" after the last text block
	// Stopped appends StoppedLabel's "(stopped)" where "(edited)" would go
	// (insertMessageLabelIntoBlocks: only when the message shows no
	// "(edited)"); StoppedBy, when set, makes it "(stopped by {name})".
	Stopped   bool
	StoppedBy string
	// FillBlocks: the doc is a view's (a modal's, App Home's), whose block
	// wrappers aren't flex (WSwB wrapViewBlock, wrapAppHomeBlock): an
	// alert fills the width, as it does in a callout or a container
	FillBlocks bool
	// NoOuterMargins: the host draws the doc's outer margins, the first
	// block's top and the last's bottom (a modal's block, whose margins
	// collapse with Slack's block wrappers: blockkit's Surface)
	NoOuterMargins bool
	// CardHeight is a carousel card's height: a card block's frame
	// stretches to it (align-items: stretch; carousel.go)
	CardHeight int
	// CheckLists: rich_text check lists draw their checkboxes, as the
	// rich_text renderable allows in a message or a thread (allowCheckList:
	// s3Wf sS's blocks container contexts); elsewhere they're bullet lists
	CheckLists bool
	Muted      bool // system message: body in the secondary color
	Dim        bool // pending/failed: draw at reduced opacity
	// CompactFiles is MessageFiles' shouldUseCompactStack: the files
	// without FilesMetaTextWrapper's title line (filemeta.go).
	CompactFiles bool
	// Secondary draws the body in the secondary text color (Text3) but
	// keeps mentions as pills: read Activity rows. Muted is for system
	// messages, which also turn member mentions into plain names.
	Secondary bool
	// Color, when set, is the body's text colour: an Activity row's
	// message takes the row's colour (ActivityMessage's span has no colour
	// of its own with activity_inbox, so it inherits the row's
	// content-pry or content-sec), which the message list's palette Text
	// isn't in dark mode (#b9babd there, content-pry #f8f8f8).
	Color color.NRGBA
	// MaxWidth caps the content width in Dp (0 = no cap beyond the constraints).
	MaxWidth float32
	// MaxLines clamps a paragraph to that many lines with an ellipsis
	// (Slack's multiline_ellipsis_N, -webkit-line-clamp; 0: no clamp).
	MaxLines int
	// NoEmojiTips drops the emoji's :name: tooltips (Slack's showTooltips
	// false on the mrkdwn renderer).
	NoEmojiTips bool
	// NoHoverCards: the doc sits inside a hover card (the channel card's
	// topic), so its mentions report no card of their own.
	NoHoverCards bool
	// NoLinking: the doc is drawn under CSS pointer-events:none (an
	// Activity inbox row's preview): its mentions, links and dates draw as
	// they do but take no pointer, so no hover card, no click and no hand;
	// the row under them does.
	NoLinking bool
	// Canvas: the doc is a canvas's. Its channel mentions open the
	// canvas's own channel card (Slack's embedded ChannelHovercard,
	// hovercard Request.Canvas), not the message ChannelHoverCard.
	Canvas bool
	// CanvasFile and CanvasSection are the canvas and the section the doc
	// is (Canvas only): the channel card's section rows (Report to Slack,
	// Remove mention) act on them.
	CanvasFile, CanvasSection string
	// Compact uses 13px/18px text (previews, reply bars, search results).
	Compact bool
	// Channel and TS identify the message, for the Slack-shaped props of
	// its attachment components (activeChannelId, messageTs).
	Channel, TS string
	// ViewContext is the view showing the message, as Slack's lists pass
	// it (expandable.ViewChannel, ViewThread, …): the expandable keys of
	// its file list, link previews and attachment text end with it, so a
	// preview collapsed in the channel stays open in the thread.
	ViewContext string
	// Sender is the message's author (senderMemberId): an unverified
	// outsider's previews in a DM start hidden (expander.go).
	Sender string
	// Elements, if set, draws the doc's interactive elements (see
	// Elements). Use a comparable (pointer) implementation.
	Elements Elements
	// Media, if set, draws the doc's playable video tiles (see Media).
	// Use a comparable (pointer) implementation.
	Media Media
	// Truncate cuts long Block Kit section text (and each field) at 300
	// characters or 5 line breaks with " Show more", as Slack's renderer
	// does in its thread, activity, threads, unreads, saved and pinned
	// views (never in a channel). Needs Channel and TS: expanding is kept
	// for the session under channel/ts/block_id.
	Truncate bool
	// Own: the viewer sent the message (and it isn't a pinned_item), so
	// its link previews get Slack's remove button (canDelete, 4BNQ).
	Own bool
	// FileRemoves are the message's files with FileRemoveButton's x (the
	// gallery's removableFileIds), as FileRemovesOf writes them (a string,
	// so Options stays comparable): each id taken out of the message
	// (chat.removeFile) or, for a file shared into it, deleted
	// (DeleteFileDialog). FileRemover hears the click.
	FileRemoves string
	// HoverCard lays the doc's attachment out as Slack's link preview
	// hover card (MessageAttachmentDefaultV3HoverCard, unfurl_hover.go).
	HoverCard bool
	// WorkObjectDetails lays the doc's work object out as its flexpane's
	// Details tab (WorkObjectDetails: the full layout's fields and the
	// "Updated …" line) instead of the card (workobject.go).
	WorkObjectDetails bool
	// EmailDetails lays the doc's email file out as Slack's
	// EmailFileDetailsContent (the secondary view's FileDetails; email.go).
	EmailDetails bool
	// EmailBody lays the doc's blocks out as that FileDetails' email body
	// (richtext.EmailBlocks).
	EmailBody bool
	// WorkObjectSearch lays the doc's work object out as a search result
	// (WorkObjectSearchResult: source WORK_OBJECT_SEARCH, no width cap,
	// no meta line), at WorkObjectSize ("compact" for the dense view,
	// "" for the layout's own).
	WorkObjectSearch bool
	// WorkObjectCanvas draws a work object as a canvas link card's
	// (ExternalWorkObjectEntity with source CANVAS): no width cap and no
	// border of its own (customMaxWidth undefined, withBorder false; the
	// card's frame is the canvas's).
	WorkObjectCanvas bool
	WorkObjectSize   string
	// EditedTS is the message's edited.ts: the "(edited)" label's tooltip
	// (EditedLabel: "{date} at {time}", tooltip.go editedTip).
	EditedTS string
	// EditedBy is the name of the member getMessageLabelValues (XSZB)
	// gives EditedLabel as editedByUserId (a workflow message's
	// edited.user): the tooltip reads "{dateTime} by {name}".
	EditedBy string
	// carouselDepth is how many carousels' cards this view is in
	// (carousel.go's crMaxDepth)
	carouselDepth int
	// FindFocused: the message is find in thread's current result
	// (c-message_kit__blocks--focused-result), so its FindHighlight runs
	// draw in FindFocused.
	FindFocused bool
	// NoAttachmentLimit: the doc's attachments all draw, as a search
	// result's do (SearchResult, boot-shared IT2K: renderAttachments draws
	// each with renderFullAttachment, never through MessageKitAttachments
	// and its 20, overlimit.go).
	NoAttachmentLimit bool
}

// lightEmbolden is the extra outline (px) for glyph color c at scale pxPerDp.
func (s *Style) lightEmbolden(c color.NRGBA, pxPerDp float32) float32 {
	if s.LightEmbolden <= 0 || pxPerDp <= 1 {
		return 0
	}
	if y := (0.299*float32(c.R) + 0.587*float32(c.G) + 0.114*float32(c.B)) / 255; y < 0.6 {
		return 0
	}
	return s.LightEmbolden * (1 - 1/pxPerDp)
}

// textColor applies LightTextFade to light glyph colors at scale pxPerDp.
// The fade belongs to the legacy text model: under Skia's (Windows) light
// glyphs keep their colour (theme.LegacyTextInk).
func (s *Style) textColor(c color.NRGBA, pxPerDp float32) color.NRGBA {
	if s.LightTextFade <= 0 || pxPerDp <= 0 || !theme.LegacyTextInk() {
		return c
	}
	if y := (0.299*float32(c.R) + 0.587*float32(c.G) + 0.114*float32(c.B)) / 255; y >= 0.6 {
		a := 1 - s.LightTextFade/pxPerDp
		if a < 0.5 {
			a = 0.5
		}
		c.A = uint8(float32(c.A)*a + 0.5)
	}
	return c
}
