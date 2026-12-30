package richtext

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/slack"
)

func TestMessage(t *testing.T) {
	t.Run("FromMessageText", testFromMessageText)
	t.Run("FileBlockUsesMessageFile", testFileBlockUsesMessageFile)
	t.Run("SharedMessage", testSharedMessage)
	t.Run("Huddle", testHuddle)
	t.Run("HuddleMsgTextCases", testHuddleMsgTextCases)
	t.Run("PlainText", testPlainText)
	t.Run("ImageFileThumbs", testImageFileThumbs)
	t.Run("MessageSlugLabelReadsTheMessage", testMessageSlugLabelReadsTheMessage)
}

func doc(t *testing.T, js string) Doc {
	t.Helper()
	d := FromMessage(R, msg(t, js))
	checkInvariants(t, js, d.Blocks)
	return d
}

func testFromMessageText(t *testing.T) {
	cases := []struct {
		name, js string
		want     Doc
	}{
		{"nil-safe empty", `{"ts":"1.0","text":""}`, Doc{}},
		{"mrkdwn", `{"ts":"1.0","text":"hi *there*"}`, Doc{Blocks: []Block{para(tx("hi "), st("there", Bold))}}},
		{"jumbo", `{"ts":"1.0","text":":smile: :wave:"}`, Doc{Jumbo: true, Blocks: []Block{para(em("smile"), tx(" "), em("wave"))}}},
		{"not jumbo", `{"ts":"1.0","text":":smile: ok"}`, Doc{Blocks: []Block{para(em("smile"), tx(" ok"))}}},
		{"deleted", `{"ts":"1.0","subtype":"message_deleted","text":"gone"}`, Doc{Blocks: []Block{tombstone("This message was deleted.")}}},
		{"tombstone", `{"ts":"1.0","subtype":"tombstone","text":"This message was deleted."}`, Doc{Blocks: []Block{tombstone("This message was deleted.")}}},
		{"system join", `{"ts":"1.0","subtype":"channel_join","user":"U1","text":"<@U1> has joined the channel"}`,
			Doc{Blocks: []Block{para(user("U1", "@alice"), tx(" has joined the channel"))}}},
		{"topic", `{"ts":"1.0","subtype":"channel_topic","text":"set the channel topic: Ship *it*"}`,
			Doc{Blocks: []Block{para(tx("set the channel topic: Ship "), st("it", Bold))}}},
	}
	for _, c := range cases {
		eq(t, c.name, doc(t, c.js), c.want)
	}
	if d := FromMessage(R, nil); d.Blocks != nil || d.Jumbo {
		t.Error("nil message should give an empty Doc")
	}
}

