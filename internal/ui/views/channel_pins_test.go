package views

import (
	"context"
	"encoding/json"
	"image"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/widget"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// The Pins tab (channel_pins.go) and a bookmark folder (folder_tab.go)
// against internal/fakeslack's #pins-gallery (synthetic pins and
// bookmarks only), driven through the input router: the rows, the
// keyboard, the menus, the Add link modal's bookmarks.add; plus light and
// dark screenshots of the tab, the folder, their peeks and empty states
// and the modals (VIEWS_SHOTS_DIR, the views-audit workflow).

// pfHost records openPinnedItem's navigation and the bookmarks opened.
type pfHost struct {
	*cfHost
	pinned    []string
	bookmarks []string
	listed    []string // AddMessageToList (folder_tab_more_test.go)
}

func (h *pfHost) OpenPinnedMessage(ch, ts, thread string) { h.pinned = append(h.pinned, ch+"/"+ts) }
func (h *pfHost) OpenBookmark(ch string, b core.Bookmark) { h.bookmarks = append(h.bookmarks, b.Link) }

func pfCore(t *testing.T) (*core.App, *fakeslack.Server) {
	t.Helper()
	sz := fakeslack.Small
	sz.PinsFolders = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	s := store.New("")
	s.Lock()
	s.TeamID, s.TeamName = fakeslack.TeamID, "Synthetic Club"
	s.Unlock()
	s.PutUsers([]slack.User{{ID: fakeslack.SelfID, Name: "self", RealName: "Test Self"},
		{ID: "U0FAKE00001", Name: "ada", RealName: "Ada Park"}, {ID: "U0FAKE00002", Name: "bo", RealName: "Bo Lindqvist"},
		{ID: "U0FAKE00003", Name: "cy", RealName: "Cy Moreau"}, {ID: "U0FAKE00004", Name: "di", RealName: "Di Okafor"},
		{ID: "U0FAKE00005", Name: "ed", RealName: "Ed Tanaka"}})
	s.PutConv(slack.Conversation{ID: fakeslack.PinsChannelID, Name: "pins-gallery", IsChannel: true, IsMember: true, NumMembers: 4})
	app := core.New(slack.New(fs.Creds()), s)
	if u, ok := s.User(fakeslack.SelfID); ok {
		app.S.Self = *u
	}
	app.ServeOffline()
	return app, fs
}

func pfHostFor(t *testing.T, app *core.App, fs *fakeslack.Server, dark bool) *pfHost {
	return &pfHost{cfHost: &cfHost{filesHost: &filesHost{vaHost: &vaHost{slickHost: &slickHost{app: app, th: theme.New(dark)}}},
		imgs: cfImages(fs.URL)}}
}

func pfDraw(e *vaEnv, h *pfHost, w layout.Widget) {
	e.draw = func(gtx layout.Context) {
		w(gtx)
		for _, o := range h.open() {
			o.Layout(gtx)
		}
	}
}

// The tab's rows: newest pin first, the file last; ↓ and Enter run
// openPinnedItem; the right-click menu is Copy link and Remove pin; Remove
// pin sends pins.remove and the row goes.
func TestChannelPinsRows(t *testing.T) {
	app, fs := pfCore(t)
	h := pfHostFor(t, app, fs, false)
	v := NewChannelPins(h, fakeslack.PinsChannelID)
	e := &vaEnv{size: image.Pt(1100, 900)}
	pfDraw(e, h, v.Layout)
	e.until(t, "the pins", func() bool { return v.Loaded() && len(v.Items()) == 4 })
	// useCanEditTabs on Grid: the MANAGE_CHANNEL_TABS grant (permissions/info)
	e.until(t, "the tab grant", func() bool { return app.CanEditTabs(fakeslack.PinsChannelID) })
	e.frame()
	var keys []string
	for _, it := range v.Items() {
		keys = append(keys, it.Key())
	}
	if want := strings.Join(append(append([]string{}, fakeslack.PinnedTS...), fakeslack.PinsFileID), ","); strings.Join(keys, ",") != want {
		t.Errorf("rows %v, want %s", keys, want)
	}
	// a click on the first row
	var p image.Point
	for y := 24; y < 400; y += 4 {
		e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(300, float32(y))})
		e.frame()
		if v.RowButton(keys[0]).Hovered() {
			p = image.Pt(300, y)
			break
		}
	}
	if p == (image.Point{}) {
		t.Fatal("no first row")
	}
	e.frame()
	vaShot(t, e, "pins-tab-hover", false)
	e.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(float32(p.X), float32(p.Y))},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(float32(p.X), float32(p.Y))})
	e.frame()
	e.frame()
	if len(h.pinned) != 1 || h.pinned[0] != fakeslack.PinsChannelID+"/"+keys[0] {
		t.Errorf("click opened %v", h.pinned)
	}
	// the keyboard: ↓ to the second, Enter
	e.r.Queue(key.Event{Name: key.NameDownArrow, State: key.Press})
	e.frame()
	e.r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
	e.frame()
	e.frame()
	if len(h.pinned) < 2 {
		t.Errorf("Enter opened %v", h.pinned)
	}
	// the menu
	it := v.Items()[0]
	if got := strings.Join(v.MenuLabels(it), "|"); got != "Copy link|Remove pin" {
		t.Errorf("menu %q", got)
	}
	v.OpenMenu(it, image.Pt(400, 120))
	e.frame()
	if len(h.open()) == 0 {
		t.Fatal("no menu")
	}
	dismissAll(h.filesHost)
	if err := app.UnpinFromTab(context.Background(), it); err != nil {
		t.Fatal(err)
	}
	e.frame()
	if len(v.Items()) != 3 {
		t.Errorf("after Remove pin %d rows", len(v.Items()))
	}
	if f := fs.PinsFoldersForms("pins.remove"); len(f) != 1 || f[0].Get("reason") != "unpin-message" {
		t.Errorf("pins.remove %v", f)
	}
}

