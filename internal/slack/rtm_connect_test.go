package slack

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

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
func TestRTMGatewayLookupTimesOut(t *testing.T) {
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
func TestRTMTroubleConnecting(t *testing.T) {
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

func TestUnreachable(t *testing.T) {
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
