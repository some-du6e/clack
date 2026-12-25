package popups

import (
	"encoding/json"
	"fmt"
	"image"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
)

// aacEnv is pfEnv with the viewer in three channels (#launches, where
// the app isn't, #builds and the private #plans) and the app's DM, the
// fake answering channels/membership and conversations.invite (invite
// errors from fail), and CurrentView on #launches.
func aacEnv(t *testing.T, fail map[string]string) (*tzHost, *pfCalls) {
	t.Helper()
	h, fs := pfEnv(t)
	for _, c := range []slack.Conversation{
		{ID: "C0LAUNCH", Name: "launches", IsChannel: true, IsMember: true},
		{ID: "C0BUILDS", Name: "builds", IsChannel: true, IsMember: true},
		{ID: "G0PLANS", Name: "plans", IsGroup: true, IsPrivate: true, IsMember: true},
		{ID: "D0APPDM", IsIM: true, User: fakeslack.AppUserID},
	} {
		h.a.S.PutConv(c)
	}
	calls := &pfCalls{}
	fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
		if !strings.HasSuffix(method, "channels/membership") {
			return nil, false
		}
		var ch string
		_ = json.Unmarshal(body["channel"], &ch)
		calls.add("channels/membership", url.Values{"channel": {ch}})
		if ch == "C0BUILDS" {
			return map[string]any{"ok": true, "members": []string{fakeslack.AppUserID}}, true
		}
		return map[string]any{"ok": true, "non_members": []string{fakeslack.AppUserID}}, true
	})
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "conversations.invite" {
			return nil, false
		}
		calls.add(method, f)
		if code, ok := fail[f.Get("channel")]; ok {
			return map[string]any{"ok": false, "error": code}, true
		}
		return map[string]any{"ok": true, "channel": map[string]any{"id": f.Get("channel")}}, true
	})
	aacView(t, "C0LAUNCH", "")
	return h, calls
}

// aacView points CurrentView at ch (an app DM's tab).
func aacView(t *testing.T, ch, tab string) {
	prev := CurrentView
	t.Cleanup(func() { CurrentView = prev })
	CurrentView = func() (string, string) { return ch, tab }
}

// aacDetails opens App details for the fake's app and waits for its card
// and the current channel's membership.
func aacDetails(t *testing.T, h *tzHost) (*AppDetailsView, core.AppCard) {
	t.Helper()
	v := NewAppDetailsView(h, fakeslack.AppUserID, "")
	draw := func() []string {
		return pfFrame(t, h.th, image.Pt(420, 760), "", func(gtx layout.Context) { v.Layout(gtx) })
	}
	draw()
	pfUntil(t, "the app card", func() bool { _, ok := v.Card(); return ok })
	draw()
	c, _ := v.Card()
	pfUntil(t, "the membership", func() bool { return v.facts(c).membership != adMemberUnknown })
	return v, c
}

func aacLabels(items []MenuItem) []string {
	var out []string
	for _, it := range items {
		if !it.Separator {
			out = append(out, it.Label)
		}
	}
	return out
}

func aacName(h *tzHost) string {
	u, _ := lookupUser(h, fakeslack.AppUserID)
	return pfMemberName(u)
}

func TestDialogs(t *testing.T) {
	t.Run("appDetailsAddToChannelLikeSlack", testAppDetailsAddToChannelLikeSlack)
	t.Run("addAgentToChannelsModal", testAddAgentToChannelsModal)
	t.Run("addAgentToChannelsCap", testAddAgentToChannelsCap)
	t.Run("appDetailsAddToChannelOff", testAppDetailsAddToChannelOff)
	t.Run("fileIsTheLastContent", testFileIsTheLastContent)
	t.Run("removeMemberText", testRemoveMemberText)
	t.Run("removeMemberErrors", testRemoveMemberErrors)
	t.Run("renameChannelModal", testRenameChannelModal)
	t.Run("archiveChannelModal", testArchiveChannelModal)
	t.Run("userFeedbackModal", testUserFeedbackModal)
	t.Run("userFeedbackModalFailures", testUserFeedbackModalFailures)
	t.Run("userFeedbackHelpOption", testUserFeedbackHelpOption)
}

