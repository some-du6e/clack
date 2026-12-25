package listview

import (
	"context"
	"encoding/json"
	"image"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/lists"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
)

func TestItemListRecords(t *testing.T) {
	t.Run("AddToListDialog", testAddToListDialog)
	t.Run("AddToListDefault", testAddToListDefault)
	t.Run("ListPickerTab", testListPickerTab)
}

// The list dialogs (picker.go) against internal/fakeslack: "Add to list"
// and the channel tab bar's "Add a list". Synthetic fixtures only.

// pickHost is testHost with the rest of popups.Host.
type pickHost struct {
	*testHost
	omu      sync.Mutex
	overlays []popups.Overlay
}

func (h *pickHost) ShowOverlay(o popups.Overlay) {
	h.omu.Lock()
	h.overlays = append(h.overlays, o)
	h.omu.Unlock()
}
func (h *pickHost) OpenThread(string, string)                 {}
func (h *pickHost) CloseSecondary()                           {}
func (h *pickHost) OpenEmojiPicker(image.Point, func(string)) {}
func (h *pickHost) OpenMessageMenu(image.Point, core.Message) {}
func (h *pickHost) OpenLightbox(richtext.Image, core.Message) {}

type pickEnv struct {
	t  *testing.T
	h  *pickHost
	fs *fakeslack.Server
	r  *input.Router
	sz image.Point

	mu    sync.Mutex
	queue []func()
	// UI goroutine (the test's) only
	opened []string // OpenItem: "<list>/<record>"
	made   []string // OpenList
	shown  []string // ShowTab
	menus  [][]MenuItem
	tabs   map[string]bool // HasTab's answers
}

func newPickEnv(t *testing.T, dark bool) *pickEnv {
	h, fs := newEnv(t, dark)
	return &pickEnv{t: t, h: &pickHost{testHost: h}, fs: fs, r: new(input.Router), sz: image.Pt(1440, 900), tabs: map[string]bool{}}
}

func (e *pickEnv) opts(tab bool) AddOpts {
	o := AddOpts{
		Post: func(f func()) {
			e.mu.Lock()
			e.queue = append(e.queue, f)
			e.mu.Unlock()
		},
		OpenItem: func(l, r string) { e.opened = append(e.opened, l+"/"+r) },
		OpenList: func(id string) { e.made = append(e.made, id) },
		Menu:     func(items []MenuItem) { e.menus = append(e.menus, items) },
	}
	if tab {
		o.HasTab = func(id string) bool { return e.tabs[id] }
		o.ShowTab = func(id string) { e.shown = append(e.shown, id) }
	}
	return o
}

// frame runs the posted callbacks, then lays m out over the window.
func (e *pickEnv) frame(m *popups.Modal) {
	e.mu.Lock()
	q := e.queue
	e.queue = nil
	e.mu.Unlock()
	for _, f := range q {
		f()
	}
	ops := new(op.Ops)
	gtx := layout.Context{Ops: ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(e.sz), Source: e.r.Source()}
	theme.Fill(gtx, image.Rectangle{Max: e.sz}, e.h.th.C.Bg)
	m.Layout(gtx)
	e.r.Frame(ops)
}

func (e *pickEnv) until(m *popups.Modal, what string, cond func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for %s", what)
		}
		e.frame(m)
		time.Sleep(10 * time.Millisecond)
	}
}

func (e *pickEnv) click(m *popups.Modal, p image.Point) {
	pt := f32.Pt(float32(p.X), float32(p.Y))
	e.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt})
	for i := 0; i < 3; i++ {
		e.frame(m)
	}
}

// histTS is the newest message of ch's fake history.
func histTS(t *testing.T, a *core.App, ch string) string {
	t.Helper()
	var r struct {
		Messages []struct {
			TS string `json:"ts"`
		} `json:"messages"`
	}
	if err := a.C.Call(context.Background(), "conversations.history", url.Values{"channel": {ch}, "limit": {"1"}}, &r); err != nil || len(r.Messages) == 0 {
		t.Fatalf("history of %s: %v", ch, err)
	}
	return r.Messages[0].TS
}

func rowIndex(rows []core.ListResult, id string) int {
	for i, r := range rows {
		if r.ID == id {
			return i
		}
	}
	return -1
}

// The dialog's geometry at 1x: 520 wide (650 for the picker), a 70px
// header, the body (1 + 10 + 36 + 16 + 400 of results) and the 85px
// footer, centred in the 1440×900 window.
func dialogOrigin(w, bodyH int) image.Point {
	return image.Pt((1440-w)/2, (900-(70+bodyH+85))/2)
}

