package core

import (
	"context"
	"net/url"
	"slices"
	"testing"

	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
)

// What was converted before emoji.list answered is converted again once it
// does: the answer is announced, naming what it changed. Synthetic data.

func hasEmoji(bs []richtext.Block, name string) bool {
	for _, b := range bs {
		for _, sp := range b.Spans {
			if sp.Kind == richtext.Emoji && sp.ID == name && sp.URL != "" {
				return true
			}
		}
	}
	return false
}

func TestEmojiListAnnounced(t *testing.T) {
	a, f := testApp(t)
	a.S.PutConv(slack.Conversation{ID: "C1", Name: "general", IsChannel: true, Topic: &slack.Purpose{Value: "ship :blobship:"}})
	m := slack.Message{TS: "1700000000.000100", User: "U1", Text: "go :blobship:"}
	v := a.message("C1", &m)
	if c, _ := a.Conv("C1"); hasEmoji(c.TopicDoc, "blobship") || hasEmoji(v.Doc.Blocks, "blobship") {
		t.Fatal("the emoji resolved before emoji.list")
	}
	evs, stop := a.Subscribe()
	defer stop()
	f.reply["emoji.list"] = `{"ok":true,"emoji":{"blobship":"https://emoji.invalid/ship.png"}}`
	// an emoji the socket adds while the request is out
	f.hooks["emoji.list"] = func(url.Values) {
		a.handle(rtm("emoji_changed", map[string]any{"subtype": "add", "name": "late", "value": "https://emoji.invalid/late.png"}))
	}
	if err := a.loadEmoji(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.saves.Wait()
	next(t, evs, "emoji_changed") // the socket's
	ev := next(t, evs, "emoji_changed")
	if !slices.Equal(ev.Users, []string{"blobship"}) || !v.Refs.Reads(RefsChanged(ev)) {
		t.Errorf("emoji.list's event names %v; want blobship, which the message read", ev.Users)
	}
	if c, _ := a.Conv("C1"); !hasEmoji(c.TopicDoc, "blobship") {
		t.Error("the topic kept its parse from before emoji.list")
	}
	if _, _, ok := a.Emoji("late"); !ok {
		t.Error("emoji.list's answer lost the emoji the socket added while it was out")
	}
}

func TestEmojiRename(t *testing.T) {
	a, _ := testApp(t)
	a.S.CustomEmoji.Put("old", "https://emoji.invalid/o.png")
	evs, stop := a.Subscribe()
	defer stop()
	a.handle(rtm("emoji_changed", map[string]any{"subtype": "rename", "old_name": "old", "new_name": "new", "value": "https://emoji.invalid/o.png"}))
	c := RefsChanged(next(t, evs, "emoji_changed"))
	if c.All || !slices.Contains(c.Emoji, "old") || !slices.Contains(c.Emoji, "new") {
		t.Errorf("a rename changed %+v; want both names", c)
	}
	_, _, old := a.Emoji("old")
	if _, _, now := a.Emoji("new"); old || !now {
		t.Errorf("after the rename: old %v, new %v", old, now)
	}
}

// A reaction's alias records its target, a bot's icon_emoji its name, and
// a group mention its group.
func TestRefsAliasIconGroup(t *testing.T) {
	a, _ := testApp(t)
	a.S.CustomEmoji.Put("pp", "alias:parrot") // the target comes later
	m := slack.Message{TS: "1700000000.000200", BotID: "B1", Subtype: "bot_message", Username: "Deploy", Text: "hi <!subteam^S0LATE001>",
		Icons: &slack.Icons{Emoji: ":deploybot:"}, Reactions: []slack.Reaction{{Name: "pp", Count: 1, Users: []string{"U1"}}}}
	v := a.message("C1", &m)
	for _, n := range []string{"pp", "parrot", "deploybot"} {
		if !v.Refs.Reads(RefChange{Emoji: []string{n}}) {
			t.Errorf("the message doesn't read emoji %s: %v", n, v.Refs.Emoji)
		}
	}
	evs, stop := a.Subscribe()
	defer stop()
	before := a.S.UsergroupHandles()
	a.S.SetUsergroups([]slack.Usergroup{{ID: "S0LATE001", Handle: "ops"}})
	a.announceGroups(before)
	if ev := next(t, evs, "names"); !v.Refs.Reads(RefsChanged(ev)) {
		t.Errorf("the group's name arriving (%v) doesn't convert the mention again", ev.Users)
	}
}
