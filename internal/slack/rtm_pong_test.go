package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestRTM(t *testing.T) {
	t.Run("RTMGatewayLookupTimesOut", testRTMGatewayLookupTimesOut)
	t.Run("RTMTroubleConnecting", testRTMTroubleConnecting)
	t.Run("Unreachable", testUnreachable)
	t.Run("RTMReconnectDuringGatewayLookup", testRTMReconnectDuringGatewayLookup)
	t.Run("RTMFastAuthRefusalDiscardsReplacementURL", testRTMFastAuthRefusalDiscardsReplacementURL)
	t.Run("RTMHelloDeadlineReconnects", testRTMHelloDeadlineReconnects)
	t.Run("RTMDuplicateHelloDoesNotResetSubscriptions", testRTMDuplicateHelloDoesNotResetSubscriptions)
	t.Run("RTMRequestFailuresLeaveSocketUsable", testRTMRequestFailuresLeaveSocketUsable)
	t.Run("RTMRequestNeedsAcknowledgement", testRTMRequestNeedsAcknowledgement)
	t.Run("HandshakeTimeDoesNotResetBackoff", testHandshakeTimeDoesNotResetBackoff)
	t.Run("RTMProbe", testRTMProbe)
	t.Run("RTMProbeDuringProbe", testRTMProbeDuringProbe)
	t.Run("ClearUnansweredSince", testClearUnansweredSince)
	t.Run("RTMSleepIsNotAFailedConnect", testRTMSleepIsNotAFailedConnect)
	t.Run("RTMNeverGivesUp", testRTMNeverGivesUp)
	t.Run("RTMReconnectURLAge", testRTMReconnectURLAge)
	t.Run("RTMReconnect", testRTMReconnect)
	t.Run("DeadPooledConnRetriesReadsOnce", testDeadPooledConnRetriesReadsOnce)
	t.Run("ReadOnlyMethod", testReadOnlyMethod)
	t.Run("ResetConnsClosesIdle", testResetConnsClosesIdle)
	t.Run("RTMRequestDeadlineWhileWaitingForWriter", testRTMRequestDeadlineWhileWaitingForWriter)
}

// offLoopback reports the first request for a host that isn't the fake, and
// lets nothing leave the machine.
type offLoopback struct {
	http.RoundTripper
	hosts chan string
}

func (o offLoopback) RoundTrip(req *http.Request) (*http.Response, error) {
	if h := req.URL.Hostname(); strings.HasSuffix(h, "slack.com") {
		select {
		case o.hosts <- h:
		default:
		}
		return nil, errors.New("test: no network")
	}
	return o.RoundTripper.RoundTrip(req)
}

