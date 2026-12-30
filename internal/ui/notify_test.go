package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/font"
	"gioui.org/op/paint"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/desktop"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/jsrt"
	"github.com/some-du6e/clack/internal/logtag"
	"github.com/some-du6e/clack/internal/media"
	"github.com/some-du6e/clack/internal/media/mediatest"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/huddleui"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// heldNames is a resolver whose store holds these members' names
// (MemberName, getPrefCompliantMemberName of getMemberById).
type heldNames struct {
	noResolver
	names map[string]string
}

func (h heldNames) MemberName(id string) (string, bool) {
	n, ok := h.names[id]
	return n, ok
}

// MemberNameHeld is the read before notify-file-meta-2 (red branches).
func (h heldNames) MemberNameHeld(id string) (string, bool) { return h.MemberName(id) }

func TestNotifyCases(t *testing.T) {
	t.Run("FileTextLikeSlack", testNotifyFileTextLikeSlack)
	t.Run("PossessiveLikeSlack", testNotifyPossessiveLikeSlack)
	t.Run("FileToastReadsTheStore", testNotifyFileToastReadsTheStore)
	t.Run("GroupDMLevelLikeSlack", testNotifyGroupDMLevelLikeSlack)
	t.Run("PrivateChannelTitle", testNotifyPrivateChannelTitle)
	t.Run("PrivateThreadReply", testNotifyPrivateThreadReply)
	t.Run("ChannelMentionText", testNotifyChannelMentionText)
	t.Run("ChannelNameFallback", testNotifyChannelNameFallback)
	t.Run("TextLikeSlack", testNotifyTextLikeSlack)
}

// testNotifyFileTextLikeSlack: a notification's text for a message with
// files is extractTextFromMessage's (boot-shared Eley, notify_file.go): a
// clip's line ("sent an audio clip", "replied with a few clips and a
// message, …"), else for a message with no text or a file subtype
// (file_share, file_mention, file_comment, file_upload) the first file's
// title, else MXE2's meta line by the file's kind (getFileType: snippet,
// email, post, image, else file), whether the message uploaded it, its
// initial comment and its uploader ("shared Robin’s image"), each
// placeholder escaped as Slack's i18n escapes it (twice for the name).
// Expected values are Slack's own: Eley's extractTextFromMessage with
// MXE2, 2grX, vITP, Jg0n, Qre6, R3SR, ajnp and lodash running in node over
// these messages (CDN build 35b42de8b870; only the store, i18n's t, the
// text converter and Slackbot AI's entitlement, on, are stand-ins; the
// sender is hVKV's getMsgSenderEntity: a legacy file_comment's
// comment.user, a canvas comment's editor, a list edit's author, none
// for a huddle, a canvas update, a Slackbot response or Slackbot's own
// file, the file's uploader for Slackbot's email forward). Synthetic
// messages.
func testNotifyFileTextLikeSlack(t *testing.T) {
	unknown := func(s richtext.Span) (string, bool) { return "", s.Kind == richtext.User }
	for _, c := range []struct {
		name, msg string
		members   map[string]string
		want      string
	}{
		{"no text: the title, unescaped and trimmed",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":" Q3 &amp; Q4 &lt;plan&gt; ","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}]}`,
			map[string]string{}, "Q3 & Q4 <plan>"},
		{"no text, a title of spaces: the meta line",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"   ","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}]}`,
			map[string]string{}, "shared this file"},
		{"own file, not uploaded with the message: shared this file",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}]}`,
			map[string]string{}, "shared this file"},
		{"uploaded with the message",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"upload":true}`,
			map[string]string{}, "uploaded this file"},
		{"uploaded, with an initial comment",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted","initial_comment":{"comment":"c"}}],"upload":true}`,
			map[string]string{}, "uploaded and commented on this file"},
		{"someone else's file: their name's possessive",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}]}`,
			map[string]string{"U0SYNTH0002": "Robin"}, "shared Robin’s file"},
		{"someone else's file, a name with & and an apostrophe: escaped twice",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}]}`,
			map[string]string{"U0SYNTH0002": "Pat & Sam O'Neil"}, "shared Pat &amp;amp; Sam O&amp;#39;Neil’s file"},
		{"someone else's file, a member the store lacks: an empty name",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}]}`,
			map[string]string{}, "shared ’s file"},
		{"someone else's file uploaded with the message: uploaded",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"upload":true}`,
			map[string]string{"U0SYNTH0002": "Robin"}, "uploaded this file"},
		{"an image",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"image/png","filetype":"png","pretty_type":"PNG","mode":"hosted","thumb_360":"https://files.example.invalid/t360.png"}],"upload":true}`,
			map[string]string{}, "uploaded this image"},
		{"an image someone else shared",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"image/png","filetype":"png","pretty_type":"PNG","mode":"hosted","thumb_360":"https://files.example.invalid/t360.png"}]}`,
			map[string]string{"U0SYNTH0002": "Robin"}, "shared Robin’s image"},
		{"an image/* file without thumbs is a file",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"image/png","filetype":"png","pretty_type":"PNG","mode":"hosted"}],"upload":true}`,
			map[string]string{}, "uploaded this file"},
		{"an image hidden by the storage limit is a file",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"image/png","filetype":"png","pretty_type":"PNG","mode":"hidden_by_limit","thumb_360":"https://files.example.invalid/t360.png"}],"upload":true}`,
			map[string]string{}, "uploaded this file"},
		{"a snippet uploaded: added",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"text/x-python","filetype":"python","pretty_type":"Python","mode":"snippet"}],"upload":true}`,
			map[string]string{}, "added this Python snippet"},
		{"a snippet uploaded with a comment",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"text/x-python","filetype":"python","pretty_type":"Python","mode":"snippet","initial_comment":{"comment":"c"}}],"upload":true}`,
			map[string]string{}, "added and commented on this Python snippet"},
		{"a snippet shared",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"text/x-python","filetype":"python","pretty_type":"Python","mode":"snippet"}]}`,
			map[string]string{}, "shared this Python snippet"},
		{"someone else's snippet",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"text/x-python","filetype":"python","pretty_type":"Python","mode":"snippet"}]}`,
			map[string]string{"U0SYNTH0002": "Robin"}, "shared Robin’s Python snippet"},
		{"a snippet with no pretty_type: file",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"text/x-python","filetype":"python","pretty_type":"","mode":"snippet"}],"upload":true}`,
			map[string]string{}, "added this file snippet"},
		{"a pretty_type with & is escaped once",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"text/x-python","filetype":"python","pretty_type":"C&C","mode":"snippet"}],"upload":true}`,
			map[string]string{}, "added this C&amp;C snippet"},
		{"an email",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"email","pretty_type":"Email","mode":"email"}]}`,
			map[string]string{}, "shared this email"},
		{"an email uploaded with a comment",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"email","pretty_type":"Email","mode":"email","initial_comment":{"comment":"c"}}],"upload":true}`,
			map[string]string{}, "uploaded and commented on this email"},
		{"a post",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"post","pretty_type":"Post","mode":"post"}],"upload":true}`,
			map[string]string{}, "uploaded this post"},
		{"a docs file is a post",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"docs","pretty_type":"Doc","mode":"docs"}]}`,
			map[string]string{}, "shared this post"},
		{"someone else's post",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"space","pretty_type":"Post","mode":"space"}]}`,
			map[string]string{"U0SYNTH0002": "Robin"}, "shared Robin’s post"},
		{"a canvas is a file",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"quip","pretty_type":"Canvas","mode":"quip"}],"upload":true}`,
			map[string]string{}, "uploaded this file"},
		{"a quip filetype in post mode is not a post",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"quip","pretty_type":"Canvas","mode":"post"}],"upload":true}`,
			map[string]string{}, "uploaded this file"},
		{"audio in snippet mode is audio: a file",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"audio/mpeg","filetype":"mp3","pretty_type":"MP3","mode":"snippet"}],"upload":true}`,
			map[string]string{}, "uploaded this file"},
		{"a video is a file",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"video/mp4","filetype":"mp4","pretty_type":"MPEG 4 Video","mode":"hosted"}],"upload":true}`,
			map[string]string{}, "uploaded this file"},
		{"a list is a file",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"list","pretty_type":"List","mode":"list"}]}`,
			map[string]string{}, "shared this file"},
		{"file_share with text: the meta line, not the text",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"see this","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"Report","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"subtype":"file_share","upload":true}`,
			map[string]string{}, "uploaded this file"},
		{"file_mention with text",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"look","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"subtype":"file_mention"}`,
			map[string]string{"U0SYNTH0002": "Robin"}, "shared Robin’s file"},
		{"file_comment with no text: the title",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"Report","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"subtype":"file_comment"}`,
			map[string]string{}, "Report"},
		{"text and a file, no file subtype: the text",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"see this","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"Report","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"upload":true}`,
			map[string]string{}, "see this"},
		{"the first file speaks",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"},{"id":"F0SYNTH0002","user":"U0SYNTH0001","name":"x.bin","title":"Second","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"upload":true}`,
			map[string]string{}, "uploaded this file"},
		{"one audio clip",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"Audio clip","mimetype":"audio/mp4","filetype":"m4a","pretty_type":"Binary","mode":"hosted","subtype":"slack_audio"}]}`,
			map[string]string{}, "sent an audio clip"},
		{"one video clip",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"Video clip","mimetype":"video/mp4","filetype":"mp4","pretty_type":"Binary","mode":"hosted","subtype":"slack_video"}]}`,
			map[string]string{}, "sent a video clip"},
		{"one audio clip with text",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"Tom &amp; Jerry","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"audio/mp4","filetype":"m4a","pretty_type":"Binary","mode":"hosted","subtype":"slack_audio"}]}`,
			map[string]string{}, "sent an audio clip and a message, \"Tom &amp; Jerry\""},
		{"an audio clip in a reply",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"audio/mp4","filetype":"m4a","pretty_type":"Binary","mode":"hosted","subtype":"slack_audio"}],"thread_ts":"1762510000.000100"}`,
			map[string]string{}, "replied with an audio clip"},
		{"a video clip in a reply, with text",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"watch","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"video/mp4","filetype":"mp4","pretty_type":"Binary","mode":"hosted","subtype":"slack_video"}],"thread_ts":"1762510000.000100"}`,
			map[string]string{}, "replied with a video clip and a message, \"watch\""},
		{"a thread's root is not a reply",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"video/mp4","filetype":"mp4","pretty_type":"Binary","mode":"hosted","subtype":"slack_video"}],"thread_ts":"1762520000.000100"}`,
			map[string]string{}, "sent a video clip"},
		{"a few clips",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted","subtype":"slack_audio"},{"id":"F0SYNTH0002","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted","subtype":"slack_video"}]}`,
			map[string]string{}, "sent a few clips"},
		{"a few clips with text, in a reply",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"two","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted","subtype":"slack_video"},{"id":"F0SYNTH0002","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted","subtype":"slack_video"}],"thread_ts":"1762510000.000100"}`,
			map[string]string{}, "replied with a few clips and a message, \"two\""},
		{"a file then a clip: the clip's line",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"Report","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"},{"id":"F0SYNTH0002","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted","subtype":"slack_audio"}]}`,
			map[string]string{}, "sent an audio clip"},
		{"a clip under file_share",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted","subtype":"slack_video"}],"subtype":"file_share"}`,
			map[string]string{}, "sent a video clip"},
		{"a clip with text that converts to nothing",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"<@U0NOBODY01>","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted","subtype":"slack_video"}]}`,
			map[string]string{}, "sent a video clip and a message, \"\""},
		// the sender the uploader is compared with is getMsgSenderEntity's
		// userId (hVKV running in node too: notify-file-meta-2)
		{"a legacy file_comment's sender is comment.user",
			`{"type":"message","ts":"1762520000.000100","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"subtype":"file_comment","comment":{"user":"U0SYNTH0001","comment":"c"}}`,
			map[string]string{"U0SYNTH0001": "Ada", "U0SYNTH0002": "Robin", "USLACKBOT": "Slackbot"}, "shared this file"},
		{"Slackbot forwarding an email: the file's uploader is the sender",
			`{"type":"message","ts":"1762520000.000100","user":"USLACKBOT","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"email","pretty_type":"Email","mode":"email","bot_id":"B0SYNTH0001"}]}`,
			map[string]string{"U0SYNTH0001": "Ada", "U0SYNTH0002": "Robin", "USLACKBOT": "Slackbot"}, "shared this email"},
		{"Slackbot posting its own bot file: no member sender",
			`{"type":"message","ts":"1762520000.000100","user":"USLACKBOT","text":"","files":[{"id":"F0SYNTH0001","user":"USLACKBOT","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted","bot_id":"B0SYNTH0001"}]}`,
			map[string]string{"U0SYNTH0001": "Ada", "U0SYNTH0002": "Robin", "USLACKBOT": "Slackbot"}, "shared Slackbot’s file"},
		{"Slackbot's own file under Slackbot AI: no member sender",
			`{"type":"message","ts":"1762520000.000100","user":"USLACKBOT","text":"","files":[{"id":"F0SYNTH0001","user":"USLACKBOT","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}]}`,
			map[string]string{"U0SYNTH0001": "Ada", "U0SYNTH0002": "Robin", "USLACKBOT": "Slackbot"}, "shared Slackbot’s file"},
		{"Slackbot AI's message: Slackbot is the sender",
			`{"type":"message","ts":"1762520000.000100","user":"USLACKBOT","text":"","files":[{"id":"F0SYNTH0001","user":"USLACKBOT","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"ai_context":{"type":"slackbot_ai"}}`,
			map[string]string{"U0SYNTH0001": "Ada", "U0SYNTH0002": "Robin", "USLACKBOT": "Slackbot"}, "shared this file"},
		{"a Slackbot response: no member sender",
			`{"type":"message","ts":"1762520000.000100","user":"USLACKBOT","text":"","files":[{"id":"F0SYNTH0001","user":"USLACKBOT","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"subtype":"slackbot_response"}`,
			map[string]string{"U0SYNTH0001": "Ada", "U0SYNTH0002": "Robin", "USLACKBOT": "Slackbot"}, "shared Slackbot’s file"},
		{"a huddle message: no member sender",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"room":{"id":"R0SYNTH0001"},"room_id":"R0SYNTH0001"}`,
			map[string]string{"U0SYNTH0001": "Ada", "U0SYNTH0002": "Robin", "USLACKBOT": "Slackbot"}, "shared Ada’s file"},
		{"a canvas comment root: its most recent editor",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"subtype":"document_comment_root","document_comment":{"thread_id":"temp:C:x","most_recent_editor":"U0SYNTH0002","authors":["U0SYNTH0001"]}}`,
			map[string]string{"U0SYNTH0001": "Ada", "U0SYNTH0002": "Robin", "USLACKBOT": "Slackbot"}, "shared this file"},
		{"a canvas comment root without an editor: its first author",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"subtype":"document_comment_root","document_comment":{"thread_id":"temp:C:x","authors":["U0SYNTH0002","U0SYNTH0001"]}}`,
			map[string]string{"U0SYNTH0001": "Ada", "U0SYNTH0002": "Robin", "USLACKBOT": "Slackbot"}, "shared this file"},
		{"a list edit: who made it",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"subtype":"list_edit","list_edit":{"created_by":"U0SYNTH0002"}}`,
			map[string]string{"U0SYNTH0001": "Ada", "U0SYNTH0002": "Robin", "USLACKBOT": "Slackbot"}, "shared this file"},
		{"a tab added: who added it",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"subtype":"channel_tab_added","tab_added_user_id":"U0SYNTH0002"}`,
			map[string]string{"U0SYNTH0001": "Ada", "U0SYNTH0002": "Robin", "USLACKBOT": "Slackbot"}, "shared this file"},
		{"a folder item added: who added it",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0002","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"subtype":"folder_item_added_unread_ignore","item_added_user_id":"U0SYNTH0002"}`,
			map[string]string{"U0SYNTH0001": "Ada", "U0SYNTH0002": "Robin", "USLACKBOT": "Slackbot"}, "shared this file"},
		{"a channel canvas update: no member sender",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"subtype":"channel_canvas_updated"}`,
			map[string]string{"U0SYNTH0001": "Ada", "U0SYNTH0002": "Robin", "USLACKBOT": "Slackbot"}, "shared Ada’s file"},
		{"an AI huddle summary: msg.user",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"ai_context":{"summary":{"type":"huddle"}}}`,
			map[string]string{"U0SYNTH0001": "Ada", "U0SYNTH0002": "Robin", "USLACKBOT": "Slackbot"}, "shared this file"},
		{"a welcome party: no member sender",
			`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","user":"U0SYNTH0001","name":"x.bin","title":"","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted"}],"subtype":"welcome_party"}`,
			map[string]string{"U0SYNTH0001": "Ada", "U0SYNTH0002": "Robin", "USLACKBOT": "Slackbot"}, "shared Ada’s file"},
	} {
		var m slack.Message
		if err := json.Unmarshal([]byte(c.msg), &m); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := notifyText(heldNames{names: c.members}, noteTestMessage(&m), unknown); got != c.want {
			t.Errorf("%s: %q, Slack %q", c.name, got, c.want)
		}
	}
}

// testNotifyPossessiveLikeSlack: the affix after the uploader's name is
// ajnp's possessive for the locale (fr-FR's d’ before a vowel once
// i18n_deburr has folded the name, de-DE's ’ after s, ß, x or z); values
// from ajnp with J3F/ i18n_deburr and lodash deburr running in node.
func testNotifyPossessiveLikeSlack(t *testing.T) {
	for _, c := range []struct{ name, loc, want string }{
		{"Robin", "en-US", "’s"},
		{"", "en-US", "’s"},
		{"Robin", "en-GB", "’s"},
		{"", "en-GB", "’s"},
		{"Robin", "fr-FR", "de "},
		{"Émile", "fr-FR", "d’"},
		{"Иван", "fr-FR", "d’"},
		{"Hans", "fr-FR", "de "},
		{"Strauß", "fr-FR", "de "},
		{"Max", "fr-FR", "de "},
		{"Fritz", "fr-FR", "de "},
		{"Ana", "fr-FR", "d’"},
		{"yan", "fr-FR", "d’"},
		{"Ørjan", "fr-FR", "d’"},
		{"", "fr-FR", "de "},
		{"Robin", "de-DE", "s"},
		{"Émile", "de-DE", "s"},
		{"Иван", "de-DE", "s"},
		{"Hans", "de-DE", "’"},
		{"Strauß", "de-DE", "’"},
		{"Max", "de-DE", "’"},
		{"Fritz", "de-DE", "’"},
		{"Ana", "de-DE", "s"},
		{"yan", "de-DE", "s"},
		{"Ørjan", "de-DE", "s"},
		{"", "de-DE", "s"},
		{"Robin", "es-ES", "de "},
		{"", "es-ES", "de "},
		{"Robin", "es-LA", "de "},
		{"", "es-LA", "de "},
		{"Robin", "pt-BR", "de "},
		{"", "pt-BR", "de "},
		{"Robin", "ja-JP", "の"},
		{"", "ja-JP", "の"},
		{"Robin", "ko-KR", "의"},
		{"", "ko-KR", "의"},
		{"Robin", "it-IT", "di "},
		{"", "it-IT", "di "},
		{"Robin", "zh-CN", " 的"},
		{"", "zh-CN", " 的"},
		{"Robin", "zh-TW", " 的"},
		{"", "zh-TW", " 的"},
		{"Robin", "xx-XX", ""},
		{"", "xx-XX", ""},
	} {
		if got := notePossessiveOf(c.name, c.loc); got != c.want {
			t.Errorf("%q in %s: %q, Slack %q", c.name, c.loc, got, c.want)
		}
	}
}

// noteTestMessage is m as core converts it for a notification's text (red
// branches stub it without the files' note).
func noteTestMessage(m *slack.Message) *core.Message {
	return &core.Message{TS: m.TS, User: m.User, Subtype: m.Subtype, Text: m.Text, ThreadTS: m.ThreadTS,
		Doc: richtext.FromMessage(noResolver{}, m), Blocks: m.Blocks, Attachments: m.RawAttachments, BotID: m.BotID,
		NoteFiles: core.NoteFilesOf(m), Upload: m.Upload}
}

// notePossessiveOf is notePossessive (red branches stub it).
func notePossessiveOf(name, loc string) string { return notePossessive(name, loc) }

// testNotifyFileToastReadsTheStore: a file message's toast reads what
// Slack's showNotification reads when it builds the text. The first file
// is the file store's copy (Eley's getFileById: a stub of a file another
// held message carries whole reads that one, so it says the title, or
// the image line); upload is the message the toast was handed (a stored
// copy replaced by one without upload still says "uploaded this file");
// and the uploader's name is getMemberById's, which asks for a member
// the store doesn't hold (memberNameFromFile: the toast says "’s", the
// member goes on the members pass's list). Expected texts are Slack's:
// Eley's extractTextFromMessage with MXE2, hVKV and getFileById running
// in node over the same messages and store (CDN build 35b42de8b870).
// Synthetic messages.
func testNotifyFileToastReadsTheStore(t *testing.T) {
	_, ca, _ := fakePrefsApp(t)
	b := &backend{core: ca}
	const ada, robin, dm = "U0SYNTH0001", "U0SYNTH0002", "D0SYNTH0001"
	ca.S.PutUsers([]slack.User{{ID: ada, Name: "ada", Profile: slack.Profile{DisplayName: "Ada"}},
		{ID: robin, Name: "robin", Profile: slack.Profile{DisplayName: "Robin"}}})
	conv := &convInfo{Kind: "im", Name: "Ada", User: ada}
	msg := func(s string) slack.Message {
		var m slack.Message
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		return m
	}
	body := func(ts string) string {
		t.Helper()
		m, ok := ca.HeldMessage(dm, ts)
		if !ok {
			t.Fatalf("%s isn't held", ts)
		}
		return b.notifyBody(core.Event{Type: "message", Channel: dm, TS: ts, Msg: &m}, conv)
	}
	const file = `"user":"U0SYNTH0001","name":"x.bin","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted","url_private":"https://files.example.invalid/x"`
	const image = `"user":"U0SYNTH0001","name":"x.png","title":"","mimetype":"image/png","filetype":"png","pretty_type":"PNG","mode":"hosted","url_private":"https://files.example.invalid/x.png","thumb_360":"https://files.example.invalid/t360.png"`
	const stub = `"file_access":"check_file_info","created":1762520000,"timestamp":1762520000,"user":"U0SYNTH0001"`
	ca.S.SetLatest(dm, []slack.Message{
		msg(`{"type":"message","ts":"1762500000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001","title":"Q3 report",` + file + `}]}`),
		msg(`{"type":"message","ts":"1762500000.000200","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0002",` + image + `}]}`),
		// a stub of each
		msg(`{"type":"message","ts":"1762520000.000100","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0001",` + stub + `}]}`),
		msg(`{"type":"message","ts":"1762520000.000200","user":"U0SYNTH0001","text":"","upload":true,"files":[{"id":"F0SYNTH0002",` + stub + `}]}`),
		// an upload, and someone the store doesn't hold's file
		msg(`{"type":"message","ts":"1762520000.000300","user":"U0SYNTH0001","text":"","upload":true,"files":[{"id":"F0SYNTH0003","title":"",` + file + `}]}`),
		msg(`{"type":"message","ts":"1762520000.000400","user":"U0SYNTH0001","text":"","files":[{"id":"F0SYNTH0004","title":"",` +
			`"user":"U0SYNTH0099","name":"x.bin","mimetype":"application/octet-stream","filetype":"binary","pretty_type":"Binary","mode":"hosted","url_private":"https://files.example.invalid/y"}]}`),
	}, false)

	if got, want := body("1762520000.000100"), "Q3 report"; got != want {
		t.Errorf("a stub of a file the store holds whole: %q, Slack %q", got, want)
	}
	if got, want := body("1762520000.000200"), "uploaded this image"; got != want {
		t.Errorf("an uploaded stub of an image the store holds whole: %q, Slack %q", got, want)
	}

	// the uploader the store doesn't hold: no name
	if got, want := body("1762520000.000400"), "shared ’s file"; got != want {
		t.Errorf("an unknown uploader's file: %q, Slack %q", got, want)
	}
	// and the toast's read asks for them (getMemberById's
	// fetchIfMissing). The message's conversion asks for its file
	// header's uploader too, and the store notes a miss once, so the
	// toast's own read is seen on a message nothing converted, whose
	// uploader nothing asked for yet.
	const unseen = "U0SYNTH0098"
	ca.S.TakeMissingUsers()
	hand := core.Message{Channel: dm, TS: "1762520000.000500", User: ada,
		NoteFiles: &richtext.NoteFiles{User: unseen, Sender: ada, Kind: "generic", PrettyType: "Binary"}}
	if got, want := b.notifyBody(core.Event{Type: "message", Channel: dm, TS: hand.TS, Msg: &hand}, conv), "shared ’s file"; got != want {
		t.Errorf("an unseen uploader's file: %q, Slack %q", got, want)
	}
	if asked := ca.S.TakeMissingUsers(); !slices.Contains(asked, unseen) {
		t.Errorf("the toast doesn't ask for the uploader (getMemberById fetchIfMissing): %v", asked)
	}

	// the toast's message says upload; the stored copy loses it before
	// the toast is built (noteFresh, after its lookups)
	const up = "1762520000.000300"
	m, _ := ca.HeldMessage(dm, up)
	ev := core.Event{Type: "message", Channel: dm, TS: up, Msg: &m}
	if got := b.notifyBody(ev, conv); got != "uploaded this file" {
		t.Fatalf("the upload as it came: %q, Slack %q", got, "uploaded this file")
	}
	if _, ok := ca.S.MutateNoted(dm, up, func(x *slack.Message) { x.Upload = false }); !ok { // a copy without upload took its place
		t.Fatal("the upload isn't held")
	}
	if got, want := b.notifyBody(b.noteFresh(ev), conv), "uploaded this file"; got != want {
		t.Errorf("the upload read again from a copy without upload: %q, Slack %q", got, want)
	}
}

