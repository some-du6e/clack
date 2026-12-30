package ui

import (
	"context"
	"image"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/canvasview"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Slack's Link click (boot-shared jRB6) through the real App, for the
// surfaces that hand their links to App.FollowLink (views' rows, the topic
// card, canvases, slackc, search cards, Block Kit surfaces, toasts):
// openPermalink opens every kind of Slack link it parses in the client
// (0S61 openPermalinkInClient: a channel's tab, a canvas, a list, a
// message or a conversation), a slack: link goes to the app's deep-link
// handler (slack://open and slack://room too), and only a link Slack
// doesn't open itself reaches the browser. The surfaces' own tests check
// that each hands its links to FollowLink; these check what FollowLink
// does with them. Synthetic fakeslack fixtures.

// linkEnv is a workspace with the Files & links tab fixture and the thread
// header fixtures.
func linkEnv(t *testing.T) *perfEnv {
	t.Helper()
	sz := fakeslack.Small
	sz.Files, sz.ThreadHeader = true, true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	return e
}

// browserLog catches what reaches the browser: the ui root's openURL and
// a message's (messages.SwapOpenURL).
type browserLog struct {
	mu     sync.Mutex
	opened []string
}

func catchBrowser(t *testing.T) *browserLog {
	b := &browserLog{}
	rec := func(u string) {
		b.mu.Lock()
		b.opened = append(b.opened, u)
		b.mu.Unlock()
	}
	prev := openURL
	openURL = rec
	t.Cleanup(func() { openURL = prev })
	t.Cleanup(messages.SwapOpenURL(rec))
	return b
}

func (b *browserLog) got() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.opened)
}

// tabLink is Slack's getChannelTabPermalink for the Files & links tab.
func tabLink() string {
	return "https://fakeclub.slack.com/archives/" + fakeslack.FilesChannelID + "/tabs/" + fakeslack.FilesTabID
}

// TestFollowLinkOpensSlackLinksInClient: a channel tab's permalink opens
// the tab, a canvas's link the canvas, slack://open Home (window.open
// hands it back to the app), and a link outside Slack is the caller's to
// open in the browser. Clack's FollowLink parsed only messages and
// conversations, so a tab's or a canvas's link went to the browser and
// slack://open did nothing.
func TestFollowLinkOpensSlackLinksInClient(t *testing.T) {
	t.Run("a channel's tab", func(t *testing.T) {
		e := linkEnv(t)
		b := catchBrowser(t)
		e.openChannel(fakeslack.ThreadPrivateID)
		e.settle(300 * time.Millisecond)
		if !e.a.FollowLink(tabLink(), false) {
			t.Fatalf("the tab's permalink was left to the browser")
		}
		e.until("the Files & links tab", 15*time.Second, func() bool { return e.a.filesTabView(fakeslack.FilesChannelID) != nil })
		if r := e.a.router.Current(); r.Channel() != fakeslack.FilesChannelID {
			t.Errorf("route %q, want the tab's channel", r)
		}
		if got := b.got(); len(got) > 0 {
			t.Errorf("the browser opened %q", got)
		}
	})
	t.Run("a canvas", func(t *testing.T) {
		e := linkEnv(t)
		b := catchBrowser(t)
		e.openChannel(fakeslack.ThreadPrivateID)
		e.settle(300 * time.Millisecond)
		const id = "F0SYNTHCNV1"
		if !e.a.FollowLink("https://fakeclub.slack.com/docs/"+fakeslack.TeamID+"/"+id, false) {
			t.Fatalf("the canvas's link was left to the browser")
		}
		e.frame()
		if v, ok := e.a.secondary.view.(*canvasview.View); !ok || v.ID() != id {
			t.Errorf("the canvas %s didn't open beside the conversation: %s", id, e.openState())
		}
		if got := b.got(); len(got) > 0 {
			t.Errorf("the browser opened %q", got)
		}
	})
	t.Run("slack://open", func(t *testing.T) {
		e := linkEnv(t)
		e.openChannel(fakeslack.ThreadPrivateID)
		e.settle(300 * time.Millisecond)
		if !e.a.FollowLink("slack://open", false) {
			t.Fatalf("slack://open was left to the browser")
		}
		e.until("Home", 10*time.Second, func() bool { return e.a.router.Current() == Route("home") })
	})
	t.Run("a link outside Slack", func(t *testing.T) {
		e := linkEnv(t)
		e.openChannel(fakeslack.ThreadPrivateID)
		e.settle(300 * time.Millisecond)
		if e.a.FollowLink("https://example.com/synthetic-runbook", false) {
			t.Errorf("a link outside Slack was taken in the client")
		}
		if r := e.a.router.Current(); r != Route("c/"+fakeslack.ThreadPrivateID) {
			t.Errorf("route %q after a link outside Slack", r)
		}
	})
}

