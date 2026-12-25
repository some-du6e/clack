package core

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// The explorer search's suggestions are fetchFilesWithQuery with the
// channel: search.autocomplete.files {query: "in:<#C> q", include_shares}.
func TestChannelFileSuggestions(t *testing.T) {
	a, fs := channelFilesFake(t)
	ctx := context.Background()
	got, err := a.ChannelFileSuggestions(ctx, fakeslack.FilesChannelID, " report ")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "F0FILESPDF01" {
		t.Fatalf("suggestions %+v", got)
	}
	forms := fs.SearchForms("search.autocomplete.files")
	if len(forms) != 1 {
		t.Fatalf("%d calls", len(forms))
	}
	f := forms[0]
	if f.Get("query") != "in:<#"+fakeslack.FilesChannelID+"> report" || f.Get("include_shares") != "true" {
		t.Errorf("form %v", f)
	}
	if none, _ := a.ChannelFileSuggestions(ctx, fakeslack.FilesChannelID, "  "); none != nil || len(fs.SearchForms("search.autocomplete.files")) != 1 {
		t.Error("an empty query asked the server")
	}
}

// Share: files.getOverview {file_id}, then files.share with the dialog's
// args; the answer's file_msg_ts comes back.
func TestShareFileTo(t *testing.T) {
	a, fs := channelFilesFake(t)
	ctx := context.Background()
	ov, err := a.FileOverview(ctx, "F0FILESPDF01")
	if err != nil {
		t.Fatal(err)
	}
	if ov.Users != 6 || ov.Channels != 2 || ov.Files != 0 || ov.MaxUsers {
		t.Errorf("overview %+v", ov)
	}
	ts, err := a.ShareFileTo(ctx, "F0FILESPDF01", "C0FAKE00000", " have a look ")
	if err != nil {
		t.Fatal(err)
	}
	sh := fs.TabShares()
	if len(sh) != 1 || ts == "" || sh[0].TS != ts {
		t.Fatalf("shares %+v, ts %q", sh, ts)
	}
	wantForm(t, "files.share", sh[0].Args, map[string]string{"files": "F0FILESPDF01", "channel": "C0FAKE00000",
		"blocks": "*", "resharing_aware": "true", "skip_dlp_user_warning": "false", "from_share_modal": "false"})
	var blocks []struct {
		Type     string `json:"type"`
		Elements []struct {
			Elements []struct{ Text string } `json:"elements"`
		} `json:"elements"`
	}
	if err := json.Unmarshal([]byte(sh[0].Args.Get("blocks")), &blocks); err != nil || len(blocks) != 1 ||
		blocks[0].Elements[0].Elements[0].Text != "have a look" {
		t.Errorf("blocks %s", sh[0].Args.Get("blocks"))
	}
	if _, err := a.ShareFileTo(ctx, "F0FILESPDF01", "C0FAKE00000", ""); err != nil {
		t.Fatal(err)
	}
	if b := fs.TabShares()[1].Args.Get("blocks"); b != "[]" {
		t.Errorf("no note sent blocks %q", b)
	}
}

// View link details: fetchSearchModule for the URL, oldest first, in the
// desktop_link_details context; one share per conversation.
func TestLinkShares(t *testing.T) {
	wantForm(t, "link details", linkDetailsParams("https://x.example/a"), map[string]string{"module": "messages",
		"query": "https://x.example/a", "page": "1", "extracts": "1", "highlight": "1", "max_extract_len": "200",
		"extra_message_data": "1", "no_user_profile": "1", "count": "20", "file_title_only": "false",
		"query_rewrite_disabled": "false", "include_files_shares": "1", "search_context": "desktop_link_details",
		"sort": "timestamp", "sort_dir": "asc"})
	a, fs := channelFilesFake(t)
	ctx := context.Background()
	got, err := a.LinkShares(ctx, fakeslack.LinkSharedTwice)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Channel != fakeslack.FilesChannelID || got[0].Channel == fakeslack.FilesChannelID {
		t.Fatalf("shares %+v", got)
	}
	if got[0].Message.TS >= got[1].Message.TS || got[0].Message.User == "" {
		t.Errorf("not oldest first: %s, %s", got[0].Message.TS, got[1].Message.TS)
	}
	if forms := fs.SearchForms("search.modules.messages"); len(forms) != 1 || forms[0].Get("search_context") != "desktop_link_details" {
		t.Errorf("forms %v", forms)
	}
	one, err := a.LinkShares(ctx, "https://status.example.net/")
	if err != nil || len(one) != 1 {
		t.Errorf("one share: %+v %v", one, err)
	}
}

// Hide, show and move: conversations.removeTab {id, channel_id},
// conversations.addTab {type, channel_id}, conversations.moveTab
// {channel_id, id, after}; TabOrder sees hidden tabs.
func TestChannelTabWrites(t *testing.T) {
	a, fs := channelFilesFake(t)
	ctx := context.Background()
	ch := fakeslack.FilesChannelID
	if err := a.HideTab(ctx, ch, "files"); err != nil {
		t.Fatal(err)
	}
	order, err := a.TabOrder(ctx, ch)
	if err != nil || len(order) != 1 || !order[0].Disabled {
		t.Fatalf("after hide %+v %v", order, err)
	}
	if tabs, _ := a.Tabs(ctx, ch); len(tabs) != 0 {
		t.Errorf("the bar still shows %+v", tabs)
	}
	if err := a.ShowTab(ctx, ch, "files"); err != nil {
		t.Fatal(err)
	}
	if order, _ = a.TabOrder(ctx, ch); len(order) != 1 || order[0].Disabled {
		t.Fatalf("after show %+v", order)
	}
	fs.SetGalleryTabs("files", "workflows", "pins")
	got, err := a.MoveTab(ctx, ch, "files", "pins")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != "workflows" || got[2].ID != "files" {
		t.Fatalf("moved %+v", got)
	}
	if _, err := a.MoveTab(ctx, ch, "pins", ""); err != nil {
		t.Fatal(err)
	}
	if g := fs.GalleryTabs(); len(g) != 3 || g[0] != "pins" {
		t.Errorf("tabs %v", g)
	}
	w := fs.TabWrites()
	if len(w) != 4 {
		t.Fatalf("%d writes", len(w))
	}
	wantForm(t, "removeTab", w[0], map[string]string{"method": "conversations.removeTab", "id": "files", "channel_id": ch})
	wantForm(t, "addTab", w[1], map[string]string{"method": "conversations.addTab", "type": "files", "channel_id": ch})
	wantForm(t, "moveTab", w[2], map[string]string{"method": "conversations.moveTab", "id": "files", "after": "pins", "channel_id": ch})
	wantForm(t, "moveTab first", w[3], map[string]string{"method": "conversations.moveTab", "id": "pins", "channel_id": ch})
}