// A folder's rows, the Add link modal (bookmarks.add with the folder as
// parent_id), a row's click and its menus.
func TestFolderTabRows(t *testing.T) {
	app, fs := pfCore(t)
	h := pfHostFor(t, app, fs, false)
	v := NewFolderTab(h, fakeslack.PinsChannelID, FolderTabInfo{ID: fakeslack.PinsFolderTabID, Label: "Design docs", FolderID: fakeslack.PinsFolderID})
	e := &vaEnv{size: image.Pt(1100, 900)}
	pfDraw(e, h, v.Layout)
	e.until(t, "the rows", func() bool { return v.Loaded() && len(v.Rows()) == 4 })
	e.frame()
	if v.Name() != "Design docs" {
		t.Errorf("name %q", v.Name())
	}
	// Add link
	v.openAddLink()
	e.frame()
	var m *popups.BookmarkLinkModal
	for _, o := range h.open() {
		if bm, ok := o.(*popups.BookmarkLinkModal); ok {
			m = bm
		}
	}
	if m == nil {
		t.Fatal("no Add link modal")
	}
	m.SetLink("not a link")
	m.Save()
	if m.Error() == "" {
		t.Error("an invalid link saved")
	}
	m.SetLink("example.com/new")
	m.SetName("New link")
	m.Save()
	e.until(t, "bookmarks.add", func() bool { return len(fs.PinsFoldersForms("bookmarks.add")) == 1 })
	af := fs.PinsFoldersForms("bookmarks.add")[0]
	if af.Get("link") != "http://example.com/new" || af.Get("title") != "New link" || af.Get("parent_id") != fakeslack.PinsFolderID ||
		af.Get("type") != "link" {
		t.Errorf("bookmarks.add %v", af)
	}
	e.until(t, "the new row", func() bool { return len(v.Rows()) == 5 })
	dismissAll(h.filesHost)
	// a row's click
	for y := 60; y < 400; y += 4 {
		e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(300, float32(y))})
		e.frame()
		if v.RowButton("Bk0PINSL1").Hovered() {
			e.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(300, float32(y))},
				pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(300, float32(y))})
			e.frame()
			e.frame()
			break
		}
	}
	if len(h.bookmarks) != 1 || h.bookmarks[0] != "https://design.example.com/style" {
		t.Errorf("opened %v", h.bookmarks)
	}
}

