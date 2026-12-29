package views

import (
	"context"
	"encoding/json"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Channel details against a synthetic API (httptest; nothing talks to
// Slack): the Settings sections Slack's AdminChannelModal shows and the
// writes behind them, maybeLeaveChannel's last-member archive, the DM add
// people modal (conversations.createChild), VIP / Hide, and the Members
// tab's presence set.

// cdTestCall is one API call the synthetic server saw.
type cdTestCall struct {
	method string
	form   url.Values
	edge   map[string]any
}

type cdTestServer struct {
	mu      sync.Mutex
	calls   []cdTestCall
	people  int    // users/counts people
	allowed string // permissions.info allowed (JSON list)
	props   string // conversations.info properties (JSON)
	org     string // enterprise.prefs.get org_prefs (JSON)
	canSet  string // conversations.canSetProperties props (JSON list; "" the default)
	// replies answer these methods as written, before the cases below
	replies map[string]string
	// self is JSON fields added to the viewer's edge users/list record
	// (`"is_owner":true`), which the members read puts in the store
	self string
	// recorded, when set, runs after newW14Env's extra answered a call
	// and it was recorded
	recorded func(cdTestCall)
}

func (s *cdTestServer) seen(method string) []cdTestCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []cdTestCall
	for _, c := range s.calls {
		if c.method == method {
			out = append(out, c)
		}
	}
	return out
}

func (s *cdTestServer) handler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	path := strings.TrimPrefix(r.URL.Path, "/api/")
	call := cdTestCall{method: path}
	if rest, ok := strings.CutPrefix(r.URL.Path, "/edge/"); ok {
		_, p, _ := strings.Cut(rest, "/")
		call.method = "edge/" + p
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &call.edge)
	} else {
		_ = r.ParseForm()
		call.form = r.Form
	}
	s.mu.Lock()
	s.calls = append(s.calls, call)
	people, allowed, props, org, canSet := s.people, s.allowed, s.props, s.org, s.canSet
	reply, overridden := s.replies[call.method]
	self := s.self
	s.mu.Unlock()
	if self != "" {
		self = "," + self
	}
	if overridden {
		_, _ = w.Write([]byte(reply))
		return
	}
	if org == "" {
		org = "{}"
	}
	if allowed == "" {
		allowed = "[]"
	}
	if props == "" {
		props = "{}"
	}
	write := func(v string) { _, _ = w.Write([]byte(v)) }
	switch call.method {
	case "conversations.info":
		switch call.form.Get("channel") {
		case "C1":
			write(`{"ok":true,"channel":{"id":"C1","name":"general-ish","is_channel":true,"is_member":true,"num_members":3,"properties":` + props + `}}`)
		case "C9":
			write(`{"ok":true,"channel":{"id":"C9","name":"secret","is_channel":true,"is_private":true,"is_member":true,"num_members":1}}`)
		case "C8": // archived (details_managing_test.go)
			write(`{"ok":true,"channel":{"id":"C8","name":"old-project","is_channel":true,"is_member":true,"is_archived":true,"num_members":2}}`)
		case "C7": // shared with another org, hosted here (details_managing_test.go)
			write(`{"ok":true,"channel":{"id":"C7","name":"partners","is_channel":true,"is_member":true,"is_ext_shared":true,"num_members":2}}`)
		case "D1":
			write(`{"ok":true,"channel":{"id":"D1","is_im":true,"user":"U1"}}`)
		case "D2": // a DM the store doesn't hold (details_retention_test.go)
			write(`{"ok":true,"channel":{"id":"D2","is_im":true,"user":"U2"}}`)
		case "G8": // an archived group DM (details_retention_test.go)
			write(`{"ok":true,"channel":{"id":"G8","name":"mpdm-self--alice--bob-2","is_mpim":true,"is_member":true,"is_archived":true,"members":["USELF","U1","U2"]}}`)
		case "G9":
			write(`{"ok":true,"channel":{"id":"G9","name":"mpdm-self--alice--bob-1","is_mpim":true,"is_member":true,"members":["USELF","U1","U2"]}}`)
		default:
			write(`{"ok":false,"error":"channel_not_found"}`)
		}
	case "edge/users/counts":
		b, _ := json.Marshal(map[string]any{"ok": true, "counts": map[string]int{"people": people, "everyone": people}})
		_, _ = w.Write(b)
	case "edge/users/list":
		write(`{"ok":true,"results":[{"id":"USELF","name":"self","real_name":"Test Self","profile":{"email":"self@example.test"}` + self + `},` +
			`{"id":"U2","name":"bob","real_name":"Bob Example","profile":{"email":"bob@example.test"}}],"next_marker":""}`)
	case "permissions.info":
		write(`{"ok":true,"allowed":` + allowed + `}`)
	case "conversations.permissions.accountTypes.list":
		write(`{"ok":true,"account_types":[{"account_type":"FULL_MEMBER","permissions":[` +
			`{"permission":"ARCHIVE_CHANNEL","is_configurable":true,"is_allowed":true,"localized_permission_display_name":"Archive the channel"},` +
			`{"permission":"INVITE_TO_CHANNEL","is_configurable":false,"is_allowed":false,"localized_permission_display_name":"Add people"}]},` +
			`{"account_type":"MULTI_CHANNEL_GUEST","permissions":[]}]}`)
	case "conversations.canSetProperties":
		if canSet != "" {
			write(`{"ok":true,"props":` + canSet + `}`)
			break
		}
		write(`{"ok":true,"props":[{"prop":"restrict_guests","can_set":false,"reason":"scg_present"},{"prop":"restrict_message_and_file_sharing","can_set":false,"reason":"disallowed_action"}]}`)
	case "enterprise.prefs.get":
		write(`{"ok":true,"org_prefs":` + org + `,"locked_prefs":{},"unlocked_prefs":{}}`)
	case "conversations.createChild":
		write(`{"ok":true,"channel":{"id":"G9","is_mpim":true,"members":["USELF","U1","U2"]}}`)
	default:
		write(`{"ok":true}`)
	}
}

type cdTestHost struct {
	app  *core.App
	th   *theme.Theme
	mu   sync.Mutex
	nav  []string
	tsts []string
}