// MoveTabAfter is ManageChannelTabs' after: the last tab before the new
// place, never Messages.
func TestMoveTabAfter(t *testing.T) {
	o := []TabState{{ID: "channel", Type: "channel"}, {ID: "files", Type: "files"}, {ID: "pins", Type: "pins"}, {ID: "Ct1", Type: "canvas"}}
	for _, c := range []struct {
		from, to  int
		id, after string
		ok        bool
	}{
		{1, 2, "files", "pins", true},
		{2, 1, "pins", "", true}, // first after Messages: no after
		{3, 2, "Ct1", "files", true},
		{1, 3, "files", "Ct1", true},
		{1, 1, "", "", false},
		{0, 9, "", "", false},
	} {
		id, after, ok := MoveTabAfter(o, c.from, c.to)
		if id != c.id || after != c.after || ok != c.ok {
			t.Errorf("%d→%d: %q %q %v, want %q %q %v", c.from, c.to, id, after, ok, c.id, c.after, c.ok)
		}
	}
}

// useCanEditTabs against fakeslack's Grid (files-links-2's check, now the
// one CanEditTabs): a member of a live channel may edit with the
// MANAGE_CHANNEL_TABS grant; without it, archived, or under
// channel_managers for a member who manages nothing, no. The grant is
// read from the permission store, so each case waits for its answer.
func TestCanEditTabsOnGrid(t *testing.T) {
	ch := fakeslack.FilesChannelID
	member := slack.Conversation{ID: ch, Name: "files-gallery", IsChannel: true, IsMember: true}
	app := func(grant bool) *App {
		a, fs := channelFilesFake(t)
		// the fake grants MANAGE_CHANNEL_TABS for any channel by default
		// (pins-folders' tests rely on it): withhold it explicitly
		fs.Permissions = map[string][]string{ch: {}}
		if grant {
			fs.Permissions = map[string][]string{ch: {PermManageChannelTabs}}
		}
		return a
	}
	a := app(false)
	if a.CanEditTabs(ch) {
		t.Error("an unknown conversation is editable")
	}
	a.S.PutConv(member)
	waitGrants(t, a, ch)
	if a.CanEditTabs(ch) {
		t.Error("on Grid without MANAGE_CHANNEL_TABS a member edits tabs")
	}
	a = app(true)
	a.S.PutConv(member)
	waitGrants(t, a, ch)
	if !a.CanEditTabs(ch) {
		t.Error("a member with MANAGE_CHANNEL_TABS can't edit tabs")
	}
	archived := member
	archived.IsArchived = true
	a.S.PutConv(archived)
	if a.CanEditTabs(ch) {
		t.Error("an archived channel's tabs are editable")
	}
	managed := member
	managed.Creator, managed.Properties = "U0SOMEONE", json.RawMessage(`{"who_can_manage_tabs":"channel_managers"}`)
	a.S.PutConv(managed)
	if a.CanEditTabs(ch) {
		t.Error("channel_managers: a member who manages nothing can edit")
	}
}

// The tab kinds as AkE0 and mwX5 sort them (tabs-3).
func TestTabKinds(t *testing.T) {
	for _, c := range []struct {
		id, typ                              string
		static, known, rename, edit, sys, dr bool
	}{
		{"channel", "channel", true, true, false, false, false, false},
		{"files", "files", false, true, false, true, true, true},
		{"bookmarks", "bookmarks", false, true, false, true, true, true},
		{"workflows", "workflows", false, true, false, true, true, true},
		{"CtCANVAS01", "canvas", false, false, true, true, false, true},
		{"CtLIST0001", "list", false, false, true, true, false, true},
		{"CtFOLDER01", "folder", false, false, true, true, false, true},
		{"CtAB12CD34", "code_channel_view", true, false, false, false, false, true},
		{"Ctlower123", "code_channel_view", true, false, false, false, false, false},
	} {
		if got := StaticTabType(c.typ); got != c.static {
			t.Errorf("%s static %v", c.id, got)
		}
		if got := KnownTabID(c.id); got != c.known {
			t.Errorf("%s known %v", c.id, got)
		}
		if got := RenameableTab(c.typ); got != c.rename {
			t.Errorf("%s renameable %v", c.id, got)
		}
		if got := EditableTab(c.typ); got != c.edit {
			t.Errorf("%s editable %v", c.id, got)
		}
		if got := EditableSystemTab(c.typ); got != c.sys {
			t.Errorf("%s editable system %v", c.id, got)
		}
		if got := DraggableTab(c.id, c.typ); got != c.dr {
			t.Errorf("%s draggable %v", c.id, got)
		}
	}
}

// updateTabOrderByIndex: the bar's drop index (calculateDropIndex) to
// conversations.moveTab's id and after.
func TestMoveTabByIndex(t *testing.T) {
	bar := []TabState{{ID: "channel", Type: "channel"}, {ID: "files", Type: "files"}, {ID: "CtA", Type: "canvas"},
		{ID: "CtB", Type: "list"}, {ID: "CtF", Type: "folder"}}
	for _, c := range []struct {
		src, dst  int
		id, after string
		ok        bool
	}{
		{3, 1, "CtB", "", true},      // onto Files & links' left: first after Messages
		{3, 2, "CtB", "files", true}, // onto the canvas's left
		{1, 2, "files", "CtA", true}, // dragged right: lands behind the tab it was dropped on's left neighbour
		{1, 4, "files", "CtF", true}, // the last tab's right side
		{1, 3, "files", "CtB", true},
		{2, 2, "", "", false},
		{9, 1, "", "", false},
	} {
		id, after, ok := MoveTabByIndex(bar, c.src, c.dst)
		if id != c.id || after != c.after || ok != c.ok {
			t.Errorf("%d→%d: %q %q %v, want %q %q %v", c.src, c.dst, id, after, ok, c.id, c.after, c.ok)
		}
	}
}

