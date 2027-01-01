package views

import (
	"encoding/json"
	"image"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
)

// The Huddles page's running huddles after a slow reconnect: one that
// ended while the socket was down goes, and one that ends while the list
// is out isn't brought back by it. Synthetic rooms.
func TestHuddlesPageAfterReconnect(t *testing.T) {
	var mu sync.Mutex
	var list []any
	var gate chan struct{}
	asked := 0
	room := func(call, ch string) any {
		return map[string]any{"call_id": call, "channel_id": ch, "active_members": []string{hpAda}, "start_date": 1700000000}
	}
	set := func(g chan struct{}, l ...any) { mu.Lock(); list, gate = l, g; mu.Unlock() }
	set(nil, room("R0HUDONE", hpDesign), room("R0HUDTWO", hpLaunch))
	env := hpStart(t, false, image.Pt(1000, 900), func(_ *core.App, fs *fakeslack.Server) {
		fs.SetHuddleHistory(hpHistory(time.Now()))
		fs.SetEdgeHook(func(method string, _ map[string]json.RawMessage) (any, bool) {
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
	})
	live := func(id string) bool {
		env.v.mu.Lock()
		defer env.v.mu.Unlock()
		_, ok := env.v.live[id]
		return ok
	}
	env.e.until(t, "the running huddles at launch", func() bool { return live("R0HUDONE") && live("R0HUDTWO") })

	env.app.RTM.OnState(true) // boot's own connect
	set(nil, room("R0HUDTWO", hpLaunch))
	env.app.RTM.OnState(true)
	env.e.until(t, "the huddle that ended meanwhile to go", func() bool { return !live("R0HUDONE") && live("R0HUDTWO") })

	g := make(chan struct{})
	set(g, room("R0HUDTWO", hpLaunch))
	mu.Lock()
	n := asked
	mu.Unlock()
	env.app.RTM.OnState(true)
	env.e.until(t, "the list's request", func() bool { mu.Lock(); defer mu.Unlock(); return asked > n })
	raw, _ := json.Marshal(map[string]any{"type": "sh_room_update", "room": map[string]any{"id": "R0HUDTWO", "channels": []string{hpLaunch},
		"participants": []string{}, "participant_history": []string{hpAda}, "date_end": 1700000400, "has_ended": true}})
	env.app.Inject(slack.Event{Type: "sh_room_update", Raw: raw})
	env.e.until(t, "the end while the list is out", func() bool { return !live("R0HUDTWO") })
	close(g)
	env.e.until(t, "the late list", func() bool { env.v.mu.Lock(); defer env.v.mu.Unlock(); return env.v.touched == nil })
	if live("R0HUDTWO") {
		t.Error("the older list brought the ended huddle back")
	}
}
