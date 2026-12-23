// One trial: a real core.App, client and RTM on a fresh fake Slack, the
// actions tear can take, and what must hold once the app is quiet.

package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

const (
	// converge is how long the app has to reach what an invariant asks for.
	// It is far under the pong timeout (pongAfter), so only Probe can save a
	// half-open socket in time.
	converge  = 8 * time.Second
	pongAfter = 60 * time.Second
	// calm is how long the invariants must hold before the app counts as quiet.
	calm = 200 * time.Millisecond
	// callLimit is how long one call of the app may take before it counts as hung.
	callLimit = 10 * time.Second
	// probeWait is how long Probe's ping has to be answered (5 s in Clack).
	probeWait = time.Second

	bugNoProbe = "no-probe" // planted: an unanswered call never pings the socket
)

type trial struct {
	dir  string
	wire *wire
	fs   *fakeslack.Server
	app  *core.App

	boot      chan error // Boot's result; nil until the boot action
	booted    bool
	bootErr   error
	cut       bool // Slack is unreachable
	bootFault bool // users.conversations gets no answer
	histFault bool // conversations.history gets no answer
	urlFault  bool // client.getWebSocketURL gets no answer: no new socket

	needSockets int64 // websocket upgrades the fake must have seen
	stalled     bool  // the socket went half-open...
	stalledAt   int64 // ...when the fake had seen this many upgrades
	sawNoAnswer bool  // a call of ours got none while Slack was unreachable

	// Known bug "probe-swallowed": RTM's liveness goroutine drops a Probe
	// asked for while an earlier one waits, and that one's answer then clears
	// the later call's Unanswered (rtm.go, core/reach.go). noAnswerAt is when
	// a call of ours last got no answer on a live socket (a probe went out);
	// swallowed is set when the half-open socket's only call came within
	// probeWait of it.
	noAnswerAt time.Time
	swallowed  bool

	broken *replyError // what the last action itself found
}

func openTrial(bug string) (*trial, error) {
	unplugged.Store(false)
	dir, err := os.MkdirTemp("", "tear-connect-*")
	if err != nil {
		return nil, err
	}
	w, err := newWire()
	if err != nil {
		return nil, err
	}
	t := &trial{dir: dir, wire: w, fs: fakeslack.Serve(w, fakeslack.Small)}
	c := slack.New(t.fs.Creds())
	c.HTTP.Transport = loopbackOnly{c.HTTP.Transport}
	t.app = core.New(c, store.New(dir))
	t.app.RTM.SetProbeTimeout(probeWait)
	t.app.RTM.SetTroubleAfter(300 * time.Millisecond)
	if bug == bugNoProbe {
		c.OnReach(func(bool, bool) {})
	}
	t.app.SetRealtime(true) // the socket starts once booted
	return t, nil
}

func (t *trial) close() {
	t.app.SetRealtime(false)
	t.app.Shutdown()
	t.app.Release()
	t.app.C.HTTP.CloseIdleConnections()
	t.wire.setCut(true)
	_ = t.fs.Close()
	_ = os.RemoveAll(t.dir)
}

func (t *trial) sockets() int64 { return t.fs.CallCount("ws") }

// halfOpen: the socket went quiet and no other has been opened since.
func (t *trial) halfOpen() bool { return t.stalled && t.sockets() == t.stalledAt }

func (t *trial) poll() {
	if t.boot != nil && !t.booted {
		select {
		case err := <-t.boot:
			t.booted, t.bootErr = true, err
		default:
		}
	}
}