// "Add to list": a row click picks the list, Add closes the dialog and
// sends lists.addToList, the pref keeps the list and the new item opens.
func testAddToListDialog(t *testing.T) {
	e := newPickEnv(t, false)
	ch := fakeslack.ListTabChan
	ts := histTS(t, e.h.a, ch)
	p := newAddToList(e.h, ch, ts, e.opts(false))
	e.until(p.modal, "the lists", func() bool { return !p.loading && rowIndex(p.rowsShown(), fakeslack.ListKitchen) >= 0 })
	if p.sel != "" {
		t.Fatalf("preselected %q without a default list", p.sel)
	}
	if p.banner() != "" {
		t.Errorf("banner %q with nothing picked", p.banner())
	}
	o := dialogOrigin(520, 463)
	i := rowIndex(p.rowsShown(), fakeslack.ListKitchen)
	e.click(p.modal, image.Pt(o.X+120, o.Y+70+63+i*65+32))
	if p.sel != fakeslack.ListKitchen {
		t.Fatalf("the click picked %q", p.sel)
	}
	e.until(p.modal, "the list's header", func() bool { return p.hdrs[fakeslack.ListKitchen] != nil })
	if p.banner() != "" {
		t.Errorf("banner %q for a list with a message column", p.banner())
	}
	// Add: the footer's right button (80px)
	e.click(p.modal, image.Pt(o.X+520-28-40, o.Y+70+463+1+24+18))
	if !p.modal.Dismissed() {
		t.Fatal("Add didn't close the dialog")
	}
	e.until(p.modal, "the new item", func() bool { return len(e.opened) == 1 && len(e.fs.OpenRecordCalls()) == 1 })
	calls := e.fs.AddToListCalls()
	if len(calls) != 1 || calls[0].Get("list_id") != fakeslack.ListKitchen || calls[0].Get("message_ts") != ts ||
		calls[0].Get("channel_id") != ch || calls[0].Get("reason") != "add-to-list" {
		t.Fatalf("lists.addToList %v", calls)
	}
	if !strings.HasPrefix(e.opened[0], fakeslack.ListKitchen+"/Rec") {
		t.Errorf("opened %v", e.opened)
	}
	e.until(p.modal, "the default list pref", func() bool {
		return e.h.a.PrefString(core.PrefAddToListDefault) == fakeslack.ListKitchen
	})
}

// The pref's list is picked and shown first; one without a message
// column gets Slack's note; a deleted one is dropped and the pref cleared.
func testAddToListDefault(t *testing.T) {
	e := newPickEnv(t, false)
	ctx := context.Background()
	ch := fakeslack.ListTabChan
	ts := histTS(t, e.h.a, ch)
	if err := e.h.a.SetPref(ctx, core.PrefAddToListDefault, fakeslack.ListTodos); err != nil {
		t.Fatal(err)
	}
	p := newAddToList(e.h, ch, ts, e.opts(false))
	if p.sel != fakeslack.ListTodos {
		t.Fatalf("preselected %q", p.sel)
	}
	e.until(p.modal, "the lists and the default's header", func() bool { return !p.loading && p.hdrs[fakeslack.ListTodos] != nil })
	if rows := p.rowsShown(); len(rows) == 0 || rows[0].ID != fakeslack.ListTodos {
		t.Errorf("first row %+v", rows)
	}
	if !strings.Contains(p.banner(), "doesn’t have a message field. Continuing will automatically create one.") {
		t.Errorf("banner %q", p.banner())
	}

	// "Create New List": the add_to_new_list list, the message in it, the list opens
	p.createAndAdd()
	e.until(p.modal, "the new list", func() bool { return len(e.made) == 1 })
	if !p.modal.Dismissed() {
		t.Error("the dialog stayed open")
	}
	if l, ok := e.fs.List(e.made[0]); !ok || len(l.Records) != 1 {
		t.Errorf("new list %+v %v", l, ok)
	}

	gone := "F0LISTGONE1"
	if err := e.h.a.SetPref(ctx, core.PrefAddToListDefault, gone); err != nil {
		t.Fatal(err)
	}
	p2 := newAddToList(e.h, ch, ts, e.opts(false))
	e.until(p2.modal, "the deleted list's header", func() bool { return p2.hdrs[gone] != nil })
	if p2.sel != "" || p2.def != "" {
		t.Errorf("a deleted default stayed: sel %q def %q", p2.sel, p2.def)
	}
	e.until(p2.modal, "the pref cleared", func() bool { return e.h.a.PrefString(core.PrefAddToListDefault) == "" })
}

