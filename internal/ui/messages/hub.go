package messages

import (
	"context"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
)

// entry is one message in a model, with a revision that bumps whenever the
// message changes (so rows re-layout only what changed).
type entry struct {
	m   core.Message
	rev uint32
	// seq is core.Event.EmitSeq (emit order, not a message change
	// counter) of the event that wrote m, or for a load's entries core's
	// EmitSeq as the load came back (loadSeq); 0: none (injected and
	// grouped entries). A row waits for the plugins' view of it until
	// taut's mirror has handled that event (applyView). A merge that feeds
	// it another counter (activity-live-msg's per-message change sequence)
	// turns the wait off: TestRowWaitsForTheMirror
	seq uint64
}

// model is the shared, goroutine-safe state of one conversation (or one
// thread). Network loads and realtime events mutate it; views copy it on
// the UI goroutine when rev changes. Models outlive views, so switching
// back to a channel is instant.
type model struct {
	mu       sync.Mutex
	ch       string
	threadTS string // "" for a channel timeline
	// id tells the hub's models apart (live.go: a revision of a message
	// is its model's and its entry's); set once, when made
	id uint32

	msgs     []entry // ascending
	hasMore  bool
	lastRead string
	loaded   bool
	loading  bool
	older    bool // loading an older page
	err      error
	rev      uint64
	nextRev  uint32
	typing   map[string]typingEntry
	// used is when a list last asked for or drew the model (the hub's mu
	// guards it): the eviction drops the one drawn longest ago
	used     time.Time
	fetched  time.Time // last full refresh
	refreshQ bool
	// caughtUp: core read the channel's stale end forward while a load
	// was out ("history_caught_up"): the list loads again once that one
	// lands, which may have read the window from before
	caughtUp bool
	epoch    uint64      // core's window the model holds (Page.Epoch, takeNewest)
	renames  [][2]string // pending ts -> confirmed ts, consumed by views
	jump     string      // a reply to scroll to (taut jumpToReply), consumed by views
	// top is the message at the top edge of the thread pane that drew the
	// model last, at topAt (noteTop)
	top   string
	topAt time.Time
	// win: a window model, a list's own stretch of the conversation away
	// from its newest messages (newWindow); newestMissing: it stops short
	// of the newest message (snap.newestMissing, ArchivesBanner's "Latest
	// messages"); merged: it met the newest messages and the list goes
	// back to the conversation's model
	win, newestMissing, merged bool
	// cut, cutSet: a history change came while a load was out
	// (historyChanged): what is before cut ("": everything) goes again
	// when the load lands, its answer being maybe from before the change
	cut    string
	cutSet bool
	// around: the message a window's load is out for; newer: loading the
	// page after its end (loadNewer)
	around string
	newer  bool
	// release lets core drop the window this model shows (HoldWindow)
	release func()
	// live: messages an event changed (true: deleted) while a load was
	// out; the load's answer, read before them, keeps them (keepLive)
	live map[string]bool
	// livePlace: updates of messages the model didn't hold while a load
	// was out (one outside what it loaded, or anything before its first
	// load): the answer takes each where it holds the message, and
	// nowhere else (keepLive). Each keeps its event's EmitSeq.
	livePlace map[string]liveUpdate
	// liveReact: reaction changes (UpdateReactions, and nothing else of
	// the message) while a load was out: the answer takes the reactions
	// over its own copy (keepLive)
	liveReact map[string]liveUpdate
	// liveReplace: Slack's copies of sends confirmed while a load was out,
	// by the pending ts they replaced, where the model held neither copy
	// (noteReplace): the answer takes each in the pending copy's place, or
	// where it reaches (keepLive)
	liveReplace map[string]liveUpdate

	// failed loads back off (see backoff); no retries at all after auth fails
	fails, olderFails     int
	retryAt, olderRetryAt time.Time
	// retryNow: the socket came back while a load was out, so if that one
	// (sent before) fails it is asked again at once
	retryNow bool
	// a window's requestNewer backs off on its own: a failed newer page
	// never holds up scrolling up (requestHistory's per-request limiter)
	newerFails   int
	newerRetryAt time.Time
	// readGen counts the reads ensureLoaded started; readOK is the latest
	// that landed (the hand-over waits for one begun after a join)
	readGen, readOK uint64

	// evictGen counts evict calls: sweepRows releases the rows of lists
	// not on screen whose model was trimmed since they last looked
	evictGen uint64

	// drawn is the frame (gtx.Now) a list last drew the model at; the
	// hub's mu guards it (markDrawn, onScreen)
	drawn time.Time
	// keptFrom is the frame its rows were last laid out in while a list is
	// drawn again from it (noteKept), zero once laid out; the hub's mu too
	keptFrom time.Time

	// dropped: the hub let the model go (evict) and its list kept it.
	// Out of the hub it took none of core's events, its "evicted" ones
	// among them: core may have trimmed or reset the conversation
	// meanwhile (store/evict.go, the 3000-message budget), so the next
	// load takes core's window whole (merged, the model kept what core let
	// go before the window's newest page, and a gap of unread messages
	// between them never loaded: loadOlder pages before the model's oldest)
	dropped bool

	// loadSeq is core's EmitSeq (App.EmitSeq) when the load being taken
	// in came back (callers hold mu): the entries it brings in or changes
	// were written by that event or one before it (setAll), so a row waits
	// for the mirror to have handled them, as for an event's entry
	loadSeq uint64

	// reconv is what changed of what Docs read while a load was out
	// (reconvert): its answer may hold messages converted before it, so
	// they're converted again once it lands (afterLoad)
	reconv core.RefChange

	// loadChanged are the messages a load's answer changed (setAll: a
	// newer copy than the model's, which no event the hub applied
	// brought): taut marks their views as an event's would
	// (taut.MessagesChanged) before the answer is the model's. loadAdded
	// are the ones it brought that the model didn't have, marked while JS
	// holds an older copy of the conversation (taut.MessagesAdded)
	loadChanged, loadAdded []string

	// th is a thread model's slice of the thread (thread_load.go)
	th threadState
}

// backoff is the wait after the n-th consecutive failed load: 1 s, 2 s,
// 4 s … capped at maxBackoff.
func backoff(n int) time.Duration {
	d := time.Second
	for i := 1; i < n && d < maxBackoff; i++ {
		d *= 2
	}
	return min(d, maxBackoff)
}

const maxBackoff = time.Minute

// authError reports Slack errors that mean the session is gone: retrying
// can't help until the user signs in again.
func authError(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	for _, code := range []string{"invalid_auth", "not_authed", "token_revoked", "token_expired", "account_inactive", "auth_failed"} {
		if strings.Contains(s, code) {
			return true
		}
	}
	return false
}

// failed records a failed load (caller holds m.mu).
func (m *model) failed(hb *hub, err error, older bool, now time.Time) {
	if older {
		m.olderFails++
		m.olderRetryAt = now.Add(backoff(m.olderFails))
	} else {
		m.fails++
		m.retryAt = now.Add(backoff(m.fails))
		if m.retryNow { // the socket came back while this load was out
			m.retryNow, m.retryAt = false, time.Time{}
		}
	}
	if authError(err) {
		hb.authFailed.Store(true)
	}
}

type typingEntry struct {
	name string
	at   time.Time
}

type hub struct {
	h      Host
	app    *core.App
	mu     sync.Mutex
	chans  map[string]*model
	thread map[string]*model // key ch + "/" + ts
	wins   map[*model]bool   // the lists' window models (newWindow)
	nextID uint32            // the last model's id (guarded by mu)
	userRv uint64            // bumps on profile, name, pref and members-cache events
	// senders are the members rows resolved as their senders (readMember)
	senders map[string]bool
	// authFailed stops every load after core's auth_failed (or an auth
	// error) until the connection comes back or the user hits Retry.
	authFailed atomic.Bool
	// frame is the latest frame a list drew at (markDrawn): the models
	// drawn then are the ones on screen; prevFrame the one before it
	// (latestFrames)
	frame, prevFrame time.Time
	// reconvMu runs one reconvertIn at a time (hub.run's, a landed
	// load's): each converts after the last one wrote, so a conversion
	// that read the store before a change can't land after the one made
	// for it and put the old name back
	reconvMu sync.Mutex
}

// markDrawn notes that a list drew m in the frame at (gtx.Now) and returns
// the model to draw: the one the hub keeps for m's conversation, which
// core's events, polls and resyncs change. One the eviction dropped while
// its list was off screen took none of them; drawn again, it's kept again
// and reads core's copy (what it missed), unless another list made a new
// model for the conversation meanwhile, which is the one to draw then. A
// window (newWindow) is the list's own, apart from the conversation's
// models: it's the one to draw.
func (hb *hub) markDrawn(m *model, at time.Time) *model {
	hb.mu.Lock()
	if at.After(hb.frame) {
		hb.prevFrame, hb.frame = hb.frame, at
	}
	if m.win {
		m.used, m.drawn = time.Now(), at
		hb.mu.Unlock()
		return m
	}
	ms, k := hb.chans, m.ch
	if m.threadTS != "" {
		ms, k = hb.thread, m.ch+"/"+m.threadTS
	}
	cur, kept := ms[k]
	if !kept {
		cur = m
		ms[k] = m
	}
	cur.used, cur.drawn = time.Now(), at
	if !kept {
		hb.evict(ms) // drawn now: another one goes
	}
	hb.mu.Unlock()
	if !kept {
		m.mu.Lock()
		m.fetched = time.Time{} // the list's ensureLoaded reads core's copy now
		m.mu.Unlock()
	}
	return cur
}

