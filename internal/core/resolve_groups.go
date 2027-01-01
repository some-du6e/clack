package core

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// User groups the store lacks, asked for by id. usergroups.list is read
// once a session, and a group made while the socket was down has no
// subteam_created to bring it, so a mention of one kept its raw id and its
// pane stayed blank. This is Slack's fetchUserGroupsForTeamId (client-boot
// rLUS) → fetchRawUserGroupsFromFlannel (D8Wa) → fetchUserGroupsById
// (2gUC: fetchConditionally false, so {ids}, chunks of 100).
// store/missing_groups.go keeps which ids are missing.

const usergroupsPerQuery = 100

// usergroupsRetry is the least time from a failed request to the next:
// each frame that draws a group still missing asks for it again.
const usergroupsRetry = 2 * time.Second

// groupLoop asks for the groups lookups missed.
func (a *App) groupLoop(ctx context.Context) {
	notify := a.S.MissingUsergroupsNotify()
	last := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-notify:
		}
		select { // coalesce a burst (a page of messages)
		case <-ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
		ids, epoch := a.S.TakeMissingUsergroups()
		rctx := ctx
		if epoch != last { // the network is back: a failure from before it doesn't hold these up
			last, rctx = epoch, slack.NoBackoff(ctx)
		}
		if !a.resolveUsergroups(rctx, ids, epoch) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(usergroupsRetry):
			}
		}
	}
}

// resolveUsergroups fetches ids and announces the ones it named and the
// ones that don't exist: both draw otherwise than before. ok is false when
// a request failed.
func (a *App) resolveUsergroups(ctx context.Context, ids []string, epoch int) (ok bool) {
	ok = true
	for len(ids) > 0 {
		part := ids[:min(usergroupsPerQuery, len(ids))]
		ids = ids[len(part):]
		if a.bgMode.Load() {
			a.S.ForgetMissingUsergroups(epoch, part...)
			continue
		}
		got, err := a.usergroupsInfo(ctx, part)
		if err != nil {
			log.Printf("edge usergroups/info (%d ids): %v", len(part), err)
			a.S.ForgetMissingUsergroups(epoch, part...)
			ok = false
			continue
		}
		put := make(map[string]store.FetchedUsergroup, len(got))
		for id, g := range got {
			put[id] = store.FetchedUsergroup{Usergroup: g.Usergroup, Channels: g.defaultChannels()}
		}
		if changed := a.S.PutFetchedUsergroups(epoch, part, put); len(changed) > 0 {
			a.emit(Event{Type: "names", Users: changed})
		}
	}
	return ok
}

// flannelUsergroup is a usergroups/info result.
type flannelUsergroup struct {
	slack.Usergroup
	IsVisible *bool          `json:"is_visible"`
	Prefs     usergroupPrefs `json:"prefs"`
}

func (g flannelUsergroup) defaultChannels() []string {
	return append(append([]string{}, g.Prefs.Channels...), g.Prefs.Groups...)
}

// usergroupsInfo is one usergroups/info request: the groups it knew, by
// id. One the viewer may not see (is_visible false) draws as a
// non-existent one does (UserGroup's isNotVisible), so it is left out.
func (a *App) usergroupsInfo(ctx context.Context, ids []string) (map[string]flannelUsergroup, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var r struct {
		Results flannelUsergroups `json:"results"`
	}
	if err := a.C.Edge(ctx, "usergroups/info", map[string]any{"ids": ids}, &r); err != nil {
		return nil, err
	}
	out := make(map[string]flannelUsergroup, len(r.Results))
	for _, g := range r.Results {
		if g.ID != "" && g.Handle != "" && (g.IsVisible == nil || *g.IsVisible) {
			out[g.ID] = g
		}
	}
	return out, nil
}

// flannelUsergroups are results as a list, or (fetchObjectsWithQuery takes
// both) an object of them.
type flannelUsergroups []flannelUsergroup

func (l *flannelUsergroups) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '{' {
		var m map[string]flannelUsergroup
		if err := json.Unmarshal(b, &m); err != nil {
			return err
		}
		for _, g := range m {
			*l = append(*l, g)
		}
		return nil
	}
	return json.Unmarshal(b, (*[]flannelUsergroup)(l))
}