// TestPinsFoldersShots saves the Pins tab, its peek and empty state, a
// folder (with a row's menu), its peek, an empty folder and its peek, the
// Add link and Delete link modals, light and dark (VIEWS_SHOTS_DIR).
func TestPinsFoldersShots(t *testing.T) {
	if os.Getenv("VIEWS_SHOTS_DIR") == "" {
		t.Skip("VIEWS_SHOTS_DIR not set")
	}
	for _, dark := range []bool{false, true} {
		app, fs := pfCore(t)
		h := pfHostFor(t, app, fs, dark)
		settle := func(e *vaEnv) {
			for range 30 { // the avatars, favicons and emoji arrive
				e.frame()
				time.Sleep(15 * time.Millisecond)
			}
		}
		// the tab
		v := NewChannelPins(h, fakeslack.PinsChannelID)
		e := &vaEnv{size: image.Pt(1100, 760)}
		pfDraw(e, h, v.Layout)
		e.until(t, "the pins", func() bool { return v.Loaded() && len(v.Items()) == 4 })
		settle(e)
		vaShot(t, e, "pins-tab", dark)
		// the peek (360 wide, its own height)
		pv := NewChannelPinsPeek(h, fakeslack.PinsChannelID)
		pe := &vaEnv{size: image.Pt(360, 600)}
		pfDraw(pe, h, pv.Layout)
		pe.until(t, "the peek", func() bool { return pv.Loaded() })
		settle(pe)
		vaShot(t, pe, "pins-peek", dark)
		// a folder and its row menu
		fv := NewFolderTab(h, fakeslack.PinsChannelID, FolderTabInfo{ID: fakeslack.PinsFolderTabID, Label: "Design docs", FolderID: fakeslack.PinsFolderID})
		fe := &vaEnv{size: image.Pt(1100, 760)}
		pfDraw(fe, h, fv.Layout)
		fe.until(t, "the folder", func() bool { return fv.Loaded() && len(fv.Rows()) == 4 })
		settle(fe)
		vaShot(t, fe, "folder-tab", dark)
		fv.openRowMenu(fv.Rows()[0], image.Rect(1010, 98, 1038, 126))
		fe.frame()
		vaShot(t, fe, "folder-tab-menu", dark)
		dismissAll(h.filesHost)
		fv.openAddLink()
		fe.frame()
		vaShot(t, fe, "folder-add-link", dark)
		dismissAll(h.filesHost)
		fv.openDelete(fv.Rows()[0])
		fe.frame()
		vaShot(t, fe, "folder-delete-link", dark)
		dismissAll(h.filesHost)
		fv.addMenu(image.Rect(990, 20, 1018, 48), "bottom")
		fe.frame()
		vaShot(t, fe, "folder-add-menu", dark)
		dismissAll(h.filesHost)
		// the folder's peek
		fp := NewFolderTabPeek(h, fakeslack.PinsChannelID, FolderTabInfo{ID: fakeslack.PinsFolderTabID, Label: "Design docs", FolderID: fakeslack.PinsFolderID})
		fpe := &vaEnv{size: image.Pt(360, 4*63)}
		pfDraw(fpe, h, fp.Layout)
		fpe.until(t, "the folder peek", func() bool { return fp.Loaded() })
		settle(fpe)
		vaShot(t, fpe, "folder-peek", dark)
		// the empty folder and its peek
		ev := NewFolderTab(h, fakeslack.PinsChannelID, FolderTabInfo{ID: fakeslack.PinsEmptyTabID, Label: "Later", FolderID: fakeslack.PinsEmptyFolderID})
		ee := &vaEnv{size: image.Pt(1100, 760)}
		pfDraw(ee, h, ev.Layout)
		ee.until(t, "the empty folder", func() bool { return ev.Loaded() })
		settle(ee)
		vaShot(t, ee, "folder-tab-empty", dark)
		ep := NewFolderTabPeek(h, fakeslack.PinsChannelID, FolderTabInfo{ID: fakeslack.PinsEmptyTabID, Label: "Later", FolderID: fakeslack.PinsEmptyFolderID})
		epe := &vaEnv{size: image.Pt(360, 250)}
		pfDraw(epe, h, ep.Layout)
		epe.until(t, "the empty peek", func() bool { return ep.Loaded() })
		settle(epe)
		vaShot(t, epe, "folder-peek-empty", dark)
		// the Pins tab empty: every pin gone
		for _, it := range v.Items() {
			_ = app.UnpinFromTab(context.Background(), it)
		}
		e.until(t, "no pins", func() bool { e.frame(); return len(v.Items()) == 0 })
		settle(e)
		vaShot(t, e, "pins-tab-empty", dark)
		pv2 := NewChannelPinsPeek(h, fakeslack.PinsChannelID)
		pe2 := &vaEnv{size: image.Pt(360, 220)}
		pfDraw(pe2, h, pv2.Layout)
		pe2.until(t, "the empty peek", func() bool { pe2.frame(); return pv2.Loaded() && len(pv2.Items()) == 0 })
		settle(pe2)
		vaShot(t, pe2, "pins-peek-empty", dark)
	}
}

// folders-2's folder pieces (folder_tab_more.go, file_picker*.go) and the
// Pins toolbar's Add to list against internal/fakeslack's #pins-gallery
// (synthetic only): the add menu, Move to folder and Create a folder,
// uploads with their pending rows, the unified file picker, plus light
// and dark screenshots (VIEWS_SHOTS_DIR, the views-audit workflow).

// FolderTabs are #pins-gallery's folder tabs in its tab bar's order.
func (h *pfHost) FolderTabs(ch string) []FolderTabInfo {
	return []FolderTabInfo{
		{ID: fakeslack.PinsFolderTabID, Label: "Design docs", FolderID: fakeslack.PinsFolderID},
		{ID: fakeslack.PinsBookmarksTabID},
		{ID: fakeslack.PinsEmptyTabID, Label: "Later", FolderID: fakeslack.PinsEmptyFolderID},
	}
}

func (h *pfHost) OpenFolderTab(ch, tabID string) {}

func (h *pfHost) AddMessageToList(m core.Message) { h.listed = append(h.listed, m.TS) }

func pfModal(h *pfHost, title string) *popups.Modal {
	for _, o := range h.open() {
		if m, ok := o.(*popups.Modal); ok && m.Title() == title {
			return m
		}
	}
	return nil
}

func subLabels(items []popups.MenuItem) string {
	var out []string
	for _, it := range items {
		switch {
		case it.Separator:
			out = append(out, "─")
		case it.Header != "":
			out = append(out, "["+it.Header+"]")
		default:
			out = append(out, it.Label)
		}
	}
	return strings.Join(out, "|")
}