// noteKept says m's list was drawn again in the latest frame from the
// layout at from (zero: it is being laid out): that layout is when its rows
// read their members (drawsMember).
func (hb *hub) noteKept(m *model, from time.Time) {
	hb.mu.Lock()
	m.keptFrom = from
	hb.mu.Unlock()
}

// latestFrames is the latest frame a list drew at and the one before it.
func (hb *hub) latestFrames() (latest, before time.Time) {
	hb.mu.Lock()
	defer hb.mu.Unlock()
	return hb.frame, hb.prevFrame
}

// onScreen reports whether a list of ch (the channel or one of its
// threads) drew in the latest frame a list drew.
func (hb *hub) onScreen(ch string) bool {
	hb.mu.Lock()
	defer hb.mu.Unlock()
	if m := hb.chans[ch]; m != nil && m.drawn.Equal(hb.frame) {
		return true
	}
	for _, m := range hb.thread {
		if m.ch == ch && m.drawn.Equal(hb.frame) {
			return true
		}
	}
	for m := range hb.wins {
		if m.ch == ch && m.drawn.Equal(hb.frame) {
			return true
		}
	}
	return false
}

// drawsMember reports whether a list drew the member a profile change is
// about in the latest frame a list drew: every row reads its sender and
// every mention its member as it draws (store.MemberAccessed, which the
// event carries from before the change: core.Event.Seen).
//
// Or by a frame drawn since: the event's access is from before the
// change, and a frame drawn between the change and the hub hearing of it
// is newer than that; a member still on screen was read again by it
// (store.MemberAccessed now). Judged by the event's alone, a rename while
// the window drew frame after frame looked undrawn, and the row kept the
// old name.
func (hb *hub) drawsMember(ev core.Event) bool {
	seen := ev.Seen
	if id := ev.UserID; id != "" && hb.app != nil && hb.app.S != nil {
		if at := hb.app.S.MemberAccessed(id); at.After(seen) {
			seen = at
		}
	}
	if seen.IsZero() {
		return false
	}
	// a read since the frame before the latest one began: a frame stamps
	// itself (markDrawn) before its rows read their members, so a check
	// that ran while the latest frame laid its rows out found the sender's
	// read in the frame before, and the rename never redrew the row
	hb.mu.Lock()
	frame := hb.prevFrame
	if frame.IsZero() {
		frame = hb.frame
	}
	earlier := func(m *model) {
		if m.drawn.Equal(hb.frame) && !m.keptFrom.IsZero() && m.keptFrom.Before(frame) {
			frame = m.keptFrom
		}
	}
	for _, m := range hb.chans {
		earlier(m)
	}
	for m := range hb.wins {
		earlier(m)
	}
	hb.mu.Unlock()
	return frame.IsZero() || seen.UnixMilli() >= frame.UnixMilli()
}

// readMember reports whether a row resolved ev's member as its sender
// (noteSender): it holds what it resolved (the name, the picture, the
// status) until usersRev moves. A member only a mention or a preview
// names isn't one: those convert again (reconvert).
func (hb *hub) readMember(ev core.Event) bool {
	id := ev.UserID
	if id == "" && ev.User != nil {
		id = ev.User.ID
	}
	if id == "" {
		return false
	}
	hb.mu.Lock()
	defer hb.mu.Unlock()
	return hb.senders[id]
}

// noteSender records that a row resolved member id as its sender.
func (hb *hub) noteSender(id string) {
	hb.mu.Lock()
	if hb.senders == nil {
		hb.senders = map[string]bool{}
	}
	hb.senders[id] = true
	hb.mu.Unlock()
}

// redraws reports whether ev's change to the models shows: a
// conversation's in a list on screen (the 40 models kept for lists left
// earlier take a busy workspace's messages, edits and reactions too, many
// a second, and drew nothing new for them), and the members', prefs' and
// connection's changes every list reads.
func (hb *hub) redraws(ev core.Event) bool {
	switch ev.Type {
	case "message", "update", "sent", "delete", "evicted", "history_caught_up":
		return hb.onScreen(ev.Channel)
	}
	return true
}

var (
	hubsMu sync.Mutex
	hubs   = map[*core.App]*hub{}
)

// ForgetCore drops app's hub (its conversations' models, the host it
// drew for): for a core App that's done, a stopped session's. A hub's
// entry kept the session reachable for good (ci-speed-3).
func ForgetCore(app *core.App) {
	hubsMu.Lock()
	delete(hubs, app)
	hubsMu.Unlock()
	forgottenCores.Add(1) // and its lists, at the next one drawn
}

const maxModels = 40

func hubFor(h Host) *hub {
	app := h.Core()
	hubsMu.Lock()
	defer hubsMu.Unlock()
	if hb, ok := hubs[app]; ok {
		hb.h = h
		return hb
	}
	hb := &hub{h: h, app: app, chans: map[string]*model{}, thread: map[string]*model{}}
	hubs[app] = hb
	if app != nil {
		evs, _ := app.Subscribe()
		go hb.run(evs)
	}
	return hb
}

// invalidate asks the current host for a frame. hubFor swaps hb.h under
// hubsMu on the UI goroutine while load goroutines call this, so the read
// takes the lock too (polish-1113: -race caught it in TestChannelLinkTargets).
func (hb *hub) invalidate() {
	hubsMu.Lock()
	h := hb.h
	hubsMu.Unlock()
	if h != nil {
		h.Invalidate()
	}
}

func (hb *hub) channel(ch string) *model {
	hb.mu.Lock()
	defer hb.mu.Unlock()
	m, ok := hb.chans[ch]
	if !ok {
		// its use set first: the eviction took a new model for the oldest
		// (no use yet), so past maxModels every conversation opened kept
		// none of core's events
		m = &model{ch: ch, typing: map[string]typingEntry{}, used: time.Now()}
		hb.chans[ch] = m
		hb.evict(hb.chans)
		m.id = hb.newID()
	}
	m.used = time.Now()
	return m
}

func (hb *hub) threadModel(ch, ts string) *model {
	hb.mu.Lock()
	defer hb.mu.Unlock()
	k := ch + "/" + ts
	m, ok := hb.thread[k]
	if !ok {
		m = &model{ch: ch, threadTS: ts, typing: map[string]typingEntry{}, used: time.Now()} // as channel's
		hb.thread[k] = m
		hb.evict(hb.thread)
		m.id = hb.newID()
	}
	m.used = time.Now()
	return m
}

// newID is a new model's id (hb.mu held).
func (hb *hub) newID() uint32 {
	hb.nextID++
	return hb.nextID
}

func (hb *hub) evict(ms map[string]*model) {
	if len(ms) <= maxModels {
		return
	}
	var oldest string
	var t time.Time
	for k, m := range ms {
		if oldest == "" || m.used.Before(t) {
			oldest, t = k, m.used
		}
	}
	if m := ms[oldest]; m != nil {
		m.mu.Lock() // inside hb.mu, as PerfCounts takes them
		m.dropped = true
		m.mu.Unlock()
	}
	delete(ms, oldest)
}

// ---- loading ----

// ensureLoaded starts the first load (or a background refresh of a cached
// model). Never blocks.
func (hb *hub) ensureLoaded(m *model) {
	if hb.authFailed.Load() {
		return
	}
	now := time.Now()
	m.mu.Lock()
	// a window loads with loadWindow and its pages (never from the newest
	// page, which would leave a gap); a thread's page out waits for it
	// (thread_load.go)
	if m.win || m.loading || (m.loaded && now.Sub(m.fetched) < 30*time.Second) || now.Before(m.retryAt) ||
		m.threadTS != "" && (m.older || m.th.newer) {
		m.mu.Unlock()
		return
	}
	m.loading, m.retryNow = true, false
	m.readGen++
	gen := m.readGen
	m.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		if m.threadTS != "" {
			hb.loadThreadSlice(ctx, m) // the slice at its start (thread_load.go)
		} else {
			p, err := hb.app.History(ctx, m.ch, "")
			seq := hb.app.EmitSeq()
			if f := loadLanded.Load(); f != nil {
				(*f)(m)
			}
			m.mu.Lock()
			m.loadSeq = seq
			m.loading = false
			m.err = err
			live := m.takeLive()
			if err == nil {
				m.takeNewest(p)
				m.keepLive(live)
				m.readOK = max(m.readOK, gen)
				if !m.loaded {
					m.lastRead = p.LastRead
				}
				m.loaded = true
				m.fetched = time.Now()
				m.fails, m.retryAt = 0, time.Time{}
				if m.caughtUp { // the answer may be the window from before the catch-up
					m.caughtUp, m.fetched, m.refreshQ = false, time.Time{}, true
				}
			} else {
				m.failed(hb, err, false, time.Now())
			}
			m.applyCut() // the answer may be from before a history change (hub_history_changed.go)
			m.markLoadChanged()
			m.rev++
			m.mu.Unlock()
			hb.afterLoad(m)
		}
		hb.invalidate()
	}()
}

