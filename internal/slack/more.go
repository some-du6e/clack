package slack

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/url"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/some-du6e/clack/internal/logtag"
)

// ExperimentGroups returns the viewer's experiment assignments
// (experiments.getByUser): experiment name -> group ("on", "without_edu", …).
func (c *Client) ExperimentGroups(ctx context.Context) (map[string]string, error) {
	as, err := c.ExperimentAssignments(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(as))
	for k, v := range as {
		out[k] = v.Group
	}
	return out, nil
}

// ExperimentAssignment is one experiments.getByUser entry: its group, and
// the record as Slack sent it ({experiment_id, type, group, trigger,
// exposure_id, log_exposures, schedule_ts}), which Slack's experiments
// store keeps whole.
type ExperimentAssignment struct {
	Group string
	Raw   json.RawMessage
}

// ExperimentAssignments returns the viewer's assignments with their records.
// It asks as Slack's desktop app does (client-boot fetchExperimentsData:
// ssb_platform and ssb_release_channel when isDesktop): on macOS and
// Windows the answer then holds the desktop_release_* rollouts too.
// web_client_version is the page's versionTs, which Clack has no page for.
func (c *Client) ExperimentAssignments(ctx context.Context) (map[string]ExperimentAssignment, error) {
	var r struct {
		Assignments map[string]json.RawMessage `json:"assignments"`
	}
	p := url.Values{"ssb_platform": {SSBPlatform(runtime.GOOS)}, "ssb_release_channel": {"prod"}}
	if err := c.Call(ctx, "experiments.getByUser", p, &r); err != nil {
		return nil, err
	}
	out := make(map[string]ExperimentAssignment, len(r.Assignments))
	for k, raw := range r.Assignments {
		var a struct {
			Group string `json:"group"`
		}
		_ = json.Unmarshal(raw, &a)
		out[k] = ExperimentAssignment{Group: a.Group, Raw: raw}
	}
	return out, nil
}

// SSBPlatform is Electron's process.platform for a GOOS, what Slack's
// desktop app sends as ssb_platform (Gggg getDesktopPlatform; releaseChannel
// defaults to "prod").
func SSBPlatform(goos string) string {
	if goos == "windows" {
		return "win32"
	}
	return goos
}

// SidebarDM is one direct message or group DM from sidebar.dms.
type SidebarDM struct {
	ID       string `json:"id"`
	User     string `json:"user,omitempty"`
	IsOpen   bool   `json:"is_open"`
	IsIM     bool   `json:"is_im,omitempty"`
	IsMPIM   bool   `json:"is_mpim,omitempty"`
	LastRead string `json:"last_read,omitempty"`
}