// TestTopicCardLinksFollowSlackLinks: the topic card's links are Slack's
// Link through the real App: a channel tab's permalink opens the tab, a
// link to a thread's parent in the topic's mrkdwn opens its thread
// (BaseMrkdwnLink's openThreadForRootMessage), and only a link outside
// Slack reaches the browser. Clack sent the tab's permalink to the
// browser and opened the parent's conversation without its thread.
func TestTopicCardLinksFollowSlackLinks(t *testing.T) {
	e := linkEnv(t)
	b := catchBrowser(t)
	pub, root := fakeslack.ThreadPublicID, fakeslack.ThreadRootTS
	e.openChannel(fakeslack.ThreadPrivateID)
	e.settle(300 * time.Millisecond)
	h := cardHandler{e.a}
	h.OpenURL(tabLink())
	e.until("the Files & links tab", 15*time.Second, func() bool { return e.a.filesTabView(fakeslack.FilesChannelID) != nil })
	if got := b.got(); len(got) > 0 {
		t.Errorf("the tab's permalink reached the browser: %q", got)
	}
	m, ok := any(h).(interface{ OpenMrkdwnLink(url, text string) })
	if !ok {
		t.Fatalf("the topic card's mrkdwn links have no click of their own (openThreadForRootMessage)")
	}
	m.OpenMrkdwnLink(digestLink(pub, root, ""), "the launch thread")
	e.waitDrawn(t, "the parent's thread", 20*time.Second, "", pub, root, func(rows []messages.SenderView) bool { return threadDrawn(rows, root) })
	h.OpenURL("https://example.com/synthetic-runbook")
	if got := b.got(); !slices.Equal(got, []string{"https://example.com/synthetic-runbook"}) {
		t.Errorf("the browser opened %q, want only the link outside Slack", got)
	}
}

// A canvas tab whose title mentions a channel (Karim, α.85: #ship's tab
// read "<#C0M8PUPU6> Guidelines"). Slack labels an unlabeled canvas tab
// with the file's title_blocks (useTabLabel → Name → QuipTitleParsedId),
// so the channel element reads #name in the tab's own colour. Synthetic
// fakeslack workspace; nothing talks to Slack.

