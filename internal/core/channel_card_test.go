package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// ChannelTabSlugPeek resolves a slug's tab from the channel's
// properties.tabz (with its data) when its peek shows; the gates and
// fetches the peeks use.
func TestChannelTabSlugPeek(t *testing.T) {
	sz := fakeslack.Small
	sz.CodeChannels, sz.Files, sz.Workflows = true, true, true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		ch, tab string
		want    SlugTab
		peek    bool
	}{
		{fakeslack.CodeWorkingID, "code", SlugTab{ID: "code", Type: "code", Label: "Code"}, true},
		{fakeslack.CodeWorkingID, fakeslack.CodeHTMLViewID, SlugTab{ID: fakeslack.CodeHTMLViewID, Type: "agent_view", Label: "Preview", FileID: fakeslack.CodeHTMLFileID}, true},
		{fakeslack.CodeWorkingID, "V0SUMMARY", SlugTab{ID: "V0SUMMARY", Type: "agent_view", Label: "Summary"}, true},
		{fakeslack.CodeWorkingID, "Ct" + fakeslack.CodePlanCanvasID, SlugTab{ID: "Ct" + fakeslack.CodePlanCanvasID, Type: "canvas", FileID: fakeslack.CodePlanCanvasID}, true},
		{fakeslack.CodeStaleID, "code", SlugTab{ID: "code", Type: "code"}, true}, // no tabz: MrkdwnChannelTab's Code tab
		{fakeslack.FilesChannelID, fakeslack.FilesTabID, SlugTab{ID: fakeslack.FilesTabID, Type: "files"}, true},
		{fakeslack.WorkflowsChannelID, "workflows", SlugTab{ID: "workflows", Type: "workflows"}, true},
		{fakeslack.WorkflowsChannelID, "Ct" + fakeslack.ListTodos, SlugTab{ID: "Ct" + fakeslack.ListTodos, Type: "list", FileID: fakeslack.ListTodos}, true},
		{fakeslack.WorkflowsChannelID, "Ct0FAKEWFB", SlugTab{ID: "Ct0FAKEWFB", Type: "folder"}, true},
		{fakeslack.WorkflowsChannelID, "Ct0GONE000001", SlugTab{}, false}, // not one of its tabs: the channel card
	} {
		got, ok := a.ChannelTabSlugPeek(c.ch, c.tab)
		if ok != c.peek || got != c.want {
			t.Errorf("%s/%s: %+v %v, want %+v %v", c.ch, c.tab, got, ok, c.want, c.peek)
		}
		if card := a.ChannelTabSlugCard(c.ch, c.tab); card == ok {
			t.Errorf("%s/%s: card %v and peek %v", c.ch, c.tab, card, ok)
		}
	}
	// the gates
	if !a.CodeTabPeekOn(fakeslack.CodeWorkingID) || a.CodeTabPeekOn(fakeslack.CodeEmptyID) {
		t.Error("CodeTabPeekOn: the working channel has a repo, the empty one nothing")
	}
	if g := a.AgentViewType(fakeslack.CodeWorkingID, "V0SUMMARY"); g != "block_kit" {
		t.Errorf("V0SUMMARY's view type %q", g)
	}
	if g := a.AgentViewType(fakeslack.CodeWorkingID, fakeslack.CodeHTMLViewID); g != "" {
		t.Errorf("the html view isn't one of agent_session_views: %q", g)
	}
	// the fetches carry the peeks' reasons
	ctx := context.Background()
	d, err := a.CodeTabPeekDiff(ctx, fakeslack.CodeWorkingID)
	if err != nil || d == nil || d.BaseBranch != "main" || d.HeadBranch != "fix-login-redirect" || d.TotalCommits != 3 {
		t.Fatalf("CodeTabPeekDiff: %+v %v", d, err)
	}
	if _, err := a.AgentViewPeekHTML(ctx, fakeslack.CodeWorkingID, fakeslack.CodeHTMLViewID); err != nil {
		t.Fatal(err)
	}
	if b, _, _, err := a.AgentViewPeekBlocks(ctx, fakeslack.CodeWorkingID, "V0SUMMARY"); err != nil || len(b) == 0 {
		t.Fatalf("AgentViewPeekBlocks: %s %v", b, err)
	}
	reasons := map[string]string{}
	for _, c := range fs.CodeCalls() {
		reasons[c.Method] = c.Args.Get("reason")
	}
	for _, m := range []string{"client.codeChannels.getDiff", "client.codeChannels.getView", "client.codeChannels.getBlockKitView"} {
		want := "agent_view_tab_peek"
		if m == "client.codeChannels.getDiff" {
			want = "code_tab_peek"
		}
		if reasons[m] != want {
			t.Errorf("%s reason %q, want %q", m, reasons[m], want)
		}
	}
	// the slug peek off: every resolved slug opens the card
	a.SetExperimentGroup("session_channels_slug_peek", "")
	if _, ok := a.ChannelTabSlugPeek(fakeslack.FilesChannelID, fakeslack.FilesTabID); ok {
		t.Error("session_channels_slug_peek off: a peek")
	}
}

