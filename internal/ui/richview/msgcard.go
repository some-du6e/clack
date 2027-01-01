package richview

import (
	"image"
	"image/color"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

// Message permalinks (richtext/msgmention.go has Slack's rules):
// message_mention pills (RichTextSlug, .p-rich_text_slug) and message
// unfurl cards (MessageAttachmentSlackMessageCard, card__OWdT5).

// iconURL prefixes an image frag that is a vector icon (icons.Get),
// painted in the frag's color: inline icons in pills and card lines.
const iconURL = "icon:"

func paintIcon(ops *op.Ops, name string, f *frag) {
	gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(f.size, f.size))}
	defer op.Offset(image.Pt(int(f.x+0.5), f.y)).Push(ops).Pop()
	icons.GetSlack(name)(gtx, unit.Dp(f.size), f.col) // Slack icon names ("message")
}

// paintIconAt paints icon name (a Slack or Clack name) filling r in col.
func paintIconAt(ops *op.Ops, name string, r image.Rectangle, col color.NRGBA) {
	gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(r.Size())}
	defer op.Offset(r.Min).Push(ops).Pop()
	icons.GetSlack(name)(gtx, unit.Dp(r.Dx()), col)
}

// paintArtAt paints the art name in r (its width square), at opacity
// alpha (0 or 1: opaque).
func paintArtAt(ops *op.Ops, name string, r image.Rectangle, alpha float32) {
	gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(r.Size())}
	defer op.Offset(r.Min).Push(ops).Pop()
	if alpha > 0 && alpha < 1 {
		defer paint.PushOpacity(ops, alpha).Pop()
	}
	icons.Art(gtx, name, r.Dx())
}

// addIcon adds an inline icon of px at the flow's position.
func (l *lay) addIcon(name string, px int, k faceKey, col color.NRGBA, dc, tg int16) {
	p0, p1 := l.plainAdd("")
	l.items = append(l.items, item{kind: itImage, face: k, w: float32(px + 2*l.dp(1)), edge: l.dpf(1), url: iconURL + name, size: px,
		col: col, deco: dc, target: tg, p0: p0, p1: p1})
}

// messageMention lays out a message_mention: the .p-rich_text_slug pill
// (content-hgl-1 on surf-hgl-1, 3px radius, 1px 2px padding; hovered
// #0b4c8c on #1d9bd133; never underlined: .p-rich_text_slug .c-link and
// its :hover are text-decoration none, Slack's bv1-13 CSS), the
// "message" icon (4px gap), the label as it reads now (slugs.go: the
// linked message's sender); a private channel's lock icon goes before
// its name. Disabled ("Private message": the message isn't there, or
// can't be): content-pry on foreground_soft .06, no link.
func (l *lay) messageMention(sp *richtext.Span, fs *flowStyle, k faceKey, pt uint8) {
	p := &l.st.Palette
	txt, lock, pre, off := l.slugLabel(sp)
	bg, fg, see := p.MentionBg, p.MentionText, p.raw.MentionBg
	var tg int16 = -1
	if off {
		bg, fg, see = rgba(p.Text.R, p.Text.G, p.Text.B, 0.06), p.Text, color.NRGBA{} // drawn translucent
	} else if sp.URL != "" || sp.Chan != "" && sp.ID != "" {
		// MessageMention's click: jumpToMessage with the element's own
		// channel_id, message_ts and thread_ts (p9lB)
		tg = l.d.addTarget(target{kind: tLink, url: sp.URL, slug: true, id: sp.ID, msgCh: sp.Chan, msgThread: sp.ThreadTS})
	}
	pad, padV := l.dpf(2), l.dpf(1)
	l.decos = append(l.decos, deco{kind: 1, bg: bg, see: see, padL: pad, padR: pad, padT: padV, padB: padV, radius: l.dp(3), target: tg, face: k, self: off, part: pt})
	dc := int16(len(l.decos) - 1)
	ip := fs.size
	l.addOpen(pad, dc, k)
	l.addIcon("message", ip, k, fg, dc, tg)
	l.addPad(l.dpf(3), dc, k) // icon margin-right 4 (the icon item ends with 1px)
	if lock && pre > 0 && pre <= len(txt) {
		l.addText(txt[:pre], fs, k, fg, sp.Style, dc, tg)
		l.addIcon("lock-filled", ip, k, fg, dc, tg)
		txt = txt[pre:]
	}
	l.addText(txt, fs, k, fg, sp.Style, dc, tg)
	l.addClose(pad, dc, k)
}

