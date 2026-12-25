package core

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

func snapSection(a *App, id string) (Section, bool) {
	for _, s := range a.Snapshot().Sections {
		if s.ID == id {
			return s, true
		}
	}
	return Section{}, false
}

func channelSectionsPref(t *testing.T, fs *fakeslack.Server) map[string]map[string]any {
	t.Helper()
	v, _ := fs.Pref("channel_sections")
	s, _ := v.(string)
	out := map[string]map[string]any{}
	if s != "" {
		if err := json.Unmarshal([]byte(s), &out); err != nil {
			t.Fatalf("channel_sections %q: %v", s, err)
		}
	}
	return out
}

func TestSectionNameError(t *testing.T) {
	_, a := bootFake(t)
	for name, want := range map[string]string{
		"":                      SectionNameEmpty,
		"   ":                   SectionNameEmpty,
		strings.Repeat("x", 81): SectionNameTooLong,
		"ekm_access_denied":     SectionNameNotValid,
		"projects":              SectionNameTaken, // a custom section, any case
		" Channels ":            SectionNameTaken, // Slack's own names count
		"starred":               SectionNameTaken,
		"Launch":                "",
		strings.Repeat("y", 80): "",
	} {
		if got := a.SectionNameError(name, ""); got != want {
			t.Errorf("SectionNameError(%q) = %q, want %q", name, got, want)
		}
	}
	if got := a.SectionNameError("Projects", "L0FAKE02"); got != "" {
		t.Errorf("renaming Projects to itself: %q", got)
	}
	if SectionNameErrorText(SectionNameTaken) != "You already have a section with this name." || SectionNameErrorText(SectionNameEmpty) != "" {
		t.Error("error text")
	}
}

