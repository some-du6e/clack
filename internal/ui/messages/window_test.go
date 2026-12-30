package messages

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// A jump's window lays out without ScrollToEnd (its end isn't the newest
// messages', so it keeps to none), and layout.Position{} is its top.
// Round 4 left the writers that meant the end with it, and each sent the
// list to the window's oldest rows: the day pill's "Most recent"
// (jumpToTime's zero time), ↓ onto the window's last message (scrollTo's
// newest case, also an edit of it and a date landing on it) and
// FocusNewest; a date past the window's end found nothing in it and was
// dropped. Slack's jumpToDate(null) and scrollToMostRecentMessage go from
// a window to the newest messages (jumpToTimestamp({ts: ""}) without
// reachedEnd, AEjl 1451-1461 and 1860-1883), a date is jumpToTimestamp at
// the date (the slice holding it), and scrollToKey of the last row goes to
// its offset. Synthetic history on the fake.

// winEndChan is winEnv's channel.
const winEndChan = "C0WINEND01"

// winEnv is a channel of 240 messages 90 s apart (histDay), its list in the
// window around the 41st (the newest page holds the last 50).
type winEnv struct {
	h   *ctxHost
	v   *ChannelView
	rt  *routed
	tss []string // oldest first
}

func newWinEnv(t *testing.T) *winEnv {
	t.Helper()
	e := newHistEnv(t)
	e.v.Highlight(e.tss[40])
	e.await(t, "the window around message 40", func() bool {
		return e.v.InWindow() && e.drawn(e.tss[40]) && e.v.s.pendingJump == ""
	})
	return e
}

// newHistEnv is winEnv's channel, its list at its newest messages.
func newHistEnv(t *testing.T) *winEnv {
	t.Helper()
	app, fs, _ := shotsApp(t)
	ch := winEndChan
	app.S.PutConv(slack.Conversation{ID: ch, Name: "archive-walk", IsChannel: true, IsMember: true, NumMembers: 12})
	e := &winEnv{h: &ctxHost{coreHost: coreHost{app: app, th: theme.New(false)}}}
	base := histDay()
	for i := 0; i < 240; i++ {
		ts := fmt.Sprintf("%d.000100", base+int64(i)*90)
		fs.PostQuietAt(ch, "UBEN00001", fmt.Sprintf("message %d", i), ts)
		e.tss = append(e.tss, ts)
	}
	e.v = NewChannelView(e.h, ch)
	e.rt = newRouted(e.v, 900, 700)
	e.await(t, "the newest messages", func() bool { return e.drawn(e.newest()) && e.v.AtBottom() })
	return e
}

// histDay is where the 6 h of the windows' synthetic history (240
// messages 90 s apart) start: noon yesterday, local time, as the list's
// day dividers are, so they keep to a day of their own. Started 7 h ago,
// they took in midnight whenever the tests ran between 01:00 and 07:00,
// and its divider sat wherever the clock had it: at 01:31:50 UTC on
// train-238's linux-test (45304682517) it took the list's top, above
// message 219, and TestPageKeyTakesTheDOMNames found no message row
// there to measure.
func histDay() int64 {
	y, m, d := time.Now().Date()
	return time.Date(y, m, d-1, 12, 0, 0, 0, time.Local).Unix() // yesterday by the calendar, not today's clock a day back
}

func (e *winEnv) newest() string { return e.tss[len(e.tss)-1] }

// drawn reports whether the last layout drew message ts in view.
func (e *winEnv) drawn(ts string) bool {
	for _, r := range e.v.s.laid {
		if r.key == ts && r.y+r.h > 0 && r.y < e.v.s.size.Y {
			return true
		}
	}
	return false
}

// index is message ts's place in the history (-1: not a message).
func (e *winEnv) index(ts string) int {
	for i, x := range e.tss {
		if x == ts {
			return i
		}
	}
	return -1
}

