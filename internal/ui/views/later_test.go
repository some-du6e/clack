package views

import (
	"encoding/json"
	"fmt"
	"image"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/layout"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/popups"
)

// Work package W42 (docs/GAPS-2026-11-14.md gap 11): a To-dos or Saved
// row's click opens its message beside the page in the secondary column
// (Slack's jumpToSavedMessage, where L1Ms puts it), keeps the list and
// selects the row; a reply or a thread's root opens its thread at the
// message; a deleted message's click opens LaterRemoveModal. On
// internal/fakeslack with made-up messages only; Slack's cites are in
// later_beside.go.

// The made-up saved messages, in ViewsChannel.
const (
	w42TopTS   = "1762800100.000100" // outside any thread
	w42RootTS  = "1762800200.000100" // a thread's root (its thread_ts its own ts)
	w42ReplyTS = "1762800300.000100" // its reply
	w42GoneTS  = "1762800900.000100" // a message messages.list doesn't have
)

// w42Items serves saved.list with four items in todo state on those
// messages and messages.list with the three that exist (the fourth comes
// back Gone, deleted).
func w42Items(t *testing.T, todo string) *core.App {
	t.Helper()
	now := time.Now().Unix()
	item := func(ts string, age int64) map[string]any {
		return map[string]any{"item_id": fakeslack.ViewsChannel, "item_type": "message", "ts": ts, "todo_state": todo, "date_created": now - age}
	}
	items := []map[string]any{item(w42TopTS, 100), item(w42ReplyTS, 200), item(w42RootTS, 300), item(w42GoneTS, 400)}
	msgs := []map[string]any{
		{"type": "message", "ts": w42TopTS, "user": "U0FAKE00001", "text": "a synthetic plan to look over"},
		{"type": "message", "ts": w42RootTS, "thread_ts": w42RootTS, "user": "U0FAKE00002", "text": "a synthetic question",
			"reply_count": 1, "latest_reply": w42ReplyTS, "reply_users": []string{"U0FAKE00001"}},
		{"type": "message", "ts": w42ReplyTS, "thread_ts": w42RootTS, "user": "U0FAKE00001", "text": "a synthetic answer"},
	}
	app, _ := vkFake(t, func(method string, f url.Values) (any, bool) {
		switch method {
		case "saved.list":
			return map[string]any{"ok": true, "saved_items": items}, true
		case "messages.list":
			var want []struct {
				Channel    string   `json:"channel"`
				Timestamps []string `json:"timestamps"`
			}
			_ = json.Unmarshal([]byte(f.Get("message_ids")), &want)
			out := map[string][]map[string]any{}
			for _, w := range want {
				for _, ts := range w.Timestamps {
					for _, m := range msgs {
						if w.Channel == fakeslack.ViewsChannel && m["ts"] == ts {
							out[w.Channel] = append(out[w.Channel], m)
						}
					}
				}
			}
			return map[string]any{"ok": true, "messages": out}, true
		}
		return nil, false
	})
	return app
}

func w42Key(ts string) string { return fakeslack.ViewsChannel + "/" + ts }

// w42SavedPage sets the has_starred_item pref (6owI hq, with later_todos)
// among the prefs the core has.
func w42SavedPage(app *core.App, on bool) {
	app.S.RLock()
	raw := maps.Clone(app.S.RawPrefs)
	app.S.RUnlock()
	if raw == nil {
		raw = map[string]json.RawMessage{}
	}
	delete(raw, "has_starred_item")
	if on {
		raw["has_starred_item"] = json.RawMessage("true")
	}
	app.S.SetRawPrefs(raw)
}

