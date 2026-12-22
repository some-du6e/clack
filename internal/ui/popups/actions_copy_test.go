package popups

import (
	"testing"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
)

func TestActMsgTextSkipsEmbedAttachments(t *testing.T) {
	msg := core.Message{
		Text: "https://example.invalid/post hmm",
		Doc: richtext.Doc{
			Blocks: []richtext.Block{
				{
					Kind: richtext.Paragraph,
					Spans: []richtext.Span{
						{Kind: richtext.Link, Text: "https://example.invalid/post", URL: "https://example.invalid/post"},
						{Kind: richtext.Text, Text: " hmm"},
					},
				},
				{
					Kind: richtext.AttachmentBlock,
					Att: &richtext.Attachment{
						FromURL: "https://example.invalid/post",
						Title:   []richtext.Span{{Kind: richtext.Text, Text: "Example Post Title"}},
						Text: []richtext.Block{
							{Kind: richtext.Paragraph, Spans: []richtext.Span{{Kind: richtext.Text, Text: "Unfurled embed body"}}},
						},
					},
				},
			},
		},
	}
	if got, want := actMsgText(msg), "https://example.invalid/post hmm"; got != want {
		t.Errorf("actMsgText with embed = %q, want %q", got, want)
	}

	// A legacy attachment-only bot message with no body text still falls back
	// to its attachment text.
	legacy := core.Message{
		Doc: richtext.Doc{
			Blocks: []richtext.Block{
				{
					Kind: richtext.AttachmentBlock,
					Att: &richtext.Attachment{
						Title: []richtext.Span{{Kind: richtext.Text, Text: "Deploy succeeded"}},
					},
				},
			},
		},
	}
	if got, want := actMsgText(legacy), "Deploy succeeded"; got != want {
		t.Errorf("actMsgText attachment-only = %q, want %q", got, want)
	}
}
