package store

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/some-du6e/clack/internal/emoji"
)

// Custom emoji the map doesn't hold. Slack's getEmojiByName (client-boot
// Ma0w) hands a name its store misses to an UnknownFetchManager (0mwJ),
// which asks flannel's emojis/info for it and keeps what flannel doesn't
// know as a non-existent stub, asked for once. Here every lookup that
// misses (Store.Emoji) records its name; core's emojiLoop asks.
//
// Nothing is asked for until the workspace's emoji are in
// (OpenEmojiLookups): before that every custom emoji is a miss. Names
// missed meanwhile wait, and go out then if they are still unknown.

// emojiMiss is where a missed name stands.
type emojiMiss uint8

const (
	emojiWaiting emojiMiss = iota + 1 // asked for at the next lookup, reconnect or opening
	emojiAsked                        // queued, or its request is out
	emojiGone                         // flannel doesn't know it, or it was removed
)

// maxMissedEmoji bounds the names kept (any ":text:" is one), and so what
// a slow reconnect asks for again: ten requests at most.
const maxMissedEmoji = 1000

// maxEmojiName is the longest name asked for, in bytes: Slack's names
// have at most 100 characters.
const maxEmojiName = 300

// missedEmoji is the missed names' state (Store.emojiMu).
type missedEmoji struct {
	open   bool
	names  map[string]emojiMiss
	queue  []string
	notify chan struct{}
	epoch  int // slow reconnects so far (RetryMissingEmoji)
}

func (m *missedEmoji) initLocked() {
	if m.notify == nil {
		m.notify = make(chan struct{}, 1)
	}
	if m.names == nil {
		m.names = map[string]emojiMiss{}
	}
}

func (m *missedEmoji) askLocked(name string) {
	m.names[name] = emojiAsked
	m.queue = append(m.queue, name)
	select {
	case m.notify <- struct{}{}:
	default:
	}
}

// customEmojiName reports whether name could be a custom emoji's: lower
// case letters (a localized workspace's too), digits, and _ + - '.
func customEmojiName(name string) bool {
	if name == "" || len(name) > maxEmojiName || strings.HasPrefix(name, "skin-tone-") {
		return false
	}
	for _, r := range name {
		switch {
		case r == '_', r == '+', r == '-', r == '\'', r == 0xff3f, r == 0xff0b: // and the full-width _ and +
		case r == utf8.RuneError, unicode.IsUpper(r):
			return false
		case !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r):
			return false
		}
	}
	return true
}

// emojiEnd is the name the lookup of name stops at for want of a value:
// name itself, or the target its aliases lead to. "" when it has one.
func emojiEnd(m map[string]string, name string) string {
	for i := 0; i <= 5; i++ {
		v, ok := m[name]
		if !ok {
			if emoji.IsStandard(name) {
				return ""
			}
			return name
		}
		if !strings.HasPrefix(v, "alias:") {
			return ""
		}
		name = strings.TrimPrefix(v, "alias:")
	}
	return "" // a loop
}

// noteMissingEmoji records a name (":" and a skin tone around it are
// fine) a lookup didn't resolve.
func (s *Store) noteMissingEmoji(name string) {
	name = strings.Trim(name, ":")
	if i := strings.Index(name, "::"); i >= 0 {
		name = name[:i] // "::skin-tone-N"
	}
	name = emojiEnd(s.CustomEmoji.Snapshot(), name)
	if !customEmojiName(name) {
		return
	}
	s.emojiMu.Lock()
	defer s.emojiMu.Unlock()
	m := &s.missedEmoji
	m.initLocked()
	switch st := m.names[name]; {
	case st == emojiAsked, st == emojiGone, st == emojiWaiting && !m.open:
		return
	case st == 0 && len(m.names) >= maxMissedEmoji:
		for n, st := range m.names {
			if st != emojiAsked {
				delete(m.names, n)
			}
		}
		if len(m.names) >= maxMissedEmoji {
			return
		}
	}
	if !m.open {
		m.names[name] = emojiWaiting
		return
	}
	m.askLocked(name)
}

// OpenEmojiLookups lets missed emoji be asked for: the workspace's map is
// in (SetEmojiPacked, meta.json's), or emoji.list failed. What was missed
// before and still is goes out now.
func (s *Store) OpenEmojiLookups() {
	s.emojiMu.Lock()
	defer s.emojiMu.Unlock()
	if s.missedEmoji.open {
		return
	}
	s.missedEmoji.initLocked()
	s.missedEmoji.open = true
	s.askWaitingLocked(false)
}

// closeEmojiLookups stops asking and forgets every name (TrimForBackground).
func (s *Store) closeEmojiLookups() {
	s.emojiMu.Lock()
	m := &s.missedEmoji
	m.open, m.names, m.queue = false, nil, nil
	s.emojiMu.Unlock()
}

// askWaitingLocked queues the waiting names, and with gone the
// non-existent ones, that the map still lacks.
func (s *Store) askWaitingLocked(gone bool) {
	m := &s.missedEmoji
	cur := s.CustomEmoji.Snapshot()
	for name, st := range m.names {
		if st == emojiAsked || st == emojiGone && !gone {
			continue
		}
		switch {
		case emojiEnd(cur, name) != name:
			delete(m.names, name)
		case m.open:
			m.askLocked(name)
		default:
			m.names[name] = emojiWaiting
		}
	}
}

