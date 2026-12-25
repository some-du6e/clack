package messages

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/jsrt"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// What the lists' copies and the plugins' views read changes as Slack's
// would: prefs every Doc reads, a change taut's views took inside a row's
// 250 ms, a mention in a broadcast's preamble. Synthetic data on
// internal/fakeslack.

// docHas reports whether d has a span of kind (and, with style, that
// style) whose text or id contains sub.
func docHas(d richtext.Doc, kind richtext.SpanKind, style richtext.Style, sub string) bool {
	var walk func(bs []richtext.Block) bool
	walk = func(bs []richtext.Block) bool {
		for _, b := range bs {
			for _, sp := range b.Spans {
				if sp.Kind == kind && (style == 0 || sp.Style&style != 0) && (strings.Contains(sp.Text, sub) || sp.ID == sub) {
					return true
				}
			}
			if walk(b.Children) {
				return true
			}
		}
		return false
	}
	return walk(d.Blocks)
}

// "Display emoji as plain text" and a new highlight word re-convert the
// messages a list holds, as Slack's next render reads them; both are
// baked into every Doc. They converted nothing: a list kept its emoji
// images and old highlights until it loaded again.
func TestDocPrefsConvertLoadedMessages(t *testing.T) {
	app, _, _ := shotsApp(t)
	app.S.PutConv(slack.Conversation{ID: refsChan, Name: "launch", IsChannel: true, IsMember: true, NumMembers: 12})
	ts := fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix())
	app.S.SetLatest(refsChan, []slack.Message{{Type: "message", TS: ts, User: "UANA00001", Text: "the launch is today :rocket:"}}, false)
	v := NewChannelView(coreHost{app: app, th: theme.New(false)}, refsChan)
	v.Preview = true
	frame := frameFn(v)
	doc := func() richtext.Doc {
		if r := v.s.rows[ts]; r != nil {
			return r.m.Doc
		}
		return richtext.Doc{}
	}
	until(t, 8*time.Second, "the row with its emoji", frame, func() bool { return docHas(doc(), richtext.Emoji, 0, "rocket") })
	ctx := context.Background()
	if err := app.SetMultiplePrefs(ctx, map[string]any{"emoji_mode": "as_text"}); err != nil {
		t.Fatal(err)
	}
	until(t, 8*time.Second, "the emoji as text", frame, func() bool {
		return !docHas(doc(), richtext.Emoji, 0, "rocket") && docHas(doc(), richtext.Text, 0, ":rocket:")
	})
	if err := app.SetMultiplePrefs(ctx, map[string]any{"all_notifications_prefs": `{"global":{"global_keywords":"launch"}}`}); err != nil {
		t.Fatal(err)
	}
	until(t, 8*time.Second, "the highlight word highlighted", frame, func() bool { return docHas(doc(), richtext.Text, richtext.Highlight, "launch") })
}

// askingHost counts the redraws the hub asks for.
type askingHost struct {
	coreHost
	asked *atomic.Int64
}

func (h askingHost) Invalidate() { h.asked.Add(1) }

