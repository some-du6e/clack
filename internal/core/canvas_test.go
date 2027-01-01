package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/canvas"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/lists"
	"github.com/some-du6e/clack/internal/quip"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

func canvasApp(t *testing.T) (*App, *fakeslack.Server) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	return a, fs
}

func commentsApp(t *testing.T) (*App, *fakeslack.Server) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	return a, fs
}

func rootTSs(ms []Message) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.TS)
	}
	return out
}

// The comment stream is documentHistoryFetcher on the canvas's file
// channel: the arguments Slack sends, the roots per document_stream with
// their latest replies, the read state; resolving is quip.thread.archive
// / unarchive and archiveAll.
func TestCanvasComments(t *testing.T) {
	a, fs := commentsApp(t)
	ctx := context.Background()
	if ch := CanvasFileChannel(fakeslack.CanvasChannel); ch != fakeslack.FileChanLaunch || FileOfChannel(ch) != fakeslack.CanvasChannel {
		t.Fatalf("file channel %q", ch)
	}
	p, err := a.CanvasComments(ctx, fakeslack.CanvasChannel, CommentsLatest, "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rootTSs(p.Roots), []string{fakeslack.CommentUnread, fakeslack.CommentOpen, fakeslack.CommentReacted}; !equalStrings(got, want) {
		t.Fatalf("Most recent roots %v, want %v (open threads, latest reply first)", got, want)
	}
	calls := fs.CommentHistoryCalls()
	if len(calls) != 1 {
		t.Fatalf("%d history calls", len(calls))
	}
	for k, v := range map[string]string{"channel": fakeslack.FileChanLaunch, "limit": "20", "document_stream": "latest_reply",
		"include_pin_count": "true", "inclusive": "true", "no_user_profile": "true", "include_free_team_extra_messages": "true",
		"include_date_joined": "false"} {
		if g := calls[0].Get(k); g != v {
			t.Errorf("history %s=%q, want %q", k, g, v)
		}
	}
	for _, r := range p.Roots {
		if !r.IsCommentRoot() || r.CommentThreadID() == "" || r.Channel != fakeslack.FileChanLaunch {
			t.Errorf("root %s: subtype %q thread %q channel %q", r.TS, r.Subtype, r.CommentThreadID(), r.Channel)
		}
		reps := p.Replies[r.TS]
		if len(reps) != 1 || reps[0].TS != r.LatestReply {
			t.Errorf("root %s: replies %v, want its latest %s", r.TS, rootTSs(reps), r.LatestReply)
		}
	}
	if read, ok := p.Roots[0].CommentRead(); !ok || read {
		t.Errorf("CommentUnread: read %v ok %v", read, ok)
	}
	if read, ok := p.Roots[1].CommentRead(); !ok || !read {
		t.Errorf("CommentOpen: read %v ok %v", read, ok)
	}
	for f, want := range map[string][]string{CommentsUnread: {fakeslack.CommentUnread}, CommentsResolved: {fakeslack.CommentResolved}} {
		p, err := a.CanvasComments(ctx, fakeslack.CanvasChannel, f, "")
		if err != nil {
			t.Fatal(err)
		}
		if got := rootTSs(p.Roots); !equalStrings(got, want) {
			t.Errorf("%s: roots %v, want %v", f, got, want)
		}
	}
	// a canvas without a file channel: no threads, no error
	if p, err := a.CanvasComments(ctx, "F0NOCOMMENTS", CommentsLatest, ""); err != nil || len(p.Roots) != 0 {
		t.Errorf("no file channel: %v %v", p.Roots, err)
	}

	// Resolve thread / Re-open thread
	if err := a.SetCommentResolved(ctx, fakeslack.FileChanLaunch, fakeslack.CommentOpen, true); err != nil {
		t.Fatal(err)
	}
	if err := a.SetCommentResolved(ctx, fakeslack.FileChanLaunch, fakeslack.CommentResolved, false); err != nil {
		t.Fatal(err)
	}
	cc := fs.CommentCalls()
	if len(cc) != 2 || cc[0].Get("method") != "quip.thread.archive" || cc[0].Get("channel_id") != fakeslack.FileChanLaunch ||
		cc[0].Get("thread_ts") != fakeslack.CommentOpen || cc[1].Get("method") != "quip.thread.unarchive" || cc[1].Get("thread_ts") != fakeslack.CommentResolved {
		t.Fatalf("quip.thread calls %v", cc)
	}
	p, _ = a.CanvasComments(ctx, fakeslack.CanvasChannel, CommentsResolved, "")
	if got := rootTSs(p.Roots); !equalStrings(got, []string{fakeslack.CommentOpen}) {
		t.Errorf("resolved after the swap: %v", got)
	}
	if !p.Roots[0].CommentResolved() {
		t.Error("the resolved root's is_archived")
	}

	// canArchiveComment: a writeable, unlocked canvas, a thread id, a reply
	info := CanvasInfo{ID: fakeslack.CanvasChannel, Editable: true, Access: "owner"}
	if !CanArchiveComment(info, p.Roots[0]) {
		t.Error("CanArchiveComment on the owner's canvas")
	}
	locked := info
	locked.Locked = true
	if CanArchiveComment(locked, p.Roots[0]) || CanResolveAllComments(locked) {
		t.Error("a locked canvas's threads resolve")
	}
	noReply := p.Roots[0]
	noReply.ReplyCount = 0
	if CanArchiveComment(info, noReply) {
		t.Error("a thread without comments resolves")
	}

	// canAddReaction: comment access reacts under canvas_comment_only_mode
	a.SetExperimentGroup(ExpCanvasCommentOnly, "on")
	view := CanvasInfo{ID: "F0CMTVIEW1", Access: "read"}
	comment := CanvasInfo{ID: "F0CMTCOMM1", Access: "comment"}
	if a.CanReactToComment(view) || !a.CanReactToComment(comment) || !a.CanReactToComment(info) {
		t.Error("CanReactToComment: read no, comment and owner yes")
	}
	a.rememberCanvasInfo(view)
	if a.CanAddReaction(&Message{Channel: CanvasFileChannel(view.ID), TS: "1.000001"}) {
		t.Error("a view-only canvas's comment takes a reaction")
	}
	if !a.CanAddReaction(&Message{Channel: "C0FAKE00000", TS: "1.000001"}) {
		t.Error("an ordinary channel's message takes no reaction")
	}
	a.SetExperimentGroup(ExpCanvasCommentOnly, "off")
	if a.CanReactToComment(comment) {
		t.Error("comment access reacts without canvas_comment_only_mode")
	}

	// isCanvasComment: a file channel of a known canvas
	if a.IsCanvasComment(&Message{Channel: fakeslack.FileChanLaunch, TS: fakeslack.CommentOpen}) {
		t.Error("a comment counts as a canvas comment before the canvas is known")
	}
	a.rememberCanvasInfo(CanvasInfo{ID: fakeslack.CanvasChannel})
	if !a.IsCanvasComment(&Message{Channel: fakeslack.FileChanLaunch, TS: "1762510100.000200", ThreadTS: fakeslack.CommentOpen}) {
		t.Error("a comment in the Launch plan's file channel isn't a canvas comment")
	}
	if a.IsCanvasComment(&Message{Channel: "C0FAKE00000", TS: "1.000001"}) {
		t.Error("an ordinary channel's message is a canvas comment")
	}

	// Resolve all threads
	if err := a.ResolveAllComments(ctx, fakeslack.CanvasChannel); err != nil {
		t.Fatal(err)
	}
	if cc := fs.CommentCalls(); cc[len(cc)-1].Get("method") != "quip.thread.archiveAll" || cc[len(cc)-1].Get("channel_id") != fakeslack.FileChanLaunch {
		t.Errorf("archiveAll call %v", cc[len(cc)-1])
	}
	if p, _ := a.CanvasComments(ctx, fakeslack.CanvasChannel, CommentsLatest, ""); len(p.Roots) != 0 {
		t.Errorf("open threads after Resolve all: %v", rootTSs(p.Roots))
	}
}

