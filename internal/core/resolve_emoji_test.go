package core

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/emoji"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// Custom emoji asked for by name (resolve_emoji.go). Synthetic data.

const sparkleURL = "https://emoji.invalid/sparkle.png"

// emojiEdge is an edge emojis/info over known (name → result JSON's value
// and alias), recording each request's names.
type emojiEdge struct {
	mu     sync.Mutex
	known  map[string]map[string]any
	status int           // answer with this instead
	gate   chan struct{} // hold each answer until a token
	asked  [][]string
}

func (e *emojiEdge) serve(t *testing.T, a *App) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body struct {
			Updated map[string]int `json:"updated_ids"`
		}
		_ = json.Unmarshal(b, &body)
		var names []string
		res, failed := []any{}, []string{}
		e.mu.Lock()
		for n, stamp := range body.Updated {
			if stamp != 0 {
				t.Errorf("updated_ids[%s] = %d, want 0", n, stamp)
			}
			names = append(names, n)
			if v, ok := e.known[n]; ok {
				v["name"] = n
				res = append(res, v)
			} else {
				failed = append(failed, n)
			}
		}
		slices.Sort(names)
		e.asked = append(e.asked, names)
		status, gate := e.status, e.gate
		e.mu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "results": res, "failed_ids": failed})
	}))
	t.Cleanup(srv.Close)
	a.C.EdgeURL = srv.URL + "/edge/"
}

func (e *emojiEdge) set(name string, v map[string]any) {
	e.mu.Lock()
	e.known[name] = v
	e.mu.Unlock()
}

func (e *emojiEdge) requests() [][]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.asked)
}

func (e *emojiEdge) wait(t *testing.T, n int) [][]string {
	t.Helper()
	waitFor(t, fmt.Sprintf("%d emojis/info requests", n), 5*time.Second, func() bool { return len(e.requests()) >= n })
	return e.requests()
}

// still checks that no request beyond n comes.
func (e *emojiEdge) still(t *testing.T, n int) {
	t.Helper()
	time.Sleep(400 * time.Millisecond) // past emojiLoop's 150 ms
	if got := e.requests(); len(got) != n {
		t.Fatalf("emojis/info requests %v, want %d", got, n)
	}
}

// emojiApp is an App whose emoji.list is in and whose edge knows known.
func emojiApp(t *testing.T, known map[string]map[string]any) (*App, *emojiEdge) {
	t.Helper()
	a, _ := testApp(t)
	t.Cleanup(a.Shutdown)
	e := &emojiEdge{known: known}
	if e.known == nil {
		e.known = map[string]map[string]any{}
	}
	e.serve(t, a)
	a.S.SetEmojiList(map[string]string{"plain_dot": "https://emoji.invalid/dot.png"})
	a.ServeLookups()
	return a, e
}

func emojiMsg(a *App, text string) Message {
	m := slack.Message{TS: "1700000000.000100", User: "U1", Text: text}
	return a.message("C1", &m)
}

