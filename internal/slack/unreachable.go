package slack

import (
	"context"
	"errors"
	"net/http"
)

// Unreachable reports whether err is a call Slack never answered (the
// connection failing, timing out or being cut) or a gateway's answer that
// it couldn't reach Slack (502, 503, 504): worth asking again once the
// network is back. An answer from Slack, or a request Clack refused to
// send, isn't.
func Unreachable(err error) bool {
	if err == nil || refusal(err) {
		return false
	}
	var te *transportError
	if errors.As(err, &te) {
		return true
	}
	var he *HTTPError
	if errors.As(err, &he) {
		switch he.Status {
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
	}
	return false
}

// noteReach records how a call went for Unanswered: set by one Slack never
// answered, cleared by any answer. A call that says neither (cancelled,
// never sent) leaves it. client.getWebSocketURL is left out: the realtime
// socket counts its own failed connects (RTM.TroubleConnecting).
func (c *Client) noteReach(method string, err error) {
	if method == "client.getWebSocketURL" || errors.Is(err, context.Canceled) {
		return
	}
	var se *Error
	var he *HTTPError
	switch {
	case Unreachable(err):
		c.setUnanswered(true)
	case err == nil || errors.As(err, &se) || errors.As(err, &he) || errors.Is(err, RateLimited):
		c.setUnanswered(false)
	}
}

// Unanswered reports that the latest call to settle got no answer from
// Slack (Unreachable).
func (c *Client) Unanswered() bool { return c.unanswered.Load()&1 != 0 }

// UnansweredMark is the unanswered calls so far, for ClearUnansweredSince.
func (c *Client) UnansweredMark() uint64 { return c.unanswered.Load() }

// ClearUnansweredSince takes back what Unanswered holds unless a call has
// gone unanswered since mark was taken: the socket's ping, sent then, was
// answered, so the earlier calls' failures were their own.
func (c *Client) ClearUnansweredSince(mark uint64) {
	if mark&1 != 0 && c.unanswered.CompareAndSwap(mark, mark-1) {
		c.reachChanged(false, true)
	}
}

// ForgetUnanswered clears Unanswered and drops the guard's backoff
// of calls that got no answer: they failed on a network path that is gone,
// or Slack has been reached since, so they can be asked again now.
func (c *Client) ForgetUnanswered() {
	c.forgetNoAnswer()
	c.setUnanswered(false)
}

// OnReach sets what runs when Unanswered changes, and on every further
// unanswered call. It runs on the call's goroutine.
func (c *Client) OnReach(f func(unanswered, changed bool)) { c.onReach.Store(&f) }

func (c *Client) setUnanswered(v bool) {
	for {
		old := c.unanswered.Load()
		next := old &^ 1
		if v {
			next = old&^1 + 3 // one more unanswered call, the bit set
		}
		if c.unanswered.CompareAndSwap(old, next) {
			c.reachChanged(v, (old&1 != 0) != v)
			return
		}
	}
}

func (c *Client) reachChanged(v, changed bool) {
	if f := c.onReach.Load(); f != nil && (v || changed) {
		(*f)(v, changed)
	}
}
