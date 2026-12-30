package richtext

import (
	"encoding/json"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/slack"
)

func TestCalls(t *testing.T) {
	t.Run("EventDecode", testEventDecode)
	t.Run("EventDecodeErrors", testEventDecodeErrors)
	t.Run("EventDecodeShapes", testEventDecodeShapes)
	t.Run("EmailTitleEmoji", testEmailTitleEmoji)
}

// A call block draws Slack's PlatformCallSubtype card (boot-shared 9CtN,
// build 846030e1ce97), worded by getCallObjectText from the call the
// block carries (Ero4 convertCallSubtypeBlockForRedux). Synthetic calls.
func TestCallBlock(t *testing.T) {
	now := time.Now().Unix()
	at := func(sec int64) string { return strconv.FormatInt(sec, 10) }
	call := func(v1 string) string {
		return `[{"type":"call","block_id":"c","call_id":"R1","api_decoration_available":false,"call":{"media_backend_type":"platform_call","v1":{` + v1 + `}}}]`
	}
	icons := `"app_icon_urls":{"image_32":"https://call.test/32.png","image_72":"https://call.test/72.png"}`
	ended := func(start, end int64) string {
		return "Ended at " + FormatDate(time.Unix(end, 0), "{time}") + " - Lasted "
	}
	cases := []struct {
		name, blocks string
		want         callView
	}{
		{"ended platform call with a meeting id: no button, no facepile",
			call(`"id":"R1","name":"Standup","app_id":"A1",` + icons + `,"date_start":1700000000,"date_end":1700001500,"display_id":"123-456",` +
				`"join_url":"https://call.test/j","active_participants":[],"all_participants":[],"has_ended":true`),
			callView{Title: "Standup", Status: ended(1700000000, 1700001500) + "25 minutes", Description: "0 people joined",
				MeetingID: "123-456", JoinURL: "https://call.test/j", Icon: "https://call.test/72.png", Ended: true}},
		{"running call with people in it: Join (primary), the facepile, no description",
			call(`"id":"R2","name":"Design review","app_id":"A1",` + icons + `,"date_start":` + at(now-2*3600-5*60-30) +
				`,"join_url":"https://call.test/j2","active_participants":[{"slack_id":"U1"},{"slack_id":"USELF"},` +
				`{"external_id":"x1","display_name":"Guest","avatar_url":"https://call.test/guest.png"}],"all_participants":[]`),
			callView{Title: "Design review", Status: "Started 2 hours and 5 minutes ago", Button: "Join", Primary: true,
				JoinURL: "https://call.test/j2", Icon: "https://call.test/72.png",
				Faces: []string{"U1|alice|", "USELF|me|", "|Guest|https://call.test/guest.png"}}},
		{"running call nobody joined: waiting, Join, no facepile",
			call(`"id":"R3","name":"Zoom meeting","app_id":"A1",` + icons + `,"date_start":` + at(now-30) + `,"join_url":"https://call.test/j3"`),
			callView{Title: "Zoom meeting", Status: "Started a few seconds ago", Description: "Waiting for people to join",
				Button: "Join", Primary: true, JoinURL: "https://call.test/j3", Icon: "https://call.test/72.png"}},
		{"one person in: waiting for others",
			call(`"id":"R4","name":"1:1","app_id":"A1","date_start":` + at(now-3*60-10) + `,"join_url":"https://call.test/j4","active_participants":[{"slack_id":"U1"}]`),
			callView{Title: "1:1", Status: "Started 3 minutes ago", Description: "Waiting for others to join",
				Button: "Join", Primary: true, JoinURL: "https://call.test/j4", Faces: []string{"U1|alice|"}}},
		{"no name, ended after seconds, everyone who joined",
			call(`"id":"R5","app_id":"A00","date_start":1700000000,"date_end":1700000020,"all_participants":[{"slack_id":"U2"}],"active_participants":[]`),
			callView{Title: "Call Ended", Status: ended(1700000000, 1700000020) + "a few seconds", Description: "1 person joined",
				Ended: true, Faces: []string{"U2|@bob|"}}},
		{"long calls name their biggest unit",
			call(`"id":"R6","name":"Hackathon","date_start":1700000000,"date_end":` + at(1700000000+2*86400+3*3600)),
			callView{Title: "Hackathon", Status: ended(1700000000, 1700000000+2*86400+3*3600) + "2 days", Description: "0 people joined", Ended: true}},
		{"scheduled",
			call(`"id":"R7","app_id":"A1","date_start":` + at(now+3*86400)),
			callView{Title: "Scheduled Call", Description: "Waiting for people to join", Button: "Join", Primary: true,
				Status: func() string {
					s := time.Unix(now+3*86400, 0)
					return "Starting on " + s.Format("Mon") + ", " + s.Format("Jan ") + ordinal(s.Day()) + " at " + FormatDate(s, "{time}")
				}()}},
		{"a missed DM call: Call Back (outline), no description",
			call(`"id":"R8","is_dm_call":true,"created_by":"U1","was_missed":true,"date_start":1700000000,"date_end":1700000060,"all_participants":[{"slack_id":"U1"}]`),
			callView{Title: "Missed Call", Status: "You missed this call", Button: "Call Back", Ended: true}},
		{"accepted wins over missed",
			call(`"id":"R9","is_dm_call":true,"created_by":"U1","was_missed":true,"was_accepted":true,"date_start":1700000000,"date_end":1700000060,` +
				`"all_participants":[{"slack_id":"U1"},{"slack_id":"USELF"}]`),
			callView{Title: "Call Ended", Status: ended(1700000000, 1700000060) + "1 minute", Description: "You both joined", Ended: true,
				Faces: []string{"U1|alice|", "USELF|me|"}}},
	}
	for _, c := range cases {
		d := blocksMsg(t, c.blocks)
		got, ok := callOf(*d)
		if !ok {
			t.Errorf("%s: no call card in %s", c.name, dump(d.Blocks))
			continue
		}
		eq(t, c.name, got, c.want)
	}
}

