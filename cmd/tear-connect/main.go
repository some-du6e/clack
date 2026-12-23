// Command tear-connect is a Tear (github.com/anomalyco/tear) model-test host
// for Clack's connectivity: boot, the realtime socket, unanswered calls and
// the "trouble connecting" banner. It drives the real core.App, slack.Client
// and RTM against internal/fakeslack over a loopback connection it can cut.
//
//	go build -o /tmp/tear-connect ./cmd/tear-connect
//	tear test --host /tmp/tear-connect --runs 200
//
// The invariants (trial.violation) are checked once the app is quiet:
// no-banner-when-healthy, offline-banner, banner-when-unanswered,
// banner-when-boot-unanswered, banner-clears, boot-recovers, load-recovers,
// banner-when-socket-failing, load-unanswered, dead-socket-noticed, socket-reconnects (half-open sockets
// included), no-deadlock and no-goroutine-leak. A panic ends the host, which
// tear reports. --plant-bug stops unanswered calls from probing the socket.
//
// The app runs on real goroutines, sockets and (shortened) timers, so a replay
// token repeats the actions, not the scheduling.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"runtime"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/slack"
)

const testID = "connectivity"

type host struct {
	t          *trial
	opened     int
	goroutines int // the count before the second trial
}

// leaked waits for the closed trials' goroutines to end. The first trial
// starts whatever lives as long as the process, so the second sets the mark.
func (h *host) leaked() *replyError {
	if h.opened == 0 {
		return nil
	}
	const slop = 15
	deadline := time.Now().Add(5 * time.Second)
	for {
		n := runtime.NumGoroutine()
		if h.opened == 1 {
			time.Sleep(time.Second)
			h.goroutines = runtime.NumGoroutine()
			return nil
		}
		if n <= h.goroutines+slop {
			return nil
		}
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<20)
			fmt.Fprintf(os.Stderr, "%s\n", buf[:runtime.Stack(buf, true)])
			return assertion("no-goroutine-leak", fmt.Sprintf("%d goroutines after %d trials, %d after the first", n, h.opened, h.goroutines))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (h *host) handle(q request) (any, *replyError) {
	switch q.Op {
	case "describe":
		return map[string]any{"tests": []any{map[string]any{
			"id": testID, "description": "boot, reconnect and the connectivity banner",
			"maxSteps": 10, "bug": bugNoProbe, "hosts": []string{"app"},
		}}}, nil
	case "open":
		if fail := h.leaked(); fail != nil {
			return nil, fail
		}
		bug := ""
		if q.Bug != nil {
			bug = *q.Bug
		}
		t, err := openTrial(bug)
		if err != nil {
			return nil, defect("open: %v", err)
		}
		h.t, h.opened = t, h.opened+1
		return nil, nil
	}
	if h.t == nil {
		return nil, &replyError{Kind: "not-open", Message: q.Op + " before open"}
	}
	switch q.Op {
	case "choices":
		return map[string]any{"choices": h.t.choices()}, nil
	case "act":
		var a action
		if err := json.Unmarshal(q.Action, &a); err != nil {
			return nil, defect("action: %v", err)
		}
		h.t.act(a.Op)
		return map[string]any{"op": a.Op}, nil
	case "settle":
		offline, banner := h.t.app.ConnectionBanner()
		return map[string]any{"booted": h.t.booted, "banner": banner, "offline": offline, "live": h.t.app.RTM.Live()}, nil
	case "check":
		return nil, h.t.violation()
	case "reply", "turn":
		return nil, nil
	case "close":
		h.t.close()
		h.t = nil
		return nil, nil
	}
	return nil, &replyError{Kind: "protocol", Message: "unknown op " + q.Op}
}

func main() {
	in, out, err := channel()
	if err != nil {
		log.Fatal(err)
	}
	home, err := os.MkdirTemp("", "tear-connect-home-*")
	if err != nil {
		log.Fatal(err)
	}
	// nothing of the machine's own Clack is read or written
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"} {
		os.Setenv(k, home)
	}
	core.SetNetworkWatch(machineOnline, fingerprint, 50*time.Millisecond, 20*time.Millisecond)
	core.SetBootRetryTimers(50*time.Millisecond, 400*time.Millisecond)
	slack.SetReconnectTimers(50*time.Millisecond, 400*time.Millisecond, 400*time.Millisecond)
	slack.SetPingTimers(200*time.Millisecond, pongAfter)
	// the request guard's backoff of a repeated failure, shorter than a step
	slack.BackoffBase, slack.BackoffMax = 10*time.Millisecond, 50*time.Millisecond
	err = serve(in, out, (&host{}).handle)
	_ = os.RemoveAll(home)
	if err != nil {
		log.Fatal(err)
	}
}