// A client.getWebSocketURL that gets no answer is given up after urlTimeout
// for the default gateway, not waited out for the request's 60 s.
func testRTMGatewayLookupTimesOut(t *testing.T) {
	_, c := newFakeGateway(t)
	hosts := make(chan string, 1)
	h := &holdFirstGatewayLookup{RoundTripper: offLoopback{c.HTTP.Transport, hosts}, started: make(chan struct{})}
	c.HTTP.Transport = h
	r := c.NewRTM()
	r.urlTimeout = 100 * time.Millisecond
	runRTM(t, r)
	select {
	case got := <-hosts:
		if got != "wss-primary.slack.com" {
			t.Errorf("dialled %s, want the default gateway", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the hung lookup held the connect")
	}
}

// TroubleConnecting is Slack's troubleConnecting: nothing while the first
// connect is under way, then at once if it fails; after a connection has
// worked, only three failures in a row that went on for troubleAfter.
func testRTMTroubleConnecting(t *testing.T) {
	fastBackoff(t)
	g, c := newFakeGateway(t)
	g.refuse.Store(1)
	r := c.NewRTM()
	r.troubleAfter = time.Hour
	drops := make(chan bool, 256)
	r.OnState = func(up bool) {
		if !up {
			select {
			case drops <- r.TroubleConnecting():
			default:
			}
		}
	}
	drop := func() bool {
		t.Helper()
		select {
		case v := <-drops:
			return v
		case <-time.After(5 * time.Second):
			t.Fatal("no drop")
			return false
		}
	}
	if r.TroubleConnecting() {
		t.Fatal("trouble before anything was tried")
	}
	runRTM(t, r)
	if !drop() {
		t.Error("the first connect failed and there is no trouble")
	}
	gc := g.next(t)
	gc.send(t, `{"type":"hello"}`)
	gc.sync(t, r)
	if r.TroubleConnecting() {
		t.Error("hello left the trouble standing")
	}
	g.refuse.Store(1 << 20)
	gc.close()
	for i := range 5 { // the drop, then four refused dials
		if drop() {
			t.Fatalf("drop %d: trouble within troubleAfter of a working connection", i)
		}
	}
	r.mu.Lock()
	r.troubleAfter = 0
	r.mu.Unlock()
	if !r.TroubleConnecting() {
		t.Error("repeated failures past troubleAfter aren't trouble")
	}
}

func testUnreachable(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{&transportError{context.DeadlineExceeded}, true},
		{&transportError{ErrRedirectRefused}, false},
		{&HTTPError{Status: 502}, true},
		{&HTTPError{Status: 503}, true},
		{&HTTPError{Status: 500}, false},
		{&Error{Code: "internal_error"}, false},
		{ErrSignedOut, false},
	} {
		if got := Unreachable(tc.err); got != tc.want {
			t.Errorf("Unreachable(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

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

func testRTMReconnectDuringGatewayLookup(t *testing.T) {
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

func testRTMFastAuthRefusalDiscardsReplacementURL(t *testing.T) {
	g, c := newFakeGateway(t)
	r := c.NewRTM()
	r.reconnectURL, r.reconnectAt = g.fastURL(), ReadClock()
	err := r.errorFrame([]byte(`{"type":"error","error":{"msg":"invalid_auth"}}`), true)
	if !errors.Is(err, errStaleURL) || r.takeReconnectURL() != "" || c.SignedOut() {
		t.Fatalf("fast auth refusal did not force a fresh gateway lookup: %v", err)
	}
}

func testRTMHelloDeadlineReconnects(t *testing.T) {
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

func testRTMDuplicateHelloDoesNotResetSubscriptions(t *testing.T) {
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

func testRTMRequestFailuresLeaveSocketUsable(t *testing.T) {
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

func testRTMRequestNeedsAcknowledgement(t *testing.T) {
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

func testHandshakeTimeDoesNotResetBackoff(t *testing.T) {
	s := session{hello: true, up: 17 * time.Second, ready: time.Second}
	if s.stable() {
		t.Fatal("slow handshake counted as healthy uptime")
	}
	s.ready = 15 * time.Second
	if !s.stable() {
		t.Fatal("healthy session failed to reset backoff")
	}
}

// pongGateway is a realtime gateway whose sockets answer Slack's JSON
// pings with pongs while answer is set, as the real gateway does, and go
// silent (no pong, no frame, no close) while it isn't: a socket after a
// sleep, a lost NAT mapping, a half-open TCP connection. Each socket's
// close status from the client arrives on closed.
type pongGateway struct {
	srv    *httptest.Server
	answer atomic.Bool
	// reply, when set, is the answer's shape instead of a pong:
	// `{"ok":true,"reply_to":%d}` (any frame with the ping's reply_to)
	reply  atomic.Value
	dials  atomic.Int32
	closed chan websocket.CloseError
	conns  chan *websocket.Conn
	ponged chan struct{} // an answer to a ping went out
}

func newPongGateway(t *testing.T) (*pongGateway, *Client) {
	g := &pongGateway{closed: make(chan websocket.CloseError, 16), conns: make(chan *websocket.Conn, 16), ponged: make(chan struct{}, 16)}
	g.answer.Store(true)
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/client.getWebSocketURL":
			ws := "ws" + strings.TrimPrefix(g.srv.URL, "http") + "/ws/slow"
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "primary_websocket_url": ws, "fallback_websocket_url": ws})
		case strings.HasPrefix(r.URL.Path, "/ws/"):
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.CloseNow()
			g.dials.Add(1)
			ctx := r.Context()
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"hello"}`))
			g.conns <- c
			for {
				_, data, err := c.Read(ctx)
				if err != nil {
					var ce websocket.CloseError
					if errors.As(err, &ce) {
						g.closed <- ce
					} else {
						g.closed <- websocket.CloseError{Code: -1, Reason: err.Error()}
					}
					return
				}
				var f struct {
					Type string `json:"type"`
					ID   int64  `json:"id"`
				}
				if json.Unmarshal(data, &f) == nil && f.Type == "ping" && g.answer.Load() {
					b, _ := json.Marshal(map[string]any{"type": "pong", "reply_to": f.ID})
					if shape, _ := g.reply.Load().(string); shape != "" {
						b = []byte(fmt.Sprintf(shape, f.ID))
					}
					_ = c.Write(ctx, websocket.MessageText, b)
					select {
					case g.ponged <- struct{}{}:
					default:
					}
				}
			}
		default:
			w.Write([]byte(`{"ok":true}`))
		}
	}))
	t.Cleanup(g.srv.Close)
	return g, New(Creds{Token: "xoxc-test", Team: "T1", TeamURL: g.srv.URL + "/"})
}

func pongTimers(t *testing.T, every, timeout time.Duration) {
	t.Cleanup(SetPingTimers(every, timeout))
}

func (g *pongGateway) nextConn(t *testing.T) {
	t.Helper()
	select {
	case <-g.conns:
	case <-time.After(5 * time.Second):
		t.Fatal("the client didn't connect")
	}
}

func (g *pongGateway) nextClose(t *testing.T, within time.Duration) websocket.CloseError {
	t.Helper()
	select {
	case ce := <-g.closed:
		return ce
	case <-time.After(within):
		t.Fatalf("the client kept the socket for %s", within)
		return websocket.CloseError{}
	}
}

// A socket that goes silent (no pong, nothing at all, and no close frame)
// is closed with Slack's 4998 "Too long since we received a pong" once
// rtmPongTimeout passes without a pong, and Run connects again: Slack's
// SlackSocket (client-boot Kot3 _onSocketOpen). Before, Clack sent its
// pings and never looked for an answer, so a socket that died quietly
// blocked Read for hours and every event in between was lost. A socket
// whose pongs come keeps going.
func TestRTMClosesSilentSocket(t *testing.T) {
	fastBackoff(t)
	pongTimers(t, 10*time.Millisecond, 300*time.Millisecond)
	logs := captureLog(t)
	g, c := newPongGateway(t)
	r := c.NewRTM()
	runRTM(t, r)
	g.nextConn(t)

	// answered pings: the socket lives well past the timeout
	select {
	case ce := <-g.closed:
		t.Fatalf("a socket whose pings were answered was closed (%d %q)", ce.Code, ce.Reason)
	case <-time.After(1200 * time.Millisecond):
	}
	if n := g.dials.Load(); n != 1 {
		t.Fatalf("%d dials while the pongs came, want 1", n)
	}

	// silent: closed with 4998 within the timeout and a tick or two
	g.answer.Store(false)
	t0 := time.Now()
	ce := g.nextClose(t, 5*time.Second)
	if ce.Code != 4998 || ce.Reason != pongTimeout {
		t.Errorf("the silent socket was closed with %d %q, want 4998 %q", ce.Code, ce.Reason, pongTimeout)
	}
	if d := time.Since(t0); d < 250*time.Millisecond {
		t.Errorf("closed %s after the pongs stopped, before the 300ms timeout", d)
	}
	g.answer.Store(true)
	g.nextConn(t) // and it connects again
	if !strings.Contains(logs.String(), "no pong for") {
		t.Errorf("no line for the closed socket:\n%s", logs.String())
	}
}

// The timeout is wall-clock time, as Slack's Date.now() is: a socket that
// slept through it is closed at the next tick after the wake, though the
// monotonic clock (which stops while a Mac or Linux box sleeps) moved
// only milliseconds.
func TestRTMPongTimeoutCountsSleep(t *testing.T) {
	fastBackoff(t)
	clk := newFakeClock(t)
	pongTimers(t, 10*time.Millisecond, time.Hour)
	g, c := newPongGateway(t)
	r := c.NewRTM()
	runRTM(t, r)
	g.nextConn(t)
	time.Sleep(100 * time.Millisecond) // pongs come
	select {
	case ce := <-g.closed:
		t.Fatalf("closed before the sleep (%d %q)", ce.Code, ce.Reason)
	default:
	}
	g.answer.Store(false) // the machine is asleep: nothing answers
	time.Sleep(30 * time.Millisecond)
	clk.sleep(2 * time.Hour)
	ce := g.nextClose(t, 5*time.Second)
	if ce.Code != 4998 {
		t.Errorf("after the sleep the socket was closed with %d %q, want 4998", ce.Code, ce.Reason)
	}
	g.answer.Store(true)
	g.nextConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for !r.Connected() && ctx.Err() == nil {
		time.Sleep(5 * time.Millisecond)
	}
	if !r.Connected() {
		t.Error("not connected again after the wake")
	}
}

// Slack's timer starts over on any reply to the ping (its reply_to), not
// only a frame of type pong: SlackSocket's send() resolves the ping on its
// reply whatever the type, unless the reply says ok:false. A socket whose
// pings get such replies lives on; one whose replies refuse them is closed.
func TestRTMPongIsAnyReplyToThePing(t *testing.T) {
	fastBackoff(t)
	pongTimers(t, 10*time.Millisecond, 300*time.Millisecond)
	g, c := newPongGateway(t)
	g.reply.Store(`{"ok":true,"reply_to":%d}`)
	r := c.NewRTM()
	runRTM(t, r)
	g.nextConn(t)
	select {
	case ce := <-g.closed:
		t.Fatalf("a socket whose pings got replies was closed (%d %q)", ce.Code, ce.Reason)
	case <-time.After(1200 * time.Millisecond):
	}
	g.reply.Store(`{"ok":false,"reply_to":%d,"error":{"msg":"no"}}`)
	if ce := g.nextClose(t, 5*time.Second); ce.Code != 4998 {
		t.Errorf("a socket whose pings were refused was closed with %d %q, want 4998", ce.Code, ce.Reason)
	}
}

// Probe closes a socket that went silent without waiting out the pong
// timeout, and leaves one that answers.
func testRTMProbe(t *testing.T) {
	fastBackoff(t)
	pongTimers(t, time.Hour, time.Hour)
	g, c := newPongGateway(t)
	r := c.NewRTM()
	r.probeTimeout = 200 * time.Millisecond
	probed := make(chan struct{}, 1)
	r.OnProbe = func() func() { return func() { probed <- struct{}{} } }
	runRTM(t, r)
	g.nextConn(t)
	waitLive := func() {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !r.Live(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("no hello")
			}
		}
	}
	waitLive()
	r.Probe()
	select {
	case <-probed:
	case ce := <-g.closed:
		t.Fatalf("an answering socket was closed (%d %q)", ce.Code, ce.Reason)
	case <-time.After(5 * time.Second):
		t.Fatal("the probe never reported")
	}
	g.answer.Store(false)
	r.Probe()
	if ce := g.nextClose(t, 5*time.Second); ce.Code != 4998 {
		t.Errorf("closed with %d %q, want 4998", ce.Code, ce.Reason)
	}
}

// A Probe asked for while an earlier one's ping waits isn't dropped: that
// ping was answered before the path went half-open, so its answer says
// nothing about the later call. It neither reports the path alive nor leaves
// the dead socket to the pong timeout.
func testRTMProbeDuringProbe(t *testing.T) {
	fastBackoff(t)
	pongTimers(t, time.Hour, time.Hour)
	g, c := newPongGateway(t)
	r := c.NewRTM()
	r.probeTimeout = time.Second
	var probed atomic.Int32
	r.OnProbe = func() func() { return func() { probed.Add(1) } }
	runRTM(t, r)
	g.nextConn(t)
	for end := time.Now().Add(5 * time.Second); !r.Live(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no hello")
		}
	}
	r.Probe()
	select {
	case <-g.ponged:
	case <-time.After(5 * time.Second):
		t.Fatal("no ping")
	}
	g.answer.Store(false) // half-open from here
	r.Probe()
	if ce := g.nextClose(t, 5*time.Second); ce.Code != 4998 {
		t.Errorf("closed with %d %q, want 4998", ce.Code, ce.Reason)
	}
	if n := probed.Load(); n != 0 {
		t.Errorf("the first ping's answer reported the path alive %d times", n)
	}
}

// A ping's answer clears only the calls that went unanswered before it went.
func testClearUnansweredSince(t *testing.T) {
	c := New(Creds{Token: "xoxc-test", Team: "T1"})
	c.setUnanswered(true)
	mark := c.UnansweredMark()
	c.setUnanswered(true)
	c.ClearUnansweredSince(mark)
	if !c.Unanswered() {
		t.Error("an older ping's answer cleared a newer call")
	}
	c.ClearUnansweredSince(c.UnansweredMark())
	if c.Unanswered() {
		t.Error("the answer left the call unanswered")
	}
}

// fakeClock is a ClockReading source a test moves by hand: sleep moves
// only the wall clock (a Mac asleep: mach_absolute_time stops), pass
// moves both.
type fakeClock struct {
	mu   sync.Mutex
	wall time.Time
	mono time.Duration
}

func newFakeClock(t *testing.T) *fakeClock {
	c := &fakeClock{wall: time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)}
	t.Cleanup(SetClock(c.read))
	return c
}

func (c *fakeClock) read() ClockReading {
	c.mu.Lock()
	defer c.mu.Unlock()
	return ClockReading{Wall: c.wall, Mono: c.mono}
}

func (c *fakeClock) sleep(d time.Duration) {
	c.mu.Lock()
	c.wall = c.wall.Add(d)
	c.mu.Unlock()
}

func (c *fakeClock) pass(d time.Duration) {
	c.mu.Lock()
	c.wall = c.wall.Add(d)
	c.mono += d
	c.mu.Unlock()
}

// syncBuf collects log output from several goroutines.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func captureLog(t *testing.T) *syncBuf {
	var b syncBuf
	prev, flags := log.Writer(), log.Flags()
	log.SetOutput(&b)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(prev); log.SetFlags(flags) })
	return &b
}

func fastBackoff(t *testing.T) {
	b, c, l := rtmBackoffBase, rtmBackoffCap, rtmBackoffLong
	rtmBackoffBase, rtmBackoffCap, rtmBackoffLong = 2*time.Millisecond, 8*time.Millisecond, 16*time.Millisecond
	t.Cleanup(func() { rtmBackoffBase, rtmBackoffCap, rtmBackoffLong = b, c, l })
}

// fakeGateway is a local realtime gateway the test scripts one connection
// at a time: client.getWebSocketURL hands out /ws/slow, every accepted
// socket arrives on conns, and refuse turns that many dials away with 503.
type fakeGateway struct {
	srv    *httptest.Server
	conns  chan *gwConn
	urls   atomic.Int32 // client.getWebSocketURL calls
	refuse atomic.Int32
}

type gwConn struct {
	c    *websocket.Conn
	path string
	fast bool // dialled at the reconnect_url the test handed out
	done chan struct{}
}

func newFakeGateway(t *testing.T) (*fakeGateway, *Client) {
	g := &fakeGateway{conns: make(chan *gwConn, 16)}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/client.getWebSocketURL":
			g.urls.Add(1)
			ws := "ws" + strings.TrimPrefix(g.srv.URL, "http") + "/ws/slow"
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "primary_websocket_url": ws, "fallback_websocket_url": ws})
		case strings.HasPrefix(r.URL.Path, "/ws/"):
			if g.refuse.Add(-1) >= 0 {
				http.Error(w, "busy", http.StatusServiceUnavailable)
				return
			}
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.CloseNow()
			gc := &gwConn{c: c, path: r.URL.Path, fast: r.URL.Query().Get("fast") == "1", done: make(chan struct{})}
			ctx := c.CloseRead(r.Context()) // answers the close handshake and the client's pings
			g.conns <- gc
			select {
			case <-gc.done:
			case <-ctx.Done():
			}
		default:
			w.Write([]byte(`{"ok":true}`))
		}
	}))
	g.refuse.Store(0)
	t.Cleanup(g.srv.Close)
	return g, New(Creds{Token: "xoxc-test", Team: "T1", TeamURL: g.srv.URL + "/"})
}

func (g *fakeGateway) fastURL() string {
	return "ws" + strings.TrimPrefix(g.srv.URL, "http") + "/ws/fast?fast=1"
}

func (g *fakeGateway) next(t *testing.T) *gwConn {
	t.Helper()
	select {
	case gc := <-g.conns:
		return gc
	case <-time.After(5 * time.Second):
		t.Fatal("the client didn't connect again")
		return nil
	}
}

func (gc *gwConn) send(t *testing.T, frame string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := gc.c.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
		t.Fatalf("gateway write: %v", err)
	}
}

// close hangs up the way the gateway does (a close frame).
func (gc *gwConn) close() {
	_ = gc.c.Close(websocket.StatusGoingAway, "")
	close(gc.done)
}

// sync sends a marker event and waits for it on r.Events: every frame
// sent before it has been handled (frames are handled in order).
func (gc *gwConn) sync(t *testing.T, r *RTM) {
	t.Helper()
	gc.send(t, `{"type":"marker"}`)
	for {
		select {
		case ev := <-r.Events:
			if ev.Type == "marker" {
				return
			}
		case <-time.After(5 * time.Second):
			t.Fatal("marker event never arrived")
		}
	}
}

func runRTM(t *testing.T, r *RTM) (stop func(), done <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	d := make(chan struct{})
	go func() { r.Run(ctx); close(d) }()
	stop = func() {
		cancel()
		select {
		case <-d:
		case <-time.After(5 * time.Second):
			t.Error("Run didn't stop")
		}
	}
	t.Cleanup(stop)
	return stop, d
}

// A connection that lived through a sleep was up for an hour of wall
// clock but a moment of monotonic clock (darwin's mach_absolute_time
// stops while the Mac sleeps). It got hello, so it is no failed connect:
// three times MaxRTMFails of them in a row leave Run connected, with no
// failures counted and the hour logged as the socket's lifetime.
func testRTMSleepIsNotAFailedConnect(t *testing.T) {
	fastBackoff(t)
	clk := newFakeClock(t)
	logs := captureLog(t)
	g, c := newFakeGateway(t)
	r := c.NewRTM()
	stop, done := runRTM(t, r)
	for i := 0; i < 3*MaxRTMFails; i++ {
		gc := g.next(t)
		gc.send(t, `{"type":"hello"}`)
		gc.sync(t, r)
		clk.sleep(time.Hour)
		gc.close()
		select {
		case <-done:
			t.Fatalf("Run gave up after %d connections that slept", i+1)
		default:
		}
	}
	g.next(t) // and it connects once more
	stop()
	if r.fails != 0 {
		t.Errorf("fails = %d after connections that all got hello, want 0", r.fails)
	}
	if out := logs.String(); !strings.Contains(out, "after 1h0m0s") {
		t.Errorf("disconnect lines don't give the wall-clock lifetime:\n%s", out)
	}
	if strings.Contains(logs.String(), "connect failed") {
		t.Errorf("a connection that got hello was logged as a failed connect:\n%s", logs.String())
	}
}

// Connects that never get hello count as failures, but Run never gives
// up: past MaxRTMFails it keeps trying (slower) until one works.
func testRTMNeverGivesUp(t *testing.T) {
	fastBackoff(t)
	newFakeClock(t)
	logs := captureLog(t)
	g, c := newFakeGateway(t)
	g.refuse.Store(3 * MaxRTMFails)
	up := make(chan bool, 64)
	r := c.NewRTM()
	r.OnState = func(on bool) { up <- on }
	runRTM(t, r)
	gc := g.next(t)
	gc.send(t, `{"type":"hello"}`)
	deadline := time.After(5 * time.Second)
	for on := false; !on; {
		select {
		case on = <-up:
		case <-deadline:
			t.Fatal("never connected after the refusals")
		}
	}
	if !strings.Contains(logs.String(), "failed connects in a row, retrying every") {
		t.Errorf("no slow-down line after %d failures:\n%s", MaxRTMFails, logs.String())
	}
}

// A reconnect_url past Slack's 285 s (wall clock, so sleep counts) is not
// dialled: the next connect asks client.getWebSocketURL. A fresh one is.
// "Socket URL has expired" on a fast reconnect closes the socket at once
// (the gateway would keep it open about 5 s) and reconnects slow straight
// away without counting a failure; so does invalid_auth on a fast
// reconnect, which doesn't end the session.
func testRTMReconnectURLAge(t *testing.T) {
	fastBackoff(t)
	clk := newFakeClock(t)
	logs := captureLog(t)
	g, c := newFakeGateway(t)
	r := c.NewRTM()
	runRTM(t, r)

	gc := g.next(t)
	gc.send(t, `{"type":"hello"}`)
	gc.send(t, `{"type":"reconnect_url","url":"`+g.fastURL()+`"}`)
	gc.sync(t, r)
	clk.pass(ReconnectURLMaxAge + time.Second)
	gc.close()
	if gc = g.next(t); gc.fast {
		t.Fatal("dialled a reconnect_url older than ReconnectURLMaxAge")
	}
	if n := g.urls.Load(); n != 2 {
		t.Errorf("client.getWebSocketURL calls = %d, want 2", n)
	}
	if !strings.Contains(logs.String(), "reconnect_url is 4m46s old") {
		t.Errorf("no stale reconnect_url line:\n%s", logs.String())
	}

	// a sleep counts toward the age even though the monotonic clock stood still
	gc.send(t, `{"type":"hello"}`)
	gc.send(t, `{"type":"reconnect_url","url":"`+g.fastURL()+`"}`)
	gc.sync(t, r)
	clk.sleep(10 * time.Minute)
	gc.close()
	if gc = g.next(t); gc.fast {
		t.Fatal("dialled a reconnect_url from before a 10 minute sleep")
	}

	// fresh: used
	gc.send(t, `{"type":"hello"}`)
	gc.send(t, `{"type":"reconnect_url","url":"`+g.fastURL()+`"}`)
	gc.sync(t, r)
	clk.pass(10 * time.Second)
	gc.close()
	if gc = g.next(t); !gc.fast {
		t.Fatal("a 10 s old reconnect_url wasn't used")
	}
	urls := g.urls.Load()

	// expired on the gateway's side: closed by the client, slow connect next
	gc.send(t, `{"type":"error","error":{"code":1,"msg":"Socket URL has expired"}}`)
	t0 := time.Now()
	if gc = g.next(t); gc.fast {
		t.Fatal("reconnected to the expired URL")
	}
	if d := time.Since(t0); d > 2*time.Second {
		t.Errorf("reconnect after an expired URL took %s: the client waited for the gateway to hang up", d)
	}
	if g.urls.Load() != urls+1 {
		t.Error("no fresh client.getWebSocketURL after the expired URL")
	}

	// invalid_auth on a fast reconnect: a slow one, still signed in
	gc.send(t, `{"type":"hello"}`)
	gc.send(t, `{"type":"reconnect_url","url":"`+g.fastURL()+`"}`)
	gc.sync(t, r)
	gc.close()
	if gc = g.next(t); !gc.fast {
		t.Fatal("fresh reconnect_url not used")
	}
	gc.send(t, `{"type":"error","error":{"code":1,"msg":"invalid_auth"}}`)
	if gc = g.next(t); gc.fast {
		t.Fatal("reconnected to the reconnect_url that answered invalid_auth")
	}
	if c.SignedOut() {
		t.Error("invalid_auth on a fast reconnect signed the session out")
	}
	if strings.Contains(logs.String(), "connect failed") {
		t.Errorf("a refused reconnect_url counted as a failed connect:\n%s", logs.String())
	}
}

// Reconnect drops the socket and connects again at once, on a fresh URL
// even with a reconnect_url in hand.
func testRTMReconnect(t *testing.T) {
	newFakeClock(t)
	captureLog(t)
	g, c := newFakeGateway(t)
	r := c.NewRTM()
	runRTM(t, r)
	gc := g.next(t)
	gc.send(t, `{"type":"hello"}`)
	gc.send(t, `{"type":"reconnect_url","url":"`+g.fastURL()+`"}`)
	gc.sync(t, r)
	t0 := time.Now()
	r.Reconnect("network changed")
	if gc = g.next(t); gc.fast {
		t.Error("Reconnect dialled the old path's reconnect_url")
	}
	// rtmBackoffBase is the real 1 s here: Reconnect skips the wait
	if d := time.Since(t0); d > 900*time.Millisecond {
		t.Errorf("Reconnect took %s, want no backoff", d)
	}
}

// resetServer answers every API call ok, except that it resets (RST) or
// closes the connection under any request rule picks; nth counts requests
// per connection from 1.
type resetServer struct {
	srv  *httptest.Server
	mu   sync.Mutex
	per  map[string]int
	hits map[string]int
	rule func(method string, nth int) (reset, rst bool)
	news atomic.Int32 // connections opened
}

func newResetServer(t *testing.T) (*resetServer, *Client) {
	s := &resetServer{per: map[string]int{}, hits: map[string]int{}}
	s.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := strings.TrimPrefix(r.URL.Path, "/api/")
		s.mu.Lock()
		s.per[r.RemoteAddr]++
		nth := s.per[r.RemoteAddr]
		s.hits[method]++
		rule := s.rule
		s.mu.Unlock()
		if rule != nil {
			if reset, rst := rule(method, nth); reset {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				if tc, ok := conn.(*net.TCPConn); ok && rst {
					tc.SetLinger(0) // close with an RST: "connection reset by peer"
				}
				conn.Close()
				return
			}
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	s.srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			s.news.Add(1)
		}
	}
	s.srv.Start()
	t.Cleanup(s.srv.Close)
	return s, New(Creds{Token: "xoxc-test", Team: "T1", TeamURL: s.srv.URL + "/"})
}

func (s *resetServer) set(rule func(method string, nth int) (bool, bool)) {
	s.mu.Lock()
	s.rule = rule
	s.mu.Unlock()
}

func (s *resetServer) hit(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[method]
}

// A read whose pooled connection turns out dead (reset or closed before
// any response) is sent once more on a new connection and succeeds; a
// write on a dead pooled connection is never sent twice; a read that fails
// on a new connection isn't retried either (nothing says the path is
// stale).
func testDeadPooledConnRetriesReadsOnce(t *testing.T) {
	captureLog(t)
	s, c := newResetServer(t)
	ctx := context.Background()
	for _, rst := range []bool{true, false} {
		c.ResetConns()
		s.set(nil)
		if err := c.Call(ctx, "users.info", url.Values{"user": {"U1"}}, nil); err != nil {
			t.Fatal(err)
		}
		before := s.hit("users.info")
		// the second request on any connection dies
		s.set(func(_ string, nth int) (bool, bool) { return nth == 2, rst })
		if err := c.Call(ctx, "users.info", url.Values{"user": {"U2"}}, nil); err != nil {
			t.Fatalf("rst=%v: read on a dead pooled connection failed: %v", rst, err)
		}
		if n := s.hit("users.info") - before; n != 2 {
			t.Errorf("rst=%v: users.info reached the server %d times, want 2 (the dead one and the retry)", rst, n)
		}
	}

	// a write: the retry's connection has served one request, so this one dies
	s.set(func(_ string, nth int) (bool, bool) { return nth == 2, true })
	err := c.Call(ctx, "chat.postMessage", url.Values{"channel": {"C1"}, "text": {"hi"}}, nil)
	if err == nil || !connReset(err) {
		t.Fatalf("chat.postMessage on a dead connection: err = %v, want the reset", err)
	}
	if n := s.hit("chat.postMessage"); n != 1 {
		t.Errorf("chat.postMessage reached the server %d times, want 1 (writes never retry)", n)
	}

	// a reset on a brand-new connection is the network, not a stale pool
	c.ResetConns()
	s.set(func(m string, _ int) (bool, bool) { return m == "conversations.history", true })
	if err := c.Call(ctx, "conversations.history", url.Values{"channel": {"C1"}}, nil); err == nil {
		t.Fatal("conversations.history succeeded against a server that resets it")
	}
	if n := s.hit("conversations.history"); n != 1 {
		t.Errorf("conversations.history on a new connection sent %d times, want 1", n)
	}
}

func testReadOnlyMethod(t *testing.T) {
	for _, m := range []string{"users.info", "conversations.history", "conversations.replies", "files.info", "bots.info",
		"messages.list", "bookmarks.list", "users.list", "users.prefs.get", "users.conversations", "edge:users/info", "client.counts"} {
		if !readOnlyMethod(m) {
			t.Errorf("%s not read-only", m)
		}
	}
	for _, m := range []string{"chat.postMessage", "chat.update", "conversations.mark", "reactions.add", "users.prefs.set",
		"users.setPresence", "users.profile.set", "users.channelSections.create", "files.upload", "users.emailtoken.get"} {
		if readOnlyMethod(m) {
			t.Errorf("%s counted read-only: a retry could do it twice", m)
		}
	}
}

// ResetConns empties the API pool through honestTransport (and
// desktopTransport), so the next call dials a new connection.
func testResetConnsClosesIdle(t *testing.T) {
	s, c := newResetServer(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := c.Call(ctx, "users.info", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if n := s.news.Load(); n != 1 {
		t.Fatalf("connections = %d before ResetConns, want 1 (keep-alive)", n)
	}
	c.ResetConns()
	if err := c.Call(ctx, "users.info", nil, nil); err != nil {
		t.Fatal(err)
	}
	if n := s.news.Load(); n != 2 {
		t.Errorf("connections = %d after ResetConns, want 2", n)
	}
	var closed atomic.Int32
	(&desktopTransport{base: closeCounter{&closed}}).CloseIdleConnections()
	if closed.Load() != 1 {
		t.Error("desktopTransport doesn't forward CloseIdleConnections")
	}
}

type closeCounter struct{ n *atomic.Int32 }

func (closeCounter) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, http.ErrNotSupported
}
func (c closeCounter) CloseIdleConnections() { c.n.Add(1) }

// The socket's watchdog (rtm.go), beside the liveness check: a socket
// whose pong check stopped running (a ping stuck in its write) is closed
// with 4998 and Run connects again, every goroutine's stack in the log; a
// healthy idle socket, Slack's reconnect_url now and then and its pongs,
// is left be; and a full event buffer says once that the events still
// come, and again when it has room, never that the socket went quiet.

// takeConn is the gateway's next accepted socket, to write frames to.
func (g *pongGateway) takeConn(t *testing.T) *websocket.Conn {
	t.Helper()
	select {
	case c := <-g.conns:
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("the client didn't connect")
		return nil
	}
}

func rtmWait(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The pong check's goroutine stops at a tick (a ping stuck in its
// write): no check runs, so nothing closes a socket that went quiet. The
// watchdog closes it with 4998 once the check hasn't run for its timeout,
// with the goroutines in the log, and Run connects again. Clack waited
// on the stuck check for good.
func TestRTMReconnectsWhenThePongCheckStalls(t *testing.T) {
	fastBackoff(t)
	pongTimers(t, 20*time.Millisecond, time.Hour) // the check itself never closes it
	watchTimers(t, time.Hour, 300*time.Millisecond, 50*time.Millisecond)
	logs := captureLog(t)
	g, c := newPongGateway(t)
	r := c.NewRTM()
	runRTM(t, r)
	g.nextConn(t)
	release := stallPongCheck(t)
	ce := g.nextClose(t, 5*time.Second)
	release()
	if ce.Code != 4998 || ce.Reason != "Too long since the pong check ran" {
		t.Errorf("the socket was closed with %d %q, want 4998 %q", ce.Code, ce.Reason, "Too long since the pong check ran")
	}
	g.nextConn(t) // and it connects again
	out := logs.String()
	if !strings.Contains(out, "rtm: the pong check hasn't run for") {
		t.Errorf("no line for the stalled check:\n%s", out)
	}
	if !strings.Contains(out, "all goroutines:") || !strings.Contains(out, "slack.(*RTM).connect") {
		t.Error("no goroutine dump with the socket's goroutines in the log")
	}
}

// A healthy idle socket: pongs, and Slack's reconnect_url every so often,
// no event. The watchdog leaves it be, however long it stays idle.
func TestRTMKeepsAnIdleSocket(t *testing.T) {
	fastBackoff(t)
	pongTimers(t, 20*time.Millisecond, 3*time.Second)
	watchTimers(t, 600*time.Millisecond, 600*time.Millisecond, 50*time.Millisecond)
	logs := captureLog(t)
	g, c := newPongGateway(t)
	r := c.NewRTM()
	runRTM(t, r)
	conn := g.takeConn(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		tk := time.NewTicker(100 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
			}
			_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"reconnect_url","url":"wss://wss-primary.slack.com/link/?ticket=synthetic"}`))
		}
	}()
	select {
	case ce := <-g.closed:
		t.Fatalf("the idle socket was closed (%d %q)", ce.Code, ce.Reason)
	case <-time.After(3 * time.Second):
	}
	if n := g.dials.Load(); n != 1 {
		t.Errorf("%d dials for an idle socket, want 1", n)
	}
	for _, bad := range []string{"nothing from Slack", "pong check hasn't run", "all goroutines:"} {
		if strings.Contains(logs.String(), bad) {
			t.Errorf("the idle socket logged %q:\n%s", bad, logs.String())
		}
	}
}

// The handler falls behind and the event buffer fills while the socket
// keeps bringing events: one line says so, that the events still come
// (not the socket going quiet), and one more when the buffer has room
// again, with how many it dropped. Clack logged a line per dropped event,
// a flood that pushed every other line out of the log's queue.
func TestRTMBufferFullIsNotSilence(t *testing.T) {
	fastBackoff(t)
	pongTimers(t, 20*time.Millisecond, 3*time.Second)
	logs := captureLog(t)
	g, c := newPongGateway(t)
	r := c.NewRTM()
	r.Events = make(chan Event, 2) // nobody reads it yet: the handler fell behind
	var dropped atomic.Int32
	r.OnDrop = func(Event) { dropped.Add(1) }
	runRTM(t, r)
	conn := g.takeConn(t)
	// hello goes into Events too: the handler takes it, and the buffer's
	// two places are free
	select {
	case ev := <-r.Events:
		if ev.Type != "hello" {
			t.Fatalf("the first event is %q, want hello", ev.Type)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no hello")
	}
	ctx := context.Background()
	for i := 0; i < 30; i++ {
		_ = conn.Write(ctx, websocket.MessageText, []byte(fmt.Sprintf(`{"type":"user_typing","channel":"C0SYNTH001","user":"U0SYNTH%03d"}`, i)))
	}
	rtmWait(t, 5*time.Second, "28 events dropped", func() bool { return dropped.Load() == 28 })
	out := logs.String()
	if n := strings.Count(out, "event buffer full"); n != 1 {
		t.Errorf("%d lines for one overflow, want one:\n%s", n, out)
	}
	if !strings.Contains(out, "the socket still brings them") {
		t.Errorf("the overflow's line doesn't say the events still come:\n%s", out)
	}
	<-r.Events // the handler catches up
	<-r.Events
	_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"user_typing","channel":"C0SYNTH001","user":"U0SYNTH999"}`))
	rtmWait(t, 5*time.Second, "the room-again line", func() bool {
		out := logs.String()
		return strings.Contains(out, "the event buffer has room again") && strings.Contains(out, "after 28 events dropped")
	})
	if strings.Contains(logs.String(), "nothing from Slack") {
		t.Error("an overflow was taken for a quiet socket")
	}
}

// A handler that takes events slower than they come: one line as the
// buffer fills and none for each event it takes; room again only once it
// has drained half the buffer. Clack logged "room again" and "full" again
// for every event the handler took, about two lines per event.
func TestRTMBufferSlowDrainLogsOnce(t *testing.T) {
	fastBackoff(t)
	pongTimers(t, 20*time.Millisecond, 3*time.Second)
	logs := captureLog(t)
	g, c := newPongGateway(t)
	r := c.NewRTM()
	r.Events = make(chan Event, 4)
	var dropped atomic.Int32
	r.OnDrop = func(Event) { dropped.Add(1) }
	runRTM(t, r)
	conn := g.takeConn(t)
	select {
	case ev := <-r.Events:
		if ev.Type != "hello" {
			t.Fatalf("the first event is %q, want hello", ev.Type)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no hello")
	}
	ctx := context.Background()
	send := func(i int) {
		_ = conn.Write(ctx, websocket.MessageText, []byte(fmt.Sprintf(`{"type":"user_typing","channel":"C0SYNTH001","user":"U0SYNTH%03d"}`, i)))
	}
	for i := 0; i < 5; i++ { // four fit, one is dropped
		send(i)
	}
	rtmWait(t, 5*time.Second, "the first drop", func() bool { return dropped.Load() == 1 })
	for i := 0; i < 5; i++ { // the handler takes one as two come: one fits, one is dropped
		<-r.Events
		send(100 + 2*i)
		send(101 + 2*i)
		want := int32(2 + i)
		rtmWait(t, 5*time.Second, "the next drop", func() bool { return dropped.Load() == want })
	}
	out := logs.String()
	if n := strings.Count(out, "event buffer full"); n != 1 {
		t.Errorf("%d \"full\" lines while the handler drained slower than the events came, want one:\n%s", n, out)
	}
	if strings.Contains(out, "has room again") {
		t.Errorf("\"room again\" while the buffer stayed full:\n%s", out)
	}
	for len(r.Events) > 0 { // it catches up
		<-r.Events
	}
	send(999)
	rtmWait(t, 5*time.Second, "the room-again line", func() bool { return strings.Contains(logs.String(), "has room again") })
	if n := strings.Count(logs.String(), "has room again"); n != 1 {
		t.Errorf("%d \"room again\" lines, want one:\n%s", n, logs.String())
	}
}

// The watchdog's test seams (rtm.go). The red commit replaces this file
// with stubs: the tests then run on the code before the watchdog.

func watchTimers(t *testing.T, frames, ticks, every time.Duration) {
	t.Cleanup(SetStallTimers(frames, ticks, every))
}

// stallPongCheck makes the pong check's goroutine stop at its next tick
// until release.
func stallPongCheck(t *testing.T) (release func()) {
	block := make(chan struct{})
	h := func(ctx context.Context) {
		select {
		case <-block:
		case <-ctx.Done():
		}
	}
	rtmPingHook.Store(&h)
	var once sync.Once
	release = func() {
		once.Do(func() {
			rtmPingHook.Store(nil)
			close(block)
		})
	}
	t.Cleanup(release)
	return release
}

func testRTMRequestDeadlineWhileWaitingForWriter(t *testing.T) {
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
