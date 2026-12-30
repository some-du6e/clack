package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/slack"
)

// Synthetic fixtures only.

func TestUploadProgressAndPrepared(t *testing.T) {
	a, f := testApp(t)
	f.reply["files.getUploadURL"] = `{"ok":true,"file":"F9","upload_url":"` + f.srv.URL + `/upload/x"}`
	f.reply["x"] = `ok`
	f.reply["files.completeUpload"] = `{"ok":true}`
	f.reply["files.share"] = `{"ok":true}`
	// processed: PrepareUpload waits for it (file_created, or polling)
	f.reply["files.info"] = `{"ok":true,"file":{"id":"F9","name":"a.txt","title":"a.txt","mimetype":"text/plain","filetype":"text","url_private":"https://files.slack.com/files-pri/T1-F9/a.txt"}}`
	var calls int
	var last, total int64
	blocks := json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"c"}]}]}]`)
	out, err := a.Upload(context.Background(), UploadOpts{Channel: "C1", ThreadTS: "1.5", Comment: "c", Blocks: blocks,
		Files: []UploadFile{{Name: "a.txt", Data: make([]byte, 200<<10)}}, Prepared: []PreparedUpload{{ID: "F8", Title: "pre"}},
		Progress: func(s, t int64) { calls++; last, total = s, t }})
	if err != nil || len(out) != 2 || out[0].ID != "F8" || out[1].ID != "F9" {
		t.Fatalf("upload: %+v %v", out, err)
	}
	if calls < 2 || last != total || total != 200<<10 {
		t.Errorf("progress: calls=%d last=%d total=%d", calls, last, total)
	}
	// Slack's sequence: getUploadURL {filename, length}, the POST,
	// completeUpload {files: [{id, title}]}, then one files.share
	g := f.last("files.getUploadURL")
	if g.Get("filename") != "a.txt" || g.Get("length") != strconv.Itoa(200<<10) {
		t.Errorf("getUploadURL params: %v", g)
	}
	if c := f.last("files.completeUpload"); c.Get("files") != `[{"id":"F9","title":"a.txt"}]` || c.Get("channel") != "" {
		t.Errorf("completeUpload params: %v", c)
	}
	sh := f.last("files.share")
	if sh.Get("files") != "F8,F9" || sh.Get("channel") != "C1" || sh.Get("thread_ts") != "1.5" || sh.Get("broadcast") != "false" ||
		sh.Get("blocks") != string(blocks) || sh.Get("comment") != "" || sh.Get("resharing_aware") != "true" ||
		sh.Get("skip_dlp_user_warning") != "false" || sh.Get("from_share_modal") != "false" || len(sh.Get("client_msg_id")) != 36 {
		t.Errorf("files.share params: %v", sh)
	}
	pu, err := a.PrepareUpload(context.Background(), UploadFile{Name: "b.txt", Data: []byte("hi")}, nil)
	if err != nil || pu.ID != "F9" || pu.Size != 2 {
		t.Errorf("prepare: %+v %v", pu, err)
	}

	// no blocks: the plain comment; top level: no thread_ts or broadcast
	if _, err := a.Upload(context.Background(), UploadOpts{Channel: "C1", Comment: "plain", Prepared: []PreparedUpload{{ID: "F8"}}}); err != nil {
		t.Fatal(err)
	}
	if sh := f.last("files.share"); sh.Get("comment") != "plain" || sh.Get("blocks") != "" || sh.Has("thread_ts") || sh.Has("broadcast") {
		t.Errorf("plain share params: %v", sh)
	}
}

func tss(ms []slack.Message) string {
	var out []string
	for _, m := range ms {
		out = append(out, m.TS)
	}
	return strings.Join(out, ",")
}

// A star or save made while the boot's stars.list / saved.list is in
// flight survives the (older) list landing after it. TestCreateChannel
// flaked on this: "Starred" stars the new channel right after Boot, and
// the boot extras then replaced the starred set with one read before.
func TestExtrasKeepEditsMadeMeanwhile(t *testing.T) {
	a, f := testApp(t)
	f.reply["stars.list"] = `{"ok":true,"items":[{"type":"channel","channel":"C9"}],"paging":{"pages":1}}`
	f.reply["saved.list"] = `{"ok":true,"saved_items":[{"item_id":"C9","item_type":"message","ts":"9.000001"}]}`
	f.reply["stars.add"] = `{"ok":true}`
	f.reply["stars.remove"] = `{"ok":true}`
	entered, release := make(chan string, 4), make(chan struct{})
	hold := func(url.Values) { entered <- "list"; <-release }
	f.hooks["stars.list"], f.hooks["saved.list"] = hold, hold
	done := make(chan struct{})
	go func() { a.loadStars(context.Background()); close(done) }()
	<-entered
	if err := a.Star(context.Background(), "C1", true); err != nil {
		t.Fatal(err)
	}
	if err := a.Star(context.Background(), "C9", false); err != nil {
		t.Fatal(err)
	}
	release <- struct{}{}
	<-done
	if !a.Starred("C1") || a.Starred("C9") {
		t.Errorf("after stars.list: C1 starred=%v (want true), C9 starred=%v (want false)", a.Starred("C1"), a.Starred("C9"))
	}

	done = make(chan struct{})
	go func() { a.loadSaved(context.Background()); close(done) }()
	<-entered
	a.markSaved("C1", "1.000001", true)
	a.markSaved("C9", "9.000001", false)
	close(release) // both saved.list pages
	<-done
	a.mu.Lock()
	s1, s9 := a.saved[savedKey("C1", "1.000001")], a.saved[savedKey("C9", "9.000001")]
	a.mu.Unlock()
	if !s1 || s9 {
		t.Errorf("after saved.list: C1 saved=%v (want true), C9 saved=%v (want false)", s1, s9)
	}
}

func TestSend(t *testing.T) {
	t.Run("DiscardQueuedSend", func(t *testing.T) {
		a, f := testApp(t)
		a.S.SetLatest("C1", nil, false)
		unlock, err := a.sendLane(context.Background(), nil, "C1", "")
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		events, stop := a.Subscribe()
		defer stop()
		result := make(chan error, 1)
		go func() {
			_, err := a.Send(context.Background(), SendOpts{Channel: "C1", Text: "queued"})
			result <- err
		}()
		p := next(t, events, "message")
		a.DiscardPending("D1", p.ClientMsgID)
		if !a.isPlaceholder(p.ClientMsgID, p.TS) {
			t.Fatal("wrong channel discarded pending send")
		}
		a.DiscardPending("C1", p.ClientMsgID)
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("discarded send: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("discard still waiting for previous send")
		}
		if _, ok := a.S.Find("C1", p.TS); ok || f.last("chat.postMessage") != nil {
			t.Fatal("discarded message posted or reappeared")
		}
	})

	t.Run("EchoStopsTransientPostRetries", func(t *testing.T) {
		a, f := testApp(t)
		a.S.SetLatest("C1", nil, false)
		var posts atomic.Int32
		f.reply["chat.postMessage"] = `{"ok":false,"error":"internal_error"}`
		f.hooks["chat.postMessage"] = func(form url.Values) {
			posts.Add(1)
			a.handle(rtm("message", map[string]any{"channel": "C1", "ts": "200.000001", "user": "USELF", "text": "hi", "client_msg_id": form.Get("client_msg_id")}))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		m, err := a.Send(ctx, SendOpts{Channel: "C1", Text: "hi"})
		if err != nil || m.TS != "200.000001" || posts.Load() != 1 {
			t.Fatalf("send ts=%s err=%v posts=%d", m.TS, err, posts.Load())
		}
	})

	t.Run("MissingPostTimestampKeepsFailedMessage", func(t *testing.T) {
		a, f := testApp(t)
		a.S.SetLatest("C1", nil, false)
		f.reply["chat.postMessage"] = `{"ok":true}`
		opts := SendOpts{Channel: "C1", Text: "hello", ClientMsgID: "same-id"}
		if _, err := a.Send(context.Background(), opts); err == nil {
			t.Fatal("accepted an empty acknowledgement")
		}
		if a.confirmPending("D1", &slack.Message{TS: "200.000001", ClientMsgID: opts.ClientMsgID}) {
			t.Fatal("another channel confirmed the message")
		}
		if _, err := a.Resend(context.Background(), "D1", opts.ClientMsgID); err == nil {
			t.Fatal("another channel retried the message")
		}
		if _, err := a.Send(context.Background(), opts); err == nil {
			t.Fatal("reused an outstanding id")
		}
		tl := a.S.Timeline("C1")
		if tl == nil || len(tl.Msgs) != 1 || tl.Msgs[0].TS == "" {
			t.Fatalf("expected one local copy, got %+v", tl)
		}
		if _, failed := a.pendingState(&tl.Msgs[0]); !failed {
			t.Fatal("missing retry state")
		}
	})

	t.Run("UploadRecoveryFollowsReplyCursor", func(t *testing.T) {
		a, f := testApp(t)
		const method = "conversations.replies"
		f.reply[method] = `{"ok":true,"response_metadata":{"next_cursor":"more"}}`
		f.hooks[method] = func(url.Values) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.reply[method] = `{"ok":true,"messages":[{"ts":"2.000001","client_msg_id":"upload"}]}`
		}
		if !a.sharedAnyway("C1", "1.000001", "upload") || f.last(method).Get("cursor") != "more" {
			t.Fatal("missed file share on second page")
		}
	})

	t.Run("FailedEditPreservesConcurrentChanges", func(t *testing.T) {
		for _, newer := range []bool{false, true} {
			a, f := testApp(t)
			const ts = "200.000001"
			a.S.SetLatest("C1", []slack.Message{{TS: ts, Text: "old", User: "USELF"}}, false)
			f.reply["chat.update"] = `{"ok":false,"error":"cant_update_message"}`
			f.hooks["chat.update"] = func(url.Values) {
				a.S.MutateNoted("C1", ts, func(m *slack.Message) {
					m.Files = []slack.File{{ID: "F1"}}
					if newer {
						m.Text = "newer"
					}
				})
			}
			if err := a.Edit(context.Background(), "C1", ts, "optimistic", nil); err == nil {
				t.Fatal("expected failure")
			}
			m, ok := a.S.Find("C1", ts)
			want := "old"
			if newer {
				want = "newer"
			}
			if !ok || m.Text != want || len(m.Files) != 1 || m.Files[0].ID != "F1" {
				t.Fatalf("want %q with updated files, got %+v", want, m)
			}
		}
	})

	t.Run("OfflineDeleteClearsThreadAndFencesReads", func(t *testing.T) {
		a, f := testApp(t)
		const root, ts = "100.000001", "200.000001"
		a.S.SetThread("C1", root, []slack.Message{{TS: root}, {TS: ts, ThreadTS: root, Text: "reply"}})
		f.reply["chat.delete"] = `{"ok":true}`
		events, stop := a.Subscribe()
		defer stop()
		if err := a.Delete(context.Background(), "C1", ts); err != nil {
			t.Fatal(err)
		}
		if _, ok := a.S.FindHeld("C1", ts); ok || a.S.LiveStamp("C1", ts) == 0 {
			t.Fatal("deleted reply retained or missing tombstone")
		}
		if ev := next(t, events, "delete"); ev.TS != ts || ev.ThreadTS != root {
			t.Fatalf("event %+v", ev)
		}
	})

	t.Run("FileCreatedWaitsForProcessedFile", func(t *testing.T) {
		a, f := testApp(t)
		a.connected = true
		a.onFileCreated(rtm("file_created", map[string]any{"file_id": "F1"}))
		f.reply["files.info"] = `{"ok":true,"file":{"id":"F1","file_access":"check_file_info"}}`
		f.hooks["files.info"] = func(url.Values) {
			f.mu.Lock()
			f.reply["files.info"] = `{"ok":true,"file":{"id":"F1","url_private":"https://example.invalid/file","mimetype":"image/png"}}`
			f.mu.Unlock()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		start := time.Now()
		file, err := a.awaitProcessed(ctx, "F1")
		if err != nil || fileStub(file) || time.Since(start) < UploadPollFirst {
			t.Fatalf("expected delayed poll for processed file, got %+v %v", file, err)
		}
	})

	t.Run("FileProcessingCancellationReleasesWaiter", func(t *testing.T) {
		a, _ := testApp(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := a.awaitProcessed(ctx, "F1"); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		fe := a.fileEv()
		fe.mu.Lock()
		defer fe.mu.Unlock()
		if len(fe.wait) != 0 {
			t.Fatal("canceled waiter retained")
		}
	})

	t.Run("MissingFileEchoWhileConnected", func(t *testing.T) {
		a, f := testApp(t)
		a.connected = true
		a.S.SetLatest("C1", nil, false)
		f.reply["conversations.history"] = `{"ok":true,"messages":[{"ts":"200.000001","client_msg_id":"upload-123","user":"USELF","text":"sent"}]}`
		events, stop := a.Subscribe()
		defer stop()
		ph := a.startPlaceholder(context.Background(), UploadOpts{Channel: "C1"}, nil, "upload-123")
		a.degradedRefresh(ph)
		if ev := next(t, events, "sent"); ev.ReplacesTS != ph.ts || ev.TS != "200.000001" {
			t.Fatalf("unexpected confirmation %+v", ev)
		}
	})

	t.Run("OptimisticSendConfirmedByReply", func(t *testing.T) {
		a, f := testApp(t)
		a.S.SetLatest("C1", []slack.Message{{TS: "100.000001", User: "U1", Text: "x"}}, false)
		f.reply["chat.postMessage"] = `{"ok":true,"ts":"200.000001","message":{"ts":"200.000001","user":"USELF","text":"hi"}}`
		evs, stop := a.Subscribe()
		defer stop()
		m, err := a.Send(context.Background(), SendOpts{Channel: "C1", Text: "hi"})
		if err != nil || m.TS != "200.000001" || m.Pending {
			t.Fatalf("send: %+v %v", m, err)
		}
		p := next(t, evs, "message")
		if !p.Msg.Pending || p.ClientMsgID == "" || p.Msg.ClientMsgID != p.ClientMsgID || !strings.Contains(p.TS, ".") {
			t.Fatalf("pending event: %+v", p.Msg)
		}
		s := next(t, evs, "sent")
		if s.ReplacesTS != p.TS || s.TS != "200.000001" || s.ClientMsgID != p.ClientMsgID || s.Msg.Pending {
			t.Errorf("sent event: %+v", s)
		}
		tl := a.S.Timeline("C1")
		if len(tl.Msgs) != 2 || tl.Msgs[1].TS != "200.000001" {
			t.Errorf("timeline after confirm: %v", tss(tl.Msgs))
		}
		if got := f.last("chat.postMessage").Get("client_msg_id"); got != p.ClientMsgID {
			t.Errorf("client_msg_id sent %q, pending %q", got, p.ClientMsgID)
		}
		// A late realtime echo becomes an update, not a second message.
		a.handle(rtm("message", map[string]any{"channel": "C1", "ts": "200.000001", "user": "USELF", "text": "hi", "client_msg_id": p.ClientMsgID}))
		if u := next(t, evs, "update"); u.TS != "200.000001" {
			t.Errorf("late echo: %+v", u)
		}
	})

	t.Run("OptimisticSendConfirmedByEcho", func(t *testing.T) {
		a, f := testApp(t)
		a.S.SetLatest("C1", []slack.Message{{TS: "100.000001", User: "U1"}}, false)
		f.hooks["chat.postMessage"] = func(form url.Values) {
			// the realtime echo arrives before the HTTP reply
			a.handle(rtm("message", map[string]any{"channel": "C1", "ts": "300.000001", "user": "USELF", "text": "yo", "client_msg_id": form.Get("client_msg_id")}))
		}
		f.reply["chat.postMessage"] = `{"ok":true,"ts":"300.000001","message":{"ts":"300.000001","user":"USELF","text":"yo"}}`
		evs, stop := a.Subscribe()
		defer stop()
		if _, err := a.Send(context.Background(), SendOpts{Channel: "C1", Text: "yo"}); err != nil {
			t.Fatal(err)
		}
		p := next(t, evs, "message")
		s := next(t, evs, "sent")
		if s.ReplacesTS != p.TS || s.TS != "300.000001" {
			t.Errorf("sent: %+v", s)
		}
		select {
		case ev := <-evs:
			if ev.Type == "message" {
				t.Errorf("duplicate message event for own echo: %+v", ev)
			}
		case <-time.After(100 * time.Millisecond):
		}
		if n := len(a.S.Timeline("C1").Msgs); n != 2 {
			t.Errorf("timeline has %d messages", n)
		}
	})

	t.Run("OptimisticSendFailureResendDiscard", func(t *testing.T) {
		a, f := testApp(t)
		a.S.SetLatest("C1", []slack.Message{{TS: "100.000001", User: "U1"}}, false)
		f.reply["chat.postMessage"] = `{"ok":false,"error":"msg_too_long"}`
		evs, stop := a.Subscribe()
		defer stop()
		if _, err := a.Send(context.Background(), SendOpts{Channel: "C1", Text: "x"}); err == nil {
			t.Fatal("expected error")
		}
		p := next(t, evs, "message")
		u := next(t, evs, "update")
		if !u.Msg.Failed || u.Msg.Pending || u.TS != p.TS {
			t.Fatalf("failed update: %+v", u.Msg)
		}
		if tl := a.S.Timeline("C1"); len(tl.Msgs) != 2 {
			t.Error("failed message should stay in the timeline")
		}
		if pg, _ := a.History(context.Background(), "C1", ""); !pg.Messages[1].Failed {
			t.Error("History lost the Failed flag")
		}
		// Mark on a local ts must not hit Slack with a fake ts.
		f.reply["conversations.mark"] = `{"ok":true}`
		a.Mark(context.Background(), "C1", p.TS)
		if got := f.last("conversations.mark").Get("ts"); got != "100.000001" {
			t.Errorf("marked %q, want the last confirmed message", got)
		}
		f.reply["chat.postMessage"] = `{"ok":true,"ts":"400.000001","message":{"ts":"400.000001","user":"USELF","text":"x"}}`
		m, err := a.Resend(context.Background(), "C1", p.ClientMsgID)
		if err != nil || m.TS != "400.000001" {
			t.Fatalf("resend: %+v %v", m, err)
		}
		if got := f.last("chat.postMessage").Get("client_msg_id"); got != p.ClientMsgID {
			t.Error("resend changed client_msg_id")
		}
		if tl := a.S.Timeline("C1"); len(tl.Msgs) != 2 || tl.Msgs[1].TS != "400.000001" {
			t.Errorf("after resend: %v", tss(tl.Msgs))
		}
		// Discard path
		f.reply["chat.postMessage"] = `{"ok":false,"error":"x"}`
		_, _ = a.Send(context.Background(), SendOpts{Channel: "C1", Text: "y"})
		p2 := next(t, evs, "message")
		for p2.ClientMsgID == p.ClientMsgID {
			p2 = next(t, evs, "message")
		}
		a.DiscardPending("C1", p2.ClientMsgID)
		d := next(t, evs, "delete")
		for d.TS != p2.TS && d.TS == p.TS { // Resend's own delete of the old row comes first
			d = next(t, evs, "delete")
		}
		if d.TS != p2.TS {
			t.Errorf("discard: %+v", d)
		}
		if _, ok := a.S.Find("C1", p2.TS); ok {
			t.Error("discarded message still cached")
		}
	})

	t.Run("PendingReplyAndTS", func(t *testing.T) {
		if got := tsAfter("5.999999"); got != "6.000000" {
			t.Errorf("tsAfter = %s", got)
		}
		a, f := testApp(t)
		a.S.SetLatest("C1", []slack.Message{{TS: "9999999999.000001", User: "U1", ReplyCount: 0, ThreadTS: "9999999999.000001"}}, false)
		a.S.SetThread("C1", "9999999999.000001", []slack.Message{{TS: "9999999999.000001", ThreadTS: "9999999999.000001"}})
		if ts := a.pendingTS("C1", ""); ts != "9999999999.000002" {
			t.Errorf("pendingTS after a future message = %s", ts)
		}
		f.reply["chat.postMessage"] = `{"ok":true,"ts":"9999999999.000005","message":{"ts":"9999999999.000005","user":"USELF","thread_ts":"9999999999.000001"}}`
		if _, err := a.Send(context.Background(), SendOpts{Channel: "C1", Text: "r", ThreadTS: "9999999999.000001"}); err != nil {
			t.Fatal(err)
		}
		th, _ := a.S.Thread("C1", "9999999999.000001")
		if len(th) != 2 || th[1].TS != "9999999999.000005" {
			t.Errorf("thread after reply: %v", tss(th))
		}
		// Slack's client doesn't count the reply itself: the parent's
		// metadata waits for message_replied (thread_meta.go)
		if root, _ := a.S.Find("C1", "9999999999.000001"); root.ReplyCount != 0 {
			t.Errorf("parent bumped locally: %d", root.ReplyCount)
		}
		if tl := a.S.Timeline("C1"); len(tl.Msgs) != 1 {
			t.Error("thread reply leaked into the channel timeline")
		}
	})

	t.Run("ScheduleAndDrafts", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["drafts.create"] = `{"ok":true,"draft":{"id":"Dr1","destinations":[{"channel_id":"C1"}],"blocks":[]}}`
		f.reply["drafts.update"] = `{"ok":true,"draft":{"id":"Dr1","destinations":[{"channel_id":"C1"}],"date_scheduled":4102444800,"blocks":[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"later"}]}]}]}}`
		sm, err := a.ScheduleMessage(context.Background(), SendOpts{Channel: "C1", Text: "later"}, 4102444800)
		if err != nil || sm.ID != "Dr1" || sm.PostAt != 4102444800 || sm.Channel != "C1" {
			t.Fatalf("schedule: %+v %v", sm, err)
		}
		up := f.last("drafts.update")
		if up.Get("date_scheduled") != "4102444800" || up.Get("draft_id") != "Dr1" || !strings.Contains(up.Get("blocks"), `"later"`) || !strings.Contains(up.Get("destinations"), `"C1"`) {
			t.Errorf("drafts.update params: %v", up)
		}
		if _, err := a.ScheduleMessage(context.Background(), SendOpts{Channel: "C1"}, 1); err == nil {
			t.Error("past postAt accepted")
		}
		f.reply["drafts.list"] = `{"ok":true,"drafts":[
		{"id":"Dr1","destinations":[{"channel_id":"C1"}],"date_scheduled":4102444800,"blocks":[]},
		{"id":"Dr2","destinations":[{"channel_id":"C1","thread_ts":"1.0"}],"date_scheduled":0,"blocks":[]},
		{"id":"Dr3","destinations":[{"channel_id":"C1"}],"is_sent":true}]}`
		ds, err := a.Drafts(context.Background())
		if err != nil || len(ds) != 2 || ds[1].ThreadTS != "1.0" {
			t.Fatalf("drafts: %+v %v", ds, err)
		}
		sms, _ := a.ScheduledMessages(context.Background(), "C1")
		if len(sms) != 1 || sms[0].ID != "Dr1" {
			t.Errorf("scheduled: %+v", sms)
		}
		f.reply["drafts.delete"] = `{"ok":true}`
		if err := a.DeleteScheduled(context.Background(), "C1", "Dr1"); err != nil || f.last("drafts.delete").Get("draft_id") != "Dr1" {
			t.Errorf("delete scheduled: %v", err)
		}
		// realtime
		evs, stop := a.Subscribe()
		defer stop()
		a.handle(rtm("draft_delete", map[string]any{"draft_id": "Dr2"}))
		if e := next(t, evs, "draft"); e.Name != "delete" || e.ID != "Dr2" {
			t.Errorf("draft event: %+v", e)
		}
		a.handle(rtm("draft_update", map[string]any{"draft_id": "Dr2", "draft": map[string]any{"id": "Dr2", "destinations": []any{map[string]any{"channel_id": "C1"}}}}))
		if e := next(t, evs, "draft"); e.Name != "update" || e.Draft == nil || e.Draft.Channel != "C1" {
			t.Errorf("draft update event: %+v", e)
		}
	})

	t.Run("SavedStarsAndEvents", func(t *testing.T) {
		a, f := testApp(t)
		a.S.SetLatest("C1", []slack.Message{{TS: "1.000001", User: "U1", Subscribed: true, PinnedInfo: &slack.PinnedInfo{PinnedBy: "U2"}}}, false)
		f.reply["stars.list"] = `{"ok":true,"items":[{"type":"channel","channel":"C1"}],"paging":{"pages":1}}`
		f.reply["saved.list"] = `{"ok":true,"saved_items":[{"item_id":"C1","item_type":"message","ts":"1.000001","todo_state":"saved"}]}`
		a.loadExtras(context.Background())
		v := a.message("C1", &a.S.Timeline("C1").Msgs[0])
		if !v.Saved || !v.FollowingThread || !v.Pinned || v.PinnedBy != "U2" {
			t.Errorf("flags: saved=%v follow=%v pinned=%v by=%q", v.Saved, v.FollowingThread, v.Pinned, v.PinnedBy)
		}
		if c, _ := a.Conv("C1"); !c.Starred {
			t.Error("C1 not starred")
		}
		close(a.ready)
		snap := a.Snapshot()
		var starred []string
		for _, s := range snap.Sections {
			if s.Type == "stars" {
				starred = s.Channels
			}
		}
		_ = starred // no stars section configured in this fixture: Starred only shows via Conv.Starred
		evs, stop := a.Subscribe()
		defer stop()
		f.reply["messages.list"] = `{"ok":true,"messages":{}}`
		a.handleNow(t, rtm("saved_deleted", map[string]any{"saved": map[string]any{"item_id": "C1", "item_type": "message", "ts": "1.000001"}}))
		if e := next(t, evs, "update"); e.Msg.Saved {
			t.Error("saved_deleted did not clear Saved")
		}
		if e := next(t, evs, "saved"); e.Name != "delete" || e.Saved.Channel != "C1" {
			t.Errorf("saved event: %+v", e)
		}
		a.handle(rtm("thread_unsubscribed", map[string]any{"subscription": map[string]any{"channel": "C1", "thread_ts": "1.000001"}}))
		if e := next(t, evs, "update"); e.Msg.FollowingThread {
			t.Error("thread_unsubscribed did not clear FollowingThread")
		}
		a.handle(rtm("star_removed", map[string]any{"item": map[string]any{"type": "channel", "channel": "C1"}}))
		next(t, evs, "sidebar_changed")
		if a.Starred("C1") {
			t.Error("star_removed ignored")
		}
		a.handle(rtm("bookmark_added", map[string]any{"channel": "C1"}))
		if e := next(t, evs, "tabs"); e.Channel != "C1" {
			t.Errorf("tabs event: %+v", e)
		}
		f.reply["stars.add"] = `{"ok":true}`
		if err := a.Star(context.Background(), "C1", true); err != nil || !a.Starred("C1") || f.last("stars.add").Get("channel") != "C1" {
			t.Errorf("star: %v", err)
		}
	})

	t.Run("StarredSectionAndAppDMs", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.PutUsers([]slack.User{{ID: "USLACK", Name: "slack"}})
		a.S.PutConv(slack.Conversation{ID: "D3", IsIM: true, User: "USLACK"})
		a.S.PutConv(slack.Conversation{ID: "C5", Name: "fav", IsChannel: true})
		sec := func(id, typ, next string, chans ...string) slack.Section {
			x := slack.Section{ID: id, Type: typ, Next: next}
			x.ChannelIDsPage.ChannelIDs = chans
			return x
		}
		a.S.Sections = []slack.Section{sec("L1", "stars", "L2"), sec("L2", "channels", "L3"), sec("L3", "direct_messages", "", "D3", "D1")}
		a.setStarred("C5", true)
		close(a.ready)
		got := map[string]string{}
		for _, s := range a.Snapshot().Sections {
			got[s.Type] = strings.Join(s.Channels, ",")
		}
		if got["stars"] != "C5" || got["direct_messages"] != "D1" || got["apps"] != "D3" || strings.Contains(got["channels"], "C5") {
			t.Errorf("sections: %v", got)
		}
	})

	t.Run("NotifyPrefsAndMute", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["users.prefs.setNotifications"] = `{"ok":true}`
		notif, _ := json.Marshal(`{"channels":{"C1":{"muted":true,"desktop":"everything","follow_all_threads":"true"}},"global":{"global_desktop":"mentions_dms"}}`)
		f.reply["users.prefs.get"] = `{"ok":true,"prefs":{"all_notifications_prefs":` + string(notif) + `}}`
		if err := a.Mute(context.Background(), "C1", true); err != nil {
			t.Fatal(err)
		}
		p := f.last("users.prefs.setNotifications")
		if p.Get("channel_ids") != "C1" || p.Get("global") != "false" || !strings.Contains(p.Get("prefs"), `"name":"muted","value":"true"`) {
			t.Errorf("mute params: %v", p)
		}
		n := a.NotifyPrefs("C1")
		if !n.Muted || n.Desktop != "everything" || !n.FollowAllThreads || a.Prefs().GlobalDesktop != "mentions_dms" {
			t.Errorf("notify prefs: %+v", n)
		}
		if c, _ := a.Conv("C1"); !c.Muted {
			t.Error("conv not muted")
		}
	})

	t.Run("CustomEmojiSnapshotIsStable", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.CustomEmoji.Set(map[string]string{"p": "https://e.example/p.gif"})
		snap := a.CustomEmoji()
		a.handle(rtm("emoji_changed", map[string]any{"subtype": "add", "name": "q", "value": "https://e.example/q.gif"}))
		if len(snap) != 1 || len(a.CustomEmoji()) != 2 {
			t.Errorf("snapshot %d, now %d", len(snap), len(a.CustomEmoji()))
		}
	})

	t.Run("SetNotifyPrefsSyncRule", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["users.prefs.setNotifications"] = `{"ok":true}`
		f.reply["users.prefs.get"] = `{"ok":true,"prefs":{}}`
		ctx := context.Background()
		_ = a.SetNotifyPrefs(ctx, "C1", ChannelNotify{Desktop: "everything"})
		p := f.last("users.prefs.setNotifications")
		if p.Get("sync") != "true" || strings.Contains(p.Get("prefs"), `"mobile"`) || !strings.Contains(p.Get("prefs"), `"name":"desktop","value":"everything","sync":true`) {
			t.Errorf("synced: %v", p)
		}
		_ = a.SetNotifyPrefs(ctx, "C1", ChannelNotify{Desktop: "everything", Mobile: "nothing"})
		p = f.last("users.prefs.setNotifications")
		if p.Get("sync") != "false" || !strings.Contains(p.Get("prefs"), `"name":"mobile","value":"nothing"`) || strings.Contains(p.Get("prefs"), `"sync":true`) {
			t.Errorf("unsynced: %v", p)
		}
	})

	t.Run("AddToDM", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["conversations.open"] = `{"ok":true,"channel":{"id":"G9","is_mpim":true,"members":["USELF","U1","U2"]}}`
		c, err := a.AddToDM(context.Background(), "D1", "U2", "USELF")
		if err != nil || c.ID != "G9" || c.Kind != "mpim" {
			t.Fatalf("AddToDM: %+v %v", c, err)
		}
		if got := f.last("conversations.open").Get("users"); got != "U1,U2" {
			t.Errorf("opened with %q", got)
		}
		if _, err := a.AddToDM(context.Background(), "C1", "U2"); err == nil {
			t.Error("AddToDM on a channel should fail")
		}
	})
}

func TestBroadcastSurvivesSparsePostResponse(t *testing.T) {
	a, f := testApp(t)
	a.S.SetLatest("C1", nil, false)
	f.reply["chat.postMessage"] = `{"ok":true,"ts":"200.000002","message":{"ts":"200.000002","text":"hi","type":"message"}}`
	_, err := a.Send(context.Background(), SendOpts{Channel: "C1", ThreadTS: "200.000001", Broadcast: true, Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := a.S.Find("C1", "200.000002"); !ok || !m.ReplyBroadcast || m.ThreadTS != "200.000001" {
		t.Fatalf("lost broadcast: %+v", m)
	}
}

func TestCommandSend(t *testing.T) {
	t.Run("CommandsAppInfo", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["commands.list"] = `{"ok":true,"commands":{"/give":{"name":"/give","type":"app","app":"A1","app_name":"Giver","icons":{"image_36":"https://a.example/36.png","image_72":"https://a.example/72.png","image_default":true}},"/me":{"name":"/me","type":"core"}}}`
		cs, err := a.Commands(context.Background(), "")
		if err != nil || len(cs) != 2 || cs[0].Name != "/give" || cs[0].AppName != "Giver" || cs[0].IconURL != "https://a.example/72.png" || cs[1].IconURL != "" {
			t.Errorf("commands: %+v %v", cs, err)
		}
	})

	// TestCommandsFromAppCommands: the slash command store is
	// client.appCommands' list, as Slack's loadClientAppCommands loads it.
	// commands.list leaves out most apps' commands: /github and izie's /rss
	// went out as unknown commands (Karim, 2026-12-18).
	t.Run("CommandsFromAppCommands", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["client.appCommands"] = `{"ok":true,"cache_ts":"1","app_actions":[],"commands":[` +
			`{"name":"/rss","desc":"better slack rss feeds","type":"app","app":"A0RSS","app_name":"izie's pet","teams":["T1"]},` +
			`{"name":"/github","desc":"Get GitHub repo info","type":"app","app":"A0GH","app_name":"Bob","teams":["T1"]},` +
			`{"name":"/remind","canonical_name":"/remind","type":"core","is_workspace_agnostic":true}]}`
		f.reply["commands.list"] = `{"ok":true,"commands":{"/remind":{"name":"/remind","type":"core"}}}`
		cs, err := a.Commands(context.Background(), "git")
		if err != nil || len(cs) != 1 || cs[0].Name != "/github" || cs[0].AppID != "A0GH" || cs[0].AppName != "Bob" {
			t.Fatalf("commands matching git: %+v %v", cs, err)
		}
		if k, ok := a.knownCommand("/rss"); !ok || k.AppID != "A0RSS" {
			t.Errorf("/rss isn't a known command: %+v %v", k, ok)
		}
		for _, m := range f.calls {
			if m == "commands.list" {
				t.Error("commands.list read although client.appCommands answered")
			}
		}
	})
}
