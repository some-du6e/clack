package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/workobject"
)

// Synthetic fixtures only (scraping policy).

func nextView(t *testing.T, ch <-chan ViewEvent, kind string) ViewEvent {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Kind == kind {
				return ev
			}
		case <-deadline:
			t.Fatalf("no %q view event", kind)
		}
	}
}

func noView(t *testing.T, ch <-chan ViewEvent) {
	t.Helper()
	select {
	case ev := <-ch:
		t.Fatalf("unexpected view event %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestViewEvents(t *testing.T) {
	a, f := testApp(t)
	f.reply["blocks.actions"] = `{"ok":true}`
	ix := a.Interactive()
	ch, stop := ix.Subscribe()
	defer stop()
	tok, err := ix.BlockActionSend(context.Background(), BlockAction{ServiceID: "B1", Container: ActionContainer{Type: "message"},
		Action: json.RawMessage(`{"type":"button"}`)})
	if err != nil {
		t.Fatal(err)
	}
	// someone else's click (another client of the same account): ignored
	ix.handle(rtm("view_opened", map[string]any{"view_id": "VX", "client_token": "web-1", "timeout_range": 10000,
		"view": map[string]any{"id": "VX", "type": "modal"}}))
	noView(t, ch)
	// ours, nested view
	ix.handle(rtm("view_opened", map[string]any{"view_id": "V1", "view_type": "modal", "client_token": tok, "timeout_range": 10000,
		"view": map[string]any{"id": "V1", "type": "modal", "root_view_id": "V1", "private_metadata": "pm", "callback_id": "cb",
			"title": map[string]any{"type": "plain_text", "text": "T"}, "blocks": []any{}}}))
	ev := nextView(t, ch, "opened")
	if ev.View.ID != "V1" || ev.View.PrivateMetadata != "pm" || ev.View.CallbackID != "cb" || ev.ClientToken != tok {
		t.Errorf("opened: %+v", ev.View)
	}
	// flat (older payloads)
	ix.handle(rtm("view_opened", map[string]any{"view_id": "V2", "previous_view_id": "V1", "client_token": tok, "timeout_range": 10000,
		"type": "modal", "title": map[string]any{"type": "plain_text", "text": "T2"}, "blocks": []any{}}))
	ev = nextView(t, ch, "opened")
	if ev.View.ID != "V2" || ev.View.PreviousViewID != "V1" || len(ev.View.Title) == 0 {
		t.Errorf("flat: %+v", ev.View)
	}
	ix.handle(rtm("view_updated", map[string]any{"view_id": "V1", "view": map[string]any{"id": "V1", "type": "modal", "hash": "h2"}}))
	if ev = nextView(t, ch, "updated"); ev.View.Hash != "h2" {
		t.Errorf("updated: %+v", ev.View)
	}
	// App Home publish
	ix.handle(rtm("view_opened", map[string]any{"view_id": "VH", "view_type": "home", "channel_id": "D1",
		"view": map[string]any{"id": "VH", "type": "home", "blocks": []any{}}}))
	if ev = nextView(t, ch, "home"); ev.Channel != "D1" || ix.Home("D1") == nil {
		t.Errorf("home: %+v", ev)
	}
	// ephemeral messages
	ix.handle(rtm("message", map[string]any{"channel": "C1", "ts": "5.5", "is_ephemeral": true, "thread_ts": "5.0", "text": "x"}))
	nextView(t, ch, "ephemeral")
	if !ix.Ephemeral("C1", "5.5") || ix.Ephemeral("C1", "5.6") {
		t.Error("ephemeral flags")
	}
	c := ix.MessageContainer(&Message{Channel: "C1", TS: "5.5", BotID: "B1"}, 0).Container
	if !c.IsEphemeral || c.ThreadTS != "5.0" {
		t.Errorf("ephemeral container: %+v", c)
	}
}

func TestSubmitView(t *testing.T) {
	a, f := testApp(t)
	ix := a.Interactive()
	f.reply["views.submit"] = `{"ok":false,"error":"validation_failed","errors":{"b1":"Too short"}}`
	r, err := ix.SubmitView(context.Background(), "V1", json.RawMessage(`{"b1":{"a":{"type":"plain_text_input","value":"x"}}}`))
	if err != nil || r.ResponseAction != "errors" || r.Errors["b1"] != "Too short" {
		t.Fatalf("errors: %+v %v", r, err)
	}
	p := f.last("views.submit")
	if p.Get("view_id") != "V1" || p.Get("state") != `{"values":{"b1":{"a":{"type":"plain_text_input","value":"x"}}}}` || !strings.HasPrefix(p.Get("client_token"), "web-") {
		t.Errorf("params: %v", p)
	}
	f.reply["views.submit"] = `{"ok":true,"response_action":"update","view":{"id":"V1","type":"modal","hash":"h3","blocks":[]}}`
	r, err = ix.SubmitView(context.Background(), "V1", nil)
	if err != nil || r.ResponseAction != "update" || r.View == nil || r.View.Hash != "h3" {
		t.Fatalf("update: %+v %v", r, err)
	}
	f.reply["views.submit"] = `{"ok":true,"toast_message":"Saved"}`
	if r, _ = ix.SubmitView(context.Background(), "V1", nil); r.Toast != "Saved" || r.ResponseAction != "" {
		t.Errorf("toast: %+v", r)
	}
	f.reply["views.submit"] = `{"ok":false,"error":"view_not_found"}`
	if r, _ = ix.SubmitView(context.Background(), "V1", nil); r.Code != "view_not_found" || r.ViewError != "" {
		t.Errorf("failure: %+v", r)
	}
	f.reply["views.close"] = `{"ok":true}`
	if err := ix.CloseView(context.Background(), "V2", "V1"); err != nil {
		t.Fatal(err)
	}
	if p := f.last("views.close"); p.Get("view_id") != "V2" || p.Get("root_view_id") != "V1" {
		t.Errorf("close: %v", p)
	}
}

func TestShortcutsAndHome(t *testing.T) {
	a, f := testApp(t)
	ix := a.Interactive()
	f.reply["apps.actions.v2.list"] = `{"ok":true,"app_actions":[{"app_id":"A1","app_name":"Tool","team_id":"T1","icons":{"image_32":"https://img.example/i.png"},
		"actions":[{"action_id":"X1","app_id":"A1","name":"Inspect","desc":"d","callback_id":"cb","type":"message_action"},
		{"action_id":"X2","app_id":"A1","name":"New","desc":"","callback_id":"cb2","type":"global_action"}]}]}`
	ss, err := ix.Shortcuts(context.Background())
	if err != nil || len(ss) != 2 || ss[0].AppName != "Tool" || ss[0].Icon == "" {
		t.Fatalf("shortcuts: %+v %v", ss, err)
	}
	f.reply["apps.actions.v2.execute"] = `{"ok":true}`
	if _, err := ix.RunShortcut(context.Background(), ss[0], "C1", "1.2"); err != nil {
		t.Fatal(err)
	}
	p := f.last("apps.actions.v2.execute")
	if p.Get("action_id") != "X1" || p.Get("app_id") != "A1" || p.Get("context") != `{"channel_id":"C1","message_ts":"1.2"}` {
		t.Errorf("execute: %v", p)
	}
	f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"D1"},"app_home":{"app_id":"A1","app_installed_team_id":"T1","conversation_id":"D1",
		"home_tab_enabled":true,"messages_tab_enabled":true,"messages_tab_read_only_enabled":false,"home_view_id":"VH"},
		"home_view":{"id":"VH","type":"home","bot_id":"B1","blocks":[{"type":"divider"}]}}`
	h, v, err := ix.AppHome(context.Background(), "D1")
	if err != nil || !h.HomeTab || h.AppID != "A1" || v == nil || v.ID != "VH" || v.ChannelID != "D1" {
		t.Fatalf("home: %+v %+v %v", h, v, err)
	}
	if p := f.last("conversations.info"); p.Get("return_app_home") != "true" {
		t.Errorf("info params: %v", p)
	}
}

func TestUploadForInput(t *testing.T) {
	a, f := testApp(t)
	f.reply["files.getUploadURL"] = `{"ok":true,"file":"F7","upload_url":"` + f.srv.URL + `/upload/x"}`
	f.reply["x"] = `{"ok":true}`
	f.reply["files.completeUpload"] = `{"ok":true}`
	f.reply["files.info"] = `{"ok":true,"file":{"id":"F7","name":"a.txt","title":"a.txt","mimetype":"text/plain","url_private":"https://files.slack.com/files-pri/T1-F7/a.txt"}}`
	raw, err := a.Interactive().UploadForInput(context.Background(), UploadFile{Name: "a.txt", Data: []byte("hi")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"id":"F7"`) || !strings.Contains(string(raw), "mimetype") {
		t.Errorf("file: %s", raw)
	}
	p := f.last("files.completeUpload")
	if p.Get("channel") != "" || p.Get("files") != `[{"id":"F7","title":"a.txt"}]` {
		t.Errorf("complete params: %v", p)
	}
	if f.last("files.share") != nil {
		t.Error("a file_input upload was shared")
	}
}