// truncatedLink lays out a link with truncated: true, as Slack's Link
// (+W5o) draws it: RichTextSlug (Pc7Q) with the "link" icon, not a link
// itself (noLinking), around the link, BaseMrkdwnLink with the text as
// it is (getLinkContents). The chip is the message slug's
// .p-rich_text_slug (content-hgl-1 on surf-hgl-1, 3px radius, 1px 2px
// padding, the icon's margin-right 4); the label is a .c-link in the
// link colour, never underlined (.p-rich_text_slug .c-link), whose hover
// is the link's (its URL card under truncated_url_hover_card) and whose
// click opens the URL.
func (l *lay) truncatedLink(sp *richtext.Span, fs *flowStyle, k faceKey, pt uint8) {
	p := &l.st.Palette
	tg := l.d.addTarget(target{kind: tLink, url: sp.URL, slug: true, urlCard: true, mrkdwn: true})
	pad, padV := l.dpf(2), l.dpf(1)
	l.decos = append(l.decos, deco{kind: 1, bg: p.MentionBg, see: p.raw.MentionBg, padL: pad, padR: pad, padT: padV, padB: padV, radius: l.dp(3), target: tg, face: k, part: pt})
	dc := int16(len(l.decos) - 1)
	l.addOpen(pad, dc, k)
	l.addIcon("link", fs.size, k, p.MentionText, dc, tg)
	l.addPad(l.dpf(3), dc, k) // icon margin-right 4 (the icon item ends with 1px)
	l.addText(sp.Text, fs, k, p.Link, sp.Style, dc, tg)
	l.addClose(pad, dc, k)
}

// privateChannel is BaseMissingChannel's Nonexistent chip, a channel the
// viewer can't see (not a link): span.c-missing_channel--private,
// rgba(foreground_low, .13) behind rgba(foreground_max, .7) text, radius
// 3, padding 0 2px 1px 0, the lock icon and "Private channel" 4px apart.
// (Not ported: its tooltip, "You don’t have access to this channel (ex.
// it’s private or in a workspace you’re not a part of), so its name isn’t
// shown", which needs a wrapping tooltip.)
func (l *lay) privateChannel(sp *richtext.Span, fs *flowStyle, k faceKey, pt uint8) {
	p := &l.st.Palette
	fg := rgba(p.Text.R, p.Text.G, p.Text.B, 0.7)
	// not a link, but the chip sits in the channel hover card's trigger
	// (BaseMrkdwnChannel: renderChannelHoverCardTrigger(non-existent))
	tg := int16(-1)
	if sp.ID != "" {
		tg = l.d.addTarget(target{kind: tChannel, id: sp.ID, cardOnly: true})
	}
	l.decos = append(l.decos, deco{kind: 1, bg: p.MutedChipBg, padR: l.dpf(2), padB: l.dpf(1), radius: l.dp(3), target: tg, face: k, self: true, part: pt})
	dc := int16(len(l.decos) - 1)
	l.addIcon("lock", fs.size, k, fg, dc, tg)
	l.addPad(l.dpf(3), dc, k) // gap 4 (the icon item ends with 1px)
	l.addText(sp.Text, fs, k, fg, sp.Style, dc, tg)
	l.addClose(l.dpf(2), dc, k)
}

// hiddenMember is RollupName (boot-shared quVX) for a member the viewer
// hid: HiddenUserIconAndName (q9bm), span.c-hidden_user_icon_and_name
// {background-color: rgba(foreground_low, .13); color: rgba(foreground_max,
// .7); border-radius: 3px; padding: 0 2px 1px 0} around the inline
// user-hide icon, a no-break space and "Name hidden". Inside
// RollupMemberButton it still opens the member's profile, underlined
// under the pointer (.c-message__rollup_member:hover).
func (l *lay) hiddenMember(sp *richtext.Span, fs *flowStyle, k faceKey, pt uint8) {
	p := &l.st.Palette
	fg := rgba(p.Text.R, p.Text.G, p.Text.B, 0.7)
	tg := l.d.addTarget(target{kind: tUser, id: sp.ID, underline: true})
	l.decos = append(l.decos, deco{kind: 1, bg: p.MutedChipBg, padR: l.dpf(2), padB: l.dpf(1), radius: l.dp(3), target: tg, face: k, self: true, part: pt})
	dc := int16(len(l.decos) - 1)
	l.addIcon("user-hide", fs.size, k, fg, dc, tg)
	l.addText("\u00a0"+sp.Text, fs, k, fg, sp.Style, dc, tg)
	l.addClose(l.dpf(2), dc, k)
}