// state is what the last layout drew: the window or not, and the messages
// in view.
func (e *winEnv) state() string {
	first, last := -1, -1
	for _, r := range e.v.s.laid {
		if i := e.index(r.key); i >= 0 && r.y+r.h > 0 && r.y < e.v.s.size.Y {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	return fmt.Sprintf("in a window %v, messages %d to %d in view, keyboard on message %d",
		e.v.InWindow(), first, last, e.index(e.v.KeyboardSelected()))
}

// await lays the list out until cond holds, for up to 10 s.
func (e *winEnv) await(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for dl := time.Now().Add(10 * time.Second); time.Now().Before(dl); time.Sleep(15 * time.Millisecond) {
		e.rt.frame()
		if cond() {
			return
		}
	}
	t.Fatalf("%s: %s", what, e.state())
}

// TestWindowMostRecentLeavesWindow: the day pill's "Most recent" in a
// window shows the newest messages, at the list's end.
func TestWindowMostRecentLeavesWindow(t *testing.T) {
	e := newWinEnv(t)
	e.v.s.jumpToTime(e.h, time.Time{}) // the menu item's Do
	e.await(t, `"Most recent" from the window`, func() bool { return !e.v.InWindow() && e.drawn(e.newest()) })
}

// TestWindowDownArrowOntoLastMessage: ↓ from the keyboard's message onto
// the window's last shows that message, in the window.
func TestWindowDownArrowOntoLastMessage(t *testing.T) {
	e := newWinEnv(t)
	m := e.v.s.snap.msgs
	last := m[len(m)-1].m.TS
	prev := e.tss[e.index(last)-1]
	e.v.FocusMessage(prev, func() {})
	e.await(t, "the keyboard on the message before the window's last", func() bool { return e.v.KeyboardSelected() == prev })
	for k := 0; k < 3; k++ { // the focus frame holds that frame's events
		e.rt.frame()
	}
	e.rt.r.Queue(key.Event{Name: key.NameDownArrow, State: key.Press}, key.Event{Name: key.NameDownArrow, State: key.Release})
	e.await(t, "↓ onto the window's last message", func() bool { return e.v.KeyboardSelected() == last && e.drawn(last) })
	if !e.v.InWindow() {
		t.Errorf("↓ onto the window's last message left the window: %s", e.state())
	}
}

// TestWindowFocusNewestLeavesWindow: FocusNewest (↑ in the empty composer
// with "Move focus to the message list") in a window selects the newest
// message, drawn, as scrollToMostRecentMessage(true) does.
func TestWindowFocusNewestLeavesWindow(t *testing.T) {
	e := newWinEnv(t)
	e.v.FocusNewest(func() {})
	e.await(t, "FocusNewest from the window", func() bool {
		return !e.v.InWindow() && e.v.KeyboardSelected() == e.newest() && e.drawn(e.newest())
	})
}

// TestWindowDateJumpPastItsEnd: a date past the window's end that the
// newest messages don't hold shows the window around it, from its first
// message at or after the date; one they hold shows them there.
func TestWindowDateJumpPastItsEnd(t *testing.T) {
	e := newWinEnv(t)
	mid := e.tss[120]
	e.v.s.jumpToTime(e.h, tsTime(mid))
	e.await(t, "a date between the window and the newest messages", func() bool { return e.v.InWindow() && e.drawn(mid) })
	recent := e.tss[215]
	e.v.s.jumpToTime(e.h, tsTime(recent))
	e.await(t, "a date the newest messages hold", func() bool { return !e.v.InWindow() && e.drawn(recent) })
}

// The list cache (stateIn) keeps 2*maxModels lists. Past that it let one
// go in map order and dropped that list's window from the hub. The ui
// root keeps its views (the conversation LRU), so the list it let go could
// be the one on screen, still drawing its window: then no reaction, edit,
// reply count or delete reached the window's rows, and core could let its
// copy of the window go. Slack's channelHistory slices stay while a pane
// shows one (client-boot 1qrw truncates per channel). Synthetic history
// on the fake.

// TestListCacheKeepsShownWindow: the cache lets the least recently drawn
// list go, never the one on screen, and only that list's window leaves
// the hub. 1200 new lists: map order picked the shown one sooner or later.
func TestListCacheKeepsShownWindow(t *testing.T) {
	app, _, _ := shotsApp(t)
	h := coreHost{app: app, th: theme.New(false)}
	saved, prevC, prevT := listCache, lastChannel, lastThread
	listCache = map[string]*listState{}
	t.Cleanup(func() { listCache, lastChannel, lastThread = saved, prevC, prevT })
	shown := stateIn(h, "C0SHOWN01", "", "")
	w := shown.hb.newWindow(shown.ch) // a jump's window; its load isn't needed here
	shown.win, shown.m = w, w
	lastChannel, lastThread = shown, nil
	for i := 0; i < 1200; i++ {
		stateIn(h, fmt.Sprintf("C0OTHER%04d", i), "", "")
	}
	if listCache["C0SHOWN01"] != shown {
		t.Error("the list cache let the list on screen go")
	}
	shown.hb.mu.Lock()
	held := shown.hb.wins[w]
	shown.hb.mu.Unlock()
	if !held {
		t.Error("the window of the list on screen left the hub: no live change reaches its rows")
	}
	if n := len(listCache); n > 2*maxModels+1 {
		t.Errorf("the list cache holds %d lists", n)
	}
}

// TestDrawnWindowTakenBack: a list whose window left the hub while a view
// still drew it (the cache's eviction) takes the window back when drawn:
// a reaction someone adds over the socket reaches the window's message.
func TestDrawnWindowTakenBack(t *testing.T) {
	e := newWinEnv(t)
	s := e.v.s
	s.hb.dropWindow(s.win) // what the cache's eviction did to the list
	e.rt.frame()           // its view draws it again
	target := e.tss[40]
	injectEvent(e.h.app, winEndChan, "reaction_added", "", map[string]any{"user": "UBEN00001", "reaction": "eyes",
		"item": map[string]any{"type": "message", "channel": winEndChan, "ts": target}})
	e.await(t, "someone's reaction on the window's message", func() bool {
		r := s.rows[target]
		return r != nil && len(r.m.Reactions) == 1
	})
	if !e.v.InWindow() {
		t.Errorf("the list left the window: %s", e.state())
	}
}

// TestHandOverWaitsForReadAfterJoin: a window that met the newest
// messages goes over to the conversation's model only once a read of it
// begun after the join has landed (Slack's union is in the very state the
// pane reads): not on a read already out when the window joined (it began
// before the join, so it lacks the window), and not on a failed read (it
// holds nothing). The list kept the window meanwhile. Clack took the
// first read to land, or the model's error, and could swap a loaded
// window for an error or the newest page. The reads here are played by
// the test (no request goes out: the hub's loads are off).
func TestHandOverWaitsForReadAfterJoin(t *testing.T) {
	hb := &hub{}
	hb.authFailed.Store(true) // ensureLoaded starts nothing: the test plays the reads
	chm := &model{ch: "C1", loaded: true, loading: true, readGen: 3, readOK: 2, fetched: time.Now()}
	win := &model{ch: "C1", win: true, merged: true, loaded: true}
	s := &listState{hb: hb, ch: "C1", chm: chm, m: win, win: win}
	step := func(what string, f func()) {
		chm.mu.Lock()
		f()
		chm.mu.Unlock()
		if s.handOver() || s.win == nil {
			t.Fatalf("%s: the window went over to the conversation's model", what)
		}
	}
	step("a read out when the window joined", func() {})
	step("that read landed", func() { chm.loading, chm.readOK = false, 3 })
	step("the read after the join is out", func() { chm.readGen, chm.loading = 4, true })
	step("it failed", func() { chm.loading, chm.err = false, errors.New("synthetic failure") })
	chm.mu.Lock()
	chm.readGen, chm.readOK, chm.err = 5, 5, nil // a later read landed
	chm.mu.Unlock()
	if !s.handOver() || s.win != nil || s.m != chm {
		t.Fatalf("a read begun after the join landed: the list still shows the window")
	}
}

// TestInjectedMessagesStayInTheirSlice: a plugin's injected messages
// (injectMessages; Message Logger puts its kept deletions back that way)
// go into a jump's window only where the window's slice covers them, as
// withTimestamps adds an injected ts only to a channelHistory slice whose
// start and end cover it (05_slack.js). A deletion kept from the newest
// range came under the window's last row and counted as the window's end:
// a jump from the window to a message between the two counted as covered
// and landed on the kept message. Synthetic history on the fake; the
// injected message is the list's own (no plugin runtime).
func TestInjectedMessagesStayInTheirSlice(t *testing.T) {
	e := newWinEnv(t)
	s := e.v.s
	kept := core.Message{TS: strings.TrimSuffix(e.tss[220], "100") + "500", Channel: winEndChan, User: "UBEN00001",
		Text: "a deleted message a logger kept"}
	s.inj.msgs = []core.Message{kept}
	s.snap.rev = 0 // the next sync merges what it covers
	e.rt.frame()
	w := s.win
	w.mu.Lock()
	first, last := w.msgs[0].m.TS, w.msgs[len(w.msgs)-1].m.TS
	w.mu.Unlock()
	for i := range s.snap.msgs {
		if s.snap.msgs[i].m.TS == kept.TS {
			t.Errorf("the window, messages %d to %d, merged an injected message from the newest range (after message 220)",
				e.index(first), e.index(last))
		}
	}
	target := e.tss[120] // past the window's end, before the kept message
	e.v.Highlight(target)
	e.await(t, "the jump past the window's end", func() bool { return e.drawn(target) && s.pendingJump == "" })
}

// A jump window's page (requestOlder, requestNewer) answers with core's
// whole window as it was when the page landed in core (WindowOlder,
// WindowNewer), and the landing put it over the window's model. What the
// hub took from the socket after that and before the landing went: a
// deleted message came back, an edit or a reaction was undone, and a
// rename's conversion of the window's messages (reconvertIn) was written
// over and never made again, since a newer page didn't count as a load
// out. The page now keeps them, as the window's first load does
// (takeLive, keepLive; the rename recorded and made again by afterLoad).
// Each change lands as the page's answer is in (loadLanded). Synthetic
// history on the fake.

// TestWindowPageKeepsLiveChanges: a message deleted while the window's
// newer page is out stays out of the window.
func TestWindowPageKeepsLiveChanges(t *testing.T) {
	e := newWinEnv(t)
	s := e.v.s
	w, hb := s.win, s.hb
	w.mu.Lock()
	gone := w.msgs[len(w.msgs)-2].m.TS // in the window, and in core's window the page answers with
	w.mu.Unlock()
	var once sync.Once
	hook := func(lm *model) {
		lm.mu.Lock()
		newer := lm.newer
		lm.mu.Unlock()
		if lm == w && newer {
			once.Do(func() { hb.apply(core.Event{Type: "delete", Channel: winEndChan, TS: gone}) })
		}
	}
	loadLanded.Store(&hook)
	t.Cleanup(func() { loadLanded.Store(nil) })
	w.mu.Lock()
	last := w.msgs[len(w.msgs)-1].m.TS
	w.mu.Unlock()
	if !hb.loadWindowPage(w, false) {
		t.Fatal("the window's newer page wasn't asked for")
	}
	until(t, 10*time.Second, "the newer page", func() {}, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return !w.newer && len(w.msgs) > 0 && tsLess(last, w.msgs[len(w.msgs)-1].m.TS)
	})
	w.mu.Lock()
	back := w.find(gone) >= 0
	w.mu.Unlock()
	if back {
		t.Errorf("the window's newer page put back message %d, deleted while the page was out", e.index(gone))
	}
}

// TestRenameDuringWindowPage: a rename that lands while the window's newer
// page is out shows in the window's rows once the page is in (a file's
// owner, Cara, renamed kit.l).
func TestRenameDuringWindowPage(t *testing.T) {
	app, fs, _ := shotsApp(t)
	app.S.PutConv(slack.Conversation{ID: refsChan, Name: "launch", IsChannel: true, IsMember: true, NumMembers: 12})
	for i := 0; i < 60; i++ {
		fs.PostQuiet(refsChan, "UBEN00001", fmt.Sprintf("older %d", i))
	}
	file := slack.File{ID: "F0WINPAGE1", Name: "plan.pdf", Title: "Launch plan", Mimetype: "application/pdf", Filetype: "pdf", PrettyType: "PDF",
		Mode: "hosted", User: "UCARA0001", Size: 2048, URLPrivate: "https://files.invalid/plan.pdf", Permalink: "https://files.invalid/p/plan"}
	fileTS := fs.PostFilesQuiet(refsChan, "UANA00001", "Here's the plan", []slack.File{file})
	for i := 0; i < 120; i++ {
		fs.PostQuiet(refsChan, "UBEN00001", fmt.Sprintf("newer %d", i))
	}
	hb := hubFor(coreHost{app: app, th: theme.New(false)})
	w := hb.newWindow(refsChan)
	t.Cleanup(func() { hb.dropWindow(w) })
	hb.loadWindow(w, fileTS)
	until(t, 10*time.Second, "the window around the file's message", func() {}, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.loaded && w.around == "" && w.newestMissing && w.find(fileTS) >= 0
	})
	owners := func() []string {
		w.mu.Lock()
		defer w.mu.Unlock()
		if i := w.find(fileTS); i >= 0 {
			return refsOwners(&w.msgs[i].m)
		}
		return nil
	}
	var once sync.Once
	hook := func(lm *model) {
		lm.mu.Lock()
		newer := lm.newer
		lm.mu.Unlock()
		if lm != w || !newer {
			return
		}
		once.Do(func() {
			refsUserChange(app, "kit.l") // as the page's answer is in, before it's in the model
			for dl := time.Now().Add(5 * time.Second); time.Now().Before(dl); time.Sleep(5 * time.Millisecond) {
				if got := owners(); len(got) == 1 && got[0] == "kit.l" {
					return // the window converted it again before the landing
				}
			}
			t.Error("the rename never reached the window's message")
		})
	}
	loadLanded.Store(&hook)
	t.Cleanup(func() { loadLanded.Store(nil) })
	if !hb.loadWindowPage(w, false) {
		t.Fatal("the window's newer page wasn't asked for")
	}
	until(t, 10*time.Second, "the file's owner renamed in the window after its newer page", func() {}, func() bool {
		w.mu.Lock()
		out := w.newer
		w.mu.Unlock()
		got := owners()
		return !out && len(got) == 1 && got[0] == "kit.l"
	})
}

