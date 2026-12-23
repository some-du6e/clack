package ui

import (
	"context"
	"html"
	"image"
	"image/color"
	"log"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/views"
)

// An email file's FileDetails in the secondary view (boot-shared eg5B,
// FkQ0; new_email_rendering, on for Hack Club): the email's header
// (MessageFileHeader's onEmailHeaderClick, toFileDetails) and its View
// file details open it.
//
//   - FileDetails' flexpane (p-file_flexpane--detail): the title "Email"
//     (titleContent for an email under new_email_rendering) and the close
//     button (.p-flexpane_header__primary: 49px, padding 0 12px 0 16px,
//     18px Black, 15px under p-flexpane_header--smaller). The line under
//     it shows only once the body has scrolled 20px (hideBottomBorder,
//     view_header_overflow_borders). The body scrolls.
//   - EmailFileDetailsContent: the file entity with the email's time,
//     then From, To, Cc, Body (the whole email: files.info's
//     simplified_html, else the message's preview) and Attachments
//     (richview's EmailDetails, email.go).
//   - Body is EmailIframe's page of url_private?iframe=1 in a box of
//     fixed height that scrolls on its own, with a scrollbar thumb; Clack
//     draws that document with its own engine (slackc.Page), and files.info's
//     simplified_html when it can't be read (simplified_html has the email's
//     stylesheet inlined, which Slack's page leaves out: it draws far larger).
//     It is white with dark text in either theme: the dark client sets color-scheme dark, so Chromium
//     backs the light page's iframe with white.
//   - A link in the body asks first when it is http(s)
//     (openLinkRedirectModal's "Open Link"); a mailto opens.
//   - Under the email, the Shared in section (renderSharedInSection,
//     2TKv FileShareContext: views.FileShares).
//   - The flexpane's footer (.p-flexpane__footer: a top rule, 16px 20px
//     in, its buttons 8px apart) is renderReferencesFooter, FileActions
//     with isFileDetails (v1+y): for an email only renderShare(true),
//     "Share File…" with share-message as an outline button that fills
//     the row (display_flex flex_one: the icon 8px before the label), and
//     More actions, ellipsis-vertical-filled at 20 in a 36px button
//     (p-file_details__references_more_actions). Share opens the share
//     dialog and More actions the file's menu, as the message's
//     FileActions do (messages' FileAction). Not ported: the
//     showDownloadAndShareActions gate (enable_new_channel_settings'
//     channel download settings), as the message's FileActions.

var emailDetailsNS = i18n.NS("file-details")

// emailPaneTitle is FileDetails' titleContent for an email.
func emailPaneTitle() string { return emailDetailsNS.T("Email") }

var _ messages.EmailOpener = (*App)(nil)

// OpenEmailFile opens email file f, shared in message ch/ts, in the
// secondary view (messages.EmailOpener).
func (a *App) OpenEmailFile(f *richtext.File, ch, ts string) {
	if f == nil || f.Email == nil || f.ID == "" {
		return
	}
	if p, ok := a.secondary.view.(*emailPane); ok && a.secondary.kind == secEmail && a.secondary.open() && p.file().ID == f.ID {
		return
	}
	p := &emailPane{a: a, msg: f, ch: ch, ts: ts}
	p.list.Axis = layout.Vertical
	p.bodyList.Axis = layout.Vertical
	a.secondary = secondaryState{kind: secEmail, channel: ch, ts: ts, width: a.secondary.width}
	a.secondary.view = p
	if c := a.Core(); c != nil {
		p.loading = true
		go func() { // the whole email (fetchAndUpsertFileById)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			sf, err := c.EmailFile(ctx, f.ID)
			var full *richtext.File
			if err == nil && sf != nil {
				full = richtext.EmailFile(sf, c.S)
			}
			src := f.URL
			if full != nil && full.URL != "" {
				src = full.URL
			}
			doc, err := c.EmailPage(ctx, src)
			if err != nil {
				log.Printf("email %s: page: %v", f.ID, err)
			}
			a.Post(func() {
				if full != nil && full.Email != nil {
					p.full = full
					p.view, p.body = nil, nil
				}
				p.doc, p.loading = doc, false
				p.closePage()
				a.Invalidate()
			})
		}()
	}
	a.Invalidate()
}