// A group DM has a level, as any conversation but a 1:1 DM does. Slack's
// shouldShowNotificationForChannelMessage (Fpyc rr) reads it through
// getCalculatedDesktopNotifySetting: the group DM's own desktop override,
// else global_mpdm_desktop (getGlobalDmNotifySetting, everything when
// unset), "nothing" read as mentions_dms either way. At mentions only a
// mention notifies; only the 1:1 DM rule (Fpyc RM) reads no level
// (notify_dm.go). Synthetic: fakeslack's thread-header group DM.

func testNotifyGroupDMLevelLikeSlack(t *testing.T) {
	a, ca, _, rec := privNoteAppFS(t)
	g := fakeslack.ThreadGroupDMID
	ca.S.PutConv(fixtureConv(t, ca, g))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	posts, shown := 0, 0
	// post delivers a message in the group DM, one that mentions the
	// viewer or not, and checks whether it toasts
	post := func(what string, mention, want bool) {
		t.Helper()
		posts++
		ts := fmt.Sprintf("1762520500.%06d", 100+posts)
		text := fmt.Sprintf("a synthetic line %d", posts)
		if mention {
			text = "<!here> " + text // @here: the group DM takes at-channel mentions (rr reads the text)
		}
		a.data.handle(a, core.Event{Type: "message", Channel: g, TS: ts, ConvKind: "mpim",
			Msg: noteMsg(ts, "", text), Mention: mention})
		if want {
			shown++
			if n := rec.wait(t, a, shown); n.Msg != ts {
				t.Errorf("%s: the toast is for %s, want %s", what, n.Msg, ts)
			}
			return
		}
		if got := quiet(a, rec); got != shown {
			t.Errorf("%s: a toast, Slack holds it back (no mention at the mentions level)", what)
			shown = got
		}
	}

	// unset global_mpdm_desktop: everything
	post("the default level, no mention", false, true)

	// the group DM's own "nothing": mentions_dms, so a mention only
	must("the group DM's level nothing", ca.SetNotifyPrefs(ctx, g, core.ChannelNotify{Desktop: "nothing"}))
	post(`the group DM's own desktop "nothing", no mention`, false, false)
	post(`the group DM's own desktop "nothing", a mention`, true, true)

	// global_mpdm_desktop decides without an override of its own
	must("global_mpdm_desktop mentions", ca.SetGlobalNotifyPref(ctx, "global_mpdm_desktop", "mentions_dms"))
	must("the group DM's level everything", ca.SetNotifyPrefs(ctx, g, core.ChannelNotify{Desktop: "everything"}))
	post(`global_mpdm_desktop mentions, the group DM's own everything`, false, true)
	must("the group DM's level default", ca.SetNotifyPrefs(ctx, g, core.ChannelNotify{Desktop: "default"}))
	post(`global_mpdm_desktop mentions, no mention`, false, false)
	post(`global_mpdm_desktop mentions, a mention`, true, true)
	must("global_mpdm_desktop nothing", ca.SetGlobalNotifyPref(ctx, "global_mpdm_desktop", "nothing"))
	post(`global_mpdm_desktop "nothing", no mention`, false, false)
	post(`global_mpdm_desktop "nothing", a mention`, true, true)
	must("global_mpdm_desktop everything", ca.SetGlobalNotifyPref(ctx, "global_mpdm_desktop", "everything"))
	post(`global_mpdm_desktop everything, no mention`, false, true)
}

// Plugins' notification hooks over Clack's message sound, Later reminders
// and huddle alerts. The patches stand in for what Slick's api.notifications
// does to a thunk's arguments (internal/slick's tests cover that half).
// Synthetic people and text only.

// hookThunks patches each named thunk: arguments naming "hush" are dropped,
// "quiet" marked silent, and "veil" rewritten.
func hookThunks(t *testing.T, e *perfEnv, names ...string) {
	t.Helper()
	tt := e.a.Taut()
	rt, err := tt.JS()
	if err != nil {
		t.Fatalf("tt.JS: %v", err)
	}
	for _, name := range names {
		if _, err := rt.Eval(name+".js", `globalThis.TautAPI.redux.patchThunk('`+name+`', (orig) => (args) => {
			const s = JSON.stringify(args)
			if (s.includes('hush') || s.includes('C0HUSH')) return () => Promise.resolve()
			if (s.includes('quiet') || s.includes('C0QUIET')) args = { ...args, silent: true }
			if (s.includes('veil') || s.includes('C0VEIL')) args = { ...args, title: 'Veiled', message: 'New message', body: 'New message' }
			return orig(args)
		})`); err != nil {
			t.Fatalf("patch %s: %v", name, err)
		}
		e.until(name+" patched", 10*time.Second, func() bool { return tt.ThunkPatched(name) })
	}
}

func TestSilentNotificationPlaysNoSoundCases(t *testing.T) {
	t.Run("SilentNotificationPlaysNoSound", testSilentNotificationPlaysNoSound)
	t.Run("LaterReminderRunsTheHooks", testLaterReminderRunsTheHooks)
	t.Run("HuddleAlertsRunTheHooks", testHuddleAlertsRunTheHooks)
	t.Run("NotificationClickJumpsToMessage", testNotificationClickJumpsToMessage)
	t.Run("NoteSkipThrottle", testNoteSkipThrottle)
}

// A message a plugin marks silent shows its notification and plays nothing.
func testSilentNotificationPlaysNoSound(t *testing.T) {
	e, fs, c, rec := followEnv(t)
	var snd soundLog
	snd.hook(t)
	c.SetDNDStatus(core.DNDStatus{})
	hookThunks(t, e, "showNotification")
	b := e.a.data
	ch := fs.ChannelIDs()[2]
	show := func(text string) {
		ts, _ := fs.PostQuiet(ch, fs.UserIDs()[3], text)
		conv, _ := b.noteConv(ch)
		b.noteShowForeground(e.a, core.Event{Type: "message", Channel: ch, TS: ts, Msg: noteMsg(ts, "", text)}, conv)
		if noteWith(e, rec, text, 15*time.Second) == nil {
			t.Fatalf("no notification for %q", text)
		}
	}
	show("a quiet synthetic line")
	time.Sleep(300 * time.Millisecond) // the sound's goroutine had its turn
	if got := snd.got(); len(got) != 0 {
		t.Errorf("a silent notification played %q", got)
	}
	show("an audible synthetic line")
	e.until("the sound", 10*time.Second, func() bool { return len(snd.got()) == 1 })
}

// A Later reminder goes through showSavedItemNotification: a plugin drops
// or rewrites it.
func testLaterReminderRunsTheHooks(t *testing.T) {
	e, fs, _, rec := followEnv(t)
	hookThunks(t, e, "showSavedItemNotification")
	due := func(id, text string) {
		now := time.Now().Unix()
		fs.Push(map[string]any{"type": "saved_due", "saved": map[string]any{"item_id": id, "item_type": "reminder",
			"description": text, "todo_state": "to_do", "date_created": now - 3600, "date_due": now}})
	}
	due("SaSYNTH0001", "hush this synthetic chore")
	due("SaSYNTH0002", "veil this synthetic chore")
	n := noteWith(e, rec, "New message", 15*time.Second)
	if n == nil || n.Title != "Veiled" || n.Msg != "SaSYNTH0002" {
		t.Fatalf("the rewritten reminder: %+v", n)
	}
	if noteWith(e, rec, "synthetic chore", 300*time.Millisecond) != nil {
		t.Error("a dropped or rewritten reminder showed its own text")
	}
}

// Huddle alerts go through their thunks: a plugin drops or rewrites them,
// and silences the suggestion's sound.
func testHuddleAlertsRunTheHooks(t *testing.T) {
	e, _, _, rec := followEnv(t)
	var snd soundLog
	snd.hook(t)
	hookThunks(t, e, "showHuddleNotification", "showHuddleMissedNotification", "showHuddleRecommendNotification")
	alert := func(ch, body string, n huddleui.Notification) {
		n.Channel, n.Body, n.PlainBody, n.User, n.Call = ch, body, body, "U0FAKEUSER1", "R0FAKECALL1"
		e.a.notifyActions(n)
	}
	alert("C0HUSH00001", "a dropped invite", huddleui.Notification{})
	alert("C0VEIL00001", "Ada is inviting you to a huddle", huddleui.Notification{Subtitle: "#synthetic"})
	n := noteWith(e, rec, "New message", 15*time.Second)
	if n == nil || n.Title != "Veiled" || n.Subtitle != "" {
		t.Fatalf("the rewritten invite: %+v", n)
	}
	alert("C0HUSH00001", "a dropped missed huddle", huddleui.Notification{Missed: true, Title: "Huddle missed"})
	alert("C0QUIET0001", "a silenced suggestion", huddleui.Notification{Recommend: true, Sound: "boop.mp3"})
	if noteWith(e, rec, "a silenced suggestion", 15*time.Second) == nil {
		t.Fatal("no silenced suggestion")
	}
	time.Sleep(300 * time.Millisecond)
	if got := snd.got(); len(got) != 0 {
		t.Errorf("a silenced suggestion played %q", got)
	}
	alert("C0OPEN00001", "an audible suggestion", huddleui.Notification{Recommend: true, Sound: "boop.mp3"})
	e.until("the suggestion's sound", 10*time.Second, func() bool { return len(snd.got()) == 1 })
	if noteWith(e, rec, "a dropped", 300*time.Millisecond) != nil {
		t.Error("a dropped huddle alert showed")
	}
}

// A notification's click lands on its message (Karim, α.89 macOS: "the
// thing to hop to the desired message when clicking a notif doesn't
// work"): the webapp's notificationClicked is jumpToMessage({channelId,
// ts, threadTs}), so a message's conversation opens started at the
// message with it highlighted (toMessage: startTs, highlightTs), and a
// reply's thread opens at the reply, highlighted, with the root
// highlighted in the conversation beside it (toThread's replyTs and
// highlightRoot; jumpToThreadReply). The click goes through the macOS
// notifier's routing (notify_mac.go, a fake Notification Center) from
// another conversation. Synthetic: fakeslack's thread header fixtures.

// channelView is the conversation's message list.
func (e *perfEnv) channelView(ch string) *messages.ChannelView {
	if c := e.a.convos[ch+"/"]; c != nil {
		if cv, ok := c.list.(channelList); ok {
			return cv.ChannelView
		}
	}
	return nil
}

func testNotificationClickJumpsToMessage(t *testing.T) {
	e := threadHeaderEnv(t, false)
	a := e.a
	cases := e.fs.ThreadHeaderCases()
	pub, other := cases[0].Channel, cases[1].Channel
	root, reply := fakeslack.ThreadRootTS, fakeslack.ThreadReplyTS(1)
	fc := newFakeCenter()
	a.notify = newMacNotifier(fc)
	shown := 0
	click := func(ts, thread string) {
		t.Helper()
		n := a.messageNote(pub, ts, thread)
		n.Title, n.Body = "New message in #th-launch-notes", "Ship it"
		_ = a.notify.(noteNotifier).NotifyNote(n)
		shown++
		u := fc.waitShown(t, a, shown)
		fc.respond(a, desktop.UserNotificationEvent{ID: u.ID, Kind: "click", Index: -1})
	}
	elsewhere := func() {
		t.Helper()
		a.Navigate("c/" + other)
		e.until("the other conversation", 10*time.Second, func() bool { return a.router.Current() == Route("c/"+other) })
		e.settle(300 * time.Millisecond)
	}

	// a message: its conversation at the message, highlighted
	elsewhere()
	click(root, "")
	if r := a.router.Current(); r != Route("c/"+pub+"/m/"+root) {
		t.Fatalf("a click on a message's notification opened %q, want the message (c/%s/m/%s)", r, pub, root)
	}
	e.until("the message placed and highlighted", 10*time.Second, func() bool {
		cv := e.channelView(pub)
		return cv != nil && cv.JumpPending() == "" && cv.Highlighted() == root
	})

	// a reply: its thread at the reply, highlighted; the root highlighted
	// in the conversation
	elsewhere()
	click(reply, root)
	if r := a.router.Current(); r != Route("c/"+pub+"/t/"+root) {
		t.Fatalf("a click on a reply's notification opened %q, want its thread", r)
	}
	if s := a.secondary; s.kind != secThread || s.channel != pub || s.ts != root || s.at != reply {
		t.Fatalf("the thread pane: %v %s/%s at %q, want the thread at the reply", s.kind, s.channel, s.ts, s.at)
	}
	e.until("the reply placed and highlighted", 10*time.Second, func() bool {
		tv := e.threadView(pub, root)
		return tv != nil && tv.JumpPending() == "" && tv.Highlighted() == reply
	})
	if cv := e.channelView(pub); cv == nil || cv.Highlighted() != root {
		t.Errorf("the conversation beside the thread doesn't highlight the root (highlightRoot)")
	}

	// a notification id alone (no channel in the payload): the id's route
	a.Navigate("c/" + other)
	e.frame()
	a.notificationClicked("", "", "", buildNotificationID(storeTeam(a.Core()), noteTypeMessage, messageNotificationPayload(pub, reply, root)...))
	if s := a.secondary; a.router.Current() != Route("c/"+pub+"/t/"+root) || s.kind != secThread || s.at != reply {
		t.Errorf("the id's route opened %q (thread pane at %q), want the thread at the reply", a.router.Current(), s.at)
	}
}

// A toast names the members its message mentions, those the store didn't
// hold when the message came too (α.110's review: "@U07DANA can you
// join?"). Core announces a socket message before fetching anyone it
// names (onMessage; Slack's messageReceived stores it at once), so its
// conversion writes a mention of a member the store doesn't hold as the
// id. The toast waits for the people it names (noteMembers, noteResolve:
// showNotification's ensureModelsArePresent) and must name them then,
// also where the store keeps no copy of the message to convert again: a
// group DM whose history it never loaded. Synthetic data only.

func TestNotifyNamesAMentionCoreDidNotHoldCases(t *testing.T) {
	t.Run("NamesAMentionCoreDidNotHold", testNotifyNamesAMentionCoreDidNotHold)
	t.Run("DropsAMessageDeletedWhileItWaits", testNotifyDropsAMessageDeletedWhileItWaits)
	t.Run("NamesTheGroupDMTheSidebarHalfNamed", testNotifyNamesTheGroupDMTheSidebarHalfNamed)
	t.Run("NamesTenMentions", testNotifyNamesTenMentions)
	t.Run("NamesMembersStillUnknown", testNotifyNamesMembersStillUnknown)
	t.Run("NamesTheDMPartner", testNotifyNamesTheDMPartner)
	t.Run("NamesAHiddenMember", testNotifyNamesAHiddenMember)
	t.Run("NamesNoToastFromAHiddenSender", testNotifyNamesNoToastFromAHiddenSender)
	t.Run("NamesTheGroupDMAsSlackDoes", testNotifyNamesTheGroupDMAsSlackDoes)
	t.Run("NamesTheGroupDMWhoseMembersNeverCame", testNotifyNamesTheGroupDMWhoseMembersNeverCame)
	t.Run("MembersPutsTheTitlesPeopleFirst", testNotifyMembersPutsTheTitlesPeopleFirst)
	t.Run("NamesTheDMPartnerUnderThePref", testNotifyNamesTheDMPartnerUnderThePref)
}

func testNotifyNamesAMentionCoreDidNotHold(t *testing.T) {
	a, ca, fs, rec := privNoteAppFS(t)
	g := fakeslack.ThreadGroupDMID
	conv := fixtureConv(t, ca, g)
	ca.S.PutConv(conv) // the group DM, its history never loaded
	var sender string
	for _, id := range conv.Members {
		if id != fakeslack.SelfID {
			sender = id
			break
		}
	}
	// someone outside the group the store doesn't hold
	var mentioned string
	for _, id := range fs.UserIDs() {
		in := false
		for _, m := range conv.Members {
			in = in || m == id
		}
		if _, held := ca.S.RawUser(id); !in && !held && id != fakeslack.SelfID {
			mentioned = id
			break
		}
	}
	if sender == "" || mentioned == "" {
		t.Fatalf("the fixture has no sender (%q) or no member to mention (%q)", sender, mentioned)
	}
	// users/info answers after a second, as on a busy Grid
	fs.SetEdgeHook(func(method string, _ map[string]json.RawMessage) (any, bool) {
		if method == "edge/users/info" {
			time.Sleep(time.Second)
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetEdgeHook(nil) })

	evs, stop := ca.Subscribe()
	defer stop()
	const ts = "1762520400.000100"
	raw, _ := json.Marshal(map[string]any{"type": "message", "channel": g, "user": sender, "ts": ts,
		"text": "<@" + mentioned + "> can you join?"})
	cj, _ := json.Marshal(g)
	ca.Inject(slack.Event{Type: "message", Channel: cj, Raw: raw})
	var ev core.Event
	dl := time.After(10 * time.Second)
	for ev.Msg == nil {
		select {
		case e := <-evs:
			if e.Type == "message" && e.Channel == g && e.TS == ts {
				ev = e
			}
		case <-dl:
			t.Fatal("core never announced the message")
		}
	}
	a.data.handle(a, ev)
	n := rec.wait(t, a, 1)
	name, ok := ca.S.MemberName(mentioned)
	if !ok || name == "" {
		t.Fatal("users/info never brought the mentioned member")
	}
	want := "@" + name
	if strings.Contains(n.Body, mentioned) || !strings.Contains(n.Body, want) {
		t.Errorf("the toast's body is %q: want the mention named %q, never the id %s", n.Body, want, mentioned)
	}
	for _, id := range []string{mentioned, sender} {
		if strings.Contains(n.Title, id) {
			t.Errorf("the toast's title %q carries the id %s", n.Title, id)
		}
	}
	// the title names the group's members, whom the toast waited for too
	// (ensureModelsArePresent adds a group DM's members)
	for _, id := range conv.Members {
		if id == fakeslack.SelfID {
			continue
		}
		u, ok := ca.RawUser(id)
		if !ok || u.Name == "" {
			t.Errorf("the group's member %s wasn't fetched for the toast's title %q", id, n.Title)
			continue
		}
		if !strings.Contains(n.Title, u.Name) {
			t.Errorf("the toast's title %q doesn't name the group's member %q", n.Title, u.Name)
		}
	}
}

// A toast whose message was deleted while it waited for the people it
// names isn't shown: core knows the message is gone (its change log), and
// clicking the toast would open nothing.
func testNotifyDropsAMessageDeletedWhileItWaits(t *testing.T) {
	a, ca, fs, rec := privNoteAppFS(t)
	g := fakeslack.ThreadGroupDMID
	conv := fixtureConv(t, ca, g)
	ca.S.PutConv(conv)
	var sender string
	for _, id := range conv.Members {
		if id != fakeslack.SelfID {
			sender = id
			break
		}
	}
	fs.SetEdgeHook(func(method string, _ map[string]json.RawMessage) (any, bool) {
		if method == "edge/users/info" {
			time.Sleep(time.Second)
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetEdgeHook(nil) })
	evs, stop := ca.Subscribe()
	defer stop()
	const ts = "1762520500.000100"
	cj, _ := json.Marshal(g)
	raw, _ := json.Marshal(map[string]any{"type": "message", "channel": g, "user": sender, "ts": ts, "text": "a synthetic ping"})
	ca.Inject(slack.Event{Type: "message", Channel: cj, Raw: raw})
	var ev core.Event
	dl := time.After(10 * time.Second)
	for ev.Msg == nil {
		select {
		case e := <-evs:
			if e.Type == "message" && e.Channel == g && e.TS == ts {
				ev = e
			}
		case <-dl:
			t.Fatal("core never announced the message")
		}
	}
	a.data.handle(a, ev) // waits for its sender, whom the store doesn't hold
	now := fmt.Sprintf("%d.000200", time.Now().Unix())
	del, _ := json.Marshal(map[string]any{"type": "message", "subtype": "message_deleted", "channel": g, "hidden": true,
		"deleted_ts": ts, "ts": now, "event_ts": now,
		"previous_message": map[string]any{"type": "message", "user": sender, "ts": ts, "text": "a synthetic ping"}})
	ca.Inject(slack.Event{Type: "message", Subtype: "message_deleted", Channel: cj, Raw: del})
	quiet(a, rec) // past the second users/info takes
	if n := quiet(a, rec); n != 0 {
		t.Errorf("%d toasts for a message deleted while its toast waited for its sender", n)
	}
}

// noteToast injects a socket message into ch from user and hands core's
// announcement to the backend, users/info answering after slow; it returns
// the toast the backend showed.
func noteToast(t *testing.T, a *App, ca *core.App, fs *fakeslack.Server, rec *noteRec, ch, user, ts, text string, slow time.Duration) *desktopNote {
	t.Helper()
	noteSend(t, a, ca, fs, ch, user, ts, text, slow)
	return rec.wait(t, a, 1)
}

// noteSend is noteToast up to the backend taking core's announcement.
func noteSend(t *testing.T, a *App, ca *core.App, fs *fakeslack.Server, ch, user, ts, text string, slow time.Duration) {
	t.Helper()
	noteSendHook(t, a, ca, fs, ch, user, ts, text, func(method string, _ map[string]json.RawMessage) (any, bool) {
		if method == "edge/users/info" {
			time.Sleep(slow)
		}
		return nil, false
	})
}

// usersInfoAs answers edge/users/info with us after slow, every other id
// asked for as failed (users/info has no such member).
func usersInfoAs(us map[string]slack.User, slow time.Duration) func(string, map[string]json.RawMessage) (any, bool) {
	return func(method string, body map[string]json.RawMessage) (any, bool) {
		if method != "edge/users/info" {
			return nil, false
		}
		time.Sleep(slow)
		var asked map[string]int
		_ = json.Unmarshal(body["updated_ids"], &asked)
		res, failed := []slack.User{}, []string{}
		for id := range asked {
			if u, ok := us[id]; ok {
				res = append(res, u)
			} else {
				failed = append(failed, id)
			}
		}
		return map[string]any{"ok": true, "results": res, "failed_ids": failed}, true
	}
}

// noteSendHook is noteSend with hook answering the fake's edge calls.
func noteSendHook(t *testing.T, a *App, ca *core.App, fs *fakeslack.Server, ch, user, ts, text string, hook func(string, map[string]json.RawMessage) (any, bool)) {
	t.Helper()
	noteSendRaw(t, a, ca, fs, map[string]any{"type": "message", "channel": ch, "user": user, "ts": ts, "text": text}, hook)
}

// noteSendRaw is noteSendHook for the socket message msg as given (its
// channel and ts in it).
func noteSendRaw(t *testing.T, a *App, ca *core.App, fs *fakeslack.Server, msg map[string]any, hook func(string, map[string]json.RawMessage) (any, bool)) {
	t.Helper()
	fs.SetEdgeHook(hook)
	t.Cleanup(func() { fs.SetEdgeHook(nil) })
	evs, stop := ca.Subscribe()
	defer stop()
	ch, _ := msg["channel"].(string)
	ts, _ := msg["ts"].(string)
	sub, _ := msg["subtype"].(string)
	raw, _ := json.Marshal(msg)
	cj, _ := json.Marshal(ch)
	ca.Inject(slack.Event{Type: "message", Subtype: sub, Channel: cj, Raw: raw})
	dl := time.After(10 * time.Second)
	for {
		select {
		case ev := <-evs:
			if ev.Type == "message" && ev.Channel == ch && ev.TS == ts {
				a.data.handle(a, ev)
				return
			}
		case <-dl:
			t.Fatal("core never announced the message")
		}
	}
}

// groupDMFixture is the thread-header fixture's group DM, stored in core
// with its history never loaded, and its first member besides the viewer.
func groupDMFixture(t *testing.T, ca *core.App) (slack.Conversation, string) {
	t.Helper()
	conv := fixtureConv(t, ca, fakeslack.ThreadGroupDMID)
	ca.S.PutConv(conv)
	for _, id := range conv.Members {
		if id != fakeslack.SelfID {
			return conv, id
		}
	}
	t.Fatal("the group DM has no member besides the viewer")
	return conv, ""
}

// strangers are n of the fake's people outside conv whom the store
// doesn't hold.
func strangers(t *testing.T, ca *core.App, fs *fakeslack.Server, conv slack.Conversation, n int) []string {
	t.Helper()
	in := map[string]bool{fakeslack.SelfID: true}
	for _, m := range conv.Members {
		in[m] = true
	}
	var out []string
	for _, id := range fs.UserIDs() {
		if _, held := ca.S.RawUser(id); !in[id] && !held && len(out) < n {
			out = append(out, id)
		}
	}
	if len(out) < n {
		t.Fatalf("%d people to mention, want %d", len(out), n)
	}
	return out
}

// A group DM the sidebar already lists, named from the members the store
// held at its snapshot: the toast, which waited for every member, titles
// it with all of them (the conversation as core has it after the wait),
// not the snapshot's name.
func testNotifyNamesTheGroupDMTheSidebarHalfNamed(t *testing.T) {
	a, ca, fs, rec := privNoteAppFS(t)
	conv, sender := groupDMFixture(t, ca)
	g := conv.ID
	// named at the snapshot from the one member the store held then
	a.data.m.Convs[g] = &convInfo{ID: g, Name: "alex", Kind: "mpim", Members: conv.Members}
	n := noteToast(t, a, ca, fs, rec, g, sender, "1762520600.000100", "a synthetic hello", time.Second)
	for _, id := range conv.Members {
		if id == fakeslack.SelfID {
			continue
		}
		u, ok := ca.RawUser(id)
		if !ok || u.Name == "" {
			t.Errorf("the group's member %s wasn't fetched for the toast's title %q", id, n.Title)
			continue
		}
		if !strings.Contains(n.Title, u.Name) {
			t.Errorf("the toast's title %q doesn't name the group's member %q", n.Title, u.Name)
		}
	}
	// and its title asked for nobody: the toast waited for the members
	// itself (an ask here was a second users/info, and its "names" a pass
	// over everything on screen)
	_, asked, _ := ca.S.TakeMissing()
	for _, id := range asked {
		for _, m := range conv.Members {
			if id == m {
				t.Errorf("the toast's title asked for the group's member %s", id)
			}
		}
	}
}

// Ten people the store didn't hold, mentioned at once: the toast waits for
// all of them (one users/info batch) and names every one.
func testNotifyNamesTenMentions(t *testing.T) {
	a, ca, fs, rec := privNoteAppFS(t)
	conv, sender := groupDMFixture(t, ca)
	who := strangers(t, ca, fs, conv, 10)
	text := ""
	for _, id := range who {
		text += "<@" + id + "> "
	}
	n := noteToast(t, a, ca, fs, rec, conv.ID, sender, "1762520700.000100", text+"standup in 5", time.Second)
	for _, id := range who {
		name, ok := ca.S.MemberName(id)
		if !ok || name == "" {
			t.Errorf("%s wasn't fetched for the toast", id)
			continue
		}
		if !strings.Contains(n.Body, "@"+name) || strings.Contains(n.Body, id) {
			t.Errorf("the toast's body %q doesn't name %s as %q", n.Body, id, "@"+name)
		}
	}
}

// Members still unknown after the wait (users/info has no such member):
// a bare mention reads as nothing, never the id; a labelled one keeps its
// label, as the conversion wrote it.
func testNotifyNamesMembersStillUnknown(t *testing.T) {
	a, ca, fs, rec := privNoteAppFS(t)
	conv, sender := groupDMFixture(t, ca)
	const bare, labelled = "U0NOBODY097", "U0NOBODY098"
	n := noteToast(t, a, ca, fs, rec, conv.ID, sender, "1762520800.000100",
		"<@"+bare+"> and <@"+labelled+"|dana> please review", 200*time.Millisecond)
	for _, id := range []string{bare, labelled} {
		if strings.Contains(n.Body, id) {
			t.Errorf("the toast's body %q carries the id %s", n.Body, id)
		}
	}
	if !strings.Contains(n.Body, "@dana please review") {
		t.Errorf("the toast's body %q lost the labelled mention's label (want \"@dana please review\")", n.Body)
	}
}

// A 1:1 DM whose partner the store doesn't hold: the toast waits for them
// and is titled with their name.
func testNotifyNamesTheDMPartner(t *testing.T) {
	a, ca, fs, rec := privNoteAppFS(t)
	dm := fixtureConv(t, ca, fakeslack.ThreadDMID)
	ca.S.PutConv(dm)
	if _, held := ca.S.RawUser(dm.User); held {
		t.Fatal("the store holds the DM's partner already")
	}
	n := noteToast(t, a, ca, fs, rec, dm.ID, dm.User, "1762520900.000100", "a synthetic question", time.Second)
	u, ok := ca.RawUser(dm.User)
	if !ok || u.Name == "" {
		t.Fatalf("the DM's partner wasn't fetched for the toast %q", n.Title)
	}
	if !strings.Contains(n.Title, u.Name) || strings.Contains(n.Title, dm.User) {
		t.Errorf("the toast's title %q doesn't name the DM's partner %q", n.Title, u.Name)
	}
}

// A typed message mentions people as rich_text user elements, and its
// toast's body comes from its blocks (richtext.NotificationMessageText). A
// member the store didn't hold is named once the toast's wait brought
// them, after one users/info ask. One users/info answers too late for
// (past noteResolveWait) reads as nothing, and the body's conversion
// doesn't ask for them again: getContentForNotification runs after
// ensureModelsArePresent and fetches no one.
func TestNotifyNamesABlockMention(t *testing.T) {
	for _, slow := range []bool{false, true} {
		a, ca, fs, rec := privNoteAppFS(t)
		conv, sender := groupDMFixture(t, ca)
		var mentioned string
		for _, id := range fs.UserIDs() {
			in := false
			for _, m := range conv.Members {
				in = in || m == id
			}
			if _, held := ca.S.RawUser(id); !in && !held && id != fakeslack.SelfID {
				mentioned = id
				break
			}
		}
		if mentioned == "" {
			t.Fatal("the fixture has no member to mention")
		}
		var mu sync.Mutex
		asks := 0
		fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
			if method == "edge/users/info" {
				var up map[string]int64
				_ = json.Unmarshal(body["updated_ids"], &up)
				// at 0: asked for as a member the store doesn't hold (a
				// refetch of the copy it holds sends its updated stamp:
				// core/member_fresh.go)
				if st, ok := up[mentioned]; ok && st == 0 {
					mu.Lock()
					asks++
					mu.Unlock()
					if slow {
						time.Sleep(noteResolveWait + time.Second)
					}
				}
			}
			return nil, false
		})
		t.Cleanup(func() { fs.SetEdgeHook(nil) })
		evs, stop := ca.Subscribe()
		ts := "1762521000.000101"
		if slow {
			ts = "1762521000.000102"
		}
		raw, _ := json.Marshal(map[string]any{"type": "message", "channel": conv.ID, "user": sender, "ts": ts,
			"text": "ping <@" + mentioned + "> please",
			"blocks": []any{map[string]any{"type": "rich_text", "block_id": "b1", "elements": []any{map[string]any{"type": "rich_text_section",
				"elements": []any{map[string]any{"type": "text", "text": "ping "}, map[string]any{"type": "user", "user_id": mentioned},
					map[string]any{"type": "text", "text": " please"}}}}}}})
		cj, _ := json.Marshal(conv.ID)
		ca.Inject(slack.Event{Type: "message", Channel: cj, Raw: raw})
		var n *desktopNote
		for dl := time.After(10 * time.Second); n == nil; {
			select {
			case ev := <-evs:
				if ev.Type == "message" && ev.Channel == conv.ID && ev.TS == ts {
					a.data.handle(a, ev)
					n = rec.wait(t, a, 1)
				}
			case <-dl:
				t.Fatal("core never announced the message")
			}
		}
		stop()
		time.Sleep(1500 * time.Millisecond) // time for an ask the conversion might start
		mu.Lock()
		got := asks
		mu.Unlock()
		if strings.Contains(n.Body, mentioned) {
			t.Errorf("slow %v: the toast's body %q carries the id %s", slow, n.Body, mentioned)
		}
		if !slow {
			name, ok := ca.S.MemberName(mentioned)
			if !ok || !strings.Contains(n.Body, "@"+name) {
				t.Errorf("the toast's body %q doesn't name the mention (@%s)", n.Body, name)
			}
		}
		if got != 1 {
			t.Errorf("slow %v: users/info asked for the mentioned member %d times, want once (the toast's wait)", slow, got)
		}
	}
}

