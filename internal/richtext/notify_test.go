package richtext

import (
	"encoding/json"
	"testing"

	"github.com/some-du6e/clack/internal/slack"
)

// TestNotificationText: a notification's body is Slack's
// convertMessageToPlainText (client-boot 2xQY, through boot-shared Eley
// extractTextFromMessage, blockSpacing "single"): conditions stay
// unexpanded and add nothing, so do fallback_canary and types with no
// converter (no fallback chain, no card); every other block goes through
// its own converter, and blocks that add no text leave the message text.
// The blocks' or the text's body is the whole body: only when both are
// empty do the attachments speak (a message unfurl's blocks, else the
// first fallback, text, pretext or footer).
func TestNotificationText(t *testing.T) {
	sec := func(s string) string { return `{"type":"section","text":{"type":"mrkdwn","text":"` + s + `"}}` }
	rts := func(s string) string {
		return `{"type":"rich_text_section","elements":[{"type":"text","text":"` + s + `"}]}`
	}
	cases := []struct{ name, msg, want string }{
		{"a condition isn't expanded: the message text",
			`{"ts":"1.0","text":"Deploy finished","blocks":[{"type":"condition","cases":[],"default":[` + sec("Deploy finished on desktop") + `]}]}`,
			"Deploy finished"},
		{"a type with no renderable adds nothing, not the card",
			`{"ts":"1.0","text":"x","blocks":[{"type":"expandable"}]}`, "x"},
		{"a fallback_canary's fallback isn't read",
			`{"ts":"1.0","text":"canary text","blocks":[{"type":"fallback_canary","fallback":[` + sec("degraded") + `]}]}`, "canary text"},
		{"blocks with text are their text",
			`{"ts":"1.0","text":"t","blocks":[` + sec("hello") + `,{"type":"expandable"}]}`, "hello"},
		{"the blocks' text is the whole body: an attachment adds nothing",
			`{"ts":"1.0","text":"t","blocks":[` + sec("hello") + `],"attachments":[{"id":1,"text":"att body","fallback":"att body"}]}`,
			"hello"},
		// 2xQY's eh table: alerts aren't supported in messages, a callout
		// converts only for a message summary, cards and calls not at all
		{"an alert adds nothing: the message text",
			`{"ts":"1.0","text":"Release failed","blocks":[{"type":"alert","level":"error","text":{"type":"mrkdwn","text":"the release failed"}}]}`,
			"Release failed"},
		{"a callout adds nothing, not its children",
			`{"ts":"1.0","text":"callout text","blocks":[{"type":"callout","child_blocks":[` + sec("inside") + `]}]}`,
			"callout text"},
		{"a card and a call add nothing",
			`{"ts":"1.0","text":"card text","blocks":[{"type":"card","title":{"type":"plain_text","text":"A card"}},{"type":"call","call_id":"R1","call":{"v1":{"id":"R1","name":"Sync"}}}]}`,
			"card text"},
		{"a container is its title, not its children",
			`{"ts":"1.0","text":"t","blocks":[{"type":"container","title":{"type":"plain_text","text":"Deploy"},"child_blocks":[` + sec("inside") + `]}]}`,
			"Deploy"},
		{"a container's rich_text_title",
			`{"ts":"1.0","text":"t","blocks":[{"type":"container","rich_text_title":{"type":"rich_text","elements":[` + rts("Rich ") + `]},"child_blocks":[]}]}`,
			"Rich"},
		{"a share_shortcut is its workflow's title",
			`{"ts":"1.0","text":"A workflow link","blocks":[{"type":"share_shortcut","function_trigger_id":"Ft0GALLERY1","title":"Request time off"}]}`,
			"Request time off"},
		{"a video block is its title (convertVideoBlockToPlainText), not its description",
			`{"ts":"1.0","text":"","blocks":[{"type":"video","video_url":"https://v.test/v.mp4","thumbnail_url":"https://v.test/t.png","alt_text":"a clip",` +
				`"title":{"type":"plain_text","text":"Launch recap"},"description":{"type":"plain_text","text":"Its description"}}]}`,
			"Launch recap"},
		{"an image block is its title, not its alt text",
			`{"ts":"1.0","text":"t","blocks":[{"type":"image","image_url":"https://i.test/a.png","alt_text":"alt","title":{"type":"plain_text","text":"Chart"}},` +
				`{"type":"image","image_url":"https://i.test/b.png","alt_text":"only alt"}]}`,
			"Chart"},
		{"a section's text and fields, a line each; a context's texts joined by spaces",
			`{"ts":"1.0","text":"t","blocks":[{"type":"section","text":{"type":"mrkdwn","text":"top"},"fields":[{"type":"mrkdwn","text":"f1"},{"type":"plain_text","text":"f2"}],` +
				`"accessory":{"type":"button","action_id":"a","text":{"type":"plain_text","text":"Go"}}},` +
				`{"type":"context","elements":[{"type":"mrkdwn","text":"by"},{"type":"image","image_url":"https://i.test/c.png","alt_text":"pic"},{"type":"plain_text","text":"me"}]},` +
				`{"type":"actions","elements":[{"type":"button","action_id":"b","text":{"type":"plain_text","text":"Ship"}}]}]}`,
			"top\nf1\nf2\nby me"},
		{"a table's rows, cells joined by commas",
			`{"ts":"1.0","text":"t","blocks":[{"type":"table","rows":[[{"type":"raw_text","text":"Item"},{"type":"raw_text","text":"Count"}],[{"type":"raw_text","text":"apples"},{"type":"raw_number","value":4,"text":"4"}]]}]}`,
			"Item, Count\napples, 4"},
		// convertRichTextBlockToPlainText's lists: "<marker> <text>." with
		// no indent, •/◦/■ and 1./a./i. by indent, a check list unordered
		{"list items end with a period and mark their nesting",
			`{"ts":"1.0","text":"t","blocks":[{"type":"rich_text","elements":[` +
				`{"type":"rich_text_list","style":"bullet","elements":[` + rts("one") + `,` + rts("two") + `]},` +
				`{"type":"rich_text_list","style":"bullet","indent":1,"elements":[` + rts("nested") + `]},` +
				`{"type":"rich_text_list","style":"bullet","indent":2,"elements":[` + rts("deeper") + `]},` +
				`{"type":"rich_text_list","style":"ordered","elements":[` + rts("first") + `]},` +
				`{"type":"rich_text_list","style":"ordered","indent":1,"offset":1,"elements":[` + rts("second") + `]},` +
				`{"type":"rich_text_list","style":"ordered","indent":2,"offset":3,"elements":[` + rts("fourth") + `]},` +
				`{"type":"rich_text_list","style":"check","elements":[` + rts("todo") + `]}]}]}`,
			"• one.\n• two.\n◦ nested.\n■ deeper.\n1. first.\nb. second.\niv. fourth.\n• todo."},
		// only when the blocks and the text are both empty: a message
		// unfurl's blocks, else the first attachment's fallback
		{"no text anywhere: a message unfurl's blocks",
			`{"ts":"1.0","text":"","blocks":[{"type":"divider"}],"attachments":[{"id":1,"is_msg_unfurl":true,"fallback":"fb","blocks":[` + sec("the shared message") + `]}]}`,
			"the shared message"},
		// extractTextFromMessage converts them without blockSpacing "single"
		{"a message unfurl's blocks, a blank line apart",
			`{"ts":"1.0","text":"","attachments":[{"id":1,"is_msg_unfurl":true,"fallback":"fb","blocks":[` + sec("first") + `,` + sec("second") + `]}]}`,
			"first\n\nsecond"},
		{"no text anywhere: the attachment's fallback",
			`{"ts":"1.0","text":"","blocks":[{"type":"divider"}],"attachments":[{"id":1,"text":"att body","fallback":"att fallback"}]}`,
			"att fallback"},
	}
	for _, c := range cases {
		if got := notificationTextOf(t, c.msg); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// asTextRes is a viewer with emoji_mode as_text.
type asTextRes struct{ fakeRes }

func (asTextRes) EmojiAsText() bool { return true }

// TestNotificationTextEmoji: extractTextFromMessage converts emoji to
// their text under shouldRenderEmojiAsText (client-boot pfK8), else to
// unicode, in the blocks and in the text alike.
func TestNotificationTextEmoji(t *testing.T) {
	for _, c := range []struct{ name, msg string }{
		{"blocks", `{"ts":"1.0","text":"hi :smile:","blocks":[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[` +
			`{"type":"text","text":"hi "},{"type":"emoji","name":"smile"}]}]}]}`},
		{"text", `{"ts":"1.0","text":"hi :smile:"}`},
	} {
		m := msg(t, c.msg)
		if got := NotificationMessageText(R, m, nil); got != "hi \U0001F604" {
			t.Errorf("%s: %q, want the emoji itself", c.name, got)
		}
		var as asTextRes
		if got := NotificationMessageText(as, m, nil); got != "hi :smile:" {
			t.Errorf("%s with emoji_mode as_text: %q, want \"hi :smile:\"", c.name, got)
		}
	}
}

// TestSearchText: search previews give MessageBlocks
// NoUnsupportedBlockNotice (boot-shared vVRo), so the unsupported-block
// card adds nothing to a result's text; a fallback payload still does.
func TestSearchText(t *testing.T) {
	d := blocksMsg(t, `[{"type":"section","text":{"type":"mrkdwn","text":"release notes"}},{"type":"expandable"},
		{"type":"fallback_canary","fallback":[{"type":"section","text":{"type":"mrkdwn","text":"degraded"}}]}]`)
	if got, want := searchTextOf(*d), "release notes\ndegraded"; got != want {
		t.Errorf("search text %q, want %q", got, want)
	}
}

// notificationTextOf is a file-less message's notification text:
// NotificationMessageText, else NotificationAttachmentText (red branches
// stub it with the drawn Doc's plain text, the old notification body).
func notificationTextOf(t *testing.T, msgJSON string) string {
	t.Helper()
	m := msg(t, msgJSON)
	if s := NotificationMessageText(R, m, nil); s != "" {
		return s
	}
	return NotificationAttachmentText(R, m, nil)
}

// searchTextOf is SearchText (red branches stub it with PlainText).
func searchTextOf(d Doc) string { return SearchText(d) }

// TestFileTypeLikeSlack: FileType is getFileType (client-boot 2grX) over
// vITP's predicates; expected kinds from 2grX and vITP running in node
// (CDN build 35b42de8b870) over these files. Synthetic files.
func TestFileTypeLikeSlack(t *testing.T) {
	for _, c := range []struct{ file, want string }{
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":" Q3 &amp; Q4 &lt;plan&gt; ","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}`, "generic"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"   ","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}`, "generic"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}`, "generic"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted","initial_comment":{"comment":"c"}}`, "generic"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}`, "generic"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"image/png","filetype":"png","pretty_type":"PNG","mode":"hosted","thumb_360":"https://files.example.invalid/t360.png"}`, "image"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"image/png","filetype":"png","pretty_type":"PNG","mode":"hosted","thumb_360":"https://files.example.invalid/t360.png"}`, "image"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"image/png","filetype":"png","pretty_type":"PNG","mode":"hosted"}`, "generic"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"image/png","filetype":"png","pretty_type":"PNG","mode":"hidden_by_limit","thumb_360":"https://files.example.invalid/t360.png"}`, "generic"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"text/x-python","filetype":"python","pretty_type":"Python","mode":"snippet"}`, "snippet"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"text/x-python","filetype":"python","pretty_type":"Python","mode":"snippet","initial_comment":{"comment":"c"}}`, "snippet"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"text/x-python","filetype":"python","pretty_type":"Python","mode":"snippet"}`, "snippet"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"text/x-python","filetype":"python","pretty_type":"","mode":"snippet"}`, "snippet"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"text/x-python","filetype":"python","pretty_type":"C&C","mode":"snippet"}`, "snippet"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"email","pretty_type":"Email","mode":"email"}`, "email"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"email","pretty_type":"Email","mode":"email","initial_comment":{"comment":"c"}}`, "email"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"post","pretty_type":"Post","mode":"post"}`, "post"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"docs","pretty_type":"Doc","mode":"docs"}`, "post"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"space","pretty_type":"Post","mode":"space"}`, "post"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"quip","pretty_type":"Canvas","mode":"quip"}`, "quip"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"quip","pretty_type":"Canvas","mode":"post"}`, "quip"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"audio/mpeg","filetype":"mp3","pretty_type":"MP3","mode":"snippet"}`, "audio"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"video/mp4","filetype":"mp4","pretty_type":"MPEG 4 Video","mode":"hosted"}`, "video"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"list","pretty_type":"List","mode":"list"}`, "list"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"Report","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}`, "generic"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"Audio clip","mimetype":"audio/mp4","filetype":"m4a","pretty_type":"Binary","mode":"hosted","subtype":"slack_audio"}`, "audio"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"Video clip","mimetype":"video/mp4","filetype":"mp4","pretty_type":"Binary","mode":"hosted","subtype":"slack_video"}`, "video"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"audio/mp4","filetype":"m4a","pretty_type":"Binary","mode":"hosted","subtype":"slack_audio"}`, "audio"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"video/mp4","filetype":"mp4","pretty_type":"Binary","mode":"hosted","subtype":"slack_video"}`, "video"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted","subtype":"slack_audio"}`, "generic"},
		{`{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted","subtype":"slack_video"}`, "video"},
	} {
		var f slack.File
		if err := json.Unmarshal([]byte(c.file), &f); err != nil {
			t.Fatalf("%s: %v", c.file, err)
		}
		if got := fileTypeOf(&f); got != c.want {
			t.Errorf("%s: %q, Slack %q", c.file, got, c.want)
		}
	}
}

