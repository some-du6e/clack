package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// bootWait bounds every wait in these tests, so a deadlock fails instead of
// hanging the run.
const bootWait = 20 * time.Second

// bootFS starts a fake Slack for one boot test.
func bootFS(t *testing.T) *fakeslack.Server {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	return fs
}

// bootApp is an App on fs that has not booted.
func bootApp(t *testing.T, fs *fakeslack.Server) *App {
	t.Helper()
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	return a
}

// bootCalls counts fs's calls by method. With hold, users.conversations (the
// boot's first call) is held until release is called, so a boot sits in
// progress while the test does other things.
func bootCalls(t *testing.T, fs *fakeslack.Server, hold bool) (count func(method string) int, release func()) {
	t.Helper()
	var mu sync.Mutex
	n := map[string]int{}
	gate := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	if !hold {
		release()
	}
	fs.SetHook(func(m string, _ url.Values) (any, bool) {
		mu.Lock()
		n[m]++
		mu.Unlock()
		if m == "users.conversations" {
			<-gate
		}
		return nil, false
	})
	t.Cleanup(func() { release(); fs.SetHook(nil) })
	count = func(method string) int {
		mu.Lock()
		defer mu.Unlock()
		return n[method]
	}
	return count, release
}

// bootedEvents counts the "booted" events a delivers from now on.
func bootedEvents(t *testing.T, a *App) func() int {
	t.Helper()
	evs, stop := a.Subscribe()
	t.Cleanup(stop)
	var mu sync.Mutex
	n := 0
	go func() {
		for ev := range evs {
			if ev.Type == "booted" {
				mu.Lock()
				n++
				mu.Unlock()
			}
		}
	}()
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		return n
	}
}

// readyClosed reports whether Ready is closed, without waiting.
func readyClosed(a *App) bool {
	select {
	case <-a.Ready():
		return true
	default:
		return false
	}
}

// bootFinished waits for the boot goroutine to finish, if one started. An
// App that never booted has none, and passes.
func bootFinished(t *testing.T, a *App) {
	t.Helper()
	a.life.mu.Lock()
	done := a.life.done
	a.life.mu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(bootWait):
		t.Fatal("the boot goroutine is still running: it leaked")
	}
}

// recvErr receives one boot result, failing the test if it never comes.
func recvErr(t *testing.T, ch <-chan error, what string) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(bootWait):
		t.Fatalf("%s did not return (deadlock)", what)
	}
	return nil
}

// snapshotWithin runs Snapshot and fails the test if it blocks.
func snapshotWithin(t *testing.T, a *App) Snapshot {
	t.Helper()
	out := make(chan Snapshot, 1)
	go func() { out <- a.Snapshot() }()
	select {
	case s := <-out:
		return s
	case <-time.After(bootWait):
		t.Fatal("Snapshot blocked on a boot that never finishes")
	}
	return Snapshot{}
}

func bgCtx() context.Context { return context.Background() }

func setBootRetry(t *testing.T, d time.Duration) {
	base, limit := bootRetryBase, bootRetryCap
	bootRetryBase, bootRetryCap = d, d
	t.Cleanup(func() { bootRetryBase, bootRetryCap = base, limit })
}

func BenchmarkLoadCacheBaseOnly(b *testing.B) {
	fs := perfServer(b)
	dir := b.TempDir()
	a := bootOnce(b, fs, dir)
	time.Sleep(time.Second)
	_ = a.Close()
	shutdown(a)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		store.New(dir).LoadCacheBaseOnly()
	}
}