// SidebarDMs lists every DM and group DM the viewer has, each with its
// is_open flag (sidebar.dms, on the enterprise host). Slack's own sidebar
// shows only the open ones: users.conversations returns closed DMs too and
// has no is_open. It follows response_metadata.next_cursor if Slack ever
// pages the answer.
func (c *Client) SidebarDMs(ctx context.Context) ([]SidebarDM, error) {
	var all []SidebarDM
	cursor := ""
	for i := 0; i < 50; i++ {
		p := url.Values{}
		if cursor != "" {
			p.Set("cursor", cursor)
		}
		var r struct {
			IMs   []SidebarDM `json:"ims"`
			MPDMs []SidebarDM `json:"mpdms"`
			MPIMs []SidebarDM `json:"mpims"`
			Meta  struct {
				NextCursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if err := c.Call(ctx, "sidebar.dms", p, &r); err != nil {
			return all, err
		}
		for _, d := range r.IMs {
			d.IsIM = true
			all = append(all, d)
		}
		for _, d := range append(r.MPDMs, r.MPIMs...) {
			d.IsMPIM = true
			all = append(all, d)
		}
		if r.Meta.NextCursor == "" || r.Meta.NextCursor == cursor {
			break
		}
		cursor = r.Meta.NextCursor
	}
	return all, nil
}

// SectionsAll lists sidebar sections, following the top-level cursor and
// each section's channel_ids_page cursor so big sections are complete.
func (c *Client) SectionsAll(ctx context.Context) ([]Section, error) {
	var all []Section
	seen := map[string]bool{}
	cursor := ""
	for i := 0; i < 20; i++ {
		p := url.Values{}
		if cursor != "" {
			p.Set("cursor", cursor)
		}
		var r struct {
			Sections []Section `json:"channel_sections"`
			Cursor   string    `json:"cursor"`
		}
		if err := c.Call(ctx, "users.channelSections.list", p, &r); err != nil {
			return all, err
		}
		added := 0
		for _, s := range r.Sections {
			if !seen[s.ID] {
				seen[s.ID] = true
				all = append(all, s)
				added++
			}
		}
		// Slack hands back a cursor even when there is nothing more; stop
		// as soon as a page brings no new sections.
		if r.Cursor == "" || r.Cursor == cursor || added == 0 {
			break
		}
		cursor = r.Cursor
	}
	// Page through any section whose channel list is truncated, bounded so
	// workspaces with many large sections don't storm users.channelSections.list.
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range all {
		if all[i].ChannelIDsPage.Cursor == "" {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(s *Section) {
			defer func() { <-sem; wg.Done() }()
			c.sectionPages(ctx, s)
		}(&all[i])
	}
	wg.Wait()
	return all, nil
}

// sectionPages appends the rest of one section's channel list.
func (c *Client) sectionPages(ctx context.Context, s *Section) {
	{
		cur := s.ChannelIDsPage.Cursor
		for n := 0; cur != "" && n < 50; n++ {
			var r struct {
				Sections []Section `json:"channel_sections"`
			}
			err := c.Call(ctx, "users.channelSections.list", url.Values{"channel_section_id": {s.ID}, "cursor": {cur}}, &r)
			if err != nil {
				break
			}
			next := ""
			for _, rs := range r.Sections {
				if rs.ID == s.ID {
					s.ChannelIDsPage.ChannelIDs = append(s.ChannelIDsPage.ChannelIDs, rs.ChannelIDsPage.ChannelIDs...)
					next = rs.ChannelIDsPage.Cursor
				}
			}
			if next == cur {
				break
			}
			cur = next
		}
		s.ChannelIDsPage.ChannelIDs = uniq(s.ChannelIDsPage.ChannelIDs)
	}
}

func uniq(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	out := ids[:0]
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// MessagesListGroup and MessagesListConcurrency are Slack's split of a
// messages.list query (client-boot ptFS innerFetchMessagesByIds):
// pMap((0,a.A)(query, 10), …, {concurrency: 2}), 10 channels a call and
// at most 2 calls out at once. One call for a whole page's channels can
// come back too_many_channels.
const (
	MessagesListGroup       = 10
	MessagesListConcurrency = 2
)

// MessagesList fetches specific messages: want maps channel ->
// timestamps. The channels go out sorted, MessagesListGroup to a call,
// MessagesListConcurrency calls at a time, and the answers are merged
// into channel -> messages. answered has every channel whose call
// succeeded: a timestamp missing from such a channel's messages is
// gone, while a channel whose call failed says nothing about its
// messages. err joins the failed calls' errors (nil when all answered),
// and each failure is logged with its channel count and ids.
//
// Slack's pMap stops starting groups after the first failure and
// rejects the whole fetch; here every group is asked, so one failed
// group costs only its own channels. A failed group of several channels
// (any failure but a rate limit: splitGroup) is asked again channel by
// channel, so one channel that fails can't take the others down. Only a
// call that succeeded answers its channels: a failure, an API refusal
// too, says nothing about the messages (Clack never reads one as a
// deletion).
func (c *Client) MessagesList(ctx context.Context, want map[string][]string) (msgs map[string][]Message, answered map[string]bool, err error) {
	type q struct {
		Channel    string   `json:"channel"`
		Timestamps []string `json:"timestamps"`
	}
	var ids []q
	for ch, ts := range want {
		if ch != "" && len(ts) > 0 {
			ids = append(ids, q{ch, uniq(append([]string(nil), ts...))})
		}
	}
	msgs, answered = map[string][]Message{}, map[string]bool{}
	if len(ids) == 0 {
		return msgs, answered, nil
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].Channel < ids[j].Channel })
	var groups [][]q
	for len(ids) > 0 {
		n := min(MessagesListGroup, len(ids))
		groups = append(groups, ids[:n:n])
		ids = ids[n:]
	}
	var (
		mu   sync.Mutex
		errs []error
		next int
		wg   sync.WaitGroup
		// every call, a split group's too, takes one of Slack's
		// MessagesListConcurrency slots
		slots = make(chan struct{}, MessagesListConcurrency)
	)
	var ask func(g []q)
	ask = func(g []q) {
		b, _ := json.Marshal(g)
		var r struct {
			Messages map[string][]Message `json:"messages"`
		}
		slots <- struct{}{}
		err := c.Call(ctx, "messages.list", url.Values{"message_ids": {string(b)}, "org_wide_aware": {"true"}}, &r)
		<-slots
		chans := make([]string, len(g))
		for i := range g {
			chans[i] = g[i].Channel
		}
		if err != nil && len(g) > 1 && splitGroup(ctx, err) {
			// one channel can fail its group every time (one the viewer
			// can't read, a huge one that times out, too_many_channels):
			// each channel on its own, all at once in the calls' slots,
			// so the others' messages come
			log.Printf("messages.list: %d channels: %v (%s); one by one", len(g), err, logtag.IDs(chans))
			var sw sync.WaitGroup
			for i := range g {
				sw.Add(1)
				go func(one []q) {
					defer sw.Done()
					ask(one)
				}(g[i : i+1 : i+1])
			}
			sw.Wait()
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			log.Printf("messages.list: %d channels: %v (%s)", len(g), err, logtag.IDs(chans))
			errs = append(errs, err)
			return
		}
		for _, ch := range chans {
			answered[ch] = true
		}
		for ch, ms := range r.Messages {
			msgs[ch] = append(msgs[ch], ms...)
		}
	}
	for range min(MessagesListConcurrency, len(groups)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				i := next
				next++
				mu.Unlock()
				if i >= len(groups) {
					return
				}
				ask(groups[i])
			}
		}()
	}
	wg.Wait()
	return msgs, answered, errors.Join(errs...)
}

