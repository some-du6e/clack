package popups

import (
	"image"
	"slices"
	"testing"
	"time"

	"gioui.org/layout"

	"github.com/some-du6e/clack/internal/core"
)

// setFrecency gives a test row its frecencyId (MenuItem.Frecency).
func setFrecency(it *MenuItem, id string) { it.Frecency = id }

// A row picked in a message menu records its frecencyId in the frecency
// store (MAMenu dispatchMessageAction's recordMessageActionFrecencyEvent),
// which then goes out with users.prefs.set: Connect to apps' order is
// built from it. Opening the menu writes nothing.
func TestMessageMenuPickRecordsFrecency(t *testing.T) {
	h, calls := mkHostCounting(t)
	prev := MessageShortcuts
	ran := 0
	MessageShortcuts = func(Host, core.Message) []MenuItem {
		it := MenuItem{Action: "X5", Label: "Translate", Right: "Synthetic Notes", Do: func() { ran++ }}
		setFrecency(&it, "MAX5")
		return []MenuItem{it}
	}
	t.Cleanup(func() { MessageShortcuts = prev })
	index := func(items []MenuItem, action string) int {
		for i, it := range items {
			if it.Action == action {
				return i
			}
		}
		t.Fatalf("no %s row", action)
		return -1
	}
	menu := NewMessageMenuOpts(h, image.Pt(10, 10), mkMsg(false), MessageMenuOpts{})
	time.Sleep(300 * time.Millisecond)
	if n := calls("users.prefs.set"); n != 0 {
		t.Fatalf("opening the menu wrote the prefs %d times", n)
	}
	if h.a.FrecencyCache().Item("MAX5") != nil {
		t.Fatal("the fixture already has MAX5")
	}
	i := index(menu.items, "connect_to_apps_actions_menu")
	menu.openSub(i, true)
	if menu.sub == nil {
		t.Fatal("Connect to apps opened no submenu")
	}
	menu.sub.activate(layout.Context{}, index(menu.sub.items, "X5"))
	if ran != 1 {
		t.Fatalf("the shortcut ran %d times", ran)
	}
	deadline := time.Now().Add(5 * time.Second)
	for h.a.FrecencyCache().Item("MAX5") == nil || calls("users.prefs.set") == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("after the pick: MAX5 %v, users.prefs.set %d", h.a.FrecencyCache().Item("MAX5"), calls("users.prefs.set"))
		}
		time.Sleep(50 * time.Millisecond)
	}

	// a built-in row records its own id: Mark unread's MAmark_unread
	menu = NewMessageMenuOpts(h, image.Pt(10, 10), mkMsg(false), MessageMenuOpts{})
	menu.activate(layout.Context{}, index(menu.items, "mark_unread"))
	deadline = time.Now().Add(5 * time.Second)
	for h.a.FrecencyCache().Item("MAmark_unread") == nil {
		if time.Now().After(deadline) {
			t.Fatal("Mark unread recorded no MAmark_unread")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// rfHost records the comment row's setFocusInput and navigation, in order.
type rfHost struct {
	*tzHost
	calls []string
}

func (h *rfHost) OpenThread(ch, ts string)          { h.calls = append(h.calls, "open "+ch+"/"+ts) }
func (h *rfHost) SetThreadFocusInput(ch, ts string) { h.calls = append(h.calls, "focus "+ch+"/"+ts) }
func (h *rfHost) ClearThreadFocusInput()            { h.calls = append(h.calls, "clear") }

var _ ThreadFocusInput = (*rfHost)(nil)

// The context menu's Reply in thread row is Slack's comment thunk (0yz+):
// setFocusInput for channel-(threadTs || ts), with the threadTs the
// menu's container passes (none from a channel's list, AEjl; the row's
// thread from the Threads view, aQNV), then the thread opens at its root.
// So a broadcast reply's key in a channel is its own ts: its parent's box
// stays unfocused, as in Slack. A reply that is no broadcast and has no
// replies has no row (canStartOrOpenThread, actions_rules.go).
func testMenuCommentSetsThreadFocusInput(t *testing.T) {
	base := mkHost(t)
	const ch, root, reply = "C0FAKE00001", "1700000000.000100", "1700000000.000200"
	cases := []struct {
		name    string
		ts, thr string
		sub     string
		replies int
		where   MessageContext
		onReply bool
		want    []string
	}{
		{"channel root", root, "", "", 0, InChannel, false, []string{"focus " + ch + "/" + root, "open " + ch + "/" + root}},
		{"channel root with replies", root, root, "", 2, InChannel, false, []string{"focus " + ch + "/" + root, "open " + ch + "/" + root}},
		{"channel broadcast reply", reply, root, "thread_broadcast", 0, InChannel, false, []string{"focus " + ch + "/" + reply, "open " + ch + "/" + root}},
		{"Threads view reply", reply, root, "thread_broadcast", 0, InThreadsView, false, []string{"focus " + ch + "/" + root, "open " + ch + "/" + root}},
		{"Threads view plain reply", reply, root, "", 0, InThreadsView, false, nil},
		{"Threads view root", root, root, "", 2, InThreadsView, false, []string{"focus " + ch + "/" + root, "open " + ch + "/" + root}},
		{"channel root, OnReply", root, "", "", 0, InChannel, true, []string{"focus " + ch + "/" + root, "onReply"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := &rfHost{tzHost: base}
			m := mkMsg(false)
			m.Channel, m.TS, m.ThreadTS, m.Subtype, m.ReplyCount = ch, c.ts, c.thr, c.sub, c.replies
			var o MessageMenuOpts
			if c.onReply {
				o.OnReply = func() { h.calls = append(h.calls, "onReply") }
			}
			menu := NewMessageContextMenu(h, image.Pt(200, 200), m, c.where, o)
			i := slices.IndexFunc(menu.Items(), func(it MenuItem) bool { return it.Action == "comment" })
			if c.want == nil {
				if i >= 0 {
					t.Errorf("a thread row %q on a reply without replies", menu.Items()[i].Label)
				}
				return
			}
			if i < 0 {
				t.Fatal("no Reply in thread row")
			}
			menu.Items()[i].Do()
			if !slices.Equal(h.calls, c.want) {
				t.Errorf("calls %q, want %q", h.calls, c.want)
			}
		})
	}
}