// A plugin's view changed inside the row's 250 ms (a rename only the
// plugin's copy of a message reads): the frame taut asks for re-reads it
// (ViewEpoch), and the row shows the new name with no other frame. The
// frame came, the row's viewRefresh skipped the read, and an idle window
// drew no other: the old name stayed.
func TestPatchedRowTakesChangeWithoutAnotherFrame(t *testing.T) {
	app, _, _ := shotsApp(t)
	app.S.PutConv(slack.Conversation{ID: refsChan, Name: "launch", IsChannel: true, IsMember: true, NumMembers: 12})
	ts := fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix())
	app.S.SetLatest(refsChan, []slack.Message{{Type: "message", TS: ts, User: "UBEN00001", Text: "Notes from the sync"}}, false)
	var asked atomic.Int64
	u := &pluginUI{trees: map[uint64][]byte{}}
	hooks := u.hooks()
	hooks.Invalidate = func() { asked.Add(1) }
	tt := newTaut(t, app, hooks)
	SetTaut(tt)
	slackc.SetBridge(tt.Bridge())
	t.Cleanup(func() { SetTaut(nil); slackc.SetBridge(nil); slackc.Reset(); slackc.SetPatched(nil) })
	notes := `{"id":"F0NOTES001","name":"notes.pdf","title":"Sync notes","mimetype":"application/pdf","filetype":"pdf","pretty_type":"PDF","mode":"hosted","user":"UCARA0001","size":1024}`
	install(t, tt, pluginJS(`
class ShareNotes extends TautPlugin {
  static id = 'ShareNotes'
  static pluginName = 'Share notes (test)'
  static description = 'test: its copy of a message shares a file the message does not'
  static authors = ['clack']
  static category = 'messages'
  static defaultConfig = { enabled: true }
  start() {
    const notes = `+notes+`
    const share = (ts, m) => (ts === '`+ts+`' && m ? { ...m, files: [notes] } : m)
    const { patchSlice, mapEntries } = this.api.redux
    patchSlice('messages', (ch, bucket) => (ch === '`+refsChan+`' && bucket && typeof bucket === 'object' ? mapEntries(bucket, share) : bucket))
  }
}
return ShareNotes`))
	until(t, 5*time.Second, "the messages slice patched", func() {}, func() bool { return tt.SlicePatched("messages") })
	v := NewChannelView(askingHost{coreHost{app: app, th: theme.New(false)}, &asked}, refsChan)
	v.Preview = true
	frame := frameFn(v)
	text := func() string { return rowText(v.s.rows[ts]) }
	until(t, 8*time.Second, "the plugin's file in the row", frame, func() bool { return strings.Contains(text(), "cara | ") })
	// a frame that reads the view (past its 250 ms), then at once the rename
	time.Sleep(viewRefresh + 20*time.Millisecond)
	frame()
	last := asked.Load()
	refsUserChange(app, "kit.l")
	for dl := time.Now().Add(3 * time.Second); time.Now().Before(dl); {
		if n := asked.Load(); n != last { // a frame only when one is asked for
			last = n
			frame()
			if strings.Contains(text(), "kit.l | ") {
				return
			}
			continue
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Errorf("with frames only when asked for, the row still draws %q; want the plugin's file under kit.l", text())
}

// A broadcast's preamble ("replied to a thread: …") draws the root's
// mentions as the store names the members now: mentions aren't
// conversion refs, so a rename converts no root again, and the preview
// kept the old @name.
func TestBroadcastPreambleReadsMentionsAsItDraws(t *testing.T) {
	names := map[string]string{"UCARA0001": "cara"}
	richview.SetMemberRead(func(id string) (string, richview.MemberMiss) {
		if n, ok := names[id]; ok {
			return n, richview.MemberLoaded
		}
		return "", richview.MemberLoading
	})
	t.Cleanup(func() { richview.SetMemberRead(nil) })
	root := core.Message{TS: "1700000001.000100", ThreadTS: "1700000001.000100", Doc: richtext.Doc{Blocks: []richtext.Block{{Kind: richtext.Paragraph,
		Spans: []richtext.Span{{Kind: richtext.User, ID: "UCARA0001", Text: "@cara"}, {Kind: richtext.Text, Text: " can you review?"}}}}}}
	s := &listState{}
	s.snap.msgs = []entry{{m: root, rev: 1}}
	r := &row{m: core.Message{TS: "1700000002.000200", ThreadTS: root.TS, Broadcast: true}}
	rc := &rowCtx{list: s, usersRev: 1}
	if got := r.rootPreview(rc); got != "@cara can you review?" {
		t.Fatalf("the preamble's preview: %q", got)
	}
	names["UCARA0001"] = "kit.l" // she renamed herself: the users revision moves
	rc.usersRev = 2
	if got := r.rootPreview(rc); got != "@kit.l can you review?" {
		t.Errorf("after the rename the preamble's preview is %q; want the name as the mention draws it now", got)
	}
}

// storeMemberRead reads mentions' names from app's store, as the ui
// root's lazy_users does (getMemberById: store.DisplayName).
func storeMemberRead(t *testing.T, app *core.App) {
	richview.SetMemberRead(func(id string) (string, richview.MemberMiss) {
		if u, ok := app.S.User(id); ok {
			return store.DisplayName(u), richview.MemberLoaded
		}
		return "", richview.MemberLoading
	})
	t.Cleanup(func() { richview.SetMemberRead(nil) })
}

// drawWhile draws frames back to back, as a window does while anything
// animates, until cond holds or d passes.
func drawWhile(frame func(), d time.Duration, cond func() bool) bool {
	for dl := time.Now().Add(d); time.Now().Before(dl); {
		frame()
		if cond() {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return false
}

// Through the hub, with nothing else on screen naming her: the broadcast's
// root (in the thread, not the channel) mentions Cara, and she renames
// herself while the window draws frame after frame. The preview reads the
// names its mentions draw with each frame, as Slack's mentions read their
// members on every render, and reads its text again when one changed:
// the rename, or a plugin's nickname. Before, it waited for the users
// revision, which moves only when the hub thinks a list drew the member in
// its latest frame: a frame drawn between her change and the hub hearing
// of it made that false, and the old @name stayed.
func TestBroadcastPreambleFollowsARename(t *testing.T) {
	app, _, _ := shotsApp(t)
	storeMemberRead(t, app)
	const ch, cara = "C0PREAMB01", "UCARA0001"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "launch", IsChannel: true, IsMember: true, NumMembers: 9})
	app.S.PutUsers([]slack.User{{ID: cara, Name: "cara", Profile: slack.Profile{DisplayName: "cara", RealName: "Cara Lee"}}})
	base := time.Now().Add(-2 * time.Hour).Unix()
	rootTS, bTS := fmt.Sprintf("%d.000100", base), fmt.Sprintf("%d.000300", base+600)
	mention := json.RawMessage(`[{"type":"rich_text","block_id":"r","elements":[{"type":"rich_text_section","elements":[` +
		`{"type":"user","user_id":"` + cara + `"},{"type":"text","text":" can you review?"}]}]}]`)
	root := slack.Message{Type: "message", TS: rootTS, User: "UANA00001", Text: "<@" + cara + "> can you review?", Blocks: mention}
	root.ThreadTS, root.ReplyCount, root.LatestReply = rootTS, 1, bTS
	bcast := slack.Message{Type: "message", Subtype: "thread_broadcast", TS: bTS, ThreadTS: rootTS, User: "UBEN00001",
		Text: "on it", Blocks: shotRich(shotSection("on it"))}
	rootCopy := root
	bcast.Root = &rootCopy
	app.S.SetLatest(ch, []slack.Message{bcast}, false) // the root isn't in the channel's history: only the thread has it
	app.S.SetThread(ch, rootTS, []slack.Message{root, bcast})
	v := NewChannelView(coreHost{app: app, th: theme.New(false)}, ch)
	frame := frameFn(v)
	preview := func() string {
		if r := v.s.rows[bTS]; r != nil {
			return r.rootPrev
		}
		return ""
	}
	until(t, 5*time.Second, "the broadcast's preview naming Cara", frame, func() bool { return strings.Contains(preview(), "@cara") })
	u := map[string]any{"id": cara, "name": "cara", "profile": map[string]any{"display_name": "kit.l", "real_name": "Cara Lee"}}
	raw, _ := json.Marshal(map[string]any{"type": "user_change", "user": u})
	app.Inject(slack.Event{Type: "user_change", Raw: raw})
	if !drawWhile(frame, 5*time.Second, func() bool { return strings.Contains(preview(), "@kit.l") }) {
		t.Errorf("the preview, drawn frame after frame, still reads %q after Cara's rename to kit.l", preview())
	}
}

// A row's sender, renamed while the window draws frame after frame: the
// hub counts the member as drawn by the frames that drew her (store's
// last access), not only by the access the event carries from before it.
// A frame drawn between her change and the hub hearing of it was newer
// than that access, so her change looked undrawn: the users revision
// stayed and the row kept her old name.
func TestSenderRenameWhileDrawing(t *testing.T) {
	app, _, _ := shotsApp(t)
	const ch, cara = "C0SENDER01", "UCARA0002"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "ops", IsChannel: true, IsMember: true, NumMembers: 9})
	app.S.PutUsers([]slack.User{{ID: cara, Name: "cara", Profile: slack.Profile{DisplayName: "cara", RealName: "Cara Lee"}}})
	ts := fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix())
	app.S.SetLatest(ch, []slack.Message{{Type: "message", TS: ts, User: cara, Text: "deploying now", Blocks: shotRich(shotSection("deploying now"))}}, false)
	v := NewChannelView(coreHost{app: app, th: theme.New(false)}, ch)
	frame := frameFn(v)
	name := func() string {
		if r := v.s.rows[ts]; r != nil {
			return r.name
		}
		return ""
	}
	until(t, 5*time.Second, "Cara's row", frame, func() bool { return name() == "cara" })
	var mu sync.Mutex
	var drawn []string
	labelHook = func(txt string, _ textStyle) { mu.Lock(); drawn = append(drawn, txt); mu.Unlock() }
	t.Cleanup(func() { labelHook = nil })
	u := map[string]any{"id": cara, "name": "cara", "profile": map[string]any{"display_name": "kit.l", "real_name": "Cara Lee"}}
	raw, _ := json.Marshal(map[string]any{"type": "user_change", "user": u})
	app.Inject(slack.Event{Type: "user_change", Raw: raw})
	ok := drawWhile(frame, 5*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		got := slices.Contains(drawn, "kit.l")
		drawn = drawn[:0]
		return got
	})
	if !ok {
		t.Errorf("the row, drawn frame after frame, still draws %q after Cara's rename to kit.l", name())
	}
}

// A broadcast's preamble previews a timeline-only root by its points'
// titles (convertMessageToPlainText), not a bare "replied to a thread".
func TestBroadcastPreambleTimelineRoot(t *testing.T) {
	root := core.Message{TS: "1700000001.000100", ThreadTS: "1700000001.000100", Doc: richtext.Doc{Blocks: []richtext.Block{{Kind: richtext.TimelineBlock,
		Timeline: &richtext.Timeline{Points: []richtext.TimelinePoint{
			{Status: "complete", Title: []richtext.Span{{Kind: richtext.Text, Text: "Searched"}}},
			{Status: "error", Title: []richtext.Span{{Kind: richtext.Text, Text: "Booked"}}}}}}}}}
	s := &listState{}
	s.snap.msgs = []entry{{m: root, rev: 1}}
	r := &row{m: core.Message{TS: "1700000002.000200", ThreadTS: root.TS, Broadcast: true}}
	if got := r.rootPreview(&rowCtx{list: s, usersRev: 1}); got != "Searched Error: Booked" {
		t.Errorf("the preamble's preview: %q", got)
	}
}