// TestCallGlyph: without an app icon the card draws renderCallIcon's
// font icon (9CtN): phone, phone-flat once the call ended, and for a DM
// call the viewer missed call-missed, declined call-declined (the invite
// response: accepted wins, then reject, then missed).
func TestCallGlyph(t *testing.T) {
	call := func(v1 string) string {
		return `[{"type":"call","call_id":"R1","call":{"v1":{"id":"R1","date_start":1700000000,` + v1 + `}}}]`
	}
	for _, c := range []struct{ name, v1, want string }{
		{"running", `"date_end":0`, "phone"},
		{"ended", `"date_end":1700000600`, "phone-flat"},
		{"a missed DM call", `"date_end":1700000060,"is_dm_call":true,"was_missed":true`, "call-missed"},
		{"a declined DM call", `"date_end":1700000060,"is_dm_call":true,"was_rejected":true`, "call-declined"},
		{"a DM call accepted after all", `"date_end":1700000600,"is_dm_call":true,"was_accepted":true,"was_missed":true`, "phone-flat"},
		{"missed but not a DM call", `"date_end":1700000060,"was_missed":true`, "phone-flat"},
	} {
		if got := callGlyphOf(*blocksMsg(t, call(c.v1))); got != c.want {
			t.Errorf("%s: glyph %q, want %q", c.name, got, c.want)
		}
	}
}

// callOf is the call card a Doc draws (call.go). Tests reach the call
// only through this file, so the red-evidence commit can stub it.

// callView is what a call card shows. Faces are "user id|name|avatar".
type callView struct {
	Title, Status, Description, MeetingID string
	Button, JoinURL, Icon                 string
	Primary, Ended, NoFooter              bool
	Faces                                 []string
}

func callOf(d Doc) (callView, bool) {
	for _, b := range d.Blocks {
		if b.Kind == CallBlock && b.Call != nil {
			c := b.Call
			v := callView{Title: c.Title, Status: c.Status, Description: c.Description, MeetingID: c.MeetingID,
				Button: c.Button, JoinURL: c.JoinURL, Icon: c.Icon, Primary: c.Primary, Ended: c.Ended, NoFooter: c.NoFooter}
			for _, f := range c.Faces {
				v.Faces = append(v.Faces, f.UserID+"|"+f.Name+"|"+f.Avatar)
			}
			return v, true
		}
	}
	return callView{}, false
}

// callGlyphOf is the call card's renderCallIcon glyph ("" without a card).
func callGlyphOf(d Doc) string {
	for _, b := range d.Blocks {
		if b.Kind == CallBlock && b.Call != nil {
			return b.Call.Glyph
		}
	}
	return ""
}

// dmRes is the fake resolver that knows the IM D1 is with U2.
type dmRes struct{ fakeRes }

func (dmRes) DMUser(ch string) (string, bool) {
	if ch == "D1" {
		return "U2", true
	}
	return "", false
}