// flexpane_content_parity on (the account's group): App details opened
// from a channel the app isn't in has getAppPrimaryActions' Add to
// Channel as its main button, a skeleton while the membership is asked;
// the overflow has Message and no Add to channel; the button opens
// AddAgentToChannelsModal with the channel picked. From a channel the app
// is in, the button is Message and the overflow's Add to channel opens
// the modal with nothing picked.
func testAppDetailsAddToChannelLikeSlack(t *testing.T) {
	h, calls := aacEnv(t, nil)
	v := NewAppDetailsView(h, fakeslack.AppUserID, "")
	draw := func(shot string) []string {
		return pfFrame(t, h.th, image.Pt(420, 760), shot, func(gtx layout.Context) { v.Layout(gtx) })
	}
	draw("")
	pfUntil(t, "the app card", func() bool { _, ok := v.Card(); return ok })
	x := draw("")
	if c, _ := v.Card(); v.memCh == "" && adPrimary(v.facts(c)) != adMainLoading {
		t.Errorf("membership unanswered: main %d, want the skeleton", adPrimary(v.facts(c)))
	}
	if v.memCh == "" && (hasText(x, "Message") || hasText(x, "Add to Channel")) {
		t.Errorf("a label over the skeleton: %q", x)
	}
	pfUntil(t, "the membership", func() bool { return v.memCh != "" })
	x = draw("app-details-add-to-channel")
	if !hasText(x, "Add to Channel") || hasText(x, "Message") {
		t.Fatalf("main button: %q", x)
	}
	if got := calls.get("channels/membership"); len(got) != 1 || got[0].Get("channel") != "C0LAUNCH" {
		t.Errorf("membership asks: %v", got)
	}
	c, _ := v.Card()
	f := v.facts(c)
	if !f.parity || !f.canAdd || !f.canInviteCurrent || f.membership != adMemberNonMember || f.prefill() != "C0LAUNCH" {
		t.Errorf("facts %+v", f)
	}
	labels := aacLabels(v.overflow(c))
	if !slices.Contains(labels, "Message") || slices.Contains(labels, "Add to channel") {
		t.Errorf("overflow %q: want Message, no Add to channel", labels)
	}
	n := h.shownCount()
	v.mainAction(c)
	if h.shownCount() != n+1 {
		t.Fatal("Add to Channel opened nothing")
	}
	h.mu.Lock()
	m, ok := h.shown[len(h.shown)-1].(*Modal)
	h.mu.Unlock()
	if want := "Add " + aacName(h) + " to channels"; !ok || m.Title() != want {
		t.Fatalf("opened %T, want the %q modal", h.shown[len(h.shown)-1], want)
	}

	// a channel the app is in: Message; the overflow's item has no prefill
	aacView(t, "C0BUILDS", "")
	v2, c2 := aacDetails(t, h)
	if main := adPrimary(v2.facts(c2)); main != adMainMessage {
		t.Errorf("app in the channel: main %d, want Message", main)
	}
	labels = aacLabels(v2.overflow(c2))
	if !slices.Contains(labels, "Add to channel") || slices.Contains(labels, "Message") {
		t.Errorf("overflow %q: want Add to channel, no Message", labels)
	}
	if p := v2.facts(c2).prefill(); p != "" {
		t.Errorf("prefill %q for a channel the app is in", p)
	}

	// the app's own DM on its Messages tab: offersMessage drops, so the
	// button is Add to Channel; on Home it's Message again
	aacView(t, "D0APPDM", "messages")
	v3, c3 := aacDetails(t, h)
	if f := v3.facts(c3); !f.ownDM || f.offersMessage || adPrimary(f) != adMainAddToChannel {
		t.Errorf("own DM, Messages tab: %+v main %d", f, adPrimary(f))
	}
	aacView(t, "D0APPDM", "home")
	if f := v3.facts(c3); f.offersAppHome || adPrimary(f) != adMainMessage {
		t.Errorf("own DM, Home tab: %+v main %d", f, adPrimary(f))
	}
}