// TestNoteFilesOf: a notification reads the first file's title, uploader,
// pretty_type, kind and whether it carries an initial_comment (any value
// JavaScript reads as true), and the clips among all the files (the first
// clip's subtype picks audio); no files, or an empty list, is none.
func TestNoteFilesOf(t *testing.T) {
	files := func(s string) []slack.File {
		var fs []slack.File
		if err := json.Unmarshal([]byte(s), &fs); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		return fs
	}
	if n := noteFilesOf(nil); n != nil {
		t.Errorf("no files: %+v, want nil", n)
	}
	if n := noteFilesOf(files(`[]`)); n != nil {
		t.Errorf("an empty list: %+v, want nil", n)
	}
	n := noteFilesOf(files(`[{"id":"F1","title":"Plan","user":"U2","pretty_type":"Python","mode":"snippet","initial_comment":{"comment":"c"}},` +
		`{"id":"F2","subtype":"slack_video"},{"id":"F3","subtype":"slack_audio"}]`))
	want := NoteFiles{Title: "Plan", User: "U2", PrettyType: "Python", Kind: "snippet", Commented: true, Clips: 2, AudioClip: false}
	if n == nil || *n != want {
		t.Errorf("files: %+v, want %+v", n, want)
	}
	for _, c := range []struct {
		comment string
		want    bool
	}{{`null`, false}, {`false`, false}, {`""`, false}, {`0`, false}, {`{}`, true}, {`"c"`, true}, {`1`, true}} {
		n := noteFilesOf(files(`[{"id":"F1","initial_comment":` + c.comment + `}]`))
		if n == nil || n.Commented != c.want {
			t.Errorf("initial_comment %s: %+v, want commented %v", c.comment, n, c.want)
		}
	}
	if n := noteFilesOf(files(`[{"id":"F1"},{"id":"F2","subtype":"slack_audio"}]`)); n == nil || n.Clips != 1 || !n.AudioClip {
		t.Errorf("a file and an audio clip: %+v, want one audio clip", n)
	}
}

