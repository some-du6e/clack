package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// All fixtures are synthetic. A fake Slack API records calls; nothing here
// talks to the network.

type fakeSlack struct {
	srv   *httptest.Server
	mu    sync.Mutex
	calls []string     // method names
	forms []url.Values // their params
	reply map[string]string
	hooks map[string]func(url.Values) // run before replying (e.g. inject a realtime echo)
}

func newFake(t *testing.T) *fakeSlack {
	f := &fakeSlack{reply: map[string]string{}, hooks: map[string]func(url.Values){}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		f.mu.Lock()
		f.calls = append(f.calls, method)
		f.forms = append(f.forms, r.PostForm)
		body, ok := f.reply[method]
		hook := f.hooks[method]
		f.mu.Unlock()
		if hook != nil {
			hook(r.PostForm)
		}
		if !ok {
			body = `{"ok":false,"error":"not_in_test"}`
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(body))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSlack) last(method string) url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		if f.calls[i] == method {
			return f.forms[i]
		}
	}
	return nil
}

func testApp(t *testing.T) (*App, *fakeSlack) {
	f := newFake(t)
	c := slack.New(slack.Creds{Token: "xoxc-test", UserID: "USELF", Team: "T1", TeamURL: f.srv.URL + "/"})
	c.EdgeURL = f.srv.URL + "/edge/" // never reach the real edge API from tests
	s := store.New("")
	s.PutUsers([]slack.User{
		{ID: "USELF", Name: "me", Profile: slack.Profile{DisplayName: "Me", AvatarHash: "h1"}},
		{ID: "U1", Name: "alice", Profile: slack.Profile{DisplayName: "Alice"}},
		{ID: "U2", Name: "bob", Profile: slack.Profile{RealName: "Bob B"}},
		{ID: "UB", Name: "bot", IsBot: true},
	})
	s.PutConv(slack.Conversation{ID: "C1", Name: "general", IsChannel: true, NumMembers: 3})
	s.PutConv(slack.Conversation{ID: "D1", IsIM: true, User: "U1"})
	a := New(c, s)
	a.S.Self = *mustUser(s, "USELF")
	return a, f
}

func mustUser(s *store.Store, id string) *slack.User {
	u, _ := s.User(id)
	return u
}

func raw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func rtm(typ string, fields map[string]any) slack.Event {
	fields["type"] = typ
	ev := slack.Event{Type: typ, Raw: raw(fields)}
	if ch, ok := fields["channel"]; ok {
		ev.Channel = raw(ch)
	}
	return ev
}

// next waits for the next event of a type (skipping others).
func next(t *testing.T, ch <-chan Event, typ string) Event {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Type == typ {
				return ev
			}
		case <-deadline:
			t.Fatalf("no %q event", typ)
		}
	}
}

func TestSnapshotAndSections(t *testing.T) {
	a, _ := testApp(t)
	s := a.S
	s.PutConv(slack.Conversation{ID: "C4", Name: "alpha", IsChannel: true})
	s.PutConv(slack.Conversation{ID: "C2", Name: "starred", IsChannel: true})
	s.PutConv(slack.Conversation{ID: "G3", Name: "proj", IsPrivate: true})
	s.PutConv(slack.Conversation{ID: "D2", IsIM: true, User: "UB"})
	sec := func(id, typ, name, next string, chans ...string) slack.Section {
		x := slack.Section{ID: id, Type: typ, Name: name, Next: next}
		x.ChannelIDsPage.ChannelIDs = chans
		return x
	}
	s.Sections = []slack.Section{
		sec("L4", "direct_messages", "", ""), sec("L2", "standard", "Proj", "L3", "G3", "CGONE"),
		sec("L1", "stars", "", "L2", "C2"), sec("L3", "channels", "", "L4"), sec("L5", "slack_connect", "", ""),
		sec("L6", "standard", "Orphan", "XX"), // broken link: still shown, last
	}
	s.SetCounts(&slack.Counts{Channels: []slack.CountEntry{{ID: "C1", HasUnreads: true, MentionCount: 2}}})
	close(a.ready)
	snap := a.Snapshot()
	var got []string
	for _, v := range snap.Sections {
		got = append(got, v.Type+":"+v.Name+"="+strings.Join(v.Channels, ","))
	}
	// coding_channels: Slack's client-made Code channels section (session_channels on), spliced in first
	want := "coding_channels:Code channels=|stars:Starred=C2|standard:Proj=G3|channels:Channels=C4,C1|direct_messages:Direct messages=D1|standard:Orphan=|apps:Apps=D2"
	if strings.Join(got, "|") != want {
		t.Errorf("sections:\n got %s\nwant %s", strings.Join(got, "|"), want)
	}
	if snap.Self.ID != "USELF" || snap.Counts["C1"].Mentions != 2 || !snap.Counts["C1"].Unread || len(snap.Convs) != 6 {
		t.Errorf("snapshot: self=%v counts=%v convs=%d", snap.Self.ID, snap.Counts, len(snap.Convs))
	}
	if _, ok := snap.Users["U1"]; !ok {
		t.Error("snapshot users missing IM partner")
	}
	for i := 1; i < len(snap.Convs); i++ {
		if snap.Convs[i-1].Name > snap.Convs[i].Name {
			t.Error("convs not sorted")
		}
	}
}

// Synthetic fixtures only.

func TestAuthFailedStopsCore(t *testing.T) {
	a, f := testApp(t)
	f.reply["conversations.history"] = `{"ok":false,"error":"invalid_auth"}`
	evs, stop := a.Subscribe()
	defer stop()
	if _, err := a.History(context.Background(), "C1", ""); !slack.IsAuthError(err) {
		t.Fatalf("history: %v", err)
	}
	if e := next(t, evs, "auth_failed"); e.Name != "invalid_auth" {
		t.Errorf("event: %+v", e)
	}
	if a.bg.Err() == nil {
		t.Error("background context not cancelled")
	}
	// requests already in flight when the session ended may still land:
	// count from when the fake server has gone quiet
	count := func() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }
	before := count()
	for quiet, deadline := 0, time.Now().Add(2*time.Second); quiet < 3 && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
		if n := count(); n == before {
			quiet++
		} else {
			before, quiet = n, 0
		}
	}
	for i := 0; i < 30; i++ { // the UI's refetch loop
		if _, err := a.History(context.Background(), "C1", ""); !errors.Is(err, slack.ErrSignedOut) {
			t.Fatalf("refetch: %v", err)
		}
		a.Mark(context.Background(), "C1", "1.0")
	}
	f.mu.Lock()
	after := len(f.calls)
	f.mu.Unlock()
	if after != before || !a.SignedOut() {
		t.Errorf("%d requests after sign-out", after-before)
	}
}

// gatedUsersEdge is an edge users/info returning every id it's asked for,
// each request answered only once the test sends a token on gate (all of
// them once gate is closed). requests are the ids of each request, in the
// order they arrived.
func gatedUsersEdge(t *testing.T, a *App, gate <-chan struct{}) (requests func() [][]string) {
	var mu sync.Mutex
	var asked [][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body struct {
			Updated map[string]int `json:"updated_ids"`
		}
		_ = json.Unmarshal(b, &body)
		var ids []string
		var res []slack.User
		for id := range body.Updated {
			ids = append(ids, id)
			res = append(res, slack.User{ID: id, Name: strings.ToLower(id), Profile: slack.Profile{DisplayName: "Name " + id}})
		}
		sort.Strings(ids)
		mu.Lock()
		asked = append(asked, ids)
		mu.Unlock()
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "results": res})
	}))
	t.Cleanup(srv.Close)
	a.C.EdgeURL = srv.URL + "/edge/"
	return func() [][]string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(asked)
	}
}

// usersEdge is an edge users/info answering ids that start with "UK"
// (the rest aren't returned), recording each request's ids.
type usersEdge struct {
	mu    sync.Mutex
	asked [][]string
	at    []time.Time
}