// loadLanded, tests only, runs on a load's goroutine when its answer is
// in, converted, and not yet in the model (a change landing then is the
// race afterLoad closes).
var loadLanded atomic.Pointer[func(m *model)]

// HoldLoad (tests) holds every load of ch's list model (threadTS: a
// thread pane's; never a jump's window) once its answer is in, until
// release: a list whose load is out, its model on what it held before (a
// dropped one's reload).
func HoldLoad(ch, threadTS string) (release func()) {
	gate := make(chan struct{})
	f := func(m *model) {
		if m.ch == ch && m.threadTS == threadTS && !m.win {
			<-gate
		}
	}
	loadLanded.Store(&f)
	var once sync.Once
	return func() {
		once.Do(func() {
			loadLanded.CompareAndSwap(&f, nil)
			close(gate)
		})
	}
}

// CountLoads (tests) counts the loads of ch's list model that land until
// stop: each converts every message core holds of the conversation.
func CountLoads(ch string) (loads func() int, stop func()) {
	var n atomic.Int64
	f := func(m *model) {
		if m.ch == ch && m.threadTS == "" && !m.win {
			n.Add(1)
		}
	}
	loadLanded.Store(&f)
	return func() int { return int(n.Load()) }, func() { loadLanded.CompareAndSwap(&f, nil) }
}

// afterLoad converts again what of m's messages read something that
// changed while its load was out (reconvert recorded it).
func (hb *hub) afterLoad(m *model) {
	m.mu.Lock()
	c := m.reconv
	if !m.loading && !m.older && !m.newer && !m.th.newer {
		m.reconv = core.RefChange{}
	} else {
		c = core.RefChange{} // another load is still out: it does this
	}
	m.mu.Unlock()
	if !c.Empty() {
		hb.reconvertIn([]*model{m}, c)
	}
}

// refresh reads model m again now (core changed what it holds under it:
// a window joined its timeline).
func (hb *hub) refresh(m *model) {
	m.mu.Lock()
	m.fetched = time.Time{}
	m.mu.Unlock()
	hb.ensureLoaded(m)
}

// retry is the Retry link: forget the backoff (and an auth stop) and load.
func (hb *hub) retry(m *model) {
	hb.authFailed.Store(false)
	m.mu.Lock()
	m.fails, m.retryAt, m.olderFails, m.olderRetryAt = 0, time.Time{}, 0, time.Time{}
	m.fetched = time.Time{}
	m.mu.Unlock()
	hb.ensureLoaded(m)
}

// loadOlder fetches the page before the oldest loaded message (a jump
// window's: within the window, loadWindowPage), and reports whether it
// asked for one. A dropped model's window is one core may have reset
// since (dropped): it pages back only once its reload has taken core's
// window. Paged back from the old window while the reload was out
// (infinite scroll, a jump), the older page landed in front of the
// reloaded newest one: every unread message between them was gone, and
// paging back went on before them.
func (hb *hub) loadOlder(m *model) bool {
	if hb.authFailed.Load() {
		return false
	}
	if m.win {
		return hb.loadWindowPage(m, true)
	}
	m.mu.Lock()
	if m.older || !m.hasMore || len(m.msgs) == 0 || m.threadTS != "" || m.dropped || time.Now().Before(m.olderRetryAt) {
		m.mu.Unlock()
		return false
	}
	m.older = true
	before := m.msgs[0].m.TS
	m.rev++
	m.mu.Unlock()
	hb.invalidate()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		p, err := hb.app.History(ctx, m.ch, before)
		seq := hb.app.EmitSeq()
		if f := loadLanded.Load(); f != nil {
			(*f)(m)
		}
		m.mu.Lock()
		m.loadSeq = seq
		m.older = false
		switch {
		case err == nil && (m.dropped || len(m.msgs) == 0 || m.msgs[0].m.TS != before):
			// the window it was read for is gone: dropped, reset or trimmed
			// (core's "evicted") meanwhile. In front of what's there now it
			// leaves a gap; the list asks again from its oldest. (msg-latency
			// also turns away a page of another window's epoch, and core's
			// PrependOlderAt one that doesn't start at its window's oldest.)
		case err == nil:
			m.prepend(p.Messages, p.HasMore)
			m.olderFails, m.olderRetryAt = 0, time.Time{}
		default:
			m.err = err
			m.failed(hb, err, true, time.Now())
		}
		m.applyCut() // the answer may be from before a history change (hub_history_changed.go)
		m.markLoadChanged()
		m.rev++
		m.mu.Unlock()
		hb.afterLoad(m)
		hb.invalidate()
	}()
	return true
}

// ---- windows: a conversation's history away from its newest messages ----
//
// A jump to a message the conversation's newest messages don't reach (a
// link, a search result, an Activity item far back) shows the window
// around it: Slack's message pane at startTs over its channelHistory slice
// (client-boot 1qrw addTimestamps, invH insert, B0mF
// getTimestampsByChannelId; build 2c0d02ca130f). The window is a model of
// the list's own (newWindow), never the conversation's model, which every
// list of the conversation shares and which keeps the newest messages and
// every live one: the split view's jump leaves the main view where it was.
// Core keeps the window as one of the conversation's windows
// (store/windows.go), so its messages take live changes (an edit, a
// reaction, a reply count, a pin: apply reaches the window models), but
// a new message never joins it. Paging inside it extends it
// (core.WindowOlder, WindowNewer: Slack's requestOlder and requestNewer)
// and never writes the conversation's newest messages; one that meets
// them (or reaches the newest) joins them, and the list goes back to the
// conversation's model (merged). "Latest messages" (ArchivesBanner's
// jumpToMostRecent) and a send go back to it too.

// newWindow is a window model for a list of ch, which takes ch's live
// changes until dropWindow.
func (hb *hub) newWindow(ch string) *model {
	m := &model{ch: ch, win: true, typing: map[string]typingEntry{}, used: time.Now()}
	hb.mu.Lock()
	if hb.wins == nil {
		hb.wins = map[*model]bool{}
	}
	hb.wins[m] = true
	m.id = hb.newID()
	hb.mu.Unlock()
	return m
}

// dropWindow is the list done with window model m: core may let its
// window go (HoldWindow).
func (hb *hub) dropWindow(m *model) {
	if m == nil {
		return
	}
	hb.mu.Lock()
	delete(hb.wins, m)
	hb.mu.Unlock()
	m.mu.Lock()
	release := m.release
	m.release = nil
	m.mu.Unlock()
	if release != nil {
		release()
	}
}

// wantsWindowBack reports whether window model m is out of the hub
// (dropWindow) though a list still shows it.
func (hb *hub) wantsWindowBack(m *model) bool {
	hb.mu.Lock()
	defer hb.mu.Unlock()
	return !hb.wins[m]
}

// takeBackWindow puts window model m back when the list cache let it go
// (dropWindow) while a view still drew it: core's events reach it again,
// core holds the window again, and it reloads around ts, since it missed
// the events in between. markDrawn takes a dropped conversation model
// back the same way, reading core's copy.
func (hb *hub) takeBackWindow(m *model, ts string) {
	hb.mu.Lock()
	if hb.wins == nil {
		hb.wins = map[*model]bool{}
	}
	hb.wins[m] = true
	hb.mu.Unlock()
	if hb.authFailed.Load() || hb.app == nil || ts == "" {
		return
	}
	m.mu.Lock()
	if m.release == nil {
		m.release = hb.app.HoldWindow(m.ch, ts)
	}
	m.mu.Unlock()
	hb.loadWindow(m, ts)
}

// windowsOf is ch's window models.
func (hb *hub) windowsOf(ch string) []*model {
	hb.mu.Lock()
	defer hb.mu.Unlock()
	var out []*model
	for m := range hb.wins {
		if m.ch == ch {
			out = append(out, m)
		}
	}
	return out
}