// AddAgentToChannelsModal: the options (bD9l dX, by name), the prefill,
// Add's invites, the toast and the close; a failure keeps the modal with
// buildFailureMessage and only the failed channel picked.
func testAddAgentToChannelsModal(t *testing.T) {
	h, calls := aacEnv(t, map[string]string{"C0BUILDS": "already_in_channel", "G0PLANS": "cant_invite_app_user"})
	name := aacName(h)
	d := OpenAddAgentToChannels(h, fakeslack.AppUserID, "C0LAUNCH")
	var opts []string
	for _, o := range d.Options() {
		opts = append(opts, o.ID)
	}
	if !slices.Equal(opts, []string{"C0BUILDS", "C0LAUNCH", "G0PLANS"}) {
		t.Errorf("options %v", opts)
	}
	if !slices.Equal(d.Picked(), []string{"C0LAUNCH"}) {
		t.Errorf("prefill %v", d.Picked())
	}
	x := pfFrame(t, h.th, image.Pt(1000, 700), "add-agent-to-channels", func(gtx layout.Context) { d.Modal().Layout(gtx) })
	for _, s := range []string{"Add " + name + " to channels", "Cancel", "Add", "launches"} {
		if !hasText(x, s) {
			t.Errorf("modal: %q not drawn in %q", s, x)
		}
	}
	d.Pick("C0BUILDS")
	d.submit()
	pfUntil(t, "the invites", func() bool { return !d.busy })
	if got := calls.get("conversations.invite"); len(got) != 2 {
		t.Fatalf("invites %v", got)
	}
	if ts := h.toastList(); len(ts) != 1 || ts[0] != "Added "+name+" to 1 channel." {
		t.Errorf("toasts %q", ts)
	}
	if !d.Modal().Dismissed() {
		t.Error("no failures, the modal stayed")
	}

	// a failure: the error, the failed channel left picked
	d = OpenAddAgentToChannels(h, fakeslack.AppUserID, "")
	d.Pick("G0PLANS")
	d.Pick("C0BUILDS")
	d.submit()
	pfUntil(t, "the invites", func() bool { return !d.busy })
	if d.Modal().Dismissed() {
		t.Fatal("a failure closed the modal")
	}
	if want := "Can’t add " + name + " to #plans. " + name + " isn’t allowed in that channel."; d.Error() != want {
		t.Errorf("error %q, want %q", d.Error(), want)
	}
	if !slices.Equal(d.Picked(), []string{"G0PLANS"}) {
		t.Errorf("picked after the failure %v", d.Picked())
	}
	if ts := h.toastList(); len(ts) != 2 || ts[1] != name+" is already in that channel." {
		t.Errorf("toasts %q", ts)
	}
	x = pfFrame(t, h.th, image.Pt(1000, 700), "add-agent-to-channels-error", func(gtx layout.Context) { d.Modal().Layout(gtx) })
	if !hasText(x, d.Error()) && !slices.ContainsFunc(x, func(s string) bool { return strings.Contains(s, "allowed") }) {
		t.Errorf("the error isn't drawn: %q", x)
	}

	// several reasons read as "other"; two channels, "those channels"
	two := []core.AddToChannelFailure{{Channel: "C1", Reason: core.AddToChannelNotInWorkspace}, {Channel: "C2", Reason: core.AddToChannelNotInWorkspace}}
	if got, want := aacFailureMessage(name, two, []string{"#a", "#b"}),
		"Can’t add "+name+" to #a and #b. A Slack admin hasn’t added "+name+" to the workspace for those channels yet."; got != want {
		t.Errorf("not in workspace: %q, want %q", got, want)
	}
	mixed := []core.AddToChannelFailure{{Channel: "C1", Reason: core.AddToChannelNoPermission}, {Channel: "C2", Reason: core.AddToChannelNotAllowed}, {Channel: "C3", Reason: core.AddToChannelNotAllowed}}
	if got, want := aacFailureMessage(name, mixed, []string{"#a", "#b", "#c"}),
		"Can’t add "+name+" to #a, #b, and #c. Try again, or contact a Slack admin."; got != want {
		t.Errorf("mixed: %q, want %q", got, want)
	}
	if got := aacResultLabel(name, core.AddToChannelsResult{NewlyAdded: []string{"C1", "C2", "C3"}}); got != "Added "+name+" to 3 channels." {
		t.Errorf("result %q", got)
	}
}

