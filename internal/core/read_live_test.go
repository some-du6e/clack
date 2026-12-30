package core

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// Reads that land after the socket's writes, and the order the revisions
// they bring go out in (store/read_revisions.go, read_changes.go). These
// pin the merge with msg-latency too: its SetLatestSince and RefreshRange
// carry the same read hooks, over what they keep (store's
// TestRefreshRangeRead), and announce after (TestReadsAnnounce).

func pageJSON(msgs ...map[string]any) string {
	b, _ := json.Marshal(map[string]any{"ok": true, "has_more": false, "messages": msgs})
	return string(b)
}

// updatesOf drains evs until they go quiet and returns the texts the
// updates of ts carried, in order.
func updatesOf(evs <-chan Event, ts string) []string {
	var out []string
	for {
		select {
		case ev := <-evs:
			if ev.Type == "update" && ev.TS == ts && ev.Msg != nil {
				out = append(out, ev.Msg.Text)
			}
		case <-time.After(150 * time.Millisecond):
			return out
		}
	}
}

func liveVote(ts string, n int) map[string]any {
	return map[string]any{"type": "message", "ts": ts, "user": "U1", "text": fmt.Sprintf("votes: %d", n)}
}

// A window read that went out before the vote's chat.update keeps the
// socket's revision. The page, read before the change, brings the older
// one: it reaches no copy (an Activity row's, fetched by id, included)
// and goes out as no change, as PutFetched and SetThreadSince keep what
// the socket changed while they were out.
func TestWindowReadKeepsSocketRevision(t *testing.T) {
	a, f := testApp(t)
	const ch, ts = "C1", "1762791000.000100"
	a.S.PutFetched(ch, []slack.Message{{Type: "message", TS: ts, User: "U1", Text: "votes: 1"}}, a.S.LiveSeq()) // Activity's copy
	f.reply["conversations.history"] = pageJSON(liveVote(ts, 1))
	f.hooks["conversations.history"] = func(url.Values) {
		a.handle(rtm("message", map[string]any{"subtype": "message_changed", "hidden": true, "channel": ch, "ts": "1762791001.000100",
			"message": liveVote(ts, 2), "previous_message": liveVote(ts, 1)}))
	}
	evs, stop := a.Subscribe()
	defer stop()
	if _, err := a.History(context.Background(), ch, ""); err != nil {
		t.Fatal(err)
	}
	if m, ok := a.S.FindHeld(ch, ts); !ok || m.Text != "votes: 2" {
		t.Errorf("the store's copy after the read: %q (%v), want the socket's votes: 2", m.Text, ok)
	}
	if w := a.S.Timeline(ch); w == nil || len(w.Msgs) != 1 || w.Msgs[0].Text != "votes: 2" {
		t.Errorf("the window after the read: %+v", w)
	}
	if c, ok := a.MessageChange(ch, ts); !ok || c.Msg == nil || c.Msg.Text != "votes: 2" {
		t.Errorf("the change table after the read: %+v (%v)", c, ok)
	}
	for _, s := range updatesOf(evs, ts) {
		if s != "votes: 2" {
			t.Errorf("an update carried %q after the socket's votes: 2", s)
		}
	}
}

// A window read bringing a new revision of a message the store held only
// as a copy fetched by id (an Activity row's, read before a socket gap)
// gives it to that copy and announces it, through History and Refresh:
// every view keeping copies takes it.
func TestWindowReadAnnouncesRevision(t *testing.T) {
	a, f := testApp(t)
	const ch, ts = "C1", "1762791100.000100"
	a.S.PutFetched(ch, []slack.Message{{Type: "message", TS: ts, User: "U1", Text: "votes: 1"}}, a.S.LiveSeq())
	for i, read := range []func() error{
		func() error { _, err := a.History(context.Background(), ch, ""); return err },
		func() error { _, err := a.Refresh(context.Background(), ch); return err },
	} {
		want := fmt.Sprintf("votes: %d", i+2)
		f.mu.Lock()
		f.reply["conversations.history"] = pageJSON(liveVote(ts, i+2))
		f.mu.Unlock()
		start := a.MessageChangeSeq()
		if err := read(); err != nil {
			t.Fatal(err)
		}
		if m, ok := a.S.FindHeld(ch, ts); !ok || m.Text != want {
			t.Errorf("read %d: the store's copy %q (%v), want %q", i, m.Text, ok, want)
		}
		if c, ok := a.MessageChange(ch, ts); !ok || c.Seq <= start || c.Msg == nil || c.Msg.Text != want {
			t.Errorf("read %d: the change table has %+v (%v), want %q announced", i, c, ok, want)
		}
	}
}

