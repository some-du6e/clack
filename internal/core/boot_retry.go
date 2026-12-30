package core

// Boot with no network. A launch at login, or right after a wake, often
// runs before the Wi-Fi is up. Boot's result is final (boot_once.go), and
// the realtime socket, the poll and the event pump only start once it
// succeeds, so a users.conversations that got no answer left the session
// dead until Clack was restarted. Slack keeps trying to boot; so does
// Clack: boot's reads that nothing answered are asked again, with backoff,
// at once on "Try now", a wake or a network change. An answer from Slack,
// an error included, is taken as before.

import (
	"context"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/some-du6e/clack/internal/slack"
)

// The retries' backoff (vars for tests).
var (
	bootRetryBase = time.Second
	bootRetryCap  = 30 * time.Second
)

type bootRetry struct {
	mu   sync.Mutex
	kick chan struct{} // closed by kickBootRetry, then replaced
	// listed closes once users.conversations is settled: from then on the
	// other reads take their failures as they come
	listed  chan struct{}
	stalled atomic.Bool // users.conversations is getting no answer
}

func (b *bootRetry) channels() (kick, listed chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.kick == nil {
		b.kick = make(chan struct{})
	}
	if b.listed == nil {
		b.listed = make(chan struct{})
	}
	return b.kick, b.listed
}

// kickBootRetry ends the boot reads' requests in flight and their waits:
// each asks again at once.
func (a *App) kickBootRetry() {
	b := &a.retry
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.kick != nil {
		close(b.kick)
		b.kick = nil
	}
}

// ConnectionTrouble reports whether connecting to Slack is in trouble, for
// the banner: boot gets no answer, a call got none and no socket is up
// (reach.go), or live updates are on and the socket keeps failing
// (slack.RTM.TroubleConnecting). A boot or a first connect that is merely
// under way isn't.
func (a *App) ConnectionTrouble() bool {
	if a.retry.stalled.Load() {
		return true
	}
	return a.Realtime() && (a.C.Unanswered() && !a.RTM.Live() || a.RTM.TroubleConnecting())
}

// ConnectionBanner is the window's connectivity banner: whether it shows,
// and whether it says the machine is offline rather than that connecting to
// Slack is in trouble.
func (a *App) ConnectionBanner() (offline, show bool) {
	offline = !a.ClientOnline()
	return offline, offline || a.ConnectionTrouble()
}

// RetryConnection is the banner's "Try now": whatever is waiting or hung,
// boot's reads or the socket, starts again now on a new connection.
func (a *App) RetryConnection(why string) {
	a.C.ResetConns()
	a.kickBootRetry()
	a.RTM.Reconnect(why)
}

// bootRead runs one of boot's reads, again while nothing answers it.
// essential is users.conversations, without which boot fails: it is retried
// until answered or the App closes; the others only until it is settled.
func (a *App) bootRead(ctx context.Context, essential bool, f func(context.Context) error) error {
	_, listed := a.retry.channels()
	if essential {
		defer func() {
			if a.retry.stalled.Swap(false) {
				a.emit(Event{Type: "client_online", Connected: a.ClientOnline()}) // redraw the banner
			}
			close(listed)
		}()
	}
	wait := bootRetryBase
	for {
		kick, _ := a.retry.channels()
		actx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			select {
			case <-kick:
				cancel()
			case <-done:
			}
		}()
		// this loop is the backoff: the request guard must not answer for it
		err := f(slack.NoBackoff(actx))
		kicked := actx.Err() != nil && ctx.Err() == nil
		close(done)
		cancel()
		switch {
		case err == nil || ctx.Err() != nil:
			return err
		case kicked:
			continue
		case !slack.Unreachable(err):
			return err
		}
		if essential {
			if !a.retry.stalled.Swap(true) {
				log.Printf("boot: no answer from Slack (%v), trying until there is one", err)
				// show what there is, with the banner, meanwhile
				<-a.warm.done
				a.markDataReady()
				a.emit(Event{Type: "client_online", Connected: a.ClientOnline()})
			}
		}
		var settled <-chan struct{}
		if !essential {
			select {
			case <-listed:
				return err
			default:
				settled = listed
			}
		}
		select {
		case <-ctx.Done():
			return err
		case <-kick:
			wait = bootRetryBase
		case <-settled:
		case <-time.After(wait):
			wait = min(2*wait, bootRetryCap)
		}
	}
}