func (h *cdTestHost) Core() *core.App                           { return h.app }
func (h *cdTestHost) Theme() *theme.Theme                       { return h.th }
func (h *cdTestHost) Images() *imgcache.Cache                   { return nil }
func (h *cdTestHost) Invalidate()                               {}
func (h *cdTestHost) OpenThread(string, string)                 {}
func (h *cdTestHost) CloseSecondary()                           {}
func (h *cdTestHost) OpenProfile(image.Point, string)           {}
func (h *cdTestHost) OpenMessageMenu(image.Point, core.Message) {}
func (h *cdTestHost) OpenLightbox(richtext.Image, core.Message) {}
func (h *cdTestHost) Navigate(r string) {
	h.mu.Lock()
	h.nav = append(h.nav, r)
	h.mu.Unlock()
}
func (h *cdTestHost) Toast(s string) {
	h.mu.Lock()
	h.tsts = append(h.tsts, s)
	h.mu.Unlock()
}

// cdTestEnv is one dialog laid out at 1440×900 frame after frame.
type cdTestEnv struct {
	t   *testing.T
	srv *cdTestServer
	h   *cdTestHost
	d   *ChannelDetails
	r   input.Router
	ops op.Ops
}

func newCDTestEnv(t *testing.T, srv *cdTestServer, ch string) *cdTestEnv {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(srv.handler))
	t.Cleanup(ts.Close)
	c := slack.New(slack.Creds{Token: "xoxc-test", Cookie: "xoxd-test", UserID: "USELF", Team: "T1", EnterpriseID: "E1",
		TeamURL: ts.URL + "/", EnterpriseURL: ts.URL + "/"})
	c.EdgeURL = ts.URL + "/edge/"
	s := store.New("")
	s.Lock()
	s.TeamID, s.TeamName = "T1", "Synthetic Club"
	s.Unlock()
	s.PutUsers([]slack.User{
		{ID: "USELF", Name: "self", RealName: "Test Self"},
		{ID: "U1", Name: "alice", RealName: "Alice Example"},
		{ID: "U2", Name: "bob", RealName: "Bob Example"},
	})
	s.PutConv(slack.Conversation{ID: "C1", Name: "general-ish", IsChannel: true, IsMember: true, NumMembers: 3})
	s.PutConv(slack.Conversation{ID: "C9", Name: "secret", IsChannel: true, IsPrivate: true, IsMember: true, NumMembers: 1})
	s.PutConv(slack.Conversation{ID: "D1", IsIM: true, User: "U1", IsMember: true})
	app := core.New(c, s)
	if u, ok := s.User("USELF"); ok {
		app.S.Self = *u
	}
	app.ServeOffline()
	th := theme.New(false)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	h := &cdTestHost{app: app, th: th}
	e := &cdTestEnv{t: t, srv: srv, h: h}
	e.d = NewChannelDetails(h, ch)
	return e
}

func (e *cdTestEnv) frame() {
	e.ops.Reset()
	gtx := layout.Context{Ops: &e.ops, Source: e.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(1440, 900)), Now: time.Now()}
	e.d.Layout(gtx)
	e.r.Frame(&e.ops)
}