// Ten channels at a time: the eleventh pick is refused and the hint shows.
func testAddAgentToChannelsCap(t *testing.T) {
	h, _ := aacEnv(t, nil)
	for i := 0; i < 11; i++ {
		h.a.S.PutConv(slack.Conversation{ID: fmt.Sprintf("C0MORE%04d", i), Name: fmt.Sprintf("more-%02d", i), IsChannel: true, IsMember: true})
	}
	d := OpenAddAgentToChannels(h, fakeslack.AppUserID, "")
	hint := "You can add " + aacName(h) + " to up to 10 channels at a time."
	for i := 0; i < 10; i++ {
		if !d.Pick(fmt.Sprintf("C0MORE%04d", i)) {
			t.Fatalf("pick %d refused", i+1)
		}
		if i == 8 {
			x := pfFrame(t, h.th, image.Pt(1000, 900), "", func(gtx layout.Context) { d.Modal().Layout(gtx) })
			if hasText(x, hint) {
				t.Error("hint at nine")
			}
		}
	}
	if d.Pick("C0MORE0010") || len(d.Picked()) != 10 {
		t.Errorf("eleventh pick taken: %v", d.Picked())
	}
	x := pfFrame(t, h.th, image.Pt(1000, 900), "add-agent-to-channels-cap", func(gtx layout.Context) { d.Modal().Layout(gtx) })
	if !hasText(x, hint) {
		t.Errorf("no hint at ten: %q", x)
	}
}

// Control and unassigned (Slack's null): no primary actions, so the
// button is Message, never Add to Channel, and the overflow's Add to
// channel is the single-channel dialog (openInviteMemberToChannelDialog).
func testAppDetailsAddToChannelOff(t *testing.T) {
	for _, g := range []string{"control", ""} {
		t.Run("group="+g, func(t *testing.T) {
			h, _ := aacEnv(t, nil)
			h.a.SetExperimentGroup(core.ExpFlexpaneContentParity, g)
			v, c := aacDetails(t, h)
			x := pfFrame(t, h.th, image.Pt(420, 760), "", func(gtx layout.Context) { v.Layout(gtx) })
			if !hasText(x, "Message") || hasText(x, "Add to Channel") {
				t.Errorf("main button: %q", x)
			}
			if f := v.facts(c); f.parity || adPrimary(f) != adMainMessage {
				t.Errorf("facts %+v main %d", f, adPrimary(f))
			}
			var add *MenuItem
			items := v.overflow(c)
			for i := range items {
				if items[i].Label == "Add to channel" {
					add = &items[i]
				}
			}
			if add == nil {
				t.Fatalf("no Add to channel in %q", aacLabels(items))
			}
			add.Do()
			h.mu.Lock()
			m, ok := h.shown[len(h.shown)-1].(*Modal)
			h.mu.Unlock()
			if want := "Add " + aacName(h) + " to a channel"; !ok || m.Title() != want {
				t.Errorf("Add to channel opened %T, want %q", h.shown[len(h.shown)-1], want)
			}
		})
	}
}

// MaybeLeaveChannel (the channel browser's Leave): a public channel is
// left at once; a private one asks with LeaveChannel and leaves on
// "Leave Channel" (its autoFocus: Enter).
func TestMaybeLeaveChannel(t *testing.T) {
	h := hcEnv(t)
	e := newMdEnv(t, h)
	left := 0
	MaybeLeaveChannel(h, "lounge", "channel", false, func() { left++ })
	e.settle()
	if left != 1 || e.top() != nil {
		t.Fatalf("public: left %d, modal %v", left, e.top() != nil)
	}
	m := e.open(func() { MaybeLeaveChannel(h, "plans", "private", false, func() { left++ }) })
	if m.o.Title+m.o.TitleAfter != "Leave plans" || m.o.TitleIcon != "lock" || left != 1 {
		t.Fatalf("private: title %q [%s] %q, left %d before confirming", m.o.Title, m.o.TitleIcon, m.o.TitleAfter, left)
	}
	e.focus("Leave Channel", true)
	e.press(key.NameReturn, 0)
	if left != 2 {
		t.Errorf("Leave Channel didn't leave (%d)", left)
	}
}

// isFileTheLastContent: the file is all the message has (no text, no
// blocks, no other file), so its x asks to delete the message instead.
func testFileIsTheLastContent(t *testing.T) {
	fb := func(id string) richtext.Block {
		return richtext.Block{Kind: richtext.FileBlock, File: &richtext.File{ID: id}}
	}
	if !fileIsTheLastContent(&core.Message{Doc: richtext.Doc{Blocks: []richtext.Block{fb("F1")}}}, "F1") {
		t.Error("a message of one file: not its last content")
	}
	if fileIsTheLastContent(&core.Message{Doc: richtext.Doc{Blocks: []richtext.Block{fb("F1"), fb("F2")}}}, "F1") {
		t.Error("two files: the first is the last content")
	}
	if fileIsTheLastContent(&core.Message{Text: "here it is", Doc: richtext.Doc{Blocks: []richtext.Block{fb("F1")}}}, "F1") {
		t.Error("with text: the file is the last content")
	}
	if fileIsTheLastContent(&core.Message{Blocks: json.RawMessage(`[{"type":"rich_text"}]`), Doc: richtext.Doc{Blocks: []richtext.Block{fb("F1")}}}, "F1") {
		t.Error("with blocks: the file is the last content")
	}
}