// A To-dos row (kmjU, ZrhC F): a message outside a thread opens its
// conversation beside the page at the message (jpad R9), the list stays
// and the row is selected; a reply opens its thread at the reply, a
// thread's root its thread at the root (toThread's replyTs); none of
// them navigates. A deleted message opens LaterRemoveModal and nothing
// else (Kivd).
func TestTodosRowClickLikeSlack(t *testing.T) {
	w26Modes(t, func(t *testing.T, dark bool) {
		app := w42Items(t, "to_do")
		app.SetExperimentGroup("later_todos", "on")
		h := newW26Host(app, dark)
		l := NewLater(h)
		// the page's width beside the column (45% of a 1440 window's panel)
		e := &vaEnv{size: image.Pt(620, 900)}
		e.draw = func(gtx layout.Context) {
			l.Layout(gtx)
			for _, o := range h.open() {
				o.Layout(gtx)
			}
		}
		e.until(t, "the to-dos", func() bool { return len(l.view) == 4 })
		e.frame()
		e.frame()
		for _, it := range l.view {
			if gone := it.TS == w42GoneTS; laterTombstoned(&it) != gone || gone == (it.Msg != nil) {
				t.Fatalf("the fixture's hydration: %+v", it)
			}
		}
		listY := e.size.Y - l.kb.viewH
		selected := func() string { return l.todoSelection(l.todoRows(todoNow())) }
		for _, c := range []struct {
			name, ts, thread string
		}{
			{"a message outside a thread", w42TopTS, ""},
			{"a reply", w42ReplyTS, w42RootTS},
			{"a thread's root", w42RootTS, w42RootTS},
		} {
			kbClickRow(t, e, l.kb, w42Key(c.ts), listY)
			if h.secCh != fakeslack.ViewsChannel || h.secThread != c.thread || h.secAt != c.ts {
				t.Fatalf("%s: the column shows %q thread %q at %q, want thread %q at %q", c.name, h.secCh, h.secThread, h.secAt, c.thread, c.ts)
			}
			if nav, th := h.last(); nav != "" || th != "" {
				t.Fatalf("%s: navigated to %q / opened the thread pane %q instead", c.name, nav, th)
			}
			if got := selected(); got != w42Key(c.ts) {
				t.Errorf("%s: selected row %q, want %q", c.name, got, w42Key(c.ts))
			}
			if ch, ts := l.Selected(); ch != fakeslack.ViewsChannel || ts != c.ts {
				t.Errorf("%s: Selected %q/%q", c.name, ch, ts)
			}
			if c.thread == "" {
				vaShot(t, e, "todos-beside-selected", dark)
			}
		}
		// the column closed: no row selected
		h.secCh, h.secThread, h.secAt = "", "", ""
		e.frame()
		if got := selected(); got != "" {
			t.Errorf("with the column closed %q is still selected", got)
		}
		kbClickRow(t, e, l.kb, w42Key(w42GoneTS), listY)
		if actLastModal(h.vaHost) == nil {
			t.Fatal("a deleted message's click opened no LaterRemoveModal")
		}
		if h.secCh != "" || len(h.navs) != 0 || len(h.threads) != 0 {
			t.Errorf("a deleted message's click also opened %q / navigated %q / threads %q", h.secCh, h.navs, h.threads)
		}
	})
}

// The Saved page's rows (BookmarksPage draws kmjU with
// openInSecondaryView): under 6owI hq (later_todos and the
// has_starred_item pref) a conversation opens beside the page and the row
// is selected; without it the conversation replaces the page (L1Ms keeps
// a Channel in the Primary), while a thread is always a secondary view
// (+zKh aK). Saved's Enter (eQN2 eT) is jumpToSavedMessage too.
func TestSavedRowClickLikeSlack(t *testing.T) {
	w26Modes(t, func(t *testing.T, dark bool) {
		app := w42Items(t, "saved")
		app.SetExperimentGroup("later_todos", "on")
		w42SavedPage(app, true)
		h := newW26Host(app, dark)
		s := NewSaved(h)
		e := &vaEnv{size: image.Pt(620, 900)}
		e.draw = func(gtx layout.Context) {
			s.Layout(gtx)
			for _, o := range h.open() {
				o.Layout(gtx)
			}
		}
		e.until(t, "the saved items", func() bool { return len(s.feed.items) == 4 })
		e.frame()
		e.frame()
		listY := e.size.Y - s.kb.viewH
		kbClickRow(t, e, s.kb, w42Key(w42TopTS), listY)
		if h.secCh != fakeslack.ViewsChannel || h.secThread != "" || h.secAt != w42TopTS || len(h.navs) != 0 {
			t.Fatalf("hq: the column shows %q/%q at %q, navigated %q", h.secCh, h.secThread, h.secAt, h.navs)
		}
		if ch, ts := s.Selected(); ch != fakeslack.ViewsChannel || ts != w42TopTS {
			t.Errorf("hq: Selected %q/%q", ch, ts)
		}
		vaShot(t, e, "saved-beside-selected", dark)
		kbClickRow(t, e, s.kb, w42Key(w42ReplyTS), listY)
		if h.secThread != w42RootTS || h.secAt != w42ReplyTS {
			t.Fatalf("a saved reply: the column shows thread %q at %q", h.secThread, h.secAt)
		}
		// without the saved page the conversation takes the primary, at
		// the message; a thread still opens beside the page
		w42SavedPage(app, false)
		h.secCh, h.secThread, h.secAt = "", "", ""
		e.frame()
		if ch, _ := s.Selected(); ch != "" {
			t.Errorf("with the column closed %q is still selected", ch)
		}
		kbClickRow(t, e, s.kb, w42Key(w42TopTS), listY)
		if nav, _ := h.last(); nav != "c/"+fakeslack.ViewsChannel+"/m/"+w42TopTS || h.secCh != "" {
			t.Errorf("without hq: went to %q, column %q", nav, h.secCh)
		}
		kbClickRow(t, e, s.kb, w42Key(w42RootTS), listY)
		if h.secThread != w42RootTS || h.secAt != w42RootTS {
			t.Errorf("without hq a thread's root: the column shows thread %q at %q", h.secThread, h.secAt)
		}
		// a deleted message's click opens LaterRemoveModal (Kivd), with
		// the saved item's copy
		n := len(h.navs)
		kbClickRow(t, e, s.kb, w42Key(w42GoneTS), listY)
		if actLastModal(h.vaHost) == nil {
			t.Fatal("a deleted saved message's click opened no LaterRemoveModal")
		}
		if len(h.navs) != n {
			t.Errorf("a deleted saved message's click navigated to %q", h.navs[n:])
		}
	})
}

