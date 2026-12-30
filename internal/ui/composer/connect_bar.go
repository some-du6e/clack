package composer

import (
	"image"
	"image/color"
	"strconv"
	"strings"

	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

// The Slack Connect context bar (BaseContextBarV2 type "shared":
// BaseContextBarSharedContent, SharedChannelConnectionInfoText 8e62,
// SharedChannelConnectionInfoIcon 1Izz; boot-shared build d4845cd3e2ea).
// When it shows and what it reads is core/connect_bar.go. It is over the
// box in the channel and in its threads alike (0LFh's rule has no thread
// or view test).
//
//   - .p-context_bar_v2: padding 12px, top corners 8px, the 6px filler,
//     over .p-context_bar_v2--campfire-default (campfire 0; dark 5) or
//     --campfire-high_viz (10; dark 20). The --teal class the bar also has
//     comes earlier in the sheet and loses to them.
//   - .p-context_bar_v2__icon: 16px high, 1px down, 12px before the text:
//     up to three organizations' 16px icons, each after the first 6px over
//     the one before it (.p-connection_info_icon__icon + __icon: margin
//     -6px, a 2px primary_background edge on its left).
//   - The sentence, 13/18. The count is a bold link to channel details'
//     Members under those organizations' filter; the organizations' names
//     are plain after it. With nobody external in the channel it says who
//     can view it, the names bold; in a DM, whom the person is from. Before
//     the count is read it is MissingText "large" (160x8), and a team not
//     read yet is BaseMissingTeam's bar.
//
// Not here: the trial sentences ("connected through your free trial …"),
// Instant Slack's, and "Review guidelines" (an org's Slack Connect
// guidelines, which Clack doesn't read).

var nsSharedChannels = i18n.NS("shared_channels")

// connectBar is the bar's state.
type connectBar struct {
	link widget.Clickable
	// what the last frame drew (tests): the sentence ("" while the count
	// loads), the icons' teams and the link's box in the bar
	text   string
	teams  []string
	linkAt image.Rectangle
	h      int
}

// ConnectBar is the Slack Connect bar the last frame drew: its sentence
// ("" while the count loads), its icons' teams (none: no bar) and its
// link's box in the window (tests).
func (c *Composer) ConnectBar() (text string, teams []string, link image.Rectangle) {
	x := &c.xbar
	link = x.linkAt
	if !link.Empty() {
		m := 20
		if c.ts != "" {
			m = 16
		}
		link = link.Add(c.Origin).Add(image.Pt(m, c.top-x.h)) // at 1x
	}
	return x.text, x.teams, link
}

// connectPiece is a run of the sentence: words in a style, the link, or
// (bar > 0) a loading bar that many CSS px wide.
type connectPiece struct {
	text       string
	bold, link bool
	bar        int
}

// connectCount is getFormattedExternalMemberCount (u875): the number up to
// 50, then rounded down with a "+": by 50 to 1,000, by 500 to 10,000 and
// by 1,000 over that, abbreviated.
func connectCount(n int) string {
	if n <= 50 {
		return strconv.Itoa(n)
	}
	step := 50
	switch {
	case n >= 10000:
		step = 1000
	case n > 1000:
		step = 500
	}
	n = n / step * step
	loc := i18n.Locale()
	switch {
	case n >= 1e6:
		return i18n.FormatNumber(loc, float64((n+5000)/10000)/100) + "m+"
	case n >= 10000:
		return i18n.FormatNumber(loc, float64(n)/1000) + "k+"
	}
	return i18n.FormatNumber(loc, float64(n)) + "+"
}

// connectPieces is the bar's sentence for b; name is a team's name, ""
// before it is read.
func connectPieces(b core.ConnectBar, name func(id string) string) []connectPiece {
	team := func(i int) string {
		if i < len(b.Teams) {
			return name(b.Teams[i])
		}
		return ""
	}
	var parts []i18n.Part
	args := func(kv ...any) []any { // an unread name keeps its place
		for i := 1; i < len(kv); i += 2 {
			if kv[i] == "" {
				kv[i] = "\u2026"
			}
		}
		return append(kv, "showTrailingPeriod", "")
	}
	n := len(b.Teams)
	boldNames := true
	switch {
	case b.Kind == "im":
		who := b.Name
		if uipref.Get().DisplayRealNames && b.RealName != "" {
			who = b.RealName
		}
		parts = nsSharedChannels.RT("{memberName} is from {teamName}", args("memberName", who, "teamName", team(0))...)
	case !b.Counted:
		return []connectPiece{{bar: 160}}
	case b.External == 0 && n == 1:
		parts = nsSharedChannels.RT("<strong>{teamName}</strong> can view this channel{showTrailingPeriod}", args("teamName", team(0))...)
	case b.External == 0 && n == 2:
		parts = nsSharedChannels.RT("<strong>{firstTeamName}</strong> and <strong>{secondTeamName}</strong> can view this channel{showTrailingPeriod}",
			args("firstTeamName", team(0), "secondTeamName", team(1))...)
	case b.External == 0:
		parts = nsSharedChannels.RT("<strong>{numConnectedTeams} external organizations</strong> can view this channel{showTrailingPeriod}",
			args("numConnectedTeams", n)...)
	default:
		boldNames = false
		const head = "<strong>{numExternalMembers} external {totalExtMembers, plural, =1 {person} other {people}}</strong> {totalExtMembers, plural, =1 {is} other {are}} from "
		num := []any{"numExternalMembers", connectCount(b.External), "totalExtMembers", b.External}
		switch n {
		case 1:
			parts = nsSharedChannels.RT(head+"{teamName}{showTrailingPeriod}", args(append(num, "teamName", team(0))...)...)
		case 2:
			parts = nsSharedChannels.RT(head+"{firstTeamName} and {secondTeamName}{showTrailingPeriod}",
				args(append(num, "firstTeamName", team(0), "secondTeamName", team(1))...)...)
		default:
			parts = nsSharedChannels.RT(head+"{numConnectedTeams} organizations{showTrailingPeriod}",
				args(append(num, "numConnectedTeams", n)...)...)
		}
	}
	var out []connectPiece
	for _, p := range parts {
		q := connectPiece{text: p.Text, bold: p.Tag == "strong"}
		isTeam := false
		switch p.Arg {
		case "teamName", "firstTeamName":
			isTeam, q.bar = true, missingTeamBar(team(0))
		case "secondTeamName":
			isTeam, q.bar = true, missingTeamBar(team(1))
		}
		if isTeam {
			q.bold = boldNames
		} else if p.Tag == "strong" && !boldNames {
			q.link = true
		}
		if k := len(out) - 1; k >= 0 && q.link && out[k].link {
			out[k].text += q.text // one link
			continue
		}
		out = append(out, q)
	}
	return out
}

// missingTeamBar is BaseMissingTeam's bar for a team without a name yet
// (MissingText "random" is one of 80, 120 and 160; Clack's is the middle
// one), 0 once it has one.
func missingTeamBar(name string) int {
	if name == "" {
		return 120
	}
	return 0
}

// connectBarBg is the bar's fill.
func connectBarBg(dark, high bool) color.NRGBA {
	tok := "0"
	switch {
	case dark && high:
		tok = "20"
	case dark:
		tok = "5"
	case high:
		tok = "10"
	}
	c, _ := css.ParseColor("rgb(" + css.SlackVars(dark)["--dt_color-plt-campfire-"+tok] + ")")
	return c
}

// layoutConnectBar draws the bar where Slack has it (zero dimensions
// otherwise).
func (c *Composer) layoutConnectBar(gtx layout.Context) layout.Dimensions {
	c.xbar.text, c.xbar.teams, c.xbar.linkAt, c.xbar.h = "", nil, image.Rectangle{}, 0
	a := c.api.a
	// a viewer who can't post here has the notice alone (MessagePaneInput
	// returns it before the bar; InputContainer's bar needs userCanPost)
	if a == nil || c.noDraft() || c.roadblock != "" {
		return layout.Dimensions{}
	}
	b, ok := a.ConnectBar(c.ch)
	if !ok {
		return layout.Dimensions{}
	}
	if c.xbar.link.Clicked(gtx) && popups.OpenChannelMembers != nil {
		filter := "external_teams"
		if len(b.Teams) == 1 {
			filter = b.Teams[0]
		}
		popups.OpenChannelMembers(c.ch, filter)
	}
	th := c.h.Theme()
	w, pad := gtx.Constraints.Max.X, gtx.Dp(12)
	shown := b.Teams[:min(3, len(b.Teams))]
	c.xbar.teams = shown
	ic, step := gtx.Dp(16), gtx.Dp(10)
	tx := pad + ic + step*(len(shown)-1) + gtx.Dp(12)

	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(max(w-tx-pad, 1), 1<<20)}
	textH := c.connectText(g, b, connectPieces(b, func(id string) string {
		name, _, _ := a.TeamSoon(id, 16)
		return name
	}))
	call := m.Stop()
	c.xbar.linkAt = c.xbar.linkAt.Add(image.Pt(tx, pad))

	H := max(textH, gtx.Dp(1)+ic) + 2*pad
	c.xbar.h = H
	rr := clip.RRect{Rect: image.Rect(0, 0, w, H+gtx.Dp(6)), NW: gtx.Dp(8), NE: gtx.Dp(8)}
	paint.FillShape(gtx.Ops, connectBarBg(th.Dark, b.HighViz), rr.Op(gtx.Ops))
	for i, id := range shown {
		name, icon, _ := a.TeamSoon(id, 16)
		pt := image.Pt(pad+i*step, pad+gtx.Dp(1))
		if i > 0 { // box-shadow -2px 0, -2px 1px, -2px -1px
			r := image.Rectangle{Min: pt, Max: pt.Add(image.Pt(ic, ic))}.Sub(image.Pt(gtx.Dp(2), 0))
			r.Min.Y -= gtx.Dp(1)
			r.Max.Y += gtx.Dp(1)
			theme.RRect(gtx, r, gtx.Dp(4), th.C.Bg)
		}
		popups.TeamIcon(gtx, c.h, th, popups.SharedTeam{Name: name, Icon: icon}, pt, 16)
	}
	off := op.Offset(image.Pt(tx, pad)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	off.Pop()
	return layout.Dimensions{Size: image.Pt(w, H)}
}

// connectText draws the sentence, wrapped to the width, and returns its
// height. The link stays on one line.
func (c *Composer) connectText(gtx layout.Context, b core.ConnectBar, ps []connectPiece) int {
	th := c.h.Theme()
	base := textStyle{Size: 13, LineHeight: 18, Color: th.C.Fg}
	lh, W := gtx.Sp(18), gtx.Constraints.Max.X
	x, line := 0, 0
	var said strings.Builder
	place := func(sz int, space bool) image.Point {
		if x > 0 && x+sz > W && !space {
			x, line = 0, line+1
		}
		p := image.Pt(x, line*lh)
		x += sz
		return p
	}
	loose := gtx
	loose.Constraints = layout.Constraints{Max: image.Pt(1<<20, lh)}
	for _, p := range ps {
		st := base
		if p.bold || p.link {
			st.Weight = font.Bold
		}
		switch {
		case p.bar > 0:
			// .c-missing_text: an 8px inline-block pill on the baseline
			sz := image.Pt(min(gtx.Dp(unit.Dp(p.bar)), W), gtx.Dp(8))
			at := place(sz.X, false).Add(image.Pt(0, gtx.Sp(13)-sz.Y))
			col, _ := css.ParseColor(css.SlackVars(th.Dark)["--dt_color-base-ter"])
			theme.RRect(gtx, image.Rectangle{Min: at, Max: at.Add(sz)}, sz.Y/2, col)
		case p.link:
			st.Color = th.C.Link
			if b.HighViz { // --high_viz .c-link--button: light-dark(#1d1c1d, #fff)
				st.Color = color.NRGBA{R: 0x1d, G: 0x1c, B: 0x1d, A: 0xff}
				if th.Dark {
					st.Color = color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
				}
			}
			m := op.Record(gtx.Ops)
			d := c.xbar.link.Layout(loose, func(gtx layout.Context) layout.Dimensions {
				pointer.CursorPointer.Add(gtx.Ops)
				d := label(gtx, th.Shaper, st, p.text)
				if c.xbar.link.Hovered() {
					y := d.Size.Y - d.Baseline + gtx.Dp(2)
					theme.Fill(gtx, image.Rect(0, y, d.Size.X, y+max(1, gtx.Dp(1))), st.Color)
				}
				return d
			})
			call := m.Stop()
			at := place(d.Size.X, false)
			off := op.Offset(at).Push(gtx.Ops)
			call.Add(gtx.Ops)
			off.Pop()
			c.xbar.linkAt = image.Rectangle{Min: at, Max: at.Add(d.Size)}
			said.WriteString(p.text)
		default:
			for _, wd := range richWords(p.text) {
				m := op.Record(gtx.Ops)
				d := label(loose, th.Shaper, st, wd)
				call := m.Stop()
				off := op.Offset(place(d.Size.X, strings.TrimSpace(wd) == "")).Push(gtx.Ops)
				call.Add(gtx.Ops)
				off.Pop()
			}
			said.WriteString(p.text)
		}
	}
	c.xbar.text = said.String()
	return (line + 1) * lh
}