// emailPane is FileDetails for an email.
type emailPane struct {
	a      *App
	msg    *richtext.File // the message's copy
	full   *richtext.File // files.info's, once read
	ch, ts string

	close widget.Clickable
	list  layout.List
	view  *richview.View

	// the email's body, scrolling in the box view leaves for it, in the
	// light style whatever the theme: page is its own HTML and CSS, body
	// the blocks drawn when it has no HTML (or too much to lay out)
	page     *slackc.Page
	noPage   bool
	body     *richview.View
	bodyList widget.List
	bodyH    int    // the body's content height, as last laid out
	doc      string // Slack's email page, once read
	loading  bool
	bodySt   *richview.Style

	shares      *views.FileShares // the Shared in section
	share, more widget.Clickable  // the footer's buttons
	moreTip     popups.TipState
	org         originTracker   // the pane's window origin
	foot        image.Point     // the footer in the pane
	shareR      image.Rectangle // the footer's buttons in the window
	moreR       image.Rectangle
}

func (p *emailPane) file() *richtext.File {
	if p.full != nil {
		return p.full
	}
	return p.msg
}

func (p *emailPane) Layout(gtx layout.Context) layout.Dimensions {
	a := p.a
	th := a.th
	c := &th.C
	sz := gtx.Constraints.Max
	hh := gtx.Dp(theme.HeaderH)
	bs := gtx.Dp(28)
	cx := sz.X - gtx.Dp(12) - bs
	tx := gtx.Dp(16)
	title := emailPaneTitle()
	var ts unit.Sp = 18
	if core := a.Core(); core != nil && core.SmallerSecondaryHeaders() {
		ts = 15
	}
	tw := min(th.Measure(gtx, ts, theme.Black, title), cx-gtx.Dp(8)-tx)
	at(gtx, image.Pt(tx, 0), image.Pt(tw+1, hh), func(gtx layout.Context) layout.Dimensions {
		return vcenter(gtx, hh, func(gtx layout.Context) layout.Dimensions {
			return th.Label(gtx, ts, theme.Black, c.Fg, title)
		})
	})
	at(gtx, image.Pt(cx, (hh-bs)/2), image.Pt(bs, bs), func(gtx layout.Context) layout.Dimensions {
		return iconButton(gtx, &p.close, "close", 28, 18, c.FgMuted, c.BgHover, 8)
	})
	if clicked(&p.close) {
		a.CloseSecondary()
		return layout.Dimensions{Size: sz}
	}
	if p.view == nil {
		doc := richtext.Doc{Blocks: []richtext.Block{{Kind: richtext.FileBlock, File: p.file()}}}
		p.view = richview.New(doc, richview.Options{EmailDetails: true, CompactFiles: true, Channel: p.ch, TS: p.ts})
	}
	if p.shares == nil {
		p.shares = views.NewFileShares(a, p.file().ID)
	}
	fh := 2*gtx.Dp(16) + gtx.Dp(36) + max(1, gtx.Dp(1)) // the footer
	bh := max(sz.Y-hh-fh, 0)
	atExact(gtx, image.Pt(0, hh), image.Pt(sz.X, bh), func(gtx layout.Context) layout.Dimensions {
		return p.list.Layout(gtx, 2, func(gtx layout.Context, i int) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			if i == 1 {
				return p.shares.Layout(gtx, a.winSize.Y)
			}
			d := p.view.Layout(gtx, messages.RichStyle(a), emailPaneHandler{a})
			p.layoutBody(gtx)
			return d
		})
	})
	// the header's line, over what has scrolled under it
	scrolled := p.list.Position.First > 0 || p.list.Position.Offset >= gtx.Dp(20)
	if core := a.Core(); scrolled || core == nil || !core.ViewHeaderOverflowBorders() {
		theme.Fill(gtx, image.Rect(0, hh, sz.X, hh+max(1, gtx.Dp(1))), theme.OtlTer(th))
	}
	p.foot = image.Pt(0, hh+bh)
	at(gtx, p.foot, image.Pt(sz.X, fh), func(gtx layout.Context) layout.Dimensions { return p.footer(gtx, sz) })
	p.org.track(gtx, a) // last: over everything (pass-through), for the menu's anchor
	return layout.Dimensions{Size: sz}
}

// layoutBody draws EmailIframe in the box the details view left for it:
// a page as tall as the box, the email scrolling in it.
func (p *emailPane) layoutBody(gtx layout.Context) {
	r := p.view.EmailBodyRect()
	f := p.file()
	if r.Empty() || f.Email == nil {
		return
	}
	if p.loading { // EmailIframe's spinner until it loads
		theme.Fill(gtx, r, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff})
		d := gtx.Dp(64)
		at(gtx, r.Min.Add(r.Size().Sub(image.Pt(d, d)).Div(2)), image.Pt(d, d), func(gtx layout.Context) layout.Dimensions {
			blue := color.NRGBA{R: 0x12, G: 0x64, B: 0xa3, A: 0xff}
			popups.InfiniteSpinner(gtx, d, false, blue, blue)
			return layout.Dimensions{Size: image.Pt(d, d)}
		})
		return
	}
	if p.page == nil && !p.noPage {
		if p.doc != "" {
			p.page = slackc.NewPage(p.doc, p.a.OpenEmailLink)
		}
		if p.page == nil && f.Email.HTML != "" {
			p.page = slackc.NewPage(f.Email.HTML, p.a.OpenEmailLink)
		}
		p.noPage = p.page == nil
	}
	if p.page != nil {
		// the canvas colour is known once the page is styled, and goes under it
		m := op.Record(gtx.Ops)
		p.scrollBody(gtx, r, p.page.Layout)
		call := m.Stop()
		theme.Fill(gtx, r, p.page.Background())
		call.Add(gtx.Ops)
		return
	}
	p.layoutBlocks(gtx, r)
}