func TestFiles(t *testing.T) {
	d := doc(t, `{"ts":"1.0","text":"","files":[
		{"id":"F1","name":"a.png","title":"a.png","mimetype":"image/png","filetype":"png","pretty_type":"PNG","size":1000,
		 "url_private":"https://files.slack.com/files-pri/T1-F1/a.png","url_private_download":"https://files.slack.com/files-pri/T1-F1/download/a.png",
		 "permalink":"https://ws.slack.com/files/U1/F1/a.png",
		 "thumb_360":"https://files.slack.com/files-tmb/T1-F1-x/a_360.png","thumb_360_w":360,"thumb_360_h":180,
		 "thumb_720":"https://files.slack.com/files-tmb/T1-F1-x/a_720.png","thumb_720_w":720,"thumb_720_h":360,
		 "original_w":1440,"original_h":720},
		{"id":"F2","name":"b.jpg","title":"Holiday","mimetype":"image/jpeg","url_private":"https://files.slack.com/files-pri/T1-F2/b.jpg",
		 "thumb_360":"https://files.slack.com/files-tmb/T1-F2-x/b_360.jpg","thumb_480":"https://files.slack.com/files-tmb/T1-F2-x/b_480.jpg","original_w":2000,"original_h":1000},
		{"id":"F3","name":"c.gif","mimetype":"image/gif","size":5000,"url_private":"https://files.slack.com/files-pri/T1-F3/c.gif",
		 "thumb_360":"https://files.slack.com/files-tmb/T1-F3-x/c_360.png","original_w":200,"original_h":100},
		{"id":"F4","name":"v.mp4","mimetype":"video/mp4","url_private":"https://files.slack.com/files-pri/T1-F4/v.mp4",
		 "mp4":"https://files.slack.com/files-tmb/T1-F4-x/v.mp4","thumb_video":"https://files.slack.com/files-tmb/T1-F4-x/v_thumb.jpg",
		 "original_w":1280,"original_h":720},
		{"id":"F5","name":"clip","mimetype":"audio/webm","filetype":"webm","subtype":"slack_audio","duration_ms":5000,"url_private":"https://files.slack.com/files-pri/T1-F5/clip"},
		{"id":"F6","name":"s.txt","title":"Snippet","mimetype":"text/plain","filetype":"text","mode":"snippet","preview":"line1\nline2","lines":2,
		 "url_private":"https://files.slack.com/files-pri/T1-F6/s.txt"},
		{"id":"F7","name":"doc.pdf","mimetype":"application/pdf","filetype":"pdf","pretty_type":"PDF","size":2048,"url_private":"https://files.slack.com/files-pri/T1-F7/doc.pdf"},
		{"id":"F8","mode":"tombstone"},
		{"id":"F9","mode":"hidden_by_limit"},
		{"id":"F10","name":"x","mimetype":"application/octet-stream","url_private":"javascript:alert(1)"}
	]}`)
	want := []Block{
		{Kind: FileBlock, File: &File{ID: "F1", Name: "a.png", Mime: "image/png", Type: "png", PrettyType: "PNG", Size: 1000,
			URL: "https://files.slack.com/files-pri/T1-F1/a.png", Download: "https://files.slack.com/files-pri/T1-F1/download/a.png",
			Permalink: "https://ws.slack.com/files/U1/F1/a.png", IsImage: true, OrigW: 1440, OrigH: 720,
			Thumb: &Image{URL: "https://files.slack.com/files-tmb/T1-F1-x/a_720.png", Alt: "a.png", W: 720, H: 360, Proxy: true}}},
		{Kind: FileBlock, File: &File{ID: "F2", Name: "b.jpg", Title: "Holiday", Mime: "image/jpeg", URL: "https://files.slack.com/files-pri/T1-F2/b.jpg", IsImage: true, OrigW: 2000, OrigH: 1000,
			Thumb: &Image{URL: "https://files.slack.com/files-tmb/T1-F2-x/b_480.jpg", Alt: "b.jpg", W: 480, H: 240, Proxy: true}}},
		{Kind: FileBlock, File: &File{ID: "F3", Name: "c.gif", Mime: "image/gif", Size: 5000, URL: "https://files.slack.com/files-pri/T1-F3/c.gif", IsImage: true, OrigW: 200, OrigH: 100,
			Thumb: &Image{URL: "https://files.slack.com/files-tmb/T1-F3-x/c_360.png", Alt: "c.gif", W: 200, H: 100, Proxy: true}}},
		{Kind: FileBlock, File: &File{ID: "F4", Name: "v.mp4", Mime: "video/mp4", URL: "https://files.slack.com/files-tmb/T1-F4-x/v.mp4", IsVideo: true, OrigW: 1280, OrigH: 720,
			Thumb: &Image{URL: "https://files.slack.com/files-tmb/T1-F4-x/v_thumb.jpg", Alt: "v.mp4", W: 1280, H: 720, Proxy: true}}},
		{Kind: FileBlock, File: &File{ID: "F5", Name: "clip", Mime: "audio/webm", Type: "webm", URL: "https://files.slack.com/files-pri/T1-F5/clip", IsAudio: true, DurationMS: 5000, Subtype: "slack_audio"}},
		{Kind: FileBlock, File: &File{ID: "F6", Name: "s.txt", Title: "Snippet", Mime: "text/plain", Type: "text", URL: "https://files.slack.com/files-pri/T1-F6/s.txt",
			IsSnippet: true, Preview: "line1\nline2", Lines: 2, Mode: "snippet"}},
		{Kind: FileBlock, File: &File{ID: "F7", Name: "doc.pdf", Mime: "application/pdf", Type: "pdf", PrettyType: "PDF", Size: 2048, URL: "https://files.slack.com/files-pri/T1-F7/doc.pdf"}},
		tombstone("This file was deleted."),
		tombstone("This file is hidden because it is older than the workspace's visible history."),
		{Kind: FileBlock, File: &File{ID: "F10", Name: "x", Mime: "application/octet-stream"}},
	}
	if len(d.Blocks) != len(want) {
		t.Fatalf("got %d blocks, want %d:\n%s", len(d.Blocks), len(want), dump(d.Blocks))
	}
	for i := range want {
		eq(t, "file "+want[i].kindName(), d.Blocks[i], want[i])
	}
	eq(t, "files plain", PlainText(Doc{Blocks: d.Blocks[:2]}), "a.png\nHoliday")
}

