package richtext

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/some-du6e/clack/internal/slack"
)

// Synthetic fixtures only (scraping policy). Shapes from the live
// message_mention and is_msg_unfurl payloads (2026-11-08, keys only).

type kindRes struct{ fakeRes }

var kinds = map[string]string{"C1": "public", "G1": "private", "D1": "im", "M1": "mpim"}

func (kindRes) ChannelName(id string) string {
	return map[string]string{"C1": "general", "G1": "secret", "D1": "alice", "M1": "mpdm-alice--bob--me-1"}[id]
}
func (kindRes) ConvKind(id string) (string, bool) { k, ok := kinds[id]; return k, ok }

func TestMessageMentionLabel(t *testing.T) {
	cases := []struct {
		ch, author string
		label      string
		lock, off  bool
	}{
		{"C1", "U1", "alice in #general", false, false},
		{"G1", "U1", "alice in secret", true, false},
		{"D1", "U1", "alice", false, false},
		{"D1", "USELF", "me with alice", false, false},
		{"M1", "U1", "alice with alice, bob, me", false, false},
		{"C1", "U404", "Unknown author in #general", false, false},
		{"CNOPE", "U1", "Private message", false, true},
	}
	for _, c := range cases {
		label, lock, pre, off := MessageMentionLabel(kindRes{}, c.ch, c.author)
		if label != c.label || lock != c.lock || off != c.off {
			t.Errorf("%s/%s: %q lock=%v off=%v, want %q %v %v", c.ch, c.author, label, lock, off, c.label, c.lock, c.off)
		}
		if lock && label[pre:] != "secret" {
			t.Errorf("lock split %q at %d", label, pre)
		}
	}
}

func TestMessageMentionElement(t *testing.T) {
	var m slack.Message
	_ = json.Unmarshal([]byte(`{"ts":"2.0","blocks":[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[
		{"type":"text","text":"see "},
		{"type":"message_mention","message_ts":"1700000000.000100","channel_id":"C1","text":"https://ws.slack.com/archives/C1/p1700000000000100","url":"https://ws.slack.com/archives/C1/p1700000000000100","author_id":"U1"}]}]}]}`), &m)
	d := FromMessage(kindRes{}, &m)
	// the element's own ids go with the pill: its click is jumpToMessage
	// ({channelId, ts: message_ts, threadTs: thread_ts}) (p9lB)
	want := []Block{para(tx("see "), Span{Kind: MessageMention, Text: "alice in #general", URL: "https://ws.slack.com/archives/C1/p1700000000000100",
		ID: "1700000000.000100", Chan: "C1"})}
	eq(t, "mention", d.Blocks, want)
	eq(t, "mention plain", PlainText(d), "see alice in #general")

	// a thread's parent or a reply: thread_ts (getMessageThreadTs); a
	// message that can't be shown now keeps them, and its URL, as it is
	// read again when drawn (slugs.go) and links once it can be
	var m2 slack.Message
	_ = json.Unmarshal([]byte(`{"ts":"2.0","blocks":[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[
		{"type":"message_mention","message_ts":"1700000060.000100","channel_id":"C1","thread_ts":"1700000000.000100","url":"https://ws.slack.com/archives/C1/p1700000060000100?thread_ts=1700000000.000100","author_id":"U1"},
		{"type":"message_mention","message_ts":"1700000000.000100","channel_id":"CNOPE","thread_ts":"1700000000.000100","url":"https://ws.slack.com/archives/CNOPE/p1700000000000100","author_id":"U1"}]}]}]}`), &m2)
	d = FromMessage(kindRes{}, &m2)
	want = []Block{para(
		Span{Kind: MessageMention, Text: "alice in #general", URL: "https://ws.slack.com/archives/C1/p1700000060000100?thread_ts=1700000000.000100",
			ID: "1700000060.000100", Chan: "C1", ThreadTS: "1700000000.000100"},
		Span{Kind: MessageMention, Text: "Private message", URL: "https://ws.slack.com/archives/CNOPE/p1700000000000100",
			ID: "1700000000.000100", Chan: "CNOPE", ThreadTS: "1700000000.000100", Off: true})}
	eq(t, "mention in a thread", d.Blocks, want)
}