// FolderCreateMenu under unified_file_picker; the row menus with Move to
// folder; its submenu for a file (the other folders, the Bookmarks
// folder, New folder) and none for a link; a move's reorder and toast.
func TestFolderTabMoveLikeSlack(t *testing.T) {
	app, fs := pfCore(t)
	app.SetExperimentGroup("unified_file_picker", "on")
	h := pfHostFor(t, app, fs, false)
	v := NewFolderTab(h, fakeslack.PinsChannelID, FolderTabInfo{ID: fakeslack.PinsFolderTabID, Label: "Design docs", FolderID: fakeslack.PinsFolderID})
	e := &vaEnv{size: image.Pt(1100, 900)}
	pfDraw(e, h, v.Layout)
	e.until(t, "the rows", func() bool { return v.Loaded() && len(v.Rows()) == 4 })
	e.until(t, "the tab grant", func() bool { return app.CanEditTabs(fakeslack.PinsChannelID) })
	if got := subLabels(v.AddMenuItems()); got != "File, canvas, or list|Link|Upload file" {
		t.Errorf("add menu %q", got)
	}
	var file, link core.Bookmark
	for _, b := range v.Rows() {
		switch b.ID {
		case "Bk0PINSF1":
			file = b
		case "Bk0PINSL1":
			link = b
		}
	}
	if got := strings.Join(v.RowMenuLabels(file), "|"); got != "Copy link|─|Move to folder|─|Remove file" {
		t.Errorf("file menu %q", got)
	}
	if got := strings.Join(v.RowMenuLabels(link), "|"); got != "Copy link|Edit link|─|Move to folder|─|Delete link" {
		t.Errorf("link menu %q", got)
	}
	if m := v.MoveMenu(link); !m.SubCaret || len(m.Sub) != 0 {
		t.Errorf("a link's Move to folder: caret %v, %d rows (Slack's submenu renders nothing)", m.SubCaret, len(m.Sub))
	}
	mv := v.MoveMenu(file)
	if got := subLabels(mv.Sub); got != "[Move to…]|Bookmarks|Later|─|New folder" {
		t.Errorf("file's Move to folder %q", got)
	}
	for _, it := range mv.Sub {
		if it.Label == "Later" {
			it.Do()
		}
	}
	e.until(t, "the move", func() bool { return len(fs.PinsFoldersForms("bookmarks.reorder")) == 1 })
	rf := fs.PinsFoldersForms("bookmarks.reorder")[0]
	if rf.Get("parent_id") != fakeslack.PinsEmptyFolderID || rf.Get("center") != file.ID || rf.Get("bookmark_type") != "file" {
		t.Errorf("bookmarks.reorder %v", rf)
	}
	e.until(t, "the row gone", func() bool { return len(v.Rows()) == 3 })
	e.until(t, "the toast", func() bool {
		for _, s := range h.toasts() {
			if s == "Moved Launch plan to folder Later" {
				return true
			}
		}
		return false
	})
}

// New folder: Create a folder (bookmarks.add type folder), then the move
// into it.
func TestFolderCreateAndMoveLikeSlack(t *testing.T) {
	app, fs := pfCore(t)
	h := pfHostFor(t, app, fs, false)
	v := NewFolderTab(h, fakeslack.PinsChannelID, FolderTabInfo{ID: fakeslack.PinsFolderTabID, Label: "Design docs", FolderID: fakeslack.PinsFolderID})
	e := &vaEnv{size: image.Pt(1100, 900)}
	pfDraw(e, h, v.Layout)
	e.until(t, "the rows", func() bool { return v.Loaded() && len(v.Rows()) == 4 })
	var file core.Bookmark
	for _, b := range v.Rows() {
		if b.ID == "Bk0PINSF1" {
			file = b
		}
	}
	v.moveToNewFolder(file)
	e.frame()
	var m *popups.CreateFolderModal
	for _, o := range h.open() {
		if c, ok := o.(*popups.CreateFolderModal); ok {
			m = c
		}
	}
	if m == nil {
		t.Fatal("no Create a folder modal")
	}
	if m.CanCreate() {
		t.Error("Create is enabled with no name")
	}
	m.SetName(strings.Repeat("x", 258))
	if m.CanCreate() {
		t.Error("Create is enabled past 257 characters")
	}
	m.SetName("Specs")
	m.Create()
	e.until(t, "the folder", func() bool {
		for _, f := range fs.PinsFoldersForms("bookmarks.add") {
			if f.Get("type") == "folder" && f.Get("title") == "Specs" {
				return true
			}
		}
		return false
	})
	e.until(t, "the move into it", func() bool {
		rf := fs.PinsFoldersForms("bookmarks.reorder")
		return len(rf) == 1 && strings.HasPrefix(rf[0].Get("parent_id"), "Bk0PINSNEW") && rf[0].Get("center") == file.ID
	})
}

// Upload file: "Share these files?", a pending row per file while it
// uploads, then the file bookmarks in the folder.
func TestFolderUploadLikeSlack(t *testing.T) {
	app, fs := pfCore(t)
	h := pfHostFor(t, app, fs, false)
	v := NewFolderTab(h, fakeslack.PinsChannelID, FolderTabInfo{ID: fakeslack.PinsEmptyTabID, Label: "Later", FolderID: fakeslack.PinsEmptyFolderID})
	e := &vaEnv{size: image.Pt(1100, 900)}
	pfDraw(e, h, v.Layout)
	e.until(t, "the empty folder", func() bool { return v.Loaded() })
	v.UploadFiles([]core.UploadFile{{Name: "notes.txt", Title: "notes.txt", Data: []byte("synthetic")}, {Name: "plan.md", Title: "plan.md", Data: []byte("# synthetic")}})
	var m *popups.Modal
	e.until(t, "the share prompt", func() bool { m = pfModal(h, "Share these files?"); return m != nil })
	fs.SetFault("upload", fakeslack.Fault{Delay: 1500 * time.Millisecond, Times: 2})
	m.Press("Share")
	e.until(t, "the pending rows", func() bool { return len(v.Pending()) == 2 })
	e.frame()
	vaShot(t, e, "folder-uploading", false)
	e.until(t, "the uploaded rows", func() bool { return len(v.Pending()) == 0 && len(v.Rows()) == 2 })
	for _, f := range fs.PinsFoldersForms("bookmarks.add") {
		if f.Get("type") != "file" || f.Get("parent_id") != fakeslack.PinsEmptyFolderID {
			t.Errorf("bookmarks.add %v", f)
		}
	}
}