// TestLiveReadsWindow: Live (Activity's rows draw the copy a list draws in
// the same frame) finds a message only a jump's window holds, at the
// window model's revision. It read the conversation's and the threads'
// models only, so Activity drew a copy of its own.
func TestLiveReadsWindow(t *testing.T) {
	e := newWinEnv(t)
	ts := e.tss[40]
	m, rev, ok := Live(e.h.app, winEndChan, ts, "", e.rt.now.Add(-time.Hour), 0)
	if !ok || m.TS != ts {
		t.Fatalf("Live didn't find message 40, which the window draws (found %v)", ok)
	}
	if w := e.v.s.win; rev>>32 != uint64(w.id) {
		t.Errorf("Live's copy of message 40 is model %d's, not the window's (%d)", rev>>32, w.id)
	}
}

// TestWindowRowsDrawPluginViews: a jump window's rows draw the view a
// plugin patching the messages slice makes of them, as the newest rows
// do: Slack's messages store holds every channelHistory slice's messages.
// The plugin mirror held the timeline and the threads only, so a window's
// rows drew their source: here a word the plugin masks showed in clear.
// Synthetic history on the fake; the plugin masks "job".
func TestWindowRowsDrawPluginViews(t *testing.T) {
	app, fs, _ := shotsApp(t)
	const ch = "C0WINPLUG1"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "careers", IsChannel: true, IsMember: true, NumMembers: 12})
	base := histDay()
	var tss []string
	for i := 0; i < 240; i++ {
		ts := fmt.Sprintf("%d.000100", base+int64(i)*90)
		fs.PostQuietAt(ch, "UBEN00001", fmt.Sprintf("the job, message %d", i), ts)
		tss = append(tss, ts)
	}
	patchedEnv(t, app, maskJS(ch, false))
	until(t, 5*time.Second, "the messages slice patched", func() {}, func() bool { return tautOf().SlicePatched("messages") })
	h := &ctxHost{coreHost: coreHost{app: app, th: theme.New(false)}}
	v := NewChannelView(h, ch)
	rt := newRouted(v, 900, 700)
	masked := func(ts string) bool { return strings.Contains(v.RowText(ts), "***") }
	until(t, 15*time.Second, "the newest message masked", rt.frame, func() bool { return masked(tss[239]) })
	v.Highlight(tss[40])
	until(t, 15*time.Second, "the window's message 40 masked", rt.frame, func() bool { return v.InWindow() && masked(tss[40]) })
}