// The tab bar's "Add a list": a list with several views asks which one
// the tab opens on; Insert asks to share it, and Share adds the tab.
func testListPickerTab(t *testing.T) {
	e := newPickEnv(t, false)
	ch := fakeslack.ListTabChan
	p := newListPicker(e.h, ch, e.opts(true))
	e.until(p.modal, "the lists", func() bool { return !p.loading && rowIndex(p.rowsShown(), fakeslack.ListKitchen) >= 0 })
	o := dialogOrigin(650, 463)
	i := rowIndex(p.rowsShown(), fakeslack.ListKitchen)
	e.click(p.modal, image.Pt(o.X+120, o.Y+70+63+i*65+32))
	e.until(p.modal, "the speed bump", func() bool { return p.bump })
	if p.bumpList != fakeslack.ListKitchen || p.bumpView != "View0ALL001" {
		t.Fatalf("speed bump for %q on %q", p.bumpList, p.bumpView)
	}
	// the View select offers the tab views, all items first
	e.click(p.modal, image.Pt(o.X+325, o.Y+618-20-36-24-18)) // the select, above the buttons
	if len(e.menus) != 1 || len(e.menus[0]) != 4 || e.menus[0][0].Label != "All items" {
		t.Fatalf("view menu %+v", e.menus)
	}
	e.menus[0][1].Do() // the board
	if p.bumpView != "View0BRD001" {
		t.Errorf("view %q after picking the board", p.bumpView)
	}
	// Insert (the sheet's right button)
	e.click(p.modal, image.Pt(o.X+650-24-40, o.Y+618-20-18))
	if !p.modal.Dismissed() || p.shared == nil {
		t.Fatalf("Insert: dismissed %v, share dialog %v", p.modal.Dismissed(), p.shared != nil)
	}
	if p.shared.access != "write" {
		t.Errorf("share access %q", p.shared.access)
	}
	sm := p.shared.modal
	for i := 0; i < 3; i++ {
		e.frame(sm)
	}
	// Share has the focus (autoFocus): Enter presses it
	e.r.Queue(key.Event{Name: key.NameReturn, State: key.Press}, key.Event{Name: key.NameReturn, State: key.Release})
	e.until(sm, "the tab", func() bool { return len(e.shown) == 1 })
	if e.shown[0] != fakeslack.ListKitchen || !sm.Dismissed() {
		t.Errorf("shown %v, share dialog dismissed %v", e.shown, sm.Dismissed())
	}
	calls := e.fs.AddTabCalls()
	if len(calls) != 1 {
		t.Fatalf("conversations.addTab %v", calls)
	}
	var data map[string]string
	_ = json.Unmarshal([]byte(calls[0].Get("data")), &data)
	if data["file_id"] != fakeslack.ListKitchen || data["access_level"] != "write" || data["lists_channel_tab_default_refine_view_id"] != "View0BRD001" {
		t.Errorf("tab data %v", data)
	}

	// a list already in the tab bar just opens its tab
	e.tabs[fakeslack.ListTodos] = true
	p2 := newListPicker(e.h, ch, e.opts(true))
	e.until(p2.modal, "the lists", func() bool { return !p2.loading })
	p2.insertTab(fakeslack.ListTodos, "")
	if len(e.shown) != 2 || e.shown[1] != fakeslack.ListTodos || len(e.fs.AddTabCalls()) != 1 {
		t.Errorf("an existing tab: shown %v, addTab calls %d", e.shown, len(e.fs.AddTabCalls()))
	}

	// Create New List: a blank list for the tab
	p2.newTabList()
	e.until(p2.modal, "the new list's tab", func() bool { return len(e.shown) == 3 })
	nc := e.fs.AddTabCalls()
	if len(nc) != 2 {
		t.Fatalf("conversations.addTab %v", nc)
	}
	var nd map[string]string
	_ = json.Unmarshal([]byte(nc[1].Get("data")), &nd)
	if nd["file_id"] != e.shown[2] || nd["access_level"] != "" || len(nd) != 1 {
		t.Errorf("new list tab data %v (shown %v)", nd, e.shown)
	}
	if _, ok := e.fs.List(e.shown[2]); !ok {
		t.Errorf("no list %s", e.shown[2])
	}
}

// Screenshots (lists-shots): the dialogs in light and dark.
func TestRenderListDialogs(t *testing.T) {
	for _, dark := range []bool{false, true} {
		e := newPickEnv(t, dark)
		s := newShooter(t, e.sz)
		ch := fakeslack.ListTabChan
		ts := histTS(t, e.h.a, ch)
		draw := func(m *popups.Modal) func(gtx layout.Context) {
			return func(gtx layout.Context) {
				e.mu.Lock()
				q := e.queue
				e.queue = nil
				e.mu.Unlock()
				for _, f := range q {
					f()
				}
				theme.Fill(gtx, image.Rectangle{Max: e.sz}, e.h.th.C.Bg)
				m.Layout(gtx)
			}
		}
		p := newAddToList(e.h, ch, ts, e.opts(false))
		settle(t, s, draw(p.modal), "the lists", func() bool { return !p.loading && len(p.results) > 0 })
		p.pick(fakeslack.ListTodos)
		settle(t, s, draw(p.modal), "the header", func() bool { return p.hdrs[fakeslack.ListTodos] != nil })
		s.shot("lists-add-to-list-"+mode(dark), draw(p.modal))

		lp := newListPicker(e.h, ch, e.opts(true))
		settle(t, s, draw(lp.modal), "the lists", func() bool { return !lp.loading && len(lp.results) > 0 })
		s.shot("lists-add-tab-"+mode(dark), draw(lp.modal))
		lp.pick(fakeslack.ListKitchen)
		settle(t, s, draw(lp.modal), "the speed bump", func() bool { return lp.bump })
		s.shot("lists-add-tab-view-"+mode(dark), draw(lp.modal))
		lp.bump = false
		lp.insertTab(fakeslack.ListKitchen, "View0ALL001")
		if lp.shared == nil {
			t.Fatal("no share dialog")
		}
		s.shot("lists-share-tab-"+mode(dark), draw(lp.shared.modal))
	}
}

// A record's menus (records.go): the grid row's right-click
// BaseRecordContextMenu and the record pane's More actions, with
// lists_in_later's Remind me about this on and off, against fakeslack.

func (e *kbEnv) rightClick(p image.Point) {
	pt := f32.Pt(float32(p.X), float32(p.Y))
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonSecondary, Position: pt},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt})
	e.frames(3)
}

