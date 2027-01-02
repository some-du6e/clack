package core

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// What changed on another device while the socket was down, after a slow
// reconnect (the gateway replays nothing then). Slack's
// provisionallyConnectedSideEffectHandler (boot-render) runs
// refreshClientData with reason "slow-reconnect": client.channels names the
// viewer's conversations, the open DMs, the sections and the stars in one
// answer, client.init carries the prefs, and loadFrecencyPrefs follows.
// Clack sends client.channels, users.prefs.get (client.init's prefs are a
// subset of it) and the frecency read. client.counts is
// refreshCountsAfterGap's, the drafts and huddles are the UI's.
//
// client.channels sends whole objects only for conversations changed since
// min_channel_updated and ids for the rest, so its size follows what
// changed. What the answer says is merged at the store journal's position
// when it was asked for: anything heard on the socket or done here since is
// newer and stays. Nothing is announced for what didn't change.

const (
	// catchUpEvery is the least time between two rereads' starts: a
	// connection that keeps dropping brings one reread per catchUpEvery.
	catchUpEvery = 10 * time.Second
	// catchUpRetry is the wait before a reread that failed is tried again,
	// once; then it waits for the next slow reconnect.
	catchUpRetry = 30 * time.Second
)

// maxCatchUpEvents bounds the conversations announced one by one; the
// sidebar takes the rest from its snapshot.
const maxCatchUpEvents = 300

type catchUpState struct {
	mu      sync.Mutex
	running bool
	last    time.Time // the last reread's start, wall clock (a sleep counts)
	again   bool      // a slow reconnect came while one ran
	// minUpdated is Slack's minChannelUpdated: the newest updated among the
	// conversations seen, less a minute (ms; 0: ask for all whole).
	minUpdated int64
	// every and retry are catchUpEvery and catchUpRetry unless a test set them
	every, retry time.Duration
}

// sawChannelsUpdated moves minUpdated (maybeUpdateMinChannelUpdated).
func (a *App) sawChannelsUpdated(newest int64) {
	st := &a.catchup
	st.mu.Lock()
	st.minUpdated = max(st.minUpdated, newest-60_000)
	st.mu.Unlock()
}

// catchUpLists rereads the lists in the background: one reread at a time,
// and one more after it when another slow reconnect came meanwhile.
func (a *App) catchUpLists() {
	st := &a.catchup
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.running {
		st.again = true
		return
	}
	st.running = true
	go a.catchUpLoop()
}

func (a *App) catchUpLoop() {
	st := &a.catchup
	retried := false
	st.mu.Lock()
	every, retry := cmp.Or(st.every, catchUpEvery), cmp.Or(st.retry, catchUpRetry)
	st.mu.Unlock()
	wait := time.Duration(0)
	for {
		st.mu.Lock()
		if !st.last.IsZero() {
			// the clock may have been set back: never more than every
			wait = max(wait, min(every-time.Now().Round(0).Sub(st.last), every))
		}
		st.mu.Unlock()
		select {
		case <-a.bg.Done():
			return
		case <-time.After(wait):
		}
		st.mu.Lock()
		st.again, st.last = false, time.Now().Round(0)
		st.mu.Unlock()
		ok := a.catchUpOnce(a.bg)
		st.mu.Lock()
		switch {
		case st.again:
			retried, wait = false, 0
		case !ok && !retried:
			retried, wait = true, retry
		default:
			st.running = false
			st.mu.Unlock()
			return
		}
		st.mu.Unlock()
	}
}

// catchUpOnce is one reread. It reports whether both answers came whole.
func (a *App) catchUpOnce(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	prefsOK := make(chan bool, 1)
	go func() { prefsOK <- a.catchUpPrefs(ctx) }()
	ok := a.catchUpChannels(ctx)
	return <-prefsOK && ok
}