// RemoveMemberDialog's text (remove-member-dialog LUCM render): the
// private channel lines say "They’ll" under agent_channel_header and
// "This person will" without it; a public channel's line is the same in
// both; RemoveMemberDialogContent for an external member under
// sc_remove_full_access_user.
func testRemoveMemberText(t *testing.T) {
	const m, ch = "Build Status", "#agents-lab"
	title := "Remove Build Status from #agents-lab?"
	for _, tc := range []struct {
		name string
		f    core.RemoveMemberFacts
		para string
	}{
		{"public on", core.RemoveMemberFacts{AgentHeader: true}, "They’ll still be able to rejoin, or be added to the conversation."},
		{"public off", core.RemoveMemberFacts{}, "They’ll still be able to rejoin, or be added to the conversation."},
		{"private on", core.RemoveMemberFacts{Private: true, AgentHeader: true}, "They’ll no longer have access to the channel and can only rejoin by invitation."},
		{"private off", core.RemoveMemberFacts{Private: true}, "This person will no longer have access to the channel and can only rejoin by invitation."},
		{"record on", core.RemoveMemberFacts{Private: true, SfChannel: true, AgentHeader: true}, "They’ll no longer have access to the channel and may need to request to rejoin later."},
		{"record off", core.RemoveMemberFacts{Private: true, SfChannel: true}, "This person will no longer have access to the channel and may need to request to rejoin later."},
		{"public record", core.RemoveMemberFacts{SfChannel: true}, "They’ll still be able to rejoin, or be added to the conversation."},
		// external without sc_remove_full_access_user: the channel's line
		{"external, sc off", core.RemoveMemberFacts{External: true, Private: true, AgentHeader: true}, "They’ll no longer have access to the channel and can only rejoin by invitation."},
	} {
		c := RemoveMemberText(tc.f, m, ch)
		if c.Title != title || c.Go != "Remove" {
			t.Errorf("%s: title %q, go %q", tc.name, c.Title, c.Go)
		}
		if c.Para != tc.para || c.Header != "" {
			t.Errorf("%s: %q (header %q), want %q", tc.name, c.Para, c.Header, tc.para)
		}
	}
	c := RemoveMemberText(core.RemoveMemberFacts{External: true, ScRemoveFull: true, Private: true, AgentHeader: true}, m, ch)
	if c.Para != "" || c.Header != "Build Status will be removed from #agents-lab." || c.NoteHeader != "Note that:" ||
		!slices.Equal(c.Notes, []string{"They can be re-invited to this channel.",
			"If this channel is public for Build Status's org, and they are still connected, they can rejoin."}) {
		t.Errorf("external member: %+v", c)
	}
}

// renderError's three texts.
func testRemoveMemberErrors(t *testing.T) {
	for code, want := range map[string]string{
		"restricted_action": "Hmm, looks like you don’t have permission to kick from channels. Please contact a Workspace Admin if Build Status should no longer have access to your workspace.",
		"not_in_channel":    "Build Status is not a member of #lab.",
		"unknown_error":     "Something’s gone wrong, and we couldn’t remove Build Status from #lab. We suspect this is only temporary. Try again in a bit?",
	} {
		if got := removeMemberError(code, "Build Status", "#lab"); got != want {
			t.Errorf("%s: %q, want %q", code, got, want)
		}
	}
}

// raEnv is a fake Slack whose answers to conversations.rename,
// conversations.archive and conversations.validateName the test sets
// (answer), a core over it with #plans (C0PLANS001) and the private
// #secret (G0SECRET01) in the store, and the calls made.
type raEnv struct {
	h   *tzHost
	rec *emCalls
	mu  sync.Mutex
	ans map[string]map[string]any
}