// A member the viewer hid (hidden_users) reads "Hidden user" in a toast's
// body, with no @ and never their name or id, as Slack's userToText
// writes them.
func testNotifyNamesAHiddenMember(t *testing.T) {
	a, ca, fs, rec := privNoteAppFS(t)
	conv, sender := groupDMFixture(t, ca)
	hidden := strangers(t, ca, fs, conv, 1)[0]
	fs.SetPrefs(map[string]any{"mute_sounds": true, "hidden_users": hidden})
	if _, err := ca.RefreshPrefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	n := noteToast(t, a, ca, fs, rec, conv.ID, sender, "1762521000.000100", "<@"+hidden+"> joined the synthetic standup", 200*time.Millisecond)
	if !strings.HasSuffix(n.Body, ": Hidden user joined the synthetic standup") || strings.Contains(n.Body, "Name hidden") || strings.Contains(n.Body, hidden) {
		t.Errorf("the toast's body %q: want the hidden member as \"Hidden user\", no @, no id", n.Body)
	}
}

// A message from a member the viewer hid (hidden_users) shows no toast, in
// a group DM or a DM, as Slack's maybeShowNotification gives up for a
// hidden sender (isUserHidden, unless the org locked hide_person_opt_out):
// Clack toasted their name and their text.
func testNotifyNamesNoToastFromAHiddenSender(t *testing.T) {
	for _, dm := range []bool{false, true} {
		name := map[bool]string{false: "group DM", true: "DM"}[dm]
		t.Run(name, func(t *testing.T) {
			a, ca, fs, rec := privNoteAppFS(t)
			var ch, sender string
			if dm {
				d := fixtureConv(t, ca, fakeslack.ThreadDMID)
				ca.S.PutConv(d)
				ch, sender = d.ID, d.User
			} else {
				conv, s := groupDMFixture(t, ca)
				ch, sender = conv.ID, s
			}
			fs.SetPrefs(map[string]any{"mute_sounds": true, "hidden_users": sender})
			if _, err := ca.RefreshPrefs(context.Background()); err != nil {
				t.Fatal(err)
			}
			noteSend(t, a, ca, fs, ch, sender, "1762521100.000100", "a synthetic message from someone hidden", 200*time.Millisecond)
			quiet(a, rec) // past users/info
			if n := quiet(a, rec); n != 0 {
				t.Errorf("%s: %d toasts for a message from a member the viewer hid", name, n)
			}
		})
	}
}

// namedUser is a synthetic member with a display name and a real name.
func namedUser(id, handle, display, real string) slack.User {
	return slack.User{ID: id, Name: handle, RealName: real, Profile: slack.Profile{DisplayName: display, RealName: real}}
}

// A group DM's toast is titled as getMpimDisplayNameAlphabetical names it:
// its members' names sorted as Slack's sorter does (en-US, numeric), not
// in the API's order, under the viewer's display_real_names, and "Name
// hidden" for one the viewer hid. The body's "{sender}: " follows
// display_real_names too (getPrefCompliantMemberNameById); a mention
// doesn't (userToText's getMemberMentionName: the display name) unless
// the viewer's mentions show real names (shouldDisplayRealNamesInMentions:
// the mentions_full_names_only_pref experiment, then
// mentions_real_names_override, then the team's
// display_real_names_in_mentions). Clack titled it in the API's order
// with display names and the hidden member's own name (the reviews).
func testNotifyNamesTheGroupDMAsSlackDoes(t *testing.T) {
	const plain, real = "New message in adam, Name hidden, zoe", "New message in Adam Apple, Name hidden, Zoe Zimmer"
	const noted, notedReal, mentionReal = "zoe: @adam took the synthetic notes", "Zoe Zimmer: @adam took the synthetic notes", "zoe: @Adam Apple took the synthetic notes"
	inMentions := map[string]json.RawMessage{"display_real_names_in_mentions": json.RawMessage("true")}
	for _, c := range []struct {
		name        string
		prefs       map[string]any
		team        map[string]json.RawMessage
		experiment  string // mentions_full_names_only_pref's group
		title, body string
	}{
		{"display names", nil, nil, "", plain, noted},
		{"display_real_names", map[string]any{"display_real_names": true}, nil, "", real, notedReal},
		{"display_real_names_override", map[string]any{"display_real_names_override": 1}, nil, "", real, notedReal},
		{"real names in mentions", map[string]any{"mentions_real_names_override": 1}, nil, "on", plain, mentionReal},
		{"the team's real names in mentions", nil, inMentions, "on", plain, mentionReal},
		{"display names in mentions over the team's", map[string]any{"mentions_real_names_override": -1}, inMentions, "on", plain, noted},
		{"real names in mentions, out of the experiment", map[string]any{"mentions_real_names_override": 1}, inMentions, "off", plain, noted},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, ca, fs, rec := privNoteAppFS(t)
			a.data.selfID = fakeslack.SelfID // a session's snapshot sets it
			conv, _ := groupDMFixture(t, ca)
			var others []string
			for _, id := range conv.Members {
				if id != fakeslack.SelfID {
					others = append(others, id)
				}
			}
			if len(others) < 3 {
				t.Fatalf("the group DM has %d members besides the viewer, want 3", len(others))
			}
			// in the API's order: zoe, the member the viewer hid, adam
			zoe, hidden, adam := others[0], others[1], others[2]
			us := map[string]slack.User{
				zoe:    namedUser(zoe, "zoe.z", "zoe", "Zoe Zimmer"),
				hidden: namedUser(hidden, "mia.m", "mia", "Mia Moss"),
				adam:   namedUser(adam, "adam.a", "adam", "Adam Apple"),
			}
			prefs := map[string]any{"hidden_users": hidden}
			for k, v := range c.prefs {
				prefs[k] = v
			}
			fs.SetPrefs(prefs)
			if _, err := ca.RefreshPrefs(context.Background()); err != nil {
				t.Fatal(err)
			}
			if c.team != nil {
				ca.SetTeamPrefs(c.team)
			}
			ca.SetExperimentGroup("mentions_full_names_only_pref", c.experiment)
			noteSendHook(t, a, ca, fs, conv.ID, zoe, "1762521200.000100", "<@"+adam+"> took the synthetic notes", usersInfoAs(us, 200*time.Millisecond))
			n := rec.wait(t, a, 1)
			if n.Title != c.title || n.Body != c.body {
				t.Errorf("notified %q / %q, Slack %q / %q", n.Title, n.Body, c.title, c.body)
			}
		})
	}
}

// A group DM whose members users/info never brought (none held after the
// wait) is titled as Slack titles it: getMpimDisplayNameAlphabetical
// leaves out every member it can't name, and getNotificationTitle reads
// "New message in " with nothing after it. Never the sidebar's name for
// it, the handles in its mpdm slug or formatChannelName's
// "unknown-channel" (none of them Slack's), and no conversations.info for
// it: its name is its members', the people the toast waited for. Clack
// titled it from the sidebar's row or the slug (the reviews).
func testNotifyNamesTheGroupDMWhoseMembersNeverCame(t *testing.T) {
	for _, named := range []bool{true, false} {
		t.Run(map[bool]string{true: "the sidebar named it", false: "the sidebar has its slug"}[named], func(t *testing.T) {
			a, ca, fs, rec := privNoteAppFS(t)
			a.data.selfID = fakeslack.SelfID
			conv, sender := groupDMFixture(t, ca)
			row := "alex"
			if !named {
				row = strings.TrimPrefix(conv.Name, "mpdm-")
			}
			a.data.m.Convs[conv.ID] = &convInfo{ID: conv.ID, Name: row, Kind: "mpim", Members: conv.Members}
			var mu sync.Mutex
			lookups := 0
			fs.SetHook(func(method string, form url.Values) (any, bool) {
				if method == "conversations.info" && form.Get("channel") == conv.ID {
					mu.Lock()
					lookups++
					mu.Unlock()
				}
				return nil, false
			})
			t.Cleanup(func() { fs.SetHook(nil) })
			noteSendHook(t, a, ca, fs, conv.ID, sender, "1762521300.000100", "a synthetic hello", usersInfoAs(nil, 0))
			n := rec.wait(t, a, 1)
			if n.Title != "New message in " {
				t.Errorf("titled %q, Slack \"New message in \" (no member it can name)", n.Title)
			}
			mu.Lock()
			defer mu.Unlock()
			if lookups > 0 {
				t.Errorf("%d conversations.info lookups of the group DM for its title: its name is its members'", lookups)
			}
		})
	}
}

// noteMembers puts the people a toast's title names, its sender and its
// group DM's members, ahead of the members its text mentions, so a
// message mentioning more people than one users/info batch
// (noteMembersMax) still waits for them; never the viewer.
func testNotifyMembersPutsTheTitlesPeopleFirst(t *testing.T) {
	a, ca, _, _ := privNoteAppFS(t)
	a.data.selfID = fakeslack.SelfID
	conv, sender := groupDMFixture(t, ca)
	text := ""
	for i := 0; i < noteMembersMax+20; i++ {
		text += fmt.Sprintf("<@U0NOTE%05d> ", i)
	}
	m := ca.MessageFromSlack(conv.ID, &slack.Message{Type: "message", User: sender, TS: "1762521400.000100", Text: text + "all hands"})
	got := a.data.noteMembers(&m)
	if len(got) != noteMembersMax {
		t.Errorf("%d people to wait for, want one users/info batch of %d", len(got), noteMembersMax)
	}
	in := map[string]bool{}
	for _, id := range got {
		in[id] = true
	}
	for _, id := range conv.Members {
		switch {
		case id == fakeslack.SelfID && in[id]:
			t.Error("the toast waits for the viewer")
		case id != fakeslack.SelfID && !in[id]:
			t.Errorf("the group's member %s, whom the title names, was cut for the mentions", id)
		}
	}
}

// A DM's toast names its partner under the viewer's display_real_names
// (getPrefCompliantMemberNameById), whether the sidebar lists the DM (its
// row has their display name: a followed thread's reply is titled from
// it) or only core knows it; and a socket message in it is titled "New
// message from" that name.
func testNotifyNamesTheDMPartnerUnderThePref(t *testing.T) {
	a, ca, fs, rec := privNoteAppFS(t)
	a.data.selfID = fakeslack.SelfID
	dm := fixtureConv(t, ca, fakeslack.ThreadDMID)
	ca.S.PutConv(dm)
	ca.S.PutUsers([]slack.User{namedUser(dm.User, "zoe.z", "zoe", "Zoe Zimmer")})
	for i, real := range []bool{false, true} {
		fs.SetPrefs(map[string]any{"display_real_names": real})
		if _, err := ca.RefreshPrefs(context.Background()); err != nil {
			t.Fatal(err)
		}
		want := map[bool]string{false: "zoe", true: "Zoe Zimmer"}[real]
		a.data.m.Convs[dm.ID] = &convInfo{ID: dm.ID, Name: "zoe", Kind: "im", User: dm.User}
		if c, named := a.data.noteConv(dm.ID); c == nil || !named || c.Name != want {
			t.Errorf("display_real_names %v, the sidebar's row: named %+v, want %q", real, c, want)
		}
		delete(a.data.m.Convs, dm.ID)
		if c, named := a.data.noteConv(dm.ID); c == nil || !named || c.Name != want {
			t.Errorf("display_real_names %v, core's DM: named %+v, want %q", real, c, want)
		}
		noteSend(t, a, ca, fs, dm.ID, dm.User, fmt.Sprintf("1762521500.00010%d", i), "a synthetic question", 0)
		n := rec.wait(t, a, i+1)
		if n.Title != "New message from "+want || n.Body != "a synthetic question" {
			t.Errorf("display_real_names %v: notified %q / %q, Slack %q / %q", real, n.Title, n.Body, "New message from "+want, "a synthetic question")
		}
	}
}

func TestNotifyNames(t *testing.T) {
	t.Run("ABotPostHasNoSenderPrefix", testNotifyNamesABotPostHasNoSenderPrefix)
	t.Run("NoThreadToastFromAHiddenSender", testNotifyNamesNoThreadToastFromAHiddenSender)
	t.Run("ABlockMentionLikeItsText", testNotifyNamesABlockMentionLikeItsText)
}

// A post with no user, a webhook's or a legacy bot's (bot_id and a
// username), that mentions the viewer toasts its text alone: Slack's
// getContentForNotification writes "{sender}: " from the message's user
// (getPrefCompliantMemberNameById), and there is none. Clack wrote the
// username as the sender, "deploy-bot: ..." (the reviews).
func testNotifyNamesABotPostHasNoSenderPrefix(t *testing.T) {
	a, ca, fs, rec := privNoteAppFS(t)
	a.data.selfID = fakeslack.SelfID
	pub := fixtureConv(t, ca, fakeslack.ThreadPublicID)
	ca.S.PutConv(pub)
	a.data.m.Convs[pub.ID] = &convInfo{ID: pub.ID, Name: pub.Name, Kind: "channel"}
	noteSendRaw(t, a, ca, fs, map[string]any{"type": "message", "subtype": "bot_message", "channel": pub.ID, "ts": "1762521600.000100",
		"bot_id": "B0DEPLOY01", "username": "deploy-bot", "text": "<@" + fakeslack.SelfID + "> the synthetic deploy finished"},
		usersInfoAs(nil, 0))
	n := rec.wait(t, a, 1)
	if n.Title != "New message in #"+pub.Name {
		t.Errorf("titled %q, Slack \"New message in #%s\"", n.Title, pub.Name)
	}
	if strings.Contains(n.Body, "deploy-bot") || !strings.HasSuffix(n.Body, " the synthetic deploy finished") {
		t.Errorf("the toast's body %q: want the text alone, no \"deploy-bot: \"", n.Body)
	}
}

// A followed thread's reply (the server's desktop_notification) from a
// member the viewer hid shows nothing (shouldShowNotificationForDesktop
// Notification's 29: "user" in it and isUserHidden), after the reply's
// own checks, and an invite from one still shows: Slack returns 0 for
// is_channel_invite first. Clack checked the hidden sender first, so an
// invite from a hidden member never showed (the reviews).
func testNotifyNamesNoThreadToastFromAHiddenSender(t *testing.T) {
	const priv, root = fakeslack.ThreadPrivateID, "1762520000.000100"
	for _, c := range []struct {
		name           string
		hidden, invite bool
		toasts         bool
	}{
		{"a reply from someone hidden", true, false, false},
		{"a reply from someone else", false, false, true},
		{"an invite from someone hidden", true, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, ca, fs, rec := privNoteAppFS(t)
			ca.S.PutConv(fixtureConv(t, ca, priv))
			const hidden, other = "U0FAKE00002", "U0FAKE00003"
			fs.SetPrefs(map[string]any{"mute_sounds": true, "hidden_users": hidden})
			if _, err := ca.RefreshPrefs(context.Background()); err != nil {
				t.Fatal(err)
			}
			from := other
			if c.hidden {
				from = hidden
			}
			ev := map[string]any{"type": "desktop_notification", "channel": priv, "ts": "1762521700.000100", "msg": "1762521700.000100",
				"thread_ts": root, "user": from, "content": "Robin Example: a synthetic reply", "title": "Thread in th-secret-plans"}
			if c.invite {
				ev = map[string]any{"type": "desktop_notification", "channel": priv, "is_channel_invite": true, "user": from,
					"content": "Robin Example invited you", "title": "th-secret-plans"}
			}
			raw, _ := json.Marshal(ev)
			ca.S.NoteAdded("1762521700.000100") // the reply's own message came first (the notifications' maxTs, reason 19)
			a.data.handle(a, core.Event{Type: "desktop_notification", Channel: priv, Raw: raw})
			if n := quiet(a, rec); (n > 0) != c.toasts {
				t.Errorf("%d toasts, want %v", n, c.toasts)
			}
		})
	}
}