// slugRes reads the linked message itself (MessageSlugger), as core's
// conversions do: msgs are the messages it holds, by channel/ts.
type slugRes struct {
	kindRes
	msgs map[string]SlugMessage
}

func (r slugRes) SlugMessage(ch, ts string) (SlugMessage, bool) {
	m, ok := r.msgs[ch+"/"+ts]
	return m, ok
}

// With a resolver that reads the linked message, the label names that
// message's sender, whatever the element's author_id says (or lacks): a
// message it doesn't hold is "Private message", disabled, still carrying
// its URL; a sender nothing names yet is "Unknown author"; a DM's name
// can be the slugger's (mentions_full_names_only_pref's k).
func TestMessageSlugLabelReadsTheMessage(t *testing.T) {
	r := slugRes{msgs: map[string]SlugMessage{
		"C1/1.000100": {Author: "bob"},
		"C1/1.000200": {},
		"D1/1.000300": {Author: "alice"},
		"D1/1.000400": {Author: "me", Self: true},
		"D1/1.000500": {Author: "me", Conv: "Alice Liddell", Self: true},
		"G1/1.000600": {Author: "bob"},
	}}
	cases := []struct {
		ch, ts, author string
		label          string
		off            bool
	}{
		{"C1", "1.000100", "U1", "bob in #general", false},
		{"C1", "1.000100", "", "bob in #general", false},
		{"C1", "1.000200", "U1", "Unknown author in #general", false},
		{"D1", "1.000300", "", "alice", false},
		{"D1", "1.000400", "", "me with alice", false},
		{"D1", "1.000500", "", "me with Alice Liddell", false},
		{"G1", "1.000600", "", "bob in secret", false},
		{"C1", "1.000900", "U1", "Private message", true},
		{"CNOPE", "1.000100", "", "Private message", true},
	}
	for _, c := range cases {
		var m slack.Message
		el := `{"type":"message_mention","message_ts":"` + c.ts + `","channel_id":"` + c.ch + `","url":"https://ws.slack.com/archives/` + c.ch + `/p1"`
		if c.author != "" {
			el += `,"author_id":"` + c.author + `"`
		}
		_ = json.Unmarshal([]byte(`{"ts":"2.0","blocks":[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[`+el+`}]}]}]}`), &m)
		d := FromMessage(r, &m)
		if len(d.Blocks) != 1 || len(d.Blocks[0].Spans) != 1 {
			t.Fatalf("%s/%s: blocks %+v", c.ch, c.ts, d.Blocks)
		}
		sp := d.Blocks[0].Spans[0]
		if sp.Text != c.label || sp.Off != c.off || sp.Chan != c.ch || sp.ID != c.ts || sp.URL == "" {
			t.Errorf("%s/%s (author_id %q): %+v, want %q off=%v", c.ch, c.ts, c.author, sp, c.label, c.off)
		}
		if c.ch == "G1" && (!sp.Lock || sp.Text[sp.Pre:] != "secret") {
			t.Errorf("private channel's lock: %+v", sp)
		}
	}
}