// loadWindow loads window model m around message ts: the window core
// holds that has it, else Slack's two calls (core.HistoryAround). Never
// blocks.
func (hb *hub) loadWindow(m *model, ts string) {
	if hb.authFailed.Load() || ts == "" {
		return
	}
	m.mu.Lock()
	if m.around != "" {
		m.mu.Unlock()
		return
	}
	m.around, m.loading = ts, true
	if m.release == nil {
		// core keeps the window while the list shows it: the socket's
		// reactions and edits keep finding its messages
		m.release = hb.app.HoldWindow(m.ch, ts)
	}
	m.rev++
	m.mu.Unlock()
	hb.invalidate()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		w, err := hb.app.HistoryAround(ctx, m.ch, ts)
		seq := hb.app.EmitSeq() // as ensureLoaded's: the entries it writes carry it (loadSeq)
		if f := loadLanded.Load(); f != nil {
			(*f)(m)
		}
		m.mu.Lock()
		m.loadSeq = seq
		m.around, m.loading, m.err = "", false, err
		live := m.takeLive()
		if err == nil {
			m.setAll(w.Messages)
			m.keepLive(live) // what the socket changed while the calls were out (a delete stays out)
			// a window with nothing in it (the message gone and nothing near
			// it) gives way to the newest messages, as one that met them
			merged := w.Merged || len(w.Messages) == 0
			m.hasMore, m.newestMissing, m.merged = w.HasOlder, !merged, merged
			m.loaded, m.fetched = true, time.Now()
			m.fails, m.retryAt = 0, time.Time{}
		} else {
			// the window didn't load: the list goes back to the newest
			// messages (the jump gives up there)
			m.failed(hb, err, false, time.Now())
			m.loaded, m.merged, m.newestMissing = true, true, false
		}
		m.applyCut() // the answer may be from before a history change (hub_history_changed.go)
		m.markLoadChanged()
		m.rev++
		m.mu.Unlock()
		if err == nil {
			tautOf().WindowLoaded(m.ch) // the plugins see the window now (messages[ch], channelHistory)
		}
		hb.afterLoad(m)
		hb.invalidate()
	}()
}

// loadWindowPage is a window's requestOlder (older) or requestNewer, and
// reports whether it asked for the page: the
// page past its start or its end, which core adds to the window
// (WindowOlder, WindowNewer); the window as core holds it then is the
// model's, merged once it met the conversation's newest messages.
func (hb *hub) loadWindowPage(m *model, older bool) bool {
	if hb.authFailed.Load() {
		return false
	}
	m.mu.Lock()
	n := len(m.msgs)
	if n == 0 || m.older || m.newer || m.around != "" || m.merged ||
		older && (!m.hasMore || time.Now().Before(m.olderRetryAt)) || !older && (!m.newestMissing || time.Now().Before(m.newerRetryAt)) {
		m.mu.Unlock()
		return false
	}
	edge := m.msgs[0].m.TS
	if older {
		m.older = true
	} else {
		m.newer, edge = true, m.msgs[n-1].m.TS
	}
	m.rev++
	m.mu.Unlock()
	hb.invalidate()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var w core.Around
		var err error
		if older {
			w, err = hb.app.WindowOlder(ctx, m.ch, edge)
		} else {
			w, err = hb.app.WindowNewer(ctx, m.ch, edge)
		}
		seq := hb.app.EmitSeq()
		if f := loadLanded.Load(); f != nil {
			(*f)(m)
		}
		m.mu.Lock()
		m.loadSeq = seq
		live := m.takeLive() // what the socket changed while the page was out
		m.older, m.newer = false, false
		if err == nil {
			all := make([]core.Message, 0, len(m.msgs)+len(w.Messages))
			for _, e := range m.msgs {
				all = append(all, e.m)
			}
			m.setAll(dedupeTS(append(all, w.Messages...)))
			m.keepLive(live) // the answer's copies are core's from before them (a delete stays out)
			if older {
				m.hasMore = w.HasOlder
			}
			if w.Merged {
				m.merged, m.newestMissing = true, false
			}
			if older {
				m.olderFails, m.olderRetryAt = 0, time.Time{}
			} else {
				m.newerFails, m.newerRetryAt = 0, time.Time{}
			}
		} else if older {
			m.err = err
			m.failed(hb, err, true, time.Now())
		} else {
			m.err = err
			m.newerFails++
			m.newerRetryAt = time.Now().Add(backoff(m.newerFails))
			if authError(err) {
				hb.authFailed.Store(true)
			}
		}
		m.applyCut() // the answer may be from before a history change (hub_history_changed.go)
		m.markLoadChanged()
		m.rev++
		m.mu.Unlock()
		if err == nil {
			tautOf().WindowLoaded(m.ch) // the page's messages reach the plugins now
		}
		hb.afterLoad(m)
		hb.invalidate()
	}()
	return true
}

// loadNewer is a window's requestNewer, once its end is in view.
func (hb *hub) loadNewer(m *model) {
	if m.win {
		hb.loadWindowPage(m, false)
	}
}

// dedupeTS keeps each message once (the later copy), in ts order.
func dedupeTS(msgs []core.Message) []core.Message {
	at := make(map[string]int, len(msgs))
	out := msgs[:0:0]
	for _, x := range msgs {
		if i, ok := at[x.TS]; ok {
			out[i] = x
			continue
		}
		at[x.TS] = len(out)
		out = append(out, x)
	}
	sort.SliceStable(out, func(i, j int) bool { return tsLess(out[i].TS, out[j].TS) })
	return out
}

// ---- model mutation (callers hold m.mu) ----

func (m *model) bump() uint32 {
	m.nextRev++
	return m.nextRev
}

func (m *model) visible(msg *core.Message) bool {
	if m.threadTS != "" {
		return msg.ThreadTS == m.threadTS || msg.TS == m.threadTS
	}
	// Channel timeline: top-level messages and broadcast replies.
	return msg.ThreadTS == "" || msg.ThreadTS == msg.TS || msg.Broadcast
}

func (m *model) setAll(msgs []core.Message) {
	old := make(map[string]*entry, len(m.msgs))
	for i := range m.msgs {
		old[m.msgs[i].m.TS] = &m.msgs[i]
	}
	out := make([]entry, 0, len(msgs))
	for _, x := range msgs {
		if !m.visible(&x) {
			continue
		}
		o, had := old[x.TS]
		if had && sameMessage(&o.m, &x) {
			out = append(out, entry{m: x, rev: o.rev, seq: o.seq})
			continue
		}
		switch {
		case !had && len(m.loadAdded) < maxLoadChanged:
			// the plugins' copy of the conversation, read before the load (a
			// thread pane's replies after the channel's rows), lacks it: its
			// view waited for the mirror's sweep, ~650 ms on a thread pane's
			// first open under a text patch (TestSliceFirstDraw)
			m.loadAdded = append(m.loadAdded, x.TS)
		case had && len(m.loadChanged) < maxLoadChanged && !sameExceptDoc(&o.m, &x):
			m.loadChanged = append(m.loadChanged, x.TS)
		}
		out = append(out, entry{m: x, rev: m.bump(), seq: m.loadSeq})
	}
	sort.SliceStable(out, func(i, j int) bool { return tsLess(out[i].m.TS, out[j].m.TS) })
	m.msgs = out
}

// maxLoadChanged bounds a load's loadChanged: a reload past it (a whole
// window converted again) marks only the first ones.
const maxLoadChanged = 200

// markLoadChanged gives the messages the load just taken in changed
// (loadChanged) the marks an event's change would have made: taut's
// views of them aren't ready until JS has core's new copy. Without them a
// row whose read waited on the load (its need) took JS's copy from before
// the load as ready once the mirror caught up, and drew the new copy,
// the old, then the new again once the mirror's sweep told JS: a vote's
// count N, N-1, N after a poll while the socket was down. Made before the
// answer is the model's (callers hold mu), so no frame reads it first.
func (m *model) markLoadChanged() {
	tss, added := m.loadChanged, m.loadAdded
	m.loadChanged, m.loadAdded = nil, nil
	if len(tss) == 0 && len(added) == 0 {
		return
	}
	if t := tautOf(); t != nil {
		if len(tss) > 0 {
			t.MessagesChanged(m.ch, tss)
		}
		t.MessagesAdded(m.ch, added)
	}
}

// mergeNewest replaces the newest window with page, keeping older loaded
// history that precedes it. A model that hasn't loaded (its first load,
// or the first after a whole eviction) has no history to keep: the page
// is the list, and says whether older messages exist (what the events
// left in it meanwhile comes back through keepLive).
func (m *model) mergeNewest(page []core.Message, hasMore bool) {
	if len(m.msgs) == 0 || len(page) == 0 || !m.loaded {
		m.setAll(page)
		m.hasMore = hasMore
		return
	}
	first := page[0].TS
	var keep []core.Message
	for _, e := range m.msgs {
		if tsLess(e.m.TS, first) {
			keep = append(keep, e.m)
		}
	}
	if len(keep) == 0 {
		m.hasMore = hasMore
	}
	m.setAll(append(keep, page...))
}

