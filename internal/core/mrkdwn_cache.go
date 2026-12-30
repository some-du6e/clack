package core

import (
	"sync"

	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/store"
)

// mrkdwnCache holds the parsed topics and purposes by raw text, so a
// snapshot doesn't parse thousands of unchanged ones again. Each entry
// keeps what its parse read (MsgRefs), known or not: a topic parsed before
// emoji.list or a name answered is parsed again once it does.
type mrkdwnCache struct {
	mu  sync.Mutex
	m   map[string]mrkdwnEntry
	gen uint64 // bumped by every drop: a parse out meanwhile isn't kept
}

type mrkdwnEntry struct {
	blocks []richtext.Block
	refs   MsgRefs
}

// drop lets go of the entries whose parse read what c changed.
func (mc *mrkdwnCache) drop(c RefChange) {
	if c.Empty() {
		return
	}
	mc.mu.Lock()
	defer mc.mu.Unlock()
	mc.gen++
	if c.All {
		clear(mc.m)
		return
	}
	for raw, e := range mc.m {
		if e.refs.Reads(c) {
			delete(mc.m, raw)
		}
	}
}

// topicNames is the store as a topic's resolver, its reads recorded in rn.
// Unlike a message's (msgNames) it has no MentionName: a topic's mentions
// ask for members they miss as they are parsed.
type topicNames struct {
	*store.Store
	rn *refNames
}

func (t topicNames) UserName(id string) string      { return t.rn.UserName(id) }
func (t topicNames) ChannelName(id string) string   { return t.rn.ChannelName(id) }
func (t topicNames) UsergroupName(id string) string { return t.rn.UsergroupName(id) }
func (t topicNames) Emoji(name string) (string, string, bool) {
	return t.rn.Emoji(name)
}
func (t topicNames) ChannelAccess(id string) richtext.ChannelAccess { return t.rn.ChannelAccess(id) }
func (t topicNames) FileChannel(ch string) (richtext.FileChannel, bool) {
	return t.rn.FileChannel(ch)
}
func (t topicNames) CanvasRef(id string) (richtext.CanvasRef, bool) { return t.rn.CanvasRef(id) }

func (a *App) cachedMrkdwn(raw string) []richtext.Block {
	mc := &a.mrkdwn
	mc.mu.Lock()
	e, ok := mc.m[raw]
	gen := mc.gen
	mc.mu.Unlock()
	if ok {
		return e.blocks
	}
	rn := &refNames{msgNames: msgNames{a.S}, app: a}
	e.blocks = richtext.FromMrkdwn(topicNames{a.S, rn}, raw)
	e.refs = rn.refs
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if mc.gen != gen {
		return e.blocks // something changed under the parse: the next read parses again
	}
	if mc.m == nil {
		mc.m = make(map[string]mrkdwnEntry, 256)
	} else if len(mc.m) >= 4096 {
		clear(mc.m)
	}
	mc.m[raw] = e
	return e.blocks
}

// maxNamedChanges is how many names a bulk install announces one by one:
// past it every conversion is made again.
const maxNamedChanges = 256

// changedKeys are the keys whose value differs between old and now, those
// only one has included.
func changedKeys(old, now map[string]string) []string {
	var out []string
	for k, v := range now {
		if o, ok := old[k]; !ok || o != v {
			out = append(out, k)
		}
	}
	for k := range old {
		if _, ok := now[k]; !ok {
			out = append(out, k)
		}
	}
	return out
}

// announceEmoji emits "emoji_changed" for what a whole emoji map just
// installed (emoji.list, meta.json) changed of before: without it what was
// converted earlier kept ":name:" as text.
func (a *App) announceEmoji(before map[string]string) {
	names := changedKeys(before, a.S.CustomEmoji.Snapshot())
	switch {
	case len(names) == 0:
		return
	case len(names) > maxNamedChanges:
		names = nil // named none: any message's
	}
	a.emit(Event{Type: "emoji_changed", Users: names})
}

// announceGroups emits "names" for the user groups whose handle changed
// since before (usergroups.list, meta.json).
func (a *App) announceGroups(before map[string]string) {
	ids := changedKeys(before, a.S.UsergroupHandles())
	switch {
	case len(ids) == 0:
		return
	case len(ids) > maxNamedChanges:
		ids = nil
	}
	a.emit(Event{Type: "names", Users: ids})
}
