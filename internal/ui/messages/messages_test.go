package messages

import (
	"image"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

// nilHost is a Host without a core (synthetic data only).
type nilHost struct{}

func (nilHost) Core() *core.App                           { return nil }
func (nilHost) Theme() *theme.Theme                       { return nil }
func (nilHost) Images() *imgcache.Cache                   { return nil }
func (nilHost) Invalidate()                               {}
func (nilHost) Navigate(string)                           {}
func (nilHost) OpenThread(string, string)                 {}
func (nilHost) CloseSecondary()                           {}
func (nilHost) ShowOverlay(popups.Overlay)                {}
func (nilHost) OpenEmojiPicker(image.Point, func(string)) {}
func (nilHost) OpenProfile(image.Point, string)           {}
func (nilHost) OpenMessageMenu(image.Point, core.Message) {}
func (nilHost) OpenLightbox(richtext.Image, core.Message) {}
func (nilHost) Toast(string)                              {}

func msg(ts, user, subtype string) entry {
	return entry{m: core.Message{TS: ts, User: user, Subtype: subtype, System: subtype != "", Channel: "C1"}, rev: 1}
}

func TestJoinRollup(t *testing.T) {
	base := time.Date(2026, 11, 6, 10, 0, 0, 0, time.Local).Unix()
	ts := func(sec int64) string { return itoa(int(base+sec)) + ".000100" }
	s := &listState{rows: map[string]*row{}}
	s.snap.loaded = true
	s.snap.msgs = []entry{
		msg(ts(0), "U1", ""),
		msg(ts(10), "U2", "channel_join"),
		msg(ts(20), "U3", "channel_join"),
		msg(ts(30), "U4", "channel_join"),
		msg(ts(40), "U5", "channel_join"),
		msg(ts(50), "U6", "channel_leave"),
		msg(ts(60), "U1", ""),
	}
	s.build(nilHost{}, time.Unix(base+100, 0))
	var kinds []string
	var group *item
	for i := range s.items {
		it := &s.items[i]
		switch {
		case it.kind == itMsg && len(it.group) > 0:
			kinds = append(kinds, "group")
			group = it
		case it.kind == itMsg:
			kinds = append(kinds, "msg")
		default:
			kinds = append(kinds, "other")
		}
	}
	// intro, day, msg, [4 joins], leave (single), msg, the bottom spacer
	want := "other other msg group msg msg other"
	if got := strings.Join(kinds, " "); got != want {
		t.Fatalf("items %q, want %q", got, want)
	}
	if len(group.group) != 4 || !group.header {
		t.Fatalf("group %+v", group)
	}
	e := s.groupEntry(nilHost{}, group.group)
	txt := richtext.SpansText(e.m.Doc.Blocks[0].Spans)
	if txt != "@U2, @U3 and 2 others have joined the channel" {
		t.Errorf("summary %q", txt)
	}
	e2 := s.groupEntry(nilHost{}, group.group[:2])
	if got := richtext.SpansText(e2.m.Doc.Blocks[0].Spans); got != "@U2 and @U3 have joined the channel" {
		t.Errorf("two-user summary %q", got)
	}
}

func TestJoinRollupAcrossDays(t *testing.T) {
	day := func(d int) string {
		tm := time.Date(2026, 6, d, 14, 0, 0, 0, time.Local).Unix()
		return itoa(int(tm)) + ".000100"
	}
	dayMsg := func(d int, sec int64) string {
		tm := time.Date(2026, 6, d, 14, 0, 0, 0, time.Local).Unix() + sec
		return itoa(int(tm)) + ".000100"
	}
	s := &listState{rows: map[string]*row{}}
	s.snap.loaded = true
	s.snap.msgs = []entry{
		msg(day(1), "U1", "channel_join"),
		msg(day(4), "U2", "channel_join"),
		msg(day(9), "U3", "channel_join"),
		msg(day(12), "U4", "channel_join"),
		msg(dayMsg(12, 300), "U4", ""),
	}
	s.build(nilHost{}, time.Date(2026, 6, 20, 12, 0, 0, 0, time.Local))
	var days, groups, plain int
	for _, it := range s.items {
		switch {
		case it.kind == itDay:
			days++
		case it.kind == itMsg && len(it.group) > 0:
			groups++
			if len(it.group) != 4 {
				t.Errorf("group len = %d, want 4", len(it.group))
			}
		case it.kind == itMsg:
			plain++
		}
	}
	// Day 1 (for the rolled-up joins) and Day 12 (for the regular message);
	// no intermediate day dividers for days 4 and 9.
	if days != 2 || groups != 1 || plain != 1 {
		t.Fatalf("got days=%d groups=%d plain=%d, want 2 1 1", days, groups, plain)
	}
}

// The reply bar under a thread's root.
func TestReplyBar(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"last reply", testReplyBarLastReply},
		{"faces", testReplyBarFaces},
		{"unread mark", testReplyBarUnreadMark},
		{"bot identity", testReplyBarBotIdentity},
		{"link", testReplyBarLinkLikeSlack},
		{"drafts", testReplyBarDraftsLikeSlack},
	} {
		t.Run(c.name, c.run)
	}
}

