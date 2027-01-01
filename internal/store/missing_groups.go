package store

import (
	"regexp"

	"github.com/some-du6e/clack/internal/slack"
)

// User groups the store doesn't hold. Slack's getUserGroupById
// (client-boot rLUS) hands an id its store misses to an
// UnknownFetchManager (0mwJ), which asks flannel's usergroups/info for it
// and keeps what flannel doesn't know as a non-existent stub. Here every
// name lookup that misses (Store.UsergroupName) records its id; core's
// groupLoop asks. Nothing is asked for before the group list is in
// (usergroups.list or meta.json's): until then every group is a miss.
//
// Lock order: Store.mu, then groupMu.

type groupMiss uint8

const (
	groupWaiting groupMiss = iota + 1 // asked for at the next lookup, reconnect or opening
	groupAsked                        // queued, or its request is out
	groupGone                         // flannel doesn't know it
)

// maxMissedGroups bounds the ids kept, and so what a slow reconnect asks
// for again.
const maxMissedGroups = 1000

// missedGroups is the missed ids' state (Store.groupMu).
type missedGroups struct {
	open   bool
	ids    map[string]groupMiss
	queue  []string
	notify chan struct{}
	epoch  int // slow reconnects so far (RetryMissingUsergroups)
}

func (m *missedGroups) initLocked() {
	if m.notify == nil {
		m.notify = make(chan struct{}, 1)
	}
	if m.ids == nil {
		m.ids = map[string]groupMiss{}
	}
}

func (m *missedGroups) askLocked(id string) {
	m.ids[id] = groupAsked
	m.queue = append(m.queue, id)
	select {
	case m.notify <- struct{}{}:
	default:
	}
}

// askWaitingLocked queues the waiting ids, and with gone the non-existent
// ones, that known still lacks.
func (m *missedGroups) askWaitingLocked(known map[string]string, gone bool) {
	for id, st := range m.ids {
		if _, ok := known[id]; ok {
			delete(m.ids, id)
			continue
		}
		if st == groupAsked || st == groupGone && !gone {
			continue
		}
		if m.open {
			m.askLocked(id)
		} else {
			m.ids[id] = groupWaiting
		}
	}
}

// usergroupIDRe is looksLikeUserGroupId (client-boot emAa).
var usergroupIDRe = regexp.MustCompile(`^S[A-Za-z0-9]{8,}$`)

// noteMissingUsergroup records an id UsergroupName couldn't name.
func (s *Store) noteMissingUsergroup(id string) {
	if !usergroupIDRe.MatchString(id) {
		return
	}
	s.groupMu.Lock()
	defer s.groupMu.Unlock()
	m := &s.missedGroups
	m.initLocked()
	switch st := m.ids[id]; {
	case st == groupAsked, st == groupGone, st == groupWaiting && !m.open:
		return
	case st == 0 && len(m.ids) >= maxMissedGroups:
		return
	}
	if !m.open {
		m.ids[id] = groupWaiting
		return
	}
	m.askLocked(id)
}

// openGroupLookupsLocked lets missed groups be asked for, and asks for
// what was missed before and still is. The caller holds s.mu.
func (s *Store) openGroupLookupsLocked() {
	s.groupMu.Lock()
	defer s.groupMu.Unlock()
	s.missedGroups.initLocked()
	s.missedGroups.open = true
	s.missedGroups.askWaitingLocked(s.Usergroups, false)
}

// OpenGroupLookups is SetUsergroups' opening for a usergroups.list that
// failed: the groups on screen are asked for one by one then.
func (s *Store) OpenGroupLookups() {
	s.mu.RLock()
	defer s.mu.RUnlock()
	s.openGroupLookupsLocked()
}

// closeGroupLookups stops asking and forgets every id (TrimForBackground).
func (s *Store) closeGroupLookups() {
	s.groupMu.Lock()
	m := &s.missedGroups
	m.open, m.ids, m.queue = false, nil, nil
	s.groupMu.Unlock()
}

