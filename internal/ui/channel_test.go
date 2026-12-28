package ui

import (
	"context"
	"fmt"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/ui/messages"
)

// Reactions on a jump window's messages draw after the list left the
// conversation for old messages elsewhere and came back to the window
// (edit-latency's reactions round; thread-open-root's review: core kept
// the 8 windows loaded last across every conversation, a list's reads
// never counted as an access, and once core dropped the window the
// socket's reactions, the viewer's own too, found no message to change).
// The review's sequence: jump to an old message in a read channel, open
// old messages in other conversations (ten windows, as old search
// results), go back to the channel (read, so its window is kept), react.
// Someone's reaction over the socket, then the viewer's own through
// reactions.add and its echo. Synthetic data only.

func TestJumpWindowReactionsAfterLeaving(t *testing.T) {
	e := longEnv(t)
	c := e.a.Core()
	c.SetRealtime(true)
	e.until("the socket", 20*time.Second, func() bool { return c.RTM != nil && c.RTM.Connected() })
	ch := longRead
	target := plainAt(t, e.fs, ch, 2500)
	e.openAtOld(t, ch, target)

	// old messages in the other long conversations, far apart: a window each
	for _, other := range []string{"C0FAKE00001", "C0FAKE00003"} {
		for _, back := range []int{400, 800, 1200, 1600, 2000} {
			ts := plainAt(t, e.fs, other, back)
			e.a.Navigate("c/" + other + "/m/" + ts)
			e.waitDrawn(t, fmt.Sprintf("%s's old message %d back", other, back), 30*time.Second, "", other, "",
				func(rows []messages.SenderView) bool { return lit(rows, ts) })
		}
	}
	// back to the channel: the window it kept
	e.openChannel(ch)
	e.waitDrawn(t, "the channel's window again", 20*time.Second, "", ch, "",
		func(rows []messages.SenderView) bool { return drewRow(rows, target) })

	shows := func(name string) bool {
		cv := e.channelView(ch)
		if cv == nil {
			return false
		}
		for _, r := range cv.ReactionRects() {
			if r.TS == target && r.Name == name {
				return true
			}
		}
		return false
	}
	who := e.fs.UserIDs()[3]
	e.fs.Push(map[string]any{"type": "reaction_added", "user": who, "reaction": "tada", "item_user": who,
		"item": map[string]any{"type": "message", "channel": ch, "ts": target}, "event_ts": fmt.Sprintf("%d.000500", time.Now().Unix())})
	e.until("someone's reaction on the window's message", 10*time.Second, func() bool { return shows("tada") })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := c.React(ctx, ch, target, "eyes", true); err != nil {
		t.Fatal(err)
	}
	e.until("the viewer's own reaction on the window's message", 10*time.Second, func() bool { return shows("eyes") })
}

// Socket events about people the client never fetched, in conversations
// nothing on screen shows, ask users/info for no one (α.110's reviews).
// Core announces a message with its sender as the store has them: Slack's
// messageReceived asks for no one, and its rows ask as they draw. A typing
// record goes out with the name the store has, and the composer's typing
// line asks for its typers as it draws (MessagePaneInput maps them
// through getMemberById as it renders); core asked for a typer in any
// watched conversation, the last two threads opened among them even once
// their pane closed. Every such ask's users/info answer brought "names",
// and the UI read every conversation on screen again (a resnapshot, the
// open channel's history converted afresh, every row resolved again) for
// people nothing drew. Top-level messages, thread replies, and typing in
// a thread whose pane closed. (TestIdleFrames can't tell this apart: a
// message elsewhere moves that channel's latest, and a reply makes core
// refresh the counts, each a frame of its own.) Synthetic data only.

