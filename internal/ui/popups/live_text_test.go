package popups

import (
	"strings"
	"testing"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/theme"
)

const liveEmojiURL = "https://emoji.example/late-fixture.png"

func liveApp() *core.App {
	return core.New(slack.New(slack.Creds{Token: "xoxc-test", UserID: "USELF", Team: "T1"}), store.New(""))
}

func liveHasEmoji(bs []richtext.Block) bool {
	for _, b := range bs {
		for _, s := range b.Spans {
			if s.Kind == richtext.Emoji && s.URL == liveEmojiURL {
				return true
			}
		}
	}
	return false
}

// A text parsed before emoji.list and a channel's lookup is parsed again
// when each arrives, and not when nothing in it changed.
func TestLiveTextRefresh(t *testing.T) {
	a := liveApp()
	const raw = "ship :late-fixture: in <#C0LATEFIX1>"
	doc := func() richtext.Doc { return richtext.Doc{Blocks: a.Mrkdwn(raw)} }
	var l LiveText
	l.Moved(a, raw)
	v := richview.New(doc(), richview.Options{})
	if liveHasEmoji(v.Doc().Blocks) {
		t.Fatal("precondition: the emoji is known already")
	}
	if l.Refresh(a, raw, v, doc) {
		t.Error("parsed again with nothing new")
	}
	a.S.CustomEmoji.Put("late-fixture", liveEmojiURL)
	if !l.Refresh(a, raw, v, doc) || !liveHasEmoji(v.Doc().Blocks) {
		t.Errorf("the late emoji isn't drawn: %+v", v.Doc())
	}
	a.S.PutConv(slack.Conversation{ID: "C0LATEFIX1", Name: "late-channel", IsChannel: true})
	if !l.Refresh(a, raw, v, doc) || !strings.Contains(richtext.PlainText(v.Doc()), "#late-channel") {
		t.Errorf("the late channel reads %q", richtext.PlainText(v.Doc()))
	}
	a.S.CustomEmoji.Put("unrelated", liveEmojiURL)
	if l.Refresh(a, raw, v, doc) {
		t.Error("an emoji the text doesn't use replaced its document")
	}
}

// A search card built before its sender, a mention and an emoji were
// known takes them when they arrive, its attachments kept once.
func TestSearchCardLateNames(t *testing.T) {
	a := liveApp()
	v := NewSearchView(&tzHost{a: a, th: theme.New(false)}, "synthetic")
	const text = "synthetic :late-fixture: for <#C0LATEFIX1>"
	att := richtext.Block{Kind: richtext.AttachmentBlock, Att: &richtext.Attachment{AuthorName: "Fixture"}}
	v.addMessages(core.SearchResult{Messages: []core.Message{{Channel: "C1", TS: "1700000001.000100", User: "U0LATEFIX1", Text: text,
		Doc: richtext.Doc{Blocks: append(a.Mrkdwn(text), att)}}}, Total: 1, Page: 1, Pages: 1}, 1)
	a.S.CustomEmoji.Put("late-fixture", liveEmojiURL)
	a.S.PutConv(slack.Conversation{ID: "C0LATEFIX1", Name: "late-channel", IsChannel: true})
	a.S.PutUsers([]slack.User{{ID: "U0LATEFIX1", Name: "late", Profile: slack.Profile{DisplayName: "Late Fixture"}}})
	v.refreshCard(0)
	if n := v.cards[0].name; n != "Late Fixture" {
		t.Errorf("sender %q", n)
	}
	var flat strings.Builder
	for _, s := range v.cards[0].flat {
		flat.WriteString(s.Text)
	}
	if !strings.Contains(flat.String(), "#late-channel") {
		t.Errorf("the card reads %q", flat.String())
	}
	if !liveHasEmoji(v.msgs[0].Doc.Blocks) || len(srRestBlocks(v.msgs[0].Doc.Blocks)) != 1 {
		t.Errorf("document %+v", v.msgs[0].Doc.Blocks)
	}
}

// The full profile's status text draws its :codes: as emoji, unescaped.
func TestProfileStatusDoc(t *testing.T) {
	a := liveApp()
	a.S.CustomEmoji.Put("late-fixture", liveEmojiURL)
	d := pfStatusDoc(&tzHost{a: a}, core.User{StatusText: "Q&amp;A :late-fixture:"})
	if !liveHasEmoji(d.Blocks) || !strings.HasPrefix(d.Blocks[0].Spans[0].Text, "Q&A") {
		t.Errorf("status %+v", d)
	}
}