// TestWindowSwitchCountsFromItsModel: a list switches models when a jump
// shows the window around a message (openWindow) and when it goes back to
// the conversation's newest messages (the hand-over, leaveWindow), as it
// does when the hub made a new model for the conversation (adopt), and
// revisions and evictions count per model. The window switches kept the
// counts of the model before. A list that had let its rows go for one of
// core's evictions (releaseEvicted) read the window, never evicted, as
// evicted, and the first sweep that found it off screen (another
// conversation shown) let the window's rows, its place and its jump go:
// back in the conversation, the list wasn't where the reader left it. And
// a row kept the number the window gave its message's copy: the
// conversation's copy, given the same number (each model numbers from its
// own first load), never drew, nor its reaction. The hub's loads are off:
// the test plays the models.
func TestWindowSwitchCountsFromItsModel(t *testing.T) {
	hb := &hub{}
	hb.authFailed.Store(true)
	ts := func(i int) string { return fmt.Sprintf("1762500%03d.000100", i) }
	page := func(from, to int, text string) []core.Message {
		var out []core.Message
		for i := from; i < to; i++ {
			out = append(out, core.Message{TS: ts(i), Channel: "C1", User: "UANA00001", Text: text})
		}
		return out
	}
	chm := &model{ch: "C1", typing: map[string]typingEntry{}}
	chm.setAll(page(900, 910, "newest"))
	chm.loaded, chm.hasMore = true, true
	s := &listState{hb: hb, ch: "C1", chm: chm, m: chm, rows: map[string]*row{}}
	prevC, prevT := lastChannel, lastThread
	t.Cleanup(func() { lastChannel, lastThread = prevC, prevT })

	// off screen, the list lets its rows go for core's trim of the
	// conversation (Slack's message cache budget)
	lastChannel, lastThread = nil, nil
	chm.evict(ts(902))
	if !s.releaseEvicted() {
		t.Fatal("the list off screen kept its rows through the eviction")
	}

	// shown again, a jump to an old message: the window around it
	lastChannel = s
	s.openWindow(ts(100))
	win := s.win
	if win == nil || s.m != win {
		t.Fatal("the jump to an old message didn't show its window")
	}
	win.mu.Lock()
	win.setAll(page(86, 114, "window"))
	win.loaded, win.hasMore, win.newestMissing = true, true, true
	jumpRev := win.msgs[win.find(ts(100))].rev
	win.mu.Unlock()
	s.rows[ts(100)] = &row{rev: jumpRev}
	s.place = jumpPlace{key: ts(100)}
	s.list.Position = layout.Position{BeforeEnd: true, First: 14, Offset: -40}
	s.positioned, s.laidOut = true, true

	// another conversation shows: the sweep finds the list off screen
	lastChannel = nil
	if s.releaseEvicted() {
		t.Errorf("the window, never evicted, let the list's rows go: %d rows, place %q, first item %d, positioned %v",
			len(s.rows), s.place.key, s.list.Position.First, s.positioned)
	} else if len(s.rows) != 1 || s.place.key != ts(100) || s.list.Position.First != 14 || !s.positioned {
		t.Errorf("off screen, the list lost its place in the window: %d rows, place %q, first item %d", len(s.rows), s.place.key, s.list.Position.First)
	}

	// back in the conversation, the window meets the newest messages and
	// goes over to the conversation's model, whose copy of one message has
	// the reaction the window's read missed, under the number the window
	// gave its own copy
	lastChannel = s
	shared := ts(905)
	win.mu.Lock()
	win.setAll(append(page(86, 114, "window"), page(900, 910, "newest")...))
	win.merged, win.newestMissing = true, false
	win.mu.Unlock()
	chm.mu.Lock()
	i := chm.find(shared)
	msg := chm.msgs[i].m
	msg.Reactions = []core.Reaction{{Name: "tada", Count: 1, Users: []string{"UBEN00001"}}}
	chm.msgs[i] = entry{m: msg, rev: chm.bump(), seq: 1}
	sharedRev := chm.msgs[i].rev
	chm.readGen, chm.readOK = 3, 4 // a read begun after the join has landed
	chm.mu.Unlock()
	s.rows[shared] = &row{rev: sharedRev, viewed: true, viewReady: true} // drawing a plugin's view of the window's copy
	s.place = jumpPlace{}
	if !s.handOver() || s.win != nil || s.m != chm {
		t.Fatal("the window that met the newest messages didn't go over to the conversation's model")
	}
	chm.mu.Lock()
	e := chm.msgs[chm.find(shared)]
	chm.mu.Unlock()
	if r := s.rows[shared]; r.rev == e.rev {
		t.Errorf("the row kept the number %d the window gave its copy, the number of the conversation's copy: it never draws that copy's reaction", r.rev)
	}
	if r := s.rows[shared]; r.viewReady {
		// applyView's first ready read after the switch looks at JS's view
		// only when it turned ready: a view that changed meanwhile stayed
		t.Error("the viewed row kept its view's ready mark through the switch: JS's view of the new copy is never compared")
	}

	// the switch counts from the conversation's own evictions: none since
	// it, then core's next
	lastChannel = nil
	if s.releaseEvicted() {
		t.Fatal("off screen after the hand-over, the list let its rows go for an eviction from before it")
	}
	chm.mu.Lock()
	chm.evict(ts(906))
	chm.mu.Unlock()
	if !s.releaseEvicted() {
		t.Fatal("core's next eviction of the conversation wasn't seen after the hand-over")
	}
}

