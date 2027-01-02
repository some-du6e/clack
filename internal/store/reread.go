package store

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"

	"github.com/some-du6e/clack/internal/slack"
)

// Merging a conversation list read again in a running session (core's
// catch-up after a slow reconnect) with what the store holds. Unlike
// Boot's list, most of it changed nothing, so each conversation is compared
// first: one that says nothing new keeps its stored copy, and nothing is
// announced for it.

// NoteConvHeard records that the socket said something about conversation
// id (joined, renamed, unarchived) whose lookup is still to come: a list
// requested before it neither replaces nor drops the conversation.
func (s *Store) NoteConvHeard(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.jr.heard == nil {
		s.jr.heard = map[string]uint64{}
	}
	s.jr.heard[id] = s.jr.seq.Add(1)
}

func (s *Store) noteConvPutLocked(id string) {
	if s.jr.puts == nil {
		s.jr.puts = map[string]uint64{}
	}
	s.jr.puts[id] = s.jr.seq.Add(1)
}

// convMovedLocked reports whether this session changed conversation id, or
// heard of a change, after since. A copy merely read after since (the open
// channel's conversations.info) doesn't count: it says nothing of a leave.
func (s *Store) convMovedLocked(id string, since uint64) bool {
	return s.jr.convs[id] > since || s.jr.heard[id] > since
}

// MergeConvsSince installs conversations of a list requested at journal
// position since. It reports the ones it added or changed, the ones whose
// tabs changed, and how many it left because something newer than
// the list touched them.
func (s *Store) MergeConvsSince(cs []slack.Conversation, since uint64) (changed, tabs []string, skipped int) {
	// compared outside the lock: the frame reads the store under it
	olds := make([]*slack.Conversation, len(cs))
	s.mu.RLock()
	for i := range cs {
		olds[i] = s.Convs[cs[i].ID]
	}
	s.mu.RUnlock()
	type res struct {
		c    slack.Conversation
		diff convDiff
	}
	merged := make([]res, len(cs))
	for i := range cs {
		merged[i].c, merged[i].diff = mergeConv(olds[i], cs[i])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range cs {
		id := cs[i].ID
		if s.convMovedLocked(id, since) || s.jr.puts[id] > since {
			skipped++
			continue
		}
		if merged[i].diff == convSame {
			continue
		}
		if merged[i].diff&convTabs != 0 {
			tabs = append(tabs, id)
		}
		if merged[i].diff&convChanged != 0 {
			changed = append(changed, id)
		}
		s.putConvLocked(merged[i].c)
	}
	return changed, tabs, skipped
}

// DropConvSince is DropConv for a conversation a list requested at journal
// position since no longer has, unless it changed here after that.
func (s *Store) DropConvSince(id string, since uint64) (*slack.Conversation, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.Convs[id]
	if !ok || s.convMovedLocked(id, since) {
		return nil, false
	}
	delete(s.Convs, id)
	s.noteConvLocked(id)
	return c, true
}

// MessageHeardSince reports whether conversation id got a message after
// journal position since.
func (s *Store) MessageHeardSince(id string, since uint64) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.jr.msgs[id] > since
}

// convDiff is what a list's copy changes of the stored one.
type convDiff int

const (
	convTabs    convDiff = 1 << iota // properties' tabs or tabz
	convChanged                      // anything else
	convSame    convDiff = 0
)

// mergeConv is the stored copy old brought up to date with c, a list's.
// A list's object leaves out what conversations.info adds (the member
// count, the read cursor, the posting permissions, properties.tabs): those
// stay. Which DMs are open is core's (dmState), so is_open alone is no
// change.
func mergeConv(old *slack.Conversation, c slack.Conversation) (slack.Conversation, convDiff) {
	if old == nil {
		return c, convChanged
	}
	keep := func(new *string, old string) {
		if *new == "" {
			*new = old
		}
	}
	keep(&c.Name, old.Name)
	keep(&c.User, old.User)
	keep(&c.Creator, old.Creator)
	keep(&c.LastRead, old.LastRead)
	keep(&c.ContextTeamID, old.ContextTeamID)
	keep(&c.ConversationHostID, old.ConversationHostID)
	if c.NumMembers == 0 {
		c.NumMembers = old.NumMembers
	}
	if c.Created == 0 {
		c.Created = old.Created
	}
	if c.Priority == 0 {
		c.Priority = old.Priority
	}
	if c.Latest == nil {
		c.Latest = old.Latest
	}
	if c.Topic == nil {
		c.Topic = old.Topic
	}
	if c.Purpose == nil {
		c.Purpose = old.Purpose
	}
	if c.IsReadOnly == nil {
		c.IsReadOnly = old.IsReadOnly
	}
	if c.IsThreadOnly == nil {
		c.IsThreadOnly = old.IsThreadOnly
	}
	c.IsNonThreadable = c.IsNonThreadable || old.IsNonThreadable
	c.IsMember = c.IsMember || old.IsMember
	c.Members = keepIDs(old.Members, c.Members)
	c.InternalTeamIDs = keepIDs(old.InternalTeamIDs, c.InternalTeamIDs)
	c.ConnectedTeamIDs = keepIDs(old.ConnectedTeamIDs, c.ConnectedTeamIDs)
	var diff convDiff
	c.Properties, diff = mergeProperties(old.Properties, c.Properties)
	a, b := *old, c
	a.Properties, b.Properties = nil, nil
	b.IsOpen = a.IsOpen
	if !reflect.DeepEqual(a, b) {
		diff |= convChanged
	}
	return c, diff
}

// keepIDs is new, or old when new is missing or holds the same ids.
func keepIDs(old, new []string) []string {
	if len(new) == 0 {
		return old
	}
	if len(old) == len(new) {
		a, b := slices.Sorted(slices.Values(old)), slices.Sorted(slices.Values(new))
		if slices.Equal(a, b) {
			return old
		}
	}
	return new
}

// mergeProperties compares a channel's properties by value (the calls
// order the keys differently) and returns what to keep. tabs is
// conversations.info's alone: it stays while tabz, the same tabs in the
// lists' form, is as it was, and goes when that moved.
func mergeProperties(old, new json.RawMessage) (json.RawMessage, convDiff) {
	if len(new) == 0 || bytes.Equal(old, new) {
		return old, convSame
	}
	var o, n map[string]json.RawMessage
	if json.Unmarshal(new, &n) != nil {
		return old, convSame
	}
	_ = json.Unmarshal(old, &o)
	diff := convSame
	for k := range n {
		if !SameJSON(o[k], n[k]) {
			if k == "tabs" || k == "tabz" {
				diff |= convTabs
			} else {
				diff |= convChanged
			}
		}
	}
	for k := range o {
		if _, ok := n[k]; ok {
			continue
		}
		switch k {
		case "tabs":
			if _, has := n["tabz"]; !has || SameJSON(o["tabz"], n["tabz"]) {
				n[k] = o[k]
			}
		case "tabz":
			diff |= convTabs
		default:
			diff |= convChanged
		}
	}
	if diff == convSame {
		return old, convSame
	}
	b, err := json.Marshal(n)
	if err != nil {
		return new, diff
	}
	return b, diff
}

// SameJSON reports whether a and b hold the same value, whatever their keys' order.
func SameJSON(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}