func ptr(s string) *string { return &s }

// lookupApp is a core over fakeslack's thread-header conversations (the
// private th-secret-plans, the public th-launch-notes) with an empty
// store, counting conversations.info calls by channel; hold, when set,
// keeps conversations.info for that channel waiting until it's closed.
func lookupApp(t *testing.T, holdID string, hold chan struct{}) (*App, func(id string) int) {
	t.Helper()
	sz := fakeslack.Small
	sz.ThreadHeader = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	var mu sync.Mutex
	calls := map[string]int{}
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		if method == "conversations.info" {
			ch := form.Get("channel")
			mu.Lock()
			calls[ch]++
			mu.Unlock()
			if hold != nil && ch == holdID {
				<-hold
			}
		}
		return nil, false
	})
	a := New(slack.New(fs.Creds()), store.New(""))
	t.Cleanup(a.Shutdown)
	return a, func(id string) int {
		mu.Lock()
		defer mu.Unlock()
		return calls[id]
	}
}

// namesFor waits for core's "names" event naming id.
func namesFor(t *testing.T, ch <-chan Event, id string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Type != "names" {
				continue
			}
			for _, u := range ev.Users {
				if u == id {
					return
				}
			}
		case <-deadline:
			t.Fatalf("no names event for %s", id)
		}
	}
}

