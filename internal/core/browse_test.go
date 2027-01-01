package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// All fixtures are synthetic. User ids stay within the ones testApp knows
// (USELF, U1, U2) so EnsureUsers never reaches for the edge API.

func formVal(p url.Values, k string) string {
	if p == nil {
		return "<no call>"
	}
	return p.Get(k)
}

// Off a grid the user group directory is fetchPaginatedUserGroupsWithQuery's
// search.team (D8Wa TC): groups and not external ones, a fuzzy_with_email
// clause per word, 50 a page, getSortParams' sorts ("date" for the
// directory's date sorts), include_deleted unless deactivated groups are
// left out, org_wide_aware.
func TestSearchUsergroups(t *testing.T) {
	a, f := testApp(t)
	f.reply["search.team"] = `{"ok":true,"items":[
		{"id":"S1","handle":"eng","name":"Engineering","description":"builders","user_count":"5"},
		{"id":"S2","handle":"ops","name":"Ops","user_count":7,"date_delete":1700000000}],"num_found":12,"next_cursor_mark":"c2"}`
	ctx := context.Background()
	pg, err := a.SearchUsergroups(ctx, UsergroupOpts{Query: "en gin"})
	if err != nil || len(pg.Groups) != 2 || pg.Total != 12 || pg.Next != "c2" {
		t.Fatalf("page: %+v %v", pg, err)
	}
	gs := pg.Groups
	if g := gs[0]; g.ID != "S1" || g.Handle != "eng" || g.Name != "Engineering" || g.Description != "builders" || g.UserCount != 5 || gs[1].UserCount != 7 || gs[1].DateDelete == 0 {
		t.Errorf("groups: %+v", gs)
	}
	p := f.last("search.team")
	for k, want := range map[string]string{"sort": "name", "sort_dir": "asc", "include_users": "false", "include_deleted": "1",
		"count": "50", "org_wide_aware": "true",
		"query": `{"clauses":[{"type":"is","value":"group"},{"type":"external","value":false},{"type":"fuzzy_with_email","value":"en"},{"type":"fuzzy_with_email","value":"gin"}],"type":"and"}`} {
		if formVal(p, k) != want {
			t.Errorf("%s = %q, want %q", k, formVal(p, k), want)
		}
	}
	if p.Has("cursor_mark") || p.Has("keyword") {
		t.Errorf("first page sent %v", p)
	}
	if a.StoredUsergroup("S2").DateDelete == 0 {
		t.Error("the deactivated group isn't in the store (bulkAddGroups)")
	}
	if us, _ := a.Usergroups(ctx, "ops", 0); len(us) != 0 {
		t.Errorf("a deactivated group is offered to mention: %+v", us)
	}
	if _, err := a.SearchUsergroups(ctx, UsergroupOpts{Sort: "date_create", Desc: true, ExcludeDisabled: true, Cursor: "c2"}); err != nil {
		t.Fatal(err)
	}
	if p := f.last("search.team"); formVal(p, "sort") != "date" || formVal(p, "sort_dir") != "desc" || p.Has("include_deleted") || formVal(p, "cursor_mark") != "c2" {
		t.Errorf("date sort, next page: %v", p)
	}
}

// The featureAccess store is persisted (zxoU persistenceEnabled): until
// features.access.policies.list answers, FeatureAccess reads the last
// answer the disk cache kept; each answer is kept for the next launch.
func TestFeatureAccessFromCache(t *testing.T) {
	a, f := testApp(t)
	hold := make(chan struct{})
	f.hooks["features.access.policies.list"] = func(url.Values) { <-hold }
	f.reply["features.access.policies.list"] = `{"ok":true,"feature_policies":{"user_groups__manage":{"is_enabled":false}}}`
	a.S.SetFeatureAccess(map[string]bool{FeatureUserGroupsManage: true})
	a.installCachedFeatures() // Boot's, once meta.json's first part is in
	if !a.FeatureAccess(FeatureUserGroupsManage) {
		t.Error("the cached answer isn't read before the call answers")
	}
	close(hold)
	deadline := time.Now().Add(5 * time.Second)
	for a.FeatureAccess(FeatureUserGroupsManage) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if a.FeatureAccess(FeatureUserGroupsManage) {
		t.Error("the server's answer didn't replace the cached one")
	}
	if on, ok := a.S.CachedFeatureAccess(FeatureUserGroupsManage); !ok || on {
		t.Errorf("kept for the next launch: %v %v", on, ok)
	}
}

// createUserGroup: usergroups.create with the form's fields, then
// usergroups.users.update with the members step's picks (no team_id).
func TestCreateUsergroup(t *testing.T) {
	a, f := testApp(t)
	f.reply["usergroups.create"] = `{"ok":true,"usergroup":{"id":"S9","handle":"design","name":"Design","team_id":"T1","user_count":0}}`
	f.reply["usergroups.users.update"] = `{"ok":true,"usergroup":{"id":"S9","users":["U1","U2"]}}`
	ctx := context.Background()
	g, err := a.CreateUsergroup(ctx, UsergroupCreate{TeamID: "T1", Name: "  Design ", Handle: "design", Channels: []string{"C1", "G2"},
		EnableSection: true, Users: []string{"U1", "U2"}})
	if err != nil || g.ID != "S9" || g.Handle != "design" {
		t.Fatalf("created %+v %v", g, err)
	}
	p := f.last("usergroups.create")
	for k, want := range map[string]string{"name": "Design", "handle": "design", "team_id": "T1", "channels": "C1,G2", "enable_section": "true"} {
		if formVal(p, k) != want {
			t.Errorf("create %s = %q, want %q", k, formVal(p, k), want)
		}
	}
	if p.Has("description") || p.Has("additional_channels") {
		t.Errorf("create sent empty fields: %v", p)
	}
	u := f.last("usergroups.users.update")
	if formVal(u, "usergroup") != "S9" || formVal(u, "users") != "U1,U2" || u.Has("team_id") {
		t.Errorf("users.update %v", u)
	}
	if a.StoredUsergroup("S9").Handle != "design" {
		t.Error("the new group isn't stored for its pane")
	}
	if ids, _ := a.S.GroupUsers("S9"); len(ids) != 2 {
		t.Errorf("members %v", ids)
	}
	// no members: no users.update; an error is the create's
	f.reply["usergroups.create"] = `{"ok":false,"error":"name_already_exists"}`
	f.mu.Lock()
	n := len(f.calls)
	f.mu.Unlock()
	if _, err := a.CreateUsergroup(ctx, UsergroupCreate{Name: "Design", Handle: "design2"}); err == nil {
		t.Error("name_already_exists didn't fail the create")
	}
	f.mu.Lock()
	later := append([]string(nil), f.calls[n:]...)
	f.mu.Unlock()
	for _, m := range later {
		if m == "usergroups.users.update" {
			t.Error("a failed create still updated members")
		}
	}
}