// Later's ways into a canvas's file channel (canvas-mention round 6).
// Slack's To-dos and Saved rows and the rail peek's rows run
// jumpToSavedMessage (vh7T → jumpToMessage, isSpaceship): the canvas,
// never the file channel's conversation or its thread view. The menu's
// Open in Home is R9 toMessage (e6), which RedirectFileChannel makes the
// thread view on the message, and Open in split view is
// openInSplitView(R9) at the message (ta). Made-up messages only.

// lfHost is w26Host with Later's file channel hooks (SavedJumper) and the
// split view, recording what the page asks for.
type lfHost struct {
	*w26Host
	jumps  []string // JumpToSaved: "ch thread ts side|full"
	homes  []string // OpenSavedInHome: "ch/ts"
	splits []string // OpenSplit's routes
}

func (h *lfHost) JumpToSaved(ch, thread, ts string, where FileWhere) bool {
	if !h.Core().IsFileChannelID(ch) {
		return false
	}
	h.jumps = append(h.jumps, ch+" "+thread+" "+ts+" "+map[FileWhere]string{FileSide: "side", FileFull: "full", FileInPane: "pane"}[where])
	return true
}

func (h *lfHost) OpenSavedInHome(ch, ts string) bool {
	if !h.Core().IsFileChannelID(ch) {
		return false
	}
	h.homes = append(h.homes, ch+"/"+ts)
	return true
}

func (h *lfHost) OpenSplit(route string) { h.splits = append(h.splits, route) }
func (h *lfHost) SplitViewOK() bool      { return true }
func (h *lfHost) InSplitView() bool      { return false }

var (
	_ SavedJumper        = (*lfHost)(nil)
	_ popups.SplitViewer = (*lfHost)(nil)
)

// lfItems serves saved.list with the canvas mention in todo state (in the
// canvas's file channel, stored as the private is_file conversation it
// is) and messages.list with its message.
func lfItems(t *testing.T, todo string) *core.App {
	t.Helper()
	now := time.Now().Unix()
	items := []map[string]any{{"item_id": fakeslack.CanvasMentionChannel, "item_type": "message", "ts": fakeslack.CanvasMentionTS,
		"todo_state": todo, "date_created": now - 100}}
	msg := map[string]any{"type": "message", "subtype": "document_mention", "ts": fakeslack.CanvasMentionTS, "user": "U0FAKE00001",
		"text": "a synthetic mention", "document_mention": map[string]any{"file_id": fakeslack.CanvasMentionFile,
			"section_id": fakeslack.CanvasMentionSection}}
	app, _ := vkFake(t, func(method string, f url.Values) (any, bool) {
		switch method {
		case "saved.list":
			return map[string]any{"ok": true, "saved_items": items}, true
		case "messages.list":
			var want []struct {
				Channel    string   `json:"channel"`
				Timestamps []string `json:"timestamps"`
			}
			_ = json.Unmarshal([]byte(f.Get("message_ids")), &want)
			out := map[string][]map[string]any{}
			for _, w := range want {
				if w.Channel == fakeslack.CanvasMentionChannel && slices.Contains(w.Timestamps, fakeslack.CanvasMentionTS) {
					out[w.Channel] = append(out[w.Channel], msg)
				}
			}
			return map[string]any{"ok": true, "messages": out}, true
		}
		return nil, false
	})
	app.S.PutConv(slack.Conversation{ID: fakeslack.CanvasMentionChannel, Name: fakeslack.CanvasMentionTitle, IsChannel: true, IsGroup: true,
		IsPrivate: true, IsFile: true, IsMember: true, NumMembers: 2})
	app.SetExperimentGroup("later_todos", "on")
	return app
}