// A thread read that went out before a socket write keeps the write. The
// replies answer's root, read before message_replied counted a new reply,
// before message_locked turned replies off, or before the viewer took a
// link preview off, mustn't put the older root back in any copy, nor go
// out as a change after the write's (store.MutateNoted notes each write
// under the lock it makes it with).
func TestThreadReadKeepsSocketWrites(t *testing.T) {
	const ch, root, reply = "C1", "1762791200.000100", "1762791210.000100"
	rootAt := func(n int) map[string]any {
		return map[string]any{"type": "message", "ts": root, "thread_ts": root, "user": "U1", "text": "a synthetic root",
			"reply_count": n, "reply_users": []string{"U2"}, "reply_users_count": 1, "latest_reply": reply,
			"attachments": []any{map[string]any{"id": 1, "from_url": "https://example.invalid/a", "title": "a synthetic preview"}}}
	}
	replyMsg := map[string]any{"type": "message", "ts": reply, "thread_ts": root, "user": "U2", "text": "a synthetic reply"}
	for _, tc := range []struct {
		name  string
		write func(a *App)
		kept  func(m slack.Message) string // "" when m keeps the write
	}{
		{"message_replied", func(a *App) {
			a.handle(rtm("message", repliedEvent(ch, slack.Message{TS: root, User: "U1", Text: "a synthetic root"}, 2, []string{"U2"}, "1762791220.000100")))
		}, func(m slack.Message) string {
			if m.ReplyCount != 2 {
				return fmt.Sprintf("%d replies, the socket said 2", m.ReplyCount)
			}
			return ""
		}},
		{"message_locked", func(a *App) {
			a.handle(rtm("message", map[string]any{"subtype": "message_locked", "hidden": true, "channel": ch, "thread_ts": root, "is_locked": true}))
		}, func(m slack.Message) string {
			if !m.IsLocked {
				return "replies on, the socket turned them off"
			}
			return ""
		}},
		{"DeleteAttachment", func(a *App) {
			_ = a.DeleteAttachment(context.Background(), ch, root, "1")
		}, func(m slack.Message) string {
			if len(m.Attachments) != 0 {
				return fmt.Sprintf("%d link previews, the viewer took it off", len(m.Attachments))
			}
			return ""
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, f := testApp(t)
			var w slack.Message
			b, _ := json.Marshal(rootAt(1))
			if err := json.Unmarshal(b, &w); err != nil {
				t.Fatal(err)
			}
			a.S.SetLatest(ch, []slack.Message{w}, false) // the open channel's root; its thread never read
			f.reply["conversations.replies"] = pageJSON(rootAt(1), replyMsg)
			f.reply["chat.deleteAttachment"] = `{"ok":true}`
			var wrote uint64
			f.hooks["conversations.replies"] = func(url.Values) {
				tc.write(a)
				wrote = a.MessageChangeSeq()
			}
			if _, err := a.Replies(context.Background(), ch, root); err != nil {
				t.Fatal(err)
			}
			if m, ok := a.S.FindHeld(ch, root); !ok {
				t.Fatal("the store holds no root")
			} else if s := tc.kept(m); s != "" {
				t.Errorf("the root after the read: %s", s)
			}
			th, _ := a.S.Thread(ch, root)
			if len(th) == 0 || th[0].TS != root {
				t.Fatalf("the thread after the read: %+v", th)
			}
			if s := tc.kept(th[0]); s != "" {
				t.Errorf("the thread's root after the read: %s", s)
			}
			if c, ok := a.MessageChange(ch, root); ok && c.Seq > wrote {
				t.Errorf("the read announced the root (change %d) after the write (%d)", c.Seq, wrote)
			}
		})
	}
}

// A read's revision goes out as the store holds the message when it goes
// out. A change the socket made after the read (an edit, a reaction, a
// deletion), whose own update went out first, is never undone by it: the
// change table and every view keep the socket's.
func TestReadRevisionOrderedWithSocket(t *testing.T) {
	const ch, ts = "C1", "1762791300.000100"
	msg := func(text string) slack.Message { return slack.Message{Type: "message", TS: ts, User: "U1", Text: text} }
	read := func(t *testing.T) *App {
		a, _ := testApp(t)
		a.S.PutFetched(ch, []slack.Message{msg("votes: 1")}, a.S.LiveSeq())
		a.S.PutFetched(ch, []slack.Message{msg("votes: 2")}, a.S.LiveSeq()) // a read brings votes: 2, not announced yet
		return a
	}
	t.Run("edit", func(t *testing.T) {
		a := read(t)
		a.handle(rtm("message", map[string]any{"subtype": "message_changed", "hidden": true, "channel": ch, "ts": "1762791301.000100",
			"message": liveVote(ts, 3), "previous_message": liveVote(ts, 2)}))
		a.announceReads()
		if c, _ := a.MessageChange(ch, ts); c.Msg == nil || c.Msg.Text != "votes: 3" {
			t.Errorf("after the edit and the read's announcement: %+v, want the edit's votes: 3", c.Msg)
		}
	})
	t.Run("reaction", func(t *testing.T) {
		a := read(t)
		a.handle(rtm("reaction_added", map[string]any{"user": "U2", "reaction": "tada", "item": map[string]any{"type": "message", "channel": ch, "ts": ts}}))
		a.announceReads()
		c, _ := a.MessageChange(ch, ts)
		if c.Msg == nil || c.Msg.Text != "votes: 2" || len(c.Msg.Reactions) != 1 {
			t.Errorf("after the reaction and the read's announcement: %+v, want votes: 2 with the tada", c.Msg)
		}
	})
	t.Run("deletion", func(t *testing.T) {
		a := read(t)
		a.handle(rtm("message", map[string]any{"subtype": "message_deleted", "hidden": true, "channel": ch, "deleted_ts": ts}))
		a.announceReads()
		if c, ok := a.MessageChange(ch, ts); !ok || !c.Deleted {
			t.Errorf("after the deletion and the read's announcement: %+v (%v), want it deleted", c, ok)
		}
	})
}