func lastText(d *quip.Doc) (string, int64) {
	secs := d.Sections()
	s := secs[len(secs)-1]
	return quip.SectionRTML(s), *s.Sequence
}

// rawTapCount is how many raw-event subscribers the App has.
func rawTapCount(a *App) int {
	t := a.rawTapPtr().Load()
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.subs)
}

// Synthetic fixtures only.

// thumbDays are two UTC calendar days a month on (within Slack's 182 days,
// so {date} writes no year), and how Slack reads them in any zone: the
// day's month and ordinal.
func thumbDays() (from, to time.Time, want []string) {
	from = time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 30)
	to = from.AddDate(0, 0, 2)
	read := func(d time.Time) string {
		n := d.Day()
		suf := "th"
		switch {
		case n%100 >= 11 && n%100 <= 13:
		case n%10 == 1:
			suf = "st"
		case n%10 == 2:
			suf = "nd"
		case n%10 == 3:
			suf = "rd"
		}
		return d.Format("January ") + strconv.Itoa(n) + suf
	}
	return from, to, []string{read(from), read(to)}
}

// thumbCanvas adds a canvas whose Block Kit thumbnail is Quip's shape: its
// title's header, then a paragraph with two date elements as Quip's writer
// emits them (slackDateTextElement: the UTC calendar day at 00:00 UTC,
// timezone "UTC", format "{date}"). It returns the message that shares it
// (its files[] entry is files.info's object) and the dates as Slack reads
// them.
func thumbCanvas(t *testing.T, fs *fakeslack.Server, id string, updated int64) (slack.Message, []string) {
	t.Helper()
	from, to, want := thumbDays()
	date := func(d time.Time) string {
		return `{"type":"date","timestamp":` + itoa64(d.Unix()) + `,"timezone":"UTC","format":"{date}","fallback":"` + d.Format("Jan 2") + `"}`
	}
	thumb := `{"blocks":[` +
		`{"type":"header","block_id":"h","text":{"type":"plain_text","text":"Event FAQ","emoji":true}},` +
		`{"type":"rich_text","block_id":"p1","elements":[{"type":"rich_text_section","elements":[` +
		`{"type":"text","text":"The IRL event is held from "},` + date(from) + `,{"type":"text","text":" to "},` + date(to) +
		`,{"type":"text","text":" at the venue."}]}]}]}`
	fs.AddCanvas(fakeslack.FakeCanvas{ID: id, Title: "Event FAQ", Updated: updated, Thumbnail: thumb})
	return canvasMessage(t, fs, id), want
}

// canvasMessage is a message sharing canvas id.
func canvasMessage(t *testing.T, fs *fakeslack.Server, id string) slack.Message {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"type": "message", "ts": "1795545408.463939", "user": "U0FAKE00001", "text": "see the FAQ",
		"files": []any{fs.CanvasFile(id)}})
	var m slack.Message
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// canvasCard is the message's canvas file as converted now.
func canvasCard(t *testing.T, a *App, m *slack.Message) *richtext.File {
	t.Helper()
	for _, b := range richtext.FromMessage(a.S, m).Blocks {
		if b.File != nil && richtext.IsCanvasFile(b.File) {
			return b.File
		}
	}
	t.Fatal("no canvas card")
	return nil
}

func thumbLoads(fs *fakeslack.Server, id string) int {
	c, _ := fs.Canvas(id)
	return c.ThumbnailLoads
}

// previewText is a converted card's preview as text.
func previewText(f *richtext.File) string {
	return richtext.PlainText(richtext.Doc{Blocks: f.CanvasPreview})
}

// A canvas card's preview is the canvas's Block Kit thumbnail, read as
// Slack's FileQuip reads it (the Quip thread object, then its
// BLOCK_KIT_THUMBNAIL parcel), only once the card asks for it (it is on
// screen); its dates are date elements, drawn as Slack formats them,
// where the HTML export has empty controls. A newer edit's card keeps the
// preview it had until the new thumbnail comes.
func TestCanvasCardThumbnail(t *testing.T) {
	a, fs := canvasApp(t)
	const id = "F0CANVTHMB1"
	m, dates := thumbCanvas(t, fs, id, 1795492383)

	// converting the message reads nothing: the card isn't on screen
	f := canvasCard(t, a, &m)
	if !f.CanvasPreviewWanted || f.CanvasUpdated != 1795492383 || len(f.CanvasPreview) != 0 {
		t.Fatalf("a fresh card: wanted %v at %d, preview %v", f.CanvasPreviewWanted, f.CanvasUpdated, f.CanvasPreview)
	}
	time.Sleep(300 * time.Millisecond)
	if n := fs.CallCount("canvas/load-data"); n != 0 || thumbLoads(fs, id) != 0 {
		t.Fatalf("a conversion alone sent %d load-data calls", n)
	}

	// the card on screen asks: two load-data calls, the thread then the parcel
	a.S.WantCanvasPreview(id, f.CanvasUpdated)
	waitFor(t, "the thumbnail", 10*time.Second, func() bool { _, ok := a.S.CanvasPreview(id, f.CanvasUpdated); return ok })
	if n := fs.CallCount("canvas/load-data"); n != 2 || thumbLoads(fs, id) != 1 {
		t.Errorf("%d load-data calls, %d parcel loads; want the thread and the parcel", n, thumbLoads(fs, id))
	}
	var shapes []string
	for _, r := range fs.QuipRequests() {
		if r.Load != nil {
			shapes = append(shapes, quip.FieldsString(r.Load))
		}
	}
	if strings.Join(shapes, " ") != "1 4" {
		t.Errorf("load-data requests carried fields %v, want [1] (object_ids) then [4] (parcels)", shapes)
	}

	f = canvasCard(t, a, &m)
	if f.CanvasPreviewWanted || len(f.CanvasPreview) == 0 {
		t.Fatalf("after the read: wanted %v, preview %v", f.CanvasPreviewWanted, f.CanvasPreview)
	}
	text := previewText(f)
	if want := "The IRL event is held from " + dates[0] + " to " + dates[1] + " at the venue."; !strings.Contains(text, want) {
		t.Errorf("preview %q, want %q", text, want)
	}
	if strings.Contains(text, "Event FAQ") {
		t.Errorf("the title's header stayed in the preview (hideTitle): %q", text)
	}

	// asking again for the same file reads nothing more
	a.S.WantCanvasPreview(id, f.CanvasUpdated)
	time.Sleep(300 * time.Millisecond)
	if n := thumbLoads(fs, id); n != 1 {
		t.Errorf("a held thumbnail was read again (%d parcel loads)", n)
	}
	// a newer edit's card asks again, and keeps drawing the old preview
	// meanwhile: the card doesn't collapse and reopen
	m2, _ := thumbCanvas(t, fs, id, 1795499999)
	f2 := canvasCard(t, a, &m2)
	if !f2.CanvasPreviewWanted || !strings.Contains(previewText(f2), dates[0]) {
		t.Fatalf("a newer edit's card: wanted %v, preview %q; want it asking, with the old preview drawn", f2.CanvasPreviewWanted, previewText(f2))
	}
	a.S.WantCanvasPreview(id, 1795499999)
	waitFor(t, "the newer thumbnail", 10*time.Second, func() bool { _, ok := a.S.CanvasPreview(id, 1795499999); return ok })
	if n := thumbLoads(fs, id); n != 1 { // the edited canvas (AddCanvas replaced it) read once
		t.Errorf("the edited canvas's parcel was loaded %d times, want once", n)
	}
}