// takeNewest puts a newest page core read (its window) into the model
// (callers hold m.mu). A dropped model takes core's window as it is now,
// whole: setAll keeps the revisions of the messages it already had, as
// they were; no older page was asked meanwhile (loadOlder refuses a
// dropped model's), and keepLive puts back only what's in this window. A
// model holding another window's messages (core started the window over
// at a newest page that didn't meet it: Page.Epoch) takes it whole too,
// as Slack's newest view draws the newest slice alone: kept in front of
// it, the old messages drew as one list with the ones between missing.
// Any other keeps what it loaded before the window (mergeNewest).
func (m *model) takeNewest(p core.Page) {
	switch {
	case m.dropped:
		m.setAll(p.Messages)
		m.hasMore, m.dropped = p.HasMore, false
	case m.loaded && p.Epoch != m.epoch:
		m.setAll(p.Messages)
		m.hasMore = p.HasMore
	default:
		m.mergeNewest(p.Messages, p.HasMore)
	}
	m.epoch = p.Epoch
}

// evict drops the messages before oldest, or everything when oldest is ""
// (the whole history went: the next view loads it again), as core's store
// did. The callers hold m.mu.
func (m *model) evict(oldest string) {
	if oldest == "" {
		m.msgs = nil
		m.loaded, m.hasMore, m.lastRead = false, false, ""
		m.fetched = time.Time{}
	} else {
		i := sort.Search(len(m.msgs), func(i int) bool { return !tsLess(m.msgs[i].m.TS, oldest) })
		if i == 0 {
			return
		}
		m.msgs = append([]entry(nil), m.msgs[i:]...)
		m.hasMore = true
	}
	m.evictGen++
	m.rev++
}

// evictThread is a thread model whose slice lost messages wherever they
// were: the next draw reads the store's slice again (thread_load.go).
// m.mu is held.
func (m *model) evictThread() {
	t := m.th
	m.evict("")
	m.th = threadState{start: t.start, picked: t.picked, repick: t.repick, root: t.root, gen: t.gen + 1}
}

func (m *model) prepend(page []core.Message, hasMore bool) {
	all := make([]core.Message, 0, len(page)+len(m.msgs))
	all = append(all, page...)
	for _, e := range m.msgs {
		all = append(all, e.m)
	}
	// dedupe by ts
	seen := make(map[string]bool, len(all))
	out := all[:0]
	for _, x := range all {
		if seen[x.TS] {
			continue
		}
		seen[x.TS] = true
		out = append(out, x)
	}
	m.setAll(out)
	m.hasMore = hasMore
}

func (m *model) find(ts string) int {
	i := sort.Search(len(m.msgs), func(i int) bool { return !tsLess(m.msgs[i].m.TS, ts) })
	if i < len(m.msgs) && m.msgs[i].m.TS == ts {
		return i
	}
	return -1
}

// upsert puts msg in, written by the core event whose EmitSeq is seq (0:
// none; an update placed after a load passes its own event's, never 0).
func (m *model) upsert(msg core.Message, seq uint64) {
	if !m.visible(&msg) {
		// a reply taken back from the conversation (removeBroadcast) leaves
		// its list; its thread keeps it
		m.remove(msg.TS)
		return
	}
	if i := m.find(msg.TS); i >= 0 {
		m.msgs[i] = entry{m: msg, rev: m.bump(), seq: seq}
		return
	}
	// Replace an optimistic pending message with the same text from self.
	i := sort.Search(len(m.msgs), func(i int) bool { return !tsLess(m.msgs[i].m.TS, msg.TS) })
	m.msgs = append(m.msgs, entry{})
	copy(m.msgs[i+1:], m.msgs[i:])
	m.msgs[i] = entry{m: msg, rev: m.bump(), seq: seq}
}

// recording reports whether a load is out whose answer replaces what the
// model holds, so the events meanwhile are kept for it (takeLive,
// keepLive): a first load and a thread's page (loadOut, thread_load.go),
// and a window's page, whose answer is core's whole window as it was when
// the page landed in core (WindowOlder, WindowNewer). The conversation's
// older page only goes in front. Callers hold m.mu.
func (m *model) recording() bool { return m.loadOut() || m.win && (m.older || m.newer) }

// noteLive records that an event changed (or deleted) ts while a load is
// out (callers hold m.mu).
func (m *model) noteLive(ts string, gone bool) {
	if !m.recording() || ts == "" {
		return
	}
	if m.live == nil {
		m.live = map[string]bool{}
	}
	m.live[ts] = gone
	delete(m.livePlace, ts)   // the model's entry (or its deletion) is newer
	delete(m.liveReplace, ts) // and than a swap of it
}

// noteReplace records that Slack's copy msg (seq: the "sent" event's
// EmitSeq) replaced the pending message old while a load is out, where the
// model held neither copy (a thread pane reloading its slice, or with
// msg past it): the answer, read before the swap, may hold old, and msg
// takes its place there, or goes where the answer reaches, as a new
// reply does (keepLive). Recording only old gone, the answer lost its
// pending copy and gained nothing. Callers hold m.mu.
func (m *model) noteReplace(old string, msg core.Message, seq uint64) {
	if !m.recording() || old == "" {
		return
	}
	if m.liveReplace == nil {
		m.liveReplace = map[string]liveUpdate{}
	}
	m.liveReplace[old] = liveUpdate{m: msg, seq: seq}
	// the swap is newer than an update of the pending copy, or of Slack's
	// recorded before it (an echo ahead of "sent"); ones after it are kept
	delete(m.livePlace, old)
	delete(m.livePlace, msg.TS)
}

// notePlace records an update of msg, which the model doesn't hold, while
// a load is out: the answer may hold the message, read before the update.
// seq is the update's EmitSeq, which the answer's entry takes with it
// (never 0: a row would take JS's copy of the revision before as ready).
// Callers hold m.mu.
func (m *model) notePlace(msg core.Message, seq uint64) {
	if !m.recording() || msg.TS == "" {
		return
	}
	if m.livePlace == nil {
		m.livePlace = map[string]liveUpdate{}
	}
	m.livePlace[msg.TS] = liveUpdate{m: msg, seq: seq}
}

// noteReact records a reaction change (msg: its reactions now; seq,
// the update's EmitSeq) while a load is out, whether or not the model
// holds the message (callers hold m.mu).
func (m *model) noteReact(msg *core.Message, seq uint64) {
	ts := msg.TS
	if !m.recording() || ts == "" {
		return
	}
	if m.liveReact == nil {
		m.liveReact = map[string]liveUpdate{}
	}
	m.liveReact[ts] = liveUpdate{m: core.Message{TS: ts, Reactions: msg.Reactions, Refs: msg.Refs}, seq: seq}
}

// liveUpdate is an update an event made while a load was out, with the
// event's EmitSeq.
type liveUpdate struct {
	m   core.Message
	seq uint64
}

// liveChanges is what the events changed during a load: at, each
// message's entry then (nil for one deleted); place, the updates of
// messages the model didn't hold, which go only where the answer holds
// them; react, the reaction changes, laid over the answer's copy;
// replace, Slack's copies of sends the model held neither copy of, by the
// pending ts each replaced.
type liveChanges struct {
	at      map[string]*entry
	place   map[string]liveUpdate
	react   map[string]liveUpdate
	replace map[string]liveUpdate
}

// takeLive is what the events changed during the load that just answered
// (callers hold m.mu).
func (m *model) takeLive() liveChanges {
	var out liveChanges
	if len(m.live) > 0 {
		out.at = make(map[string]*entry, len(m.live))
		for ts, gone := range m.live {
			if i := m.find(ts); !gone && i >= 0 {
				e := m.msgs[i]
				out.at[ts] = &e
			} else if gone {
				out.at[ts] = nil
			}
		}
	}
	out.place, out.react, out.replace = m.livePlace, m.liveReact, m.liveReplace
	m.live, m.livePlace, m.liveReact, m.liveReplace = nil, nil, nil, nil
	return out
}

