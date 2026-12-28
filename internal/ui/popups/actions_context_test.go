package popups

import (
	"encoding/json"
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/layout"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/theme"
)

func ctxLabels(m *Menu) string {
	var out []string
	for _, it := range m.Items() {
		switch {
		case it.Separator:
			out = append(out, "-")
		case len(it.Sub) > 0:
			var sub []string
			for _, s := range it.Sub {
				sub = append(sub, s.Label)
			}
			out = append(out, it.Label+"["+strings.Join(sub, ",")+"]")
		default:
			out = append(out, it.Label)
		}
	}
	return strings.Join(out, "|")
}

// The menus' rows are Slack's (popups/actions_context.go has the sources).
func TestContextMenuShapes(t *testing.T) {
	h := &tzHost{th: theme.New(false)}
	at := image.Pt(100, 100)
	if got := ctxLabels(NewLinkMenu(h, at, LinkMenu{URL: "https://example.com/a"})); got != "Copy Link|Open Link" {
		t.Errorf("link menu %q", got)
	}
	if got := ctxLabels(NewLinkMenu(h, at, LinkMenu{URL: "https://example.com/a", Image: "https://example.com/e.png"})); got != "Copy Link|Open Link|-|Copy Image|Copy Image URL" {
		t.Errorf("link with image %q", got)
	}
	mail := NewLinkMenu(h, at, LinkMenu{URL: "mailto:alice%40example.com?subject=hi"})
	if got := ctxLabels(mail); got != "Copy Email Address|Open Link" {
		t.Errorf("mailto menu %q", got)
	}
	if got := ctxLabels(NewImageMenu(h, at, "https://example.com/e.png", false)); got != "Copy Image|Copy Image URL" {
		t.Errorf("image menu %q", got)
	}
	m := core.Message{Channel: "C1", TS: "1700000000.000100"}
	img := &richtext.File{ID: "F1", Name: "a.png", IsImage: true, URL: "https://files.slack.com/a.png", Permalink: "https://x.slack.com/files/U/F1/a.png"}
	if got := ctxLabels(NewFileMenu(h, at, m, img)); got != "Download|-|Share file…|Copy link|Copy image|-|Open in[Open in browser,Open in new tab]" {
		t.Errorf("image file menu %q", got)
	}
	vid := &richtext.File{ID: "F2", Name: "a.mp4", IsVideo: true, URL: "https://files.slack.com/a.mp4", Permalink: "https://x.slack.com/files/U/F2/a.mp4"}
	if got := ctxLabels(NewFileMenu(h, at, m, vid)); got != "Download|Share file…|Copy link|-|Open in[Open in browser,Open in thread,Open in new window]" {
		t.Errorf("video file menu %q", got)
	}
	if got := ctxLabels(NewTextSelectionMenu(h, at, "hello")); got != "Copy text|Search in Slack" {
		t.Errorf("selection menu %q", got)
	}
	if got := ctxSearchQuery("  two\nlines\r\nhere "); got != "two lines here" {
		t.Errorf("search query %q", got)
	}
}

// In the thread pane the context menu has no thread action; in the
// Threads view it's "View thread"; on a message with replies "Reply to
// thread". Without a team allowing private_message_forwarding (no core
// here) the share row says "Share message…", like the toolbar (6bWJ).
func TestMessageContextMenuThreadAction(t *testing.T) {
	h := &tzHost{th: theme.New(false)}
	at := image.Pt(100, 100)
	m := core.Message{Channel: "C1", TS: "1700000000.000100", User: "UOTHER"}
	first := func(where MessageContext, m core.Message) string {
		var out []string
		for _, it := range NewMessageContextMenu(h, at, m, where, MessageMenuOpts{}).Items() {
			if it.Separator {
				break
			}
			out = append(out, it.Label)
		}
		return strings.Join(out, "|")
	}
	if got := first(InChannel, m); got != "Add reaction…|Reply in thread|Share message…|Add to-do" {
		t.Errorf("channel %q", got)
	}
	if got := first(InThread, m); got != "Add reaction…|Share message…|Add to-do" {
		t.Errorf("thread pane %q", got)
	}
	if got := first(InThreadsView, m); got != "Add reaction…|View thread|Share message…|Add to-do" {
		t.Errorf("threads view %q", got)
	}
	// Saved alone isn't a to-do (Yoyn reads saved.todo_state, which this
	// core-less host has none of): still "Add to-do" (actions_todo_test.go
	// has the to-do)
	r := m
	r.ReplyCount, r.Saved = 2, true
	if got := first(InChannel, r); got != "Add reaction…|Reply to thread|Share message…|Add to-do" {
		t.Errorf("with replies, saved %q", got)
	}
}