// The unified file picker: the tabs' counts, the type tabs, a pick, the
// share prompt and the file bookmark.
func TestFolderFilePickerLikeSlack(t *testing.T) {
	app, fs := pfCore(t)
	h := pfHostFor(t, app, fs, false)
	p := NewFolderFilePicker(h, fakeslack.PinsChannelID, fakeslack.PinsEmptyFolderID)
	h.ShowOverlay(p)
	e := &vaEnv{size: image.Pt(1280, 900)}
	pfDraw(e, h, func(gtx C) D { return D{Size: gtx.Constraints.Max} })
	e.until(t, "the counts", func() bool {
		return p.Count("pdfs") == 1 && p.Count("spreadsheets") == 1 && p.Count("canvas") == 0 && len(p.Files()) == 2
	})
	if p.Tab() != "files" {
		t.Errorf("first tab %q", p.Tab())
	}
	p.SelectTab("pdfs")
	e.until(t, "the PDFs", func() bool { return len(p.Files()) == 1 && p.Files()[0].ID == fakeslack.PinsDocFileID })
	p.Pick(fakeslack.PinsDocFileID)
	p.Insert()
	var m *popups.Modal
	e.until(t, "the share prompt", func() bool { m = pfModal(h, "Share this file?"); return m != nil })
	if !p.Dismissed() && pfModal(h, "Share this file?") == nil {
		t.Error("no prompt")
	}
	m.Press("Share")
	e.until(t, "the bookmark", func() bool {
		for _, f := range fs.PinsFoldersForms("bookmarks.add") {
			if f.Get("type") == "file" && f.Get("entity_id") == fakeslack.PinsDocFileID && f.Get("parent_id") == fakeslack.PinsEmptyFolderID {
				return true
			}
		}
		return false
	})
	e.until(t, "the picker closed", func() bool { return p.Dismissed() })
}

// The Pins toolbar's Add to list… opens the Add to list dialog.
func TestPinsAddToListButton(t *testing.T) {
	app, fs := pfCore(t)
	h := pfHostFor(t, app, fs, false)
	v := NewChannelPins(h, fakeslack.PinsChannelID)
	e := &vaEnv{size: image.Pt(1100, 900)}
	pfDraw(e, h, v.Layout)
	e.until(t, "the pins", func() bool { return v.Loaded() && len(v.Items()) == 4 })
	it := v.Items()[0]
	v.toolbar(it, cpTbList, image.Rectangle{})
	if len(h.listed) != 1 || h.listed[0] != it.TS {
		t.Errorf("Add to list opened %v", h.listed)
	}
}

// TestFoldersMoreShots saves the add menu, a file's Move to folder, Create
// a folder, the upload prompt and failure, the file picker and its share
// prompt, light and dark (VIEWS_SHOTS_DIR).
func TestFoldersMoreShots(t *testing.T) {
	if os.Getenv("VIEWS_SHOTS_DIR") == "" {
		t.Skip("VIEWS_SHOTS_DIR not set")
	}
	for _, dark := range []bool{false, true} {
		app, fs := pfCore(t)
		app.SetExperimentGroup("unified_file_picker", "on")
		h := pfHostFor(t, app, fs, dark)
		settle := func(e *vaEnv) {
			for range 30 {
				e.frame()
				time.Sleep(15 * time.Millisecond)
			}
		}
		fv := NewFolderTab(h, fakeslack.PinsChannelID, FolderTabInfo{ID: fakeslack.PinsFolderTabID, Label: "Design docs", FolderID: fakeslack.PinsFolderID})
		fe := &vaEnv{size: image.Pt(1100, 760)}
		pfDraw(fe, h, fv.Layout)
		fe.until(t, "the folder", func() bool { return fv.Loaded() && len(fv.Rows()) == 4 && app.CanEditTabs(fakeslack.PinsChannelID) })
		settle(fe)
		fv.addMenu(image.Rect(990, 20, 1018, 48), "bottom")
		fe.frame()
		vaShot(t, fe, "folder-add-menu-picker", dark)
		dismissAll(h.filesHost)
		var file core.Bookmark
		for _, b := range fv.Rows() {
			if b.ID == "Bk0PINSF1" {
				file = b
			}
		}
		fv.openRowMenu(file, image.Rect(1010, 278, 1038, 306))
		fe.frame()
		vaShot(t, fe, "folder-file-menu", dark)
		dismissAll(h.filesHost)
		mv := fv.MoveMenu(file)
		if ph, ok := fv.popupHost(); ok {
			ph.ShowOverlay(popups.NewMenuOpts(ph, mv.Sub, popups.MenuOpts{Anchor: image.Rect(760, 300, 1000, 336), Width: 240, Popover: "right-bottom"}))
		}
		fe.frame()
		vaShot(t, fe, "folder-move-submenu", dark)
		dismissAll(h.filesHost)
		fv.moveToNewFolder(file)
		fe.frame()
		vaShot(t, fe, "folder-create-folder", dark)
		dismissAll(h.filesHost)
		if ph, ok := fv.popupHost(); ok {
			ph.ShowOverlay(popups.NewFolderShareModal(ph, 2, popups.FolderShareChannel, "#pins-gallery", func() {}))
			fe.frame()
			vaShot(t, fe, "folder-share-files", dark)
			dismissAll(h.filesHost)
			ph.ShowOverlay(popups.NewFolderUploadFailedModal(ph, []string{"notes.txt", "plan.md"}))
			fe.frame()
			vaShot(t, fe, "folder-upload-failed", dark)
			dismissAll(h.filesHost)
			ph.ShowOverlay(popups.NewFolderErrorModal(ph, "too_many_bookmarks"))
			fe.frame()
			vaShot(t, fe, "folder-too-many", dark)
			dismissAll(h.filesHost)
		}
		// the picker and its share prompt
		p := NewFolderFilePicker(h, fakeslack.PinsChannelID, fakeslack.PinsEmptyFolderID)
		h.ShowOverlay(p)
		pe := &vaEnv{size: image.Pt(1280, 900)}
		pfDraw(pe, h, func(gtx C) D { return D{Size: gtx.Constraints.Max} })
		pe.until(t, "the picker", func() bool { return len(p.Files()) == 2 && p.Count("pdfs") == 1 })
		settle(pe)
		vaShot(t, pe, "folder-file-picker", dark)
		p.Pick(fakeslack.PinsDocFileID)
		settle(pe)
		vaShot(t, pe, "folder-file-picker-picked", dark)
		p.Insert()
		pe.until(t, "the share prompt", func() bool { return pfModal(h, "Share this file?") != nil })
		settle(pe)
		vaShot(t, pe, "folder-picker-share", dark)
		dismissAll(h.filesHost)
	}
}