func (e *kbEnv) menuLabels() string {
	e.mr.mu.Lock()
	defer e.mr.mu.Unlock()
	return moreLabels(e.mr.items)
}

func (e *kbEnv) savedRecord(rec string) map[string]any {
	return e.fs.SavedListRecord(fakeslack.ListKitchen, rec)
}

const remindSub = "In 30 mins, In 1 hour, In 3 hours, Tomorrow at 9:00 AM, Monday at 9:00 AM, Custom…"

func TestRecordContextMenu(t *testing.T) {
	e := newKB(t, "", "", false)
	e.h.a.SetExperimentGroup("lists_in_later", "on")
	e.rightClick(e.cellCenter(rec3, "Col0STATUS1"))
	want := "Open item, Add comment, Copy link to item, ─, Duplicate item, ─, Remind me about this ▸ (" + remindSub + "), ─, Archive item, Delete item"
	if got := e.menuLabels(); got != want {
		t.Fatalf("menu:\n got %s\nwant %s", got, want)
	}
	if e.menu("Delete item").Danger != true {
		t.Error("Delete item isn't a danger row")
	}

	// Open item opens the pane
	e.pick("Open item")
	e.mu.Lock()
	opened := strings.Join(e.opened, ",")
	e.mu.Unlock()
	if opened != rec3 {
		t.Errorf("opened %q", opened)
	}

	// Remind me about this ▸ In 1 hour: saved.add {item_type list_record, item_id, ts, date_due}
	e.rightClick(e.cellCenter(rec3, "Col0STATUS1"))
	before := time.Now()
	for _, s := range e.menu("Remind me about this").Sub {
		if s.Label == "In 1 hour" {
			s.Do()
		}
	}
	e.until("the saved record", func() bool { return e.savedRecord(rec3) != nil })
	w := e.fs.ListRecordSaveWrites()
	if len(w) != 1 || w[0].Get("item_type") != "list_record" || w[0].Get("item_id") != fakeslack.ListKitchen || w[0].Get("ts") != rec3 {
		t.Fatalf("saved.add %v", w)
	}
	if due := w[0].Get("date_due"); due < strconv.FormatInt(before.Add(time.Hour).Unix()-5, 10) || due > strconv.FormatInt(time.Now().Add(time.Hour).Unix()+5, 10) {
		t.Errorf("date_due %s", due)
	}
	e.until("the saved state", func() bool { _, ok := e.h.a.ListRecordSaved(fakeslack.ListKitchen, rec3); return ok })

	// now Edit reminder, with its description and Clear reminder
	e.rightClick(e.cellCenter(rec3, "Col0STATUS1"))
	it := e.menu("Edit reminder")
	if !strings.HasPrefix(it.Subtitle, "Due in ") {
		t.Errorf("description %q", it.Subtitle)
	}
	if got := moreLabels(it.Sub); got != remindSub+", ─, Clear reminder" {
		t.Errorf("Edit reminder ▸ %s", got)
	}
	for _, s := range it.Sub {
		if s.Label == "Clear reminder" {
			s.Do()
		}
	}
	// a to-do (a reminder makes one): updateSavedListRecord {dateDue: dateCreated}
	e.until("the clear", func() bool { return len(e.fs.ListRecordSaveWrites()) == 2 })
	if w := e.fs.ListRecordSaveWrites()[1]; w.Get("item_type") != "list_record" || w.Get("ts") != rec3 || !w.Has("date_due") {
		t.Errorf("clear: %v", w)
	}

	// lists_in_later off: no reminder row
	e.h.a.SetExperimentGroup("lists_in_later", "off")
	e.rightClick(e.cellCenter(rec3, "Col0STATUS1"))
	if got := e.menuLabels(); got != "Open item, Add comment, Copy link to item, ─, Duplicate item, ─, Archive item, Delete item" {
		t.Errorf("off: %s", got)
	}

	// Duplicate item: lists.records.create {duplicated_record_id}
	e.pick("Duplicate item")
	e.until("the copy", func() bool {
		for _, c := range e.fs.ListRecordCreates() {
			if c.Get("duplicated_record_id") == rec3 {
				return true
			}
		}
		return false
	})

	// Archive item: lists.records.archive {list_id, ids}, and the row goes
	e.rightClick(e.cellCenter(rec4, "Col0STATUS1"))
	e.pick("Archive item")
	e.until("the archive", func() bool { return len(e.fs.ListArchives()) == 1 })
	if a := e.fs.ListArchives()[0]; a.Get("list_id") != fakeslack.ListKitchen || a.Get("ids") != `["`+rec4+`"]` {
		t.Errorf("archive %v", a)
	}
	e.until("the archived row to go", func() bool { return !e.exists(rec4) })
}

