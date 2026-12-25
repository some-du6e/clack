package popups

import (
	"fmt"
	"slices"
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

func TestPopupsSearchCards(t *testing.T) {
	t.Run("liveTextRefresh", testLiveTextRefresh)
	t.Run("profileStatusDoc", testProfileStatusDoc)
}

// A text parsed before emoji.list and a channel's lookup is parsed again
// when each arrives, and not when nothing in it changed.
func testLiveTextRefresh(t *testing.T) {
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

func TestSearchCards(t *testing.T) {
	t.Run("searchCardLateNames", testSearchCardLateNames)
	t.Run("searchCardsDrawEveryAttachment", testSearchCardsDrawEveryAttachment)
	t.Run("searchBodyTextFallbacks", testSearchBodyTextFallbacks)
	t.Run("searchPreviewKeepsListsAndQuotes", testSearchPreviewKeepsListsAndQuotes)
	t.Run("searchCardAttachmentKeysByIndex", testSearchCardAttachmentKeysByIndex)
	t.Run("searchCardHighlightsPrefixes", testSearchCardHighlightsPrefixes)
	t.Run("searchTitleFollowsDroppedModifiers", testSearchTitleFollowsDroppedModifiers)
	t.Run("searchCanvasTitleEmojiLate", testSearchCanvasTitleEmojiLate)
	t.Run("searchCardTextClickOpensMessage", testSearchCardTextClickOpensMessage)
	t.Run("searchDensityCard", testSearchDensityCard)
	t.Run("searchDensityCardOff", testSearchDensityCardOff)
	t.Run("searchTitleDisplaysQuery", testSearchTitleDisplaysQuery)
	t.Run("searchRowTextLikeSlack", testSearchRowTextLikeSlack)
	t.Run("searchClippedBodyFades", testSearchClippedBodyFades)
	t.Run("searchCardTimeIsALink", testSearchCardTimeIsALink)
}

// A search card built before its sender, a mention and an emoji were
// known takes them when they arrive, its attachments kept once.
func testSearchCardLateNames(t *testing.T) {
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
func testProfileStatusDoc(t *testing.T) {
	a := liveApp()
	a.S.CustomEmoji.Put("late-fixture", liveEmojiURL)
	d := pfStatusDoc(&tzHost{a: a}, core.User{StatusText: "Q&amp;A :late-fixture:"})
	if !liveHasEmoji(d.Blocks) || !strings.HasPrefix(d.Blocks[0].Spans[0].Text, "Q&A") {
		t.Errorf("status %+v", d)
	}
}

// linkFollowHost is a Host with Slack's Link (the ui root's FollowLink),
// which takes this workspace's links and leaves another's.
type linkFollowHost struct {
	*tzHost
	follows []string
}

func (h *linkFollowHost) FollowLink(u string, openRoot bool) bool {
	h.follows = append(h.follows, fmt.Sprintf("%s openRoot=%v", u, openRoot))
	return strings.Contains(u, "fakeclub.slack.com/")
}

func catchBrowser(t *testing.T) *[]string {
	var opened []string
	prev := openBrowser
	openBrowser = func(u string) { opened = append(opened, u) }
	t.Cleanup(func() { openBrowser = prev })
	return &opened
}

// TestTopicLinksFollowSlackLinks: a link in the channel card's or the
// About page's topic is Slack's Link: in the client when it's one, with
// openThreadForRootMessage for the topic's mrkdwn links (BaseMrkdwnLink),
// else the browser. Clack opened every topic link in the browser.
func TestTopicLinksFollowSlackLinks(t *testing.T) {
	opened := catchBrowser(t)
	h := &linkFollowHost{tzHost: &tzHost{}}
	th := topicHandler{h: h}
	perma := "https://fakeclub.slack.com/archives/C0THPUBLIC1/p1762516000000100"
	other := "https://example.com/synthetic-runbook"
	th.OpenURL(perma)
	if m, ok := any(th).(interface{ OpenMrkdwnLink(url, text string) }); ok {
		m.OpenMrkdwnLink(perma, "the launch thread")
	} else {
		t.Errorf("a topic's mrkdwn link has no click of its own: a thread's parent wouldn't open its thread")
	}
	th.OpenURL(other)
	if want := []string{perma + " openRoot=false", perma + " openRoot=true", other + " openRoot=false"}; !slices.Equal(h.follows, want) {
		t.Errorf("Link clicks %q\nwant %q", h.follows, want)
	}
	if !slices.Equal(*opened, []string{other}) {
		t.Errorf("opened in the browser %q, want only the link outside Slack", *opened)
	}
}

// TestSearchCardForeignPermalinkOpensBrowser: a search result's forwarded
// message from another workspace is a permalink Slack's Link can't place
// (jumpToMessage finds no target workspace): openPermalink opens it in a
// new tab, and the conversation isn't a recent one. Clack navigated to a
// conversation it couldn't load, and recorded it in the recents.
func TestSearchCardForeignPermalinkOpensBrowser(t *testing.T) {
	srResetRecents()
	t.Cleanup(srResetRecents)
	opened := catchBrowser(t)
	h := &linkFollowHost{tzHost: &tzHost{}}
	card := &srAttCard{v: &SearchView{h: h}, m: core.Message{TS: "1762516000.000100", Channel: "C0THPUBLIC1"}}
	foreign := "https://otherco.slack.com/archives/C0FOREIGN01/p1762516060000100"
	card.open(srAttItem{kind: "message", link: foreign})
	if !slices.Equal(*opened, []string{foreign}) {
		t.Errorf("opened in the browser %q, want the foreign permalink", *opened)
	}
	if len(h.navs) > 0 {
		t.Errorf("the foreign permalink navigated to %q", h.navs)
	}
	srMu.Lock()
	recents := slices.Clone(srRecentConvs)
	srMu.Unlock()
	if slices.Contains(recents, "C0FOREIGN01") {
		t.Errorf("the foreign conversation is a recent one: %q", recents)
	}
}
