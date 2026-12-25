package views

import (
	"image"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/layout"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// The Files view's file actions against internal/fakeslack (synthetic
// files only): the ⋯ menu, Delete, Edit file details, list
// templates and the file opener.

// filesHost records what the Files view opens.
type filesHost struct {
	*vaHost
	opened []string
	action func() // the last ToastAction's
}

func (h *filesHost) OpenCanvasFull(id string) { h.opened = append(h.opened, "canvas:"+id) }
func (h *filesHost) OpenListFull(id string)   { h.opened = append(h.opened, "list:"+id) }
func (h *filesHost) OpenCanvas(id string)     { h.opened = append(h.opened, "split-canvas:"+id) }
func (h *filesHost) OpenList(id string)       { h.opened = append(h.opened, "split-list:"+id) }
func (h *filesHost) OpenURL(u string)         { h.opened = append(h.opened, "url:"+u) }
func (h *filesHost) OpenLightbox(img richtext.Image, _ core.Message) {
	h.opened = append(h.opened, "lightbox:"+img.URL)
}

func (h *filesHost) last() string {
	if len(h.opened) == 0 {
		return ""
	}
	return h.opened[len(h.opened)-1]
}

func filesView(t *testing.T) (*Files, *filesHost, *vaEnv, *fakeslack.Server) {
	t.Helper()
	app, fs := vaFake(t)
	// file sections are everyone's: Slack dropped custom_file_sections and
	// kept its on path (the 2026-11-21 drift)
	h := &filesHost{vaHost: &vaHost{slickHost: &slickHost{app: app, th: theme.New(false)}}}
	v := NewFiles(h)
	e := &vaEnv{size: image.Pt(1200, 900)}
	e.draw = func(gtx layout.Context) {
		v.Layout(gtx)
		for _, o := range h.open() {
			o.Layout(gtx)
		}
	}
	e.until(t, "the files", func() bool { return v.item(fakeslack.CanvasDM) != nil })
	return v, h, e, fs
}

func (f *Files) item(id string) *fileItem {
	for i := range f.items {
		if f.items[i].ID == id {
			return &f.items[i]
		}
	}
	return nil
}

func menuLabels(items []popups.MenuItem) string {
	var out []string
	for _, it := range items {
		if it.Separator {
			out = append(out, "-")
		} else {
			out = append(out, it.Label)
		}
	}
	return strings.Join(out, "|")
}

// The ⋯ menu on your own canvas: no star row, since a canvas or list
// goes to Starred through its section button (FileSectionDropdownButton)
// now that file sections are everyone's (Slack dropped
// custom_file_sections: the 2026-11-21 drift), even with the old gate
// forced off.
func testFilesViewStarAndMenu(t *testing.T) {
	v, h, _, _ := filesView(t)
	h.Core().SetExperimentGroup("custom_file_sections", "off")
	it := *v.item(fakeslack.CanvasDM)
	want := "Add to saved|Copy link to canvas|-|Open in split view|-|Delete canvas"
	if got := menuLabels(v.fileMenuItems(it)); got != want {
		t.Errorf("canvas menu = %s\nwant %s", got, want)
	}
	// someone else's list: no Delete
	for _, x := range v.items {
		if x.isList() && x.User != fakeslack.SelfID {
			got := menuLabels(v.fileMenuItems(x))
			if strings.Contains(got, "Delete") || !strings.Contains(got, "Copy link to list") {
				t.Errorf("list menu = %s", got)
			}
			break
		}
	}
}

// Delete canvas: DeleteFileDialog, then files.delete; the row goes.
func testFilesViewDelete(t *testing.T) {
	v, h, e, fs := filesView(t)
	it := *v.item(fakeslack.CanvasDM)
	v.confirmDelete(it)
	if len(h.open()) != 1 {
		t.Fatalf("overlays = %d, want the delete dialog", len(h.open()))
	}
	v.deleteFile(it)
	e.until(t, "the delete", func() bool { return fs.FileDeleted(fakeslack.CanvasDM) && v.item(fakeslack.CanvasDM) == nil })
}

// Edit file details on your own hosted file: files.edit, the title at once.
func testFilesViewRename(t *testing.T) {
	v, h, e, fs := filesView(t)
	it := fileItem{core.File{ID: fakeslack.SearchFileID, Title: "Zephyr launch checklist", Mode: "hosted", User: fakeslack.SelfID,
		Filetype: "pdf", Permalink: "https://fake.slack.com/files/x"}}
	v.items = append(v.items, it)
	want := "Add to saved|Copy link to file|-|Edit file details|-|Delete file"
	if got := menuLabels(v.fileMenuItems(it)); got != want {
		t.Errorf("file menu = %s\nwant %s", got, want)
	}
	v.editDetails(it, "Edit file details")
	if len(h.open()) != 1 {
		t.Fatalf("overlays = %d, want Edit file details", len(h.open()))
	}
	v.rename(it, "Renamed checklist")
	if got := v.item(fakeslack.SearchFileID).title(); got != "Renamed checklist" {
		t.Errorf("title = %q", got)
	}
	e.until(t, "files.edit", func() bool { return fs.FileTitle(fakeslack.SearchFileID) == "Renamed checklist" })
}

// The strip's list templates are Slack's three, from lists.templates; a
// tile makes the list and opens it.
func testFilesViewTemplates(t *testing.T) {
	v, h, e, _ := filesView(t)
	e.until(t, "the templates", func() bool { return len(v.templateItems()) == 3 })
	var names []string
	for _, tp := range v.templateItems() {
		names = append(names, tp.title)
	}
	if got := strings.Join(names, "|"); got != "Project tracker|Feedback tracker|Quarterly plan" {
		t.Errorf("templates = %s", got)
	}
	v.createFromTemplate(v.templateItems()[0])
	e.until(t, "the new list", func() bool { return strings.HasPrefix(h.last(), "list:F0LISTNEW") })
	v.nav = 1 // Canvases: no canvas templates in Clack
	if n := len(v.templateItems()); n != 0 {
		t.Errorf("Canvases templates = %d", n)
	}
}

// openFile: canvases and lists in full view, images in the viewer, the
// rest at their permalink (Slack's file details / viewer aren't in Clack).
func testFilesViewOpen(t *testing.T) {
	v, h, _, _ := filesView(t)
	v.open(*v.item(fakeslack.CanvasDM))
	if h.last() != "canvas:"+fakeslack.CanvasDM {
		t.Errorf("canvas opened %q", h.last())
	}
	openFile(h, fileItem{core.File{ID: "F1", IsList: true}})
	if h.last() != "list:F1" {
		t.Errorf("list opened %q", h.last())
	}
	openFile(h, fileItem{core.File{ID: "F2", Mime: "image/png", IsImage: true, URL: "https://files.example/a.png"}})
	if h.last() != "lightbox:https://files.example/a.png" {
		t.Errorf("image opened %q", h.last())
	}
	openFile(h, fileItem{core.File{ID: "F3", Filetype: "pdf", Permalink: "https://fake.slack.com/files/U/F3/a.pdf"}})
	if h.last() != "url:https://fake.slack.com/files/U/F3/a.pdf" {
		t.Errorf("pdf opened %q", h.last())
	}
	// a message attachment goes the same way (adapt.go's OpenFile)
	hostHandler{h}.OpenFile(&richtext.File{ID: "F4", Type: "quip", PrettyType: "Canvas"})
	if h.last() != "canvas:F4" {
		t.Errorf("attachment canvas opened %q", h.last())
	}
}

func (h *filesHost) PointerPos() image.Point { return image.Pt(1100, 330) }

func dismissAll(h *filesHost) {
	for _, o := range h.open() {
		if d, ok := o.(interface{ Dismiss() }); ok {
			d.Dismiss()
		}
	}
}

// ToastAction records the restored toast and keeps its action (tests).
func (h *filesHost) ToastAction(text, label string, do func()) {
	h.Toast(text + " [" + label + "]")
	h.action = do
}

// Deleted: DeletedFilesList's rows from files.recentlyDeleted ("Deleted
// {ago}", the Restore button), UndeleteFileDialog, files.undelete, the
// row gone and "{title} restored." with View opening the canvas.
func testFilesViewRestore(t *testing.T) {
	v, h, e, fs := filesView(t)
	ctx := t.Context()
	if err := h.Core().DeleteFile(ctx, fakeslack.CanvasShared); err != nil {
		t.Fatal(err)
	}
	if err := h.Core().DeleteFile(ctx, fakeslack.ListKitchen); err != nil {
		t.Fatal(err)
	}
	v.nav, v.reload = 3, true
	e.until(t, "the deleted rows", func() bool { r, ok, _ := v.del.rows(); return ok && len(r) == 2 })
	rows, _, _ := v.del.rows()
	byID := map[string]core.DeletedFile{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	c, ok := byID[fakeslack.CanvasShared]
	if !ok || c.FileType != "quip" || c.Title != "Weekly sync notes" || byID[fakeslack.ListKitchen].FileType != "list" {
		t.Fatalf("rows %+v", rows)
	}
	if got := "Deleted " + deletedAgo(time.Unix(c.DateDelete, 0), time.Now()); got != "Deleted < 1 minute ago" {
		t.Errorf("meta %q", got)
	}
	e.frame()
	btn, _ := v.del.btn(fakeslack.CanvasShared)
	btn.Click()
	e.frame()
	if len(h.open()) != 1 {
		t.Fatalf("overlays = %d, want UndeleteFileDialog", len(h.open()))
	}
	v.restoreFile(c)
	e.until(t, "files.undelete", func() bool {
		r, _, _ := v.del.rows()
		return len(r) == 1 && r[0].ID == fakeslack.ListKitchen
	})
	calls := fs.FilesViewCalls()
	if last := calls[len(calls)-1]; last.Method != "files.undelete" || last.Args.Get("file_id") != fakeslack.CanvasShared {
		t.Errorf("last call %+v", last)
	}
	ts := h.toasts()
	if len(ts) == 0 || ts[len(ts)-1] != "Weekly sync notes restored. [View]" {
		t.Fatalf("toasts %q", ts)
	}
	h.action()
	if h.last() != "canvas:"+fakeslack.CanvasShared {
		t.Errorf("View opened %q", h.last())
	}
	for _, c := range []struct {
		d    time.Duration
		want string
	}{{30 * time.Second, "< 1 minute ago"}, {80 * time.Second, "1 minute ago"}, {150 * time.Second, "3 minutes ago"},
		{50 * time.Minute, "1 hour ago"}, {5 * time.Hour, "5 hours ago"}, {30 * time.Hour, "1 day ago"}} {
		now := time.Unix(1900000000, 0)
		if got := deletedAgo(now.Add(-c.d), now); got != c.want {
			t.Errorf("%v: %q, want %q", c.d, got, c.want)
		}
	}
}

// file_trash_updates: the sidebar's Deleted item shows while
// files.recentlyDeleted has rows, or always with the experiment on.
func testFilesViewDeletedNav(t *testing.T) {
	v, h, e, _ := filesView(t)
	a := h.Core()
	e.until(t, "the sidebar's deleted load", func() bool { _, ok, _ := v.del.data.get(); return ok })
	a.SetExperimentGroup("file_trash_updates", "")
	if v.deletedNavShown() {
		t.Error("Deleted shown with nothing deleted and the experiment unassigned")
	}
	a.SetExperimentGroup("file_trash_updates", "on")
	if !v.deletedNavShown() {
		t.Error("Deleted hidden with the experiment on")
	}
	a.SetExperimentGroup("file_trash_updates", "off")
	if err := a.DeleteFile(t.Context(), fakeslack.CanvasShared); err != nil {
		t.Fatal(err)
	}
	v.startDeleted()
	e.until(t, "the deleted canvas", func() bool { r, ok, _ := v.del.rows(); return ok && len(r) == 1 })
	if !v.deletedNavShown() {
		t.Error("Deleted hidden with a deleted canvas")
	}
}

// Under file_trash_updates the deleted list follows the socket: a
// file_deleted refetches it, a file_undeleted drops the row. Off, neither.
func testFilesViewTrashEvents(t *testing.T) {
	v, h, e, _ := filesView(t)
	a := h.Core()
	e.until(t, "the sidebar's deleted load", func() bool { _, ok, _ := v.del.data.get(); return ok })
	if err := a.DeleteFile(t.Context(), fakeslack.CanvasShared); err != nil {
		t.Fatal(err)
	}
	a.SetExperimentGroup("file_trash_updates", "off")
	v.onTrashEvent("file_deleted", []string{fakeslack.CanvasShared})
	e.frame()
	if r, _, _ := v.del.rows(); len(r) != 0 {
		t.Fatalf("off: the list refetched: %+v", r)
	}
	a.SetExperimentGroup("file_trash_updates", "on")
	v.onTrashEvent("file_deleted", []string{fakeslack.CanvasShared})
	e.until(t, "the refetch", func() bool { r, ok, _ := v.del.rows(); return ok && len(r) == 1 })
	v.onTrashEvent("file_undeleted", []string{fakeslack.CanvasShared})
	if r, _, _ := v.del.rows(); len(r) != 0 {
		t.Errorf("file_undeleted kept the row: %+v", r)
	}
	if got := trashEventIDs([]byte(`{"type":"file_undeleted","file_ids":["F1","F2"]}`)); len(got) != 2 || got[1] != "F2" {
		t.Errorf("file_ids %v", got)
	}
	if got := trashEventIDs([]byte(`{"type":"file_deleted","file_id":"F3"}`)); len(got) != 1 || got[0] != "F3" {
		t.Errorf("file_id %v", got)
	}
}

func TestFilesViewItems(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"StarAndMenu", testFilesViewStarAndMenu},
		{"Delete", testFilesViewDelete},
		{"Rename", testFilesViewRename},
		{"Templates", testFilesViewTemplates},
		{"Open", testFilesViewOpen},
		{"Restore", testFilesViewRestore},
		{"DeletedNav", testFilesViewDeletedNav},
		{"TrashEvents", testFilesViewTrashEvents},
		{"UnthumbedImage", testFilesViewUnthumbedImage},
	} {
		t.Run(c.name, c.run)
	}
}