// Karim's report on α.165 ("held from  to "), in his zone: a canvas's
// dates are UTC calendar days at 00:00 UTC, so drawn in the viewer's zone
// they read a day early anywhere west of UTC; the date element's own
// timezone, "UTC", keeps them the canvas's. The test runs itself again in
// a child process whose zone is America/Chicago (time.Local is the
// process's, and the App's goroutines read it).
func TestCanvasCardDatesWestOfUTC(t *testing.T) {
	if os.Getenv("CLACK_TEST_CHICAGO") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCanvasCardDatesWestOfUTC$", "-test.count=1", "-test.v")
		cmd.Env = append(os.Environ(), "CLACK_TEST_CHICAGO=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("in America/Chicago: %v\n%s", err, out)
		}
		return
	}
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	time.Local = loc // before any of the App's goroutines start
	a, fs := canvasApp(t)
	const id = "F0CANVTHMB4"
	m, dates := thumbCanvas(t, fs, id, 1795492383)
	f := canvasCard(t, a, &m)
	a.S.WantCanvasPreview(id, f.CanvasUpdated)
	waitFor(t, "the thumbnail", 10*time.Second, func() bool { _, ok := a.S.CanvasPreview(id, f.CanvasUpdated); return ok })
	text := previewText(canvasCard(t, a, &m))
	if want := "held from " + dates[0] + " to " + dates[1] + " at"; !strings.Contains(text, want) {
		t.Errorf("in America/Chicago the preview reads %q, want %q: the canvas's days, not the days before", text, want)
	}
}

// A canvas a fixture gives no thumbnail has Quip's own, made of its title
// and content (the demo's canvases): its card has a preview.
func TestCanvasCardQuipMadeThumbnail(t *testing.T) {
	a, fs := canvasApp(t)
	const id = "F0CANVTHMB5"
	fs.AddCanvas(fakeslack.FakeCanvas{ID: id, Title: "Launch plan", Updated: 1795492383, Doc: canvas.Doc{Blocks: []canvas.Block{
		{Kind: canvas.Paragraph, Spans: []richtext.Span{{Kind: richtext.Text, Text: "Ship the demo on Friday."}}},
		{Kind: canvas.Bullet, Spans: []richtext.Span{{Kind: richtext.Text, Text: "Record the walkthrough"}}},
	}}})
	m := canvasMessage(t, fs, id)
	f := canvasCard(t, a, &m)
	a.S.WantCanvasPreview(id, f.CanvasUpdated)
	waitFor(t, "the thumbnail", 10*time.Second, func() bool { _, ok := a.S.CanvasPreview(id, f.CanvasUpdated); return ok })
	text := previewText(canvasCard(t, a, &m))
	if !strings.Contains(text, "Ship the demo on Friday.") || !strings.Contains(text, "Record the walkthrough") || strings.Contains(text, "Launch plan") {
		t.Errorf("the Quip-made preview reads %q, want the content without the title", text)
	}
}

// A thumbnail the network fails is asked for again once its backoff
// passes, not before: the retry rebuilds the card's message (a names
// event), and the card, still on screen, asks again. Release stops a retry
// still waiting (its timer held the App). One Quip or Slack won't load
// leaves the card without a preview, and isn't tried again.
func TestCanvasCardThumbnailBackoff(t *testing.T) {
	first, mx := CanvasPreviewRetryFirst, CanvasPreviewRetryMax
	// past the client's guard (slack guard.go: an identical failed request
	// fails fast for a second), as the 30 s default always is
	CanvasPreviewRetryFirst, CanvasPreviewRetryMax = 1200*time.Millisecond, 2*time.Second
	t.Cleanup(func() { CanvasPreviewRetryFirst, CanvasPreviewRetryMax = first, mx })
	a, fs := canvasApp(t)
	const id = "F0CANVTHMB2"
	m, _ := thumbCanvas(t, fs, id, 1795492383)
	f := canvasCard(t, a, &m)
	// the UI: a names event for the canvas rebuilds its card, which asks
	// again while it's on screen
	evs, unsub := a.Subscribe()
	t.Cleanup(unsub)
	go func() {
		for ev := range evs {
			if ev.Type == "names" && strings.Contains(strings.Join(ev.Users, " "), id) {
				a.S.WantCanvasPreview(id, f.CanvasUpdated)
			}
		}
	}()
	fs.SetFault("canvas/load-data", fakeslack.Fault{Status: http.StatusBadGateway, Times: 1})
	a.S.WantCanvasPreview(id, f.CanvasUpdated)
	waitFor(t, "the failed read", 10*time.Second, func() bool { return fs.CallCount("canvas/load-data") >= 1 })
	failed := time.Now()
	if _, ok := a.S.CanvasPreview(id, f.CanvasUpdated); ok {
		t.Fatal("a failed read left a preview")
	}
	waitFor(t, "the read after the backoff", 10*time.Second, func() bool { return fs.CallCount("canvas/load-data") >= 2 })
	if d := time.Since(failed); d < CanvasPreviewRetryFirst-200*time.Millisecond {
		t.Errorf("the read came again %s after the failure, inside the %s backoff", d.Round(time.Millisecond), CanvasPreviewRetryFirst)
	}
	waitFor(t, "the preview", 10*time.Second, func() bool { _, ok := a.S.CanvasPreview(id, f.CanvasUpdated); return ok })

	// Quip refuses the thread: no preview, and no retry
	const gone = "F0CANVTHMB3"
	fs.AddCanvas(fakeslack.FakeCanvas{ID: gone, Title: "Gone", Thumbnail: `{"blocks":[]}`})
	fs.SetFault("canvas/load-data", fakeslack.Fault{Error: "not_found", Times: 1})
	n := fs.CallCount("canvas/load-data")
	a.S.WantCanvasPreview(gone, 0)
	waitFor(t, "the refused read", 10*time.Second, func() bool { _, ok := a.S.CanvasPreview(gone, 0); return ok })
	if thumb, _ := a.S.CanvasPreview(gone, 0); thumb != nil {
		t.Errorf("a refused thread has the thumbnail %s, want none", thumb)
	}
	time.Sleep(CanvasPreviewRetryFirst + 300*time.Millisecond)
	if got := fs.CallCount("canvas/load-data"); got != n+1 {
		t.Errorf("%d load-data calls after the refusal, want its one: a refused thread isn't read again", got-n)
	}

	// a retry still waiting at Release stops there
	const later = "F0CANVTHMB6"
	fs.AddCanvas(fakeslack.FakeCanvas{ID: later, Title: "Later", Updated: 1795492383})
	fs.SetFault("canvas/load-data", fakeslack.Fault{Status: http.StatusBadGateway, Times: 1})
	n = fs.CallCount("canvas/load-data")
	a.S.WantCanvasPreview(later, 1795492383)
	waitFor(t, "the failed read", 10*time.Second, func() bool { return fs.CallCount("canvas/load-data") > n })
	r := a.previewRetries()
	waitFor(t, "the retry's timer", 5*time.Second, func() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.timers[later] != nil })
	a.Release()
	r.mu.Lock()
	left := len(r.timers)
	r.mu.Unlock()
	if left != 0 {
		t.Errorf("%d retry timer(s) left after Release: each holds the App until it fires", left)
	}
}