func TestBoot(t *testing.T) {
	t.Run("RepeatIsOneTime", func(t *testing.T) {
		fs := bootFS(t)
		count, _ := bootCalls(t, fs, false)
		a := bootApp(t, fs)
		booted := bootedEvents(t, a)
		if err := a.Boot(bgCtx()); err != nil {
			t.Fatal(err)
		}
		base := count("users.conversations")
		if base != 1 {
			t.Fatalf("first Boot made %d users.conversations calls, want 1", base)
		}
		for i := range 3 {
			if err := a.Boot(bgCtx()); err != nil {
				t.Fatalf("repeat Boot %d: %v", i, err)
			}
		}
		if got := count("users.conversations"); got != base {
			t.Errorf("repeat Boots made %d more users.conversations calls, want none", got-base)
		}
		if !readyClosed(a) {
			t.Error("Ready is open after Boot")
		}
		waitFor(t, "the booted event", bootWait, func() bool { return booted() == 1 })
		time.Sleep(50 * time.Millisecond) // a second boot's event would land here
		if got := booted(); got != 1 {
			t.Errorf("booted events = %d, want 1", got)
		}
	})

	t.Run("ConcurrentCallersRunOnce", func(t *testing.T) {
		fs := bootFS(t)
		count, _ := bootCalls(t, fs, false)
		a := bootApp(t, fs)
		const callers = 16
		errs := make(chan error, callers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				err := a.Boot(bgCtx())
				if err == nil && !readyClosed(a) {
					err = errors.New("Boot returned before Ready closed")
				}
				errs <- err
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Errorf("concurrent Boot: %v", err)
			}
		}
		if got := count("users.conversations"); got != 1 {
			t.Errorf("users.conversations calls = %d, want 1", got)
		}
	})

	t.Run("WaiterCancelLeavesBootRunning", func(t *testing.T) {
		fs := bootFS(t)
		count, release := bootCalls(t, fs, true)
		a := bootApp(t, fs)
		owner := make(chan error, 1)
		go func() { owner <- a.Boot(bgCtx()) }()
		waitFor(t, "the owner's first call", bootWait, func() bool { return count("users.conversations") == 1 })

		// A waiter whose context is done returns at once and boots nothing.
		cctx, cancel := context.WithCancel(bgCtx())
		cancel()
		if err := a.Boot(cctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled waiter: err = %v, want context.Canceled", err)
		}
		if readyClosed(a) {
			t.Fatal("a cancelled waiter closed Ready while the boot was held")
		}
		release()
		if err := recvErr(t, owner, "the owner's Boot"); err != nil {
			t.Fatalf("owner's Boot after the cancelled waiter: %v", err)
		}
		if err := a.Boot(bgCtx()); err != nil {
			t.Errorf("Boot after the owner finished: %v", err)
		}
		if got := count("users.conversations"); got != 1 {
			t.Errorf("users.conversations calls = %d, want 1", got)
		}
	})

	t.Run("FailureIsKeptNotRetried", func(t *testing.T) {
		fs := bootFS(t)
		count, release := bootCalls(t, fs, true)
		// AfterHandle: the call goes through the hook (which holds it) before
		// the error is sent. A fault that answers first would skip the hook.
		fs.SetFault("users.conversations", fakeslack.Fault{Error: "internal_error", AfterHandle: true})
		t.Cleanup(func() { fs.SetFault("users.conversations", fakeslack.Fault{}) })
		a := bootApp(t, fs)

		owner := make(chan error, 1)
		go func() { owner <- a.Boot(bgCtx()) }()
		waitFor(t, "the owner's first call", bootWait, func() bool { return count("users.conversations") == 1 })

		const waiters = 8
		got := make(chan error, waiters)
		for range waiters {
			go func() { got <- a.Boot(bgCtx()) }()
		}
		release()
		first := recvErr(t, owner, "the owner's Boot")
		if first == nil {
			t.Fatal("Boot succeeded against a failing users.conversations")
		}
		for range waiters {
			if err := recvErr(t, got, "a waiter's Boot"); err == nil || err.Error() != first.Error() {
				t.Errorf("waiter err = %v, want the owner's %v", err, first)
			}
		}
		if !readyClosed(a) {
			t.Error("a failed Boot left Ready open")
		}

		// Slack recovers, but the failed boot is not retried.
		fs.SetFault("users.conversations", fakeslack.Fault{})
		base := count("users.conversations")
		for i := range 2 {
			if err := a.Boot(bgCtx()); err == nil || err.Error() != first.Error() {
				t.Errorf("repeat Boot %d: err = %v, want the first boot's %v", i, err, first)
			}
		}
		if n := count("users.conversations"); n != base {
			t.Errorf("repeat Boots after a failure made %d calls, want none", n-base)
		}
		if err := a.BootErr(); err == nil {
			t.Error("BootErr is nil after a failed Boot")
		}
	})

	// A first caller whose context ends does not poison the boot: the boot runs
	// on the App's own context, so it finishes, and later callers get its result.
	t.Run("CancelledFirstCallerDoesNotPoisonBoot", func(t *testing.T) {
		fs := bootFS(t)
		count, _ := bootCalls(t, fs, false)
		a := bootApp(t, fs)
		cctx, cancel := context.WithCancel(bgCtx())
		cancel()
		if err := a.Boot(cctx); err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled first caller: err = %v, want nil or context.Canceled", err)
		}
		select {
		case <-a.Ready():
		case <-time.After(bootWait):
			t.Fatal("the boot did not finish after its first caller's context ended")
		}
		if err := a.Boot(bgCtx()); err != nil {
			t.Fatalf("Boot after the boot finished: %v, want nil", err)
		}
		if got := count("users.conversations"); got != 1 {
			t.Errorf("users.conversations calls = %d, want 1", got)
		}
		if s := a.Snapshot(); len(s.Convs) == 0 {
			t.Error("the boot finished with no conversations")
		}
	})

	// The first owner's context ends mid-boot (a UI detaching): the owner returns
	// its own ctx error, the boot keeps going, and a new owner that attaches
	// mid-boot gets the boot's real result.
	t.Run("OwnerCancelMidBootHandsOff", func(t *testing.T) {
		fs := bootFS(t)
		count, release := bootCalls(t, fs, true)
		a := bootApp(t, fs)
		cctx, cancel := context.WithCancel(bgCtx())
		first := make(chan error, 1)
		go func() { first <- a.Boot(cctx) }()
		waitFor(t, "the boot's first call", bootWait, func() bool { return count("users.conversations") == 1 })

		second := make(chan error, 1)
		go func() { second <- a.Boot(bgCtx()) }()
		cancel()
		if err := recvErr(t, first, "the detached owner's Boot"); !errors.Is(err, context.Canceled) {
			t.Fatalf("detached owner: err = %v, want context.Canceled", err)
		}
		if readyClosed(a) {
			t.Fatal("the detached owner closed Ready while the boot was held")
		}
		release()
		if err := recvErr(t, second, "the attached owner's Boot"); err != nil {
			t.Fatalf("attached owner: %v, want the boot's nil", err)
		}
		if !readyClosed(a) {
			t.Error("Ready is open after the boot")
		}
		if got := count("users.conversations"); got != 1 {
			t.Errorf("users.conversations calls = %d, want 1", got)
		}
	})

	t.Run("ServeOfflineIsOneTime", func(t *testing.T) {
		fs := bootFS(t)
		count, _ := bootCalls(t, fs, false)
		a := bootApp(t, fs)
		a.ServeOffline()
		a.ServeOffline() // a repeat does nothing and doesn't close ready again
		if err := a.Boot(bgCtx()); !errors.Is(err, ErrServedOffline) {
			t.Fatalf("Boot after ServeOffline: err = %v, want ErrServedOffline", err)
		}
		if !readyClosed(a) {
			t.Error("Ready is open after ServeOffline")
		}
		select {
		case <-a.DataReady():
		default:
			t.Error("DataReady is open after ServeOffline")
		}
		if n := count("users.conversations"); n != 0 {
			t.Errorf("ServeOffline App made %d users.conversations calls, want none", n)
		}
	})

	t.Run("ServeOfflineAfterBootIsNoOp", func(t *testing.T) {
		fs := bootFS(t)
		a := bootApp(t, fs)
		if err := a.Boot(bgCtx()); err != nil {
			t.Fatal(err)
		}
		a.ServeOffline() // ready is closed already: must not panic
		if err := a.Boot(bgCtx()); err != nil {
			t.Errorf("Boot after Boot and ServeOffline: %v", err)
		}
		if !readyClosed(a) {
			t.Error("Ready is open after Boot")
		}
	})

	// Release before any boot: Boot is ErrReleased, nothing is called, and
	// Snapshot and DataReady don't block on a boot that will never run.
	t.Run("ReleaseBeforeBootUnblocksSnapshot", func(t *testing.T) {
		fs := bootFS(t)
		count, _ := bootCalls(t, fs, false)
		a := bootApp(t, fs)
		a.Release()
		if err := a.Boot(bgCtx()); !errors.Is(err, ErrReleased) {
			t.Fatalf("Boot after Release: err = %v, want ErrReleased", err)
		}
		if n := count("users.conversations"); n != 0 {
			t.Errorf("Boot after Release made %d calls, want none", n)
		}
		if !readyClosed(a) {
			t.Error("Ready is open after Release before boot")
		}
		select {
		case <-a.DataReady():
		case <-time.After(bootWait):
			t.Error("DataReady is open after Release before boot")
		}
		snapshotWithin(t, a)
		bootFinished(t, a)
	})

	// Release in every state: Boot reports ErrReleased, ready closes, and
	// Snapshot answers.
	t.Run("ReleaseFromEveryStateBlocksBoot", func(t *testing.T) {
		prep := map[string]func(t *testing.T, fs *fakeslack.Server, a *App){
			"idle":   func(*testing.T, *fakeslack.Server, *App) {},
			"served": func(_ *testing.T, _ *fakeslack.Server, a *App) { a.ServeOffline() },
			"done": func(t *testing.T, _ *fakeslack.Server, a *App) {
				if err := a.Boot(bgCtx()); err != nil {
					t.Fatal(err)
				}
			},
			"failed": func(t *testing.T, fs *fakeslack.Server, a *App) {
				fs.SetFault("users.conversations", fakeslack.Fault{Error: "internal_error"})
				if err := a.Boot(bgCtx()); err == nil {
					t.Fatal("the boot succeeded against a fault")
				}
				fs.SetFault("users.conversations", fakeslack.Fault{})
			},
		}
		for _, name := range []string{"idle", "served", "done", "failed"} {
			t.Run(name, func(t *testing.T) {
				fs := bootFS(t)
				a := bootApp(t, fs)
				prep[name](t, fs, a)
				a.Release()
				if err := a.Boot(bgCtx()); !errors.Is(err, ErrReleased) {
					t.Fatalf("Boot after Release from %s: err = %v, want ErrReleased", name, err)
				}
				if !readyClosed(a) {
					t.Error("Ready is open after Release")
				}
				snapshotWithin(t, a)
				bootFinished(t, a)
			})
		}
	})

	// Release while the boot is held mid-call: Release stops the boot's work, so
	// the owner returns ErrReleased without the held call ever answering,
	// Snapshot doesn't block, and the boot goroutine ends.
	t.Run("ReleaseMidBootStopsBoot", func(t *testing.T) {
		fs := bootFS(t)
		count, _ := bootCalls(t, fs, true) // held until the test's cleanup
		a := bootApp(t, fs)
		owner := make(chan error, 1)
		go func() { owner <- a.Boot(bgCtx()) }()
		waitFor(t, "the boot's first call", bootWait, func() bool { return count("users.conversations") == 1 })

		snap := make(chan Snapshot, 1)
		go func() { snap <- a.Snapshot() }() // waits for the boot until Release
		a.Release()
		select {
		case <-snap:
		case <-time.After(bootWait):
			t.Fatal("Snapshot blocked after Release interrupted the boot")
		}
		if err := recvErr(t, owner, "the interrupted owner's Boot"); !errors.Is(err, ErrReleased) {
			t.Fatalf("interrupted boot: err = %v, want ErrReleased", err)
		}
		bootFinished(t, a)
		if err := a.Boot(bgCtx()); !errors.Is(err, ErrReleased) {
			t.Errorf("Boot after the interrupted boot: %v, want ErrReleased", err)
		}
		if got := count("users.conversations"); got != 1 {
			t.Errorf("users.conversations calls = %d, want 1", got)
		}
	})

	// Boot, ServeOffline, Release, and Snapshot race. Whatever wins, nothing
	// panics or deadlocks, ready closes once, the boot goroutine ends, and every
	// Boot gets nil, ErrReleased, or ErrServedOffline.
	t.Run("ConcurrentBootReleaseServeOfflineSnapshot", func(t *testing.T) {
		fs := bootFS(t)
		for i := range 8 {
			a := bootApp(t, fs)
			const boots, snaps, releases = 4, 2, 3
			errs := make(chan error, boots)
			var wg sync.WaitGroup
			start := make(chan struct{})
			for range boots {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					errs <- a.Boot(bgCtx())
				}()
			}
			for range snaps {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					_ = a.Snapshot()
				}()
			}
			for range releases {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					a.Release()
				}()
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				a.ServeOffline()
			}()
			close(start)
			all := make(chan struct{})
			go func() { wg.Wait(); close(all) }()
			select {
			case <-all:
			case <-time.After(bootWait):
				t.Fatalf("iteration %d: deadlock", i)
			}
			close(errs)
			for err := range errs {
				if err != nil && !errors.Is(err, ErrReleased) && !errors.Is(err, ErrServedOffline) {
					t.Errorf("iteration %d: Boot err = %v, want nil, ErrReleased or ErrServedOffline", i, err)
				}
			}
			if !readyClosed(a) {
				t.Errorf("iteration %d: Ready is open", i)
			}
			select {
			case <-a.DataReady():
			case <-time.After(bootWait):
				t.Errorf("iteration %d: DataReady is open", i)
			}
			bootFinished(t, a)
		}
	})

	t.Run("RacesServeOffline", func(t *testing.T) {
		fs := bootFS(t)
		for i := range 10 {
			a := bootApp(t, fs)
			var wg sync.WaitGroup
			var bootErr error
			wg.Add(2)
			go func() { defer wg.Done(); bootErr = a.Boot(bgCtx()) }()
			go func() { defer wg.Done(); a.ServeOffline() }()
			wg.Wait()
			if bootErr != nil && !errors.Is(bootErr, ErrServedOffline) {
				t.Fatalf("iteration %d: Boot err = %v, want nil or ErrServedOffline", i, bootErr)
			}
			if !readyClosed(a) {
				t.Fatalf("iteration %d: Ready is open", i)
			}
		}
	})

	// A launch with no network: boot keeps asking and reports the trouble, then
	// finishes once Slack answers.
	t.Run("RetriesUntilSlackAnswers", func(t *testing.T) {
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
	})

	// "Try now" ends the wait between tries.
	t.Run("RetryConnectionSkipsBootBackoff", func(t *testing.T) {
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
	})

	// A request hung on a dead path is abandoned and sent again at once.
	t.Run("RetryConnectionAbandonsHungBootCall", func(t *testing.T) {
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
	})

	// users.conversations answers the viewer's conversations without
	// is_member (fakeslack leaves it out, as Slack does); boot marks its
	// channels as the viewer's, or every public channel reads as one you
	// only preview and the hover toolbar has no Reply in thread (Karim,
	// 2026-11-13: "i cant reply to threads anymore").
	t.Run("ChannelsAreMembers", func(t *testing.T) {
		a, _, _ := rtApp(t)
		var raw json.RawMessage
		if err := a.C.Call(context.Background(), "users.conversations", nil, &raw); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), `"is_member"`) {
			t.Fatal("fakeslack's users.conversations carries is_member; Slack's doesn't")
		}
		a.S.Lock()
		var convs []slack.Conversation
		for _, c := range a.S.Convs {
			convs = append(convs, *c)
		}
		a.S.Unlock()
		n := 0
		for _, c := range convs {
			if c.IsIM || c.IsMPIM {
				continue
			}
			n++
			if !c.IsMember {
				t.Errorf("%s (%s): not a member after boot", c.ID, c.Name)
			}
		}
		if n == 0 {
			t.Fatal("no channels after boot")
		}
		// a later payload without is_member (a write's channel echo) keeps it
		for _, c := range convs {
			if c.IsIM || c.IsMPIM {
				continue
			}
			cp := c
			cp.IsMember = false
			a.S.PutConv(cp)
			if got, _ := a.S.Conv(c.ID); !got.IsMember {
				t.Errorf("%s: PutConv without is_member made it a preview", c.ID)
			}
			break
		}
	})

	t.Run("BackgroundModeLeanBootPromoteAndDemote", func(t *testing.T) {
		fs := bootFS(t)
		count, _ := bootCalls(t, fs, false)
		cacheDir := t.TempDir()

		// Pre-populate meta.json with custom emoji so we prove background boot
		// neither decodes it from disk nor calls emoji.list over the network.
		seed := store.New(cacheDir)
		seed.PutUsers([]slack.User{{ID: fs.Creds().UserID, Name: "self"}})
		seed.SetEmojiList(map[string]string{"parrot": "https://example.com/parrot.gif"})
		if err := seed.SaveCache(); err != nil {
			t.Fatalf("seed SaveCache: %v", err)
		}

		a := New(slack.New(fs.Creds()), store.New(cacheDir))
		t.Cleanup(a.Shutdown)
		a.SetBackgroundMode(true)
		if !a.IsBackgroundMode() {
			t.Fatal("expected IsBackgroundMode true")
		}

		ctx, cancel := context.WithTimeout(context.Background(), bootWait)
		defer cancel()
		if err := a.Boot(ctx); err != nil {
			t.Fatalf("background Boot: %v", err)
		}

		// Core conversation & count state loaded, but custom emoji and message
		// prefetching were skipped.
		a.S.RLock()
		convCount := len(a.S.Convs)
		var firstConvID string
		for id := range a.S.Convs {
			firstConvID = id
			break
		}
		a.S.RUnlock()
		if convCount == 0 {
			t.Fatal("expected conversations loaded in background mode")
		}
		if n := a.S.CustomEmoji.Len(); n != 0 {
			t.Fatalf("expected 0 custom emoji in background mode, got %d", n)
		}
		if got := count("emoji.list"); got != 0 {
			t.Fatalf("expected 0 emoji.list calls in background mode, got %d", got)
		}
		if len(a.S.TimelineIDs()) != 0 {
			t.Fatalf("expected no prefetched timelines in background mode, got %v", a.S.TimelineIDs())
		}

		// Promote to foreground: custom emoji restores from meta.json asynchronously.
		a.SetBackgroundMode(false)
		deadline := time.Now().Add(5 * time.Second)
		for a.S.CustomEmoji.Len() == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if a.S.CustomEmoji.Len() == 0 {
			t.Fatal("expected custom emoji hydrated after promoting to foreground")
		}

		// Put a timeline and cached file, then demote back to background.
		a.S.SetLatest(firstConvID, []slack.Message{{TS: "100.0", Text: "msg"}}, false)
		a.files.put("https://files.slack.com/f1", fileEntry{data: []byte("bytes"), mime: "text/plain"})
		a.SetBackgroundMode(true)

		if len(a.S.TimelineIDs()) != 0 {
			t.Fatalf("expected timelines trimmed on demote, got %v", a.S.TimelineIDs())
		}
		if a.S.CustomEmoji.Len() != 0 {
			t.Fatalf("expected custom emoji trimmed on demote, got %d", a.S.CustomEmoji.Len())
		}
		if _, ok := a.files.get("https://files.slack.com/f1"); ok {
			t.Fatal("expected fileCache cleared on demote")
		}
		a.S.RLock()
		afterConvs := len(a.S.Convs)
		a.S.RUnlock()
		if afterConvs == 0 {
			t.Fatal("expected conversations preserved after demote")
		}
	})
}
