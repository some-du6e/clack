package core

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/some-du6e/clack/internal/store"
)

// What Slack's Slack Connect context bar reads (BaseContextBarV2 type
// "shared", boot-shared build d4845cd3e2ea; drawn by
// internal/ui/composer/connect_bar.go):
//
//   - Kdc3 shouldDisplaySharedBanner: the conversation is is_ext_shared,
//     whatever its kind. (Its other branch, members picked in the New
//     message composer with no conversation yet, has no Clack surface.)
//   - DFe2: "im", "mpim" or "channel", which picks the sentence.
//   - jIDo/dFsc getConnectedTeamIds: a channel's connected_team_ids; for a
//     DM or a group DM (SES7 hands it the members) the external members'
//     teams.
//   - 1Ti7 s3: membershipCounts' member_count_by_team summed over every
//     team but the viewer's top-level one. The read asks for the counts.
//   - XgJm: conversationsListPrefs' external_awareness_context_bar, "HIGH"
//     for the stronger colour.

// ConnectBar is a conversation's Slack Connect context bar.
type ConnectBar struct {
	Kind  string   // im | mpim | channel
	Teams []string // the external organizations, in Slack's order

	// im: the other person's display name and real name
	Name, RealName string

	// External is how many external people are in the channel; Counted is
	// false until users/counts answers (Slack draws a loading bar).
	External int
	Counted  bool

	HighViz bool
}

// ConnectBar is ch's Slack Connect bar, ok false where Slack shows none:
// a conversation that isn't externally shared, or a channel the viewer
// only previews. (Slack draws a bar with no words for a shared channel
// with no organization in it; here that has none.)
func (a *App) ConnectBar(ch string) (ConnectBar, bool) {
	c, ok := a.S.Conv(ch)
	if !ok {
		// a closed DM opened from a search is resolved apart from the
		// sidebar's; a channel there is a preview
		if c, ok = a.S.ExtConv(ch); !ok || !(c.IsIM || c.IsMPIM) {
			return ConnectBar{}, false
		}
	}
	if !c.IsExtShared || c.IsArchived {
		return ConnectBar{}, false
	}
	b := ConnectBar{Kind: "channel"}
	switch {
	case c.IsIM:
		b.Kind = "im"
		u, ok := a.S.User(c.User)
		if !ok {
			return ConnectBar{}, false
		}
		b.Name, b.RealName = store.DisplayName(u), memberRealName(u)
		b.Teams = a.externalTeamsOf([]string{c.User})
	case c.IsMPIM && len(c.Members) > 0:
		b.Kind = "mpim"
		b.Teams = a.externalTeamsOf(c.Members)
	default:
		if c.IsMPIM {
			b.Kind = "mpim"
		}
		b.Teams = a.connectedTeams(c)
	}
	if len(b.Teams) == 0 {
		return ConnectBar{}, false
	}
	if b.Kind != "im" {
		b.External, b.Counted = a.externalPeople(ch)
	}
	var viz string
	_ = json.Unmarshal(a.conversationsListPref(ch, "external_awareness_context_bar"), &viz)
	b.HighViz = viz == "HIGH"
	return b, true
}

// externalTeamsOf is the teams of the external people among ids, each once.
func (a *App) externalTeamsOf(ids []string) []string {
	var out []string
	for _, id := range ids {
		if u, ok := a.S.User(id); ok {
			if team, ext := a.locality(u); ext && team != "" && !slices.Contains(out, team) {
				out = append(out, team)
			}
		}
	}
	return out
}

// externalPeople is 1Ti7 s3 over ch's counts, reading them when core has
// none (at most every 30 s while the read fails) and again when a join or
// a leave made them stale. An answer without by_team counts as nobody.
func (a *App) externalPeople(ch string) (n int, ok bool) {
	mc, ok := a.MemberCountsCached(ch)
	if !ok {
		a.mu.Lock()
		due := time.Since(a.countAsked[ch]) > 30*time.Second
		if due {
			if a.countAsked == nil {
				a.countAsked = map[string]time.Time{}
			}
			a.countAsked[ch] = time.Now()
		}
		a.mu.Unlock()
		if due {
			a.sideRead(ch, "users/counts (connect bar)", func(ctx context.Context) { a.loadMemberCount(ctx, ch) })
		}
		return 0, false
	}
	if a.MemberCountStale(ch) {
		a.RefreshMemberCount(ch)
	}
	top := firstNonEmpty(a.C.Creds.EnterpriseID, a.C.Creds.Team)
	for team, k := range mc.ByTeam {
		if team != top {
			n += k
		}
	}
	return n, true
}

// TeamSoon is Team, asking for a team core doesn't know yet (Slack's
// getTeamById fetches a missing one); a "team_info" event follows.
func (a *App) TeamSoon(id string, px int) (name, icon string, ok bool) {
	if id == "" {
		return "", "", false
	}
	if name, icon, ok = a.Team(id, px); !ok {
		a.readTeamSoon(id)
	}
	return name, icon, ok
}

// SenderTeam is the organization whose icon Slack puts on a message
// avatar's corner (ConnectedBaseAvatar, client-boot +JEQ), "" for none: an
// external member's team, or for a sender that is only a bot, the bot's
// top-level team (9o2X getTopLevelTeamIdForBotOrUser) when it isn't the
// viewer's.
func (a *App) SenderTeam(user, botID string, bp *BotProfile) string {
	if user != "" {
		if u, ok := a.S.User(user); ok {
			if team, ext := a.locality(u); ext {
				return team
			}
		}
		return ""
	}
	if botID == "" {
		return ""
	}
	team := ""
	if b, ok := a.S.Bot(botID); ok {
		team = b.TeamID
	}
	if team == "" && bp != nil {
		team = bp.TeamID
	}
	if team == "" || team == a.viewerTeam() || team == a.C.Creds.EnterpriseID {
		return ""
	}
	if looksLikeEnterpriseID(team) {
		return team
	}
	// a workspace: its org, once team.info says which. Slack's own
	// workspaces are in its store from the start; here another workspace
	// of the viewer's org is only told apart by that read.
	rec, known := a.teamRecord(team)
	switch {
	case !known:
		a.readTeamSoon(team)
		return ""
	case rec.enterpriseID == "":
		return team
	case rec.enterpriseID == a.C.Creds.EnterpriseID:
		return ""
	}
	return rec.enterpriseID
}