// FileShares (file_shares.go) against fakeslack's #email-inbox: the
// loading pills, the conversations' cards and their click, the count
// style, and the empty state.

// fsHost records the threads a card opens.
type fsHost struct {
	*vaHost
	mu      sync.Mutex
	threads []string
}

func (h *fsHost) OpenThread(ch, ts string) {
	h.mu.Lock()
	h.threads = append(h.threads, ch+"/"+ts)
	h.mu.Unlock()
}

// drawnTexts runs a frame and returns the strings it drew.
func drawnTexts(e *vaEnv) []string {
	var mu sync.Mutex
	var out []string
	prev := theme.DrawHook
	theme.DrawHook = func(s string) { mu.Lock(); out = append(out, s); mu.Unlock() }
	e.frame()
	theme.DrawHook = prev
	mu.Lock()
	defer mu.Unlock()
	return out
}

func hasText(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// Review of karim-1118: the email FileDetails had no Shared in section.
// Slack's FileShareContext (2TKv) draws MissingText pills while
// files.getShares runs, then "Conversations {count}" over a card per
// share (0MIe: "Thread in #email-inbox") whose click opens the thread at
// the message; files_info_pane_count_style on bolds the word alone; a
// file with no references gets "No references yet", at least 70% of the
// window tall.
func TestFileSharesStates(t *testing.T) {
	sz := fakeslack.Small
	sz.Emails = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	c := fs.EmailsCases()[0]
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "files.getShares" {
			return nil, false
		}
		switch f.Get("file_id") {
		case "F0NOREFS":
			none := map[string]any{"count": 0, "shares": map[string]any{}}
			return map[string]any{"ok": true, "conversation_shares": none, "tab_shares": none, "file_channel_shares": none}, true
		case c.FileID:
			<-release // fakeslack's answer once released
		}
		return nil, false
	})
	s := store.New("")
	s.PutUsers([]slack.User{{ID: fakeslack.SelfID, Name: "self", RealName: "Test Self"}})
	s.PutConv(slack.Conversation{ID: fakeslack.EmailsChannelID, Name: "email-inbox", IsChannel: true, IsMember: true, NumMembers: 4})
	s.SetLatest(fakeslack.EmailsChannelID, fs.EmailsHistory(), false)
	app := core.New(slack.New(fs.Creds()), s)
	app.ServeOffline()
	h := &fsHost{vaHost: &vaHost{slickHost: &slickHost{app: app, th: theme.New(false)}}}

	v := NewFileShares(h, c.FileID)
	var d layout.Dimensions
	e := &vaEnv{size: image.Pt(420, 900)}
	e.draw = func(gtx layout.Context) { d = v.Layout(gtx, 900) }
	e.until(t, "files.getShares", func() bool { return fs.CallCount("files.getShares") > 0 })
	if got := drawnTexts(e); len(got) != 0 || d.Size.Y != 16+16+8+8+4*22+16 {
		t.Errorf("loading drew %q, %dpx tall; want no text, the pills' 120px and 16px all round", got, d.Size.Y)
	}
	once.Do(func() { close(release) })
	e.until(t, "the shares", func() bool { _, done := v.Shares(); return done })
	got := drawnTexts(e)
	if !hasText(got, "Conversations 1") || !hasText(got, "Thread in #email-inbox") {
		t.Fatalf("the shares drew %q, want \"Conversations 1\" over the #email-inbox card", got)
	}
	e.click(image.Pt(200, d.Size.Y-16-12-14)) // in the card, above its padding
	h.mu.Lock()
	threads := strings.Join(h.threads, " ")
	h.mu.Unlock()
	if threads != fakeslack.EmailsChannelID+"/"+c.TS {
		t.Errorf("the card opened %q, want the thread at %s/%s", threads, fakeslack.EmailsChannelID, c.TS)
	}
	app.SetExperimentGroup(core.ExpFilesInfoPaneCountStyle, "on")
	if got := drawnTexts(e); !hasText(got, "Conversations") || hasText(got, "Conversations 1") {
		t.Errorf("files_info_pane_count_style on drew %q, want the word alone in bold", got)
	}

	v = NewFileShares(h, "F0NOREFS")
	e.until(t, "no shares", func() bool { _, done := v.Shares(); return done })
	got = drawnTexts(e)
	if !hasText(got, "No references yet") || !hasText(got, "When this file appears in a channel or conversation, it’ll also appear here.") {
		t.Errorf("the empty state drew %q", got)
	}
	if d.Size.Y < 900*70/100 {
		t.Errorf("the empty state is %dpx tall, want at least 70%% of the window's 900", d.Size.Y)
	}
}