// An older page (scrolling up) is a read like the newest one: a reaction
// the socket brought while it was out stays, a message the socket
// changed meanwhile keeps the socket's copy, and a revision the store
// held another of (an Activity row's copy) reaches every copy and goes
// out as a change.
func TestOlderPageRead(t *testing.T) {
	a, f := testApp(t)
	const ch, newest, old, edited = "C1", "1762791490.000100", "1762791400.000100", "1762791410.000100"
	a.S.SetLatest(ch, []slack.Message{{Type: "message", TS: newest, User: "U1", Text: "the newest synthetic message"}}, true)
	a.S.PutFetched(ch, []slack.Message{
		{Type: "message", TS: old, User: "U1", Text: "votes: 1", Reactions: []slack.Reaction{{Name: "+1", Count: 1, Users: []string{"U1"}}}},
		{Type: "message", TS: edited, User: "U2", Text: "a synthetic draft"},
	}, a.S.LiveSeq())
	b, _ := json.Marshal(map[string]any{"ok": true, "has_more": false, "messages": []any{
		map[string]any{"type": "message", "ts": old, "user": "U1", "text": "votes: 2", "reactions": []any{map[string]any{"name": "+1", "count": 1, "users": []string{"U1"}}}},
		map[string]any{"type": "message", "ts": edited, "user": "U2", "text": "a synthetic draft"},
	}})
	f.reply["conversations.history"] = string(b)
	f.hooks["conversations.history"] = func(url.Values) {
		a.handle(rtm("reaction_added", map[string]any{"user": "U2", "reaction": "+1", "item": map[string]any{"type": "message", "channel": ch, "ts": old}}))
		a.handle(rtm("message", map[string]any{"subtype": "message_changed", "hidden": true, "channel": ch, "ts": "1762791411.000100",
			"message":          map[string]any{"type": "message", "ts": edited, "user": "U2", "text": "a synthetic plan, final"},
			"previous_message": map[string]any{"type": "message", "ts": edited, "user": "U2", "text": "a synthetic draft"}}))
	}
	start := a.MessageChangeSeq()
	p, err := a.History(context.Background(), ch, newest)
	if err != nil {
		t.Fatal(err)
	}
	// the list gets what the read kept, not the raw page
	got := map[string]Message{}
	for _, m := range p.Messages {
		got[m.TS] = m
	}
	if m := got[old]; m.Text != "votes: 2" || len(m.Reactions) != 1 || m.Reactions[0].Count != 2 {
		t.Errorf("the older page History hands the list: the vote %q %+v, want votes: 2 with both +1s", m.Text, m.Reactions)
	}
	if m := got[edited]; m.Text != "a synthetic plan, final" {
		t.Errorf("the older page History hands the list: the edited message %q, want the socket's", m.Text)
	}
	w := a.S.Timeline(ch)
	if w == nil {
		t.Fatal("no window")
	}
	byTS := map[string]slack.Message{}
	for _, m := range w.Msgs {
		byTS[m.TS] = m
	}
	if m := byTS[old]; m.Text != "votes: 2" || len(m.Reactions) != 1 || m.Reactions[0].Count != 2 {
		t.Errorf("the older page's vote in the window: %q %+v, want votes: 2 with both +1s", m.Text, m.Reactions)
	}
	if m := byTS[edited]; m.Text != "a synthetic plan, final" {
		t.Errorf("the message edited while the page was out: %q in the window, want the socket's", m.Text)
	}
	if m, ok := a.S.FindHeld(ch, old); !ok || m.Text != "votes: 2" {
		t.Errorf("the store's copy of the vote: %q", m.Text)
	}
	if c, ok := a.MessageChange(ch, old); !ok || c.Seq <= start || c.Msg == nil || c.Msg.Text != "votes: 2" {
		t.Errorf("the vote's revision wasn't announced: %+v (%v)", c, ok)
	}
	if c, _ := a.MessageChange(ch, edited); c.Msg == nil || c.Msg.Text != "a synthetic plan, final" {
		t.Errorf("the edit's latest change: %+v", c.Msg)
	}
}

// A thread's unread reply deleted while subscriptions.thread.getView was
// out leaves the card, and its unread count with it: the New line sits
// on the first unread reply still there, not on a read one.
func TestThreadsUnreadLeavesDeleted(t *testing.T) {
	a, f := testApp(t)
	const ch, root, r1, r2 = "C1", "1762791600.000100", "1762791610.000100", "1762791620.000100"
	reply := func(ts, text string) map[string]any {
		return map[string]any{"type": "message", "ts": ts, "thread_ts": root, "user": "U2", "text": text}
	}
	b, _ := json.Marshal(map[string]any{"ok": true, "has_more": false, "total_unread_replies": 1,
		"threads_state": map[string]any{"has_unreads": true, "mention_count": 0},
		"threads": []any{map[string]any{
			"root_msg":       map[string]any{"type": "message", "ts": root, "thread_ts": root, "user": "U1", "text": "a synthetic root", "channel": ch, "reply_count": 2},
			"latest_replies": []any{reply(r1, "a read reply"), reply(r2, "an unread reply")},
			"unread_replies": []any{reply(r2, "an unread reply")},
		}}})
	f.reply["subscriptions.thread.getView"] = string(b)
	f.hooks["subscriptions.thread.getView"] = func(url.Values) {
		a.handle(rtm("message", map[string]any{"subtype": "message_deleted", "hidden": true, "channel": ch, "deleted_ts": r2,
			"previous_message": reply(r2, "an unread reply")}))
	}
	p, err := a.Threads(context.Background(), "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Threads) != 1 {
		t.Fatalf("%d threads", len(p.Threads))
	}
	th := p.Threads[0]
	if len(th.Replies) != 1 || th.Replies[0].TS != r1 {
		t.Errorf("the card's replies: %d, want the read one alone", len(th.Replies))
	}
	if th.UnreadCount != 0 {
		t.Errorf("the card counts %d unread replies; its one unread reply was deleted", th.UnreadCount)
	}
}

