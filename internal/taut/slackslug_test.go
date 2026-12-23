package taut

import (
	"reflect"
	"testing"
)

// A plugin turns the composer's delta into blocks itself (OwlMode's
// blocks.fromDraft): a message or link slug must come out as Slack's
// createSlugChunkFromOp writes it, not as its label in plain text.
func TestFromDraftSlugs(t *testing.T) {
	h := newHarness(t)
	var got []map[string]any
	h.jsInto(`const blocks = await T.blocks.fromDraft([
		{insert: 'someone in #synthetic', attributes: {slackslug: {type: 'message', id: '1700000000.000200', label: 'someone in #synthetic',
			secondaryObjectId: 'C0SYNTH', url: 'https://x.slack.com/archives/C0SYNTH/p1700000000000200', authorId: 'U0SYNTH', tertiaryObjectId: '1700000000.000100'}}},
		{insert: ' '},
		{insert: 'a page', attributes: {slackslug: {type: 'link', id: 'https://example.com/a', url: 'https://example.com/a', label: 'a page'}}},
		{insert: '\n'},
	]); return blocks[0].elements[0].elements`, &got)
	want := []map[string]any{
		{"type": "message_mention", "message_ts": "1700000000.000200", "channel_id": "C0SYNTH",
			"text": "https://x.slack.com/archives/C0SYNTH/p1700000000000200", "url": "https://x.slack.com/archives/C0SYNTH/p1700000000000200",
			"author_id": "U0SYNTH", "thread_ts": "1700000000.000100"},
		{"type": "text", "text": " "},
		{"type": "link", "url": "https://example.com/a", "text": "a page", "truncated": true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("elements = %v\nwant %v", got, want)
	}
}