// Create (placed before the section whose menu opened it), rename, move
// conversations in (out of their old custom section), delete, undo.
func TestSectionLifecycle(t *testing.T) {
	fs, a := bootFake(t)
	ctx := context.Background()
	var forms = map[string][]url.Values{}
	fs.SetHook(func(m string, f url.Values) (any, bool) {
		if strings.HasPrefix(m, "users.channelSections.") {
			forms[m] = append(forms[m], f)
		}
		return nil, false
	})
	id, err := a.CreateSection(ctx, "Launch", ":rocket:", "L0FAKE02")
	if err != nil {
		t.Fatal(err)
	}
	f := forms["users.channelSections.create"][0]
	if f.Get("name") != "Launch" || f.Get("emoji") != ":rocket:" || f.Get("next_channel_section_id") != "L0FAKE02" {
		t.Errorf("create form %v", f)
	}
	var order []string
	for _, s := range a.Snapshot().Sections {
		order = append(order, s.ID)
	}
	i, j := slices.Index(order, id), slices.Index(order, "L0FAKE02")
	if i < 0 || j != i+1 {
		t.Errorf("new section at %d, Projects at %d: %v", i, j, order)
	}

	if err := a.RenameSection(ctx, id, "Liftoff", ":tada:"); err != nil {
		t.Fatal(err)
	}
	if f := forms["users.channelSections.set"][0]; f.Get("channel_section_id") != id || f.Get("name") != "Liftoff" || f.Get("emoji") != ":tada:" {
		t.Errorf("set form %v", f)
	}
	if s, _ := snapSection(a, id); s.Name != "Liftoff" || s.Emoji != ":tada:" {
		t.Errorf("renamed section %+v", s)
	}

	from, _ := snapSection(a, "L0FAKE03")
	if len(from.All) == 0 {
		t.Fatal("L0FAKE03 is empty")
	}
	ch := from.All[0]
	if a.OtherSectionOf(ch, id) != "L0FAKE03" {
		t.Errorf("OtherSectionOf(%s) = %q", ch, a.OtherSectionOf(ch, id))
	}
	if err := a.MoveToSection(ctx, id, []string{ch}, nil); err != nil {
		t.Fatal(err)
	}
	if s, _ := snapSection(a, id); !slices.Contains(s.All, ch) {
		t.Errorf("%s not in the new section: %v", ch, s.All)
	}
	if s, _ := snapSection(a, "L0FAKE03"); slices.Contains(s.All, ch) {
		t.Errorf("%s still in its old section", ch)
	}

	d, err := a.DeleteSection(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := snapSection(a, id); ok {
		t.Error("deleted section still listed")
	}
	if sectionOf(a.Snapshot(), ch) != "channels" {
		t.Errorf("%s went to %q after the delete, want channels", ch, sectionOf(a.Snapshot(), ch))
	}
	nid, err := a.UndoDeleteSection(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := snapSection(a, nid)
	if !ok || s.Name != "Liftoff" || !slices.Contains(s.All, ch) {
		t.Errorf("undo: %+v", s)
	}
	if _, err := a.DeleteSection(ctx, "LNOPE"); err != nil {
		t.Errorf("section_not_found should count as deleted: %v", err)
	}
}

func TestMuteMany(t *testing.T) {
	fs, a := bootFake(t)
	ctx := context.Background()
	var form url.Values
	fs.SetHook(func(m string, f url.Values) (any, bool) {
		if m == "users.prefs.setNotifications" {
			form = f
		}
		return nil, false
	})
	ids := fs.ChannelIDs()[:3]
	if err := a.MuteMany(ctx, ids, true); err != nil {
		t.Fatal(err)
	}
	if form.Get("name") != "muted" || form.Get("value") != "true" || form.Get("global") != "false" ||
		form.Get("channel_ids") != strings.Join(ids, ",") {
		t.Errorf("form %v", form)
	}
	for _, id := range ids {
		if c, _ := a.Conv(id); !c.Muted {
			t.Errorf("%s not muted", id)
		}
	}
	if err := a.MuteMany(ctx, ids, false); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if c, _ := a.Conv(id); c.Muted {
			t.Errorf("%s still muted", id)
		}
	}
}

func TestMarkManyRead(t *testing.T) {
	fs, a := bootFake(t)
	ctx := context.Background()
	var unread []string
	for _, c := range a.Snapshot().Convs {
		if cnt := a.Count(c.ID); cnt.Unread && c.Kind == "channel" {
			unread = append(unread, c.ID)
		}
	}
	if len(unread) < 2 {
		t.Fatalf("fake has %d unread channels", len(unread))
	}
	before := map[string]string{}
	for _, id := range unread {
		before[id] = a.Count(id).LastRead
	}
	prev, err := a.MarkManyRead(ctx, unread)
	if err != nil {
		t.Fatal(err)
	}
	if len(prev) != len(unread) {
		t.Errorf("marked %d of %d", len(prev), len(unread))
	}
	for _, id := range unread {
		if c := a.Count(id); c.Unread || c.Mentions != 0 {
			t.Errorf("%s still unread", id)
		}
		if fs.Marked(id) == "" {
			t.Errorf("no conversations.mark for %s", id)
		}
	}
	if err := a.UndoMarkRead(ctx, prev); err != nil {
		t.Fatal(err)
	}
	for _, id := range unread {
		if fs.Marked(id) != before[id] {
			t.Errorf("undo marked %s at %s, want %s", id, fs.Marked(id), before[id])
		}
	}
}

func TestSectionLink(t *testing.T) {
	fs, a := bootFake(t)
	u, err := a.SectionLink(context.Background(), "Projects", ":rocket:", []string{"C1", "C2"})
	if err != nil || !strings.Contains(u, "/section/") {
		t.Fatalf("link %q, %v", u, err)
	}
	f := fs.SectionLinks()[0]
	if f.Get("section_name") != "Projects" || f.Get("emoji") != ":rocket:" || f.Get("channels") != "C1,C2" {
		t.Errorf("createLink form %v", f)
	}
}

func fakeSectionHas(fs *fakeslack.Server, sec, ch string) bool {
	for _, s := range fs.Sections() {
		if s.ID == sec {
			return slices.Contains(s.Channels, ch)
		}
	}
	return false
}

// moveManyChannels: the custom sections' share of a move is one
// bulkUpdate, Starred's stars.add; a conversation both left and entered
// in one section moves nowhere; Undo sends the reverse.
func TestMoveMany(t *testing.T) {
	fs, a := bootFake(t)
	ctx := context.Background()
	var from []string
	for _, s := range fs.Sections() {
		if s.ID == "L0FAKE01" {
			from = append(from, s.Channels...)
		}
	}
	if len(from) < 3 {
		t.Fatalf("Hack Club holds %v", from)
	}
	ids := from[:2]
	mv, err := a.MoveMany(ctx, []SectionItems{{"L0FAKE03", ids}}, []SectionItems{{"L0FAKE01", ids}})
	if err != nil {
		t.Fatal(err)
	}
	if mv.Count != 2 || len(mv.Insert) != 1 || len(mv.Remove) != 1 {
		t.Errorf("move %+v", mv)
	}
	for _, id := range ids {
		if !fakeSectionHas(fs, "L0FAKE03", id) || fakeSectionHas(fs, "L0FAKE01", id) {
			t.Errorf("%s not moved into Events", id)
		}
	}
	if err := a.UndoSectionMove(ctx, mv); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if fakeSectionHas(fs, "L0FAKE03", id) || !fakeSectionHas(fs, "L0FAKE01", id) {
			t.Errorf("%s not back in Hack Club", id)
		}
	}

	// in and out of the same section: nothing moves
	same := from[2]
	mv, err = a.MoveMany(ctx, []SectionItems{{"L0FAKE01", []string{same}}}, []SectionItems{{"L0FAKE01", []string{same}}})
	if err != nil {
		t.Fatal(err)
	}
	if mv.Count != 0 || len(mv.Insert)+len(mv.Remove) != 0 {
		t.Errorf("an ignored movement moved: %+v", mv)
	}

	// into Starred: stars.add
	mv, err = a.MoveMany(ctx, []SectionItems{{"L0FAKE00", []string{same}}}, []SectionItems{{"L0FAKE01", []string{same}}})
	if err != nil {
		t.Fatal(err)
	}
	if !fs.Starred(same) || fakeSectionHas(fs, "L0FAKE01", same) || mv.Count != 1 || !slices.Equal(mv.Starred, []string{same}) {
		t.Errorf("into Starred: starred %v, still in Hack Club %v, move %+v", fs.Starred(same), fakeSectionHas(fs, "L0FAKE01", same), mv)
	}
}