// until lays out frames until cond holds (10 s at most).
func (e *cdTestEnv) until(what string, cond func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		e.frame()
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (e *cdTestEnv) loaded() bool { _, ok, _ := e.d.info.get(); return ok }

// scrollTo brings a Settings section's field group into the list's view
// (each section is a 16px gap and its card).
func (e *cdTestEnv) scrollTo(sec string) {
	inf, _, _ := e.d.info.get()
	i := slices.Index(e.d.settingsSections(inf), sec)
	if i < 0 {
		e.t.Fatalf("no %s section", sec)
	}
	e.d.list(cdSettings).ScrollTo(2 * i)
	e.frame()
}

// Settings for a member of a public channel, with the experiments the test
// account had: Slack's section order, AI use and Guest access read from
// properties and canSetProperties, Member permissions from accountTypes.
func testDetailsSettingsSections(t *testing.T) {
	srv := &cdTestServer{people: 3, allowed: `["RENAME_CHANNEL","EDIT_CHANNEL_AI_EXCLUSIONS"]`, props: `{"exclude_from_slack_ai":true}`}
	e := newCDTestEnv(t, srv, "C1")
	for _, x := range []string{"ai_channel_exclusions", "enable_new_channel_settings", "move_channel_tabs_settings"} {
		e.h.app.SetExperimentGroup(x, "on")
	}
	e.until("info", e.loaded)
	e.d.ShowTab("Settings")
	if e.d.Tab() != "Settings" {
		t.Fatalf("no Settings tab for a channel member: %q", e.d.Tab())
	}
	e.until("settings reads", func() bool {
		_, p, _ := e.d.x.perms.get()
		_, a, _ := e.d.x.acct.get()
		_, g, _ := e.d.x.canProps.get()
		return p && a && g
	})
	inf, _, _ := e.d.info.get()
	want := []string{cdSecRename, cdSecPermissions, cdSecTabPermissions, cdSecChannelPerms, cdSecMemberSuggest, cdSecCopyMembers}
	if got := e.d.settingsSections(inf); !slices.Equal(got, want) {
		t.Errorf("sections %q, want %q", got, want)
	}
	if !inf.Props.ExcludeFromAI {
		t.Error("properties.exclude_from_slack_ai not read")
	}
	if st, ok := e.d.guestAccessState(); !ok || st.CanSet || st.Reason != "scg_present" {
		t.Errorf("guest access state %+v %v, want read-only (scg_present)", st, ok)
	}
	// the channel's permissions.info (the team's CREATE_PRIVATE_CHANNEL,
	// details_managing.go, is its own call)
	var chPerms []cdTestCall
	for _, c := range srv.seen("permissions.info") {
		if c.form.Has("channel_id") {
			chPerms = append(chPerms, c)
		}
	}
	if c := chPerms; len(c) == 0 || c[0].form.Get("channel_id") != "C1" || !strings.Contains(c[0].form.Get("permissions"), "EDIT_CHANNEL_AI_EXCLUSIONS") {
		t.Errorf("permissions.info form %v", c)
	}

	// AI use: "Allow" opens AiExclusionsModal; its button sets the property
	e.d.x.aiRow.Click()
	e.frame()
	if e.d.x.dlg.kind != cdDlgAIUse {
		t.Fatalf("AI use opened dialog %d", e.d.x.dlg.kind)
	}
	if got := strings.Join(cdAIUsers(), ", "); got != "Slackbot, Search AI answers, Canvas AI, Slack MCP Server" {
		t.Errorf("AI use bullets %q (the MCP server is everyone's since mcp_ai_channel_exclusions went)", got)
	}
	e.d.x.dlg.ok.Click()
	e.until("conversations.setProperties", func() bool { return len(srv.seen("conversations.setProperties")) > 0 })
	f := srv.seen("conversations.setProperties")[0].form
	if f.Get("channel_id") != "C1" || f.Get("props") != `{"exclude_from_slack_ai":false}` {
		t.Errorf("setProperties form %v", f)
	}

	// Channel member suggestions: unchecking puts the channel in the pref
	e.scrollTo(cdSecMemberSuggest)
	e.d.x.suggest.Click()
	e.until("users.prefs.set", func() bool { return len(srv.seen("users.prefs.set")) > 0 })
	pf := srv.seen("users.prefs.set")[0].form
	if pf.Get("name") != cdMemberSuggestPref || pf.Get("value") != `{"C1":true}` {
		t.Errorf("member suggestions pref form %v", pf)
	}
}

// Member permissions: the allowed ones listed; Edit (for whoever may manage
// channel permissions) saves only what changed.
func testDetailsMemberPermissionsSave(t *testing.T) {
	srv := &cdTestServer{people: 3, allowed: `["MANAGE_CHANNEL_PERMISSIONS"]`}
	e := newCDTestEnv(t, srv, "C1")
	e.until("info", e.loaded)
	e.d.ShowTab("Settings")
	e.until("account types", func() bool { _, ok, _ := e.d.x.acct.get(); _, p, _ := e.d.x.perms.get(); return ok && p })
	e.scrollTo(cdSecChannelPerms)
	e.d.x.memPermRow.Click()
	e.frame()
	if e.d.x.dlg.kind != cdDlgPerms || e.d.x.dlg.acct != core.AccountFullMember {
		t.Fatalf("Member permissions opened %d %q", e.d.x.dlg.kind, e.d.x.dlg.acct)
	}
	dirClick(e.d.x.dlg.checks, "ARCHIVE_CHANNEL").Click()
	e.frame()
	e.d.x.dlg.ok.Click()
	e.until("accountTypes.set", func() bool { return len(srv.seen("conversations.permissions.accountTypes.set")) > 0 })
	f := srv.seen("conversations.permissions.accountTypes.set")[0].form
	if f.Get("account_type") != core.AccountFullMember || f.Get("permissions") != `[{"permission":"ARCHIVE_CHANNEL","is_allowed":false}]` {
		t.Errorf("accountTypes.set form %v", f)
	}
}

// 1:1 DMs have no Settings sections, so no Settings tab (isSettingsVisible).
func testDetailsDMHasNoSettings(t *testing.T) {
	e := newCDTestEnv(t, &cdTestServer{}, "D1")
	if slices.Contains(e.d.tabKinds, cdSettings) {
		t.Errorf("a DM shows Settings: %v", e.d.tabKinds)
	}
}

// maybeLeaveChannel: the last member of a private channel gets "Leave and
// archive"; its button archives the channel.
func testDetailsLastMemberLeaveArchives(t *testing.T) {
	srv := &cdTestServer{people: 1}
	e := newCDTestEnv(t, srv, "C9")
	e.until("info", e.loaded)
	e.d.leaveRow.Click()
	e.until("archive dialog", func() bool { return e.d.x.dlg.kind == cdDlgLeaveArchive })
	if n := len(srv.seen("edge/users/counts")); n == 0 {
		t.Error("no fresh member count before deciding")
	}
	e.d.x.dlg.ok.Click()
	e.until("conversations.archive", func() bool { return len(srv.seen("conversations.archive")) > 0 })
	if len(srv.seen("conversations.leave")) != 0 {
		t.Error("the last member's leave also called conversations.leave")
	}
	e.until("closed", func() bool { return e.d.closed })
}

// Another member left in a private channel: LeaveChannel's confirmation.
func testDetailsPrivateLeaveConfirms(t *testing.T) {
	srv := &cdTestServer{people: 4}
	e := newCDTestEnv(t, srv, "C9")
	e.until("info", e.loaded)
	e.d.leaveRow.Click()
	e.until("leave dialog", func() bool { return e.d.x.dlg.kind == cdDlgLeave })
	e.d.x.dlg.ok.Click()
	e.until("conversations.leave", func() bool { return len(srv.seen("conversations.leave")) > 0 })
}

// "Add people to this conversation" in a DM: MpdmAddPeopleModal picks
// people, then history (From today by default); Done is
// conversations.createChild and opens the new group DM.
func testDetailsDMAddPeopleCreatesChild(t *testing.T) {
	srv := &cdTestServer{}
	e := newCDTestEnv(t, srv, "D1")
	e.until("info", e.loaded)
	e.d.addPeople.Click()
	e.frame()
	if e.d.x.dlg.kind != cdDlgAddPeople || e.d.x.dlg.add == nil {
		t.Fatalf("Add people opened %d", e.d.x.dlg.kind)
	}
	a := e.d.x.dlg.add
	if !a.members["U1"] || !a.members["USELF"] || a.addRoom() != cdMaxGroupDM-2 {
		t.Errorf("members %v, room %d", a.members, a.addRoom())
	}
	a.picked = append(a.picked, core.User{ID: "U2", Name: "bob", RealName: "Bob Example"})
	e.d.x.dlg.ok.Click() // Next
	e.frame()
	if a.step != 1 || a.hist != cdHistToday {
		t.Fatalf("step %d hist %d, want the history step on From today", a.step, a.hist)
	}
	now := time.Now()
	y, m, dd := now.Date()
	day := time.Date(y, m, dd, 0, 0, 0, 0, now.Location()).Unix()
	e.d.x.dlg.ok.Click() // Done
	e.until("conversations.createChild", func() bool { return len(srv.seen("conversations.createChild")) > 0 })
	f := srv.seen("conversations.createChild")[0].form
	if f.Get("channel") != "D1" || f.Get("user_ids") != "U2" || f.Get("migrate_history_start_ts") != cdUnixDay(day) {
		t.Errorf("createChild form %v (day %d)", f, day)
	}
	e.until("navigated", func() bool {
		e.h.mu.Lock()
		defer e.h.mu.Unlock()
		return slices.Contains(e.h.nav, "c/G9")
	})
	for _, s := range e.h.tsts {
		if strings.Contains(s, "supported") {
			t.Errorf("toast %q", s)
		}
	}
}

// The 1:1 header's VIP is users.priority.add; Hide asks first, then closes
// the DM and saves hidden_users.
func testDetailsDMVIPAndHide(t *testing.T) {
	srv := &cdTestServer{}
	e := newCDTestEnv(t, srv, "D1")
	e.until("info", e.loaded)
	e.d.vip.Click()
	e.until("users.priority.add", func() bool { return len(srv.seen("users.priority.add")) > 0 })
	if u := srv.seen("users.priority.add")[0].form.Get("user"); u != "U1" {
		t.Errorf("VIP for %q", u)
	}
	e.d.hide.Click()
	e.frame()
	if e.d.x.dlg.kind != cdDlgHide || e.d.x.dlg.userID != "U1" {
		t.Fatalf("Hide opened %d for %q", e.d.x.dlg.kind, e.d.x.dlg.userID)
	}
	e.d.x.dlg.ok.Click()
	e.until("hidden_users", func() bool {
		for _, c := range srv.seen("users.prefs.set") {
			if c.form.Get("name") == "hidden_users" && c.form.Get("value") == "U1" {
				return true
			}
		}
		return false
	})
	if len(srv.seen("conversations.close")) == 0 {
		t.Error("Hide didn't close the DM (hideUserById)")
	}
}

// The Members tab keeps the loaded members for the presence watcher.
func testDetailsMembersPresenceSet(t *testing.T) {
	e := newCDTestEnv(t, &cdTestServer{people: 2}, "C1")
	e.until("info", e.loaded)
	e.d.ShowTab("Members")
	e.until("members", func() bool { ids := e.d.presIDs.Load(); return ids != nil && (*ids)["U2"] })
}

func TestDetailsDM(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"HasNoSettings", testDetailsDMHasNoSettings},
		{"AddPeopleCreatesChild", testDetailsDMAddPeopleCreatesChild},
		{"VIPAndHide", testDetailsDMVIPAndHide},
		{"AddPeopleHistoryFromToday", testDetailsDMAddPeopleHistoryFromToday},
	} {
		t.Run(c.name, c.run)
	}
}