// Every read that writes messages into the store announces what it
// brought: an announceReads after it, in its own block or one around it,
// before any return that follows it. The revisions a read notes wait in
// the store until core announces them, and a read that returns first (a
// later page failing in a loop of pages) strands them until another
// read's announcement. This holds msg-latency's reads to it once merged:
// SetLatestSince in fetchLatest, RefreshRange in refreshOlder,
// PrependOlderAt in History's older pages.
func TestReadsAnnounce(t *testing.T) {
	reads := map[string]bool{"SetLatestRead": true, "SetLatestSince": true, "SetThreadSince": true, "PutFetched": true,
		"PutFetchedAsked": true, "PrependOlderSince": true, "PrependOlderAt": true, "RefreshRange": true,
		"AddThreadPageSince": true,                  // a replies read's page (thread_pages.go)
		"SetLatestReadAt":    true, "CatchUp": true} // a newest page and a catch-up past a stale end (reached_end.go)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	found := 0
	isRead := func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return false
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		x, ok := sel.X.(*ast.SelectorExpr)
		return ok && x.Sel.Name == "S" && reads[sel.Sel.Name]
	}
	// has reports whether n holds a call f wants, not looking into
	// function literals (another function's body)
	has := func(n ast.Node, f func(ast.Node) bool) bool {
		hit := false
		ast.Inspect(n, func(m ast.Node) bool {
			if hit {
				return false
			}
			if _, ok := m.(*ast.FuncLit); ok && m != n {
				return false
			}
			if f(m) {
				hit = true
			}
			return !hit
		})
		return hit
	}
	isAnnounce := func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return false
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		return ok && sel.Sel.Name == "announceReads"
	}
	isReturn := func(n ast.Node) bool { _, ok := n.(*ast.ReturnStmt); return ok }
	// announced reports whether the statements after the one at i of
	// blocks[len-1] announce before they return, else whether the blocks
	// around it do
	var announced func(blocks []*ast.BlockStmt, at []int) bool
	announced = func(blocks []*ast.BlockStmt, at []int) bool {
		if len(blocks) == 0 {
			return false
		}
		b, i := blocks[len(blocks)-1], at[len(at)-1]
		for _, st := range b.List[i+1:] {
			if has(st, isAnnounce) {
				return true
			}
			if has(st, isReturn) {
				return false
			}
		}
		return announced(blocks[:len(blocks)-1], at[:len(at)-1])
	}
	var walk func(body *ast.BlockStmt, name string)
	walk = func(body *ast.BlockStmt, name string) {
		var blocks []*ast.BlockStmt
		var at []int
		var visit func(n ast.Node) bool
		visit = func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncLit:
				walk(n.Body, name+" (a func literal)")
				return false
			case *ast.BlockStmt:
				blocks, at = append(blocks, n), append(at, 0)
				for i, st := range n.List {
					at[len(at)-1] = i
					ast.Inspect(st, visit)
				}
				blocks, at = blocks[:len(blocks)-1], at[:len(at)-1]
				return false
			}
			if isRead(n) {
				found++
				c := n.(*ast.CallExpr)
				if !announced(blocks, at) {
					t.Errorf("%s: %s in %s writes a read into the store and nothing after it, before it returns, announces what it brought (announceReads)",
						fset.Position(c.Pos()), c.Fun.(*ast.SelectorExpr).Sel.Name, name)
				}
			}
			return true
		}
		ast.Inspect(body, visit)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
				walk(fn.Body, fn.Name.Name)
			}
		}
	}
	if found < 5 {
		t.Fatalf("found %d reads; the list of the store's read calls is out of date", found)
	}
}

func (f *fakeSlack) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, m := range f.calls {
		if m == method {
			n++
		}
	}
	return n
}

// Round 5's core tests: a message_changed of a message older than the
// window stays out of it, an answer without a message drops its fetched
// copy, a read's revision goes out after the pins and subscriptions it
// syncs, the reactions a read keeps, and Activity's badges' zero without
// the inbox.

// rangeWindow is C1's window: the newest ten messages, with older history
// beyond them (HasMore).
func rangeWindow(a *App) []slack.Message {
	var page []slack.Message
	for i := 0; i < 10; i++ {
		page = append(page, slack.Message{Type: "message", TS: fmt.Sprintf("1762795%03d.000100", 10+i), User: "U1", Text: fmt.Sprintf("synthetic %d", i)})
	}
	a.S.SetLatest("C1", page, true)
	return page
}

func timelineTSs(a *App, ch string) []string {
	w := a.S.Timeline(ch)
	if w == nil {
		return nil
	}
	out := make([]string, len(w.Msgs))
	for i := range w.Msgs {
		out[i] = w.Msgs[i].TS
	}
	return out
}