// The record pane's More actions (the ⋮ beside Add Comment).
func TestRecordPaneMenu(t *testing.T) {
	h, _ := newEnv(t, false)
	h.a.SetExperimentGroup("lists_in_later", "on")
	mr := &menuRec{}
	act := mr.act()
	act.Copy = func(string) {}
	it := NewItem(h, fakeslack.ListKitchen, rec1, act)
	sz := image.Pt(520, 820)
	router := new(input.Router)
	frame := func() {
		ops := new(op.Ops)
		gtx := layout.Context{Ops: ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(sz), Source: router.Source()}
		it.Layout(gtx)
		router.Frame(ops)
	}
	deadline := time.Now().Add(20 * time.Second)
	for it.moreAt.Empty() {
		if time.Now().After(deadline) {
			t.Fatal("the pane never drew its actions")
		}
		frame()
		time.Sleep(10 * time.Millisecond)
	}
	frame()
	c := it.moreAt.Min.Add(it.moreAt.Size().Div(2)).Add(image.Pt(0, int(theme.HeaderH)-it.scroll)) // below the pane's bar
	pt := f32.Pt(float32(c.X), float32(c.Y))
	router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt})
	frame()
	frame()
	mr.mu.Lock()
	got := moreLabels(mr.items)
	mr.mu.Unlock()
	if want := "Copy link to item, ─, Remind me about this ▸ (" + remindSub + "), ─, Archive item, Delete item"; got != want {
		t.Errorf("pane menu:\n got %s\nwant %s", got, want)
	}
}

// lists_sub_tasks (subtasks.go) against fakeslack: subtasks made with
// lists.records.create {parent_record_id}; on, the grid's summary and new
// ThreadIndicator and the hover Open button, the board card's summary,
// the record pane's Subtasks section (Add Subtask writes a subtask and
// opens its name), a subtask's "Subtask of"; off, none of them; "Open
// subtasks" in the record menu in both groups. Light and dark shots
// (list-subtasks-grid-*, list-subtasks-thread-*, list-subtasks-pane-*,
// list-subtask-pane-*).

const (
	todoParent = "Rec0TODO002" // Order stickers
	todoPlain  = "Rec0TODO001"
)

// seedSubtasks gives the to-do list's "Order stickers" two subtasks (one
// done, one assigned with a due date) and the kitchen's first item three,
// and the kitchen item's comments root a followed, unread thread.
func seedSubtasks(t *testing.T, a *core.App) (done, open string) {
	t.Helper()
	ctx := context.Background()
	d, err := a.List(ctx, fakeslack.ListTodos)
	if err != nil {
		t.Fatal(err)
	}
	name, tc, who, due := d.Meta.Column("name"), d.Meta.Column(lists.TodoCompleted), d.Meta.Column("todo_assignee"), d.Meta.Column("todo_due_date")
	r1, err := a.CreateListRecord(ctx, fakeslack.ListTodos, "", todoParent, lists.Edit{Column: name, Text: "Pick a sticker shop"}, lists.Edit{Column: tc, Check: true})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := a.CreateListRecord(ctx, fakeslack.ListTodos, "", todoParent, lists.Edit{Column: name, Text: "Approve the proof"},
		lists.Edit{Column: who, Values: []string{"U0FAKE00001"}}, lists.Edit{Column: due, Values: []string{"2026-11-20"}})
	if err != nil {
		t.Fatal(err)
	}
	k, err := a.List(ctx, fakeslack.ListKitchen)
	if err != nil {
		t.Fatal(err)
	}
	kp := k.Meta.Primary()
	for _, n := range []string{"Draft", "Review", "Publish"} {
		if _, err := a.CreateListRecord(ctx, fakeslack.ListKitchen, "", rec1, lists.Edit{Column: kp, Text: n}); err != nil {
			t.Fatal(err)
		}
	}
	root := "1762500000.000300"
	a.S.SetLatest(core.ListCommentsChannel(fakeslack.ListKitchen), []slack.Message{{Type: "message", Subtype: "list_record_comment", TS: root, ThreadTS: root,
		ReplyCount: 2, LatestReply: "1762500200.000100", Subscribed: true, LastRead: "1762500100.000100"}}, false)
	return r1.ID, r2.ID
}

type subEnv struct {
	t      *testing.T
	h      *testHost
	fs     *fakeslack.Server
	r      *input.Router
	sz     image.Point
	mu     sync.Mutex
	opened []string
	menus  [][]MenuItem
}

func (e *subEnv) act() Actions {
	return Actions{
		OpenItem: func(_, rec string) { e.mu.Lock(); e.opened = append(e.opened, rec); e.mu.Unlock() },
		Copy:     func(string) {},
		Menu:     func(m []MenuItem) { e.mu.Lock(); e.menus = append(e.menus, m); e.mu.Unlock() },
	}
}

func (e *subEnv) frame(w func(gtx layout.Context)) {
	ops := new(op.Ops)
	gtx := layout.Context{Ops: ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(e.sz), Source: e.r.Source()}
	w(gtx)
	e.r.Frame(ops)
}

func (e *subEnv) until(what string, w func(gtx layout.Context), cond func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for %s", what)
		}
		e.frame(w)
		time.Sleep(10 * time.Millisecond)
	}
}

func (e *subEnv) click(w func(gtx layout.Context), p image.Point) {
	pt := f32.Pt(float32(p.X), float32(p.Y))
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt})
	e.frame(w)
	e.frame(w)
}

func (e *subEnv) move(w func(gtx layout.Context), p image.Point) {
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(p.X), float32(p.Y))})
	e.frame(w)
	e.frame(w)
}