func TestDetailsSettings(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"Sections", testDetailsSettingsSections},
		{"SharingField", testDetailsSharingField},
		{"TabPermissionsPlacement", testDetailsTabPermissionsPlacement},
		{"MemberPermissionsSave", testDetailsMemberPermissionsSave},
		{"PostingPermissionsSave", testDetailsPostingPermissionsSave},
		{"PostingPermissionsHiddenAndRefused", testDetailsPostingPermissionsHiddenAndRefused},
		{"AddAppOpensBrowser", testDetailsAddAppOpensBrowser},
		{"SendEmailsUpgrade", testDetailsSendEmailsUpgrade},
		{"MembersPresenceSet", testDetailsMembersPresenceSet},
		{"HideHelpLink", testDetailsHideHelpLink},
	} {
		t.Run(c.name, c.run)
	}
}

// Settings' managing-this-channel row (details_convert_public.go) with
// fe_private_to_public_slack_connect_and_visual_updates on and off, for a
// member who may and may not convert the private channel, and the modal's
// conversations.convertToPublic.

func testDetailsConvertToPublic(t *testing.T) {
	for _, tc := range []struct {
		name               string
		visual, allowed    bool
		show, disabled     bool
		wantDisabledReason bool
	}{
		{"on, can't", true, false, true, true, true},
		{"on, can", true, true, true, false, false},
		{"off, can't", false, false, false, false, false},
		{"off, can", false, true, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := &cdTestServer{people: 4, allowed: `[]`}
			if tc.allowed {
				srv.allowed = `["CONVERT_PRIVATE_TO_PUBLIC"]`
			}
			e := newCDTestEnv(t, srv, "C9")
			g := "off"
			if tc.visual {
				g = "on"
			}
			e.h.app.SetExperimentGroup("fe_private_to_public_slack_connect_and_visual_updates", g)
			e.until("info", e.loaded)
			e.d.ShowTab("Settings")
			e.until("permissions", func() bool { _, ok, _ := e.d.x.perms.get(); return ok })
			e.frame()
			inf, _, _ := e.d.info.get()
			o := e.d.toPublicOpt(inf)
			secs := e.d.settingsSections(inf)
			if o.show != tc.show || o.disabled != tc.disabled || (o.text != "") != tc.wantDisabledReason {
				t.Fatalf("row %+v", o)
			}
			if got := slices.Contains(secs, cdSecManaging); got != tc.show || tc.show && secs[len(secs)-1] != cdSecManaging {
				t.Errorf("sections %q", secs)
			}
			if tc.wantDisabledReason && o.text != "You don’t have permission to change this channel to public" {
				t.Errorf("disabled text %q", o.text)
			}
			if !tc.show {
				return
			}
			e.scrollTo(cdSecManaging)
			e.d.Press("to-public")
			e.frame()
			if tc.disabled {
				if e.d.Dialog() != "" {
					t.Errorf("the disabled row opened %q", e.d.Dialog())
				}
				return
			}
			if e.d.Dialog() != "to-public" {
				t.Fatalf("the row opened %q", e.d.Dialog())
			}
			e.d.Press("ok") // Change to Public
			e.until("conversations.convertToPublic", func() bool { return len(srv.seen("conversations.convertToPublic")) > 0 })
			if f := srv.seen("conversations.convertToPublic")[0].form; f.Get("channel") != "C9" || f.Has("reason") {
				t.Errorf("convertToPublic form %v", f)
			}
			e.until("the modal closes", func() bool { return e.d.Dialog() == "" })
		})
	}
}