// getChannelsThatCannotBeLeft: DMs and group DMs, #general and
// org-mandatory channels, archived, externally shared, record, huddle and
// meeting channels, and what the viewer isn't in stay out of a bulk leave.
func TestChannelsThatCannotBeLeft(t *testing.T) {
	_, a := bootFake(t)
	props := func(v map[string]any) json.RawMessage { b, _ := json.Marshal(v); return b }
	convs := []slack.Conversation{
		{ID: "C0LEAVEOK1", Name: "fine", IsChannel: true, IsMember: true},
		{ID: "G0LEAVEOK2", Name: "secret", IsGroup: true, IsPrivate: true, IsMember: true},
		{ID: "D0LEAVEDM1", IsIM: true, User: "U0SOMEONE", IsMember: true},
		{ID: "G0LEAVEMP1", IsMPIM: true, IsMember: true},
		{ID: "C0LEAVEGEN", Name: "general", IsChannel: true, IsGeneral: true, IsMember: true},
		{ID: "C0LEAVEMAN", Name: "everyone", IsChannel: true, IsOrgMandatory: true, IsMember: true},
		{ID: "C0LEAVEARC", Name: "old", IsChannel: true, IsArchived: true, IsMember: true},
		{ID: "C0LEAVEEXT", Name: "shared", IsChannel: true, IsExtShared: true, IsMember: true},
		{ID: "C0LEAVEREC", Name: "record", IsChannel: true, IsMember: true, Properties: props(map[string]any{"record_channel": map[string]any{"record_id": "AC:1"}})},
		{ID: "C0LEAVEHUD", Name: "huddle", IsChannel: true, IsMember: true, Properties: props(map[string]any{"huddles": map[string]any{"is_huddle_channel": true}})},
		{ID: "C0LEAVEMTG", Name: "mc:standup", IsChannel: true, IsMember: true},
	}
	var ids []string
	for _, c := range convs {
		a.S.PutConv(c)
		ids = append(ids, c.ID)
	}
	got := a.ChannelsThatCannotBeLeft(append(ids, "C0NOTMINE1"))
	want := []string{"D0LEAVEDM1", "G0LEAVEMP1", "C0LEAVEGEN", "C0LEAVEMAN", "C0LEAVEARC", "C0LEAVEEXT", "C0LEAVEREC", "C0LEAVEHUD", "C0LEAVEMTG", "C0NOTMINE1"}
	if !slices.Equal(got, want) {
		t.Errorf("can't be left:\n got %v\nwant %v", got, want)
	}
	// a restricted guest can't leave a public channel
	a.S.Self.IsRestricted = true
	if got := a.ChannelsThatCannotBeLeft([]string{"C0LEAVEOK1", "G0LEAVEOK2"}); !slices.Equal(got, []string{"C0LEAVEOK1"}) {
		t.Errorf("restricted guest: %v, want the public channel", got)
	}
}