func (p *emailPane) closePage() {
	if p.page != nil {
		p.page.Close()
	}
	p.page, p.noPage = nil, false
}

// layoutBlocks is the body as blocks: an email's plain text, or HTML past
// the page's caps.
func (p *emailPane) layoutBlocks(gtx layout.Context, r image.Rectangle) {
	if p.body == nil {
		e := p.file().Email
		src := e.HTML
		if src == "" {
			src = "<div>" + strings.ReplaceAll(html.EscapeString(e.PlainText), "\n", "<br>") + "</div>"
		}
		doc := richtext.Doc{Blocks: richtext.EmailBlocksOf(src)}
		p.body = richview.New(doc, richview.Options{EmailBody: true})
	}
	if p.bodySt == nil {
		base := messages.RichStyle(p.a)
		p.bodySt = richview.NewStyle(p.a.th.Shaper, base.Images, richview.LightPalette())
		p.bodySt.Face, p.bodySt.EmojiURL = base.Face, base.EmojiURL
		p.bodySt.Embolden = theme.BodyEmboldenFor(theme.LightPalette.Fg)
	}
	theme.Fill(gtx, r, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff})
	p.scrollBody(gtx, r, func(gtx layout.Context) layout.Dimensions {
		// the page's own body padding
		return layout.UniformInset(12).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
			return p.body.Layout(gtx, p.bodySt, emailPaneHandler{p.a})
		})
	})
}

// scrollBody scrolls w in the body's box r, with a thumb while it overflows.
func (p *emailPane) scrollBody(gtx layout.Context, r image.Rectangle, w layout.Widget) {
	l := &p.bodyList
	view := r.Dy()
	// the thumb's drag and track clicks, against the last frame's height
	if p.bodyH > view {
		scrolled := min(max(l.Position.Offset, 0), p.bodyH-view)
		l.Scrollbar.Update(gtx, layout.Vertical, float32(scrolled)/float32(p.bodyH), float32(scrolled+view)/float32(p.bodyH))
		if d := l.Scrollbar.ScrollDistance(); d != 0 {
			l.Position.Offset = min(max(scrolled+int(d*float32(p.bodyH)), 0), p.bodyH-view)
			l.Position.BeforeEnd = true
		}
	}
	at(gtx, r.Min, r.Size(), func(gtx layout.Context) layout.Dimensions {
		return l.List.Layout(gtx, 1, func(gtx layout.Context, _ int) layout.Dimensions {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
			d := w(gtx)
			p.bodyH = d.Size.Y
			return d
		})
	})
	if p.bodyH <= view {
		return
	}
	scrolled := min(max(l.Position.Offset, 0), p.bodyH-view)
	track := image.Rect(r.Max.X-gtx.Dp(10), r.Min.Y+gtx.Dp(2), r.Max.X-gtx.Dp(2), r.Max.Y-gtx.Dp(2))
	th := min(max(track.Dy()*view/p.bodyH, gtx.Dp(24)), track.Dy())
	y := track.Min.Y + (track.Dy()-th)*scrolled/(p.bodyH-view)
	thumb := image.Rect(track.Min.X, y, track.Max.X, y+th)
	func() {
		defer clip.Rect(track).Push(gtx.Ops).Pop()
		l.Scrollbar.AddTrack(gtx.Ops)
	}()
	func() {
		defer clip.Rect(thumb).Push(gtx.Ops).Pop()
		l.Scrollbar.AddIndicator(gtx.Ops)
		l.Scrollbar.AddDrag(gtx.Ops)
	}()
	// Chromium's light thumb: the page's colour scheme is light
	col := color.NRGBA{A: 0x55}
	if l.Scrollbar.IndicatorHovered() || l.Scrollbar.Dragging() {
		col.A = 0x80
	}
	paint.FillShape(gtx.Ops, col, clip.UniformRRect(thumb, thumb.Dx()/2).Op(gtx.Ops))
}

// emailShareLabel is getShareLabel(true) for an email file.
func emailShareLabel() string { return i18n.T("file", "Share File\u2026") }

