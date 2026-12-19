package slack

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestRTMHelloDeadlineReconnects(t *testing.T) {
	fastBackoff(t)
	g, c := newFakeGateway(t)
	r := c.NewRTM()
	r.helloTimeout = time.Second
	runRTM(t, r)
	// A pong proves the transport is alive but cannot release requests.
	g.next(t).send(t, `{"type":"pong"}`)
	next := g.next(t)
	next.send(t, `{"type":"hello"}`)
	next.sync(t, r)
}

func TestRTMDuplicateHelloDoesNotResetSubscriptions(t *testing.T) {
	g, c := newFakeGateway(t)
	r := c.NewRTM()
	var ups atomic.Int32
	r.OnState = func(up bool) {
		if up {
			ups.Add(1)
		}
	}
	runRTM(t, r)
	gc := g.next(t)
	gc.send(t, `{"type":"hello"}`)
	gc.send(t, `{"type":"hello"}`)
	gc.sync(t, r)
	if n := ups.Load(); n != 1 {
		t.Fatalf("got %d connection resets for one socket, want 1", n)
	}
}

func TestRTMRequestFailuresLeaveSocketUsable(t *testing.T) {
	g, c := newFakeGateway(t)
	r := c.NewRTM()
	runRTM(t, r)
	gc := g.next(t)
	gc.send(t, `{"type":"hello"}`)
	gc.sync(t, r)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.SubscribeUsers(ctx, []string{"U1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled subscription returned %v", err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var unsupported *json.UnsupportedTypeError
	if err := r.Request(ctx, map[string]any{"bad": make(chan int)}); !errors.As(err, &unsupported) {
		t.Fatalf("invalid frame returned %v, want JSON encoding error", err)
	}
	r.mu.Lock()
	waiting := len(r.waiters)
	r.mu.Unlock()
	if waiting != 0 {
		t.Fatalf("%d request waiters leaked", waiting)
	}
	// The fake gateway closes on any application data from the client.
	gc.sync(t, r)
}