// woApp boots core over fakeslack's #work-objects with the socket open.
func woApp(t *testing.T) (*fakeslack.Server, *App, <-chan Event) {
	t.Helper()
	sz := fakeslack.Small
	sz.WorkObjects = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	evs, stop := a.Subscribe()
	t.Cleanup(stop)
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.SetRealtime(true)
	waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "connection" && ev.Connected })
	return fs, a, evs
}

// waitWO waits for a work_objects event after which ok holds.
func waitWO(t *testing.T, evs <-chan Event, what string, ok func() bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for !ok() {
		select {
		case <-evs:
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// The work object experiments read the account's groups, and a forced
// group flips them (the Experiments plugins).
func TestWorkObjectExperiments(t *testing.T) {
	a, _ := testApp(t)
	f := a.WorkObjectFlags()
	if !f.Rearrange || !f.RefreshTimestamp || !f.CommentSync || !f.EmbeddedPreview || !f.Search || !f.VideoPreviews {
		t.Errorf("defaults (the account's groups): %+v", f)
	}
	a.SetExperimentGroup(ExpWORearrangement, "off")
	if a.WorkObjectFlags().Rearrange {
		t.Error("rearrangement still on after forcing off")
	}
	// search's work objects are everyone's: Slack dropped
	// work_objects_message_search_xp_v2 (the 2026-11-21 drift)
	a.SetExperimentGroup("work_objects_message_search_xp_v2", "off")
	if !a.WorkObjectFlags().Search {
		t.Error("the dropped work_objects_message_search_xp_v2 forced off turned search's work objects off")
	}
}

func TestBlockActionSend(t *testing.T) {
	a, f := testApp(t)
	f.reply["blocks.actions"] = `{"ok":true}`
	ix := a.Interactive()
	m := &Message{TS: "1700000000.000100", Channel: "C1", BotID: "B1", BotProfile: &BotProfile{ID: "B1", AppID: "A1", TeamID: "T9"}}
	b := ix.MessageContainer(m, 0)
	b.Action = json.RawMessage(`{"type":"button","block_id":"b1","action_id":"go","text":{"type":"plain_text","text":"Go"},"value":"v"}`)
	b.State = json.RawMessage(`{"b2":{"c":{"type":"checkboxes","selected_options":[]}}}`)
	tok, err := ix.BlockActionSend(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	p := f.last("blocks.actions")
	if p.Get("service_id") != "B1" || p.Get("app_id") != "A1" || p.Get("service_team_id") != "T9" {
		t.Errorf("ids: %v", p)
	}
	if !strings.HasPrefix(tok, "web-") || p.Get("client_token") != tok {
		t.Errorf("token %q vs %q", tok, p.Get("client_token"))
	}
	if !strings.HasPrefix(p.Get("actions"), `[{"type":"button"`) || !strings.Contains(p.Get("container"), `"is_ephemeral":false`) {
		t.Errorf("payload: %s %s", p.Get("actions"), p.Get("container"))
	}
	if p.Get("state") != `{"values":{"b2":{"c":{"type":"checkboxes","selected_options":[]}}}}` {
		t.Errorf("state: %s", p.Get("state"))
	}

	f.reply["blocks.actions"] = `{"ok":false,"error":"post_error","message":"App took too long to respond. Please try again, or contact the app's developer."}`
	_, err = ix.BlockActionSend(context.Background(), b)
	ae, ok := err.(*ActionError)
	if !ok || ae.Code != "post_error" || !strings.Contains(ae.Message, "took too long") {
		t.Errorf("post_error: %#v", err)
	}
	f.reply["blocks.actions"] = `{"ok":false,"error":"invalid_container"}`
	_, err = ix.BlockActionSend(context.Background(), b)
	if ae, ok := err.(*ActionError); !ok || ae.Message != ActionErrorText("invalid_container") {
		t.Errorf("invalid_container: %#v", err)
	}
}

// Slack's client puts thread_ts in a message container only for an
// ephemeral message (gantry-v2 2026-11, both message-container builders:
// container {type:"message", messageTs, channelId, isEphemeral,
// ...isEphemeral && thread_ts ? {threadTs} : {}}); a normal thread reply
// sends none, and message_attachment containers never carry it. (The
// block_actions payload Slack's server builds for the app is another
// object; this is what the client sends to blocks.actions.)
func TestMessageContainerThreadTS(t *testing.T) {
	a, f := testApp(t)
	f.reply["blocks.actions"] = `{"ok":true}`
	ix := a.Interactive()
	bot := &BotProfile{ID: "B1", AppID: "A1", TeamID: "T9"}
	send := func(m *Message, att int) map[string]any {
		t.Helper()
		b := ix.MessageContainer(m, att)
		b.Action = json.RawMessage(`{"type":"button","block_id":"b","action_id":"a"}`)
		if _, err := ix.BlockActionSend(context.Background(), b); err != nil {
			t.Fatal(err)
		}
		var c map[string]any
		if err := json.Unmarshal([]byte(f.last("blocks.actions").Get("container")), &c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	reply := &Message{TS: "1700000100.000200", ThreadTS: "1700000000.000100", Channel: "C1", BotID: "B1", BotProfile: bot}
	if c := send(reply, 0); c["thread_ts"] != nil || c["is_ephemeral"] != false || c["message_ts"] != reply.TS {
		t.Errorf("thread reply container %v: no thread_ts for a non-ephemeral message", c)
	}
	if c := send(reply, 2); c["thread_ts"] != nil || c["type"] != "message_attachment" || c["attachment_id"] != float64(2) {
		t.Errorf("attachment container %v", c)
	}
	eph := &Message{TS: "1700000200.000300", ThreadTS: "1700000000.000100", Channel: "C1", BotID: "B1", BotProfile: bot}
	ix.mu.Lock()
	ix.ephem["C1/"+eph.TS] = eph.ThreadTS
	ix.mu.Unlock()
	if c := send(eph, 0); c["thread_ts"] != eph.ThreadTS || c["is_ephemeral"] != true {
		t.Errorf("ephemeral thread container %v", c)
	}
	if c := send(eph, 1); c["thread_ts"] != nil || c["is_ephemeral"] != true {
		t.Errorf("ephemeral attachment container %v: never thread_ts", c)
	}
}

func TestWorkObjectInteractive(t *testing.T) {
	// The flexpane's fetch (fetchWorkObject): the card's unfurl data at
	// once, then workObjects.getEntity's live details from
	// entity_details_present.
	t.Run("WorkObjectDetailsFromRTM", func(t *testing.T) {
		fs, a, evs := woApp(t)
		raw, _ := json.Marshal(fs.WorkObjectTask(1762699700))
		a.FetchWorkObject(WorkObjectRequest{EntityID: fakeslack.WOTaskID, EntityURL: "https://tracker.example.com/TASK-142",
			Channel: fakeslack.WorkObjectsChannelID, TS: fakeslack.WorkObjectTS[0], Unfurl: raw, Reason: "work-objects-open-flexpane"})
		if d := a.WorkObject(fakeslack.WOTaskID); d == nil || d.Entity == nil || !d.FromUnfurl || !d.Loading {
			t.Fatalf("before the event: %+v", d)
		}
		waitWO(t, evs, "entity_details_present", func() bool {
			d := a.WorkObject(fakeslack.WOTaskID)
			return d != nil && !d.Loading && !d.FromUnfurl && d.Entity != nil
		})
		fetched, _, _ := fs.WorkObjectCalls()
		if len(fetched) != 1 || fetched[0].Get("entity_id") != fakeslack.WOTaskID || fetched[0].Get("channel_id") != fakeslack.WorkObjectsChannelID ||
			fetched[0].Get("message_ts") != fakeslack.WorkObjectTS[0] || fetched[0].Get("reason") != "work-objects-open-flexpane" {
			t.Errorf("getEntity params %v", fetched)
		}
	})

	// Comments: getComments' list from entity_comments_present, a post's
	// comment from entity_comment_action_acknowledged; the badge only once
	// the comments were seen (hasNewerUnfurlComments).
	t.Run("WorkObjectComments", func(t *testing.T) {
		fs, a, evs := woApp(t)
		a.FetchWorkObjectComments(fakeslack.WOTaskID, "https://tracker.example.com/TASK-142")
		waitWO(t, evs, "entity_comments_present", func() bool {
			c := a.WorkObjectCommentsOf(fakeslack.WOTaskID)
			return c != nil && len(c.Comments) == 2 && c.CanPostComment
		})
		block := json.RawMessage(`{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"Looks right"}]}]}`)
		a.PostWorkObjectComment(fakeslack.WOTaskID, "https://tracker.example.com/TASK-142", block)
		waitWO(t, evs, "entity_comment_action_acknowledged", func() bool {
			c := a.WorkObjectCommentsOf(fakeslack.WOTaskID)
			return c != nil && len(c.Comments) == 3 && !c.Posting
		})
		_, posted, _ := fs.WorkObjectCalls()
		if len(posted) != 1 || posted[0].Get("reason") != "work-object-comment-post" {
			t.Fatalf("postComment calls %v", posted)
		}
		var cm struct {
			Blocks json.RawMessage `json:"blocks"`
		}
		if json.Unmarshal([]byte(posted[0].Get("comment")), &cm) != nil || len(cm.Blocks) == 0 {
			t.Errorf("comment param %q", posted[0].Get("comment"))
		}
		// never seen: no badge, however new the card's latest comment is
		if _, _, newer := a.WorkObjectCardState("C", "1", fakeslack.WOTaskID, 1e12); newer {
			t.Error("badge before the comments were ever seen")
		}
		a.SeeWorkObjectComments(fakeslack.WOTaskID, 100)
		if _, _, newer := a.WorkObjectCardState("C", "1", fakeslack.WOTaskID, 1); newer {
			t.Error("badge for a comment older than the seen one")
		}
		if _, _, newer := a.WorkObjectCardState("C", "1", fakeslack.WOTaskID, 1e12); !newer {
			t.Error("no badge for a comment newer than the seen one")
		}
	})

	// Refresh (useRefresh): chat.refreshUnfurl; refreshing until the unfurl
	// comes back with a new updated_at.
	t.Run("WorkObjectRefresh", func(t *testing.T) {
		fs, a, evs := woApp(t)
		ch, ts := fakeslack.WorkObjectsChannelID, fakeslack.WorkObjectTS[0]
		if _, err := a.History(context.Background(), ch, ""); err != nil {
			t.Fatal(err)
		}
		a.RefreshWorkObject(ch, ts, fakeslack.WOTaskID, 1762699700)
		if r, _, _ := a.WorkObjectCardState(ch, ts, fakeslack.WOTaskID, 0); !r {
			t.Fatal("not refreshing after Refresh")
		}
		waitWO(t, evs, "the refreshed unfurl", func() bool {
			r, f, _ := a.WorkObjectCardState(ch, ts, fakeslack.WOTaskID, 0)
			return !r && !f
		})
		_, _, refreshed := fs.WorkObjectCalls()
		if len(refreshed) != 1 || refreshed[0].Get("entity_id") != fakeslack.WOTaskID || refreshed[0].Get("reason") != "work-objects-manual-refresh" {
			t.Errorf("refreshUnfurl calls %v", refreshed)
		}
		m, ok := a.S.Find(ch, ts)
		if !ok || len(m.Attachments) != 1 {
			t.Fatal("refreshed message missing")
		}
		e := workobject.Parse(m.Attachments[0].WorkObjectEntity)
		if e == nil || e.Expanded().UpdatedAtUnix() <= 1762699700 {
			t.Errorf("updated_at after the refresh: %+v", e)
		}
		// a refresh the server refuses fails at once (and says so for 2s)
		a.RefreshWorkObject(ch, "1.000", fakeslack.WOTaskID, 0)
		waitWO(t, evs, "the failed refresh", func() bool {
			_, f, _ := a.WorkObjectCardState(ch, "1.000", fakeslack.WOTaskID, 0)
			return f
		})
	})

	// Conversations: entities.refs.list.
	t.Run("WorkObjectRefs", func(t *testing.T) {
		_, a, evs := woApp(t)
		a.FetchWorkObjectRefs(fakeslack.WOTaskID, "")
		waitWO(t, evs, "entities.refs.list", func() bool { return len(a.WorkObjectRefs(fakeslack.WOTaskID)) == 1 })
		if r := a.WorkObjectRefs(fakeslack.WOTaskID)[0]; r.ChannelID != fakeslack.WorkObjectsChannelID || r.TS != fakeslack.WorkObjectTS[0] {
			t.Errorf("ref %+v", r)
		}
	})

	// searchWorkObjects groups search.modules.workObjects' items by app.
	t.Run("WorkObjectSearchGroups", func(t *testing.T) {
		fs, a, _ := woApp(t)
		srcs, err := a.SearchWorkObjects(context.Background(), "notes", "score", NewSearchSession())
		if err != nil {
			t.Fatal(err)
		}
		if len(srcs) != 1 || srcs[0].AppID != fakeslack.WODocsAppID || len(srcs[0].Hits) != 1 || srcs[0].Hits[0].Entity.EntityID != fakeslack.WODocB {
			t.Fatalf("sources %+v", srcs)
		}
		if f := fs.SearchForms("search.modules.workObjects"); len(f) != 1 || f[0].Get("sort") != "score" || f[0].Get("sort_dir") != "desc" {
			t.Errorf("params %v", f)
		}
	})
}