func (e *usersEdge) serve(t *testing.T, a *App) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body struct {
			Updated map[string]int `json:"updated_ids"`
		}
		_ = json.Unmarshal(b, &body)
		var ids []string
		var res []slack.User
		for id := range body.Updated {
			ids = append(ids, id)
			if strings.HasPrefix(id, "UK") {
				res = append(res, slack.User{ID: id, Name: strings.ToLower(id), Profile: slack.Profile{DisplayName: "Name " + id}})
			}
		}
		sort.Strings(ids)
		e.mu.Lock()
		e.asked = append(e.asked, ids)
		e.at = append(e.at, time.Now())
		e.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "results": res})
	}))
	t.Cleanup(srv.Close)
	a.C.EdgeURL = srv.URL + "/edge/"
}

func (e *usersEdge) requests() [][]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.asked)
}

func waitFor(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	for dl := time.Now().Add(d); time.Now().Before(dl); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// The UnknownFetchManager: lookups that miss in one burst go in one
// users/info request; what it returns is stored and "names" names them;
// ids it didn't return are non-existent and not asked again; one asked
// while a request is in flight waits for it, at least 200 ms after it
// began; a member the cache evicted is asked again at its next lookup.
func TestUnknownMembersFetched(t *testing.T) {
	a, _ := testApp(t)
	e := &usersEdge{}
	e.serve(t, a)
	evs, stop := a.Subscribe()
	defer stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.memberLoop(ctx)

	for i := range 3 {
		if _, ok := a.User(fmt.Sprintf("UK%07d", i)); ok {
			t.Fatal("an unknown member was found")
		}
	}
	a.S.UserName("UNOPE001") // the resolver's lookups too
	ev := next(t, evs, "names")
	got := e.requests()
	if len(got) != 1 || strings.Join(got[0], ",") != "UK0000000,UK0000001,UK0000002,UNOPE001" {
		t.Fatalf("requests %v", got)
	}
	if !slices.Contains(ev.Users, "UK0000001") {
		t.Errorf("names %v", ev.Users)
	}
	if u, ok := a.User("UK0000001"); !ok || u.Name != "Name UK0000001" {
		t.Fatalf("UK0000001 = %+v %v", u, ok)
	}
	if !a.S.Nonexistent("UNOPE001") {
		t.Fatal("an id users/info didn't return isn't non-existent")
	}
	a.User("UNOPE001")
	time.Sleep(300 * time.Millisecond)
	if n := len(e.requests()); n != 1 {
		t.Fatalf("a non-existent member was asked again (%d requests)", n)
	}

	// evicted: asked again at the next lookup
	a.S.SetMembersSizeForDebug(1, 1)
	gone := a.EvictMembers()
	a.S.SetMembersSizeForDebug(-1, -1)
	if !slices.Contains(gone, "UK0000002") {
		t.Fatalf("evicted %v", gone)
	}
	if _, ok := a.User("UK0000002"); ok {
		t.Fatal("an evicted member was found")
	}
	waitFor(t, "the evicted member back", 3*time.Second, func() bool { _, ok := a.S.RawUser("UK0000002"); return ok })
	reqs := e.requests()
	if last := reqs[len(reqs)-1]; strings.Join(last, ",") != "UK0000002" {
		t.Fatalf("asked %v", last)
	}

	// debounce: a second burst right after a request waits until 200 ms
	// after it began
	e.mu.Lock()
	t0 := e.at[len(e.at)-1]
	e.mu.Unlock()
	a.User("UK0000009")
	waitFor(t, "the debounced request", 3*time.Second, func() bool { return len(e.requests()) == len(reqs)+1 })
	e.mu.Lock()
	t1 := e.at[len(e.at)-1]
	e.mu.Unlock()
	// (the server sees a request a little after the loop began it)
	if d := t1.Sub(t0); d < memberDebounce-30*time.Millisecond {
		t.Errorf("requests %s apart, want about %s", d, memberDebounce)
	}
}

// A user group's members come two ways, as in Slack's BaseUserGroupView:
// a workspace group (T… team_id) through usergroups.users.list, an
// org-level one (E… team_id) through search.enterprise. On the fake, as
// on the real grid, search.enterprise's belongs_to_usergroup_id finds
// nobody in a workspace group: the query the pane used to send for every
// group, which showed "Nobody’s in this group" for one with 29 members.
func TestUsergroupMembersByKind(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	a := New(slack.New(fs.Creds()), store.New(""))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var mu sync.Mutex
	forms := map[string][]url.Values{}
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		mu.Lock()
		forms[method] = append(forms[method], form)
		mu.Unlock()
		return nil, false
	})
	last := func(m string) url.Values {
		mu.Lock()
		defer mu.Unlock()
		if got := forms[m]; len(got) > 0 {
			return got[len(got)-1]
		}
		return nil
	}
	gs, err := a.C.Usergroups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a.S.SetUsergroups(gs)

	ws := a.StoredUsergroup(fakeslack.WorkspaceGroupID)
	org := a.StoredUsergroup(fakeslack.OrgGroupID)
	if ws.TeamID != fakeslack.TeamID || ws.OrgLevel() {
		t.Fatalf("workspace group %+v", ws)
	}
	if org.TeamID != fakeslack.EnterpriseID || !org.OrgLevel() {
		t.Fatalf("org group %+v", org)
	}
	for id, want := range map[string]bool{"E0FAKE0001": true, "E12345678": true, "E1234567": false, "T0266FRGM": false, "e0fake0001": false, "": false} {
		if got := (Usergroup{TeamID: id}).OrgLevel(); got != want {
			t.Errorf("OrgLevel(%q) = %v", id, got)
		}
	}

	// the old path finds nobody in a workspace group
	us, _, n, err := a.UsergroupMembers(ctx, ws.ID, "", "")
	if err != nil || len(us) != 0 || n != 0 {
		t.Fatalf("search.enterprise on a workspace group: %d users, num_found %d, %v", len(us), n, err)
	}
	// fetchAndUpsertUserGroupMembers: usergroups.users.list {usergroup, team_id}
	us, next, err := a.UsergroupUsers(ctx, ws, "")
	if err != nil || len(us) != 6 || next != "" {
		t.Fatalf("usergroups.users.list: %d users, next %q, %v", len(us), next, err)
	}
	f := last("usergroups.users.list")
	if f.Get("usergroup") != ws.ID || f.Get("team_id") != fakeslack.TeamID || f.Has("limit") || f.Has("cursor") {
		t.Errorf("usergroups.users.list form %v", f)
	}
	a.S.RLock()
	realNames := a.S.Prefs.DisplayRealNames
	a.S.RUnlock()
	for i := 1; i < len(us); i++ {
		p, _ := a.S.User(us[i-1].ID)
		q, _ := a.S.User(us[i].ID)
		if prefLowerName(p, realNames) > prefLowerName(q, realNames) {
			t.Errorf("not sorted by getPrefCompliantMemberNameLowerCase: %q before %q", prefLowerName(p, realNames), prefLowerName(q, realNames))
		}
	}
	if cached, ok := a.CachedUsergroupUsers(ws.ID, true); !ok || len(cached) != 6 {
		t.Errorf("cached members: %d %v", len(cached), ok)
	}

	// an org-level group: search.enterprise, deactivated accounts left out
	us, next, n, err = a.UsergroupMembers(ctx, org.ID, "", "")
	if err != nil || len(us) != 4 || n != 4 || next != "" {
		t.Fatalf("search.enterprise on an org group: %d users, num_found %d, next %q, %v", len(us), n, next, err)
	}
	if f := last("search.enterprise"); f.Get("cursor_mark") != "*" || f.Get("count") != "100" {
		t.Errorf("search.enterprise form %v", f)
	}
	if cached, ok := a.CachedUsergroupUsers(org.ID, false); !ok || len(cached) != 4 {
		t.Errorf("org cached members: %d %v", len(cached), ok)
	}
	// its usergroups.users.list asks 100 at a time
	if _, _, err := a.UsergroupUsers(ctx, org, ""); err != nil {
		t.Fatal(err)
	}
	if f := last("usergroups.users.list"); f.Get("limit") != "100" || f.Get("team_id") != fakeslack.EnterpriseID {
		t.Errorf("org usergroups.users.list form %v", f)
	}

	// no team_id: Slack's thunk refuses before calling
	if _, _, err := a.UsergroupUsers(ctx, Usergroup{ID: "S0NOTEAM"}, ""); err == nil {
		t.Error("no team_id: no error")
	}
}