// keepLive puts back what the events changed during a load after its
// answer replaced the list: Slack's message_changed replaces the stored
// message at once, so an answer read before an edit (or a delete, or a
// new reply) mustn't show the old state again. A change goes back where
// the answer holds the message or inside the answer's range (covers): an
// answer that starts the list over (msg-latency's takeNewest, past a gap;
// a dropped model's reload, which takes core's window whole) takes back
// none of the messages from before its range, which load-older would then
// read before. An update of a message the model didn't hold changes the
// answer's copy, and adds nothing. A reaction change lays its reactions
// over the answer's copy (Slack's reactions reducer touches nothing else):
// the copy it was applied to may be older than the answer's (a dropped
// model's, which missed an edit while out), and put back whole it took
// the edit and the reply count back. Slack's copy of a send the model held
// neither copy of takes the pending copy's place where the answer holds
// it, and goes where the answer reaches otherwise, as an event's new
// message does. Each keeps its event's EmitSeq (never 0: a row would take
// JS's copy of the revision before as ready). Callers hold m.mu.
func (m *model) keepLive(live liveChanges) {
	for ts, e := range live.at {
		switch {
		case e == nil:
			m.remove(ts)
		case m.find(ts) >= 0 || m.covers(ts):
			m.upsert(e.m, e.seq)
		}
	}
	for old, r := range live.replace {
		if _, ok := live.at[old]; ok {
			continue // an event after the swap had the last word on the pending copy
		}
		held := m.find(old) >= 0
		m.remove(old)
		if _, ok := live.at[r.m.TS]; ok {
			continue // an event after it recorded Slack's copy: its record went in above
		}
		if held || m.find(r.m.TS) >= 0 || m.covers(r.m.TS) {
			m.upsert(r.m, r.seq)
		}
	}
	for ts, p := range live.place {
		if _, ok := live.at[ts]; !ok && m.find(ts) >= 0 {
			m.upsert(p.m, p.seq)
		}
	}
	for ts, r := range live.react {
		if _, ok := live.at[ts]; ok {
			continue // the model's entry then: the reactions are in it
		}
		if p, ok := live.place[ts]; ok && p.seq > r.seq {
			continue // an update after it carried the message whole
		}
		if i := m.find(ts); i >= 0 && !reflect.DeepEqual(m.msgs[i].m.Reactions, r.m.Reactions) {
			msg := m.msgs[i].m
			msg.Reactions, msg.Refs.Emoji = r.m.Reactions, mergeEmojiRefs(msg.Refs.Emoji, r.m.Refs.Emoji)
			m.msgs[i] = entry{m: msg, rev: m.bump(), seq: max(m.msgs[i].seq, r.seq)}
		}
	}
}

// inRange reports whether ts falls inside what the channel model loaded:
// at or after its oldest message from Slack, or anywhere once it holds the
// whole history (no hasMore). A model that hasn't loaded holds no range
// (callers hold m.mu).
func (m *model) inRange(ts string) bool {
	return m.loaded && m.covers(ts)
}

// covers reports whether ts falls inside the list's range as it holds it
// now (inRange without the loaded check: keepLive asks it of an answer
// that just landed). The range starts at the oldest message from Slack,
// not at a local copy (a pending or failed send, an ephemeral message: no
// history page holds one, and msg-latency keeps them whatever the page's
// range), which is no boundary: load-older reads from the oldest message
// from Slack (msg-latency's oldestFromSlack), and the range is the same
// (callers hold m.mu).
func (m *model) covers(ts string) bool {
	if m.threadTS != "" {
		return m.threadCovers(ts) // the slice's range (thread_load.go)
	}
	if !m.hasMore {
		return true
	}
	for i := range m.msgs {
		if x := &m.msgs[i].m; !x.Pending && !x.Failed && !x.Ephemeral {
			return !tsLess(ts, x.TS)
		}
	}
	return false
}

func (m *model) remove(ts string) {
	if i := m.find(ts); i >= 0 {
		m.msgs = append(m.msgs[:i], m.msgs[i+1:]...)
	}
}

func sameMessage(a, b *core.Message) bool {
	// all of it: a message converted again with names it didn't have
	// before (a mention, a channel, custom emoji) has the same text and
	// block count but another doc, and a row keeping its rev would draw
	// the old one (wrapped differently) until something else refreshed it
	return reflect.DeepEqual(a, b)
}

// sameExceptDoc reports whether a and b differ only in their conversion
// (Doc, Refs: a name resolved since, a pref): JS's copy of the message is
// the same then, and a load that brings b marks nothing (markLoadChanged).
func sameExceptDoc(a, b *core.Message) bool {
	x, y := *a, *b
	x.Doc, y.Doc = richtext.Doc{}, richtext.Doc{}
	x.Refs, y.Refs = core.MsgRefs{}, core.MsgRefs{}
	return reflect.DeepEqual(x, y)
}

// sameView is the looser test applyView (taut.go) uses on the plugins'
// view of a message every viewRefresh: the fields a view change shows in.
func sameView(a, b *core.Message) bool {
	if a.Text != b.Text || a.EditedTS != b.EditedTS || a.ReplyCount != b.ReplyCount || a.LatestReply != b.LatestReply ||
		a.Pinned != b.Pinned || a.Pending != b.Pending || a.Subtype != b.Subtype || len(a.Reactions) != len(b.Reactions) ||
		len(a.Doc.Blocks) != len(b.Doc.Blocks) || a.Name != b.Name || a.Avatar != b.Avatar {
		return false
	}
	for i := range a.Reactions {
		ra, rb := &a.Reactions[i], &b.Reactions[i]
		if ra.Name != rb.Name || ra.Count != rb.Count || ra.Self != rb.Self || ra.URL != rb.URL {
			return false
		}
	}
	return true
}

// ---- realtime ----

// ApplyEvent applies a core event to app's message models now, on the
// caller's goroutine: a reaction picked this frame (core.ReactBegin, Slack's
// optimistic update) draws in the next frame instead of after the
// subscription's goroutine hands it over. The subscription's copy of the
// same event lands later and changes nothing.
func ApplyEvent(app *core.App, ev core.Event) {
	hubsMu.Lock()
	hb := hubs[app]
	hubsMu.Unlock()
	if hb != nil && hb.apply(ev) && hb.redraws(ev) {
		hb.invalidate()
	}
}

func (hb *hub) run(evs <-chan core.Event) {
	for ev := range evs {
		if hb.apply(ev) && hb.redraws(ev) {
			hb.invalidate()
		}
	}
}

func (hb *hub) models(ch, threadTS string) (chm, thm *model) {
	hb.mu.Lock()
	defer hb.mu.Unlock()
	chm = hb.chans[ch]
	if threadTS != "" {
		thm = hb.thread[ch+"/"+threadTS]
	}
	return
}