// missingMember is BaseMissingMember (FToV), which MemberSlug draws
// instead of the "@name" pill for a member the store can't name (the
// unknown stub while users/info runs, a non-existent member after):
// MissingText (sSUQ) at its medium size, an empty inline-block 120px by 8
// with border-radius 1000px, its bottom on the line's baseline; filled
// with .c-missing_text--unknown's --dt_color-base-ter, or outlined in
// --non-existent's 1px rgb(--sk_foreground_low_solid) (border-box). No
// link, hover card or plain text: the id is never drawn or copied, and
// the mention lays out again when the member arrives (namesChanged).
// An atomic inline: a line may break before and after it, and holding
// only it a line is a full line box. col is the color it inherits (a
// clamp's "…" after it takes it). (Not ported: MissingText's tooltip,
// "Loading…" or "Private user info".)
func (l *lay) missingMember(miss MemberMiss, k faceKey, col color.NRGBA) {
	l.missingText(miss, 120, k, col)
	if n := len(l.d.names); n > 0 {
		l.d.names[n-1].bar = true
	}
}

// missingText is missingMember's bar, w dp wide (a user group mention's
// MissingUserGroup draws it too).
func (l *lay) missingText(miss MemberMiss, w int, k faceKey, col color.NRGBA) {
	p := &l.st.Palette
	dc := deco{kind: decoMissing, bg: p.Missing, face: k, target: -1, radius: l.dp(4)}
	if miss == MemberGone {
		dc.kind, dc.bg, dc.border = decoMissingGone, color.NRGBA{}, p.MissingLine
	}
	l.decos = append(l.decos, dc)
	l.items = append(l.items, item{kind: itPad, w: l.dpf(float32(w)), deco: -1, own: int16(len(l.decos)), face: k, col: col, target: -1, part: l.curPart, atom: true})
}

// canvasMissing is Quip's slack-control-missing-content (quip-collab-editor
// hs), what a canvas draws for a mention whose model is still loading (a
// Pending span, a member the store can't name yet): an inline-block 20px
// tall holding .missing-icon, a 12px square with radius 3, and
// .missing-text, a 120px by 8 bar with radius 2, 5px apart and 5px in from
// each end, both in rgb(var(--quipBackgroundInverse)) at opacity .15
// (black, white under body.dark-theme; canvas-controller CSS). No text,
// link or hover card: the id is never drawn or copied. An atomic inline,
// like MissingText's bar. col is the colour it inherits.
func (l *lay) canvasMissing(id string, k faceKey, col color.NRGBA) {
	fill := rgba(0, 0, 0, 0.15)
	if l.st.Palette.Dark {
		fill = rgba(255, 255, 255, 0.15)
	}
	l.decos = append(l.decos, deco{kind: decoCanvasMissing, bg: fill, face: k, target: -1})
	l.items = append(l.items, item{kind: itPad, w: l.dpf(5 + 12 + 5 + 120 + 5), deco: -1, own: int16(len(l.decos)), face: k, col: col, target: -1, part: l.curPart, atom: true})
	l.d.pending = append(l.d.pending, id)
}

// cardTime is AttachmentFooterTimestamp's compactTime: the time today,
// "Yesterday"/"Tomorrow" next to it, else the date.
func cardTime(ts string) string {
	sec := int64(0)
	if i := strings.IndexByte(ts, '.'); i >= 0 {
		ts = ts[:i]
	}
	for _, c := range ts {
		if c < '0' || c > '9' {
			return ""
		}
		sec = sec*10 + int64(c-'0')
	}
	if sec <= 0 {
		return ""
	}
	t := time.Unix(sec, 0).Local()
	now := time.Now()
	day := func(x time.Time) time.Time { y, m, d := x.Date(); return time.Date(y, m, d, 0, 0, 0, 0, time.Local) }
	switch day(t).Sub(day(now)) {
	case 0:
		return t.Format(uipref.Layout("3:04 PM"))
	case -24 * time.Hour:
		return "Yesterday"
	case 24 * time.Hour:
		return "Tomorrow"
	}
	return slackDate(sec)
}