// ugEnv is a client on the fake with its usergroups.list loaded, the
// fake's realtime events fed straight in, and every call recorded.
type ugEnv struct {
	fs    *fakeslack.Server
	a     *App
	mu    sync.Mutex
	forms map[string][]url.Values
	edges map[string][]map[string]json.RawMessage
}

func newUGEnv(t *testing.T, editor bool) (*ugEnv, context.Context) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	fs.UsergroupEditor = editor
	e := &ugEnv{fs: fs, a: New(slack.New(fs.Creds()), store.New("")), forms: map[string][]url.Values{}, edges: map[string][]map[string]json.RawMessage{}}
	fs.Emit = func(ev map[string]any) {
		b, _ := json.Marshal(ev)
		typ, _ := ev["type"].(string)
		e.a.Inject(slack.Event{Type: typ, Raw: b})
	}
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		e.mu.Lock()
		e.forms[method] = append(e.forms[method], form)
		e.mu.Unlock()
		return nil, false
	})
	fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
		e.mu.Lock()
		e.edges[method] = append(e.edges[method], body)
		e.mu.Unlock()
		return nil, false
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	e.a.EnsureUsers(ctx, []string{fakeslack.SelfID, fakeslack.ProfileID})
	if u, ok := e.a.S.User(fakeslack.SelfID); ok {
		e.a.S.Self = *u
	}
	gs, err := e.a.C.Usergroups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e.a.S.SetUsergroups(gs)
	return e, ctx
}

func (e *ugEnv) last(m string) url.Values {
	e.mu.Lock()
	defer e.mu.Unlock()
	if got := e.forms[m]; len(got) > 0 {
		f := url.Values{}
		for k, v := range got[len(got)-1] {
			if k != "token" { // the client's own
				f[k] = v
			}
		}
		return f
	}
	return nil
}

func (e *ugEnv) count(m string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.forms[m])
}

// canEditUserGroupsInWorkspace and its kin (jiA8 wC, Ew, rk): the
// featureAccess store's user_groups__manage, then permissions/info on
// the grid with team_ids (allowed_per_team), the group's team. A
// non-editor gets nothing, a restricted viewer nothing whatever the
// server says, and a team without the feature nothing.
func TestUsergroupRightsLikeSlack(t *testing.T) {
	e, ctx := newUGEnv(t, false)
	if r := e.a.UsergroupRights(ctx, fakeslack.TeamID); r.Editable() || r.EditAny || r.OrgDash {
		t.Errorf("a non-editor: %+v", r)
	}
	e.mu.Lock()
	bodies := e.edges["edge/permissions/info"]
	e.mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("permissions/info asked %d times, want the workspace and the org", len(bodies))
	}
	var perms, teams []string
	var self string
	_ = json.Unmarshal(bodies[0]["permissions"], &perms)
	_ = json.Unmarshal(bodies[0]["team_ids"], &teams)
	_ = json.Unmarshal(bodies[0]["user_id"], &self)
	if !slices.Equal(perms, []string{PermEditUserGroups, PermCreateUserGroups, PermDeleteUserGroups}) ||
		!slices.Equal(teams, []string{fakeslack.TeamID}) || self != fakeslack.SelfID || bodies[0]["as_admin"] != nil {
		t.Errorf("the workspace ask: %s", bodies[0])
	}
	var org []string
	_ = json.Unmarshal(bodies[1]["permissions"], &org)
	if !slices.Equal(org, []string{PermCreateAndEditOrgUserGroups, PermEditOrgUserGroups, PermDeleteOrgUserGroups}) || string(bodies[1]["as_admin"]) != "true" {
		t.Errorf("the org ask: %s", bodies[1])
	}
	if e.count("features.access.policies.list") == 0 {
		t.Error("the feature was never read")
	}

	ed, ctx2 := newUGEnv(t, true)
	r := ed.a.UsergroupRights(ctx2, fakeslack.TeamID)
	if !r.Edit || !r.Create || !r.Delete || !r.EditAny || !r.Editable() || r.OrgDash {
		t.Errorf("an editor: %+v", r)
	}
	if r := ed.a.UsergroupRights(ctx2, "T0OTHER001"); r.Edit || r.Create || r.Delete || !r.EditAny {
		t.Errorf("another workspace's group: %+v", r)
	}
	if c, ok := ed.a.CachedUsergroupRights(fakeslack.TeamID); !ok || !c.Edit {
		t.Errorf("cached: %+v %v", c, ok)
	}
	ed.a.S.Lock()
	ed.a.S.Self.IsRestricted = true
	ed.a.S.Unlock()
	if r, _ := ed.a.CachedUsergroupRights(fakeslack.TeamID); r.Editable() || r.EditAny {
		t.Errorf("a guest: %+v", r)
	}

	off, ctx3 := newUGEnv(t, true)
	off.fs.SetHook(func(method string, form url.Values) (any, bool) {
		if method == "features.access.policies.list" {
			return map[string]any{"ok": true, "feature_policies": map[string]any{"user_groups__manage": map[string]any{"is_enabled": false}}}, true
		}
		return nil, false
	})
	if r := off.a.UsergroupRights(ctx3, fakeslack.TeamID); r.Editable() {
		t.Errorf("user_groups__manage off: %+v", r)
	}
}