func (hb *hub) apply(ev core.Event) bool {
	switch ev.Type {
	case "message", "update":
		if ev.Msg == nil {
			return false
		}
		if ev.Type == "update" && ev.Name == core.UpdateReactions {
			return hb.applyReactions(ev)
		}
		thread := ev.Msg.ThreadTS
		chm, thm := hb.models(ev.Channel, thread)
		changed := false
		// a window takes a change to a message it holds, never a new one
		// (that's the newest messages', the conversation's model's). With
		// its load out it holds nothing yet: the answer, read before the
		// change, may hold the message, and takes the change (keepLive),
		// as the conversation's model's does
		for _, w := range hb.windowsOf(ev.Channel) {
			w.mu.Lock()
			switch {
			case w.find(ev.Msg.TS) >= 0:
				w.upsert(*ev.Msg, ev.EmitSeq)
				w.noteLive(ev.Msg.TS, false)
				w.rev++
				changed = true
			case w.visible(ev.Msg):
				w.notePlace(*ev.Msg, ev.EmitSeq)
			}
			w.mu.Unlock()
		}
		// past the end of core's window, stale since a slow connect: drawn
		// after the list it left out what the socket missed; it comes with
		// the window once that is read forward ("history_caught_up")
		ahead := chm != nil && (ev.Ahead || hb.app != nil && hb.app.IsAhead(ev.Channel, ev.Msg.TS))
		if chm != nil {
			chm.mu.Lock()
			// an update changes the list's message where it holds it, and
			// goes in only inside what the list loaded: a revision of an
			// old message the list never loaded (core announces a read's:
			// an Activity row's copy, a Threads root, a refetch) taken in
			// above the oldest loaded would skip the history between at
			// the next load-older, whose cursor is the oldest message. It
			// takes the event's EmitSeq: a row drawing it waits for the
			// mirror to have handled the event (MessageViewState's need)
			switch {
			case ahead && chm.find(ev.Msg.TS) < 0:
				if ev.Type == "message" { // it comes with the window; its sender stopped typing
					delete(chm.typing, ev.Msg.User)
				}
			case ev.Type == "message" || chm.find(ev.Msg.TS) >= 0 || chm.visible(ev.Msg) && chm.inRange(ev.Msg.TS):
				chm.upsert(*ev.Msg, ev.EmitSeq)
				chm.noteLive(ev.Msg.TS, false)
				if ev.Type == "message" {
					delete(chm.typing, ev.Msg.User)
				}
				chm.rev++
				changed = true
			case chm.visible(ev.Msg):
				chm.notePlace(*ev.Msg, ev.EmitSeq) // a load out may hold it
			}
			chm.mu.Unlock()
		}
		if thm != nil {
			// the slice the pane draws takes it where it reaches
			// (thread_load.go)
			thm.mu.Lock()
			if thm.applyThreadMsg(*ev.Msg, ev.EmitSeq, ev.Type == "message") {
				changed = true
			}
			thm.mu.Unlock()
		}
		// A parent update (reply count) also refreshes an open thread's parent.
		if ev.Msg.ThreadTS == "" || ev.Msg.ThreadTS == ev.Msg.TS {
			if _, t2 := hb.models(ev.Channel, ev.Msg.TS); t2 != nil {
				t2.mu.Lock()
				t2.applyThreadMsg(*ev.Msg, ev.EmitSeq, false) // rootMsg, and its row where the slice holds it
				t2.mu.Unlock()
				changed = true
			}
		}
		return changed
	case "sent":
		// A confirmed optimistic send: swap the pending copy (ReplacesTS) for
		// the real message in place; views move the row to the new ts so it
		// isn't re-laid out (no flicker). With a load out the swap is kept
		// for its answer (noteLive), as an event's change is: read before the
		// swap, the answer holds the pending copy core let go, or neither
		// copy, and the list drew that until the next load. A member
		// lookup's answer ("names") reloads the open channel: on
		// msg-latency's busy socket one came as a send was confirmed, and
		// the send drew 0.73 s late, at the next lookup's reload
		// (TestSentAcrossALoad). Slack's views read the one store, where
		// the confirmed message replaced the pending one at once. A thread
		// pane that holds neither copy and doesn't reach Slack's (its slice
		// reloading, or the reply past it) records the swap itself
		// (noteReplace): the answer takes Slack's copy where it holds the
		// pending one or reaches it (TestSentAcrossAThreadLoad).
		if ev.Msg == nil {
			return false
		}
		swap := ev.ReplacesTS != "" && ev.ReplacesTS != ev.Msg.TS
		chm, thm := hb.models(ev.Channel, ev.Msg.ThreadTS)
		for _, m := range []*model{chm, thm} {
			if m == nil {
				continue
			}
			m.mu.Lock()
			held := false
			if swap && m.find(ev.ReplacesTS) >= 0 {
				m.remove(ev.ReplacesTS)
				m.renames = append(m.renames, [2]string{ev.ReplacesTS, ev.Msg.TS})
				held = true
			}
			if m != thm || held || m.find(ev.Msg.TS) >= 0 || m.loaded && m.threadCovers(ev.Msg.TS) {
				m.upsert(*ev.Msg, ev.EmitSeq) // a thread's slice: where it reaches (thread_load.go)
				if swap {
					m.noteLive(ev.ReplacesTS, true)
				}
				m.noteLive(ev.Msg.TS, false)
			} else if swap {
				m.noteReplace(ev.ReplacesTS, *ev.Msg, ev.EmitSeq)
			}
			m.rev++
			m.mu.Unlock()
		}
		// a reply's parent (reply count) arrives as an "update"
		return chm != nil || thm != nil
	case "delete":
		ms := hb.windowsOf(ev.Channel)
		hb.mu.Lock()
		if m := hb.chans[ev.Channel]; m != nil {
			ms = append(ms, m)
		}
		for _, m := range hb.thread {
			if m.ch == ev.Channel {
				ms = append(ms, m)
			}
		}
		hb.mu.Unlock()
		for _, m := range ms {
			m.mu.Lock()
			if m.find(ev.TS) >= 0 {
				m.remove(ev.TS)
				m.rev++
			}
			if m.threadTS != "" && ev.TS == m.threadTS && m.th.root != nil {
				// the root's own delete (a root with no replies, or a
				// tombstone whose last reply went): setMessageDeleted drops
				// rootMsg, so the header links nothing and the ⋮ menu reads
				// no root
				m.th.root = nil
				m.rev++
			}
			m.noteLive(ev.TS, true)
			m.mu.Unlock()
		}
		// a message slug linking to it is "Private message" from now on
		// (its conversion read the message: reconvert)
		re := hb.reconvert(ev)
		return len(ms) > 0 || re
	case "evicted":
		// core trimmed the conversation (or thread) to Slack's message
		// cache budget (core/evict.go): its model drops the same messages,
		// or starts over when the whole history went, and the lists
		// showing it let their rows go (sweepRows)
		chm, thm := hb.models(ev.Channel, ev.ThreadTS)
		m := chm
		if ev.ThreadTS != "" {
			m = thm
		}
		if m == nil {
			return false
		}
		m.mu.Lock()
		if m.threadTS != "" {
			m.evictThread()
		} else {
			m.evict(ev.TS)
		}
		m.mu.Unlock()
		return true
	case "history_changed":
		return hb.historyChanged(ev.Channel, ev.TS)
	case "typing":
		chm, thm := hb.models(ev.Channel, ev.ThreadTS)
		m := chm
		if ev.ThreadTS != "" {
			m = thm
		}
		if m == nil {
			return false
		}
		m.mu.Lock()
		m.typing[ev.UserID] = typingEntry{name: ev.Name, at: time.Now()}
		m.rev++
		m.mu.Unlock()
		// the list's next sync reads it; nothing it draws shows typing
		// (the composer's typing line has its own hub, composer/typing.go)
		return false
	case "presence":
		// No row draws presence: redrawing every list for it drew nothing
		// new, many times a second on a busy workspace's socket (Karim
		// 2026-11-14)
		return false
	case "emoji_changed":
		// and the statuses beside the senders' names, resolved with the
		// rows' senders: read again when the rows next draw. A whole map
		// (emoji.list: no names) draws them now; one new emoji, which a
		// busy workspace adds all day, redraws only a list it changed
		hb.mu.Lock()
		hb.userRv++
		hb.mu.Unlock()
		return hb.reconvert(ev) || ev.Name == "" && len(ev.Users) == 0
	case "canvas", "list", "list_record_info", "experiments":
		// a canvas's or a list's content, the
		// experiment groups (a huddle's sentence, the emoji set): the
		// messages whose Doc read it are converted again (reconvert),
		// and only a list that changed redraws
		return hb.reconvert(ev)
	case "user", "prefs", "names", "members_evicted":
		// user: a profile change, for a member a list drew in its latest
		// frame (drawsMember); another draws nowhere now, and a row that
		// wants one it doesn't hold draws the unknown stub until its
		// fetch's "names" redraws it. names: core
		// fetched members (and names) a lookup missed, an evicted
		// member's among them (store/members.go): the rows that drew them
		// unknown resolve again. members_evicted: the members cache let
		// some go, and the rows read their members again, as Slack's
		// re-render on bulkRemoveMembersById (one that still draws an
		// evicted member asks for it)
		// Each also converts again the messages whose Doc names one of
		// the members (reconvert), drawn or not: a file's uploader, a
		// huddle's people, a message slug's author aren't the rows'
		// senders, so drawsMember never saw them read
		re := hb.reconvert(ev)
		if ev.Type == "user" && !hb.drawsMember(ev) {
			// not on screen now: nothing to draw, but a row that drew the
			// member before (one scrolled away, a list left open in
			// another conversation) resolved it then and keeps what it
			// resolved until usersRev moves, so it must move for any
			// member a row has read (Karim, α.143: a thread broadcast kept
			// a sender's old picture beside a newer message with the new
			// one). The rows read it again when they next draw.
			if hb.readMember(ev) {
				hb.mu.Lock()
				hb.userRv++
				hb.mu.Unlock()
			}
			return re
		}
		hb.mu.Lock()
		hb.userRv++
		hb.mu.Unlock()
		return true
	case "conv", "conv_removed", "tabs":
		// a channel's name, icon, membership or tabs: the messages whose
		// Doc names it (a channel mention, a message slug's "in #x", a
		// tab slug) are converted again
		return hb.reconvert(ev)
	case "auth_failed":
		// core: the session is gone (signed out, token revoked). Stop
		// loading anything until the connection is back or Retry.
		hb.authFailed.Store(true)
		return true
	case "history_caught_up":
		// core read the channel's window forward from the end it had at
		// a slow connect (core reached_end.go): the list loads it again
		hb.mu.Lock()
		m := hb.chans[ev.Channel]
		hb.mu.Unlock()
		if m == nil {
			return false
		}
		m.mu.Lock()
		m.fetched, m.refreshQ = time.Time{}, true
		m.caughtUp = m.loading
		m.rev++
		m.mu.Unlock()
		return true
	case "resync", "connection", "poll":
		if ev.Type == "connection" && ev.Connected {
			hb.authFailed.Store(false)
		}
		hb.mu.Lock()
		var ms []*model
		for _, m := range hb.chans {
			ms = append(ms, m)
		}
		for _, m := range hb.thread {
			ms = append(ms, m)
		}
		hb.mu.Unlock()
		for _, m := range ms {
			m.mu.Lock()
			m.fetched = time.Time{}
			if ev.Type == "connection" && ev.Connected {
				m.retryNow = m.loading
				m.fails, m.retryAt, m.olderFails, m.olderRetryAt = 0, time.Time{}, 0, time.Time{}
				if !ev.Fast {
					m.th.newerFails, m.th.newerRetryAt = 0, time.Time{}
					m.staleThreadEnd() // the slow connect's reset, as core's store made it (thread_load.go)
				}
			}
			m.refreshQ = true
			m.rev++
			m.mu.Unlock()
		}
		return true
	}
	return false
}

