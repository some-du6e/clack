package core

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/logtag"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// isClientOnline (online.go): the first read probes, the watcher follows
// the interfaces, an offline reading counts only once it lasts the
// offline event's throttle, and each change is one "client_online" event.
func TestClientOnline(t *testing.T) {
	if !probeInterfaces() {
		t.Error("probeInterfaces: offline on a runner with a network")
	}
	var up atomic.Bool
	up.Store(true)
	var probes atomic.Int32
	oldProbe, oldPoll, oldThrottle := clientOnlineProbe, clientOnlinePoll, clientOfflineThrottle
	clientOnlineProbe = func() bool { probes.Add(1); return up.Load() }
	clientOnlinePoll, clientOfflineThrottle = 20*time.Millisecond, 60*time.Millisecond
	t.Cleanup(func() { clientOnlineProbe, clientOnlinePoll, clientOfflineThrottle = oldProbe, oldPoll, oldThrottle })

	a := New(slack.New(slack.Creds{}), store.New(""))
	t.Cleanup(a.Shutdown)
	evs, stop := a.Subscribe()
	defer stop()
	if !a.ClientOnline() {
		t.Fatal("ClientOnline false with the network up")
	}

	wait := func(want bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case ev := <-evs:
				if ev.Type != "client_online" {
					continue
				}
				if ev.Connected != want {
					t.Fatalf("client_online %v, want %v", ev.Connected, want)
				}
				if a.ClientOnline() != want {
					t.Fatalf("ClientOnline %v after the event", !want)
				}
				return
			case <-deadline:
				t.Fatalf("no client_online %v", want)
			}
		}
	}
	up.Store(false)
	wait(false)
	up.Store(true)
	wait(true)

	// a blip shorter than the throttle doesn't count
	n := probes.Load()
	up.Store(false)
	for probes.Load() < n+1 {
		time.Sleep(5 * time.Millisecond)
	}
	up.Store(true)
	time.Sleep(150 * time.Millisecond)
	for {
		select {
		case ev := <-evs:
			if ev.Type == "client_online" {
				t.Fatalf("a blip emitted client_online %v", ev.Connected)
			}
			continue
		default:
		}
		break
	}
	if !a.ClientOnline() {
		t.Error("offline after a blip")
	}
}

// closeCounting wraps the API transport and counts pool flushes.
type closeCounting struct {
	base   http.RoundTripper
	closes *atomic.Int32
}

func (c closeCounting) RoundTrip(r *http.Request) (*http.Response, error) { return c.base.RoundTrip(r) }

func (c closeCounting) CloseIdleConnections() {
	c.closes.Add(1)
	if ci, ok := c.base.(interface{ CloseIdleConnections() }); ok {
		ci.CloseIdleConnections()
	}
}

// clock2 is a two-clock source (slack.ClockReading) the test moves:
// sleep moves only the wall clock, as on a Mac waking up.
type clock2 struct {
	mu   sync.Mutex
	wall time.Time
	mono time.Duration
}

func (c *clock2) read() slack.ClockReading {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slack.ClockReading{Wall: c.wall, Mono: c.mono}
}

func (c *clock2) tick(d time.Duration) {
	c.mu.Lock()
	c.wall, c.mono = c.wall.Add(d), c.mono+d
	c.mu.Unlock()
}

func (c *clock2) sleep(d time.Duration) {
	c.mu.Lock()
	c.wall = c.wall.Add(d)
	c.mu.Unlock()
}

// The socket's and the event pump's watchdogs (slack rtm.go,
// pump_watch.go) over fakeslack, after Karim's α.136 logged nothing at
// all for 45 minutes while its socket answered pings (2026-11-22): a
// socket that keeps answering pings but brings nothing else is closed and
// connected again, a handler that blocks is named with its goroutine's
// stack, and a healthy idle session logs none of it.

// stallLogs captures the log as the watchdogs write it.
type stallLogs struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *stallLogs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *stallLogs) has(s string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Contains(l.b.String(), s)
}