func newRAEnv(t *testing.T) *raEnv {
	t.Helper()
	old := rnDebounce
	rnDebounce = 5 * time.Millisecond
	t.Cleanup(func() { rnDebounce = old })
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := &raEnv{rec: &emCalls{calls: map[string][]url.Values{}}, ans: map[string]map[string]any{}}
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		e.rec.mu.Lock()
		e.rec.calls[method] = append(e.rec.calls[method], form)
		e.rec.mu.Unlock()
		e.mu.Lock()
		defer e.mu.Unlock()
		if a, ok := e.ans[method]; ok {
			return a, true
		}
		return nil, false
	})
	e.h = hcEnvOn(t, fs)
	e.h.a.S.PutConv(slack.Conversation{ID: "C0PLANS001", Name: "plans", IsChannel: true, IsMember: true})
	e.h.a.S.PutConv(slack.Conversation{ID: "G0SECRET01", Name: "secret", IsGroup: true, IsPrivate: true, IsMember: true})
	return e
}

func (e *raEnv) answer(method string, a map[string]any) {
	e.mu.Lock()
	e.ans[method] = a
	e.mu.Unlock()
}

// RenameChannelModal: the name given (or the channel's) in the input,
// Save Changes only once it differs and passes the check, the rename
// with validate, and Slack's failure texts at the top.
func testRenameChannelModal(t *testing.T) {
	e := newRAEnv(t)
	m := NewRenameChannelModal(e.h, "C0PLANS001", "")
	ccFrame(m)
	if m.Title() != "Rename this channel" || m.Name() != "plans" || m.CanSave() {
		t.Fatalf("own name: title %q name %q save %v", m.Title(), m.Name(), m.CanSave())
	}
	if !m.Save() {
		t.Error("Save with the channel's own name doesn't just close")
	}

	m = NewRenameChannelModal(e.h, "C0PLANS001", "Q3 Plans")
	ccFrame(m)
	if m.Name() != "Q3 Plans" || !m.CanSave() {
		t.Fatalf("given name: %q, save %v (the name given stays as given until an edit)", m.Name(), m.CanSave())
	}
	// an edit is normalized and checked
	e.answer("conversations.validateName", map[string]any{"ok": false, "error": "name_taken"})
	m.SetName("#Big Plans")
	if m.Name() != "big-plans" {
		t.Fatalf("normalized to %q", m.Name())
	}
	ccUntil(t, m, "the check", func() bool { return m.NameError() != "" })
	if got := m.NameError(); got != "That name is already taken by a channel, username, or user group in this workspace." || m.CanSave() {
		t.Errorf("taken: %q, save %v", got, m.CanSave())
	}
	e.answer("conversations.validateName", map[string]any{"ok": true, "channel_name": "big-plans-2"})
	m.SetName("big-plans-2")
	ccUntil(t, m, "the second check", func() bool { return m.NameError() == "" && m.CanSave() })

	for code, want := range map[string]string{
		"name_taken":            "big-plans-2 is already taken by a channel, username, or user group.",
		"invalid_name_specials": "Channel names can’t support special characters (i.e. !#$%&).",
		"not_authorized":        "Oops, something went wrong with renaming the channel. Please try again.",
	} {
		e.answer("conversations.rename", map[string]any{"ok": false, "error": code})
		m.Save()
		ccUntil(t, m, code, func() bool { return m.Error() != "" && !m.saving })
		if got := m.Error(); got != want || m.Dismissed() {
			t.Errorf("%s: %q (dismissed %v)", code, got, m.Dismissed())
		}
	}
	e.answer("conversations.rename", map[string]any{"ok": true, "channel": map[string]any{"id": "C0PLANS001", "name": "big-plans-2", "is_channel": true}})
	m = NewRenameChannelModal(e.h, "C0PLANS001", "big-plans-2")
	keys := newMdEnv(t, e.h)
	e.h.ShowOverlay(m)
	keys.settle()
	keys.press(key.NameReturn, 0)
	if m.Name() != "big-plans-2" {
		t.Fatalf("Enter changed the name to %q", m.Name())
	}
	ccUntil(t, m, "the rename", m.Dismissed)
	p := e.rec.wait(t, "conversations.rename", map[string]string{"channel": "C0PLANS001", "name": "big-plans-2"}, time.Second)
	if p.Get("validate") != "true" {
		t.Errorf("conversations.rename %v", p)
	}
}