// A toast's body names a mention the same whether it comes from the
// message's blocks (richtext.NotificationMessageText with noteNames: a rich_text
// user element, a Block Kit section's mrkdwn) or from its text: userToText
// (noteMentionName), the display name unless the viewer's mentions show
// real names (the team's display_real_names_in_mentions under
// mentions_full_names_only_pref), and "Hidden user", no @ and never their
// name or id, for a member the viewer hid (hidden_users). Synthetic
// people.
func testNotifyNamesABlockMentionLikeItsText(t *testing.T) {
	inMentions := map[string]json.RawMessage{"display_real_names_in_mentions": json.RawMessage("true")}
	const tail = " took the synthetic notes"
	for _, c := range []struct {
		name       string
		team       map[string]json.RawMessage
		experiment string
		adam, body string // noteNames' name for adam, the toast's body
	}{
		{"display names", nil, "", "adam", "zoe: @adam and Hidden user" + tail},
		{"the team's real names in mentions", inMentions, "on", "Adam Apple", "zoe: @Adam Apple and Hidden user" + tail},
	} {
		for _, src := range []string{"rich_text", "section", "text"} {
			t.Run(c.name+"/"+src, func(t *testing.T) {
				a, ca, fs, rec := privNoteAppFS(t)
				a.data.selfID = fakeslack.SelfID // a session's snapshot sets it
				conv, _ := groupDMFixture(t, ca)
				var others []string
				for _, id := range conv.Members {
					if id != fakeslack.SelfID {
						others = append(others, id)
					}
				}
				if len(others) < 3 {
					t.Fatalf("the group DM has %d members besides the viewer, want 3", len(others))
				}
				zoe, hidden, adam := others[0], others[1], others[2]
				us := map[string]slack.User{
					zoe:    namedUser(zoe, "zoe.z", "zoe", "Zoe Zimmer"),
					hidden: namedUser(hidden, "mia.m", "mia", "Mia Moss"),
					adam:   namedUser(adam, "adam.a", "adam", "Adam Apple"),
				}
				fs.SetPrefs(map[string]any{"hidden_users": hidden})
				if _, err := ca.RefreshPrefs(context.Background()); err != nil {
					t.Fatal(err)
				}
				if c.team != nil {
					ca.SetTeamPrefs(c.team)
				}
				ca.SetExperimentGroup("mentions_full_names_only_pref", c.experiment)
				text := "<@" + adam + "> and <@" + hidden + ">" + tail
				msg := map[string]any{"type": "message", "channel": conv.ID, "user": zoe, "ts": "1762521300.000100", "text": text}
				switch src {
				case "rich_text":
					msg["blocks"] = []any{map[string]any{"type": "rich_text", "block_id": "b1", "elements": []any{map[string]any{
						"type": "rich_text_section", "elements": []any{
							map[string]any{"type": "user", "user_id": adam}, map[string]any{"type": "text", "text": " and "},
							map[string]any{"type": "user", "user_id": hidden}, map[string]any{"type": "text", "text": tail}}}}}}
				case "section":
					msg["blocks"] = []any{map[string]any{"type": "section", "block_id": "s1",
						"text": map[string]any{"type": "mrkdwn", "text": text}}}
				}
				noteSendRaw(t, a, ca, fs, msg, usersInfoAs(us, 200*time.Millisecond))
				n := rec.wait(t, a, 1)
				if n.Body != c.body || strings.Contains(n.Body, hidden) || strings.Contains(n.Body, "Mia") || strings.Contains(n.Body, "mia") {
					t.Errorf("the toast's body %q, Slack %q", n.Body, c.body)
				}
				r := noteNames{ca.S, a.data}
				if got := r.MentionName(adam); got != c.adam {
					t.Errorf("noteNames names adam %q, want %q (noteMentionName's)", got, c.adam)
				}
				if got := r.MentionName(hidden); got != "" {
					t.Errorf("noteNames names the hidden member %q, want nothing", got)
				}
			})
		}
	}
}

// Notifications reach the system in the order their messages came (Slack
// shows each from messageReceived, in the socket event's task): the
// continuations of the ones that waited for lookups, their
// showNotification dispatches and their hand-over to the system each went
// through a goroutine of their own, and any two could swap.

// noteEvents brings evs over core's socket path and returns the message
// events core emits for them, in the order of evs, as the subscription
// hands them to the UI's backend.
func noteEvents(t *testing.T, ca *core.App, evs ...map[string]any) []core.Event {
	t.Helper()
	sub, stop := ca.Subscribe()
	defer stop()
	var mu sync.Mutex
	got := map[string]core.Event{}
	go func() {
		for e := range sub {
			if e.Type == "message" {
				mu.Lock()
				got[e.TS] = e
				mu.Unlock()
			}
		}
	}()
	for _, ev := range evs {
		raw, _ := json.Marshal(ev)
		chRaw, _ := json.Marshal(ev["channel"])
		ca.Inject(slack.Event{Type: "message", Channel: chRaw, Raw: raw})
	}
	out := make([]core.Event, 0, len(evs))
	for dl := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		mu.Lock()
		out = out[:0]
		for _, ev := range evs {
			if e, ok := got[ev["ts"].(string)]; ok {
				out = append(out, e)
			}
		}
		mu.Unlock()
		if len(out) == len(evs) {
			return out
		}
		if time.Now().After(dl) {
			t.Fatalf("core emitted %d of the %d messages", len(out), len(evs))
		}
	}
}

// noteSocket returns a func that brings ev over core's socket path and
// hands the message event core emits for it to the UI's backend, as the
// subscription does.
func noteSocket(t *testing.T, a *App, ca *core.App) func(ev map[string]any) {
	return func(ev map[string]any) {
		t.Helper()
		for _, e := range noteEvents(t, ca, ev) {
			a.data.handle(a, e)
		}
	}
}

// noteBodies is what the notifications rec holds read, in order.
func noteBodies(rec *noteRec) []string {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	out := make([]string, len(rec.notes))
	for i, n := range rec.notes {
		out[i] = n.Body
	}
	return out
}

// A burst of messages notifies in the order the messages came, whether
// there is nothing to wait for or every notification waits for its
// sender (one users/info for all of them, which answers them together).
func TestNotificationBurstInOrder(t *testing.T) {
	for _, wait := range []bool{false, true} {
		name := "nothing to wait for"
		if wait {
			name = "each waits for its sender"
		}
		t.Run(name, func(t *testing.T) {
			a, ca, fs, rec := noteApp(t)
			ch := fs.ChannelIDs()[2]
			ca.S.PutConv(slack.Conversation{ID: ch, Name: "burst", IsChannel: true, IsMember: true})
			sender := fs.UserIDs()[3]
			users := []slack.User{{ID: fakeslack.SelfID, Name: "self"}}
			if wait {
				sender = fakeslack.SynthMemberID(61) // someone the store doesn't hold
				fs.SetFault("edge/users/info", fakeslack.Fault{Delay: 200 * time.Millisecond})
			} else {
				users = append(users, slack.User{ID: sender, Name: "ada", Profile: slack.Profile{DisplayName: "ada"}})
			}
			ca.S.PutUsers(users)
			const n = 12
			var evs []map[string]any
			for k := 0; k < n; k++ {
				ts := fmt.Sprintf("1762520399.0001%02d", k)
				evs = append(evs, map[string]any{"type": "message", "channel": ch, "user": sender, "ts": ts, "event_ts": ts,
					"text": fmt.Sprintf("<@%s> burst %02d", fakeslack.SelfID, k)})
			}
			for _, e := range noteEvents(t, ca, evs...) { // back to back, as the pump hands a burst over
				a.data.handle(a, e)
			}
			rec.wait(t, a, n)
			time.Sleep(50 * time.Millisecond) // any straggler
			a.drain()
			got := noteBodies(rec)
			if len(got) != n {
				t.Fatalf("%d notifications for %d messages: %q", len(got), n, got)
			}
			for k, b := range got {
				if want := fmt.Sprintf("burst %02d", k); !strings.Contains(b, want) {
					t.Errorf("notification %d reads %q, want %q: out of order (all: %q)", k, b, want, got)
					break
				}
			}
		})
	}
}

// A socket message from someone core never fetched goes to the views at
// once (core announces it without asking: the rows ask for the people
// they draw), and its desktop notification waits for them, as Slack's
// showNotification awaits ensureModelsArePresent for the sender and the
// people the text mentions (at most 5 s): it names both, never the id or
// nobody. The message comes the socket's way into a conversation nobody
// opened and into a thread that isn't cached, where no window or thread
// holds it: most notifications. The body is built from the socket's own
// copy, converted again once the people are in.
func TestNotificationWaitsForNewPeople(t *testing.T) {
	cases := []struct {
		name   string
		thread bool // a reply under a root no thread cache holds
	}{
		{"a conversation nobody opened", false},
		{"a thread that isn't cached", true},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, ca, fs, rec := noteApp(t)
			ca.S.PutUsers([]slack.User{{ID: fakeslack.SelfID, Name: "self"}}) // the viewer, as every session holds them (a reply's mention reads it)
			socket := noteSocket(t, a, ca)
			fs.SetFault("edge/users/info", fakeslack.Fault{Delay: 300 * time.Millisecond})
			sender, mentioned := fakeslack.SynthMemberID(7+10*i), fakeslack.SynthMemberID(8+10*i)
			ch := fs.ChannelIDs()[2]
			ts := "1762520199.00030" + string(rune('0'+i))
			ev := map[string]any{"type": "message", "channel": ch, "user": sender, "ts": ts, "event_ts": ts,
				"text": "<@" + fakeslack.SelfID + "> and <@" + mentioned + ">, can you two look?"}
			if tc.thread {
				ev["thread_ts"] = "1762520100.000100"
			}
			socket(ev)
			if _, held := ca.StoredMessage(ch, ts); held {
				t.Fatal("a window or thread holds the message: the case needs one nobody holds")
			}
			n := rec.wait(t, a, 1)
			senderName := strings.ToLower(strings.TrimPrefix(sender, "U0")) // synthNNNNNN, the synthetic member's display name
			mentionName := strings.ToLower(strings.TrimPrefix(mentioned, "U0"))
			if !strings.Contains(n.Title+" "+n.Body, senderName) {
				t.Errorf("the notification %q / %q doesn't name the sender %s", n.Title, n.Body, senderName)
			}
			if !strings.Contains(n.Body, mentionName) || strings.Contains(n.Body, mentioned) {
				t.Errorf("the body is %q, want the mention named %s (never its id)", n.Body, mentionName)
			}
		})
	}
}

// Two messages from the same new person notify in the order they came,
// and the person is asked for once: the second's wait shares the first's
// users/info (Slack's model fetch is one request per member while it is
// out). Both waits end together, and the goroutine each waited on could
// post the second first.
func TestNotificationsFromNewPersonInOrder(t *testing.T) {
	a, ca, fs, rec := noteApp(t)
	socket := noteSocket(t, a, ca)
	fs.SetFault("edge/users/info", fakeslack.Fault{Delay: 700 * time.Millisecond, Times: 1})
	sender := fakeslack.SynthMemberID(41)
	ch := fs.ChannelIDs()[2]
	asked := fs.CallCount("edge/users/info")
	texts := []string{"first", "second", "third", "fourth"}
	for i, text := range texts {
		ts := "1762520299.00010" + string(rune('0'+i))
		socket(map[string]any{"type": "message", "channel": ch, "user": sender, "ts": ts, "event_ts": ts,
			"text": "<@" + fakeslack.SelfID + "> " + text})
		time.Sleep(20 * time.Millisecond) // the next comes while the first waits
	}
	rec.wait(t, a, len(texts))
	got := noteBodies(rec)
	for i, text := range texts {
		if !strings.Contains(got[i], text) {
			t.Errorf("the notifications came as %q", got)
			break
		}
	}
	if n := fs.CallCount("edge/users/info") - asked; n != 1 {
		t.Errorf("%d users/info calls for the one new person, want 1", n)
	}
}

// Every notification of a conversation keeps its place: one with nothing
// to look up waits behind an earlier one of the same conversation still
// waiting for its sender (noteOrder, by conversation). Shown at once, the
// known sender's toast went out ahead of the new person's before it.
func TestNotificationsOfAConversationKeepTheirOrder(t *testing.T) {
	a, ca, fs, rec := noteApp(t)
	ch := fs.ChannelIDs()[2]
	ca.S.PutConv(slack.Conversation{ID: ch, Name: "order", IsChannel: true, IsMember: true})
	known := fs.UserIDs()[3]
	ca.S.PutUsers([]slack.User{{ID: fakeslack.SelfID, Name: "self"}, {ID: known, Name: "ada", Profile: slack.Profile{DisplayName: "ada"}}})
	fs.SetFault("edge/users/info", fakeslack.Fault{Delay: 300 * time.Millisecond})
	newbie := fakeslack.SynthMemberID(71)
	var evs []map[string]any
	for i, c := range []struct{ user, text string }{{newbie, "first, from someone new"}, {known, "second, from someone known"}} {
		ts := fmt.Sprintf("1762520499.0001%02d", i)
		evs = append(evs, map[string]any{"type": "message", "channel": ch, "user": c.user, "ts": ts, "event_ts": ts,
			"text": "<@" + fakeslack.SelfID + "> " + c.text})
	}
	for _, e := range noteEvents(t, ca, evs...) {
		a.data.handle(a, e)
	}
	rec.wait(t, a, 2)
	got := noteBodies(rec)
	if len(got) != 2 || !strings.Contains(got[0], "first") || !strings.Contains(got[1], "second") {
		t.Errorf("the notifications came as %q, want the new person's first", got)
	}
}

// timedNotes records when each desktop notification reached the system.
type timedNotes struct {
	mu    sync.Mutex
	notes []*desktopNote
	at    []time.Time
}

func (r *timedNotes) Notify(title, body string) error {
	return r.NotifyNote(&desktopNote{Title: title, Body: body})
}
func (r *timedNotes) NotifyActions(title, body string, _ []string, _ func(string)) error {
	return r.Notify(title, body)
}
func (r *timedNotes) NotifyNote(n *desktopNote) error {
	r.mu.Lock()
	r.notes = append(r.notes, n)
	r.at = append(r.at, time.Now())
	r.mu.Unlock()
	return nil
}

// Each message's notification goes through the plugins' showNotification
// patch on its own: in order, without waiting for the previous one's JS
// round trips. Slack's messageReceived dispatches showNotification for
// each message without awaiting the one before. With a patch (Taut's
// ShutUpSlackbot is on by default) and the plugin JS behind, a burst of
// DMs must neither come out of order nor queue each behind the last.
func TestNotificationsDontWaitForEachOther(t *testing.T) {
	// a CLACK_HOME of its own: Taut keeps its plugins in $CLACK_HOME/taut
	// (else ~/.config/clack/taut, shared by every test in the process and
	// on the runner), and enabled there the plugin ran in every later
	// test's App (TestPreviewFooterUnderComposerPlugin lost slackc's bridge
	// to its runtime) and -count's next run couldn't import it again
	t.Setenv("CLACK_HOME", t.TempDir())
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	c := e.a.data.core
	c.SetRealtime(true)
	e.until("the socket", 20*time.Second, func() bool { return c.RTM != nil && c.RTM.Connected() })
	e.until("Taut", 60*time.Second, func() bool { return e.a.Taut() != nil })
	tt := e.a.Taut()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// an id of its own each run too, whatever else outlives the App
	pluginID := fmt.Sprintf("NotifyPassThrough%d", time.Now().UnixNano())
	id, err := tt.Import(ctx, []byte(`(() => {
const TautPlugin = globalThis.TautPlugin
class NotifyPassThrough extends TautPlugin {
  static id = '`+pluginID+`'
  static pluginName = 'Notify pass-through'
  static description = 'Wraps showNotification and changes nothing'
  static category = 'notifications'
  static authors = ['test']
  static defaultConfig = { enabled: false }
  start() { this.off = this.api.redux.patchThunk('showNotification', (orig) => (...a) => orig(...a)) }
  stop() { this.off?.() }
}
return NotifyPassThrough
})()`), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.SetEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	e.until("the showNotification patch", 10*time.Second, func() bool { return tt.ThunkPatched("showNotification") })
	rt, err := tt.JS()
	if err != nil || rt == nil {
		t.Fatalf("no JS runtime: %v", err)
	}
	rec := &timedNotes{}
	e.a.notify = rec

	// the plugin JS stays 400 ms behind: 40 tasks of 10 ms, topped up
	const each, depth = 10 * time.Millisecond, 40
	for i := 0; i < depth; i++ {
		rt.Post(func(*jsrt.Ctx) { time.Sleep(each) })
	}
	stop := make(chan struct{})
	var bg sync.WaitGroup
	bg.Add(1)
	go func() {
		defer bg.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(each):
				rt.Post(func(*jsrt.Ctx) { time.Sleep(each) })
			}
		}
	}()
	defer func() {
		close(stop)
		bg.Wait()
		_ = rt.Do(func(*jsrt.Ctx) error { return nil })
	}()

	const dm = "D0FAKE00000"
	partner := fs.UserIDs()[1] // the DM's member (fakeslack's convs)
	var sent []time.Time
	for k := 0; k < 3; k++ {
		_, ev := fs.PostQuiet(dm, partner, fmt.Sprintf("dm %d of the burst", k))
		sent = append(sent, time.Now())
		fs.Push(ev)
		e.settle(100 * time.Millisecond)
	}
	if !e.untilSoft(15*time.Second, func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return len(rec.notes) >= 3
	}) {
		t.Fatalf("%d of the 3 notifications came", len(rec.notes))
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for k := 0; k < 3; k++ {
		if !strings.Contains(rec.notes[k].Body, fmt.Sprintf("dm %d of the burst", k)) {
			t.Errorf("notification %d reads %q: out of order", k, rec.notes[k].Body)
		}
		d := rec.at[k].Sub(sent[k])
		t.Logf("notification %d: %v after its message (the JS %v behind)", k, d.Round(time.Millisecond), depth*each)
		if d > 3*depth*each {
			t.Errorf("notification %d came %v after its message, with the plugin JS %v behind: it waited for the ones before it", k, d.Round(time.Millisecond), depth*each)
		}
	}
}

// soundBackend is the page's players in a test: it records each source a
// page element opens (the bytes read through its Open) and plays at once:
// playing, then pause and ended.
type soundBackend struct {
	mu      sync.Mutex
	opened  []media.Source
	read    [][]byte
	players []*soundPlayer
}

func (b *soundBackend) Name() string     { return "test-sounds" }
func (b *soundBackend) Available() error { return nil }
func (b *soundBackend) New(src media.Source, _ func()) (media.Player, error) {
	rc, _, err := src.Open(context.Background(), 0)
	if err != nil {
		return nil, err
	}
	data, _ := io.ReadAll(rc)
	rc.Close()
	p := &soundPlayer{ev: make(chan media.Event, 64)}
	b.mu.Lock()
	b.opened, b.read, b.players = append(b.opened, src), append(b.read, data), append(b.players, p)
	b.mu.Unlock()
	return p, nil
}

func (b *soundBackend) plays() (opens, plays int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.players {
		p.mu.Lock()
		plays += p.plays
		p.mu.Unlock()
	}
	return len(b.players), plays
}

type soundPlayer struct {
	mu     sync.Mutex
	plays  int
	closed bool
	ev     chan media.Event
}

func (p *soundPlayer) Play() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.plays++
	st := media.State{Duration: time.Second, Ready: 4}
	p.ev <- media.Event{Kind: media.Playing, State: st}
	st.Paused, st.Ended = true, true
	p.ev <- media.Event{Kind: media.Pause, State: st}
	p.ev <- media.Event{Kind: media.Ended, State: st}
}
func (p *soundPlayer) Pause()                  {}
func (p *soundPlayer) Seek(time.Duration)      {}
func (p *soundPlayer) SetVolume(float64)       {}
func (p *soundPlayer) SetMuted(bool)           {}
func (p *soundPlayer) SetLoop(bool)            {}
func (p *soundPlayer) SetRate(float64)         {}
func (p *soundPlayer) SetDrawSize(image.Point) {}
func (p *soundPlayer) Op(still paint.ImageOp, _ image.Point) paint.ImageOp {
	return still
}
func (p *soundPlayer) State() media.State         { return media.State{} }
func (p *soundPlayer) Events() <-chan media.Event { return p.ev }
func (p *soundPlayer) Stats() media.Stats         { return media.Stats{} }
func (p *soundPlayer) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.closed = true
		close(p.ev)
	}
}

// TestNotifySoundOnThePage: with the plugins' runtime up, a message
// notification's sound plays through Slack's sound playback on the page
// (notify.go's page branch: Taut.PlaySound, the page's <audio> element):
// pageMedia.Open takes Slack's sound from Clack's copy of its CDN file
// (SoundBytes), knows it by its bytes (an MP3), and the element plays it
// on the players, its events coming back through pagePlayer.Next. The
// same sound again plays the same element again (no second open). A
// source past the 32 MB cap isn't opened, and a page source is known by
// its bytes before its URL. In tests the page's sounds reach PlayHook,
// every one of them, not only the one that opened the element: a burst
// of five more plays all arrive, and the page isn't held up by them.
func TestNotifySoundOnThePage(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("CLACK_HOME", t.TempDir())
	knock := huddleui.SoundURL("knock_brush.mp3")
	if err := os.MkdirAll(filepath.Join(cache, "clack", "sounds"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "clack", "sounds", path.Base(knock)), mediatest.TonesMP3, 0o644); err != nil {
		t.Fatal(err)
	}
	sounds := &soundBackend{}
	old := pageMediaBackend
	pageMediaBackend = func() media.Backend { return sounds }
	t.Cleanup(func() { pageMediaBackend = old })

	a, ca, _ := fakePrefsApp(t)
	a.notify = &recNotifier{}
	ca.SetDNDStatus(core.DNDStatus{})
	a.data.startTaut(a)
	t.Cleanup(func() { a.data.stopTaut() })
	tt := a.Taut()
	if tt == nil {
		t.Fatal("no plugin runtime")
	}
	if _, err := tt.JS(); err != nil {
		t.Fatal(err)
	}

	a.notifyMessage("t", "b", nil)
	waitFor(t, a, "the notification's sound on the page", func() bool { _, plays := sounds.plays(); return plays == 1 })
	sounds.mu.Lock()
	src, read := sounds.opened[0], sounds.read[0]
	sounds.mu.Unlock()
	if src.Ext != "mp3" || src.Mime != "audio/mp3" || !bytes.Equal(read, mediatest.TonesMP3) {
		t.Errorf("the page opened %s (%s) with %d bytes; want Clack's copy of Slack's MP3, known by its bytes", src.Ext, src.Mime, len(read))
	}
	if !tt.PlaySound(knock) {
		t.Fatal("PlaySound reported no page")
	}
	waitFor(t, a, "the same sound again", func() bool { _, plays := sounds.plays(); return plays == 2 })
	if opens, _ := sounds.plays(); opens != 1 {
		t.Errorf("%d opens for two plays of one sound, want the element's one", opens)
	}

	if _, err := (pageMedia{}).Open("blob:big", make([]byte, pageMediaMax+1)); err == nil {
		t.Error("a source past the 32 MB cap opened")
	}
	for _, c := range []struct {
		src  string
		data []byte
		want string
	}{
		{"blob:x", mediatest.TonesWAV, "wav"}, {"blob:x.mp3", mediatest.TonesOgg, "ogg"},
		{"blob:x", mediatest.TonesWebM, "webm"}, {"blob:x", mediatest.TonesOpusMP4, "m4a"},
		{"slick-custom-sounds://current/sound.flac?p=a", []byte("fLaC...."), "flac"},
	} {
		if got := pageMediaExt(c.src, c.data); got != c.want {
			t.Errorf("pageMediaExt(%q, %d bytes) = %q, want %q", c.src, len(c.data), got, c.want)
		}
	}

	var mu sync.Mutex
	var hooked []string
	huddleui.PlayHook = func(f string) { mu.Lock(); hooked = append(hooked, f); mu.Unlock() }
	t.Cleanup(func() { huddleui.PlayHook = nil })
	hummus := huddleui.SoundURL("hummus.mp3")
	tt.PlaySound(hummus)
	waitFor(t, a, "the first hooked sound", func() bool { mu.Lock(); defer mu.Unlock(); return len(hooked) == 1 })
	time.Sleep(300 * time.Millisecond) // its element open: the rest play the one it opened
	for i := 0; i < 5; i++ {
		tt.PlaySound(hummus)
	}
	waitFor(t, a, "every hooked sound", func() bool { mu.Lock(); defer mu.Unlock(); return len(hooked) == 6 })
	mu.Lock()
	defer mu.Unlock()
	for _, f := range hooked {
		if f != "hummus.mp3" {
			t.Errorf("PlayHook got %q, want hummus.mp3", f)
		}
	}
}

// Private channels in notifications (Karim, 2026-11-14: "pruvate channels
// in notifs do not show up properly, they are like CKJOIRJWEIO"). Slack
// titles a notification with getDisplayNameForChannel (a private
// channel's bare name, "#name" for a public one) and writes its text's
// channel mentions with channelToText; neither ever shows a raw id
// (notify_conv.go). These run over fakeslack's thread-header fixture,
// whose conversations.info serves the private channel th-secret-plans.

// privNoteApp is noteApp over a fakeslack with the thread-header
// conversations: the private th-secret-plans (fakeslack.ThreadPrivateID),
// the public th-launch-notes, a DM and a group DM. The sidebar's rows
// (b.m.Convs) start empty, as between core learning a conversation and
// the next snapshot.
func privNoteApp(t *testing.T) (*App, *core.App, *noteRec) {
	t.Helper()
	a, ca, fs, rec := privNoteAppFS(t)
	// every conversation at Everything: the title and body tests' messages
	// (notifyIn) notify whatever their text, as rr's level has it
	fs.SetPrefs(map[string]any{"all_notifications_prefs": `{"channels":{},"global":{"global_desktop":"everything","global_mpdm_desktop":"everything"}}`})
	if _, err := ca.RefreshPrefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	// noteMsg's sender, held as a toast's sender is once it waited for
	// them (noteMembers): "{sender}: " is the member's name
	// (getPrefCompliantMemberNameById), never the message's own name
	ca.S.PutUsers([]slack.User{{ID: "U0FAKEUSER1", Name: "ada", Profile: slack.Profile{DisplayName: "Ada", RealName: "Ada Lovelace"}}})
	return a, ca, rec
}