// Rename tab and Remove tab: conversations.updateTab and removeTab
// (keep_file_share only from Keep); maybeOpenRemoveFileTabConfirmationModal
// asks only for a canvas or list shared nowhere else.
func TestTabRenameRemove(t *testing.T) {
	a, f := testApp(t)
	ctx := context.Background()
	f.reply["conversations.updateTab"] = `{"ok":true}`
	f.reply["conversations.removeTab"] = `{"ok":true}`
	if err := a.RenameTab(ctx, "C1", "CtA", "Plan"); err != nil {
		t.Fatal(err)
	}
	if got := f.last("conversations.updateTab"); got.Get("id") != "CtA" || got.Get("channel_id") != "C1" || got.Get("label") != "Plan" ||
		got.Get("reason") != "updateTabLabel" {
		t.Errorf("updateTab %v", got)
	}
	if err := a.RemoveChannelTab(ctx, "C1", "CtA", true); err != nil {
		t.Fatal(err)
	}
	if got := f.last("conversations.removeTab"); got.Get("id") != "CtA" || got.Get("keep_file_share") != "true" ||
		got.Get("reason") != "remove-channel-tab" {
		t.Errorf("removeTab (keep) %v", got)
	}
	if err := a.RemoveChannelTab(ctx, "C1", "CtA", false); err != nil {
		t.Fatal(err)
	}
	if got := f.last("conversations.removeTab"); got.Has("keep_file_share") {
		t.Errorf("removeTab (remove access) %v", got)
	}

	f.reply["files.info"] = `{"ok":true,"file":{"id":"F1","mode":"quip","filetype":"quip"}}`
	f.reply["files.hasShares"] = `{"ok":true,"has_shares":false}`
	if what, list, err := a.FileTabRemoval(ctx, "C1", "F1"); err != nil || what != FileTabRemoveAsk || list {
		t.Errorf("a canvas shared only here: %v %v %v", what, list, err)
	}
	if got := f.last("files.hasShares"); got.Get("file_id") != "F1" || got.Get("channel_id") != "C1" ||
		got.Get("exclude_channel_tab_shares") != "true" {
		t.Errorf("hasShares %v", got)
	}
	f.reply["files.hasShares"] = `{"ok":true,"has_shares":true}`
	if what, _, _ := a.FileTabRemoval(ctx, "C1", "F1"); what != FileTabRemoveNow {
		t.Errorf("a canvas shared elsewhere asks (%v)", what)
	}
	f.reply["files.hasShares"] = `{"ok":true,"has_shares":false}`
	f.reply["files.info"] = `{"ok":true,"file":{"id":"F1","mode":"list","filetype":"list","org_or_workspace_access":"read"}}`
	if what, list, _ := a.FileTabRemoval(ctx, "C1", "F1"); what != FileTabRemoveNow || !list {
		t.Errorf("a list shared with the org asks (%v %v)", what, list)
	}
	f.reply["files.info"] = `{"ok":true,"file":{"id":"F1","mode":"list","filetype":"list","org_or_workspace_access":"none"}}`
	if what, list, _ := a.FileTabRemoval(ctx, "C1", "F1"); what != FileTabRemoveAsk || !list {
		t.Errorf("a list shared nowhere: %v %v", what, list)
	}
	a.S.PutConv(slack.Conversation{ID: "C1", Name: "general", IsChannel: true, IsMember: true,
		Properties: json.RawMessage(`{"channel_knowledge_canvas":{"file_id":"F1"}}`)})
	if what, _, _ := a.FileTabRemoval(ctx, "C1", "F1"); what != FileTabRemoveKnowledge {
		t.Errorf("the knowledge canvas: %v", what)
	}
	a.S.PutConv(slack.Conversation{ID: "C1", Name: "general", IsChannel: true, IsMember: true,
		Properties: json.RawMessage(`{"channel_knowledge_canvas":{"file_id":"F1","is_enabled":false}}`)})
	if what, _, _ := a.FileTabRemoval(ctx, "C1", "F1"); what == FileTabRemoveKnowledge {
		t.Error("a disabled knowledge canvas still asks about the refresh")
	}
}

// The Pins tab's store (channel_pins.go) and the folders' bookmarks
// (bookmark_folders.go) against internal/fakeslack's #pins-gallery: the
// calls Slack makes, with its args, the order, and the realtime events.

func pfApp(t *testing.T) (*App, *fakeslack.Server, *eventLog) {
	t.Helper()
	sz := fakeslack.Small
	sz.PinsFolders = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	evs, stop := a.Subscribe()
	t.Cleanup(stop)
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.SetRealtime(true)
	waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "connection" && ev.Connected })
	l := &eventLog{}
	go func() {
		for ev := range evs {
			l.add(ev)
		}
	}()
	return a, fs, l
}