func lfKey() string { return fakeslack.CanvasMentionChannel + "/" + fakeslack.CanvasMentionTS }

// A To-dos row, the rail peek's row and a Saved row on a saved canvas
// mention are jumpToSavedMessage: the host's file jump, beside the list
// (To-dos, Saved under hq) or in the page's place (Saved without hq),
// never the column's toMessage. The peek opens the To-dos tab first.
func testLaterFileChannelRowsJumpLikeSlack(t *testing.T) {
	want := func(where string) []string {
		return []string{fakeslack.CanvasMentionChannel + "  " + fakeslack.CanvasMentionTS + " " + where}
	}
	t.Run("todos", func(t *testing.T) {
		h := &lfHost{w26Host: newW26Host(lfItems(t, "to_do"), false)}
		l := NewLater(h)
		e := &vaEnv{size: image.Pt(620, 900)}
		e.draw = func(gtx layout.Context) { l.Layout(gtx) }
		e.until(t, "the to-do", func() bool { return len(l.view) == 1 && l.view[0].Msg != nil })
		e.frame()
		kbClickRow(t, e, l.kb, lfKey(), e.size.Y-l.kb.viewH)
		if !slices.Equal(h.jumps, want("side")) || h.secCh != "" || len(h.navs) != 0 || len(h.threads) != 0 {
			t.Errorf("the row: jumps %q, column %q, navigated %q, threads %q; want the jump beside the list alone", h.jumps, h.secCh, h.navs, h.threads)
		}
		// the rail peek's row: maybeClosePeek, the To-dos tab, the jump
		h.jumps, h.navs = nil, nil
		closed := false
		l.peeking, l.peekClose = true, func() { closed = true }
		it := l.view[0]
		l.rowClick(&it)
		l.peeking, l.peekClose = false, nil
		if !closed || !slices.Equal(h.navs, []string{"later"}) || !slices.Equal(h.jumps, want("side")) || h.secCh != "" {
			t.Errorf("the peek's row: closed %v, navigated %q, jumps %q, column %q; want the To-dos tab and the jump beside it", closed, h.navs, h.jumps, h.secCh)
		}
	})
	t.Run("saved", func(t *testing.T) {
		app := lfItems(t, "saved")
		h := &lfHost{w26Host: newW26Host(app, false)}
		s := NewSaved(h)
		e := &vaEnv{size: image.Pt(620, 900)}
		e.draw = func(gtx layout.Context) { s.Layout(gtx) }
		e.until(t, "the saved item", func() bool { return len(s.feed.items) == 1 })
		e.frame()
		listY := e.size.Y - s.kb.viewH
		kbClickRow(t, e, s.kb, lfKey(), listY)
		if !slices.Equal(h.jumps, want("full")) || len(h.navs) != 0 {
			t.Errorf("without hq: jumps %q, navigated %q; want the jump in the page's place", h.jumps, h.navs)
		}
		h.jumps = nil
		w42SavedPage(app, true)
		e.frame()
		kbClickRow(t, e, s.kb, lfKey(), listY)
		if !slices.Equal(h.jumps, want("side")) || h.secCh != "" {
			t.Errorf("hq: jumps %q, column %q; want the jump beside the page", h.jumps, h.secCh)
		}
	})
}