// splitGroup reports whether a failed messages.list group is asked again
// channel by channel: any failure (a request timing out too, its caller's
// ctx still live) but a rate limit (more calls would only be refused too)
// and the caller giving up.
func splitGroup(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, RateLimited) {
		return false
	}
	var he *HTTPError
	if errors.As(err, &he) && he.Status == 429 {
		return false
	}
	var se *Error
	return !errors.As(err, &se) || se.Code != "ratelimited"
}

// SearchMessages runs search.messages.
type SearchMatch struct {
	Message
	Permalink string `json:"permalink"`
	ChannelO  struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		IsIM      bool   `json:"is_im"`
		IsMPIM    bool   `json:"is_mpim"`
		IsPrivate bool   `json:"is_private"`
		User      string `json:"user"`
	} `json:"channel"`
}

type SearchResult struct {
	Matches []SearchMatch
	Total   int
	Page    int
	Pages   int
}

func (c *Client) SearchMessages(ctx context.Context, query string, page, count int, sort string) (*SearchResult, error) {
	if count <= 0 {
		count = 20
	}
	if page <= 0 {
		page = 1
	}
	p := url.Values{"query": {query}, "count": {strconv.Itoa(count)}, "page": {strconv.Itoa(page)},
		"highlight": {"false"}, "extracts": {"0"}}
	switch sort {
	case "timestamp", "newest":
		p.Set("sort", "timestamp")
		p.Set("sort_dir", "desc")
	case "oldest":
		p.Set("sort", "timestamp")
		p.Set("sort_dir", "asc")
	default:
		p.Set("sort", "score")
	}
	var raw struct {
		Messages struct {
			Total   int               `json:"total"`
			Matches []json.RawMessage `json:"matches"`
			Paging  struct {
				Page  int `json:"page"`
				Pages int `json:"pages"`
			} `json:"paging"`
		} `json:"messages"`
	}
	if err := c.Call(ctx, "search.messages", p, &raw); err != nil {
		return nil, err
	}
	res := &SearchResult{Total: raw.Messages.Total, Page: raw.Messages.Paging.Page, Pages: raw.Messages.Paging.Pages}
	for _, m := range raw.Messages.Matches {
		// "channel" is an object here, so decode it separately from Message.
		var sm SearchMatch
		var msg Message
		var aux struct {
			Permalink string          `json:"permalink"`
			Channel   json.RawMessage `json:"channel"`
		}
		if json.Unmarshal(m, &aux) != nil {
			continue
		}
		stripped := stripKey(m, "channel")
		_ = json.Unmarshal(stripped, &msg)
		sm.Message = msg
		sm.Permalink = aux.Permalink
		_ = json.Unmarshal(aux.Channel, &sm.ChannelO)
		res.Matches = append(res.Matches, sm)
	}
	return res, nil
}

