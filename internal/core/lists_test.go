package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/lists"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
)

// Editing round trip: cells, a new item, a comment and the realtime echo.
func TestListEditRoundTrip(t *testing.T) {
	a, fs := canvasApp(t)
	ctx := context.Background()
	evs, stop := a.Subscribe()
	defer stop()
	rawSeen := diagRawTap(t, a) // diag_flakes_test.go
	a.SetRealtime(true)
	waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "connection" && ev.Connected })
	d, err := a.List(ctx, fakeslack.ListKitchen)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.OpenList(ctx, fakeslack.ListKitchen); err != nil {
		t.Fatal(err)
	}
	defer a.CloseList(fakeslack.ListKitchen)
	col := func(key string) *lists.Column { return d.Meta.Column(key) }
	n := 6.0
	edits := []lists.Edit{
		{RowID: "Rec0ITEM003", Column: col("name"), Text: "Record the demo video (v2)"},
		{RowID: "Rec0ITEM003", Column: col("Col0STATUS1"), Values: []string{"OptDONE0001"}},
		{RowID: "Rec0ITEM003", Column: col("Col0DONE001"), Check: true},
		{RowID: "Rec0ITEM003", Column: col("Col0OWNER01"), Values: []string{"U0FAKE00002"}},
		{RowID: "Rec0ITEM003", Column: col("Col0EST0001"), Number: &n},
		{RowID: "Rec0ITEM003", Column: col("Col0LINK001"), Link: &lists.LinkValue{OriginalURL: "https://example.com/demo", DisplayName: "Demo"}},
	}
	if err := a.UpdateListCells(ctx, fakeslack.ListKitchen, edits...); err != nil {
		t.Fatal(err)
	}
	ups := fs.ListCellUpdates()
	if len(ups) != 1 {
		t.Fatalf("cells.update calls = %d", len(ups))
	}
	var cells []map[string]any
	if err := json.Unmarshal([]byte(ups[0].Get("cells")), &cells); err != nil || len(cells) != len(edits) {
		t.Fatalf("cells %v (%v)", ups[0].Get("cells"), err)
	}
	if cells[0]["row_id"] != "Rec0ITEM003" || cells[0]["column_id"] != "Col00000001" || cells[0]["rich_text"] == nil {
		t.Errorf("text cell %v", cells[0])
	}
	if l, _ := cells[5]["link"].([]any); len(l) != 1 || l[0].(map[string]any)["original_url"] != "https://example.com/demo" {
		t.Errorf("link cell %v", cells[5])
	}
	fl, _ := fs.List(fakeslack.ListKitchen)
	var stored *lists.Record
	for i := range fl.Records {
		if fl.Records[i].ID == "Rec0ITEM003" {
			stored = &fl.Records[i]
		}
	}
	if stored == nil || stored.Field("name").PlainText() != "Record the demo video (v2)" || stored.Field("Col0STATUS1").Select[0] != "OptDONE0001" ||
		!*stored.Field("Col0DONE001").Checkbox || stored.Field("Col0EST0001").Number[0] != 6 || stored.Field("Col0OWNER01").User[0] != "U0FAKE00002" {
		t.Errorf("server state %+v", stored)
	}
	// the local copy shows it at once
	if c := a.CachedList(fakeslack.ListKitchen).Record("Rec0ITEM003"); c.Field("name").PlainText() != "Record the demo video (v2)" {
		t.Errorf("cached name %q", c.Field("name").PlainText())
	}

	// the fidelity guard: formatted text and computed fields are refused, nothing sent
	if err := a.UpdateListCells(ctx, fakeslack.ListKitchen, lists.Edit{RowID: "Rec0ITEM002", Column: col("name"), Text: "x"}); err == nil {
		t.Error("formatted text cell was writable")
	}
	if err := a.UpdateListCells(ctx, fakeslack.ListKitchen, lists.Edit{RowID: "Rec0ITEM002", Column: col("Col0CRBY001"), Values: []string{"U1"}}); err == nil {
		t.Error("created_by was writable")
	}
	if err := a.UpdateListCells(ctx, fakeslack.ListKitchen, lists.Edit{RowID: "Rec0ITEM002", Column: col("Col0FILE001")}); err == nil {
		t.Error("attachment was writable")
	}
	if len(fs.ListCellUpdates()) != 1 {
		t.Error("a refused edit reached the server")
	}

	// a new item
	rec, err := a.CreateListRecord(ctx, fakeslack.ListKitchen, "", "", lists.Edit{Column: col("name"), Text: "Plan the party"})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Field("name").PlainText() != "Plan the party" {
		t.Errorf("created %+v", rec)
	}
	cr := fs.ListRecordCreates()
	if len(cr) != 1 || !strings.Contains(cr[0].Get("initial_fields"), `"column_id":"Col00000001"`) || cr[0].Get("updated_timestamp") == "" {
		t.Errorf("create call %v", cr)
	}

	// a comment on an item without a thread yet: the root is looked up first
	if _, err := a.CommentOnListRecord(ctx, fakeslack.ListKitchen, "Rec0ITEM004", "Looks good"); err != nil {
		t.Fatal(err)
	}
	ch, ts, err := a.ListRecordThread(ctx, fakeslack.ListKitchen, "Rec0ITEM004")
	if err != nil || ch != "C0LIST00001" {
		t.Fatalf("thread %s %s %v", ch, ts, err)
	}
	if cm := fs.ListComments(fakeslack.ListKitchen, ts); len(cm) != 2 || cm[1].Text != "Looks good" {
		t.Errorf("comments %+v", cm)
	}

	// someone else edits: the echo lands in the cached list
	fs.EditListAsOther(fakeslack.ListKitchen, "Rec0ITEM005", lists.Field{Key: "Col0STATUS1", ColumnID: "Col0STATUS1", Select: []string{"OptBLOK0001"}})
	deadline := time.After(10 * time.Second)
	for {
		if r := a.CachedList(fakeslack.ListKitchen).Record("Rec0ITEM005"); r != nil && len(r.Field("Col0STATUS1").Select) == 1 && r.Field("Col0STATUS1").Select[0] == "OptBLOK0001" {
			break
		}
		select {
		case <-evs:
		case <-deadline:
			diagListFlake(t, a, fs, rawSeen)
			t.Fatal("list_cells_updated never applied")
		}
	}
	id := fs.AddListRecordAsOther(fakeslack.ListKitchen, "Someone else's item")
	deadline = time.After(10 * time.Second)
	for a.CachedList(fakeslack.ListKitchen).Record(id) == nil {
		select {
		case <-evs:
		case <-deadline:
			t.Fatal("list_record_created never applied")
		}
	}
	if err := a.DeleteListRecord(ctx, fakeslack.ListKitchen, id); err != nil {
		t.Fatal(err)
	}
	if a.CachedList(fakeslack.ListKitchen).Record(id) != nil {
		t.Error("deleted record still cached")
	}
}