func TestMessageUnfurlCard(t *testing.T) {
	att := func(extra string) Block {
		var m slack.Message
		raw := `{"ts":"2.0","text":"x","attachments":[{"id":1,"is_msg_unfurl":true,"author_id":"U1","author_name":"alice","author_subname":"Alice A",
			"author_icon":"https://i.test/a.png","author_link":"https://ws.slack.com/team/U1","channel_team":"T1","fallback":"[x] alice: hi",
			"footer":"Slack Conversation","from_url":"https://ws.slack.com/archives/C1/p1700000000000100","original_url":"https://ws.slack.com/archives/C1/p1700000000000100",
			"mrkdwn_in":["text"],"text":"hi","ts":"1700000000.000100",
			"blocks":[{"type":"rich_text","block_id":"b","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"hi from blocks"}]}]}]` + extra + `}]}`
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		return FromMessage(kindRes{}, &m).Blocks[1]
	}
	a := att(`,"channel_id":"C1"`).Att
	if !a.MsgCard || a.AuthorName != "alice" || a.AuthorID != "U1" || a.MsgTS != "1700000000.000100" || a.Footer != nil || a.Color != "" {
		t.Fatalf("card: %+v", a)
	}
	eq(t, "text", a.Text, []Block{para(tx("hi from blocks"))})
	eq(t, "posted", a.Context, []Span{tx("Posted in "), {Kind: Channel, Text: "general", ID: "C1"}})
	if a.ContextLink != a.FromURL || a.ContextLock {
		t.Errorf("link %q lock %v", a.ContextLink, a.ContextLock)
	}
	if a := att(`,"channel_id":"G1"`).Att; !a.ContextLock {
		t.Error("private channel: lock")
	}
	eq(t, "reply", att(`,"channel_id":"C1","is_reply_unfurl":true`).Att.Context, []Span{tx("From a thread in "), {Kind: Channel, Text: "general", ID: "C1"}})
	eq(t, "root", att(`,"channel_id":"C1","is_thread_root_unfurl":true`).Att.Context, []Span{tx("Thread in "), {Kind: Channel, Text: "general", ID: "C1"}})
	eq(t, "dm", att(`,"channel_id":"D1"`).Att.Context, []Span{tx("Direct Message")})
	eq(t, "mpim", att(`,"channel_id":"M1"`).Att.Context, []Span{tx("Direct Message")})
	if a := att(`,"channel_id":"CNOPE"`).Att; a.ContextLink != "" || len(a.Context) != 1 || a.Context[0].Text != "From a private conversation" {
		t.Errorf("unknown channel: %+v", a.Context)
	}
	if a := att(``).Att; a.Context[0].Text != "From another organization" {
		t.Errorf("no channel: %+v", a.Context)
	}
}

// memberRes adds Slack's member names (MemberNamer) to kindRes: U1's
// display name is "ally" and its real name a lone zero-width space, as
// some people set theirs; U404 isn't loaded.
type memberRes struct{ kindRes }

func (memberRes) MemberName(id string) (string, bool) {
	if id == "U1" {
		return "ally", true
	}
	return "", false
}

func (memberRes) MemberAvatar(id string) string {
	if id == "U1" {
		return "https://avatars.test/U1-72.png"
	}
	return ""
}

// The slug's author is getMessageSenderNameFromState's member name
// (MemberNamer), not the resolver's plain UserName.
func TestMessageMentionLabelMemberName(t *testing.T) {
	if label, _, _, _ := MessageMentionLabel(memberRes{}, "C1", "U1"); label != "ally in #general" {
		t.Errorf("label %q, want the member's name", label)
	}
	if label, _, _, _ := MessageMentionLabel(memberRes{}, "C1", "U404"); label != "Unknown author in #general" {
		t.Errorf("unknown member: %q", label)
	}
	if label, _, _, _ := MessageMentionLabel(kindRes{}, "C1", "U1"); label != "alice in #general" {
		t.Errorf("without MemberNamer: %q", label)
	}
}

// A message unfurl with an author_id draws the member: their name and
// picture (CardMember), while author_name / author_icon (the server's
// real name, a zero-width space here, and a 48px picture) stay as the
// attachment had them for plugins.
func TestMessageUnfurlCardMember(t *testing.T) {
	card := func(r Resolver, author string) *Attachment {
		var m slack.Message
		raw := `{"ts":"2.0","text":"x","attachments":[{"id":1,"is_msg_unfurl":true,"author_id":"` + author + `","author_name":"​",
			"author_subname":"​","author_icon":"https://avatars.test/U1-48.png","channel_id":"C1",
			"from_url":"https://ws.slack.com/archives/C1/p1700000000000100","ts":"1700000000.000100","text":"hi"}]}`
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		for _, b := range FromMessage(r, &m).Blocks {
			if b.Att != nil {
				return b.Att
			}
		}
		t.Fatal("no attachment block")
		return nil
	}
	a := card(memberRes{}, "U1")
	if !a.MsgCard || !a.CardMember || a.CardAuthor != "ally" || a.CardAvatar != "https://avatars.test/U1-72.png" {
		t.Errorf("member card: member %v author %q avatar %q", a.CardMember, a.CardAuthor, a.CardAvatar)
	}
	if a.AuthorName != "​" || a.AuthorIcon != "https://avatars.test/U1-48.png" {
		t.Errorf("the attachment's own author fields changed: %q %q", a.AuthorName, a.AuthorIcon)
	}
	if a := card(memberRes{}, "U404"); a.CardMember || a.CardAuthor != "" {
		t.Errorf("unknown member: %+v", a)
	}
	if a := card(kindRes{}, "U1"); a.CardMember {
		t.Error("a resolver without MemberNamer marked the card's member")
	}
}