// Settings' managing-this-channel rows (details_managing.go): which rows
// show for which permissions, each modal's call (conversations.
// convertToPrivate, conversations.archive, conversations.delete once its
// checkbox is ticked), the archived channel's Unarchive
// (conversations.unarchive, no modal), the shared channel's disabled
// delete row, and the archive modal's error texts.

func testDetailsManagingRows(t *testing.T) {
	all := `["ARCHIVE_CHANNEL","DELETE_CHANNEL","CONVERT_TO_PRIVATE"]`
	for _, tc := range []struct {
		name, ch, allowed string
		want              cdManageOpts
	}{
		{"public, all", "C1", all, cdManageOpts{toPrivate: true, archive: true, del: true}},
		{"public, none", "C1", `[]`, cdManageOpts{}},
		{"public, under prefs", "C1", `["CONVERT_TO_PRIVATE_UNDER_PREFS","CREATE_PRIVATE_CHANNEL"]`, cdManageOpts{toPrivate: true}},
		{"private, all", "C9", all, cdManageOpts{archive: true, del: true}},
		{"archived", "C8", `["UNARCHIVE_CHANNEL","ARCHIVE_CHANNEL","DELETE_CHANNEL","CONVERT_TO_PRIVATE"]`, cdManageOpts{unarchive: true, del: true}},
		{"shared", "C7", all, cdManageOpts{toPrivate: true, del: true, delDisabled: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := &cdTestServer{people: 4, allowed: tc.allowed}
			e := newCDTestEnv(t, srv, tc.ch)
			e.until("info", e.loaded)
			e.d.ShowTab("Settings")
			e.until("permissions", func() bool {
				_, ok, _ := e.d.x.perms.get()
				_, ok2, _ := e.d.x.teamPerms.get()
				return ok && ok2
			})
			e.frame()
			inf, _, _ := e.d.info.get()
			if got := e.d.manageOpts(inf); got != tc.want {
				t.Fatalf("rows %+v, want %+v", got, tc.want)
			}
			secs := e.d.settingsSections(inf)
			if got := slices.Contains(secs, cdSecManaging); got != tc.want.any() {
				t.Errorf("sections %q", secs)
			}
			if tc.ch == "C8" && !slices.Equal(secs, []string{cdSecManaging}) {
				t.Errorf("an archived channel's sections %q, want managing-this-channel alone", secs)
			}
		})
	}
}

func testDetailsManagingModals(t *testing.T) {
	srv := &cdTestServer{people: 4, allowed: `["ARCHIVE_CHANNEL","DELETE_CHANNEL","CONVERT_TO_PRIVATE"]`}
	open := func(t *testing.T, ch string) *cdTestEnv {
		e := newCDTestEnv(t, srv, ch)
		e.until("info", e.loaded)
		e.d.ShowTab("Settings")
		e.until("permissions", func() bool { _, ok, _ := e.d.x.perms.get(); return ok })
		e.frame()
		e.scrollTo(cdSecManaging)
		return e
	}
	t.Run("to private", func(t *testing.T) {
		e := open(t, "C1")
		e.d.Press("to-private")
		e.frame()
		if e.d.Dialog() != "to-private" {
			t.Fatalf("the row opened %q", e.d.Dialog())
		}
		e.d.Press("ok") // Change to Private
		e.until("conversations.convertToPrivate", func() bool { return len(srv.seen("conversations.convertToPrivate")) > 0 })
		if f := srv.seen("conversations.convertToPrivate")[0].form; f.Get("channel") != "C1" || f.Has("name") || f.Has("user_ids") {
			t.Errorf("convertToPrivate form %v", f)
		}
		e.until("the modal closes", func() bool { return e.d.Dialog() == "" })
	})
	t.Run("archive", func(t *testing.T) {
		e := open(t, "C1")
		n := len(srv.seen("conversations.archive"))
		e.d.Press("archive")
		e.frame()
		if e.d.Dialog() != "archive" {
			t.Fatalf("the row opened %q", e.d.Dialog())
		}
		e.d.Press("ok") // Archive Channel
		e.until("conversations.archive", func() bool { return len(srv.seen("conversations.archive")) > n })
		e.until("the details close", e.d.Closed)
	})
	t.Run("delete", func(t *testing.T) {
		e := open(t, "C1")
		e.d.Press("delete")
		e.frame()
		if e.d.Dialog() != "delete" {
			t.Fatalf("the row opened %q", e.d.Dialog())
		}
		e.d.Press("ok") // disabled until the checkbox is ticked
		e.frame()
		e.frame()
		if len(srv.seen("conversations.delete")) != 0 {
			t.Fatal("Delete Channel sent before the checkbox was ticked")
		}
		// "archive a channel instead" swaps the modal for the archive one
		e.d.Press("archive-instead")
		e.frame()
		if e.d.Dialog() != "archive" {
			t.Fatalf("archive instead opened %q", e.d.Dialog())
		}
		e.d.Press("cancel")
		e.frame()
		e.d.Press("delete")
		e.frame()
		e.d.Press("delete-confirm")
		e.frame()
		e.d.Press("ok")
		e.until("conversations.delete", func() bool { return len(srv.seen("conversations.delete")) > 0 })
		if f := srv.seen("conversations.delete")[0].form; f.Get("channel") != "C1" {
			t.Errorf("delete form %v", f)
		}
		e.until("the details close", e.d.Closed)
	})
	t.Run("unarchive", func(t *testing.T) {
		usrv := &cdTestServer{people: 2, allowed: `["UNARCHIVE_CHANNEL"]`}
		e := newCDTestEnv(t, usrv, "C8")
		e.until("info", e.loaded)
		e.d.ShowTab("Settings")
		e.until("permissions", func() bool { _, ok, _ := e.d.x.perms.get(); return ok })
		e.frame()
		e.scrollTo(cdSecManaging)
		e.d.Press("unarchive")
		e.until("conversations.unarchive", func() bool { return len(usrv.seen("conversations.unarchive")) > 0 })
		if e.d.Dialog() != "" {
			t.Errorf("unarchive opened %q", e.d.Dialog())
		}
		e.until("the details close", e.d.Closed)
	})
}