// A message_changed of a message older than the window core holds (a vote
// on a poll 80 messages back, a bot editing an old status, a root's new
// reply count after one of its replies is deleted from Threads) stays out
// of the window: taken in above its oldest message, it reached the open
// list at its next load, and load-older read from it, skipping the
// history between. Slack's invH keeps such a ts as a slice of its own,
// drawn only once a page covering it loads. The copies fetched by id
// (Activity's, Threads') take the change all the same. A window holding
// the whole history (no HasMore) takes it where it belongs.
func TestChangedOldMessageStaysOutOfWindow(t *testing.T) {
	a, _ := testApp(t)
	const ch, poll, root, reply = "C1", "1762790010.000100", "1762790020.000100", "1762790030.000100"
	page := rangeWindow(a)
	before := fmt.Sprint(timelineTSs(a, ch))
	a.S.PutFetched(ch, []slack.Message{{Type: "message", TS: poll, User: "U2", Text: "votes: 1"}}, a.S.LiveSeq()) // Activity's copy
	a.handle(rtm("message", map[string]any{"subtype": "message_changed", "hidden": true, "channel": ch, "ts": "1762795100.000100",
		"message":          map[string]any{"type": "message", "ts": poll, "user": "U2", "text": "votes: 2"},
		"previous_message": map[string]any{"type": "message", "ts": poll, "user": "U2", "text": "votes: 1"}}))
	if got := fmt.Sprint(timelineTSs(a, ch)); got != before {
		t.Fatalf("the window after an older message's message_changed: %s, want %s", got, before)
	}
	if m, ok := a.S.FindHeld(ch, poll); !ok || m.Text != "votes: 2" {
		t.Errorf("the fetched copy after the change: %q (%v)", m.Text, ok)
	}
	// a reply deleted from Threads: the message_deleted, then the root's
	// message_changed with its new reply count (pushDeleteReply's shape)
	a.S.PutFetched(ch, []slack.Message{
		{Type: "message", TS: root, ThreadTS: root, User: "U1", Text: "a synthetic root", ReplyCount: 1, LatestReply: reply},
		{Type: "message", TS: reply, ThreadTS: root, User: "USELF", Text: "a synthetic reply"},
	}, a.S.LiveSeq()) // Threads' copies
	a.handle(rtm("message", map[string]any{"subtype": "message_deleted", "hidden": true, "channel": ch, "deleted_ts": reply,
		"previous_message": map[string]any{"type": "message", "ts": reply, "thread_ts": root, "user": "USELF", "text": "a synthetic reply"}}))
	a.handle(rtm("message", map[string]any{"subtype": "message_changed", "hidden": true, "channel": ch, "ts": "1762795101.000100",
		"message": map[string]any{"type": "message", "ts": root, "user": "U1", "text": "a synthetic root"}}))
	if got := fmt.Sprint(timelineTSs(a, ch)); got != before {
		t.Fatalf("the window after an older root's message_changed: %s, want %s", got, before)
	}
	// one inside the window's range that it lacks goes in
	in := "1762795012.500100"
	a.handle(rtm("message", map[string]any{"subtype": "message_changed", "hidden": true, "channel": ch, "ts": "1762795102.000100",
		"message": map[string]any{"type": "message", "ts": in, "user": "U1", "text": "a synthetic message the window missed"}}))
	if tss := timelineTSs(a, ch); len(tss) != len(page)+1 {
		t.Errorf("a message_changed inside the window's range stayed out: %v", tss)
	}
	// with the whole history in the window, an older message has its place
	a.S.SetLatest(ch, page, false)
	a.handle(rtm("message", map[string]any{"subtype": "message_changed", "hidden": true, "channel": ch, "ts": "1762795103.000100",
		"message": map[string]any{"type": "message", "ts": poll, "user": "U2", "text": "votes: 3"}}))
	if tss := timelineTSs(a, ch); len(tss) == 0 || tss[0] != poll {
		t.Errorf("a window holding the whole history left out an older message's change: %v", tss)
	}
}

// A messages.list answer that leaves out a message it was asked for (the
// channel answered: the message is gone, Slack's isNonExistent) takes the
// store's fetched copy of it away too, in the same write: a copy from an
// earlier read drew the deleted message again once the Activity page fell
// behind the change table's floor, or went out with a thread_subscribed.
func TestHydrateDropsMissingFetched(t *testing.T) {
	a, f := testApp(t)
	const ch, gone, kept = "C1", "1762795200.000100", "1762795210.000100"
	a.S.PutFetched(ch, []slack.Message{{Type: "message", TS: gone, User: "U1", Text: "a synthetic message, deleted while the socket was down"}}, a.S.LiveSeq())
	b, _ := json.Marshal(map[string]any{"ok": true, "messages": map[string]any{ch: []any{
		map[string]any{"type": "message", "ts": kept, "user": "U1", "text": "a synthetic message still there"}}}})
	f.reply["messages.list"] = string(b)
	got, answered := a.hydrateOK(context.Background(), map[string][]string{ch: {gone, kept}})
	if !answered[ch] {
		t.Fatal("the channel didn't answer")
	}
	if _, ok := got[ch+"/"+gone]; ok {
		t.Fatal("the hydrate returned the deleted message")
	}
	if m, ok := a.S.FindHeld(ch, gone); ok {
		t.Errorf("the store still holds the deleted message: %q", m.Text)
	}
	if _, ok := a.HeldMessage(ch, gone); ok {
		t.Error("HeldMessage still has the deleted message")
	}
	if _, ok := a.S.FindHeld(ch, kept); !ok {
		t.Error("the store let the message the answer had go")
	}
}