func (e *subEnv) lastOpened() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.opened) == 0 {
		return ""
	}
	return e.opened[len(e.opened)-1]
}

// rowMid is a record row's middle in the grid, 80px into its first cell.
func rowMid(v *View, rec string) (image.Point, bool) {
	g := &v.grid
	for _, ln := range g.lines {
		if ln.kind == lineRow && ln.row.Rec != nil && ln.row.Rec.ID == rec {
			return image.Pt(g.x0+80, ln.y-g.scrollY+ln.h/2), true
		}
	}
	return image.Point{}, false
}

func actOf(v *View, rec string, kind int) (image.Rectangle, bool) {
	for _, a := range v.grid.acts {
		if a.rec == rec && a.kind == kind {
			return a.r, true
		}
	}
	return image.Rectangle{}, false
}

func TestSubtasksSummary(t *testing.T) {
	for _, c := range []struct {
		done, total int
		todo        bool
		text, icon  string
	}{
		{0, 2, true, "0/2", "subtask"}, {1, 2, true, "1/2", "subtask-progress"}, {2, 2, true, "2/2", "subtask-complete"},
		{1, 3, false, "3", "subtask-progress"}, {100, 120, true, "99+/99+", "subtask-progress"}, {5, 120, true, "5/99+", "subtask-progress"},
	} {
		if got := summaryText(c.done, c.total, c.todo); got != c.text {
			t.Errorf("summaryText(%d, %d, %v) = %q, want %q", c.done, c.total, c.todo, got, c.text)
		}
		if got := summaryIcon(c.done, c.total); got != c.icon {
			t.Errorf("summaryIcon(%d, %d) = %q, want %q", c.done, c.total, got, c.icon)
		}
	}
	if threadCount(9) != "9" || threadCount(10) != "9+" {
		t.Errorf("thread counts %s %s", threadCount(9), threadCount(10))
	}
}