func stripKey(raw json.RawMessage, key string) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return raw
	}
	delete(m, key)
	b, _ := json.Marshal(m)
	return b
}

// SearchUsers queries the edge user directory (what the web client's
// autocomplete and people browser use). Fast: ~400ms for the whole org.
func (c *Client) SearchUsers(ctx context.Context, query string, count int) ([]User, error) {
	if count <= 0 {
		count = 20
	}
	var r struct {
		Results []User `json:"results"`
	}
	err := c.Edge(ctx, "users/search", map[string]any{
		"query": query, "count": count, "fuzz": 1, "uax29_tokenizer": false, "include_profile_only_users": true,
		"enable_workspace_ranking": true,
	}, &r)
	return r.Results, err
}

// UserSearchOpts are the omniswitcher's extra users/search args (captured
// from app.slack.com, 2026-11-08: count 30, search_email, top_users =
// the frecency list, default_workspace).
type UserSearchOpts struct {
	Count int
	// Filter and ExternalTeam are getRemoteMembers' filter (the clauses
	// joined by " AND ") and external_team (onlyFromExternalTeamId).
	Filter, ExternalTeam string
	SearchEmail          bool
	TopUsers             []string
	DefaultWorkspace     string
	// CurrentChannel is the composer's conversation (getRemoteMembers'
	// current_channel). search_email is only sent when set, as Slack does.
	CurrentChannel string
}

// SearchUsersWith is edge users/search with the omniswitcher's args.
func (c *Client) SearchUsersWith(ctx context.Context, query string, o UserSearchOpts) ([]User, error) {
	if o.Count <= 0 {
		o.Count = 30
	}
	var r struct {
		Results []User `json:"results"`
	}
	body := map[string]any{
		"include_profile_only_users": true, "query": query, "count": o.Count, "fuzz": 1,
		"enable_workspace_ranking": true,
	}
	if o.SearchEmail {
		body["search_email"] = true
	}
	if o.CurrentChannel != "" {
		body["current_channel"] = o.CurrentChannel
	}
	if o.TopUsers != nil {
		body["top_users"] = o.TopUsers
	}
	if o.DefaultWorkspace != "" {
		body["default_workspace"] = o.DefaultWorkspace
	}
	if o.Filter != "" {
		body["filter"] = o.Filter
	}
	if o.ExternalTeam != "" {
		body["external_team"] = o.ExternalTeam
	}
	err := c.Edge(ctx, "users/search", body, &r)
	return r.Results, err
}

// ChannelSearchOpts are the omniswitcher's extra channels/search args
// (count 30, filter "xws", top_channels, default_workspace).
type ChannelSearchOpts struct {
	Count            int
	Filter           string
	TopChannels      []string
	DefaultWorkspace string
	ExternalTeam     string // getRemoteChannels' external_team (onlyFromTeamId)
}

// SearchChannelsWith is edge channels/search with the omniswitcher's args.
func (c *Client) SearchChannelsWith(ctx context.Context, query string, o ChannelSearchOpts) ([]ChannelHit, error) {
	if o.Count <= 0 {
		o.Count = 30
	}
	var r struct {
		Results []ChannelHit `json:"results"`
	}
	body := map[string]any{
		"query": query, "count": o.Count, "fuzz": 1, "include_record_channels": true, "check_membership": true,
	}
	if o.Filter != "" {
		body["filter"] = o.Filter
	}
	if o.TopChannels != nil {
		body["top_channels"] = o.TopChannels
	}
	if o.DefaultWorkspace != "" {
		body["default_workspace"] = o.DefaultWorkspace
	}
	if o.ExternalTeam != "" {
		body["external_team"] = o.ExternalTeam
	}
	err := c.Edge(ctx, "channels/search", body, &r)
	return r.Results, err
}