// A pin that lands while a history read is out goes out with the read's
// revision: the pins are synced before core announces what the read
// brought, so the announced copy is pinned, as the store's is after.
func TestReadRevisionKeepsPinDuringRead(t *testing.T) {
	a, f := testApp(t)
	const ch, ts = "C1", "1762795300.000100"
	a.S.SetLatest(ch, []slack.Message{{Type: "message", TS: ts, User: "U1", Text: "votes: 1"}}, false)
	f.reply["conversations.history"] = pageJSON(liveVote(ts, 2))
	f.hooks["conversations.history"] = func(url.Values) {
		a.handle(rtm("pin_added", map[string]any{"user": "U2", "channel_id": ch, "event_ts": "1762795301.000100",
			"item": map[string]any{"type": "message", "channel": ch, "created_by": "U2", "created": 1762795301,
				"message": map[string]any{"ts": ts, "user": "U1", "text": "votes: 1"}}}))
	}
	if _, err := a.Refresh(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	c, ok := a.MessageChange(ch, ts)
	if !ok || c.Msg == nil || c.Msg.Text != "votes: 2" {
		t.Fatalf("the read's revision wasn't announced: %+v (%v)", c, ok)
	}
	if !c.Msg.Pinned {
		t.Error("the announced revision isn't pinned; the pin landed while the read was out")
	}
}

// A reaction that lands while the newest page is out stays on the page's
// revision: the window keeps the page's copy (votes: 2, newer than the
// window's) with the reaction replayed on it. A live record of the
// reaction (msg-latency's NoteLive after a reaction, merged) made the
// read keep the held copy instead, the older text with it.
func TestWindowReadKeepsPageRevisionWithReaction(t *testing.T) {
	a, f := testApp(t)
	const ch, ts = "C1", "1762795400.000100"
	a.S.SetLatest(ch, []slack.Message{{Type: "message", TS: ts, User: "U1", Text: "votes: 1"}}, false)
	f.reply["conversations.history"] = pageJSON(liveVote(ts, 2))
	f.hooks["conversations.history"] = func(url.Values) {
		a.handle(rtm("reaction_added", map[string]any{"user": "U2", "reaction": "tada", "item": map[string]any{"type": "message", "channel": ch, "ts": ts}}))
	}
	if _, err := a.Refresh(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	w := a.S.Timeline(ch)
	if w == nil || len(w.Msgs) != 1 {
		t.Fatalf("the window: %+v", w)
	}
	if m := w.Msgs[0]; m.Text != "votes: 2" || len(m.Reactions) != 1 || m.Reactions[0].Name != "tada" {
		t.Errorf("the window after the read: %q %+v, want votes: 2 with the tada", m.Text, m.Reactions)
	}
}

// Without the inbox, Slack's badge_counts_updated marks the All list's
// unread rows read when every count and alert it carries is 0 (VxbD
// handleBadgeCountsUpdatedRTMEvent's other branch): the event says so,
// and only then.
func TestClassicBadgesZero(t *testing.T) {
	a, _ := testApp(t)
	a.SetExperimentGroup("activity_inbox", "off")
	evs, stop := a.Subscribe()
	defer stop()
	send := func(counts, alerts map[string]int) {
		raw, _ := json.Marshal(map[string]any{"type": "badge_counts_updated", "counts": counts, "alerts": alerts})
		a.handle(slack.Event{Type: "badge_counts_updated", Raw: raw})
	}
	zero := func() (bool, bool) {
		for {
			select {
			case ev := <-evs:
				if ev.Type == "activity_badges" {
					return ev.Name == ActivityBadgesZero, true
				}
			case <-time.After(300 * time.Millisecond):
				return false, false
			}
		}
	}
	send(map[string]int{"channels": 0, "dms": 0}, map[string]int{"external_channel_invite": 0})
	if z, ok := zero(); !ok || !z {
		t.Errorf("every count and alert at 0: zero %v (an event: %v), want the zero", z, ok)
	}
	send(map[string]int{"channels": 2, "dms": 0}, map[string]int{"external_channel_invite": 0})
	if z, _ := zero(); z {
		t.Error("a count above 0 marked the rows read")
	}
	send(nil, nil)
	if z, _ := zero(); z {
		t.Error("an event with no counts nor alerts marked the rows read (Slack's needs at least one)")
	}
}

// A message RefetchMessages can't get (its every fetch fails: a server
// error, an API error, the client online throughout) is never "gone":
// a failed fetch says nothing about it, and a gone message's Activity row
// hides, its saved item reads deleted (and "Remove deleted messages"
// unsaves it) and its thread reply drops. Core gives up locally
// (MessageGaveUp: its row stops loading), with its tries counted afresh,
// and asks again when the client comes back online; the answer brings
// the message back.
func TestRefetchGivesUpLocally(t *testing.T) {
	for _, c := range []struct {
		name  string
		fault fakeslack.Fault
	}{{"5xx", fakeslack.Fault{Status: 500}}, {"internal_error", fakeslack.Fault{Error: "internal_error"}}} {
		t.Run(c.name, func(t *testing.T) {
			fs, err := fakeslack.Start(fakeslack.Small)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = fs.Close() })
			const ch, ts = "C0FAKE00000", "1700000000.000100"
			fs.SetHook(func(method string, _ url.Values) (any, bool) {
				if method != "messages.list" {
					return nil, false
				}
				return map[string]any{"ok": true, "messages": map[string][]slack.Message{ch: {{Type: "message", TS: ts, User: "U0FAKE00001", Text: "a synthetic message"}}}}, true
			})
			fs.SetFault("messages.list", c.fault)
			a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
			a.SetRefetchBackoff(func(int) time.Duration { return 5 * time.Millisecond }) // this App's only
			t.Cleanup(a.Shutdown)
			a.setClientOnline(true)
			evs, stop := a.Subscribe()
			defer stop()
			a.RefetchMessages(ch, []string{ts})
			wait := time.After(10 * time.Second)
			for !a.MessageGaveUp(ch, ts) {
				select {
				case ev := <-evs:
					if ev.Type == "gone" && ev.Channel == ch && ev.TS == ts {
						t.Fatal("a message whose fetches failed is gone")
					}
				case <-time.After(5 * time.Millisecond):
				case <-wait:
					t.Fatal("core never gave up on a message whose every fetch failed: its row loads for ever")
				}
			}
			if ch, ok := a.MessageChange(ch, ts); ok {
				t.Errorf("a given-up message has a change %+v", ch)
			}
			a.msgLog.mu.Lock()
			r := a.msgLog.refetching[MsgKey{ch, ts}]
			a.msgLog.mu.Unlock()
			if r.fails != 0 || r.out {
				t.Errorf("after the give-up the message has %d fails (out %v), want its tries afresh", r.fails, r.out)
			}
			// back online, with the fetch working again: asked for at once
			fs.SetFault("messages.list", fakeslack.Fault{})
			a.setClientOnline(false)
			a.setClientOnline(true)
			wait = time.After(10 * time.Second)
			for {
				if _, ok := a.HeldMessage(ch, ts); ok && !a.MessageGaveUp(ch, ts) {
					break
				}
				select {
				case ev := <-evs:
					if ev.Type == "gone" && ev.Channel == ch && ev.TS == ts {
						t.Fatal("a message whose fetches failed is gone")
					}
				case <-time.After(5 * time.Millisecond):
				case <-wait:
					t.Fatal("back online, core didn't ask for the message it gave up on")
				}
			}
		})
	}
}