// TestWindowLoadTakesUpdateWhileOut: an update of a message a jump's
// window is loading, landing once the answer is in and before it's in
// the model (core's merge of what changed during the calls has run),
// changes the answer's copy, as it does the conversation's model's
// (notePlace, keepLive). The window holds nothing while its load is out,
// and it took only changes to messages it held: it drew the copy read
// before the update until something else changed the message. Through
// the hub's real window load (Slack's two calls around the message, on
// the fake), the update landing as the answer is in (loadLanded).
func TestWindowLoadTakesUpdateWhileOut(t *testing.T) {
	app, fs, _ := shotsApp(t)
	const ch = "C0WINLIVE01"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "archive-walk", IsChannel: true, IsMember: true, NumMembers: 12})
	var tss []string
	for i := 0; i < 80; i++ {
		ts, _ := fs.PostQuiet(ch, "UBEN00001", fmt.Sprintf("message %d", i))
		tss = append(tss, ts)
	}
	hb := hubFor(coreHost{app: app, th: theme.New(false)})
	w := hb.newWindow(ch)
	t.Cleanup(func() { hb.dropWindow(w) })
	target, edited := tss[20], tss[21]
	const text = "edited while the window loaded"
	const seq = uint64(1) << 40
	var once sync.Once
	hook := func(lm *model) {
		if lm != w {
			return
		}
		once.Do(func() {
			m := core.Message{TS: edited, Channel: ch, User: "UBEN00001", Text: text, Edited: true, EditedTS: tss[79]}
			hb.apply(core.Event{Type: "update", Channel: ch, Msg: &m, EmitSeq: seq})
		})
	}
	loadLanded.Store(&hook)
	t.Cleanup(func() { loadLanded.Store(nil) })
	hb.loadWindow(w, target)
	until(t, 10*time.Second, "the window around the message", func() {}, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.loaded && !w.loading && w.around == ""
	})
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil || w.find(target) < 0 {
		t.Fatalf("the window around %s didn't load (%v)", target, w.err)
	}
	i := w.find(edited)
	if i < 0 {
		t.Fatalf("the window around %s doesn't hold the message after it, %s", target, edited)
	}
	if e := w.msgs[i]; e.m.Text != text || e.seq != seq {
		t.Fatalf("the window holds %q (seq %d): the copy read before the update", e.m.Text, e.seq)
	}
}