func TestTabTitleSpans(t *testing.T) {
	in := []richtext.Span{
		{Kind: richtext.Channel, ID: "C2", Text: "#ship-guidelines"},
		{Kind: richtext.Text, Text: " Guidelines "},
		{Kind: richtext.User, ID: "U1", Text: "@alice"},
		{Kind: richtext.Emoji, ID: "cat", Text: ":cat:", URL: "https://emoji.example/cat.png"},
		{Kind: richtext.Link, Text: "notes", URL: "https://x.example"},
		{Kind: richtext.Break},
		{Kind: richtext.Text, Text: "second line"},
	}
	got := tabTitleSpans(in)
	if len(got) != 3 {
		t.Fatalf("spans: %+v", got)
	}
	if got[0].Kind != richtext.Text || got[0].Text != "#ship-guidelines Guidelines @alice" || got[0].Style&richtext.Bold == 0 {
		t.Errorf("mentions as bold plain text: %+v", got[0])
	}
	if got[1].Kind != richtext.Emoji || got[1].URL == "" {
		t.Errorf("emoji kept: %+v", got[1])
	}
	if got[2].Kind != richtext.Text || got[2].Text != "notes" || got[2].URL != "" {
		t.Errorf("link as plain text (noInlineLinks): %+v", got[2])
	}
	// a tab without title_blocks keeps its label's emoji path
	if s := tabSpans(core.Tab{Title: "<#C2> plain"}, "<#C2> plain", nil); s != nil {
		t.Errorf("plain title: %+v", s)
	}
	if s := tabSpans(core.Tab{TitleSpans: in[:2]}, "#ship-guidelines Guidelines ", nil); richtext.PlainSpans(s) != "#ship-guidelines Guidelines " {
		t.Errorf("title spans: %+v", s)
	}
}

func TestTabTitleChannelRef(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	const ch, ref, unknown = "C0FAKE00001", "C0FAKE00000", "C0TABREF404"
	const known, missing = "F0TABREF001", "F0TABREF002"
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	cv, ok := e.a.Core().Conv(ref)
	if !ok || cv.Name == "" {
		t.Fatalf("no %s", ref)
	}
	section := func(els ...any) []any {
		return []any{map[string]any{"type": "rich_text", "block_id": "t", "elements": []any{
			map[string]any{"type": "rich_text_section", "elements": els}}}}
	}
	text := func(s string) any { return map[string]any{"type": "text", "text": s} }
	channel := func(id string) any { return map[string]any{"type": "channel", "channel_id": id} }
	fs.AddCanvas(fakeslack.FakeCanvas{ID: known, Channel: ch, Title: "<#" + ref + "> Guidelines",
		TitleBlocks: section(channel(ref), text(" Guidelines"))})
	fs.AddCanvas(fakeslack.FakeCanvas{ID: missing, Channel: ch, Title: "<#" + unknown + "> notes",
		TitleBlocks: section(channel(unknown), text(" notes"))})
	e.openChannel(ch)
	labels := map[string]string{}
	e.until("the canvas tabs", 15*time.Second, func() bool {
		if !e.a.data.tabsDone[ch] {
			return false
		}
		for _, tb := range e.a.channelTabs(ch) {
			if tb.fileID == known || tb.fileID == missing {
				labels[tb.fileID] = richtext.PlainSpans(tb.spans)
				if tb.spans == nil {
					labels[tb.fileID] = "(no spans) " + tb.label
				}
			}
		}
		return len(labels) == 2
	})
	if want := "#" + cv.Name + " Guidelines"; labels[known] != want {
		t.Errorf("known channel: %q, want %q", labels[known], want)
	}
	// channel_not_found: BaseMissingChannel's Nonexistent label
	if want := richtext.PrivateChannelLabel + " notes"; labels[missing] != want {
		t.Errorf("unknown channel: %q, want %q", labels[missing], want)
	}
	for _, tb := range e.a.channelTabs(ch) {
		if tb.fileID == known && tb.label != "#"+cv.Name+" Guidelines" {
			t.Errorf("label (menus, More): %q", tb.label)
		}
	}
	e.frame() // the tab bar lays the spans out
}

// #files-gallery's tabs for tabs-3: Files & links, a canvas, a list and
// two folders (Launch docs, the loose Bookmarks one).
var (
	tbCanvasTab = "Ct" + fakeslack.CanvasChannel
	tbListTab   = "Ct" + fakeslack.ListTodos
	tbFolderTab = "Ct0FILESFLD1"
	tbLooseTab  = "Ct0FILESBKS1"
)