func TestActMsgTextSkipsEmbedAttachments(t *testing.T) {
	msg := core.Message{
		Text: "https://example.invalid/post hmm",
		Doc: richtext.Doc{
			Blocks: []richtext.Block{
				{
					Kind: richtext.Paragraph,
					Spans: []richtext.Span{
						{Kind: richtext.Link, Text: "https://example.invalid/post", URL: "https://example.invalid/post"},
						{Kind: richtext.Text, Text: " hmm"},
					},
				},
				{
					Kind: richtext.AttachmentBlock,
					Att: &richtext.Attachment{
						FromURL: "https://example.invalid/post",
						Title:   []richtext.Span{{Kind: richtext.Text, Text: "Example Post Title"}},
						Text: []richtext.Block{
							{Kind: richtext.Paragraph, Spans: []richtext.Span{{Kind: richtext.Text, Text: "Unfurled embed body"}}},
						},
					},
				},
			},
		},
	}
	if got, want := actMsgText(msg), "https://example.invalid/post hmm"; got != want {
		t.Errorf("actMsgText with embed = %q, want %q", got, want)
	}

	// A legacy attachment-only bot message with no body text still falls back
	// to its attachment text.
	legacy := core.Message{
		Doc: richtext.Doc{
			Blocks: []richtext.Block{
				{
					Kind: richtext.AttachmentBlock,
					Att: &richtext.Attachment{
						Title: []richtext.Span{{Kind: richtext.Text, Text: "Deploy succeeded"}},
					},
				},
			},
		},
	}
	if got, want := actMsgText(legacy), "Deploy succeeded"; got != want {
		t.Errorf("actMsgText attachment-only = %q, want %q", got, want)
	}
}

// toolsEnv is ccEnv (Grid, a plain member) with the menus' links caught.
func toolsEnv(t *testing.T) (*tzHost, *[]string) {
	t.Helper()
	h, _ := ccEnv(t)
	var opened []string
	old := menuOpenURL
	menuOpenURL = func(_ Host, u string) { opened = append(opened, u) }
	t.Cleanup(func() { menuOpenURL = old })
	return h, &opened
}

func toolsKeys(items []MenuItem) []string {
	var ks []string
	for i := range items {
		ks = append(ks, menuKey(&items[i], i))
	}
	return ks
}

func toolsFind(items []MenuItem, key string) (MenuItem, bool) {
	for i := range items {
		if menuKey(&items[i], i) == key {
			return items[i], true
		}
	}
	return MenuItem{}, false
}

// toolsSetSelf changes the viewer's role in the store.
func toolsSetSelf(h *tzHost, admin, guest, frontline bool) {
	s := h.a.S
	s.Lock()
	if u := s.Users[s.Self.ID]; u != nil {
		u.IsAdmin, u.IsRestricted = admin, guest
		u.RestrictedUserType = ""
		if frontline {
			u.RestrictedUserType = "frontline_worker"
		}
	}
	s.Self.IsAdmin, s.Self.IsRestricted = admin, guest
	s.Unlock()
}

func toolsPrefs(t *testing.T, h *tzHost, js string) {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(js), &m); err != nil {
		t.Fatal(err)
	}
	h.a.SetTeamPrefs(m)
}

func TestMessageActions(t *testing.T) {
	t.Run("teamMenuTools", testTeamMenuTools)
	t.Run("teamMenuToolsGates", testTeamMenuToolsGates)
	t.Run("userMenuAccountSettings", testUserMenuAccountSettings)
	t.Run("saveSlotWithLaterTodosOffLikeSlack", testSaveSlotWithLaterTodosOffLikeSlack)
	t.Run("adminDeletesOwnSystemMessageLikeSlack", testAdminDeletesOwnSystemMessageLikeSlack)
	t.Run("redesignPinRowsLikeSlack", testRedesignPinRowsLikeSlack)
	t.Run("menuCommentSetsThreadFocusInput", testMenuCommentSetsThreadFocusInput)
}