// The writes send Slack's arguments (updateUserGroup 55+m,
// bulkEditUserGroupMembers 9CgL, removeUserGroupMember 7AXZ,
// removeUserGroupChannel ru, disable / enable, subteams.validate*), lists
// comma-joined, and the store follows the answers and subteam_updated.
func TestUsergroupWritesLikeSlack(t *testing.T) {
	e, ctx := newUGEnv(t, true)
	a := e.a
	ws := a.StoredUsergroup(fakeslack.WorkspaceGroupID)
	e.fs.SetUsergroupChannels(ws.ID, []string{"C0FAKE00000", "C0FAKE00001"})
	p, err := a.UsergroupProfile(ctx, ws.ID)
	if err != nil || !slices.Equal(p.DefaultChannels(), []string{"C0FAKE00000", "C0FAKE00001"}) {
		t.Fatalf("profile %+v %v", p, err)
	}

	err = a.UpdateUsergroup(ctx, UsergroupUpdate{ID: ws.ID, TeamID: ws.TeamID, Name: "Snack squad", Handle: "snacksquad",
		Description: "All the snacks", Channels: []string{"C0FAKE00001", "C0FAKE00002"}, EnableSection: true})
	if err != nil {
		t.Fatal(err)
	}
	f := e.last("usergroups.update")
	want := url.Values{"usergroup": {ws.ID}, "name": {"Snack squad"}, "handle": {"snacksquad"}, "channels": {"C0FAKE00001,C0FAKE00002"},
		"team_id": {fakeslack.TeamID}, "enable_section": {"true"}, "description": {"All the snacks"}}
	if f.Encode() != want.Encode() {
		t.Errorf("usergroups.update\n got %v\nwant %v", f, want)
	}
	if g := a.StoredUsergroup(ws.ID); g.Name != "Snack squad" || g.Handle != "snacksquad" || g.Description != "All the snacks" || !g.IsSection {
		t.Errorf("after subteam_updated: %+v", g)
	}
	if chans, _ := a.S.GroupChannels(ws.ID); !slices.Equal(chans, []string{"C0FAKE00001", "C0FAKE00002"}) {
		t.Errorf("default channels after the update: %v", chans)
	}
	a.S.RLock()
	h := a.S.Usergroups[ws.ID]
	a.S.RUnlock()
	if h != "snacksquad" {
		t.Errorf("the mention handle: %q", h)
	}

	// Edit members' Save: users and team_id; the answer's members are stored
	g := a.StoredUsergroup(ws.ID)
	if err := a.SetUsergroupUsers(ctx, g, []string{fakeslack.SelfID, fakeslack.ProfileID, "U0FAKE00009"}); err != nil {
		t.Fatal(err)
	}
	if f := e.last("usergroups.users.update"); f.Get("users") != fakeslack.SelfID+","+fakeslack.ProfileID+",U0FAKE00009" || f.Get("team_id") != fakeslack.TeamID {
		t.Errorf("usergroups.users.update %v", f)
	}
	if ids, _ := a.S.GroupUsers(ws.ID); len(ids) != 3 || a.StoredUsergroup(ws.ID).UserCount != 3 {
		t.Errorf("stored members %v, count %d", ids, a.StoredUsergroup(ws.ID).UserCount)
	}

	// Remove from group…: the stored members less one, no team_id
	if err := a.RemoveUsergroupMember(ctx, ws.ID, "U0FAKE00009"); err != nil {
		t.Fatal(err)
	}
	f = e.last("usergroups.users.update")
	if f.Get("users") != fakeslack.SelfID+","+fakeslack.ProfileID || f.Has("team_id") {
		t.Errorf("removeUserGroupMember %v", f)
	}
	n := e.count("usergroups.users.update")
	if err := a.RemoveUsergroupMember(ctx, ws.ID, "U0NOTHERE1"); err != nil || e.count("usergroups.users.update") != n {
		t.Errorf("removing a non-member sent a call (%v)", err)
	}
	// the last member: no_users_provided
	a.S.SetGroupUsers(ws.ID, []string{fakeslack.SelfID}, false)
	if err := a.RemoveUsergroupMember(ctx, ws.ID, fakeslack.SelfID); slackErrCode(err) != "no_users_provided" {
		t.Errorf("the last member: %v", err)
	}

	// removeUserGroupChannel: channels and the section flag, description ""
	p, _ = a.StoredUsergroupProfile(ws.ID)
	if err := a.RemoveUsergroupChannel(ctx, p, "C0FAKE00001"); err != nil {
		t.Fatal(err)
	}
	f = e.last("usergroups.update")
	want = url.Values{"usergroup": {ws.ID}, "channels": {"C0FAKE00002"}, "enable_section": {"true"}, "description": {""}}
	if f.Encode() != want.Encode() {
		t.Errorf("removeUserGroupChannel\n got %v\nwant %v", f, want)
	}

	// disable / enable carry the team; subteam_updated brings date_delete
	if err := a.DisableUsergroup(ctx, ws.ID, ws.TeamID); err != nil {
		t.Fatal(err)
	}
	if f := e.last("usergroups.disable"); f.Get("usergroup") != ws.ID || f.Get("team_id") != fakeslack.TeamID {
		t.Errorf("usergroups.disable %v", f)
	}
	if p, _ := a.StoredUsergroupProfile(ws.ID); !p.Disabled {
		t.Error("not deactivated after subteam_updated")
	}
	if err := a.EnableUsergroup(ctx, ws.ID, ""); err != nil {
		t.Fatal(err)
	}
	if f := e.last("usergroups.enable"); f.Has("team_id") {
		t.Errorf("usergroups.enable from the menu sent team_id: %v", f)
	}
	if p, _ := a.StoredUsergroupProfile(ws.ID); p.Disabled {
		t.Error("still deactivated after usergroups.enable")
	}

	// subteams.validateName / validateHandle: {name|handle, target_team}
	if code, err := a.CheckUsergroupName(ctx, "Org crew", fakeslack.TeamID); code != "name_already_exists" || err == nil {
		t.Errorf("a taken name: %q %v", code, err)
	}
	if f := e.last("subteams.validateName"); f.Get("name") != "Org crew" || f.Get("target_team") != fakeslack.TeamID {
		t.Errorf("subteams.validateName %v", f)
	}
	if code, _ := a.CheckUsergroupHandle(ctx, "orgcrew", fakeslack.TeamID); code != "handle_already_exists" {
		t.Errorf("a taken handle: %q", code)
	}
	if code, err := a.CheckUsergroupHandle(ctx, "fresh-handle", fakeslack.TeamID); code != "" || err != nil {
		t.Errorf("a free handle: %q %v", code, err)
	}

	// the locked group: auto_type comes through
	if adm := a.StoredUsergroup(fakeslack.AdminsGroupID); !adm.AutoGenerated() || adm.AutoType != "admin" {
		t.Errorf("the admins group %+v", adm)
	}
	// subteam_updated for a group the client doesn't know is skipped
	a.Inject(slack.Event{Type: "subteam_updated", Raw: json.RawMessage(`{"type":"subteam_updated","subteam":{"id":"S0UNKNOWN1","handle":"ghosts","name":"Ghosts"}}`)})
	if g := a.StoredUsergroup("S0UNKNOWN1"); g.ID != "" {
		t.Errorf("an unknown group joined the store: %+v", g)
	}
	// subteam_members_changed changes nothing in the client (isSonic)
	before, _ := a.S.GroupUsers(ws.ID)
	a.Inject(slack.Event{Type: "subteam_members_changed", Raw: json.RawMessage(`{"type":"subteam_members_changed","subteam_id":"` + ws.ID + `","added_users":["U0FAKE00007"]}`)})
	if after, _ := a.S.GroupUsers(ws.ID); !slices.Equal(before, after) {
		t.Errorf("subteam_members_changed changed the members: %v → %v", before, after)
	}
}

func slackErrCode(err error) string {
	var se *slack.Error
	if errors.As(err, &se) {
		return se.Code
	}
	return ""
}