// tbEnv is the client on #files-gallery with those tabs and the tab
// grant, wide enough that every tab shows (narrow: until More holds some
// tabs and two draggable ones stay in the bar).
func tbEnv(t *testing.T, narrow bool) (*perfEnv, *fakeslack.Server, string) {
	t.Helper()
	sz := fakeslack.Small
	sz.Files = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	ch := fakeslack.FilesChannelID
	fs.Permissions = map[string][]string{ch: {core.PermManageChannelTabs}}
	fs.SetGalleryTabList(
		fakeslack.GalleryTab(fakeslack.FilesTabID, "files", "", "", ""),
		fakeslack.GalleryTab(tbCanvasTab, "canvas", "", fakeslack.CanvasChannel, ""),
		fakeslack.GalleryTab(tbListTab, "list", "", fakeslack.ListTodos, ""),
		fakeslack.GalleryTab(tbFolderTab, "folder", "Launch docs", "", fakeslack.GalleryFolder),
		fakeslack.GalleryTab(tbLooseTab, "folder", "", "", ""),
	)
	e := startEnv(t, fs, t.TempDir())
	e.size = image.Pt(1400, 800)
	e.waitReady()
	e.openChannel(ch)
	e.until("the tabs and the grant", 15*time.Second, func() bool {
		return e.a.data.tabsDone[ch] && len(e.a.channelTabs(ch)) == 6 && e.a.Core().CanEditTabs(ch)
	})
	e.settle(300 * time.Millisecond)
	if narrow {
		for w := 1400; w >= 560; w -= 20 {
			e.size = image.Pt(w, 800)
			e.settle(60 * time.Millisecond)
			drag := 0
			for _, r := range e.a.tabDrag().rects {
				if r.drag {
					drag++
				}
			}
			if len(e.a.TabsHidden(ch)) >= 2 && drag >= 2 {
				break
			}
		}
		if len(e.a.TabsHidden(ch)) == 0 {
			t.Fatalf("no tab went into More down to %v", e.size)
		}
	}
	if os.Getenv("PREVIEW_SHOTS_DIR") != "" {
		w, err := pixeltest.NewWindow(e.size.X, e.size.Y)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		e.gpu = w
		e.settle(200 * time.Millisecond)
	}
	return e, fs, ch
}

// tbSpan is a tab's window span: a hovered point, then its left and right
// edges along that row.
func tbSpan(t *testing.T, e *perfEnv, ch, key string) (p image.Point, x0, x1 int) {
	t.Helper()
	o := e.a.primaryOrigin
	msgs := e.a.clicks.get("tab." + ch + ".messages")
	mp, ok := e.scanHover(msgs, image.Pt(o.X+40, o.Y), image.Pt(o.X+40, o.Y+200))
	if !ok {
		t.Fatal("no Messages tab in the header")
	}
	btn := e.a.clicks.get("tab." + ch + "." + key)
	if key == "messages" {
		p = mp
	} else if p, ok = e.scanHover(btn, image.Pt(o.X+20, mp.Y), image.Pt(e.size.X-10, mp.Y)); !ok {
		t.Fatalf("no tab %s in the header", key)
	}
	edge := func(d int) int {
		x := p.X
		for {
			e.move(f32.Pt(float32(x+d), float32(p.Y)))
			if !btn.Hovered() {
				return x
			}
			x += d
		}
	}
	x0, x1 = edge(-1), edge(1)
	e.move(f32.Pt(float32(p.X), float32(p.Y)))
	return p, x0, x1
}

// tbDrag presses at from, drags to to in steps (a frame each), runs mid
// with the button still down, and releases there.
func tbDrag(e *perfEnv, from, to image.Point, mid func()) {
	pt := func(p image.Point) f32.Point { return f32.Pt(float32(p.X), float32(p.Y)) }
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt(from)},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt(from)})
	e.frame()
	const n = 12
	for i := 1; i <= n; i++ {
		p := from.Add(to.Sub(from).Mul(i).Div(n))
		e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt(p)}) // the router makes it a Drag
		e.frame()
	}
	if mid != nil {
		mid()
	}
	e.r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt(to)})
	e.frame()
	e.frame()
}