// The workspace menu as Slack's HomeHeaderMenu (q56z, build
// 1359418bd580) has it on Grid for a plain member: no row toasts, Tools
// holds Workspace analytics (a link to the gantry analytics page), Join or
// leave workspaces opens the team's site, and the rows Slack's desktop
// build doesn't draw (Open the Slack App) or Clack can't (Sign in on
// mobile's QR modal, Workflow Builder's Managed by you view) are gone.
func testTeamMenuTools(t *testing.T) {
	h, opened := toolsEnv(t)
	m := NewTeamMenu(h, image.Pt(80, 60))
	keys := strings.Join(toolsKeys(m.items), " ")
	for _, gone := range []string{"Sign in on mobile", "Open the Slack App", "Workflows", "launch-workflow-builder", "open-desktop-app", "qr-code-signin-mobile"} {
		if strings.Contains(keys, gone) {
			t.Errorf("%q still in the menu: %s", gone, keys)
		}
		for _, it := range m.items {
			if it.Label == gone {
				t.Errorf("row %q still drawn", gone)
			}
		}
	}
	blurb, ok := toolsFind(m.items, "team-blurb-menu-item")
	if !ok || blurb.Widget == nil || blurb.Do != nil || blurb.DoCtx != nil {
		t.Errorf("team blurb %+v (found %v): it must draw and do nothing", blurb, ok)
	}
	tools, ok := toolsFind(m.items, "tools-and-settings-submenu")
	if !ok || tools.Label != "Tools" || len(tools.Sub) != 1 || tools.Sub[0].Key != "workspace-analytics" || tools.Sub[0].Label != "Workspace analytics" || !tools.Sub[0].External {
		t.Fatalf("Tools %+v (found %v)", tools, ok)
	}
	join, ok := toolsFind(m.items, "join-leave-workspaces")
	if !ok || join.Label != "Join or leave workspaces" || !join.External {
		t.Fatalf("Join or leave workspaces %+v (found %v)", join, ok)
	}
	if _, ok := toolsFind(m.items, "sign-out"); !ok {
		t.Errorf("no sign-out row: %s", keys)
	}
	// every row's action, sign out aside
	for i := range m.items {
		it := m.items[i]
		if it.Do != nil && menuKey(&m.items[i], i) != "sign-out" {
			it.Do()
		}
	}
	tools.Sub[0].Do()
	want := []string{h.a.TeamURL(), "https://app.slack.com/manage/" + fakeslack.TeamID + "/analytics"}
	if h.a.TeamURL() == "" || strings.Join(*opened, " ") != strings.Join(want, " ") {
		t.Errorf("opened %q, want %q", *opened, want)
	}
	if len(h.toasts) != 0 {
		t.Errorf("toasts %q", h.toasts)
	}
}

// Workspace analytics follows A8Mg P: never for guests, for admins only
// while stats_only_admins is on; with no tools the Tools row goes too.
// Frontline members get no Join or leave workspaces (KBR4 q).
func testTeamMenuToolsGates(t *testing.T) {
	h, _ := toolsEnv(t)
	has := func(key string) bool {
		_, ok := toolsFind(NewTeamMenu(h, image.Pt(80, 60)).items, key)
		return ok
	}
	toolsPrefs(t, h, `{"stats_only_admins": true}`)
	if has("tools-and-settings-submenu") {
		t.Error("a member sees Tools under stats_only_admins")
	}
	toolsSetSelf(h, true, false, false)
	if !has("tools-and-settings-submenu") {
		t.Error("an admin doesn't see Workspace analytics under stats_only_admins")
	}
	toolsPrefs(t, h, `{"stats_only_admins": false}`)
	toolsSetSelf(h, false, true, false)
	if has("tools-and-settings-submenu") {
		t.Error("a guest sees Workspace analytics")
	}
	toolsSetSelf(h, false, false, true)
	if has("join-leave-workspaces") {
		t.Error("a frontline member sees Join or leave workspaces")
	}
	toolsSetSelf(h, false, false, false)
	if !has("tools-and-settings-submenu") || !has("join-leave-workspaces") {
		t.Error("a plain member lost Tools or Join or leave workspaces")
	}
}