// ChannelHit is a channel from the edge channel search / browse.
type ChannelHit struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	IsPrivate   bool     `json:"is_private"`
	IsArchived  bool     `json:"is_archived"`
	IsMember    bool     `json:"is_member"`
	IsChannel   bool     `json:"is_channel"`
	IsGeneral   bool     `json:"is_general"`
	IsMPIM      bool     `json:"is_mpim"`
	NumMembers  int      `json:"num_members"`
	MemberCount int      `json:"member_count"`
	Created     int64    `json:"created"`
	Creator     string   `json:"creator"`
	Topic       *Purpose `json:"topic"`
	Purpose     *Purpose `json:"purpose"`
	// ContextTeamID is the workspace the channel belongs to (filter xws
	// answers other workspaces' channels too)
	ContextTeamID string `json:"context_team_id,omitempty"`
}

func (c *Client) SearchChannels(ctx context.Context, query string, count int) ([]ChannelHit, error) {
	if count <= 0 {
		count = 20
	}
	var r struct {
		Results []ChannelHit `json:"results"`
	}
	err := c.Edge(ctx, "channels/search", map[string]any{
		"query": query, "count": count, "fuzz": 1, "uax29_tokenizer": false, "check_membership": true,
		"include_record_channels": true,
	}, &r)
	return r.Results, err
}

// BrowseChannels is the channel browser (search.modules.channels), paged.
func (c *Client) BrowseChannels(ctx context.Context, query string, page int, sort string) ([]ChannelHit, int, int, error) {
	if page <= 0 {
		page = 1
	}
	// browse + search_context make an empty query list every channel
	p := url.Values{"module": {"channels"}, "query": {query}, "page": {strconv.Itoa(page)}, "count": {"30"},
		"extracts": {"0"}, "highlight": {"0"}, "no_user_profile": {"1"}, "browse": {"standard"},
		"search_context": {"desktop_channel_browser"}}
	switch sort {
	case "name":
		p.Set("sort", "name")
		p.Set("sort_dir", "asc")
	case "created":
		p.Set("sort", "created")
		p.Set("sort_dir", "desc")
	case "members":
		p.Set("sort", "member_count")
		p.Set("sort_dir", "desc")
	}
	var r struct {
		Items      []ChannelHit `json:"items"`
		Pagination struct {
			Total     int `json:"total_count"`
			PageCount int `json:"page_count"`
		} `json:"pagination"`
	}
	err := c.Call(ctx, "search.modules.channels", p, &r)
	return r.Items, r.Pagination.Total, r.Pagination.PageCount, err
}

// ChannelMembers pages the members of a channel via the edge directory
// (conversations.members is enterprise_is_restricted for session tokens).
func (c *Client) ChannelMembers(ctx context.Context, ch, marker string, count int, peopleOnly bool) ([]User, string, error) {
	if count <= 0 {
		count = 100
	}
	filter := "everyone"
	if peopleOnly {
		filter = "everyone AND NOT bots AND NOT apps"
	}
	body := map[string]any{"channels": []string{ch}, "present_first": true, "filter": filter, "count": count}
	if marker != "" {
		body["marker"] = marker
	}
	var r struct {
		Results    []User `json:"results"`
		NextMarker string `json:"next_marker"`
	}
	err := c.Edge(ctx, "users/list", body, &r)
	return r.Results, r.NextMarker, err
}

// ChannelMembersMatching pages a channel's members as Slack's Members
// filter asks for them (edge users/list: fetchAndUpsertMembersForChannel,
// 50 at a time): filter "" is its default, "people"; externalTeam keeps one
// Slack Connect organization's.
func (c *Client) ChannelMembersMatching(ctx context.Context, ch, marker, filter, externalTeam string) ([]User, string, error) {
	if filter == "" {
		filter = "people"
	}
	body := map[string]any{"channels": []string{ch}, "present_first": false, "filter": filter, "index": "users_by_display_name", "count": 50}
	if externalTeam != "" {
		body["external_team"] = externalTeam
	}
	if marker != "" {
		body["marker"] = marker
	}
	var r struct {
		Results    []User `json:"results"`
		NextMarker string `json:"next_marker"`
	}
	err := c.Edge(ctx, "users/list", body, &r)
	return r.Results, r.NextMarker, err
}

