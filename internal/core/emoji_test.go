package core

import (
	"context"
	"encoding/json"
	"net/url"
	"reflect"
	"slices"
	"testing"

	"github.com/some-du6e/clack/internal/emoji"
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

// The cases' expected values are Slack's own: ue25, iz33 and pH4l run in
// node over the same map (build 35b42de8b870; harness in
// clack-ops/scratch/profile-role-band/harness/oracle.cjs).
var seMap = map[string]StatusEmojiDisplay{
	"ping-9+":        {URL: "U/ping"},
	"speech_balloon": {Unicode: "1f4ac"},
	"wave":           {Alias: "hand", Unicode: "1f44b"},
}

func TestEmojiDisplayInfoLikeSlack(t *testing.T) {
	for _, c := range []struct{ code, name, url string }{
		{":speech_balloon:", ":speech_balloon:", ""},
		{":ping-9+:", ":ping-9+:", "U/ping"},
		{":wave::skin-tone-3:", ":hand::skin-tone-3:", ""},
		{":Wave:", ":hand:", ""},
		{":nope:", ":nope:", ""},
		{"plain", "plain", ""},
		{":a:b:", ":a:b:", ""},
		{":wave::skin-tone-7:", ":wave::skin-tone-7:", ""},
	} {
		name, url := EmojiDisplayInfo(c.code, seMap)
		if name != c.name || url != c.url {
			t.Errorf("%q: (%q, %q), want Slack's (%q, %q)", c.code, name, url, c.name, c.url)
		}
	}
}

func TestStatusTextPartsLikeSlack(t *testing.T) {
	for _, c := range []struct {
		text string
		want []StatusTextPart
	}{
		{":ping-9+: Absolutely DM me", []StatusTextPart{{Code: ":ping-9+:", URL: "U/ping"}, {Text: " Absolutely DM me"}}},
		{":wave::skin-tone-2: hi :x: and :ü_ok:", []StatusTextPart{{Code: ":hand::skin-tone-2:"}, {Text: " hi "}, {Code: ":x:"}, {Text: " and "}, {Code: ":ü_ok:"}}},
		{"no codes", []StatusTextPart{{Text: "no codes"}}},
		{"a :b c: d:e:", []StatusTextPart{{Text: "a :b c: d"}, {Code: ":e:"}}},
	} {
		if got := StatusTextParts(c.text, seMap); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: %+v, want Slack's %+v", c.text, got, c.want)
		}
	}
}

// Karim's eps (2026-11-21): status_emoji :speech_balloon: and a display
// info whose first entry is the text's custom :ping-9+:. The status emoji
// is 💬, by name.
func TestUserStatusEmojiByName(t *testing.T) {
	a, _ := testApp(t)
	di, _ := json.Marshal([]map[string]any{
		{"emoji_name": "ping-9+", "display_url": "https://emoji.example/ping.png"},
		{"emoji_name": "speech_balloon", "unicode": "1f4ac"},
	})
	a.S.PutUsers([]slack.User{{ID: "U0STATUS01", Name: "eps", RealName: "Top Level",
		Profile: slack.Profile{StatusEmoji: ":speech_balloon:", StatusText: ":ping-9+: Absolutely", StatusEmojiDisplay: di}}})
	u, ok := a.User("U0STATUS01")
	if !ok {
		t.Fatal("no user")
	}
	if u.StatusEmoji != ":speech_balloon:" || u.StatusEmojiURL == "https://emoji.example/ping.png" {
		t.Errorf("status emoji %q (%q), want :speech_balloon: drawn as itself", u.StatusEmoji, u.StatusEmojiURL)
	}
	if u.StatusEmojiInfo["ping-9+"].URL != "https://emoji.example/ping.png" {
		t.Errorf("display info %+v", u.StatusEmojiInfo)
	}
	// getMemberRealName: profile.real_name, else the member's real_name
	if u.RealName != "Top Level" {
		t.Errorf("real name %q, want the member's real_name", u.RealName)
	}
}

func TestEmoji(t *testing.T) {
	t.Run("ListAnnounced", func(t *testing.T) {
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
	})

	t.Run("Rename", func(t *testing.T) {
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
	})

	// A reaction's alias records its target, a bot's icon_emoji its name, and
	// a group mention its group.
	t.Run("RefsAliasIconGroup", func(t *testing.T) {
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
	})

	// The standard emoji set follows the account's emoji_v17 group: the
	// 16.0 set without it (the defaults, Karim's account), the 17.0 set when
	// experiments.getByUser or an override says "on", and back.
	t.Run("SetFollowsEmojiV17", func(t *testing.T) {
		a, _ := testApp(t)
		t.Cleanup(func() { emoji.SetV17(false) })
		if emoji.V17() || a.Experiment(ExpEmojiV17) != "" {
			t.Fatalf("a new App reads emoji_v17 %q, set 17.0 %v", a.Experiment(ExpEmojiV17), emoji.V17())
		}
		if emoji.IsStandard("orca") || EmojiFrecencyID("orca") != "Eorca" || EmojiFrecencyName("E1facd") == "orca" {
			t.Error("16.0 set: orca is a standard emoji")
		}
		a.setExperiments(map[string]string{ExpEmojiV17: "on"})
		if !emoji.V17() || !emoji.IsStandard("orca") {
			t.Fatal("experiments.getByUser's emoji_v17 on didn't pick the 17.0 set")
		}
		if EmojiFrecencyID("orca") != "E1facd" || EmojiFrecencyName("E1facd") != "orca" {
			t.Errorf("17.0 set: orca's frecency id %q, E1facd's name %q", EmojiFrecencyID("orca"), EmojiFrecencyName("E1facd"))
		}
		found := false
		for _, e := range a.emojiSet().All() {
			found = found || e.Name == "hairy_creature"
		}
		if !found {
			t.Error("17.0 set: the frecency candidates lack hairy_creature")
		}
		a.SetExperimentGroup(ExpEmojiV17, "off")
		if emoji.V17() {
			t.Error("an override to off kept the 17.0 set")
		}
		for _, e := range a.emojiSet().All() {
			if e.Name == "hairy_creature" {
				t.Error("16.0 set: the frecency candidates have hairy_creature")
			}
		}
		a.ClearExperimentGroup(ExpEmojiV17)
		if !emoji.V17() {
			t.Error("clearing the override didn't go back to the server's on")
		}
		a.setExperiments(map[string]string{})
		if emoji.V17() {
			t.Error("an answer without emoji_v17 kept the 17.0 set")
		}
	})
}