// TestCallCardEdges: a DM call's wording names the other member
// (getOtherMemberNameInDmCall: the call's D channel's other member); a
// missed or declined DM call with a join_url and its facepile hidden has
// no footer (renderCallFooter returns null); a call whose app icons carry
// a non-string value or whose channels hold an odd scalar still draws
// (Slack never decodes app_icon_urls: the icon is the app's).
func TestCallCardEdges(t *testing.T) {
	call := func(v1 string) string {
		return `{"ts":"1.0","text":"call","blocks":[{"type":"call","block_id":"c","call_id":"R1","call":{"v1":{` + v1 + `}}}]}`
	}
	dm := `"is_dm_call":true,"channels":["D1"],"date_start":1700000000,`
	cases := []struct {
		name, msg string
		check     func(v callView) bool
	}{
		{"the creator's missed DM call names the other member",
			call(`"id":"R5",` + dm + `"created_by":"USELF","was_missed":true,"date_end":1700000060,"all_participants":[{"slack_id":"USELF"}]`),
			func(v callView) bool { return v.Status == "@bob missed this call" }},
		{"the creator's declined DM call names them too",
			call(`"id":"R6",` + dm + `"created_by":"USELF","was_rejected":true,"date_end":1700000060,"all_participants":[{"slack_id":"USELF"}]`),
			func(v callView) bool { return v.Status == "@bob declined this call" }},
		{"a running DM call the viewer started waits for them by name",
			call(`"id":"R7",` + dm + `"created_by":"USELF","active_participants":[{"slack_id":"USELF"}],"join_url":"https://call.test/j7"`),
			func(v callView) bool { return v.Description == "Waiting for @bob to join" }},
		{"the callee's missed DM call with a join_url: no footer",
			call(`"id":"R8",` + dm + `"created_by":"U2","was_missed":true,"date_end":1700000060,"join_url":"https://call.test/j8",` +
				`"all_participants":[{"slack_id":"U2"}]`),
			func(v callView) bool { return v.NoFooter && v.Status == "You missed this call" && v.Faces == nil }},
		{"odd icon and channel values don't fail the card",
			call(`"id":"R9","name":"Standup","app_id":"A1","app_icon_urls":{"image_72":"https://call.test/72.png","is_default":false},` +
				`"channels":["C1",7],"date_start":1700000000,"join_url":"https://call.test/j9"`),
			func(v callView) bool { return v.Title == "Standup" && v.Icon == "https://call.test/72.png" }},
	}
	for _, c := range cases {
		d := FromMessage(dmRes{}, msg(t, c.msg))
		v, ok := callOf(d)
		if !ok || !c.check(v) {
			t.Errorf("%s: %+v (card %v) in %s", c.name, v, ok, dump(d.Blocks))
		}
	}
}

// The review of c38b91b8: an audio file's URL became the aac transcode,
// the player's source, so Download, Open in new tab and the plugins'
// url_private (messages' file objects) fetched the transcode, not the
// upload. URL is the upload's url_private and Download its
// url_private_download, as for every file; the player's source is its
// own field.
func TestAudioFileKeepsItsOriginal(t *testing.T) {
	const (
		orig = "https://files.slack.com/files-pri/T1-F1/standup.mp3"
		dl   = "https://files.slack.com/files-pri/T1-F1/download/standup.mp3"
		aac  = "https://files.slack.com/files-tmb/T1-F1-x/standup_audio.mp4"
	)
	d := doc(t, `{"ts":"1.0","text":"","files":[
		{"id":"F1","name":"standup.mp3","title":"standup.mp3","mimetype":"audio/mpeg","filetype":"mp3","mode":"hosted","size":900000,
		 "url_private":"`+orig+`","url_private_download":"`+dl+`","aac":"`+aac+`","duration_ms":154000}]}`)
	if len(d.Blocks) != 1 || d.Blocks[0].File == nil {
		t.Fatalf("blocks %s", dump(d.Blocks))
	}
	f := d.Blocks[0].File
	if !f.IsAudio {
		t.Fatalf("not an audio file: %+v", f)
	}
	if f.URL != orig || f.Download != dl {
		t.Errorf("URL %q, Download %q: want the upload's %q and %q (the aac %q is only the player's)", f.URL, f.Download, orig, dl, aac)
	}
}

// Synthetic fixtures only.

// eventRes is the test resolver (the viewer is USELF) with pictures.
type eventRes struct{ fakeRes }