// msgCard is MessageAttachmentSlackMessageCard: a 1px otl-ter bordered,
// 12px-radius card (max 716px, c-message_attachment--full_card) with 12px
// padding and 4px gaps: the header row (36px avatar, 8px radius, then
// author 15/900 and the compact time 12px ter on one baseline, and the
// context line 13px ter), the message, its files (8px above). The whole
// card opens the message; hovering it (not its files) turns its border
// otl-sec (.clickable__IV1j0:hover:not(:has(.media__H3NAK:hover))).
//
// With an author_id the avatar and name are the member's (CardMember):
// AttachmentAuthorAvatar's ConnectedBaseAvatar (their own picture,
// interactive, with the hover card) and AttachmentAuthorName's MemberLink
// (their name under Slack's display-name rule in MemberName, whose
// .c-member_name margin-right 4px adds to the byline's 4px), never the
// attachment's author_name (the server's real name, a lone zero-width
// space for some) or its 48px author_icon. The name, the time and the
// context are underlined only on hover, as links in Slack (the
// "underline links" preference doesn't reach them); the context line's
// hover is .context__pPPwj a:hover's box-shadow: inset 0 -1px.
func (l *lay) msgCard(b *richtext.Block, x, y, w int) int {
	a := b.Att
	p := &l.st.Palette
	w = min(w, l.dp(716))
	top := y
	if len(a.Pretext) > 0 { // c-message_attachment_with_pretext
		fs := l.bodyStyle()
		fs.lineH = l.dp(attBodyLH)
		ct := l.enter(attPretextClass)
		l.addSpans(a.Pretext, &fs)
		h, _ := l.flow(x, y, w, &fs)
		l.leave(ct)
		y += h + l.dp(4)
		l.plainAdd("\n")
	}
	bw := max(1, l.dp(1))
	pad := l.dp(12)
	gap := l.dp(4)
	bi := len(l.d.boxes)
	l.d.boxes = append(l.d.boxes, box{kind: bBorder, fill: p.Panel, stroke: p.Border, bw: bw, radius: l.dp(12), target: -1})
	var cardTg int16 = -1
	hi := -1
	if a.FromURL != "" {
		cardTg = l.d.addTarget(target{kind: tLink, url: a.FromURL})
		hi = len(l.d.hits)
		l.d.hits = append(l.d.hits, hit{t: cardTg}) // rect set below; inner hits come later (on top)
		l.d.boxes[bi].target, l.d.boxes[bi].hover = cardTg, p.BorderHover
	}
	cx, cw := x+bw+pad, w-2*(bw+pad)
	cy := y + bw + pad

	// header row
	tx := cx
	headH := 0
	icon, name := a.AuthorIcon, a.AuthorName
	if a.CardMember {
		icon, name = a.CardAvatar, a.CardAuthor
	}
	if icon != "" {
		s := l.dp(36)
		var tg int16 = -1
		if a.AuthorID != "" {
			tg = l.d.addTarget(target{kind: tUser, id: a.AuthorID})
			l.d.hits = append(l.d.hits, hit{r: image.Rect(cx, cy, cx+s, cy+s), t: tg})
		}
		l.d.imgs = append(l.d.imgs, imgPrim{r: image.Rect(cx, cy, cx+s, cy+s), url: icon,
			radii: [4]int{l.dp(8), l.dp(8), l.dp(8), l.dp(8)}, target: tg, px: s})
		tx += s + l.dp(4) + gap
		headH = s
	}
	tw := cx + cw - tx
	// byline: author (15px, 900) and time (12px ter) on one baseline,
	// margin-top -4
	by := cy - l.dp(4)
	fs := l.bodyStyle()
	fs.maxLines, fs.ellipsis = 1, true
	bh := 0
	{
		ct := l.enter(attAuthorClass)
		nk := l.faceFor(font.Font{Typeface: l.st.Face, Weight: font.Black}, l.sp(15), 0)
		var tg int16 = -1
		if a.AuthorID != "" {
			tg = l.d.addTarget(target{kind: tUser, id: a.AuthorID, underline: true})
		} else if a.AuthorLink != "" {
			tg = l.d.addTarget(target{kind: tLink, url: a.AuthorLink, underline: true})
		}
		l.addText(name, &fs, nk, p.Text, 0, -1, tg)
		if t := cardTime(a.MsgTS); t != "" {
			if name != "" {
				m := l.dpf(4) // .authorName__Z7I7M margin-right
				if a.CardMember {
					m += l.dpf(4) // MemberName's .c-member_name margin-right
				}
				l.addPad(m, -1, nk)
			}
			tk := l.faceFor(font.Font{Typeface: l.st.Face}, l.sp(12), 0)
			var ttg int16 = -1
			if a.FromURL != "" {
				ttg = l.d.addTarget(target{kind: tLink, url: a.FromURL, underline: true})
			}
			i0 := len(l.items)
			l.addText(t, &fs, tk, p.CardFooter, 0, -1, ttg)
			// the full date and time after 300ms (AttachmentFooterTimestamp's
			// compactTime tooltip, getFullTimestamp)
			if full := fullTimestamp(a.MsgTS, time.Now()); full != "" {
				l.d.tips = append(l.d.tips, full)
				for i := i0; i < len(l.items); i++ {
					l.items[i].tip = int16(len(l.d.tips))
				}
			}
		}
		h, _ := l.flow(tx, by, tw, &fs)
		l.leave(ct)
		l.plainAdd("\n")
		bh = h - l.dp(4)
	}
	// context: 13px ter, margin-bottom 4; the channel is InlineChannelEntity
	ctxH := 0
	if len(a.Context) > 0 {
		ct := l.enter(attFooterClass)
		cs := l.small(p.CardFooter)
		cs.maxLines, cs.ellipsis = 1, true
		var tg int16 = -1
		if a.ContextLink != "" {
			tg = l.d.addTarget(target{kind: tLink, url: a.ContextLink, inset: true})
		}
		k := l.faceFor(cs.face, cs.size, 0)
		for _, sp := range a.Context {
			switch sp.Kind {
			case richtext.Channel:
				ic := "hash"
				if a.ContextLock {
					ic = "lock"
				}
				l.addIcon(ic, l.dp(13), k, p.CardFooter, -1, tg)
				l.addPad(l.dpf(1), -1, k) // margin-right 2 (the icon item ends with 1px)
				l.addText(strings.TrimPrefix(sp.Text, "#"), &cs, k, p.CardFooter, 0, -1, tg)
			default:
				l.addText(sp.Text, &cs, k, p.CardFooter, 0, -1, tg)
			}
		}
		h, _ := l.flow(tx, cy+bh, tw, &cs)
		l.leave(ct)
		l.plainAdd("\n")
		ctxH = h + l.dp(4)
	}
	headH = max(headH, bh+ctxH)
	cy += headH

	// the message
	if len(a.Text) > 0 {
		cy += gap
		text := a.Text
		if short, cut := truncateBlocks(text, shareMaxChars, shareMaxNewlines); cut {
			if l.expanded[a] {
				text = withExpander(append([]richtext.Block(nil), text...), false)
			} else {
				text = withExpander(short, true)
			}
		}
		l.expandAt = a
		ct := l.enter(attTextClass)
		cy += l.blocks(text, cx, cy, cw, false)
		l.leave(ct)
		l.expandAt = nil
		l.plainAdd("\n")
	}
	if cardTg >= 0 { // the card's own links hover it too; its files don't
		l.d.boxes[bi].tgTo = int16(len(l.d.targets) - 1)
	}
	// media: the message's files
	if len(b.Children) > 0 {
		cy += gap + l.dp(8)
		cy += l.blocks(b.Children, cx, cy, cw, false)
	}
	bot := cy + pad + bw
	r := image.Rect(x, y, x+w, bot)
	l.d.boxes[bi].r = r
	if hi >= 0 {
		l.d.hits[hi].r = r
	}
	return bot - top
}