// ChannelApps pages a channel's agents and apps (edge users/list with
// filter "apps" over the users_by_realname index, as Slack's channel
// details "Agents & apps" tab and fetchChannelAgents ask for them).
func (c *Client) ChannelApps(ctx context.Context, ch, marker string, count int) ([]User, string, error) {
	if count <= 0 {
		count = 100
	}
	body := map[string]any{"channels": []string{ch}, "filter": "apps", "index": "users_by_realname", "count": count}
	if marker != "" {
		body["marker"] = marker
	}
	var r struct {
		Results    []User `json:"results"`
		NextMarker string `json:"next_marker"`
	}
	err := c.Edge(ctx, "users/list", body, &r)
	return r.Results, r.NextMarker, err
}

// Usergroup is a user group (subteam).
type Usergroup struct {
	ID          string `json:"id"`
	Handle      string `json:"handle"`
	Name        string `json:"name"`
	Description string `json:"description"`
	UserCount   int    `json:"user_count"`
	DateDelete  int64  `json:"date_delete"`
	// TeamID is the group's team: a T… workspace id for a workspace
	// group, an E… enterprise id for an org-level one (Slack's
	// getUserGroupTeamId, client-boot gMz2).
	TeamID string `json:"team_id,omitempty"`
	// AutoType is set on the groups Slack keeps for a workspace's admins
	// ("admin") or owners ("owner"): isAutoGeneratedUserGroup (client-boot
	// jiA8 r2). Their name and handle can't be edited, nor their members.
	AutoType string `json:"auto_type,omitempty"`
	// IsSection: the group's channels show as a section in its members'
	// sidebars (isSectionEnabled, jiA8 DF; usergroups.update
	// enable_section).
	IsSection bool `json:"is_section,omitempty"`
	// DateUpdate is when the group last changed (date_update): a new one
	// in subteam_updated makes the User Group pane refetch its members.
	DateUpdate int64 `json:"date_update,omitempty"`
}

// Usergroups lists the workspace's groups (the team host has them; the
// enterprise host answers with an empty list).
func (c *Client) Usergroups(ctx context.Context) ([]Usergroup, error) {
	var r struct {
		Usergroups []Usergroup `json:"usergroups"`
	}
	err := c.Call(ctx, "usergroups.list", url.Values{"include_count": {"true"}, "include_disabled": {"false"}}, &r)
	return r.Usergroups, err
}

// UsergroupMembership lists the user groups the viewer is in: Slack's
// fetchUserGroupMembership (usergroups.membership, no arguments; a guest
// gets user_is_restricted, which means none).
func (c *Client) UsergroupMembership(ctx context.Context) ([]string, error) {
	var r struct {
		Usergroups []string `json:"usergroups"`
	}
	err := c.Call(ctx, "usergroups.membership", nil, &r)
	var se *Error
	if errors.As(err, &se) && se.Code == "user_is_restricted" {
		return nil, nil
	}
	return r.Usergroups, err
}

// Prefs returns the user's client prefs (users.prefs.get).
func (c *Client) Prefs(ctx context.Context) (map[string]json.RawMessage, error) {
	var r struct {
		Prefs map[string]json.RawMessage `json:"prefs"`
	}
	err := c.Call(ctx, "users.prefs.get", nil, &r)
	return r.Prefs, err
}

// SetPref writes one user pref the way Slack's setUserPrefByApi does:
// users.prefs.set with name and value. Slack's client JSON-encodes the
// JSON-typed prefs (ia_theme, …) and sends every other value as its plain
// form value ("true", "3", "default"), so value arrives here already
// serialized.
func (c *Client) SetPref(ctx context.Context, name, value string) error {
	return c.Call(ctx, "users.prefs.set", url.Values{"name": {name}, "value": {value}}, nil)
}

// MediaProgressUpdate is media.progress.update (mediaProgressUpdateFetcher,
// /AqV, which gnNF's saveMediaProgress calls): where the viewer is in a
// video, offset_ms of duration_ms. The generated fetcher snake-cases its
// arguments; Clack leaves out its _x_reason (media-progress-updated).
func (c *Client) MediaProgressUpdate(ctx context.Context, file string, offsetMS, durationMS int64) error {
	return c.Call(ctx, "media.progress.update", url.Values{"file": {file},
		"offset_ms": {strconv.FormatInt(offsetMS, 10)}, "duration_ms": {strconv.FormatInt(durationMS, 10)}}, nil)
}