func (eventRes) MemberName(id string) (string, bool) { return "", false }
func (eventRes) MemberAvatar(id string) string {
	if id == "U1" || id == "USELF" {
		return "https://avatars.test/" + id + ".png"
	}
	return ""
}

func eventOf(t *testing.T, block string) []Block {
	t.Helper()
	return FromMessage(eventRes{}, msg(t, `{"ts":"1.0","text":"fallback text","blocks":[`+block+`]}`)).Blocks
}

// An event's keys in either spelling (toCamelCaseProps, nested keys too):
// the viewer's answer and role, the accepted guests with the viewer first
// and their pictures, the other answers counted, cancelled and copied.
func testEventDecode(t *testing.T) {
	for _, b := range []string{
		`{"type":"event","block_id":"ev","event_id":"E1","event":{"title":"Standup","start":{"date_time":1700000000},"end":{"date_time":"1700003600"},` +
			`"organizer":{"user_id":"U2"},"attendees":[{"user_id":"U1","rsvp":"accepted"},{"user_id":"USELF","rsvp":"accepted"},{"user_id":"U3","rsvp":"tentative"},` +
			`{"user_id":"U4","rsvp":"declined"},{"user_id":"U5","rsvp":"needs_action"},{"user_id":"U6","rsvp":"needs_action"}],"attendee_count":6,` +
			`"app_type":"gcal","meeting_provider":"zoom","meeting_url":"https://zoom.test/j","web_link":"https://cal.test/e","copies":["USELF"]}}`,
		`{"type":"event","blockId":"ev","eventId":"E1","event":{"title":"Standup","start":{"dateTime":1700000000},"end":{"dateTime":"1700003600"},` +
			`"organizer":{"userId":"U2"},"attendees":[{"userId":"U1","rsvp":"accepted"},{"userId":"USELF","rsvp":"accepted"},{"userId":"U3","rsvp":"tentative"},` +
			`{"userId":"U4","rsvp":"declined"},{"userId":"U5","rsvp":"needs_action"},{"userId":"U6","rsvp":"needs_action"}],"attendeeCount":6,` +
			`"appType":"gcal","meetingProvider":"zoom","meetingUrl":"https://zoom.test/j","webLink":"https://cal.test/e","copies":["USELF"]}}`,
	} {
		bs := eventOf(t, b)
		if len(bs) != 1 || bs[0].Kind != EventBlock || bs[0].Event == nil {
			t.Fatalf("%s: %s", b, dump(bs))
		}
		ev := bs[0].Event
		if ev.ID != "E1" || ev.Title != "Standup" || ev.Start != 1700000000 || ev.End != 1700003600 || ev.AttendeeCount != 6 ||
			ev.AppType != "gcal" || ev.MeetingProvider != "zoom" || ev.MeetingURL != "https://zoom.test/j" || ev.WebLink != "https://cal.test/e" {
			t.Errorf("event %+v", ev)
		}
		if !ev.Attendee || ev.RSVP != "accepted" || ev.Organizer || ev.Cancelled || !ev.Copied {
			t.Errorf("viewer: attendee %v rsvp %q organizer %v cancelled %v copied %v", ev.Attendee, ev.RSVP, ev.Organizer, ev.Cancelled, ev.Copied)
		}
		if len(ev.Accepted) != 2 || ev.Accepted[0].UserID != "USELF" || ev.Accepted[1].UserID != "U1" || ev.Accepted[1].Avatar != "https://avatars.test/U1.png" {
			t.Errorf("accepted %+v: want the viewer first, then U1 with its picture", ev.Accepted)
		}
		if ev.Maybe != 1 || ev.No != 1 || ev.NoReply != 2 {
			t.Errorf("counts maybe %d no %d no reply %d", ev.Maybe, ev.No, ev.NoReply)
		}
	}
	org := eventOf(t, `{"type":"event","event_id":"E2","event":{"title":"1:1","status":"cancelled","start":{"date_time":1},"end":{"date_time":2},"organizer":{"user_id":"USELF"},"attendees":[]}}`)
	if ev := org[0].Event; ev == nil || !ev.Organizer || ev.Attendee || !ev.Cancelled || ev.Copied {
		t.Errorf("organizer's cancelled event: %s", dump(org))
	}
}

