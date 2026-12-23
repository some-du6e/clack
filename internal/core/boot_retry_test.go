package core

import (
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
)

func setBootRetry(t *testing.T, d time.Duration) {
	base, limit := bootRetryBase, bootRetryCap
	bootRetryBase, bootRetryCap = d, d
	t.Cleanup(func() { bootRetryBase, bootRetryCap = base, limit })
}

// A launch with no network: boot keeps asking and reports the trouble, then
// finishes once Slack answers.
func TestBootRetriesUntilSlackAnswers(t *testing.T) {
	setBootRetry(t, 10*time.Millisecond)
	fs := bootFS(t)
	fs.SetFault("users.conversations", fakeslack.Fault{HangUp: true})
	a := bootApp(t, fs)
	done := make(chan error, 1)
	go func() { done <- a.Boot(bgCtx()) }()
	waitFor(t, "the trouble", bootWait, a.ConnectionTrouble)
	select {
	case err := <-done:
		t.Fatalf("Boot gave up: %v", err)
	default:
	}
	fs.SetFault("users.conversations", fakeslack.Fault{})
	if err := recvErr(t, done, "Boot"); err != nil {
		t.Fatal(err)
	}
	if a.ConnectionTrouble() {
		t.Error("trouble stands after boot")
	}
}

// "Try now" ends the wait between tries.
func TestRetryConnectionSkipsBootBackoff(t *testing.T) {
	setBootRetry(t, time.Hour)
	fs := bootFS(t)
	fs.SetFault("users.conversations", fakeslack.Fault{HangUp: true})
	a := bootApp(t, fs)
	done := make(chan error, 1)
	go func() { done <- a.Boot(bgCtx()) }()
	waitFor(t, "the trouble", bootWait, a.ConnectionTrouble)
	fs.SetFault("users.conversations", fakeslack.Fault{})
	a.RetryConnection("test")
	if err := recvErr(t, done, "Boot after Try now"); err != nil {
		t.Fatal(err)
	}
}

// A request hung on a dead path is abandoned and sent again at once.
func TestRetryConnectionAbandonsHungBootCall(t *testing.T) {
	fs := bootFS(t)
	gate := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(gate) }) })
	var calls atomic.Int32
	fs.SetHook(func(m string, _ url.Values) (any, bool) {
		if m == "users.conversations" && calls.Add(1) == 1 {
			<-gate
		}
		return nil, false
	})
	a := bootApp(t, fs)
	done := make(chan error, 1)
	go func() { done <- a.Boot(bgCtx()) }()
	waitFor(t, "the hung call", bootWait, func() bool { return calls.Load() == 1 })
	a.RetryConnection("test")
	if err := recvErr(t, done, "Boot after Try now"); err != nil {
		t.Fatal(err)
	}
}
