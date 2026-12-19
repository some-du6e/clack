package core

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/slack"
)

func TestUploadRecoveryFollowsReplyCursor(t *testing.T) {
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
}

func TestFailedEditPreservesConcurrentChanges(t *testing.T) {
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
}

func TestOfflineDeleteClearsThreadAndFencesReads(t *testing.T) {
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
}

func TestFileCreatedWaitsForProcessedFile(t *testing.T) {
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
}

func TestFileProcessingCancellationReleasesWaiter(t *testing.T) {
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
}

func TestMissingFileEchoWhileConnected(t *testing.T) {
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
}