func tbKeys(e *perfEnv, ch string) []string {
	var out []string
	for _, tb := range e.a.channelTabs(ch) {
		out = append(out, strings.TrimPrefix(tb.key, "tab:"))
	}
	return out
}

func tbLabels(items []popups.MenuItem) []string {
	var out []string
	for _, it := range items {
		if it.Separator {
			out = append(out, "─")
			continue
		}
		out = append(out, it.Label)
	}
	return out
}

func tbTab(t *testing.T, e *perfEnv, ch, id string) chTab {
	t.Helper()
	for _, tb := range e.a.channelTabs(ch) {
		if tb.key == "tab:"+id {
			return tb
		}
	}
	t.Fatalf("no tab %s in %v", id, tbKeys(e, ch))
	return chTab{}
}

func tbItem(t *testing.T, items []popups.MenuItem, label string) popups.MenuItem {
	t.Helper()
	for _, it := range items {
		if it.Label == label {
			return it
		}
	}
	t.Fatalf("no %q in %q", label, tbLabels(items))
	return popups.MenuItem{}
}

func (e *perfEnv) lastWrite(fs *fakeslack.Server, method, id string) (got map[string]string, ok bool) {
	for _, w := range slices.Backward(fs.TabWrites()) {
		if w.Get("method") == method && w.Get("id") == id {
			got = map[string]string{}
			for k := range w {
				got[k] = w.Get(k)
			}
			return got, true
		}
	}
	return nil, false
}