// leaveChannelsInBulk: one conversations.bulkLeave with the ids
// comma-joined; the channels leave the member set.
func TestLeaveChannelsBulk(t *testing.T) {
	fs, a := bootFake(t)
	ctx := context.Background()
	ids := fs.ChannelIDs()[1:3]
	for _, id := range ids {
		if c, ok := a.Conv(id); !ok || c.Preview {
			t.Fatalf("%s isn't a member channel", id)
		}
	}
	if err := a.LeaveChannelsBulk(ctx, ids); err != nil {
		t.Fatal(err)
	}
	calls := fs.BulkLeaveCalls()
	if len(calls) != 1 || !slices.Equal(calls[0], ids) {
		t.Fatalf("bulkLeave calls %v, want one with %v", calls, ids)
	}
	for _, id := range ids {
		if _, ok := a.S.Conv(id); ok {
			t.Errorf("%s is still a member", id)
		}
	}
}

// FlagMessageDialog's submit is moderation.flags.create: a message flag
// (type message) or a channel detail's (type channel_details with
// channel_details_flagged, JSON-encoded).
func TestFlagContentCall(t *testing.T) {
	a, f := testApp(t)
	f.reply["moderation.flags.create"] = `{"ok":true}`
	if err := a.FlagContent(context.Background(), "C1", "1700000000.000100", "", "spam in a synthetic test"); err != nil {
		t.Fatal(err)
	}
	p := f.last("moderation.flags.create")
	if p.Get("channel_id") != "C1" || p.Get("item_id") != "1700000000.000100" || p.Get("type") != "message" ||
		p.Get("reason") != "spam in a synthetic test" || p.Has("channel_details_flagged") {
		t.Errorf("message flag %v", p)
	}
	if err := a.FlagContent(context.Background(), "C1", "1700000000.000200", "channel_topic", "a synthetic reason"); err != nil {
		t.Fatal(err)
	}
	p = f.last("moderation.flags.create")
	if p.Get("type") != "channel_details" || p.Get("channel_details_flagged") != `["channel_topic"]` {
		t.Errorf("channel details flag %v", p)
	}
	f.reply["moderation.flags.create"] = `{"ok":false,"error":"invalid_arguments"}`
	if err := a.FlagContent(context.Background(), "C1", "1700000000.000300", "", "x"); err == nil {
		t.Error("an error answer isn't an error")
	}
}