func TestChannelCard(t *testing.T) {
	// getLatestChannelMessageDateText: today, yesterday, "on MMM Do" this
	// year, "in YYYY" before; no message at all.
	t.Run("LastMessageText", func(t *testing.T) {
		now := time.Date(2026, 11, 13, 15, 0, 0, 0, time.UTC)
		tr := func(src string, args ...any) string {
			for i := 0; i+1 < len(args); i += 2 {
				src = strings.ReplaceAll(src, "{"+args[i].(string)+"}", args[i+1].(string))
			}
			return src
		}
		ts := func(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) + ".000100" }
		for _, c := range []struct {
			ts, want string
		}{
			{"", "No messages"},
			{ts(now.Add(-2 * time.Hour)), "Last message today"},
			{ts(time.Date(2026, 11, 12, 23, 59, 0, 0, time.UTC)), "Last message yesterday"},
			{ts(time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)), "Last message on Nov 1st"},
			{ts(time.Date(2026, 3, 22, 9, 0, 0, 0, time.UTC)), "Last message on Mar 22nd"},
			{ts(time.Date(2026, 1, 13, 9, 0, 0, 0, time.UTC)), "Last message on Jan 13th"},
			{ts(time.Date(2025, 12, 31, 9, 0, 0, 0, time.UTC)), "Last message in 2025"},
		} {
			if got := LastMessageText(c.ts, now, tr); got != c.want {
				t.Errorf("%q: %q, want %q", c.ts, got, c.want)
			}
		}
	})

	// The card's last message skips isAutomatedSubtype's system messages and
	// takes the newest of the rest.
	t.Run("LatestShown", func(t *testing.T) {
		msgs := []slack.Message{
			{TS: "1762516000.000100", Text: "hi"},
			{TS: "1762516120.000100", Subtype: "channel_join"},
			{TS: "1762516060.000100", Subtype: "bot_message"},
			{TS: "1762516200.000100", Subtype: "channel_topic"},
		}
		if got := latestShown(msgs); got != "1762516060.000100" {
			t.Errorf("latest %q, want the bot message (joins and topic changes are automated)", got)
		}
		if got := latestShown(msgs[1:2]); got != "" {
			t.Errorf("only a join: %q, want none (\"No messages\")", got)
		}
	})

	// A Slack Connect channel's teams leave out the viewer's own top-level
	// team (the org on Grid) and repeats; membership counts the viewer's
	// conversations and DMs.
	t.Run("ConvFields", func(t *testing.T) {
		sz := fakeslack.Small
		sz.ThreadHeader = true
		fs, err := fakeslack.Start(sz)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fs.Close() })
		a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
		t.Cleanup(a.Shutdown)
		if err := a.Boot(context.Background()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cv, ok := a.Conv(fakeslack.ThreadSharedID)
		if !ok {
			t.Fatal("the shared fixture isn't in the viewer's conversations")
		}
		if !cv.Member || len(cv.ConnectedTeams) != 1 || cv.ConnectedTeams[0] != fakeslack.ExternalTeamID {
			t.Errorf("shared: member %v, teams %v; want a member, [%s] (the viewer's org dropped)", cv.Member, cv.ConnectedTeams, fakeslack.ExternalTeamID)
		}
		other, ok := a.ResolveConv(ctx, fakeslack.ThreadElsewhereID)
		if !ok || other.Member || other.Kind != "channel" {
			t.Errorf("elsewhere: %+v %v, want a public channel the viewer isn't in", other, ok)
		}
		if _, ok := a.ResolveConv(ctx, "C0NOPE00001"); ok {
			t.Error("a channel conversations.info doesn't know resolved")
		}
		c2 := &slack.Conversation{ID: "C9", ConnectedTeamIDs: []string{fakeslack.EnterpriseID, "T1", "", "T1", "E2"}}
		if got := a.connectedTeams(c2); len(got) != 2 || got[0] != "T1" || got[1] != "E2" {
			t.Errorf("connectedTeams %v, want [T1 E2]", got)
		}
		// the count and the last message, as the card reads them
		if err := a.LoadPeopleCount(ctx, fakeslack.ThreadSharedID); err != nil {
			t.Fatal(err)
		}
		if n, ok := a.ChannelPeopleCount(fakeslack.ThreadSharedID); !ok || n != 1100 {
			t.Errorf("people %d %v, want users/counts' 1100", n, ok)
		}
		cached := a.S.Timeline(fakeslack.ThreadSharedID) != nil
		var mu sync.Mutex
		limit1 := 0
		fs.SetHook(func(method string, form url.Values) (any, bool) {
			if method == "conversations.history" && form.Get("channel") == fakeslack.ThreadSharedID && form.Get("limit") == "1" {
				mu.Lock()
				limit1++
				mu.Unlock()
			}
			return nil, false
		})
		t.Cleanup(func() { fs.SetHook(nil) })
		ts, err := a.ChannelLatestTS(ctx, fakeslack.ThreadSharedID)
		if err != nil || ts != fakeslack.ThreadRootTS {
			t.Errorf("latest %q %v, want the fixture's root %s", ts, err, fakeslack.ThreadRootTS)
		}
		mu.Lock()
		n := limit1
		mu.Unlock()
		if cached && n != 0 || !cached && n != 1 {
			t.Errorf("%d conversations.history limit-1 reads (history cached: %v): want one only when core holds none", n, cached)
		}
	})

	// Which channel-tab slugs open the channel card (NY16 → zDOB/D3FY): a
	// tab with a peek under session_channels_slug_peek doesn't; a tab the
	// channel doesn't have, one without a peek, any tab with the experiment
	// off, and a channel nobody knows do.
	t.Run("TabSlug", func(t *testing.T) {
		sz := fakeslack.Small
		sz.CodeChannels = true
		fs, err := fakeslack.Start(sz)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fs.Close() })
		a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
		t.Cleanup(a.Shutdown)
		if err := a.Boot(context.Background()); err != nil {
			t.Fatal(err)
		}
		if g := a.Experiment("session_channels_slug_peek"); g != "on" {
			t.Fatalf("session_channels_slug_peek %q, want the account's on", g)
		}
		ch := fakeslack.CodeWorkingID
		for _, c := range []struct {
			tab  string
			card bool
		}{
			{"code", false},                            // the Code tab: CodeTabPeek
			{fakeslack.CodeHTMLViewID, false},          // agent_view: AgentViewTabPeek
			{"Ct" + fakeslack.CodePlanCanvasID, false}, // canvas: CanvasTabPeek
			{"agent_view", false},                      // findTabById matches a type too
			{"Ct0GONE000001", true},                    // not one of its tabs: BaseMrkdwnChannel
		} {
			if got := a.ChannelTabSlugCard(ch, c.tab); got != c.card {
				t.Errorf("tab %q: card %v, want %v", c.tab, got, c.card)
			}
		}
		if !a.ChannelTabSlugCard("C0NOPE00001", "code") {
			t.Error("an unknown channel's slug: no card (BaseMrkdwnChannel shows it)")
		}
		// a tab type without a peek (huddles)
		if got, ok := tabzType(json.RawMessage(`{"tabz":[{"id":"Ct1","type":"huddles"}]}`), "Ct1"); !ok || got != "huddles" || slugPeekTabs[got] {
			t.Errorf("huddles tab: %q %v", got, ok)
		}
		a.SetExperimentGroup("session_channels_slug_peek", "")
		if !a.ChannelTabSlugCard(ch, "code") {
			t.Error("slug peek off: the Code tab's slug has no card")
		}
	})

	// useCodeChannelSummaryText: summary_message.message_ts, read from the
	// store only (nothing until the history is loaded), as the last rich_text
	// block's plain text with unicode emoji and the sender's name.
	t.Run("CodeSummary", func(t *testing.T) {
		sz := fakeslack.Small
		sz.CodeChannels = true
		fs, err := fakeslack.Start(sz)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fs.Close() })
		a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
		t.Cleanup(a.Shutdown)
		if err := a.Boot(context.Background()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if s, ok := a.CodeChannelSummary(fakeslack.CodeDoneID); ok && a.S.Timeline(fakeslack.CodeDoneID) == nil {
			t.Errorf("a summary %+v before the history loaded (Slack reads its store only)", s)
		}
		if _, err := a.History(ctx, fakeslack.CodeDoneID, ""); err != nil {
			t.Fatal(err)
		}
		a.EnsureUsers(ctx, []string{fakeslack.CodeAgentID})
		s, ok := a.CodeChannelSummary(fakeslack.CodeDoneID)
		if !ok || s.Text != "Upgraded every dependency to its latest minor 🎉 and the suite passes." || s.Author != "Codebot" || s.TS == "" {
			t.Errorf("summary %+v %v", s, ok)
		}
		if _, ok := a.CodeChannelSummary(fakeslack.CodeWorkingID); ok {
			t.Error("the working channel has no summary_message")
		}
		if got := normalizePreview("a\n\n\nb\n"); got != "a\nb" {
			t.Errorf("normalizePreview %q", got)
		}
		if err := a.LoadChannelTopMembers(ctx, fakeslack.CodeDoneID); err != nil {
			t.Fatal(err)
		}
		if ms, ok := a.ChannelTopMembers(fakeslack.CodeDoneID); !ok || len(ms) == 0 {
			t.Errorf("top members %q %v", ms, ok)
		}
		if f := fs.UserListFilters(); len(f) == 0 || f[len(f)-1] != "everyone AND NOT bots AND NOT apps" {
			t.Errorf("users/list filters %q", f)
		}
	})
}