// The reply bar's last reply (getThreadLatestReplyText over Slack's
// toTimeAgo, en-US): today by the clock, else rounded relative times;
// one reply drops "Last reply".
func testReplyBarLastReply(t *testing.T) {
	now := time.Date(2026, 11, 6, 15, 30, 0, 0, time.Local)
	ts := func(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) + ".000100" }
	cases := []struct {
		at    time.Time
		count int
		want  string
	}{
		{time.Date(2026, 11, 6, 15, 23, 0, 0, time.Local), 4, "Last reply today at 3:23 PM"},
		{time.Date(2026, 11, 6, 9, 5, 0, 0, time.Local), 1, "Today at 9:05 AM"},
		{time.Date(2026, 11, 5, 23, 5, 0, 0, time.Local), 2, "Last reply 16 hours ago"},
		{time.Date(2026, 11, 5, 9, 5, 0, 0, time.Local), 2, "Last reply 1 day ago"},
		{time.Date(2026, 11, 5, 9, 5, 0, 0, time.Local), 1, "1 day ago"},
		{time.Date(2026, 11, 1, 9, 5, 0, 0, time.Local), 3, "Last reply 5 days ago"},
		{time.Date(2026, 10, 20, 9, 5, 0, 0, time.Local), 3, "Last reply 17 days ago"},
		{time.Date(2026, 10, 1, 9, 5, 0, 0, time.Local), 3, "Last reply 1 month ago"},
		{time.Date(2026, 8, 1, 9, 5, 0, 0, time.Local), 3, "Last reply 3 months ago"},
		{time.Date(2025, 8, 1, 9, 5, 0, 0, time.Local), 3, "Last reply 1 year ago"},
		{time.Date(2024, 8, 1, 9, 5, 0, 0, time.Local), 3, "Last reply 2 years ago"},
	}
	for _, c := range cases {
		if got := lastReply(tsTime(ts(c.at)), now, c.count); got != c.want {
			t.Errorf("%v, %d replies: %q, want %q", c.at, c.count, got, c.want)
		}
	}
}

// renderFaces: up to five faces; past five, four and a fifth with "+N".
func testReplyBarFaces(t *testing.T) {
	f, n := replyBarFaces([]string{"U1", "B00", "U2", "U3"}, 0)
	if len(f) != 3 || n != 0 {
		t.Errorf("faces %v +%d, want three, no overlay", f, n)
	}
	f, n = replyBarFaces([]string{"U1", "U2", "U3", "U4", "U5", "U6", "U7"}, 9)
	if len(f) != 5 || f[4] != "U5" || n != 4 {
		t.Errorf("faces %v +%d, want five with +4", f, n)
	}
}

func testDayLabel(t *testing.T) {
	now := time.Date(2026, 11, 6, 15, 30, 0, 0, time.Local)
	if got := dayLabel(time.Date(2026, 11, 3, 1, 0, 0, 0, time.Local), now); got != "Tuesday, November 3rd" {
		t.Errorf("got %q", got)
	}
	if got := dayLabel(time.Date(2025, 12, 31, 1, 0, 0, 0, time.Local), now); got != "Wednesday, December 31st, 2025" {
		t.Errorf("got %q", got)
	}
}

// Which Slack URLs become in-app routes.
func TestSlackLinkRoutes(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"accepted", testSlackLink},
		{"malformed", testSlackLinkRejectsMalformedRoutes},
	} {
		t.Run(c.name, c.run)
	}
}

func testSlackLink(t *testing.T) {
	ch, ts, thread, ok := slackLink("https://hackclub.slack.com/archives/C0123/p1700000000123456")
	if !ok || ch != "C0123" || ts != "1700000000.123456" || thread != "" {
		t.Errorf("got %q %q %q %v", ch, ts, thread, ok)
	}
	for _, origin := range []string{"https://example.com", "https://x.slack.com.example.com", "https://x.slack.com:8443", "https://x.slack.com:80", "http://x.slack.com:443"} {
		if _, _, _, ok := slackLink(origin + "/archives/C1/p1"); ok {
			t.Errorf("unexpected Slack origin accepted: %s", origin)
		}
	}
	// without openPermalink a link never makes a message's own ts a
	// thread's root: a reply's link without thread_ts opens the
	// conversation at it, one with thread_ts the thread
	for _, c := range []struct{ link, want string }{
		{"https://hackclub.slack.com/archives/C0123/p1700000000123456", "c/C0123/m/1700000000.123456"},
		{"https://hackclub.slack.com/archives/C0123/p1700000000123456?thread_ts=1700000000.000100&cid=C0123", "c/C0123/t/1700000000.000100"},
		{"https://hackclub.slack.com/archives/C0123", "c/C0123"},
		{"https://HACKCLUB.SLACK.COM/archives/C0123", "c/C0123"},
		{"https://hackclub.Slack.com:443/archives/C0123/p1700000000123456", "c/C0123/m/1700000000.123456"},
		{"http://hackclub.slack.com:80/archives/C0123", "c/C0123"},
	} {
		if got, ok := slackLinkRoute(c.link); !ok || got != c.want {
			t.Errorf("slackLinkRoute(%s) = %q %v, want %q", c.link, got, ok, c.want)
		}
	}
}

