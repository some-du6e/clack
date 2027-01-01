package core

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// W13 (docs/GAPS-2026-11-11.md gap 14): the call apps, calls.request and
// the channel email address methods against internal/fakeslack (nothing
// is dialled or mailed). Slack's cites are in chdetails_email.go.

const (
	w13Chan = "C0W13CHAN1"
	w13DM   = "D0W13DM001"
	w13Peer = "U0W13PEER1"
)

func w13App(t *testing.T, prefs string) (*App, *fakeslack.Server) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	s := store.New("")
	self := slack.User{ID: fakeslack.SelfID, Name: "me"}
	s.PutUsers([]slack.User{self, {ID: w13Peer, Name: "peer", Profile: slack.Profile{Phone: "+1 555 0100"}}})
	s.Self = self
	s.PutConv(slack.Conversation{ID: w13Chan, Name: "w13", IsChannel: true, IsMember: true, NumMembers: 4})
	s.PutConv(slack.Conversation{ID: w13DM, IsIM: true, User: w13Peer})
	cr := fs.Creds() // off Grid: the plan checks read team.info's plan alone
	cr.EnterpriseID, cr.EnterpriseToken, cr.EnterpriseURL = "", "", ""
	a := New(slack.New(cr), s)
	t.Cleanup(a.Shutdown)
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(prefs), &m); err != nil {
		t.Fatal(err)
	}
	a.SetTeamPrefs(m)
	return a, fs
}

const w13Apps = `{"allow_calls":true,"calls_apps":{"video":[{"id":"A00","name":"Slack"},{"id":"A5GE9BMQC","name":"Zoom","image":"https://x.example/zoom.png"},` +
	`{"id":"AMEET0001","name":"Meet","image":"https://x.example/meet.png"}],"audio":[{"id":"ADIAL0001","name":"Dialpad"}]}}`

// Synthetic fixtures only: the posting-permissions derivations follow
// PostingPermissionsSubtitle and PostingPreferences (oWlM, build
// d3de3a487b1c) case by case.

func pv(v string) ChannelPrefValue { return ChannelPrefValue{OK: true, Raw: json.RawMessage(v)} }

// The four reads and the write go out as Slack sends them.
func TestChannelPostingPrefsCalls(t *testing.T) {
	a, f := testApp(t)
	f.reply["channels.prefs.get"] = `{"ok":true,"pref_value":{"type":["regular"]}}`
	p := a.ChannelPostingPrefs(context.Background(), "C1")
	if !p.WhoCanPost.OK || !p.CanThread.OK || !p.AtHere.OK || !p.AtChannel.OK {
		t.Fatalf("reads %+v", p)
	}
	f.mu.Lock()
	var names []string
	for i, m := range f.calls {
		if m == "channels.prefs.get" {
			if f.forms[i].Get("channel_id") != "C1" {
				t.Errorf("channel_id %v", f.forms[i])
			}
			names = append(names, f.forms[i].Get("pref_name"))
		}
	}
	f.mu.Unlock()
	slices.Sort(names)
	if want := []string{"can_thread", "enable_at_channel", "enable_at_here", "who_can_post"}; !slices.Equal(names, want) {
		t.Errorf("pref names %v, want %v", names, want)
	}
	f.reply["channels.prefs.set"] = `{"ok":true,"prefs":{}}`
	prefs := PostingSavePrefs("regular", nil, true, true, PostingViewer{SelfID: "USELF"})
	if err := a.SetChannelPrefs(context.Background(), "C1", prefs); err != nil {
		t.Fatal(err)
	}
	if s := f.last("channels.prefs.set"); s.Get("channel_id") != "C1" || s.Get("prefs") != prefs {
		t.Errorf("channels.prefs.set %v", s)
	}
}