// An animated GIF plays its animated thumb in a message (FileImageThumbnail's
// getThumbSrcForFile at maxSize 720: thumb_480_gif first), and draws its
// deanimated copy with Accessibility > "Allow animations" off.
func TestAnimatedGIFFile(t *testing.T) {
	d := doc(t, `{"ts":"1.0","text":"","files":[
		{"id":"F1","name":"party.gif","mimetype":"image/gif","filetype":"gif","size":900000,"created":1700000000,
		 "url_private":"https://files.slack.com/files-pri/T1-F1/party.gif",
		 "thumb_360":"https://files.slack.com/files-tmb/T1-F1-x/party_360.png","thumb_360_w":360,"thumb_360_h":203,
		 "thumb_480":"https://files.slack.com/files-tmb/T1-F1-x/party_480.png","thumb_480_w":480,"thumb_480_h":270,
		 "thumb_360_gif":"https://files.slack.com/files-tmb/T1-F1-x/party_360.gif",
		 "thumb_480_gif":"https://files.slack.com/files-tmb/T1-F1-x/party_480.gif",
		 "deanimate":"https://files.slack.com/files-tmb/T1-F1-x/party_deanimate.png",
		 "deanimate_gif":"https://files.slack.com/files-tmb/T1-F1-x/party_deanimate_gif.png",
		 "original_w":498,"original_h":280},
		{"id":"F2","name":"old.gif","mimetype":"image/gif","filetype":"gif","created":1500000000,
		 "url_private":"https://files.slack.com/files-pri/T1-F2/old.gif",
		 "thumb_360":"https://files.slack.com/files-tmb/T1-F2-x/old_360.gif","thumb_360_w":300,"thumb_360_h":200,
		 "thumb_160":"https://files.slack.com/files-tmb/T1-F2-x/old_160.png","original_w":300,"original_h":200}
	]}`)
	if len(d.Blocks) != 2 {
		t.Fatalf("%d blocks", len(d.Blocks))
	}
	f := d.Blocks[0].File
	if f.Thumb == nil || f.Thumb.URL != "https://files.slack.com/files-tmb/T1-F1-x/party_480.gif" || f.Thumb.W != 480 || f.Thumb.H != 270 {
		t.Errorf("thumb %+v, want thumb_480_gif at 480×270", f.Thumb)
	}
	if f.Still == nil || f.Still.URL != "https://files.slack.com/files-tmb/T1-F1-x/party_deanimate.png" || f.Still.W != 498 || f.Still.H != 280 || !f.Deanimate {
		t.Errorf("still %+v (deanimate %v), want deanimate at the original's 498×280", f.Still, f.Deanimate)
	}
	// before 2022-06-04 thumb_360 may itself be the animation: Slack
	// plays it, and the still is a smaller static thumb
	g := d.Blocks[1].File
	if g.Thumb == nil || g.Thumb.URL != "https://files.slack.com/files-tmb/T1-F2-x/old_360.gif" {
		t.Errorf("old GIF thumb %+v", g.Thumb)
	}
	if g.Still == nil || g.Still.URL != "https://files.slack.com/files-tmb/T1-F2-x/old_160.png" || g.Deanimate {
		t.Errorf("old GIF still %+v (deanimate %v), want thumb_160", g.Still, g.Deanimate)
	}
}

func testFileBlockUsesMessageFile(t *testing.T) {
	d := doc(t, `{"ts":"1.0","text":"see","blocks":[
		{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"see file"}]}]},
		{"type":"file","file_id":"F1","source":"remote"},
		{"type":"file","external_id":"X9","source":"remote"}],
		"files":[{"id":"F1","name":"r.doc","mimetype":"application/msword","url_private":"https://files.slack.com/files-pri/T1-F1/r.doc"}]}`)
	want := []Block{
		para(tx("see file")),
		{Kind: FileBlock, File: &File{ID: "F1", Name: "r.doc", Mime: "application/msword", URL: "https://files.slack.com/files-pri/T1-F1/r.doc"}},
		{Kind: FileBlock, File: &File{ID: "X9", Type: "remote"}},
	}
	eq(t, "file block", d.Blocks, want)
}

