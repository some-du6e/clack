package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Adjacent custom emoji in the header topic touch, as Slack's do: .c-emoji
// is its size (16px, emojiSize SMALL, in the topic) with no margin, so
// tiles drawn to join up join. Synthetic emoji and images.

func TestHeaderTopicEmojiTouch(t *testing.T) {
	e := modelEmojiEnv(t)
	e.settle(100 * time.Millisecond) // the shaper

	tile := color.NRGBA{0x6c, 0x4a, 0xd8, 0xff}
	src := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for i := 0; i < len(src.Pix); i += 4 {
		copy(src.Pix[i:], []byte{tile.R, tile.G, tile.B, tile.A})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	e.a.images = imgcache.New(func(context.Context, string) ([]byte, error) { return buf.Bytes(), nil }, "", nil)

	const url = "https://emoji.test/tile.png"
	em := richtext.Span{Kind: richtext.Emoji, ID: "tile", URL: url}
	conv := &convInfo{TopicSpans: []richtext.Span{em, em, em}}

	for _, scale := range []float32{1, 1.25} {
		var ops op.Ops
		const w, h = 200, 40
		gtx := layout.Context{Ops: &ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
			Constraints: layout.Exact(image.Pt(w, h))}
		es := topicEmojiSize(gtx)
		e.until("the tile's image", 5*time.Second, func() bool {
			_, ok := e.a.images.Get(url, es)
			return ok
		})
		if got := e.a.headerTopicWidth(gtx, conv); got != 3*es {
			t.Errorf("at %vx: three emoji measure %dpx, want %d", scale, got, 3*es)
		}
		bg := color.NRGBA{0xff, 0xff, 0xff, 0xff}
		paint.FillShape(&ops, bg, clip.Rect{Max: image.Pt(w, h)}.Op())
		e.a.inlineSpansEmoji(gtx, conv.TopicSpans, 13, es, color.NRGBA{A: 0xff}, h)
		img := pixeltest.Render(t, w, h, &ops)
		for x := 0; x < 3*es; x++ {
			c := img.RGBAAt(x, h/2)
			if d := int(c.G) - int(tile.G); d < -24 || d > 24 {
				t.Errorf("at %vx: a gap in the emoji run at x %d: %v", scale, x, c)
				break
			}
		}
	}
}

func modelEmojiEnv(t *testing.T) *perfEnv {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	return e
}

func TestModelEmojiLoadsLateCases(t *testing.T) {
	t.Run("ModelEmojiLoadsLate", testModelEmojiLoadsLate)
	t.Run("SpanEmojiURL", testSpanEmojiURL)
	t.Run("PlainMrkdwnMention", testPlainMrkdwnMention)
	t.Run("ClosedDMFollowsPartner", testClosedDMFollowsPartner)
}

// Custom emoji that load after the model draw: a section's icon and a
// topic, with a frame for an emoji the model uses and none for another.
func testModelEmojiLoadsLate(t *testing.T) {
	e := modelEmojiEnv(t)
	b := e.a.data
	const url = "https://emoji.example/late.png"
	if len(b.m.Sections) == 0 {
		t.Fatal("no sections")
	}
	sec := &b.m.Sections[0]
	sec.Emoji, sec.EmojiURL = "late-one", ""
	b.noteEmoji()
	conv := &convInfo{ID: "C0LATE", Topic: "see :late-one: here"}
	hasEmoji := func(u string) bool {
		return slices.ContainsFunc(e.a.topicSpans(conv), func(s richtext.Span) bool { return s.Kind == richtext.Emoji && s.URL == u })
	}
	if hasEmoji(url) {
		t.Fatal("precondition: the emoji is known already")
	}
	if b.wants(core.Event{Type: "emoji_changed", Name: "nobody-uses-this"}) {
		t.Error("an emoji nothing draws asks for a frame")
	}
	if !b.wants(core.Event{Type: "emoji_changed", Name: "late-one"}) || !b.wants(core.Event{Type: "emoji_changed", Users: []string{"late-one"}}) {
		t.Error("an emoji the model draws asks for no frame")
	}
	ver := b.m.version
	b.core.S.CustomEmoji.Put("late-one", url)
	b.syncEmoji()
	if sec.EmojiURL != url || b.m.version == ver {
		t.Errorf("section icon %q, version moved %v", sec.EmojiURL, b.m.version != ver)
	}
	if !hasEmoji(url) {
		t.Errorf("topic %+v", e.a.topicSpans(conv))
	}
	conv.TopicSpans = []richtext.Span{{Text: conv.Topic}} // applySide's, from an older read
	if !hasEmoji(url) {
		t.Error("an older parse of the topic came back")
	}
	// replaced: the map's size stays the same
	b.core.S.CustomEmoji.Put("late-one", url+"?2")
	b.syncEmoji()
	if sec.EmojiURL != url+"?2" || !hasEmoji(url+"?2") {
		t.Errorf("a replaced emoji kept its old image: %q, %+v", sec.EmojiURL, e.a.topicSpans(conv))
	}
}

// An emoji without an image draws its text; its name is no image stem.
func testSpanEmojiURL(t *testing.T) {
	a := &App{}
	if u := a.spanEmojiURL(&richtext.Span{Kind: richtext.Emoji, ID: "hidden", Text: "\U0001FAEA"}); u != "" {
		t.Errorf("a hidden emoji's image %q", u)
	}
}

// A plugin's description may mention someone; it is read with no workspace.
func testPlainMrkdwnMention(t *testing.T) {
	if got := plainMrkdwn("by <@U0FAKE00001> in <#C0FAKE00001|general>, <!subteam^S0FAKE1>"); got != "by @U0FAKE00001 in #general, @S0FAKE1" {
		t.Errorf("%q", got)
	}
}

// A closed DM opened from search follows its partner's profile and
// presence as a sidebar row does.
func testClosedDMFollowsPartner(t *testing.T) {
	e := modelEmojiEnv(t)
	b := e.a.data
	const id = "U0CLOSEDDM1"
	c := &convInfo{ID: "D0CLOSED001", Kind: "im", User: id, Name: "Old Name"}
	if b.ext == nil {
		b.ext = map[string]*convInfo{}
	}
	b.ext[c.ID] = c
	b.notePeople()
	ev := core.Event{Type: "user", User: &core.User{ID: id, Name: "New Name"}}
	if !b.wants(ev) {
		t.Fatal("the partner's profile change is dropped")
	}
	b.handle(e.a, ev)
	b.handle(e.a, core.Event{Type: "presence", UserID: id, Presence: "active"})
	if c.Name != "New Name" || !c.Active {
		t.Errorf("name %q, active %v", c.Name, c.Active)
	}
	b.handle(e.a, core.Event{Type: "user", User: &core.User{ID: id}})
	if c.Name != "New Name" {
		t.Errorf("a nameless profile blanked the name: %q", c.Name)
	}
}

// Slack fetches the members a loaded channel shows as its rows render
// (core/lazy_users.go), and a reaction's users only when its tooltip
// shows (ReactionTip's TooltipMemberName). Here a message's reaction is
// from people nothing else in the channel names: opening the channel asks
// users/info for none of them; resting the pointer on the pill asks for
// them once the tooltip is due (not before), and the tooltip then names
// them instead of drawing their ids.
func TestReactorsFetchedOnTooltip(t *testing.T) {
	sz := fakeslack.Small
	sz.Authors = 20 // the generated messages' people: the first 20 users
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	ids := fs.UserIDs()
	reactors := append([]string(nil), ids[len(ids)-6:]...)
	ch := fs.ChannelIDs()[0]
	ts, _ := fs.PostQuiet(ch, ids[1], "lazy reactors")
	if !fs.ReactQuiet(ch, ts, "tada", reactors...) {
		t.Fatal("no message to react to")
	}
	var mu sync.Mutex
	asked := map[string]time.Time{}
	fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
		if method == "edge/users/info" {
			var up map[string]int
			_ = json.Unmarshal(body["updated_ids"], &up)
			mu.Lock()
			for id := range up {
				if _, ok := asked[id]; !ok {
					asked[id] = time.Now()
				}
			}
			mu.Unlock()
		}
		return nil, false
	})
	askedOf := func(want []string) []string {
		mu.Lock()
		defer mu.Unlock()
		var out []string
		for _, id := range want {
			if _, ok := asked[id]; ok {
				out = append(out, id)
			}
		}
		return out
	}

	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	c := e.a.Core()
	e.openChannel(ch)
	e.until("history", 20*time.Second, func() bool { return e.loadedMessages(ch) > 0 })
	e.toLatest() // the channel opens at its first unread; the message is the newest
	var pill messages.ReactionRect
	e.until("the reaction pill", 20*time.Second, func() bool {
		cv := e.a.convos[ch+"/"]
		if cv == nil {
			return false
		}
		l, ok := cv.list.(channelList)
		if !ok {
			return false
		}
		for _, r := range l.ReactionRects() {
			if r.TS == ts && r.Name == "tada" {
				pill = r
				return true
			}
		}
		return false
	})
	e.settle(2 * time.Second) // the rows' own lookups are answered by now
	// the sender is drawn by name: the row asked for it
	if _, ok := c.S.RawUser(ids[1]); !ok {
		t.Errorf("the sender %s wasn't fetched for its row", ids[1])
	}
	if got := askedOf(reactors); len(got) > 0 {
		t.Fatalf("opening the channel asked users/info for reactors %v", got)
	}
	for _, id := range reactors {
		if _, ok := c.S.RawUser(id); ok {
			t.Fatalf("the store holds reactor %s before its tooltip showed", id)
		}
	}

	// rest on the pill: nothing is asked before the tooltip is due
	at := f32.Pt(float32(pill.R.Min.X+pill.R.Dx()/2), float32(pill.R.Min.Y+pill.R.Dy()/2))
	t0 := time.Now()
	e.move(at)
	for time.Since(t0) < 200*time.Millisecond {
		e.frame()
		time.Sleep(5 * time.Millisecond)
	}
	if got := askedOf(reactors); len(got) > 0 {
		t.Fatalf("reactors %v asked for before the tooltip showed", got)
	}
	e.until("the reactors fetched", 10*time.Second, func() bool { return len(askedOf(reactors)) == len(reactors) })
	mu.Lock()
	for _, id := range reactors {
		if d := asked[id].Sub(t0); d < 250*time.Millisecond {
			t.Errorf("%s asked for %s after the pointer arrived, before the tooltip's 300ms", id, d)
		}
	}
	mu.Unlock()
	var names []string
	e.until("the reactors in the store", 10*time.Second, func() bool {
		names = names[:0]
		for _, id := range reactors {
			u, ok := c.S.RawUser(id)
			if !ok {
				return false
			}
			names = append(names, store.DisplayName(u))
		}
		return true
	})
	var missing, asIDs []string
	dl := time.Now().Add(10 * time.Second)
	for {
		drawn := frameStrings(e)
		missing, asIDs = missing[:0], asIDs[:0]
		for i, id := range reactors {
			if !drawnContains(drawn, names[i]) {
				missing = append(missing, names[i])
			}
			if drawnContains(drawn, id) {
				asIDs = append(asIDs, id)
			}
		}
		if len(missing) == 0 && len(asIDs) == 0 {
			break
		}
		if time.Now().After(dl) {
			sort.Strings(missing)
			t.Fatalf("the tooltip doesn't name %s; draws ids %v", strings.Join(missing, ", "), asIDs)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// drawnContains reports whether any drawn string contains s.
func drawnContains(drawn map[string]bool, s string) bool {
	for d := range drawn {
		if strings.Contains(d, s) {
			return true
		}
	}
	return false
}
