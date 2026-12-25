package taut

import (
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/jsrt"
)

func TestTruthyBehavior(t *testing.T) {
	t.Run("CallTruthy", testCallTruthy)
	t.Run("CallTruthyInterrupted", testCallTruthyInterrupted)
	t.Run("HuddleState", testHuddleState)
}

// Bridge.CallTruthy answers the way Slack's MAMenu reads onSelectAction's
// return in dispatchMessageAction (`onSelectAction(…) || native(…)`): a
// truthy value, a Promise included (it isn't awaited), takes the pick; a
// falsy one passes it on; a throw takes it (Slack's own handler never
// runs); a function JS no longer has passes it on (no handler is there).
// The pick's event arrives as React's synthetic event.
func testCallTruthy(t *testing.T) {
	h := newHarness(t)
	var ids map[string]float64
	h.jsInto(`
		globalThis.__truthyArgs = []
		const fns = {
			yes: () => "taken",
			no: () => 0,
			nothing: () => {},
			promise: () => Promise.resolve(false),
			boom: () => { throw new Error("the plugin's handler failed") },
			event: (e, action, context) => {
				globalThis.__truthyArgs.push([e?.type, typeof e?.preventDefault, action?.id, context?.ts])
				return null
			},
		}
		const out = {}
		for (const [k, f] of Object.entries(fns)) out[k] = T.encode(f).$fn
		return out`, &ids)
	call := func(name, args string) (truthy, threw bool, err error) {
		t.Helper()
		done := make(chan struct{})
		h.tt.Bridge().CallTruthy(int64(ids[name]), []byte(args), func(tr, th bool, e error) {
			truthy, threw, err = tr, th, e
			close(done)
		})
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: no answer", name)
		}
		return truthy, threw, err
	}
	for _, c := range []struct {
		name          string
		truthy, threw bool
	}{
		{"yes", true, false},
		{"no", false, false},
		{"nothing", false, false},
		{"promise", true, false},
		{"boom", false, true},
	} {
		if tr, th, err := call(c.name, "[]"); err != nil || tr != c.truthy || th != c.threw {
			t.Errorf("%s: truthy %v threw %v err %v, want truthy %v threw %v", c.name, tr, th, err, c.truthy, c.threw)
		}
	}

	if tr, th, err := call("event", `[{"$event":{"type":"click","button":0}},{"id":"copy_link"},{"ts":"1700000000.000100"}]`); err != nil || tr || th {
		t.Errorf("event: truthy %v threw %v err %v", tr, th, err)
	}
	var seen string
	h.jsInto(`return JSON.stringify(globalThis.__truthyArgs)`, &seen)
	if seen != `[["click","function","copy_link","1700000000.000100"]]` {
		t.Errorf("the handler saw %s", seen)
	}

	// released with its tree: no handler to decide
	var none any
	h.jsInto(`T.releaseFns([`+strconv.FormatInt(int64(ids["no"]), 10)+`]); return null`, &none)
	if _, _, err := call("no", "[]"); !errors.Is(err, ErrFnGone) {
		t.Errorf("a released function: err %v, want ErrFnGone", err)
	}

	// a closed runtime: no handler can answer
	_ = h.tt.Close()
	if _, _, err := call("yes", "[]"); !errors.Is(err, jsrt.ErrClosed) {
		t.Errorf("a closed runtime: err %v, want jsrt.ErrClosed", err)
	}
}

// A handler the runtime interrupts (it ran past its task timeout) took
// the pick, as one that threw: Slack's own handler doesn't run after it.
// The runtime goes on.
func testCallTruthyInterrupted(t *testing.T) {
	h := newHarness(t)
	h.tt.opts.TaskTimeout = 300 * time.Millisecond // before the runtime starts
	var ids []float64
	h.jsInto(`return [T.encode(() => { for (;;) {} }).$fn, T.encode(() => 0).$fn]`, &ids)
	call := func(id float64) (truthy, threw bool, err error) {
		t.Helper()
		done := make(chan struct{})
		h.tt.Bridge().CallTruthy(int64(id), []byte("[]"), func(tr, th bool, e error) {
			truthy, threw, err = tr, th, e
			close(done)
		})
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Fatal("no answer")
		}
		return truthy, threw, err
	}
	if tr, th, err := call(ids[0]); err != nil || tr || !th {
		t.Errorf("an interrupted handler: truthy %v threw %v err %v, want a throw", tr, th, err)
	}
	if tr, th, err := call(ids[1]); err != nil || tr || th {
		t.Errorf("a handler after it: truthy %v threw %v err %v", tr, th, err)
	}
}

// A message menu's pick (CallTruthy: Slick's onSelectAction) is the user's
// input: it runs on the user-blocking lane, ahead of the work queued
// before it, as Call and CallEvent do. On the plain lane it waited for the
// runtime's whole backlog.
func TestCallTruthyAheadOfBacklog(t *testing.T) {
	h := newHarness(t)
	var id float64
	h.jsInto(`return T.encode(() => "taken").$fn`, &id)
	r := h.rt()
	const each, depth = 10 * time.Millisecond, 40
	for i := 0; i < depth; i++ {
		r.rt.Post(func(*jsrt.Ctx) { time.Sleep(each) })
	}
	t0 := time.Now()
	done := make(chan time.Duration, 1)
	h.tt.Bridge().CallTruthy(int64(id), []byte("[]"), func(truthy, threw bool, err error) {
		if err != nil || !truthy || threw {
			t.Errorf("the pick answered truthy %v threw %v err %v, want truthy", truthy, threw, err)
		}
		done <- time.Since(t0)
	})
	select {
	case d := <-done:
		if limit := depth * each / 2; d > limit {
			t.Errorf("the pick answered %v after it was made, %v of JS work queued before it (want under %v): it waited for the backlog", d.Round(time.Millisecond), depth*each, limit)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the pick never answered")
	}
	_ = r.rt.Do(func(*jsrt.Ctx) error { return nil })
}

func testHuddleState(t *testing.T) {
	tt := &Taut{}
	if r, _ := tt.huddleReaction([]json.RawMessage{json.RawMessage(`{"emoji":"tada"}`)}); r != false {
		t.Fatal("reaction without a huddle")
	}
	var got string
	tt.SetHuddleReaction(func(e, k, u string) bool { got = e + "/" + k; return true })
	tt.SetActiveHuddle("R1", "C1", "a1", "U1")
	tt.SetHuddlePeers(map[string]string{"a1": "U1", "a2": "U2"})
	if r, _ := tt.huddleReaction([]json.RawMessage{json.RawMessage(`{"emoji":"tada","reactionType":"standard"}`)}); r != true || got != "tada/standard" {
		t.Fatalf("reaction: %v %q", r, got)
	}
	p := tt.peersSlice()
	if by := p["byId"].(map[string]any); len(by) != 1 || by["a2"].(map[string]any)["userId"] != "U2" {
		t.Fatalf("peers: %v", p)
	}
	tt.SetHuddlePeers(map[string]string{"a1": "U1"})
	if left := tt.peersSlice()["leftById"].(map[string]any); left["a2"] == nil {
		t.Fatalf("left: %v", left)
	}
	_, _ = tt.huddleEventLog([]json.RawMessage{json.RawMessage(`true`)})
	if !tt.huddleEventsSlice()["enabled"].(bool) {
		t.Fatal("event log")
	}
	tt.SetActiveHuddle("", "", "", "")
	if tt.huddleEventsSlice()["enabled"].(bool) || len(tt.peersSlice()["byId"].(map[string]any)) != 0 {
		t.Fatal("reset")
	}
}