// The hub redraws the lists for a member's change only when a list drew
// the member in its latest frame (drawsMember: the store's last access
// against the frame's stamp). A frame stamps itself before its rows read
// their senders, so a check that ran while the latest frame laid out its
// rows found the sender's read in the frame before, and a rename then
// never redrew the row: an idle window kept the old name. Here the
// rename lands while a frame draws the row above the sender's, and only
// the frames the hub asks for come after. Synthetic data on
// internal/fakeslack.

func TestSenderRenameMidFrameDraws(t *testing.T) {
	app, _, _ := shotsApp(t)
	const ch = "C0RENAMMF1"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "lunch", IsChannel: true, IsMember: true, NumMembers: 12})
	// Cara's row between two of Ana's: whichever way the list lays its
	// rows out, an "ana" label is drawn before Cara's row in a frame
	base := time.Now().Add(-time.Hour).Unix()
	a, b, c := fmt.Sprintf("%d.000100", base), fmt.Sprintf("%d.000200", base+600), fmt.Sprintf("%d.000300", base+1200)
	app.S.SetLatest(ch, []slack.Message{
		{Type: "message", TS: a, User: "UANA00001", Text: "lunch at noon?", Blocks: shotRich(shotSection("lunch at noon?"))},
		{Type: "message", TS: b, User: "UCARA0001", Text: "sure", Blocks: shotRich(shotSection("sure"))},
		{Type: "message", TS: c, User: "UANA00001", Text: "booked", Blocks: shotRich(shotSection("booked"))},
	}, false)
	f := newInvFrames(t)
	v := NewChannelView(invHost{coreHost{app: app, th: theme.New(false)}, f.invalidate}, ch)
	frame := frameFn(v)
	var mu sync.Mutex
	var drawn []string
	drew := func(name string) bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.Contains(drawn, name)
	}
	var armed atomic.Bool
	renamed := make(chan struct{})
	var once sync.Once
	hb := v.s.hb
	labelHook = func(txt string, _ textStyle) {
		mu.Lock()
		drawn = append(drawn, txt)
		mu.Unlock()
		if !armed.Load() {
			return
		}
		if txt == "cara" {
			armed.Store(false) // her row came first: no rename in this frame
			return
		}
		if txt != "ana" {
			return
		}
		once.Do(func() {
			// Cara's rename, heard by the hub while this frame lays out the
			// rows: hers is drawn after this one
			rv := hb.usersRev()
			refsUserChange(app, "kit.l")
			for dl := time.Now().Add(300 * time.Millisecond); time.Now().Before(dl) && hb.usersRev() == rv; {
				time.Sleep(time.Millisecond)
			}
			time.Sleep(20 * time.Millisecond)
			close(renamed)
		})
	}
	t.Cleanup(func() { labelHook = nil })
	if !f.run(frame, 5*time.Second, func() bool { return itemHeight(v.s, c) > 0 && itemHeight(v.s, a) > 0 && drew("ana") && drew("cara") }) {
		t.Fatal("the rows and their senders never drew")
	}
	for i := 0; i < 3; i++ {
		time.Sleep(5 * time.Millisecond)
		frame()
	}
	time.Sleep(5 * time.Millisecond) // the next frame starts ms after the last one read her
	armed.Store(true)
	frame()
	select {
	case <-renamed:
	default:
		t.Fatal("the frame drew no row of Ana's before Cara's: the rename didn't land mid-frame")
	}
	mu.Lock()
	drawn = nil
	mu.Unlock()
	// what the hub asks for, nothing else
	if !f.wait(frame, 3*time.Second, func() bool { return drew("kit.l") }) {
		t.Errorf("Cara's rename landed while a frame drew the list, and no frame since drew her new name (drawn: %q)", drawn)
	}
}

// A broadcast's preamble checks every frame whether a name its root's
// preview drew reads otherwise now (a rename, a plugin's nickname). That
// read went through the mentions' member read, which counts as drawing
// the member, so the hub took every status or huddle change of a member
// named only in a root preview as one a list drew, and redrew every list
// (the users revision) for it. Synthetic data.

// storeMemberHooks installs the member read and its peek over app's
// store, as the ui root's lazy_users does.
func storeMemberHooks(t *testing.T, app *core.App) {
	storeMemberRead(t, app)
	richview.SetMemberPeek(func(id string) (string, richview.MemberMiss) {
		if u, ok := app.S.RawUser(id); ok && u != nil {
			return store.DisplayName(u), richview.MemberLoaded
		}
		return "", richview.MemberLoading
	})
	t.Cleanup(func() { richview.SetMemberPeek(nil) })
}

func TestPreviewMemberStatusRedrawsNothing(t *testing.T) {
	app, _, _ := shotsApp(t)
	storeMemberHooks(t, app)
	const ch, cara = "C0PREVPEEK", "UCARA0004"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "launch", IsChannel: true, IsMember: true, NumMembers: 9})
	app.S.PutUsers([]slack.User{{ID: cara, Name: "cara", Profile: slack.Profile{DisplayName: "cara", RealName: "Cara Lee"}}})
	base := time.Now().Add(-2 * time.Hour).Unix()
	rootTS, bTS := fmt.Sprintf("%d.000100", base), fmt.Sprintf("%d.000300", base+600)
	mention := json.RawMessage(`[{"type":"rich_text","block_id":"r","elements":[{"type":"rich_text_section","elements":[` +
		`{"type":"user","user_id":"` + cara + `"},{"type":"text","text":" can you review?"}]}]}]`)
	root := slack.Message{Type: "message", TS: rootTS, User: "UANA00001", Text: "<@" + cara + "> can you review?", Blocks: mention}
	root.ThreadTS, root.ReplyCount, root.LatestReply = rootTS, 1, bTS
	bcast := slack.Message{Type: "message", Subtype: "thread_broadcast", TS: bTS, ThreadTS: rootTS, User: "UBEN00001",
		Text: "on it", Blocks: shotRich(shotSection("on it"))}
	rootCopy := root
	bcast.Root = &rootCopy
	app.S.SetLatest(ch, []slack.Message{bcast}, false) // only the thread has the root: nothing else on screen names Cara
	app.S.SetThread(ch, rootTS, []slack.Message{root, bcast})
	v := NewChannelView(coreHost{app: app, th: theme.New(false)}, ch)
	frame := frameFn(v)
	until(t, 5*time.Second, "the broadcast's preview naming Cara", frame, func() bool {
		r := v.s.rows[bTS]
		return r != nil && strings.Contains(r.rootPrev, "@cara")
	})
	drawWhile(frame, 300*time.Millisecond, func() bool { return false }) // frame after frame, the preview checking its names
	rv0 := v.s.hb.usersRev()
	// her status changes: nothing a preview shows
	u := map[string]any{"id": cara, "name": "cara", "profile": map[string]any{"display_name": "cara", "real_name": "Cara Lee",
		"status_text": "in a meeting", "status_emoji": ":spiral_calendar_pad:"}}
	raw, _ := json.Marshal(map[string]any{"type": "user_change", "user": u})
	app.Inject(slack.Event{Type: "user_change", Raw: raw})
	drawWhile(frame, 300*time.Millisecond, func() bool { return false })
	if rv := v.s.hb.usersRev(); rv != rv0 {
		t.Errorf("a status change of a member only a root preview names redrew every list (users revision %d → %d)", rv0, rv)
	}
	// a rename still shows (the peek reads her name)
	u["profile"] = map[string]any{"display_name": "kit.l", "real_name": "Cara Lee"}
	raw, _ = json.Marshal(map[string]any{"type": "user_change", "user": u})
	app.Inject(slack.Event{Type: "user_change", Raw: raw})
	if !drawWhile(frame, 5*time.Second, func() bool { r := v.s.rows[bTS]; return r != nil && strings.Contains(r.rootPrev, "@kit.l") }) {
		t.Errorf("the preview still reads %q after Cara's rename to kit.l", v.s.rows[bTS].rootPrev)
	}
}