// ArchiveChannelModal: Archive Channel archives and closes; a failure
// stays open with ArchiveChannelModalContents' text for its code.
func testArchiveChannelModal(t *testing.T) {
	e := newRAEnv(t)
	m := NewArchiveChannelModal(e.h, "G0SECRET01")
	ccFrame(m)
	if m.Title() != "Archive this channel?" {
		t.Fatalf("title %q", m.Title())
	}
	e.answer("conversations.archive", map[string]any{"ok": false, "error": "restricted_action"})
	m.Archive()
	ccUntil(t, m, "the refusal", func() bool { return m.Error() != "" })
	if got := m.Error(); got != "You don’t have permission to archive private channels. Talk to your Workspace Owner." || m.Dismissed() {
		t.Errorf("private, restricted: %q", got)
	}
	e.answer("conversations.archive", map[string]any{"ok": true})
	m.Archive()
	ccUntil(t, m, "the archive", m.Dismissed)
	if p := e.rec.wait(t, "conversations.archive", map[string]string{"channel": "G0SECRET01"}, time.Second); p == nil {
		t.Error("no conversations.archive")
	}
	for code, want := range map[string]string{
		"restricted_action":    "You don’t have permission to archive channels. Talk to your Workspace Owner.",
		"already_archived":     "This channel was already archived.",
		"cant_archive_general": "This channel cannot be archived.",
		"last_ra_channel":      "Sorry, you can’t archive this channel because it is the only channel one of the guest account members belongs to.",
		"weird":                "Archiving failed with error: weird",
	} {
		if got := ArchiveErrorText(code, false, false); got != want {
			t.Errorf("%s: %q", code, got)
		}
	}
}

// userFeedbackModal returns the last UserFeedbackModal the host showed.
func userFeedbackModal(h *tzHost) *UserFeedbackModal {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := len(h.shown) - 1; i >= 0; i-- {
		if m, ok := h.shown[i].(*UserFeedbackModal); ok {
			return m
		}
	}
	return nil
}

// testUserFeedbackModal is /feedback's dialog as VhHZ has it: the select
// first; under Share product feedback the area, the feedback with its
// note and the box; Submit only for an area and a feedback that aren't
// only spaces, within 50 and 1,000 JavaScript characters, with the box
// ticked; feedback.submitUserFeedback with product_area, product_feedback
// and source slash_feedback, then the confirmation in its place.
func testUserFeedbackModal(t *testing.T) {
	e := srNewEnv(t, false)
	e.h.a.SetExperimentGroup(ExpSlashFeedbackModalWarning, "on")
	m := NewUserFeedbackModal(e.h)
	if userFeedbackModal(e.h) != m {
		t.Fatal("the dialog didn't show")
	}
	d := &srDrv{size: image.Pt(1280, 800), w: m}
	x := d.scan()
	for _, want := range []string{ufTitle, ufAsk, ufPick, "Cancel", "Submit"} {
		if !srHas(x, want) {
			t.Errorf("%q not drawn: %q", want, x)
		}
	}
	for _, not := range []string{ufVisit, ufAreaHint} {
		if srHas(x, not) {
			t.Errorf("%q drawn before an option is picked", not)
		}
	}
	if m.CanSubmit() {
		t.Error("Submit enabled with nothing filled in")
	}
	m.Pick(0)
	x = d.scan()
	for _, want := range []string{ufShare, ufAreaHint, ufText} {
		if !srHas(x, want) {
			t.Errorf("%q not drawn: %q", want, x)
		}
	}
	// the long ones may wrap
	for _, want := range []string{"What area of the product", "Note: Please don’t include", "How does this impact",
		"I understand that this feedback goes"} {
		if !srHasPrefix(x, want) {
			t.Errorf("%q… not drawn: %q", want, x)
		}
	}
	for _, tc := range []struct {
		area, text string
		ack, ok    bool
	}{
		{"huddles", "The mute key is hard to find.", false, false},
		{"   ", "The mute key is hard to find.", true, false},
		{"huddles", " \n ", true, false},
		{strings.Repeat("a", 51), "x", true, false},
		{strings.Repeat("\U0001F600", 26), "x", true, false}, // 52 UTF-16 units
		{"huddles", strings.Repeat("b", 1001), true, false},
		{strings.Repeat("a", 50), strings.Repeat("b", 1000), true, true},
	} {
		m.Fill(tc.area, tc.text, tc.ack)
		if m.CanSubmit() != tc.ok {
			t.Errorf("area %d, feedback %d, box %v: Submit %v, want %v", len(tc.area), len(tc.text), tc.ack, m.CanSubmit(), tc.ok)
		}
	}
	// past the limit the inputs' Alert says so
	m.Fill(strings.Repeat("a", 51), "x", true)
	if x := d.scan(); !srHas(x, "You can’t enter more than 50 characters.") {
		t.Errorf("no limit alert: %q", x)
	}
	m.Fill("huddles", "The mute key is hard to find.", true)
	d.frame()
	m.Submit()
	slUntil(t, 10*time.Second, "the submission", d.frame, func() bool {
		return len(e.fs.SearchForms("feedback.submitUserFeedback")) == 1 && m.Dismissed()
	})
	f := e.fs.SearchForms("feedback.submitUserFeedback")[0]
	for k, v := range map[string]string{"product_area": "huddles", "product_feedback": "The mute key is hard to find.", "source": "slash_feedback"} {
		if f.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, f.Get(k), v)
		}
	}
	var thanks *Modal
	e.h.mu.Lock()
	if mm, ok := e.h.shown[len(e.h.shown)-1].(*Modal); ok && !mm.Dismissed() {
		thanks = mm
	}
	e.h.mu.Unlock()
	if thanks == nil {
		t.Fatal("no confirmation")
	}
	x = (&srDrv{size: image.Pt(1280, 800), w: thanks}).scan()
	if !srHas(x, "Close") || !srHasPrefix(x, "Your feedback goes to our product teams") || !srHasPrefix(x, "Thank you for helping us") {
		t.Errorf("confirmation %q", x)
	}
}