// Command is a slash command from commands.list.
type Command struct {
	Name string `json:"name"`
	// CanonicalName and Aliases are what else the command answers to
	// (is_match_for_command: canonical_name ?? name, aliases).
	CanonicalName string         `json:"canonical_name,omitempty"`
	Aliases       []string       `json:"aliases,omitempty"`
	Desc          string         `json:"desc"`
	Usage         string         `json:"usage"`
	Type          string         `json:"type"`
	AppID         string         `json:"app,omitempty"`
	AppName       string         `json:"app_name,omitempty"`
	Icons         map[string]any `json:"icons,omitempty"` // image_32 … image_512 (+ non-string flags)
	// RunnableFromThread is is_runnable_from_thread: the command may run
	// in a thread (isSlashCommandEnabled's Lf).
	RunnableFromThread bool `json:"is_runnable_from_thread,omitempty"`
	// Teams are the workspaces the command is installed in (Grid).
	Teams []string `json:"teams,omitempty"`
	// WorkspaceAgnostic is is_workspace_agnostic: the command runs the same
	// in every workspace (the store's isWorkspaceAgnostic; P+cE tY picks no
	// workspace for it).
	WorkspaceAgnostic bool `json:"is_workspace_agnostic,omitempty"`
}

// IconURL picks the best icon for a ~20-36 px command row.
func (c *Command) IconURL() string {
	for _, k := range []string{"image_72", "image_48", "image_64", "image_36", "image_96", "image_128", "image_32", "image_192", "image_512"} {
		if s, ok := c.Icons[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// Commands is the slash command store's commands as Slack's client loads
// them: client.appCommands (loadClientAppCommands, "Load apps actions and
// slash commands for the client": a list of every command the viewer's
// workspaces have, apps' included). commands.list, which Clack read
// before, leaves out most apps' commands (on Hack Club 110 of about
// 9,000: /github and izie's /rss weren't offered and went out as
// messages, Karim 2026-12-18); it stays the fallback when
// client.appCommands fails.
func (c *Client) Commands(ctx context.Context) ([]Command, error) {
	var r struct {
		Commands []Command `json:"commands"`
	}
	err := c.Call(ctx, "client.appCommands", nil, &r)
	if err != nil || len(r.Commands) == 0 {
		// failed, or answered with no list (Slack's always has the core
		// commands): commands.list
		return c.commandsList(ctx)
	}
	out := make([]Command, 0, len(r.Commands))
	for _, cmd := range r.Commands {
		if cmd.Name != "" {
			out = append(out, cmd)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// commandsList is commands.list's commands, by name.
func (c *Client) commandsList(ctx context.Context) ([]Command, error) {
	var r struct {
		Commands map[string]Command `json:"commands"`
	}
	if err := c.Call(ctx, "commands.list", nil, &r); err != nil {
		return nil, err
	}
	out := make([]Command, 0, len(r.Commands))
	for name, cmd := range r.Commands {
		if cmd.Name == "" {
			cmd.Name = name
		}
		out = append(out, cmd)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// UploadFile is one file to upload (held in memory).
type UploadFile struct {
	Name  string
	Title string
	Data  []byte
}

// PrepareUpload uploads a file the way Slack's web client does when one is
// attached (UploadQueue, isEagerUpload): files.getUploadURL {filename,
// length} returns {file, upload_url}; the bytes go to upload_url as a
// multipart "file" POST; files.completeUpload {files: [{id, title}]}
// finishes it without sharing it anywhere. ShareFiles shares it later.
func (c *Client) PrepareUpload(ctx context.Context, f UploadFile, progress func(sent, total int64)) (string, error) {
	var r struct {
		File      string `json:"file"`
		FileID    string `json:"file_id"` // the public API's name for it
		UploadURL string `json:"upload_url"`
	}
	if err := c.Call(ctx, "files.getUploadURL", url.Values{"filename": {f.Name}, "length": {strconv.Itoa(len(f.Data))}}, &r); err != nil {
		return "", err
	}
	id := firstNonEmptyS(r.File, r.FileID)
	if id == "" || r.UploadURL == "" {
		return "", errors.New("slack: files.getUploadURL returned no upload slot")
	}
	if err := c.UploadBytes(ctx, r.UploadURL, f.Name, f.Data, progress); err != nil {
		return "", err
	}
	title := firstNonEmptyS(f.Title, f.Name)
	if err := c.CompleteUpload(ctx, []UploadedRef{{ID: id, Title: title}}); err != nil {
		return "", err
	}
	return id, nil
}

// UploadedRef names an uploaded file: files.completeUpload's files entry.
type UploadedRef struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	// Subtype is the File's ("slack_audio" for a voice clip).
	Subtype string `json:"subtype,omitempty"`
}

// CompleteUpload is files.completeUpload with Slack's eager-upload args
// (completeUpload: files JSON, no channel): the files are processed but
// not shared.
func (c *Client) CompleteUpload(ctx context.Context, files []UploadedRef) error {
	b, _ := json.Marshal(files)
	return c.Call(ctx, "files.completeUpload", url.Values{"files": {string(b)}}, nil)
}

// EditFile renames an uploaded file (Slack's editFileApi →
// files.edit), as maybePersistPendingFileData does when a pending file's
// title changed after its bytes went up.
func (c *Client) EditFile(ctx context.Context, id, title string) error {
	return c.Call(ctx, "files.edit", url.Values{"file": {id}, "title": {title}}, nil)
}

// ShareOpts is one files.share call: Slack's composer sends attached
// files this way (shareFile, reason send_composer_message).
type ShareOpts struct {
	Files       []string // file ids, in the message's order
	Channel     string
	ThreadTS    string
	Broadcast   bool
	Blocks      json.RawMessage // the composer's rich_text blocks
	Attachments json.RawMessage // draft GIF attachments (bw5L files.share)
	Comment     string          // plain text, sent only without Blocks
	ClientMsgID string
}

// ShareFiles is files.share with the args Slack's shareFile sends: files
// as a comma list (getFormData joins string arrays), channel, thread_ts,
// broadcast, blocks, client_msg_id, resharing_aware=true,
// skip_dlp_user_warning=false, from_share_modal=false; comment only when
// there are no blocks.
func (c *Client) ShareFiles(ctx context.Context, o ShareOpts) error {
	p := url.Values{"files": {strings.Join(o.Files, ",")}, "channel": {o.Channel},
		"resharing_aware": {"true"}, "skip_dlp_user_warning": {"false"}, "from_share_modal": {"false"}}
	if o.ThreadTS != "" {
		p.Set("thread_ts", o.ThreadTS)
		p.Set("broadcast", strconv.FormatBool(o.Broadcast))
	}
	if o.ClientMsgID != "" {
		p.Set("client_msg_id", o.ClientMsgID)
	}
	if len(o.Blocks) > 0 && string(o.Blocks) != "null" {
		p.Set("blocks", string(o.Blocks))
	} else if strings.TrimSpace(o.Comment) != "" {
		p.Set("comment", o.Comment)
	}
	if len(o.Attachments) > 0 && string(o.Attachments) != "null" {
		p.Set("attachments", string(o.Attachments))
	}
	return c.Call(ctx, "files.share", p, nil)
}

// Upload uploads files and shares them in one message.
func (c *Client) Upload(ctx context.Context, channel, threadTS, comment string, files []UploadFile) error {
	var ids []string
	for _, f := range files {
		id, err := c.PrepareUpload(ctx, f, nil)
		if err != nil {
			return err
		}
		ids = append(ids, id)
	}
	return c.ShareFiles(ctx, ShareOpts{Files: ids, Channel: channel, ThreadTS: threadTS, Comment: comment})
}

func firstNonEmptyS(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// UsersInfoParallel resolves many users via the edge cache: MembersInfo's
// chunks of 100, two at a time, pending ids asked again (Slack's
// fetchMembersById, which ensureMembersArePresent and the unknown member
// fetcher both use). The error is the first request's that failed.
func (c *Client) UsersInfoParallel(ctx context.Context, ids []string) ([]User, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	r := c.MembersInfo(ctx, ids)
	return r.Users, r.Err
}