// A messages.list answer without a message, for a channel that answered,
// is what makes it gone (Slack's isNonExistent), unless the store got the
// message meanwhile.
func TestRefetchGoneOnlyFromAnAnswer(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	const ch, ts = "C0FAKE00000", "1700000000.000100"
	fs.SetHook(func(method string, _ url.Values) (any, bool) {
		if method != "messages.list" {
			return nil, false
		}
		return map[string]any{"ok": true, "messages": map[string][]slack.Message{ch: {}}}, true
	})
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	evs, stop := a.Subscribe()
	defer stop()
	a.RefetchMessages(ch, []string{ts})
	wait := time.After(10 * time.Second)
	for {
		select {
		case ev := <-evs:
			if ev.Type == "gone" && ev.Channel == ch && ev.TS == ts {
				if c, ok := a.MessageChange(ch, ts); !ok || !c.Deleted {
					t.Errorf("the gone message's change %+v %v, want Deleted", c, ok)
				}
				if a.MessageGaveUp(ch, ts) {
					t.Error("an answered message reads given up")
				}
				return
			}
		case <-wait:
			t.Fatal("a channel answered without the message, and it isn't gone")
		}
	}
}

// A failed messages.list group (one channel the viewer can't read, one
// that times out or errors) is asked again channel by channel, at once:
// the other channels' messages come, and the failing channel isn't
// answered (its messages aren't read as deleted: a refusal says nothing
// about them), its error returned.
func TestMessagesListSplitsAFailedGroup(t *testing.T) {
	for _, fail := range []map[string]any{
		{"ok": false, "error": "channel_not_found"},
		{"ok": false, "error": "internal_error"},
		nil, // a 5xx
	} {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fs.Close() })
		const bad = "C0REFUSED1"
		var mu sync.Mutex
		var single []string // the one-channel calls, as they came
		fs.SetHook(func(method string, f url.Values) (any, bool) {
			if method != "messages.list" {
				return nil, false
			}
			var want []struct {
				Channel    string   `json:"channel"`
				Timestamps []string `json:"timestamps"`
			}
			_ = json.Unmarshal([]byte(f.Get("message_ids")), &want)
			if len(want) == 1 {
				mu.Lock()
				single = append(single, want[0].Channel)
				mu.Unlock()
			}
			out := map[string][]slack.Message{}
			for _, w := range want {
				if w.Channel == bad {
					if fail == nil {
						return fakeslack.Reply{Status: 500}, true
					}
					return fail, true
				}
				for _, ts := range w.Timestamps {
					out[w.Channel] = append(out[w.Channel], slack.Message{Type: "message", TS: ts, User: "U0FAKE00001", Text: "a synthetic message"})
				}
			}
			return map[string]any{"ok": true, "messages": out}, true
		})
		c := slack.New(fs.Creds())
		got, answered, err := c.MessagesList(context.Background(), map[string][]string{
			"C0GOOD0001": {"1700000000.000100"}, bad: {"1700000000.000200"}, "C0GOOD0002": {"1700000000.000300"}})
		if err == nil {
			t.Errorf("%v: no error for the failing channel", fail)
		}
		for _, ch := range []string{"C0GOOD0001", "C0GOOD0002"} {
			if !answered[ch] {
				t.Errorf("%v: %s not answered", fail, ch)
			}
		}
		if answered[bad] {
			t.Errorf("%v: the failing channel is answered: its messages would read as deleted", fail)
		}
		if len(got["C0GOOD0001"]) != 1 || len(got["C0GOOD0002"]) != 1 || len(got[bad]) != 0 {
			t.Errorf("%v: messages %v", fail, got)
		}
		mu.Lock()
		if len(single) != 3 {
			t.Errorf("%v: one-channel calls %v, want each of the group's 3", fail, single)
		}
		mu.Unlock()
	}
}

// shChannel is the i-th made-up channel; the ids sort in i order, so
// messages.list's groups of 10 are channels 0-9, 10-19 and 20-22.
func shChannel(i int) string { return fmt.Sprintf("C0SH%05d", i) }

// A Saved page over 23 channels whose messages.list fails for one channel
// (too_many_channels, which fails its group, asked again channel by
// channel) or for all of them: an item is Gone (deleted) only when its
// channel's own call answered without it. Before the split, one failed
// call left every item without its message, and then a missing message
// couldn't be told from a deleted one.
func TestSavedGoneOnlyWhereItsGroupAnswered(t *testing.T) {
	const here, gone = "1762800100.000100", "1762800900.000100"
	for _, c := range []struct {
		name string
		fail func(ch string) bool
	}{
		{"one channel fails", func(ch string) bool { return ch == shChannel(12) }},
		{"every group fails", func(string) bool { return true }},
	} {
		t.Run(c.name, func(t *testing.T) {
			fs, err := fakeslack.Start(fakeslack.Small)
			if err != nil {
				t.Fatal(err)
			}
			defer fs.Close()
			var items []map[string]any
			for i := range 23 {
				items = append(items, map[string]any{"item_id": shChannel(i), "item_type": "message", "ts": here})
				items = append(items, map[string]any{"item_id": shChannel(i), "item_type": "message", "ts": gone})
			}
			fs.SetHook(func(method string, form url.Values) (any, bool) {
				switch method {
				case "saved.list":
					return map[string]any{"ok": true, "saved_items": items}, true
				case "messages.list":
					var want []struct {
						Channel    string   `json:"channel"`
						Timestamps []string `json:"timestamps"`
					}
					_ = json.Unmarshal([]byte(form.Get("message_ids")), &want)
					if len(want) > 10 {
						return map[string]any{"ok": false, "error": "too_many_channels"}, true
					}
					out := map[string][]map[string]any{}
					for _, w := range want {
						if c.fail(w.Channel) {
							return map[string]any{"ok": false, "error": "too_many_channels"}, true
						}
						out[w.Channel] = []map[string]any{{"type": "message", "ts": here, "user": "U0FAKE00001", "text": "synthetic"}}
					}
					return map[string]any{"ok": true, "messages": out}, true
				}
				return nil, false
			})
			a := New(slack.New(fs.Creds()), store.New(""))
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			p, err := a.Saved(ctx, SavedFilterSaved, "")
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Items) != 46 {
				t.Fatalf("%d items, want 46", len(p.Items))
			}
			for _, it := range p.Items {
				answered := !c.fail(it.Channel)
				switch {
				case it.TS == here && (it.Msg != nil) != answered:
					t.Errorf("%s/%s (answered %v): Msg %v", it.Channel, it.TS, answered, it.Msg != nil)
				case it.TS == gone && it.Gone != answered:
					t.Errorf("%s/%s (answered %v): Gone %v", it.Channel, it.TS, answered, it.Gone)
				case it.TS == here && it.Gone:
					t.Errorf("%s/%s has its message but is Gone", it.Channel, it.TS)
				}
			}
		})
	}
}