func TestChannelPreview(t *testing.T) {
	// TestTabSlugLabel is useTabLabel (83sY) for every tab kind a slug can
	// name, and its fallbacks.
	t.Run("TabSlugLabel", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.PutCanvasRef("FCANVAS", richtext.CanvasRef{Title: "Roadmap", Status: "normal"})
		a.S.PutCanvasRef("FLIST", richtext.CanvasRef{Title: "Bugs", Status: "normal", Views: map[string]string{"V1": "Open"}})
		tab := func(id, typ, label, file string) slugTab {
			var s slugTab
			s.ID, s.Type, s.Label, s.Data.FileID = id, typ, label, file
			return s
		}
		list := tab("Lt1", "list", "", "FLIST")
		list.Data.DefaultView = "V1"
		folder := tab("Ft1", "folder", "", "")
		named := tab("Ft2", "folder", "", "")
		named.Data.FolderBookmarkID = "Bk1"
		cases := []struct {
			name string
			t    slugTab
			want string
		}{
			{"canvas, labeled", tab("Ct1", "canvas", "Our plan", "FCANVAS"), "Our plan"},
			{"canvas, the file's title", tab("Ct1", "canvas", "", "FCANVAS"), "Roadmap"},
			{"canvas, file not loaded", tab("Ct1", "canvas", "", "FNOTYET"), "Untitled"},
			{"list, its default view", list, "Bugs: Open"},
			{"folder of bookmarks", folder, "Bookmarks"},
			{"a bookmark's folder", named, "Untitled"},
			{"add canvas", tab("channel_canvas", "channel_canvas", "", ""), "Add canvas"},
			{"bookmarks", tab("bookmarks", "bookmarks", "Old name", ""), "Pins"},
			{"pins", tab("pins", "pins", "", ""), "Pins"},
			{"messages", tab("channel", "channel", "", ""), "Messages"},
			{"files", tab("files", "files", "", ""), "Files & links"},
			{"automations", tab("automations", "automations", "", ""), "Automations"},
			{"record summary", tab("record_summary", "record_summary", "", ""), "Summary"},
			{"record details", tab("work_object_overview", "work_object_overview", "", ""), "Record details"},
			{"workflows", tab("workflows", "workflows", "", ""), "Workflows"},
			{"threads, without channel_tabs_threads", tab("threads", "threads", "", ""), ""},
			{"skills", tab("slackbot_ai_skills", "slackbot_ai_skills", "", ""), "Skills"},
			{"tasks", tab("channel_tasks", "channel_tasks", "", ""), "Tasks"},
			{"agent tasks", tab("app_3p_agent_tasks", "app_3p_agent_tasks", "", ""), "Tasks"},
			{"import emails", tab("import_emails", "import_emails", "", ""), "Import Emails"},
			{"emails", tab("emails", "emails", "", ""), "Emails"},
			{"code", tab("code", "code", "", ""), "Code"},
			{"agent sessions tab", tab("agent_sessions", "agent_sessions", "", ""), "Code"},
			{"channel agent sessions", tab("channel_agent_sessions", "channel_agent_sessions", "", ""), "Agent Sessions"},
			{"app sessions", tab("app_sessions", "app_sessions", "", ""), "Sessions"},
			{"a labeled app tab", tab("Xt1", "agent_view", "Preview", ""), "Preview"},
			{"no label", tab("Xt2", "agent_view", "", ""), "Untitled"},
		}
		for _, c := range cases {
			if got := a.tabSlugLabel(c.t); got != c.want {
				t.Errorf("%s: %q, want %q", c.name, got, c.want)
			}
		}
		a.SetExperimentGroups(map[string]*string{"resources_channel_tab": ptr("on"), "channel_tabs_threads": ptr("on"),
			"list_channel_tab_show_view_name_fe": ptr("off")})
		for _, c := range []struct {
			t    slugTab
			want string
		}{{tab("files", "files", "", ""), "Resources"}, {tab("threads", "threads", "", ""), "Threads"}, {list, "Bugs"}} {
			if got := a.tabSlugLabel(c.t); got != c.want {
				t.Errorf("%s with its experiment flipped: %q, want %q", c.t.ID, got, c.want)
			}
		}
		if got := tabSlugIcon("files", true); got != "files" {
			t.Errorf("Resources icon %q", got)
		}
		if got := tabSlugIcon("files", false); got != "canvas-browser" {
			t.Errorf("Files & links icon %q", got)
		}
	})

	// TestChannelTabSlugResolves: MrkdwnChannelTab resolves a slug's tab from
	// properties.tabz (by id or type), else the Code tab; an unknown tab, an
	// unknown channel or a private channel the viewer isn't in stays the
	// plain mention. The channel's name reads "#name", or after its icon.
	t.Run("ChannelTabSlugResolves", func(t *testing.T) {
		a, _ := testApp(t)
		tabz := func(tabs ...map[string]any) json.RawMessage {
			b, _ := json.Marshal(map[string]any{"tabz": tabs})
			return b
		}
		a.S.PutConv(slack.Conversation{ID: "C1", Name: "general", IsChannel: true,
			Properties: tabz(map[string]any{"id": "Ct01", "type": "canvas", "label": "Plan"}, map[string]any{"id": "files", "type": "files"})})
		a.S.PutConv(slack.Conversation{ID: "G1", Name: "secret", IsChannel: true, IsPrivate: true, IsMember: true,
			Properties: tabz(map[string]any{"id": "pins", "type": "pins"})})
		a.S.PutConv(slack.Conversation{ID: "C2", Name: "old", IsChannel: true, IsArchived: true})
		a.S.PutExtConv(slack.Conversation{ID: "G2", Name: "closed", IsChannel: true, IsPrivate: true,
			Properties: tabz(map[string]any{"id": "pins", "type": "pins"})})

		got, ok := a.ChannelTabSlug("C1", "Ct01")
		if want := (richtext.TabSlug{Label: "Plan", Icon: "canvas-content", Name: "general"}); !ok || got != want {
			t.Errorf("canvas tab: %+v %v, want %+v", got, ok, want)
		}
		if got, ok := a.ChannelTabSlug("C1", "files"); !ok || got.Label != "Files & links" || got.Icon != "canvas-browser" {
			t.Errorf("files by type: %+v %v", got, ok)
		}
		if got, ok := a.ChannelTabSlug("G1", "pins"); !ok || got.ChIcon != "lock" || got.Label != "Pins" || got.Icon != "pin" {
			t.Errorf("a private channel's pins: %+v %v", got, ok)
		}
		if got, ok := a.ChannelTabSlug("C2", "code"); !ok || got.Label != "Code" || got.ChIcon != "archive" {
			t.Errorf("the Code tab of an archived channel: %+v %v", got, ok)
		}
		for _, c := range [][2]string{{"C1", "Ct99"}, {"C9", "files"}, {"G2", "pins"}} {
			if _, ok := a.ChannelTabSlug(c[0], c[1]); ok {
				t.Errorf("%s %s resolved; Slack draws the plain channel mention", c[0], c[1])
			}
		}

		// the message's spans: "{tab} in #channel" outside the channel, the
		// tab alone in it, the plain mention for a tab that doesn't resolve
		el := func(ch, tab string) map[string]any {
			return map[string]any{"type": "channel", "channel_id": ch, "tab_id": tab}
		}
		blocks, _ := json.Marshal([]map[string]any{{"type": "rich_text", "elements": []map[string]any{{"type": "rich_text_section",
			"elements": []map[string]any{el("C1", "Ct01"), el("G1", "pins"), el("C1", "Ct99")}}}}})
		m := &slack.Message{TS: "1.0", User: "U1", Blocks: blocks}
		spans := func(ch string) []richtext.Span { return richtext.FromMessageIn(a.S, m, ch).Blocks[0].Spans }
		out := spans("D1")
		if len(out) != 3 {
			t.Fatalf("spans %+v", out)
		}
		if s := out[0]; s.Kind != richtext.ChannelTab || s.Text != "Plan in #general" || s.URL != "/archives/C1/tabs/Ct01" || s.Icon != "canvas-content" {
			t.Errorf("canvas slug elsewhere: %+v", s)
		}
		if s := out[1]; s.Kind != richtext.ChannelTab || s.Text != "Pins in secret" || s.ChIcon != "lock" || s.Text[s.Pre:] != "secret" {
			t.Errorf("private channel slug: %+v", s)
		}
		if s := out[2]; s.Kind != richtext.Channel || s.Text != "#general" || s.URL != "/archives/C1/tabs/Ct99" {
			t.Errorf("unresolved tab: %+v", s)
		}
		if s := spans("C1")[0]; s.Text != "Plan" {
			t.Errorf("canvas slug in its own channel: %q", s.Text)
		}
	})

	// A canvas tab's title mentions a channel: Slack labels an unlabeled
	// canvas tab with the file's title_blocks (useTabLabel → Name →
	// QuipTitleParsedId), never by parsing the title string's <#C…> token.
	// Synthetic fixtures.
	t.Run("TabsCanvasTitleRefs", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.PutConv(slack.Conversation{ID: "C2", Name: "ship-guidelines", IsChannel: true})
		blocks := func(els string) string {
			return `[{"type":"rich_text","block_id":"t","elements":[{"type":"rich_text_section","elements":[` + els + `]}]}]`
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			body := `{"ok":false,"error":"not_in_test"}`
			switch method {
			case "conversations.info":
				switch r.PostForm.Get("channel") {
				case "C1":
					body = `{"ok":true,"channel":{"id":"C1","properties":{"tabs":[
					{"id":"Ct1","type":"canvas","label":"","data":{"file_id":"FKNOWN"}},
					{"id":"Ct2","type":"canvas","label":"","data":{"file_id":"FGONE"}},
					{"id":"Ct3","type":"canvas","label":"","data":{"file_id":"FFETCH"}},
					{"id":"Ct4","type":"canvas","label":"","data":{"file_id":"FPLAIN"}},
					{"id":"Ct5","type":"canvas","label":"Own <#C2> label","data":{"file_id":"FKNOWN"}},
					{"id":"Ct6","type":"canvas","label":"","data":{"file_id":"FEMOJI"}}]}}}`
				case "C7":
					body = `{"ok":true,"channel":{"id":"C7","name":"design","is_channel":true}}`
				case "C404":
					body = `{"ok":false,"error":"channel_not_found"}`
				}
			case "files.info":
				switch r.PostForm.Get("file") {
				case "FKNOWN":
					body = `{"ok":true,"file":{"id":"FKNOWN","title":"<#C2> Guidelines","filetype":"quip","title_blocks":` +
						blocks(`{"type":"channel","channel_id":"C2"},{"type":"text","text":" Guidelines"}`) + `}}`
				case "FGONE":
					body = `{"ok":true,"file":{"id":"FGONE","title":"<#C404> notes","filetype":"quip","title_blocks":` +
						blocks(`{"type":"channel","channel_id":"C404"},{"type":"text","text":" notes"}`) + `}}`
				case "FFETCH":
					body = `{"ok":true,"file":{"id":"FFETCH","title":"<#C7|design> sync","filetype":"quip","title_blocks":` +
						blocks(`{"type":"channel","channel_id":"C7"},{"type":"text","text":" sync"}`) + `}}`
				case "FPLAIN":
					body = `{"ok":true,"file":{"id":"FPLAIN","title":"<#C2> no blocks","filetype":"quip"}}`
				case "FEMOJI":
					body = `{"ok":true,"file":{"id":"FEMOJI","title":"Plan","filetype":"quip","title_blocks":` +
						blocks(`{"type":"text","text":"Plan "},{"type":"user","user_id":"U1"}`) + `}}`
				}
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		a.C = slack.New(slack.Creds{Token: "xoxc-test", UserID: "USELF", Team: "T1", TeamURL: srv.URL + "/"})
		a.C.EdgeURL = srv.URL + "/edge/"

		tabs, err := a.Tabs(context.Background(), "C1")
		if err != nil {
			t.Fatal(err)
		}
		if len(tabs) != 6 {
			t.Fatalf("tabs: %+v", tabs)
		}
		want := []struct{ title, spans string }{
			{"#ship-guidelines Guidelines", "#ship-guidelines Guidelines"},                     // a known channel
			{richtext.PrivateChannelLabel + " notes", richtext.PrivateChannelLabel + " notes"}, // channel_not_found: BaseMissingChannel
			{"#design sync", "#design sync"},                                                   // looked up (conversations.info) before the label is built
			{"<#C2> no blocks", ""},                                                            // no title_blocks: the title string, as Slack draws it
			{"Own <#C2> label", ""},                                                            // the tab's own label wins, unparsed (FormatTextWithEmoji)
			{"Plan @Alice", "Plan @Alice"},                                                     // a user element
		}
		for i, w := range want {
			tb := tabs[i]
			if tb.Title != w.title || richtext.PlainSpans(tb.TitleSpans) != w.spans {
				t.Errorf("%s: title %q spans %q, want %q / %q", tb.ID, tb.Title, richtext.PlainSpans(tb.TitleSpans), w.title, w.spans)
			}
		}
		if sp := tabs[0].TitleSpans; len(sp) == 0 || sp[0].Kind != richtext.Channel || sp[0].ID != "C2" {
			t.Errorf("channel span: %+v", sp)
		}
		if sp := tabs[1].TitleSpans; len(sp) == 0 || !sp[0].Lock {
			t.Errorf("missing channel span: %+v", sp)
		}
	})

	// A channel the store doesn't have is Slack's unknown stub while its
	// lookup runs (getChannelById's fetch), then its name: a private
	// channel's, marked private; "names" tells the views. One lookup per
	// channel, however often it's read.
	t.Run("InlineChannelLooksUpUnknown", func(t *testing.T) {
		hold := make(chan struct{})
		a, calls := lookupApp(t, fakeslack.ThreadPrivateID, hold)
		evs, stop := a.Subscribe()
		defer stop()
		const priv = fakeslack.ThreadPrivateID
		for range 3 {
			if ic := a.InlineChannel(priv); ic.State != ChannelUnknown || ic.Name != "" {
				t.Fatalf("while the lookup runs: %+v, want the unknown stub (no name, never the id)", ic)
			}
		}
		if !a.LookupConv(priv) {
			t.Error("LookupConv: not pending while conversations.info is held")
		}
		close(hold)
		namesFor(t, evs, priv)
		ic := a.InlineChannel(priv)
		if ic.State != ChannelKnown || ic.Name != "th-secret-plans" || !ic.Private {
			t.Errorf("after the lookup: %+v, want the private channel th-secret-plans", ic)
		}
		if a.LookupConv(priv) {
			t.Error("LookupConv: still pending after the lookup")
		}
		if n := calls(priv); n != 1 {
			t.Errorf("%d conversations.info calls for %s, want 1", n, priv)
		}
	})

	// A stub named by its id (a payload without the name) is looked up like
	// an unknown channel; a named conversation needs no lookup.
	t.Run("InlineChannelStubAndKnown", func(t *testing.T) {
		a, calls := lookupApp(t, "", nil)
		evs, stop := a.Subscribe()
		defer stop()
		const priv, pub = fakeslack.ThreadPrivateID, fakeslack.ThreadPublicID
		a.S.PutConv(slack.Conversation{ID: priv, Name: priv, IsGroup: true, IsPrivate: true, IsMember: true})
		if ic := a.InlineChannel(priv); ic.State != ChannelUnknown || ic.Name != "" {
			t.Fatalf("a stub named by its id: %+v, want the unknown stub", ic)
		}
		namesFor(t, evs, priv)
		if ic := a.InlineChannel(priv); ic.State != ChannelKnown || ic.Name != "th-secret-plans" || !ic.Private {
			t.Errorf("the stub after the lookup: %+v, want th-secret-plans", ic)
		}
		a.S.PutConv(slack.Conversation{ID: pub, Name: "th-launch-notes", IsChannel: true, IsMember: true})
		if ic := a.InlineChannel(pub); ic.State != ChannelKnown || ic.Name != "th-launch-notes" || ic.Private {
			t.Errorf("a public channel in the store: %+v", ic)
		}
		if a.LookupConv(pub) || calls(pub) != 0 {
			t.Errorf("a named channel was looked up (%d calls)", calls(pub))
		}
		// archived: the store says so
		a.S.PutConv(slack.Conversation{ID: "C0ARCHIVED1", Name: "old-plans", IsChannel: true, IsMember: true, IsArchived: true})
		if ic := a.InlineChannel("C0ARCHIVED1"); ic.State != ChannelKnown || !ic.Archived {
			t.Errorf("an archived channel: %+v", ic)
		}
	})

	// A channel conversations.info doesn't know (channel_not_found: the
	// viewer can't see it) ends non-existent, recorded as hidden for every
	// reader (channel mentions too), and isn't asked for again.
	t.Run("InlineChannelNonExistent", func(t *testing.T) {
		a, calls := lookupApp(t, "", nil)
		evs, stop := a.Subscribe()
		defer stop()
		const gone = "C0NOPE00001"
		if ic := a.InlineChannel(gone); ic.State != ChannelUnknown {
			t.Fatalf("before the lookup: %+v, want the unknown stub", ic)
		}
		namesFor(t, evs, gone)
		if ic := a.InlineChannel(gone); ic.State != ChannelNonExistent || ic.Name != "" {
			t.Errorf("after channel_not_found: %+v, want non-existent", ic)
		}
		if acc := a.S.ChannelAccess(gone); acc != richtext.ChannelHidden {
			t.Errorf("ChannelAccess %v, want hidden (Slack's non-existent object)", acc)
		}
		for range 3 {
			a.InlineChannel(gone)
		}
		if a.LookupConv(gone) {
			t.Error("LookupConv pending for a channel known not to exist")
		}
		if n := calls(gone); n != 1 {
			t.Errorf("%d conversations.info calls, want 1", n)
		}
		// a name seen elsewhere (edge channels/info, search) needs no lookup
		a.S.PutName("C0SEENNAME1", "seen-elsewhere")
		if ic := a.InlineChannel("C0SEENNAME1"); ic.State != ChannelKnown || ic.Name != "seen-elsewhere" || ic.Private {
			t.Errorf("a stored name: %+v", ic)
		}
		if calls("C0SEENNAME1") != 0 {
			t.Error("a channel the store names was looked up")
		}
	})
}