// getTabContextMenu with useCanEditTabs: Hide tab for a built-in tab,
// Rename tab and Remove tab for a canvas or list, Add link, Rename folder
// and Delete folder for a folder. Rename tab is RenameTabModal
// (conversations.updateTab, the bar's label at once); Delete folder on a
// folder holding a link asks first; Remove tab on a canvas shared
// elsewhere goes at once without keep_file_share. Shots: tabs3-menu,
// tabs3-rename, tabs3-delete-folder (light and dark).
func TestTabBarMenuLikeSlack(t *testing.T) {
	e, fs, ch := tbEnv(t, false)
	for id, want := range map[string][]string{
		"files":     {"Hide tab"},
		tbCanvasTab: {"Rename tab", "─", "Remove tab"},
		tbListTab:   {"Rename tab", "─", "Remove tab"},
		tbFolderTab: {"Add link", "─", "Rename folder", "─", "Delete folder"},
		tbLooseTab:  {"Add link", "─", "Rename folder", "─", "Delete folder"},
	} {
		if got := tbLabels(e.a.tabMenuItems(ch, tbTab(t, e, ch, id))); !slices.Equal(got, want) {
			t.Errorf("%s's menu %q, want %q", id, got, want)
		}
	}
	if items := e.a.tabMenuItems(ch, e.a.channelTabs(ch)[0]); len(items) != 0 {
		t.Errorf("Messages has a menu %q", tbLabels(items))
	}
	// the right-click on the canvas tab
	cp, _, _ := tbSpan(t, e, ch, "tab:"+tbCanvasTab)
	e.rightClickAt(cp, time.Duration(time.Now().UnixNano()))
	e.until("the canvas tab's menu", 5*time.Second, func() bool {
		m := e.topMenu()
		return m != nil && slices.Contains(m.Labels(), "Rename tab")
	})
	pfShot(e, "tabs3-menu")
	m := e.topMenu()
	ren := tbItem(t, m.Items(), "Rename tab")
	m.Dismiss()
	ren.Do()
	e.frame()
	r, ok := e.a.overlays[len(e.a.overlays)-1].(*popups.RenameTabModal)
	if !ok || r.Title() != "Rename tab" {
		t.Fatalf("overlay %T", e.a.overlays[len(e.a.overlays)-1])
	}
	if r.Label() != tbTab(t, e, ch, tbCanvasTab).label {
		t.Errorf("the field starts %q, want the canvas's title", r.Label())
	}
	r.SetLabel("Roadmap")
	pfShot(e, "tabs3-rename")
	r.Save()
	e.until("the bar's new label", 2*time.Second, func() bool { return tbTab(t, e, ch, tbCanvasTab).label == "Roadmap" })
	e.until("conversations.updateTab", 10*time.Second, func() bool { return fs.GalleryTabLabels()[tbCanvasTab] == "Roadmap" })
	e.settle(500 * time.Millisecond) // the re-read keeps the tab's own label
	if got := tbTab(t, e, ch, tbCanvasTab).label; got != "Roadmap" {
		t.Errorf("after the re-read the bar says %q", got)
	}
	if w, _ := e.lastWrite(fs, "conversations.updateTab", tbCanvasTab); w["label"] != "Roadmap" || w["channel_id"] != ch {
		t.Errorf("updateTab %v", w)
	}

	// Rename folder's wording
	tbItem(t, e.a.tabMenuItems(ch, tbTab(t, e, ch, tbFolderTab)), "Rename folder").Do()
	e.frame()
	if r, ok := e.a.overlays[len(e.a.overlays)-1].(*popups.RenameTabModal); !ok || r.Title() != "Rename folder" || r.Label() != "Launch docs" {
		t.Errorf("Rename folder: %T", e.a.overlays[len(e.a.overlays)-1])
	} else {
		r.Dismiss()
	}

	// Delete folder on a folder with a link: TabDeleteConfirmationModal
	a := e.a.Core()
	if _, err := a.AddFolderLink(context.Background(), ch, fakeslack.GalleryFolder, "https://example.com/spec", "Spec"); err != nil {
		t.Fatal(err)
	}
	e.until("the link in the folder", 5*time.Second, func() bool { return a.FolderItemCount(ch, fakeslack.GalleryFolder) == 1 })
	tbItem(t, e.a.tabMenuItems(ch, tbTab(t, e, ch, tbFolderTab)), "Delete folder").Do()
	title := "Are you sure you want to delete this folder with 1 item?"
	e.until("the delete question", 5*time.Second, func() bool { return e.topModal(title) != nil })
	pfShot(e, "tabs3-delete-folder")
	e.topModal(title).Press("Delete")
	e.until("the folder tab gone", 10*time.Second, func() bool {
		return !slices.Contains(fs.GalleryTabs(), tbFolderTab) && !slices.Contains(tbKeys(e, ch), tbFolderTab)
	})

	// Remove tab on a canvas shared elsewhere: at once, the share kept out
	fs.SetGalleryHasShares(true)
	tbItem(t, e.a.tabMenuItems(ch, tbTab(t, e, ch, tbCanvasTab)), "Remove tab").Do()
	e.until("the canvas tab gone", 10*time.Second, func() bool { _, ok := e.lastWrite(fs, "conversations.removeTab", tbCanvasTab); return ok })
	if w, _ := e.lastWrite(fs, "conversations.removeTab", tbCanvasTab); w["keep_file_share"] != "" {
		t.Errorf("removeTab %v", w)
	}
	asked := false
	for _, x := range fs.TabWrites() {
		asked = asked || x.Get("method") == "files.hasShares" && x.Get("file_id") == fakeslack.CanvasChannel
	}
	if !asked {
		t.Error("no files.hasShares before removing the canvas tab")
	}
}