// testUserFeedbackModalFailures: a rate limit is Slack's rate limit text,
// another failure its generic one, and the dialog stays with what was
// typed. Each Submit is a request, the same text right after a failure
// too (Slack's Submit always sends; the client's guard answers no
// viewer's retry from its copy of the failure). A 429 whose Retry-After
// outlasts the call is the rate limit as well.
func testUserFeedbackModalFailures(t *testing.T) {
	e := srNewEnv(t, false)
	m := NewUserFeedbackModal(e.h)
	d := &srDrv{size: image.Pt(1280, 800), w: m}
	m.Pick(0)
	m.Fill("canvas", "Tables should paste.", true)
	const method = "feedback.submitUserFeedback"
	for _, tc := range []struct {
		name string
		f    fakeslack.Fault
		want string
	}{
		{"ratelimited", fakeslack.Fault{Error: "ratelimited"}, ufLimited},
		{"invalid_arguments", fakeslack.Fault{Error: "invalid_arguments"}, ufFailed},
		{"invalid_arguments again", fakeslack.Fault{Error: "invalid_arguments"}, ufFailed},
		{"a 429's long wait", fakeslack.Fault{Status: 429, RetryAfter: 30}, ufLimited},
	} {
		if tc.f.Status != 0 { // the wait outlasts the call: run's limit shortened
			old := asyncTimeout
			asyncTimeout = 1500 * time.Millisecond
			t.Cleanup(func() { asyncTimeout = old })
		}
		e.fs.SetFault(method, tc.f)
		n := e.fs.CallCount(method)
		m.Submit()
		slUntil(t, 20*time.Second, tc.name, d.frame, func() bool { return !m.busy && m.Err() == tc.want })
		if got := e.fs.CallCount(method) - n; got != 1 {
			t.Errorf("%s: %d requests for one Submit, want 1", tc.name, got)
		}
		if m.Dismissed() || !m.CanSubmit() {
			t.Errorf("%s: dismissed %v, Submit %v", tc.name, m.Dismissed(), m.CanSubmit())
		}
		if x := d.scan(); !srHas(x, tc.want) {
			t.Errorf("%s: the Alert not drawn: %q", tc.name, x)
		}
	}
}

// testUserFeedbackHelpOption: Get help or support is the help text with
// the Help Center link (https://{team domain}/help) and Visit Help Center
// in place of Submit.
func testUserFeedbackHelpOption(t *testing.T) {
	e := srNewEnv(t, false)
	m := NewUserFeedbackModal(e.h)
	d := &srDrv{size: image.Pt(1280, 800), w: m}
	m.Pick(1)
	x := d.scan()
	for _, want := range []string{ufHelp, ufVisit, "Cancel", "Find", "Help", "Center"} {
		if !srHas(x, want) {
			t.Errorf("%q not drawn: %q", want, x)
		}
	}
	if !srHasPrefix(x, "We’re here to help") || srHas(x, "Submit") || srHas(x, ufAreaHint) {
		t.Errorf("help option drawn %q", x)
	}
	if want := strings.TrimSuffix(e.h.a.TeamURL(), "/") + "/help"; m.helpURL() != want || !strings.HasPrefix(want, "http") {
		t.Errorf("help link %q, want %q", m.helpURL(), want)
	}
}