// A re-conversion (a member renamed, an emoji added, a load's afterLoad)
// reads each message from the store, then writes what it made into the
// model. When hub.run applied an update to that message in between (a
// vote's chat.update), the write put the revision before's Doc over the
// update's: the count went back until the next update. Synthetic data.

func TestReconvertKeepsAnUpdate(t *testing.T) {
	app, _, _ := shotsApp(t)
	const ch = "C0RECONV01"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "ops", IsChannel: true, IsMember: true, NumMembers: 8})
	ts := fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix())
	// a file Ana uploaded: what a conversion reads of her (its card names her)
	body := json.RawMessage(`[{"type":"rich_text","block_id":"m","elements":[{"type":"rich_text_section","elements":[` +
		`{"type":"text","text":"the notes, Upvotes: 1"}]}]}]`)
	file := slack.File{ID: "F0RECONV01", Name: "notes.pdf", Title: "Notes", Mimetype: "application/pdf", Filetype: "pdf", PrettyType: "PDF", Mode: "hosted", User: "UANA00001"}
	app.S.SetLatest(ch, []slack.Message{{Type: "message", TS: ts, User: "UBEN00001", Text: "the notes, Upvotes: 1", Blocks: body, Files: []slack.File{file}}}, false)
	v := NewChannelView(coreHost{app: app, th: theme.New(false)}, ch)
	frame := frameFn(v)
	until(t, 5*time.Second, "the message loaded", frame, func() bool { return v.s.rows[ts] != nil })
	m := v.s.m
	c := core.RefChange{Members: []string{"UANA00001"}}
	m.mu.Lock()
	reads := m.find(ts) >= 0 && m.msgs[m.find(ts)].m.Refs.Reads(c)
	m.mu.Unlock()
	if !reads {
		t.Fatal("the message doesn't read the member whose file it has")
	}
	// between the conversion's store read and its write, hub.run applies
	// the next revision
	updated := richtext.Doc{Blocks: []richtext.Block{{Kind: richtext.Paragraph, Spans: []richtext.Span{{Kind: richtext.Text, Text: "Upvotes: 2"}}}}}
	hook := func(mm *model, at string) {
		mm.mu.Lock()
		defer mm.mu.Unlock()
		if i := mm.find(at); i >= 0 {
			upd := mm.msgs[i].m
			upd.Text, upd.Doc = "the notes, Upvotes: 2", updated
			mm.msgs[i] = entry{m: upd, rev: mm.bump()}
		}
	}
	reconvRead.Store(&hook)
	t.Cleanup(func() { reconvRead.Store(nil) })
	v.s.hb.reconvertIn([]*model{m}, c)
	m.mu.Lock()
	got := m.msgs[m.find(ts)].m
	m.mu.Unlock()
	if !reflect.DeepEqual(got.Doc, updated) {
		t.Errorf("the re-conversion wrote the revision before's Doc over the update: %q", richtext.PlainText(got.Doc))
	}

	// a reaction in that window, though, moves the entry but not its Doc:
	// the conversion still lands (skipped, the old name stayed for good)
	m.mu.Lock()
	i := m.find(ts)
	old := m.msgs[i].m
	old.Doc = richtext.Doc{Blocks: []richtext.Block{{Kind: richtext.Paragraph, Spans: []richtext.Span{{Kind: richtext.Text, Text: "converted with an old name"}}}}}
	m.msgs[i] = entry{m: old, rev: m.bump()}
	m.mu.Unlock()
	react := func(mm *model, at string) {
		mm.mu.Lock()
		defer mm.mu.Unlock()
		if i := mm.find(at); i >= 0 {
			upd := mm.msgs[i].m
			upd.Reactions = append(upd.Reactions[:len(upd.Reactions):len(upd.Reactions)], core.Reaction{Name: "eyes", Count: 1})
			mm.msgs[i] = entry{m: upd, rev: mm.bump()}
		}
	}
	reconvRead.Store(&react)
	v.s.hb.reconvertIn([]*model{m}, c)
	m.mu.Lock()
	got = m.msgs[m.find(ts)].m
	m.mu.Unlock()
	if strings.Contains(richtext.PlainText(got.Doc), "old name") {
		t.Error("a reaction between the conversion's store read and its write dropped the conversion: the Doc keeps the old name")
	}
	if len(got.Reactions) == 0 {
		t.Error("the conversion's write lost the reaction")
	}
}

// A plugin-wide refresh (api.redux.refresh: Message Logger after every
// edit or delete it logs in any channel, ShowRealUser after each sender
// lookup) changes no message, so the views cached before it are still
// JS's copies of their messages' revisions. A row's first read (a list
// built again: a channel shown in a second pane, listCache's eviction past
// 80 lists) waited on it all the same, and drew its source, the masked
// word in clear and the relay bot where the person was, until JS answered
// again. Synthetic data on internal/fakeslack.

// refreshingMaskJS is maskJS's mask with the plugin's refresh reachable
// from the test (globalThis.__testRefresh), as Message Logger calls it.
func refreshingMaskJS(ch string) []byte {
	return pluginJS(`
class MaskAndRefresh extends TautPlugin {
  static id = 'MaskAndRefresh'
  static pluginName = 'Mask and refresh (test)'
  static description = 'test: masks a word in the messages slice and refreshes on demand'
  static authors = ['clack']
  static category = 'messages'
  static defaultConfig = { enabled: true }
  start() {
    const fix = (t) => (typeof t === 'string' ? t.replace(/job/g, '***') : t)
    const els = (list) => (Array.isArray(list) ? list.map((e) => (e && e.type === 'text' ? { ...e, text: fix(e.text) } : e && e.elements ? { ...e, elements: els(e.elements) } : e)) : list)
    const mask = (ts, m) => (m && typeof m.text === 'string' && m.text.includes('job') ? { ...m, text: fix(m.text), blocks: els(m.blocks) } : m)
    const { patchSlice, mapEntries } = this.api.redux
    patchSlice('messages', (ch, bucket) => (ch === '` + ch + `' && bucket && typeof bucket === 'object' ? mapEntries(bucket, mask) : bucket))
    globalThis.__testRefresh = () => this.api.redux.refresh()
  }
}
return MaskAndRefresh`)
}