// The flag row's gate: the org's locked content_review_enabled (0vTf
// isContentReviewEnabled: truthy), on an Enterprise team or workspace.
func TestContentReviewEnabled(t *testing.T) {
	a, f := testApp(t)
	if a.ContentReviewEnabled() {
		t.Error("on before enterprise.prefs.get")
	}
	for _, c := range []struct {
		locked string
		want   bool
	}{{`{"content_review_enabled":true}`, true}, {`{"content_review_enabled":false}`, false}, {`{}`, false},
		{`{"content_review_enabled":null}`, false}, {`{"content_review_enabled":0}`, false}} {
		f.reply["enterprise.prefs.get"] = `{"ok":true,"org_prefs":{},"locked_prefs":` + c.locked + `}`
		if err := a.LoadEnterprisePrefs(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := a.ContentReviewEnabled(); got != c.want {
			t.Errorf("%s: %v", c.locked, got)
		}
	}
	f.reply["enterprise.prefs.get"] = `{"ok":true,"locked_prefs":{"flag_message_custom_link":"https://example.com/policy"}}`
	if err := a.LoadEnterprisePrefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a.FlagCustomLink() != "https://example.com/policy" {
		t.Errorf("custom link %q", a.FlagCustomLink())
	}
	if a.EnterpriseTeam() {
		t.Error("a workspace with no enterprise is no Enterprise team")
	}
	a.C.Creds.EnterpriseID = "E1"
	if !a.EnterpriseTeam() || a.EnterpriseID() != "E1" {
		t.Error("a Grid workspace is")
	}
}

// The trigger previews store (EXgk): workflows.triggers.preview with the
// ids comma-joined; previews and errors kept for TriggerPreview.
func TestTriggerPreviewsStore(t *testing.T) {
	a, f := testApp(t)
	ix := a.Interactive()
	if _, ok := ix.TriggerPreview("Ft1"); ok {
		t.Fatal("a preview before the fetch")
	}
	f.reply["workflows.triggers.preview"] = `{"ok":true,"triggers":[{"id":"Ft1","type":"shortcut","name":"Run deploy",` +
		`"workflow":{"id":"Fn1","workflow_id":"Wf1","title":"Deploy"}},{"id":"Ft9","error":"access_denied"}]}`
	ts, err := ix.TriggerPreviews(context.Background(), "Ft1", "Ft9")
	if err != nil || len(ts) != 2 {
		t.Fatalf("previews %+v %v", ts, err)
	}
	if p := f.last("workflows.triggers.preview"); p.Get("trigger_ids") != "Ft1,Ft9" {
		t.Errorf("params %v", p)
	}
	if p, ok := ix.TriggerPreview("Ft1"); !ok || p.WorkflowID != "Wf1" || p.Error != "" {
		t.Errorf("Ft1 %+v", p)
	}
	if p, ok := ix.TriggerPreview("Ft9"); !ok || p.Error != "access_denied" {
		t.Errorf("Ft9 %+v", p)
	}
	if _, ok := ix.Trigger("Ft9"); ok {
		t.Error("an access_denied preview joined the triggers")
	}
}

// The workflow details view's data: workflow_details' steps and
// collaborators from workflows.triggers.info, the workflow from
// functions.workflows.get (switch cases with their expression and
// colour, loops' steps).
func TestWorkflowDetailsData(t *testing.T) {
	a, f := testApp(t)
	ix := a.Interactive()
	steps := `[{"id":"s1","function":{"callback_id":"open_form","title":"Collect","type":"builtin"}},` +
		`{"id":"s2","type":"switch","function":{"callback_id":"switch_step","title":"Check"},"steps":[` +
		`{"id":"s2a","expression":{"op":"eq"},"display_config":{"color":"jade"},"steps":[{"id":"s2a1","function":{"callback_id":"send_message","title":"Announce"}}]},` +
		`{"id":"s2b","steps":[{"id":"s2b1","function":{"callback_id":"send_dm","title":"Ask"}}]}]},` +
		`{"id":"s3","type":"loop","steps":[{"id":"s3a","function":{"callback_id":"add_pin","title":"Pin","type":"app","app_id":"A9"}}]}]`
	f.reply["workflows.triggers.info"] = `{"ok":true,"trigger":{"id":"Ft1","type":"shortcut","name":"Run deploy","shortcut_url":"https://slack.com/shortcuts/Ft1/aa",` +
		`"workflow":{"workflow_id":"Wf1","app":{"id":"A1","is_workflow_app":true}},` +
		`"workflow_details":{"is_published":true,"bot_user_id":"UWF1","collaborators":["U1","U2"],"steps":` + steps + `}}}`
	tr, err := ix.TriggerInfo(context.Background(), "Ft1")
	if err != nil {
		t.Fatal(err)
	}
	if !tr.IsWorkflowApp || len(tr.Collaborators) != 2 || len(tr.Steps) != 3 {
		t.Fatalf("trigger %+v", tr)
	}
	sw := tr.Steps[1]
	if sw.Type != "switch" || len(sw.Steps) != 2 || !sw.Steps[0].Expression || sw.Steps[0].Color != "jade" || sw.Steps[1].Expression ||
		sw.Steps[0].Steps[0].CallbackID != "send_message" || sw.Steps[0].Steps[0].Title != "Announce" {
		t.Errorf("switch %+v", sw)
	}
	if lp := tr.Steps[2]; lp.Type != "loop" || len(lp.Steps) != 1 || lp.Steps[0].AppID != "A9" || lp.Steps[0].FuncType != "app" {
		t.Errorf("loop %+v", lp)
	}
	f.reply["functions.workflows.get"] = `{"ok":true,"workflow":{"id":"Wf1","title":"Deploy","description":"Ship it","is_published":false,` +
		`"bot_user_id":"UWF1","collaborators":["U1"],"icons":{"image_96":"https://img.example/96.png"},"steps":` + steps + `}}`
	w, err := ix.Workflow(context.Background(), "Wf1")
	if err != nil {
		t.Fatal(err)
	}
	if p := f.last("functions.workflows.get"); p.Get("workflow_id") != "Wf1" {
		t.Errorf("params %v", p)
	}
	if w.Title != "Deploy" || w.Description != "Ship it" || w.Published || len(w.Collaborators) != 1 || len(w.Steps) != 3 || w.Icon != "https://img.example/96.png" {
		t.Errorf("workflow %+v", w)
	}
	if c := FlexpaneTripContext(""); c.Location() != "flexpane" || c["channel_id"] != nil {
		t.Errorf("trip context %v", c)
	}
}

// The share dialog's Save Draft before a pick: a draft with destinations
// [] (no channel needed), and still none without NoDestination.
func TestSaveDraftNoDestination(t *testing.T) {
	a, f := testApp(t)
	f.reply["drafts.create"] = `{"ok":true,"draft":{"id":"Dr1","destinations":[]}}`
	if _, err := a.SaveDraft(context.Background(), DraftOpts{Text: "x"}); err == nil {
		t.Error("a draft without a destination or NoDestination")
	}
	d, err := a.SaveDraft(context.Background(), DraftOpts{NoDestination: true, Text: "synthetic forward"})
	if err != nil {
		t.Fatal(err)
	}
	if p := f.last("drafts.create"); p.Get("destinations") != "[]" {
		t.Errorf("destinations %q", p.Get("destinations"))
	}
	if d.ID != "Dr1" || d.Channel != "" {
		t.Errorf("draft %+v", d)
	}
}

func tempMutePrefs(exp int64) map[string]json.RawMessage {
	anp, _ := json.Marshal(map[string]any{"channels": map[string]any{
		"C1": map[string]any{"temp_mute_expiration_ts": strconv.FormatInt(exp, 10)},
		"C9": map[string]any{"muted": true},
	}})
	s, _ := json.Marshal(string(anp))
	return map[string]json.RawMessage{"all_notifications_prefs": s}
}

// getDayOfWeekDndEndTime: a custom schedule's partial day ends at its
// dnd_before_<day>, every other day at dnd_end_hour.
func TestDNDEndHour(t *testing.T) {
	a := rulesApp(t, store.Prefs{})
	q := func(s string) json.RawMessage { b, _ := json.Marshal(s); return b }
	a.installPrefs(map[string]json.RawMessage{"dnd_end_hour": q("08:30"), "dnd_days": q("custom"),
		"dnd_enabled_tuesday": q("partial"), "dnd_before_tuesday": q("10:15"), "dnd_enabled_monday": q("full")})
	if got := a.DNDEndHour(time.Tuesday); got != "10:15" {
		t.Errorf("Tuesday %q", got)
	}
	if got := a.DNDEndHour(time.Monday); got != "08:30" {
		t.Errorf("Monday %q", got)
	}
}

func TestMoveManySections(t *testing.T) {
	// Filter: a section's "sidebar" value goes into channel_sections; the
	// first one that differs from the global behavior pins every section and
	// switches sidebar_behavior to Custom by section (setChannelSectionPrefByApi).
	// Stale section ids are dropped.
	t.Run("SetSectionPrefFilter", func(t *testing.T) {
		fs, a := bootFake(t)
		ctx := context.Background()
		fs.SetPrefs(map[string]any{"channel_sections": `{"LGONE":{"sidebar":"hid"}}`})
		if _, err := a.RefreshPrefs(ctx); err != nil {
			t.Fatal(err)
		}
		if err := a.SetSectionPref(ctx, "L0FAKE01", "sidebar", "hid"); err != nil {
			t.Fatal(err)
		}
		if v, _ := fs.Pref("sidebar_behavior"); v != "hide_read_channels_unless_starred" {
			t.Errorf("sidebar_behavior = %v, want Custom by section", v)
		}
		p := channelSectionsPref(t, fs)
		if p["L0FAKE01"]["sidebar"] != "hid" {
			t.Errorf("L0FAKE01 = %v", p["L0FAKE01"])
		}
		for _, id := range []string{"L0FAKE00", "L0FAKE02", "L0FAKECH", "L0FAKEDM"} {
			if p[id]["sidebar"] != "all" {
				t.Errorf("%s pinned to %v, want its old filter all", id, p[id]["sidebar"])
			}
		}
		if _, ok := p["LGONE"]; ok {
			t.Error("a deleted section's prefs survived")
		}
		sec, _ := snapSection(a, "L0FAKE01")
		if sec.Filter != "hid" {
			t.Errorf("filter %q, want hid", sec.Filter)
		}
		if len(sec.All) == 0 || len(sec.Channels)+len(sec.HiddenRead)+len(sec.HiddenMuted)+len(sec.HiddenUnread)+len(sec.HiddenDormant) != len(sec.All) {
			t.Errorf("rows %d + hidden read %d muted %d unread %d dormant %d != all %d", len(sec.Channels), len(sec.HiddenRead),
				len(sec.HiddenMuted), len(sec.HiddenUnread), len(sec.HiddenDormant), len(sec.All))
		}
		for _, id := range sec.Channels {
			if c := a.Count(id); !c.Unread && c.Mentions == 0 {
				t.Errorf("read %s still shows under Unreads", id)
			}
		}
		if len(sec.HiddenRead) == 0 {
			t.Error("nothing listed as hidden read")
		}
		// another section keeps showing everything
		if s2, _ := snapSection(a, "L0FAKE02"); s2.Filter != "all" {
			t.Errorf("L0FAKE02 filter %q after the switch", s2.Filter)
		}
	})

	// Sort on its own (equal filters) leaves sidebar_behavior alone.
	t.Run("SetSectionPrefSort", func(t *testing.T) {
		fs, a := bootFake(t)
		ctx := context.Background()
		if err := a.SetSectionPref(ctx, "L0FAKE02", "sort", "recent"); err != nil {
			t.Fatal(err)
		}
		if v, _ := fs.Pref("sidebar_behavior"); v != "" {
			t.Errorf("sidebar_behavior = %v", v)
		}
		if p := channelSectionsPref(t, fs); p["L0FAKE02"]["sort"] != "recent" || len(p) != 1 {
			t.Errorf("channel_sections %v", p)
		}
		if sec, _ := snapSection(a, "L0FAKE02"); sec.Sort != "recent" {
			t.Errorf("sort %q", sec.Sort)
		}
		if sec, _ := snapSection(a, "L0FAKE03"); sec.Sort != "default" {
			t.Errorf("other section sort %q", sec.Sort)
		}
	})
}

func TestSections(t *testing.T) {
	// A section's collapsed state is the account's channel_sections "c"
	// (setChannelSectionCollapsed, hJIH): read from users.prefs, written back
	// with users.prefs.set after the debounce, and live on pref_change.
	t.Run("SectionCollapsedSyncsWithAccount", func(t *testing.T) {
		fs, a := bootFake(t)
		old := SectionCollapseDelay
		SectionCollapseDelay = time.Hour // the test flushes
		t.Cleanup(func() { SectionCollapseDelay = old })

		var mu sync.Mutex
		var sets []url.Values
		fs.SetHook(func(method string, f url.Values) (any, bool) {
			if method == "users.prefs.set" && f.Get("name") == "channel_sections" {
				mu.Lock()
				sets = append(sets, f)
				mu.Unlock()
			}
			return nil, false
		})
		collapsed := func(id string) bool { return a.sectionCollapsed(slack.Section{ID: id}) }
		prefChange := func() {
			a.handleNow(t, slack.Event{Type: "pref_change", Raw: json.RawMessage(`{"type":"pref_change","name":"channel_sections"}`)})
		}

		// read: another client collapsed L0FAKE01 (its Filter value kept)
		fs.SetPrefs(map[string]any{"channel_sections": `{"L0FAKE01":{"c":"1","sidebar":"hid"}}`})
		prefChange()
		if !collapsed("L0FAKE01") || collapsed("L0FAKE02") {
			t.Fatalf("after pref_change: L0FAKE01 %v, L0FAKE02 %v; want true, false", collapsed("L0FAKE01"), collapsed("L0FAKE02"))
		}

		// write: the local pref changes at once, the account after the debounce
		a.SetSectionCollapsed([]string{"L0FAKE01"}, false)
		a.SetSectionCollapsed([]string{"L0FAKE02"}, true)
		if collapsed("L0FAKE01") || !collapsed("L0FAKE02") {
			t.Fatal("local state didn't follow SetSectionCollapsed")
		}
		mu.Lock()
		n := len(sets)
		mu.Unlock()
		if n != 0 {
			t.Fatalf("%d users.prefs.set before the debounce ended", n)
		}
		// a reload while the write waits keeps the local object
		prefChange()
		if collapsed("L0FAKE01") || !collapsed("L0FAKE02") {
			t.Fatal("pref_change during the debounce undid the local toggle")
		}

		a.FlushSectionCollapsed()
		mu.Lock()
		got := sets
		mu.Unlock()
		if len(got) != 1 {
			t.Fatalf("%d users.prefs.set, want 1 (the debounce sends the last object once)", len(got))
		}
		if f := got[0]; f.Get("name") != "channel_sections" || f.Get("reason") != "set_channel_section_collapse_in_home_sidebar" {
			t.Errorf("users.prefs.set %v", f)
		}
		p := channelSectionsPref(t, fs)
		if p["L0FAKE01"]["c"] != "0" || p["L0FAKE01"]["sidebar"] != "hid" || p["L0FAKE02"]["c"] != "1" {
			t.Errorf("account channel_sections %v; want L0FAKE01 c 0 (sidebar hid kept), L0FAKE02 c 1", p)
		}
		a.FlushSectionCollapsed() // nothing pending: no second write
		mu.Lock()
		n = len(sets)
		mu.Unlock()
		if n != 1 {
			t.Errorf("%d users.prefs.set after a second flush, want 1", n)
		}

		// live: the account changes again elsewhere
		fs.SetPrefs(map[string]any{"channel_sections": `{"L0FAKE01":{"c":"1"},"L0FAKE02":{"c":"0"}}`})
		prefChange()
		if !collapsed("L0FAKE01") || collapsed("L0FAKE02") {
			t.Error("pref_change after the write didn't apply the account's state")
		}
	})

	// The debounce fires on its own after SectionCollapseDelay.
	t.Run("SectionCollapsedDebounceFires", func(t *testing.T) {
		fs, a := bootFake(t)
		old := SectionCollapseDelay
		SectionCollapseDelay = 20 * time.Millisecond
		t.Cleanup(func() { SectionCollapseDelay = old })
		a.SetSectionCollapsed([]string{"L0FAKE03"}, true)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if channelSectionsPref(t, fs)["L0FAKE03"]["c"] == "1" {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("channel_sections never got L0FAKE03 c 1: %v", channelSectionsPref(t, fs))
	})
}

func TestTempMuteSections(t *testing.T) {
	// kickOffTempMuteTimer waits for the next expiration, but no less than
	// 15 s and no more than 5 minutes.
	t.Run("TempMuteTimerClamp", func(t *testing.T) {
		for _, c := range []struct {
			next, now int64
			want      time.Duration
		}{
			{1000 + 60, 1000, 60 * time.Second},
			{1000 + 3, 1000, 15 * time.Second},
			{1000 + 3600, 1000, 300 * time.Second},
		} {
			if got := tempMuteWait(c.next, c.now); got != c.want {
				t.Errorf("tempMuteWait(+%d) = %v, want %v", c.next-c.now, got, c.want)
			}
		}
	})

	// updateMutedChannelsFromPref: under temp_mute a channel whose
	// temp_mute_expiration_ts is ahead is muted; without it, or once it has
	// passed, it isn't. Changing temp_mute's group re-reads them.
	t.Run("TempMuteMutes", func(t *testing.T) {
		a := rulesApp(t, store.Prefs{})
		a.setExperiments(map[string]string{"temp_mute": "on"})
		a.installPrefs(tempMutePrefs(time.Now().Unix() + 3600))
		muted := func(id string) bool {
			a.S.RLock()
			defer a.S.RUnlock()
			return a.S.Muted[id]
		}
		if !muted("C1") || !muted("C9") {
			t.Fatalf("temp_mute on: C1 %v C9 %v", muted("C1"), muted("C9"))
		}
		a.mu.Lock()
		armed := a.tempMuteTimer != nil
		a.mu.Unlock()
		if !armed {
			t.Error("no timer for the expiration")
		}
		a.SetExperimentGroup("temp_mute", "off")
		if muted("C1") || !muted("C9") {
			t.Errorf("temp_mute off: C1 %v C9 %v", muted("C1"), muted("C9"))
		}
		a.ClearExperimentGroup("temp_mute")
		if !muted("C1") {
			t.Error("temp_mute back on: C1 isn't muted")
		}
		a.installPrefs(tempMutePrefs(time.Now().Unix() - 10)) // ran out
		if muted("C1") {
			t.Error("an expired temporary mute still mutes")
		}
	})
}