// A jump into a window from the newest messages (a permalink, a search
// result, an Activity or saved item) and back ("Latest messages") must
// leave the conversation as it was:
//
//   - Unread. MessagePane.isUnreadLineVisible (client-boot-shared) is
//     !isLoading && (!isGhostLastRead && getUnreadLinePlacement() === 2 ||
//     !unreadCount && reachedEnd && isAtBottom), and a slice without the
//     divider (MessageList's unreadIndex null) places it 1 or 3, never 2.
//     The list counted a window without the "New" line as the line seen,
//     and marked the channel read once it was back at the newest messages.
//   - With its open inline edit. Slack's edit is messageEditWindow's entry
//     and a draft, so coming back shows the editor with what was typed;
//     the window's sync dropped the row, and its editor with it, and left
//     Taut's editing flag set (patchMessageText then skipped the message
//     for good).
//
// Synthetic history on the fake.

// guardEnv is a channel of 240 messages 90 s apart (histDay; each by self
// when self(i)), its list at its newest messages; setup runs before the
// view opens.
func guardEnv(t *testing.T, ch string, self func(i int) bool, setup func(app *core.App, fs *fakeslack.Server, tss []string)) (*winEnv, *fakeslack.Server) {
	t.Helper()
	app, fs, _ := shotsApp(t)
	app.S.PutConv(slack.Conversation{ID: ch, Name: "jump-guards", IsChannel: true, IsMember: true, NumMembers: 12})
	e := &winEnv{h: &ctxHost{coreHost: coreHost{app: app, th: theme.New(false)}}}
	base := histDay()
	for i := 0; i < 240; i++ {
		ts := fmt.Sprintf("%d.000100", base+int64(i)*90)
		user, text := "UBEN00001", fmt.Sprintf("message %d", i)
		if self != nil && self(i) {
			user, text = fakeslack.SelfID, fmt.Sprintf("my draft note %d", i)
		}
		fs.PostQuietAt(ch, user, text, ts)
		e.tss = append(e.tss, ts)
	}
	if setup != nil {
		setup(app, fs, e.tss)
	}
	e.v = NewChannelView(e.h, ch)
	e.rt = newRouted(e.v, 900, 700)
	e.await(t, "the newest messages", func() bool { return e.drawn(e.newest()) && e.v.AtBottom() })
	return e, fs
}