// privNoteAppFS is privNoteApp with its fakeslack.
func privNoteAppFS(t *testing.T, opts ...func(*fakeslack.Size)) (*App, *core.App, *fakeslack.Server, *noteRec) {
	t.Helper()
	sz := fakeslack.Small
	sz.ThreadHeader = true
	for _, o := range opts {
		o(&sz)
	}
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	fs.SetPrefs(map[string]any{"mute_sounds": true})
	ca := core.New(slack.New(fs.Creds()), store.New(""))
	t.Cleanup(ca.Shutdown)
	if _, err := ca.RefreshPrefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	images := imgcache.New(func(ctx context.Context, url string) ([]byte, error) { return nil, errors.New("offline") }, "", nil)
	a := New(Options{ConfigDir: t.TempDir(), NoRealtime: true}, images)
	sh := theme.NewShaper()
	a.th.SetShapers(sh, sh)
	b := newBackend(ca, "")
	b.app = a
	b.ctx, b.cancel = context.WithCancel(context.Background())
	t.Cleanup(b.cancel)
	a.data = b
	storeTeam(ca)
	rec := &noteRec{}
	a.notify = rec
	return a, ca, fs, rec
}

// fixtureConv is id's conversation as fakeslack serves it.
func fixtureConv(t *testing.T, ca *core.App, id string) slack.Conversation {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := ca.C.ConversationInfo(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return *c
}

// notifyIn delivers Ada's message in ch, which privNoteApp's level of
// Everything notifies for (the rules read the text, not the event's
// Mention, which stays for the event's shape).
func notifyIn(a *App, ch, kind, ts, text string) {
	a.data.handle(a, core.Event{Type: "message", Channel: ch, TS: ts, ConvKind: kind, Msg: noteMsg(ts, "", text), Mention: true})
}

// quiet drains posted work for a while and reports the notifications.
func quiet(a *App, rec *noteRec) int {
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		a.drain()
		time.Sleep(20 * time.Millisecond)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return len(rec.notes)
}

// noIDTitle fails when the toast's title text carries the channel's id.
func noIDTitle(t *testing.T, n *desktopNote, id string) {
	t.Helper()
	if strings.Contains(n.Title, id) {
		t.Errorf("the title shows the channel id: %q", n.Title)
	}
	x := n.toastXML("")
	if !strings.Contains(x, "<text>"+toastEscape(n.Title)+"</text>") {
		t.Errorf("the toast's title text isn't %q: %s", n.Title, x)
	}
}

// A message in a private channel is titled with its bare name, as
// getDisplayNameForChannel names it, on both ways the name can be
// missing from what Clack read before: the conversation core just
// learned (users.conversations, a join, the lookup core does for the
// message) isn't in the sidebar's rows yet (the title was the sender's
// form, "New message from Ada"), and a conversation whose object came
// without its name (named by its id: "New message in C0THPRIVAT1").
func testNotifyPrivateChannelTitle(t *testing.T) {
	const priv = fakeslack.ThreadPrivateID
	t.Run("known to core, not in the sidebar rows", func(t *testing.T) {
		a, ca, rec := privNoteApp(t)
		ca.S.PutConv(fixtureConv(t, ca, priv))
		notifyIn(a, priv, "private", "1762520200.000100", "hello")
		n := rec.wait(t, a, 1)
		if n.Title != "New message in th-secret-plans" || n.Body != "Ada: hello" || n.Channel != priv {
			t.Errorf("notified %q / %q in %s, Slack \"New message in th-secret-plans\" / \"Ada: hello\"", n.Title, n.Body, n.Channel)
		}
		noIDTitle(t, n, priv)
	})
	t.Run("a stub named by its id", func(t *testing.T) {
		a, ca, rec := privNoteApp(t)
		ca.S.PutConv(slack.Conversation{ID: priv, Name: priv, IsGroup: true, IsPrivate: true, IsMember: true})
		a.data.m.Convs[priv] = &convInfo{ID: priv, Name: priv, Kind: "private"}
		notifyIn(a, priv, "private", "1762520200.000200", "hello")
		n := rec.wait(t, a, 1)
		if n.Title != "New message in th-secret-plans" {
			t.Errorf("notified %q, Slack \"New message in th-secret-plans\" (the lookup's name, not the id)", n.Title)
		}
		noIDTitle(t, n, priv)
		if c, ok := ca.Conv(priv); !ok || c.Name != "th-secret-plans" {
			t.Errorf("core kept %+v after the lookup, want its name", c)
		}
	})
	// the other kinds keep Slack's titles: a public channel's "#name", a
	// DM's sender, a group DM's members
	t.Run("public, DM and group DM", func(t *testing.T) {
		a, ca, rec := privNoteApp(t)
		pub := fixtureConv(t, ca, fakeslack.ThreadPublicID)
		ca.S.PutConv(pub)
		a.data.m.Convs[pub.ID] = &convInfo{ID: pub.ID, Name: pub.Name, Kind: "channel"}
		notifyIn(a, pub.ID, "channel", "1762520200.000300", "hello")
		if n := rec.wait(t, a, 1); n.Title != "New message in #th-launch-notes" || n.Body != "Ada: hello" {
			t.Errorf("public: %q / %q, Slack \"New message in #th-launch-notes\" / \"Ada: hello\"", n.Title, n.Body)
		}
		notifyIn(a, fakeslack.ThreadDMID, "im", "1762520200.000400", "hello")
		if n := rec.wait(t, a, 2); n.Title != "New message from Ada" || n.Body != "hello" {
			t.Errorf("DM: %q / %q, Slack \"New message from Ada\" / \"hello\"", n.Title, n.Body)
		}
		a.data.m.Convs[fakeslack.ThreadGroupDMID] = &convInfo{ID: fakeslack.ThreadGroupDMID, Name: "alex, robin", Kind: "mpim"}
		notifyIn(a, fakeslack.ThreadGroupDMID, "mpim", "1762520200.000500", "hello")
		if n := rec.wait(t, a, 3); n.Title != "New message in alex, robin" || n.Body != "Ada: hello" {
			t.Errorf("group DM: %q / %q, Slack \"New message in alex, robin\" / \"Ada: hello\"", n.Title, n.Body)
		}
	})
}

// A followed thread's reply (the server's desktop_notification) in a
// private channel the sidebar's rows don't have was dropped as an unknown
// conversation; Slack's store has it, and so does core (or a lookup).
func testNotifyPrivateThreadReply(t *testing.T) {
	const priv, root = fakeslack.ThreadPrivateID, "1762520000.000100"
	push := func(a *App, ch, ts string) {
		// the reply's own message came first, as the server sends them: the
		// notifications' maxTs took it (store/notifications_maxts.go, reason 19)
		a.Core().S.NoteAdded(ts)
		raw, _ := json.Marshal(map[string]any{"type": "desktop_notification", "channel": ch, "ts": ts, "msg": ts, "thread_ts": root,
			"content": "Robin Example: a synthetic reply", "title": "Thread in th-secret-plans"})
		a.data.handle(a, core.Event{Type: "desktop_notification", Channel: ch, Raw: raw})
	}
	check := func(t *testing.T, n *desktopNote) {
		t.Helper()
		if n.Title != "New message in th-secret-plans" || n.Body != "Robin Example: a synthetic reply" || n.Channel != priv || n.ThreadTS != root {
			t.Errorf("notified %q / %q (%s, thread %s), Slack \"New message in th-secret-plans\" with the event's content", n.Title, n.Body, n.Channel, n.ThreadTS)
		}
		noIDTitle(t, n, priv)
	}
	t.Run("known to core, not in the sidebar rows", func(t *testing.T) {
		a, ca, rec := privNoteApp(t)
		ca.S.PutConv(fixtureConv(t, ca, priv))
		push(a, priv, "1762520300.000100")
		check(t, rec.wait(t, a, 1))
	})
	t.Run("not in the store", func(t *testing.T) {
		a, _, rec := privNoteApp(t)
		push(a, priv, "1762520300.000200")
		check(t, rec.wait(t, a, 1))
	})
	t.Run("a conversation nobody can look up", func(t *testing.T) {
		a, _, rec := privNoteApp(t)
		push(a, "C0NOPE00001", "1762520300.000300")
		if n := quiet(a, rec); n != 0 {
			t.Errorf("%d notifications for a conversation conversations.info doesn't know, want none (an unknown conversation)", n)
		}
	})
}

// A notification's text writes channel mentions as Slack's channelToText
// does: "#name" for a channel it can name (looked up first when the store
// can't yet: the text read "#C0THPRIVAT1"), "#private-channel" for one
// the viewer can't see or nobody knows; never the id.
func testNotifyChannelMentionText(t *testing.T) {
	a, ca, rec := privNoteApp(t)
	pub := fixtureConv(t, ca, fakeslack.ThreadPublicID)
	ca.S.PutConv(pub)
	a.data.m.Convs[pub.ID] = &convInfo{ID: pub.ID, Name: pub.Name, Kind: "channel"}
	notifyIn(a, pub.ID, "channel", "1762520400.000100", "see <#"+fakeslack.ThreadPrivateID+"> and <#C0NOPE00001>, or <#"+pub.ID+">")
	n := rec.wait(t, a, 1)
	if want := "Ada: see #th-secret-plans and #private-channel, or #th-launch-notes"; n.Body != want {
		t.Errorf("body %q, Slack %q", n.Body, want)
	}
	if strings.Contains(n.Body, fakeslack.ThreadPrivateID) || strings.Contains(n.Body, "C0NOPE00001") {
		t.Errorf("the body shows a channel id: %q", n.Body)
	}
}

// getDisplayNameForChannel's names for the title, with
// formatChannelName's fallback for a channel whose name isn't known.
func testNotifyChannelNameFallback(t *testing.T) {
	for _, c := range []struct {
		conv *convInfo
		want string
	}{
		{&convInfo{ID: "C0PRIV00001", Kind: "private", Name: "th-secret-plans"}, "th-secret-plans"},
		{&convInfo{ID: "C0PUB000001", Kind: "channel", Name: "th-launch-notes"}, "#th-launch-notes"},
		{&convInfo{ID: "C0PRIV00001", Kind: "private", Name: "C0PRIV00001"}, "unknown-channel"},
		{&convInfo{ID: "C0PUB000001", Kind: "channel"}, "#unknown-channel"},
		{&convInfo{ID: "G0LEGACY001", Kind: "private", Name: " "}, "unknown-channel"},
	} {
		if got := notifyChannelName(c.conv); got != c.want {
			t.Errorf("%+v: %q, Slack %q", c.conv, got, c.want)
		}
	}
}

// thread-reply-toast round 2 (Karim, 2026-11-22, Clack for Windows
// α.137/α.138: "istg i did not get this notif in windows"): a followed
// thread's reply in a conversation core holds for its lookup still toasts
// and reaches Activity, in order with the conversation's earlier messages;
// every notification decision writes its line (notify_decisions.go);
// a desktop_notification for a message the client never took is dropped
// as Slack drops it (19); and the plugins' showNotification gets what
// Slack's maybeShowNotification hands it. Synthetic people and text only.

// followEnv is a live client of fakeslack, its socket up and its desktop
// notifications recorded.
func followEnv(t *testing.T) (*perfEnv, *fakeslack.Server, *core.App, *timedNotes) {
	t.Helper()
	t.Setenv("CLACK_HOME", t.TempDir()) // no plugin state shared with other tests
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	c := e.a.data.core
	c.SetRealtime(true)
	e.until("the socket", 20*time.Second, func() bool { return c.RTM != nil && c.RTM.Connected() })
	rec := &timedNotes{}
	e.a.notify = rec
	return e, fs, c, rec
}

// noteWith waits up to d for the recorded notification whose body holds
// text, and returns it (nil if none came).
func noteWith(e *perfEnv, rec *timedNotes, text string, d time.Duration) *desktopNote {
	var got *desktopNote
	e.untilSoft(d, func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		for _, n := range rec.notes {
			if strings.Contains(n.Body, text) {
				got = n
				return true
			}
		}
		return false
	})
	return got
}

// A followed thread's reply in a conversation core doesn't know yet, whose
// conversations.info is slow: core holds the conversation's events until
// the lookup answers (pump_later.go), and the reply's desktop_notification
// waits behind them, as Slack's routeMessages dispatches the socket's
// events in order once the message before it has its channel. The group
// DM's first message toasts first, the reply second, and the reply's
// thread reaches Activity. Let through at once (α.137), the reply's toast
// went out ahead of the message before it.
func TestFollowedReplyBehindAHeldConversation(t *testing.T) {
	e, fs, c, rec := followEnv(t)
	e.a.focused = false // the viewer is in another app
	evs, stop := c.Subscribe()
	t.Cleanup(stop)
	var mu sync.Mutex
	var acts []core.ActivityItem
	go func() {
		for ev := range evs {
			if ev.Type == "activity" && ev.Activity != nil {
				mu.Lock()
				acts = append(acts, *ev.Activity)
				mu.Unlock()
			}
		}
	}()
	// a group DM made after the client started (another device's): core
	// doesn't know it, fakeslack's conversations.info does
	members := []string{fakeslack.SelfID, fs.UserIDs()[3], fs.UserIDs()[4]}
	const gdm = "G0HELDGDM01"
	fs.AddClosedMPDM(gdm, "mpdm-synth-held-1", members)
	if _, known := c.S.Conv(gdm); known {
		t.Fatal("core knows the group DM already: the case holds nothing")
	}
	root, _ := fs.PostQuiet(gdm, fakeslack.SelfID, "a synthetic question the viewer asked in the group DM")
	fs.SetFault("conversations.info", fakeslack.Fault{Delay: 800 * time.Millisecond})
	first := "a synthetic first line in the group DM"
	_, ev := fs.PostQuiet(gdm, members[1], first)
	fs.Push(ev)
	reply := "a synthetic answer in the viewer's thread there"
	fs.PushFollowedReplyLive(gdm, root, members[2], reply, false)

	n1, n2 := noteWith(e, rec, first, 20*time.Second), noteWith(e, rec, reply, 20*time.Second)
	if n1 == nil || n2 == nil {
		t.Fatalf("notifications: the first message's %v, the reply's %v; want both", n1 != nil, n2 != nil)
	}
	rec.mu.Lock()
	i1, i2 := -1, -1
	for i, n := range rec.notes {
		switch n {
		case n1:
			i1 = i
		case n2:
			i2 = i
		}
	}
	rec.mu.Unlock()
	if i2 < i1 {
		t.Errorf("the reply's notification (#%d) went out ahead of the group DM's first message's (#%d), which came first", i2, i1)
	}
	if !e.untilSoft(10*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, it := range acts {
			if it.Type == "thread_v2" && it.Channel == gdm && it.ThreadTS == root {
				return true
			}
		}
		return false
	}) {
		t.Error("no Activity item for the reply's thread")
	}
}

// notifyLine is a decision line as clack.log has it: an action, Slack's
// reason (a number, or a word for a check Slack logs by text) and the
// tags (logtag's "-" for an empty id), nothing else.
var notifyLine = regexp.MustCompile(`^notify: (show|skip [0-9]+|skip [a-z][a-z-]*) ([a-z]+:[0-9a-f]{6}|-)/(ts:[0-9a-f]{6}|-)$`)

// Every notification decision writes one line with Slack's reason: a
// followed thread's reply is a skip 6 on the message path (a reply that
// doesn't mention the viewer) and a show on the desktop_notification's;
// one whose thread is on screen in the focused window is a skip 16; a
// desktop_notification that isn't a reply is a skip 7. No line holds a
// name or text, only tags.
func TestNotifyDecisionLogLikeSlack(t *testing.T) {
	e, fs, c, rec := followEnv(t)
	logs := captureLog(t)
	// two channels the viewer is in: fakeslack numbers a thread's quiet
	// replies from its root's second, so two threads' first replies in one
	// channel can share a ts (Slack's never do), and the second read as
	// shown (21)
	ch, ch2 := fs.ChannelIDs()[2], fs.ChannelIDs()[3]
	for _, id := range []string{ch, ch2} {
		if _, known := c.S.Conv(id); !known {
			t.Fatalf("core doesn't know %s", id)
		}
	}
	replier := fs.UserIDs()[3]
	at := func(ts string) string { return logtag.ID(ch) + "/" + logtag.ID(ts) }
	wantLine := func(what, line string) {
		t.Helper()
		if !e.untilSoft(10*time.Second, func() bool {
			for _, l := range logs.matching("notify: ") {
				if l == line {
					return true
				}
			}
			return false
		}) {
			t.Errorf("%s: no %q in clack.log (its notify lines: %q)", what, line, logs.matching("notify: "))
		}
	}

	// a followed thread's reply, nothing on screen
	e.a.focused = false
	root, _ := fs.PostQuiet(ch, fakeslack.SelfID, "a synthetic question the viewer asked")
	ts := fs.PushFollowedReplyLive(ch, root, replier, "a synthetic answer, number 1", false)
	wantLine("the reply's message", "notify: skip 6 "+at(ts))
	wantLine("the reply's desktop_notification", "notify: show "+at(ts))
	if noteWith(e, rec, "number 1", 10*time.Second) == nil {
		t.Error("no notification for the reply")
	}

	// a desktop_notification that isn't a thread's reply
	solo := fmt.Sprintf("%d.000300", time.Now().Unix())
	fs.Push(map[string]any{"type": "desktop_notification", "channel": ch, "ts": solo, "msg": solo, "thread_ts": solo,
		"user": replier, "content": "a synthetic line", "title": "Fake Club", "subtitle": "#x"})
	wantLine("a desktop_notification that isn't a reply", "notify: skip 7 "+at(solo))

	// the thread on screen in the focused window
	root2, _ := fs.PostQuiet(ch2, fakeslack.SelfID, "another synthetic question")
	e.a.OpenThread(ch2, root2)
	e.until("the thread's pane", 15*time.Second, func() bool {
		return e.a.secondary.kind == secThread && e.a.secondary.open() && e.threadView(ch2, root2) != nil
	})
	e.a.focused = true
	ts2 := fs.PushFollowedReplyLive(ch2, root2, replier, "a synthetic answer, number 2", false)
	wantLine("the open thread's reply", "notify: skip 16 "+logtag.ID(ch2)+"/"+logtag.ID(ts2))

	for _, l := range logs.matching("notify: ") {
		if strings.HasPrefix(l, "notify: show ") || strings.HasPrefix(l, "notify: skip ") {
			if !notifyLine.MatchString(l) {
				t.Errorf("a decision line %q holds more than its reason and tags", l)
			}
		}
	}
}

// A desktop_notification for a reply newer than every message the client
// took is dropped as Slack drops it (notifications.maxTs: "Message is
// greater than latest in store, treating as duplicate", 19), with its
// line; once the reply's own message has come, its desktop_notification
// toasts. Clack had no such check: more permissive than Slack.
func TestFollowedReplyNotificationAheadOfItsMessage(t *testing.T) {
	e, fs, c, rec := followEnv(t)
	logs := captureLog(t)
	e.a.focused = false
	ch := fs.ChannelIDs()[2]
	replier := fs.UserIDs()[3]
	root, _ := fs.PostQuiet(ch, fakeslack.SelfID, "a synthetic question the viewer asked")
	ts := fmt.Sprintf("%d.000100", time.Now().Unix()+3600) // newer than anything the store took
	text := "a synthetic answer whose message hasn't come"
	fs.Push(fs.FollowedReplyNotification(ch, root, ts, replier, text))
	skip := "notify: skip 19 " + logtag.ID(ch) + "/" + logtag.ID(ts)
	e.untilSoft(3*time.Second, func() bool {
		for _, l := range logs.matching("notify: ") {
			if l == skip {
				return true
			}
		}
		return false
	})
	if n := noteWith(e, rec, text, 1500*time.Millisecond); n != nil {
		t.Errorf("a desktop_notification for a message the client never took notified (Slack drops it: 19)")
	}
	if !contains(logs.matching("notify: "), skip) {
		t.Errorf("no %q in clack.log (its notify lines: %q)", skip, logs.matching("notify: "))
	}
	// the reply's own message (core takes it into maxTs as it comes, before
	// it announces it), then its desktop_notification
	evs, stop := c.Subscribe()
	t.Cleanup(stop)
	fs.Push(map[string]any{"type": "message", "channel": ch, "user": replier, "text": text, "ts": ts, "event_ts": ts,
		"thread_ts": root, "parent_user_id": fakeslack.SelfID})
	announced := time.After(10 * time.Second)
	for heard := false; !heard; {
		select {
		case ev := <-evs:
			heard = ev.Type == "message" && ev.Channel == ch && ev.TS == ts
		case <-announced:
			t.Fatal("core never announced the reply's message")
		}
	}
	fs.Push(fs.FollowedReplyNotification(ch, root, ts, replier, text))
	if noteWith(e, rec, text, 10*time.Second) == nil {
		t.Error("no notification for the reply once its message had come")
	}
}