func TestFeatureAccess(t *testing.T) {
	a, f := testApp(t)
	f.reply["features.access.policies.list"] = `{"ok":true,"feature_policies":{"manage_channel_posting__access":{"is_enabled":true},"frontline__access":{"is_enabled":false}}}`
	answer := make(chan struct{})
	f.hooks["features.access.policies.list"] = func(url.Values) { <-answer } // not before the look below
	evs, stop := a.Subscribe()
	defer stop()
	if a.FeatureAccess(FeatureManageChannelPosting) {
		t.Error("on before the read answered")
	}
	close(answer)
	next(t, evs, "features")
	if !a.FeatureAccess(FeatureManageChannelPosting) || a.FeatureAccess(FeatureFrontline) {
		t.Error("features.access.policies.list not applied")
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

// Settings' Message history and Export rules (channel_retention.go), with
// the answers Slack's code gives (boot-shared uUSj additionalOptionsTo
// Show: dataRetention, exportHistory; admin-channel-modal oWlM tU and
// isChannelRetentionOverrideEnforced), and the calls' forms. The rules
// and calls are reached through the helpers below.

type retViewer struct{ owner, admin, guest, entAdmin bool }

// retApp is testApp on a Grid workspace with a plan (isPaidTeam) and the
// viewer v.
func retApp(t *testing.T, v retViewer) (*App, *fakeSlack) {
	t.Helper()
	a, f := testApp(t)
	a.C.Creds.EnterpriseID = "E1"
	a.setTeamPlan("enterprise", "E1")
	u := *mustUser(a.S, "USELF")
	u.IsOwner, u.IsAdmin, u.IsRestricted = v.owner, v.admin, v.guest
	if v.entAdmin {
		u.EnterpriseUser = &slack.EnterpriseUser{IsAdmin: true}
	}
	a.S.PutUsers([]slack.User{u})
	a.S.Self = u
	return a, f
}

func retInf(kind string, archived, orgShared bool) ChannelDetails {
	return ChannelDetails{Conv: Conv{ID: "C5", Kind: kind, IsArchived: archived}, IsOrgShared: orgShared}
}

func TestMessageHistoryShownLikeSlack(t *testing.T) {
	member, owner := retViewer{}, retViewer{owner: true}
	for _, tc := range []struct {
		name      string
		v         retViewer
		free      bool
		notGrid   bool
		team, org string // team.prefs / org_prefs allow_retention_override ("" unset)
		unlocked  string // unlocked_prefs allow_retention_override
		orgLevel  bool   // enterprise_retention_allow_override_on_org_level_channels
		inf       ChannelDetails
		want      bool
	}{
		// DZwJ isPaidTeam first
		{name: "free team", v: owner, free: true, inf: retInf("private", false, false), want: false},
		// t1L8 JF: unset counts as allowed; rW && !yG: a public channel
		// needs a workspace owner or org admin
		{name: "member, private", v: member, inf: retInf("private", false, false), want: true},
		{name: "member, public", v: member, inf: retInf("channel", false, false), want: false},
		{name: "admin (not owner), public", v: retViewer{admin: true}, inf: retInf("channel", false, false), want: false},
		{name: "owner, public", v: owner, inf: retInf("channel", false, false), want: true},
		{name: "org admin, public", v: retViewer{entAdmin: true}, inf: retInf("channel", false, false), want: true},
		{name: "team forbids overrides", v: owner, team: "false", inf: retInf("private", false, false), want: false},
		// oMux p: on Grid the org pref comes before the team's
		{name: "org pref over team pref", v: member, team: "false", org: "true", inf: retInf("private", false, false), want: true},
		{name: "org pref false", v: owner, team: "true", org: "false", inf: retInf("channel", false, false), want: false},
		// HkVr DM, +NpH F
		{name: "guest", v: retViewer{guest: true}, inf: retInf("private", false, false), want: false},
		{name: "archived", v: owner, inf: retInf("private", true, false), want: false},
		// DMs, group DMs and org-shared channels on Grid: the unlocked org
		// pref decides when set (even for a guest: it returns first)
		{name: "DM, unlocked false", v: member, team: "true", unlocked: "false", inf: retInf("im", false, false), want: false},
		{name: "DM, unlocked true, guest", v: retViewer{guest: true}, unlocked: "true", inf: retInf("im", false, false), want: true},
		{name: "group DM, unlocked unset", v: member, inf: retInf("mpim", false, false), want: true},
		{name: "org-shared private, unlocked false", v: member, unlocked: "false", inf: retInf("private", false, true), want: false},
		{name: "org-shared public, unlocked true", v: member, unlocked: "true", inf: retInf("channel", false, true), want: true},
		{name: "org-level experiment on", v: member, unlocked: "false", orgLevel: true, inf: retInf("im", false, false), want: true},
		{name: "not Grid: unlocked ignored", v: member, notGrid: true, unlocked: "false", inf: retInf("im", false, false), want: true},
		{name: "plain private ignores unlocked", v: member, unlocked: "false", inf: retInf("private", false, false), want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := retApp(t, tc.v)
			if tc.free {
				a.setTeamPlan("", "E1")
			}
			if tc.notGrid {
				a.C.Creds.EnterpriseID = ""
			}
			if tc.team != "" {
				a.SetTeamPrefs(map[string]json.RawMessage{"allow_retention_override": json.RawMessage(tc.team)})
			}
			ent := map[string]json.RawMessage{}
			if tc.org != "" {
				ent["org_prefs"] = json.RawMessage(`{"allow_retention_override":` + tc.org + `}`)
			}
			if tc.unlocked != "" {
				ent["unlocked_prefs"] = json.RawMessage(`{"allow_retention_override":` + tc.unlocked + `}`)
			}
			a.setEnterprisePrefs(ent)
			if tc.orgLevel {
				a.SetExperimentGroup(ExpRetentionOrgLevel, "on")
			}
			if got := retHistoryShown(a, tc.inf); got != tc.want {
				t.Errorf("Message history shown = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestExportHistoryShownLikeSlack(t *testing.T) {
	for _, tc := range []struct {
		name string
		v    retViewer
		exp  bool // channel_exports
		kind string
		want bool
	}{
		{"experiment off, admin", retViewer{admin: true}, false, "private", false},
		{"member, public", retViewer{}, true, "channel", false},
		{"owner (not admin), public", retViewer{owner: true}, true, "channel", false},
		{"admin, public", retViewer{admin: true}, true, "channel", true},
		{"member, private", retViewer{}, true, "private", true},
		{"member, DM", retViewer{}, true, "im", true},
		{"member, group DM", retViewer{}, true, "mpim", true},
		{"guest admin, private", retViewer{guest: true, admin: true}, true, "private", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := retApp(t, tc.v)
			if tc.exp {
				a.SetExperimentGroup(ExpChannelExports, "on")
			}
			if got := retExportShown(a, retInf(tc.kind, false, false)); got != tc.want {
				t.Errorf("Export shown = %v, want %v", got, tc.want)
			}
		})
	}
}

// The row's setting: the channel's own when it has one and overrides are
// enforced, else the team's for the conversation type (useRetentionPrefs).
func TestShownRetentionLikeSlack(t *testing.T) {
	a, _ := retApp(t, retViewer{})
	a.SetTeamPrefs(map[string]json.RawMessage{
		"retention_type": json.RawMessage(`2`), "retention_duration": json.RawMessage(`400`),
		"group_retention_type": json.RawMessage(`1`), "group_retention_duration": json.RawMessage(`0`),
		"dm_retention_type": json.RawMessage(`2`), "dm_retention_duration": json.RawMessage(`"90"`),
	})
	own := Retention{Type: 1, Duration: 30}
	for _, tc := range []struct {
		name string
		inf  ChannelDetails
		own  Retention
		want Retention
	}{
		{"channel override", retInf("channel", false, false), own, own},
		{"no override: the team's", retInf("channel", false, false), Retention{}, Retention{Type: 2, Duration: 400}},
		{"private: group_", retInf("private", false, false), Retention{}, Retention{Type: 1}},
		{"DM: dm_", retInf("im", false, false), Retention{}, Retention{Type: 2, Duration: 90}},
		{"group DM: dm_", retInf("mpim", false, false), Retention{}, Retention{Type: 2, Duration: 90}},
	} {
		if got := retShown(a, tc.inf, tc.own); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
	// isChannelRetentionOverrideEnforced: a team that forbids overrides
	// shows its own setting on a channel, not on a DM or an org-shared
	// channel; allow_admin_retention_override === 1 enforces it again
	a.SetTeamPrefs(map[string]json.RawMessage{"allow_retention_override": json.RawMessage(`false`),
		"retention_type": json.RawMessage(`1`), "dm_retention_type": json.RawMessage(`0`)})
	if got := retShown(a, retInf("channel", false, false), own); got != (Retention{Type: 1}) {
		t.Errorf("not enforced: %+v, want the team's", got)
	}
	if got := retShown(a, retInf("im", false, false), own); got != own {
		t.Errorf("a DM's override is always enforced: %+v", got)
	}
	if got := retShown(a, retInf("channel", false, true), own); got != own {
		t.Errorf("an org-shared channel's override is always enforced: %+v", got)
	}
	a.SetTeamPrefs(map[string]json.RawMessage{"allow_retention_override": json.RawMessage(`false`),
		"allow_admin_retention_override": json.RawMessage(`1`)})
	if got := retShown(a, retInf("channel", false, false), own); got != own {
		t.Errorf("allow_admin_retention_override 1: %+v, want the channel's", got)
	}
}

// getDataRetention / setDataRetention / submitChannelExport forms and
// parsing (wqjU ex, eB, ek).
func TestRetentionCalls(t *testing.T) {
	a, f := retApp(t, retViewer{})
	f.reply["conversations.getRetention"] = `{"ok":true,"retention":{"retention_type":"1","retention_duration":45}}`
	f.reply["conversations.setRetention"] = `{"ok":true}`
	f.reply["conversations.export"] = `{"ok":true}`
	r, err := retGet(a, "C5")
	if err != nil || r != (Retention{Type: 1, Duration: 45}) {
		t.Fatalf("getRetention: %+v %v", r, err)
	}
	if got := f.last("conversations.getRetention"); got.Get("channel") != "C5" {
		t.Errorf("getRetention form %v", got)
	}
	f.reply["conversations.getRetention"] = `{"ok":true}`
	if r, err := retGet(a, "C5"); err != nil || r != (Retention{}) {
		t.Errorf("no retention: %+v %v, want 0, 0", r, err)
	}
	if err := retSet(a, "C5", 1, 730); err != nil {
		t.Fatal(err)
	}
	if got := f.last("conversations.setRetention"); got.Get("channel") != "C5" || got.Get("retention_type") != "1" || got.Get("retention_duration") != "730" {
		t.Errorf("setRetention custom form %v", got)
	}
	if err := retSet(a, "C5", 0, 730); err != nil {
		t.Fatal(err)
	}
	if got := f.last("conversations.setRetention"); got.Get("retention_type") != "0" || got.Has("retention_duration") {
		t.Errorf("setRetention default form %v (no duration for type 0)", got)
	}
	if err := retExport(a, "C5"); err != nil {
		t.Fatal(err)
	}
	got := f.last("conversations.export")
	got.Del("token") // the session's, in every form
	if got.Get("channel") != "C5" || len(got) != 1 {
		t.Errorf("export form %v, want {channel}", got)
	}
}

// convertChannelToPrivateApi's xulU convertToPrivate: the stored channel
// is private once the call answers.
func TestConvertToPrivateMarksStoredChannel(t *testing.T) {
	a, f := testApp(t)
	a.S.PutConv(slack.Conversation{ID: "C6", Name: "plans", IsChannel: true, IsMember: true})
	f.reply["conversations.convertToPrivate"] = `{"ok":true}`
	if err := a.ConvertToPrivate(t.Context(), "C6"); err != nil {
		t.Fatal(err)
	}
	if c, ok := a.Conv("C6"); !ok || c.Kind != "private" {
		t.Errorf("after convertToPrivate the channel is %+v, want private", c)
	}
}

// The channel_retention.go API the tests reach (a red run stubs this
// file alone).

func retHistoryShown(a *App, inf ChannelDetails) bool { return a.MessageHistoryShown(inf) }
func retExportShown(a *App, inf ChannelDetails) bool  { return a.ExportHistoryShown(inf) }
func retShown(a *App, inf ChannelDetails, own Retention) Retention {
	return a.ShownRetention(inf, own)
}
func retGet(a *App, ch string) (Retention, error) {
	return a.ChannelRetention(context.Background(), ch)
}
func retSet(a *App, ch string, typ, days int) error {
	return a.SetChannelRetention(context.Background(), ch, typ, days)
}
func retExport(a *App, ch string) error { return a.ExportChannel(context.Background(), ch) }

func retEntCached(a *App) []byte { return a.S.CachedEnterprisePrefs() }

// retEntRestore writes saved to a disk cache, reads it back as the next
// start does and installs it.
func retEntRestore(t *testing.T, a *App, saved []byte) {
	t.Helper()
	dir := t.TempDir()
	s := store.New(dir)
	s.SetEnterprisePrefs(saved)
	if err := s.SaveCache(); err != nil {
		t.Fatal(err)
	}
	s2 := store.New(dir)
	s2.LoadCache()
	a.S.SetEnterprisePrefs(s2.CachedEnterprisePrefs())
	a.installCachedEnterprisePrefs()
}

func TestChannelDetails(t *testing.T) {
	// The channel details reads and writes send Slack's params and read its
	// answers (chdetails.go; synthetic fixtures only).
	t.Run("APIs", func(t *testing.T) {
		a, f := testApp(t)
		ctx := context.Background()

		f.reply["permissions.info"] = `{"ok":true,"allowed":["RENAME_CHANNEL"]}`
		got, err := a.ChannelPermissions(ctx, "C1", PermRenameChannel, PermArchiveChannel)
		if err != nil || !got[PermRenameChannel] || got[PermArchiveChannel] {
			t.Errorf("ChannelPermissions = %v, %v", got, err)
		}
		if p := f.last("permissions.info"); p.Get("user_id") != "USELF" || p.Get("channel_id") != "C1" ||
			p.Get("permissions") != `["RENAME_CHANNEL","ARCHIVE_CHANNEL"]` {
			t.Errorf("permissions.info params %v", p)
		}
		if _, err := a.ChannelPermissions(ctx, "D1", PermRenameChannel); err != nil || f.last("permissions.info").Has("channel_id") {
			t.Errorf("an IM sent channel_id: %v", f.last("permissions.info"))
		}

		f.reply["conversations.permissions.accountTypes.list"] = `{"ok":true,"account_types":[{"account_type":"FULL_MEMBER","permissions":[` +
			`{"permission":"ARCHIVE_CHANNEL","is_configurable":true,"is_allowed":true,"localized_permission_display_name":"Archive the channel"},{"permission":""}]}]}`
		at, err := a.AccountTypePermissions(ctx, "C1")
		if err != nil || len(at[AccountFullMember]) != 1 || at[AccountFullMember][0].Name != "Archive the channel" ||
			!at[AccountFullMember][0].Allowed || !at[AccountFullMember][0].Configurable || at[AccountMultiChannelGuest] == nil {
			t.Errorf("AccountTypePermissions = %+v, %v", at, err)
		}
		f.reply["conversations.permissions.accountTypes.set"] = `{"ok":true}`
		if err := a.SetAccountTypePermissions(ctx, "C1", AccountFullMember, []AccountTypePermission{{Permission: "ARCHIVE_CHANNEL"}}); err != nil {
			t.Fatal(err)
		}
		if p := f.last("conversations.permissions.accountTypes.set"); p.Get("channel_id") != "C1" || p.Get("account_type") != "FULL_MEMBER" ||
			p.Get("permissions") != `[{"permission":"ARCHIVE_CHANNEL","is_allowed":false}]` {
			t.Errorf("accountTypes.set params %v", p)
		}

		f.reply["conversations.canSetProperties"] = `{"ok":true,"props":[{"prop":"restrict_guests","can_set":false,"reason":"scg_present"}]}`
		cp, err := a.CanSetProperties(ctx, "C1", "restrict_guests")
		if err != nil || cp["restrict_guests"].CanSet || cp["restrict_guests"].Reason != "scg_present" {
			t.Errorf("CanSetProperties = %v, %v", cp, err)
		}
		if p := f.last("conversations.canSetProperties"); p.Get("props") != `["restrict_guests"]` {
			t.Errorf("canSetProperties params %v", p)
		}
		f.reply["conversations.setProperties"] = `{"ok":true}`
		if err := a.SetChannelProperties(ctx, "C9", "test", map[string]any{"restrict_guests": true}); err != nil {
			t.Fatal(err)
		}
		if p := f.last("conversations.setProperties"); p.Get("channel_id") != "C9" || p.Get("props") != `{"restrict_guests":true}` {
			t.Errorf("setProperties params %v", p)
		}

		if p := ParseChannelProps([]byte(`{"exclude_from_slack_ai":true,"who_can_manage_tabs":"channel_managers"}`)); !p.ExcludeFromAI || p.WhoCanManageTabs != "channel_managers" {
			t.Errorf("ParseChannelProps = %+v", p)
		}

		f.reply["conversations.createChild"] = `{"ok":true,"channel":{"id":"G7","is_mpim":true,"members":["USELF","U1","U2"]}}`
		f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"G7","is_mpim":true,"members":["USELF","U1","U2"]}}`
		cv, err := a.AddToConversation(ctx, "D1", []string{"U2"}, "0000000000.000001")
		if err != nil || cv.ID != "G7" {
			t.Fatalf("AddToConversation = %+v, %v", cv, err)
		}
		if p := f.last("conversations.createChild"); p.Get("channel") != "D1" || p.Get("user_ids") != "U2" || p.Get("migrate_history_start_ts") != "0000000000.000001" {
			t.Errorf("createChild params %v", p)
		}

		a.S.Lock()
		a.S.Presence["U2"] = "active"
		a.S.Unlock()
		if p := a.UserPresence("U2"); p != "active" {
			t.Errorf("UserPresence = %q", p)
		}
		if p := a.UserPresence("U1"); p != "" {
			t.Errorf("UserPresence of an unknown presence = %q", p)
		}
	})

	// Slack's enterprisePrefs store is persisted (TI4y persistenceEnabled):
	// the last enterprise.prefs.get answer goes to the disk cache and holds
	// on the next start before the call answers, so a Grid org whose unlocked
	// allow_retention_override is false hides a DM's Message history from the
	// first frame. A live answer isn't overwritten by the cached one.
	t.Run("EnterprisePrefsPersistLikeSlack", func(t *testing.T) {
		a, f := retApp(t, retViewer{})
		f.reply["enterprise.prefs.get"] = `{"ok":true,"org_prefs":{},"locked_prefs":{},"unlocked_prefs":{"allow_retention_override":false}}`
		if err := a.LoadEnterprisePrefs(t.Context()); err != nil {
			t.Fatal(err)
		}
		saved := retEntCached(a)
		if len(saved) == 0 {
			t.Fatal("enterprise.prefs.get's answer isn't kept for the disk cache")
		}
		dm := retInf("im", false, false)
		b, fb := retApp(t, retViewer{})
		if !retHistoryShown(b, dm) {
			t.Fatal("a first start with no cache: the unlocked pref is unset, so Message history shows (as in Slack)")
		}
		retEntRestore(t, b, saved) // through meta.json, then boot's install
		if retHistoryShown(b, dm) {
			t.Error("the next start shows a DM's Message history before enterprise.prefs.get answers; the cached org pref hides it")
		}
		fb.reply["enterprise.prefs.get"] = `{"ok":true,"unlocked_prefs":{"allow_retention_override":true}}`
		if err := b.LoadEnterprisePrefs(t.Context()); err != nil {
			t.Fatal(err)
		}
		retEntRestore(t, b, saved)
		if !retHistoryShown(b, dm) {
			t.Error("a late cache install replaced this session's live answer")
		}
	})
}

func TestAppsChannelDetails(t *testing.T) {
	// getFlattenTeamPrefCallsApps drops A00; channels get no audio apps;
	// getCallAppList adds the audio ones only with a valid phone; the Zoom
	// ids draw Slack's zoom icon.
	t.Run("CallAppsLikeSlack", func(t *testing.T) {
		a, _ := w13App(t, w13Apps)
		if n := a.NumCallApps(); n != 3 {
			t.Fatalf("NumCallApps = %d, want 3 (A00 dropped)", n)
		}
		if !a.CallsAllowed() || !a.ThirdPartyCallEnabled() {
			t.Fatal("allow_calls / third party not read")
		}
		ch := a.CallsAppsFor(w13Chan)
		if len(ch.Video) != 2 || len(ch.Audio) != 0 {
			t.Fatalf("channel apps %+v, want 2 video and no audio", ch)
		}
		dm := a.CallsAppsFor(w13DM)
		if len(dm.Audio) != 1 {
			t.Fatalf("DM apps %+v, want the audio app", dm)
		}
		got := func(l []CallApp) string {
			var s []string
			for _, c := range l {
				s = append(s, c.ID+"/"+c.Type)
			}
			return strings.Join(s, " ")
		}
		if g := got(CallAppList(dm, a.MemberPhone(w13Peer), false)); g != "A5GE9BMQC/video AMEET0001/video ADIAL0001/audio" {
			t.Errorf("DM list %q", g)
		}
		if g := got(CallAppList(dm, "-", false)); g != "A5GE9BMQC/video AMEET0001/video" {
			t.Errorf(`phone "-" list %q`, g)
		}
		if g := got(CallAppList(dm, "+1", true)); g != "ADIAL0001/audio" {
			t.Errorf("hideVideoApps list %q", g)
		}
		if img := CallAppImage(dm.Video[0]); img != zoomIcon {
			t.Errorf("Zoom image %q", img)
		}
		if img := CallAppImage(dm.Video[1]); img != "https://x.example/meet.png" {
			t.Errorf("Meet image %q", img)
		}
		b, _ := w13App(t, `{}`)
		if b.NumCallApps() != 0 || b.CallsAllowed() || b.ThirdPartyCallEnabled() {
			t.Error("no prefs: no apps, calls not allowed")
		}
		if !b.CanCallMember(w13Peer, true) || b.CanCallMember(w13Peer, false) || b.CanCallMember(fakeslack.SelfID, true) {
			t.Error("canCallMember: huddles or calls allowed, not yourself")
		}
	})

	// startPlatformCall: calls.request {channel, app, type, phone_number for
	// audio}; a failure posts Slackbot's message in the conversation.
	t.Run("StartCallRequest", func(t *testing.T) {
		a, fs := w13App(t, w13Apps)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		r, err := a.StartCall(ctx, w13Chan, "AMEET0001", CallVideo, "+1 555 0100")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(r.URL, "fake-call/AMEET0001") || r.DesktopProtocolURL == "" {
			t.Fatalf("answer %+v", r)
		}
		if _, err := a.StartCall(ctx, w13DM, "ADIAL0001", CallAudio, "+1 555 0100"); err != nil {
			t.Fatal(err)
		}
		calls := fs.CallsEmailCalls()
		if len(calls) != 2 {
			t.Fatalf("calls %+v", calls)
		}
		v := calls[0].Form
		if v.Get("channel") != w13Chan || v.Get("app") != "AMEET0001" || v.Get("type") != "video" || v.Has("phone_number") {
			t.Errorf("video call form %v (no phone_number for video)", v)
		}
		if calls[1].Form.Get("phone_number") != "+1 555 0100" || calls[1].Form.Get("type") != "audio" {
			t.Errorf("audio call form %v", calls[1].Form)
		}
		if _, err := a.StartCall(ctx, w13Chan, CallAppLegacy, CallVideo, ""); err == nil || len(fs.CallsEmailCalls()) != 2 {
			t.Error("A00 must not call calls.request")
		}
		if got := (StartCallResult{URL: "https://z.example/j/1?pwd=a b"}).OpenURL("AMEET0001"); got != "https://z.example/j/1?pwd=a%20b" {
			t.Errorf("encodeURI: %q", got)
		}
		if got := (StartCallResult{URL: "https://z.example/a b"}).OpenURL("AD6B97QES"); got != "https://z.example/a b" {
			t.Errorf("raw app URL: %q", got)
		}

		evs, stop := a.Subscribe()
		defer stop()
		fs.SetCallsEmailError("calls.request", "app_not_installed")
		if _, err := a.StartCall(ctx, w13Chan, "AMEET0001", CallVideo, ""); err == nil {
			t.Fatal("the error didn't come back")
		}
		deadline := time.After(5 * time.Second)
		for {
			select {
			case ev := <-evs:
				if ev.Type == "message" && ev.Channel == w13Chan && ev.Msg != nil {
					if !strings.Contains(ev.Msg.Text, "Darn, that didn’t work.") || ev.UserID != "USLACKBOT" {
						t.Fatalf("Slackbot's message %q from %s", ev.Msg.Text, ev.UserID)
					}
					return
				}
			case <-deadline:
				t.Fatal("no Slackbot message after the failed call")
			}
		}
	})

	// getChannelEmailAddress, create, update and delete, and the free-plan
	// rejection.
	t.Run("ChannelEmailAddresses", func(t *testing.T) {
		a, fs := w13App(t, `{}`)
		a.setTeamPlan("std", "")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		e := a.GetChannelEmail(ctx, w13Chan, false)
		if e.Err || e.Address != "" {
			t.Fatalf("info without an address: %+v", e)
		}
		if _, ok := a.ChannelEmailCached(w13Chan); ok {
			t.Error("an empty answer was kept")
		}
		if err := a.DeleteChannelEmail(ctx, w13Chan, "x@y"); err == nil {
			t.Error("delete without a kept address must fail")
		}
		e = a.GetChannelEmail(ctx, w13Chan, true)
		if e.Err || e.Address == "" || !e.CreatedNew {
			t.Fatalf("create: %+v", e)
		}
		kept, ok := a.ChannelEmailCached(w13Chan)
		if !ok || kept.Address != e.Address {
			t.Fatalf("not kept: %+v", kept)
		}
		if !IsDefaultEmailIcon(kept.Icons.Image()) {
			t.Errorf("new address icon %q", kept.Icons.Image())
		}
		again := a.GetChannelEmail(ctx, w13Chan, true)
		if again.CreatedNew || again.Address != e.Address {
			t.Errorf("second get made another: %+v", again)
		}
		u, err := a.UpdateChannelEmail(ctx, w13Chan, EmailUpdate{Name: "Alerts", Address: e.Address, Emoji: ":bell:"})
		if err != nil || u.Name != "Alerts" || u.Icons.Emoji != ":bell:" {
			t.Fatalf("update: %+v %v", u, err)
		}
		var upd []string
		for _, c := range fs.CallsEmailCalls() {
			upd = append(upd, c.Method)
			if c.Method == "conversations.emailaddresses.update" {
				if c.Form.Get("conversation_id") != w13Chan || c.Form.Get("emoji") != ":bell:" || c.Form.Has("avatar_id") || c.Form.Has("use_default_icon") {
					t.Errorf("update form %v", c.Form)
				}
			}
		}
		if want := "conversations.emailaddresses.info conversations.emailaddresses.info conversations.emailaddresses.create conversations.emailaddresses.info conversations.emailaddresses.update"; strings.Join(upd, " ") != want {
			t.Errorf("calls\n got %s\nwant %s", strings.Join(upd, " "), want)
		}
		if err := a.DeleteChannelEmail(ctx, w13Chan, e.Address); err != nil {
			t.Fatal(err)
		}
		if _, ok := a.ChannelEmailCached(w13Chan); ok {
			t.Error("delete kept the address")
		}

		free, _ := w13App(t, `{}`)
		free.setTeamPlan("", "")
		if r := free.GetChannelEmail(ctx, w13Chan, true); !r.Err {
			t.Errorf("free team: %+v, want isError", r)
		}
		ic, err := a.UploadEmailIcon(ctx, "icon.png", []byte("\x89PNG fake"))
		if err != nil || ic.ID == "" || ic.URL == "" {
			t.Fatalf("avatars.upload: %+v %v", ic, err)
		}
		if _, err := a.CropEmailIcon(ctx, ic.ID, "1,2,30"); err != nil {
			t.Fatal(err)
		}
		last := fs.CallsEmailCalls()
		if f := last[len(last)-1].Form; f.Get("avatar") != ic.ID || f.Get("cropbox") != "1,2,30" {
			t.Errorf("avatars.crop form %v", f)
		}
	})

	// showChannelEmailAddress, the upgrade prompt and the org check.
	t.Run("ChannelEmailVisibility", func(t *testing.T) {
		a, fs := w13App(t, `{}`)
		fs.Permissions = map[string][]string{w13Chan: {PermCreateChannelEmailAddresses}, "": {}}
		a.setTeamPlan("std", "")
		deadline := time.Now().Add(5 * time.Second)
		for !a.ShowChannelEmail(w13Chan) {
			if time.Now().After(deadline) {
				t.Fatal("paid team with the grant: no emails field")
			}
			time.Sleep(20 * time.Millisecond)
		}
		if a.ChannelEmailUpgradePrompt(w13Chan) {
			t.Error("a paid team got the upgrade prompt")
		}
		if !a.ChannelEmailEnabledByOrg() {
			t.Error("off Grid the org check passes")
		}
		a.SetTeamPrefs(map[string]json.RawMessage{"disable_email_ingestion": json.RawMessage("true")})
		if a.ShowChannelEmail(w13Chan) {
			t.Error("disable_email_ingestion still shows it")
		}
		a.SetTeamPrefs(map[string]json.RawMessage{})
		a.setTeamPlan("", "")
		if a.ShowChannelEmail(w13Chan) || !a.ChannelEmailUpgradePrompt(w13Chan) {
			t.Error("free team: the upgrade prompt instead")
		}
		a.setTeamPlan("enterprise", "E0FAKE00001")
		if a.ChannelEmailEnabledByOrg() {
			t.Error("Grid without channel_email_addresses_enabled")
		}
		a.setEnterprisePrefs(map[string]json.RawMessage{"org_prefs": json.RawMessage(`{"channel_email_addresses_enabled":true}`)})
		if !a.ChannelEmailEnabledByOrg() {
			t.Error("Grid with the org pref")
		}
		if got := EmailCropBox(10, 20, 100, 230, 460, 500, 1000); got != "22,43,217" {
			t.Errorf("cropbox %q", got)
		}
		if got := EmailCropBox(10, 20, 36, 200, 100, 100, 50); got != "10,20,36" {
			t.Errorf("small image cropbox %q (scale at least 1)", got)
		}
	})

	t.Run("PostingSubtitle", func(t *testing.T) {
		member := PostingViewer{SelfID: "USELF", Enterprise: true}
		admin := PostingViewer{SelfID: "USELF", Enterprise: true, EnterpriseAdmin: true}
		ws := PostingViewer{SelfID: "USELF", WorkspaceAdmin: true}
		on := pv(`{"enabled":true}`)
		off := pv(`{"enabled":false}`)
		for _, c := range []struct {
			name               string
			p                  PostingPrefs
			v                  PostingViewer
			who                string
			thread, here, okay bool
		}{
			{"no type: everyone, replies on", PostingPrefs{WhoCanPost: pv(`{}`), AtHere: pv(`{}`), AtChannel: pv(`{}`)}, member, "ra", true, true, true},
			{"failed read: nothing", PostingPrefs{}, member, "", false, false, false},
			{"null value: nothing", PostingPrefs{WhoCanPost: pv(`null`)}, member, "", false, false, false},
			{"regular", PostingPrefs{WhoCanPost: pv(`{"type":["regular"]}`), CanThread: pv(`{"type":["ra"]}`), AtHere: off, AtChannel: off}, member, "regular", true, false, true},
			{"admin for a plain member reads multi", PostingPrefs{WhoCanPost: pv(`{"type":["admin"],"user":["USELF"]}`), AtHere: on, AtChannel: off}, member, "multi", false, true, true},
			{"admin with others", PostingPrefs{WhoCanPost: pv(`{"type":["admin"],"user":["U1"]}`), AtHere: on, AtChannel: on}, member, "admin_multi", false, true, true},
			{"owner with others", PostingPrefs{WhoCanPost: pv(`{"type":["owner"],"user":["U1"]}`), AtHere: on, AtChannel: on}, member, "owner_multi", false, true, true},
			{"org admin seen by an org admin", PostingPrefs{WhoCanPost: pv(`{"type":["org_admin"]}`), AtHere: on, AtChannel: on}, admin, "org_admin", false, true, true},
			{"owner on Grid reads org_admin", PostingPrefs{WhoCanPost: pv(`{"type":["owner"]}`), AtHere: on, AtChannel: on}, admin, "org_admin", false, true, true},
			{"org_admin off Grid reads admin", PostingPrefs{WhoCanPost: pv(`{"type":["org_admin"]}`), AtHere: on, AtChannel: on}, ws, "admin", false, true, true},
			{"can_thread all", PostingPrefs{WhoCanPost: pv(`{"type":["regular"]}`), CanThread: pv(`{"type":["all"]}`), AtHere: on, AtChannel: on}, member, "regular", true, true, true},
			{"can_thread admin", PostingPrefs{WhoCanPost: pv(`{}`), CanThread: pv(`{"type":["admin"]}`), AtHere: on, AtChannel: on}, member, "ra", false, true, true},
			{"mention read failed: on", PostingPrefs{WhoCanPost: pv(`{"type":["regular"]}`), AtHere: off}, member, "regular", false, true, true},
			{"enabled as a string isn't true", PostingPrefs{WhoCanPost: pv(`{"type":["regular"]}`), AtHere: pv(`{"enabled":"true"}`), AtChannel: off}, member, "regular", false, false, true},
		} {
			who, thread, here, ok := PostingSubtitle(c.p, c.v)
			if who != c.who || thread != c.thread || here != c.here || ok != c.okay {
				t.Errorf("%s: got %q thread=%v here=%v ok=%v, want %q %v %v %v", c.name, who, thread, here, ok, c.who, c.thread, c.here, c.okay)
			}
		}
		org := member
		org.OrgDefault = true
		if who, _, _, _ := PostingSubtitle(PostingPrefs{WhoCanPost: pv(`{}`)}, org); who != "org_admin" {
			t.Errorf("an org default channel without a type reads %q, want org_admin", who)
		}
	})

	t.Run("PostingFormState", func(t *testing.T) {
		member := PostingViewer{SelfID: "USELF", Enterprise: true}
		f := PostingFormState(PostingPrefs{WhoCanPost: pv(`{"type":["admin"],"user":["USELF","U1"]}`), CanThread: pv(`{"type":["ra"]}`),
			AtHere: pv(`{}`), AtChannel: pv(`{"enabled":false}`)}, member)
		if !f.OK || f.Who != "multi" || !slices.Equal(f.Users, []string{"USELF", "U1"}) || !f.CanThread || !f.AtHere {
			t.Errorf("admin plus people: %+v", f)
		}
		if f := PostingFormState(PostingPrefs{WhoCanPost: pv(`{"type":["admin"]}`)}, member); f.Who != "multi" || len(f.Users) != 0 {
			t.Errorf("admins only for a member who can't manage: %+v", f)
		}
		mgr := member
		mgr.ManagePerms = true
		if f := PostingFormState(PostingPrefs{WhoCanPost: pv(`{"type":["admin"]}`)}, mgr); f.Who != "admin" {
			t.Errorf("admins only for a manager: %+v", f)
		}
		if f := PostingFormState(PostingPrefs{WhoCanPost: pv(`{}`)}, member); f.Who != "ra" || !f.CanThread || !f.AtHere {
			t.Errorf("no type: %+v", f)
		}
		if f := PostingFormState(PostingPrefs{}, member); f.OK {
			t.Errorf("a failed read loaded the form: %+v", f)
		}
	})

	t.Run("PostingSavePrefs", func(t *testing.T) {
		member := PostingViewer{SelfID: "USELF", Enterprise: true}
		wsAdmin := PostingViewer{SelfID: "USELF", Enterprise: true, WorkspaceAdmin: true}
		orgShared := PostingViewer{SelfID: "USELF", Enterprise: true, OrgShared: true, EnterpriseAdmin: true}
		for _, c := range []struct {
			who          string
			picked       []string
			thread, here bool
			v            PostingViewer
			want         string
		}{
			{"ra", nil, true, true, member, `{"who_can_post":"type:ra","can_thread":"type:ra","enable_at_here":"true","enable_at_channel":"true"}`},
			{"regular", nil, false, false, member, `{"who_can_post":"type:regular","can_thread":"type:regular","enable_at_here":"false","enable_at_channel":"false"}`},
			{"admin", nil, false, true, wsAdmin, `{"who_can_post":"type:admin","can_thread":"type:admin","enable_at_here":"true","enable_at_channel":"true"}`},
			{"multi", []string{"U1", "U2"}, true, false, member, `{"who_can_post":"type:admin,user:U1,user:U2,user:USELF","can_thread":"type:ra","enable_at_here":"false","enable_at_channel":"false"}`},
			{"multi", []string{"USELF", "U1"}, false, false, member, `{"who_can_post":"type:admin,user:USELF,user:U1","can_thread":"type:admin,user:USELF,user:U1","enable_at_here":"false","enable_at_channel":"false"}`},
			{"org_admin", nil, false, true, orgShared, `{"who_can_post":"type:org_admin","can_thread":"type:org_admin","enable_at_here":"true","enable_at_channel":"true"}`},
		} {
			if got := PostingSavePrefs(c.who, c.picked, c.thread, c.here, c.v); got != c.want {
				t.Errorf("%s %v:\n got %s\nwant %s", c.who, c.picked, got, c.want)
			}
		}
	})

	t.Run("PostingPermsVisibility", func(t *testing.T) {
		base := PostingVisIn{Channel: true, Member: true}
		for _, c := range []struct {
			name     string
			mod      func(*PostingVisIn)
			show, ds bool
		}{
			{"a plain member", func(*PostingVisIn) {}, false, false},
			{"#general with MANAGE_CHANNEL_PERMISSIONS", func(i *PostingVisIn) { i.General, i.ManagePerms = true, true }, true, false},
			{"the feature and the posting grant", func(i *PostingVisIn) { i.FeatureAccess, i.ManagePosting, i.CanPost = true, true, true }, true, false},
			{"the posting grant but can't post", func(i *PostingVisIn) { i.FeatureAccess, i.ManagePosting = true, true }, false, false},
			{"org default needs an org admin", func(i *PostingVisIn) {
				i.FeatureAccess, i.ManagePosting, i.CanPost, i.OrgDefault = true, true, true, true
			}, false, false},
			{"hosted by another org", func(i *PostingVisIn) { i.General, i.ManagePerms, i.ExtSharedHosted = true, true, true }, false, false},
			{"a DM", func(i *PostingVisIn) { i.Channel, i.General, i.ManagePerms = false, true, true }, false, false},
			{"not a member, not an admin", func(i *PostingVisIn) { i.General, i.ManagePerms, i.Member = true, true, false }, true, true},
			{"Standard-plan upsell", func(i *PostingVisIn) { i.StandardPlan, i.UpsellTreatment = true, true }, true, true},
			{"upsell off during a trial", func(i *PostingVisIn) { i.StandardPlan, i.UpsellTreatment, i.TrialActive = true, true, true }, false, false},
		} {
			in := base
			c.mod(&in)
			got := PostingPermsVisibility(in)
			if got.Show != c.show || got.Show && got.Disabled != c.ds {
				t.Errorf("%s: %+v, want show=%v disabled=%v", c.name, got, c.show, c.ds)
			}
		}
	})

	t.Run("AppsResultRows", func(t *testing.T) {
		cats := []AppCategory{
			{ID: "Ai01", DisplayName: "Installed", Apps: []AppIndexEntry{{AppID: "A1", Name: "Polly"}, {AppID: "A2", Name: "Giphy"}}, NextCursor: "c2"},
			{ID: "Ai02", DisplayName: "Empty"},
			{ID: "Ai03", DisplayName: "Recommended", Apps: []AppIndexEntry{{AppID: "A3", Name: "Jira"}}},
		}
		var got []string
		for _, r := range AppsResultRows(cats) {
			switch r.Kind {
			case "category":
				got = append(got, "#"+r.Category.DisplayName)
			case "app":
				got = append(got, r.App.Name)
			default:
				got = append(got, r.Kind)
			}
		}
		if want := []string{"#Installed", "Polly", "Giphy", "#Recommended", "Jira", "loading"}; !slices.Equal(got, want) {
			t.Errorf("rows %v, want %v", got, want)
		}
		if e := (AppIndexEntry{Icons: map[string]string{"image_48": "u48"}}); e.Icon(72) != "u48" {
			t.Errorf("icon fallback %q", e.Icon(72))
		}
	})

	t.Run("AppsAddable", func(t *testing.T) {
		a, f := testApp(t)
		rows := []AppsBrowserRow{{Kind: "app", App: AppIndexEntry{AppID: "A1", BotUserID: "UB", Installed: true}},
			{Kind: "app", App: AppIndexEntry{AppID: "A2", BotUserID: "UC"}}}
		f.reply["membership"] = `{"ok":true,"members":[],"non_members":["UB"]}`
		got := a.AppsAddable(context.Background(), "C1", rows)
		if !got["UB"] || got["UC"] {
			t.Errorf("addable %v", got)
		}
	})

	t.Run("HistoryPreviewRows", func(t *testing.T) {
		loc := time.UTC
		day1 := time.Date(2026, 11, 10, 9, 0, 0, 0, loc).Unix()
		day2 := time.Date(2026, 11, 11, 9, 0, 0, 0, loc).Unix()
		ts := func(sec int64, n int) string { return itoa(sec+int64(n)) + ".000100" }
		msgs := []Message{
			{TS: ts(day1, 0), Text: "a"},
			{TS: ts(day1, 1), Text: "reply", ThreadTS: ts(day1, 0)},
			{TS: ts(day1, 2), Text: "broadcast", ThreadTS: ts(day1, 0), Broadcast: true},
			{TS: ts(day2, 0), Text: "b"},
			{TS: ts(day2, 1), Text: "orphan broadcast", ThreadTS: ts(day1-100, 0), Broadcast: true},
		}
		var got []string
		for _, r := range HistoryPreviewRows(msgs, "", loc) {
			if r.Kind == "message" {
				got = append(got, r.Msg.Text)
			} else {
				got = append(got, r.Kind)
			}
		}
		if want := []string{"day_divider", "a", "broadcast", "day_divider", "b"}; !slices.Equal(got, want) {
			t.Errorf("rows %v, want %v", got, want)
		}
		if rs := HistoryPreviewRows(msgs, itoa(day2), loc); len(rs) != 2 || rs[1].Msg.Text != "b" {
			t.Errorf("from day 2: %+v", rs)
		}
		var many []Message
		for i := 0; i < 250; i++ {
			many = append(many, Message{TS: itoa(day1+int64(i)) + ".000000"})
		}
		rs := HistoryPreviewRows(many, "", loc)
		if len(rs) != HistoryPreviewLimit+1 || rs[len(rs)-1].Kind != "more_messages" {
			t.Errorf("%d rows, last %q; want the cut at %d and more_messages", len(rs), rs[len(rs)-1].Kind, HistoryPreviewLimit)
		}
	})

	// HistoryOldest and HistoryPreview send fetchPreviewHistory's params.
	t.Run("HistoryPreviewCalls", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["conversations.history"] = `{"ok":true,"messages":[{"type":"message","ts":"1762790400.000200","user":"U1","text":"two"},` +
			`{"type":"message","ts":"1762790400.000100","user":"U1","text":"one"},{"type":"message","ts":"1762790400.000300","hidden":true}]}`
		old, err := a.HistoryOldest(context.Background(), "D1")
		if err != nil || old != "1762790400.000100" {
			t.Errorf("oldest %q %v", old, err)
		}
		if p := f.last("conversations.history"); p.Get("oldest") != HistoryFromBeginning || p.Get("limit") != "1" {
			t.Errorf("oldest params %v", p)
		}
		ms, err := a.HistoryPreview(context.Background(), "D1", "1762790400", HistoryPreviewLimit)
		if err != nil || len(ms) != 2 || ms[0].Text != "one" || ms[1].Text != "two" {
			t.Errorf("preview %+v %v", ms, err)
		}
		if p := f.last("conversations.history"); p.Get("oldest") != "1762790400" || p.Get("limit") != "200" || p.Get("inclusive") != "true" {
			t.Errorf("preview params %v", p)
		}
	})
}
