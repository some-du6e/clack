package huddleui

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
)

// The live huddles after a slow reconnect: huddles/list replaces what the
// sidebar and the header show, so one that ended, or whose people changed,
// while the socket was down doesn't stay as it was. Entries have the real
// edge's shape (call_id, channel_id, active_members). Synthetic ids.
func TestHuddlesReloadAfterReconnect(t *testing.T) {
	e := newInviteEnv(t, nil)
	var mu sync.Mutex
	var list []any
	var gate chan struct{}
	asked := 0
	room := func(call, ch string, who ...string) map[string]any {
		return map[string]any{"call_id": call, "channel_id": ch, "active_members": who, "start_date": 1700000000}
	}
	e.fs.SetEdgeHook(func(method string, _ map[string]json.RawMessage) (any, bool) {
		if method != "edge/huddles/list" {
			return nil, false
		}
		mu.Lock()
		asked++
		l, g := list, gate
		mu.Unlock()
		if g != nil {
			<-g
		}
		return map[string]any{"ok": true, "huddles": l}, true
	})
	set := func(l ...any) { mu.Lock(); list = l; mu.Unlock() }
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: C1 %d, C2 %d, C3 %d", what, e.c.LiveCount("C1"), e.c.LiveCount("C2"), e.c.LiveCount("C3"))
			}
		}
	}

	set(room("R1", "C1", "U1", "U2", "U3", "U4"), room("R2", "C2", "U1"))
	e.c.Seed()
	wait("launch", func() bool { return e.c.LiveCount("C1") == 4 && e.c.LiveCount("C2") == 1 })

	// down: two people leave C1's, C2's ends, C3's starts
	set(room("R1", "C1", "U1", "U2"), room("R3", "C3", "U5"))
	e.c.Reload()
	wait("after the reconnect", func() bool {
		return e.c.LiveCount("C1") == 2 && e.c.LiveCount("C2") == 0 && e.c.LiveCount("C3") == 1
	})
	if e.c.HuddleChannels()["C2"] {
		t.Error("the ended huddle still keeps its sidebar row")
	}

	// an event while the list is out is newer than the list
	mu.Lock()
	gate = make(chan struct{})
	n := asked
	mu.Unlock()
	e.c.Reload()
	wait("the request", func() bool { mu.Lock(); defer mu.Unlock(); return asked > n })
	e.c.Handle(core.Event{Type: "huddle", Name: "sh_room_update", Raw: json.RawMessage(`{"room":{"id":"R1","channels":["C1"],"participants":["U1"],"has_ended":true}}`)})
	set(room("R3", "C3", "U5"))
	gen := e.c.Gen()
	close(gate)
	wait("the late answer", func() bool { return e.c.Gen() != gen })
	if n := e.c.LiveCount("C1"); n != 0 {
		t.Errorf("the older list brought back an ended huddle with %d people", n)
	}
	if n := e.c.LiveCount("C3"); n != 1 {
		t.Errorf("C3 has %d, want 1", n)
	}
}