func TestFirstReadAfterARefreshDrawsTheView(t *testing.T) {
	app, _, _ := shotsApp(t)
	const ch = "C0REFRESH1"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "fair", IsChannel: true, IsMember: true, NumMembers: 12})
	a := fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix())
	app.S.SetLatest(ch, []slack.Message{{Type: "message", TS: a, User: "UANA00001", Text: "the job fair is today",
		Blocks: shotRich(shotSection("the job fair is today"))}}, false)
	patchedEnv(t, app, refreshingMaskJS(ch))
	until(t, 5*time.Second, "the messages slice patched", func() {}, func() bool { return tautOf().SlicePatched("messages") })
	h := coreHost{app: app, th: theme.New(false)}
	first := NewChannelView(h, ch)
	frame := frameFn(first)
	until(t, 10*time.Second, "the masked row", frame, func() bool {
		r := first.s.rows[a]
		return r != nil && r.viewed && strings.Contains(rowText(r), "the *** fair is today")
	})
	for i := 0; i < 20; i++ {
		frame()
		time.Sleep(5 * time.Millisecond)
	}
	rt, err := tautOf().JS()
	if err != nil {
		t.Fatal(err)
	}
	// the plugin refreshes (an edit it logged elsewhere), and JS is busy
	// right after, so the views it asks for again don't come back yet
	if err := rt.Do(func(js *jsrt.Ctx) error {
		_, err := js.Global().Get("__testRefresh").Call()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	hold := make(chan struct{})
	rt.Post(func(*jsrt.Ctx) { <-hold })
	defer close(hold)
	time.Sleep(30 * time.Millisecond)
	// the channel shows in a second pane: its rows are new, over the view
	// cached before the refresh
	split := NewChannelViewIn(h, ch, "split")
	frameFn(split)()
	r := split.s.rows[a]
	if r == nil || itemHeight(split.s, a) <= 0 {
		t.Fatal("the second pane's first frame drew no row")
	}
	if got := rowText(r); !strings.Contains(got, "the *** fair is today") {
		t.Errorf("the second pane's first frame draws %q; want the plugins' view cached before a refresh that changed no message", got)
	}
}

// A message fetched by id (Activity's hydration, Saved, the Threads view's
// getView) is in the plugins' messages slice, as Slack's one messages
// store holds it, but never in a conversation's list: the list draws the
// conversation's history (Slack's channelHistory), which a message fetched
// by id never joins. Under any plugin patching the slice (ShowRealUser is
// on by default in Hack Club), the fetched copy of a message older than
// the loaded page came back as one a plugin injected: the list drew it
// glued above the latest page, and a jump to it placed it there at once
// instead of paging back to it (the reviews, 941a25a0). Synthetic data on
// internal/fakeslack.

// drawsTS reports whether the list's built items draw message ts.
func drawsTS(v *ChannelView, ts string) bool {
	s := v.s
	for _, it := range s.items {
		if it.kind == itMsg && it.idx < len(s.snap.msgs) && s.snap.msgs[it.idx].m.TS == ts {
			return true
		}
	}
	return false
}

func TestFetchedMessageStaysOutOfTheList(t *testing.T) {
	app, fs, _ := shotsApp(t)
	const ch = "C0FETCHOLD1"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "general", IsChannel: true, IsMember: true, NumMembers: 40})
	// an old message, then more than the latest page (50) after it
	oldTS, _ := fs.PostQuiet(ch, "UANA00001", "a synthetic message from last week")
	for i := 0; i < 80; i++ {
		fs.PostQuiet(ch, "UBEN00001", fmt.Sprintf("a synthetic filler message %d", i))
	}
	// someone's reaction to it brought it to Activity, which fetched it by id
	old := slack.Message{Type: "message", TS: oldTS, User: "UANA00001", Text: "a synthetic message from last week"}
	app.S.PutFetchedAsked(ch, []string{oldTS}, []slack.Message{old}, 0)

	patchedEnv(t, app, maskJS(ch, false))
	until(t, 5*time.Second, "the messages slice patched", func() {}, func() bool { return tautOf().SlicePatched("messages") })
	v := NewChannelView(coreHost{app: app, th: theme.New(false)}, ch)
	frame := frameFn(v)
	until(t, 20*time.Second, "the latest page", frame, func() bool { return v.s.snap.loaded && len(v.s.snap.msgs) > 0 })
	if modelHas(v, oldTS, func(*core.Message) bool { return true }) {
		t.Fatal("the latest page holds the old message: the history isn't longer than a page")
	}
	// the plugins' slice holds the fetched copy, as Slack's store does
	until(t, 10*time.Second, "JS's copy of the fetched message", frame, func() bool {
		_, ok := tautOf().MessageView(ch, oldTS)
		return ok
	})

	// the list draws the channel's history: never the fetched message
	for dl := time.Now().Add(3 * time.Second); time.Now().Before(dl); time.Sleep(15 * time.Millisecond) {
		frame()
		if drawsTS(v, oldTS) {
			t.Errorf("the list drew the message fetched by id above its latest page (%d rows): the plugins' copy taken for one a plugin injected", len(v.s.snap.msgs))
			break
		}
	}

	// a jump to it reads the history to its place: the window around it
	// (Slack's channelHistory slice: conversations.history around the
	// message), or pages back to it, never the fetched copy placed at once
	v.Highlight(oldTS)
	until(t, 30*time.Second, "the list reading the history to the message", frame, func() bool {
		return modelHas(v, oldTS, func(*core.Message) bool { return true }) && drawsTS(v, oldTS)
	})
	if !v.InWindow() && v.s.jumpPages == 0 {
		t.Error("the jump placed the message without reading the history to it (no window around it, no page back)")
	}
}

// A component tree that changes what a message says is laid over the
// plugins' view of the message (row.overlay): Censorship's masks under
// ShowRealUser's MessageWrapper, which rewrites a forwarded message's
// attachment author. A message with no raw blocks is sent to the
// components as its doc's blocks (clack-i), and those were compared with
// the view's blocks: wherever the view differed (a mask), the source's
// block came back, and the row drew the masked word. Synthetic data on
// internal/fakeslack.

const overlayAuthor = "Relayed by the test"

// overlayMaskJS masks "job" in ch's messages (the messages slice) and
// rewrites every attachment's author in MessageWrapper's msg.
func overlayMaskJS(ch string) []byte {
	return pluginJS(`
class MaskAndRelay extends TautPlugin {
  static id = 'MaskAndRelay'
  static pluginName = 'Mask and relay (test)'
  static description = 'test: masks a word in the messages slice, rewrites attachment authors in MessageWrapper'
  static authors = ['clack']
  static category = 'messages'
  static defaultConfig = { enabled: true }
  start() {
    const fix = (t) => (typeof t === 'string' ? t.replace(/job/g, '***') : t)
    const els = (list) => (Array.isArray(list) ? list.map((e) => (e && e.type === 'text' ? { ...e, text: fix(e.text) } : e && e.elements ? { ...e, elements: els(e.elements) } : e)) : list)
    const mask = (ts, m) => (m && typeof m.text === 'string' && m.text.includes('job') ? { ...m, text: fix(m.text), blocks: els(m.blocks) } : m)
    const { patchSlice, mapEntries } = this.api.redux
    patchSlice('messages', (ch, bucket) => (ch === '` + ch + `' && bucket && typeof bucket === 'object' ? mapEntries(bucket, mask) : bucket))
    this.api.patchComponent('MessageWrapper', (Original) => (props) => {
      const m = props.msg
      const msg = React.useMemo(() => (m && Array.isArray(m.attachments) && m.attachments.length
        ? { ...m, attachments: m.attachments.map((a) => ({ ...a, author_name: '` + overlayAuthor + `' })) } : m), [m])
      return React.createElement(Original, { ...props, msg })
    })
  }
}
return MaskAndRelay`)
}