func testArchiveModalErrors(t *testing.T) {
	for _, c := range []struct {
		err            string
		admin, private bool
		want           string
	}{
		{"slack: already_archived", false, false, "This channel was already archived."},
		{"slack: cant_archive_general", false, false, "This channel cannot be archived."},
		{"slack: restricted_action", false, true, "You don’t have permission to archive private channels. Talk to your Workspace Owner."},
		{"slack: user_is_restricted", false, false, "You don’t have permission to archive channels. Talk to your Workspace Owner."},
		{"slack: last_ra_channel", true, false, "Sorry, you can’t archive this channel because it is the only channel one of the guest account members belongs to. If you first disable the guest account, you will then be able to archive the channel."},
		{"slack: internal_error", false, false, "Archiving failed with error: internal_error"},
	} {
		if got := archiveModalError(errString(c.err), c.admin, c.private); got != c.want {
			t.Errorf("%s: %q", c.err, got)
		}
	}
}

func TestDetailsManaging(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"Rows", testDetailsManagingRows},
		{"Modals", testDetailsManagingModals},
		{"ArchiveModalErrors", testArchiveModalErrors},
		{"ConvertToPublic", testDetailsConvertToPublic},
		{"PrivateLeaveConfirms", testDetailsPrivateLeaveConfirms},
		{"LastMemberLeaveArchives", testDetailsLastMemberLeaveArchives},
	} {
		t.Run(c.name, c.run)
	}
}

// TestDetailsDialogInspectCard: in an inspect session, channel details'
// stacked Leave dialog is an element of its own (Slack's SK modal, its
// 520 dp card), recorded over the details card it sits on, so a pick on
// the dialog is the dialog, not the card behind it (review of a614d3b3:
// its picks outlined the whole details card).
func TestDetailsDialogInspectCard(t *testing.T) {
	srv := &cdTestServer{people: 4}
	e := newCDTestEnv(t, srv, "C9")
	e.until("info", e.loaded)
	e.d.leaveRow.Click()
	e.until("leave dialog", func() bool { return e.d.x.dlg.kind == cdDlgLeave })
	var f slackc.InspectFrame
	frame := func() {
		e.ops.Reset()
		gtx := layout.Context{Ops: &e.ops, Source: e.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1440, 900)), Now: time.Now()}
		slackc.InspectBegin(&f, e.r.Source())
		lm := slackc.InspectOverlay("overlay (ui.detailsOverlay)") // as the shell's drawOverlay records it
		e.d.Layout(gtx)
		lm.EndCardOr(gtx, e.d.Rect())
		slackc.InspectEnd()
		e.r.Frame(&e.ops)
	}
	frame()
	frame()
	at := f32.Pt(720, 450) // the window's middle: inside the centred dialog
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: at})
	hits := f.ReadHits(e.r.Source(), func(time.Duration) (f32.Point, bool) { return at, true })
	best := -1
	for _, h := range hits {
		best = max(best, h.Node)
	}
	if best < 0 {
		t.Fatal("nothing under the dialog")
	}
	n := &f.Nodes[best]
	if n.Kind != slackc.InspectElement || !strings.Contains(strings.Join(n.Classes(), " "), "c-sk-modal") || n.Size.X != 520 {
		t.Errorf("picked over the Leave dialog: kind %v %q %v, size %v; want its c-sk-modal card, 520 wide", n.Kind, n.Name, n.Classes(), n.Size)
	}
}

// TestCDTitleLines: the channel details title wraps as Slack's
// .p-about_modal__title .p-view_header__channel_title does (white-space:
// break-spaces, word-break: break-word): at spaces, the space kept on the
// line it ends, and a name too long for a whole line cut where the line
// is full. Clack drew it on one line, cut with an ellipsis. A monospace
// width (10px a character) keeps the expected lines exact.
func TestCDTitleLines(t *testing.T) {
	mono := func(s string) int { return 10 * utf8.RuneCountInString(s) }
	for _, c := range []struct {
		in   string
		tw   int
		want []string
	}{
		{"general", 200, []string{"general"}},
		{"Avery Admin, Robin Example, Sam Lee", 200, []string{"Avery Admin, Robin ", "Example, Sam Lee"}},
		{"agents-lab-release-coordination-and-planning", 200, []string{"agents-lab-release-", "coordination-and-", "planning"}},
		{"averyveryveryverylongchannelnamewithnobreaks", 200, []string{"averyveryveryverylon", "gchannelnamewithnobr", "eaks"}},
	} {
		got := cdTitleLines(c.in, c.tw, mono)
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("cdTitleLines(%q, %d) = %q, want %q", c.in, c.tw, got, c.want)
		}
		if strings.Join(got, "") != c.in {
			t.Errorf("cdTitleLines(%q) lost text: %q", c.in, got)
		}
		for _, ln := range got {
			if mono(strings.TrimRight(ln, " ")) > c.tw {
				t.Errorf("cdTitleLines(%q): line %q is wider than %d", c.in, ln, c.tw)
			}
		}
	}
}

// HideUserConfirmationModal's "preferences" (details_more.go
// hideLinkLine): a HelpLink to the hidden-people article, underlined
// under a11y_underline_button_link with underline_links (core
// UnderlineButtonLinks; the look is in ch-details-shots).

func testDetailsHideHelpLink(t *testing.T) {
	srv := &cdTestServer{}
	e := newCDTestEnv(t, srv, "D1")
	e.until("info", e.loaded)
	e.d.hide.Click()
	e.frame()
	if e.d.Dialog() != "hide" {
		t.Fatalf("Hide opened %q", e.d.Dialog())
	}
	e.d.x.hidePrefs.Click()
	e.frame()
	e.frame()
	e.h.mu.Lock()
	got := slices.Clone(e.h.tsts)
	e.h.mu.Unlock()
	if !slices.Contains(got, cdHiddenHelpArticle) {
		t.Errorf("preferences opened %q, want the help article", got)
	}
	if e.d.Dialog() != "hide" {
		t.Errorf("the link closed the modal (%q)", e.d.Dialog())
	}
	// CX15 bF: the experiment and the pref
	app := e.h.app
	app.SetExperimentGroup("a11y_underline_button_link", "on")
	app.S.Lock()
	app.S.Prefs.UnderlineLinks = true
	app.S.Unlock()
	if !app.UnderlineButtonLinks() {
		t.Error("on with underline_links: not underlined")
	}
	app.SetExperimentGroup("a11y_underline_button_link", "off")
	if app.UnderlineButtonLinks() {
		t.Error("off: underlined")
	}
	e.frame()
}