// TestNoteFilesOfStoreCopy: with the file store's copy of the first file
// (Eley's getFileById), the title, uploader, pretty_type, kind and
// comment come from it, the clips from the message's own files (Qre6
// reads t.files).
func TestNoteFilesOfStoreCopy(t *testing.T) {
	var fs []slack.File
	if err := json.Unmarshal([]byte(`[{"id":"F1","file_access":"check_file_info","user":"U1"},{"id":"F2","subtype":"slack_audio"}]`), &fs); err != nil {
		t.Fatal(err)
	}
	var held slack.File
	if err := json.Unmarshal([]byte(`{"id":"F1","title":"Q3 report","user":"U2","pretty_type":"PNG","mimetype":"image/png","filetype":"png","mode":"hosted",`+
		`"url_private":"https://files.example.invalid/f","thumb_360":"https://files.example.invalid/t360.png","initial_comment":{"comment":"c"},"subtype":"slack_video"}`), &held); err != nil {
		t.Fatal(err)
	}
	want := NoteFiles{Title: "Q3 report", User: "U2", PrettyType: "PNG", Kind: "image", Commented: true, Clips: 1, AudioClip: true}
	if n := noteFilesFrom(fs, &held); n == nil || *n != want {
		t.Errorf("the store's copy: %+v, want %+v", n, want)
	}
	if n := noteFilesFrom(fs, nil); n == nil || n.Title != "" || n.User != "U1" || n.Kind != "generic" {
		t.Errorf("the message's own copy: %+v, want its stub's", n)
	}
}

// TestNoteFileTitle: getFileTitle unescapes lodash's five entities and
// trims JavaScript's whitespace (U+FEFF and no-break spaces go, U+0085
// stays: String.prototype.trim in node).
func TestNoteFileTitle(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{" Q3 &amp; Q4 &lt;plan&gt; ", "Q3 & Q4 <plan>"},
		{"&quot;x&quot; &#39;y&#39; &amp;amp;", "\"x\" 'y' &amp;"},
		{"\ufeff a \u0085\u00a0", "a \u0085"},
		{"   ", ""},
	} {
		if got := noteFileTitle(c.in); got != c.want {
			t.Errorf("%q: %q, want %q", c.in, got, c.want)
		}
	}
}

// The notification file API (red branches stub these).
func fileTypeOf(f *slack.File) string        { return FileType(f) }
func noteFilesOf(fs []slack.File) *NoteFiles { return NoteFilesOf(fs, nil) }
func noteFileTitle(title string) string      { return NoteFileTitle(title) }

// noteFilesFrom is NoteFilesOf with the file store's copy of the first
// file.
func noteFilesFrom(fs []slack.File, first *slack.File) *NoteFiles { return NoteFilesOf(fs, first) }
