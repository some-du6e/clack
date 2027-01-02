package core

import (
	"testing"
	"time"
)

// A slow reconnect rereads what the sidebar shows and the socket doesn't
// replay. Boot's own first connect, and a fast one, don't.
func TestSlowReconnectRereadsSidebar(t *testing.T) {
	t.Run("Foreground", func(t *testing.T) { testSlowReconnect(t, false) })
	t.Run("Background", func(t *testing.T) { testSlowReconnect(t, true) }) // its sections are read at no other time
}

func testSlowReconnect(t *testing.T, background bool) {
	a, f := testApp(t)
	t.Cleanup(a.Shutdown)
	a.SetBackgroundMode(background)
	f.mu.Lock()
	f.reply["users.channelSections.list"] = `{"ok":true,"channel_sections":[{"channel_section_id":"L0LATE0001","name":"Late section","type":"standard","channel_ids_page":{"channel_ids":["C1"],"count":1}}]}`
	f.mu.Unlock()
	evs, stop := a.Subscribe()
	defer stop()
	quiet := func(when string) {
		t.Helper()
		for end := time.After(300 * time.Millisecond); ; {
			select {
			case ev := <-evs:
				if ev.Type == "reconnected" {
					t.Fatalf("%s said the sidebar needs rereading", when)
				}
			case <-end:
				return
			}
		}
	}
	a.socketConnected(false)
	quiet("boot's first connect")
	a.socketConnected(true)
	quiet("a fast reconnect")
	for _, m := range []string{"client.channels", "users.prefs.get"} {
		if f.last(m) != nil {
			t.Fatalf("%s sent with nothing to catch up on", m)
		}
	}
	a.socketConnected(false)
	next(t, evs, "reconnected")
	waitFor(t, "the section made while the socket was down", 5*time.Second, func() bool {
		a.S.RLock()
		defer a.S.RUnlock()
		for _, s := range a.S.Sections {
			if s.ID == "L0LATE0001" {
				return true
			}
		}
		return false
	})
}