// The plugins' showNotification gets what Slack's maybeShowNotification
// hands it for a followed thread's reply: {message: the
// desktop_notification event, modelObject: its conversation, options:
// {skip_formatting, launch_uri, image_uri, avatar_image}}. A patch that
// hides a blocked sender by message.user (Slick's BetterBlock) hides the
// reply; the body is the content the patch passes on. Clack passed the
// body text as message: no plugin could see who sent it.
func TestFollowedReplyNotificationArgsLikeSlack(t *testing.T) {
	e, fs, _, rec := followEnv(t)
	e.until("Taut", 60*time.Second, func() bool { return e.a.Taut() != nil })
	tt := e.a.Taut()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	blocked := fs.UserIDs()[4]
	pluginID := fmt.Sprintf("NotifyArgsProbe%d", time.Now().UnixNano())
	id, err := tt.Import(ctx, []byte(`(() => {
const TautPlugin = globalThis.TautPlugin
class NotifyArgsProbe extends TautPlugin {
  static id = '`+pluginID+`'
  static pluginName = 'Notify args probe'
  static description = 'Records showNotification arguments and hides a blocked sender, as BetterBlock does'
  static category = 'notifications'
  static authors = ['test']
  static defaultConfig = { enabled: false }
  start() {
    globalThis.__notifyArgs = []
    globalThis.__notifyArgsSeen = () => globalThis.__notifyArgs
    this.off = this.api.redux.patchThunk('showNotification', (original) => (args) => {
      globalThis.__notifyArgs.push(JSON.parse(JSON.stringify(args ?? null)))
      if (args?.message?.user === '`+blocked+`') return () => Promise.resolve()
      return original(args)
    })
  }
  stop() { this.off?.() }
}
return NotifyArgsProbe
})()`), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.SetEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	e.until("the showNotification patch", 10*time.Second, func() bool { return tt.ThunkPatched("showNotification") })
	rt, err := tt.JS()
	if err != nil || rt == nil {
		t.Fatalf("no JS runtime: %v", err)
	}
	e.a.focused = false
	ch := fs.ChannelIDs()[2]
	root, _ := fs.PostQuiet(ch, fakeslack.SelfID, "a synthetic question the viewer asked")
	hidden := "a synthetic answer from someone the viewer blocked"
	fs.PushFollowedReplyLive(ch, root, blocked, hidden, false)
	shown := "a synthetic answer from someone else"
	okTS := fs.PushFollowedReplyLive(ch, root, fs.UserIDs()[3], shown, false)

	if noteWith(e, rec, shown, 15*time.Second) == nil {
		t.Fatal("no notification for the reply nobody hides")
	}
	if n := noteWith(e, rec, hidden, 500*time.Millisecond); n != nil {
		t.Error("the blocked sender's reply notified: the patch saw no message.user to hide it by")
	}
	raw, err := rt.Call(ctx, "__notifyArgsSeen")
	if err != nil {
		t.Fatal(err)
	}
	var seen []struct {
		Message     json.RawMessage `json:"message"`
		ModelObject struct {
			ID string `json:"id"`
		} `json:"modelObject"`
		Options map[string]any `json:"options"`
	}
	_ = json.Unmarshal(raw, &seen)
	found := false
	for _, s := range seen {
		var full map[string]any
		if json.Unmarshal(s.Message, &full) != nil {
			continue // not an object: the body text Clack passed
		}
		if full["msg"] != okTS && full["ts"] != okTS {
			continue
		}
		found = true
		if full["type"] != "desktop_notification" || !strings.Contains(fmt.Sprint(full["content"]), shown) {
			t.Errorf("showNotification's message %s, want the desktop_notification event with its content", s.Message)
		}
		if s.ModelObject.ID != ch {
			t.Errorf("showNotification's modelObject is %q, want the conversation %s", s.ModelObject.ID, ch)
		}
		if s.Options["skip_formatting"] != true || s.Options["launch_uri"] == nil || s.Options["avatar_image"] == nil {
			t.Errorf("showNotification's options %v, want skip_formatting with the event's launch_uri, avatar_image (and image_uri when it has one)", s.Options)
		}
	}
	if !found {
		t.Errorf("no showNotification call carried the reply's desktop_notification as its message (%d calls: %s)", len(seen), raw)
	}
}

// thread-reply-toast round 3 (2026-11-22): the notification checks as
// Slack's client has them (client-boot Fpyc, build 548618a2169f2a90), the
// toast Slick's filters see, the Threads link, and the reply bar's
// Unread mark in the frame the reply first draws (Karim: "i swear i saw
// your new reply before the Unread thing popped up"). Synthetic people and
// text only.

// A desktop_notification without a ts of its own (only msg) is a reply to
// its thread_ts in Slack's gA (isReply of {ts: undefined, thread_ts}),
// and neither too new (19: "a > r" of undefined) nor read (20): it
// shows. Clack put msg in ts's place and dropped it as 19 when msg was
// newer than every message the client took.
func TestDesktopNotificationWithoutTSLikeSlack(t *testing.T) {
	e, fs, _, rec := followEnv(t)
	logs := captureLog(t)
	e.a.focused = false
	ch := fs.ChannelIDs()[2]
	root, _ := fs.PostQuiet(ch, fakeslack.SelfID, "a synthetic question the viewer asked")
	msg := fmt.Sprintf("%d.000100", time.Now().Unix()+3600) // newer than anything the store took
	ev := fs.FollowedReplyNotification(ch, root, msg, fs.UserIDs()[3], "a synthetic answer with no ts of its own")
	delete(ev, "ts")
	fs.Push(ev)
	if noteWith(e, rec, "no ts of its own", 10*time.Second) == nil {
		t.Errorf("a desktop_notification without its own ts didn't notify (its notify lines: %q)", logs.matching("notify: "))
	}
}

// shouldSuppressNotificationInActiveChannel: a message mentioning the
// viewer in the conversation open in the focused window, showing its
// messages, stays quiet (16), and so do the conversation's thread replies
// that notify the viewer (a mention, an @here): Slack's messageReceived
// hands maybeShowNotification the socket's own message, which carries no
// _hidden_reply (only the store's copies do). With the reply's thread open
// in the side pane its desktop_notification is on screen too (16). One
// whose text holds an at-command, a streamed reply as its stream settles
// (the store's copy), and one while the conversation shows another tab,
// notify.
func TestOnScreenNotificationsLikeSlack(t *testing.T) {
	t.Setenv("CLACK_HOME", t.TempDir())
	sz := fakeslack.Small
	sz.Files = true // #files-gallery and its gallery tabs (tabs_edit_test)
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	ch := fakeslack.FilesChannelID
	// tabs_edit_test's conversation: its gallery's tabs past Messages
	fs.Permissions = map[string][]string{ch: {core.PermManageChannelTabs}}
	fs.SetGalleryTabList(
		fakeslack.GalleryTab(fakeslack.FilesTabID, "files", "", "", ""),
		fakeslack.GalleryTab(tbCanvasTab, "canvas", "", fakeslack.CanvasChannel, ""),
		fakeslack.GalleryTab(tbListTab, "list", "", fakeslack.ListTodos, ""),
	)
	e := startEnv(t, fs, t.TempDir())
	e.size = image.Pt(1400, 800)
	e.waitReady()
	c := e.a.data.core
	c.SetRealtime(true)
	e.until("the socket", 20*time.Second, func() bool { return c.RTM != nil && c.RTM.Connected() })
	rec := &timedNotes{}
	e.a.notify = rec
	logs := captureLog(t)
	e.openChannel(ch)
	e.until("the conversation's view", 15*time.Second, func() bool { return e.channelView(ch) != nil })
	if !e.untilSoft(20*time.Second, func() bool { return e.a.data.tabsDone[ch] && len(e.a.channelTabs(ch)) > 1 }) {
		var keys []string
		for _, tb := range e.a.channelTabs(ch) {
			keys = append(keys, tb.key+":"+tb.typ)
		}
		t.Fatalf("setup: the conversation's tabs never came (tabsDone %v, tabs %q, route %q)", e.a.data.tabsDone[ch], keys, e.a.router.Current())
	}
	e.a.focused = true
	sender := fs.UserIDs()[3]
	lines := func(ts string) []string {
		var out []string
		for _, l := range logs.matching("notify: ") {
			if strings.HasSuffix(l, " "+logtag.ID(ch)+"/"+logtag.ID(ts)) {
				out = append(out, l)
			}
		}
		return out
	}
	line := func(ts string) string {
		if ls := lines(ts); len(ls) > 0 {
			return ls[0]
		}
		return ""
	}
	post := func(text string, extra map[string]any) string {
		ts, ev := fs.PostQuiet(ch, sender, text)
		for k, v := range extra {
			ev[k] = v
		}
		fs.Push(ev)
		e.until("its decision line", 10*time.Second, func() bool { return line(ts) != "" })
		return ts
	}
	// mentions: the conversation notifies on mentions only (1 before 16)
	me := "<@" + fakeslack.SelfID + "> "
	quiet := post(me+"a synthetic plain line", nil)
	if l := line(quiet); !strings.HasPrefix(l, "notify: skip 16 ") {
		t.Errorf("a plain message in the open conversation: %q, want skip 16", l)
	}
	if l := line(post("<!channel> a synthetic announcement", nil)); !strings.HasPrefix(l, "notify: show ") {
		t.Errorf("a message with an at-command in the open conversation: %q, want it shown (containsAtCommand)", l)
	}
	root, _ := fs.PostQuiet(ch, sender, "a synthetic thread root")
	rootSec, _ := strconv.ParseInt(strings.Split(root, ".")[0], 10, 64)
	reply := fmt.Sprintf("%d.000900", rootSec+2) // after the root and anything posted in its second
	fs.Push(map[string]any{"type": "message", "channel": ch, "user": sender, "ts": reply, "event_ts": reply, "thread_ts": root,
		"text": "<@" + fakeslack.SelfID + "> a synthetic question for you in the thread"})
	e.until("the reply's decision line", 10*time.Second, func() bool { return line(reply) != "" })
	if l := line(reply); !strings.HasPrefix(l, "notify: skip 16 ") {
		t.Errorf("a thread reply mentioning the viewer, its conversation open: %q, want skip 16 (the socket's message has no _hidden_reply)", l)
	}
	here := fmt.Sprintf("%d.000800", rootSec+2) // a thread the viewer doesn't follow: no desktop_notification comes
	fs.Push(map[string]any{"type": "message", "channel": ch, "user": sender, "ts": here, "event_ts": here, "thread_ts": root,
		"text": "<!here> a synthetic heads-up in the thread"})
	e.until("the @here reply's decision line", 10*time.Second, func() bool { return line(here) != "" })
	if l := line(here); !strings.HasPrefix(l, "notify: skip 16 ") {
		t.Errorf("an @here reply in a thread the viewer doesn't follow, its conversation open: %q, want skip 16", l)
	}
	// the viewer's own thread open in the side pane, the conversation on
	// its Messages tab: the reply's message and its desktop_notification
	// are both on screen
	mine, _ := fs.PostQuiet(ch, fakeslack.SelfID, "a synthetic question the viewer asked")
	e.a.OpenThread(ch, mine)
	e.until("the thread's pane", 15*time.Second, func() bool {
		return e.a.secondary.kind == secThread && e.a.secondary.open() && e.threadView(ch, mine) != nil
	})
	e.a.focused = true
	paneTS := fs.PushFollowedReplyLive(ch, mine, sender, me+"can you check", false)
	e.until("the side pane reply's two decision lines", 10*time.Second, func() bool { return len(lines(paneTS)) >= 2 })
	for _, l := range lines(paneTS) {
		if !strings.HasPrefix(l, "notify: skip 16 ") {
			t.Errorf("a reply mentioning the viewer in the thread open in the side pane: %q, want skip 16 for its message and its desktop_notification", l)
		}
	}
	if n := noteWith(e, rec, "can you check", 300*time.Millisecond); n != nil {
		t.Error("the reply in the thread open in the side pane notified")
	}
	// a streamed thread reply mentioning the viewer: held while it streams
	// (33), it notifies as its stream settles, its conversation on screen
	// or not, since Slack's messageChanged hands maybeShowNotification the
	// store's copy (getMessage), whose _hidden_reply keeps a reply the
	// conversation's view doesn't show off the screen
	c.SetExperimentGroup("defer_notification_3p_streaming", "on")
	streamTS := fmt.Sprintf("%d.000700", rootSec+2)
	streamed := func(state, text string) map[string]any {
		return map[string]any{"type": "message", "channel": ch, "user": sender, "ts": streamTS, "thread_ts": root, "text": text, "streaming_state": state}
	}
	fs.Push(streamed("in_progress", me+"a synthetic answer, streaming"))
	e.until("the streamed reply's decision line", 10*time.Second, func() bool { return line(streamTS) != "" })
	fs.Push(map[string]any{"type": "message", "subtype": "message_changed", "channel": ch, "hidden": true, "ts": streamTS,
		"message": streamed("completed", me+"a synthetic answer, settled")})
	e.until("the settled reply's decision line", 10*time.Second, func() bool { return len(lines(streamTS)) >= 2 })
	if ls := lines(streamTS); !strings.HasPrefix(ls[0], "notify: skip 33 ") || !strings.HasPrefix(ls[1], "notify: show ") {
		t.Errorf("a streamed thread reply mentioning the viewer, its conversation open: %q, want skip 33 while it streams and shown as it settles (the store's copy has _hidden_reply)", ls)
	}
	if e.a.chTab == nil {
		e.a.chTab = map[string]int{}
	}
	e.a.chTab[ch] = 1 // the Files tab, not its messages
	e.frame()
	other := post(me+"a synthetic line while another tab shows", nil)
	if l := line(other); !strings.HasPrefix(l, "notify: show ") {
		t.Errorf("a message while the conversation shows its Files tab: %q, want it shown (the Messages tab isn't on screen)", l)
	}
	if n := noteWith(e, rec, "a synthetic plain line", 300*time.Millisecond); n != nil {
		t.Error("the plain message in the open conversation notified")
	}
}

// AllThreadsRowElement: the Threads link is bold while the threads have
// unread replies (has_unreads, or a channel's unread_count_by_channel)
// and its badge is channel_badges' thread_mentions. Clack drew it plain,
// with no badge.
func TestThreadsLinkLikeSlack(t *testing.T) {
	e, fs, c, _ := followEnv(t)
	ch := fs.ChannelIDs()[2]
	// a row's badge draws just before its label (sidebarRowBody): the
	// Threads link's is the "37" right before "Threads", not the rail's
	drawn := func() (threads, huddles font.Weight, badge bool) {
		var mu sync.Mutex
		prev := ""
		theme.DrawHookOpts = func(s string, o theme.LabelOpts) {
			mu.Lock()
			defer mu.Unlock()
			switch s {
			case "Threads":
				threads = o.Font.Weight
				badge = badge || prev == "37"
			case "Huddles":
				huddles = o.Font.Weight
			}
			prev = s
		}
		e.frame()
		theme.DrawHookOpts = nil
		return
	}
	state := func(unread bool, mentions int) {
		by := map[string]int{}
		if unread {
			by[ch] = 1
		}
		fs.Push(map[string]any{"type": "update_thread_state", "has_unreads": unread, "mention_count": mentions,
			"unread_count_by_channel": by, "mention_count_by_channel": map[string]int{}, "org_wide": c.IsEnterprise(),
			"channel_badges": map[string]int{"thread_mentions": mentions}})
		e.until("the threads' state", 10*time.Second, func() bool { return c.ThreadsState().Unread == unread })
		e.settle(100 * time.Millisecond)
	}
	state(false, 0)
	if th, hu, _ := drawn(); th != hu {
		t.Fatalf("with nothing unread the Threads link draws at %v, Huddles at %v", th, hu)
	}
	state(true, 37)
	th, hu, badge := drawn()
	if th <= hu {
		t.Errorf("with unread threads the Threads link draws at %v, no bolder than Huddles' %v (hasUnreads)", th, hu)
	}
	if !badge {
		t.Error("with 37 thread mentions the Threads link has no badge (channel_badges' thread_mentions)")
	}
}

// slickProbe is a Slick plugin in build:plugin's and build.mjs's shapes:
// a renderer that does nothing and a main half with body.
func slickProbe(id, caps, body string) (renderer, main string) {
	renderer = fmt.Sprintf(`// slick-plugin {"id":%q,"name":%q,"description":"probe"}
(globalThis.__slickPlugins ??= []).push((require) => {
var import_slick = require("$slick");
class Probe extends import_slick.SlickPlugin {
  static id = %q;
  static pluginName = %q;
  static settings = {};
  static requiredAPIs = [];
  async start() {}
}
return Probe;
});
`, id, id, id, id)
	main = fmt.Sprintf(`// slick-main {"id":%q}
(globalThis.__slickMainPlugins ??= []).push((require) => {
const plugin = { id: %q, capabilities: %s, %s };
return plugin;
});
`, id, id, caps, body)
	return renderer, main
}

// Slick's notification filters see the toast about to show, as Slick's
// Notification.prototype.show patch does: a followed thread's reply's
// title and body, and one they don't permit doesn't show. Over
// showNotification's arguments they saw an empty title and body for it
// (Slack's {message: the event, …} has neither), and couldn't keep it.
func TestSlickFiltersSeeTheToast(t *testing.T) {
	e, fs, _, rec := followEnv(t)
	logs := captureLog(t)
	e.until("Taut and Slick", 60*time.Second, func() bool { return e.a.Taut() != nil && e.a.Slick() != nil })
	sl := e.a.Slick()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	id := fmt.Sprintf("ToastProbe%d", time.Now().UnixNano())
	renderer, main := slickProbe(id, `["notifications"]`, `
  async ready(ctx) {
    globalThis.__toastSeen = [];
    globalThis.__toastSeenFn = () => globalThis.__toastSeen;
    return ctx.notifications.filter((o) => {
      globalThis.__toastSeen.push({ title: String(o.title ?? ""), body: String(o.body ?? "") });
      return !String(o.body ?? "").includes("keep this one quiet");
    });
  }`)
	for _, code := range []string{renderer, main} {
		if _, err := sl.Import(ctx, []byte(code)); err != nil {
			t.Fatal(err)
		}
	}
	if err := sl.SetEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	rt, err := e.a.Taut().JS()
	if err != nil {
		t.Fatal(err)
	}
	e.until("the filter registered", 20*time.Second, func() bool {
		_, err := rt.Call(ctx, "__toastSeenFn") // ready() defines it as it adds its filter
		return err == nil
	})
	e.a.focused = false
	ch := fs.ChannelIDs()[2]
	replier := fs.UserIDs()[3]
	root, _ := fs.PostQuiet(ch, fakeslack.SelfID, "a synthetic question the viewer asked")
	fs.PushFollowedReplyLive(ch, root, replier, "a synthetic answer the filter sees", false)
	shown := noteWith(e, rec, "the filter sees", 15*time.Second)
	if shown == nil {
		t.Fatalf("no toast for the reply the filter permits (its notify lines: %q)", logs.matching("notify: "))
	}
	quietTS := fs.PushFollowedReplyLive(ch, root, replier, "please keep this one quiet", false)
	if n := noteWith(e, rec, "keep this one quiet", 3*time.Second); n != nil {
		t.Error("the reply the filter doesn't permit showed")
	}
	raw, err := rt.Call(ctx, "__toastSeenFn")
	if err != nil {
		t.Fatal(err)
	}
	var seen []struct{ Title, Body string }
	_ = json.Unmarshal(raw, &seen)
	found := false
	for _, s := range seen {
		if strings.Contains(s.Body, "the filter sees") {
			found = true
			if s.Title != shown.Title || s.Body != shown.Body {
				t.Errorf("the filter saw %q / %q, want the toast's %q / %q", s.Title, s.Body, shown.Title, shown.Body)
			}
		}
	}
	if !found {
		t.Errorf("the filter never saw the reply's toast (it saw %s)", raw)
	}
	kept := "notify: a Slick filter kept " + logtag.ID(ch) + "/" + logtag.ID(quietTS) + " from showing"
	if !contains(logs.matching("notify: "), kept) {
		t.Errorf("no %q in clack.log", kept)
	}
}

// The reply bar's Unread mark is there in the frame that first draws the
// reply: once the channel's thread activity is loaded, the reply's
// thread_v2 item, which the server sends right behind the reply's message
// events, goes into the list as core takes it (Slack's PY/r
// upsertChannelActivityItems), with no fetch. Clack fetched the
// channel's activity again on each change of its unread thread count, so
// the reply drew first and its mark came a round trip later.
func TestReplyUnreadMarkInTheReplysFrame(t *testing.T) {
	t.Setenv("CLACK_HOME", t.TempDir())
	sz := fakeslack.Small
	sz.Views = true // activity.feed answers from the feed, the live entries with it (fetchActivitiesForChannel)
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	c := e.a.data.core
	c.SetRealtime(true)
	e.until("the socket", 20*time.Second, func() bool { return c.RTM != nil && c.RTM.Connected() })
	rec := &timedNotes{}
	e.a.notify = rec
	c.SetExperimentGroup("unread_thread_indication_in_replybar", "on")
	e.a.focused = false
	ch := fs.ChannelIDs()[2]
	replier := fs.UserIDs()[3]
	root1, _ := fs.PostQuiet(ch, fakeslack.SelfID, "a synthetic question, the first")
	// the second root a second later: fakeslack numbers a thread's quiet
	// replies from its root's second, so two threads' first replies in one
	// second would share a ts
	sec, _ := strconv.ParseInt(strings.Split(root1, ".")[0], 10, 64)
	for time.Now().Unix() <= sec {
		time.Sleep(20 * time.Millisecond)
	}
	root2, _ := fs.PostQuiet(ch, fakeslack.SelfID, "a synthetic question, the second")
	e.openChannel(ch)
	e.until("both roots", 20*time.Second, func() bool {
		cv := e.channelView(ch)
		if cv == nil {
			return false
		}
		_, _, ok1 := cv.ReplyBarState(root1)
		_, _, ok2 := cv.ReplyBarState(root2)
		return ok1 && ok2
	})
	cv := e.channelView(ch)
	// the threads' state with nothing unread first: the first reply's moves
	// the channel's unread thread count from 0
	fs.Push(map[string]any{"type": "update_thread_state", "has_unreads": false, "mention_count": 0,
		"unread_count_by_channel": map[string]int{}, "mention_count_by_channel": map[string]int{}, "org_wide": c.IsEnterprise()})
	e.until("no unread threads", 10*time.Second, func() bool { return c.ThreadsUnreadIn(ch) == 0 && !c.ThreadsState().Unread })
	e.settle(100 * time.Millisecond)
	feeds := fs.CallCount("activity.feed")
	fs.PushFollowedReplyLive(ch, root1, replier, "a synthetic answer to the first", false)
	if !e.untilSoft(20*time.Second, func() bool { _, u, _ := cv.ReplyBarState(root1); return u }) {
		n, u, ok := cv.ReplyBarState(root1)
		t.Fatalf("setup: the first reply's Unread mark never came (its reply bar: %d avatars, unread %v, laid out %v; ThreadsUnreadIn %d; experiment %q; activity.feed calls %d, %d before the reply; the view is the one drawn: %v)",
			n, u, ok, c.ThreadsUnreadIn(ch), c.Experiment("unread_thread_indication_in_replybar"), fs.CallCount("activity.feed"), feeds, e.channelView(ch) == cv)
	}

	evs, stop := c.Subscribe()
	defer stop()
	fs.PushFollowedReplyLive(ch, root2, replier, "a synthetic answer to the second", false)
	took := time.After(20 * time.Second)
	for got := false; !got; {
		select {
		case ev := <-evs:
			got = ev.Type == "activity" && ev.Activity != nil && ev.Activity.Type == "thread_v2" && ev.Activity.ThreadTS == root2
		case <-took:
			t.Fatal("core never announced the second reply's thread_v2 item")
		}
	}
	for i := 1; ; i++ {
		e.frame()
		if n, unread, _ := cv.ReplyBarState(root2); n > 0 {
			if !unread {
				t.Errorf("the second reply drew (frame %d after its events) without its Unread mark", i)
			}
			break
		}
		if i > 400 {
			t.Fatal("the second reply never drew")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if noteWith(e, rec, "answer to the second", 10*time.Second) == nil {
		t.Error("no toast for the second reply")
	}
}

// The message notification rules as Slack's client decides them
// (client-boot Fpyc shouldShowNotificationForChannelMessage and
// shouldShowNotificationForDirectMessage, build a09b625d90aa; the table in
// docs/NOTIFY-RULES.md), each case one where Clack decided otherwise.
// Synthetic people and text only.

// notifyRulesEnv is a live client of a fakeslack with the DM badges'
// fixtures (the Slackbot DM), its window in the background, every
// conversation at Mentions with the keyword "synthkeyword", and three
// channels with overrides: muted, ignoring @channel (suppress_at_channel)
// and at Everything. decide pushes a message event and returns its
// decision line.
func notifyRulesEnv(t *testing.T) (e *perfEnv, fs *fakeslack.Server, muted, quiet, loud string, decide func(ev map[string]any) string) {
	t.Helper()
	t.Setenv("CLACK_HOME", t.TempDir())
	sz := fakeslack.Small
	sz.DMBadges = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	chs := fs.ChannelIDs()
	muted, quiet, loud = chs[3], chs[4], chs[5]
	prefs, _ := json.Marshal(map[string]any{
		"global": map[string]any{"global_desktop": "mentions_dms", "global_mpdm_desktop": "mentions_dms", "global_keywords": "synthkeyword"},
		"channels": map[string]any{
			muted: map[string]any{"muted": true},
			quiet: map[string]any{"suppress_at_channel": true},
			loud:  map[string]any{"desktop": "everything"},
		},
	})
	fs.SetPrefs(map[string]any{"all_notifications_prefs": string(prefs)})
	e = startEnv(t, fs, t.TempDir())
	e.waitReady()
	c := e.a.data.core
	c.SetRealtime(true)
	e.until("the socket", 20*time.Second, func() bool { return c.RTM != nil && c.RTM.Connected() })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := c.RefreshPrefs(ctx); err != nil {
		t.Fatal(err)
	}
	if p := c.Prefs(); !p.ChannelNotify[muted].Muted || !p.ChannelNotify[quiet].SuppressAtChannel || len(c.S.HighlightWords()) == 0 {
		t.Fatalf("setup: the prefs didn't take (muted %v, suppress_at_channel %v, keywords %q)",
			p.ChannelNotify[muted].Muted, p.ChannelNotify[quiet].SuppressAtChannel, c.S.HighlightWords())
	}
	c.EnsureUsers(ctx, []string{fakeslack.AppPersonID})
	if u, ok := c.S.RawUser(fakeslack.AppPersonID); !ok || !u.IsAppUser {
		t.Fatal("setup: the app user isn't held")
	}
	e.a.notify = &timedNotes{}
	e.a.focused = false
	logs := captureLog(t)
	decide = func(ev map[string]any) string {
		t.Helper()
		ch, ts := ev["channel"].(string), ev["ts"].(string)
		fs.Push(ev)
		at := " " + logtag.ID(ch) + "/" + logtag.ID(ts)
		var line string
		if !e.untilSoft(10*time.Second, func() bool {
			for _, l := range logs.matching("notify: ") {
				if strings.HasSuffix(l, at) {
					line = l
					return true
				}
			}
			return false
		}) {
			return "(no decision line)"
		}
		return line
	}
	return e, fs, muted, quiet, loud, decide
}

// message is a message event of ch from user, with extra fields, at a ts
// of its own (in ch's history).
func ruleMessage(fs *fakeslack.Server, ch, user, text string, extra map[string]any) map[string]any {
	_, ev := fs.PostQuiet(ch, user, text)
	for k, v := range extra {
		ev[k] = v
	}
	return ev
}

func wantDecision(t *testing.T, what, line, want string) {
	t.Helper()
	if !strings.HasPrefix(line, "notify: "+want+" ") {
		t.Errorf("%s: %q, Slack's %q", what, line, "notify: "+want)
	}
}

// shouldShowNotificationForChannelMessage's mentions
// (checkMessageAndUpdateMentions): a user group the viewer is in, a
// mention in an attachment, and @here only while they're active count; a
// channel that ignores @channel ignores the user groups too; a bot's or an
// app's keyword doesn't count (shouldIgnoreHighlightWords) but a
// workflow's does; a muted channel still notifies for the viewer's own
// mention and keywords (12 only without them).
func TestChannelNotifyMentionsLikeSlack(t *testing.T) {
	e, fs, muted, quiet, _, decide := notifyRulesEnv(t)
	c := e.a.data.core
	ch := fs.ChannelIDs()[2]
	sender := fs.UserIDs()[7]
	me := "<@" + fakeslack.SelfID + "> "
	fs.Push(map[string]any{"type": "subteam_self_added", "subteam_id": fakeslack.WorkspaceGroupID})
	e.until("the viewer's group", 10*time.Second, func() bool { return c.S.InUsergroup(fakeslack.WorkspaceGroupID) })
	group := "<!subteam^" + fakeslack.WorkspaceGroupID + "> "

	wantDecision(t, "a mention of the viewer's user group", decide(ruleMessage(fs, ch, sender, group+"a synthetic heads-up for the crew", nil)), "show")
	wantDecision(t, "a mention of the viewer in an attachment", decide(ruleMessage(fs, ch, sender, "",
		map[string]any{"attachments": []any{map[string]any{"fallback": "a synthetic request", "text": me + "a synthetic review request"}}})), "show")

	setPresence := func(p string) {
		fs.Push(map[string]any{"type": "presence_change", "user": fakeslack.SelfID, "presence": p})
		e.until("the viewer "+p, 10*time.Second, func() bool {
			c.S.RLock()
			defer c.S.RUnlock()
			return c.S.Presence[fakeslack.SelfID] == p
		})
	}
	setPresence("away")
	wantDecision(t, "@here while the viewer is away", decide(ruleMessage(fs, ch, sender, "<!here> a synthetic ping", nil)), "skip 1")
	setPresence("active")
	wantDecision(t, "@here while the viewer is active", decide(ruleMessage(fs, ch, sender, "<!here> another synthetic ping", nil)), "show")

	wantDecision(t, "@channel where the channel ignores it", decide(ruleMessage(fs, quiet, sender, "<!channel> a synthetic announcement", nil)), "skip 1")
	wantDecision(t, "a user group's mention where the channel ignores @channel", decide(ruleMessage(fs, quiet, sender, group+"a synthetic crew note", nil)), "skip 1")

	bot := func(workflow bool) map[string]any {
		return ruleMessage(fs, ch, "", "a synthkeyword digest", map[string]any{"subtype": "bot_message", "bot_id": "B0FAKEBOT9", "username": "synthbot",
			"bot_profile": map[string]any{"id": "B0FAKEBOT9", "name": "synthbot", "app_id": "A0FAKEBOT9", "team_id": fakeslack.TeamID, "is_workflow_bot": workflow}})
	}
	wantDecision(t, "a keyword in a bot's message", decide(bot(false)), "skip 9")
	wantDecision(t, "a keyword in a workflow's message", decide(bot(true)), "show")
	wantDecision(t, "a keyword in an app's message", decide(ruleMessage(fs, ch, fakeslack.AppPersonID, "a synthkeyword from the app",
		map[string]any{"bot_id": "B0FAKEAPP9"})), "skip 10")

	wantDecision(t, "the viewer's mention in a muted channel", decide(ruleMessage(fs, muted, sender, me+"a synthetic question", nil)), "show")
	wantDecision(t, "a keyword in a muted channel", decide(ruleMessage(fs, muted, sender, "a synthkeyword note", nil)), "show")
	wantDecision(t, "@channel in a muted channel", decide(ruleMessage(fs, muted, sender, "<!channel> a synthetic announcement", nil)), "skip 12")
}

// shouldShowNotificationForChannelMessage's other rules at Everything: a
// reply sent to the channel too is a reply (isReply: 6 without a
// mention), a join never notifies (8), a topic change does, a canvas's
// mention needs the viewer's (1), and an ephemeral one outside a file
// channel goes through the rules like any other. A Slackbot DM's
// forwarded email doesn't notify (22), and neither does a DM's reply sent
// to the conversation too (6).
func TestNotifyRulesLikeSlack(t *testing.T) {
	_, fs, _, _, loud, decide := notifyRulesEnv(t)
	sender := fs.UserIDs()[7]
	root, _ := fs.PostQuiet(loud, sender, "a synthetic thread root")
	wantDecision(t, "a reply sent to the channel too, at Everything", decide(ruleMessage(fs, loud, sender, "a synthetic broadcast",
		map[string]any{"subtype": "thread_broadcast", "thread_ts": root})), "skip 6")
	wantDecision(t, "a join at Everything", decide(ruleMessage(fs, loud, sender, "<@"+sender+"> has joined the channel",
		map[string]any{"subtype": "channel_join"})), "skip 8")
	wantDecision(t, "a topic change at Everything", decide(ruleMessage(fs, loud, sender, "<@"+sender+"> set the channel topic: synthetic plans",
		map[string]any{"subtype": "channel_topic", "topic": "synthetic plans"})), "show")
	wantDecision(t, "a canvas's mention of someone else at Everything", decide(ruleMessage(fs, loud, sender, "mentioned someone in a synthetic canvas",
		map[string]any{"subtype": "document_mention"})), "skip 1")
	wantDecision(t, "an ephemeral message at Everything", decide(ruleMessage(fs, loud, sender, "a synthetic note only you can see",
		map[string]any{"is_ephemeral": true})), "show")

	dm := fakeslack.DMBadgeSlackbotID
	wantDecision(t, "an email forwarded to Slackbot", decide(ruleMessage(fs, dm, fakeslack.SlackbotID, "", map[string]any{"upload": true,
		"files": []any{map[string]any{"id": "F0FAKEMAIL1", "name": "synthetic.eml", "title": "A synthetic email", "mode": "email", "filetype": "email"}}})), "skip 22")
	partnerDM := "D0FAKE00000"
	partner := fs.UserIDs()[1]
	dmRoot, _ := fs.PostQuiet(partnerDM, partner, "a synthetic question in a DM")
	wantDecision(t, "a DM's reply sent to the conversation too", decide(ruleMessage(fs, partnerDM, partner, "a synthetic broadcast in a DM",
		map[string]any{"subtype": "thread_broadcast", "thread_ts": dmRoot})), "skip 6")
}

// notify-relatives part 6: a Later reminder coming due (saved_due), as
// Slack's client shows it (notify_saved.go; docs/NOTIFY-RULES.md §1, §6).
// Synthetic people and text only.

// A message's Later reminder notifies as it comes due: "Reminder due",
// the message as a message's notification writes it, the item's key as
// its msg, silent and with no reply box, under Do Not Disturb too
// (shouldShowNotificationForSavedItem has no DND check); its click opens
// Later with the message beside the list (openSavedForLaterView). With
// global_desktop stored as nothing it doesn't show (14). Clack ignored
// saved_due.
func TestLaterReminderLikeSlack(t *testing.T) {
	e, fs, c, rec := followEnv(t)
	logs := captureLog(t)
	ch := fs.ChannelIDs()[2]
	sender := fs.UserIDs()[3]
	due := func(ts string) {
		now := time.Now().Unix()
		fs.Push(map[string]any{"type": "saved_due", "saved": map[string]any{"item_id": ch, "item_type": "message", "ts": ts,
			"todo_state": "to_do", "state": "in_progress", "date_created": now - 3600, "date_due": now}})
	}
	c.SetDNDStatus(core.DNDStatus{SnoozeEnabled: true, SnoozeEnd: time.Now().Add(time.Hour).Unix()})
	ts, _ := fs.PostQuiet(ch, sender, "a synthetic errand to finish")
	due(ts)
	n := noteWith(e, rec, "a synthetic errand to finish", 15*time.Second)
	if n == nil {
		t.Fatalf("no notification for the reminder under Do Not Disturb (its notify lines: %q)", logs.matching("notify: "))
	}
	key := ch + "-" + ts
	if n.Title != "Reminder due" || n.Msg != key || n.Channel != ch || !n.Silent || n.HasReply {
		t.Errorf("the reminder: title %q, msg %q, channel %q, silent %v, reply box %v; want Reminder due, %q, %q, silent, none",
			n.Title, n.Msg, n.Channel, n.Silent, n.HasReply, key, ch)
	}
	if !strings.HasSuffix(n.Body, ": a synthetic errand to finish") || strings.HasPrefix(n.Body, ":") {
		t.Errorf("the reminder's text %q, want the sender's name and the message", n.Body)
	}
	if want := "notify: show saved_due message " + logtag.ID(ch) + "/" + logtag.ID(ts); !contains(logs.matching("notify: "), want) {
		t.Errorf("no %q in clack.log (its notify lines: %q)", want, logs.matching("notify: "))
	}
	click(t, e.a, n, "toast", 0)
	if !e.untilSoft(15*time.Second, func() bool {
		sch, sts := e.a.SecondaryAt()
		return e.a.router.Current().Page() == "later" && sch == ch && sts == ts
	}) {
		sch, sts := e.a.SecondaryAt()
		t.Errorf("after the click the route is %q with %s/%s beside it; want Later with the message", e.a.router.Current(), logtag.ID(sch), logtag.ID(sts))
	}

	// global_desktop stored as nothing (areGlobalDesktopNotificationsDisabled)
	prefs, _ := json.Marshal(map[string]any{"global": map[string]any{"global_desktop": "nothing"}})
	fs.SetPrefs(map[string]any{"all_notifications_prefs": string(prefs)})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := c.RefreshPrefs(ctx); err != nil || c.Prefs().GlobalDesktop != "nothing" {
		t.Fatalf("setup: global_desktop %q (%v)", c.Prefs().GlobalDesktop, err)
	}
	quiet, _ := fs.PostQuiet(ch, sender, "a synthetic errand nobody hears about")
	due(quiet)
	want := "notify: skip 14 saved_due message " + logtag.ID(ch) + "/" + logtag.ID(quiet)
	if !e.untilSoft(15*time.Second, func() bool { return contains(logs.matching("notify: "), want) }) {
		t.Errorf("no %q in clack.log (its notify lines: %q)", want, logs.matching("notify: "))
	}
	if n := noteWith(e, rec, "nobody hears about", 300*time.Millisecond); n != nil {
		t.Error("a reminder showed with global_desktop nothing")
	}
}

// A reminder that is a Later reminder of its own (item_type reminder, an
// "Sa…" id) says its description, and its click opens Later
// (notificationClicked: looksLikeSavedItemId, then openSavedForLaterView,
// which opens a message's beside the list and anything else on the page
// alone). Clack's click took the id for a conversation and opened it.
func TestLaterReminderOfAReminderLikeSlack(t *testing.T) {
	e, fs, _, rec := followEnv(t)
	logs := captureLog(t)
	const id = "SaSYNTH0001"
	now := time.Now().Unix()
	fs.Push(map[string]any{"type": "saved_due", "saved": map[string]any{"item_id": id, "item_type": "reminder",
		"description": "water the synthetic plants", "todo_state": "to_do", "date_created": now - 3600, "date_due": now}})
	n := noteWith(e, rec, "water the synthetic plants", 15*time.Second)
	if n == nil {
		t.Fatalf("no notification for the reminder (its notify lines: %q)", logs.matching("notify: "))
	}
	if n.Title != "Reminder due" || n.Msg != id {
		t.Errorf("the reminder: title %q, msg %q; want Reminder due and %q", n.Title, n.Msg, id)
	}
	click(t, e.a, n, "toast", 0)
	if !e.untilSoft(10*time.Second, func() bool { return e.a.router.Current().Page() == "later" }) {
		t.Errorf("after the click the route is %q, want Later", e.a.router.Current())
	}
}

// A Later reminder on a message in a channel the viewer isn't in, which
// nothing looked up this session, notifies: handleSavedDue looks the
// conversation up first (channelIds: [itemId], "handleSavedDue"). Clack
// skipped it as a conversation it didn't know (3).
func TestLaterReminderInAChannelNeverLookedUp(t *testing.T) {
	e, fs, c, rec := followEnv(t)
	logs := captureLog(t)
	ch := fakeslack.PreviewChannelID
	if _, ok := c.Conv(ch); ok {
		t.Fatal("setup: core knows the preview channel already")
	}
	ts, _ := fs.PostQuiet(ch, fs.UserIDs()[3], "a synthetic errand in a channel the viewer isn't in")
	now := time.Now().Unix()
	fs.Push(map[string]any{"type": "saved_due", "saved": map[string]any{"item_id": ch, "item_type": "message", "ts": ts,
		"todo_state": "to_do", "state": "in_progress", "date_created": now - 3600, "date_due": now}})
	if noteWith(e, rec, "in a channel the viewer isn't in", 15*time.Second) == nil {
		t.Errorf("no notification for the reminder (its notify lines: %q)", logs.matching("notify: "))
	}
}

// The notification tests read each decision's line: they see every one.
func init() { noteSkipCap = 0 }

func testNoteSkipThrottle(t *testing.T) {
	old := noteSkipCap
	noteSkipCap = 2
	noteSkipMu.Lock()
	noteSkipStart = time.Time{}
	clear(noteSkipSeen)
	noteSkipMu.Unlock()
	t.Cleanup(func() { noteSkipCap = old })

	t0 := time.Unix(1_800_000_000, 0)
	var got []bool
	for i := range 4 {
		got = append(got, noteSkipThrottled("9", t0.Add(time.Duration(i)*time.Second)))
	}
	if want := []bool{false, false, true, true}; !slices.Equal(got, want) {
		t.Fatalf("throttled = %v, want %v", got, want)
	}
	if noteSkipThrottled("6", t0.Add(5*time.Second)) {
		t.Fatal("another reason has its own cap")
	}
	noteSkipMu.Lock()
	s := noteSkipSummaryLocked()
	noteSkipMu.Unlock()
	if s != "notify: skipped 2 more in 1m0s (9: 2)" {
		t.Fatalf("summary = %q", s)
	}
	if noteSkipThrottled("9", t0.Add(noteSkipWindow)) {
		t.Fatal("a new minute logs again")
	}
}

// A toast writes a message slug as Slack's messageMentionToText (client-
// boot DRDu) does: showNotification first waits for
// ensureModelsArePresent (Eley te, DHDI), which fetches the linked
// messages by id (x0EU), the elements' author_ids and channels, then the
// label is getMessageSlugAttributes' for the linked message's own sender
// (fetchIfMissing false), or the link itself when the slug is disabled
// (convertUnknownSlugToUrl: Slack has no such message). Never "Unknown
// author" where Slack names the sender. Synthetic data only.

func TestNotifyWritesMessageSlugsLikeSlack(t *testing.T) {
	a, ca, fs, rec := privNoteAppFS(t, func(sz *fakeslack.Size) { sz.MessagesByID = true }) // messages.list by ts
	g := fakeslack.ThreadGroupDMID
	conv := fixtureConv(t, ca, g)
	ca.S.PutConv(conv) // the group DM, its history never loaded
	ch := fs.ChannelIDs()[2]
	chConv := fixtureConv(t, ca, ch)
	ca.S.PutConv(chConv) // the channel the links point into, its history never loaded either
	var sender string
	for _, id := range conv.Members {
		if id != fakeslack.SelfID {
			sender = id
			break
		}
	}
	// the first link's sender: someone outside the group the store
	// doesn't hold, whom only the element's author_id names
	var other string
	for _, id := range fs.UserIDs() {
		in := false
		for _, m := range conv.Members {
			in = in || m == id
		}
		if _, held := ca.S.RawUser(id); !in && !held && id != fakeslack.SelfID {
			other = id
			break
		}
	}
	if sender == "" || other == "" {
		t.Fatalf("the fixture has no sender (%q) or no member to link (%q)", sender, other)
	}
	byOther, _ := fs.PostQuiet(ch, other, "a synthetic line the first link points at")
	bySender, _ := fs.PostQuiet(ch, sender, "a synthetic line the second link points at")
	const missing = "1762520000.000999" // no such message
	for _, ts := range []string{byOther, bySender, missing} {
		if _, ok := ca.S.FindHeld(ch, ts); ok {
			t.Fatalf("%s is held before the toast: the case checks nothing", ts)
		}
	}
	link := func(ts, author string) map[string]any {
		el := map[string]any{"type": "message_mention", "channel_id": ch, "message_ts": ts, "url": slugPermalink(ch, ts),
			"text": slugPermalink(ch, ts)}
		if author != "" {
			el["author_id"] = author
		}
		return el
	}
	txt := func(s string) map[string]any { return map[string]any{"type": "text", "text": s} }
	blocks := []any{map[string]any{"type": "rich_text", "block_id": "n1", "elements": []any{map[string]any{
		"type": "rich_text_section", "elements": []any{txt("look "), link(byOther, other), txt(" and "), link(bySender, ""),
			txt(" and "), link(missing, "")}}}}}

	evs, stop := ca.Subscribe()
	defer stop()
	const ts = "1762520400.000200"
	raw, _ := json.Marshal(map[string]any{"type": "message", "channel": g, "user": sender, "ts": ts,
		"text": "look " + slugPermalink(ch, byOther), "blocks": blocks})
	cj, _ := json.Marshal(g)
	ca.Inject(slack.Event{Type: "message", Channel: cj, Raw: raw})
	var ev core.Event
	dl := time.After(10 * time.Second)
	for ev.Msg == nil {
		select {
		case e := <-evs:
			if e.Type == "message" && e.Channel == g && e.TS == ts {
				ev = e
			}
		case <-dl:
			t.Fatal("core never announced the message")
		}
	}
	a.data.handle(a, ev)
	n := rec.wait(t, a, 1)

	in := " in #" + strings.TrimPrefix(chConv.Name, "#") // the plain label: "#" for a private channel too
	on, _ := ca.S.MemberNameHeld(other)
	sn, _ := ca.S.MemberNameHeld(sender)
	if on == "" || sn == "" {
		t.Errorf("the toast didn't wait for the links' senders: %q (the element's author_id) %q (the message's sender)", on, sn)
	}
	for _, want := range []string{on + in, sn + in, slugPermalink(ch, missing)} {
		if !strings.Contains(n.Body, want) {
			t.Errorf("the toast's body is %q: want %q in it (Slack's messageMentionToText)", n.Body, want)
		}
	}
	for _, never := range []string{"Unknown author", "Private message"} {
		if strings.Contains(n.Body, never) {
			t.Errorf("the toast's body %q writes %q where Slack names the sender or writes the link", n.Body, never)
		}
	}
}

// The message sound as Slack's client plays it (client-boot Fpyc
// canPlaySound, boot-shared Eley maybePlayNewMsgSound; docs/NOTIFY-RULES.md
// §7): none while the viewer is in a huddle, and under
// message_sound_debounce one per thread or conversation until 5 s pass
// without another. Synthetic notes only.

// In a huddle a message's notification shows and plays no sound
// (getActiveHuddleCallId); out of it, the sound plays. Clack played it
// over the huddle.
func TestNoMessageSoundInAHuddle(t *testing.T) {
	a, ca, _ := fakePrefsApp(t)
	var snd soundLog
	snd.hook(t)
	rec := &recNotifier{}
	a.notify = rec
	ca.SetDNDStatus(core.DNDStatus{})
	huddleOn(t, true)
	a.notifyMessage("a synthetic title", "a synthetic body", &desktopNote{Channel: "C0SOUND001", Msg: "1762520300.000100"})
	waitFor(t, a, "the notification in the huddle", func() bool { return rec.count() == 1 })
	time.Sleep(300 * time.Millisecond) // the sound's goroutine had its turn
	if got := snd.got(); len(got) != 0 {
		t.Errorf("a message sound in a huddle: %q", got)
	}
	huddleOn(t, false)
	a.notifyMessage("a synthetic title", "a synthetic body", &desktopNote{Channel: "C0SOUND001", Msg: "1762520300.000200"})
	waitFor(t, a, "the sound out of the huddle", func() bool { return len(snd.got()) == 1 })
}

// message_sound_debounce (shouldSuppressConsecutiveMessageSound): a second
// message in the same conversation within the quiet stretch plays nothing
// and starts the stretch again, a reply in a thread has its own, and once
// the stretch passes the conversation plays again. Clack played every one.
func TestMessageSoundDebounceLikeSlack(t *testing.T) {
	a, ca, _ := fakePrefsApp(t)
	var snd soundLog
	snd.hook(t)
	a.notify = &recNotifier{}
	ca.SetDNDStatus(core.DNDStatus{})
	ca.SetExperimentGroup("message_sound_debounce", "on")
	quietFor(t, 500*time.Millisecond)
	note := func(thread, ts string) *desktopNote {
		return &desktopNote{Channel: "C0SOUND001", ThreadTS: thread, Msg: ts}
	}
	a.notifyMessage("t", "b", note("", "1762520400.000100"))
	waitFor(t, a, "the first sound", func() bool { return len(snd.got()) == 1 })
	a.notifyMessage("t", "b", note("", "1762520400.000200"))
	a.notifyMessage("t", "b", note("1762520000.000100", "1762520400.000300"))
	waitFor(t, a, "the thread's sound", func() bool { return len(snd.got()) >= 2 })
	time.Sleep(200 * time.Millisecond)
	if got := snd.got(); len(got) != 2 {
		t.Errorf("the conversation's second message within the stretch played a sound: %d sounds, want 2", len(got))
	}
	time.Sleep(700 * time.Millisecond) // past the stretch the second message started again
	a.notifyMessage("t", "b", note("", "1762520400.000400"))
	waitFor(t, a, "the sound after the stretch", func() bool { return len(snd.got()) >= 3 })
}

// A stretch's timer whose func runs after a newer stretch took its key (a
// Reset as the timer fires runs the func once more) leaves the newer
// stretch alone: the next message in it plays no sound. Clack's func
// deleted whatever held the key, and that message played one.
func TestSoundDebounceLateTimerKeepsNewerStretch(t *testing.T) {
	a, _, _ := fakePrefsApp(t)
	quietFor(t, time.Hour) // no timer fires by itself here
	const k = "C0SOUND002"
	if a.soundDebounced(k, "") {
		t.Fatal("the conversation's first message was debounced")
	}
	a.soundMu.Lock()
	old := a.soundQuiet[k]
	newer := time.AfterFunc(time.Hour, func() {})
	a.soundQuiet[k] = newer // a newer stretch holds the key
	a.soundMu.Unlock()
	defer newer.Stop()
	old.Stop()
	lateExpiry(a, k, old) // the old stretch's func, late
	if !a.soundDebounced(k, "") {
		t.Error("the old stretch's late timer ended the newer one: its next message played a sound")
	}
}

// The message sound's test seams (notify.go). The red commit replaces this
// file with stubs: the tests then run on the code before them.

func huddleOn(t *testing.T, on bool) {
	old := inHuddle
	inHuddle = func(*App) bool { return on }
	t.Cleanup(func() { inHuddle = old })
}

func quietFor(t *testing.T, d time.Duration) {
	old := soundDebounce
	soundDebounce = d
	t.Cleanup(func() { soundDebounce = old })
}

// lateExpiry runs the func of stretch timer t of k (soundQuietOver).
func lateExpiry(a *App, k string, t *time.Timer) { a.soundQuietOver(k, t) }

// defer_notification_3p_streaming (boot-render maybeShowNotification and
// messageChanged): on, an app's message still streaming doesn't notify and
// the update that settles its stream does; off or unassigned, the message
// notifies when it arrives and the settling update doesn't again.
func TestDeferStreamingNotification(t *testing.T) {
	a, ca, _ := fakeApp(t, map[string]any{"mute_sounds": true})
	rec := &recNotifier{}
	a.notify = rec
	msg := func(ts, state string) *core.Message {
		return &core.Message{TS: ts, User: "U0FAKEAGENT1", Name: "Agent", StreamingState: state}
	}
	settleWait := func(n int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for rec.count() < n && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
			a.drain()
		}
		time.Sleep(50 * time.Millisecond) // nothing more comes
		a.drain()
		if got := rec.count(); got != n {
			t.Fatalf("%d notifications, want %d", got, n)
		}
	}
	for i, c := range []struct {
		group                   string
		afterStart, afterSettle int
	}{{"on", 0, 1}, {"off", 1, 1}, {"", 1, 1}} {
		// a message of its own per group: a message shown once is never
		// shown again (notify_dm.go's shown keys)
		ts := fmt.Sprintf("1762520099.%06d", 300+i)
		start := core.Event{Type: "message", Channel: "D0STREAM1", TS: ts, ConvKind: "im", Msg: msg(ts, "in_progress")}
		settle := core.Event{Type: "update", Channel: "D0STREAM1", TS: ts, ConvKind: "im", Msg: msg(ts, "completed"), StreamDone: true}
		plain := core.Event{Type: "update", Channel: "D0STREAM1", TS: ts, ConvKind: "im", Msg: msg(ts, "in_progress")}
		rec.mu.Lock()
		rec.n = 0
		rec.mu.Unlock()
		ca.SetExperimentGroup("defer_notification_3p_streaming", c.group)
		a.data.handle(a, start)
		settleWait(c.afterStart)
		a.data.handle(a, plain) // an append: never notifies
		settleWait(c.afterStart)
		a.data.handle(a, settle)
		settleWait(c.afterSettle)
	}
}

// testNotifyTextLikeSlack: a notification's text is Slack's
// extractTextFromMessage (Eley; notifyText, notify_dm.go):
// convertMessageToPlainText with blockSpacing single (2xQY) over the
// blocks, else the text as written (also when the blocks give none; a
// video block gives its title); only a message with neither reads its
// first file's title, then its attachments (a message unfurl's blocks,
// else the first fallback, text, pretext or footer); with nothing at all,
// "message {subtype} (message missing text)", but never for a message
// with attachments. Synthetic messages.
func testNotifyTextLikeSlack(t *testing.T) {
	rich := func(s string) string {
		return `{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"` + s + `"}]}]}`
	}
	for _, c := range []struct {
		name, msg, want string
	}{
		{"the welcome post: header and section, no alt text, no button",
			`{"type":"message","subtype":"bot_message","bot_id":"B0SYNTH0001","text":"Welcome! A synthetic note.","blocks":[` +
				`{"type":"image","image_url":"https://example.invalid/banner.png","alt_text":"A synthetic banner"},` +
				`{"type":"header","text":{"type":"plain_text","text":"Welcome!","emoji":true}},` +
				`{"type":"section","text":{"type":"mrkdwn","text":"A synthetic note: *pick* the channels."}},` +
				`{"type":"actions","elements":[{"type":"button","action_id":"a","text":{"type":"plain_text","text":"Get started"}}]}]}`,
			"Welcome!\nA synthetic note: pick the channels."},
		{"an image block is its title",
			`{"type":"message","text":"","blocks":[{"type":"image","image_url":"https://example.invalid/b.png","alt_text":"alt words",` +
				`"title":{"type":"plain_text","text":"A synthetic banner title"}}]}`,
			"A synthetic banner title"},
		{"a context block: its text elements a space apart",
			`{"type":"message","text":"","blocks":[{"type":"context","elements":[{"type":"image","image_url":"https://example.invalid/i.png","alt_text":"icon"},` +
				`{"type":"mrkdwn","text":"by *bot*"},{"type":"plain_text","text":"ok"}]}]}`,
			"by bot ok"},
		{"a section's fields, one line each",
			`{"type":"message","text":"","blocks":[{"type":"section","text":{"type":"mrkdwn","text":"Synthetic summary"},` +
				`"fields":[{"type":"mrkdwn","text":"*Status:* done"},{"type":"plain_text","text":"Owner: Robin"}]}]}`,
			"Synthetic summary\nStatus: done\nOwner: Robin"},
		{"the text, without its link preview",
			`{"type":"message","text":"see <https://example.invalid/page>","attachments":[{"id":1,"from_url":"https://example.invalid/page",` +
				`"title":"A synthetic page","text":"Its synthetic description","fallback":"A synthetic page"}]}`,
			"see https://example.invalid/page"},
		{"attachments only: the first fallback",
			`{"type":"message","subtype":"bot_message","bot_id":"B0SYNTH0001","text":"","attachments":[{"id":1,` +
				`"fallback":"Synthetic build 12 passed","pretext":"CI","text":"All green"}]}`,
			"Synthetic build 12 passed"},
		{"attachments only, no fallback: the text before the pretext",
			`{"type":"message","subtype":"bot_message","bot_id":"B0SYNTH0001","text":"","attachments":[{"id":1,"pretext":"CI","text":"All green"}]}`,
			"All green"},
		{"a message unfurl's blocks",
			`{"type":"message","text":"","attachments":[{"id":1,"is_msg_unfurl":true,"fallback":"[synthetic] a forward","blocks":[` + rich("forwarded words") + `]}]}`,
			"forwarded words"},
		{"rich text blocks over the text",
			`{"type":"message","user":"U0SYNTH0001","text":"the fallback","blocks":[` + rich("the rich words") + `]}`,
			"the rich words"},
		{"blocks that give nothing: the text",
			`{"type":"message","subtype":"bot_message","bot_id":"B0SYNTH0001","text":"A synthetic *request* to approve","blocks":[` +
				`{"type":"actions","elements":[{"type":"button","action_id":"a","text":{"type":"plain_text","text":"Approve"}}]}]}`,
			"A synthetic request to approve"},
		{"a video block is its title",
			`{"type":"message","text":"","blocks":[{"type":"video","video_url":"https://example.invalid/v.mp4","thumbnail_url":"https://example.invalid/t.png",` +
				`"alt_text":"a synthetic clip","title":{"type":"plain_text","text":"A synthetic video title"},` +
				`"description":{"type":"plain_text","text":"Its synthetic description"}}]}`,
			"A synthetic video title"},
		{"a text-only message as written: a mention that reads as nothing leaves its space",
			`{"type":"message","user":"U0SYNTH0001","text":"<@U0NOBODY01> the synthetic deploy finished"}`,
			" the synthetic deploy finished"},
		{"no text: the file's title",
			`{"type":"message","text":"","files":[{"id":"F0SYNTH0001","name":"report.pdf","title":"A synthetic report","mimetype":"application/pdf","filetype":"pdf"}]}`,
			"A synthetic report"},
		{"attachments with nothing to read: no body (textContentFromAttachments), not the missing text",
			`{"type":"message","subtype":"bot_message","bot_id":"B0SYNTH0001","text":"","attachments":[{"id":1,"image_url":"https://example.invalid/i.png"}]}`,
			""},
		{"nothing to show",
			`{"type":"message","subtype":"bot_message","bot_id":"B0SYNTH0001","text":"","blocks":[` +
				`{"type":"actions","elements":[{"type":"button","action_id":"a","text":{"type":"plain_text","text":"Go"}}]}]}`,
			"message bot_message (message missing text)"},
	} {
		var m slack.Message
		if err := json.Unmarshal([]byte(c.msg), &m); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		m.TS = "1762520000.000100"
		cm := noteTestMessage(&m)
		// a member the store doesn't hold reads as nothing (noteSpanText)
		unknown := func(s richtext.Span) (string, bool) { return "", s.Kind == richtext.User }
		if got := notifyText(noResolver{}, cm, unknown); got != c.want {
			t.Errorf("%s: %q, Slack %q", c.name, got, c.want)
		}
	}
}

// The Windows toast. testdata/toast_slack.json holds sample payloads and
// what Slack desktop's shell made of them: gX, ch, buildNotificationId and
// EH.createToastNotification's toastXml (windows_com_activation on), each
// cut out of main.bundle.cjs 4.53.276 win32 (and boot-shared HAag) and run
// in node. Clack's toast now takes Chrome's layout instead (Karim,
// 2026-11-12), from Chromium's notification_template_builder.cc; Slack's
// XML still supplies the activation payloads Clack reads back.

type toastSlackData struct {
	Samples struct {
		Toasts map[string]struct {
			State struct {
				Workspaces map[string]struct {
					Name string `json:"name"`
				} `json:"workspaces"`
			} `json:"state"`
			Payload struct {
				Title       string `json:"title"`
				Body        string `json:"body"`
				Content     string `json:"content"`
				TeamID      string `json:"teamId"`
				Channel     string `json:"channel"`
				ChannelName string `json:"channelName"`
				Msg         string `json:"msg"`
				ThreadTS    string `json:"thread_ts"`
				ID          string `json:"id"`
				GroupID     string `json:"groupId"`
				GroupTitle  string `json:"groupTitle"`
				Avatar      string `json:"avatarImage"`
				TraceID     string `json:"trace_id"`
				Grouped     bool   `json:"groupWindowsNotifications"`
				HasReply    *bool  `json:"hasReply"`
				Buttons     []struct {
					Content   string `json:"content"`
					LaunchURI string `json:"launchUri"`
				} `json:"actionButtons"`
			} `json:"payload"`
		} `json:"toasts"`
		Truncate map[string][]json.RawMessage `json:"truncate"`
		IDs      map[string][]string          `json:"ids"`
	} `json:"samples"`
	Slack struct {
		XML      map[string]string `json:"xml"`
		Truncate map[string]string `json:"truncate"`
		IDs      map[string]string `json:"ids"`
	} `json:"slack"`
}

func loadToastSlack(t *testing.T) toastSlackData {
	t.Helper()
	b, err := os.ReadFile("testdata/toast_slack.json")
	if err != nil {
		t.Fatal(err)
	}
	var d toastSlackData
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// chromeToast is Chromium's BuildNotificationTemplate output (its
// unittests' kExpectedXml, without libxml's indentation) for a toast with
// the title, the body, an attribution line, Clack's icon as the logo,
// buttons and silent audio.
func chromeToast(launch, stamp, title, body, attribution, logo, actions string) string {
	x := `<toast launch="` + launch + `"`
	if stamp != "" {
		x += ` displayTimestamp="` + stamp + `"`
	}
	x += `><visual><binding template="ToastGeneric"><text>` + title + `</text><text>` + body + `</text>`
	if attribution != "" {
		x += `<text placement="attribution">` + attribution + `</text>`
	}
	if logo != "" {
		x += `<image placement="appLogoOverride" src="` + logo + `" hint-crop="none"/>`
	}
	if actions == "" {
		x += `</binding></visual><actions/>`
	} else {
		x += `</binding></visual><actions>` + actions + `</actions>`
	}
	return x + `<audio silent="true"/></toast>`
}

// TestToastXMLChromeLayout: a message's toast is Chrome's: the title as
// the webapp wrote it ("New message in #general", not the channel's name),
// the body, the workspace where Chrome has the origin, Clack's icon as an
// uncropped logo, the time; no header, no reply box, no line limits. A
// huddle invite keeps its buttons, and every toast parses as XML.
func TestToastXMLChromeLayout(t *testing.T) {
	d := loadToastSlack(t)
	when := time.Date(2026, 11, 12, 18, 4, 5, 0, time.FixedZone("x", 3600))
	note := func(name string) *desktopNote {
		s := d.Samples.Toasts[name]
		p := s.Payload
		body := p.Body
		if body == "" {
			body = p.Content
		}
		n := &desktopNote{ID: p.ID, GroupID: p.GroupID, Title: p.Title, Body: body, Team: p.TeamID,
			Workspace: s.State.Workspaces[p.TeamID].Name, Channel: p.Channel, Msg: p.Msg, ThreadTS: p.ThreadTS, TraceID: p.TraceID, When: when}
		for _, b := range p.Buttons {
			n.Buttons = append(n.Buttons, noteButton{Content: b.Content, LaunchURI: b.LaunchURI})
		}
		return n
	}
	// the launch arguments are Slack's (EH's toast), escaped once more for the attribute
	launch := func(name string) string { return toastAttrsRaw(d.Slack.XML[name], "launch") }
	logo := "C:/Users/ci/AppData/Local/Temp/Clack Notification Cache/clack.png"

	ch := note("channel")
	if got, want := ch.toastXML(logo), chromeToast(launch("channel"), "2026-11-12T17:04:05Z", "New message in #general",
		"Ada: hello &lt;world&gt; &amp; &quot;friends&quot; it&apos;s", "Fake Workspace", logo, ""); got != want {
		t.Errorf("channel:\n got %s\nwant %s", got, want)
	}
	reply := note("reply")
	if got, want := reply.toastXML(""), chromeToast(launch("reply"), "2026-11-12T17:04:05Z", "New message from Ada",
		"a reply &amp; more", "Fake &amp; Co", "", ""); got != want {
		t.Errorf("reply:\n got %s\nwant %s", got, want)
	}
	hud := note("huddle")
	join := `{&quot;type&quot;:&quot;action&quot;,&quot;launchUri&quot;:&quot;slack://huddle?id=D0FAKEDM001&amp;team=T0FAKE0001&quot;,&quot;id&quot;:&quot;T0FAKE0001_huddle_D0FAKEDM001_29541168&quot;,&quot;index&quot;:1}`
	if got, want := hud.toastXML(logo), chromeToast(launch("huddle"), "2026-11-12T17:04:05Z", "", "Ada is inviting you to a huddle",
		"Fake Workspace", logo, `<action activationType="system" content="Dismiss" arguments="dismiss"/>`+
			`<action activationType="foreground" content="Join" arguments="`+join+`"/>`); got != want {
		t.Errorf("huddle:\n got %s\nwant %s", got, want)
	}
	plain := note("plain")
	plain.When = time.Time{}
	if got, want := plain.toastXML(""), chromeToast(launch("plain"), "", "Clack", "plain", "", "", ""); got != want {
		t.Errorf("plain:\n got %s\nwant %s", got, want)
	}
	if got := toastAttrs(t, note("nonslack").toastXML(""), "action", "arguments"); len(got) != 1 || !strings.Contains(got[0], `"launchUri":"slack://noop"`) {
		t.Errorf("a non-slack: button: %q, want guardLaunchUri's slack://noop", got)
	}

	for name := range d.Samples.Toasts {
		x := note(name).toastXML(logo)
		for _, gone := range []string{"<header", "<input", "hint-maxLines", "hint-style", "hint-crop=\"circle\"", "activationType=\"foreground\" launch"} {
			if strings.Contains(x, gone) {
				t.Errorf("%s: Chrome's toast has no %s: %s", name, gone, x)
			}
		}
		if n := len(toastAttrs(t, x, "text", "")); n < 2 || n > 3 {
			t.Errorf("%s: %d <text>s, want the title, the body and at most the attribution", name, n)
		}
	}
}

// toastAttrsRaw is attr's first value on <toast> in x as written (still
// escaped).
func toastAttrsRaw(x, attr string) string {
	_, rest, _ := strings.Cut(x, " "+attr+`="`)
	v, _, _ := strings.Cut(rest, `"`)
	return v
}

// TestToastTruncateMatchesSlack: the shell's ch (words, the cap, UTF-16
// units, a cut through a surrogate pair).
func TestToastTruncateMatchesSlack(t *testing.T) {
	d := loadToastSlack(t)
	for name, args := range d.Samples.Truncate {
		var s string
		var lim, cap int
		_ = json.Unmarshal(args[0], &s)
		_ = json.Unmarshal(args[1], &lim)
		_ = json.Unmarshal(args[2], &cap) // null: no cap
		if got, want := shellTruncate(s, lim, cap), d.Slack.Truncate[name]; got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

// TestNotificationIDMatchesSlack: buildNotificationId, with its digest
// past 64 characters, and parseNotificationId reading it back.
func TestNotificationIDMatchesSlack(t *testing.T) {
	d := loadToastSlack(t)
	for name, args := range d.Samples.IDs {
		got := buildNotificationID(args[0], args[1], args[2:]...)
		if want := d.Slack.IDs[name]; got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
		team, typ, payload, truncated := parseNotificationID(got)
		if team != args[0] || typ != args[1] {
			t.Errorf("%s: parsed %q %q", name, team, typ)
		}
		if truncated != strings.Contains(got, "~") || (!truncated && strings.Join(payload, "|") != strings.Join(args[2:], "|")) {
			t.Errorf("%s: parsed payload %v truncated %t", name, payload, truncated)
		}
	}
}

// toastAttrs is every attribute named attr on elem in a toast's XML, as
// Windows hands it back (unescaped); attr "" lists each elem once.
func toastAttrs(t *testing.T, x, elem, attr string) []string {
	t.Helper()
	var out []string
	dec := xml.NewDecoder(strings.NewReader(x))
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("toast XML: %v", err)
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == elem {
			if attr == "" { // the element itself
				out = append(out, "")
				continue
			}
			for _, a := range se.Attr {
				if a.Name.Local == attr {
					out = append(out, a.Value)
				}
			}
		}
	}
}

func TestToastCases(t *testing.T) {
	t.Run("ActivationArgs", testToastActivationArgs)
	t.Run("ClickOpensConversation", testToastClickOpensConversation)
	t.Run("HuddleInvite", testToastHuddleInvite)
}

// testToastActivationArgs: handleToastActivation's payloads read back
// from Slack's own toasts, and the ones its schemas turn away.
func testToastActivationArgs(t *testing.T) {
	d := loadToastSlack(t)
	launch := toastAttrs(t, d.Slack.XML["reply"], "toast", "launch")
	a, ok := parseToastActivation(launch[0])
	if !ok || a.Type != "notification" || a.Team != "T0FAKE0001" || a.Channel != "D0FAKEDM001" || a.MessageID != "1762520100.000400" ||
		a.ThreadTS != "1762520099.000300" || a.NotificationID != "T0FAKE0001|msg|D0FAKEDM001|1762520100.000400|1762520099.000300" {
		t.Errorf("launch: %+v %t", a, ok)
	}
	acts := toastAttrs(t, d.Slack.XML["huddle"], "action", "arguments")
	if len(acts) != 2 || acts[0] != "dismiss" {
		t.Fatalf("huddle actions %q", acts)
	}
	if a, ok := parseToastActivation(acts[1]); !ok || a.Type != "action" || a.Index != 1 ||
		a.LaunchURI != "slack://huddle?id=D0FAKEDM001&team=T0FAKE0001" || a.ID != "T0FAKE0001_huddle_D0FAKEDM001_29541168" {
		t.Errorf("Join: %+v %t", a, ok)
	}
	// Clack's toast has no header; its arguments no longer parse
	hdr := toastAttrs(t, d.Slack.XML["channel"], "header", "arguments")
	if a, ok := parseToastActivation(hdr[0]); ok {
		t.Errorf("header: read as %+v", a)
	}
	for _, bad := range []string{
		``, `dismiss`, `[]`, `{"type":"nope"}`,
		`{"type":"notification","teamId":"T","channel":"C","messageId":"1.2","notificationId":"n"}`,                    // no traceId
		`{"type":"notification","teamId":"","channel":"C","messageId":"1.2","notificationId":"n","traceId":""}`,        // empty teamId
		`{"type":"notification","teamId":"T","channel":"C","messageId":"1.2","notificationId":"n","traceId":"","x":1}`, // another key
		`{"type":"notification","teamId":"T","channel":"C","messageId":"1.2","notificationId":"n","traceId":"","threadTimestamp":""}`,
		`{"type":"action","launchUri":"slack://x","id":"n","index":-1}`,
		`{"type":"action","launchUri":"slack://x","id":"n","index":1.5}`,
		`{"type":"action","launchUri":"","id":"n"}`,
		`{"type":"header","launchUri":"slack://x","id":"n"}`,
	} {
		if a, ok := parseToastActivation(bad); ok {
			t.Errorf("%s: read as %+v", bad, a)
		}
	}
	if a, ok := parseToastActivation(`{"type":"action","launchUri":"slack://x","id":"n"}`); !ok || a.Index != -1 {
		t.Errorf("an action with no index: %+v %t", a, ok)
	}
}

// storeTeam gives the store the signed-in team a booted session has
// (fakeApp doesn't boot), and returns its id: the toast needs one (the
// attribution line; handleToastActivation requires a teamId).
func storeTeam(ca *core.App) string {
	ca.S.Lock()
	defer ca.S.Unlock()
	if ca.S.TeamID == "" {
		ca.S.TeamID, ca.S.TeamName = "T0FAKETEAM", "Fake Workspace"
	}
	return ca.S.TeamID
}

// noteApp is fakeApp with the backend a signed-in session has (its caches
// and context: Navigate fetches the conversation's tabs and members from
// the fake), the store's team, and rec recording the notifications.
func noteApp(t *testing.T) (*App, *core.App, *fakeslack.Server, *noteRec) {
	t.Helper()
	a, ca, fs := fakeApp(t, map[string]any{"mute_sounds": true})
	b := newBackend(ca, "")
	b.app = a
	b.ctx, b.cancel = context.WithCancel(context.Background())
	t.Cleanup(b.cancel)
	a.data = b
	storeTeam(ca)
	rec := &noteRec{}
	a.notify = rec
	return a, ca, fs, rec
}

// noteMsg is a message from Ada with text as its body (the notification
// reads the parsed text, Msg.Doc).
func noteMsg(ts, thread, text string) *core.Message {
	return &core.Message{TS: ts, ThreadTS: thread, User: "U0FAKEUSER1", Name: "Ada", Text: text,
		Doc: richtext.Doc{Blocks: richtext.FromMrkdwn(noResolver{}, text)}}
}

// noteRec records the notes a noteNotifier gets.
type noteRec struct {
	mu    sync.Mutex
	notes []*desktopNote
}

func (r *noteRec) Notify(title, body string) error {
	return r.NotifyNote(&desktopNote{Title: title, Body: body})
}
func (r *noteRec) NotifyActions(title, body string, _ []string, _ func(string)) error {
	return r.Notify(title, body)
}
func (r *noteRec) NotifyNote(n *desktopNote) error {
	r.mu.Lock()
	r.notes = append(r.notes, n)
	r.mu.Unlock()
	return nil
}

func (r *noteRec) wait(t *testing.T, a *App, n int) *desktopNote {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		a.drain()
		r.mu.Lock()
		got := len(r.notes)
		var last *desktopNote
		if got > 0 {
			last = r.notes[got-1]
		}
		r.mu.Unlock()
		if got >= n {
			return last
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d notifications, want %d", got, n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// click is the toast's activation as Windows would hand it back: the
// toast's launch arguments or a button's.
func click(t *testing.T, a *App, n *desktopNote, elem string, i int) {
	t.Helper()
	attr := "arguments"
	if elem == "toast" {
		attr = "launch"
	}
	args := toastAttrs(t, n.toastXML(""), elem, attr)
	if i >= len(args) {
		t.Fatalf("the toast has %d %s elements: %s", len(args), elem, n.toastXML(""))
	}
	act, ok := parseToastActivation(args[i])
	if !ok {
		t.Fatalf("%s %d: arguments %q don't parse", elem, i, args[i])
	}
	n.Activated(act)
	a.drain()
}

// testToastClickOpensConversation: a message's toast carries Slack's
// payload, and a click on it opens the conversation (a reply's, its
// thread).
func testToastClickOpensConversation(t *testing.T) {
	a, ca, _, rec := noteApp(t)
	team := storeTeam(ca)
	msg := noteMsg("1762520099.000300", "", "hello")
	a.data.handle(a, core.Event{Type: "message", Channel: "D0NOTE0001", TS: msg.TS, ConvKind: "im", Msg: msg})
	n := rec.wait(t, a, 1)
	if n.Channel != "D0NOTE0001" || n.Msg != msg.TS || n.Title != "New message from Ada" || n.Body != "hello" || n.Workspace != "Fake Workspace" {
		t.Errorf("the note: %+v", n)
	}
	x := n.toastXML("")
	if got := toastAttrs(t, x, "input", ""); len(got) != 0 {
		t.Errorf("a message's toast has %d inputs, want no reply box: %s", len(got), x)
	}
	if got := toastAttrs(t, x, "action", ""); len(got) != 0 {
		t.Errorf("a message's toast has %d actions, want none (Chrome's): %s", len(got), x)
	}
	if got := toastAttrs(t, x, "text", "placement"); len(got) != 1 || got[0] != "attribution" || !strings.Contains(x, `<text placement="attribution">Fake Workspace</text>`) {
		t.Errorf("the attribution line: %q in %s", got, x)
	}
	if n.ID != team+"_"+msg.TS || n.GroupID != "" {
		t.Errorf("unassigned desktop_notification_actions: id %q group %q, want the shell's %q", n.ID, n.GroupID, team+"_"+msg.TS)
	}
	click(t, a, n, "toast", 0)
	if r := a.router.Current(); r.Channel() != "D0NOTE0001" || r.Thread() != "" {
		t.Errorf("a click on the toast opened %q, want the DM", r)
	}

	// a reply in a followed thread (desktop_notification): its thread
	ca.SetExperimentGroup("desktop_notification_actions", "on")
	reply := noteMsg("1762520100.000400", "1762520099.000300", "<!here> look")
	a.data.handle(a, core.Event{Type: "message", Channel: "C0NOTE0001", TS: reply.TS, ConvKind: "channel", Msg: reply, Reply: true, Mention: true})
	n = rec.wait(t, a, 2)
	if want := buildNotificationID(team, "msg", "C0NOTE0001", reply.TS, reply.ThreadTS); n.ID != want || n.GroupID != buildNotificationID(team, "msg", "C0NOTE0001") {
		t.Errorf("desktop_notification_actions on: id %q group %q, want %q", n.ID, n.GroupID, want)
	}
	click(t, a, n, "toast", 0)
	if r := a.router.Current(); r.Channel() != "C0NOTE0001" || r.Thread() != reply.ThreadTS {
		t.Errorf("a click on the reply's toast opened %q, want its thread", r)
	}
}

// testToastHuddleInvite: an invite's toast has no title, Slack's buttons
// (Dismiss, Join; Decline too under desktop_notification_actions, as a
// second dismiss), and Join joins.
func testToastHuddleInvite(t *testing.T) {
	a, ca, _, rec := noteApp(t)
	team := storeTeam(ca)
	joined := 0
	inv := func(buttons []huddleui.NotifyAction) huddleui.Notification {
		return huddleui.Notification{Title: "Fake Workspace", Body: "Ada is inviting you to a huddle", PlainBody: "Ada is inviting you to a huddle",
			Channel: "D0NOTE0001", User: "U0FAKEUSER1", Call: "R0FAKECALL1", Buttons: buttons}
	}
	join := func() { joined++ }
	two := []huddleui.NotifyAction{{Key: "Dismiss", Label: "Dismiss"}, {Key: "Join", Label: "Join", URI: "slack://huddle?id=D0NOTE0001&team=" + team, Do: join}}
	a.notifyActions(inv(two))
	n := rec.wait(t, a, 1)
	if n.Title != "" || n.Body != "Ada is inviting you to a huddle" || !strings.HasPrefix(n.Msg, "huddle_D0NOTE0001_") || n.ID != team+"_"+n.Msg {
		t.Errorf("the invite's note: %+v", n)
	}
	x := n.toastXML("")
	if got := toastAttrs(t, x, "action", "content"); strings.Join(got, ",") != "Dismiss,Join" {
		t.Errorf("buttons %v", got)
	}
	if got := toastAttrs(t, x, "action", "activationType"); strings.Join(got, ",") != "system,foreground" {
		t.Errorf("activation types %v", got)
	}
	click(t, a, n, "action", 1)
	if joined != 1 {
		t.Errorf("Join ran %d times", joined)
	}
	click(t, a, n, "toast", 0)
	if r := a.router.Current(); r.Channel() != "D0NOTE0001" {
		t.Errorf("a click on the invite opened %q, want its conversation", r)
	}

	ca.SetExperimentGroup("desktop_notification_actions", "on")
	three := append(two, huddleui.NotifyAction{Key: "Decline", Label: "Decline"})
	a.notifyActions(inv(three))
	n = rec.wait(t, a, 2)
	if want := buildNotificationID(team, "huddle", "D0NOTE0001", "R0FAKECALL1"); n.ID != want {
		t.Errorf("id %q, want %q", n.ID, want)
	}
	if got := toastAttrs(t, n.toastXML(""), "action", "arguments"); len(got) != 3 || got[2] != "dismiss" {
		t.Errorf("Decline is Windows' dismiss: %v", got)
	}
}