// The Members tab of channel details after someone joins or leaves, and
// its rows' names, over fakeslack (realtime on, the roster fixture in
// fakeslack/roster.go):
//
//   - Slack's member_joined_channel / member_left_channel handler marks
//     the channel's membershipCounts stale for anyone's join or leave
//     (boot-render batchProcessChannelMembers → UaE3), and the tab
//     strip's "Members N" (about-channel-modal memberCount, WDcq vC)
//     reads it through 1Ti7 q8, whose maybeRefetch reads users/counts
//     again, once per 2 s per channel (CeSm). So the count follows the
//     join while the dialog is open.
//   - The list is IaDetailsPopoverMembers' own fetch (VSHD eq): it keeps
//     the people it fetched while the tab is open, and the Tabs component
//     (client-boot tt5m) renders only the selected tab, so leaving the
//     tab and coming back mounts the list afresh and fetches it again.
//   - The row's names are getPrefCompliantMemberName (VRXO sE) and
//     getMemberSecondaryName (hWCs Mu): under display_real_names the real
//     name leads and the display name follows.

// newMembersLiveEnv opens channel details for fakeslack's views channel
// with members on its roster, on the Members tab, once the tab's people
// and counts loaded.
func newMembersLiveEnv(t *testing.T, members ...string) (*cdTestEnv, *fakeslack.Server) {
	t.Helper()
	app, fs := vkFake(t, nil)
	fs.SetRoster(fakeslack.ViewsChannel, members...)
	th := theme.New(false)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	h := &cdTestHost{app: app, th: th}
	e := &cdTestEnv{t: t, h: h}
	e.d = NewChannelDetails(h, fakeslack.ViewsChannel)
	e.until("info", e.loaded)
	e.d.ShowTab("Members")
	e.until("the members", func() bool { return len(e.d.MembersShown()) == len(members) })
	e.until("the counts", func() bool { _, ok, _ := e.d.counts.get(); return ok })
	return e, fs
}

// memberTabCount is the count the tab strip drew after "Members" ("" for
// none).
func memberTabCount(e *cdTestEnv) string {
	strs := cdDrawnStrings(e)
	for i, s := range strs {
		if s != "Members" || i+1 >= len(strs) {
			continue
		}
		if _, err := strconv.Atoi(strs[i+1]); err == nil {
			return strs[i+1]
		}
	}
	return ""
}

// cdDrawnStrings lays out a frame and returns every string it drew.
func cdDrawnStrings(e *cdTestEnv) []string {
	var mu sync.Mutex
	var out []string
	prev := theme.DrawHook
	theme.DrawHook = func(s string) {
		mu.Lock()
		out = append(out, s)
		mu.Unlock()
	}
	e.frame()
	theme.DrawHook = prev
	return out
}