func TestAttachments(t *testing.T) {
	d := doc(t, `{"ts":"1.0","text":"","attachments":[
		{"color":"good","pretext":"pre *b*","author_name":"Bot","author_icon":"https://i.test/a.png","author_link":"https://a.test",
		 "title":"T &amp; :smile:","title_link":"https://t.test","text":"body _i_",
		 "fields":[{"title":"F1","value":"v1","short":true},{"title":"F2","value":"*v2*","short":false}],
		 "image_url":"https://files.slack.com/files-pri/T1-F1/x.png","image_width":800,"image_height":400,
		 "thumb_url":"https://t.test/ignored.png",
		 "footer":"foot <@U1>","footer_icon":"https://i.test/f.png","ts":"1700000000.000100"},
		{"service_name":"Example","service_icon":"https://ex.test/fav.ico","from_url":"https://ex.test/page","title":"Page",
		 "title_link":"https://ex.test/page","text":"desc","thumb_url":"https://ex.test/t.png","thumb_width":100,"thumb_height":80,
		 "author_name":"Writer","author_subname":"@writer"},
		{"color":"3AA3E3","title":"Bad link","title_link":"javascript:alert(1)","author_icon":"data:image/png;base64,xx"},
		{"fallback":"only *fb*"},
		{},
		{"text":"pick one","actions":[{"name":"ok","text":"OK","type":"button","style":"primary","value":"1"},{"id":2,"text":"Pick","type":"select"}]},
		{"text":"plain *not bold* <@U1>","mrkdwn_in":["pretext"]},
		{"title":"App","blocks":[{"type":"section","text":{"type":"mrkdwn","text":"app *block*"}}],
		 "files":[{"id":"F1","name":"n.txt","mimetype":"text/plain","url_private":"https://files.slack.com/files-pri/T1-F1/n.txt"}]}
	]}`)
	want := []Block{
		{Kind: AttachmentBlock, Att: &Attachment{Legacy: true, Color: "#2EB886", Pretext: []Span{tx("pre "), st("b", Bold)},
			AuthorName: "Bot", AuthorIcon: "https://i.test/a.png", AuthorLink: "https://a.test",
			Title: []Span{tx("T & "), em("smile")}, TitleLink: "https://t.test", Text: []Block{para(tx("body "), st("i", Italic))},
			Image:  &Image{URL: "https://files.slack.com/files-pri/T1-F1/x.png", W: 800, H: 400, Proxy: true},
			Footer: []Span{tx("foot "), user("U1", "@alice")}, FooterIcon: "https://i.test/f.png", TS: 1700000000,
			// no id: the image's URL keys its expandable (getExpandableKey)
			MediaKey: "img_msg_1.0https://files.slack.com/files-pri/T1-F1/x.png"},
			Fields:     [][]Span{{st("F1", Bold), br(), tx("v1")}, {st("F2", Bold), br(), st("v2", Bold)}},
			FieldShort: []bool{true, false}},
		{Kind: AttachmentBlock, Att: &Attachment{Legacy: true, Index: 1, ServiceName: "Example", ServiceIcon: "https://ex.test/fav.ico", FromURL: "https://ex.test/page",
			IsUnfurl: true, Title: []Span{tx("Page")}, TitleLink: "https://ex.test/page", Text: []Block{para(tx("desc"))},
			Thumb: &Image{URL: "https://ex.test/t.png", W: 100, H: 80}, AuthorName: "Writer", AuthorSubname: "@writer"}},
		{Kind: AttachmentBlock, Att: &Attachment{Legacy: true, Index: 2, Color: "#3AA3E3", Title: []Span{tx("Bad link")}}},
		{Kind: AttachmentBlock, Att: &Attachment{Legacy: true, Index: 3, Text: []Block{para(tx("only "), st("fb", Bold))}}},
		{Kind: AttachmentBlock, Att: &Attachment{Legacy: true, Index: 5, Text: []Block{para(tx("pick one"))}}, Buttons: []Button{ // the {} before it draws nothing
			{Kind: "button", Text: "OK", Style: "primary", ActionID: "ok", Value: "1"},
			{Kind: "select", Text: "Pick", ActionID: "2"},
		}},
		{Kind: AttachmentBlock, Att: &Attachment{Legacy: true, Index: 6, Text: []Block{para(tx("plain *not bold* "), user("U1", "@alice"))}}},
		{Kind: AttachmentBlock, Att: &Attachment{Legacy: true, Index: 7, Kit: true, HasBlocks: true, Title: []Span{tx("App")}, Text: []Block{{Kind: Section, Kit: true, Spans: []Span{tx("app "), st("block", Bold)}}}},
			Children: []Block{{Kind: FileBlock, File: &File{ID: "F1", Name: "n.txt", Mime: "text/plain", URL: "https://files.slack.com/files-pri/T1-F1/n.txt"}}}},
	}
	if len(d.Blocks) != len(want) {
		t.Fatalf("got %d blocks, want %d:\n%s", len(d.Blocks), len(want), dump(d.Blocks))
	}
	for i := range want {
		eq(t, "attachment", d.Blocks[i], want[i])
	}
	eq(t, "attachment plain", PlainText(Doc{Blocks: d.Blocks[:1]}), "pre b\nT & 😄\nbody i\nF1\nv1\nF2\nv2")
}