// tabsServer answers per-file files.info calls, which the shared fake
// (keyed by method only) cannot.
func tabsServer(t *testing.T, a *App) (calls func(method string) []url.Values) {
	var mu sync.Mutex
	seen := map[string][]url.Values{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		mu.Lock()
		seen[method] = append(seen[method], r.PostForm)
		mu.Unlock()
		body := `{"ok":false,"error":"not_in_test"}`
		switch method {
		case "conversations.info":
			body = `{"ok":true,"channel":{"id":"C1","properties":{"tabs":[
				{"id":"Ct1","type":"list","label":"","data":{"file_id":"FL1","shared_ts":"1.0"}},
				{"id":"Ct2","type":"canvas","label":"","data":{"file_id":"FGONE"}},
				{"id":"Ct3","type":"canvas","label":"","data":{"file_id":"FC3"}},
				{"id":"Ct4","type":"canvas","label":"","data":{"file_id":"FTOMB"}},
				{"id":"Ct5","type":"folder","label":""},
				{"id":"Ct6","type":"folder","label":"Links"},
				{"id":"Ct7","type":"canvas","label":"","data":{"file_id":"FERR"}},
				{"id":"bookmarks","type":"bookmarks","label":"","is_disabled":true},
				{"id":"files","type":"files","label":"","is_disabled":true},
				{"id":"workflows","type":"workflows","label":"","is_disabled":true},
				{"id":"channel_canvas","type":"channel_canvas","label":"Canvas","is_disabled":true}]},
				"properties_tabz":[]}}`
		case "files.info":
			switch r.PostForm.Get("file") {
			case "FL1":
				body = `{"ok":true,"file":{"id":"FL1","title":"Ideas","filetype":"list","mode":"list"}}`
			case "FC3":
				body = `{"ok":true,"file":{"id":"FC3","title":"","name":"Goals","filetype":"quip"}}`
			case "FGONE":
				body = `{"ok":false,"error":"file_not_found"}`
			case "FTOMB":
				body = `{"ok":true,"file":{"id":"FTOMB","mode":"tombstone"}}`
			case "FERR":
				body = `{"ok":false,"error":"internal_error"}`
			}
		case "bookmarks.list":
			body = `{"ok":true,"bookmarks":[
				{"id":"Bk1","title":"Docs","link":"https://x.example/docs","type":"link","rank":"b","parent_id":"Ct5"},
				{"id":"Bk2","title":"Board","link":"https://x.example/board","type":"link","rank":"a"}]}`
		case "conversations.removeTab":
			body = `{"ok":true}`
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	a.C = slack.New(slack.Creds{Token: "xoxc-test", UserID: "USELF", Team: "T1", TeamURL: srv.URL + "/"})
	a.C.EdgeURL = srv.URL + "/edge/"
	return func(method string) []url.Values {
		mu.Lock()
		defer mu.Unlock()
		return seen[method]
	}
}

// The Directories filters send Slack's params (XjMX getSearchAPIParams).
func TestBrowseFilterParams(t *testing.T) {
	a, f := testApp(t)
	ctx := context.Background()
	f.reply["search.modules.channels"] = `{"ok":true,"items":[],"pagination":{"total_count":0,"page":1,"page_count":1}}`
	cases := []struct {
		o    ChannelBrowseOpts
		want map[string]string
	}{
		{ChannelBrowseOpts{Team: "T2"}, map[string]string{"search_only_team": "T2", "channel_type": "exclude_archived"}},
		{ChannelBrowseOpts{Orgs: []string{"E9", "E8"}}, map[string]string{"external_shared_team_ids": "E9,E8", "channel_type": "external_shared"}},
		{ChannelBrowseOpts{Orgs: []string{"E9"}, Type: "archived"}, map[string]string{"channel_type": "external_shared_archived"}},
		{ChannelBrowseOpts{Orgs: []string{"E9"}, Type: "private"}, map[string]string{"channel_type": "external_shared_private"}},
		{ChannelBrowseOpts{Orgs: []string{"E9"}, Type: "public"}, map[string]string{"channel_type": "external_shared"}},
	}
	for _, c := range cases {
		if _, err := a.BrowseChannelsWith(ctx, c.o); err != nil {
			t.Fatal(err)
		}
		p := f.last("search.modules.channels")
		for k, want := range c.want {
			if formVal(p, k) != want {
				t.Errorf("%+v: %s = %q, want %q", c.o, k, formVal(p, k), want)
			}
		}
	}
	if _, err := a.BrowseChannelsWith(ctx, ChannelBrowseOpts{}); err != nil {
		t.Fatal(err)
	}
	if p := f.last("search.modules.channels"); p.Has("search_only_team") || p.Has("external_shared_team_ids") {
		t.Errorf("no filter sent %v", p)
	}

	f.reply["search.modules.people"] = `{"ok":true,"items":[],"pagination":{"total_count":0,"page":1,"page_count":1},
		"filter_suggestions":{"title":[{"value":"Engineer","facet_count":3,"checked":false},{"value":"Engineer","facet_count":3,"checked":false},
		{"value":"Designer","facet_count":9,"checked":false}],"location":[{"value":"Berlin","facet_count":2,"checked":false},
		{"value":"Tokyo","facet_count":5,"checked":true}]}}`
	pg, err := a.BrowsePeople(ctx, PeopleBrowseOpts{Team: "T2", Titles: []string{"Engineer", "Designer"}, Locations: []string{"Tokyo"}})
	if err != nil {
		t.Fatal(err)
	}
	p := f.last("search.modules.people")
	for k, want := range map[string]string{"search_only_team": "T2", "profile_title": "Engineer,Designer", "profile_location": "Tokyo"} {
		if formVal(p, k) != want {
			t.Errorf("people %s = %q, want %q", k, formVal(p, k), want)
		}
	}
	if !slices.Equal(pg.Titles, []Facet{{"Engineer", 3}, {"Designer", 9}}) {
		t.Errorf("titles %+v (kept in order, duplicates dropped)", pg.Titles)
	}
	if !slices.Equal(pg.Locations, []Facet{{"Tokyo", 5}, {"Berlin", 2}}) {
		t.Errorf("locations %+v (most people first)", pg.Locations)
	}

	f.reply["search.team"] = `{"ok":true,"items":[]}`
	if _, err := a.SearchUsergroups(ctx, UsergroupOpts{Team: "T2"}); err != nil {
		t.Fatal(err)
	}
	if p := f.last("search.team"); formVal(p, "search_only_team") != "T2" {
		t.Errorf("usergroups search_only_team = %q", formVal(p, "search_only_team"))
	}
	f.reply["usergroups.search"] = `{"ok":true,"usergroups":[]}`
	a.C.Creds.EnterpriseID = "E1"
	if _, err := a.SearchUsergroups(ctx, UsergroupOpts{Team: "T2"}); err != nil {
		t.Fatal(err)
	}
	if p := f.last("usergroups.search"); formVal(p, "search_only_team") != "T2" {
		t.Errorf("grid usergroups search_only_team = %q", formVal(p, "search_only_team"))
	}
}

func TestConnectedOrgsAndEnterpriseTeams(t *testing.T) {
	a, f := testApp(t)
	f.reply["users.slackConnect.orgList"] = `{"ok":true,"orgs":[{"team_summary":{"id":"E9","name":"Partner Co",
		"icon":{"image_44":"https://x/44.png","image_88":"https://x/88.png"}}},{"team_summary":{"id":""}},
		{"team_summary":{"id":"T7","name":"Friends"}}]}`
	ids, err := a.ConnectedOrgs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids, []string{"E9", "T7"}) {
		t.Errorf("orgs %v", ids)
	}
	p := f.last("users.slackConnect.orgList")
	for k, want := range map[string]string{"connection_type": "member", "limit": "1000", "sort": "count"} {
		if formVal(p, k) != want {
			t.Errorf("orgList %s = %q, want %q", k, formVal(p, k), want)
		}
	}
	if name, icon, ok := a.Team("E9", 20); !ok || name != "Partner Co" || icon == "" {
		t.Errorf("E9: %q %q %v", name, icon, ok)
	}

	if got := a.EnterpriseTeams(); !slices.Equal(got, []string{"T1"}) {
		t.Errorf("no enterprise_user: %v, want the session's team", got)
	}
	a.C.Creds.EnterpriseID = "E1"
	a.S.PutUsers([]slack.User{{ID: "USELF", Name: "me", EnterpriseUser: &slack.EnterpriseUser{EnterpriseID: "E1", Teams: []string{"T3", "T1", "E1"}}}})
	if got := a.EnterpriseTeams(); !slices.Equal(got, []string{"T1", "T3"}) {
		t.Errorf("enterprise teams %v, want the session's first, then the rest without the org", got)
	}
}

// The org page's search keeps what the store holds for a channel: left
// since boot (dropMembership kept it outside the sidebar, is_member
// false), it isn't fetched again, so Flannel's earlier "member" copy
// never marks it joined.
func TestOrgSearchKeepsALeave(t *testing.T) {
	sz := fakeslack.Small
	sz.ThreadHeader = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	fs.SetSlackConnectHub(fakeslack.SlackConnectHub{Connected: []fakeslack.ExternalTeamFixture{{ID: fakeslack.ExternalTeamID, Name: "Partner Co"}}})
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	ch := fakeslack.ThreadSharedID
	if c, ok := a.Conv(ch); !ok || !c.Member {
		t.Fatalf("#th-partner-co after boot: %+v (%v), want a member channel", c, ok)
	}
	a.dropMembership(ch, false) // the viewer left
	convs, _, err := a.SearchExternalOrg(context.Background(), fakeslack.ExternalTeamID, "partner", ExternalOrgLimit)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range convs {
		if c.ID == ch {
			found = true
			if c.Member {
				t.Errorf("the search lists #th-partner-co as joined after the leave")
			}
		}
	}
	if !found {
		t.Errorf("the search lost #th-partner-co: %v", convs)
	}
	if c, ok := a.Conv(ch); !ok || c.Member {
		t.Errorf("#th-partner-co after the search: %+v (%v), want it held and not a member", c, ok)
	}
}

func TestBrowse(t *testing.T) {
	t.Run("FilesParamsAndParsing", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["search.modules.files"] = `{"ok":true,"pagination":{"total_count":2,"page":1,"page_count":1},"items":[
		{"id":"F1","title":"Plan x","name":"plan","filetype":"quip","pretty_type":"Canvas","mode":"quip","user":"U1","created":100,"updated":200,"permalink":"https://x.example/F1"},
		{"id":"F2","name":"a.png","mimetype":"image/png","filetype":"png","user":"U2","size":10,"timestamp":50,"thumb_360":"https://x.example/t.png","thumb_360_w":360,"thumb_360_h":200,"channels":["C1"],"ims":["D1"]},
		{"id":"F3","title":"Todo","filetype":"list","mode":"list","user":"USELF"}]}`
		ctx := context.Background()
		page, err := a.Files(ctx, FilesOpts{})
		if err != nil {
			t.Fatal(err)
		}
		p := f.last("search.modules.files")
		if formVal(p, "query") != fileTypesAll || formVal(p, "sort") != "last_engaged" || formVal(p, "search_context") != "desktop_files_browser" ||
			formVal(p, "shared_with_you") != "0" || formVal(p, "search_only_my_channels") != "false" || formVal(p, "page") != "1" ||
			formVal(p, "module") != "files" || formVal(p, "count") != "50" || formVal(p, "client_req_id") == "" {
			t.Errorf("all-files params: %v", p)
		}
		if page.Page != 1 || page.Pages != 1 || page.Total != 2 || len(page.Files) != 3 {
			t.Fatalf("page: %+v", page)
		}
		f1, f2, f3 := page.Files[0], page.Files[1], page.Files[2]
		if f1.Title != "Plan x" || !f1.IsCanvas || f1.IsList || f1.IsImage || f1.Created != 100 || f1.Modified != 200 || f1.User != "U1" {
			t.Errorf("canvas: %+v", f1)
		}
		if !f2.IsImage || f2.IsCanvas || f2.Thumb != "https://x.example/t.png" || f2.ThumbW != 360 || f2.ThumbH != 200 ||
			f2.Created != 50 || strings.Join(f2.Channels, ",") != "C1,D1" || f2.Size != 10 {
			t.Errorf("image: %+v", f2)
		}
		if !f3.IsList || f3.IsCanvas {
			t.Errorf("list: %+v", f3)
		}

		cases := []struct {
			o                   FilesOpts
			query, sort, shared string
			mine                string
		}{
			{FilesOpts{Kind: "canvases"}, "type:quip", "last_engaged", "0", "false"},
			{FilesOpts{Kind: "lists", Query: " roadmap "}, "roadmap type:lists", "score", "0", "false"},
			{FilesOpts{Mine: true}, fileTypesOwned + " creator:<@USELF>", "timestamp", "0", "false"},
			{FilesOpts{Kind: "canvases", Mine: true, Page: 3}, "type:quip creator:<@USELF>", "timestamp", "0", "false"},
			{FilesOpts{SharedWithMe: true}, fileTypesOwned, "score", "1", "true"},
		}
		for _, c := range cases {
			if _, err := a.Files(ctx, c.o); err != nil {
				t.Fatal(err)
			}
			p := f.last("search.modules.files")
			if formVal(p, "query") != c.query || formVal(p, "sort") != c.sort || formVal(p, "shared_with_you") != c.shared ||
				formVal(p, "search_only_my_channels") != c.mine {
				t.Errorf("%+v: query=%q sort=%q shared=%q mine=%q", c.o, formVal(p, "query"), formVal(p, "sort"),
					formVal(p, "shared_with_you"), formVal(p, "search_only_my_channels"))
			}
			if c.o.Page == 3 && formVal(p, "page") != "3" {
				t.Errorf("page param %q", formVal(p, "page"))
			}
		}

		f.reply["search.modules.files"] = `{"ok":false,"error":"invalid_arguments"}`
		if _, err := a.Files(ctx, FilesOpts{}); err == nil {
			t.Error("error not returned")
		}
	})

	t.Run("DeletedFiles", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["files.recentlyDeleted"] = `{"ok":true,"files":[{"id":"F9","name":"gone.txt","user":"U1","mode":"hosted","mimetype":"text/plain"}]}`
		page, err := a.DeletedFiles(context.Background())
		if err != nil || len(page.Files) != 1 || page.Files[0].ID != "F9" || page.Files[0].Name != "gone.txt" ||
			page.Total != 1 || page.Page != 1 || page.Pages != 1 {
			t.Fatalf("deleted: %+v %v", page, err)
		}
		f.reply["files.recentlyDeleted"] = `{"ok":true,"files":[]}`
		if page, err := a.DeletedFiles(context.Background()); err != nil || len(page.Files) != 0 || page.Total != 0 {
			t.Errorf("empty: %+v %v", page, err)
		}
	})

	t.Run("HuddleHistory", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["huddles.history"] = `{"ok":true,"huddles":[
		{"id":"R1","name":"standup","created_by":"U1","date_start":100,"date_end":200,"participant_history":["U1","U2"],"channels":["C1"],"has_ended":true},
		{"id":"R2","created_by":"U2","date_start":300,"participants":["U2"],"participant_history":["U2"],"channels":["D1"],"is_dm_call":true},
		{"name":"no id"}],
		"response_metadata":{"next_cursor":"abc"}}`
		ctx := context.Background()
		hs, next, err := a.HuddleHistory(ctx, "")
		if err != nil || next != "abc" || len(hs) != 2 {
			t.Fatalf("history: %+v %q %v", hs, next, err)
		}
		if p := f.last("huddles.history"); formVal(p, "limit") != "30" || p.Has("cursor") {
			t.Errorf("first page params: %v", p)
		}
		h1, h2 := hs[0], hs[1]
		if h1.ID != "R1" || h1.Name != "standup" || h1.Active || h1.Start != 100 || h1.End != 200 ||
			strings.Join(h1.History, ",") != "U1,U2" || h1.Channels[0] != "C1" || h1.CreatedBy != "U1" {
			t.Errorf("ended huddle: %+v", h1)
		}
		if !h2.Active || !h2.DM || h2.Participants[0] != "U2" {
			t.Errorf("open huddle: %+v", h2)
		}
		if _, _, err := a.HuddleHistory(ctx, "abc"); err != nil || formVal(f.last("huddles.history"), "cursor") != "abc" {
			t.Errorf("cursor not sent: %v", err)
		}
	})

	t.Run("ParseHuddle", func(t *testing.T) {
		room := `{"id":"R5","name":"pairing","created_by":"U1","date_start":10,"participants":["U1","U2"],"channels":["C1"]}`
		for name, in := range map[string]string{
			"event room":   `{"type":"sh_room_join","user":"U2","room":` + room + `}`,
			"event huddle": `{"type":"sh_room_update","huddle":` + room + `}`,
			"message room": room,
		} {
			h, ok := ParseHuddle(json.RawMessage(in))
			if !ok || h.ID != "R5" || h.Name != "pairing" || !h.Active || len(h.Participants) != 2 || h.Start != 10 {
				t.Errorf("%s: %+v %v", name, h, ok)
			}
		}
		ended, ok := ParseHuddle(json.RawMessage(`{"room":{"id":"R6","participants":["U1"],"date_end":20}}`))
		if !ok || ended.Active || ended.End != 20 {
			t.Errorf("ended: %+v %v", ended, ok)
		}
		for _, bad := range []string{``, `nope`, `{}`, `{"room":{}}`, `{"type":"sh_room_leave"}`, `[1]`} {
			if _, ok := ParseHuddle(json.RawMessage(bad)); ok {
				t.Errorf("parsed %q", bad)
			}
		}

		hs, err := parseActiveHuddles(json.RawMessage(`{"ok":true,"huddles":[{"id":"R7","channels":["C1"]},{"room":{"id":"R8"}},{"id":"R9","date_end":5},{}]}`))
		if err != nil || len(hs) != 3 || !hs[0].Active || hs[1].ID != "R8" || !hs[1].Active || hs[2].Active {
			t.Errorf("active: %+v %v", hs, err)
		}
		// as the real edge answers: a call id, one channel, active members
		hs, err = parseActiveHuddles(json.RawMessage(`{"ok":true,"huddles":[{"call_id":"R0LIVE","channel_id":"C1","active_members":["U1","U3","U2"],"dropped_members":["U3"],"name":"","start_date":1700000000,"expiration":0,"recording":{"transcript":false},"updated":0}]}`))
		if err != nil || len(hs) != 1 || hs[0].ID != "R0LIVE" || !hs[0].Active || !slices.Equal(hs[0].Channels, []string{"C1"}) ||
			!slices.Equal(hs[0].Participants, []string{"U1", "U2"}) || hs[0].Start != 1700000000 {
			t.Errorf("huddles/list entry: %+v %v", hs, err)
		}
		if hs, err := parseActiveHuddles(json.RawMessage(`{"ok":true,"huddles":[]}`)); err != nil || len(hs) != 0 {
			t.Errorf("empty active: %+v %v", hs, err)
		}
		if _, err := parseActiveHuddles(json.RawMessage(`not json`)); err == nil {
			t.Error("bad json accepted")
		}
	})

	t.Run("Sent", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["messages.sent.list"] = `{"ok":true,"pagination":{"total_count":3,"page":1,"per_page":25,"page_count":1,"next_cursor":"Qnwy"},"items":[
		{"msg_timestamp":"100.000001","ts":"100.000001","id":"C1","channel_id":"C1","user":"USELF"},
		{"msg_timestamp":"200.000002","channel":{"id":"D1"},"user":"USELF"},
		{"ts":"300.000003","channel_id":"C1","user":"USELF"}]}`
		f.reply["messages.list"] = `{"ok":true,"messages":{
		"C1":[{"ts":"100.000001","user":"USELF","text":"synthetic one"}],
		"D1":[{"ts":"200.000002","user":"USELF","text":"synthetic two","thread_ts":"150.000000"}]}}`
		ctx := context.Background()
		sp, err := a.Sent(ctx, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		p := f.last("messages.sent.list")
		if formVal(p, "cursor") != "*" || formVal(p, "page") != "1" || formVal(p, "count") != "25" || formVal(p, "view") != "channel_and_thread" ||
			formVal(p, "client_req_id") == "" || formVal(p, "search_session_id") == "" {
			t.Errorf("first page params: %v", p)
		}
		ids := formVal(f.last("messages.list"), "message_ids")
		if !strings.Contains(ids, "100.000001") || !strings.Contains(ids, "200.000002") || !strings.Contains(ids, "300.000003") {
			t.Errorf("hydrate ids: %s", ids)
		}
		// 300.000003 did not hydrate (deleted): dropped. Newest first.
		if len(sp.Messages) != 2 || sp.Messages[0].TS != "200.000002" || sp.Messages[0].Channel != "D1" ||
			sp.Messages[1].TS != "100.000001" || sp.Messages[1].Channel != "C1" || sp.Messages[0].Text != "synthetic two" {
			t.Fatalf("messages: %+v", sp.Messages)
		}
		if sp.Next != "Qnwy" || sp.Total != 3 || sp.Page != 1 {
			t.Errorf("paging: next=%q total=%d page=%d", sp.Next, sp.Total, sp.Page)
		}
		if sp.Convs["C1"].Name != "general" || sp.Convs["D1"].Kind != "im" {
			t.Errorf("convs: %+v", sp.Convs)
		}
		if _, err := a.Sent(ctx, "Qnwy", 2); err != nil {
			t.Fatal(err)
		}
		if p := f.last("messages.sent.list"); formVal(p, "cursor") != "Qnwy" || formVal(p, "page") != "2" {
			t.Errorf("second page params: %v", p)
		}
	})

	t.Run("ChannelsWith", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["search.modules.channels"] = `{"ok":true,"pagination":{"total_count":14919,"page":1,"page_count":299},"items":[
		{"id":"C1","name":"general","is_member":false,"member_count":5,"purpose":{"value":"talk"},"timestamp":1234},
		{"id":"G2","name":"secret","is_private":true,"is_archived":true,"member_count":2,"purpose":"hush","timestamp":"99"},
		{"id":"G3","name":"mpdm-x","is_mpim":true}]}`
		ctx := context.Background()
		pg, err := a.BrowseChannelsWith(ctx, ChannelBrowseOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if pg.Total != 14919 || pg.Pages != 299 || pg.Page != 1 || len(pg.Channels) != 2 {
			t.Fatalf("page: %+v", pg)
		}
		c1, g2 := pg.Channels[0], pg.Channels[1]
		if !c1.IsMember || c1.NumMembers != 5 || c1.Purpose != "talk" || c1.Created != 1234 || c1.Kind != "channel" {
			t.Errorf("C1: %+v", c1)
		}
		if g2.Kind != "private" || !g2.IsArchived || g2.Purpose != "hush" || g2.Created != 99 || g2.IsMember {
			t.Errorf("G2: %+v", g2)
		}
		p := f.last("search.modules.channels")
		for k, want := range map[string]string{"module": "channels", "browse": "standard", "search_context": "desktop_channel_browser",
			"sort": "recommended", "recommend_source": "channel-browser", "channel_type": "exclude_archived",
			"exclude_my_channels": "0", "search_only_my_channels": "false", "page": "1", "count": "50", "query": ""} {
			if formVal(p, k) != want {
				t.Errorf("default %s = %q, want %q", k, formVal(p, k), want)
			}
		}
		if p.Has("sort_dir") {
			t.Error("recommended sort sent sort_dir")
		}

		cases := []struct {
			o    ChannelBrowseOpts
			want map[string]string
		}{
			{ChannelBrowseOpts{Type: "public"}, map[string]string{"channel_type": "private_exclude"}},
			{ChannelBrowseOpts{Type: "private"}, map[string]string{"channel_type": "private"}},
			{ChannelBrowseOpts{Type: "archived"}, map[string]string{"channel_type": "archived"}},
			{ChannelBrowseOpts{Type: "external"}, map[string]string{"channel_type": "external_shared"}},
			{ChannelBrowseOpts{Type: "bogus"}, map[string]string{"channel_type": "exclude_archived"}},
			{ChannelBrowseOpts{Membership: "joined"}, map[string]string{"search_only_my_channels": "true", "exclude_my_channels": "0"}},
			{ChannelBrowseOpts{Membership: "other"}, map[string]string{"exclude_my_channels": "1", "search_only_my_channels": "false"}},
			{ChannelBrowseOpts{Sort: "name"}, map[string]string{"sort": "name", "sort_dir": "asc"}},
			{ChannelBrowseOpts{Sort: "name", Desc: true}, map[string]string{"sort": "name", "sort_dir": "desc"}},
			{ChannelBrowseOpts{Sort: "created", Desc: true}, map[string]string{"sort": "created", "sort_dir": "desc"}},
			{ChannelBrowseOpts{Sort: "created"}, map[string]string{"sort": "created", "sort_dir": "asc"}},
			{ChannelBrowseOpts{Sort: "member_count", Desc: true}, map[string]string{"sort": "member_count", "sort_dir": "desc"}},
			{ChannelBrowseOpts{Sort: "recommended", Query: "eng", Page: 4}, map[string]string{"sort": "recommended", "query": "eng", "page": "4"}},
		}
		for _, c := range cases {
			if _, err := a.BrowseChannelsWith(ctx, c.o); err != nil {
				t.Fatal(err)
			}
			p := f.last("search.modules.channels")
			for k, want := range c.want {
				if formVal(p, k) != want {
					t.Errorf("%+v: %s = %q, want %q", c.o, k, formVal(p, k), want)
				}
			}
			if formVal(p, "recommend_source") != "channel-browser" {
				t.Errorf("%+v: recommend_source missing", c.o)
			}
		}
	})

	t.Run("People", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["search.modules.people"] = `{"ok":true,"pagination":{"total_count":2,"page":1,"page_count":1},"items":[
		{"id":"U7","name":"carol","profile":{"display_name":"Carol","real_name":"Carol C"}},
		{"id":"U8","name":"dave","deleted":true,"profile":{"real_name":"Dave D"}}]}`
		ctx := context.Background()
		pg, err := a.BrowsePeople(ctx, PeopleBrowseOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if pg.Total != 2 || pg.Page != 1 || pg.Pages != 1 || len(pg.Users) != 2 || pg.Users[0].Name != "Carol" || !pg.Users[1].Deleted {
			t.Fatalf("people: %+v", pg)
		}
		if u, ok := a.User("U7"); !ok || u.RealName != "Carol C" {
			t.Errorf("not cached: %+v %v", u, ok)
		}
		p := f.last("search.modules.people")
		for k, want := range map[string]string{"module": "people", "browse": "standard", "search_context": "desktop_people_browser",
			"sort": "recommended", "recommend_source": "people-browser", "hide_deactivated_users": "1", "custom_fields": "{}",
			"page": "1", "count": "50"} {
			if formVal(p, k) != want {
				t.Errorf("default %s = %q, want %q", k, formVal(p, k), want)
			}
		}
		if p.Has("account_type") || p.Has("sort_dir") {
			t.Errorf("default sent account_type/sort_dir: %v", p)
		}
		for at, want := range map[string]string{"owners": "0,1", "admins": "0,1,2", "members": "0,1,2,3,7", "guests": "4,5,8", "deactivated": "6"} {
			if _, err := a.BrowsePeople(ctx, PeopleBrowseOpts{AccountType: at}); err != nil {
				t.Fatal(err)
			}
			p := f.last("search.modules.people")
			hide := "1"
			if at == "deactivated" {
				hide = "0"
			}
			if formVal(p, "account_type") != want || formVal(p, "hide_deactivated_users") != hide {
				t.Errorf("%s: account_type=%q hide=%q", at, formVal(p, "account_type"), formVal(p, "hide_deactivated_users"))
			}
		}
		if _, err := a.BrowsePeople(ctx, PeopleBrowseOpts{Sort: "name", Desc: true, Query: "ca", Page: 2}); err != nil {
			t.Fatal(err)
		}
		if p := f.last("search.modules.people"); formVal(p, "sort") != "name" || formVal(p, "sort_dir") != "desc" || formVal(p, "query") != "ca" || formVal(p, "page") != "2" {
			t.Errorf("name sort: %v", p)
		}
	})

	t.Run("Tabs", func(t *testing.T) {
		a, _ := testApp(t)
		calls := tabsServer(t, a)
		ctx := context.Background()
		tabs, err := a.Tabs(ctx, "C1")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, tb := range tabs {
			got = append(got, tb.ID+":"+tb.Type+":"+tb.Title)
		}
		want := "Ct1:list:Ideas|Ct2:canvas:Deleted file|Ct3:canvas:Goals|Ct4:canvas:Deleted file|Ct5:folder:Bookmarks|Ct6:folder:Links|Ct7:canvas:Untitled"
		if strings.Join(got, "|") != want {
			t.Errorf("tabs:\n got %s\nwant %s", strings.Join(got, "|"), want)
		}
		if len(tabs) != 7 {
			t.Fatalf("tabs: %+v", tabs)
		}
		if tabs[0].FileID != "FL1" || tabs[0].Deleted || !tabs[1].Deleted || !tabs[3].Deleted || tabs[6].Deleted {
			t.Errorf("file flags: %+v", tabs)
		}
		// Ct5 owns Bk1 by parent_id; Ct6 has no children, so it gets all (rank order).
		if len(tabs[4].Bookmarks) != 1 || tabs[4].Bookmarks[0].ID != "Bk1" {
			t.Errorf("folder Ct5: %+v", tabs[4].Bookmarks)
		}
		if len(tabs[5].Bookmarks) != 2 || tabs[5].Bookmarks[0].ID != "Bk2" {
			t.Errorf("folder Ct6: %+v", tabs[5].Bookmarks)
		}
		if n := len(calls("bookmarks.list")); n != 1 {
			t.Errorf("bookmarks.list called %d times", n)
		}
		if n := len(calls("files.info")); n != 5 {
			t.Errorf("files.info called %d times", n)
		}
		if ci := calls("conversations.info"); len(ci) != 1 || ci[0].Get("channel") != "C1" {
			t.Errorf("conversations.info: %v", ci)
		}

		if err := a.RemoveTab(ctx, "C1", "Ct5"); err != nil {
			t.Fatal(err)
		}
		if rt := calls("conversations.removeTab"); len(rt) != 1 || rt[0].Get("id") != "Ct5" || rt[0].Get("channel_id") != "C1" {
			t.Errorf("removeTab: %v", rt)
		}
	})

	t.Run("TabsNoFolderSkipsBookmarks", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"C1","properties":{"tabs":[
		{"id":"files","type":"files","label":""},{"id":"bookmarks","type":"bookmarks","label":"","is_disabled":true}]}}}`
		tabs, err := a.Tabs(context.Background(), "C1")
		if err != nil || len(tabs) != 1 || tabs[0].Title != "Files & links" {
			t.Fatalf("tabs: %+v %v", tabs, err)
		}
		if f.last("bookmarks.list") != nil || f.last("files.info") != nil {
			t.Error("needless calls")
		}
		f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"C1"}}`
		if tabs, err := a.Tabs(context.Background(), "C1"); err != nil || len(tabs) != 0 {
			t.Errorf("no properties: %+v %v", tabs, err)
		}
	})

	t.Run("MemberCountsParse", func(t *testing.T) {
		c, err := parseMemberCounts(json.RawMessage(`{"ok":true,"counts":{"everyone":34,"people":17,"members":17,"guests":1,"bots":17,"apps":16,"by_team":{"E1":17}}}`))
		if err != nil || !reflect.DeepEqual(c, MemberCounts{People: 17, Everyone: 34, Bots: 17, Apps: 16, Guests: 1, ByTeam: map[string]int{"E1": 17}}) {
			t.Errorf("counts: %+v %v", c, err)
		}
		if c, _ := parseMemberCounts(json.RawMessage(`{"counts":{"members":9}}`)); c.People != 9 {
			t.Errorf("members fallback: %+v", c)
		}
		if _, err := parseMemberCounts(json.RawMessage(`x`)); err == nil {
			t.Error("bad json accepted")
		}
	})

	t.Run("Managers", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["admin.roles.entity.listAssignments"] = `{"ok":true,"role_assignments":[
		{"role_id":"Rl0A","users":["U1","U2","U1",""]},{"role_id":"Rl0B","users":["USELF"]}]}`
		ms, err := a.Managers(context.Background(), "C1")
		if err != nil || strings.Join(ms, ",") != "U1,U2" {
			t.Fatalf("managers: %v %v", ms, err)
		}
		if formVal(f.last("admin.roles.entity.listAssignments"), "entity_id") != "C1" {
			t.Error("entity_id")
		}
		f.reply["admin.roles.entity.listAssignments"] = `{"ok":true,"role_assignments":[]}`
		if ms, err := a.Managers(context.Background(), "C1"); err != nil || ms == nil || len(ms) != 0 {
			t.Errorf("none: %#v %v", ms, err)
		}
	})
}

