package core

import (
	"context"
	"errors"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/slack"
)

func TestDiscardQueuedSend(t *testing.T) {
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
}

func TestEchoStopsTransientPostRetries(t *testing.T) {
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
}

func TestMissingPostTimestampKeepsFailedMessage(t *testing.T) {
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