func captureStallLogs(t *testing.T) *stallLogs {
	l := &stallLogs{}
	prev, flags := log.Writer(), log.Flags()
	log.SetOutput(l)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(prev); log.SetFlags(flags) })
	return l
}

// waitStall polls ok (which mustn't take the store's lock) for d.
func waitStall(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Slack's gateway stops sending a socket anything but its pongs (no
// event, no reconnect_url) and doesn't close it. The liveness check is
// happy, so the watchdog is what closes it, with every goroutine's stack
// in the log, once nothing of Slack's own came for its timeout, and the
// client connects again and gets the events after it. Clack kept the
// socket: every event was lost.
func TestSocketThatSendsNothingConnectsAgain(t *testing.T) {
	t.Cleanup(slack.SetPingTimers(50*time.Millisecond, 5*time.Second))
	stallTimers(t, 800*time.Millisecond, 5*time.Second, 50*time.Millisecond)
	logs := captureStallLogs(t)
	a, fs, el := rtApp(t)
	fs.SendReconnectURLs(100 * time.Millisecond) // a healthy gateway's frames
	t.Cleanup(func() { fs.SendReconnectURLs(0) })
	time.Sleep(300 * time.Millisecond)
	dials := fs.CallCount("ws")
	fs.MuteSockets()
	waitStall(t, 15*time.Second, "the client connecting again", func() bool { return fs.CallCount("ws") > dials && a.RTM.Connected() })
	if !logs.has("rtm: nothing from Slack for") {
		t.Error(`no "nothing from Slack" line for the quiet socket`)
	}
	if !logs.has("all goroutines:") {
		t.Error("no goroutine dump for the quiet socket")
	}
	ch := fs.ChannelIDs()[2]
	ts, ev := fs.PostQuiet(ch, fs.UserIDs()[3], "a synthetic line after the reconnect")
	fs.Push(ev)
	waitStall(t, 10*time.Second, "the message after the reconnect", func() bool {
		for _, e := range el.all() {
			if e.Type == "message" && e.TS == ts {
				return true
			}
		}
		return false
	})
}

// A handler blocks on a lock another goroutine holds (here the store's,
// held by the test): the watchdog names the event the pump is on, with
// its conversation's tag, and logs the pump's goroutine first, then every
// goroutine's, once; when the handler goes on, it says how long it took.
// Clack logged nothing.
func TestStalledHandlerIsNamed(t *testing.T) {
	pumpTimers(t, 300*time.Millisecond, 50*time.Millisecond)
	logs := captureStallLogs(t)
	a, fs, _ := rtApp(t)
	ch := fs.ChannelIDs()[2]
	a.S.Lock()
	locked := true
	defer func() {
		if locked {
			a.S.Unlock()
		}
	}()
	fs.Push(map[string]any{"type": "user_typing", "channel": ch, "user": fs.UserIDs()[3]})
	what := "a user_typing event of " + logtag.ID(ch)
	waitStall(t, 10*time.Second, "the stall's line", func() bool { return logs.has("core: the event pump has been on " + what + " for") })
	// the stacks follow the stall's line in a write of their own, once
	// they've been taken (pump_watch.go): a busy runner logs them later
	waitStall(t, 10*time.Second, "the stalled pump's stack", func() bool {
		return logs.has("core.(*App).pump(") && logs.has("all goroutines:")
	})
	a.S.Unlock()
	locked = false
	waitStall(t, 10*time.Second, "the line once it went on", func() bool { return logs.has("core: the event pump took ") && logs.has(" on "+what) })
}

// A healthy idle session: the gateway sends its reconnect_url now and
// then and answers the pings, and no event comes. Neither watchdog fires,
// and the socket stays.
func TestIdleSessionLogsNoStall(t *testing.T) {
	t.Cleanup(slack.SetPingTimers(50*time.Millisecond, 5*time.Second))
	stallTimers(t, time.Second, time.Second, 50*time.Millisecond)
	pumpTimers(t, time.Second, 50*time.Millisecond)
	logs := captureStallLogs(t)
	_, fs, _ := rtApp(t)
	fs.SendReconnectURLs(100 * time.Millisecond)
	t.Cleanup(func() { fs.SendReconnectURLs(0) })
	dials := fs.CallCount("ws")
	time.Sleep(3 * time.Second)
	for _, bad := range []string{"nothing from Slack", "pong check hasn't run", "has been on", "event buffer full", "all goroutines:"} {
		if logs.has(bad) {
			t.Errorf("an idle session logged %q", bad)
		}
	}
	if n := fs.CallCount("ws"); n != dials {
		t.Errorf("an idle session's socket connected %d more times", n-dials)
	}
}

// A handler is on an event when the machine sleeps an hour (the clock
// jumps, the wall and the monotonic one both, as on Windows, which counts
// a sleep in either): on wake the watchdog ages it from the wake, so the
// time asleep isn't a stall and no goroutine dump comes, and its "took"
// leaves the sleep out. Clack logged it as on its event for an hour, with
// the dump, the moment the machine woke.
func TestPumpSleepIsNotAStall(t *testing.T) {
	pumpTimers(t, 2*time.Second, 50*time.Millisecond)
	forgetWake(t) // the fake clock's wake isn't the next test's
	logs := captureStallLogs(t)
	start := time.Now()
	var jump atomic.Int64
	t.Cleanup(slack.SetClock(func() slack.ClockReading {
		now, d := time.Now(), time.Duration(jump.Load())
		return slack.ClockReading{Wall: now.Add(d).Round(0), Mono: now.Sub(start) + d}
	}))
	a, fs, _ := rtApp(t)
	ch := fs.ChannelIDs()[2]
	a.S.Lock()
	locked := true
	defer func() {
		if locked {
			a.S.Unlock()
		}
	}()
	fs.Push(map[string]any{"type": "user_typing", "channel": ch, "user": fs.UserIDs()[3]})
	time.Sleep(300 * time.Millisecond) // the pump is on it
	jump.Store(int64(time.Hour))       // the machine slept
	time.Sleep(800 * time.Millisecond) // the watchdog looks a dozen times after the wake
	for _, bad := range []string{"has been on", "all goroutines:"} {
		if logs.has(bad) {
			t.Errorf("a sleep made a stall: %q in the log", bad)
		}
	}
	a.S.Unlock()
	locked = false
	time.Sleep(200 * time.Millisecond)
	if logs.has("took 1h") {
		t.Error("the handler's \"took\" counted the hour asleep")
	}
}

// The watchdogs' test seams (slack rtm.go, pump_watch.go). The red commit
// replaces this file with stubs: the tests then run on the code before
// them.

func stallTimers(t *testing.T, frames, ticks, every time.Duration) {
	t.Cleanup(slack.SetStallTimers(frames, ticks, every))
}

func pumpTimers(t *testing.T, after, every time.Duration) {
	t.Cleanup(setPumpTimers(after, every))
}

// forgetWake drops the pump watchdog's last wake when the test ends.
func forgetWake(t *testing.T) { t.Cleanup(func() { pumpWoke.Store(nil) }) }

// notify-relatives round 2: maybeTickleMS (tickle.go). Synthetic ids only.

// tickleReasons is the reasons of the tickles the fake's gateway heard.
func tickleReasons(fs *fakeslack.Server) []string {
	var out []string
	for _, f := range fs.SocketFrames() {
		var v struct {
			Type   string `json:"type"`
			Reason string `json:"reason"`
			ID     int64  `json:"id"`
		}
		if json.Unmarshal([]byte(f), &v) == nil && v.Type == "tickle" && v.ID > 0 {
			out = append(out, v.Reason)
		}
	}
	return out
}

// A tickle goes out with its reason while the socket is up; another within
// the throttle doesn't, and a typing indicator counts as the activity the
// throttle reads (lastSocketActivity); none while the viewer set
// themselves away (manual_presence_change), and again once they're back.
// Clack sent none.
func TestTickleLikeSlack(t *testing.T) {
	const every = 400 * time.Millisecond
	tickleThrottle(t, every)
	a, fs, _ := rtApp(t)
	ch := fs.ChannelIDs()[2]
	sent := func(n int) []string {
		t.Helper()
		time.Sleep(150 * time.Millisecond) // a send runs aside
		got := tickleReasons(fs)
		if len(got) != n {
			t.Fatalf("the gateway heard %d tickles %q, want %d", len(got), got, n)
		}
		return got
	}
	tickle(a, "focus")
	until(t, "the first tickle", func() bool { return len(tickleReasons(fs)) == 1 })
	if got := sent(1); got[0] != "focus" {
		t.Errorf("the tickle's reason is %q, want focus", got[0])
	}
	tickle(a, "mousedown")
	sent(1) // within the throttle
	time.Sleep(every)
	if err := a.RTM.Typing(ch, ""); err != nil {
		t.Fatal(err)
	}
	tickle(a, "keydown")
	sent(1) // the typing indicator moved the throttle's clock
	time.Sleep(every)
	tickle(a, "keydown")
	if got := sent(2); got[1] != "keydown" {
		t.Errorf("the second tickle's reason is %q, want keydown", got[1])
	}
	fs.Push(map[string]any{"type": "manual_presence_change", "presence": "away"})
	until(t, "the viewer manually away", func() bool { return manualPresence(a) == "away" })
	time.Sleep(every)
	tickle(a, "polling")
	sent(2) // manually away: none
	fs.Push(map[string]any{"type": "manual_presence_change", "presence": "active"})
	until(t, "the viewer back", func() bool { return manualPresence(a) == "active" })
	tickle(a, "polling")
	if got := sent(3); got[2] != "polling" {
		t.Errorf("the third tickle's reason is %q, want polling", got[2])
	}
	a.S.RLock()
	p := a.S.Presence[fakeslack.SelfID]
	a.S.RUnlock()
	if p != "active" {
		t.Errorf("after manual_presence_change active the viewer's presence is %q", p)
	}
}

// The tickle's test seams (tickle.go). The red commit replaces this file
// with stubs: the test then runs on the code before them.

func tickle(a *App, reason string) { a.Tickle(reason) }

func tickleThrottle(t *testing.T, d time.Duration) { t.Cleanup(SetTickleEvery(d)) }

func manualPresence(a *App) string {
	a.S.RLock()
	defer a.S.RUnlock()
	return a.S.Self.ManualPresence
}

func TestConnection(t *testing.T) {
	// A change in the machine's network addresses (a VPN tunnel, a Wi-Fi
	// switch) and a wake from sleep each flush the API pool and reconnect the
	// realtime socket at once, on a fresh client.getWebSocketURL rather than
	// the reconnect_url the old path handed out. A poll that sees neither does
	// nothing.
	t.Run("NetworkChangeReconnects", func(t *testing.T) {
		var addrs atomic.Value
		addrs.Store("en0=192.168.100.166")
		clk := &clock2{wall: time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)}
		t.Cleanup(slack.SetClock(clk.read))
		oldProbe, oldPoll, oldFP := clientOnlineProbe, clientOnlinePoll, networkFingerprint
		clientOnlineProbe = func() bool { return true }
		clientOnlinePoll = 20 * time.Millisecond
		networkFingerprint = func() string { clk.tick(20 * time.Millisecond); return addrs.Load().(string) }
		t.Cleanup(func() { clientOnlineProbe, clientOnlinePoll, networkFingerprint = oldProbe, oldPoll, oldFP })

		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		c := slack.New(fs.Creds())
		var closes atomic.Int32
		c.HTTP.Transport = closeCounting{c.HTTP.Transport, &closes}
		a := New(c, store.New(t.TempDir()))
		defer a.Shutdown()
		evs, stop := a.Subscribe()
		defer stop()
		if err := a.Boot(context.Background()); err != nil {
			t.Fatal(err)
		}
		a.SetRealtime(true)
		connected := func(want bool) {
			t.Helper()
			waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "connection" && ev.Connected == want })
		}
		connected(true)
		for fs.Sockets() == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		ws := "ws" + strings.TrimPrefix(fs.URL, "http") + "ws?fast=1"
		reconnectURL := func() {
			fs.Push(map[string]any{"type": "reconnect_url", "url": ws})
			time.Sleep(100 * time.Millisecond) // handled before anything changes
		}
		reconnectURL()

		time.Sleep(150 * time.Millisecond) // several quiet polls
		if n := closes.Load(); n != 0 {
			t.Fatalf("%d pool flushes with nothing changed", n)
		}
		if n := fs.CallCount("ws"); n != 1 {
			t.Fatalf("ws dials = %d with nothing changed, want 1", n)
		}

		urls := fs.CallCount("client.getWebSocketURL")
		addrs.Store("en0=192.168.100.166 utun4=172.16.0.2") // WARP on
		connected(false)
		connected(true)
		if n := closes.Load(); n < 1 {
			t.Error("network change didn't flush the API pool")
		}
		if n := fs.CallCount("ws"); n != 2 {
			t.Errorf("ws dials = %d after the network change, want 2", n)
		}
		if fs.CallCount("client.getWebSocketURL") != urls+1 || a.RTM.LastConnectFast() {
			t.Error("reconnected on the old path's reconnect_url, not a fresh URL")
		}

		for fs.Sockets() == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		reconnectURL()
		before := closes.Load()
		clk.sleep(25 * time.Minute) // the Mac slept
		connected(false)
		connected(true)
		if closes.Load() <= before {
			t.Error("wake didn't flush the API pool")
		}
		if n := fs.CallCount("ws"); n != 3 {
			t.Errorf("ws dials = %d after the wake, want 3", n)
		}
		if a.RTM.LastConnectFast() {
			t.Error("reconnected on a reconnect_url after waking")
		}
	})

	// PinNetwork keeps the host's network out of the session: with the
	// machine's addresses changing and its probe saying offline, a pinned App
	// never redials, never flushes the API pool and stays online (no
	// client_online). The ui tests over a loopback fakeslack pin theirs: on
	// 2026-11-21 a macOS runner's address went away for two seconds inside a
	// TestIdleFrames window, and the two reconnects drew its frames.
	t.Run("PinNetworkKeepsTheHostOut", func(t *testing.T) {
		var addrs atomic.Value
		addrs.Store("en0=192.168.100.166")
		var online atomic.Bool
		online.Store(true)
		oldProbe, oldPoll, oldFP := clientOnlineProbe, clientOnlinePoll, networkFingerprint
		clientOnlineProbe = func() bool { return online.Load() }
		clientOnlinePoll = 20 * time.Millisecond
		networkFingerprint = func() string { return addrs.Load().(string) }
		t.Cleanup(func() { clientOnlineProbe, clientOnlinePoll, networkFingerprint = oldProbe, oldPoll, oldFP })

		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		c := slack.New(fs.Creds())
		var closes atomic.Int32
		c.HTTP.Transport = closeCounting{c.HTTP.Transport, &closes}
		a := New(c, store.New(t.TempDir()))
		defer a.Shutdown()
		a.PinNetwork()
		evs, stop := a.Subscribe()
		defer stop()
		if err := a.Boot(context.Background()); err != nil {
			t.Fatal(err)
		}
		a.SetRealtime(true)
		waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "connection" && ev.Connected })
		for fs.Sockets() == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		if !a.ClientOnline() {
			t.Fatal("a pinned App reads offline")
		}

		addrs.Store("en0=192.168.100.166 utun4=172.16.0.2") // a VPN up
		online.Store(false)                                 // and the probe offline
		deadline := time.After(400 * time.Millisecond)      // twenty polls
		for done := false; !done; {
			select {
			case ev := <-evs:
				if ev.Type == "client_online" || ev.Type == "connection" && !ev.Connected {
					t.Fatalf("a pinned App reacted to the host's network: %s (connected %v)", ev.Type, ev.Connected)
				}
			case <-deadline:
				done = true
			}
		}
		if n := fs.CallCount("ws"); n != 1 {
			t.Errorf("ws dials = %d with the host's network changing, want 1 (pinned)", n)
		}
		if n := closes.Load(); n != 0 {
			t.Errorf("%d API pool flushes with the host's network changing, want none (pinned)", n)
		}
		if !a.ClientOnline() {
			t.Error("a pinned App went offline with the host")
		}
	})
}