func TestMissingEmoji(t *testing.T) {
	t.Run("MessageAndTopicDrawIt", func(t *testing.T) {
		a, e := emojiApp(t, map[string]map[string]any{
			"custom_sparkle": {"value": sparkleURL, "updated": 1700000000},
			"set_sparkle":    {"value": map[string]string{emoji.Style(): sparkleURL + "?set"}},
		})
		evs, stop := a.Subscribe()
		defer stop()
		a.S.PutConv(slack.Conversation{ID: "C1", Name: "general", IsChannel: true, Topic: &slack.Purpose{Value: "now :custom_sparkle:"}})
		// standard ones, a skin tone, one the map has: never asked for
		const text = "go :custom_sparkle: :set_sparkle: :tada: :wave::skin-tone-3: :skin-tone-2: :plain_dot:"
		v := emojiMsg(a, text)
		if c, _ := a.Conv("C1"); hasEmoji(v.Doc.Blocks, "custom_sparkle") || hasEmoji(c.TopicDoc, "custom_sparkle") {
			t.Fatal("the emoji resolved before emojis/info")
		}
		ev := next(t, evs, "emoji_changed")
		if !v.Refs.Reads(RefsChanged(ev)) {
			t.Errorf("the event names %v, which the message didn't read", ev.Users)
		}
		v = emojiMsg(a, text)
		if c, _ := a.Conv("C1"); !hasEmoji(v.Doc.Blocks, "custom_sparkle") || !hasEmoji(v.Doc.Blocks, "set_sparkle") || !hasEmoji(c.TopicDoc, "custom_sparkle") {
			t.Error("still text after emoji_changed")
		}
		if u, _, _ := a.Emoji("set_sparkle"); u != sparkleURL+"?set" {
			t.Errorf("a value per set gave %q", u)
		}
		e.still(t, 1)
		if got := e.requests()[0]; !slices.Equal(got, []string{"custom_sparkle", "set_sparkle"}) {
			t.Errorf("asked for %v", got)
		}
	})

	t.Run("ChunksOf100", func(t *testing.T) {
		a, e := emojiApp(t, nil)
		for i := range 150 {
			a.Emoji(fmt.Sprintf("missing_%d", i))
		}
		got := e.wait(t, 2)
		if len(got[0]) != 100 || len(got[1]) != 50 {
			t.Errorf("chunks of %d and %d, want 100 and 50", len(got[0]), len(got[1]))
		}
	})

	t.Run("AliasOfMissingTarget", func(t *testing.T) {
		a, e := emojiApp(t, map[string]map[string]any{
			"alias_sparkle":  {"value": "alias:custom_sparkle", "is_alias": true, "alias": "custom_sparkle"},
			"custom_sparkle": {"value": sparkleURL},
			"alias_std":      {"value": "alias:tada", "is_alias": true, "alias": "tada"},
			"loop_one":       {"value": "alias:loop_two", "is_alias": true, "alias": "loop_two"},
			"loop_two":       {"value": "alias:loop_one", "is_alias": true, "alias": "loop_one"},
		})
		v := emojiMsg(a, ":alias_sparkle: :alias_std: :loop_one:")
		evs, stop := a.Subscribe()
		defer stop()
		waitFor(t, "the alias's image", 5*time.Second, func() bool { u, _, _ := a.Emoji("alias_sparkle"); return u == sparkleURL })
		next(t, evs, "emoji_changed")
		// the target's event reaches a message that only knew the alias
		if ev := next(t, evs, "emoji_changed"); !slices.Contains(ev.Users, "custom_sparkle") || !v.Refs.Reads(RefsChanged(ev)) {
			t.Errorf("the target's event names %v", ev.Users)
		}
		if _, _, ok := a.Emoji("alias_std"); !ok {
			t.Error("an alias of a standard emoji didn't resolve")
		}
		n := len(e.requests())
		a.Emoji("loop_one")
		e.still(t, n)
		if n != 2 {
			t.Errorf("%d requests, want 2: %v", n, e.requests())
		}
	})

	t.Run("NonexistentAskedOnce", func(t *testing.T) {
		a, e := emojiApp(t, nil)
		emojiMsg(a, ":missing_nope:")
		e.wait(t, 1)
		waitFor(t, "the non-existent mark", 5*time.Second, func() bool { return a.S.EmojiNonexistent("missing_nope") })
		for range 3 {
			emojiMsg(a, ":missing_nope:")
		}
		a.socketConnected(true) // a fast reconnect replays what it missed
		e.still(t, 1)

		// added while the socket was down: what is on screen as text is
		// asked for again with nothing drawing it anew
		e.set("missing_nope", map[string]any{"value": sparkleURL})
		evs, stop := a.Subscribe()
		defer stop()
		a.socketConnected(false)
		if ev := next(t, evs, "emoji_changed"); !slices.Equal(ev.Users, []string{"missing_nope"}) {
			t.Errorf("the event names %v", ev.Users)
		}
		if !hasEmoji(emojiMsg(a, ":missing_nope:").Doc.Blocks, "missing_nope") {
			t.Error("still text after the slow reconnect")
		}
	})

	t.Run("LiveAddRenameRemove", func(t *testing.T) {
		a, e := emojiApp(t, nil)
		a.Emoji("missing_nope")
		a.Emoji("missing_two")
		e.wait(t, 1)
		waitFor(t, "the non-existent marks", 5*time.Second, func() bool {
			return a.S.EmojiNonexistent("missing_nope") && a.S.EmojiNonexistent("missing_two")
		})
		a.handle(rtm("emoji_changed", map[string]any{"subtype": "add", "name": "missing_nope", "value": sparkleURL}))
		if _, _, ok := a.Emoji("missing_nope"); !ok || a.S.EmojiNonexistent("missing_nope") {
			t.Error("a live add left the name non-existent")
		}
		a.handle(rtm("emoji_changed", map[string]any{"subtype": "rename", "old_name": "missing_nope", "new_name": "missing_two", "value": sparkleURL}))
		if _, _, ok := a.Emoji("missing_two"); !ok || a.S.EmojiNonexistent("missing_two") || !a.S.EmojiNonexistent("missing_nope") {
			t.Error("a live rename left the names as they were")
		}
		a.handle(rtm("emoji_changed", map[string]any{"subtype": "remove", "names": []string{"missing_two"}}))
		a.Emoji("missing_two")
		e.still(t, 1) // the workspace just said it's gone
	})

	t.Run("AnswerOlderThanSocket", func(t *testing.T) {
		a, e := emojiApp(t, map[string]map[string]any{
			"custom_sparkle": {"value": sparkleURL + "?old"}, "custom_gone": {"value": sparkleURL},
		})
		e.gate = make(chan struct{})
		a.Emoji("custom_sparkle")
		a.Emoji("custom_gone")
		e.wait(t, 1)
		a.handle(rtm("emoji_changed", map[string]any{"subtype": "add", "name": "custom_sparkle", "value": sparkleURL}))
		a.handle(rtm("emoji_changed", map[string]any{"subtype": "remove", "names": []string{"custom_gone"}}))
		close(e.gate)
		time.Sleep(300 * time.Millisecond) // the answer lands
		if u, _, _ := a.Emoji("custom_sparkle"); u != sparkleURL {
			t.Errorf("the older answer replaced the socket's emoji: %q", u)
		}
		if _, _, ok := a.Emoji("custom_gone"); ok {
			t.Error("the older answer brought a removed emoji back")
		}
	})

	t.Run("FailureRetries", func(t *testing.T) {
		a, e := emojiApp(t, map[string]map[string]any{"custom_sparkle": {"value": sparkleURL}})
		e.status = http.StatusBadGateway
		emojiMsg(a, ":custom_sparkle:")
		e.wait(t, 1)
		e.mu.Lock()
		e.status = 0
		e.mu.Unlock()
		waitFor(t, "a later draw's retry", 20*time.Second, func() bool {
			return hasEmoji(emojiMsg(a, ":custom_sparkle:").Doc.Blocks, "custom_sparkle")
		})
	})

	t.Run("FailureThenReconnectAsksAtOnce", func(t *testing.T) {
		a, e := emojiApp(t, map[string]map[string]any{"custom_sparkle": {"value": sparkleURL}})
		e.status, e.gate = http.StatusBadGateway, make(chan struct{})
		evs, stop := a.Subscribe()
		defer stop()
		emojiMsg(a, ":custom_sparkle:")
		e.wait(t, 1)
		a.socketConnected(false) // with the request from before the drop still out
		e.gate <- struct{}{}     // it fails
		e.mu.Lock()
		e.status = 0
		e.mu.Unlock()
		close(e.gate)
		next(t, evs, "emoji_changed") // nothing drew it again
	})

	t.Run("WaitsForEmojiList", func(t *testing.T) {
		a, f := testApp(t)
		t.Cleanup(a.Shutdown)
		e := &emojiEdge{known: map[string]map[string]any{"custom_sparkle": {"value": sparkleURL}}}
		e.serve(t, a)
		a.ServeLookups()
		a.Emoji("custom_sparkle")
		a.Emoji("plain_dot")
		a.socketConnected(false) // the boot's first connect
		e.still(t, 0)
		f.mu.Lock()
		f.reply["emoji.list"] = `{"ok":true,"emoji":{"plain_dot":"https://emoji.invalid/dot.png"}}`
		f.mu.Unlock()
		if err := a.loadEmoji(bgCtx()); err != nil {
			t.Fatal(err)
		}
		if got := e.wait(t, 1); !slices.Equal(got[0], []string{"custom_sparkle"}) {
			t.Errorf("asked for %v, want what emoji.list lacked", got[0])
		}
	})

	t.Run("BackgroundAsksNothing", func(t *testing.T) {
		a, e := emojiApp(t, nil)
		a.bgMode.Store(true)
		a.trimForBackground()
		a.Emoji("missing_nope")
		a.socketConnected(false)
		e.still(t, 0)
	})

	// emoji.list and emojis/info over the fake, from Boot on
	t.Run("AddedWhileDown", func(t *testing.T) {
		fs := bootFS(t)
		a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
		t.Cleanup(a.Shutdown)
		if err := a.Boot(bgCtx()); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "emoji.list", bootWait, a.S.EmojiLookupsOpen)
		fs.AddEmojiQuietly("custom_sparkle", fs.URL+"img/64x64/sparkle.png")
		fs.AddEmojiQuietly("alias_sparkle", "alias:custom_sparkle")
		waitFor(t, "the alias's image", bootWait, func() bool { return hasEmoji(emojiMsg(a, ":alias_sparkle:").Doc.Blocks, "alias_sparkle") })
	})
}