// Create menu: a blank list and one from a template.
func TestListCreate(t *testing.T) {
	a, _ := canvasApp(t)
	ctx := context.Background()
	tpls, err := a.ListTemplates(ctx)
	if err != nil || len(tpls) < 2 || !tpls[0].Starter {
		t.Fatalf("templates %+v %v", tpls, err)
	}
	id, err := a.CreateList(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	d, err := a.List(ctx, id)
	if err != nil || d.Info.Title != "Untitled list" || d.Meta.Primary() == nil {
		t.Fatalf("new list %+v %v", d, err)
	}
	id2, err := a.CreateList(ctx, "Chores", tpls[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if d2, err := a.List(ctx, id2); err != nil || !d2.Meta.TodoMode {
		t.Fatalf("template list %+v %v", d2, err)
	}
}

// Adding to lists (lists_add.go) against internal/fakeslack: synthetic
// data only.

// firstMessage is the newest message of ch's fake history.
func firstMessage(t *testing.T, a *App, ch string) string {
	t.Helper()
	var r struct {
		Messages []struct {
			TS string `json:"ts"`
		} `json:"messages"`
	}
	if err := a.C.Call(context.Background(), "conversations.history", url.Values{"channel": {ch}, "limit": {"1"}}, &r); err != nil || len(r.Messages) == 0 {
		t.Fatalf("history of %s: %v %+v", ch, err, r)
	}
	return r.Messages[0].TS
}

// Saved list records against Slack's CDN build fa938a086569: Jf4A
// addReminderToRecord's three branches with mheF's saved.add / saved.update
// / saved.delete args, ListRecordRemindMenu's onClear, the list records
// in saved.list and in saved_* events, and lH2I's file channels.
// Synthetic only.

// lH2I: a file channel reads as its file only under
// search_file_channel_messages and only once the file is known.
func TestFileChannelFile(t *testing.T) {
	a, _ := testApp(t)
	a.S.PutConv(slack.Conversation{ID: "C0CANV1", Name: "plan", IsChannel: true, IsPrivate: true, IsFile: true})
	a.S.PutConv(slack.Conversation{ID: "C0LIST1", Name: "tracker", IsChannel: true, IsPrivate: true, IsFile: true})
	a.S.PutConv(slack.Conversation{ID: "C0PLAIN", Name: "general", IsChannel: true})
	a.SetExperimentGroup(ExpSearchFileChannelMessages, "on")
	if _, _, ok := a.FileChannelFile("C0CANV1"); ok {
		t.Error("a file channel whose file isn't loaded read as a file")
	}
	a.S.PutCanvasRef("F0CANV1", richtext.CanvasRef{Title: "Plan", Status: "normal", Kind: "canvas"})
	a.S.PutCanvasRef("F0LIST1", richtext.CanvasRef{Title: "Tracker", Status: "normal", Kind: "list"})
	a.S.PutCanvasRef("F0PLAIN", richtext.CanvasRef{Title: "x", Status: "normal", Kind: "canvas"})
	if k, id, ok := a.FileChannelFile("C0CANV1"); !ok || k != "canvas" || id != "F0CANV1" {
		t.Errorf("canvas channel: %q %q %v", k, id, ok)
	}
	if k, id, ok := a.FileChannelFile("C0LIST1"); !ok || k != "list" || id != "F0LIST1" {
		t.Errorf("list channel: %q %q %v", k, id, ok)
	}
	if _, _, ok := a.FileChannelFile("C0PLAIN"); ok {
		t.Error("a plain channel read as a file")
	}
	if fc, ok := a.S.FileChannel("C0LIST1"); !ok || fc.Kind != "list" {
		t.Errorf("store hook: %+v %v", fc, ok)
	}
	a.SetExperimentGroup(ExpSearchFileChannelMessages, "off")
	if _, _, ok := a.FileChannelFile("C0CANV1"); ok {
		t.Error("off: a file channel read as its file")
	}
}

func TestLists(t *testing.T) {
	// The fixture list loads with every column type, its views and items.
	t.Run("ListLoad", func(t *testing.T) {
		a, _ := canvasApp(t)
		ctx := context.Background()
		d, err := a.List(ctx, fakeslack.ListKitchen)
		if err != nil {
			t.Fatal(err)
		}
		if d.Info.Title != "Launch tracker" || !d.Info.Editable || len(d.Info.Description) == 0 {
			t.Errorf("info %+v", d.Info)
		}
		types := map[string]bool{}
		for _, c := range d.Meta.Schema {
			types[c.Type] = true
		}
		for _, want := range []string{lists.Text, lists.Select, lists.User, lists.Date, lists.Checkbox, lists.Number, lists.Rating,
			lists.Vote, lists.Link, lists.Email, lists.Phone, lists.Channel, lists.Attachment, lists.Canvas, lists.Message,
			lists.CreatedBy, lists.CreatedTime, lists.LastEditedBy, lists.LastEditedTime} {
			if !types[want] {
				t.Errorf("column type %s missing", want)
			}
		}
		if len(d.Records) != 6 {
			t.Fatalf("records = %d", len(d.Records))
		}
		if tabs := d.Meta.TabViews(); len(tabs) != 4 || tabs[1].Type != lists.ViewBoard || tabs[1].GroupBy() != "Col0STATUS1" {
			t.Errorf("tabs %+v", tabs)
		}
		if v := d.Meta.DefaultTab(); v == nil || v.ID != "View0ALL001" {
			t.Errorf("default view %+v", v)
		}
		r := d.Record("Rec0ITEM001")
		if r == nil || r.Field("Col0LINK001") == nil || r.Field("Col0LINK001").Link[0].DisplayName != "Launch brief" {
			t.Fatalf("link cell: %+v", r)
		}
		// the "My open items" view: owner is me, status isn't done, by due date
		m := d.Meta.View("View0MINE01")
		rows := lists.Rows(&d.Meta, d.Records)
		lists.DefaultOrder(rows, m.ID)
		got := lists.Apply(&d.Meta, m, rows, "", lists.Env{Self: fakeslack.SelfID})
		var ids []string
		for _, r := range got {
			ids = append(ids, r.Rec.ID)
		}
		if strings.Join(ids, ",") != "Rec0ITEM001,Rec0ITEM003" {
			t.Errorf("My open items = %v", ids)
		}
	})

	// lists_file_backed_templates: fetchTemplates (o9il) takes the file-backed
	// templates, the sales tracker in the contact tracker's place; without it
	// the plain ones.
	t.Run("ListTemplatesFileBacked", func(t *testing.T) {
		a, _ := canvasApp(t)
		ctx := context.Background()
		ids := func() string {
			tpls, err := a.ListTemplates(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var s []string
			for _, tp := range tpls {
				if tp.Starter {
					s = append(s, "*"+tp.ID)
				} else {
					s = append(s, tp.ID)
				}
			}
			return strings.Join(s, ",")
		}
		if a.Experiment("lists_file_backed_templates") != "on" {
			t.Fatal("lists_file_backed_templates isn't on for the account")
		}
		if got := ids(); got != "*F08C8VB1DN3,F07QP7D3TC5,F07QS06GTNX,F07QRV73FNF,sales_tracker" {
			t.Errorf("file-backed: %s", got)
		}
		a.SetExperimentGroup("lists_file_backed_templates", "off")
		if got := ids(); got != "*Ttodo,F07QP7D3TC5,F07QS06GTNX,F07QRV73FNF,sales_tracker" {
			t.Errorf("plain: %s", got)
		}
	})

	// "Add to list…": lists.addToList with Slack's arguments; the item holds
	// the message, and a list without a message column gets one.
	t.Run("AddToList", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		ch := fakeslack.ListTabChan
		ts := firstMessage(t, a, ch)

		rs, pages, err := a.SearchLists(ctx, "", 1)
		if err != nil || pages != 1 {
			t.Fatalf("SearchLists: %v pages=%d", err, pages)
		}
		seen := map[string]bool{}
		for _, r := range rs {
			seen[r.ID] = true
			if !r.IsList {
				t.Errorf("%s isn't a list", r.ID)
			}
		}
		if !seen[fakeslack.ListKitchen] || !seen[fakeslack.ListTodos] {
			t.Fatalf("explorer rows %v", seen)
		}

		rec, err := a.AddToList(ctx, fakeslack.ListKitchen, ch, ts)
		if err != nil {
			t.Fatal(err)
		}
		calls := fs.AddToListCalls()
		if len(calls) != 1 {
			t.Fatalf("lists.addToList calls %d", len(calls))
		}
		if f := calls[0]; f.Get("list_id") != fakeslack.ListKitchen || f.Get("channel_id") != ch || f.Get("message_ts") != ts || f.Get("reason") != "add-to-list" {
			t.Errorf("lists.addToList form %v", f)
		}
		fl, ok := fs.List(fakeslack.ListKitchen)
		if !ok {
			t.Fatal("no kitchen list")
		}
		var got *lists.Record
		for i := range fl.Records {
			if fl.Records[i].ID == rec.ID {
				got = &fl.Records[i]
			}
		}
		if got == nil {
			t.Fatalf("record %s not in the list", rec.ID)
		}
		var msg *lists.Field
		for i := range got.Fields {
			if len(got.Fields[i].Message) > 0 {
				msg = &got.Fields[i]
			}
		}
		if msg == nil || msg.Message[0].TS != ts || msg.Message[0].ChannelID != ch {
			t.Errorf("message cell %+v", msg)
		}

		// the to-do list has no message column: Slack adds one
		before, _ := fs.List(fakeslack.ListTodos)
		for _, c := range before.Meta.Schema {
			if c.Type == lists.Message {
				t.Fatal("the to-do fixture already has a message column")
			}
		}
		if _, err := a.AddToList(ctx, fakeslack.ListTodos, ch, ts); err != nil {
			t.Fatal(err)
		}
		after, _ := fs.List(fakeslack.ListTodos)
		hasMsg := false
		for _, c := range after.Meta.Schema {
			hasMsg = hasMsg || c.Type == lists.Message
		}
		if !hasMsg {
			t.Error("no message column after lists.addToList")
		}

		// a message that isn't there
		if _, err := a.AddToList(ctx, fakeslack.ListKitchen, ch, "1.000001"); err == nil {
			t.Error("lists.addToList of a missing message succeeded")
		}

		// openRecord's lists.records.open
		if err := a.OpenListRecord(ctx, fakeslack.ListKitchen, rec.ID); err != nil {
			t.Fatal(err)
		}
		if oc := fs.OpenRecordCalls(); len(oc) != 1 || oc[0].Get("id") != rec.ID || oc[0].Get("reason") != "open-record" {
			t.Errorf("lists.records.open %v", oc)
		}

		// "Create New List": the add_to_new_list template has a message column
		id, err := a.CreateListWith(ctx, CreateListOpts{TemplateID: "add_to_new_list", Reason: "create-list-from-add-to-new-list"})
		if err != nil {
			t.Fatal(err)
		}
		_, meta, err := a.ListHeader(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		hasMsg = false
		for _, c := range meta.Schema {
			hasMsg = hasMsg || c.Type == lists.Message
		}
		if !hasMsg {
			t.Errorf("add_to_new_list schema %+v", meta.Schema)
		}
		if _, _, err := a.ListHeader(ctx, "F0NOSUCHLIST"); err == nil {
			t.Error("ListHeader of a missing list succeeded")
		}
	})

	// The channel tab bar's + > List: conversations.addTab with the list,
	// its default view and the access the channel gets.
	t.Run("AddListTab", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		ch := fakeslack.ListTabChan
		info, _, err := a.ListHeader(ctx, fakeslack.ListKitchen)
		if err != nil {
			t.Fatal(err)
		}
		if ListSharedWith(info, ch) {
			t.Fatal("the kitchen list starts shared with the tab channel")
		}
		if err := a.AddListTab(ctx, ch, fakeslack.ListKitchen, "View0ALL001", "write", ""); err != nil {
			t.Fatal(err)
		}
		calls := fs.AddTabCalls()
		if len(calls) != 1 {
			t.Fatalf("conversations.addTab calls %d", len(calls))
		}
		f := calls[0]
		var data map[string]string
		if err := json.Unmarshal([]byte(f.Get("data")), &data); err != nil {
			t.Fatal(err)
		}
		if f.Get("channel_id") != ch || f.Get("type") != "list" || f.Get("reason") != "add-channel-tab" ||
			data["file_id"] != fakeslack.ListKitchen || data["access_level"] != "write" ||
			data["lists_channel_tab_default_refine_view_id"] != "View0ALL001" {
			t.Errorf("conversations.addTab form %v data %v", f, data)
		}
		tabs, err := a.Tabs(ctx, ch)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, tb := range tabs {
			found = found || (tb.Type == "list" && tb.FileID == fakeslack.ListKitchen)
		}
		if !found {
			t.Errorf("tabs after addTab %+v", tabs)
		}
		if info, _, _ = a.ListHeader(ctx, fakeslack.ListKitchen); !ListSharedWith(info, ch) {
			t.Error("the tab didn't share the list with the channel")
		}

		// a new list for the tab, then a full tab bar
		id, err := a.CreateListWith(ctx, CreateListOpts{TemplateID: "blank", Reason: "create-list-from-channel-tabs"})
		if err != nil {
			t.Fatal(err)
		}
		fs.SetTabsFull(ch, true)
		if err := a.AddListTab(ctx, ch, id, "", "", ""); !errors.Is(err, ErrTooManyTabs) {
			t.Errorf("full tab bar: %v", err)
		}
	})
}

func TestListRecordLists(t *testing.T) {
	t.Run("ListRecordReminderCalls", func(t *testing.T) {
		a, f := testApp(t)
		ctx := context.Background()
		f.reply["saved.add"] = `{"ok":true}`
		f.reply["saved.update"] = `{"ok":true}`
		f.reply["saved.delete"] = `{"ok":true}`
		a.SetExperimentGroup("later_todos", "on")

		// not saved: addSavedListRecord {item_type list_record, item_id list, ts record, date_due}, no todo_state (Qq with a reminder)
		if err := a.RemindListRecord(ctx, "F1", "Rec1", 5000); err != nil {
			t.Fatal(err)
		}
		p := f.last("saved.add")
		if p.Get("item_type") != "list_record" || p.Get("item_id") != "F1" || p.Get("ts") != "Rec1" || p.Get("date_due") != "5000" || p.Has("todo_state") {
			t.Fatalf("add: %v", p)
		}
		m, ok := a.ListRecordSaved("F1", "Rec1")
		if !ok || m.DateDue != 5000 || m.TodoState != "to_do" {
			t.Errorf("after add: %+v %v", m, ok)
		}

		// saved and a time: updateSavedListRecord {date_due}; a completed one is marked uncompleted
		a.patchSavedMeta(listRecordSavedKey("F1"), "Rec1", func(m *SavedMeta) { m.DateCompleted = 4000 })
		if err := a.RemindListRecord(ctx, "F1", "Rec1", 7000); err != nil {
			t.Fatal(err)
		}
		p = f.last("saved.update")
		if p.Get("item_type") != "list_record" || p.Get("item_id") != "F1" || p.Get("ts") != "Rec1" || p.Get("date_due") != "7000" || p.Get("mark") != "uncompleted" {
			t.Fatalf("update: %v", p)
		}
		if m, _ := a.ListRecordSaved("F1", "Rec1"); m.DateDue != 7000 || m.DateCompleted != 0 {
			t.Errorf("after update: %+v", m)
		}

		// Clear reminder on a to-do: updateSavedListRecord {dateDue: dateCreated}
		m, _ = a.ListRecordSaved("F1", "Rec1")
		if err := a.ClearListRecordReminder(ctx, "F1", "Rec1"); err != nil {
			t.Fatal(err)
		}
		if p = f.last("saved.update"); p.Get("date_due") == "" || p.Get("date_due") != itoa64(m.DateCreated) || p.Has("mark") {
			t.Fatalf("clear a to-do: %v (created %d)", p, m.DateCreated)
		}

		// saved and no time: removeSavedListRecord
		if err := a.RemindListRecord(ctx, "F1", "Rec1", 0); err != nil {
			t.Fatal(err)
		}
		p = f.last("saved.delete")
		if p.Get("item_type") != "list_record" || p.Get("item_id") != "F1" || p.Get("ts") != "Rec1" {
			t.Fatalf("delete: %v", p)
		}
		if _, ok := a.ListRecordSaved("F1", "Rec1"); ok {
			t.Error("still saved after saved.delete")
		}

		// a saved (not to-do) record's Clear leaves Later
		a.setSavedMeta(listRecordSavedKey("F1"), "Rec2", SavedMeta{TodoState: "saved", DateCreated: 10, DateDue: 900})
		if err := a.ClearListRecordReminder(ctx, "F1", "Rec2"); err != nil || f.last("saved.delete").Get("ts") != "Rec2" {
			t.Fatalf("clear a bookmark: %v %v", err, f.last("saved.delete"))
		}
	})

	t.Run("ListRecordsSavedFromListAndEvents", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["saved.list"] = `{"ok":true,"saved_items":[` +
			`{"item_id":"F1","item_type":"list_record","ts":"Rec1","todo_state":"to_do","date_created":100,"date_due":5000},` +
			`{"item_id":"F1","item_type":"list_record","ts":"Rec2","todo_state":"saved","date_created":200}]}`
		if err := a.loadSaved(context.Background()); err != nil {
			t.Fatal(err)
		}
		if m, ok := a.ListRecordSaved("F1", "Rec1"); !ok || m != (SavedMeta{TodoState: "to_do", DateCreated: 100, DateDue: 5000}) {
			t.Errorf("to-do record: %+v %v", m, ok)
		}
		if _, ok := a.ListRecordSaved("F1", "Rec2"); !ok {
			t.Error("saved record missing")
		}
		a.handleNow(t, rtm("saved_deleted", map[string]any{"saved": map[string]any{"item_id": "F1", "item_type": "list_record", "ts": "Rec2"}}))
		if _, ok := a.ListRecordSaved("F1", "Rec2"); ok {
			t.Error("saved_deleted left the record saved")
		}
		a.handleNow(t, rtm("saved_added", map[string]any{"saved": map[string]any{"item_id": "F2", "item_type": "list_record", "ts": "Rec9",
			"todo_state": "to_do", "date_created": 300, "date_due": 400}}))
		if m, ok := a.ListRecordSaved("F2", "Rec9"); !ok || m.DateDue != 400 {
			t.Errorf("saved_added: %+v %v", m, ok)
		}
	})

	t.Run("ListRecordArchiveAndDuplicateArgs", func(t *testing.T) {
		a, f := testApp(t)
		ctx := context.Background()
		f.reply["lists.records.archive"] = `{"ok":true}`
		f.reply["lists.records.create"] = `{"ok":true,"record":{"id":"Rec3","list_id":"F1","fields":[]}}`
		if err := a.ArchiveListRecords(ctx, "F1", "Rec1"); err != nil {
			t.Fatal(err)
		}
		if p := f.last("lists.records.archive"); p.Get("list_id") != "F1" || p.Get("ids") != `["Rec1"]` {
			t.Errorf("archive: %v", p)
		}
		if _, err := a.DuplicateListRecord(ctx, "F1", "Rec1", ""); err != nil {
			t.Fatal(err)
		}
		if p := f.last("lists.records.create"); p.Get("list_id") != "F1" || p.Get("duplicated_record_id") != "Rec1" || p.Get("updated_timestamp") == "" {
			t.Errorf("duplicate: %v", p)
		}
		if got := ListRecordLink("https://x.slack.com/lists/T1/F1", "Rec1"); got != "https://x.slack.com/lists/T1/F1?record_id=Rec1" {
			t.Errorf("link %q", got)
		}
	})
}