func waitPins(t *testing.T, a *App, what string, ok func([]PinsTabItem) bool) []PinsTabItem {
	t.Helper()
	dl := time.Now().Add(5 * time.Second)
	for {
		items, loaded := a.PinsTab(fakeslack.PinsChannelID)
		if loaded && ok(items) {
			return items
		}
		if time.Now().After(dl) {
			t.Fatalf("%s: loaded %v, items %+v", what, loaded, items)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func pinKeys(items []PinsTabItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Key()
	}
	return out
}

// fetchPinsList: pins.list {channel, reason "fetchPinsList"} once, the
// rows in its order (newest pin first, the file after); pin_added
// prepends, pin_removed removes; Remove pin is pins.remove {channel,
// timestamp, reason "unpin-message"} with the row gone at once.
func TestPinsTabLikeSlack(t *testing.T) {
	a, fs, _ := pfApp(t)
	ch := fakeslack.PinsChannelID
	if items, loaded := a.PinsTab(ch); loaded || len(items) != 0 {
		t.Fatalf("first read: loaded %v items %d", loaded, len(items))
	}
	items := waitPins(t, a, "the pins", func(items []PinsTabItem) bool { return len(items) == 4 })
	want := append(append([]string{}, fakeslack.PinnedTS...), fakeslack.PinsFileID)
	if got := pinKeys(items); !equalStrings(got, want) {
		t.Errorf("rows %v, want %v", got, want)
	}
	if items[3].Type != "file" || items[3].File == nil || items[3].File.Title != "Q3 metrics" {
		t.Errorf("file row %+v", items[3])
	}
	for _, it := range items[:3] {
		if it.Type != "message" || it.Msg == nil || it.Channel != ch {
			t.Errorf("message row %+v", it)
		}
	}
	forms := fs.PinsFoldersForms("pins.list")
	if len(forms) != 1 || forms[0].Get("channel") != ch || forms[0].Get("reason") != "fetchPinsList" {
		t.Errorf("pins.list forms %v", forms)
	}
	a.PinsTab(ch) // fresh: no second fetch
	if n := len(fs.PinsFoldersForms("pins.list")); n != 1 {
		t.Errorf("%d pins.list calls", n)
	}

	// pin_added: first
	ts := fakeslack.PinsTS(1)
	ev, code := fs.Pin(fakeslack.SelfID, ch, ts, true)
	if code != "" {
		t.Fatal(code)
	}
	fs.Push(ev)
	waitPins(t, a, "pin_added", func(items []PinsTabItem) bool { return len(items) == 5 && items[0].TS == ts })
	// pin_removed: gone
	ev, _ = fs.Pin(fakeslack.SelfID, ch, ts, false)
	fs.Push(ev)
	waitPins(t, a, "pin_removed", func(items []PinsTabItem) bool { return len(items) == 4 && items[0].TS != ts })

	// Remove pin from the tab
	items, _ = a.PinsTab(ch)
	if err := a.UnpinFromTab(context.Background(), items[0]); err != nil {
		t.Fatal(err)
	}
	if items2, _ := a.PinsTab(ch); len(items2) != 3 || items2[0].TS == items[0].TS {
		t.Errorf("after Remove pin: %v", pinKeys(items2))
	}
	rf := fs.PinsFoldersForms("pins.remove")
	if len(rf) != 1 || rf[0].Get("channel") != ch || rf[0].Get("timestamp") != items[0].TS || rf[0].Get("reason") != "unpin-message" {
		t.Errorf("pins.remove forms %v", rf)
	}
	// a file's Remove pin is removePinnedItem alone
	file := items[len(items)-1]
	if err := a.UnpinFromTab(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	if items3, _ := a.PinsTab(ch); len(items3) != 2 {
		t.Errorf("after the file's Remove pin: %v", pinKeys(items3))
	}
	if n := len(fs.PinsFoldersForms("pins.remove")); n != 1 {
		t.Errorf("%d pins.remove calls, want the message's alone", n)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func waitBookmarks(t *testing.T, a *App, what string, ok func([]Bookmark) bool) []Bookmark {
	t.Helper()
	dl := time.Now().Add(5 * time.Second)
	for {
		all, loaded := a.ChannelBookmarks(fakeslack.PinsChannelID)
		if loaded && ok(all) {
			return all
		}
		if time.Now().After(dl) {
			t.Fatalf("%s: loaded %v, %+v", what, loaded, all)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func bmIDs(bs []Bookmark) []string {
	out := make([]string, len(bs))
	for i, b := range bs {
		out[i] = b.ID
	}
	return out
}

// The folders: bookmarks.list {channel, include_folders,
// include_legacy_workflows}; a folder's rows by rank, the loose ones
// apart; add, edit, remove and reorder with Slack's args, their
// bookmark_* events keeping the store current.
func TestBookmarkFoldersLikeSlack(t *testing.T) {
	a, fs, _ := pfApp(t)
	ch := fakeslack.PinsChannelID
	all := waitBookmarks(t, a, "the bookmarks", func(b []Bookmark) bool { return len(b) == 8 })
	lf := fs.PinsFoldersForms("bookmarks.list")
	if len(lf) == 0 || lf[0].Get("channel") != ch || lf[0].Get("include_folders") != "true" ||
		lf[0].Get("include_legacy_workflows") != "true" || lf[0].Get("reason") != "bookmarks-list-api" {
		t.Errorf("bookmarks.list forms %v", lf)
	}
	rows, _ := FolderRows(all, fakeslack.PinsFolderID)
	if got := bmIDs(rows); !equalStrings(got, []string{"Bk0PINSL1", "Bk0PINSL2", "Bk0PINSL3", "Bk0PINSF1"}) {
		t.Errorf("Design docs rows %v", got)
	}
	loose, _ := FolderRows(all, "")
	if got := bmIDs(loose); !equalStrings(got, []string{"Bk0PINSL4", "Bk0PINSL5"}) {
		t.Errorf("loose rows %v (the folders aren't rows)", got)
	}
	if e, _ := FolderRows(all, fakeslack.PinsEmptyFolderID); len(e) != 0 {
		t.Errorf("empty folder rows %v", bmIDs(e))
	}

	// add
	ctx := context.Background()
	b, err := a.AddFolderLink(ctx, ch, fakeslack.PinsFolderID, "https://new.example.com/x", "New thing")
	if err != nil {
		t.Fatal(err)
	}
	af := fs.PinsFoldersForms("bookmarks.add")
	if len(af) != 1 || af[0].Get("channel") != ch || af[0].Get("link") != "https://new.example.com/x" || af[0].Get("title") != "New thing" ||
		af[0].Get("type") != "link" || af[0].Get("parent_id") != fakeslack.PinsFolderID || af[0].Get("reason") != "bookmarks-add-api" {
		t.Errorf("bookmarks.add forms %v", af)
	}
	waitBookmarks(t, a, "the added link", func(all []Bookmark) bool {
		r, _ := FolderRows(all, fakeslack.PinsFolderID)
		return len(r) == 5 && r[4].ID == b.ID
	})
	// edit
	if _, err := a.EditFolderLink(ctx, ch, b, "https://new.example.com/y", "Renamed"); err != nil {
		t.Fatal(err)
	}
	ef := fs.PinsFoldersForms("bookmarks.edit")
	if len(ef) != 1 || ef[0].Get("bookmark") != b.ID || ef[0].Get("link") != "https://new.example.com/y" || ef[0].Get("title") != "Renamed" ||
		ef[0].Get("type") != "link" || ef[0].Get("channel") != ch {
		t.Errorf("bookmarks.edit forms %v", ef)
	}
	// reorder: the last row to the top
	if err := a.ReorderFolderBookmark(ctx, ch, fakeslack.PinsFolderID, b.ID, 0); err != nil {
		t.Fatal(err)
	}
	of := fs.PinsFoldersForms("bookmarks.reorder")
	if len(of) != 1 || of[0].Get("center") != b.ID || of[0].Get("left") != "" || of[0].Get("right") != "Bk0PINSL1" ||
		of[0].Get("parent_id") != fakeslack.PinsFolderID || of[0].Get("bookmark_type") != "link" || of[0].Get("channel") != ch {
		t.Errorf("bookmarks.reorder forms %v", of)
	}
	waitBookmarks(t, a, "the reordered rows", func(all []Bookmark) bool {
		r, _ := FolderRows(all, fakeslack.PinsFolderID)
		return len(r) == 5 && r[0].ID == b.ID && r[1].ID == "Bk0PINSL1"
	})
	// remove
	if err := a.RemoveFolderBookmark(ctx, ch, Bookmark{ID: "Bk0PINSL2", Type: "link"}); err != nil {
		t.Fatal(err)
	}
	rf := fs.PinsFoldersForms("bookmarks.remove")
	if len(rf) != 1 || rf[0].Get("bookmark") != "Bk0PINSL2" || rf[0].Get("type") != "link" || rf[0].Get("reason") != "bookmarks-remove-api" {
		t.Errorf("bookmarks.remove forms %v", rf)
	}
	waitBookmarks(t, a, "the removed link", func(all []Bookmark) bool {
		r, _ := FolderRows(all, fakeslack.PinsFolderID)
		for _, x := range r {
			if x.ID == "Bk0PINSL2" {
				return false
			}
		}
		return len(r) == 4
	})
	// rename the folder tab
	if err := a.RenameFolderTab(ctx, ch, fakeslack.PinsFolderTabID, "Design", "folder_tab_view_header"); err != nil {
		t.Fatal(err)
	}
	uf := fs.PinsFoldersForms("conversations.updateTab")
	if len(uf) != 1 || uf[0].Get("id") != fakeslack.PinsFolderTabID || uf[0].Get("channel_id") != ch || uf[0].Get("label") != "Design" ||
		uf[0].Get("reason") != "folder_tab_view_header" {
		t.Errorf("conversations.updateTab forms %v", uf)
	}
}

// shouldShowBookmark: workflows (shortcuts) aren't rows; a "Workflows"
// folder shows only with something shown in it.
func TestFolderRowsShouldShow(t *testing.T) {
	all := []Bookmark{
		{ID: "F1", Type: "local_folder", Title: "Workflows"},
		{ID: "S1", Type: "shortcut", ParentID: "F1", Rank: "a"},
		{ID: "L1", Type: "link", Rank: "b"},
		{ID: "L2", Type: "link", Rank: "a"},
		{ID: "M1", Type: "pinned_message", Rank: "c"},
	}
	rows, wf := FolderRows(all, "F1")
	if len(rows) != 0 || !wf {
		t.Errorf("F1 rows %v, workflows %v", bmIDs(rows), wf)
	}
	rows, _ = FolderRows(all, "")
	if got := bmIDs(rows); !equalStrings(got, []string{"L2", "L1"}) {
		t.Errorf("loose rows %v", got)
	}
	if shouldShowBookmark(all, all[0]) {
		t.Error("an empty Workflows folder is shown")
	}
}

// The pins refetcher (LoZG, no maxAge) keeps a channel's pins until a
// slow reconnect: a fast reconnect (the gateway's reconnect_url) leaves
// them, any other connect bumps slowConnectionCount and the next read
// clears the rows and runs pins.list again.
func TestPinsRefetchAfterSlowReconnect(t *testing.T) {
	a, fs, l := pfApp(t)
	ch := fakeslack.PinsChannelID
	a.PinsTab(ch)
	waitPins(t, a, "the pins", func(items []PinsTabItem) bool { return len(items) == 4 })
	if n := len(fs.PinsFoldersForms("pins.list")); n != 1 {
		t.Fatalf("%d pins.list calls, want 1", n)
	}
	a.socketConnected(true)
	if _, loaded := a.PinsTab(ch); !loaded {
		t.Fatal("a fast reconnect made the pins stale")
	}
	time.Sleep(50 * time.Millisecond)
	if n := len(fs.PinsFoldersForms("pins.list")); n != 1 {
		t.Fatalf("a fast reconnect refetched: %d pins.list calls", n)
	}
	before := len(l.all())
	a.socketConnected(false)
	l.wait(t, "the pins_tab event after the slow reconnect", func(evs []Event) bool {
		for _, ev := range evs[min(before, len(evs)):] {
			if ev.Type == "pins_tab" && ev.Channel == ch {
				return true
			}
		}
		return false
	})
	if items, loaded := a.PinsTab(ch); loaded || len(items) != 0 {
		t.Fatalf("after a slow reconnect the first read is loading with no rows (clearPinnedItems): loaded %v, %d rows", loaded, len(items))
	}
	waitPins(t, a, "the refetched pins", func(items []PinsTabItem) bool { return len(items) == 4 })
	if f := fs.PinsFoldersForms("pins.list"); len(f) != 2 || f[1].Get("reason") != "fetchPinsList" {
		t.Fatalf("pins.list after the slow reconnect: %v", f)
	}
}

// onMoveBookmark (bookmarks.reorder {channel, parent_id, center,
// bookmark_type, entity_id}, no neighbours; none for the loose folder),
// addBookmarkFolderForChannel (bookmarks.add {channel, title, type
// folder}), uploadFilesToChannelFolder (the cap; each file uploaded,
// files.info with its reason, bookmarks.add type file into the folder)
// and a picked file's bookmarks.add with its access_level.
func TestFolderMoveUploadLikeSlack(t *testing.T) {
	a, fs, _ := pfApp(t)
	ch := fakeslack.PinsChannelID
	ctx := context.Background()
	all := waitBookmarks(t, a, "the bookmarks", func(b []Bookmark) bool { return len(b) == 8 })
	var doc Bookmark
	for _, b := range all {
		if b.ID == "Bk0PINSF1" {
			doc = b
		}
	}
	// into the empty folder
	if err := a.MoveFolderBookmark(ctx, ch, doc, fakeslack.PinsEmptyFolderID); err != nil {
		t.Fatal(err)
	}
	rf := fs.PinsFoldersForms("bookmarks.reorder")
	if len(rf) != 1 || rf[0].Get("parent_id") != fakeslack.PinsEmptyFolderID || rf[0].Get("center") != doc.ID ||
		rf[0].Get("bookmark_type") != "file" || rf[0].Get("entity_id") != fakeslack.PinsDocFileID || rf[0].Has("left") || rf[0].Has("right") {
		t.Fatalf("move: bookmarks.reorder %v", rf)
	}
	all = waitBookmarks(t, a, "the moved file", func(b []Bookmark) bool {
		rows, _ := FolderRows(b, fakeslack.PinsEmptyFolderID)
		return len(rows) == 1 && rows[0].ID == doc.ID
	})
	// out to the channel's loose Bookmarks folder
	for _, b := range all {
		if b.ID == doc.ID {
			doc = b
		}
	}
	if err := a.MoveFolderBookmark(ctx, ch, doc, ""); err != nil {
		t.Fatal(err)
	}
	if rf := fs.PinsFoldersForms("bookmarks.reorder"); len(rf) != 2 || rf[1].Has("parent_id") {
		t.Fatalf("move to Bookmarks: bookmarks.reorder %v", rf)
	}
	waitBookmarks(t, a, "the loose file", func(b []Bookmark) bool {
		rows, _ := FolderRows(b, "")
		return slices.ContainsFunc(rows, func(r Bookmark) bool { return r.ID == doc.ID })
	})

	// a new folder
	f, err := a.AddBookmarkFolder(ctx, ch, "Specs")
	if err != nil || f.Type != "local_folder" || f.Title != "Specs" {
		t.Fatalf("AddBookmarkFolder = %+v, %v", f, err)
	}
	af := fs.PinsFoldersForms("bookmarks.add")
	if l := af[len(af)-1]; l.Get("type") != "folder" || l.Get("title") != "Specs" || l.Get("reason") != "bookmarks-add-folder-api" || l.Has("link") {
		t.Errorf("folder bookmarks.add %v", l)
	}

	// the cap
	if err := a.CheckFolderUpload(ctx, ch, MaxTabItems); err != ErrTooManyBookmarks {
		t.Errorf("CheckFolderUpload at the cap = %v", err)
	}
	if err := a.CheckFolderUpload(ctx, ch, 2); err != nil {
		t.Errorf("CheckFolderUpload = %v", err)
	}
	// two files into Specs
	failed := a.UploadFilesToFolder(ctx, ch, f.ID, []UploadFile{
		{Name: "notes.txt", Title: "notes.txt", Data: []byte("synthetic notes")},
		{Name: "plan.md", Title: "plan.md", Data: []byte("# synthetic plan")},
	})
	if len(failed) != 0 {
		t.Fatalf("failed uploads %v", failed)
	}
	if p := a.FolderUploads(ch, f.ID); len(p) != 0 {
		t.Errorf("pending after the uploads: %v", p)
	}
	all = waitBookmarks(t, a, "the uploaded files", func(b []Bookmark) bool {
		rows, _ := FolderRows(b, f.ID)
		return len(rows) == 2
	})
	n := 0
	for _, l := range fs.PinsFoldersForms("bookmarks.add") {
		if l.Get("type") == "file" && l.Get("parent_id") == f.ID {
			n++
			if l.Get("entity_id") == "" || l.Get("link") == "" || l.Get("reason") != "bookmarks-add-api" {
				t.Errorf("file bookmarks.add %v", l)
			}
		}
	}
	if n != 2 {
		t.Errorf("%d file bookmarks.add into Specs, want 2", n)
	}

	// a picked canvas with its access level
	if _, err := a.AddFolderFile(ctx, ch, f.ID, File{ID: "F0CANVAS01", Title: "Plan", Permalink: "https://example.com/docs/F0CANVAS01", IsCanvas: true}, "read"); err != nil {
		t.Fatal(err)
	}
	af = fs.PinsFoldersForms("bookmarks.add")
	if l := af[len(af)-1]; l.Get("access_level") != "read" || l.Get("entity_id") != "F0CANVAS01" || l.Get("type") != "file" {
		t.Errorf("picked bookmarks.add %v", l)
	}
	if !a.FolderShareDirect(ch, File{Channels: []string{ch}}) || a.FolderShareDirect(ch, File{Mode: "hosted"}) || !a.FolderShareDirect(ch, File{Mode: "external"}) {
		t.Error("FolderShareDirect: shared here or external add at once, else the prompt")
	}
}

// useCanEditTabs (mwX5 Ln) over the channel managers store (hRtB), which
// only the managers reads fill (evGV) and which outlives a restart.
func TestCanEditTabsLikeSlack(t *testing.T) {
	a, f := testApp(t)
	props := json.RawMessage(`{"who_can_manage_tabs":"channel_managers"}`)
	a.S.PutConv(slack.Conversation{ID: "C2", Name: "managed", IsChannel: true, IsMember: true, Creator: "USELF", Properties: props})
	a.S.PutConv(slack.Conversation{ID: "C3", Name: "old", IsChannel: true, IsMember: true, IsArchived: true})
	a.setTeamPlan("std", "")
	f.reply["info"] = `{"ok":true,"allowed":[]}`

	if !a.CanEditTabs("C1") {
		t.Error("everyone may edit a channel's tabs without who_can_manage_tabs")
	}
	if a.CanEditTabs("C3") || a.CanEditTabs("C9") {
		t.Error("an archived or unknown channel's tabs are editable")
	}
	ro := true // canUserPostInChannel: a read-only (announcement) channel
	a.S.PutConv(slack.Conversation{ID: "C4", Name: "announce", IsChannel: true, IsMember: true, IsReadOnly: &ro})
	if a.CanEditTabs("C4") {
		t.Error("a member who can't post may edit the tabs")
	}
	waitGrants(t, a, "C2")
	if a.CanEditTabs("C2") {
		t.Error("channel_managers on a paid team: the creator who isn't a manager may edit")
	}
	// an admin doesn't pass on a paid team either (Slack lets only
	// managers and who may assign them)
	a.S.Lock()
	a.S.Self.IsAdmin = true
	a.S.Unlock()
	u := *mustUser(a.S, "USELF")
	u.IsAdmin = true
	a.S.PutUsers([]slack.User{u})
	if !a.CanEditTabs("C2") {
		t.Error("canUserEditChannelManagers: a workspace admin may edit the tabs")
	}
	u.IsAdmin = false
	a.S.PutUsers([]slack.User{u})
	a.S.Lock()
	a.S.Self.IsAdmin = false
	a.S.Unlock()

	// the details' managers read fills the store: now a manager
	f.reply["admin.roles.entity.listAssignments"] = `{"ok":true,"role_assignments":[{"role_id":"Rl0A","users":["USELF","U1"]}]}`
	if _, err := a.Managers(context.Background(), "C2"); err != nil {
		t.Fatal(err)
	}
	if got := f.last("admin.roles.entity.listAssignments"); got.Get("entity_id") != "C2" || got.Get("reason") != "fetch-channel-managers" {
		t.Errorf("listAssignments args = %v", got)
	}
	if !a.CanEditTabs("C2") {
		t.Error("a channel manager may not edit the tabs")
	}

	// ASSIGN_CHANNEL_MANAGER lets a member in too
	a.setChannelManagers("C2", []string{"U1"})
	forgetGrants(a)
	f.reply["info"] = `{"ok":true,"allowed":["ASSIGN_CHANNEL_MANAGER"]}`
	waitGrants(t, a, "C2")
	if !a.CanEditTabs("C2") {
		t.Error("ASSIGN_CHANNEL_MANAGER doesn't let the viewer edit the tabs")
	}
	forgetGrants(a)
	f.reply["info"] = `{"ok":true,"allowed":[]}`
	waitGrants(t, a, "C2")

	// a free team: the creator (or an admin) may
	a.setTeamPlan("", "")
	if !a.CanEditTabs("C2") {
		t.Error("free team: the channel's creator may not edit the tabs")
	}
	a.S.PutConv(slack.Conversation{ID: "C4", Name: "theirs", IsChannel: true, IsMember: true, Creator: "U2", Properties: props})
	if a.CanEditTabs("C4") {
		t.Error("free team: a member who didn't create the channel may edit")
	}

	// Grid with no who_can_manage_tabs: the MANAGE_CHANNEL_TABS grant
	a.setTeamPlan("enterprise", "E1")
	waitGrants(t, a, "C1")
	if a.CanEditTabs("C1") {
		t.Error("Grid: tabs editable without MANAGE_CHANNEL_TABS")
	}
	forgetGrants(a)
	f.reply["info"] = `{"ok":true,"allowed":["MANAGE_CHANNEL_TABS"]}`
	waitGrants(t, a, "C1")
	if !a.CanEditTabs("C1") {
		t.Error("Grid: MANAGE_CHANNEL_TABS doesn't let the viewer edit")
	}
}

// The store is persisted (persistenceEnabled): a restart reads the
// managers the last session fetched.
func TestChannelManagersPersist(t *testing.T) {
	dir := t.TempDir()
	f := newFake(t)
	f.reply["admin.roles.entity.listAssignments"] = `{"ok":true,"role_assignments":[{"role_id":"Rl0A","users":["USELF"]}]}`
	mk := func() *App {
		c := slack.New(slack.Creds{Token: "xoxc-test", UserID: "USELF", Team: "T1", TeamURL: f.srv.URL + "/"})
		c.EdgeURL = f.srv.URL + "/edge/"
		s := store.New(dir)
		s.PutUsers([]slack.User{{ID: "USELF", Name: "me"}})
		s.PutConv(slack.Conversation{ID: "C2", Name: "managed", IsChannel: true, IsMember: true,
			Properties: json.RawMessage(`{"who_can_manage_tabs":"channel_managers"}`)})
		a := New(c, s)
		a.S.Self = *mustUser(s, "USELF")
		a.setTeamPlan("std", "")
		return a
	}
	a := mk()
	if _, err := a.Managers(context.Background(), "C2"); err != nil {
		t.Fatal(err)
	}
	b := mk()
	dl := time.Now().Add(2 * time.Second)
	for !b.CanEditTabs("C2") {
		if time.Now().After(dl) {
			t.Fatalf("the restarted app forgot the managers: %v", b.ChannelManagerIDs("C2"))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Synthetic fixtures only: the roster menu's Channel Manager items
// (IaDetailsPopoverMemberItemActionsMenu's q and T over yfw4 B) and the
// admin.roles writes behind them (rwVl, HVho).

// managersApp is testApp with a public channel C2 the viewer is in on a
// paid team, U1 its manager, and a guest, an external member, a bot and
// a deactivated member to ask about.
func managersApp(t *testing.T, grants string) (*App, *fakeSlack) {
	t.Helper()
	a, f := testApp(t)
	a.setTeamPlan("std", "")
	a.S.PutConv(slack.Conversation{ID: "C2", Name: "managed", IsChannel: true, IsMember: true})
	a.S.PutUsers([]slack.User{
		{ID: "UGUEST", Name: "guest", IsRestricted: true},
		{ID: "UXTRN", Name: "partner", TeamID: "TOTHER", Profile: slack.Profile{Team: "TOTHER"}},
	})
	a.setChannelManagers("C2", []string{"U1"})
	f.reply["info"] = `{"ok":true,"allowed":[` + grants + `]}`
	waitGrants(t, a, "C2")
	return a, f
}

func TestChannelTabs(t *testing.T) {
	t.Run("ChannelManagerItemsLikeSlack", func(t *testing.T) {
		a, _ := managersApp(t, `"ASSIGN_CHANNEL_MANAGER"`)
		if !a.CanEditChannelManagers("C2") {
			t.Fatal("ASSIGN_CHANNEL_MANAGER doesn't let a member edit the managers")
		}
		for _, c := range []struct {
			id           string
			remove, make bool
		}{
			{"U1", true, false},      // a manager: Remove from Channel Managers
			{"U2", false, true},      // a member: Make Channel Manager
			{"USELF", false, true},   // the viewer's own row too
			{"UGUEST", false, false}, // is_restricted
			{"UXTRN", false, false},  // external
			{"UB", false, false},     // a bot under agent_channel_header (the account's on)
			{channelExpertID, false, false},
		} {
			if got := a.CanRemoveFromChannelManagers("C2", c.id); got != c.remove {
				t.Errorf("%s: Remove from Channel Managers %v, want %v", c.id, got, c.remove)
			}
			if got := a.CanMakeChannelManager("C2", c.id); got != c.make {
				t.Errorf("%s: Make Channel Manager %v, want %v", c.id, got, c.make)
			}
		}
		// agent_channel_header off: a bot may be made a manager
		a.SetExperimentGroup(ExpAgentChannelHeader, "off")
		if !a.CanMakeChannelManager("C2", "UB") {
			t.Error("agent_channel_header off: a bot can't be made a manager")
		}
		a.SetExperimentGroup(ExpAgentChannelHeader, "on")
		// hall_pass: a channel visitor can't be made one
		a.SetExperimentGroup(ExpHallPass, "on")
		a.S.PutConv(slack.Conversation{ID: "C2", Name: "managed", IsChannel: true, IsMember: true,
			Properties: json.RawMessage(`{"channel_visitor_ids":["U2"]}`)})
		if a.CanMakeChannelManager("C2", "U2") {
			t.Error("a channel visitor can be made a manager")
		}
		a.SetExperimentGroup(ExpHallPass, "off")
		if !a.CanMakeChannelManager("C2", "U2") {
			t.Error("without hall_pass channel_visitor_ids counts")
		}
		// a channel the viewer isn't in (read with conversations.info), not
		// an admin: nothing
		a.S.PutExtConv(slack.Conversation{ID: "C3", Name: "elsewhere", IsChannel: true})
		waitGrants(t, a, "C3")
		if a.CanEditChannelManagers("C3") || a.CanMakeChannelManager("C3", "U2") {
			t.Error("a non-member edits the channel's managers")
		}
		// a DM, a group DM, an unknown conversation: never
		a.S.PutConv(slack.Conversation{ID: "G1", IsMPIM: true, IsMember: true})
		for _, ch := range []string{"D1", "G1", "C9"} {
			if a.CanEditChannelManagers(ch) {
				t.Errorf("%s: managers editable", ch)
			}
		}
		// a free team: never
		a.setTeamPlan("", "")
		if a.CanEditChannelManagers("C2") || a.CanRemoveFromChannelManagers("C2", "U1") {
			t.Error("free team: managers editable")
		}
	})

	// Without the grant only a workspace admin (acting as one in the
	// channel, member or not) may edit the managers.
	t.Run("ChannelManagerItemsWithoutGrant", func(t *testing.T) {
		a, _ := managersApp(t, ``)
		if a.CanEditChannelManagers("C2") || a.CanMakeChannelManager("C2", "U2") || a.CanRemoveFromChannelManagers("C2", "U1") {
			t.Error("no grant, no admin: the items show")
		}
		u := *mustUser(a.S, "USELF")
		u.IsAdmin = true
		a.S.PutUsers([]slack.User{u})
		a.S.Lock()
		a.S.Self.IsAdmin = true
		a.S.Unlock()
		a.S.PutExtConv(slack.Conversation{ID: "C3", Name: "elsewhere", IsChannel: true})
		if !a.CanEditChannelManagers("C2") || !a.CanEditChannelManagers("C3") {
			t.Error("a workspace admin may not edit the managers")
		}
		if !a.CanMakeChannelManager("C2", "U2") || !a.CanRemoveFromChannelManagers("C2", "U1") {
			t.Error("a workspace admin doesn't get the items")
		}
	})

	// submitAddChannelManagers: admin.roles.addMembers {role_id Rl0A,
	// role_scopes, user_ids, reason add-channel-managers}, ten users a
	// request; who the requests took join the store, failed_for_some_users
	// names the rest.
	t.Run("AddChannelManagersLikeSlack", func(t *testing.T) {
		a, f := managersApp(t, `"ASSIGN_CHANNEL_MANAGER"`)
		ctx := context.Background()
		f.reply["admin.roles.addMembers"] = `{"ok":true}`
		if err := a.AddChannelManagers(ctx, "C2", []string{"U2"}); err != nil {
			t.Fatal(err)
		}
		p := f.last("admin.roles.addMembers")
		if p.Get("role_id") != "Rl0A" || p.Get("role_scopes") != "C2" || p.Get("user_ids") != "U2" || p.Get("reason") != "add-channel-managers" {
			t.Errorf("admin.roles.addMembers params %v", p)
		}
		if got := a.ChannelManagerIDs("C2"); !slices.Equal(got, []string{"U1", "U2"}) {
			t.Errorf("store %v, want [U1 U2]", got)
		}
		if !a.IsMemberChannelManager("C2", "U2") || a.CanMakeChannelManager("C2", "U2") || !a.CanRemoveFromChannelManagers("C2", "U2") {
			t.Error("the new manager's items didn't follow the store")
		}

		// twelve users: two requests, ten then two
		var ids []string
		for i := 0; i < 12; i++ {
			ids = append(ids, "UM"+string(rune('A'+i)))
		}
		before := countCalls(f, "admin.roles.addMembers")
		if err := a.AddChannelManagers(ctx, "C2", ids); err != nil {
			t.Fatal(err)
		}
		if n := countCalls(f, "admin.roles.addMembers") - before; n != 2 {
			t.Errorf("%d requests for 12 users, want 2", n)
		}
		if p := f.last("admin.roles.addMembers"); p.Get("user_ids") != "UMK,UML" {
			t.Errorf("the second batch %q", p.Get("user_ids"))
		}

		// failed_for_some_users: the named users fail, the others are added
		a.setChannelManagers("C2", []string{"U1"})
		f.reply["admin.roles.addMembers"] = `{"ok":false,"error":"failed_for_some_users","invalid_user_ids":["U3"]}`
		err := a.AddChannelManagers(ctx, "C2", []string{"U2", "U3"})
		var ue *UpdateChannelManagersError
		if !errors.As(err, &ue) || ue.Message != "error_adding_channel_managers" ||
			!slices.Equal(ue.Failed, []string{"U3"}) || !slices.Equal(ue.Succeeded, []string{"U2"}) {
			t.Fatalf("partial failure %#v", err)
		}
		if got := a.ChannelManagerIDs("C2"); !slices.Equal(got, []string{"U1", "U2"}) {
			t.Errorf("store after a partial failure %v", got)
		}

		// any other error fails every user of the request
		a.setChannelManagers("C2", []string{"U1"})
		f.reply["admin.roles.addMembers"] = `{"ok":false,"error":"not_permitted"}`
		err = a.AddChannelManagers(ctx, "C2", []string{"U4"})
		if !errors.As(err, &ue) || !slices.Equal(ue.Failed, []string{"U4"}) || len(ue.Succeeded) != 0 || ErrCode(err) != "not_permitted" {
			t.Fatalf("refused add %#v", err)
		}
		if got := a.ChannelManagerIDs("C2"); !slices.Equal(got, []string{"U1"}) {
			t.Errorf("a refused add changed the store: %v", got)
		}
	})

	// submitRemoveChannelManagers: admin.roles.removeMembers with reason
	// remove-channel-managers; who it took leave the store.
	t.Run("RemoveChannelManagersLikeSlack", func(t *testing.T) {
		a, f := managersApp(t, `"ASSIGN_CHANNEL_MANAGER"`)
		ctx := context.Background()
		a.setChannelManagers("C2", []string{"U1", "U2"})
		f.reply["admin.roles.removeMembers"] = `{"ok":true}`
		if err := a.RemoveChannelManagers(ctx, "C2", []string{"U1"}); err != nil {
			t.Fatal(err)
		}
		p := f.last("admin.roles.removeMembers")
		if p.Get("role_id") != "Rl0A" || p.Get("role_scopes") != "C2" || p.Get("user_ids") != "U1" || p.Get("reason") != "remove-channel-managers" {
			t.Errorf("admin.roles.removeMembers params %v", p)
		}
		if got := a.ChannelManagerIDs("C2"); !slices.Equal(got, []string{"U2"}) {
			t.Errorf("store %v, want [U2]", got)
		}
		if a.CanRemoveFromChannelManagers("C2", "U1") || !a.CanMakeChannelManager("C2", "U1") {
			t.Error("the removed manager's items didn't follow the store")
		}
		f.reply["admin.roles.removeMembers"] = `{"ok":false,"error":"not_permitted"}`
		err := a.RemoveChannelManagers(ctx, "C2", []string{"U2"})
		var ue *UpdateChannelManagersError
		if !errors.As(err, &ue) || ue.Message != "error_removing_channel_managers" || !slices.Equal(ue.Failed, []string{"U2"}) {
			t.Fatalf("refused remove %#v", err)
		}
		if got := a.ChannelManagerIDs("C2"); !slices.Equal(got, []string{"U2"}) {
			t.Errorf("a refused remove changed the store: %v", got)
		}
	})
}