// The menu's Open in Home is R9 toMessage (forceTab Home), which the host
// redirects for a file channel (OpenSavedInHome), and Open in split view
// opens the message itself in the split view (openInSplitView of R9), not
// the conversation (toChannel).
func testLaterFileChannelMenuLikeSlack(t *testing.T) {
	h := &lfHost{w26Host: newW26Host(lfItems(t, "to_do"), false)}
	l := NewLater(h)
	e := &vaEnv{size: image.Pt(620, 900)}
	e.draw = func(gtx layout.Context) { l.Layout(gtx) }
	e.until(t, "the to-do", func() bool { return len(l.view) == 1 && l.view[0].Msg != nil })
	items := l.savedMenu(h, l.view[0])
	do := func(key string) bool {
		for _, mi := range items {
			if mi.Key == key && mi.Do != nil {
				mi.Do()
				return true
			}
		}
		return false
	}
	if !do("open_in_home") || !slices.Equal(h.homes, []string{lfKey()}) || len(h.navs) != 0 {
		t.Errorf("Open in Home: the redirect saw %q, navigated %q; want toMessage %s through the redirect", h.homes, h.navs, lfKey())
	}
	if !do(popups.SplitKey) || !slices.Equal(h.splits, []string{"c/" + fakeslack.CanvasMentionChannel + "/m/" + fakeslack.CanvasMentionTS}) {
		t.Errorf("Open in split view opened %q, want the message c/%s/m/%s", h.splits, fakeslack.CanvasMentionChannel, fakeslack.CanvasMentionTS)
	}
}

func TestLaterFileChannel(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"RowsJumpLikeSlack", testLaterFileChannelRowsJumpLikeSlack},
		{"MenuLikeSlack", testLaterFileChannelMenuLikeSlack},
	} {
		t.Run(c.name, c.run)
	}
}

// "Remove deleted messages" (the Later page's clean-up item 3) unsaves
// tombstones only: a message that failed to load also has no Msg, and
// after a messages.list error (too_many_channels in Karim's clack.log)
// the old `it.Msg == nil` test would have unsaved every saved item on
// the page. On internal/fakeslack with made-up channels and messages.

const (
	luHereTS = "1762800100.000100" // a message messages.list has
	luGoneTS = "1762800900.000100" // a deleted one: not in its channel's answer
)

// luChannel is the i-th made-up channel; the ids sort in i order, so
// channels 0-9 share messages.list's first group and 10-11 its second.
func luChannel(i int) string { return fmt.Sprintf("C0LU%05d", i) }

const luChannels = 12

// luFake serves saved.list with a to-do on luHereTS in each of 12
// channels, plus one on luGoneTS in channels 0 and 11, and messages.list
// with the luHereTS messages. A messages.list call carrying a channel
// failing() names answers too_many_channels. It returns the
// saved.delete calls' "channel/ts" and how many messages.list calls
// asked for these channels.
func luFake(t *testing.T, failing func(ch string) bool) (*core.App, func() []string, func() int) {
	t.Helper()
	now := time.Now().Unix()
	var items []map[string]any
	for i := range luChannels {
		items = append(items, map[string]any{"item_id": luChannel(i), "item_type": "message", "ts": luHereTS, "todo_state": "to_do", "date_created": now - int64(100+i)})
	}
	for _, i := range []int{0, 11} {
		items = append(items, map[string]any{"item_id": luChannel(i), "item_type": "message", "ts": luGoneTS, "todo_state": "to_do", "date_created": now - 50})
	}
	var mu sync.Mutex
	var deletes []string
	lists := 0
	app, _ := vkFake(t, func(method string, f url.Values) (any, bool) {
		switch method {
		case "saved.list":
			return map[string]any{"ok": true, "saved_items": items}, true
		case "saved.delete":
			mu.Lock()
			deletes = append(deletes, f.Get("item_id")+"/"+f.Get("ts"))
			mu.Unlock()
			return map[string]any{"ok": true}, true
		case "messages.list":
			var want []struct {
				Channel    string   `json:"channel"`
				Timestamps []string `json:"timestamps"`
			}
			_ = json.Unmarshal([]byte(f.Get("message_ids")), &want)
			if len(want) > 0 && strings.HasPrefix(want[0].Channel, "C0LU") {
				mu.Lock()
				lists++
				mu.Unlock()
			}
			out := map[string][]map[string]any{}
			for _, w := range want {
				if failing(w.Channel) {
					return map[string]any{"ok": false, "error": "too_many_channels"}, true
				}
				for _, ts := range w.Timestamps {
					if ts == luHereTS {
						out[w.Channel] = append(out[w.Channel], map[string]any{"type": "message", "ts": ts, "user": "U0FAKE00001", "text": "a synthetic note in " + w.Channel})
					}
				}
			}
			return map[string]any{"ok": true, "messages": out}, true
		}
		return nil, false
	})
	for i := range luChannels {
		app.S.PutConv(slack.Conversation{ID: luChannel(i), Name: fmt.Sprintf("synthetic-%02d", i), IsChannel: true, IsMember: true, NumMembers: 3})
	}
	app.SetExperimentGroup("later_todos", "on")
	return app, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), deletes...)
		}, func() int {
			mu.Lock()
			defer mu.Unlock()
			return lists
		}
}