func TestSubtasks(t *testing.T) {
	h, fs := newEnv(t, false)
	a := h.a
	a.SetExperimentGroup("lists_in_later", "off")
	done, open := seedSubtasks(t, a)
	e := &subEnv{t: t, h: h, fs: fs, r: new(input.Router), sz: image.Pt(1200, 700)}
	v := New(h, fakeslack.ListTodos, Full, e.act())
	w := func(gtx layout.Context) { v.Layout(gtx) }
	e.until("the to-do list", w, func() bool { d := v.Doc(); return d != nil && len(subtasksOf(d, todoParent)) == 2 })
	d := v.Doc()
	if got := subtasksOf(d, todoParent); got[0].ID != done || got[1].ID != open {
		t.Fatalf("subtasks in order %s, %s; want %s, %s", got[0].ID, got[1].ID, done, open)
	}
	if dn, tot := subtaskProgress(d, todoParent); dn != 1 || tot != 2 {
		t.Fatalf("progress %d/%d, want 1/2", dn, tot)
	}
	// subtasks are never rows
	e.frame(w)
	for _, ln := range v.grid.lines {
		if ln.kind == lineRow && ln.row.Rec.ParentRecordID != "" {
			t.Errorf("subtask %s is a grid row", ln.row.Rec.ID)
		}
	}
	// "Open subtasks" in the record menu, in both groups
	menu := func(rec string) string { return moreLabels(v.recordMenu(d, d.Record(rec), false)) }
	for _, g := range []string{"off", "on"} {
		a.SetExperimentGroup("lists_sub_tasks", g)
		if got := menu(todoParent); !strings.HasPrefix(got, "Open item, Open subtasks, Add comment") {
			t.Errorf("%s: the parent's menu %s", g, got)
		}
		if got := menu(todoPlain); strings.Contains(got, "Open subtasks") {
			t.Errorf("%s: an item without subtasks: %s", g, got)
		}
	}

	// off: no summary, no buttons
	a.SetExperimentGroup("lists_sub_tasks", "off")
	mid, ok := rowMid(v, todoParent)
	if !ok {
		t.Fatal("no parent row")
	}
	mid = mid.Add(v.gridAt) // the router's coordinates
	e.move(w, mid)
	if len(v.grid.acts) != 0 {
		t.Errorf("off: primary-cell buttons %v", v.grid.acts)
	}
	if v.cardSummary(d, d.Record(todoParent)) {
		t.Error("off: the board card shows the summary")
	}

	// on: the summary at rest, Open item on hover; a click on the summary
	// opens the item
	a.SetExperimentGroup("lists_sub_tasks", "on")
	e.move(w, image.Pt(5, 5))
	if _, ok := actOf(v, todoParent, actSummary); !ok {
		t.Fatal("on: no summary on the parent's row")
	}
	if _, ok := actOf(v, todoParent, actOpen); ok {
		t.Error("on: Open item shown without hover")
	}
	if _, ok := actOf(v, todoPlain, actSummary); ok {
		t.Error("on: a summary on an item without subtasks")
	}
	e.move(w, mid)
	or, ok := actOf(v, todoParent, actOpen)
	if !ok {
		t.Fatal("on: no Open item button on hover")
	}
	if right := v.grid.x0 + v.grid.cols[0].w; or.Max.X != right-10 || or.Dx() != 32 || or.Dy() != 28 {
		t.Errorf("Open item at %v (cell right %d)", or, right)
	}
	sr, _ := actOf(v, todoParent, actSummary)
	if sr.Max.X != v.grid.x0+v.grid.cols[0].w-8-34 {
		t.Errorf("summary ends at %d, want the cell's right less 42", sr.Max.X)
	}
	e.click(w, sr.Min.Add(image.Pt(10, sr.Dy()/2)).Add(v.gridAt))
	if got := e.lastOpened(); got != todoParent {
		t.Errorf("summary click opened %q", got)
	}
	if !v.cardSummary(d, d.Record(todoParent)) && v.gridTodos(d) {
		t.Error("on: the board card has no summary")
	}

	// the kitchen list (not a to-do list): the total and the unread thread
	kv := New(h, fakeslack.ListKitchen, Full, e.act())
	kw := func(gtx layout.Context) { kv.Layout(gtx) }
	e.until("the kitchen list", kw, func() bool { d := kv.Doc(); return d != nil && len(subtasksOf(d, rec1)) == 3 })
	e.frame(kw)
	ir, ok := actOf(kv, rec1, actThread)
	if !ok {
		t.Fatal("on: no thread indicator on the commented item")
	}
	if !kv.threadUnread(kv.Doc(), kv.Doc().Record(rec1)) {
		t.Error("the followed thread with a newer reply isn't unread")
	}
	kr, _ := actOf(kv, rec1, actSummary)
	if kr.Max.X != ir.Min.X-2 || ir.Max.X != kv.grid.x0+kv.grid.cols[0].w-8-20 {
		t.Errorf("summary %v, indicator %v (cell right %d)", kr, ir, kv.grid.x0+kv.grid.cols[0].w)
	}

	// the pane: the section, Add Subtask
	it := NewItem(h, fakeslack.ListTodos, todoParent, e.act())
	iw := func(gtx layout.Context) { it.Layout(gtx) }
	e.sz = image.Pt(480, 900)
	e.until("the item", iw, func() bool { return it.doc != nil && it.doc.Record(todoParent) != nil })
	e.frame(iw)
	count := func(act string) (n int, r image.Rectangle) {
		for _, h := range it.hits {
			if h.act == act {
				n++
				r = h.r
			}
		}
		return n, r
	}
	if n, _ := count("subtask-row"); n != 2 {
		t.Errorf("pane rows %d, want 2", n)
	}
	n, add := count("subtask-add")
	if n != 1 {
		t.Fatal("no Add Subtask")
	}
	before := len(fs.ListRecordCreates())
	e.click(iw, add.Min.Add(image.Pt(4, 4)).Sub(image.Pt(0, it.scroll)).Add(image.Pt(0, 49)))
	e.until("the new subtask", iw, func() bool { return len(fs.ListRecordCreates()) > before })
	cr := fs.ListRecordCreates()[len(fs.ListRecordCreates())-1]
	if cr.Get("parent_record_id") != todoParent || cr.Get("list_id") != fakeslack.ListTodos {
		t.Errorf("records.create %v", cr)
	}
	e.until("the new subtask's name editor", iw, func() bool {
		it.mu.Lock()
		d := it.doc
		it.mu.Unlock()
		subs := subtasksOf(d, todoParent)
		return len(subs) == 3 && it.edit.active && it.edit.rec == subs[2].ID
	})
	// the subtask's menu
	sm := moreLabels(it.subtaskMenu(it.doc, it.doc.Record(open)))
	if sm != "Open subtask, Add comment, Copy link to subtask, ─, Delete subtask" {
		t.Errorf("subtask menu %s", sm)
	}
	// off: no section
	a.SetExperimentGroup("lists_sub_tasks", "off")
	e.frame(iw)
	if n, _ := count("subtask-row"); n != 0 {
		t.Errorf("off: %d subtask rows in the pane", n)
	}
	a.SetExperimentGroup("lists_sub_tasks", "on")

	// a subtask's pane: Subtask of, the link opens the parent
	sp := NewItem(h, fakeslack.ListTodos, done, e.act())
	sw := func(gtx layout.Context) { sp.Layout(gtx) }
	e.until("the subtask", sw, func() bool { return sp.doc != nil && sp.doc.Record(done) != nil })
	e.frame(sw)
	var pr image.Rectangle
	for _, h := range sp.hits {
		if h.act == "subtask-parent" {
			pr = h.r
		}
	}
	if pr.Empty() {
		t.Fatal("no Subtask of link")
	}
	e.click(sw, pr.Min.Add(image.Pt(4, 4)).Add(image.Pt(0, 49)))
	if got := e.lastOpened(); got != todoParent {
		t.Errorf("Subtask of opened %q", got)
	}
}