func TestSearchUsergroupsBrowse(t *testing.T) {
	// On a grid it is userGroupsForSearcher's usergroups.search (wBUp _): the
	// keyword, sort, include_hidden false, include_disabled, 50 a page from
	// cursor_mark; num_found and next_cursor_mark page it.
	t.Run("SearchUsergroupsGrid", func(t *testing.T) {
		a, f := testApp(t)
		a.C.Creds.EnterpriseID = "E1"
		f.reply["usergroups.search"] = `{"ok":true,"usergroups":[
		{"id":"S1","handle":"eng","name":"Engineering","description":"builders","user_count":"5","team_id":"T1"},
		{"id":"S2","handle":"ops","name":"Ops","user_count":7}],"num_found":2181,"next_cursor_mark":"AoIu"}`
		ctx := context.Background()
		pg, err := a.SearchUsergroups(ctx, UsergroupOpts{Query: "@en"})
		if err != nil || len(pg.Groups) != 2 || pg.Total != 2181 || pg.Next != "AoIu" {
			t.Fatalf("page: %+v %v", pg, err)
		}
		if g := pg.Groups[0]; g.ID != "S1" || g.UserCount != 5 || g.TeamID != "T1" || pg.Groups[1].UserCount != 7 {
			t.Errorf("groups: %+v", pg.Groups)
		}
		p := f.last("usergroups.search")
		for k, want := range map[string]string{"keyword": "en", "sort": "name", "sort_dir": "asc", "include_hidden": "false",
			"include_disabled": "true", "count": "50"} {
			if formVal(p, k) != want {
				t.Errorf("%s = %q, want %q", k, formVal(p, k), want)
			}
		}
		if p.Has("cursor_mark") {
			t.Errorf("the first page sent cursor_mark %q", formVal(p, "cursor_mark"))
		}
		f.reply["usergroups.search"] = `{"ok":true,"usergroups":[],"num_found":2181,"next_cursor_mark":"AoIu"}`
		pg, err = a.SearchUsergroups(ctx, UsergroupOpts{Sort: "member_count", Desc: true, Count: 10, Cursor: "AoIu", ExcludeDisabled: true})
		if err != nil || pg.Next != "AoIu" {
			t.Fatalf("the answer's cursorMark is the next page's, as Slack keeps it: %+v %v", pg, err)
		}
		if p := f.last("usergroups.search"); formVal(p, "sort") != "member_count" || formVal(p, "sort_dir") != "desc" || formVal(p, "count") != "10" ||
			formVal(p, "cursor_mark") != "AoIu" || formVal(p, "include_disabled") != "false" {
			t.Errorf("member sort: %v", p)
		}
		if _, err := a.SearchUsergroups(ctx, UsergroupOpts{Sort: "bogus"}); err != nil || formVal(f.last("usergroups.search"), "sort") != "name" {
			t.Errorf("bogus sort not normalized: %v", err)
		}
	})

	// upsertEntity ({...stored, ...answer}): an answer's keys replace the
	// stored group's, the keys it leaves out stay. search.team's items (off
	// a grid) carry no team_id, auto_type, is_section or date_update; a grid
	// answer's auto_type null clears it.
	t.Run("SearchUsergroupsMergesStored", func(t *testing.T) {
		a, f := testApp(t)
		a.S.PutUsergroup(slack.Usergroup{ID: "S1", Handle: "admins", Name: "Admins", TeamID: "T1", AutoType: "admin", IsSection: true, DateUpdate: 7, UserCount: 2})
		f.reply["search.team"] = `{"ok":true,"items":[{"id":"S1","handle":"admins","name":"Team admins","user_count":3,"date_delete":0}],"num_found":1}`
		ctx := context.Background()
		if _, err := a.SearchUsergroups(ctx, UsergroupOpts{}); err != nil {
			t.Fatal(err)
		}
		g := a.StoredUsergroup("S1")
		if g.Name != "Team admins" || g.UserCount != 3 || g.TeamID != "T1" || g.AutoType != "admin" || !g.IsSection || g.Updated != 7 {
			t.Errorf("after search.team: %+v", g)
		}
		a.C.Creds.EnterpriseID = "E1"
		f.reply["usergroups.search"] = `{"ok":true,"usergroups":[{"id":"S1","handle":"admins","name":"Team admins","team_id":"T1","auto_type":null,"is_section":false}],"num_found":1}`
		if _, err := a.SearchUsergroups(ctx, UsergroupOpts{}); err != nil {
			t.Fatal(err)
		}
		// user_count is parseInt(user_count) || 0 whether or not the answer
		// has it: 0 here
		if g := a.StoredUsergroup("S1"); g.AutoType != "" || g.IsSection || g.Updated != 7 || g.UserCount != 0 {
			t.Errorf("after usergroups.search: %+v", g)
		}
	})

	// fetchPaginatedUserGroupsWithQuery (D8Wa TC): off a grid a failed
	// search.team is an empty page, not an error; only a cancelled fetch fails.
	t.Run("SearchUsergroupsOffGridErrorIsEmpty", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["search.team"] = `{"ok":false,"error":"internal_error"}`
		pg, err := a.SearchUsergroups(context.Background(), UsergroupOpts{Query: "x"})
		if err != nil || len(pg.Groups) != 0 || pg.Total != 0 || pg.Next != "" {
			t.Errorf("a failed search.team: %+v %v, want an empty page", pg, err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := a.SearchUsergroups(ctx, UsergroupOpts{}); err == nil {
			t.Error("a cancelled fetch answered a page")
		}
	})
}