func testSlackLinkRejectsMalformedRoutes(t *testing.T) {
	for _, path := range []string{
		"/archives//p1700000000123456",
		"/archives/C0123/p170000000012345x",
		"/archives/C0123/p123",
		"/archives/C0123/p1700000000123456/extra",
		"/archives/C0123%3Fquery",
		"/team/U0123",
	} {
		if route, ok := slackLinkRoute("https://hackclub.slack.com" + path); ok {
			t.Errorf("unexpected internal route %q for %q", route, path)
		}
	}
}

// Messages & media > Additional options: time24 and show_typing.
func TestTime24AndShowTyping(t *testing.T) {
	t.Cleanup(uipref.Reset)
	at := time.Date(2026, 11, 8, 17, 30, 0, 0, time.Local)
	uipref.Set(store.Prefs{ShowTyping: true})
	if clock(at) != "5:30 PM" || shortClock(at) != "5:30" || typingText([]string{"Ann"}) != "Ann is typing" {
		t.Fatalf("defaults: %q %q", clock(at), shortClock(at))
	}
	uipref.Set(store.Prefs{Time24: true})
	if clock(at) != "17:30" || shortClock(at) != "17:30" {
		t.Errorf("time24: %q %q", clock(at), shortClock(at))
	}
	if typingText([]string{"Ann"}) != "" {
		t.Error("show_typing off still shows who's typing")
	}
}

// A message row's rich text allows check lists' checkboxes: RichTextList
// draws them where s3Wf's sS allows (a message, a thread, a Slackbot
// message), and every row is one of those. Without the option the row's
// check lists would turn back into bullets (richview TestCheckListLayout
// holds the drawing, TestCheckListInAttachments the attachments').