func TestCanvas(t *testing.T) {
	// The channel canvas tab, the export and its embedded files.
	t.Run("Fetch", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		tabs, err := a.Tabs(ctx, "C0FAKE00000")
		if err != nil {
			t.Fatal(err)
		}
		if len(tabs) == 0 || tabs[0].Type != "canvas" || tabs[0].FileID != fakeslack.CanvasChannel || tabs[0].Title != "Launch plan" {
			t.Fatalf("tabs = %+v", tabs)
		}
		cd, err := a.Canvas(ctx, fakeslack.CanvasChannel)
		if err != nil {
			t.Fatal(err)
		}
		if cd.Info.Title != "Launch plan" || cd.Info.Creator != "U0FAKE00001" || !cd.Info.Editable || cd.Info.Updated == 0 {
			t.Errorf("info %+v", cd.Info)
		}
		seen := map[canvas.Kind]bool{}
		cd.Doc.Walk(func(b *canvas.Block) bool { seen[b.Kind] = true; return true })
		for k := canvas.Paragraph; k <= canvas.Callout; k++ {
			if !seen[k] {
				t.Errorf("block kind %d missing from the fixture", k)
			}
		}
		if f := cd.Files[fakeslack.CanvasImage]; !f.IsImage || f.Thumb == "" || f.ThumbW != 1024 {
			t.Errorf("image file %+v", f)
		}
		if f := cd.Files[fakeslack.CanvasFile]; f.Title != "Quarterly report" || f.IsImage {
			t.Errorf("pdf file %+v", f)
		}
		if fs.CallCount("files-pri") != 1 {
			t.Errorf("export fetched %d times", fs.CallCount("files-pri"))
		}
		// the export is re-read each time (no cache)
		if _, err := a.Canvas(ctx, fakeslack.CanvasChannel); err != nil || fs.CallCount("files-pri") != 2 {
			t.Errorf("refetch: %v, %d", err, fs.CallCount("files-pri"))
		}
		if _, err := a.Canvas(ctx, fakeslack.CanvasImage); err == nil {
			t.Error("a PNG opened as a canvas")
		}
	})

	// Editing round trip: canvases.edit with markdown from the model, the fake
	// applies it to its document, the export Clack re-reads has the change.
	t.Run("EditRoundTrip", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		evs, stop := a.Subscribe()
		defer stop()
		a.SetRealtime(true)
		waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "connection" && ev.Connected })

		cd, err := a.Canvas(ctx, fakeslack.CanvasChannel)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.OpenCanvas(ctx, fakeslack.CanvasChannel); err != nil {
			t.Fatal(err)
		}
		if fc, _ := fs.Canvas(fakeslack.CanvasChannel); fc.Opened != 1 {
			t.Errorf("files.open calls %d", fc.Opened)
		}
		// tick a checklist item, rewrite a paragraph with formatting and a
		// mention, append a block after the heading, delete the divider
		var check, para, h2, div *canvas.Block
		cd.Doc.Walk(func(b *canvas.Block) bool {
			switch {
			case b.Kind == canvas.Check && check == nil && !b.Checked:
				check = b
			case b.Kind == canvas.Paragraph && para == nil && b.ID != "" && len(b.Spans) > 0:
				para = b
			case b.Kind == canvas.Heading2 && h2 == nil:
				h2 = b
			case b.Kind == canvas.Divider && div == nil:
				div = b
			}
			return true
		})
		if check == nil || para == nil || h2 == nil {
			t.Fatal("fixture blocks missing")
		}
		ticked := *check
		ticked.Checked = true
		np := *para
		np.Spans = []richtext.Span{{Kind: richtext.Text, Text: "Rewritten "}, {Kind: richtext.Text, Text: "bold", Style: richtext.Bold},
			{Kind: richtext.Text, Text: " for "}, {Kind: richtext.User, ID: "U0FAKE00003", Text: "@someone"}}
		changes := []CanvasChange{
			{Operation: "replace", SectionID: check.ID, Markdown: CanvasMarkdown(ticked)},
			{Operation: "replace", SectionID: para.ID, Markdown: CanvasMarkdown(np)},
			{Operation: "insert_after", SectionID: h2.ID, Markdown: "A new line under the heading"},
		}
		if div != nil && div.ID != "" {
			changes = append(changes, CanvasChange{Operation: "delete", SectionID: div.ID})
		}
		if err := a.EditCanvas(ctx, fakeslack.CanvasChannel, changes...); err != nil {
			t.Fatal(err)
		}
		// the call is Slack's documented shape
		edits := fs.CanvasEdits()
		if len(edits) != 1 || edits[0].Get("canvas_id") != fakeslack.CanvasChannel {
			t.Fatalf("edits %v", edits)
		}
		var sent []map[string]any
		if err := json.Unmarshal([]byte(edits[0].Get("changes")), &sent); err != nil || len(sent) != len(changes) {
			t.Fatalf("changes %s", edits[0].Get("changes"))
		}
		if dc, _ := sent[0]["document_content"].(map[string]any); dc["type"] != "markdown" || !strings.HasPrefix(dc["markdown"].(string), "- [x] ") {
			t.Errorf("change 0 %v", sent[0])
		}
		// the realtime echo (document_update) reaches the open view
		waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "canvas" && ev.ID == fakeslack.CanvasChannel })

		cd2, err := a.Canvas(ctx, fakeslack.CanvasChannel)
		if err != nil {
			t.Fatal(err)
		}
		b := cd2.Doc.Find(check.ID)
		if b == nil || !b.Checked || b.Text() != check.Text() {
			t.Errorf("checked item after edit: %+v", b)
		}
		// the export names the mention by its id, as Quip's does (the view
		// names it from the store: NameCanvasMention)
		p := cd2.Doc.Find(para.ID)
		if p == nil || p.Text() != "Rewritten bold for @U0FAKE00003" || p.Spans[len(p.Spans)-1].Kind != richtext.User ||
			p.Spans[len(p.Spans)-1].ID != "U0FAKE00003" {
			t.Errorf("paragraph after edit: %+v", p)
		}
		found := false
		for i, x := range cd2.Doc.Blocks {
			if x.ID == h2.ID && i+1 < len(cd2.Doc.Blocks) && cd2.Doc.Blocks[i+1].Text() == "A new line under the heading" {
				found = true
			}
		}
		if !found {
			t.Error("inserted block not after the heading")
		}
		if div != nil && div.ID != "" && cd2.Doc.Find(div.ID) != nil {
			t.Error("divider not deleted")
		}

		// rename; another user's edit arrives live
		if err := a.RenameCanvas(ctx, fakeslack.CanvasChannel, "Launch plan v2"); err != nil {
			t.Fatal(err)
		}
		waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "canvas" })
		fs.EditCanvasAsOther(fakeslack.CanvasChannel, "Added by someone else")
		waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "canvas" && ev.ID == fakeslack.CanvasChannel })
		cd3, err := a.Canvas(ctx, fakeslack.CanvasChannel)
		if err != nil {
			t.Fatal(err)
		}
		if cd3.Info.Title != "Launch plan v2" || cd3.Doc.Blocks[len(cd3.Doc.Blocks)-1].Text() != "Added by someone else" {
			t.Errorf("after rename + other edit: %q / %q", cd3.Info.Title, cd3.Doc.Blocks[len(cd3.Doc.Blocks)-1].Text())
		}
		if err := a.CloseCanvas(ctx, fakeslack.CanvasChannel); err != nil {
			t.Fatal(err)
		}
		if fs.CallCount("files.close") != 1 {
			t.Error("files.close not called")
		}
	})

	// Creating (standalone and channel canvas) and sharing.
	t.Run("CreateShare", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		id, err := a.CreateCanvas(ctx, "", "Ideas", "# Ideas\n\n- one")
		if err != nil {
			t.Fatal(err)
		}
		cd, err := a.Canvas(ctx, id)
		if err != nil || cd.Info.Title != "Ideas" || len(cd.Doc.Blocks) != 2 || cd.Doc.Blocks[1].Kind != canvas.Bullet {
			t.Fatalf("created: %v %+v", err, cd)
		}
		cid, err := a.CreateCanvas(ctx, "C0FAKE00001", "", "")
		if err != nil {
			t.Fatal(err)
		}
		tabs, _ := a.Tabs(ctx, "C0FAKE00001")
		if len(tabs) == 0 || tabs[0].FileID != cid || tabs[0].Title != "Untitled" {
			t.Errorf("channel canvas tab %+v", tabs)
		}
		if fs.CallCount("conversations.canvases.create") != 1 || fs.CallCount("canvases.create") != 1 {
			t.Error("create methods")
		}
		if err := a.ShareCanvas(ctx, id, []string{"C0FAKE00002"}, "write", "Have a look"); err != nil {
			t.Fatal(err)
		}
		if fc, _ := fs.Canvas(id); fc.Access["C0FAKE00002"] != "write" {
			t.Errorf("access %v", fc.Access)
		}
		if fs.CallCount("chat.postMessage") != 1 {
			t.Errorf("share posts %d", fs.CallCount("chat.postMessage"))
		}
	})

	// Mentions in a canvas export carry names only; they resolve to ids by
	// display name, then username, then real name, and only when unique.
	t.Run("ResolveCanvasMention", func(t *testing.T) {
		a, _ := canvasApp(t)
		u := func(id, handle, display, real string) slack.User {
			return slack.User{ID: id, Name: handle, RealName: real, Profile: slack.Profile{DisplayName: display, RealName: real}}
		}
		a.S.PutUsers([]slack.User{
			u("UR0001", "solo.handle", "Solo", "Solo Person"),
			u("UR0002", "twin.one", "Twin", "Twin One"),
			u("UR0003", "twin.two", "Twin", "Twin Two"),
			u("UR0004", "only.handle", "", "Only Real"),
			u("UR0005", "shared.real", "", "Same Name"),
			u("UR0006", "shared.real2", "", "Same Name"),
		})
		for in, want := range map[string]string{
			"@Solo":          "UR0001", // display name
			"@solo":          "UR0001", // case-insensitive
			"@twin.one":      "UR0002", // username (display name "Twin" is ambiguous, but this tier has no match)
			"@Twin":          "",       // two people: never guess
			"@only.handle":   "UR0004",
			"@Only Real":     "UR0004", // real name
			"@Same Name":     "",
			"@nobody.at.all": "",
		} {
			id, ok := a.ResolveCanvasMention(richtext.User, in)
			if id != want || ok != (want != "") {
				t.Errorf("%s -> %q %v, want %q", in, id, ok, want)
			}
		}
		if id, ok := a.ResolveCanvasMention(richtext.Channel, "#"+a.S.Convs["C0FAKE00002"].Name); !ok || id != "C0FAKE00002" {
			t.Errorf("channel -> %q %v", id, ok)
		}
		if _, ok := a.ResolveCanvasMention(richtext.Channel, "#no-such-channel"); ok {
			t.Error("unknown channel resolved")
		}
	})

	// What a jump into a canvas's file channel opens, as Slack's
	// jumpToMessage → lFpV openDocWithThreadTs reads it from the message at
	// the jump's thread, else at its ts.
	t.Run("JumpOf", func(t *testing.T) {
		for _, c := range []struct {
			name        string
			m           slack.Message
			sec, thread string
		}{
			{"a mention: its section", slack.Message{TS: "1.1", Subtype: "document_mention",
				DocumentMention: &slack.MessageDocumentMention{FileID: "F1", SectionID: "temp:C:S1"}}, "temp:C:S1", ""},
			{"a comment root with replies: its thread", slack.Message{TS: "2.1", ThreadTS: "2.1", Subtype: "document_comment_root", ReplyCount: 2}, "", "2.1"},
			{"a comment root without replies: just the canvas (suppressCommentThread)", slack.Message{TS: "3.1", ThreadTS: "3.1", Subtype: "document_comment_root"}, "", ""},
			{"a reply: just the canvas", slack.Message{TS: "2.2", ThreadTS: "2.1"}, "", ""},
		} {
			if sec, thread := canvasJumpOf(&c.m); sec != c.sec || thread != c.thread {
				t.Errorf("%s: section %q thread %q, want %q %q", c.name, sec, thread, c.sec, c.thread)
			}
		}
	})

	t.Run("OfJumpAndCanvasJump", func(t *testing.T) {
		a, _ := testApp(t)
		const fch, fid = "C0FILE0001", "F0FILE0001"
		mention := slack.Message{Type: "message", TS: "10.1", Subtype: "document_mention",
			DocumentMention: &slack.MessageDocumentMention{FileID: fid, SectionID: "temp:C:S1"}}
		root := slack.Message{Type: "message", TS: "20.1", ThreadTS: "20.1", Subtype: "document_comment_root", ReplyCount: 1}
		reply := slack.Message{Type: "message", TS: "20.5", ThreadTS: "20.1"}

		if _, ok, wait := a.CanvasOfJump("C1", ""); ok || wait {
			t.Errorf("an ordinary channel: canvas %v, wait %v", ok, wait)
		}
		// a file channel the store doesn't hold, its mention held: the message
		// names its canvas
		a.S.PutFetched(fch, []slack.Message{mention, root, reply}, a.S.LiveSeq())
		if f, ok, wait := a.CanvasOfJump(fch, "10.1"); !ok || wait || f != fid {
			t.Errorf("an unstored file channel's held mention: %q %v %v, want %s", f, ok, wait, fid)
		}
		// stored, files.info not answered, no mention to go by: wait
		a.S.PutConv(slack.Conversation{ID: fch, IsChannel: true, IsGroup: true, IsPrivate: true, IsFile: true, IsMember: true})
		if f, ok, wait := a.CanvasOfJump(fch, "20.5"); ok || !wait || f != fid {
			t.Errorf("before files.info: %q %v %v, want to wait on %s", f, ok, wait, fid)
		}
		// a list's file channel is no canvas
		a.S.PutCanvasRef(fid, richtext.CanvasRef{Kind: "list", Status: "normal"})
		if _, ok, wait := a.CanvasOfJump(fch, "20.5"); ok || wait {
			t.Errorf("a list's file channel: canvas %v, wait %v", ok, wait)
		}
		a.S.PutCanvasRef(fid, richtext.CanvasRef{Kind: "canvas", Status: "normal"})
		if f, ok, _ := a.CanvasOfJump(fch, ""); !ok || f != fid {
			t.Errorf("a canvas's file channel: %q %v", f, ok)
		}
		for _, c := range []struct {
			name, thread, ts, sec, comment string
			known                          bool
		}{
			{"the mention", "", "10.1", "temp:C:S1", "", true},
			{"a thread link at the mention", "10.1", "", "temp:C:S1", "", true},
			{"a reply with its thread: the comment thread", "20.1", "20.5", "", "20.1", true},
			{"a reply alone: just the canvas", "", "20.5", "", "", true},
			{"a message the store lacks", "", "99.9", "", "", false},
		} {
			sec, comment, known := a.CanvasJump(fch, c.thread, c.ts)
			if sec != c.sec || comment != c.comment || known != c.known {
				t.Errorf("%s: section %q comment %q known %v, want %q %q %v", c.name, sec, comment, known, c.sec, c.comment, c.known)
			}
		}
	})

	// A canvas mention is named from the store by the id Quip's export holds,
	// the way Slack's canvas draws each mention control from its model (Quip's
	// hI and hu views): "#name" for a channel the viewer can see, member or
	// not; the lock and the name for a private one they're in; "Private
	// channel" (dimmed, not a link) for one neither flannel nor
	// conversations.genericInfo knows; "@name" for a person, "@handle" for a
	// group; Pending (the skeleton) while a lookup is out, never the id.
	t.Run("NameCanvasMention", func(t *testing.T) {
		a, fs := canvasApp(t)
		var member, private string
		for _, c := range fs.ChannelLinkCases() {
			switch c.Name {
			case "member":
				member = c.ID
			case "private member":
				private = c.ID
			}
		}
		if member == "" || private == "" {
			t.Fatalf("fixture channels: member %q private %q", member, private)
		}
		cv, ok := a.Conv(member)
		if !ok || cv.Name == "" {
			t.Fatalf("no member channel %s", member)
		}
		pv, ok := a.Conv(private)
		if !ok || pv.Name == "" {
			t.Fatalf("no private channel %s", private)
		}
		named := func(kind richtext.SpanKind, id string) richtext.Span {
			s := richtext.Span{Kind: kind, ID: id, Text: "#" + id}
			if kind != richtext.Channel {
				s.Text = "@" + id
			}
			a.NameCanvasMention(&s)
			return s
		}
		if s := named(richtext.Channel, member); s.Text != "#"+cv.Name || s.Pending || s.Off || s.Lock {
			t.Errorf("member channel: %+v, want #%s", s, cv.Name)
		}
		if s := named(richtext.Channel, private); s.Text != pv.Name || !s.Lock || s.Off || s.Pending {
			t.Errorf("private channel: %+v, want the lock and %s", s, pv.Name)
		}
		// a public channel the viewer isn't in: the skeleton until edge
		// channels/info answers, then its name
		if s := named(richtext.Channel, fakeslack.PreviewChannelID); !s.Pending || s.Text != "" {
			t.Errorf("non-member channel before its lookup: %+v, want Pending with no text", s)
		}
		// one neither flannel nor conversations.genericInfo knows
		const gone = "C0NOSUCH0001"
		named(richtext.Channel, gone)
		deadline := time.Now().Add(15 * time.Second)
		for {
			p, g := named(richtext.Channel, fakeslack.PreviewChannelID), named(richtext.Channel, gone)
			if !p.Pending && !g.Pending {
				if p.Text != "#lounge-preview" || p.Off || p.Lock {
					t.Errorf("non-member channel: %+v, want #lounge-preview", p)
				}
				if g.Text != richtext.PrivateChannelLabel || !g.Off || !g.Lock {
					t.Errorf("unknown channel: %+v, want the Private channel chip", g)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("lookups never answered: %+v %+v", p, g)
			}
			time.Sleep(20 * time.Millisecond)
		}
		if n := fs.CallCount("conversations.genericInfo"); n == 0 {
			t.Error("flannel's failed id never went to conversations.genericInfo")
		}
		// people and groups
		self := named(richtext.User, fakeslack.SelfID)
		if !self.Self || self.Pending || len(self.Text) < 2 || self.Text[0] != '@' || self.Text == "@"+fakeslack.SelfID {
			t.Errorf("self: %+v", self)
		}
		deadline = time.Now().Add(15 * time.Second)
		for s := named(richtext.User, fakeslack.ProfileID); s.Pending; s = named(richtext.User, fakeslack.ProfileID) {
			if time.Now().After(deadline) {
				t.Fatalf("member never loaded: %+v", s)
			}
			time.Sleep(20 * time.Millisecond)
		}
		if s := named(richtext.User, fakeslack.ProfileID); s.Self || s.Text == "@"+fakeslack.ProfileID || s.Text == "" {
			t.Errorf("person: %+v", s)
		}
		// groups: the skeleton until the group list is read (core reads it 5 s
		// after boot), then the handle; an id neither the list nor
		// usergroups/info knows is hu's "unknown group"
		deadline = time.Now().Add(20 * time.Second)
		for {
			loaded := a.S.UsergroupsLoaded()
			s := named(richtext.Usergroup, fakeslack.WorkspaceGroupID)
			if s.Text == "@snackcrew" && !s.Pending {
				break
			}
			if !loaded && (!s.Pending || s.Text != "") {
				t.Fatalf("group before the list loaded: %+v, want Pending", s)
			}
			if time.Now().After(deadline) {
				t.Fatalf("group: %+v, want @snackcrew", s)
			}
			time.Sleep(20 * time.Millisecond)
		}
		waitFor(t, "the unknown group's answer", 15*time.Second, func() bool { return !named(richtext.Usergroup, "S0NOSUCH001").Pending })
		if s := named(richtext.Usergroup, "S0NOSUCH001"); s.Text != "@unknown group" || s.Pending {
			t.Errorf("unknown group: %+v", s)
		}
		// unchanged: NameCanvasMention reports nothing to do
		s := named(richtext.Channel, member)
		if a.NameCanvasMention(&s) {
			t.Error("a named mention named again reported a change")
		}
	})

	// Slack's fetchRawChannelsById asks conversations.genericInfo for the ids
	// flannel's channels/info fails, and only what neither knows is hidden.
	t.Run("ResolveChannelsGenericInfoFallback", func(t *testing.T) {
		a, fs := canvasApp(t)
		fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
			if method != "edge/channels/info" {
				return nil, false
			}
			var up map[string]int
			_ = json.Unmarshal(body["updated_ids"], &up)
			failed := []string{}
			for id := range up {
				failed = append(failed, id)
			}
			return map[string]any{"ok": true, "results": []any{}, "failed_ids": failed}, true
		})
		got := a.resolveChannels(t.Context(), []string{fakeslack.PreviewChannelID, "C0NOSUCH0002"})
		if len(got) != 2 {
			t.Errorf("resolved %v", got)
		}
		if n := a.S.ChannelName(fakeslack.PreviewChannelID); n != "lounge-preview" {
			t.Errorf("flannel's failed id, answered by genericInfo: name %q", n)
		}
		if acc := a.S.ChannelAccess(fakeslack.PreviewChannelID); acc != richtext.ChannelVisible {
			t.Errorf("its access %v", acc)
		}
		if acc := a.S.ChannelAccess("C0NOSUCH0002"); acc != richtext.ChannelHidden {
			t.Errorf("unknown to both: access %v, want hidden", acc)
		}
	})

	// The model loads once with load-data and follows another client's edit:
	// document_update, then fetch-latest.
	t.Run("ModelFollowsEdits", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		evs, stop := a.Subscribe()
		defer stop()
		a.SetRealtime(true)
		waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "connection" && ev.Connected })
		if err := a.OpenCanvas(ctx, fakeslack.CanvasShared); err != nil {
			t.Fatal(err)
		}
		if err := a.LoadCanvasModel(ctx, fakeslack.CanvasShared); err != nil {
			t.Fatal(err)
		}
		waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "canvas_model" && ev.ID == fakeslack.CanvasShared })
		var max0 int64
		a.CanvasModel(fakeslack.CanvasShared, func(d *quip.Doc) {
			if d == nil {
				t.Fatal("no model after LoadCanvasModel")
			}
			max0 = *d.Document.MaxSectionSequence
			if *d.Thread.ID != fs.QuipThreadID(fakeslack.CanvasShared) || len(d.Sections()) < 5 {
				t.Errorf("model of thread %s with %d sections", *d.Thread.ID, len(d.Sections()))
			}
		})
		if err := a.LoadCanvasModel(ctx, fakeslack.CanvasShared); err != nil || fs.CallCount("canvas/load-data") != 1 {
			t.Errorf("a second load: %v, %d load-data calls", err, fs.CallCount("canvas/load-data"))
		}

		fs.EditCanvasAsOther(fakeslack.CanvasShared, "Added by someone else")
		waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "canvas_model" && ev.ID == fakeslack.CanvasShared })
		a.CanvasModel(fakeslack.CanvasShared, func(d *quip.Doc) {
			if rt, seq := lastText(d); rt != "Added by someone else" || seq <= max0 {
				t.Errorf("last section %q at %d (was max %d)", rt, seq, max0)
			}
		})
		if fs.CallCount("canvas/fetch-latest") == 0 {
			t.Error("no fetch-latest")
		}
		for _, r := range fs.QuipRequests() {
			if r.Status != http.StatusOK || r.Path == "edit-document" {
				t.Errorf("%s answered %d (%s)", r.Path, r.Status, r.Why)
			}
		}
		if err := a.CloseCanvas(ctx, fakeslack.CanvasShared); err != nil {
			t.Fatal(err)
		}
		a.CanvasModel(fakeslack.CanvasShared, func(d *quip.Doc) {
			if d != nil {
				t.Error("the model outlived the last view")
			}
		})
	})

	// Opening the canvas catches up the model (Slack's backlog fetch after
	// files.open), with no realtime socket at all.
	t.Run("ModelBacklogFetch", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		evs, stop := a.Subscribe()
		defer stop()
		if err := a.LoadCanvasModel(ctx, fakeslack.CanvasShared); err != nil {
			t.Fatal(err)
		}
		waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "canvas_model" })
		fs.EditCanvasAsOther(fakeslack.CanvasShared, "While nobody looked")
		if err := a.OpenCanvas(ctx, fakeslack.CanvasShared); err != nil {
			t.Fatal(err)
		}
		waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "canvas_model" && ev.ID == fakeslack.CanvasShared })
		a.CanvasModel(fakeslack.CanvasShared, func(d *quip.Doc) {
			if rt, _ := lastText(d); rt != "While nobody looked" {
				t.Errorf("last section %q", rt)
			}
		})
	})

	// A failed load is kept, and the next one tries again.
	t.Run("ModelLoadFailure", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		fs.SetFault("canvas/load-data", fakeslack.Fault{Status: http.StatusServiceUnavailable, Times: 1})
		err := a.LoadCanvasModel(ctx, fakeslack.CanvasShared)
		var he *slack.HTTPError
		if !errors.As(err, &he) || he.Status != http.StatusServiceUnavailable || !errors.As(a.CanvasModelError(fakeslack.CanvasShared), &he) {
			t.Fatalf("load = %v, kept %v", err, a.CanvasModelError(fakeslack.CanvasShared))
		}
		// a retry the viewer asks for goes out at once (the guard would
		// answer an identical failed call with its error for a second)
		if err := a.LoadCanvasModel(slack.NoBackoff(ctx), fakeslack.CanvasShared); err != nil || a.CanvasModelError(fakeslack.CanvasShared) != nil {
			t.Fatalf("the retry: %v", err)
		}
		if err := a.LoadCanvasModel(ctx, fakeslack.CanvasImage); !errors.Is(err, ErrNoQuipThread) {
			t.Errorf("a file that isn't a canvas: %v", err)
		}
	})

	// The model is held only to read or change it, never across a call: a
	// reader doesn't wait on a fetch-latest in flight (the review of B1: the
	// lock was held across load-data and fetch-latest, so CanvasModel, called
	// from the frame, would have waited out the network).
	t.Run("ModelReadsDuringCalls", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		if err := a.LoadCanvasModel(ctx, fakeslack.CanvasShared); err != nil {
			t.Fatal(err)
		}
		q := a.quipCanvas(fakeslack.CanvasShared)
		if q == nil {
			t.Fatal("no model state after a load")
		}
		before := fs.CallCount("canvas/fetch-latest")
		fs.SetFault("canvas/fetch-latest", fakeslack.Fault{Delay: 2 * time.Second, Times: 1})
		done := make(chan error, 1)
		go func() { done <- a.fetchCanvasModel(ctx, fakeslack.CanvasShared, q) }()
		deadline := time.Now().Add(5 * time.Second)
		for fs.CallCount("canvas/fetch-latest") == before {
			if time.Now().After(deadline) {
				t.Fatal("fetch-latest never went out")
			}
			time.Sleep(5 * time.Millisecond)
		}
		start := time.Now()
		read := false
		a.CanvasModel(fakeslack.CanvasShared, func(d *quip.Doc) { read = d != nil })
		if waited := time.Since(start); !read || waited > 500*time.Millisecond {
			t.Errorf("CanvasModel during a fetch: read a model %v, after %v", read, waited)
		}
		if err := <-done; err != nil {
			t.Errorf("the fetch: %v", err)
		}
	})

	// The canvas watch is subscribed when ensureCanvasWatch returns, so the
	// document_update a canvas call brings isn't missed: subscribing was the
	// watch goroutine's first step, and a push that came before it was lost
	// (TestCanvasModelFollowsEdits flaked so, full-test 45242101565).
	t.Run("ModelWatchSubscribedAtOnce", func(t *testing.T) {
		a, _ := canvasApp(t)
		n0 := rawTapCount(a)
		a.ensureCanvasWatch()
		if n := rawTapCount(a); n != n0+1 {
			t.Errorf("%d raw subscribers once ensureCanvasWatch returned, want %d", n, n0+1)
		}
		a.ensureCanvasWatch()
		if n := rawTapCount(a); n != n0+1 {
			t.Errorf("%d raw subscribers after a second ensureCanvasWatch, want %d", n, n0+1)
		}
	})
}

