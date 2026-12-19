package slack

import (
	"context"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestRTMRequestDeadlineWhileWaitingForWriter(t *testing.T) {
	g, c := newFakeGateway(t)
	r := c.NewRTM()
	runRTM(t, r)
	gc := g.next(t)
	gc.send(t, `{"type":"hello"}`)
	gc.sync(t, r)

	// Hold the only message writer so the request cannot reach the gateway.
	r.mu.Lock()
	conn := r.conn
	r.mu.Unlock()
	w, err := conn.Writer(t.Context(), websocket.MessageText)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- r.SubscribeUsers(ctx, []string{"U1"}) }()
	select {
	case err := <-done:
		if err != context.DeadlineExceeded {
			t.Fatalf("blocked request returned %v, want context deadline exceeded", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("request still blocked on writer after deadline")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.waiters) != 0 {
		t.Fatalf("%d request waiters leaked", len(r.waiters))
	}
}