// The messages the views fetch again by id go out together: three
// channels asked for one after another within a moment share one
// messages.list (its message_ids takes every channel, which the client
// splits ten a call, two at a time: Slack's UnknownFetchManager), and a
// message asked for while its fetch is out isn't asked for again.
func TestRefetchBatch(t *testing.T) {
	a, f := testApp(t)
	want := map[string]string{"C1": "1762791700.000100", "C2": "1762791710.000100", "C3": "1762791720.000100"}
	answer := map[string]any{}
	for ch, ts := range want {
		answer[ch] = []any{map[string]any{"type": "message", "ts": ts, "user": "U1", "text": "a synthetic message in " + ch}}
	}
	b, _ := json.Marshal(map[string]any{"ok": true, "messages": answer})
	f.reply["messages.list"] = string(b)
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free) // before the fake server closes: a failed wait never leaves its handlers blocked
	f.hooks["messages.list"] = func(url.Values) { <-release }
	for _, ch := range []string{"C1", "C2", "C3"} {
		a.RefetchMessages(ch, []string{want[ch]})
	}
	waitFor(t, "the fetch out", 5*time.Second, func() bool { return f.count("messages.list") >= 1 })
	// any other request for them would be out by now; C1's, out, isn't
	// asked for again
	time.Sleep(300 * time.Millisecond)
	a.RefetchMessages("C1", []string{want["C1"]})
	free()
	for ch, ts := range want {
		waitFor(t, "the message announced in "+ch, 5*time.Second, func() bool { c, ok := a.MessageChange(ch, ts); return ok && c.Msg != nil })
	}
	time.Sleep(300 * time.Millisecond)
	if n := f.count("messages.list"); n != 1 {
		t.Errorf("%d messages.list calls, want one for the three channels' messages", n)
	}
	ids := f.last("messages.list").Get("message_ids")
	for ch := range want {
		if !strings.Contains(ids, ch) {
			t.Errorf("messages.list's message_ids %s lack %s", ids, ch)
		}
	}
}

// A failed fetch by id is asked for again by core once its backoff is
// over, with no view asking: a page with nothing changing draws no frame
// to ask from, and the row would shimmer until something else drew one.
func TestRefetchRetriesByItself(t *testing.T) {
	a, f := testApp(t)
	const ch, ts = "C1", "1762791750.000100"
	f.reply["messages.list"] = `{"ok":false,"error":"fatal_error"}` // not one the client retries
	ok, _ := json.Marshal(map[string]any{"ok": true, "messages": map[string]any{ch: []any{
		map[string]any{"type": "message", "ts": ts, "user": "U1", "text": "a synthetic message fetched again"}}}})
	f.hooks["messages.list"] = func(url.Values) {
		f.mu.Lock()
		f.reply["messages.list"] = string(ok) // the next one answers
		f.mu.Unlock()
	}
	a.RefetchMessages(ch, []string{ts})
	waitFor(t, "the message after core's own retry", 8*time.Second, func() bool {
		c, ok := a.MessageChange(ch, ts)
		return ok && c.Msg != nil
	})
	if n := f.count("messages.list"); n != 2 {
		t.Errorf("%d messages.list calls, want the failed one and core's retry", n)
	}
}

// A message Slack answers without (deleted since: Slack's isNonExistent)
// is gone for the views: the change table says so, and nothing removes
// the Activity entries about it (the row draws no body).
func TestRefetchGone(t *testing.T) {
	a, f := testApp(t)
	const ch, ts = "C1", "1762791800.000100"
	f.reply["messages.list"] = `{"ok":true,"messages":{}}`
	evs, stop := a.Subscribe()
	defer stop()
	a.RefetchMessages(ch, []string{ts})
	next(t, evs, "gone")
	c, ok := a.MessageChange(ch, ts)
	if !ok || !c.Deleted || c.RemoveSeq != 0 {
		t.Fatalf("after Slack answered without the message: %+v (%v); want it gone, no entry removed", c, ok)
	}
}

// A failed fetch backs off: the message isn't asked for again for a
// while, longer than the client's own refusal of an identical failed
// request (slack/guard.go, a second after the first failure).
func TestRefetchBackoff(t *testing.T) {
	a, f := testApp(t)
	const ch, ts = "C1", "1762791900.000100"
	f.reply["messages.list"] = `{"ok":false,"error":"internal_error"}`
	a.RefetchMessages(ch, []string{ts})
	waitFor(t, "the first fetch", 5*time.Second, func() bool { return f.count("messages.list") == 1 })
	time.Sleep(1300 * time.Millisecond)
	a.RefetchMessages(ch, []string{ts})
	time.Sleep(200 * time.Millisecond)
	if n := f.count("messages.list"); n != 1 {
		t.Fatalf("%d messages.list calls 1.3 s after a failure, want no second yet", n)
	}
	time.Sleep(time.Second)
	a.RefetchMessages(ch, []string{ts})
	waitFor(t, "the fetch after the backoff", 5*time.Second, func() bool { return f.count("messages.list") == 2 })
}