// Round 3's review, MAJOR 4: the Threads, Unreads and Later views play a
// lone video in place, as Slack's do (seRe's gallery contexts take
// THREADS_VIEW and UNREAD_VIEW; vzTO gives a saved message's video its
// own gallery). On the round-3 head (0cbe7e63) their message bodies had
// no richview.Media: the tile was the gallery's, its click the file's
// page. The test's host plays nothing; it records what the views ask.

// recMedia is a richview.Media that takes every video tile and counts
// the ones it was asked to draw.
type recMedia struct {
	mu    sync.Mutex
	panes map[string]int
	pane  string
}

func (m *recMedia) MediaTile(f *richtext.File, files int, overflow bool) bool {
	return f != nil && f.IsVideo && files == 1 && !overflow
}

func (m *recMedia) LayoutMedia(gtx layout.Context, s richview.MediaSlot) layout.Dimensions {
	m.mu.Lock()
	m.panes[m.pane]++
	m.mu.Unlock()
	return layout.Dimensions{Size: gtx.Constraints.Max}
}

// mediaVAHost is a views host whose videos play (the App's ViewMedia).
type mediaVAHost struct {
	*vaHost
	mu    sync.Mutex
	asked map[string]int // pane: the messages asked for
	rec   *recMedia
}

func (h *mediaVAHost) ViewMedia(pane, ch, ts string, rh interface {
	OpenFile(f *richtext.File)
	FileAction(a richview.FileAction, f *richtext.File, btn image.Rectangle)
}) richview.Media {
	h.mu.Lock()
	h.asked[pane]++
	h.mu.Unlock()
	return &recMedia{panes: h.rec.panes, pane: pane}
}