func TestSubtasksShots(t *testing.T) {
	for _, dark := range []bool{false, true} {
		md := mode(dark)
		h, _ := newEnv(t, dark)
		h.a.SetExperimentGroup("lists_sub_tasks", "on")
		h.a.SetExperimentGroup("lists_in_later", "off")
		done, _ := seedSubtasks(t, h.a)
		act := Actions{Copy: func(string) {}, Menu: func([]MenuItem) {}}
		v := New(h, fakeslack.ListTodos, Full, act)
		s := newShooter(t, image.Pt(900, 260))
		w := func(gtx layout.Context) { v.Layout(gtx) }
		settle(t, s, w, "the to-do list", func() bool { d := v.Doc(); return d != nil && len(subtasksOf(d, todoParent)) == 2 })
		s.frame(w)
		if p, ok := rowMid(v, todoParent); ok {
			v.grid.hover, v.grid.hoverX, v.grid.hoverY = v.lineAt(p.Y), p.X, p.Y
		}
		s.shot("list-subtasks-grid-"+md, w)

		kv := New(h, fakeslack.ListKitchen, Full, act)
		kw := func(gtx layout.Context) { kv.Layout(gtx) }
		settle(t, s, kw, "the kitchen list", func() bool { d := kv.Doc(); return d != nil && len(subtasksOf(d, rec1)) == 3 })
		s.shot("list-subtasks-thread-"+md, kw)

		ps := newShooter(t, image.Pt(480, 760))
		it := NewItem(h, fakeslack.ListTodos, todoParent, act)
		iw := func(gtx layout.Context) { it.Layout(gtx) }
		settle(t, ps, iw, "the item", func() bool { return it.doc != nil && it.doc.Record(todoParent) != nil })
		ps.frame(iw)
		for _, hh := range it.hits { // hover the second subtask: its handle and Open subtask
			if hh.act == "subtask-row" && hh.rec != done {
				it.hover = hh.r.Min.Add(image.Pt(60, 20)).Sub(image.Pt(0, it.scroll))
			}
		}
		ps.shot("list-subtasks-pane-"+md, iw)

		sp := NewItem(h, fakeslack.ListTodos, done, act)
		sw := func(gtx layout.Context) { sp.Layout(gtx) }
		settle(t, ps, sw, "the subtask", func() bool { return sp.doc != nil && sp.doc.Record(done) != nil })
		ps.shot("list-subtask-pane-"+md, sw)
	}
}

// The threads-ship test's reads of what the fix added
// (threads_ship_test.go calls only these, so an evidence run on the code
// before can swap them).

// itemCommentsLabel is the comment button's text.
func itemCommentsLabel(it *Item) string {
	it.mu.Lock()
	root, comments := it.croot, it.comments
	it.mu.Unlock()
	l, _ := commentsLabel(root, comments)
	return l
}

// itemComposerShown reports whether the pane draws its composer (Slack's
// input row: the comments reach the thread's end).
func itemComposerShown(it *Item) bool {
	it.mu.Lock()
	defer it.mu.Unlock()
	return !it.commentsShort()
}

// TestItemCommentsPageLikeSlack (threads-ship findings 1 and 9): an item's
// comments are its thread, read a page at a time from the root as the List
// record thread view's Comments tab reads it (ThreadsFlexpane:
// client-list-record-thread f2Yt hands the record's thread to boot-shared
// l6n6): with 40 comments the first read is the root and 28 of them, and
// scrolled to their end the pane reads the rest; the comment button says
// the thread's 40 from the start (the root's reply_count, as
// BaseListRecordDetailAddCommentButton reads it); the composer, Slack's
// input row, shows once the comments reach the thread's end, and a
// comment posted there shows. The code before drew the one page core's
// Replies read, said "28 Comments", and a comment posted went into a
// slice of its own and never showed. Synthetic data only.
func TestItemCommentsPageLikeSlack(t *testing.T) {
	h, fs := newEnv(t, false)
	const rec = "Rec0ITEM004" // "Ship the beta": no comments in the fixture
	us := fs.UserIDs()
	cs := fs.AddListRecordComments(fakeslack.ListKitchen, rec, 40, us[1], us[2])
	if len(cs) != 40 {
		t.Fatalf("the fake added %d comments", len(cs))
	}
	it := NewItem(h, fakeslack.ListKitchen, rec, Actions{Close: func() {}})
	s := newShooter(t, image.Pt(480, 900))
	draw := func(gtx layout.Context) { it.Layout(gtx) }
	comments := func() []core.Message {
		it.mu.Lock()
		defer it.mu.Unlock()
		return append([]core.Message(nil), it.comments...)
	}
	has := func(ts string) bool {
		for _, m := range comments() {
			if m.TS == ts {
				return true
			}
		}
		return false
	}
	settle(t, s, draw, "the item's first comments", func() bool { return has(cs[0]) })
	if l := itemCommentsLabel(it); l != "40 Comments" {
		t.Errorf("with the first page in, the comment button says %q, want the thread's \"40 Comments\"", l)
	}
	// scrolled to the comments' end: the pages after the first come in
	toEnd := func(gtx layout.Context) {
		it.scroll = it.maxScroll
		it.Layout(gtx)
	}
	settle(t, s, toEnd, "all 40 comments", func() bool {
		for _, ts := range cs {
			if !has(ts) {
				return false
			}
		}
		return true
	})
	settle(t, s, toEnd, "the composer at the thread's end", func() bool { return itemComposerShown(it) })
	const text = "synthetic: comment 41"
	it.composer.SetText(text)
	it.send()
	settle(t, s, toEnd, "the comment posted", func() bool {
		for _, m := range comments() {
			if m.Text == text {
				return true
			}
		}
		return false
	})
}
