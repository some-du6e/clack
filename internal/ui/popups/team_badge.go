package popups

import (
	"image"
	"image/color"
	"strings"
	"time"

	"gioui.org/gesture"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"

	"github.com/some-du6e/clack/internal/ui/theme"
)

// Slack's TeamIcon beside an external sender (build d4845cd3e2ea):
//
//   - on an avatar of 32px or more (BaseAvatar YN+Y renderBadgeOrPresence,
//     getCustomBadgeIconRenderer): <TeamIcon className="c-avatar__icon
//     c-avatar__team_icon" size=16>, .c-avatar__icon{position:absolute;
//     bottom:-2px;right:-2px}, .c-avatar__team_icon{box-shadow:0 0 0 2px
//     primary_background};
//   - before the name in Compact (BaseMessageSender AC4g renderTeamIcon):
//     size 16, "nudge_top_3 margin_right_25 inline_flex align_top".
//
// Both have the organization's name as a tooltip (BaseTeamIcon
// showTooltip: position top, BaseTooltip's 150 ms).

const (
	// TeamBadgeSize is the icon's size, TeamBadgeMin the smallest avatar
	// that carries one (CSS px).
	TeamBadgeSize = 16
	TeamBadgeMin  = 32
)

// TeamBadge is one such icon's hover state.
type TeamBadge struct {
	hover gesture.Hover
	tip   TipState
	// drawn is the team last drawn and at its box there (tests)
	drawn string
	at    image.Rectangle
}

// Drawn is the team the badge last drew ("" for none) and its box, in the
// coordinates of the widget it was drawn on (tests).
func (b *TeamBadge) Drawn() (team string, at image.Rectangle) { return b.drawn, b.at }

// Showing reports whether the tooltip is up at now (tests).
func (b *TeamBadge) Showing(now time.Time) bool { return b.tip.Showing(now) }

// Hovered reports whether the pointer was over it last frame (tests).
func (b *TeamBadge) Hovered() bool { return b.tip.hovered }

// Reset forgets the last drawn team: the avatar has none this frame.
func (b *TeamBadge) Reset() { b.drawn, b.at = "", image.Rectangle{} }

// OnAvatar draws team's badge on the corner of the av px avatar at the
// origin, ringed with bg (the pane's background). Call it after the avatar,
// outside its clip: the badge hangs 2px over the edge.
func (b *TeamBadge) OnAvatar(gtx layout.Context, h Host, th *theme.Theme, team string, av int, bg color.NRGBA) {
	b.Reset()
	if team == "" || av < dp(gtx, TeamBadgeMin) {
		return
	}
	s, over, ringW := dp(gtx, TeamBadgeSize), dp(gtx, 2), dp(gtx, 2)
	pt := image.Pt(av+over-s, av+over-s)
	r := image.Rectangle{Min: pt, Max: pt.Add(image.Pt(s, s))}
	rrect(gtx, r.Inset(-ringW), dp(gtx, 4)+ringW, bg)
	b.Icon(gtx, h, th, team, pt)
}

// Icon draws team's 16px icon at pt with its tooltip.
func (b *TeamBadge) Icon(gtx layout.Context, h Host, th *theme.Theme, team string, pt image.Point) {
	c := h.Core()
	if c == nil {
		return
	}
	name, icon, _ := c.TeamSoon(team, TeamBadgeSize)
	sharedTeamIcon(gtx, h, th, SharedTeam{Name: name, Icon: icon}, pt, TeamBadgeSize)
	sz := image.Pt(dp(gtx, TeamBadgeSize), dp(gtx, TeamBadgeSize))
	b.drawn, b.at = team, image.Rectangle{Min: pt, Max: pt.Add(sz)}

	defer op.Offset(pt).Push(gtx.Ops).Pop()
	pass := pointer.PassOp{}.Push(gtx.Ops) // the avatar under it keeps its click and hover card
	area := clip.Rect{Max: sz}.Push(gtx.Ops)
	b.hover.Add(gtx.Ops)
	area.Pop()
	pass.Pop()
	b.tip.Delay, b.tip.MaxWidth = 150*time.Millisecond, 200
	Tooltip(gtx, th, &b.tip, b.hover.Update(gtx.Source) && name != "", sz, Above, name, "")
}

// TeamIcon is BaseTeamIcon at pt, size CSS px (SharedChannelConnectionInfoIcon's).
func TeamIcon(gtx layout.Context, h Host, th *theme.Theme, t SharedTeam, pt image.Point, size float32) {
	sharedTeamIcon(gtx, h, th, t, pt, size)
}

// teamInitials is getTeamInitials (rUVB L_) with limit 2: the first
// character of the first two words, split at spaces, "|" and "-" with
// other punctuation dropped, in capitals; for a name with none of \w, its
// first two characters.
func teamInitials(name string) string {
	word := func(r rune) bool {
		return r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
	}
	kept := strings.Map(func(r rune) rune {
		switch {
		case word(r), r == '-':
			return r
		case r == ' ' || r == '\t' || r == '\n' || r == '\u00a0':
			return ' '
		}
		return -1
	}, name)
	out := ""
	// slice(0, 2) takes the first two pieces, an empty one (a leading
	// space or dash) included
	for i, w := range splitRuns(kept) {
		if i == 2 {
			break
		}
		if w != "" {
			out += w[:1]
		}
	}
	if out != "" {
		return strings.ToUpper(out)
	}
	r := []rune(name)
	return string(r[:min(2, len(r))])
}

// splitRuns is s.split(/[\s|-]+/).
func splitRuns(s string) []string {
	var out []string
	cur, sep := "", false
	for _, r := range s {
		if r == ' ' || r == '-' {
			if !sep {
				out, cur = append(out, cur), ""
			}
			sep = true
			continue
		}
		cur, sep = cur+string(r), false
	}
	return append(out, cur)
}