func TestViewsPlayVideosInPlace(t *testing.T) {
	app, _ := cfFake(t)
	rec := &recMedia{panes: map[string]int{}}
	h := &mediaVAHost{vaHost: &vaHost{slickHost: &slickHost{app: app, th: theme.New(false)}}, asked: map[string]int{}, rec: rec}
	video := &richtext.File{ID: "F0VID", Name: "clip.mp4", Title: "clip.mp4", Type: "mp4", Mime: "video/mp4", IsVideo: true,
		URL: "https://files.slack.com/files-pri/T1-F0VID/clip.mp4", Permalink: "https://x.slack.com/files/U1/F0VID/clip.mp4",
		Thumb: &richtext.Image{URL: "https://files.slack.com/files-tmb/T1-F0VID/clip_thumb_video.png", W: 640, H: 360},
		OrigW: 640, OrigH: 360, DurationMS: 3000}
	m := core.Message{Channel: "C1", TS: "1700000000.000100", User: "U1",
		Doc: richtext.Doc{Blocks: []richtext.Block{{Kind: richtext.FileBlock, File: video}}}}
	for _, tc := range []struct {
		pane string
		body func(gtx layout.Context) layout.Dimensions
	}{
		{"threads", func(gtx layout.Context) layout.Dimensions {
			v := NewThreads(h)
			v.frame()
			return v.msgBody(gtx, &m, false, 0)
		}},
		{"unreads", func(gtx layout.Context) layout.Dimensions {
			v := NewUnreads(h)
			v.frame()
			return v.msgBody(gtx, &m, false, 0)
		}},
		{"later", func(gtx layout.Context) layout.Dimensions {
			v := NewLater(h)
			v.frame()
			return v.msgBody(gtx, &m, false, 0)
		}},
	} {
		e := &vaEnv{size: image.Pt(900, 700)}
		e.draw = func(gtx layout.Context) { tc.body(gtx) }
		e.frame()
		e.frame()
		h.mu.Lock()
		asked := h.asked[tc.pane]
		h.mu.Unlock()
		rec.mu.Lock()
		drawn := rec.panes[tc.pane]
		rec.mu.Unlock()
		if asked == 0 || drawn == 0 {
			t.Errorf("%s: the lone video isn't the player's (asked for players %d times, drew %d tiles): Slack plays it in place there", tc.pane, asked, drawn)
		}
	}
}
