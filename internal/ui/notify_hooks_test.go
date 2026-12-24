package ui

// Plugins' notification hooks over Clack's message sound, Later reminders
// and huddle alerts. The patches stand in for what Slick's api.notifications
// does to a thunk's arguments (internal/slick's tests cover that half).
// Synthetic people and text only.

import (
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/ui/huddleui"
)

// hookThunks patches each named thunk: arguments naming "hush" are dropped,
// "quiet" marked silent, and "veil" rewritten.
func hookThunks(t *testing.T, e *perfEnv, names ...string) {
	t.Helper()
	tt := e.a.Taut()
	rt, err := tt.JS()
	if err != nil {
		t.Fatalf("tt.JS: %v", err)
	}
	for _, name := range names {
		if _, err := rt.Eval(name+".js", `globalThis.TautAPI.redux.patchThunk('`+name+`', (orig) => (args) => {
			const s = JSON.stringify(args)
			if (s.includes('hush') || s.includes('C0HUSH')) return () => Promise.resolve()
			if (s.includes('quiet') || s.includes('C0QUIET')) args = { ...args, silent: true }
			if (s.includes('veil') || s.includes('C0VEIL')) args = { ...args, title: 'Veiled', message: 'New message', body: 'New message' }
			return orig(args)
		})`); err != nil {
			t.Fatalf("patch %s: %v", name, err)
		}
		e.until(name+" patched", 10*time.Second, func() bool { return tt.ThunkPatched(name) })
	}
}

// A message a plugin marks silent shows its notification and plays nothing.
func TestSilentNotificationPlaysNoSound(t *testing.T) {
	e, fs, c, rec := followEnv(t)
	var snd soundLog
	snd.hook(t)
	c.SetDNDStatus(core.DNDStatus{})
	hookThunks(t, e, "showNotification")
	b := e.a.data
	ch := fs.ChannelIDs()[2]
	show := func(text string) {
		ts, _ := fs.PostQuiet(ch, fs.UserIDs()[3], text)
		conv, _ := b.noteConv(ch)
		b.noteShowForeground(e.a, core.Event{Type: "message", Channel: ch, TS: ts, Msg: noteMsg(ts, "", text)}, conv)
		if noteWith(e, rec, text, 15*time.Second) == nil {
			t.Fatalf("no notification for %q", text)
		}
	}
	show("a quiet synthetic line")
	time.Sleep(300 * time.Millisecond) // the sound's goroutine had its turn
	if got := snd.got(); len(got) != 0 {
		t.Errorf("a silent notification played %q", got)
	}
	show("an audible synthetic line")
	e.until("the sound", 10*time.Second, func() bool { return len(snd.got()) == 1 })
}

// A Later reminder goes through showSavedItemNotification: a plugin drops
// or rewrites it.
func TestLaterReminderRunsTheHooks(t *testing.T) {
	e, fs, _, rec := followEnv(t)
	hookThunks(t, e, "showSavedItemNotification")
	due := func(id, text string) {
		now := time.Now().Unix()
		fs.Push(map[string]any{"type": "saved_due", "saved": map[string]any{"item_id": id, "item_type": "reminder",
			"description": text, "todo_state": "to_do", "date_created": now - 3600, "date_due": now}})
	}
	due("SaSYNTH0001", "hush this synthetic chore")
	due("SaSYNTH0002", "veil this synthetic chore")
	n := noteWith(e, rec, "New message", 15*time.Second)
	if n == nil || n.Title != "Veiled" || n.Msg != "SaSYNTH0002" {
		t.Fatalf("the rewritten reminder: %+v", n)
	}
	if noteWith(e, rec, "synthetic chore", 300*time.Millisecond) != nil {
		t.Error("a dropped or rewritten reminder showed its own text")
	}
}

// Huddle alerts go through their thunks: a plugin drops or rewrites them,
// and silences the suggestion's sound.
func TestHuddleAlertsRunTheHooks(t *testing.T) {
	e, _, _, rec := followEnv(t)
	var snd soundLog
	snd.hook(t)
	hookThunks(t, e, "showHuddleNotification", "showHuddleMissedNotification", "showHuddleRecommendNotification")
	alert := func(ch, body string, n huddleui.Notification) {
		n.Channel, n.Body, n.PlainBody, n.User, n.Call = ch, body, body, "U0FAKEUSER1", "R0FAKECALL1"
		e.a.notifyActions(n)
	}
	alert("C0HUSH00001", "a dropped invite", huddleui.Notification{})
	alert("C0VEIL00001", "Ada is inviting you to a huddle", huddleui.Notification{Subtitle: "#synthetic"})
	n := noteWith(e, rec, "New message", 15*time.Second)
	if n == nil || n.Title != "Veiled" || n.Subtitle != "" {
		t.Fatalf("the rewritten invite: %+v", n)
	}
	alert("C0HUSH00001", "a dropped missed huddle", huddleui.Notification{Missed: true, Title: "Huddle missed"})
	alert("C0QUIET0001", "a silenced suggestion", huddleui.Notification{Recommend: true, Sound: "boop.mp3"})
	if noteWith(e, rec, "a silenced suggestion", 15*time.Second) == nil {
		t.Fatal("no silenced suggestion")
	}
	time.Sleep(300 * time.Millisecond)
	if got := snd.got(); len(got) != 0 {
		t.Errorf("a silenced suggestion played %q", got)
	}
	alert("C0OPEN00001", "an audible suggestion", huddleui.Notification{Recommend: true, Sound: "boop.mp3"})
	e.until("the suggestion's sound", 10*time.Second, func() bool { return len(snd.got()) == 1 })
	if noteWith(e, rec, "a dropped", 300*time.Millisecond) != nil {
		t.Error("a dropped huddle alert showed")
	}
}
