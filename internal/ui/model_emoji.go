package ui

import (
	"slices"
	"strings"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
)

// The model's emoji. Slack's Emoji component reads the emoji store on every
// render, but the model holds images resolved when its snapshot was built:
// the sections' icons, the DM partners' status emoji, the documents' names.
// A snapshot from before emoji.list or meta.json's map was in, or from
// before an emoji_changed, has none for a custom emoji, and core announces
// no emoji.list. So each laid-out frame compares the map's version
// (syncEmoji), as backend.tabs does for the tab bar.

// syncEmoji resolves the model's emoji again after the emoji map or the
// model changed. UI goroutine, before the frame lays out.
func (b *backend) syncEmoji() {
	if b.core == nil {
		return
	}
	v := b.core.EmojiVersion()
	if b.emojiSynced && v == b.emojiVer {
		return
	}
	if v != b.emojiVer {
		b.core.InvalidateSnapshot() // RecentSnapshot's sections, which the views read
	}
	b.emojiSynced, b.emojiVer = true, v
	changed := false
	for i := range b.m.Sections {
		s := &b.m.Sections[i]
		if s.Emoji == "" {
			continue
		}
		if u, _, _ := b.core.Emoji(strings.Trim(s.Emoji, ":")); u != s.EmojiURL {
			s.EmojiURL, changed = u, true
		}
	}
	status := func(c *convInfo) {
		if c == nil || c.statusCode == "" {
			return
		}
		if u, ok := b.core.RawUser(c.User); ok && u.StatusEmojiURL != c.StatusEmoji {
			c.StatusEmoji, changed = u.StatusEmojiURL, true
		}
	}
	for _, c := range b.m.Convs {
		status(c)
		if c.Doc != "" && strings.Contains(c.Name, ":") {
			if sp := richtext.EmojiText(b.core.S, c.Name); !slices.Equal(sp, c.NameSpans) {
				c.NameSpans, changed = sp, true
			}
		}
	}
	for _, c := range b.ext {
		status(c)
	}
	if changed {
		b.m.version++
	}
}

// noteEmoji records the emoji names the model draws, for the event
// goroutine (drawsEmoji). UI goroutine.
func (b *backend) noteEmoji() {
	names := map[string]bool{}
	add := func(s string) {
		if !strings.Contains(s, ":") {
			return
		}
		for _, n := range strings.Split(s, ":") {
			if n == "" || names[n] || strings.ContainsAny(n, " \n<>") {
				continue
			}
			names[n] = true
			if b.core != nil { // a change to an alias's target draws too
				for _, t := range b.core.S.CustomEmoji.AliasChain(n) {
					names[t] = true
				}
			}
		}
	}
	for i := range b.m.Sections {
		if e := strings.Trim(b.m.Sections[i].Emoji, ":"); e != "" {
			add(":" + e + ":")
		}
	}
	conv := func(c *convInfo) {
		if c == nil {
			return
		}
		add(c.statusCode)
		add(c.Topic)
		if c.Doc != "" {
			add(c.Name)
		}
	}
	for _, c := range b.m.Convs {
		conv(c)
	}
	for _, c := range b.ext {
		conv(c)
	}
	b.emojiNames.Store(&names)
}

// drawsEmoji reports whether an emoji_changed is about an emoji the model
// draws (any goroutine). A busy workspace adds emoji all day, and one
// nothing here uses draws no frame.
func (b *backend) drawsEmoji(ev core.Event) bool {
	p := b.emojiNames.Load()
	if p == nil {
		return false // no model yet: its first frame syncs
	}
	if ev.Name == "" && len(ev.Users) == 0 {
		return true // a removal that named none
	}
	return (*p)[ev.Name] || slices.ContainsFunc(ev.Users, func(n string) bool { return (*p)[n] })
}

// topicBlocks is conv's topic parsed with the names and emoji as they are
// now: again for each new row (a "names" event resnapshots) and when the
// emoji map changes. core's TopicDoc is no source for it: core keeps the
// first parse of a text for the session.
func (a *App) topicBlocks(conv *convInfo) []richtext.Block {
	if conv == nil {
		return nil
	}
	c := a.Core()
	if c == nil || conv.Topic == "" {
		return conv.topicDoc
	}
	if v := c.EmojiVersion(); !conv.topicParsed || conv.topicRaw != conv.Topic || conv.topicEmoji != v {
		conv.topicParsed, conv.topicRaw, conv.topicEmoji = true, conv.Topic, v
		conv.topicDoc = c.Mrkdwn(conv.Topic)
	}
	return conv.topicDoc
}

// topicSpans is the first line of conv's topic (topicBlocks).
func (a *App) topicSpans(conv *convInfo) []richtext.Span {
	if conv == nil {
		return nil
	}
	if bs := a.topicBlocks(conv); conv.topicParsed {
		return firstSpans(bs) // not TopicSpans: applySide may have put an older parse back
	}
	return conv.TopicSpans
}

// spanEmojiURL is an Emoji span's image. One without a URL is either
// unnamed when it was converted (KeptEmoji: resolved now) or drawn as its
// characters by design (a hidden Unicode 17 emoji): "" draws its text. Its
// ID is a name, never the image stem theme.EmojiURL takes.
func (a *App) spanEmojiURL(s *richtext.Span) string {
	if s.URL == "" && s.KeptEmoji() {
		if c := a.Core(); c != nil {
			u, _, _ := c.Emoji(s.ID)
			return u
		}
	}
	return s.URL
}

// plainNames is the Resolver for mrkdwn read without a workspace: it knows
// no names. (A nil Resolver panics on a mention.)
type plainNames struct{}

func (plainNames) UserName(string) string                   { return "" }
func (plainNames) ChannelName(string) string                { return "" }
func (plainNames) UsergroupName(string) string              { return "" }
func (plainNames) Emoji(string) (url, text string, ok bool) { return "", "", false }
func (plainNames) SelfID() string                           { return "" }