// footer is the flexpane's footer: the top rule, then Share File… filling
// the row and More actions.
func (p *emailPane) footer(gtx layout.Context, pane image.Point) layout.Dimensions {
	a := p.a
	th := a.th
	w := gtx.Constraints.Max.X
	share := p.share.Clicked(gtx) // popups.Button's Layout drains its clicks
	// border-top
	theme.Fill(gtx, image.Rect(0, 0, w, max(1, gtx.Dp(1))), theme.OtlTer(th))
	y := max(1, gtx.Dp(1)) + gtx.Dp(16)
	x, bh := gtx.Dp(20), gtx.Dp(36)
	mx := w - gtx.Dp(20) - bh // More actions at the right
	sw := max(mx-gtx.Dp(8)-x, 0)
	at(gtx, image.Pt(x, y), image.Pt(sw, bh), func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = sw
		return popups.Button(gtx, th, &p.share, popups.BtnOutline, popups.BtnMedium, emailShareLabel(), "share-message", float32(sw)/gtx.Metric.PxPerDp)
	})
	at(gtx, image.Pt(mx, y), image.Pt(bh, bh), func(gtx layout.Context) layout.Dimensions {
		d := iconButton(gtx, &p.more, "ellipsis-vertical-filled", 36, 20, th.C.FgMuted, th.C.BgHover, 8)
		p.moreTip.Delay = 60 * time.Millisecond
		popups.Tooltip(gtx, th, &p.moreTip, p.more.Hovered(), d.Size, popups.Above, i18n.T("file", "More actions"), "")
		return d
	})
	// where they are in the window (the pane sits at the window's right
	// until the pointer has crossed it)
	org := p.org.get(image.Pt(a.winSize.X-pane.X, a.winSize.Y-pane.Y)).Add(p.foot)
	p.shareR = image.Rect(x, y, x+sw, y+bh).Add(org)
	p.moreR = image.Rect(mx, y, mx+bh, y+bh).Add(org)
	if share {
		if m, ok := p.message(); ok {
			a.ShowOverlay(popups.NewForwardModal(a, m))
		}
	}
	if clicked(&p.more) {
		if m, ok := p.message(); ok {
			if mn := popups.NewFileActionsMenu(a, p.moreR, m, p.file(), false); mn != nil {
				a.ShowOverlay(mn)
			}
		}
	}
	return layout.Dimensions{Size: image.Pt(w, gtx.Constraints.Max.Y)}
}

// message is the message the email was shared in.
func (p *emailPane) message() (core.Message, bool) {
	c := p.a.Core()
	if c == nil {
		return core.Message{}, false
	}
	m, ok := c.S.Find(p.ch, p.ts)
	if !ok {
		return core.Message{}, false
	}
	return c.MessageFromSlack(p.ch, &m), true
}

// emailPaneHandler is the pane's links: members open their profile, an
// address mails it, the body's links ask first (EmailLinkHandler).
type emailPaneHandler struct{ a *App }

func (h emailPaneHandler) OpenURL(u string)                       { openURL(u) }
func (h emailPaneHandler) OpenUser(id string, anchor image.Point) { h.a.OpenProfile(anchor, id) }
func (h emailPaneHandler) OpenChannel(id string)                  { h.a.Navigate("c/" + id) }
func (h emailPaneHandler) OpenUsergroup(string, image.Point)      {}
func (h emailPaneHandler) OpenImage(img richtext.Image)           { openURL(img.URL) }
func (h emailPaneHandler) OpenFile(f *richtext.File)              { popups.OpenFileCard(h.a, f, openURL) }
func (h emailPaneHandler) Button(b richtext.Button) {
	if b.URL != "" {
		openURL(b.URL)
	}
}
func (h emailPaneHandler) OpenEmailLink(u string) { h.a.OpenEmailLink(u) }

// OpenEmailLink is EmailIframe's link click: an http(s) link opens
// LinkRedirectModal (wwJm: "Open Link", the URL, Cancel and Open Link),
// any other opens (window.open).
func (a *App) OpenEmailLink(u string) {
	lu := strings.ToLower(u)
	if !strings.HasPrefix(lu, "http://") && !strings.HasPrefix(lu, "https://") {
		openURL(u)
		return
	}
	ns := i18n.NS("hide-user")
	th := a.th
	popups.Confirm(a, ns.T("Open Link"), ns.T("You\u2019re opening a link you received in an email. Make sure the following URL is where you want to go."),
		ns.T("Open Link"), false, func(gtx layout.Context) layout.Dimensions {
			// c-pillow_file__link_redirect_link: the URL under the text
			return th.Layout(gtx, theme.TextStyle{Size: 15, Weight: theme.Bold, Color: th.C.Fg, LineHeight: 22}, u)
		}, func() { openURL(u) })
}