// The Channel Expert's folder (the team's default_channel_knowledge_agent
// owns the tab): aTvS's empty state, no Link, and for a viewer who isn't
// an admin or a channel manager the add button, title and folder actions
// locked.
func TestFolderKnowledgeVariant(t *testing.T) {
	app, fs := pfCore(t)
	app.SetExperimentGroup("unified_file_picker", "on")
	app.SetTeamPrefs(map[string]json.RawMessage{"default_channel_knowledge_agent": json.RawMessage(`{"app_id":"A0EXPERT01","bot_user_id":"B0EXPERT01"}`)})
	h := pfHostFor(t, app, fs, false)
	v := NewFolderTab(h, fakeslack.PinsChannelID, FolderTabInfo{ID: fakeslack.PinsEmptyTabID, Label: "Later", FolderID: fakeslack.PinsEmptyFolderID, AppID: "A0EXPERT01"})
	e := &vaEnv{size: image.Pt(1100, 760)}
	pfDraw(e, h, v.Layout)
	e.until(t, "the folder", func() bool { return v.Loaded() })
	if on, locked := v.Knowledge(); !on || !locked {
		t.Errorf("knowledge %v locked %v, want both (not an admin, not a manager)", on, locked)
	}
	if got := subLabels(v.AddMenuItems()); got != "File, canvas, or list|Upload file" {
		t.Errorf("add menu %q (no Link)", got)
	}
	if !v.DropDisabled() {
		t.Error("drops into a locked Channel Expert folder")
	}
	e.frame()
	vaShot(t, e, "folder-knowledge-empty", false)
	other := NewFolderTab(h, fakeslack.PinsChannelID, FolderTabInfo{ID: fakeslack.PinsEmptyTabID, Label: "Later", FolderID: fakeslack.PinsEmptyFolderID})
	if on, _ := other.Knowledge(); on {
		t.Error("an ordinary folder reads as the Channel Expert's")
	}
}

// The tabs tabs-3 puts on #files-gallery: Files & links, a canvas, a list
// and two folders (Launch docs, the loose Bookmarks one).
var (
	teCanvasTab = "Ct" + fakeslack.CanvasChannel
	teListTab   = "Ct" + fakeslack.ListTodos
	teFolderTab = "Ct0FILESFLD1"
	teLooseTab  = "Ct0FILESBKS1"
)

func teTabs(fs *fakeslack.Server) {
	fs.SetGalleryTabList(
		fakeslack.GalleryTab(fakeslack.FilesTabID, "files", "", "", ""),
		fakeslack.GalleryTab(teCanvasTab, "canvas", "", fakeslack.CanvasChannel, ""),
		fakeslack.GalleryTab(teListTab, "list", "", fakeslack.ListTodos, ""),
		fakeslack.GalleryTab(teFolderTab, "folder", "Launch docs", "", fakeslack.GalleryFolder),
		fakeslack.GalleryTab(teLooseTab, "folder", "", "", ""),
	)
}

// rowButton finds Manage tabs' row (its "row:" clickable) down x=300,
// then btn along that row.
func rowButton(t *testing.T, e *vaEnv, row, btn *widget.Clickable) image.Point {
	t.Helper()
	for y := 60; y < e.size.Y; y += 4 {
		e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(300, float32(y))})
		e.frame()
		if row.Hovered() {
			return hoverFind(t, e, btn, y+20, 300, e.size.X-4)
		}
	}
	t.Fatal("no row")
	return image.Point{}
}

