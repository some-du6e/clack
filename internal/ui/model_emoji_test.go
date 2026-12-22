package ui

import (
	"slices"
	"testing"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
)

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

// Custom emoji that load after the model draw: a section's icon and a
// topic, with a frame for an emoji the model uses and none for another.
func TestModelEmojiLoadsLate(t *testing.T) {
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
func TestSpanEmojiURL(t *testing.T) {
	a := &App{}
	if u := a.spanEmojiURL(&richtext.Span{Kind: richtext.Emoji, ID: "hidden", Text: "\U0001FAEA"}); u != "" {
		t.Errorf("a hidden emoji's image %q", u)
	}
}

// A plugin's description may mention someone; it is read with no workspace.
func TestPlainMrkdwnMention(t *testing.T) {
	if got := plainMrkdwn("by <@U0FAKE00001> in <#C0FAKE00001|general>, <!subteam^S0FAKE1>"); got != "by @U0FAKE00001 in #general, @S0FAKE1" {
		t.Errorf("%q", got)
	}
}

// A closed DM opened from search follows its partner's profile and
// presence as a sidebar row does.
func TestClosedDMFollowsPartner(t *testing.T) {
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