// Event draws nothing without an event; the keys its props read first
// (start, end, organizer, attendees) are the block's error line when
// they're missing.
func testEventDecodeErrors(t *testing.T) {
	if bs := eventOf(t, `{"type":"event","event_id":"E1"}`); len(bs) != 0 {
		t.Errorf("no event: %s, want nothing", dump(bs))
	}
	if bs := eventOf(t, `{"type":"event","event":null}`); len(bs) != 0 {
		t.Errorf("a null event: %s, want nothing", dump(bs))
	}
	full := `"start":{"date_time":1},"end":{"date_time":2},"organizer":{"user_id":"U2"},"attendees":[]`
	for _, drop := range []string{`"start":{"date_time":1},`, `"end":{"date_time":2},`, `"organizer":{"user_id":"U2"},`, `,"attendees":[]`} {
		ev := strings.Replace(full, drop, "", 1)
		bs := eventOf(t, `{"type":"event","event":{`+ev+`}}`)
		if len(bs) != 1 || bs[0].Kind != Unsupported {
			t.Errorf("without %s: %s, want the error line", drop, dump(bs))
		}
	}
	if bs := eventOf(t, `{"type":"event","event":{`+full+`,"attendees":"x"}}`); len(bs) != 1 || bs[0].Kind != Unsupported {
		t.Errorf("attendees a string: %s, want the error line", dump(bs))
	}
}

// The shapes 0lYF reads unlike a plain decode: an invalid start is the
// error line (shouldExcludeYear throws), unless the event is cancelled (no
// date then); an invalid end draws, never past; an organizer that's a
// primitive draws; a null attendee is the error line (attendees.find);
// copies has an includes as a list or a string, and none without one.
func testEventDecodeShapes(t *testing.T) {
	ev := func(fields string) []Block {
		return eventOf(t, `{"type":"event","event_id":"E1","event":{"title":"x",`+fields+`}}`)
	}
	const rest = `"organizer":{"user_id":"U2"},"attendees":[]`
	isErr := func(bs []Block) bool { return len(bs) == 1 && bs[0].Kind == Unsupported }
	if bs := ev(`"start":{},"end":{"date_time":2},` + rest); !isErr(bs) {
		t.Errorf("no start time: %s, want the error line", dump(bs))
	}
	if bs := ev(`"status":"cancelled","start":{},"end":{"date_time":2},` + rest); len(bs) != 1 || bs[0].Kind != EventBlock {
		t.Errorf("a cancelled event without a start time: %s, want the card", dump(bs))
	}
	if bs := ev(`"start":{"date_time":1},"end":{},` + rest); len(bs) != 1 || bs[0].Event == nil || !bs[0].Event.NoEnd {
		t.Errorf("no end time: %s, want the card with NoEnd", dump(bs))
	}
	if bs := ev(`"start":{"date_time":1},"end":{"date_time":2},"organizer":7,"attendees":[]`); len(bs) != 1 || bs[0].Kind != EventBlock {
		t.Errorf("a primitive organizer: %s, want the card", dump(bs))
	}
	if bs := ev(`"start":{"date_time":1},"end":{"date_time":2},"organizer":null,"attendees":[]`); !isErr(bs) {
		t.Errorf("a null organizer: %s, want the error line", dump(bs))
	}
	if bs := ev(`"start":{"date_time":1},"end":{"date_time":2},"organizer":{"user_id":"U2"},"attendees":[null]`); !isErr(bs) {
		t.Errorf("a null attendee: %s, want the error line", dump(bs))
	}
	if bs := ev(`"start":{"date_time":1},"end":{"date_time":2},"organizer":{"user_id":"U2"},"attendees":[7,{"user_id":"U3","rsvp":"declined"}]`); len(bs) != 1 || bs[0].Event == nil || bs[0].Event.No != 1 {
		t.Errorf("a primitive attendee: %s, want it skipped", dump(bs))
	}
	for _, c := range []struct {
		copies     string
		ok, copied bool
	}{
		{`,"copies":["USELF"]`, true, true},
		{`,"copies":"xUSELFx"`, true, true}, // String.prototype.includes
		{`,"copies":[]`, true, false},
		{``, false, false},
		{`,"copies":null`, false, false},
		{`,"copies":7`, false, false},
	} {
		bs := ev(`"start":{"date_time":1},"end":{"date_time":2},` + rest + c.copies)
		if len(bs) != 1 || bs[0].Event == nil || bs[0].Event.CopiesOK != c.ok || bs[0].Event.Copied != c.copied {
			t.Errorf("copies %q: %s, want ok %v copied %v", c.copies, dump(bs), c.ok, c.copied)
		}
	}
}

