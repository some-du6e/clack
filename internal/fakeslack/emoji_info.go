package fakeslack

import (
	"encoding/json"
	"maps"
	"strings"
	"sync"
)

type lateEmoji struct {
	mu sync.Mutex
	m  map[string]string
}

var lateEmojis = newPerServer() // *Server → *lateEmoji

// AddEmojiQuietly puts a custom emoji (a URL or "alias:name") in the
// workspace with no emoji_changed: one added while the client's socket was
// down. emoji.list and emojis/info know it from then on.
func (s *Server) AddEmojiQuietly(name, value string) {
	v, _ := lateEmojis.LoadOrStore(s, &lateEmoji{m: map[string]string{}})
	l := v.(*lateEmoji)
	l.mu.Lock()
	l.m[name] = value
	l.mu.Unlock()
}

// allEmoji is emoji.list's map: the workspace's, the installed packs'
// (emoji_packs.go) and AddEmojiQuietly's.
func (s *Server) allEmoji() map[string]string {
	base := s.withPackEmoji(s.emoji)
	v, ok := lateEmojis.Load(s)
	if !ok {
		return base
	}
	l := v.(*lateEmoji)
	out := maps.Clone(base)
	if out == nil {
		out = map[string]string{}
	}
	l.mu.Lock()
	maps.Copy(out, l.m)
	l.mu.Unlock()
	return out
}

// emojisInfo is edge emojis/info {updated_ids: {name: stamp}}: the emoji
// it knows, as Slack's upsertEmoji (client-boot oaam) reads them, and the
// other names in failed_ids.
func (s *Server) emojisInfo(edge map[string]json.RawMessage) any {
	var up map[string]int64
	_ = json.Unmarshal(edge["updated_ids"], &up)
	all := s.allEmoji()
	res, failed := []any{}, []string{}
	for name := range up {
		v, found := all[name]
		if !found {
			failed = append(failed, name)
			continue
		}
		e := map[string]any{"name": name, "value": v, "updated": 1762500000}
		if t, alias := strings.CutPrefix(v, "alias:"); alias {
			e["is_alias"], e["alias"] = true, t
		}
		res = append(res, e)
	}
	return ok("results", res, "failed_ids", failed)
}
