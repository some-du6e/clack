package slack

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

type holdFirstGatewayLookup struct {
	http.RoundTripper
	started chan struct{}
	held    atomic.Bool
}

func (h *holdFirstGatewayLookup) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path == "/api/client.getWebSocketURL" && h.held.CompareAndSwap(false, true) {
		close(h.started)
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
	return h.RoundTripper.RoundTrip(req)
}

func TestRTMReconnectDuringGatewayLookup(t *testing.T) {
	g, c := newFakeGateway(t)
	h := &holdFirstGatewayLookup{RoundTripper: c.HTTP.Transport, started: make(chan struct{})}
	c.HTTP.Transport = h
	r := c.NewRTM()
	stop, _ := runRTM(t, r)
	select {
	case <-h.started:
	case <-time.After(5 * time.Second):
		t.Fatal("no gateway lookup")
	}
	r.Reconnect("network changed during lookup")
	gc := g.next(t)
	gc.send(t, `{"type":"hello"}`)
	gc.sync(t, r)
	stop()
	if r.fails != 0 {
		t.Errorf("network change counted as %d failures", r.fails)
	}
}

func TestRTMFastAuthRefusalDiscardsReplacementURL(t *testing.T) {
	g, c := newFakeGateway(t)
	r := c.NewRTM()
	r.reconnectURL, r.reconnectAt = g.fastURL(), ReadClock()
	err := r.errorFrame([]byte(`{"type":"error","error":{"msg":"invalid_auth"}}`), true)
	if !errors.Is(err, errStaleURL) || r.takeReconnectURL() != "" || c.SignedOut() {
		t.Fatalf("fast auth refusal did not force a fresh gateway lookup: %v", err)
	}
}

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

func TestRTMRequestNeedsAcknowledgement(t *testing.T) {
	for _, data := range []string{
		`{"reply_to":1}`,
		`{"reply_to":1,"ok":"false"}`,
		`{"reply_to":1,"error":{"code":12}}`,
	} {
		if err := requestReplyError([]byte(data)); err == nil {
			t.Errorf("accepted malformed acknowledgement %s", data)
		}
	}
	var ge *GatewayError
	if err := requestReplyError([]byte(`{"reply_to":1,"ok":false,"error":{"code":12}}`)); !errors.As(err, &ge) || ge.Code != 12 {
		t.Errorf("lost gateway refusal: %v", err)
	}
	if err := requestReplyError([]byte(`{"reply_to":1,"ok":true}`)); err != nil {
		t.Errorf("rejected success: %v", err)
	}
}

func TestHandshakeTimeDoesNotResetBackoff(t *testing.T) {
	s := session{hello: true, up: 17 * time.Second, ready: time.Second}
	if s.stable() {
		t.Fatal("slow handshake counted as healthy uptime")
	}
	s.ready = 15 * time.Second
	if !s.stable() {
		t.Fatal("healthy session failed to reset backoff")
	}
}