func testSharedMessage(t *testing.T) {
	d := doc(t, `{"ts":"1.0","text":"look","attachments":[
		{"is_share":true,"author_name":"alice","author_icon":"https://i.test/al.png","author_link":"https://ws.slack.com/team/U1",
		 "channel_id":"C1","from_url":"https://ws.slack.com/archives/C1/p1700000000000100","ts":"1700000000.000100",
		 "text":"ignored when blocks exist",
		 "message_blocks":[{"message":{"blocks":[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"shared text"}]}]}]}}]},
		{"is_msg_unfurl":true,"author_subname":"bob","channel_id":"C2","channel_name":"random","text":"unfurled *msg*",
		 "files":[{"id":"F1","mode":"tombstone"}]}
	]}`)
	want := []Block{
		para(tx("look")),
		{Kind: AttachmentBlock, Att: &Attachment{Legacy: true, IsShare: true, AuthorName: "alice", AuthorIcon: "https://i.test/al.png", AuthorLink: "https://ws.slack.com/team/U1",
			ShareChannel: "general", ShareChannelID: "C1", FromURL: "https://ws.slack.com/archives/C1/p1700000000000100", TS: 1700000000,
			MsgTS: "1700000000.000100", // the shared message's ts as sent (plugins key on it)
			Text:  []Block{para(tx("shared text"))}}},
		{Kind: AttachmentBlock, Att: &Attachment{Legacy: true, Index: 1, IsShare: true, MsgCard: true, AuthorName: "bob", ShareChannel: "random", ShareChannelID: "C2",
			Text:    []Block{para(tx("unfurled "), st("msg", Bold))},
			Context: []Span{tx("Posted in "), {Kind: Channel, Text: "random", ID: "C2"}}},
			Children: []Block{tombstone("This file was deleted.")}},
	}
	eq(t, "share", d.Blocks, want)
	eq(t, "share plain", PlainText(d), "look\nalice\nshared text\nbob\nunfurled msg\nThis file was deleted.")
}

// huddle_thread messages are HuddleMsgText: getHuddleMsgText's sentence
// (dbqw) in place of the text, the room for the Join Huddle button.
func testHuddle(t *testing.T) {
	d := doc(t, `{"ts":"1.0","subtype":"huddle_thread","text":"A huddle happened","room":{"id":"R1","date_start":1700000000,"date_end":1700000600,
		"has_ended":true,"participants":[],"participant_history":["U1","USELF"],"channels":["C1"]}}`)
	if len(d.Blocks) != 1 || d.Blocks[0].Att == nil || d.Blocks[0].Att.Huddle == nil {
		t.Fatalf("blocks %+v", d.Blocks)
	}
	a := d.Blocks[0].Att
	eq(t, "ended, you were in it", a.Text, []Block{para(tx("You and alice were in the huddle for 10m."))})
	if h := a.Huddle; h.Live || h.Joinable || h.ID != "R1" || h.Channel != "C1" {
		t.Fatalf("room %+v", h)
	}

	live := doc(t, `{"ts":"1.0","subtype":"huddle_thread","text":"","room":{"id":"R1","date_start":1700000000,"participants":["U1"],"participant_history":["U1"]}}`)
	eq(t, "live, not in it", live.Blocks[0].Att.Text, []Block{para(tx("alice is already there."))})
	if h := live.Blocks[0].Att.Huddle; !h.Live || !h.Joinable {
		t.Fatalf("live room %+v", h)
	}
}

// The sentence for each of getHuddleMsgText's cases, and both groups of
// system_messages_redesign_m1.
func testHuddleMsgTextCases(t *testing.T) {
	now := time.Unix(1700003900, 0)
	room := func(js string) *HuddleRoom {
		h, ok := ParseHuddleRoom(json.RawMessage(js))
		if !ok {
			t.Fatalf("parse %s", js)
		}
		return h
	}
	text := func(h *HuddleRoom, o HuddleTextOpts) string {
		var b strings.Builder
		for _, s := range HuddleMsgText(R, h, o, now) {
			b.WriteString(s.Text)
		}
		return b.String()
	}
	five := room(`{"id":"R","date_start":1700000000,"participants":["U1","U2","U3","U4","U5"],"participant_history":["U1","U2","U3","U4","U5"]}`)
	for _, c := range []struct {
		h    *HuddleRoom
		o    HuddleTextOpts
		want string
	}{
		{five, HuddleTextOpts{}, "alice and 4 others are already there."},
		{five, HuddleTextOpts{Redesign: true}, "alice, bob, and 3 others are already there."},
		{room(`{"id":"R","participants":["U1","U2"],"participant_history":["U1","U2"]}`), HuddleTextOpts{}, "alice and bob are already there."},
		{room(`{"id":"R","participants":["U1"]}`), HuddleTextOpts{IM: true}, ""}, // a DM: no "already there"
		{room(`{"id":"R","participants":["USELF"],"participant_history":["USELF"]}`), HuddleTextOpts{}, "You’re the only one here. Enjoy the tranquility, or invite someone."},
		{room(`{"id":"R","participants":["USELF"],"participant_history":["USELF"]}`), HuddleTextOpts{Redesign: true}, "Enjoy the tranquility, or invite someone."},
		{room(`{"id":"R","participants":["USELF"],"participant_history":["USELF"]}`), HuddleTextOpts{IM: true, Partner: "U1"}, "alice has received a notification to join"},
		{room(`{"id":"R","participants":["USELF","U1"],"participant_history":["USELF","U1"]}`), HuddleTextOpts{}, "alice is here too."},
		{room(`{"id":"R","date_start":1700000000,"date_end":1700003900,"has_ended":true,"participant_history":["USELF"]}`), HuddleTextOpts{}, "You were in the huddle by yourself for 1h 5m. A nice, meditative session :tea:"},
		{room(`{"id":"R","date_start":1700000000,"date_end":1700000120,"has_ended":true,"participant_history":["USELF","U1","U2","U3"]}`), HuddleTextOpts{}, "You, alice, and 2 others were in the huddle for 2m."},
		{room(`{"id":"R","date_start":1700000000,"date_end":1700000120,"has_ended":true,"participant_history":["USELF","U1","U2","U3"]}`), HuddleTextOpts{Redesign: true}, "You, alice, bob, and 1 other were in the huddle for 2m."},
		{room(`{"id":"R","date_start":1700000000,"date_end":1700000060,"has_ended":true,"participant_history":["U1","U2"]}`), HuddleTextOpts{}, "alice and bob were in the huddle for 1m."},
	} {
		if got := text(c.h, c.o); got != c.want {
			t.Errorf("%+v %+v:\n got %q\nwant %q", c.h, c.o, got, c.want)
		}
	}
}