// FileChannelKind is what Slack's RedirectFileChannel reads of a file
// channel: a canvas's, a list's, or neither. A held document_mention
// names a canvas only until files.info says otherwise; a stored file
// channel whose files.info hasn't answered waits. ListRecordOf is the
// record a list's comment message belongs to: its thread root's
// slack_list, else the loaded list's record with that thread_ts.
func TestFileChannelKind(t *testing.T) {
	a, _ := testApp(t)
	const fch, fid = "C0FILE0002", "F0FILE0002"
	mention := slack.Message{Type: "message", TS: "10.1", Subtype: "document_mention",
		DocumentMention: &slack.MessageDocumentMention{FileID: fid, SectionID: "temp:C:S1"}}
	root := slack.Message{Type: "message", TS: "30.1", ThreadTS: "30.1", Subtype: "list_record_comment",
		SlackList: &slack.MessageSlackList{ListID: fid, ListRecordID: "Rec0001"}}
	reply := slack.Message{Type: "message", TS: "30.5", ThreadTS: "30.1"}

	if _, kind, wait := a.FileChannelKind("C1", "10.1"); kind != "" || wait {
		t.Errorf("an ordinary channel: %q, wait %v", kind, wait)
	}
	if _, kind, wait := a.FileChannelKind(fch, ""); kind != "" || wait {
		t.Errorf("a file channel neither the store nor files.info knows: %q, wait %v; want neither", kind, wait)
	}
	a.S.PutFetched(fch, []slack.Message{mention, root, reply}, a.S.LiveSeq())
	a.S.PutConv(slack.Conversation{ID: fch, IsChannel: true, IsGroup: true, IsPrivate: true, IsFile: true, IsMember: true})
	if f, kind, wait := a.FileChannelKind(fch, "10.1"); kind != "canvas" || wait || f != fid {
		t.Errorf("a held mention before files.info: %q %q %v, want the canvas %s", f, kind, wait, fid)
	}
	if f, kind, wait := a.FileChannelKind(fch, ""); kind != "" || !wait || f != fid {
		t.Errorf("before files.info: %q %q %v, want to wait on %s", f, kind, wait, fid)
	}
	a.S.PutCanvasRef(fid, richtext.CanvasRef{Kind: "list", Status: "normal"})
	if f, kind, wait := a.FileChannelKind(fch, "10.1"); kind != "list" || wait || f != fid {
		t.Errorf("a held mention whose file files.info says is a list: %q %q %v, want the list", f, kind, wait)
	}
	if _, ok, wait := a.CanvasOfJump(fch, "10.1"); ok || wait {
		t.Errorf("CanvasOfJump on a list's file channel: canvas %v, wait %v", ok, wait)
	}
	for _, c := range []struct{ name, thread, ts, rec string }{
		{"a reply in the record's thread", "30.1", "30.5", "Rec0001"},
		{"the thread's root", "", "30.1", "Rec0001"},
		{"a message of no record", "", "10.1", ""},
		{"a message the store lacks", "", "99.9", ""},
	} {
		if rec := a.ListRecordOf(fch, c.thread, c.ts); rec != c.rec {
			t.Errorf("%s: record %q, want %q", c.name, rec, c.rec)
		}
	}
	st := a.lists()
	st.mu.Lock()
	st.docs[fid] = &ListDoc{Records: []lists.Record{{ID: "Rec0002", ThreadTS: "40.1"}}}
	st.mu.Unlock()
	if rec := a.ListRecordOf(fch, "40.1", "40.7"); rec != "Rec0002" {
		t.Errorf("a reply whose root the store lacks: record %q, want the loaded list's Rec0002", rec)
	}
	a.S.PutCanvasRef(fid, richtext.CanvasRef{Kind: "", Status: "deleted"})
	if _, kind, wait := a.FileChannelKind(fch, ""); kind != "" || wait {
		t.Errorf("a file that's gone: %q, wait %v; want neither (the conversation)", kind, wait)
	}
}