// violation is the first invariant that doesn't hold now. It only reads.
func (t *trial) violation() *replyError {
	t.poll()
	if t.broken != nil {
		return t.broken
	}
	offline, banner := t.app.ConnectionBanner()
	live := t.app.RTM.Live()
	state := fmt.Sprintf("(banner=%v offline=%v live=%v unanswered=%v booted=%v cut=%v unplugged=%v)",
		banner, offline, live, t.app.C.Unanswered(), t.booted, t.cut, unplugged.Load())
	if t.booted && t.bootErr != nil {
		return assertion("boot-recovers", fmt.Sprintf("Boot gave up: %v %s", t.bootErr, state))
	}
	if unplugged.Load() && !(offline && banner) {
		return assertion("offline-banner", "the machine has no network and no offline banner shows "+state)
	}
	if t.cut {
		if live {
			return assertion("dead-socket-noticed", "the connection was cut and the socket still counts as live "+state)
		}
		if t.boot != nil && !t.booted && !banner {
			return assertion("banner-when-boot-unanswered", "boot gets no answer and no banner shows "+state)
		}
		if t.sawNoAnswer && !banner {
			return assertion("banner-when-unanswered", "a call got no answer, no socket is up and no banner shows "+state)
		}
		return nil
	}
	if offline {
		return assertion("banner-clears", "the network is back and the app still says offline "+state)
	}
	if t.boot != nil && !t.booted {
		if !t.bootFault {
			return assertion("boot-recovers", "Slack answers and boot hasn't finished "+state)
		}
		if !banner {
			return assertion("banner-when-boot-unanswered", "boot gets no answer and no banner shows "+state)
		}
		return nil
	}
	if !t.booted {
		if banner {
			return assertion("no-banner-when-healthy", "a banner shows before boot on a working network "+state)
		}
		return nil
	}
	// no URL, so the client dials Slack's default gateway, which loopbackOnly
	// refuses: the connects keep failing
	if t.urlFault && !live {
		if !banner {
			return assertion("banner-when-socket-failing", "connects keep failing and no banner shows "+state)
		}
		return nil
	}
	if !live {
		return assertion("socket-reconnects", "Slack is reachable and no socket has said hello "+state)
	}
	if n := t.sockets(); n < t.needSockets {
		if t.swallowed {
			return knownBug("probe-swallowed", "a call got no answer on a half-open socket while an earlier probe waited: its own probe was dropped, so the dead socket stands until the pong timeout "+state)
		}
		return assertion("socket-reconnects", fmt.Sprintf("the dead socket wasn't replaced: %d upgrades, want %d %s", n, t.needSockets, state))
	}
	if !t.halfOpen() && t.fs.Sockets() < 1 {
		return assertion("socket-reconnects", "the fake holds no live socket "+state)
	}
	if banner {
		return assertion("no-banner-when-healthy", "a banner shows over a live socket "+state)
	}
	return nil
}

// quiet waits until the invariants have held for calm, or converge is up;
// check reports whatever still doesn't hold.
func (t *trial) quiet() {
	deadline := time.Now().Add(converge)
	var since time.Time
	for time.Now().Before(deadline) {
		switch {
		case t.violation() != nil:
			since = time.Time{}
		case since.IsZero():
			since = time.Now()
		case time.Since(since) >= calm:
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// call runs f on the app, failing the trial if it never returns.
func (t *trial) call(what string, f func(context.Context) error) (error, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), callLimit/2)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f(ctx) }()
	select {
	case err := <-done:
		return err, true
	case <-time.After(callLimit):
		buf := make([]byte, 1<<20)
		fmt.Fprintf(os.Stderr, "%s\n", buf[:runtime.Stack(buf, true)])
		t.broken = assertion("no-deadlock", what+" didn't return, past its own context's deadline")
		return nil, false
	}
}

func (t *trial) load() {
	channels := t.fs.ChannelIDs()
	half, live := t.halfOpen(), t.app.RTM.Live()
	// an older page always asks Slack, whatever is cached
	err, returned := t.call("History", func(ctx context.Context) error {
		_, err := t.app.History(ctx, channels[0], "9999999999.000000")
		return err
	})
	if !returned {
		return
	}
	switch {
	case !t.cut && !t.histFault:
		if err != nil {
			t.broken = assertion("load-recovers", fmt.Sprintf("Slack answers and a history load failed: %v", err))
		}
	case slack.Unreachable(err):
		if half {
			t.noteHalfOpenCall()
		}
		if live {
			t.noAnswerAt = time.Now()
		}
		if t.cut {
			t.sawNoAnswer = true
		} else if half {
			t.needSockets = max(t.needSockets, t.stalledAt+1) // Probe's to notice
		}
	default:
		t.broken = assertion("load-unanswered", fmt.Sprintf("a load nothing answers returned %v", err))
	}
}

// noteHalfOpenCall notes a call that got no answer on a half-open socket.
func (t *trial) noteHalfOpenCall() {
	if !t.noAnswerAt.IsZero() && time.Since(t.noAnswerAt) < probeWait {
		t.swallowed = true
	}
}

// dropsSocket notes that the socket that is up now has to be replaced.
func (t *trial) dropsSocket() {
	if t.app.RTM.Live() {
		t.needSockets = max(t.needSockets, t.sockets()+1)
	}
}