// Dragging tabs on the bar (DraggableDroppableTabs): the list onto Files
// & links' left goes first (conversations.moveTab without after, the bar at
// once); the canvas onto a folder's centre is the folder's file bookmark
// and removeTab; Files & links onto the last tab's right goes last (after
// it). Shots: tabs3-drag (the indicator and the preview), tabs3-drag-folder.
func TestTabBarDragLikeSlack(t *testing.T) {
	e, fs, ch := tbEnv(t, false)
	lp, _, _ := tbSpan(t, e, ch, "tab:"+tbListTab)
	fp, fx0, _ := tbSpan(t, e, ch, "tab:files")
	tbDrag(e, lp, image.Pt(fx0+3, fp.Y), func() {
		if !e.a.TabDragging(ch) {
			t.Fatal("no drag after the slop")
		}
		tgt, ok := e.a.dragTarget(e.a.tabDrag())
		if !ok || tgt.id != "files" || e.a.tabDrag().posOf(tgt) != "left" {
			t.Errorf("target %+v %v", tgt, ok)
		}
		pfShot(e, "tabs3-drag")
	})
	if got := tbKeys(e, ch); len(got) < 3 || got[1] != tbListTab || got[2] != "files" {
		t.Errorf("the bar after the drop %v", got)
	}
	e.until("conversations.moveTab", 10*time.Second, func() bool { _, ok := e.lastWrite(fs, "conversations.moveTab", tbListTab); return ok })
	if w, _ := e.lastWrite(fs, "conversations.moveTab", tbListTab); w["after"] != "" {
		t.Errorf("moveTab %v (first after Messages takes no after)", w)
	}
	if g := fs.GalleryTabs(); len(g) == 0 || g[0] != tbListTab {
		t.Errorf("server order %v", g)
	}
	// a drop isn't a click: Messages stays open
	if e.a.chTab[ch] != 0 {
		t.Errorf("the drop opened tab %d", e.a.chTab[ch])
	}

	// the canvas into Launch docs (its centre)
	cp, _, _ := tbSpan(t, e, ch, "tab:"+tbCanvasTab)
	dp, dx0, dx1 := tbSpan(t, e, ch, "tab:"+tbFolderTab)
	tbDrag(e, cp, image.Pt((dx0+dx1)/2, dp.Y), func() {
		tgt, ok := e.a.dragTarget(e.a.tabDrag())
		if !ok || tgt.id != tbFolderTab || e.a.tabDrag().posOf(tgt) != "center" {
			t.Errorf("folder target %+v %v", tgt, ok)
		}
		pfShot(e, "tabs3-drag-folder")
	})
	e.until("the canvas in the folder", 10*time.Second, func() bool {
		for _, b := range fs.GalleryBookmarkAdds() {
			if b.Get("type") == "file" && b.Get("entity_id") == fakeslack.CanvasChannel && b.Get("parent_id") == fakeslack.GalleryFolder {
				_, removed := e.lastWrite(fs, "conversations.removeTab", tbCanvasTab)
				return removed
			}
		}
		return false
	})
	e.until("the canvas tab gone", 10*time.Second, func() bool { return !slices.Contains(tbKeys(e, ch), tbCanvasTab) })

	// Files & links onto the last tab's right side
	fp, _, _ = tbSpan(t, e, ch, "tab:files")
	keys := tbKeys(e, ch)
	lastID := keys[len(keys)-1]
	bp, _, bx1 := tbSpan(t, e, ch, "tab:"+lastID)
	tbDrag(e, fp, image.Pt(bx1-3, bp.Y), nil)
	e.until("Files & links last", 10*time.Second, func() bool {
		w, ok := e.lastWrite(fs, "conversations.moveTab", "files")
		return ok && w["after"] == lastID
	})
	if got := tbKeys(e, ch); got[len(got)-1] != "files" {
		t.Errorf("the bar %v", got)
	}
}