// windowAndBack jumps to message 40 (the window around it, as a permalink
// does) and back with "Latest messages".
func (e *winEnv) windowAndBack(t *testing.T) {
	t.Helper()
	e.v.Highlight(e.tss[40])
	e.await(t, "the window around message 40", func() bool {
		return e.v.InWindow() && e.drawn(e.tss[40]) && e.v.s.pendingJump == ""
	})
	e.frames(300 * time.Millisecond)
	e.await(t, `the "Latest messages" pill`, func() bool { return !e.v.LatestMessagesRect().Empty() })
	e.rt.press(centre(e.v.LatestMessagesRect()), true)
	e.await(t, `"Latest messages": the newest messages`, func() bool {
		return !e.v.InWindow() && e.drawn(e.newest()) && e.v.AtBottom()
	})
}

// frames lays the list out for d of wall-clock time.
func (e *winEnv) frames(d time.Duration) {
	for start := time.Now(); time.Since(start) < d; time.Sleep(15 * time.Millisecond) {
		e.rt.frame()
	}
}

// TestWindowJumpBackKeepsUnread: a channel with 48 unread messages, the
// "New" line above the view; a permalink into the window around message
// 40 and "Latest messages" back don't mark it read (default prefs:
// mark_msgs_read_immediately off). The line seen, then the newest
// messages, do.
func TestWindowJumpBackKeepsUnread(t *testing.T) {
	const ch = "C0WINUNRD1"
	e, fs := guardEnv(t, ch, nil, func(app *core.App, _ *fakeslack.Server, tss []string) {
		app.S.SetCounts(&slack.Counts{Channels: []slack.CountEntry{{ID: ch, LastRead: tss[190], Latest: tss[239], HasUnreads: true}}})
	})
	app := e.h.app
	if e.v.s.unreadIndex() < 0 {
		t.Fatalf("control: the newest messages have no \"New\" line: %s", e.state())
	}
	if e.v.s.unreadSeen {
		t.Fatalf("control: the \"New\" line counts as seen at the newest messages' end: %s", e.state())
	}
	marks := func() int64 { return fs.CallCount("conversations.mark") }
	e.windowAndBack(t)
	e.frames(2 * time.Second) // the list marks at most every 1.5 s, off the UI goroutine
	if n := marks(); n != 0 {
		t.Errorf("a jump into a window without the \"New\" line and back marked the channel read (%d conversations.mark): %s", n, e.state())
	}
	if c := app.Count(ch); !c.Unread || c.LastRead != e.tss[190] {
		t.Errorf("after the window and back: unread %v, last read %s, want unread at %s", c.Unread, c.LastRead, e.tss[190])
	}

	// control: the line on screen, then the newest messages: marked
	e.v.Highlight(e.tss[191])
	e.await(t, "the \"New\" line in view", func() bool { return e.v.s.unreadSeen })
	e.v.ScrollToBottom()
	for dl := time.Now().Add(10 * time.Second); marks() == 0 && time.Now().Before(dl); time.Sleep(15 * time.Millisecond) {
		e.rt.frame()
	}
	if marks() == 0 {
		t.Errorf("control: the \"New\" line seen and the newest messages on screen didn't mark the channel read: %s", e.state())
	}
}