// reconvert converts again the messages whose Doc read a member or a
// conversation ev changed (core.RefsChanged, the ids each conversion
// recorded in Message.Refs), and only those: a profile change on a busy
// workspace converted nothing before, and every message's names stayed as
// they were until the model reloaded. Each model holding one takes the new
// Doc and keeps the rest of its copy, as a reaction change does
// (applyReactions): the store's copy can be another conversation's.
func (hb *hub) reconvert(ev core.Event) bool {
	c := core.RefsChanged(ev)
	if c.Empty() || hb.app == nil {
		return false
	}
	hb.mu.Lock()
	ms := make([]*model, 0, len(hb.chans)+len(hb.thread)+len(hb.wins))
	for _, m := range hb.chans {
		ms = append(ms, m)
	}
	for _, m := range hb.thread {
		ms = append(ms, m)
	}
	for m := range hb.wins {
		ms = append(ms, m)
	}
	hb.mu.Unlock()
	return hb.reconvertIn(ms, c)
}

// reconvertIn is reconvert over the models ms. Each conversion is
// StoredMessage's, whose reads don't count as a view's: a message
// converted again for a name in it touched the members it names, so their
// next profile change looked drawn (drawsMember) and every list redrew.
// reconvRead, tests only, runs after reconvertIn read a message from the
// store and before it writes the conversion to the model.
var reconvRead atomic.Pointer[func(m *model, ts string)]

func (hb *hub) reconvertIn(ms []*model, c core.RefChange) bool {
	hb.reconvMu.Lock()
	defer hb.reconvMu.Unlock()
	type key struct{ ch, ts string }
	var fresh map[key]*core.Message // converted once for every model holding it
	changed := false
	for _, m := range ms {
		m.mu.Lock()
		if m.loading || m.older || m.newer {
			m.reconv = mergeRefChange(m.reconv, c) // its answer may be older than c
		}
		type staleEnt struct {
			ts     string
			blocks []richtext.Block // the entry's Doc when it was found to read c
		}
		var stale []staleEnt
		for i := range m.msgs {
			if m.msgs[i].m.Refs.Reads(c) {
				stale = append(stale, staleEnt{m.msgs[i].m.TS, m.msgs[i].m.Doc.Blocks})
			}
		}
		m.mu.Unlock()
		for _, st := range stale {
			k := key{m.ch, st.ts}
			f, seen := fresh[k]
			if !seen {
				if v, ok := hb.app.StoredMessage(m.ch, st.ts); ok {
					f = &v
				}
				if fresh == nil {
					fresh = map[key]*core.Message{}
				}
				fresh[k] = f
			}
			if f == nil {
				continue // the store let it go: the next load converts it
			}
			if hook := reconvRead.Load(); hook != nil {
				(*hook)(m, st.ts)
			}
			m.mu.Lock()
			// an entry whose Doc hub.run replaced meanwhile (an update,
			// converted with what is there now) keeps what it got: this
			// conversion read the store before it, and wrote the revision
			// before's Doc over the update (a vote's count going back). One
			// that only moved otherwise (a reaction) takes it: skipped, its
			// Doc kept the old name for good
			if i := m.find(st.ts); i >= 0 && sameSlice(m.msgs[i].m.Doc.Blocks, st.blocks) {
				msg := m.msgs[i].m
				if takeConverted(&msg, f) {
					m.msgs[i] = entry{m: msg, rev: m.bump(), seq: m.msgs[i].seq} // converted again: the same message
					m.rev++
					changed = true
				}
			}
			m.mu.Unlock()
		}
	}
	return changed
}

// takeConverted gives msg what a conversion of the message again made of
// what it read: its Doc and refs, a bot sender's name and picture (the
// bot's, resolved since), the reactions' emoji (an emoji added since);
// the rest of msg (another conversation's copy may differ: a thread
// pane's root) stays. It reports whether anything changed.
func takeConverted(msg, f *core.Message) bool {
	changed := false
	if !reflect.DeepEqual(msg.Doc, f.Doc) || !reflect.DeepEqual(msg.Refs, f.Refs) {
		msg.Doc, msg.Refs = f.Doc, f.Refs
		changed = true
	}
	if msg.IsBot && (msg.Name != f.Name || msg.Avatar != f.Avatar) {
		msg.Name, msg.Avatar = f.Name, f.Avatar
		changed = true
	}
	copied := false
	for i := range msg.Reactions {
		for _, fr := range f.Reactions {
			if fr.Name != msg.Reactions[i].Name || fr.URL == msg.Reactions[i].URL {
				continue
			}
			if !copied { // not the slice other copies share
				msg.Reactions = append([]core.Reaction(nil), msg.Reactions...)
				copied = true
			}
			msg.Reactions[i].URL = fr.URL
			changed = true
		}
	}
	return changed
}

// mergeEmojiRefs is a and b's names together, in a slice of its own: a
// reaction's emoji joins what the message read, so a change to it (an
// alias's target added, its picture replaced) reaches the pill.
func mergeEmojiRefs(a, b []string) []string {
	out := append([]string(nil), a...)
	for _, n := range b {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// mergeRefChange is a and b together.
func mergeRefChange(a, b core.RefChange) core.RefChange {
	return core.RefChange{Members: append(a.Members, b.Members...), Channels: append(a.Channels, b.Channels...),
		Files: append(a.Files, b.Files...), Bots: append(a.Bots, b.Bots...), Emoji: append(a.Emoji, b.Emoji...), Groups: append(a.Groups, b.Groups...),
		Messages: append(a.Messages, b.Messages...), AnyMember: a.AnyMember || b.AnyMember, All: a.All || b.All}
}

// applyReactions is a reaction change: each model holding the message
// takes its reactions and keeps the rest of its copy (Slack's reactions
// reducer), so the thread pane's root, loaded by conversations.replies,
// isn't swapped for the channel timeline's copy. A model without the
// message gains nothing.
func (hb *hub) applyReactions(ev core.Event) bool {
	ts := ev.Msg.TS
	ms := hb.windowsOf(ev.Channel) // a window's messages take reactions too
	hb.mu.Lock()
	if m := hb.chans[ev.Channel]; m != nil {
		ms = append(ms, m)
	}
	for _, m := range hb.thread {
		if m.ch == ev.Channel {
			ms = append(ms, m)
		}
	}
	hb.mu.Unlock()
	changed := false
	for _, m := range ms {
		m.mu.Lock()
		if i := m.find(ts); i >= 0 {
			msg := m.msgs[i].m
			msg.Reactions, msg.Refs.Emoji = ev.Msg.Reactions, mergeEmojiRefs(msg.Refs.Emoji, ev.Msg.Refs.Emoji)
			m.msgs[i] = entry{m: msg, rev: m.bump(), seq: ev.EmitSeq}
			m.rev++
			changed = true
		}
		// a load out: its answer takes the reactions over its own copy
		// (keepLive), held here or not
		m.noteReact(ev.Msg, ev.EmitSeq)
		m.mu.Unlock()
	}
	return changed
}

func (hb *hub) usersRev() uint64 {
	hb.mu.Lock()
	defer hb.mu.Unlock()
	return hb.userRv
}

// snapshot copies the model's visible state if it changed since rev.
type snap struct {
	msgs     []entry
	hasMore  bool
	lastRead string
	loaded   bool
	loading  bool
	older    bool
	err      error
	typing   []string
	rev      uint64
	refresh  bool
	renames  [][2]string
	jump     string
	// newestMissing is Slack's reachedEnd === false: the list shows a
	// window that stops short of the newest message (ArchivesBanner's
	// "Latest messages"), the one around a jump's message (loadWindow).
	newestMissing bool
	around        string // the window's load is out for this message
	newer         bool   // loading the page after the window
	merged        bool   // the window met the newest messages: the list goes back to them
	// th is a thread model's slice as it was (thread_load.go)
	th threadState
}

func (m *model) snapshot(dst *snap) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rev == dst.rev && dst.rev != 0 {
		return false
	}
	dst.msgs = append(dst.msgs[:0], m.msgs...)
	dst.hasMore, dst.lastRead, dst.loaded, dst.loading, dst.older, dst.err = m.hasMore, m.lastRead, m.loaded, m.loading, m.older, m.err
	dst.newestMissing, dst.around, dst.newer, dst.merged = m.newestMissing, m.around, m.newer, m.merged
	dst.th = m.th
	dst.typing = dst.typing[:0]
	now := time.Now()
	for id, t := range m.typing {
		if now.Sub(t.at) > 6*time.Second {
			delete(m.typing, id)
			continue
		}
		dst.typing = append(dst.typing, t.name)
	}
	sort.Strings(dst.typing)
	dst.rev = m.rev
	if dst.rev == 0 {
		dst.rev = 1
		m.rev = 1
	}
	dst.refresh = m.refreshQ
	m.refreshQ = false
	dst.renames = append(dst.renames[:0], m.renames...)
	m.renames = m.renames[:0]
	dst.jump, m.jump = m.jump, ""
	return true
}

// mutate applies f to the message ts (optimistic local changes).
func (m *model) mutate(ts string, f func(*core.Message)) {
	m.mu.Lock()
	if i := m.find(ts); i >= 0 {
		f(&m.msgs[i].m)
		m.msgs[i].rev = m.bump()
		m.rev++
	}
	m.mu.Unlock()
}