func testPlainText(t *testing.T) {
	cases := []struct{ in, want string }{
		{"hi *b* <@U1>\n&gt; q\n```code```", "hi b @alice\n> q\ncode"},
		{"<https://x.test|label> :smile: :parrot:", "label 😄 :parrot:"},
		{"<!here> <#C1> <!subteam^S1>", "@here #general @design"},
		{"a\nb", "a\nb"},
	}
	for _, c := range cases {
		eq(t, c.in, PlainText(Doc{Blocks: FromMrkdwn(R, c.in)}), c.want)
	}
	eq(t, "empty", PlainText(Doc{}), "")
	eq(t, "tombstone", PlainText(Doc{Blocks: []Block{tombstone("This message was deleted.")}}), "This message was deleted.")
}

// Images Slack draws inline (fileIsImage, 2HRR: image/* with thumb_360 or
// thumb_360_gif, a HEIC/HEIF with thumb_800, or a Salesforce file): a
// small screenshot with thumbs only up to thumb_360 (the shape of a real
// 223px paste), a wide short one whose thumb_360 is 44px tall, a GIF with
// only its animated thumb_360_gif, a HEIC with thumb_800. Ones without
// thumb_360 are file cards in Slack (getFileType "generic"): only the
// small thumbs, no thumbs at all, and the shape Slack sends for a
// 828×25208 phone screenshot (no thumb_*, no original_w/h). An upload
// Slack hasn't processed yet (no mimetype or filetype) isn't an image.
func testImageFileThumbs(t *testing.T) {
	cases := []struct {
		name, js   string
		url        string
		w, h       int
		notAnImage bool
	}{
		{"small paste", `{"id":"F1","name":"image.png","mimetype":"image/png","filetype":"png","mode":"hosted","file_access":"visible",
			"media_display_type":"unknown","has_rich_preview":false,"is_modified_by_ai":false,"original_w":223,"original_h":150,
			"url_private":"https://files.slack.com/F1/image.png","thumb_64":"https://files.slack.com/F1/64.png","thumb_80":"https://files.slack.com/F1/80.png",
			"thumb_160":"https://files.slack.com/F1/160.png","thumb_360":"https://files.slack.com/F1/360.png","thumb_360_w":223,"thumb_360_h":150,
			"thumb_tiny":"AwAe"}`, "https://files.slack.com/F1/360.png", 223, 150, false},
		{"wide short", `{"id":"F2","name":"image.png","mimetype":"image/png","filetype":"png","mode":"hosted","original_w":1022,"original_h":125,
			"url_private":"https://files.slack.com/F2/image.png","thumb_160":"https://files.slack.com/F2/160.png",
			"thumb_360":"https://files.slack.com/F2/360.png","thumb_360_w":360,"thumb_360_h":44}`, "https://files.slack.com/F2/360.png", 360, 44, false},
		{"only the animated thumb_360_gif", `{"id":"F6","name":"a.gif","mimetype":"image/gif","filetype":"gif","mode":"hosted","original_w":300,"original_h":200,
			"url_private":"https://files.slack.com/F6/a.gif","thumb_360_gif":"https://files.slack.com/F6/360.gif"}`, "https://files.slack.com/F6/360.gif", 300, 200, false},
		{"HEIC with thumb_800", `{"id":"F7","name":"IMG_1.HEIC","mimetype":"image/heic","filetype":"heic","mode":"hosted","original_w":3024,"original_h":4032,
			"url_private":"https://files.slack.com/F7/IMG_1.HEIC","thumb_800":"https://files.slack.com/F7/800.jpg"}`, "https://files.slack.com/F7/800.jpg", 600, 800, false},
		{"only small thumbs", `{"id":"F3","name":"image.png","mimetype":"image/png","filetype":"png","mode":"hosted","original_w":1022,"original_h":125,
			"thumb_64":"https://files.slack.com/F3/64.png","thumb_160":"https://files.slack.com/F3/160.png"}`, "", 0, 0, true},
		{"no thumbs", `{"id":"F4","name":"image.png","mimetype":"image/png","filetype":"png","mode":"hosted","original_w":90,"original_h":40,
			"url_private":"https://files.slack.com/F4/image.png"}`, "", 0, 0, true},
		{"unthumbed tall screenshot", `{"id":"F8","created":1794683290,"timestamp":1794683290,"mimetype":"image/png","filetype":"png","pretty_type":"PNG",
			"user":"U1","editable":false,"size":3272505,"mode":"hosted","is_external":false,"external_type":"","is_public":true,"public_url_shared":false,
			"display_as_bot":false,"username":"","name":"IMG_0001.png","title":"IMG_0001","is_modified_by_ai":false,
			"url_private":"https://files.slack.com/files-pri/T1-F8/img_0001.png","url_private_download":"https://files.slack.com/files-pri/T1-F8/download/img_0001.png",
			"media_display_type":"unknown","permalink":"https://ws.slack.com/files/U1/F8/img_0001.png","is_starred":false,"skipped_shares":true,
			"has_rich_preview":false,"file_access":"visible"}`, "", 0, 0, true},
		{"unprocessed upload", `{"id":"F5","name":"image.png","title":"image.png","mimetype":"","filetype":"","pretty_type":"","size":0,"mode":"hosted",
			"media_display_type":"unknown","file_access":"visible","url_private":"https://files.slack.com/F5/image.png"}`, "", 0, 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := doc(t, `{"ts":"1.0","text":"","upload":true,"files":[`+tc.js+`]}`)
			if len(d.Blocks) != 1 || d.Blocks[0].File == nil {
				t.Fatalf("blocks %+v", d.Blocks)
			}
			f := d.Blocks[0].File
			if tc.notAnImage {
				// a file card: no inline image, nothing for a plugin's
				// thumb_360 (messages/slack.go)
				if f.IsImage || f.Thumb != nil || f.Still != nil {
					t.Errorf("not an image in Slack, but IsImage %v thumb %+v still %+v", f.IsImage, f.Thumb, f.Still)
				}
				if tc.name == "unthumbed tall screenshot" && (f.URL == "" || f.Permalink == "" || f.PrettyType != "PNG" || f.Size != 3272505) {
					t.Errorf("the card lost its file: %+v", f)
				}
				return
			}
			if !f.IsImage || f.Thumb == nil {
				t.Fatalf("not an inline image: %+v", f)
			}
			if f.Thumb.URL != tc.url || f.Thumb.W != tc.w || f.Thumb.H != tc.h {
				t.Errorf("thumb %s %dx%d, want %s %dx%d", f.Thumb.URL, f.Thumb.W, f.Thumb.H, tc.url, tc.w, tc.h)
			}
		})
	}
}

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
func testMessageSlugLabelReadsTheMessage(t *testing.T) {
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

// The shape of an agent's "thinking" message (types only, synthetic
// text): a plan with a string title and tasks whose details/output are
// rich_text. Before agent.go the string title failed the whole blocks
// array and the message showed its text fallback.
func TestAgentPlanBlock(t *testing.T) {
	d := blocksMsg(t, `[{"type":"plan","block_id":"p1","title":"Thinking completed","tasks":[
		{"task_id":"t1","title":"Read","status":"complete","details":{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"d"}]}]}},
		{"task_id":"t2","title":"Write","status":"complete","output":{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"o","style":{"bold":true}}]}]}}]}]`)
	if len(d.Blocks) != 1 || d.Blocks[0].Kind != Agent {
		t.Fatalf("blocks = %+v", d.Blocks)
	}
	b := d.Blocks[0]
	if len(b.Buttons) != 1 || b.Buttons[0].Kind != "plan" || b.Buttons[0].BlockID != "p1" || b.Buttons[0].Style != AgentFirst {
		t.Errorf("button = %+v", b.Buttons)
	}
	if got := SpansText(b.Spans); got != "Thinking completed" {
		t.Errorf("fallback %q", got)
	}
}

// An untitled plan falls back to Slack's getPlanTitle: the last
// in-progress task, else the last titled one.
func TestAgentPlanTitleFallback(t *testing.T) {
	d := blocksMsg(t, `[{"type":"plan","block_id":"p","tasks":[{"task_id":"a","title":"One","status":"in_progress"},{"task_id":"b","title":"Two","status":"pending"}]}]`)
	if got := SpansText(d.Blocks[0].Spans); got != "One" {
		t.Errorf("in-progress title %q", got)
	}
	d = blocksMsg(t, `[{"type":"plan","block_id":"p","tasks":[{"task_id":"a","title":"One","status":"complete"},{"task_id":"b","title":"Two","status":"complete"}]}]`)
	if got := SpansText(d.Blocks[0].Spans); got != "Two" {
		t.Errorf("last title %q", got)
	}
}

// The reply: rich_text, a context line and context_actions with
// feedback_buttons. Every block survives; context_actions is an Agent
// slot that isn't first.
func TestAgentReplyBlocks(t *testing.T) {
	d := blocksMsg(t, `[{"type":"rich_text","block_id":"r","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"hi "},{"type":"emoji","name":"sweat_smile","unicode":"1f605"}]}]},
		{"type":"context","block_id":"c","elements":[{"type":"mrkdwn","text":"_done in 6.6s_","verbatim":false}]},
		{"type":"context_actions","block_id":"f","elements":[{"type":"feedback_buttons","action_id":"fb",
			"positive_button":{"text":{"type":"plain_text","text":"Good","emoji":true},"accessibility_label":"good","value":"up"},
			"negative_button":{"text":{"type":"plain_text","text":"Bad","emoji":true},"accessibility_label":"bad","value":"down"}}]},
		{"type":"task_card","block_id":"k","task_id":"x","title":"Card","status":"error"}]`)
	kinds := []BlockKind{}
	for _, b := range d.Blocks {
		kinds = append(kinds, b.Kind)
	}
	want := []BlockKind{Paragraph, Context, Agent, Agent}
	if len(kinds) != len(want) {
		t.Fatalf("kinds %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("kinds %v, want %v", kinds, want)
		}
	}
	if bt := d.Blocks[2].Buttons[0]; bt.Kind != "context_actions" || bt.BlockID != "f" || bt.Style == AgentFirst {
		t.Errorf("context_actions button %+v", bt)
	}
	if bt := d.Blocks[3].Buttons[0]; bt.Kind != "task_card" || SpansText(d.Blocks[3].Spans) != "Card" {
		t.Errorf("task_card %+v %q", bt, SpansText(d.Blocks[3].Spans))
	}
}

// A bare string where a text object is expected no longer drops the
// message's other blocks.
func TestStringTitleKeepsBlocks(t *testing.T) {
	d := blocksMsg(t, `[{"type":"image","image_url":"https://img.test/a.png","alt_text":"a","title":"plain title"},{"type":"divider"}]`)
	if len(d.Blocks) != 2 || d.Blocks[0].Image == nil || d.Blocks[0].Image.Title != "plain title" {
		t.Fatalf("blocks %+v", d.Blocks)
	}
}

// An agent session request's agent_channel_unfurl attachment (the code
// channel the agent made) is MessageKitAttachments' CodeChannelEntityCard,
// never a legacy attachment of its fallback text: an Agent slot for the
// element host (kind agent_channel_unfurl, the channel), after the
// message's other attachments.
func TestAgentChannelUnfurlCard(t *testing.T) {
	d := FromMessage(R, msg(t, `{"ts":"1763600000.000100","user":"U0SELF0001","text":"<@U0AGENT0001> fix it",
		"blocks":[{"type":"rich_text","block_id":"rq1","elements":[{"type":"rich_text_section","elements":[
			{"type":"user","user_id":"U0AGENT0001"},{"type":"text","text":" fix it"}]}]},
			{"type":"context","block_id":"ctx","elements":[{"type":"mrkdwn","text":"Started a code channel","verbatim":false}]}],
		"attachments":[{"id":1,"fallback":"Code channel","agent_channel_unfurl":{"channel_id":"C0CODE00001","channel_name":"fix-login-redirect",
			"is_private":false,"agent_bot_user_id":"U0AGENT0001","joinable_from_channel_id":"C0AGSESS001"}},
			{"id":2,"fallback":"a link","title":"A link","title_link":"https://example.com/","from_url":"https://example.com/","service_name":"Example"}]}`))
	var kinds []BlockKind
	for _, b := range d.Blocks {
		kinds = append(kinds, b.Kind)
		if b.Kind == AttachmentBlock && b.Att != nil {
			for _, tb := range b.Att.Text {
				if SpansText(tb.Spans) == "Code channel" {
					t.Errorf("the agent_channel_unfurl drew as a legacy attachment of its fallback text")
				}
			}
		}
	}
	last := d.Blocks[len(d.Blocks)-1]
	if last.Kind != Agent || len(last.Buttons) != 1 || last.Buttons[0].Kind != AgentChannelUnfurlKind || last.Buttons[0].BlockID != "C0CODE00001" {
		t.Fatalf("last block %+v, want the code channel's card slot after the link unfurl (kinds %v)", last, kinds)
	}
	if n := len(d.Blocks); n < 2 || d.Blocks[n-2].Kind != AttachmentBlock {
		t.Errorf("the link unfurl should come before the card (kinds %v)", kinds)
	}
}