// Account settings is UserMenu's account-settings row:
// openAuthenticatedUrlInBrowser(team, "/account/settings"), no toast.
func testUserMenuAccountSettings(t *testing.T) {
	h, opened := toolsEnv(t)
	m := NewUserMenu(h, image.Pt(40, 760))
	it, ok := toolsFind(m.items, "account-settings")
	if !ok || it.Label != "Account settings" || !it.External || it.Do == nil {
		t.Fatalf("Account settings %+v (found %v)", it, ok)
	}
	it.Do()
	if want := h.a.TeamURL() + "account/settings"; len(*opened) != 1 || (*opened)[0] != want {
		t.Errorf("opened %q, want %q", *opened, want)
	}
	if len(h.toasts) != 0 {
		t.Errorf("toasts %q", h.toasts)
	}
	dl, ok := toolsFind(m.items, "downloads")
	if !ok || dl.Label != "Downloads" || dl.Hint == "" || dl.Do == nil {
		t.Fatalf("Downloads %+v (found %v)", dl, ok)
	}
	called := false
	prev := OpenDownloads
	OpenDownloads = func() { called = true }
	t.Cleanup(func() { OpenDownloads = prev })
	dl.Do()
	if !called {
		t.Error("Downloads item did not invoke OpenDownloads")
	}
}

// parity-actions-fix's review blockers, each against Slack's code (build
// 83aff18a1847b8e9): the save action's slot with later_todos off, an
// admin's Delete on their own system message, and Organize ▸ Un-pin on a
// pinned huddle message under the system-message redesign (with P, which
// binds by canPin rather than by the row). Synthetic data on fakeslack.

func arGroup(items []MenuItem) []MenuItem {
	var g []MenuItem
	for _, it := range items {
		if it.Separator {
			break
		}
		g = append(g, it)
	}
	return g
}

func arFind(items []MenuItem, action string) (MenuItem, bool) {
	for _, it := range items {
		if !it.Separator && it.Action == action {
			return it, true
		}
	}
	return MenuItem{}, false
}

// With later_todos off, Slack's to-do slot is aHFc's later: "Save for
// later" (key A) in the toolbar and the right-click menu's first group,
// and the ⋮ menu has no save row (eY). The branch had dropped the save
// row and kept Add to-do in the slot, so nothing saved.
func testSaveSlotWithLaterTodosOffLikeSlack(t *testing.T) {
	h, _, rec := emBooted(t)
	h.a.SetExperimentGroup("later_todos", "off")
	at := image.Pt(100, 100)
	m := core.Message{Channel: emCh, TS: "1700000000.000100", User: fakeslack.ProfileID, Text: "a synthetic message"}
	first := arGroup(NewMessageContextMenu(h, at, m, InChannel, MessageMenuOpts{}).Items())
	later, ok := arFind(first, "later")
	if !ok || later.Label != "Save for later" || len(later.Keys) != 1 || later.Keys[0] != "a" {
		t.Fatalf("the right-click menu's first group has no Save for later on A: %+v (%v)", later, ok)
	}
	if it, ok := arFind(first, "add_to_later_todos"); ok {
		t.Errorf("Add to-do is still in the slot: %+v", it)
	}
	if it, ok := arFind(NewMessageMenuOpts(h, at, m, MessageMenuOpts{}).Items(), "later"); ok {
		t.Errorf("the ⋮ menu has a save row with later_todos off: %+v", it)
	}
	run, ok := MessageKeyAction(h, at, m, InChannel, MessageMenuOpts{}, "a")
	if !ok {
		t.Fatal("A takes no action with later_todos off")
	}
	run(layout.Context{})
	maUntil(t, "Save for later saving", func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return len(rec.calls["saved.add"]) > 0
	})
}