// catchUpChannels rereads the conversations, the open DMs, the sections and
// the stars.
func (a *App) catchUpChannels(ctx context.Context) bool {
	a.catchup.mu.Lock()
	minUpdated := a.catchup.minUpdated
	a.catchup.mu.Unlock()
	since := a.S.Seq()
	r, err := a.C.ClientChannels(ctx, minUpdated, "slow-reconnect")
	if err != nil {
		log.Printf("catch-up: client.channels: %v", err)
		if ctx.Err() == nil && !slack.Unreachable(err) && !errors.Is(err, slack.RateLimited) {
			a.refreshSections(ctx) // the sections have a call of their own
		}
		return false
	}
	if len(r.Convs)+len(r.Unchanged) == 0 { // the viewer is always in something
		log.Printf("catch-up: client.channels listed no conversation")
		return false
	}
	listed := make(map[string]bool, len(r.Convs)+len(r.Unchanged))
	convs := make([]slack.Conversation, 0, len(r.Convs))
	for _, c := range r.Convs {
		if c.IsArchived && !c.IsIM && !c.IsMPIM { // as Client.Conversations: no row
			continue
		}
		listed[c.ID] = true
		convs = append(convs, c)
	}
	// joined meanwhile, the channel itself unchanged: only its id comes
	var unknown []string
	for _, id := range r.Unchanged {
		listed[id] = true
		if _, ok := a.S.Conv(id); ok {
			continue
		}
		if c, ok := a.S.ExtConv(id); ok && c.IsArchived && !c.IsIM && !c.IsMPIM {
			continue // still archived: unarchiving moves its updated, and it comes whole
		}
		unknown = append(unknown, id)
	}
	if len(unknown) > 0 {
		for _, c := range a.fetchConvs(ctx, unknown, nil) {
			if c.IsArchived && !c.IsIM && !c.IsMPIM {
				a.S.PutExtConv(c) // not looked up at every reconnect
				continue
			}
			c.IsMember = c.IsMember || !c.IsIM && !c.IsMPIM
			convs = append(convs, c)
		}
	}
	gone, whole := a.catchUpGone(ctx, listed)

	// the people of the DMs that get a row, so it comes with its name
	var people []string
	for _, c := range convs {
		if _, held := a.S.Conv(c.ID); !held && c.IsIM && r.Open[c.ID] {
			people = append(people, c.User)
		}
	}
	a.EnsureUsers(ctx, people)

	changed, tabs, skipped := a.S.MergeConvsSince(convs, since)
	var left []string
	for id, archived := range gone {
		if c, ok := a.S.DropConvSince(id, since); ok {
			a.membershipDropped(id, c, true, archived)
			a.forgetCodeChannelClosed(id)
			left = append(left, id)
		}
	}
	slices.Sort(left)
	sidebar := a.setSidebarDMsSince(a.catchUpDMs(r, since), since)
	if r.Sections != nil {
		a.S.RLock()
		same := sameSections(a.S.Sections, r.Sections)
		a.S.RUnlock()
		if !same && a.S.SetSectionsSince(r.Sections, since) {
			sidebar = true
		}
	}
	if r.Sections == nil { // not in the answer: their own call
		a.refreshSections(ctx)
	}
	if r.HasStars && a.setStarsSince(r.Starred, since) {
		sidebar = true
	}
	if whole && skipped == 0 {
		a.sawChannelsUpdated(r.Updated)
	}

	for i, id := range changed {
		if i == maxCatchUpEvents {
			sidebar = true
			break
		}
		if c, ok := a.Conv(id); ok {
			a.emit(Event{Type: "conv", Channel: id, Conv: &c})
		}
	}
	for _, id := range left {
		a.emit(Event{Type: "conv_removed", Channel: id})
	}
	for _, id := range tabs {
		a.emit(Event{Type: "tabs", Channel: id})
	}
	if sidebar {
		a.emit(Event{Type: "sidebar_changed"})
	}
	if a.bgMode.Load() && (sidebar || len(changed)+len(left) > 0) {
		a.emit(Event{Type: "counts"}) // what a parked workspace's unread summary follows
	}
	if sidebar || len(changed)+len(left)+len(tabs) > 0 {
		log.Printf("catch-up: %d conversations new or changed, %d left, %d tab bars, sidebar %v", len(changed), len(left), len(tabs), sidebar)
	}
	return whole
}