// AddBookmarkModal's folder select (showSetFolder, qSP5): the channel's
// default folder tab (SwCK) spliced among the folders and picked first,
// a divider and "New folder" with useCanEditTabs; New folder shows
// "Folder Name" and makes the folder first; with no folders and no default
// tab the banner's "Edit folder name" names the folder to make.
func TestChannelFilesFolderSelectLikeSlack(t *testing.T) {
	for _, dark := range []bool{false, true} {
		v, h, e, fs := cfView(t, dark)
		a := h.Core()
		ch := fakeslack.FilesChannelID
		fs.Permissions = map[string][]string{ch: {core.PermManageChannelTabs}}
		a.ChannelBookmarks(ch)
		e.until(t, "the bookmarks and the tab grant", func() bool {
			_, ok := a.ChannelBookmarks(ch)
			return ok && a.CanEditTabs(ch)
		})
		h.folderTabs = []FolderTabInfo{{ID: teLooseTab}, {ID: teFolderTab, Label: "Launch docs", FolderID: fakeslack.GalleryFolder}}
		l := v.links.links[0]
		v.addLinkToFolder(l)
		e.frame()
		ov := h.open()
		m := ov[len(ov)-1].(*popups.BookmarkLinkModal)
		if got, want := m.FolderOptions(), []string{"Bookmarks", "Launch docs", "─", "New folder"}; !slices.Equal(got, want) {
			t.Fatalf("options %q, want %q", got, want)
		}
		if m.Picked() != "Bookmarks" {
			t.Errorf("picked %q, want the default folder", m.Picked())
		}
		m.OpenFolderSelect()
		e.frame()
		e.frame()
		vaShot(t, e, "tabs3-folder-select", dark)
		if top := h.open(); len(top) == 0 || top[len(top)-1] == popups.Overlay(m) {
			t.Error("the select's list didn't open")
		} else {
			top[len(top)-1].(interface{ Dismiss() }).Dismiss()
		}
		e.frame()
		if dark {
			continue
		}
		// the default folder: parent_id "" (the loose bookmarks)
		m.Save()
		e.until(t, "bookmarks.add", func() bool { return len(fs.GalleryBookmarkAdds()) == 1 && m.Dismissed() })
		if got := fs.GalleryBookmarkAdds()[0]; got.Get("parent_id") != "" || got.Get("type") != "link" {
			t.Errorf("into the default folder: %v", got)
		}
		e.until(t, "the toast", func() bool {
			ts := h.toasts()
			return len(ts) > 0 && ts[len(ts)-1] == "Added "+l.Title+" to folder Bookmarks"
		})
		// New folder: Folder Name, the folder first, then the link in it
		v.addLinkToFolder(v.links.links[1])
		e.frame()
		ov = h.open()
		m = ov[len(ov)-1].(*popups.BookmarkLinkModal)
		m.PickFolder(3)
		e.frame()
		if !m.Naming() || m.CanSave() {
			t.Errorf("New folder: naming %v, can save %v without a name", m.Naming(), m.CanSave())
		}
		m.SetFolderName("Specs")
		e.frame()
		vaShot(t, e, "tabs3-new-folder", dark)
		m.Save()
		e.until(t, "the folder and the link", func() bool { return len(fs.GalleryBookmarkAdds()) == 3 && m.Dismissed() })
		adds := fs.GalleryBookmarkAdds()
		if adds[1].Get("type") != "folder" || adds[1].Get("title") != "Specs" || adds[2].Get("parent_id") == "" {
			t.Errorf("new folder adds %v", adds[1:])
		}
	}
	// no folders, no default tab: the banner, Edit folder name
	v, h, e, fs := cfView(t, false)
	fs.SetGalleryFolders(true)
	a := h.Core()
	ch := fakeslack.FilesChannelID
	a.ChannelBookmarks(ch)
	e.until(t, "no bookmarks", func() bool { _, ok := a.ChannelBookmarks(ch); return ok })
	v.addLinkToFolder(v.links.links[0])
	e.frame()
	ov := h.open()
	m := ov[len(ov)-1].(*popups.BookmarkLinkModal)
	if m.Naming() || !m.CanSave() {
		t.Fatalf("the banner: naming %v, can save %v", m.Naming(), m.CanSave())
	}
	m.EditFolderName()
	e.frame()
	if !m.Naming() || m.CanSave() {
		t.Errorf("Edit folder name: naming %v, can save %v with the name cleared", m.Naming(), m.CanSave())
	}
	m.SetFolderName("Refs")
	e.frame()
	vaShot(t, e, "tabs3-edit-folder-name", false)
	m.Save()
	e.until(t, "the folder and the link", func() bool { return len(fs.GalleryBookmarkAdds()) == 2 })
	if adds := fs.GalleryBookmarkAdds(); adds[0].Get("title") != "Refs" || adds[0].Get("type") != "folder" {
		t.Errorf("adds %v", adds)
	}
}