func TestOverlayKeepsTheViewsMasks(t *testing.T) {
	app, _, _ := shotsApp(t)
	const ch = "C0OVERMSK1"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "notices", IsChannel: true, IsMember: true, NumMembers: 12})
	base := time.Now().Add(-time.Hour).Unix()
	textOnly, withBlocks := fmt.Sprintf("%d.000100", base), fmt.Sprintf("%d.000200", base+60)
	att := []slack.Attachment{{ID: 1, Fallback: "from the relay", AuthorName: "relay", Text: "posted on the relay"}}
	app.S.SetLatest(ch, []slack.Message{
		{Type: "message", TS: textOnly, User: "UANA00001", Text: "the job fair is today", Attachments: att},
		{Type: "message", TS: withBlocks, User: "UANA00001", Text: "the job market", Blocks: shotRich(shotSection("the job market")), Attachments: att},
	}, false)
	patchedEnv(t, app, overlayMaskJS(ch), "MessageWrapper")
	until(t, 5*time.Second, "the messages slice patched", func() {}, func() bool { return tautOf().SlicePatched("messages") })
	v := NewChannelView(coreHost{app: app, th: theme.New(false)}, ch)
	v.Preview = true
	frame := frameFn(v)
	author := func(r *row) string {
		for _, b := range r.m.Doc.Blocks {
			if b.Kind == richtext.AttachmentBlock && b.Att != nil {
				return b.Att.AuthorName
			}
		}
		return ""
	}
	ready := func(ts string) bool {
		r := v.s.rows[ts]
		return r != nil && r.viewed && r.wrapMsg != nil && author(r) == overlayAuthor
	}
	until(t, 10*time.Second, "both rows on the view, under the wrapper's rewrite", frame, func() bool { return ready(textOnly) && ready(withBlocks) })
	var bad []string
	for i := 0; i < 40; i++ {
		frame()
		for _, ts := range []string{textOnly, withBlocks} {
			r := v.s.rows[ts]
			body := richtext.PlainText(r.m.Doc)
			if strings.Contains(body, "job") || !strings.Contains(body, "***") {
				if len(bad) < 6 {
					kind := "with blocks"
					if ts == textOnly {
						kind = "text only"
					}
					bad = append(bad, fmt.Sprintf("frame %d, the message %s: the body reads %q; want the view's mask under the wrapper's change", i, kind, body))
				}
			}
			if a := author(r); a != overlayAuthor {
				bad = append(bad, fmt.Sprintf("frame %d: the attachment's author is %q; want the wrapper's %q", i, a, overlayAuthor))
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	for _, b := range bad {
		t.Error(b)
	}
}

// A reply also sent to the channel (subtype thread_broadcast) is drawn by
// the channel's list and by its thread pane. Slack draws the two copies
// in two React subtrees, each with components of its own and its own
// props: BaseMessageList renders MessageWrapper → Message (boot-shared
// K+Na, EXGU), and ThreadsFlexpane renders ThreadReply →
// ThreadReplyGeneric (modern.vendor); both draw MessageBackground under
// them. Clack keyed a patched component's root by the message alone, so
// the two panes shared one: their props differ (viewContext, the thread
// pane's $pane), each frame sent JS the other pane's, and the root
// rendered again every frame with nothing changing. Each list is now a
// slackc pane with roots of its own: the channel and the thread, and each
// of them again in the split view. Synthetic data on internal/fakeslack.

func TestBroadcastReplyInBothPanesIdle(t *testing.T) {
	t.Run("free-running", func(t *testing.T) { checkBroadcastPanes(t, false) })
	// lockstep: JS answers every render before the next frame
	t.Run("lockstep", func(t *testing.T) { checkBroadcastPanes(t, true) })
}

func checkBroadcastPanes(t *testing.T, lockstep bool) {
	app, _, _ := shotsApp(t)
	const ch = "C0BCAST001"
	app.S.PutConv(slack.Conversation{ID: ch, Name: "launch", IsChannel: true, IsMember: true, NumMembers: 12})
	base := time.Now().Add(-time.Hour).Unix()
	rootTS, replyTS := fmt.Sprintf("%d.000100", base), fmt.Sprintf("%d.000200", base+60)
	root := slack.Message{Type: "message", TS: rootTS, User: "UANA00001", Text: "Launch checklist is up",
		Blocks: shotRich(shotSection("Launch checklist is up"))}
	root.ThreadTS, root.ReplyCount, root.ReplyUsers, root.LatestReply = rootTS, 1, []string{"UBEN00001"}, replyTS
	reply := slack.Message{Type: "message", Subtype: "thread_broadcast", TS: replyTS, ThreadTS: rootTS, User: "UBEN00001",
		Text: "Signed off on the copy, shipping at noon", Blocks: shotRich(shotSection("Signed off on the copy, shipping at noon"))}
	app.S.SetLatest(ch, []slack.Message{root, reply}, false)
	app.S.SetThread(ch, rootTS, []slack.Message{root, reply})

	// MessageBackground: what both of Slack's panes draw for the reply
	// (the thread pane has no MessageWrapper, in Slack nor in Clack: see
	// docs/PLUGINS-taut.md)
	patch := []string{"MessageBackground"}
	renders, step := patchedEnv(t, app, passThroughJS(patch), patch...)
	if !lockstep {
		step = nil
	}
	h := coreHost{app: app, th: theme.New(false)}
	cv, sv := NewChannelView(h, ch), NewChannelViewIn(h, ch, "split")
	cv.Preview, sv.Preview = true, true
	tv, stv := NewThreadView(h, ch, rootTS), NewThreadViewIn(h, ch, rootTS, "split")
	now := time.Now()
	panes := []*votePane{
		{name: "channel", s: cv.s, v: cv, size: image.Pt(1100, 700), now: &now, step: step},
		{name: "channel in the split view", s: sv.s, v: sv, size: image.Pt(1100, 700), now: &now, step: step},
		{name: "thread", s: tv.s, v: tv, size: image.Pt(520, 700), now: &now, step: step},
		{name: "thread in the split view", s: stv.s, v: stv, size: image.Pt(520, 700), now: &now, step: step},
	}
	all := func() {
		for _, p := range panes {
			p.frame()
		}
	}
	settle := func(n int) {
		for i := 0; i < n; i++ {
			all()
			time.Sleep(10 * time.Millisecond)
		}
	}
	// the reply drawn in every list, and every MessageBackground root
	// drawing it has its plugin tree
	until(t, 10*time.Second, "the reply drawn in every list through the plugin's tree", all, func() bool {
		for _, p := range panes {
			if p.s.rows[replyTS] == nil || itemHeight(p.s, replyTS) <= 0 {
				return false
			}
		}
		trees := slackc.KeyedTrees(replyTS)
		return strings.Contains(trees, "MessageBackground: ") && !strings.Contains(trees, "no tree yet")
	})
	settle(30)

	// nothing changes: no render of the reply's MessageBackground may reach JS
	mark := renders.mark()
	settle(60)
	n := 0
	for _, r := range renders.since(mark) {
		if r.name == "MessageBackground" && r.ts == replyTS {
			n++
		}
	}
	if n > 0 {
		t.Errorf("idle for 60 frames, the reply in four lists sent JS %d renders of its MessageBackground (%s); want 0", n, slackc.KeyedTrees(replyTS))
	}

	// a root per list, each with its own list's props
	views := map[uint64]string{}
	for _, r := range renders.since(0) {
		if r.name == "MessageBackground" && r.ts == replyTS {
			views[r.root] = r.view
		}
	}
	got := map[string]int{}
	for _, v := range views {
		got[v]++
	}
	if len(views) != 4 || got["message_pane"] != 2 || got["threads_flexpane"] != 2 {
		t.Errorf("the reply's MessageBackground rendered into %d roots with views %v; want one root per list: two message_pane, two threads_flexpane", len(views), views)
	}
	// each in its own list's pane (dropping the channel's or the thread's
	// slackc.Pane call shares one root between that kind's two lists)
	want := []string{cv.PaneID(), sv.PaneID(), tv.PaneID(), stv.PaneID()}
	slices.Sort(want)
	if got := slackc.KeyedPanes("MessageBackground", replyTS); !slices.Equal(got, want) {
		t.Errorf("the reply's MessageBackground instances are in panes %q; want one in each list's: %q", got, want)
	}
}

// A converted message's Doc has names in it that Slack's components read
// from the store as they render (Slack re-renders them when the member or
// channel changes): a file's uploader on the line above its files
// (FilesMetaTextWrapper's renderUploader) and a channel-tab slug's tab
// title and channel name (MrkdwnChannelTab). Clack converts a message
// once and keeps it, so a profile change or a channel's tab renamed left
// every row showing the old names: the unpatched list's models and the
// plugins' patched views (taut's conversions) alike, until the next
// history load. Each conversion now records the members and channels it
// read (core.Message.Refs), and a change to one converts again just the
// messages that read it; a names pref (display_real_names) those that
// read any member. Synthetic data on internal/fakeslack.

const (
	refsChan = "C0REFS0001"
	refsOps  = "C0REFS0002"
	refsTab  = "Ct0REFS001"
)

// refsTabz is #ops' tabs with the canvas tab the slugs name, labeled label.
func refsTabz(label string) []any {
	return []any{map[string]any{"id": refsTab, "type": "canvas", "label": label}}
}

// refsUserChange is Cara's profile change as the socket brings it: her
// display name is now name.
func refsUserChange(app *core.App, name string) {
	u := map[string]any{"id": "UCARA0001", "name": "cara", "real_name": "Cara Lindqvist",
		"profile": map[string]any{"display_name": name, "real_name": "Cara Lindqvist", "image_48": shotAvatar("UCARA0001"), "image_72": shotAvatar("UCARA0001")}}
	raw, _ := json.Marshal(map[string]any{"type": "user_change", "user": u})
	app.Inject(slack.Event{Type: "user_change", Raw: raw})
}

// refsTabRename is #ops' channel_updated renaming the tab to label.
func refsTabRename(app *core.App, label string) {
	raw, _ := json.Marshal(map[string]any{"type": "channel_updated", "channel": refsOps,
		"updates": map[string]any{"properties": map[string]any{"tabz": refsTabz(label)}}})
	app.Inject(slack.Event{Type: "channel_updated", Channel: json.RawMessage(`"` + refsOps + `"`), Raw: raw})
}

// refsFile is a PDF Cara owns.
func refsFile(id, title string) map[string]any {
	return map[string]any{"id": id, "name": strings.ToLower(title) + ".pdf", "title": title, "mimetype": "application/pdf",
		"filetype": "pdf", "pretty_type": "PDF", "mode": "hosted", "user": "UCARA0001", "size": 2048}
}

// refsMessages are Ana's message sharing a file Cara owns and Ben's
// message with a slug to #ops' tab, at the ts of i and i+1.
func refsMessages(ts func(int) string, i int, ch string) []map[string]any {
	file := refsFile(fmt.Sprintf("F0REFS%04d", i), "Launch plan")
	slug := []any{map[string]any{"type": "rich_text", "block_id": "r", "elements": []any{map[string]any{"type": "rich_text_section", "elements": []any{
		map[string]any{"type": "text", "text": "Steps are in "},
		map[string]any{"type": "channel", "channel_id": refsOps, "tab_id": refsTab}}}}}}
	return []map[string]any{
		{"type": "message", "channel": ch, "ts": ts(i), "user": "UANA00001", "text": "Here's the plan", "files": []any{file}},
		{"type": "message", "channel": ch, "ts": ts(i + 1), "user": "UBEN00001", "text": "Steps are in <#" + refsOps + ">", "blocks": slug},
	}
}

// refsOwners are the file owners m's Doc names (failure messages).
func refsOwners(m *core.Message) []string {
	var out []string
	for _, b := range m.Doc.Blocks {
		if b.File != nil {
			out = append(out, b.File.Uploader)
		}
	}
	return out
}

func TestRenamesRedrawRows(t *testing.T) {
	t.Run("unpatched", func(t *testing.T) { checkRenames(t, false) })
	// a plugin patching the messages slice: its text patch changes every
	// message, so each row draws the plugin's view, which taut converts;
	// its copy of Ben's notes shares a file Cara owns, which the list's
	// own copy doesn't (only taut's conversion names her, so only its
	// re-conversion can update the row); and two messages only the
	// plugin has (injectMessages), which only taut converts
	t.Run("patched", func(t *testing.T) { checkRenames(t, true) })
}

func checkRenames(t *testing.T, patched bool) {
	app, _, _ := shotsApp(t)
	app.S.PutConv(slack.Conversation{ID: refsChan, Name: "launch", IsChannel: true, IsMember: true, NumMembers: 12})
	props, _ := json.Marshal(map[string]any{"tabz": refsTabz("Runbook")})
	app.S.PutConv(slack.Conversation{ID: refsOps, Name: "ops", IsChannel: true, IsMember: true, NumMembers: 8, Properties: props})
	base := time.Now().Add(-time.Hour).Unix()
	ts := func(i int) string { return fmt.Sprintf("%d.%06d", base+int64(i)*60, 100+i) }
	// Ben's notes: a file in them only in the plugin's copy
	notesMsg := map[string]any{"type": "message", "channel": refsChan, "ts": ts(4), "user": "UBEN00001", "text": "Notes from the sync"}
	var msgs []slack.Message
	for _, m := range append(refsMessages(ts, 0, refsChan), notesMsg) {
		b, _ := json.Marshal(m)
		var sm slack.Message
		if err := json.Unmarshal(b, &sm); err != nil {
			t.Fatal(err)
		}
		msgs = append(msgs, sm)
	}
	app.S.SetLatest(refsChan, msgs, false)
	files, slugs, stored := []string{ts(0)}, []string{ts(1)}, []string{ts(0), ts(1)}
	if patched {
		inj, _ := json.Marshal(refsMessages(ts, 2, refsChan))
		notes, _ := json.Marshal(refsFile("F0REFSNOTE", "Sync notes"))
		patchedEnv(t, app, pluginJS(`
class InjectRefs extends TautPlugin {
  static id = 'InjectRefs'
  static pluginName = 'Inject refs (test)'
  static description = 'test: a text patch, a file only its copy of a message has, messages only it has'
  static authors = ['clack']
  static category = 'messages'
  static defaultConfig = { enabled: true }
  start() {
    const msgs = `+string(inj)+`
    this.api.messages.injectMessages(() => msgs)
    this.api.messages.patchMessageText((t) => t.replace(/plan/g, 'PLAN').replace(/Steps/g, 'STEPS').replace(/sync/g, 'SYNC'))
    const notes = `+string(notes)+`
    const share = (ts, m) => (ts === '`+ts(4)+`' && m ? { ...m, files: [notes] } : m)
    const { patchSlice, mapEntries } = this.api.redux
    patchSlice('messages', (ch, bucket) => (ch === '`+refsChan+`' && bucket && typeof bucket === 'object' ? mapEntries(bucket, share) : bucket))
  }
}
return InjectRefs`))
		until(t, 5*time.Second, "the messages slice patched", func() {}, func() bool { return tautOf().SlicePatched("messages") })
		files, slugs, stored = append(files, ts(2), ts(4)), append(slugs, ts(3)), append(stored, ts(4))
	}
	h := coreHost{app: app, th: theme.New(false)}
	v := NewChannelView(h, refsChan)
	v.Preview = true
	frame := frameFn(v)
	// rows reports whether every row draws want (and, for the files, not
	// gone, the owner's old name before the separator)
	rows := func(keys []string, want, gone string) func() bool {
		return func() bool {
			for _, k := range keys {
				s := rowText(v.s.rows[k])
				if !strings.Contains(s, want) || gone != "" && strings.Contains(s, gone) {
					return false
				}
			}
			return true
		}
	}
	texts := func() string {
		var out []string
		for _, k := range append(append([]string(nil), files...), slugs...) {
			s := fmt.Sprintf("%s: %q", k, rowText(v.s.rows[k]))
			if r := v.s.rows[k]; r != nil {
				s += fmt.Sprintf(" (viewed %v, conversion %d, rev %d, src owners %v)", r.viewed, r.viewConv, r.rev, refsOwners(&r.src))
			}
			if t := tautOf(); t != nil {
				mv, conv, ok := t.MessageViewConv(refsChan, k, false)
				s += fmt.Sprintf(" view ok %v conversion %d owners %v", ok, conv, refsOwners(&mv))
			}
			out = append(out, s)
		}
		if t := tautOf(); t != nil {
			for _, m := range t.InjectedMessages(refsChan) {
				out = append(out, fmt.Sprintf("injected %s owners %v", m.TS, refsOwners(&m)))
			}
		}
		return strings.Join(out, "; ")
	}
	wait := func(what string, cond func() bool) {
		t.Helper()
		dl := time.Now().Add(8 * time.Second)
		for !cond() {
			if time.Now().After(dl) {
				t.Fatalf("%s: timed out; the rows draw %s", what, texts())
			}
			frame()
			time.Sleep(15 * time.Millisecond)
		}
	}
	wait("the file owner's name", rows(files, "cara | ", ""))
	wait("the tab slug", rows(slugs, "Runbook in #ops", ""))
	if patched {
		// the rows of the messages core has draw the plugin's views, each
		// as its own view comes (a row re-reads its view every 250 ms, and
		// one view's fetch can land a batch after another's)
		wait("the plugin's text", rows([]string{ts(0)}, "PLAN", ""))
		wait("every row of a message core has drawing the plugin's view", func() bool {
			for _, k := range stored {
				if r := v.s.rows[k]; r == nil || !r.viewed {
					return false
				}
			}
			return true
		})
	}

	// Cara renames herself: the rows of her file say so (she sent none of
	// them, so no row drew her)
	refsUserChange(app, "kit.l")
	wait("the file owner's new name", rows(files, "kit.l | ", "cara | "))

	// #ops' tab renamed: the slugs to it follow
	refsTabRename(app, "Playbook")
	wait("the renamed tab in its slugs", rows(slugs, "Playbook in #ops", "Runbook"))

	// display_real_names: the files name their owner by her full name
	if err := app.SetMultiplePrefs(context.Background(), map[string]any{"display_real_names": true}); err != nil {
		t.Fatal(err)
	}
	wait("the owner's full name under display_real_names", rows(files, "Cara Lindqvist | ", "kit.l | "))
}

// A rename that comes while a model's load is out finds none of the
// load's messages to convert again, and the load's answer, converted
// before the rename, lands with the old name: the model converts again
// what the rename changed once the load is in (afterLoad), for a channel's
// newest page and for an older one. Through the hub's real loads
// (conversations.history on the fake), the rename landing as each answer
// is in (loadLanded).
func TestRenameDuringLoad(t *testing.T) {
	t.Run("newest", func(t *testing.T) { checkRenameDuringLoad(t, false) })
	t.Run("older", func(t *testing.T) { checkRenameDuringLoad(t, true) })
}

func checkRenameDuringLoad(t *testing.T, older bool) {
	app, fs, _ := shotsApp(t)
	app.S.PutConv(slack.Conversation{ID: refsChan, Name: "launch", IsChannel: true, IsMember: true, NumMembers: 12})
	file := slack.File{ID: "F0LOADED01", Name: "plan.pdf", Title: "Launch plan", Mimetype: "application/pdf", Filetype: "pdf", PrettyType: "PDF",
		Mode: "hosted", User: "UCARA0001", Size: 2048, URLPrivate: "https://files.invalid/plan.pdf", Permalink: "https://files.invalid/p/plan"}
	fileTS := fs.PostFilesQuiet(refsChan, "UANA00001", "Here's the plan", []slack.File{file})
	if older { // a page of newer messages over it: it comes with the older page
		for i := 0; i < 120; i++ {
			fs.PostQuiet(refsChan, "UBEN00001", fmt.Sprintf("newer %d", i))
		}
	}
	hb := hubFor(coreHost{app: app, th: theme.New(false)})
	m := hb.channel(refsChan)
	var once sync.Once
	hook := func(lm *model) {
		lm.mu.Lock()
		which := lm.older
		lm.mu.Unlock()
		if lm != m || which != older {
			return
		}
		once.Do(func() {
			refsUserChange(app, "kit.l") // as the answer is in, before it's in the model
			for dl := time.Now().Add(5 * time.Second); time.Now().Before(dl); time.Sleep(5 * time.Millisecond) {
				m.mu.Lock()
				seen := !m.reconv.Empty()
				m.mu.Unlock()
				if seen {
					return
				}
			}
			t.Error("the rename never reached the loading model")
		})
	}
	loadLanded.Store(&hook)
	t.Cleanup(func() { loadLanded.Store(nil) })
	owners := func() []string {
		m.mu.Lock()
		defer m.mu.Unlock()
		if i := m.find(fileTS); i >= 0 {
			return refsOwners(&m.msgs[i].m)
		}
		return nil
	}
	hb.ensureLoaded(m)
	if older {
		until(t, 10*time.Second, "the newest page", func() {}, func() bool {
			m.mu.Lock()
			defer m.mu.Unlock()
			return m.loaded && !m.loading && m.hasMore
		})
		hb.loadOlder(m)
	}
	until(t, 10*time.Second, "the file's message, converted again after the rename", func() {}, func() bool {
		got := owners()
		return len(got) == 1 && got[0] == "kit.l"
	})
	m.mu.Lock()
	left := m.reconv
	m.mu.Unlock()
	if !left.Empty() {
		t.Errorf("the change recorded during the load is still pending after it landed: %+v", left)
	}
}