// An email file decodes into Email (Slack's shape, read from Hack Club's
// on 2026-11-18), its recipients named: a member by their name, a
// channel id with no address (the email went to a channel's address) by
// the channel's; the DMARC check and the attachments kept. A file of
// another mode with fields of the same names in other shapes still
// decodes.
func TestEmailFields(t *testing.T) {
	raw := `{"type":"message","ts":"1762800000.000200","user":"USLACKBOT","bot_id":"B0FAKEMAIL","upload":true,"files":[
	{"id":"F0E","mode":"email","filetype":"email","pretty_type":"Email","mimetype":"text/html","title":"Hi","subject":"Hi",
	 "from":[{"address":"a@x.example","name":"A","original":"A <a@x.example>","slack_user_id":"U1"}],
	 "to":[{"address":"","name":"C0EMAIL0001","original":"inbox"}],
	 "cc":[{"address":"c@x.example","name":"","original":"c@x.example"}],
	 "plain_text":"hello","preview":"<p>hello</p>","preview_plain_text":"hello","timestamp":1762799990,
	 "email_security":{"has_valid_dmarc":false},"app_id":"A0E","bot_id":"B0E",
	 "attachments":[{"filename":"a.pdf","size":10,"mimetype":"application/pdf","url":"https://files.slack.com/a.pdf","metadata":null,"slack_file_id":"F0A"}],
	 "original_attachment_count":1},
	{"id":"F0O","mode":"hosted","filetype":"text","title":"notes.txt","from":"nobody","to":7,"attachments":"none","headers":[1]}]}`
	var m slack.Message
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("decode: %v", err)
	}
	d := FromMessage(testNames{}, &m)
	var files []*File
	for _, b := range d.Blocks {
		if b.Kind == FileBlock {
			files = append(files, b.File)
		}
	}
	if len(files) != 2 {
		t.Fatalf("%d files", len(files))
	}
	e := files[0].Email
	if e == nil {
		t.Fatal("no Email on the email file")
	}
	if len(e.From) != 1 || e.From[0].Name != "Ann" || e.From[0].UserID != "U1" || e.From[0].Address != "a@x.example" {
		t.Errorf("from %+v, want the member's name", e.From)
	}
	if len(e.To) != 1 || e.To[0].Name != "#inbox" {
		t.Errorf("to %+v, want the channel's name", e.To)
	}
	if len(e.Cc) != 1 || e.Cc[0].Address != "c@x.example" {
		t.Errorf("cc %+v", e.Cc)
	}
	if !e.Unverified || e.Subject != "Hi" || e.PlainText != "hello" || e.HTML != "<p>hello</p>" || e.Timestamp != 1762799990 || e.AppID != "A0E" {
		t.Errorf("email %+v", e)
	}
	if len(e.Attachments) != 1 || e.Attachments[0].FileID != "F0A" || e.Attachments[0].Name != "a.pdf" || e.Attachments[0].Size != 10 {
		t.Errorf("attachments %+v", e.Attachments)
	}
	if files[1].Email != nil {
		t.Errorf("a hosted file got an Email: %+v", files[1].Email)
	}
}

type testNames struct{}

func (testNames) UserName(id string) string { return "@" + id }
func (testNames) ChannelName(id string) string {
	if id == "C0EMAIL0001" {
		return "#inbox"
	}
	return id
}
func (testNames) UsergroupName(id string) string { return id }
func (testNames) Emoji(string) (string, string, bool) {
	return "", "", false
}
func (testNames) SelfID() string { return "U0" }
func (testNames) MemberName(id string) (string, bool) {
	if id == "U1" {
		return "Ann", true
	}
	return "", false
}
func (testNames) MemberAvatar(string) string { return "" }

func blockTexts(bs []Block) []string {
	var out []string
	for _, b := range bs {
		var s strings.Builder
		write := func(sp []Span) {
			for _, x := range sp {
				if x.Kind == Break {
					s.WriteString("|")
					continue
				}
				s.WriteString(x.Text)
			}
		}
		write(b.Spans)
		for i, it := range b.Items {
			if i > 0 {
				s.WriteString(" / ")
			}
			write(it)
		}
		out = append(out, s.String())
	}
	return out
}