// Manage tabs (ManageChannelTabsListItem): a canvas or folder row's Rename
// tab (edit) opens RenameTabModal ("Rename tab", Tab name) and saves with
// conversations.updateTab; a canvas, list or folder row's visibility slot
// is trash "Delete tab" (useRemoveTab: a list shared nowhere else asks
// "Also remove access to this list?", Keep keeps the share).
func TestManageTabsRenameDeleteLikeSlack(t *testing.T) {
	for _, dark := range []bool{false, true} {
		_, h, _, fs := cfView(t, dark)
		ch := fakeslack.FilesChannelID
		fs.Permissions = map[string][]string{ch: {core.PermManageChannelTabs}}
		teTabs(fs)
		d := NewChannelDetails(h, ch)
		e := &vaEnv{size: image.Pt(700, 900)}
		e.draw = func(gtx layout.Context) {
			d.Layout(gtx)
			for _, o := range h.open() {
				o.Layout(gtx)
			}
		}
		e.frame()
		d.ShowTab("Tabs")
		m := d.manageTabs()
		e.until(t, "the tabs and the grant", func() bool {
			o, ok, _ := m.order.get()
			_, tok, _ := d.tabList.get()
			return ok && tok && len(o) == 5 && h.Core().CanEditTabs(ch)
		})
		ren := dirClick(m.clk, "rename:"+teCanvasTab)
		p := rowButton(t, e, dirClick(m.clk, "row:"+teCanvasTab), ren)
		vaShot(t, e, "tabs3-manage-tabs", dark)
		e.click(p)
		e.until(t, "Rename tab", func() bool {
			ov := h.open()
			if len(ov) == 0 {
				return false
			}
			r, ok := ov[len(ov)-1].(*popups.RenameTabModal)
			return ok && r.Title() == "Rename tab"
		})
		ov := h.open()
		r := ov[len(ov)-1].(*popups.RenameTabModal)
		if r.Label() == "" {
			t.Error("the field doesn't start with the canvas's title")
		}
		r.SetLabel("")
		if !r.CanSave() {
			t.Error("a canvas's empty name (its file's name again) can't save")
		}
		r.SetLabel("Roadmap")
		e.frame()
		vaShot(t, e, "tabs3-rename-tab", dark)
		r.Save()
		e.until(t, "conversations.updateTab", func() bool { return fs.GalleryTabLabels()[teCanvasTab] == "Roadmap" })
		if dark {
			continue
		}
		// Delete tab on the list: shared only here, so it asks; Keep
		fs.SetGalleryHasShares(false)
		del := dirClick(m.clk, "vis:"+teListTab)
		p = rowButton(t, e, dirClick(m.clk, "row:"+teListTab), del)
		e.click(p)
		e.until(t, "the remove-access question", func() bool {
			ov := h.open()
			if len(ov) == 0 {
				return false
			}
			mm, ok := ov[len(ov)-1].(*popups.Modal)
			return ok && mm.Title() == "Also remove access to this list?"
		})
		vaShot(t, e, "tabs3-remove-access", false)
		ov = h.open()
		ov[len(ov)-1].(*popups.Modal).Press("Keep")
		e.until(t, "removeTab with keep_file_share", func() bool {
			for _, w := range fs.TabWrites() {
				if w.Get("method") == "conversations.removeTab" && w.Get("id") == teListTab && w.Get("keep_file_share") == "true" {
					return true
				}
			}
			return false
		})
		if slices.Contains(fs.GalleryTabs(), teListTab) {
			t.Errorf("the list tab is still there: %v", fs.GalleryTabs())
		}
	}
}

// The Pins tab draws a pinned message's reactions from core under a
// plugin patching the messages slice: viewMsg hands the tab the plugins'
// view of the message with core's reactions in it, as Slack's ReactionBar
// reads them from the reactions store by the message's reaction key,
// never from the messages slice. The view, converted from the mirror a
// moment after core's change, held them back (edit-latency's reactions
// round; the reviews: the Pins tab is the views' one surface drawing
// reactions from viewMsg). Synthetic data only.

func TestPinsTabReactionsAreCoresUnderSlicePatch(t *testing.T) {
	app, fs := pfCore(t)
	tt, _, _ := lmPlugin(t, app, nil, nil, true) // patchMessageText: the messages slice patched
	h := pfHostFor(t, app, fs, false)
	h.cfHost.filesHost.vaHost.slickHost.tt = tt
	v := NewChannelPins(h, fakeslack.PinsChannelID)
	e := &vaEnv{size: image.Pt(1100, 900)}
	e.draw = func(gtx layout.Context) {
		slackc.Pump()
		v.Layout(gtx)
	}
	e.until(t, "the pins", func() bool { return v.Loaded() && len(v.Items()) == 4 })
	target := fakeslack.PinnedTS[0]
	var msg *core.Message
	for _, it := range v.Items() {
		if it.Msg != nil && it.Msg.TS == target {
			msg = it.Msg
		}
	}
	if msg == nil {
		t.Fatalf("no pinned message %s", target)
	}
	// the channel's history holds it, as with the channel open beside the
	// tab (the messages slice is the loaded history's: a pin fetched by id
	// alone has no view, and draws core's message)
	app.S.SetLatest(fakeslack.PinsChannelID, []slack.Message{{Type: "message", TS: target, User: msg.User, Text: msg.Text}}, false)
	e.until(t, "the plugins' view of the pinned message", func() bool {
		_, ok := tt.MessageView(fakeslack.PinsChannelID, target)
		return ok
	})
	// core's copy carries someone's reaction the plugins' view hasn't got
	m := *msg
	m.Reactions = append(append([]core.Reaction(nil), msg.Reactions...), core.Reaction{Name: "tada", Count: 1, Users: []string{"U0FAKE00003"}})
	v.frame() // a frame's lookups afresh
	got := v.viewMsg(&m)
	if got == &m {
		t.Fatal("the tab took core's message, not the plugins' view: the test checks nothing")
	}
	for _, r := range got.Reactions {
		if r.Name == "tada" && r.Count == 1 {
			return
		}
	}
	t.Errorf("the Pins tab's view of the message has %+v: core's reaction is missing", got.Reactions)
}