// catchUpGone is the channels the store has the viewer in and the answer
// doesn't list, each with whether it is archived. The edge cache is asked
// about them first: it says which were archived rather than left, and one
// it still has the viewer in stays. whole is false when it didn't answer;
// then none of them go.
func (a *App) catchUpGone(ctx context.Context, listed map[string]bool) (gone map[string]bool, whole bool) {
	var ids []string
	a.S.RLock()
	for id, c := range a.S.Convs {
		// a canvas's or list's conversation isn't in the list
		if !listed[id] && c.IsMember && !c.IsIM && !c.IsMPIM && !IsFileChannel(c) {
			ids = append(ids, id)
		}
	}
	a.S.RUnlock()
	slices.Sort(ids)
	gone = make(map[string]bool, len(ids))
	for batch := range slices.Chunk(ids, 100) {
		up := make(map[string]int, len(batch))
		for _, id := range batch {
			up[id] = 0
		}
		var r struct {
			Results []slack.Conversation `json:"results"`
			Member  []string             `json:"member_channels"`
		}
		if err := a.C.Edge(ctx, "channels/info", map[string]any{"check_membership": true, "updated_ids": up}, &r); err != nil {
			log.Printf("catch-up: edge channels/info (%d ids): %v", len(batch), err)
			return nil, false
		}
		for _, id := range batch {
			gone[id] = false
		}
		for _, c := range r.Results {
			if _, asked := gone[c.ID]; !asked {
				continue
			}
			if c.IsArchived {
				gone[c.ID] = true
			} else if slices.Contains(r.Member, c.ID) {
				delete(gone, c.ID)
			}
		}
	}
	return gone, true
}

// catchUpDMs is the answer's open flags for every DM the store holds. One
// the answer leaves out is closed (getUnknownClosableChannels), except a
// group DM when the answer says it left some out. One that got a message
// after the answer was asked for stays open: the message opened it.
func (a *App) catchUpDMs(r *slack.ClientChannels, since uint64) []slack.SidebarDM {
	named := make(map[string]bool, len(r.Convs)+len(r.Unchanged))
	for _, c := range r.Convs {
		named[c.ID] = true
	}
	for _, id := range r.Unchanged {
		named[id] = true
	}
	var dms []slack.SidebarDM
	a.S.RLock()
	for id, c := range a.S.Convs {
		if c.IsIM || c.IsMPIM {
			dms = append(dms, slack.SidebarDM{ID: id, User: c.User, IsIM: c.IsIM, IsMPIM: c.IsMPIM, IsOpen: r.Open[id]})
		}
	}
	a.S.RUnlock()
	held := make(map[string]bool, len(dms))
	for i, d := range dms {
		held[d.ID] = true
		if !d.IsOpen && (r.MoreMPDMs && d.IsMPIM && !named[d.ID] || a.S.MessageHeardSince(d.ID, since)) {
			dms[i].IsOpen = a.dmOpen(d.ID)
		}
	}
	a.mu.Lock()
	for id := range a.dms.open { // sidebar.dms named it, the store doesn't hold it
		if !held[id] {
			dms = append(dms, slack.SidebarDM{ID: id, IsOpen: r.Open[id]})
		}
	}
	a.mu.Unlock()
	return dms
}

// setStarsSince installs the starred conversations of an answer asked for
// at journal position since, but for the ones starred or unstarred after
// it. It reports whether that changed any.
func (a *App) setStarsSince(ids []string, since uint64) bool {
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, at := range a.starWrote {
		if at <= since {
			continue
		}
		if a.starred[id] {
			set[id] = true
		} else {
			delete(set, id)
		}
	}
	changed := len(set) != len(a.starred)
	for id := range set {
		changed = changed || !a.starred[id]
	}
	if changed {
		a.starred = set
	}
	a.starsOK = true
	return changed
}