func TestCore(t *testing.T) {
	t.Run("MessageConversion", func(t *testing.T) {
		a, _ := testApp(t)
		m := slack.Message{TS: "1700000000.000100", User: "U1", Text: "hello world",
			Edited:     &slack.Edited{User: "U1", TS: "1700000001.000000"},
			Reactions:  []slack.Reaction{{Name: "+1", Count: 2, Users: []string{"U1", "USELF"}}, {Name: "eyes", Count: 1, Users: []string{"U2"}}},
			ReplyCount: 2, ThreadTS: "1700000000.000100", PinnedTo: []string{"C1"}}
		v := a.message("C1", &m)
		if !v.Edited || v.EditedTS != "1700000001.000000" || !v.Pinned || v.IsBot || v.ReplyCount != 2 || v.Channel != "C1" {
			t.Errorf("flags: %+v", v)
		}
		if !v.Reactions[0].Self || v.Reactions[1].Self || !strings.Contains(v.Reactions[0].URL, "1f44d") {
			t.Errorf("reactions: %+v", v.Reactions)
		}
		if !strings.Contains(richtext.PlainText(v.Doc), "hello world") {
			t.Errorf("doc: %q", richtext.PlainText(v.Doc))
		}
		bot := slack.Message{TS: "2", BotID: "B1", Subtype: "bot_message", Username: "Deploy",
			BotProfile: &slack.BotProfile{Name: "deploybot", Icons: slack.Icons{Image72: "https://img.example/b.png"}}}
		if bv := a.message("C1", &bot); !bv.IsBot || bv.Name != "Deploy" || bv.Avatar != "https://img.example/b.png" {
			t.Errorf("bot: %+v", bv)
		}
		if !a.message("C1", &slack.Message{TS: "3", Subtype: "channel_join", User: "U1"}).System {
			t.Error("channel_join should be System")
		}
		icon := slack.Message{TS: "4", BotID: "B2", Icons: &slack.Icons{Emoji: ":tada:"}}
		if iv := a.message("C1", &icon); !strings.Contains(iv.Avatar, "1f389") {
			t.Errorf("icon_emoji avatar: %q", iv.Avatar)
		}
		// timeline hides thread replies but keeps broadcasts
		tl := a.timeline("C1", []slack.Message{{TS: "1.0"}, {TS: "1.1", ThreadTS: "1.0"}, {TS: "1.2", ThreadTS: "1.0", Subtype: "thread_broadcast"}})
		if len(tl) != 2 || tl[1].TS != "1.2" || !tl[1].Broadcast {
			t.Errorf("timeline: %+v", tl)
		}
	})

	t.Run("UsersAndConvs", func(t *testing.T) {
		a, _ := testApp(t)
		u, ok := a.User("USELF")
		// no team_id: Slack's computeTeamId falls back to the viewer's team (T1)
		if !ok || u.Name != "Me" || u.Avatar != "https://ca.slack-edge.com/T1-USELF-h1-72" || u.Avatar512 == u.Avatar {
			t.Errorf("user: %+v", u)
		}
		if b, _ := a.User("UB"); !b.IsBot {
			t.Error("bot user")
		}
		if c, _ := a.Conv("D1"); c.Kind != "im" || c.Name != "Alice" || c.User != "U1" {
			t.Errorf("im conv: %+v", c)
		}
		if r := a.ConvRef("G9"); r.Kind != "private" || r.Name != "G9" {
			t.Errorf("ref: %+v", r)
		}
		a.S.PutName("C9", "elsewhere")
		if r := a.ConvRef("C9"); r.Name != "elsewhere" || r.Kind != "channel" {
			t.Errorf("named ref: %+v", r)
		}
	})

	t.Run("RealtimeEvents", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.SetLatest("C1", []slack.Message{{TS: "100.000001", User: "U1", Text: "root"}}, false)
		a.S.SetCounts(&slack.Counts{Channels: []slack.CountEntry{{ID: "C1", LastRead: "100.000001", Latest: "100.000001"}}})
		evs, stop := a.Subscribe()
		defer stop()

		a.handle(rtm("message", map[string]any{"channel": "C1", "ts": "101.000000", "user": "U1", "text": "hi <@USELF>"}))
		ev := next(t, evs, "message")
		if !ev.Mention || ev.Reply || ev.Msg == nil || ev.Msg.TS != "101.000000" || ev.Count == nil || ev.Count.Mentions != 1 || !ev.Count.Unread || ev.ConvKind != "channel" || ev.User == nil || ev.User.Name != "Alice" {
			t.Fatalf("message event: %+v", ev)
		}
		if tl := a.S.Timeline("C1"); len(tl.Msgs) != 2 {
			t.Error("message not appended to the timeline")
		}

		a.handle(rtm("message", map[string]any{"channel": "C1", "ts": "102.000000", "user": "U2", "text": "reply", "thread_ts": "100.000001"}))
		if rep := next(t, evs, "message"); !rep.Reply {
			t.Error("reply not flagged")
		}
		// the parent's metadata is the server's message_replied (thread_meta.go)
		a.handle(rtm("message", map[string]any{"channel": "C1", "subtype": "message_replied", "hidden": true, "ts": "102.000000",
			"message": map[string]any{"type": "message", "ts": "100.000001", "thread_ts": "100.000001", "user": "U1", "text": "root",
				"reply_count": 1, "reply_users": []string{"U2"}, "reply_users_count": 1, "latest_reply": "102.000000"}}))
		up := next(t, evs, "update")
		if up.Msg.TS != "100.000001" || up.Msg.ReplyCount != 1 || up.Msg.LatestReply != "102.000000" {
			t.Errorf("parent update: %+v", up.Msg)
		}

		a.handle(rtm("reaction_added", map[string]any{"user": "U2", "reaction": "eyes", "item": map[string]any{"channel": "C1", "ts": "101.000000"}}))
		if up := next(t, evs, "update"); len(up.Msg.Reactions) != 1 || up.Msg.Reactions[0].Name != "eyes" {
			t.Errorf("reaction update: %+v", up.Msg)
		}

		a.handle(rtm("message", map[string]any{"channel": "C1", "subtype": "message_changed",
			"message": map[string]any{"ts": "101.000000", "user": "U1", "text": "edited", "edited": map[string]any{"user": "U1", "ts": "105.0"}}}))
		if up := next(t, evs, "update"); !up.Msg.Edited || up.Msg.Text != "edited" {
			t.Errorf("edit update: %+v", up.Msg)
		}

		a.handle(rtm("pin_added", map[string]any{"channel_id": "C1", "item": map[string]any{"type": "message", "channel": "C1", "message": map[string]any{"ts": "101.000000"}}}))
		if up := next(t, evs, "update"); !up.Msg.Pinned {
			t.Error("pin_added (channel_id payload) did not pin")
		}

		a.handle(rtm("message", map[string]any{"channel": "C1", "subtype": "message_deleted", "deleted_ts": "101.000000"}))
		if d := next(t, evs, "delete"); d.TS != "101.000000" || d.Channel != "C1" {
			t.Errorf("delete: %+v", d)
		}
		if _, ok := a.S.Find("C1", "101.000000"); ok {
			t.Error("deleted message still cached")
		}

		a.handle(rtm("channel_marked", map[string]any{"channel": "C1", "ts": "102.000000", "unread_count_display": 0, "mention_count_display": 0}))
		if m := next(t, evs, "marked"); m.Count.Unread || m.Count.Mentions != 0 || m.Count.LastRead != "102.000000" {
			t.Errorf("marked: %+v", m.Count)
		}

		a.handle(rtm("presence_change", map[string]any{"users": []string{"U1", "U2"}, "presence": "away"}))
		if p := next(t, evs, "presence"); len(p.Users) != 2 || p.Presence != "away" {
			t.Errorf("presence: %+v", p)
		}
		if u, _ := a.User("U2"); u.Presence != "away" {
			t.Error("presence not stored")
		}

		a.handle(rtm("user_typing", map[string]any{"channel": "C1", "user": "USELF"})) // own typing: ignored
		a.handle(rtm("user_typing", map[string]any{"channel": "C1", "user": "U1", "thread_ts": "100.000001"}))
		if ty := next(t, evs, "typing"); ty.UserID != "U1" || ty.Name != "Alice" || ty.ThreadTS != "100.000001" {
			t.Errorf("typing: %+v", ty)
		}

		a.handle(rtm("message", map[string]any{"channel": "D1", "ts": "200.000000", "user": "U1", "text": "dm"}))
		if dm := next(t, evs, "message"); dm.Count.Mentions != 1 || dm.ConvKind != "im" {
			t.Errorf("DM should badge: %+v", dm.Count)
		}
		a.handle(rtm("channel_left", map[string]any{"channel": "C1"}))
		if r := next(t, evs, "conv_removed"); r.Channel != "C1" {
			t.Error("conv_removed")
		}
	})

	t.Run("SubscribeOverflowResync", func(t *testing.T) {
		a, _ := testApp(t)
		evs, stop := a.Subscribe()
		for i := 0; i < SubscriberBuffer+10; i++ {
			a.emit(Event{Type: "counts"})
		}
		for i := 0; i < SubscriberBuffer; i++ {
			<-evs
		}
		a.emit(Event{Type: "connection"})
		if ev := <-evs; ev.Type != "resync" {
			t.Errorf("expected resync after overflow, got %q", ev.Type)
		}
		if ev := <-evs; ev.Type != "connection" {
			t.Errorf("expected the new event after resync, got %q", ev.Type)
		}
		stop()
		stop() // idempotent
		if _, ok := <-evs; ok {
			t.Error("channel not closed after stop")
		}
		a.emit(Event{Type: "counts"}) // no subscribers: no panic
	})

	t.Run("HistoryFromCacheAndMarks", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["conversations.mark"] = `{"ok":true}`
		a.S.SetLatest("C1", []slack.Message{{TS: "1.000001", User: "U1", Text: "a"}, {TS: "1.000002", User: "U2", Text: "b", ThreadTS: "1.000001"}, {TS: "1.000003", User: "U1", Text: "c"}}, true)
		a.S.SetCounts(&slack.Counts{Channels: []slack.CountEntry{{ID: "C1", LastRead: "1.000003", Latest: "1.000003"}}})
		p, err := a.History(context.Background(), "C1", "")
		if err != nil || len(p.Messages) != 2 || !p.HasMore || p.Conv == nil || p.Conv.Name != "general" || p.LastRead != "1.000003" {
			t.Fatalf("history: %+v %v", p, err)
		}
		for _, m := range f.calls { // only the member count (edge users/counts) may be fetched
			if m != "counts" {
				t.Errorf("cached history made calls: %v", f.calls)
				break
			}
		}
		cv, err := a.MarkUnread(context.Background(), "C1", "1.000003")
		if err != nil || !cv.Unread {
			t.Fatalf("mark unread: %+v %v", cv, err)
		}
		if got := f.last("conversations.mark")["ts"]; len(got) != 1 || got[0] != "1.000002" {
			t.Errorf("mark unread sent ts %v, want the previous message", got)
		}
		cv, _ = a.Mark(context.Background(), "C1", "1.000003")
		if cv.Unread {
			t.Error("mark read left it unread")
		}
		for in, want := range map[string]string{"5.000010": "5.000009", "5.000000": "4.999999", "bad": "bad"} {
			if got := tsBefore(nil, in); got != want {
				t.Errorf("tsBefore(%s) = %s", in, got)
			}
		}
	})

	t.Run("WritesHitTheRightMethods", func(t *testing.T) {
		a, f := testApp(t)
		for _, m := range []string{"reactions.add", "pins.add", "saved.add", "saved.delete", "chat.update", "chat.delete"} {
			f.reply[m] = `{"ok":true}`
		}
		f.reply["reactions.remove"] = `{"ok":false,"error":"no_reaction"}`
		f.reply["pins.remove"] = `{"ok":false,"error":"no_pin"}`
		f.reply["chat.postMessage"] = `{"ok":true,"ts":"9.000001","message":{"ts":"9.000001","user":"USELF","text":"x"}}`
		ctx := context.Background()
		if m, err := a.Send(ctx, SendOpts{Channel: "C1", Text: "x", ThreadTS: "1.0", Broadcast: true}); err != nil || m.TS != "9.000001" {
			t.Fatalf("send: %+v %v", m, err)
		}
		if p := f.last("chat.postMessage"); p["reply_broadcast"][0] != "true" || p["client_msg_id"][0] == "" {
			t.Errorf("send params: %v", p)
		}
		if err := a.React(ctx, "C1", "1.0", ":eyes:", true); err != nil || f.last("reactions.add")["name"][0] != "eyes" {
			t.Errorf("react add: %v", err)
		}
		if err := a.React(ctx, "C1", "1.0", "eyes", false); err != nil {
			t.Errorf("react remove should swallow no_reaction: %v", err)
		}
		if err := a.Pin(ctx, "C1", "1.0"); err != nil || f.last("pins.add")["timestamp"][0] != "1.0" {
			t.Errorf("pin: %v", err)
		}
		if err := a.Unpin(ctx, "C1", "1.0"); err != nil {
			t.Errorf("unpin should swallow no_pin: %v", err)
		}
		if err := a.Save(ctx, "C1", "1.0", 0); err != nil || f.last("saved.add")["item_id"][0] != "C1" {
			t.Errorf("save: %v", err)
		}
		if err := a.Unsave(ctx, "C1", "1.0"); err != nil {
			t.Errorf("unsave: %v", err)
		}
		if err := a.Edit(ctx, "C1", "1.0", "new", nil); err != nil {
			t.Errorf("edit: %v", err)
		}
		if err := a.Delete(ctx, "C1", "1.0"); err != nil {
			t.Errorf("delete: %v", err)
		}
		if _, err := a.Send(ctx, SendOpts{}); err == nil {
			t.Error("send without channel should fail")
		}
		if err := a.SetPresence(ctx, "busy"); err == nil {
			t.Error("bad presence accepted")
		}
	})

	t.Run("FetchMemoryCache", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			if r.Header.Get("Cookie") != "d=xoxd-test" {
				http.Error(w, "no cookie", 403)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte("PNGDATA" + r.URL.Path))
		}))
		defer srv.Close()
		// The fake server is the client's API origin, the only non-slack.com
		// host Download will send the cookie to.
		a := New(slack.New(slack.Creds{Cookie: "xoxd-test", UserID: "USELF", TeamURL: srv.URL + "/"}), store.New(""))
		ctx := context.Background()
		for i := 0; i < 3; i++ {
			b, mime, err := a.Fetch(ctx, srv.URL+"/a.png")
			if err != nil || string(b) != "PNGDATA/a.png" || mime != "image/png" {
				t.Fatalf("fetch: %q %q %v", b, mime, err)
			}
		}
		if hits.Load() != 1 {
			t.Errorf("cache miss: %d server hits", hits.Load())
		}
		if _, _, err := a.Fetch(ctx, "https://evil.example/x.png"); err == nil {
			t.Error("foreign host fetched")
		}

		c := newFileCache(10)
		c.put("a", fileEntry{data: []byte("12345")})
		c.put("b", fileEntry{data: []byte("12345")})
		c.get("a")
		c.put("c", fileEntry{data: []byte("12345")}) // evicts b (least recent)
		if _, ok := c.get("b"); ok {
			t.Error("LRU kept the least recently used entry")
		}
		if _, ok := c.get("a"); !ok {
			t.Error("LRU evicted a recently used entry")
		}
		c.put("huge", fileEntry{data: make([]byte, 11)})
		if _, ok := c.get("huge"); ok {
			t.Error("oversized entry cached")
		}
	})

	t.Run("MentionsAndHelpers", func(t *testing.T) {
		for text, want := range map[string]bool{"hi <@USELF>": true, "<!here>": true, "<!channel> x": true, "hi <@U2>": false, "USELF": false} {
			if mentionsSelf(&slack.Message{Text: text}, "USELF") != want {
				t.Errorf("mentionsSelf(%q)", text)
			}
		}
		m := &slack.Message{}
		store.ApplyReaction(m, "x", "U1", true)
		store.ApplyReaction(m, "x", "U1", true)
		store.ApplyReaction(m, "x", "U1", false)
		if len(m.Reactions) != 0 {
			t.Errorf("reactions: %+v", m.Reactions)
		}
		if !needsFileInfo(&slack.Message{Files: []slack.File{{ID: "F1", FileAccess: "check_file_info"}}}) || needsFileInfo(&slack.Message{Files: []slack.File{{ID: "F1", Mode: "tombstone"}}}) {
			t.Error("needsFileInfo")
		}
		a, _ := testApp(t)
		ids := strings.Join(a.presenceIDs([]string{"U9", "B1", "U9"}), ",")
		if !strings.Contains(ids, "USELF") || !strings.Contains(ids, "U1") || strings.Count(ids, "U9") != 1 || strings.Contains(ids, "B1") {
			t.Errorf("presenceIDs = %s", ids)
		}
	})

	// Message content can point a file's url_private, thumbs or an image at any
	// host (remote files, unfurls, bot icons). Fetch only sends the cookie to
	// slack.com, fetches Slack's CDNs without it, and refuses everything else
	// before making a request.
	t.Run("FetchRefusesNonSlack", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
		defer srv.Close()
		a := New(slack.New(slack.Creds{Cookie: "xoxd-test", UserID: "USELF"}), store.New(""))
		ctx := context.Background()
		for _, u := range []string{
			srv.URL + "/remote-file.pdf", // a files.remote.add external_url
			"http://files.slack.com/files-pri/T1-F1/x.png",
			"https://files.slack.com.evil.io/files-pri/x.png",
			"https://evil.example/slack.com/files-pri/x.png",
			"https://files.slack.com@evil.example/x.png",
			"https://files.slack.com:8443/x.png",
			"file:///etc/passwd",
		} {
			if _, _, err := a.Fetch(ctx, u); err == nil || !strings.Contains(err.Error(), "refuses") {
				t.Errorf("Fetch(%q) = %v, want refused", u, err)
			}
		}
		if hits.Load() != 0 {
			t.Fatalf("refused URLs still made %d requests", hits.Load())
		}
	})

	t.Run("MissingNamesAreRecorded", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.TakeMissing() // drop anything recorded by setup
		// a user mention isn't asked for when its message is converted: the
		// view asks as it draws the mention (lazy_users.go, richview MemberRead)
		a.message("C1", &slack.Message{TS: "1.0", User: "U1", Text: "see <#C0A9ZZZZ> and <@U0NOPE> and <#C1>"})
		chans, users, _ := a.S.TakeMissing()
		if strings.Join(chans, ",") != "C0A9ZZZZ" || len(users) != 0 {
			t.Errorf("missing chans=%v users=%v, want the channel and no users", chans, users)
		}
		a.message("C1", &slack.Message{TS: "2.0", User: "U1", Text: "<#C0A9ZZZZ> again"})
		if c, _, _ := a.S.TakeMissing(); len(c) != 0 {
			t.Errorf("recorded twice: %v", c)
		}
	})

	t.Run("ResolveDMsAndBots", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"D9","is_im":true,"user":"U2"}}`
		f.reply["bots.info"] = `{"ok":true,"bots":[{"id":"B7","name":"deploy-bot","icons":{"image_72":"https://img.example/b72.png"}}]}`
		got := a.resolve(context.Background(), []string{"D9"}, nil, []string{"B7"})
		sort.Strings(got)
		if strings.Join(got, ",") != "B7,D9" {
			t.Fatalf("resolved %v", got)
		}
		if f.last("bots.info").Get("bots") != "B7" {
			t.Errorf("bots.info params: %v", f.last("bots.info"))
		}
		if n := a.S.ChannelName("D9"); n != "Bob B" {
			t.Errorf("closed DM name = %q", n)
		}
		c, ok := a.Conv("D9")
		if !ok || c.Kind != "im" || c.User != "U2" || c.Name != "Bob B" {
			t.Errorf("Conv(D9) = %+v %v", c, ok)
		}
		if snap := (func() Snapshot { close(a.ready); return a.Snapshot() })(); len(snap.Convs) != 2 {
			t.Errorf("closed DM leaked into the sidebar: %d convs", len(snap.Convs))
		}
		v := a.message("C1", &slack.Message{TS: "3.0", BotID: "B7", Subtype: "bot_message", Text: "x"})
		if v.Avatar != "https://img.example/b72.png" || v.Name != "deploy-bot" {
			t.Errorf("bot without profile: avatar=%q name=%q", v.Avatar, v.Name)
		}
		a.message("C1", &slack.Message{TS: "4.0", BotID: "B8", Subtype: "bot_message"})
		if _, _, bots := a.S.TakeMissing(); strings.Join(bots, ",") != "B8" {
			t.Errorf("unknown bot not recorded: %v", bots)
		}
	})

	t.Run("HistoryResolvesClosedDM", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"D9","is_im":true,"user":"U2"}}`
		f.reply["conversations.history"] = `{"ok":true,"messages":[{"ts":"5.000001","user":"U2","text":"hey"}],"has_more":false}`
		p, err := a.History(context.Background(), "D9", "")
		if err != nil || p.Conv == nil || p.Conv.Name != "Bob B" || p.Conv.Kind != "im" || len(p.Messages) != 1 {
			t.Fatalf("closed DM history: %+v %v", p, err)
		}
	})

	t.Run("EmptyAppDMsHiddenAndSorted", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.PutUsers([]slack.User{{ID: "USLACKBOT", Name: "slackbot"}, {ID: "UZ", Name: "zeta", IsBot: true}, {ID: "UA", Name: "Alpha", IsBot: true}})
		a.S.PutConv(slack.Conversation{ID: "D5", IsIM: true, User: "USLACKBOT"})
		a.S.PutConv(slack.Conversation{ID: "D6", IsIM: true, User: "UZ"})
		a.S.PutConv(slack.Conversation{ID: "D7", IsIM: true, User: "UA"})
		a.S.PutConv(slack.Conversation{ID: "D2", IsIM: true, User: "UB"})
		a.S.SetCounts(&slack.Counts{IMs: []slack.CountEntry{{ID: "D5", Latest: "0000000000.000000"}, {ID: "D6", Latest: "9.0"}, {ID: "D7", Latest: "8.0"}}})
		close(a.ready)
		for _, s := range a.Snapshot().Sections {
			if s.Type == "apps" {
				if got := strings.Join(s.Channels, ","); got != "D7,D2,D6" { // Alpha, bot, zeta; empty Slackbot DM hidden
					t.Errorf("apps = %s", got)
				}
			}
		}
	})

	t.Run("MessageRawFieldsForPlugins", func(t *testing.T) {
		a, _ := testApp(t)
		var m slack.Message
		_ = json.Unmarshal([]byte(`{"ts":"1.0","bot_id":"B1","text":"x","metadata":{"event_type":"e"},
		"blocks":[{"type":"section","text":{"type":"mrkdwn","text":"hi"}}],"attachments":[{"fallback":"f","x":1}],
		"bot_profile":{"id":"B1","name":"relay","app_id":"A1","user_id":"U8","icons":{"image_48":"https://img.example/48.png"}}}`), &m)
		v := a.message("C1", &m)
		if string(v.Metadata) != `{"event_type":"e"}` || !strings.Contains(string(v.Blocks), `"section"`) || !strings.Contains(string(v.Attachments), `"x":1`) {
			t.Errorf("raw: meta=%s blocks=%s att=%s", v.Metadata, v.Blocks, v.Attachments)
		}
		if v.BotProfile == nil || v.BotProfile.UserID != "U8" || v.BotProfile.Icon != "https://img.example/48.png" {
			t.Errorf("bot profile: %+v", v.BotProfile)
		}
	})

	// Slackbot custom responses (subtype slackbot_response) are found in the
	// cached thread, for Slack's hasSlackbotCustomResponseInThread and the
	// message background's --labels--custom_response class. Synthetic data.
	t.Run("SlackbotCustomResponse", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.SetThread("C1", "10.000001", []slack.Message{
			{TS: "10.000001", ThreadTS: "10.000001", User: "U2", Text: "where is the synthetic wiki?"},
			{TS: "10.000002", ThreadTS: "10.000001", User: "USLACKBOT", Subtype: SubtypeSlackbotResponse, Text: "a synthetic custom response"},
		})
		a.S.SetThread("C1", "20.000001", []slack.Message{
			{TS: "20.000001", ThreadTS: "20.000001", User: "U2", Text: "hi"},
			{TS: "20.000002", ThreadTS: "20.000001", User: "USLACKBOT", Text: "a plain Slackbot reply"},
		})
		for _, c := range []struct {
			ch, ts, user string
			want         bool
		}{
			{"C1", "10.000001", "USLACKBOT", true},
			{"C1", "10.000001", "", true},
			{"C1", "10.000001", "U2", false},
			{"C1", "20.000001", "USLACKBOT", false},
			{"C1", "30.000001", "USLACKBOT", false}, // not cached
			{"C2", "10.000001", "USLACKBOT", false},
			{"C1", "", "USLACKBOT", false},
		} {
			if got := a.SlackbotCustomResponseInThread(c.ch, c.ts, c.user); got != c.want {
				t.Errorf("SlackbotCustomResponseInThread(%s, %s, %s) = %v, want %v", c.ch, c.ts, c.user, got, c.want)
			}
		}
		m := a.message("C1", &slack.Message{TS: "10.000002", User: "USLACKBOT", Subtype: SubtypeSlackbotResponse})
		if !m.SlackbotCustomResponse() {
			t.Error("a slackbot_response message isn't a custom response")
		}
		if m2 := a.message("C1", &slack.Message{TS: "20.000002", User: "USLACKBOT"}); m2.SlackbotCustomResponse() {
			t.Error("a plain Slackbot message is a custom response")
		}
	})

	// One users/info request at a time for a member, as Slack's one members
	// UnknownFetchManager per team: a lookup that misses a member Boot's
	// EnsureUsers has out waits for that answer and names the member from
	// it, and EnsureUsers for a member the fetcher has out waits for the
	// fetcher's answer. During boot both asked for the DM rows' people.
	t.Run("UsersAskedOnceAtATime", func(t *testing.T) {
		a, _ := testApp(t)
		gate := make(chan struct{}, 4)
		requests := gatedUsersEdge(t, a, gate)
		t.Cleanup(func() { close(gate) }) // before the server's Close: nothing stays held
		evs, stop := a.Subscribe()
		defer stop()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go a.memberLoop(ctx)

		// EnsureUsers has UK1 out: the fetcher waits for it
		ensured := make(chan struct{})
		go func() {
			a.EnsureUsers(ctx, []string{"UK0000001"})
			close(ensured)
		}()
		waitFor(t, "EnsureUsers' request", 3*time.Second, func() bool { return len(requests()) == 1 })
		if _, ok := a.User("UK0000001"); ok {
			t.Fatal("found before its answer")
		}
		time.Sleep(memberDebounce + 100*time.Millisecond) // the fetcher's tick, and then some
		if got := requests(); len(got) != 1 {
			t.Fatalf("users/info asked again for a member EnsureUsers has out: %v", got)
		}
		gate <- struct{}{}
		ev := next(t, evs, "names")
		if !slices.Contains(ev.Users, "UK0000001") {
			t.Fatalf("the lookup's names %v don't name the member EnsureUsers got", ev.Users)
		}
		select {
		case <-ensured:
		case <-time.After(3 * time.Second):
			t.Fatal("EnsureUsers didn't return")
		}

		// the fetcher has UK2 out: EnsureUsers waits for its answer
		a.User("UK0000002")
		waitFor(t, "the fetcher's request", 3*time.Second, func() bool { return len(requests()) == 2 })
		ensured = make(chan struct{})
		go func() {
			a.EnsureUsers(ctx, []string{"UK0000002"})
			close(ensured)
		}()
		select {
		case <-ensured:
			t.Fatal("EnsureUsers returned before the answer it needs")
		case <-time.After(300 * time.Millisecond):
		}
		if got := requests(); len(got) != 2 || strings.Join(got[1], ",") != "UK0000002" {
			t.Fatalf("users/info asked again for a member the fetcher has out: %v", got)
		}
		gate <- struct{}{}
		select {
		case <-ensured:
		case <-time.After(3 * time.Second):
			t.Fatal("EnsureUsers didn't return once the fetcher's answer was in")
		}
		if _, ok := a.S.RawUser("UK0000002"); !ok {
			t.Fatal("EnsureUsers returned without the member")
		}
		if got := requests(); len(got) != 2 {
			t.Fatalf("requests %v", got)
		}
	})

	// A call nothing answers is connection trouble at once while no socket is
	// up, not only after three failed connects spanning 30 s; an answer, an
	// error included, ends it.
	t.Run("UnansweredCallIsConnectionTrouble", func(t *testing.T) {
		fs := bootFS(t)
		a := bootApp(t, fs)
		a.SetRealtime(true) // no socket until a boot
		if a.ConnectionTrouble() {
			t.Fatal("trouble before any call")
		}
		fs.SetFault("team.info", fakeslack.Fault{HangUp: true})
		if err := a.C.Call(bgCtx(), "team.info", nil, nil); err == nil {
			t.Fatal("the call was answered")
		}
		if !a.ConnectionTrouble() {
			t.Error("an unanswered call is no trouble")
		}
		fs.SetFault("team.info", fakeslack.Fault{Error: "fatal_error"})
		_ = a.C.Call(slack.NoBackoff(bgCtx()), "team.info", nil, nil)
		if a.ConnectionTrouble() {
			t.Error("an answered call left the trouble")
		}
	})

	// A view reading a member core doesn't hold gets getMemberById's unknown
	// stub while users/info runs (MemberUnknown: views draw BaseMissingMember,
	// never the id); once it answers, the member, or for an id it didn't
	// return a non-existent member, and "names" names both so the views draw
	// them again. Synthetic ids (usersEdge returns only "UK…").
	t.Run("MemberStateOf", func(t *testing.T) {
		a, _ := testApp(t)
		e := &usersEdge{}
		e.serve(t, a)
		evs, stop := a.Subscribe()
		defer stop()
		const known, nobody = "UK0STATE01", "UNOSTATE01"
		for range 3 {
			for _, id := range []string{known, nobody} {
				if st := a.MemberStateOf(id); st != MemberUnknown {
					t.Fatalf("%s before users/info: state %v, want the unknown stub", id, st)
				}
				if st := a.MissingMember(id); st != MemberUnknown {
					t.Fatalf("%s before users/info: MissingMember %v", id, st)
				}
			}
		}
		if st := a.MemberStateOf("USELF"); st != MemberKnown {
			t.Errorf("the viewer: state %v, want known", st)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go a.memberLoop(ctx) // the misses above are asked for in one request
		ev := next(t, evs, "names")
		if !slices.Contains(ev.Users, known) || !slices.Contains(ev.Users, nobody) {
			t.Errorf("names %v, want both", ev.Users)
		}
		if got := e.requests(); len(got) != 1 {
			t.Errorf("users/info requests %v, want one for both", got)
		}
		if st := a.MemberStateOf(known); st != MemberKnown {
			t.Errorf("%s after users/info: %v, want known", known, st)
		}
		if st := a.MemberStateOf(nobody); st != MemberNonExistent {
			t.Errorf("%s after users/info: %v, want non-existent", nobody, st)
		}
		if st := a.MissingMember(nobody); st != MemberNonExistent {
			t.Errorf("MissingMember(%s) = %v, want non-existent", nobody, st)
		}
		time.Sleep(300 * time.Millisecond)
		if got := e.requests(); len(got) != 1 {
			t.Errorf("read again after the answer: %d requests", len(got))
		}
	})

	// looksLikeMemberId (5oKS): which ids getMemberById fetches, and which
	// MemberSlug draws as "@id" once they're non-existent.
	t.Run("LooksLikeMemberID", func(t *testing.T) {
		for id, want := range map[string]bool{
			"U0CFFEW8VMK": true, "W012ABCDEF": true, "@U0CFFEW8VMK": true, "U01234567": true,
			"USLACKBOT": true, "USEARCH": true, "UCHANNELEXPERT": true, "USLACK": true, "UTBD": true,
			"U0123456": false, "U1": false, "UBOB": false, "B0123ABCDE": false, "C0123ABCDE": false,
			"u0cffew8vmk": false, "U0123abcd9": false, "": false, "@": false,
		} {
			if got := LooksLikeMemberID(id); got != want {
				t.Errorf("LooksLikeMemberID(%q) = %v, want %v", id, got, want)
			}
		}
	})

	// A conversation the store holds named by its own id (a stub whose
	// payload had no name; the id is also what store.ChannelName answers for
	// a channel it can't name) isn't named: ResolveConv looks it up again,
	// and the member set keeps the name conversations.info has. A named one
	// is answered from the store.
	t.Run("ResolveConvRenamesIDStub", func(t *testing.T) {
		sz := fakeslack.Small
		sz.ThreadHeader = true
		fs, err := fakeslack.Start(sz)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fs.Close() })
		a := New(slack.New(fs.Creds()), store.New(""))
		t.Cleanup(a.Shutdown)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		id := fakeslack.ThreadPrivateID // th-secret-plans
		a.S.PutConv(slack.Conversation{ID: id, Name: id, IsGroup: true, IsPrivate: true, IsMember: true})
		if c, _ := a.Conv(id); named(c) {
			t.Fatalf("a conversation named by its id counts as named: %+v", c)
		}
		c, ok := a.ResolveConv(ctx, id)
		if !ok || c.Name != "th-secret-plans" || c.Kind != "private" || !c.Member {
			t.Fatalf("ResolveConv(%s) = %+v %v, want the private channel th-secret-plans", id, c, ok)
		}
		if _, member := a.S.Conv(id); !member {
			t.Error("the lookup moved the channel out of the viewer's conversations")
		}
		if n := a.S.ChannelName(id); n != "th-secret-plans" {
			t.Errorf("ChannelName(%s) = %q after the lookup, want th-secret-plans", id, n)
		}

		// named already: no second lookup changes it
		a.S.PutConv(slack.Conversation{ID: id, Name: "kept-name", IsGroup: true, IsPrivate: true, IsMember: true})
		if c, ok := a.ResolveConv(ctx, id); !ok || c.Name != "kept-name" {
			t.Errorf("a named conversation: %+v %v, want the stored name", c, ok)
		}
	})
}

// The members pass emits members_evicted with what went; the viewer stays.
func TestMembersPassEvent(t *testing.T) {
	a, _ := testApp(t)
	var us []slack.User
	for i := range 800 {
		us = append(us, slack.User{ID: fmt.Sprintf("UM%07d", i)})
	}
	a.S.PutUsers(us)
	evs, stop := a.Subscribe()
	defer stop()
	gone := a.EvictMembers()
	if len(gone) != 804-500 {
		t.Fatalf("evicted %d, want %d", len(gone), 804-500)
	}
	ev := next(t, evs, "members_evicted")
	if len(ev.Users) != len(gone) {
		t.Errorf("event names %d", len(ev.Users))
	}
	if _, ok := a.S.RawUser("USELF"); !ok {
		t.Error("the viewer was evicted")
	}
}