// The More tab while dragging (DroppableOverflowMenuTab): a bar tab held
// over More opens its menu after 500 ms and dropped there goes to the end;
// a menu row dragged onto a bar tab's left lands before it; a row's
// right-click (channel_tab_overflow_right_click) has Rename and Remove.
// Shots: tabs3-more-drag, tabs3-more-row-drag.
func TestTabBarMoreDragLikeSlack(t *testing.T) {
	e, fs, ch := tbEnv(t, true)
	var visible []tabRect
	for _, r := range e.a.tabDrag().rects {
		if r.drag {
			visible = append(visible, r)
		}
	}
	src := visible[0]
	sp, _, _ := tbSpan(t, e, ch, src.key)
	morePt := func() image.Point {
		t.Helper()
		pm, ok := e.scanHover(e.a.clicks.get("tab."+ch+".more"), image.Pt(e.a.primaryOrigin.X+20, sp.Y), image.Pt(e.size.X-10, sp.Y))
		if !ok {
			t.Fatal("no More tab")
		}
		return pm
	}
	pm := morePt()
	all := tbKeys(e, ch)
	lastID := all[len(all)-1]
	tbDrag(e, sp, pm, func() {
		e.until("More's menu opened by the drag", 3*time.Second, func() bool {
			m := e.topMenu()
			return m != nil && slices.Contains(m.Labels(), "Edit tabs")
		})
		pfShot(e, "tabs3-more-drag")
	})
	e.until("the tab moved to the end", 10*time.Second, func() bool {
		w, ok := e.lastWrite(fs, "conversations.moveTab", src.id)
		return ok && w["after"] == lastID
	})
	if got := tbKeys(e, ch); got[len(got)-1] != src.id {
		t.Errorf("the bar %v", got)
	}
	e.settle(200 * time.Millisecond)

	// a row of the menu onto the first draggable bar tab's left
	var tgt tabRect
	for _, r := range e.a.tabDrag().rects {
		if r.drag {
			tgt = r
			break
		}
	}
	tp, tx0, _ := tbSpan(t, e, ch, tgt.key)
	pm = morePt() // the bar changed: More may have moved
	e.click(pm)
	e.until("the More menu", 5*time.Second, func() bool { return e.topMenu() != nil })
	e.settle(100 * time.Millisecond)
	m := e.topMenu()
	hidden := e.a.TabsHidden(ch)
	row := e.a.channelTabs(ch)[hidden[0]]
	rr := m.RowRect(row.label)
	if rr.Empty() {
		t.Fatalf("no row %q in %q", row.label, m.Labels())
	}
	rowID := strings.TrimPrefix(row.key, "tab:")
	tbDrag(e, image.Pt(rr.Min.X+rr.Dx()/2, rr.Min.Y+rr.Dy()/2), image.Pt(tx0+3, tp.Y), func() {
		if d := e.a.tabDrag(); !d.dragging || !d.src.inMenu {
			t.Errorf("no drag from the menu row (%+v)", d.src)
		}
		pfShot(e, "tabs3-more-row-drag")
	})
	e.until("the row's tab moved", 10*time.Second, func() bool { _, ok := e.lastWrite(fs, "conversations.moveTab", rowID); return ok })
	keys := tbKeys(e, ch)
	if i, j := slices.Index(keys, rowID), slices.Index(keys, tgt.id); i < 0 || j < 0 || i > j {
		t.Errorf("the row's tab %s isn't before %s: %v", rowID, tgt.id, keys)
	}

	// a More row's right-click: the tab's own menu with Rename / Remove
	e.settle(200 * time.Millisecond)
	pm = morePt()
	e.click(pm)
	e.until("the More menu", 5*time.Second, func() bool { return e.topMenu() != nil })
	e.settle(100 * time.Millisecond)
	m = e.topMenu()
	hidden = e.a.TabsHidden(ch)
	var pick chTab
	for _, i := range hidden {
		if tb := e.a.channelTabs(ch)[i]; core.RenameableTab(tb.typ) {
			pick = tb
		}
	}
	if pick.key == "" {
		t.Skipf("no renameable tab in More at %v", e.size)
	}
	rr = m.RowRect(pick.label)
	rp := image.Pt(rr.Min.X+rr.Dx()/2, rr.Min.Y+rr.Dy()/2)
	e.move(f32.Pt(float32(rp.X), float32(rp.Y)))
	e.rightClickAt(rp, time.Duration(time.Now().UnixNano()))
	e.until("the row's tab menu", 5*time.Second, func() bool {
		top := e.topMenu()
		return top != nil && top != m && (slices.Contains(top.Labels(), "Rename tab") || slices.Contains(top.Labels(), "Rename folder"))
	})
}