// RetryMissingUsergroups asks again for every group still missing, the
// non-existent ones too: after a slow reconnect any of them may have been
// made while the socket was down.
func (s *Store) RetryMissingUsergroups() {
	s.mu.RLock()
	defer s.mu.RUnlock()
	s.groupMu.Lock()
	defer s.groupMu.Unlock()
	s.missedGroups.initLocked()
	s.missedGroups.epoch++
	s.missedGroups.askWaitingLocked(s.Usergroups, true)
}

// MissingUsergroupsNotify fires (coalesced) when ids were queued.
func (s *Store) MissingUsergroupsNotify() <-chan struct{} {
	s.groupMu.Lock()
	defer s.groupMu.Unlock()
	s.missedGroups.initLocked()
	return s.missedGroups.notify
}

// TakeMissingUsergroups returns and clears the queued ids. epoch goes back
// to ForgetMissingUsergroups and PutFetchedUsergroups.
func (s *Store) TakeMissingUsergroups() (ids []string, epoch int) {
	s.groupMu.Lock()
	defer s.groupMu.Unlock()
	m := &s.missedGroups
	for _, id := range m.queue {
		if m.ids[id] == groupAsked { // not stored by an event since
			ids = append(ids, id)
		}
	}
	m.queue = nil
	return ids, m.epoch
}

// ForgetMissingUsergroups lets ids whose request failed be asked for
// again, at the next lookup; at once when the request is from before a
// slow reconnect, whose retry skipped it.
func (s *Store) ForgetMissingUsergroups(epoch int, ids ...string) {
	s.groupMu.Lock()
	defer s.groupMu.Unlock()
	m := &s.missedGroups
	for _, id := range ids {
		if m.ids[id] != groupAsked {
			continue
		}
		if m.open && epoch != m.epoch {
			m.askLocked(id)
		} else {
			m.ids[id] = groupWaiting
		}
	}
}

// FetchedUsergroup is a usergroups/info result: the group and its default
// channels.
type FetchedUsergroup struct {
	slack.Usergroup
	Channels []string
}

// PutFetchedUsergroups installs usergroups/info's answer for asked; the
// ids it lacks don't exist. A group the socket stored while the request
// was out stays as the socket left it. changed are the ids whose mentions
// draw otherwise now: the named ones and the non-existent.
func (s *Store) PutFetchedUsergroups(epoch int, asked []string, got map[string]FetchedUsergroup) (changed []string) {
	for _, id := range asked {
		g, found := got[id]
		found = found && g.Handle != ""
		s.groupMu.Lock()
		m := &s.missedGroups
		if !m.open { // trimmed for the background meanwhile
			s.groupMu.Unlock()
			return nil
		}
		if m.ids[id] != groupAsked {
			s.groupMu.Unlock()
			continue
		}
		switch {
		case found:
		case epoch != m.epoch:
			m.askLocked(id)
		default:
			m.ids[id] = groupGone
			changed = append(changed, id)
		}
		s.groupMu.Unlock()
		if found {
			s.PutUsergroup(g.Usergroup) // forgets the miss
			s.SetGroupChannels(id, g.Channels)
			changed = append(changed, id)
		}
	}
	return changed
}

// usergroupStored forgets that id was missing.
func (s *Store) usergroupStored(id string) {
	s.groupMu.Lock()
	delete(s.missedGroups.ids, id)
	s.groupMu.Unlock()
}

// UsergroupMiss is group id's state for a mention of it: unknown while the
// store can't name it and the lookup is due or out, gone once flannel
// didn't know it (Slack's isUnknown and isNonExistent stubs). Both are
// false for a group the store names and for what isn't a group's id. A
// mention reads it as it draws, which asks again for one whose request
// failed, as Slack's getUserGroupById does on each render.
func (s *Store) UsergroupMiss(id string) (unknown, gone bool) {
	s.mu.RLock()
	_, ok := s.Usergroups[id]
	s.mu.RUnlock()
	if ok || !usergroupIDRe.MatchString(id) {
		return false, false
	}
	s.groupMu.Lock()
	defer s.groupMu.Unlock()
	m := &s.missedGroups
	switch st := m.ids[id]; {
	case st == groupGone:
		return false, true
	case st == groupWaiting && m.open:
		m.askLocked(id)
	}
	return true, false
}