// A quoted message that is only attachments (an app's post) arrives with an
// empty body and its content in "children": the card draws them, link
// unfurls first, without ids (no remove button) and without hidden ones.
func TestMessageUnfurlCardChildren(t *testing.T) {
	var m slack.Message
	raw := `{"ts":"2.0","text":"x","attachments":[{"id":1,"is_msg_unfurl":true,"author_id":"U1","channel_id":"C1",
		"from_url":"https://ws.slack.com/archives/C1/p1700000000000100","ts":"1700000000.000100","children":[
		{"id":1,"color":"36a64f","fallback":"fb","blocks":[{"type":"section","text":{"type":"mrkdwn","text":"attached body"}}]},
		{"id":2,"hidden":true,"text":"hidden"},
		{"id":3,"from_url":"https://example.test/a","title":"A link","text":"preview"}]}]}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	var card Block
	for _, b := range FromMessage(kindRes{}, &m).Blocks {
		if b.Att != nil && b.Att.MsgCard {
			card = b
		}
	}
	if len(card.Children) != 2 {
		t.Fatalf("children: %d %+v", len(card.Children), card.Children)
	}
	link, plain := card.Children[0], card.Children[1]
	if link.Att == nil || link.Att.FromURL != "https://example.test/a" || link.Att.ID != "" {
		t.Errorf("link unfurl first, without an id: %+v", link.Att)
	}
	if plain.Att == nil || !plain.Att.Kit || plain.Att.Color != "#36A64F" {
		t.Fatalf("plain attachment: %+v", plain.Att)
	}
	if len(plain.Att.Text) != 1 {
		t.Fatalf("body: %+v", plain.Att.Text)
	}
	eq(t, "body", plain.Att.Text[0].Spans, []Span{tx("attached body")})
}

// The card's body is the first message_blocks entry's blocks, else blocks,
// else text (Slack's getNormalizedBlocks), with the pretext above the card.
// Its image_url and fallback aren't drawn.
func TestMessageUnfurlCardBody(t *testing.T) {
	const section = `[{"type":"section","text":{"type":"mrkdwn","text":"%s"}}]`
	msgBlocks := `"message_blocks":[{"message":{"blocks":` + strings.Replace(section, "%s", "from message_blocks", 1) + `}}]`
	blocks := `"blocks":` + strings.Replace(section, "%s", "from blocks", 1)
	for _, tc := range []struct{ name, fields, want string }{
		{"message_blocks first", msgBlocks + "," + blocks, "from message_blocks"},
		{"blocks next", `"message_blocks":[{"message":{}}],` + blocks, "from blocks"},
		{"text last", `"message_blocks":[]`, "from text"},
	} {
		var m slack.Message
		raw := `{"ts":"2.0","attachments":[{"is_msg_unfurl":true,"channel_id":"C1","pretext":"above","text":"from text",
			"fallback":"fb","image_url":"https://example.test/a.png",` + tc.fields + `}]}`
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		d := FromMessage(kindRes{}, &m)
		if len(d.Blocks) != 1 || d.Blocks[0].Att == nil {
			t.Fatalf("%s: %+v", tc.name, d.Blocks)
		}
		a := d.Blocks[0].Att
		if len(a.Text) != 1 || SpansText(a.Text[0].Spans) != tc.want {
			t.Errorf("%s: body %+v, want %q", tc.name, a.Text, tc.want)
		}
		if got := SpansText(a.Pretext); got != "above" {
			t.Errorf("%s: pretext %q", tc.name, got)
		}
		if a.Image != nil {
			t.Errorf("%s: the card took image_url", tc.name)
		}
	}
}