func (t *trial) act(op string) {
	t.broken = nil
	t.poll()
	switch op {
	case "boot":
		done := make(chan error, 1)
		t.boot = done
		app := t.app
		go func() { done <- app.Boot(context.Background()) }()
	case "cut": // Slack is unreachable; the machine doesn't know
		t.dropsSocket()
		t.cut = true
		t.wire.setCut(true)
	case "unplug":
		t.dropsSocket()
		t.cut = true
		unplugged.Store(true)
		netEpoch.Add(1)
		t.wire.setCut(true)
		// the watcher forgets unanswered calls when the addresses change
		t.sawNoAnswer = false
	case "restore":
		t.cut, t.sawNoAnswer = false, false
		t.wire.setCut(false)
		if unplugged.Swap(false) {
			netEpoch.Add(1)
		}
	case "wake": // the watcher sees the network change
		if !t.cut {
			t.dropsSocket()
		}
		t.sawNoAnswer = false
		netEpoch.Add(1)
	case "tryNow":
		if !t.cut {
			t.dropsSocket()
		}
		t.app.RetryConnection("tear")
	case "dropSocket":
		t.dropsSocket()
		t.fs.DropSockets()
	case "stallSocket": // half-open: nothing closes, pings go unanswered
		t.stalled, t.stalledAt, t.swallowed = true, t.sockets(), false
		t.fs.StallSockets()
	case "stallThenCall": // the same, and a call that gets no answer
		t.stalled, t.stalledAt, t.swallowed = true, t.sockets(), false
		t.fs.StallSockets()
		t.noteHalfOpenCall()
		t.noAnswerAt = time.Now()
		t.fs.SetFault("team.info", fakeslack.Fault{HangUp: true})
		err, returned := t.call("team.info", func(ctx context.Context) error {
			return t.app.C.Call(slack.NoBackoff(ctx), "team.info", nil, nil)
		})
		t.fs.SetFault("team.info", fakeslack.Fault{})
		if returned && !slack.Unreachable(err) {
			t.broken = assertion("load-unanswered", fmt.Sprintf("a call nothing answers returned %v", err))
		}
		t.needSockets = max(t.needSockets, t.stalledAt+1)
	case "failBoot":
		t.bootFault = true
		t.fs.SetFault("users.conversations", fakeslack.Fault{HangUp: true})
	case "okBoot":
		t.bootFault = false
		t.fs.SetFault("users.conversations", fakeslack.Fault{})
	case "failHistory":
		t.histFault = true
		t.fs.SetFault("conversations.history", fakeslack.Fault{HangUp: true})
	case "okHistory":
		t.histFault = false
		t.fs.SetFault("conversations.history", fakeslack.Fault{})
	case "failSocketURL":
		t.urlFault = true
		t.fs.SetFault("client.getWebSocketURL", fakeslack.Fault{HangUp: true})
	case "okSocketURL":
		t.urlFault = false
		t.fs.SetFault("client.getWebSocketURL", fakeslack.Fault{})
	case "load":
		t.load()
	default:
		t.broken = defect("unknown action %q", op)
		return
	}
	t.quiet()
}

type action struct {
	Op string `json:"op"`
}

type choice struct {
	Weight int    `json:"weight"`
	Action action `json:"action"`
}

// choices is what can happen next.
func (t *trial) choices() []choice {
	t.poll()
	var out []choice
	add := func(weight int, op string) { out = append(out, choice{weight, action{op}}) }
	if t.boot == nil {
		add(6, "boot")
		if t.bootFault {
			add(1, "okBoot")
		} else {
			add(2, "failBoot")
		}
	} else if t.bootFault && !t.booted {
		add(3, "okBoot")
	}
	if t.cut {
		add(4, "restore")
	} else {
		add(2, "cut")
		add(1, "unplug")
	}
	add(1, "wake")
	add(1, "tryNow")
	if t.urlFault {
		add(2, "okSocketURL")
	} else {
		add(1, "failSocketURL")
	}
	if !t.booted {
		return out
	}
	add(3, "load")
	if t.histFault {
		add(1, "okHistory")
	} else {
		add(2, "failHistory")
	}
	if !t.cut && !t.halfOpen() {
		add(1, "dropSocket")
		add(1, "stallSocket")
		add(2, "stallThenCall")
	}
	return out
}