// luPage lays the To-dos page out until its 14 items load.
func luPage(t *testing.T, app *core.App) (*Later, *vaEnv) {
	t.Helper()
	h := newW26Host(app, false)
	l := NewLater(h)
	e := &vaEnv{size: image.Pt(620, 900)}
	e.draw = func(gtx layout.Context) { l.Layout(gtx) }
	e.until(t, "the to-dos", func() bool { return len(l.feed.items) == luChannels+2 })
	e.frame()
	return l, e
}

// luItem finds the page's item on ch/ts.
func luItem(t *testing.T, l *Later, ch, ts string) core.SavedItem {
	t.Helper()
	for _, it := range l.feed.items {
		if it.Channel == ch && it.TS == ts {
			return it
		}
	}
	t.Fatalf("no item %s/%s", ch, ts)
	return core.SavedItem{}
}

// Every messages.list call fails: no item has its message and none is
// Gone, so clean-up 3 finds nothing to remove and makes no saved.delete
// call at all.
func TestLaterCleanUpKeepsUnloadedMessages(t *testing.T) {
	app, deletes, lists := luFake(t, func(string) bool { return true })
	l, e := luPage(t, app)
	if n := lists(); n != 2+luChannels {
		t.Errorf("%d messages.list calls for %d channels, want 2 groups of up to 10, then each channel on its own", n, luChannels)
	}
	for _, it := range l.feed.items {
		if it.Msg != nil || it.Gone || laterTombstoned(&it) {
			t.Fatalf("an item whose lookup failed: Msg %v, Gone %v", it.Msg != nil, it.Gone)
		}
	}
	l.cleanUp(3)
	// a write would run off the frame loop: give one the time to land
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		e.frame()
		time.Sleep(20 * time.Millisecond)
	}
	if d := deletes(); len(d) != 0 {
		t.Fatalf("clean-up unsaved %d messages that only failed to load: %v", len(d), d)
	}
	if len(l.feed.items) != luChannels+2 {
		t.Errorf("clean-up dropped rows: %d left", len(l.feed.items))
	}
}

// Channel 10 fails its group (channels 10-11), which is asked again
// channel by channel: every other channel's messages load and draw, and
// the deleted messages of channels 0 and 11 (answered) are Gone, while
// channel 10's missing message says nothing (no answer). Clean-up 3
// unsaves those two deleted messages and nothing else.
func TestLaterCleanUpFailedGroupOnlyRemovesTombstones(t *testing.T) {
	failed := map[string]bool{luChannel(10): true}
	app, deletes, lists := luFake(t, func(ch string) bool { return failed[ch] })
	l, e := luPage(t, app)
	if n := lists(); n != 2+2 {
		t.Errorf("%d messages.list calls for %d channels, want 2 groups of up to 10, then the failed one's 2 channels", n, luChannels)
	}
	for i := range luChannels {
		it := luItem(t, l, luChannel(i), luHereTS)
		if loaded := i != 10; (it.Msg != nil) != loaded || it.Gone {
			t.Errorf("%s (its group answered %v): Msg %v, Gone %v", luChannel(i), loaded, it.Msg != nil, it.Gone)
		} else if loaded && it.Msg.Text != "a synthetic note in "+luChannel(i) {
			t.Errorf("%s draws %q", luChannel(i), it.Msg.Text)
		}
	}
	if it := luItem(t, l, luChannel(0), luGoneTS); !it.Gone || !laterTombstoned(&it) {
		t.Errorf("channel 0's deleted message isn't Gone: %+v", it)
	}
	if it := luItem(t, l, luChannel(11), luGoneTS); !it.Gone || !laterTombstoned(&it) {
		t.Errorf("channel 11's deleted message, answered on its own, isn't Gone: %+v", it)
	}
	l.cleanUp(3)
	want := []string{luChannel(0) + "/" + luGoneTS, luChannel(11) + "/" + luGoneTS}
	e.until(t, "the tombstones' saved.delete", func() bool { return len(deletes()) >= 2 })
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		e.frame()
		time.Sleep(20 * time.Millisecond)
	}
	d := deletes()
	slices.Sort(d)
	if !slices.Equal(d, want) {
		t.Fatalf("saved.delete calls %v, want only %v", d, want)
	}
}