// Messages plugins inject (Message Logger's deleted copies) go to the list
// they belong to, and copies of messages the list already has never make
// a second row: the stale pending copy of a send (same client_msg_id,
// local ts) showed every sent message twice with Message Logger on.
func TestInjectedMessagesPlacement(t *testing.T) {
	parent := core.Message{TS: "1794189984.820469", ThreadTS: "1794189984.820469", Text: "root", ReplyCount: 1}
	sent := core.Message{TS: "1794190000.000200", Text: "hi", ClientMsgID: "cid-1"}
	staleLocal := core.Message{TS: "1794190000.000150", Text: "hi", ClientMsgID: "cid-1"} // the pending copy, swapped since
	deletedReply := core.Message{TS: "1794189990.412659", ThreadTS: parent.TS, Text: "test"}
	deletedTop := core.Message{TS: "1794189995.000100", Text: "gone"}
	injected := []core.Message{deletedReply, deletedTop, staleLocal}

	ch := &listState{ch: "C1"}
	ch.snap.msgs = []entry{{m: parent, rev: 1}, {m: sent, rev: 1}}
	for i := range injected {
		if ch.injVisible(&injected[i]) {
			ch.inj.msgs = append(ch.inj.msgs, injected[i])
		}
	}
	ch.mergeInjected()
	var got []string
	for _, e := range ch.snap.msgs {
		got = append(got, e.m.Text)
	}
	if want := []string{"root", "gone", "hi"}; !equalStrings(got, want) {
		t.Errorf("channel rows %q, want %q (the deleted reply stays in its thread; one copy of the sent message)", got, want)
	}

	th := &listState{ch: "C1", ts: parent.TS, thread: true}
	th.snap.msgs = []entry{{m: parent, rev: 1}}
	for i := range injected {
		if th.injVisible(&injected[i]) {
			th.inj.msgs = append(th.inj.msgs, injected[i])
		}
	}
	th.mergeInjected()
	got = got[:0]
	for _, e := range th.snap.msgs {
		got = append(got, e.m.Text)
	}
	if want := []string{"root", "test"}; !equalStrings(got, want) {
		t.Errorf("thread rows %q, want %q", got, want)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A plugin's injected messages come back from taut converted afresh (a
// name in one changed, a rename converted it again). A list that compares
// them equal takes the new copies and keeps every rev: kept, the old copies
// were never the new ones again, so every later check (each viewRefresh,
// every list) compared every message deep. One that changed gets a rev of
// its own, so its row draws it; the others keep theirs.
func TestInjectedTakesEqualConversions(t *testing.T) {
	mk := func(ts, text string) core.Message {
		return core.Message{TS: ts, Text: text, Doc: richtext.Doc{Blocks: []richtext.Block{{Spans: []richtext.Span{{Text: text}}}}}}
	}
	var in injState
	if !in.take([]core.Message{mk("1700000001.000100", "one"), mk("1700000002.000200", "two")}) {
		t.Fatal("the first messages changed nothing")
	}
	r1, r2 := in.rev("1700000001.000100"), in.rev("1700000002.000200")
	if r1 == r2 || r1 < injRevBase || r2 < injRevBase {
		t.Fatalf("revs %d, %d; want one each, from injRevBase", r1, r2)
	}
	again := []core.Message{mk("1700000001.000100", "one"), mk("1700000002.000200", "two")}
	if in.take(again) {
		t.Error("the same messages converted again changed the rows")
	}
	if len(in.msgs) != 2 || &in.msgs[0].Doc.Blocks[0] != &again[0].Doc.Blocks[0] || &in.msgs[1].Doc.Blocks[0] != &again[1].Doc.Blocks[0] {
		t.Error("the list kept the old copies: every later check compares them deep")
	}
	if in.rev("1700000001.000100") != r1 || in.rev("1700000002.000200") != r2 {
		t.Errorf("revs moved for messages that didn't change: %d, %d (were %d, %d)", in.rev("1700000001.000100"), in.rev("1700000002.000200"), r1, r2)
	}
	edited := []core.Message{again[0], mk("1700000002.000200", "two, renamed")}
	if !in.take(edited) {
		t.Error("a message converted again with a new name changed nothing")
	}
	if in.rev("1700000001.000100") != r1 || in.rev("1700000002.000200") == r2 {
		t.Errorf("revs %d, %d after the second message changed (were %d, %d); want only its rev new",
			in.rev("1700000001.000100"), in.rev("1700000002.000200"), r1, r2)
	}
}

// fileRemoves is the gallery's removableFileIds for a message the viewer
// may delete: each file in x_files taken out of it (not only when all
// are), a canvas shared in taken out unless it's all the message has, a
// file shared in that the viewer owns deleted (unless file deleting is
// off), and nothing for someone else's file.
func TestFileRemoves(t *testing.T) {
	doc := func(fs ...*richtext.File) richtext.Doc {
		var d richtext.Doc
		for _, f := range fs {
			d.Blocks = append(d.Blocks, richtext.Block{Kind: richtext.FileBlock, File: f})
		}
		return d
	}
	exe := &richtext.File{ID: "F0EXE", Type: "exe", User: "USELF"}
	zip := &richtext.File{ID: "F0ZIP", Type: "zip", User: "USELF"}
	theirs := &richtext.File{ID: "F0THEIRS", Type: "pdf", User: "UOTHER"}
	canvas := &richtext.File{ID: "F0CANVAS", Type: "quip", Mode: "quip", User: "USELF"}

	m := core.Message{Doc: doc(exe, zip), XFiles: []string{"F0EXE", "F0ZIP"}}
	if got := fileRemoves(&m, "USELF", true); len(got) != 2 || got["F0EXE"] || got["F0ZIP"] {
		t.Errorf("uploaded with the message: %v, want both removed (false)", got)
	}
	m = core.Message{Doc: doc(exe, zip), XFiles: []string{"F0EXE"}} // one shared in
	if got := fileRemoves(&m, "USELF", true); len(got) != 2 || got["F0EXE"] || !got["F0ZIP"] {
		t.Errorf("one shared in: %v, want F0EXE removed (false) and F0ZIP deleted (true)", got)
	}
	if got := fileRemoves(&m, "USELF", false); len(got) != 1 || got["F0EXE"] {
		t.Errorf("file deleting off: %v, want F0EXE removed only", got)
	}
	m = core.Message{Doc: doc(theirs, canvas)}
	if got := fileRemoves(&m, "USELF", true); len(got) != 1 || got["F0CANVAS"] {
		t.Errorf("someone else's file and a canvas shared in: %v, want the canvas removed (false) only", got)
	}
	m = core.Message{Doc: doc(canvas)}
	if got := fileRemoves(&m, "USELF", true); got != nil {
		t.Errorf("a canvas that is all the message has: %v, want none", got)
	}
	if got := fileRemoves(&core.Message{}, "USELF", true); got != nil {
		t.Errorf("no files: %v", got)
	}
}
