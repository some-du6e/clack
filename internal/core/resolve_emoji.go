package core

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/some-du6e/clack/internal/emoji"
	"github.com/some-du6e/clack/internal/slack"
)

// Custom emoji the map lacks, asked for by name: one added while the
// socket was down (a sleep, a slow reconnect) has no emoji_changed to
// bring it, and emoji.list is read once in EmojiMaxAge. This is Slack's
// fetchFlannelEmojiForTeamId (client-boot Ma0w) → fetchEmojisById (2gUC,
// chunks of 100) → upsertEmoji (oaam). store/missing_emoji.go keeps which
// names are missing. Logs give counts, never names, as Slack's redactLog.

const emojisPerQuery = 100

// emojiRetryAfter is how long after one background emoji.list the next may
// start.
const emojiRetryAfter = time.Hour

// emojiLoop asks for the emoji lookups missed. It is apart from
// resolveLoop's batch, so a slow channel or canvas lookup doesn't hold it.
func (a *App) emojiLoop(ctx context.Context) {
	notify := a.S.MissingEmojiNotify()
	last := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-notify:
		}
		select { // coalesce a burst (a page of messages)
		case <-ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
		names, epoch := a.S.TakeMissingEmoji()
		rctx := ctx
		if epoch != last { // the network is back: a failure from before it doesn't hold these up
			last, rctx = epoch, slack.NoBackoff(ctx)
		}
		a.resolveEmoji(rctx, names, epoch)
	}
}

// resolveEmoji fetches names, then the targets of the aliases among them,
// and announces what it found: messages, topics and reactions that drew
// ":name:" recorded it (MsgRefs.Emoji) and convert again. Each event names
// everything found so far: what drew an alias before its target came knew
// only the alias.
func (a *App) resolveEmoji(ctx context.Context, names []string, epoch int) {
	var found []string
	for len(names) > 0 {
		part := names[:min(emojisPerQuery, len(names))]
		names = names[len(part):]
		if a.bgMode.Load() {
			a.S.ForgetMissingEmoji(epoch, part...)
			continue
		}
		got, err := a.emojisInfo(ctx, part)
		if err != nil {
			log.Printf("edge emojis/info (%d names): %v", len(part), err)
			a.S.ForgetMissingEmoji(epoch, part...)
			continue
		}
		added, targets := a.S.PutFetchedEmoji(epoch, part, got)
		names = append(names[:len(names):len(names)], targets...)
		if len(added) > 0 {
			found = append(found[:len(found):len(found)], added...)
			a.emit(Event{Type: "emoji_changed", Users: found})
		}
	}
}

// emojisInfo is one emojis/info request (fetchObjectsWithQuery, which
// follows next_marker): the names it knew, as the emoji map keeps them.
func (a *App) emojisInfo(ctx context.Context, names []string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	up := make(map[string]int, len(names))
	for _, n := range names {
		up[n] = 0
	}
	body := map[string]any{"updated_ids": up}
	out := map[string]string{}
	for {
		var r struct {
			Results flannelEmojis `json:"results"`
			Next    string        `json:"next_marker"`
		}
		if err := a.C.Edge(ctx, "emojis/info", body, &r); err != nil {
			return nil, err
		}
		for _, e := range r.Results {
			if v := e.mapValue(emoji.Style()); e.Name != "" && v != "" {
				out[e.Name] = v
			}
		}
		if r.Next == "" || r.Next == body["marker"] {
			return out, nil
		}
		body["marker"] = r.Next
	}
}

// flannelEmoji is an emojis/info result: value is a URL, "alias:name", or
// a URL per emoji set ({"apple": …, "google": …}).
type flannelEmoji struct {
	Name  string          `json:"name"`
	Value json.RawMessage `json:"value"`
	Alias string          `json:"alias"`
}

// mapValue is oaam's reading of e: a URL or "alias:name", "" for neither.
func (e flannelEmoji) mapValue(style string) string {
	var v string
	if json.Unmarshal(e.Value, &v) == nil {
		if strings.HasPrefix(v, "alias:") && e.Alias != "" {
			return "alias:" + e.Alias
		}
		return v
	}
	var sets map[string]string
	_ = json.Unmarshal(e.Value, &sets)
	return sets[style]
}

// flannelEmojis are results as a list, or (fetchObjectsWithQuery takes
// both) an object of them.
type flannelEmojis []flannelEmoji

func (l *flannelEmojis) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '{' {
		var m map[string]flannelEmoji
		if err := json.Unmarshal(b, &m); err != nil {
			return err
		}
		for _, e := range m {
			*l = append(*l, e)
		}
		return nil
	}
	return json.Unmarshal(b, (*[]flannelEmoji)(l))
}

// emojiReconnected is a slow reconnect: the socket replays nothing, so the
// names still missing are asked for again, and a map past EmojiMaxAge is
// read again (emoji added or removed that nothing on screen names). The
// age is the cooldown: a laptop waking every 15 minutes reads the 7 MB
// list once in EmojiMaxAge.
func (a *App) emojiReconnected() {
	if a.bgMode.Load() {
		return
	}
	a.S.RetryMissingEmoji()
	if a.S.EmojiLookupsOpen() && a.S.EmojiAge() > EmojiMaxAge { // closed: boot is still to load it
		a.refreshStaleEmoji()
	}
}

// refreshStaleEmoji reads emoji.list in 10 s if the map is still past
// EmojiMaxAge then: boot and the first connect may both ask. One try an
// hour, so wakes too short to finish the download don't each start it.
func (a *App) refreshStaleEmoji() {
	a.later(10*time.Second, func() {
		_ = a.once("emoji.list", func() error {
			if a.bgMode.Load() || a.S.EmojiAge() <= EmojiMaxAge {
				return nil
			}
			now := time.Now().Unix() // the wall clock, which runs on through a sleep
			if now-a.emojiTried.Load() < int64(emojiRetryAfter/time.Second) {
				return nil
			}
			a.emojiTried.Store(now)
			return a.loadEmoji(a.bg)
		})
	})
}
