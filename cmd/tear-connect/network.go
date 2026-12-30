// The network between Clack and the fake Slack, and the machine's own view
// of it.

package main

import (
	"errors"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
)

// wire is the fake's listener with the cable in our hands: while it is cut,
// every connection is closed and new ones are closed on arrival, HTTP and
// websocket alike.
type wire struct {
	net.Listener
	mu    sync.Mutex
	cut   bool
	conns map[*wireConn]struct{}
}

type wireConn struct {
	net.Conn
	w *wire
}

func newWire() (*wire, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	return &wire{Listener: ln, conns: map[*wireConn]struct{}{}}, nil
}

func (w *wire) Accept() (net.Conn, error) {
	for {
		c, err := w.Listener.Accept()
		if err != nil {
			return nil, err
		}
		w.mu.Lock()
		if w.cut {
			w.mu.Unlock()
			_ = c.Close()
			continue
		}
		wc := &wireConn{Conn: c, w: w}
		w.conns[wc] = struct{}{}
		w.mu.Unlock()
		return wc, nil
	}
}

func (c *wireConn) Close() error {
	c.w.mu.Lock()
	delete(c.w.conns, c)
	c.w.mu.Unlock()
	return c.Conn.Close()
}

func (w *wire) setCut(cut bool) {
	w.mu.Lock()
	w.cut = cut
	var dead []*wireConn
	if cut {
		for c := range w.conns {
			dead = append(dead, c)
		}
	}
	w.mu.Unlock()
	for _, c := range dead {
		_ = c.Close()
	}
}

// loopbackOnly refuses everything but the fake. Without client.getWebSocketURL
// the client dials Slack's default gateway; a test must never reach it.
type loopbackOnly struct{ base http.RoundTripper }

func (t loopbackOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if ip := net.ParseIP(r.URL.Hostname()); ip == nil || !ip.IsLoopback() {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("tear: only the fake Slack is reachable")}
	}
	return t.base.RoundTrip(r)
}

func (t loopbackOnly) CloseIdleConnections() {
	if c, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// The machine's network as core's watcher reads it (core.SetNetworkWatch).
var (
	unplugged atomic.Bool
	netEpoch  atomic.Int64
)

func machineOnline() bool { return !unplugged.Load() }
func fingerprint() string { return "net=" + strconv.FormatInt(netEpoch.Load(), 10) }