// sameSections compares section lists by what the sidebar reads of them.
func sameSections(a, b []slack.Section) bool {
	return slices.EqualFunc(a, b, func(x, y slack.Section) bool {
		return x.ID == y.ID && x.Name == y.Name && x.Type == y.Type && x.Emoji == y.Emoji && x.Next == y.Next &&
			x.IsRedacted == y.IsRedacted && slices.Equal(x.ChannelIDsPage.ChannelIDs, y.ChannelIDsPage.ChannelIDs)
	})
}

// ---- prefs ----

// prefNotifications holds the mutes.
const prefNotifications = "all_notifications_prefs"

// catchUpPrefs rereads the account's prefs, the mutes among them.
func (a *App) catchUpPrefs(ctx context.Context) bool {
	since := a.S.Seq()
	raw, err := a.C.Prefs(ctx)
	if err != nil || len(raw) == 0 {
		log.Printf("catch-up: users.prefs.get (%d prefs): %v", len(raw), err)
		return false
	}
	if a.installPrefsSince(raw, since) {
		p := a.Prefs()
		a.emit(Event{Type: "prefs", Prefs: &p})
		if a.bgMode.Load() {
			a.emit(Event{Type: "counts"}) // the mutes count in its unread summary
		}
	}
	if err := a.LoadFrecencyPrefs(ctx); err != nil {
		log.Printf("catch-up: frecency: %v", err)
	}
	return true
}

// installPrefsSince is installPrefs for a map asked for at journal position
// since: the prefs changed after it keep their value. It reports whether
// anything a prefs event is for changed; the emoji and search histories,
// which their readers look up as they draw, aren't.
func (a *App) installPrefsSince(raw map[string]json.RawMessage, since uint64) bool {
	recents := a.RecentsReadEnabled()
	a.prefsMu.Lock()
	a.S.RLock()
	old := a.S.RawPrefs
	a.S.RUnlock()
	keep := func(k string) {
		if v, ok := old[k]; ok {
			raw[k] = v
		} else {
			delete(raw, k)
		}
	}
	for k, at := range a.prefWrote {
		if at > since {
			keep(k)
		}
	}
	if !recents {
		keep(prefRecents) // this session's own
	}
	a.sectionCollapsePending(old, raw)
	keepFrecency(old, raw)
	any, loud, rec := false, false, false
	diff := func(k string) {
		any = true
		switch k {
		case prefRecents:
			rec = true
		case prefEmojiUse, prefFrecency, "frecency_jumper", "frecency_ent_jumper": // the last is frecency's own copy on Grid
		default:
			loud = true
		}
	}
	for k, v := range raw {
		if o, ok := old[k]; !ok || !store.SameJSON(o, v) {
			diff(k)
		}
	}
	for k := range old {
		if _, ok := raw[k]; !ok {
			diff(k)
		}
	}
	if !any {
		a.prefsMu.Unlock()
		return false
	}
	exp := a.installPrefsLocked(raw)
	a.prefsMu.Unlock()
	if rec {
		a.bumpRecents()
	}
	if exp {
		a.expandablesPrefsChanged()
	}
	return loud
}

// notePrefWrite moves the journal for prefs set here or heard on the
// socket, their value new or not. prefsMu is held.
func (a *App) notePrefWrite(k string) {
	if a.prefWrote == nil {
		a.prefWrote = map[string]uint64{}
	}
	a.prefWrote[k] = a.S.NextSeq()
}

// notePrefWrites is notePrefWrite for the prefs an install changes.
func (a *App) notePrefWrites(old, raw map[string]json.RawMessage) {
	for k, v := range raw {
		if !bytes.Equal(old[k], v) {
			a.notePrefWrite(k)
		}
	}
	for k := range old {
		if _, ok := raw[k]; !ok {
			a.notePrefWrite(k)
		}
	}
}