// canDeleteMessageHelper ends `isIm || S4 || canDeleteMyMessageHelper`:
// an admin who can act in the channel (JM7a S4) deletes their own system
// message, which the helper's own rule refuses; under the redesign n+vA
// keeps Delete on an automated message for the channel's manager or such
// an admin.
func testAdminDeletesOwnSystemMessageLikeSlack(t *testing.T) {
	h, _, _ := emBooted(t)
	self := fakeslack.SelfID
	m := core.Message{Channel: emCh, TS: "1700000000.000300", User: self, Subtype: "channel_join", Text: "joined"}
	setAdmin := func(on bool) {
		u, _ := h.a.S.User(self)
		cp := slack.User{ID: self, Name: "self"}
		if u != nil {
			cp = *u
		}
		cp.IsAdmin = on
		h.a.S.PutUsers([]slack.User{cp})
	}
	for _, redesign := range []string{"off", "on"} {
		h.a.SetExperimentGroup("system_messages_redesign_m1", redesign)
		setAdmin(false)
		if DeleteShown(h.a, &m, self) {
			t.Errorf("redesign %s: a member deletes their own channel_join", redesign)
		}
		setAdmin(true)
		if !DeleteShown(h.a, &m, self) {
			t.Errorf("redesign %s: an admin can't delete their own channel_join (S4)", redesign)
		}
	}
	h.a.ClearExperimentGroup("system_messages_redesign_m1")
}

// Under system_messages_redesign_m1 a pinned huddle message keeps Organize
// ▸ Un-pin (tk; canUnpinMessage), and an automated message, which has no
// Organize there, still pins with P (getActionsForKeyboardShortcuts binds
// pin by canPin).
func testRedesignPinRowsLikeSlack(t *testing.T) {
	h, _, rec := emBooted(t)
	h.a.SetExperimentGroup("system_messages_redesign_m1", "on")
	t.Cleanup(func() { h.a.ClearExperimentGroup("system_messages_redesign_m1") })
	at := image.Pt(100, 100)
	huddle := core.Message{Channel: emCh, TS: "1700000000.000400", User: fakeslack.ProfileID, Subtype: "huddle_thread", Pinned: true}
	org, ok := arFind(NewMessageMenuOpts(h, at, huddle, MessageMenuOpts{}).Items(), "organize_actions_menu")
	if !ok {
		t.Fatal("a pinned huddle message has no Organize under the redesign")
	}
	if pin, ok := arFind(org.Sub, "pin"); !ok || pin.Label != "Un-pin from channel" {
		t.Errorf("Organize ▸ %+v (%v), want Un-pin from channel", pin, ok)
	}

	topic := core.Message{Channel: emCh, TS: "1700000000.000500", User: fakeslack.ProfileID, Subtype: "channel_topic", Text: "set the topic"}
	if it, ok := arFind(NewMessageMenuOpts(h, at, topic, MessageMenuOpts{}).Items(), "organize_actions_menu"); ok {
		t.Errorf("an automated message has Organize under the redesign: %+v", it)
	}
	run, ok := MessageKeyAction(h, at, topic, InChannel, MessageMenuOpts{}, "p")
	if !ok {
		t.Fatal("P pins nothing on an automated message under the redesign")
	}
	run(layout.Context{})
	deadline := time.Now().Add(10 * time.Second)
	for {
		drain()
		rec.mu.Lock()
		n := len(rec.calls["pins.add"])
		rec.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("P didn't pin (no pins.add)")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The thread header's ⋮ is SecondaryHeaderMore (boot-shared G8VF, build
// 2cd9270e786c): MenuTrigger (pe4G) with position "bottom-left", so
// Popover (L1PI) puts the menu's top-left at the button's bottom-left
// (offsets 0) and keepInBounds pulls it back to 16px inside the window's
// right edge (allowanceX), not right-aligned to the button.
func TestThreadHeaderMenuPosition(t *testing.T) {
	h := hcEnv(t)
	root := core.Message{Channel: "C0THMENU01", TS: "1762700000.000100"}
	for _, tc := range []struct {
		name string
		btn  image.Rectangle
		left func(w int) int
	}{
		{"mid-window", image.Rect(400, 10, 428, 38), func(int) int { return 400 }},
		{"at the right edge", image.Rect(950, 10, 978, 38), func(w int) int { return 1000 - 16 - w }},
	} {
		m := NewThreadHeaderMenu(h, tc.btn, root, false, false, func() {})
		newMkEnv(t, m) // a 1000x800 window
		r := m.Rect()
		if r.Empty() {
			t.Fatalf("%s: the menu wasn't laid out", tc.name)
		}
		if want := image.Pt(tc.left(r.Dx()), tc.btn.Max.Y); r.Min != want {
			t.Errorf("%s: menu at %v, Slack's bottom-left Popover %v", tc.name, r.Min, want)
		}
	}
}