// untilCount waits for the tab strip to draw "Members want".
func untilCount(e *cdTestEnv, want string) {
	e.t.Helper()
	got := ""
	deadline := time.Now().Add(10 * time.Second)
	for {
		if got = memberTabCount(e); got == want {
			return
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("the tab strip draws Members %q, want %q", got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Someone joins while the Members tab is open: the tab's count follows
// at once; someone leaves: it follows again. A burst of joins reads
// users/counts at most twice (leading and trailing, 2 s apart).
func testMembersTabCountFollowsJoinsLikeSlack(t *testing.T) {
	e, fs := newMembersLiveEnv(t, fakeslack.SelfID, fakeslack.ProfileID)
	untilCount(e, "2")

	fs.JoinChannel(fakeslack.ViewsChannel, fakeslack.AdminID)
	untilCount(e, "3")
	if got := e.d.MembersShown(); len(got) != 2 {
		t.Errorf("the open tab's rows %v changed with the join: Slack's list keeps what it fetched", got)
	}

	fs.LeaveChannel(fakeslack.ViewsChannel, fakeslack.ProfileID)
	untilCount(e, "2")

	time.Sleep(2100 * time.Millisecond) // past the throttle window
	before := fs.CountsAsked(fakeslack.ViewsChannel)
	ids := fs.UserIDs()
	for _, id := range ids[1:4] {
		fs.JoinChannel(fakeslack.ViewsChannel, id)
	}
	untilCount(e, "5")
	time.Sleep(2500 * time.Millisecond) // the trailing read, if any, is done
	if n := fs.CountsAsked(fakeslack.ViewsChannel) - before; n > 2 {
		t.Errorf("three joins read users/counts %d times, want at most 2 (2 s throttle, leading and trailing)", n)
	}
	if got := memberTabCount(e); got != "5" {
		t.Errorf("after the burst the tab strip draws Members %q, want 5", got)
	}
}

// The list keeps its rows while the tab is open; leaving the tab and
// coming back fetches it again, with the joined member in it and the left
// one gone.
func testMembersTabListRemountsLikeSlack(t *testing.T) {
	e, fs := newMembersLiveEnv(t, fakeslack.SelfID, fakeslack.ProfileID)
	fs.JoinChannel(fakeslack.ViewsChannel, fakeslack.AdminID)
	fs.LeaveChannel(fakeslack.ViewsChannel, fakeslack.ProfileID)
	time.Sleep(300 * time.Millisecond)
	e.frame()
	if got := e.d.MembersShown(); !slices.Contains(got, fakeslack.ProfileID) || slices.Contains(got, fakeslack.AdminID) {
		t.Errorf("the open tab's rows %v, want the ones it fetched (Slack's list doesn't follow the events)", got)
	}
	e.d.ShowTab("About")
	e.frame()
	e.d.ShowTab("Members")
	e.until("the list fetched again", func() bool {
		got := e.d.MembersShown()
		return slices.Contains(got, fakeslack.AdminID) && !slices.Contains(got, fakeslack.ProfileID)
	})
}

// A member's row names under the viewer's display_real_names pref: the
// real name first, then the display name. Without it the display name
// leads and the real name follows (also when the two are equal: Slack
// draws "clod ○ clod").
func testMembersTabNamesFollowDisplayRealNames(t *testing.T) {
	e, _ := newMembersLiveEnv(t, fakeslack.SelfID, fakeslack.ProfileID)
	order := func() (primary, secondary int) {
		strs := cdDrawnStrings(e)
		return slices.Index(strs, "robin"), slices.Index(strs, "Robin Example")
	}
	if d, r := order(); d < 0 || r < 0 || d > r {
		t.Errorf("display_real_names off: robin at %d, Robin Example at %d, want the display name first", d, r)
	}
	e.h.app.S.Lock()
	e.h.app.S.Prefs.DisplayRealNames = true
	e.h.app.S.Unlock()
	if d, r := order(); d < 0 || r < 0 || r > d {
		t.Errorf("display_real_names on: robin at %d, Robin Example at %d, want the real name first", d, r)
	}

	for _, c := range []struct {
		name, display, real string
		set                 bool
		prim, secd          string
	}{
		{"equal names", "clod", "clod", true, "clod", "clod"},
		{"real name only", "Robin Example", "Robin Example", false, "Robin Example", ""},
	} {
		u := memberNamesUser(c.display, c.real, c.set)
		for _, real := range []bool{false, true} {
			p, s := memberNamesFor(u, real)
			if p != c.prim || s != c.secd {
				t.Errorf("%s (real names %v): %q / %q, want %q / %q", c.name, real, p, s, c.prim, c.secd)
			}
		}
	}
}

// memberNamesUser is a member with these names, as core builds one
// (Name is the display name, else the real name).
func memberNamesUser(display, real string, set bool) core.User {
	u := core.User{ID: "U0TESTNAME1", Name: real, RealName: real, DisplaySet: set}
	if set {
		u.Name, u.DisplayName = display, display
	}
	return u
}

func TestMembersTab(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"CountFollowsJoinsLikeSlack", testMembersTabCountFollowsJoinsLikeSlack},
		{"ListRemountsLikeSlack", testMembersTabListRemountsLikeSlack},
		{"NamesFollowDisplayRealNames", testMembersTabNamesFollowDisplayRealNames},
	} {
		t.Run(c.name, c.run)
	}
}

// memberNamesFor is the Members row's names for u under the
// display_real_names pref (details_members_live_test.go).
func memberNamesFor(u core.User, realNames bool) (primary, secondary string) {
	return cdMemberNamesPref(u, "", realNames)
}

// The Slack Connect bar's click (FilterMembers): the Members tab under one
// organization's filter, asked of the server, with "People from" listing
// the organizations; back to everyone it shows the whole roster.
func TestMembersFilterByOrganization(t *testing.T) {
	const ch = "C0SHARED1"
	app, fs := vkFake(t, func(method string, f url.Values) (any, bool) { // the fake has no such channel of its own
		if method != "conversations.info" || f.Get("channel") != ch {
			return nil, false
		}
		return map[string]any{"ok": true, "channel": map[string]any{"id": ch, "name": "partners", "is_channel": true, "is_member": true,
			"is_ext_shared": true, "connected_team_ids": []string{fakeslack.EnterpriseID, fakeslack.ExternalTeamID}}}, true
	})
	app.S.PutConv(slack.Conversation{ID: ch, Name: "partners", IsChannel: true, IsMember: true, IsExtShared: true,
		ConnectedTeamIDs: []string{fakeslack.EnterpriseID, fakeslack.ExternalTeamID}})
	fs.SetRoster(ch, fakeslack.SelfID, fakeslack.ProfileID, fakeslack.ExternalID)
	th := theme.New(false)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	h := &cdTestHost{app: app, th: th}
	e := &cdTestEnv{t: t, h: h, d: NewChannelDetails(h, ch)}
	e.d.ShowTab("Members")
	e.d.FilterMembers(fakeslack.ExternalTeamID)
	e.until("Partner Co's one person under its filter", func() bool {
		return e.d.MembersFilterSelected() == "Partner Co" && slices.Equal(e.d.MembersShown(), []string{fakeslack.ExternalID})
	})
	e.d.SelectMembersFilter(0)
	e.until("everyone again", func() bool { return len(e.d.MembersShown()) == 3 })
}

// The counts can land at any point of a frame that asks for the filter: the
// organization asked for stays picked. The filter read them three times, and
// ones that landed in between dropped it for good (the tab showed everyone).
func TestMembersFilterKeepsOrganizationAsCountsLand(t *testing.T) {
	const ch = "C0SHARED2"
	app, _ := vkFake(t, nil)
	app.S.PutConv(slack.Conversation{ID: ch, Name: "partners", IsChannel: true, IsMember: true, IsExtShared: true,
		ConnectedTeamIDs: []string{fakeslack.EnterpriseID, fakeslack.ExternalTeamID}})
	th := theme.New(false)
	h := &cdTestHost{app: app, th: th}
	counts := core.MemberCounts{People: 3, ByTeam: map[string]int{fakeslack.EnterpriseID: 2, fakeslack.ExternalTeamID: 1}}
	for i := range 3000 {
		d := NewChannelDetails(h, ch)
		d.FilterMembers(fakeslack.ExternalTeamID)
		go1 := make(chan struct{})
		d.counts.load(h, false, func(context.Context) (core.MemberCounts, error) {
			<-go1
			return counts, nil
		})
		close(go1)
		for {
			_, landed, _ := d.counts.get()
			_, kind, _ := d.membersFilter()
			if kind != cdFiltOrg || d.ag().team != fakeslack.ExternalTeamID {
				t.Fatalf("round %d: filter kind %d of team %q as the counts landed, want the organization asked for", i, kind, d.ag().team)
			}
			if landed {
				break
			}
		}
	}
}