// RetryMissingEmoji asks again for every name still missing, the
// non-existent ones too: after a slow reconnect any of them may have been
// added while the socket was down. Every ":name:" drawn as text was missed
// once, so this covers what is on screen without anything drawing again.
func (s *Store) RetryMissingEmoji() {
	s.emojiMu.Lock()
	defer s.emojiMu.Unlock()
	s.missedEmoji.initLocked()
	s.missedEmoji.epoch++
	s.askWaitingLocked(true)
}

// MissingEmojiNotify fires (coalesced) when names were queued.
func (s *Store) MissingEmojiNotify() <-chan struct{} {
	s.emojiMu.Lock()
	defer s.emojiMu.Unlock()
	s.missedEmoji.initLocked()
	return s.missedEmoji.notify
}

// TakeMissingEmoji returns and clears the queued names. epoch goes back to
// ForgetMissingEmoji.
func (s *Store) TakeMissingEmoji() (names []string, epoch int) {
	s.emojiMu.Lock()
	defer s.emojiMu.Unlock()
	m := &s.missedEmoji
	for _, n := range m.queue {
		if m.names[n] == emojiAsked { // not added or removed since
			names = append(names, n)
		}
	}
	m.queue = nil
	return names, m.epoch
}

// ForgetMissingEmoji lets names whose request failed be asked for again,
// at the next lookup. A request from before a slow reconnect (sent into a
// dead network) is asked again now: that reconnect's retry skipped it.
func (s *Store) ForgetMissingEmoji(epoch int, names ...string) {
	s.emojiMu.Lock()
	defer s.emojiMu.Unlock()
	m := &s.missedEmoji
	for _, n := range names {
		if m.names[n] != emojiAsked {
			continue
		}
		if m.open && epoch != m.epoch {
			m.askLocked(n)
		} else {
			m.names[n] = emojiWaiting
		}
	}
}

// PutFetchedEmoji installs emojis/info's answer for asked: got maps the
// names it knew to a URL or "alias:name"; the rest don't exist. A name the
// socket added or removed while the request was out stays as the socket
// left it, and aliases that only lead round in a loop don't exist either.
// One an answer from before a slow reconnect didn't know is asked again.
// It returns the names installed, and the alias targets nobody asked for
// yet, now marked as asked: the caller fetches them.
func (s *Store) PutFetchedEmoji(epoch int, asked []string, got map[string]string) (added, targets []string) {
	s.emojiMu.Lock()
	defer s.emojiMu.Unlock()
	m := &s.missedEmoji
	if !m.open {
		return nil, nil // trimmed for the background meanwhile
	}
	up := map[string]string{}
	for _, n := range asked {
		if m.names[n] != emojiAsked {
			continue
		}
		if v := got[n]; v != "" && !strings.ContainsRune(v, '\n') {
			up[n] = v
		} else if epoch != m.epoch {
			m.askLocked(n)
		} else {
			m.names[n] = emojiGone
		}
	}
	cur := s.CustomEmoji.Snapshot()
	for _, n := range asked {
		v, ok := up[n]
		for i := 0; ok && i < 5 && strings.HasPrefix(v, "alias:"); i++ {
			t := strings.TrimPrefix(v, "alias:")
			nv, has := up[t]
			if !has {
				nv = cur[t] // "" ends the walk: a standard emoji, or one to fetch
			}
			v = nv
		}
		if strings.HasPrefix(v, "alias:") {
			delete(up, n)
			m.names[n] = emojiGone
		}
	}
	if len(up) == 0 {
		return nil, nil
	}
	added = s.CustomEmoji.PutMissing(up)
	for n := range up {
		delete(m.names, n)
	}
	cur = s.CustomEmoji.Snapshot()
	for _, n := range added {
		if t := emojiEnd(cur, n); customEmojiName(t) && (m.names[t] == 0 || m.names[t] == emojiWaiting) {
			m.names[t] = emojiAsked
			targets = append(targets, t)
		}
	}
	return added, targets
}

// EmojiAdded forgets that names were missing (a live add or rename).
func (s *Store) EmojiAdded(names ...string) {
	s.emojiMu.Lock()
	for _, n := range names {
		delete(s.missedEmoji.names, n)
	}
	s.emojiMu.Unlock()
}

// EmojiRemoved records that names don't exist any more, so neither an
// answer still out nor flannel's older copy brings them back. Call it
// before taking them out of the map.
func (s *Store) EmojiRemoved(names ...string) {
	s.emojiMu.Lock()
	s.missedEmoji.initLocked()
	for _, n := range names {
		if m := s.missedEmoji.names; m[n] != 0 || len(m) < maxMissedEmoji {
			m[n] = emojiGone
		}
	}
	s.emojiMu.Unlock()
}

// EmojiNonexistent reports whether name is known not to exist: Slack's
// isNonExistent emoji stub.
func (s *Store) EmojiNonexistent(name string) bool {
	s.emojiMu.Lock()
	defer s.emojiMu.Unlock()
	return s.missedEmoji.names[name] == emojiGone
}

// EmojiLookupsOpen reports whether missed emoji are asked for.
func (s *Store) EmojiLookupsOpen() bool {
	s.emojiMu.Lock()
	defer s.emojiMu.Unlock()
	return s.missedEmoji.open
}