func TestSocketSendersAskedForNoOne(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	chs, ids := fs.ChannelIDs(), fs.UserIDs()
	ch, other := chs[0], chs[1]
	// a thread in the open channel, opened and closed below: still watched
	root, _ := fs.PostQuiet(ch, ids[2], "a synthetic thread root")
	fs.PostReplyQuiet(ch, root, ids[3], "a synthetic reply")
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	c := e.a.data.core
	c.SetRealtime(true)
	e.until("the socket", 20*time.Second, func() bool { return c.RTM != nil && c.RTM.Connected() })
	e.openChannel(ch)
	e.until("history", 20*time.Second, func() bool { return e.loadedMessages(ch) > 0 })
	e.a.OpenThread(ch, root)
	e.until("the thread pane", 20*time.Second, func() bool {
		tv := e.threadView(ch, root)
		if tv == nil {
			return false
		}
		_, _, ok := tv.RowText(root)
		return ok
	})
	e.a.CloseSecondary()
	e.settle(2 * time.Second)

	evs, stop := c.Subscribe()
	defer stop()
	var mu sync.Mutex
	named := map[string]bool{}
	announced := map[string]bool{}
	go func() {
		for ev := range evs {
			mu.Lock()
			switch ev.Type {
			case "names":
				for _, u := range ev.Users {
					named[u] = true
				}
			case "message":
				announced[ev.TS] = true
			case "typing":
				announced["typing "+ev.UserID] = true
			}
			mu.Unlock()
		}
	}()
	var senders, sent []string
	for i := 0; i < 8; i++ {
		u := fmt.Sprintf("U0NOSENDR%02d", i)
		senders = append(senders, u)
		ts := fmt.Sprintf("%d.%06d", time.Now().Unix(), 200000+i)
		sent = append(sent, ts)
		ev := map[string]any{"type": "message", "channel": other, "user": u, "ts": ts, "text": "a synthetic message nobody here reads"}
		if i%2 == 1 {
			ev["thread_ts"] = "1762500000.000100" // a reply in a thread nobody opened
		}
		fs.Push(ev)
		time.Sleep(100 * time.Millisecond)
	}
	// someone never fetched types in the thread whose pane closed
	const typer = "U0NOTYPER00"
	fs.Push(map[string]any{"type": "user_typing", "channel": ch, "thread_ts": root, "user": typer})
	e.settle(3 * time.Second) // the lazy fetcher asks within a round trip

	mu.Lock()
	defer mu.Unlock()
	for _, ts := range sent {
		if !announced[ts] {
			t.Fatalf("core never announced the message %s: the test checks nothing", ts)
		}
	}
	if !announced["typing "+typer] {
		t.Fatal("core never announced the typing: the test checks nothing")
	}
	for _, u := range append(senders, typer) {
		if named[u] || c.S.Nonexistent(u) {
			t.Errorf("%s, someone nothing on screen shows, was asked for: users/info answered, and its \"names\" made the UI read everything on screen again", u)
		}
	}
}

// unarchive_channel_banner_polish (boot-render bgYM): a viewer with
// UNARCHIVE_CHANNEL gets the archived footer's Unarchive link
// (conversations.unarchive); with the experiment off the link isn't there.
func TestArchivedFooterUnarchive(t *testing.T) {
	e, fs := previewEnv(t)
	ch := fakeslack.ArchivedChannelID
	fs.Permissions = map[string][]string{ch: {"UNARCHIVE_CHANNEL"}}
	var calls atomic.Int32
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method == "conversations.unarchive" && f.Get("channel") == ch {
			calls.Add(1)
			return map[string]any{"ok": true}, true
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetHook(nil) })
	svc := e.a.data.core
	svc.SetExperimentGroup("unarchive_channel_banner_polish", "off")
	e.openChannel(ch)
	var c *convo
	e.until("archived bar", 20*time.Second, func() bool {
		c = e.a.convoFor(ch, "")
		return c != nil && e.a.footerFor(c) == footArchived && c.jp != nil
	})
	e.until("the permission", 10*time.Second, func() bool { return svc.CanUnarchive(ch) })
	c.jp.unarchive.Click()
	e.settle(300 * time.Millisecond)
	if n := calls.Load(); n != 0 {
		t.Fatalf("off: the footer unarchived (%d calls)", n)
	}
	svc.SetExperimentGroup("unarchive_channel_banner_polish", "on")
	e.settle(300 * time.Millisecond)
	e.shot("channel-archived-unarchive")
	c.jp.unarchive.Click()
	e.until("conversations.unarchive", 10*time.Second, func() bool { return calls.Load() == 1 })
}

// core's "names" (a lookup answered: a scroll through old messages brings
// one for every few people it meets) doesn't read the open conversation
// again: the messages' hub converts the ones that name them. Every "names"
// used to convert each message the channel had loaded, twice a second over
// 3,000 of them while paging back.
func TestNamesDoNotReloadTheChannel(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	ch := fs.ChannelIDs()[0]
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	e.openChannel(ch)
	e.until("history", 20*time.Second, func() bool { return e.loadedMessages(ch) > 0 })
	e.settle(time.Second)

	loads, stop := messages.CountLoads(ch)
	defer stop()
	const events = 20
	for i := 0; i < events; i++ {
		ev := core.Event{Type: "names", Users: []string{fmt.Sprintf("U0NAMED%04d", i)}}
		messages.ApplyEvent(e.a.Core(), ev)
		e.a.data.handle(e.a, ev)
		e.settle(50 * time.Millisecond) // a load it started has landed
	}
	// core's own poll may read the channel once or twice meanwhile
	if n := loads(); n > 2 {
		t.Errorf("%d names events read the open channel again %d times", events, n)
	}
}