// draftJS patches the viewer's messages' text: a plugin on, so Taut runs.
var draftJS = pluginJS(`
class MaskDraft extends TautPlugin {
  static id = 'MaskDraft'
  static pluginName = 'Mask draft (test)'
  static description = 'test: patchMessageText upper-cases draft'
  static authors = ['clack']
  static category = 'messages'
  static defaultConfig = { enabled: true }
  start() {
    this.api.messages.patchMessageText((t) => t.replace(/draft/g, 'DRAFT'))
  }
}
return MaskDraft`)

// editEnv is guardEnv with the viewer's message 235 (my draft note 235)
// and draftJS on, the message drawn patched; editing is the main window's
// messageEditWindow entry in the plugins' store (its ts, "" for none),
// which Taut posts to JS a little after it changes.
func editEnv(t *testing.T, ch string) (e *winEnv, editing func() string) {
	t.Helper()
	e, _ = guardEnv(t, ch, func(i int) bool { return i == 235 }, func(app *core.App, _ *fakeslack.Server, _ []string) {
		patchedEnv(t, app, draftJS)
		until(t, 5*time.Second, "the messages slice patched", func() {}, func() bool { return tautOf().SlicePatched("messages") })
	})
	e.await(t, "the plugin's text on the viewer's message", func() bool {
		r := e.v.s.rows[e.tss[235]]
		return r != nil && strings.Contains(r.m.Text, "my DRAFT note")
	})
	rt, err := tautOf().JS()
	if err != nil {
		t.Fatal(err)
	}
	editing = func() string {
		v, err := rt.Eval("edit_probe.js", `String(globalThis.__taut.getRawState()?.messageEditWindow?.main?.ts ?? "")`)
		if err != nil {
			t.Fatal(err)
		}
		return v.String()
	}
	return e, editing
}

// TestWindowJumpKeepsTheInlineEdit: an inline edit open with text typed
// in it, a permalink into a window and "Latest messages" back: the editor
// is there again with the text, on its row. Taut's editing flag
// (messageEditWindow) follows the editor: set while it's open, the window
// too, cleared once it closes.
func TestWindowJumpKeepsTheInlineEdit(t *testing.T) {
	e, editing := editEnv(t, "C0WINEDIT1")
	mine := e.tss[235]
	e.v.Edit(mine)
	e.await(t, "the editor", func() bool {
		ed := e.v.EditComposer()
		return ed != nil && strings.Contains(ed.DocText(), "note 235")
	})
	// control: Taut hears it (the mirror posts the slice to JS later)
	e.await(t, "messageEditWindow.main at the edited message", func() bool { return editing() == mine })
	ed := e.v.EditComposer()
	ed.InsertText(" and more")
	want := ed.DocText()
	if !strings.Contains(want, "and more") {
		t.Fatalf("control: the typed text isn't in the editor: %q", want)
	}
	e.windowAndBack(t)
	e.frames(300 * time.Millisecond)
	got := e.v.EditComposer()
	if got == nil {
		t.Fatalf("after a window and back the inline edit is gone (Slack keeps it: messageEditWindow and its draft): %s", e.state())
	}
	if got.DocText() != want {
		t.Errorf("after a window and back the editor holds %q, want %q", got.DocText(), want)
	}
	if r := e.v.s.rows[mine]; r == nil || r.edit != got {
		t.Errorf("the editor isn't on the message's row")
	}
	e.frames(300 * time.Millisecond)
	if ts := editing(); ts != mine {
		t.Errorf("back with the editor open, messageEditWindow.main is %q, want %s", ts, mine)
	}

	// it takes the keyboard when asked (Edit again); Escape closes it and
	// Taut hears the edit closed
	e.v.Edit(mine)
	e.frames(200 * time.Millisecond)
	e.press(key.NameEscape)
	e.await(t, "the editor closed", func() bool { return e.v.EditComposer() == nil })
	e.await(t, "messageEditWindow.main cleared", func() bool { return editing() == "" })
}