// An email's HTML as blocks: paragraphs and divs, breaks, headings in
// bold, links (http(s) and mailto only), lists, a table's cells on one
// line, quotes and preformatted text; whitespace collapsed; head, style,
// script and hidden parts dropped.
func TestEmailBlocks(t *testing.T) {
	src := `<html><head><title>T</title><style>p{color:red}</style><script>alert(1)</script></head><body>
	<h1>Weekly   Build</h1>
	<p>Hello <b>makers</b>,
	   read the <a href="https://example.com/n">notes</a> or <a href="javascript:alert(1)">this</a>.<br>Bye</p>
	<ul><li>One</li><li>Two <i>more</i></li></ul>
	<table><tr><td>Builds</td><td>42</td></tr><tr><td>Reviews</td><td>17</td></tr></table>
	<div style="display: none">hidden</div><span hidden>also hidden</span>
	<blockquote>quoted</blockquote><pre>a  b
c</pre><div>last</div></body></html>`
	bs := EmailBlocks(src)
	got := blockTexts(bs)
	want := []string{"Weekly Build", "Hello makers, read the notes or this.|Bye", "One / Two more", "Builds  42", "Reviews  17", "quoted", "a  b|c", "last"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("blocks:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if bs[0].Spans[0].Style&Bold == 0 {
		t.Error("the heading isn't bold")
	}
	if bs[2].Kind != List || bs[5].Kind != Quote || bs[6].Kind != Preformatted {
		t.Errorf("kinds %v %v %v", bs[2].Kind, bs[5].Kind, bs[6].Kind)
	}
	var links []string
	for _, sp := range bs[1].Spans {
		if sp.Kind == Link {
			links = append(links, sp.Text+"="+sp.URL)
		}
		if sp.Text == "makers" && sp.Style&Bold == 0 {
			t.Error("<b> isn't bold")
		}
	}
	if strings.Join(links, ",") != "notes=https://example.com/n" {
		t.Errorf("links %q (a javascript: link must stay text)", links)
	}
	// untrusted: nesting past the cap and an endless body stop, they don't hang
	deep := strings.Repeat("<div>", 5000) + "x" + strings.Repeat("</div>", 5000)
	if bs := EmailBlocks(deep); len(blockTexts(bs)) != 1 || blockTexts(bs)[0] != "x" {
		t.Errorf("deep nesting: %q", blockTexts(bs))
	}
	if bs := EmailBlocks(strings.Repeat("<p>word</p>", 100000)); len(bs) > emailMaxBlocks+1 {
		t.Errorf("%d blocks past the cap", len(bs))
	}
}

type emojiNames struct{ testNames }

func (emojiNames) Emoji(name string) (string, string, bool) {
	if name == "star" || name == "acme-party" {
		return "https://emoji.example/" + name + ".png", "", true
	}
	return "", "", false
}

// An email's title draws its :shortcode: emoji, standard and custom.
func testEmailTitleEmoji(t *testing.T) {
	f := &slack.File{ID: "F0E", Mode: "email", Filetype: "email", Title: "Acme :star: news :acme-party: :nope:", Subject: "x"}
	e := EmailFile(f, emojiNames{}).Email
	var got []string
	for _, sp := range e.Title {
		if sp.Kind == Emoji {
			got = append(got, sp.ID)
		}
	}
	if strings.Join(got, ",") != "star,acme-party" {
		t.Errorf("title emoji %v", got)
	}
	f.Title = "Plain title"
	if s := EmailFile(f, emojiNames{}).Email.Title; s != nil {
		t.Errorf("a title without emoji got spans: %+v", s)
	}
}

// emailWork is what one EmailBlocks call allocated and took.
func emailWork(src string) (alloc uint64, took time.Duration, out []Block) {
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	t0 := time.Now()
	out = EmailBlocks(src)
	took = time.Since(t0)
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc, took, out
}

// emailParts counts what blocks hold: spans (breaks included) and list
// items, and their text.
func emailParts(bs []Block) (spans, items int, text string) {
	var b strings.Builder
	for _, bl := range bs {
		spans += len(bl.Spans)
		for _, sp := range bl.Spans {
			b.WriteString(sp.Text)
		}
		items += len(bl.Items)
		for _, it := range bl.Items {
			spans += len(it)
			for _, sp := range it {
				b.WriteString(sp.Text)
			}
		}
		b.WriteByte('\n')
	}
	return spans, items, b.String()
}

// TestEmailBlocksBounded (karim-1118's review): an email's HTML costs work
// in proportion to its size whatever it repeats. 70k same-look runs in one
// paragraph merge into one span without copying the paragraph each time
// (a quadratic merge allocated about 2.5 GB for this 1 MB), and line
// breaks and list items count toward the output's caps like text does
// (250k <br> or 200k <li> built a span or an item each).
func TestEmailBlocksBounded(t *testing.T) {
	for _, c := range []struct {
		name string
		src  string
	}{
		{"same-look runs", "<p>" + strings.Repeat("<span>x</span>", 70000) + "</p>"},
		{"line breaks", strings.Repeat("x<br>", 200000)},
		{"preformatted newlines", "<pre>" + strings.Repeat("x\n", 500000) + "</pre>"},
		{"list items", "<ul>" + strings.Repeat("<li>x", 200000) + "</ul>"},
	} {
		alloc, took, out := emailWork(c.src)
		spans, items, text := emailParts(out)
		t.Logf("%s (%d bytes): %d blocks, %d spans, %d items, %d bytes of text; allocated %d MB in %s",
			c.name, len(c.src), len(out), spans, items, len(text), alloc>>20, took.Round(time.Millisecond))
		if alloc > 256<<20 {
			t.Errorf("%s: EmailBlocks allocated %d MB for %d bytes of HTML; want work in proportion to the input", c.name, alloc>>20, len(c.src))
		}
		if spans+items > 120000 {
			t.Errorf("%s: %d spans and %d list items; want them capped like the text (the parts count toward the caps)", c.name, spans, items)
		}
		if took > 3*time.Second {
			t.Errorf("%s: EmailBlocks took %s", c.name, took)
		}
	}
	_, _, out := emailWork("<p>" + strings.Repeat("<span>x</span>", 70000) + "</p>")
	if len(out) != 1 || len(out[0].Spans) != 1 || out[0].Spans[0].Text != strings.Repeat("x", 70000) {
		spans, _, _ := emailParts(out)
		t.Errorf("70k same-look runs: %d blocks, %d spans; want one paragraph of one span", len(out), spans)
	}
}

// TestEmailBlocksDeepNesting: past the open-element cap the converter
// still leaves out what an email hides (a style sheet's text never shows),
// and unclosed paragraphs and list items end where HTML ends them (a <p>
// ends the <p> before it), so they never pile up to the cap.
func TestEmailBlocksDeepNesting(t *testing.T) {
	_, _, text := emailParts(EmailBlocks(strings.Repeat("<div>", 300) + "<style>.x{color:red}</style><script>var tracking=1</script><p>visible</p>"))
	if strings.Contains(text, "color:red") || strings.Contains(text, "tracking") {
		t.Errorf("300 levels deep, a style sheet's or a script's text shows: %q", text)
	}
	if !strings.Contains(text, "visible") {
		t.Errorf("300 levels deep, the text after them is gone: %q", text)
	}
	paras := EmailBlocks(strings.Repeat("<p>a paragraph", 300))
	if len(paras) != 300 {
		t.Errorf("300 unclosed <p>: %d blocks, want 300 paragraphs", len(paras))
	}
	list := EmailBlocks("<ul>" + strings.Repeat("<li>an item", 300) + "</ul><p>after the list</p>")
	if len(list) != 2 || len(list[0].Items) != 300 {
		n := 0
		if len(list) > 0 {
			n = len(list[0].Items)
		}
		t.Errorf("300 unclosed <li>: %d blocks, %d items; want a list of 300 and the paragraph after it", len(list), n)
	}
}

// TestEmailBlocksLinksAndHead: a link's scheme is matched in any case, as
// a browser matches it (HTTPS://… stays a link), and a <head> that's never
// closed ends where the body starts.
func TestEmailBlocksLinksAndHead(t *testing.T) {
	out := EmailBlocks(`<p>see <a href="HTTPS://example.com/Upper">the upper link</a> and <a href="Mailto:someone@example.com">mail</a></p>`)
	var urls []string
	for _, b := range out {
		for _, sp := range b.Spans {
			if sp.Kind == Link {
				urls = append(urls, sp.URL)
			}
		}
	}
	if len(urls) != 2 || urls[0] != "HTTPS://example.com/Upper" || urls[1] != "Mailto:someone@example.com" {
		t.Errorf("links in upper case: %q, want both kept", urls)
	}
	_, _, text := emailParts(EmailBlocks(`<html><head><title>a title</title><body><p>the body's text</p></body></html>`))
	if !strings.Contains(text, "the body's text") || strings.Contains(text, "a title") {
		t.Errorf("an unclosed <head>: %q, want the body's text and no title", text)
	}
}
